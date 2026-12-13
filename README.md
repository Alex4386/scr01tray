# SCR01 Tray

Native SwiftUI companion for the **Samsung Galaxy 5G Mobile Wi-Fi (SCR01)** admin interface at `https://192.168.1.1`.

Shows signal, data usage, battery, SIM and connected devices in the Mac menu bar and a dashboard window, and shows the Wi‑Fi as a QR code to join. The same target is set up for iOS / iPadOS later.

## Setup

1. Join the SCR01's Wi‑Fi.
2. Open **Settings** and enter the admin password you use on the SCR01's web page. It is kept in the Keychain.

Signal and data usage show without the password. Battery, SIM, connected devices and Wi‑Fi sharing need it.

On macOS, **Settings › Notifications** picks what you are told about: battery and charging, devices joining and leaving, the mobile network and signal, data usage, and text messages. Charging and messages need ADB or the companion.

## Open / build

Needs Xcode 26 and Go (`brew install go`). Xcode builds the Go core, `libscr01tray`, before the app.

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

## Go core

The SCR01's API, usage and signal rules live in Go, in one module at the repository root, so other clients can share them. Every app links it as `libscr01tray`: the Swift app through a C ABI (`cmd/libscr01tray/include/scr01tray.h`), the Android apps through JNI. Messages are defined in `proto/`.

```bash
make test       # go vet and go test
make proto      # after editing proto/: needs buf, protoc-gen-go, protoc-gen-go-grpc and protoc-gen-swift
```

## Companion

An optional app on the SCR01. It runs in the background and serves the SCR01's radio, battery and text messages over its Wi‑Fi, and a terminal. When KernelSU grants it root, the terminal is a root shell.

- The disk image build installs it over ADB: **Settings › ADB › Set Up**. It is also on F-Droid, in the repository at <https://fdroid.alex4386.me>, and attached to each release.
- Every Mac, iPhone and iPad signs in to it with the SCR01's admin password from **Settings › General**: no pairing. The companion app lists signed-in devices and signs them out.
- It starts by itself when the SCR01 turns on. After one restart confirms that, nothing needs ADB.
- **Settings › Companion › Update Companion…** installs a newer one: the one bundled with the app, or a release or pre-release from GitHub. Over ADB or with root it installs by itself; otherwise the SCR01 asks for a tap.
- Call audio (hearing and talking on the SCR01's calls from the Mac or iPhone) needs the companion with root.

### Calls

Calls on the SCR01 show on the Mac as a banner at the top right, and on iPhone and iPad as a card while the app is open.

- **Answer** shows only when this device can play the call's audio (the companion with root). It starts the audio here. Without it you can only decline.
- On the Mac, click the banner, then press Return to answer or Escape to decline. Typing elsewhere never answers.
- With notifications allowed, the call notification has Answer and Decline. On the Mac it is in **Settings › Notifications › Calls**. On iPhone and iPad, turn on **Show Incoming Calls in Notifications** in **Settings › Companion**; it works only while the app runs, as there is no CallKit.
- **Settings › Companion › Calls** has **Answer Automatically** (off by default) and its delay. The SCR01 answers only while a Mac, iPhone or iPad that can play call audio is connected, and that device takes the audio.

### Cellular network

**Settings › Companion › Cellular Network** shows what the SCR01 is on now (5G SA, 5G NSA, LTE, and VoLTE when it is registered) and sets the network mode. It needs the companion with root.

- **5G and LTE** is recommended.
- **LTE Only** keeps the SCR01 off 5G.
- **5G Only** asks first. On 5G only the SCR01 can't fall back to LTE, so calls can fail, and where there is no 5G there is no service, so no internet over its Wi‑Fi.

Calls placed on 5G SA drop on the SCR01's network, so by default it moves to LTE before dialing (the call shows "Switching to LTE…") and goes back to 5G SA after the call. Both are switches in **Settings › Companion › Calls**. The mode is never changed while a call rings or is up.

With ADB, **Screen…** shows and controls the SCR01's screen through [scrcpy](https://github.com/Genymobile/scrcpy) (`brew install scrcpy`).

```bash
make companion  # build/SCR01TrayCompanion.apk: needs Go, the Android SDK with NDK 30, and JDK 17+
```

Build the companion before the app: the disk image build bundles `build/SCR01TrayCompanion.apk` when it is there.

## Notes

- Talks to the SCR01 MHS API (`/_get/mhs`, `/_get/mhs/public`), not a WebView.
- Accepts the station’s self-signed HTTPS certificate only for the configured host, and only when it is a local network address.
- Polls every 5 seconds while the menu or the window is open, every 30 seconds otherwise. When no SCR01 answers, it slows down to once a minute.
- The SCR01 does not answer while its own screen is on. Lock it or let it turn off.
- Quitting signs out, so the SCR01's web page can be used right away.
- The SCR01's web API has no SMS. Messages come from the companion, or over ADB in the disk image build.

## Release

Build settings live in `project.yml`. Edit it there, not in Xcode, then run `xcodegen generate`.

Pushing a `v*` tag runs `.github/workflows/release.yml`. It builds the app, signs it with Developer ID, notarizes it, and attaches the disk image to a GitHub release, with the companion APK. A tag with a hyphen (`v0.2.0-beta.1`) makes a pre-release. The workflow needs these repository secrets:

- `MACOS_CERT_P12`, `MACOS_CERT_PASSWORD`: the Developer ID Application certificate of the `DEVELOPMENT_TEAM` in `project.yml`, a `.p12` in base64
- `NOTARY_KEY`, `NOTARY_KEY_ID`, `NOTARY_ISSUER`: an App Store Connect API key of that team (`.p8` in base64)
- `SCR01_ANDROID_KEYSTORE`, `SCR01_ANDROID_KEYSTORE_PASS`: the companion's signing key (alias `scr01tray`), a `.jks` in base64. Every release must use the same one, or it cannot update an installed companion.

The same tag uploads the iOS app and the Mac App Store build to TestFlight, with these:

- `APPLE_DISTRIBUTION_CERT_P12`, `APPLE_DISTRIBUTION_CERT_PASSWORD`: the Apple Distribution certificate, a `.p12` in base64
- `MAC_INSTALLER_CERT_P12`, `MAC_INSTALLER_CERT_PASSWORD`: the Mac Installer Distribution certificate, for the Mac App Store package
- `IOS_PROFILE`, `MAC_PROFILE`: the App Store provisioning profiles for `me.alex4386.utils.scr01tray`, in base64. They expire after a year; make new ones in the developer portal and replace these.

To build the same thing locally, without notarization:

```bash
make app        # build/SCR01Tray.app
make dmg        # build/SCR01Tray.dmg (pip install dmgbuild)
```
