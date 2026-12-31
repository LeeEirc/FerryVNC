#!/usr/bin/env bash
# Test a repackaged installer with the matched release's Go code and probes.
# Build suffixes and custom tags do not identify which libraries were bundled.
set -euo pipefail
app=$(cd "${2:?expected extracted application directory}" && pwd)
cd "${1:?expected release source directory}"

# A missing probe must fail if the original release packaged that library.
if [[ -f scripts/build-ffmpeg.sh || -f scripts/test-decoders.sh ]]; then
  bash scripts/test-decoders.sh "$app"
else
  # Before FFmpeg, the release workflow ran the TurboJPEG test inline.
  probe=$(mktemp -d check-jpeg.XXXXXXXX)
  trap 'rm -rf "$probe"' EXIT
  cp "$app/turbojpeg.dll" "$probe/"
  CGO_ENABLED=0 go test -c -o "$probe/decoder.exe" ./internal/turbojpeg
  "$probe/decoder.exe" -test.v -test.run '^TestDecoder$' | tee "$probe/jpeg.log"
  grep -q '^--- PASS: TestDecoder ' "$probe/jpeg.log"
fi
if [[ -f scripts/windows-gnutls.py || -f scripts/test-windows-gnutls.sh ]]; then
  bash scripts/test-windows-gnutls.sh "$app"
fi
