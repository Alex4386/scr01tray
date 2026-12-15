# SCR01 Tray

Native SwiftUI companion for the **Samsung Galaxy 5G Mobile Wi-Fi (SCR01)** admin interface at `https://192.168.1.1`.

Shows signal, data usage, battery, SIM and connected devices in the Mac menu bar and a dashboard window, and shows the Wi‑Fi as a QR code to join. The same app runs on iPhone and iPad.

## Setup

1. Join the SCR01's Wi‑Fi.
2. Open **Settings** and enter the admin password you use on the SCR01's web page. It is kept in the Keychain.

Signal and data usage show without the password. Battery, SIM, connected devices and Wi‑Fi sharing need it.

The dashboard has tabs: Overview, Network, Usage, Devices, and Messages and Calls when the companion (or ADB) provides them. The Mac and iPad show them in a sidebar, the iPhone in a tab bar.

## Connection

**Settings › Connection** has two switches:

- **Local Network**, on by default: the app reads the SCR01's web page at the router address (`https://192.168.1.1` unless you change it), and the companion (if installed) on the same Wi‑Fi. It needs the admin password. You can list the SCR01's Wi‑Fi names under it.
- **Remote Companion App**: the app connects straight to the companion app on the SCR01, at an address and port (50551 by default), from anywhere that reaches it, for example over Tailscale. It needs the admin password (the Local Network one is used when it has none of its own) and a trusted certificate.

With both on, the app uses Local Network on the SCR01's Wi‑Fi and the companion anywhere else. It tells the SCR01's Wi‑Fi by its name when Location access is allowed and the names are listed; otherwise it checks the router address briefly, without the password. With both off, nothing connects.

Below them, **Advanced** lists the saved connections (more than one of each kind if you need it, in the order the app tries them) and **Connect Through**, which can name one instead of choosing automatically. On the Mac, select a connection in the list to edit it; the first Router and the first Companion connection are edited under their switch above. **Status** shows the connection in use, with **Disconnect** and **Connect**.

- Turning a connection off, or picking another in **Connect Through**, takes effect at once: nothing more is sent through the old one.
- After the Wi‑Fi or network changes, the app sends nothing to the router address until it has chosen again for the new network.
- If the Keychain doesn't take a password, the field says "Couldn't save to the Keychain" and keeps what you typed, so you can try again.

### Connecting from another network

1. In the companion app on the SCR01, turn on **Allow Remote Connections**. It is off by default.
2. In **Settings › Connection**, turn on **Remote Companion App**.
3. Enter the companion's address (a host name or IP address) and port, and the SCR01's admin password.
4. Compare the certificate shown with the one on the companion's screen, then choose **Trust**. A companion met on the SCR01's Wi‑Fi before is trusted already.

Through the companion alone the app never contacts the SCR01's web page or the router address, and does not use ADB. Wi‑Fi sharing, screen mirroring and Turn Off Screen are not available then.

**Allow Remote Connections** opens the companion on every network the SCR01 is on, the mobile network included. Anyone who can reach that address can try to sign in with the admin password, and a signed-in device can read and send texts and use the phone.

