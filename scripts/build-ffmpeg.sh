#!/usr/bin/env bash
# Build the three shared libraries used by internal/h264. Stdout is a list
# of nsgo-natives.yaml entries. The Windows runner prepares them in UCRT64
# before Git Bash assembles the unsigned and signed installers.
set -euo pipefail
cd "$(dirname "$0")/.."

target=${1:?expected a desktop target}
version=8.1.4
digest=8155bdaf6640bfcec206d543a152832d1737a225eb64edf7d9e4f912f0f04bac
url="https://ffmpeg.org/releases/ffmpeg-$version.tar.xz"
cache=build/ffmpeg
archive=$cache/source.tar.xz
output="$cache/$target"
case "$target" in
  macos_arm64) libraries=(libavutil.60.dylib libavcodec.62.dylib libswscale.9.dylib) ;;
  linux_x64|linux_arm64) libraries=(libavutil.so.60 libavcodec.so.62 libswscale.so.9) ;;
  windows_x64) libraries=(avutil-60.dll avcodec-62.dll swscale-9.dll) ;;
  *) echo "Unsupported FFmpeg target: $target" >&2; exit 1 ;;
esac

hash=(shasum -a 256)
if command -v sha256sum >/dev/null; then hash=(sha256sum); fi
sha256() { "${hash[@]}" "$1" | cut -d ' ' -f 1; }

mkdir -p "$cache"
work=$(mktemp -d "$cache/build.XXXXXXXX")
trap 'rm -rf "$work"' EXIT
if [[ ! -f $archive || $(sha256 "$archive") != "$digest" ]]; then
  curl -fsSL --proto '=https' --retry 3 -o "$work/source.tar.xz" "$url"
  if [[ $(sha256 "$work/source.tar.xz") != "$digest" ]]; then
    echo "FFmpeg $version source SHA-256 mismatch" >&2
    exit 1
  fi
  mv "$work/source.tar.xz" "$archive"
fi

# Only native C compilation needs a toolchain. Keep the Go build independent
# and retain optimized assembly (NEON on arm64, NASM on x86-64).
compile() (
  local flags=(
    --prefix=/ferryvnc --shlibdir=/ferryvnc/lib
    --disable-all --disable-autodetect --disable-static --enable-shared
    --disable-debug --disable-doc --disable-network
    --disable-gpl --disable-nonfree --disable-version3
    --enable-avutil --enable-avcodec --enable-swscale
    --enable-decoder=h264,hevc --enable-parser=h264
  )
  case "$target" in
    macos_arm64)
      export MACOSX_DEPLOYMENT_TARGET=13.0
      flags+=(--arch=arm64 --cc=clang --install-name-dir=@loader_path)
      if [[ $(uname -m) != arm64 ]]; then
        flags+=(--enable-cross-compile --target-os=darwin "--extra-cflags=-arch arm64" "--extra-ldflags=-arch arm64")
      fi ;;
    linux_*)
      local arch=x86_64
      if [[ $target == linux_arm64 ]]; then arch=aarch64; fi
      flags+=(--arch="$arch")
      if [[ $(uname -s)-$(uname -m) != Linux-"$arch" ]]; then
        flags+=(--enable-cross-compile --target-os=linux --cross-prefix="$arch-linux-gnu-")
      fi ;;
    windows_x64)
      flags+=(--target-os=mingw32 --arch=x86_64 --disable-pthreads --enable-w32threads --extra-ldflags=-static-libgcc)
      if [[ $(gcc -dumpmachine 2>/dev/null || true) != x86_64-w64-mingw32 ]]; then
        flags+=(--enable-cross-compile --cross-prefix=x86_64-w64-mingw32-)
      fi ;;
  esac
  tar -xJf "$archive" -C "$work"
  cd "$work/ffmpeg-$version"
  ./configure "${flags[@]}"
  if ! grep -Fxq '#define FFMPEG_LICENSE "LGPL version 2.1 or later"' config.h; then
    echo 'Unexpected FFmpeg license. Check the configure flags.' >&2
    exit 1
  fi
  # A change of defaults must not silently add formats, parsers or encoders.
  local enabled
  enabled=$(awk '$1 == "#define" && $3 == 1 {print $2}' config_components.h)
  if [[ $enabled != $'CONFIG_H264_DECODER\nCONFIG_HEVC_DECODER\nCONFIG_H264_PARSER' ]]; then
    echo "Unexpected FFmpeg components: $enabled" >&2
    exit 1
  fi
  make -j"${FERRY_FFMPEG_JOBS:-4}" install-libs DESTDIR="$PWD/out"
  mkdir ../runtime
  for lib in "${libraries[@]}"; do
    cp -L "out/ferryvnc/lib/$lib" ../runtime/
    if [[ $target == linux_* ]]; then
      patchelf --set-rpath "\$ORIGIN" "../runtime/$lib"
    fi
  done
  cp COPYING.LGPLv2.1 ../runtime/
  cat > ../runtime/NOTICE <<EOF
FerryVNC uses FFmpeg $version under the GNU LGPL version 2.1 or later.
Upstream source (unmodified)  $url
SHA-256  $digest
Corresponding source and build script  https://github.com/LeeEirc/FerryVNC/releases
Build configuration  ./configure ${flags[*]}
EOF
)

# Invalidate on recipe changes and check every cached file before reuse.
checksums() {
  "${hash[@]}" scripts/build-ffmpeg.sh
  (cd "$1" && "${hash[@]}" "${libraries[@]}" COPYING.LGPLv2.1 NOTICE)
}
if [[ ! -s $output/SHA256SUMS ]] || ! sums=$(checksums "$output" 2>/dev/null) ||
    [[ $sums != "$(<"$output/SHA256SUMS")" ]]; then
  echo "Building FFmpeg $version for $target" >&2
  compile >&2
  checksums "$work/runtime" > "$work/runtime/SHA256SUMS"
  rm -rf "$output"
  mv "$work/runtime" "$output"
fi
for lib in "${libraries[@]}"; do
  cat <<EOF
    - name: $lib
      path: $output/$lib
      sha256: "$(sha256 "$output/$lib")"
      licenses: [$output/COPYING.LGPLv2.1, $output/NOTICE]
EOF
done
