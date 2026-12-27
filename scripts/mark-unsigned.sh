#!/usr/bin/env bash
# Rename the original CI installer and its checksum together. Keep the hash
# produced by NSGo so the release job can still detect any changed bytes.
set -euo pipefail
cd "$(dirname "$0")/../dist/releases"
case "$1" in
  macOS)   file="ferryvnc-$2-macos-arm64.dmg" ;;
  Windows) file="ferryvnc-$2-windows-x64-setup.exe" ;;
  *) echo "Unsupported platform: $1" >&2; exit 1 ;;
esac
unsigned="${file%.*}-unsigned.${file##*.}"
read -r hash name < "$file.sha256"
[[ -s "$file" && "$name" == "$file" && "$hash" =~ ^[[:xdigit:]]{64}$ ]]
mv "$file" "$unsigned"
printf '%s  %s\n' "$hash" "$unsigned" > "$unsigned.sha256"
rm "$file.sha256"
