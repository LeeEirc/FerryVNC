#!/usr/bin/env bash
# Test the exact DLLs selected for release, outside the app and current directory.
set -euo pipefail
mkdir -p build
probe=$(mktemp -d build/check-gnutls.XXXXXXXX)
trap 'rm -rf "$probe"' EXIT
cp "$1"/*.dll "$probe/"
export CGO_ENABLED=0 FERRY_REQUIRE_GNUTLS=1
go test -c -o "$probe/anontls.test.exe" ./internal/anontls
"$probe/anontls.test.exe" -test.v -test.timeout=60s | tee "$probe/handshake.log"
grep -q '^--- PASS: TestAnonymousRecords ' "$probe/handshake.log"
go test -c -o "$probe/rfb.test.exe" ./internal/rfb
"$probe/rfb.test.exe" -test.v -test.timeout=60s -test.run 'TestVeNCrypt|TestUltra'
