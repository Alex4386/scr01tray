# SCR01 Tray

Native SwiftUI companion for the **Samsung Galaxy 5G Mobile Wi-Fi (SCR01)** admin interface at `https://192.168.1.1`.

Shows connection, network, and device status with a Mac menu-bar popup. The same target is set up for iOS / iPadOS later.

## Open / build

```bash
export DEVELOPER_DIR=/Applications/Xcode.app/Contents/Developer
open SCR01Tray.xcodeproj
```

Run scheme **SCR01Tray_macOS**. Shared sources also build as **SCR01Tray_iOS** once an iOS platform/runtime is installed in Xcode.

```bash
export DEVELOPER_DIR=/Applications/Xcode.app/Contents/Developer
xcodegen generate   # after editing project.yml
xcodebuild -scheme SCR01Tray_macOS -destination 'platform=macOS' build
```

## Notes

- Talks to the SCR01 MHS API (`/_get/mhs`, `/_get/mhs/public`), not a WebView.
- Accepts the station’s self-signed HTTPS certificate only for the configured host, and only when it is a local network address.
- Polls every 5 seconds. When no SCR01 answers, it slows down to once a minute.
- If another admin session is open, the API may return `400.002` (“Device In Use”).

## Release

Build settings live in `project.yml`. Edit it there, not in Xcode, then run `xcodegen generate`.

Pushing a `v*` tag runs `.github/workflows/release.yml`. It builds the app, signs it with Developer ID, notarizes it, and attaches the disk image to a GitHub release. The workflow needs these repository secrets, all from the `DEVELOPMENT_TEAM` in `project.yml`:

- `MACOS_CERT_P12`, `MACOS_CERT_PASSWORD`: the Developer ID Application certificate, a `.p12` in base64
- `NOTARY_KEY`, `NOTARY_KEY_ID`, `NOTARY_ISSUER`: an App Store Connect API key (`.p8` in base64)

To build the same thing locally, without notarization:

```bash
make app        # build/SCR01Tray.app
make dmg        # build/SCR01Tray.dmg (pip install dmgbuild)
```
