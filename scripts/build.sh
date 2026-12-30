#!/usr/bin/env bash
# Build installers with TurboJPEG, H.264/HEVC, Apple audio and native GnuTLS.
#   scripts/build.sh                       # current desktop
#   scripts/build.sh macos_arm64
#   scripts/build.sh linux_x64,linux_arm64 -version 0.1.0
# Plain go build and go tool nsgo build skip the native library download.
set -euo pipefail
cd "$(dirname "$0")/.."

if [[ $# == 0 || $1 == -* ]]; then
  targets="$(go env GOHOSTOS)_$(go env GOHOSTARCH)"
  targets=${targets/darwin/macos}
  targets=${targets/amd64/x64}
else
  targets=$1
  shift
fi
release=3.2.2
cache="build/turbojpeg-$release"
mkdir -p "$cache"

sha256() {
  if command -v sha256sum >/dev/null; then
    sha256sum "$1" | cut -d ' ' -f 1
  else
    shasum -a 256 "$1" | cut -d ' ' -f 1
  fi
}

# Pin the official release assets, including when reusing an offline cache.
# Extract files only, never execute the downloaded installers.
fetch() {
  archive="$cache/$1"
  if [[ -f $archive && $(sha256 "$archive") == "$2" ]]; then
    return
  fi
  curl -fsSL --proto '=https' --retry 3 -o "$stage/$1" \
    "https://github.com/libjpeg-turbo/libjpeg-turbo/releases/download/$release/$1"
  if [[ $(sha256 "$stage/$1") != "$2" ]]; then
    echo "SHA-256 mismatch: $1" >&2
    exit 1
  fi
  mv "$stage/$1" "$archive"
}

macos() (
  fetch "libjpeg-turbo-$release.dmg" e5b131d22a9efc6c7460086d85844376c5c923576ed512b51848ee1c1639ea6c
  local mount="$PWD/$dir/mount"
  hdiutil attach -readonly -nobrowse -quiet -mountpoint "$mount" "$archive"
  trap 'hdiutil detach -quiet "$mount"' EXIT
  pkgutil --expand-full "$mount/libjpeg-turbo.pkg" "$dir/pkg"
  local payload="$dir/pkg/libjpeg-turbo.pkg/Payload"
  cp -L "$payload/opt/libjpeg-turbo/lib/$lib" "$dir"
  cp "$payload/Library/Documentation/libjpeg-turbo/"{LICENSE.md,README.ijg} "$dir"
)

windows() {
  fetch "libjpeg-turbo-$release-vc-x64.exe" 840e57bcadd672694fdd7e5c1dee92b46a388a5c07d86cdd7189353ed1f4d702
  local zip
  zip=$(command -v 7zz || command -v 7z) || { echo "Windows packaging requires 7-Zip" >&2; exit 1; }
  "$zip" e -y "-o$dir" "$archive" bin/turbojpeg.dll doc/LICENSE.md doc/README.ijg >/dev/null
}

linux() {
  if [[ $target == linux_x64 ]]; then
    fetch "libjpeg-turbo-official_${release}_amd64.deb" 40922c3c597c204626dda0dc853c30950e8df28611389a5211e475482d82ff5b
  else
    fetch "libjpeg-turbo-official_${release}_arm64.deb" 64679978a31bdcac82adbcec601b82fbd4ca1c02608b95b030489e90b8420b3e
  fi
  local doc="./usr/share/doc/libjpeg-turbo-official-$release"
  ar p "$archive" data.tar.xz | tar -xJf - -C "$dir" \
    ./opt/libjpeg-turbo/lib64/libturbojpeg.so.0.5.0 "$doc/LICENSE.md" "$doc/README.ijg"
  mv "$dir/opt/libjpeg-turbo/lib64/libturbojpeg.so.0.5.0" "$dir/$lib"
  mv "$dir/$doc/"{LICENSE.md,README.ijg} "$dir"
}

# NSGo handles architecture validation, license notices, placement and signing.
# Do not leave a manifest active for ordinary builds.
stage="$cache/unpack"
manifest=nsgo-natives.yaml
(set -C; printf 'version: 1\nlibraries:\n' > "$manifest")
trap 'rm "$manifest"' EXIT
mkdir "$stage"
trap 'rm "$manifest"; rm -r "$stage"' EXIT
IFS=, read -ra requested <<< "$targets"
for target in "${requested[@]}"; do
  case "$target" in
    macos_arm64) lib=libturbojpeg.dylib ;;
    windows_x64) lib=turbojpeg.dll ;;
    linux_x64|linux_arm64) lib=libturbojpeg.so ;;
    *) echo "Unsupported target: $target" >&2; exit 1 ;;
  esac
  dir="$stage/$target"
  mkdir "$dir"
  "${target%_*}"
  test -s "$dir/$lib"
  cat >> "$manifest" <<EOF
  $target:
    - name: $lib
      path: $dir/$lib
      sha256: "$(sha256 "$dir/$lib")"
      licenses: [$dir/LICENSE.md, $dir/README.ijg]
EOF
  scripts/build-ffmpeg.sh "$target" >> "$manifest"
  if [[ $target == macos_arm64 ]]; then
    python3 scripts/macos-gnutls.py "$dir/gnutls" >> "$manifest"
  else
    python=$(command -v python3 || command -v python) || { echo "Packaging requires Python 3" >&2; exit 1; }
    "$python" scripts/build-audio.py "$target" >> "$manifest"
    if [[ $target == windows_x64 ]]; then
      "$python" scripts/windows-gnutls.py "$dir/gnutls" >> "$manifest"
    fi
  fi
done
CGO_ENABLED=0 go tool nsgo build -target "$targets" "$@"
