#!/usr/bin/env bash
# Exercise the selected installer's libraries without changing signed files.
# Keep the same relative layout as the executable, including macOS Frameworks.
set -euo pipefail
app=${1:?expected NSGo application directory}
export CGO_ENABLED=0
mkdir -p build
tmp=$(mktemp -d build/check-decoders.XXXXXXXX)
trap 'rm -rf "$tmp"' EXIT
probe=$tmp
notices="$app/THIRD_PARTY_NOTICES.txt"
case "$(go env GOHOSTOS)" in
  darwin)
    bin="$app/FerryVNC.app/Contents/MacOS/FerryVNC"
    libs="$app/FerryVNC.app/Contents/Frameworks"
    notices="$app/FerryVNC.app/Contents/Resources/THIRD_PARTY_NOTICES.txt"
    probe="$tmp/Contents/MacOS"
    mkdir -p "$probe" "$tmp/Contents/Frameworks"
    cp "$libs"/*.dylib "$tmp/Contents/Frameworks/"
    # An absolute dependency on the build host can work here but fail
    # without Homebrew, or when library validation is enabled.
    for file in "$libs"/lib{avcodec,avutil,swscale}.*.dylib; do
      otool -L "$file" | awk 'NR > 1 && $1 !~ /^(\/usr\/lib\/|\/System\/Library\/|@loader_path\/)/ {
        print "Unexpected dependency in " file ": " $1; exit 1
      }' file="$file"
    done ;;
  linux)
    bin="$app/FerryVNC"
    cp "$app/libturbojpeg.so" "$app"/lib{avcodec,avutil,swscale}.so.* "$probe/"
    for file in "$probe"/lib*.so.*; do
      if [[ $(patchelf --print-rpath "$file") != "\$ORIGIN" ]]; then
        echo "Missing relative search path in $file" >&2
        exit 1
      fi
    done ;;
  windows)
    bin="$app/FerryVNC.exe"
    cp "$app"/*.dll "$probe/" ;;
  *) echo 'Unsupported desktop platform' >&2; exit 1 ;;
esac

go version -m "$bin" | grep -E '[[:space:]]CGO_ENABLED=0[[:space:]]*$'
grep -Fq 'FerryVNC uses FFmpeg ' "$notices"
grep -Fq 'GNU LESSER GENERAL PUBLIC LICENSE' "$notices"
go test -c -o "$probe/jpeg.test.exe" ./internal/turbojpeg
"$probe/jpeg.test.exe" -test.v -test.timeout=60s -test.run '^TestDecoder$' | tee "$tmp/jpeg.log"
grep -q '^--- PASS: TestDecoder ' "$tmp/jpeg.log"
go test -c -o "$probe/h264.test.exe" ./internal/h264
FERRY_REQUIRE_FFMPEG=1 "$probe/h264.test.exe" -test.v -test.timeout=60s \
  -test.run '^Test(BundledFFmpeg|DecoderReferenceFrames|HEVC)$' | tee "$tmp/h264.log"
grep -q '^--- PASS: TestBundledFFmpeg ' "$tmp/h264.log"
grep -q '^--- PASS: TestHEVC ' "$tmp/h264.log"
grep -q '^--- PASS: TestDecoderReferenceFrames ' "$tmp/h264.log"
