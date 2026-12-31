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
platform=$(go env GOHOSTOS)
case "$platform" in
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
    cp "$app/libturbojpeg.so" "$app"/lib{avcodec,avutil,swscale}{,-sw}.so.* "$probe/"
    for file in "$probe"/lib*.so.*; do
      if [[ $(patchelf --print-rpath "$file") != "\$ORIGIN" ]]; then
        echo "Missing relative search path in $file" >&2
        exit 1
      fi
    done
    cp "$app/libfdk-aac.so.2" "$probe/" ;;
  windows)
    bin="$app/FerryVNC.exe"
    cp "$app"/*.dll "$probe/" ;;
  *) echo 'Unsupported desktop platform' >&2; exit 1 ;;
esac

go version -m "$bin" | grep -E '[[:space:]]CGO_ENABLED=0[[:space:]]*$'
grep -Fq 'FerryVNC uses FFmpeg ' "$notices"
grep -Fq 'GNU LESSER GENERAL PUBLIC LICENSE' "$notices"
# NSGo groups all locally staged native libraries under the project module.
# Keep the custom FDK-AAC exception from admitting other unknown licenses.
awk '
  / — native library / { audio = / — native library libfdk-aac(-2\.dll|\.so\.2) / }
  /^License identification incomplete\./ {
    if (!audio) { print "Unexpected unrecognized license at line " NR > "/dev/stderr"; exit 1 }
    audio = 0
  }
' "$notices"
go test -c -o "$probe/jpeg.test.exe" ./internal/turbojpeg
"$probe/jpeg.test.exe" -test.v -test.timeout=60s -test.run '^TestDecoder$' | tee "$tmp/jpeg.log"
grep -q '^--- PASS: TestDecoder ' "$tmp/jpeg.log"
go test -c -o "$probe/h264.test.exe" ./internal/h264
FERRY_REQUIRE_FFMPEG=1 "$probe/h264.test.exe" -test.v -test.timeout=60s \
  -test.run '^Test(BundledFFmpeg|DecoderReferenceFrames|HEVC|BundledDesktopGPU|VideoToolbox)$' | tee "$tmp/h264.log"
grep -q '^--- PASS: TestBundledFFmpeg ' "$tmp/h264.log"
grep -q '^--- PASS: TestHEVC ' "$tmp/h264.log"
grep -q '^--- PASS: TestDecoderReferenceFrames ' "$tmp/h264.log"

# The pre-build test run can skip AVC when the runner has no system FFmpeg.
# Exercise the actual RFB and file-transfer paths beside the selected libraries.
# A missing, renamed or skipped test must also fail the release.
go test -c -o "$probe/rfb.test.exe" ./internal/rfb
go test -c -o "$probe/session.test.exe" ./internal/session
go test -c -o "$probe/desktop.test.exe" ./internal/ui/desktop
require_tests() {
  local binary=$1 name
  shift
  local IFS='|'
  FERRY_REQUIRE_FFMPEG=1 "$probe/$binary.test.exe" -test.v -test.timeout=90s \
    -test.run "^($*)$" | tee "$tmp/$binary.log"
  for name in "$@"; do
    grep -q "^--- PASS: $name " "$tmp/$binary.log" || {
      echo "Required test did not pass: $name" >&2
      return 1
    }
  done
}
check_video_sessions() {
  require_tests rfb TestH264DesktopLimits TestH264ContextBudget TestKasmDecoderFallback
  require_tests session TestVideoH264FallbackDuringDownload TestVideoH264ResizeDuringDownload
  require_tests desktop TestSessionDisplayH264Fallback
}
check_video_sessions
if [[ $platform == linux ]]; then
  # Exercise the fallback as on a clean desktop without libva. Only the
  # probe's temporary copy is modified, never the original application.
  mkdir "$tmp/accelerated"
  mv "$probe"/lib{avcodec,avutil,swscale}.so.* "$tmp/accelerated/"
  FERRY_REQUIRE_FFMPEG=1 FERRY_REQUIRE_SOFTWARE_FFMPEG=1 FERRY_REQUIRE_HWACCEL=0 \
    "$probe/h264.test.exe" -test.v -test.timeout=60s \
    -test.run '^Test(BundledFFmpeg|BundledDesktopGPU)$' | tee "$tmp/software.log"
  grep -q '^--- PASS: TestBundledFFmpeg ' "$tmp/software.log"
  grep -q '^--- PASS: TestBundledDesktopGPU ' "$tmp/software.log"
  check_video_sessions
fi
if [[ $platform != darwin ]]; then
  grep -q '^--- PASS: TestBundledDesktopGPU ' "$tmp/h264.log"
  grep -Fq 'FerryVNC uses FDK-AAC ' "$notices"
  grep -Fq 'Software License for The Fraunhofer FDK AAC Codec Library' "$notices"
  go test -c -o "$probe/sound.test.exe" ./internal/apple/sound
  FERRY_REQUIRE_AUDIO=1 "$probe/sound.test.exe" -test.v -test.timeout=30s \
    -test.run '^TestOfflineDecode$' | tee "$tmp/audio.log"
  grep -q '^--- PASS: TestOfflineDecode ' "$tmp/audio.log"
fi
