#!/usr/bin/env bash
# Verify the final signed or unsigned package without touching the bundle.
set -euo pipefail
app=${1:?expected NSGo application directory}/FerryVNC.app/Contents
libs="$app/Frameworks"
test -s "$libs/libgnutls.30.dylib"
grep -Fq 'native library libgnutls.30.dylib' "$app/Resources/THIRD_PARTY_NOTICES.txt"
for file in "$libs"/*.dylib; do
  # The first two lines are the path and LC_ID_DYLIB, not dependencies.
  otool -L "$file" | awk 'NR > 2 { print $1 }' | while read -r ref; do
    case "$ref" in
      /usr/lib/*|/System/Library/*) continue ;;
      @loader_path/*)
        if [[ "$ref" == "@loader_path/${ref##*/}" && -s "$libs/${ref##*/}" ]]; then continue; fi ;;
    esac
    echo "Unresolved or external dependency in $file: $ref" >&2
    exit 1
  done
done
probe=$(mktemp -d build/check-gnutls.XXXXXXXX)
trap 'rm -r "$probe"' EXIT
mkdir -p "$probe/Contents/MacOS"
cp -R "$libs" "$probe/Contents/Frameworks"
export CGO_ENABLED=0 FERRY_REQUIRE_GNUTLS=1
bin="$probe/Contents/MacOS/anontls.test"
go test -c -o "$bin" ./internal/anontls
# Refuse a false positive when the developer also has a working system library.
DYLD_PRINT_LIBRARIES=1 "$bin" -test.v -test.timeout=60s 2>"$probe/dyld.log" | tee "$probe/handshake.log"
awk '/\/libgnutls\.30\.dylib$/ {
  if ($0 !~ /\/Contents\/Frameworks\/libgnutls\.30\.dylib$/) { print "External GnuTLS: " $0; exit 1 }
  bundled = 1
} END { if (!bundled) exit 1 }' "$probe/dyld.log"
grep -q '^--- PASS: TestAnonymousRecords ' "$probe/handshake.log"
