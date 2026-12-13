#!/bin/sh
# Builds build/SCR01Tray.app for Apple silicon and Intel, then signs it.
#   scripts/make-app.sh && open build/SCR01Tray.app
# SIGN_IDENTITY picks the certificate (default: the keychain's Developer ID Application, else its
# Apple Development; - signs ad hoc, as CI does without the certificate's secrets).
# VERSION sets CFBundleShortVersionString and BUILD_NUMBER sets CFBundleVersion (default: project.yml's).
set -eu
root=$(cd "$(dirname "$0")/.." && pwd)
app="$root/build/SCR01Tray.app"
# The disk image build runs adb, so it is not sandboxed. The App Store build is archived from
# the SCR01Tray_AppStore scheme in Xcode instead, with SCR01Tray.entitlements.
entitlements="$root/SCR01Tray/SCR01Tray-Direct.entitlements"

set --
[ -n "${VERSION:-}" ] && set -- "$@" MARKETING_VERSION="$VERSION"
[ -n "${BUILD_NUMBER:-}" ] && set -- "$@" CURRENT_PROJECT_VERSION="$BUILD_NUMBER"

# Unsigned from Xcode; signed below, so the same build signs with whichever certificate is at hand.
xcodebuild -project "$root/SCR01Tray.xcodeproj" -scheme SCR01Tray_macOS -configuration Release \
  -destination 'generic/platform=macOS' -derivedDataPath "$root/build/xcode" -quiet \
  -skipPackagePluginValidation ONLY_ACTIVE_ARCH=NO ARCHS="arm64 x86_64" CODE_SIGNING_ALLOWED=NO "$@" build

rm -rf "$app"
ditto "$root/build/xcode/Build/Products/Release/SCR01Tray.app" "$app"

# Only a certificate of project.yml's DEVELOPMENT_TEAM: this keychain holds other teams' too.
# A Developer ID is what Gatekeeper lets others open; Apple Development runs only on this Mac.
team=$(sed -n 's/^ *DEVELOPMENT_TEAM: *//p' "$root/project.yml" | head -1)
: "${team:?no DEVELOPMENT_TEAM in project.yml}"
of_team() {
  security find-identity -v -p codesigning 2>/dev/null | sed -n "s/.*\"\($1: .*\)\"/\1/p" | while read -r name; do
    security find-certificate -c "$name" -p 2>/dev/null | openssl x509 -noout -subject 2>/dev/null |
      grep -q "OU=$team," && echo "$name"
  done | head -1
}
identity=${SIGN_IDENTITY:-$(of_team "Developer ID Application")}
identity=${identity:-$(of_team "Apple Development")}
identity=${identity:--}
echo "signing as: $identity"

# Notarization wants the hardened runtime and a secure timestamp. The entitlements carry
# Location access, which an unsigned build does not have.
set -- --force --options runtime --entitlements "$entitlements"
case $identity in
"Developer ID Application:"*) set -- "$@" --timestamp ;;
esac
codesign "$@" --sign "$identity" "$app"
codesign --verify --strict --verbose=2 "$app"
echo "$app"
