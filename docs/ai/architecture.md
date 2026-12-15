# Architecture

> This note may be out of date. The source comes first: read it before acting on anything here.

Written 2026-12-12, while moving the app's logic into Go. Updated 2026-12-15 (SIP section, then MMS and SIP review fixes, then VoLTE Calls and ReregisterIms); 2026-12-14 (connection modes, SMS, call push, review fixes; then saved connections, stream and dial locking, foreground clients; then stale-refresh guards and concurrent stream close).

## Layout

One Go module, `github.com/Alex4386/scr01tray`, at the repository root.
Clients are thin; the rules live in Go.

| Path | What it holds | Build tag |
|---|---|---|
| `proto/scr01/v1/` | Messages shared by every client and the companion | none |
| `proto/scr01v1/` | Generated Go code (`make proto`) | none |
| `internal/model/` | Usage periods and projection, signal bars, Wi‑Fi QR payload, addresses | none |
| `internal/mhs/` | The SCR01's web API: sessions, sign-in, the poll, merging replies | none |
| `internal/android/` | Parsers for dumpsys, getprop, `content query` and `adb devices` output | none |
| `internal/releases/` | The companion's GitHub releases: list and download | none |
| `internal/pair/` | Certificate fingerprint, session tokens, the client's pinned TLS config | none |
| `internal/companionclient/` | gRPC client for the companion | none |
| `internal/buildinfo/` | The version every build reports | none |
| `internal/core/` | Method table and streams: libscr01tray's one entry | none; methods by tag |
| `internal/core/client.go`, `companion.go`, `android.go` | A client's methods: web API, companion client, adb parsers, releases | `client` |
| `internal/core/host*.go` | The companion app's methods (`host.*`) and its questions to the app (`HostOp`) | `companion` |
| `internal/companion/` | gRPC server on the SCR01 | `companion` |
| `internal/companion/terminal.go` | PTY shell (`creack/pty`) | `terminal` |
| `internal/companion/root.go` | `su` detection at runtime; root shell | `root` |
| `internal/companion/callaudio*.go`, `voicesetup.go`, `imsreregister.go` | Call audio engine, the `CallAudio` RPC, voice setup, `ReregisterIms` | `companion` |
| `internal/voice/` | Call audio logic: RTP, AMR-WB framing, jitter buffer, mixer, mode choice, pacing, setup commands | none |
| `internal/rtprelay/` | The voice helper's pipe protocol; the helper itself (`serve_linux.go`, `guard_linux.go`) | none; helper `linux` |
| `cmd/libscr01tray/` | The library every app links: C ABI (`main.go`), JNI (`jni.go`) | as built |
| `android/buildSrc/` | What the apps' Gradle builds share: version codes, building `libscr01tray.so` with an app's tags | n/a |
| `android/core/` | Shared Kotlin: `Libscr01tray` (JNI), `Scr01` (typed calls), protobuf-lite messages, `Readings` | n/a |
| `android/companion/` | The companion app: foreground service, SMS, Start at Boot, signed-in devices, updates | n/a |
| `SCR01Tray/` | SwiftUI app: UI, Keychain, notifications, Wi‑Fi name, adb runner | n/a |
| `SCR01Tray/Generated/` | Generated Swift messages (`make proto`) | n/a |

## Tiers

What the app can do depends on what is on the SCR01:

Three things combine: ADB (disk image build only), the companion, and root (su through the companion, or over ADB).
`AccessTier` in `SCR01Tray/ADB/AccessTier.swift` holds them and what they open.

| ADB | Companion | Root | Opens | Suggests |
|---|---|---|---|---|
| none | no | no | The web API: signal, usage, battery, SIM, devices (`internal/mhs`) | Setting up ADB (disk image build) |
| USB | no | no | Radio details, messages, readings while the screen is on, `adb shell`, the screen through scrcpy | ADB over Wi‑Fi, or the companion |
| Wi‑Fi | no | no | Same | The companion |
| any | yes | no | Same, over the companion: also on iOS and the App Store build | Start at Boot, then one restart to check it |
| any | yes | yes | Everything, a root shell included | Same |
| USB or Wi‑Fi | no | yes | Everything over ADB: `adb shell -t su` | The companion |

When su works over ADB but not for the companion, the app tells the user to allow the companion in KernelSU.
The terminal opens a root route first (companion, then ADB), else the companion, else `adb shell` (`ADBMonitor.shellRoute`).

Root is granted per app in KernelSU Next › Superuser. Root over ADB needs the Shell app allowed there.
The companion's own screen (`MainActivity`) shows whether it has root, and opens KernelSU Manager to grant it.
The Mac shows the tier in Settings › ADB › Companion (`AccessTier` in `SCR01Tray/ADB/AccessTier.swift`).
On the ADB tier the dashboard shows a card that opens the setup assistant at the companion or Wi‑Fi step.

## The companion

- One Android app (`make companion`). A foreground service keeps the server running in the background; it starts again at boot and after an update.
- Without root it still works. When KernelSU grants the app su, it adds a root shell, and later root-only features.
  `Capabilities.root` says whether `su` works now, not only whether the build could use it.
- Listens on the SCR01's private IPv4 addresses on non-modem interfaces (`listen.go`), port 50551.
- With "Allow remote connections" (`HostStartRequest.allow_remote`, off by default) it listens on `[::]:50551` instead (IPv4 and IPv6; `0.0.0.0` when the kernel has no IPv6). The companion's screen then lists every non-loopback, non-link-local address. `FirewallCommands` accepts the port on every interface, and takes those rules out again when the switch goes off.
- TLS 1.3 with its own certificate, made on first start and kept in its data directory.
- Every call needs `authorization: Bearer <token>`.

Status comes from the same shell commands a Mac runs over ADB.
The app can run `dumpsys` because pairing grants it `android.permission.DUMP` with `pm grant`.
An app cannot run `content query`, so Kotlin reads SMS through ContentResolver and adds rows to a Go `MessageList`.
That SELinux lets an untrusted app run `dumpsys battery` and `dumpsys telephony.registry` is not checked on a device yet.

### Signing in

There is no pairing. A client signs in with the SCR01's admin password, the one its web page asks for and the app already keeps for the web API.

1. `SignIn(password, client_name)` is the only call without a session.
2. The companion checks the password by signing in to the SCR01's own web page (`mhs.CheckPassword`), at the address the client reached it on, and signs out again.
3. It answers a session: random, in memory, dropped after a day unused or when the companion restarts. Clients sign in again by themselves (`companionclient.Conn`).
4. Many clients can be signed in at once (up to 32). The companion app lists them, and signs out one or all. A signed-out client signs in again with the password; to keep one out, change the password.
   Signing out also removes the push targets that session registered (`sessions.bindPush`, unless another open session registered the same client). Idle expiry keeps them: an iPhone that rings only through pushes may not open a session for days.