- Use a long admin password.
- Prefer a private network such as Tailscale. Leave the switch off if the SCR01 has a public address you don't need.
- Wrong passwords are slowed down per address, and for all addresses outside the SCR01's Wi‑Fi together.
- The companion app lists every signed-in device and marks remote ones. Sign out any you don't know, then change the admin password.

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
- Every Mac, iPhone and iPad signs in to it with the SCR01's admin password from **Settings › Connection**: no pairing. The companion app lists signed-in devices and signs them out.
- It starts by itself when the SCR01 turns on. After one restart confirms that, nothing needs ADB.
- **Settings › Companion › Update Companion…** installs a newer one: the one bundled with the app, or a release or pre-release from GitHub. Over ADB or with root it installs by itself; otherwise the SCR01 asks for a tap.
- Call audio (hearing and talking on the SCR01's calls from the Mac or iPhone) needs the companion with root.
- **Enable SMS** in **Settings › Companion › Text Messages** (off by default, needs root) turns on SMS on the SCR01 and makes the companion its SMS app. It restarts the SCR01's phone service once. Turn it off to undo. See [docs/text-messages.md](docs/text-messages.md).

### Messages

The **Messages** tab lists conversations, shows each as bubbles, and sends texts from the SCR01 (**New Message** for a new number). Sending and marking as read need a companion that serves text messages; with ADB alone, or an older companion, the tab is a read-only list.

To send and receive texts, the companion must be the SCR01's SMS app:

1. Install the companion and grant it root in KernelSU.
2. Turn on **Enable SMS** in **Settings › Companion › Text Messages**, or on the companion's screen.
3. Wait while no call is up. The SCR01's phone service restarts once, and hotspot data pauses for about 20 seconds.
4. When the companion's screen says it is the SMS app, send a test text.

Turning it off undoes each change. Details: [docs/text-messages.md](docs/text-messages.md).

MMS (pictures, group messages, subjects) also needs the companion as the SMS app:

- Received MMS download by themselves unless **Download MMS Automatically** is off in **Settings › Companion**; then each one shows a Download button. Either way the SCR01 answers the carrier's notification, as phones do.
- Photos are made smaller on the Mac or iPhone before sending to fit the carrier's limit (1 MB on LG U+). Up to 5 attachments and 20 recipients.
- If MMS does not work, **Set Up MMS APN** (off by default, needs root and Enable SMS) adds MMS to the SCR01's APN. Turning it off puts the APN back. The SCR01's internet may pause for a few seconds either way.

### Calls

Calls on the SCR01 show on the Mac as a banner at the top right. On iPhone and iPad they ring through CallKit, like phone calls.

- **Answer** shows only when this device can play the call's audio (the companion with root). It starts the audio here. Without it you can only decline.
- On the Mac, click the banner, then press Return to answer or Escape to decline. Typing elsewhere never answers.
- With notifications allowed, the Mac's call notification has Answer and Decline (**Settings › Notifications › Calls**).
- **Ring When SCR01 Tray Is Closed** (**Settings › Companion**, iPhone and iPad, off by default) rings even when the app is closed. The alert goes through the push relay and carries only a sealed copy of the call. It needs call audio on the SCR01, and the companion reachable: Remote Companion App, or the SCR01's Wi‑Fi. While the app is open with its call list live, the companion doesn't push, and the call rings once.
- Signing a device out on the companion's screen also stops its call alerts.
- Where CallKit is not available (mainland China), iPhone and iPad show a card and a notification while the app runs instead.
- **Settings › Companion › Calls** has **Answer Automatically** (off by default) and its delay. The SCR01 answers only while a Mac, iPhone or iPad that can play call audio is connected, and that device takes the audio.
- **VoLTE Calls** (**Settings › Companion › Calls** and the companion's screen, on by default, needs root) sets up VoLTE on the SCR01 and keeps it applied; turning it off stops keeping it without undoing anything. **IMS** shows whether the SCR01 is registered for VoLTE, and **Re-register** makes it register again while no call is up.

### SIP

**Settings › Companion › SIP** (off by default, needs the companion with root and call audio) lets softphones and PBXs on the SCR01's Wi‑Fi make and take calls through its SIM.

- Softphones register to the SCR01 with a username and password; or the SCR01 registers to a PBX as a trunk.
- Codecs, in the order offered: AMR-WB (the VoLTE call's own HD Voice codec, passed through unchanged), EVS (only when the call itself is EVS), Opus and G.722 (wideband, transcoded on the SCR01), then G.711. The order can be changed.
- One call at a time. Emergency, premium-rate and service numbers are refused; international calls only when allowed; 10 calls an hour by default.
- Anyone who signs in can make calls on your SIM's account, and SIP and its audio are not encrypted. Keep it on the Wi‑Fi, use a strong password, and turn on **Allow SIP from Anywhere** only with allowed sources set.

Details: [docs/ai/sip-trunk.md](docs/ai/sip-trunk.md).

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
- Needs iOS 18 or macOS 15.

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

The iOS app uses CallKit, which the App Store does not allow in mainland China: leave out the China mainland storefront in App Store Connect (Pricing and Availability).

To build the same thing locally, without notarization:

```bash
make app        # build/SCR01Tray.app
make dmg        # build/SCR01Tray.dmg (pip install dmgbuild)
```
