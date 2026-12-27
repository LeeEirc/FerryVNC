#!/usr/bin/env bash
# GitHub-hosted macOS runner. Keep the unsigned package in dist/ untouched.
set -euo pipefail
cd "$(dirname "$0")/.."

tmp=$(mktemp -d "$RUNNER_TEMP/ferry-sign.XXXXXXXX")
keychain="$tmp/signing.keychain-db"
p12="$tmp/certificate.p12"
cleanup() {
  if [[ -f "$p12" ]]; then rm "$p12"; fi
  security delete-keychain "$keychain" >/dev/null 2>&1 || true
  rmdir "$tmp" 2>/dev/null || true
}
trap cleanup EXIT

# Preserve the runner's existing search list for notarytool. Deleting the
# temporary keychain also removes it from the search list.
search=("$keychain")
while IFS= read -r path; do
  if [[ -n "$path" ]]; then search+=("$path"); fi
done < <(security list-keychains -d user | sed -E 's/^[[:space:]]*"//;s/"$//')
password=${KEYCHAIN_PASSWORD:-$(openssl rand -hex 24)}
printf '%s' "$APPLE_CERTIFICATE" | base64 --decode > "$p12"
unset APPLE_CERTIFICATE KEYCHAIN_PASSWORD
security create-keychain -p "$password" "$keychain"
security set-keychain-settings -lut 7200 "$keychain"
security unlock-keychain -p "$password" "$keychain"
# Explicitly pass an empty password for passwordless exports to avoid a GUI prompt.
security import "$p12" -k "$keychain" -f pkcs12 -P "${APPLE_CERTIFICATE_PASSWORD:-}" \
  -T /usr/bin/codesign -T /usr/bin/security
rm "$p12"
unset APPLE_CERTIFICATE_PASSWORD
security set-key-partition-list -S apple-tool:,apple: -k "$password" "$keychain" >/dev/null
unset password
security list-keychains -d user -s "${search[@]}"

# Restrict selection to the imported identity, even when no team was specified.
matches=$(security find-identity -v -p codesigning "$keychain" |
  sed -nE 's/^[[:space:]]*[0-9]+\) ([[:xdigit:]]{40}) "Developer ID Application: .+ \(([[:alnum:]]+)\)"[[:space:]]*$/\1 \2/p' |
  awk -v team="${APPLE_TEAM_ID:-}" 'team == "" || $2 == team')
if [[ -z "$matches" || "$matches" == *$'\n'* ]]; then
  echo "Expected one matching Developer ID Application identity with a private key." >&2
  exit 1
fi
read -r identity team <<< "$matches"
echo "::add-mask::$identity"

args=(-output build/signed -sign "$identity")
profile=
if [[ -n ${APPLE_ID:-} && -n ${APPLE_ID_PASSWORD:-} && -n ${APPLE_TEAM_ID:-} ]]; then
  profile="FerryVNC-$GITHUB_RUN_ID-$GITHUB_RUN_ATTEMPT"
  xcrun notarytool store-credentials "$profile" --apple-id "$APPLE_ID" \
    --team-id "$team" --password "$APPLE_ID_PASSWORD"
  args+=(-notarize "$profile")
else
  echo "::notice::Signing without notarization. Apple notarization credentials are incomplete."
fi
unset APPLE_ID APPLE_ID_PASSWORD

# NSGo signs the bundled libraries, app and DMG before writing the checksums.
scripts/build.sh macos_arm64 -version "$VERSION" -build-number "$GITHUB_RUN_NUMBER" \
  "${args[@]}"
app="build/signed/FerryVNC-$VERSION-macos_arm64/FerryVNC.app"
dmg="build/signed/releases/ferryvnc-$VERSION-macos-arm64.dmg"
for file in "$app/Contents/Frameworks/libturbojpeg.dylib" "$app" "$dmg"; do
  codesign --verify --strict "$file"
  codesign --display --verbose=4 "$file" 2>&1 | grep -Fx "TeamIdentifier=$team" >/dev/null
done
if [[ -n "$profile" ]]; then
  xcrun stapler validate "$dmg"
fi