- When the screen is on, the web page refuses sign-in (400.002). The companion then accepts the last password the page did accept: it keeps an HMAC of it (`password.mac`, key in `password.key`).
- Wrong passwords are limited per source (`limit.go`, the `Limiter` outlives server restarts):
  - Source: an IPv4 address, or an IPv6 /64.
  - 5 free tries, then 1 min, doubling up to 15 min. A success clears it; an hour without a try forgets it.
  - Wi‑Fi or remote is decided by where the connection arrived (`wifiPeer` in `listen.go`): Wi‑Fi only when it came in at one of the LAN addresses (`listenAddresses`: private IPv4 on a non-modem, non-VPN interface, and 192.168.1.1) from a private IPv4 in the /24 of one of them, or loopback to loopback, or IPv6 link-local on a non-modem interface. A VPN on 10/8 (WireGuard, ZeroTier) or the carrier's CGNAT is remote. /24 because SIOCGIFCONF gives no masks.
  - Remote sources share a ceiling of 20 failures in 10 minutes; Wi‑Fi sources share their own, 10 in 10 minutes, so many hotspot addresses don't each get their tries. Neither ceiling holds the other side.
  - A held-back sign-in is RESOURCE_EXHAUSTED with `RetryInfo`; clients get `ERROR_KIND_SIGN_IN_LIMITED` and `retry_after_ms`.
  - Guesses while the screen is on (checked against the remembered password) count too. The log names no address.
- Sessions say whether they came from a remote source (`HostSession.remote`), by the same `wifiPeer`.
- The certificate is pinned on the first connection (`pair.ClientTLS`). A different one later is refused; Settings › Companion has Trust Again, for after a reinstall.

### Companion connections (client side)

- `internal/core/companion.go` keeps one `companionclient.Conn` per address, reused while the password and pin match (`reusable`).
- The global `connections` lock is never held across a dial or a `Close`: a dial for an address is registered in `connections.dialing`, runs outside the lock, and later calls for that address wait for it, then reuse or replace its connection. Other addresses never wait. (`Dial` itself does no I/O; the first RPC connects.)
- `Conn.signIn` has one sign-in in flight per connection. Calls that arrive meanwhile wait and share its answer; if the leader's own context ended, one of them signs in again. Without this, parallel first calls each sent `SignIn` and the companion's limiter answered the second with RESOURCE_EXHAUSTED ("Too many sign-in attempts").
- A call refused with Unauthenticated (the companion restarted) forgets only the session it sent (compare-and-clear, the session rides in the call's context to `sessionCredentials`), so two such calls sign in once more, not twice.

### Installing (disk image build)

1. `adb install -r -g` the APK bundled in the app (`-g` grants READ_SMS).
2. `pm grant <package> android.permission.DUMP`, and `cmd deviceidle whitelist +<package>` so Doze does not stop it.
3. `am start-foreground-service` its service. After that it starts by itself at boot.

### Start at Boot

On by default; the companion's screen turns it off, which also disables the boot receiver.
When the service starts from `BOOT_COMPLETED` and serves, the app records it (`bootVerified`) and reports it in `Capabilities`.
After that the SCR01 needs nothing from ADB.

### Updating the companion

The update sheet (Settings › Companion › Update Companion…) asks first where the APK comes from:

- **Bundled**: the disk image build carries `SCR01TrayCompanion.apk` and its `.version`.
- **GitHub**: `internal/releases` lists the repository's releases that carry `scr01tray-companion-<tag>.apk`, pre-releases on request, and downloads one. It checks the asset's SHA-256 from GitHub, and fetches only from GitHub.

Then it installs the first way that works (`ADBMonitor.updateCompanion`):

1. ADB: `adb install`, silent.
2. The companion with root: `InstallUpdate` uploads the APK; the companion runs `pm install` through su and comes back through `MY_PACKAGE_REPLACED`.
3. The companion without root: the same upload; Android's installer shows on the SCR01's screen for a tap (`UpdateReceiver`). It opens by itself because installing over ADB allowed `SYSTEM_ALERT_WINDOW`; otherwise a notification opens it.

Every release must be signed with the same key, or Android refuses the update. `release.yml` signs with `SCR01_ANDROID_KEYSTORE` (alias `scr01tray`).
Without it, the APK is signed with a throwaway debug key, bundled in the disk image only, and not attached to the release.

### Releases and F-Droid

- A release carries the companion as `scr01tray-companion-<tag>.apk`.
- SCR01 Tray finds it there by that name (`internal/releases`).
- Alex4386/fdroid-repo takes the same file into https://fdroid.alex4386.me within the hour (its `APPS` list), with the store listing in `android/companion/fastlane` at that tag.
- F-Droid, GitHub and SCR01 Tray all hand out the same APK, signed with the same key, so each can update what another installed.

### Versions

`VERSION` is the project's version.

- Gradle reads it (`buildSrc`'s `scr01Version`); the release workflow passes the tag's as `-Pscr01.version`.
- Version codes follow inaba's: `((major * 100 + minor) * 100 + patch) * 1000 + stage * 100 + n`, stages dev 0, alpha 1, beta 2, rc 3, release 9. 0.1.0 is 100900.
- The store listing's changelog for a release is `changelogs/<version code>.txt`.
- The Go library reports it (`internal/buildinfo`, set with `-ldflags -X`).
- A tag `v1.2.3-beta.1` makes a pre-release. `model.Newer` orders versions as semver does; a pre-release comes before its release.

## How Android calls Go

- Each app builds `libscr01tray.so` itself, with its own build tags, through `buildSrc`'s `libscr01tray(...)`: `go build -buildmode=c-shared` with the NDK's clang, one per ABI, before the app builds.
  - The companion: `companion,terminal,root`, arm64 only.
  - A client app: `client`, every ABI.
- `android/core` is shared by the apps:
  - `Libscr01tray`: the JNI functions (`cmd/libscr01tray/jni.go`).
    `call`, `openStream`, `streamSend` and `streamClose` match the C ABI. `setHost` gives the library a `Host`.
  - `Scr01`: typed calls and streams over them, with the protobuf-lite classes generated at build time from `proto/` (`android/core/src/main/proto` links there).
  - `Readings`: an `AndroidStatus` as labelled lines.
- `Host.handle(op, request)` answers what the library asks the app (`host.proto`'s `HostOp`): SMS, the boot settings, Android's installer.
  Go calls it, and stream sinks, from its own threads. The C side attaches the thread to the JVM for each call and detaches it after.
- `jni.go` builds for Android, or with `-tags jni` for a desktop JVM, which is how it can be checked without a device.

## How the Swift app calls Go

- `scripts/build-core.sh` runs before Xcode compiles.
  It builds `build/core/<platform>/libscr01tray.a` with `-buildmode=c-archive -tags client`, one slice per arch, joined with `lipo`.
- `cmd/libscr01tray/include/module.modulemap` makes the header importable as `SCR01TrayCore`, and links the library.
- `SCR01Tray/Core/Core.swift` encodes a request message, calls `scr01_call`, and decodes `CallResult`.
  - Calls that may touch the network run in a detached task: `scr01_call` blocks.
  - `address.normalize` has no network, so it runs on the caller's thread.

The C ABI is `scr01_call`, `scr01_free`, and three for streams: `scr01_stream_open`, `scr01_stream_send`, `scr01_stream_close`.
New features are new methods and messages, not new C functions.

- A stream's callback runs on a Go thread with an encoded `StreamEvent`.
  `SCR01Tray/Core/CoreStream.swift` turns it into an `AsyncStream`.
- After `scr01_stream_close` returns, the callback is not called again.
  That is when Swift releases the callback's context.

### Streams (`internal/core/stream.go`)

- Two locks per stream. `mu` guards `closed` and the input channel and is never held during a callback, so `Send` never waits for a slow callback (terminal keys and call audio go out from the main thread). `deliverMu` runs one callback at a time.
- `Close` is safe from any goroutine and from the stream's own callback:
  - From another goroutine it sets `gone`, then waits for a callback in progress (an empty `deliverMu` section). No callback runs after it returns.
  - From inside the callback it returns at once with `reentrant = true`: that callback is the last (`gone` stops the rest), and the caller must not free what the callback uses until it returns. It tells the two apart by goroutine id (`goid.go`, from `runtime.Stack`): a cgo callback runs on the goroutine that made the C call.
  - A callback must never wait for another thread that calls `Close` on the same stream: `Close` waits for the callback.
  - Every caller waits, not just the first: the stream leaves `open.byID` only after the `deliverMu` wait. A second `Close` of the same id from another thread finds it and waits too, so the JNI wrapper never releases a sink's global reference while its callback runs (`TestConcurrentClosesBothWait`).
- Swift still closes from a background queue (`CoreStream.close`). JNI (`cmd/libscr01tray/jni.go`): Kotlin may close from inside `onEvent`; then the sink's global reference is released right after that `onEvent` returns, not inside it.
- Before this, `event` held `mu` across the callback and `Close` took `mu`: a close from the callback deadlocked that goroutine, and every later `Send`/`Close` on the stream waited for ever (the main-thread hang).

## Where state lives

- The Go core holds one HTTP session per base URL (`mhs.Sessions`): cookie jar and CSRF token.
- The Swift store holds the last `DeviceStatus` and passes it back as `previous` on each fetch.
  `mhs.Combine` uses it to keep parts this poll did not read (info read every 12th poll, usage when a reply drops it, the detailed reading while the screen is on).
- The store still decides polling rates, the Wi‑Fi allowlist, notifications and the ADB fill-in.

## Data sources in the Swift app

`ADBMonitor` holds radio, battery, SIM and messages. It reads them from:

1. The companion, when paired: any build.
2. ADB, when the companion is not paired or does not answer: disk image build only.

Both go through `internal/android`'s parsers, so the Swift app has none of its own.

### Choosing the connection

Settings › Connection keeps a list of saved connections (`SavedConnection` in `core.proto`, stored by the app as `ConnectionSettings` in UserDefaults `connections.v1`; passwords in the Keychain). The app side is in `docs/ai/connections.md`. Go has the rules, with no network:

- `connection.choose` (`model.ChooseConnection`, `internal/model/connection.go`): which entry to use now, from the list, the Wi‑Fi state (`readable`, `ssid`, `local_link`), probe outcomes, Disconnect, and the connection in use. In order: Disconnect; Connect Through's entry (a router only when not elsewhere); a router on one of its Wi‑Fi names; the live router in use; then, with no companion entry, a router without names (any network) or one a probe found; with one, a router a probe found, else the first companion. Unprobed router candidates come back as `NEEDS_PROBE` with `probe_ids`.
  - "Elsewhere": on cellular only (no local link), or a readable Wi‑Fi name not in the entry's list. Nothing is probed or polled at a router address then.
  - With no usable router (Remote Companion App only), no probe is ever asked for.
- `connection.normalize`: ids, default names ("Local Network", "Remote Companion", numbered), normalized addresses (invalid ones kept as typed and listed), Wi‑Fi names trimmed and NFC, Connect Through cleared when its entry is gone.
- `connection.migrate`: the previous build's UserDefaults (`connectionMode`, `hostAddress`, `wifiWhitelist`, `companionUsesGateway`, `remoteCompanionAddress`, `companionPins`) as a router entry and, when set, a companion entry; the one the old mode used is on.
- `connection.probe` (network, 1.5 s): a TLS handshake with the companion port when a certificate is pinned, and one request to the page's public endpoint (`mhs.Identify`). No password. A companion with another certificate means not ours, whatever the page says.
- `address.companion` takes a default port (`NormalizeCompanionAddressRequest.port`).

Remote mode itself works as before: only the companion's gRPC, `require_pin` always set, no `mhs.*` call, `mhs.drop` (no request) when leaving a router.

App-side guards (Swift; details in `connections.md`):

- `ADBMonitor` bumps `connectionGeneration` in `connectionChanged()`. `refresh()` captures it with the active id and `ConnectionStore.networkGeneration`; after every await (capabilities, status, messages, Local Network check, gateway attempt, ADB) an answer for a connection no longer in use, or for a router after a network change, changes nothing. A retry asked for during a refresh is kept by the poll loop.
- `DeviceStore` drops a page fetch in flight when a network change unsettles the router (`onUnsettled`), and checks `isSettled` and `networkGeneration` again after the fetch. `markLive()` is ignored while unsettled.
- Switching off the entry in use, or changing which entries are on or Connect Through, stops using it at once (`setActive(nil)`) and chooses with no debounce.

## Live readings from the companion

- The app opens `companion.watchStatus` and `companion.watchMessages` after a poll reaches the companion.
  While they are open, the 15-second poll only checks the capabilities.
- On the SCR01, `ChangeListener` (Kotlin) listens for Android's own events:
  the signal, service and data connection (PhoneStateListener), the battery and power broadcasts, and the SMS provider.
  Each calls `host.changed`, which wakes the streams.
- A woken stream waits `settle` (300 ms) for a burst to end, reads once, and sends only what changed.
  Without events, the streams still read every 5 s (status) and 10 s (messages).
- When a stream ends (the companion restarted, Wi‑Fi dropped), the next poll opens both again.
- `WatchDevice`: the companion reads the SCR01's own web page on the device (`mhs`, the same client the apps use) every second, or at once when Android sees the signal move.
  One loop serves every watcher, runs only while one watches, and signs out of the page when the last one leaves.
  It signs in with the admin password the page last accepted at a client's sign-in, kept in memory only.
- `compose` (companion): each part from the page when it gave it this read, and from Android otherwise.
  So the page's refusals (screen on, sign-in) do not reach clients that have the companion.
  - Signal, service, 5G or LTE: `RadioMetrics` (Android's level x 25, and ServiceState).
  - Battery, SIM, carrier: `dumpsys battery`, `gsm.sim.state`.
  - Clients: `dumpsys network_stack` leases (DUMP), and with root `ip neigh`, which says who is there now.
    Without root the list is the unexpired leases, so a device that left can stay listed until its lease ends.
  - Data usage: `NetworkStatsManager` (GET_USAGE_STATS app op, set at ADB install or by su), for the page's last cycle, with its last limits; GB of 1024³ bytes.
  - With root, the app grants these to itself (`selfGrant`), at start and whenever su starts working (`OnRootGranted`).
- Root through KernelSU: there is no su file. An exec of exactly `/system/bin/su` from an allowed app becomes `/system/bin/sh` as root, with the app's environment.
  So `probeRoot` runs `/system/bin/su` by path, and every shell gets Android's PATH (`shellEnv`): the app process has none, and the root sh then found no `id`.
- Listening: Android 11 refuses apps the netlink request behind `net.Interfaces` (RTM_GETLINK), which left the server with no listener.
  `lanAddresses` falls back to the SIOCGIFCONF ioctl (`ifconf_linux.go`). The companion screen shows where it listens (`HostStateResponse.addresses`).
- The SCR01 drops incoming traffic to ports it does not serve (seen from a client: 443 answers, 50551 and ping time out).
  With root, `selfGrant` inserts an iptables ACCEPT for the companion's port on each listening address, and takes it off Doze. Without root nothing can open that port.
- Reprobe Root: `GetCapabilities` with `recheck_root` asks su again; `Capabilities.root_detail` carries su's answer.
- The SCR01's web UI (`com.samsung.android.mhswebui`) listens on 8080/8443. Samsung's DNAT forwards only 192.168.1.1:80/443 from swlan0 to the Wi‑Fi address's 8080/8443.
  So clients use 1.1 for the page, while the SCR01's real address can be another (192.168.86.1 here). The companion, on the device, reads the page at 127.0.0.1:8443 first (`pageBases`).
- Installing over ADB: Android kills the app when REQUEST_INSTALL_PACKAGES changes, and drops the restart after an update. The install sets that app op only when not allowed yet, then starts the service, which takes starts from DUMP holders (adb's shell).
- macOS Local Network privacy holds back the Go core's sockets to the local subnet without asking; `LocalNetwork.access` connects through Network.framework first, which asks, and reports a denial.
- The companion also listens on 192.168.1.1 (`scr01Address`), whatever the interfaces say, and skips it where the device lacks it.
- Clients can reach the companion at the current network's gateway instead of the SCR01's address (`ADBMonitor.usesGateway`, from `NWPath.gateways`). The password is still looked up by the SCR01's address; the certificate pin is kept per address reached.
  - The lease and neighbour formats come from AOSP and have not been seen on an SCR01 yet.
- While `companion.watchDevice` delivers, `DeviceStore` takes its readings (`applyFromCompanion`), stops polling the page itself and signs out its own page session.
  When the stream ends, it polls the page again.

## Readings without a sign-in

- `mhs.Combine`: when sign-in fails (the SCR01's screen is on, no or wrong password), whatever the poll read goes over the last signed-in reading.
  Only what it did not read is carried over.
- `details_read_at` says when the signed-in parts were last read; `signal_current` says the signal is this poll's.

## Notifications

macOS only: iOS stops polling in the background, so it could not notify in time.

- The rules are in Go: `model.Alerts`, called as `alerts.check`.
  It takes the last reading, this one, the settings, and a small state (low battery told, signal poor) that the app keeps and sends back.
- A reading is the web API's `DeviceStatus` and, from ADB or the companion, the `Battery`: only these say whether it is charging.
  Without them, Fully Charged comes at 100%.
- Low battery is told once on the way down, not while charging. It is told again only after charging, or after rising 5 points past the threshold.
- The signal is poor at one bar or none, and good again at three.
- `Notifier.change(for:)` words an alert. Alerts with the same `group` replace each other.
- New text messages are told by `ADBMonitor`, from ADB or the companion.

## Screen control

| Tier | How |
|---|---|
| ADB, no companion | scrcpy (`brew install scrcpy`), in its own window: `ADBMonitor.mirrorScreen` |
| Companion, no root | Planned: MediaProjection for the picture, an accessibility service for taps and keys |
| Companion with root | Planned: `screenrecord` and `input` through su |

## Calls

- The SCR01 has a phone stack (Telecom, a SIM phone account) but no sound card (`/proc/asound/cards`: none). With root, the companion takes the call's RTP itself and streams it to clients (see Call audio). Without root, calls are alerts and control only.
- The app's `ChangeListener` reports the call state and number (number needs READ_CALL_LOG) through `host.call`; the server keeps it (`callHub`) and serves `WatchCalls`, `EndCall`, `PlaceCall`. Numbers are formatted in Go (`model.FormatPhoneNumber`, `Call.display_number`).
- Answering, declining and dialing go through the app's TelecomManager (`HOST_OP_ANSWER_CALL`, `HOST_OP_END_CALL`, `HOST_OP_PLACE_CALL`). Permissions come with `adb install -g`, from root (`selfGrant`), or the app asks on a by-hand install.
- macOS: `CallBannerController`, a non-activating panel at the top right on every Space, rings with a system sound. iOS: CallKit (`PhoneCalls`) rings, answers, mutes and dials; `CallCard` over the dashboard shows the call and hides Answer/Decline while CallKit holds it. Caller names come from the device's Contacts.
- iOS call push: with "Ring When SCR01 Tray Is Closed", the companion sends a sealed VoIP push through the inaba push relay when a call rings, so CallKit rings with the app closed. CallKit owns the audio session: `CallAudio` starts its engine only after `provider(_:didActivate:)`. See `call-push.md`.
- Debug builds (iOS): `-SimulateCallPush` hands a sealed push to the PushKit path.
- Debug builds: launch with `-SimulateCall` to see the banner.
- Answering from a notification: a ringing call posts a notification in category `incoming-call` (Answer, Decline) when this device can play the call's audio (`Call.call_audio`), else `incoming-call-decline` (Decline only). The actions call `ADBMonitor.requestAnswer()`/`requestEnd()` without opening a window. macOS: only when notifications are allowed; the banner stays. iOS: a fallback only where CallKit is not available (mainland China), and only while the app runs.
- The Mac banner answers with Return and declines with Escape, once it has been clicked: it never takes the keyboard when it appears, so a Return typed elsewhere can't answer.
- `Call.call_audio`: the companion carries this call's audio (armed when it began). Clients hide Answer without it.
- Audio at answer: the client opens `CallAudio` right after `AnswerCall` returns. The companion holds a stream that joins while the call rings until media starts (up to 60 s), and reads and drops its microphone PCM meanwhile, so nothing stale is queued and a client that leaves is noticed.
- Auto-answer (`CallPolicy.auto_answer`, off by default, `auto_answer_after_ms` default 3000, 0-30000):
  - Armed when an incoming call rings from idle (never during call waiting: answering would hold the current call), a `WatchCalls` stream with `call_audio` is open, and call audio is armed.
  - The call is sent with `auto_answer_at_ms` and `auto_answer_client`, the longest-connected audio watcher's `client_id`. That client joins `CallAudio` while the call rings.
  - At the answer time the companion checks it all again and also needs a `CallAudio` join waiting for this call (it may still arrive for 3 s). A sleeping Mac or a suspended iOS app keeps its watcher for up to about 80 s, so the join is the proof that someone listens.
  - Otherwise it gives up and sends the call again with `auto_answer_at_ms` 0, and the joined client leaves. After an answer the time stays on the call while it still rings, so the client doesn't read it as given up. Code: `internal/companion/autoanswer.go`.
  - The client id is a UUID in UserDefaults (`companionClientID`). A change to whether this device plays call audio reopens `WatchCalls` at once, or after the current call ends while this device has joined its audio (an iOS app sent to the background while a call rings stops being picked). A dropped stream keeps the auto-answer join until the call is back: it is left if the companion no longer picks this device.
- The call policy is kept in `<data_dir>/call-policy.pb` (`PolicyStore`, `callpolicy.go`), made once per process like the call audio engine. `GetCallPolicy`/`SetCallPolicy`; `Capabilities.call_policy` says they are served.
- Dialing: Android may accept a call from a background app that is not the dialer and drop it without a word. The app starts ACTION_CALL itself (allowed from the background with "display over other apps"), and `PlaceCall` waits up to 5 s for the call to show as active, then dials with `am start` as root, then reports that the SCR01 didn't start the call.
- Key tones: `DTMFTones` (ITU-T Q.23 pairs, 150 ms, rendered once per key) through AVAudioEngine, paused 2 s after the last tone so the output does not stay open. Keys act on touch-down; only 0 has a hold action (+).
- Recents: `ListCalls` reads Android's call log (READ_CALL_LOG). The Mac's Call window is laid out like the Phone app: recents on the left, a keypad on the right.

## Call audio

Two-way audio of the SCR01's VoLTE calls, with root only. Written 2026-12-13. An outgoing call with two-way audio was verified on the device that day; answering an incoming call with audio was not yet.

### Root steps it depends on

- VoLTE registration: Android voice capable (the voice overlay), and Samsung IMS's `imsswitch` fix plus reload. The test script's steps are `build/voice-apply/serve/scr01voice.sh` (`swon`, `swkick`, `useims`).
- `persist.ril.ims.sipserverDebug=true`, in memory only: `resetprop -n` (KernelSU's `/data/adb/ksu/bin/resetprop`; Magisk's on PATH). `setprop` and `resetprop` without `-n` are refused.
  - Set before a call starts, kept through hangup, never changed during a call.
  - With it, libsec-ims answers the modem's media IPC itself ("Fake OK for sipsserver"), so the modem never takes the RTP and it reaches Android.
- All of it resets at boot; the companion applies it again.

### Data path

- Downlink: the IMS PDN's interface (`rmnet*`, `ccmni*`), UDP 1230-1240 -> the voice helper (drops RTCP) -> `p` frames -> `internal/voice.Session`: RTP parse, AMR-WB (RFC 4867), jitter buffer (60 ms, started by time) -> every 20 ms a speech frame to the app's MediaCodec decoder -> 16 kHz PCM16 to each `CallAudio` listener.
- The jitter buffer starts over after 5 late packets in a row (a lasting delay rise, or clock drift), and after a jump of more than 1 s.
- Payload format: each SSRC's first packet that parses exactly fixes it, octet-aligned first, then bandwidth-efficient (`voice.ParsePayload`). The uplink and the helper's keepalive follow it (`KeepaliveSetter`). 25 packets in a row in no known format set the status detail "This call uses a codec SCR01 Tray can't play yet".
- SID and NO_DATA frames become 640 zero bytes in Go; MediaCodec only sees speech (FT 0-8). A lost frame is silence, not concealed.
- Uplink: each client's PCM -> its mixer FIFO (2 frames prefill, 6 at most) -> saturating mix -> MediaCodec encoder -> one frame (CMR 15, in the stream's format) per `u` frame -> the helper's queue.
- Uplink mode starts at 2 (12.65 kbit/s). It follows an explicit CMR, or a downlink mode held for 50 speech frames (`ModeChooser`).
- Codecs run only while a client listens. They are the app's, through `HOST_OP_CODEC_OPEN`, `_PROCESS` and `_CLOSE` (`hostCodecs` in `internal/core/host.go`).

### The voice helper

- `libscr01pty.so voice` (cmd/scr01pty), run under su once per companion run (`voicehelper_root.go`). Pipes only; closing its stdin is the only control, as the app cannot signal a root process.
- Frames: `[kind][port u16][len u16][payload]`, payload at most 2048 bytes (`internal/rtprelay`).
  - To the helper: `k` keepalive, `u` uplink, `m` media on, `x` media off, `a` arm, `d` disarm.
  - From it: `h` hello (`armed`, `resetprop`, `escaped`, `ims`), `p` RTP, `s` property state, `i` new Samsung IMS pid, `e` error (errno names only, never an address), `t` stats while media is on (at 1, 2, 3, 5, 10 s, then every 10 s: sockets bound, packets per port each way, UDP NoPorts, modem interfaces' rx; no addresses).
- Media on: it binds 1230-1240 on every UP `rmnet*`/`ccmni*` interface (`SO_BINDTODEVICE`, `[::]`, dual stack) and rescans every second.
- Its own 20 ms clock sends one RTP packet per port that had downlink in the last 10 s: the queued payload, else the keepalive, else NO_DATA (`voice.Pacer`).
  - The uplink must never stop: without it the network ends the call after about 10 s (BYE, no_rtp).
  - RTP: PT from the port's first downlink packet (a later DTMF packet does not change it), own SSRC per port, seq +1 and ts +320 per tick, marker on the first. Sent back to the downlink's source (symmetric RTP). No RTCP.
- The keepalive is encoded silence from the codec self-test, always mode 2, octet-aligned between calls and repacked once a session knows the stream's format. If the network's mode-set leaves out mode 2, this is wrong.
- Arm and disarm are numbered in the read loop as they arrive; only the latest one acts.
- The property guard:
  - `persist.ril.ims.sipserverDebug=true`, set in memory with `resetprop -n`, makes Samsung IMS fake the modem's media setup, so RTP reaches Android.
  - The helper arms it only after its own idle check (`mCallState` from `dumpsys telephony.registry`), and disarms only once idle. It never changes during a call.
  - If its stdin ends (the companion died), it keeps any call alive with the keepalive, disarms once idle, and exits.
  - One helper at a time: a pidfile in `/data/adb/scr01_voice`. A new helper SIGTERMs the old one, which exits without disarming.
  - It calls `setsid` and moves itself to the root cgroups (`/acct`, `/sys/fs/cgroup`): KernelSU's su runs it as the app's child, and Android kills an app's whole cgroup.

### Voice setup

- `voiceSetup` (`internal/companion/voicesetup.go`), with the commands in `internal/voice/setup.go`. Each step is idempotent and checks for idle first.
  1. If Android is not voice capable: bind the voice overlay over the Cinnamon accent overlay, enable it, restart the phone process (see Voice on the SCR01).
  2. If Samsung IMS's `enableIms` or `enableServiceVolte` is false: rewrite `imsswitch_0.xml` in its mount namespace, restart it, then apply with a `content update` (kick).
     The fix exits 3 and kills nothing when the file has no `value="false"` to change. It restarts IMS once per IMS process (`fixedIMSPid`): if the process it started still has VoLTE off, setup says "Samsung IMS has VoLTE turned off" until something else restarts IMS.
- It runs while idle: 5 s after the engine starts, every 60 s, after a call ends, when root is granted, and when the helper reports a new IMS pid (kick only).
- Then the codec self-test (once per helper), the keepalive, and arm.

### VoLTE Calls and Re-register

- `CallPolicy.volte_setup` (`optional`; unset means on, so older installs keep the setup). `netmode.VoLTESetup` reads it; `AudioConfig.VoLTESetup` gives it to the engine.
- Off: each pass only runs `voiceSetup.check` (the probe, read only): no overlay, no IMS switch writes, no persist steps, no kicks. Nothing is undone. The detail starts "VoLTE Calls is off". Call audio still arms when the probe says the setup is there. Enable SMS's steps (`Messaging.AfterSetup`) still run and can kick or restart Samsung IMS; the setting's text says so.
- Turned on: the policy store's hook (`internal/core/host.go`) calls `CallAudio.PolicyChanged`, which wakes a pass at once; `voiceSetup.resume` makes it check persist and kick IMS again.
- `ReregisterIms` (`internal/companion/imsreregister.go`, root only):
  1. The setup's kick, then up to 20 s for IMS to register.
  2. Then `voice.IMSRestartCommand`: kills `com.sec.imsservice` by pid after checking `/proc/<pid>/cmdline`. It is persistent and Android starts it again. A new IMS is kicked once; up to 40 s.
  3. Only with `restart_phone`: `voice.PhoneRestartCommand` (com.android.phone), up to 40 s.
  - Never system_server, zygote or anything that restarts Android: a soft reboot breaks the companion's root process.
  - Both kills run inside `netmode.GuardedCommand` (every `mCallState=0` in the same root shell); `busy=1` stops it with "A call came in: stopped". VoLTE Calls and the call are checked again before each kill; turned off mid-run it stops ("VoLTE Calls was turned off: stopped").
  - Each restart (IMS, phone) happens at most once per 5 minutes (`restartCooldown`); within it Re-register only kicks and says so.
  - Waits are wall-clock and poll cheap reads (`pidof com.sec.imsservice`, `netmode.WaitCommand`). With up to 30 s waiting for the setup's slot, the whole stays under the 180 s client timeout.
  - FAILED_PRECONDITION during a call or ringing, without root, or with VoLTE Calls off. ABORTED while another runs. UNAVAILABLE when the setup's slot stays busy for 30 s.
  - It holds the same slot as the setup pass and Enable SMS's steps (`CallAudio.setupLock`), so none of them run together.
  - The answer has the `CellularNetwork` after it (Network's cache dropped), `registered`, `detail`, `restarted_ims`, `restarted_phone`, and `can_restart_phone` (Samsung IMS was restarted, now or within the cooldown, and IMS is still not registered).
- `CellularNetwork.ims_known`: whether `ims_registered` was read. False shows "Unknown", not "Not registered".
- `Capabilities.ims_reregister` says both are served; `Capabilities.voice_setup_detail` is `CallAudio.VoiceSetup`'s detail when not done.
- Core: `companion.reregisterIms` (`CompanionCallRequest.restart_phone`, 180 s). Companion app: `host.voice` (`HostVoiceState`), `host.setCallPolicy`, `host.reregisterIms`; these return the status message alone (no "rpc error:" prefix).
- Apps: Settings › Companion › Calls, at the top when `ims_reregister`: the VoLTE Calls switch, IMS ("Registered · LTE", "Registered · 5G", "Not registered", "Unknown", with the setup detail), Re-register, and Restart Phone Service (confirmed) only when the answer has `can_restart_phone`. The Mac and iPhone keep the running state and last result on `ADBMonitor`. The companion's screen has the same under VoLTE Calls.

### The engine

- `companion.CallAudio`, made once at the first `host.start` with root support; it outlives server restarts. `host.stop` stops it and closes the helper's stdin.
- Core keeps the last call (`host.lastCall`) and seeds each new server and the engine with it, so a restart mid-call keeps clients' call.
- Call ACTIVE with the property armed: `m` and a session. Call IDLE: the session stops, `x`, listeners end OK. RINGING during an active call (call waiting) keeps the session.
- A call that became active while not armed has its media in the modem: no session, and joining says "Call audio starts with the next call".
- A session that fails mid-call leaves the call to the helper's keepalive; once idle, the engine disarms and sets up again.
- Join (`CallAudio` RPC): a running session; or, while the call rings or is active before media, waiting up to 60 s (it ends OK if the call ends first); or, with no call, waiting up to 10 s for one. Not ready or not armed: FAILED_PRECONDITION with the reason. `Waiting()` counts joins blocked on a ringing call (auto-answer). Each listener queues 10 events, dropping the oldest.
- `SetPreparing(true)` while an outgoing call waits for LTE: setup, kicks and arming wait, and a pass runs once it ends.
- A listener that joins just as the call ends gets the session's end at once.
- If the root check (`su -c id`, every 60 s) fails during a call, the helper is kept; it is closed on a later pass with no call.
- Readiness: `Capabilities.call_audio` and `call_audio_detail`, and the same in `HostStateResponse`: root, the helper running, setup done, codecs tested, armed.
  A failed arm stays as the reason until an arm works ("Needs KernelSU's or Magisk's resetprop", "Couldn't set up call audio: <errno>"). Settings › Companion shows it.
- The companion's `onDestroy` closes any codecs left open (`AudioCodecs.closeAll`).
- A pass that a call interrupts keeps the last pass's result, so a call that rings during setup is not taken for one without call audio. If `m` cannot be written, joins fail at once with "Couldn't start call audio".
- Logs: on Android the library's `log` goes to logcat, tag `SCR01Voice`, 7+ digit runs masked (`cmd/libscr01tray/log_android.go`). The engine logs call state changes, why media did not start, joins and their outcome, setup changes, the session's first packet, length histogram and counters, and the helper's stats. See `call-audio-debug.md`.

### The apps

- `CallAudio` (Swift, main actor) runs the stream; `CallAudioEngine` does the audio on one serial queue.
- AVAudioEngine with voice processing on the input (echo cancellation), ducking at minimum. Playback: a 16 kHz source node through `PCMRing` (starts at 60 ms buffered, trims to 100 ms past 300 ms). Microphone: one `AVAudioConverter` to 16 kHz mono PCM16, 640-byte chunks.
- Without a microphone (or when it is unplugged), the engine plays only; the card says "No microphone". "Microphone access is off" with Open Settings only when access was refused.
- iOS: `.playAndRecord`, `.voiceChat`, Bluetooth HFP; Speaker and `AVRoutePickerView`. The Mac follows the system's default devices.
- A call placed or answered from this device joins by itself (`ADBMonitor.joinIfWanted`); other devices show "Use This Device for Audio". A new call clears an old failure.
- In-call controls (`InCallControls.swift`, inside `CallCard`): mute, hang up, timer (`TimelineView`), route on iOS. `CallCard` is the Mac's banner, the top of its Call window, and the iOS card over the dashboard.

### Files

- Go: `internal/voice/` (all of the logic, with tests), `internal/rtprelay/` (pipe protocol, helper, property guard), `internal/companion/callaudio.go`, `callaudio_rpc.go`, `voicesetup.go`, `voicehelper_root.go`, `autoanswer.go`, `callpolicy.go`, `internal/core/host.go` (`hostCodecs`), `cmd/scr01pty` (`voice` mode).
- Proto: `companion.proto` (`CallAudio`, `Capabilities.call_audio`, `Call.call_audio`, `auto_answer_*`, `CallPolicy`), `host.proto` (codec ops).
- Kotlin: `AudioCodecs.kt` (MediaCodec: AMR-WB and Opus, codec list), `AppHost.kt` (codec ops), `CompanionService.kt` (overlay copy, close on destroy).
- Swift: `Services/CallAudio.swift`, `CallAudioEngine.swift`, `PCMRing.swift`, `Views/InCallControls.swift`, `CallBanner.swift`, `CallViews.swift`, `ADB/ADBMonitor.swift`.

## Text messages

The companion as the SCR01's SMS app: see `text-messages.md`.

- Go: `internal/companion/messages.go` (RPCs), `messaging.go` (Enable SMS and the state clients see), `smssetup.go` (the device steps), `internal/voice/sms.go` (their commands), `internal/model/messages.go` (length, recipients), `internal/mms` (PDUs: notification, retrieve-conf, send-req, send-conf, acknowledgements; the size budget, SMS or MMS, the Telephony rows, status meanings, the MMS APN commands), `internal/companion/mms.go` (the MMS service: receive, download, send, results, the 10-minute scan), `mms_rpc.go` (`GetMessagePart`, `UploadAttachment`, `DownloadMessage`, `DeleteMessages`), `uploads.go`, `mmsapn.go` (Set Up MMS APN), `internal/core/mms.go` (client upload and part joining).
- The MMS service is made once per process at the first `host.start` (like `Messaging`) and outlives servers; `host.mmsReceived` and `host.mmsResult` reach it. The app's MMS side is `companion.MMSHost` (`appMessages` in `internal/core/host.go`, host ops 18-26).
  - `HOST_OP_MMS_FIND` must answer every field (Go downloads from its content location, transaction id and sub id), and every notification gets a notifyresp (Deferred when not retrieved). More in `mms.md`.
- The steps run in the call audio engine's pass (`CallAudio.afterSetup` -> `Messaging.AfterSetup`), after the voice setup, while idle. The overlay's SMS variant (`voice-sms-cinnamon.apk`, `config_sms_capable` too) is bound by the voice setup while Enable SMS is on.
  - They run last, after the keepalive and arming, so call audio is ready while they wait (role list up to 15 s, IMS restart and registration up to minutes).
  - They run without the voice helper too (it failed, or waits for its retry): Enable SMS, and turning it off, don't depend on it.
- Turning off (`smsSetup.off`): SMS over IMS, the role, the permissions, then the overlay. The `applied` marker is cleared only when a fresh probe finds nothing left to undo (`leftToUndo`); a failed step keeps it, and the next pass tries again. `SMSRoleRestoreCommand` removes the `.orig` files only after `remove-role-holder` worked.

## SIP (companion)

- A SIP registrar and trunk on the companion (root build, off by default) carries VoLTE calls to SIP phones and PBXs: `internal/sip/` (our own stack), `internal/voice/bridge.go` (AMR-WB passthrough or transcoding to Opus, G.722, G.711), `internal/companion/sip*.go`, `internal/core/sip.go`, `sip.proto`. More in `sip-trunk.md`.
- Codecs toward SIP, closest to the VoLTE call's AMR-WB first: AMR-WB (passed through), EVS (passed through, only when the call is EVS), Opus and G.722 (16 kHz, transcoded), G.711. Passthrough keeps the IMS timing; leaving it in one direction turns the PCM path on, so the other direction leaves it too.

## Call push (companion)

- `PushSender` (`internal/companion/push.go`): an Ed25519 key (`push.key`, 0600, made once) and up to 8 targets (`push-targets.pb`), one per client id. It outlives servers.
- `host.call` stamps `Call.id` (`StampCallID`): new at ringing or preparing, kept until idle.
  - An outgoing call that prepared (LTE hold) keeps its PREPARING id: `Server.SetCall` returns the id it kept, and `host.call` writes it back to `host.lastCall`, so later reports and `seedCall` carry the same id.
- A new incoming ring (not call waiting), with call audio armed, is pushed once per call id to each target, concurrently. Only timeouts and 5xx are retried (3 tries, 1 s and 2 s apart) and only while the call still rings. 410 drops the target.
- Logs name a target by the first 6 hex of SHA-256 of its client id: never the number, handle or key.
- Signing a session out removes the targets it registered; Sign Out All removes every target. Client side: `push.open`, `push.register`, `push.sealKey` in `internal/core/push.go`. More in `call-push.md`.
- The relay must list the app in `push.relay.serve.apns.voip_apps` (inaba). The app registers as `voip:<bundle id>`.

## CallKit (iOS)

- `PhoneCalls` (iOS only) holds at most one CallKit call (`current`). It mirrors it to `ADBMonitor.callKitHold` (`CallKitHold`, observed), which `CallCard` reads to hide Answer and Decline while CallKit shows the call. When CallKit refuses a report (Do Not Disturb, a blocked caller) the hold goes, and the card shows its buttons again.
- `CallAudio.callKit` is `waiting` from a report until `didActivate`. `forget()` puts it back to `none` when the session never activated, so a later in-app join doesn't wait for an activation that never comes.
- `CallPushRegistration.sync`: one task at a time, numbered; a task the switch cancelled doesn't clear a newer one's handle, set the status, or leave a target registered.

## Network mode and calls on 5G SA

On 5G SA, LG U+ calls fall back to LTE (EPS fallback). An outgoing call placed on SA got INVITE and 180, then Samsung IMS sent CANCEL about 1 s later while it re-registered on LTE; on LTE the same call worked. So the companion moves to LTE before dialing. An incoming call on SA rings while the radio stays on SA; answering there is not verified yet.

### RadioTool

- `RadioTool.java` in the companion's APK, run as root with `app_process`, the APK as `CLASSPATH`, and zygote's environment (`voice.JavaEnv`). Java, so it needs no Kotlin runtime.
- It runs from the installed APK (`HostStartRequest.apk_path`, the app's `sourceDir`). The path changes after an update; the service sends the new one on each `host.start`. Without it the mode reports "Needs the companion's root build".
- It reaches `ITelephony` (`phone`) and `ISub` (`isub`) through `ServiceManager` by reflection. `SubscriptionManager`'s statics fail under app_process in R (no telephony service manager there), so they are not used.
- Commands print `key=value` lines (`netmode.ParseTool`): `state`, `hold MASK [sub]`, `release [sub]`, `set MODE [sub]`. Go passes the subId to every changing command.
- The probe (`netmode.ProbeCommand`) is one root shell: RadioTool's state, `preferred_network_mode<sub>` and the global list, `gsm.network.type`, every `mCallState`, and the last three Samsung IMS registration lines (with identities filtered out). The wait read (`WaitCommand`) has no app_process.
- Modes: 24 (5G and LTE), 11 (LTE only), 23 (5G only, asks to confirm: calls can't fall back). `SetNetworkMode` writes the subscription's mode and the slot's entry in the global list, and reads it back. The radio moves by itself afterwards.

### The hold for outgoing calls

- `PlaceCall` asks `Network.NeedsHold`: policy `lte_for_outgoing_calls` on, `gsm.network.type` NR_SA, and a saved mode with LTE. Only then is the call shown as `STATE_PREPARING` (Cancel ends it with CANCELED) and the hold put on.
- First the in-memory hold: `setAllowedNetworkTypesForReason(sub, 0 /* POWER */, LTE|LTE_CA)`. Android keeps it in the phone process and filters the saved mode with it, so 24 goes to the modem as 11, and the saved mode is not changed.
  - It is read back on the modem (`getPreferredNetworkType`), not only the map: a Samsung build that skips the filter would leave the map set and the modem on 24.
  - In AOSP 11, `PhoneInterfaceManager.setAllowedNetworkTypesForReason` stores the mask, then calls `setPreferredNetworkType(sub, saved mode)`, which writes the saved mode back to Settings (before the modem answers, even on failure) and sends the filtered mode to the modem. Releasing therefore puts the modem back on the saved mode.
  - If that fails, it is undone and the mask read back. Only when the mask is back is the saved mode set to 11 instead (a persistent hold), then restored after the call. If the mask can't be put back, the marker stays, the call is dialed without a hold, and the mask is released after the call or by a later recheck (30 s).
  - A persistent hold that fails is undone with a read-back of the saved mode; if that fails too the marker stays the same way.
- Then it waits up to 15 s: on LTE with IMS registered on an LTE rat (13 or 14 LTE, 19 LTE_CA), or on LTE for 5 s with IMS registered at all (an idle move may log no new registration). Then it dials. On a timeout it dials anyway.
- A call that comes in while preparing cancels it (`Aborted`, "A call came in"). The hold stays: LTE is the right place to answer, and nothing changes while a call rings.
- `PlaceCall` checks the prepare context again after the move: a Cancel, a client that gave up, or a call that came in just as the wait ended stops the dial, and the hold is aborted (kept while a call rings).
- The hold goes 2 s after the call ends: the previous POWER mask is restored (`prev_power`, so another app's mask is kept), or the saved mode.
- Then, if the call began on 5G SA and `back_to_sa_after_call` is on, a brief 5G-only hold (`NR`, at most 15 s) brings it back: 24 alone leaves the radio on LTE. A ringing call releases it at once (that only widens what is allowed). It is in memory only and skipped when the in-memory hold doesn't work: a saved 23 would outlive a crash or reboot and leave no service without 5G SA. A release that fails is retried 30 s later.
- Nothing is narrowed while a call rings or is up: every change runs behind a shell guard on `mCallState` (`netmode.GuardedCommand`), which prints `busy=1` and changes nothing. The guard passes only when every `mCallState` it reads is 0 and it read at least one: a failed or empty `dumpsys telephony.registry` counts as busy.

### Crash safety

- Before each hold, `<data_dir>/network-hold.json` records it (kind, hold, saved mode, subId, `prev_power`, the mode a persistent hold wrote).
- `Network.Stop` (service destroyed) undoes a hold when no call is up; otherwise the marker stays.
- At start (3 s) and when root is granted, with no call up (as Android and the device's own `mCallState` say), a leftover marker is undone. `recover` takes the operation lock and probes before it reads the hold, so a call that took the hold meanwhile keeps it. If the probe fails or can't read the call state, it tries again 30 s later.
  - In memory: restored only while the POWER mask is still the one we set; otherwise the phone process restarted, or someone else changed it, and the marker is just removed.
  - Persistent: restored only while the saved mode still reads what we wrote, so a later choice of the user's stays.
- No app_process runs periodically: only at start, on a root grant, for `GetNetworkMode` (cached 5 s), on 5G SA before a call, and around holds.

### Where it shows

- `Capabilities.network_mode`/`network_mode_detail`; `GetNetworkMode` gives `CellularNetwork` (saved mode, RAT now, IMS, hold, `can_set`, detail).
- `RadioMetrics.access` (`internal/android/parse.go`) is read only and also reaches the ADB route. Setting the mode needs the companion with root.
- Apps: Settings › Companion (macOS and iOS, signed in, companion with `call_policy`):
  - Cellular Network: "Now" (RAT, and "VoLTE" when IMS is registered), the mode picker (5G and LTE, LTE Only, 5G Only after a confirmation; an unknown saved mode shows as Other), and the hold while one is on. The footer gives the companion's reason when it can't set the mode. `CellularNetworkSection` in `Views/CallSettingsViews.swift`.
  - Calls (only when this device can call): VoLTE Calls, IMS and Re-register (see VoLTE Calls and Re-register), Use LTE for Outgoing Calls, Return to 5G SA After a Call, Answer Automatically and its delay. `CallPolicySection`.
  - The call card shows "Switching to LTE…" with Cancel while PREPARING.
- Code: `internal/netmode` (pure: modes, masks, parsing, commands), `internal/companion/network.go`, `network_rpc.go`, `calls.go` (PREPARING), `internal/core/host.go` (made once per process, fed with every call).

## Root terminal

- KernelSU's su gives the root shell the app's PTY, and SELinux refuses it that PTY's tty ioctls: no prompt, "not a tty".
- So a root terminal runs `libscr01pty.so` (cmd/scr01pty, an executable packed as a library so Android extracts it) under su. It opens its own PTY as root and relays over pipes: frames in (data, size), output out (`internal/ptyrelay`).
- The APK extracts native libraries (`useLegacyPackaging`), and the app passes `nativeLibraryDir` in `host.start`. A shell as the app keeps the app's own PTY.

## Voice on the SCR01

### At runtime (the companion)

- The companion does without the module: it bind-mounts the overlay the app ships (`<data_dir>/voice-cinnamon.apk`, pinned by SHA-256) over the preinstalled Cinnamon accent overlay in each namespace (init, system_server, the zygotes, the phone), then enables Cinnamon and restarts the phone process.
- It touches only the stock Cinnamon overlay; anything else stops it ("Unexpected Cinnamon overlay: not touched").
- It all resets at boot, and the companion does it again.

### KernelSU module

- The SCR01's framework says it is data only: `config_voice_capable` and `config_device_volte_available` are false, though its MediaTek modem has VoLTE on (`persist.vendor.volte_support=1`, `ril.ims.ltevoicesupport=1`). So Telecom neither rings nor dials.
- `android/voice-overlay` is a static RRO targeting `android` that sets both true (targetSdk 28, so overlayable rules do not apply). Installed by hand as the KernelSU module `scr01_voice`, at `system/product/overlay/SCR01VoiceOverlay.apk`, labelled `system_file`; it applies from the next boot.
- Check after boot: `cmd overlay lookup android android:bool/config_voice_capable` should say true. To undo: remove the module in KernelSU Manager (or `rm -rf /data/adb/modules/scr01_voice`) and reboot.
- Not known yet: whether LG U+ registers the SCR01 for VoLTE once Android turns it on.

## Dashboard

`ContentView` is a `TabView` with `Tab` and `.tabViewStyle(.sidebarAdaptable)`: a sidebar on the Mac and iPad, a tab bar on the iPhone. The views are in `Views/DashboardTabs.swift` and `Views/Messages/`.

- Overview: issue banner, battery, devices, uptime and SIM tiles, a signal summary, this month's usage.
- Network: signal gauge and last hour, the cellular network (mode from the companion; Settings › Companion changes it), radio details.
- Usage: month and 3 days, with the chart.
- Devices: connected devices and device info. Hidden from the iPhone's tab bar; the Overview's Devices tile pushes it there.
- Messages: with ADB or the companion. `ConversationsView` (its own `NavigationSplitView`) with a companion that has `capabilities.messaging`, fed by `MessagesStore` (`companion.conversations`, `companion.thread`, `companion.watchMessageEvents`); else the read-only `MessagesList`.
- Calls: when `adb.canCall`. `CallsView`, recents beside the keypad (iPhone: the keypad is a sheet). The Mac keeps its Call window and toolbar button.
- Every tab has its own `NavigationStack` and the same toolbar (`dashboardToolbar`): Refresh, Share Wi‑Fi (router mode), Terminal, Mirror Screen (ADB), Call (Mac). The unavailable and connecting screens show it too.
- The menu bar popup is not tabbed.
- App start-up is in `AppModel` (`start()`, and `startCalls()` for a VoIP push without polling the page). Views and notifications go through `ADBMonitor.request*` for call actions, so CallKit (`CallRouting`) can take them on iOS.
