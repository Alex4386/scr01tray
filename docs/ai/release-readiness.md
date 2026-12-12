# Release readiness (macOS)

> This note may be out of date. The source comes first: read it before acting on anything here.

Written 2026-12-11, after a review of whether the macOS app can ship.

## Fixed

- **URLSession leak.** `DeviceStore` used to build a new `MHSClient` on every poll.
  Each one owned a `URLSession` that was never invalidated.
  Now one client is kept per address, and the old one is invalidated when the address changes.
- **Requests to routers that are not an SCR01.**
  - The self-signed certificate is accepted only for the configured host, and only on a local address.
  - `fetchStatus` calls `/_get/mhs/public` first. If the reply has no `sys:` keys, it stops there.
  - Polling backs off from 5 s to 60 s after failures. A Wi‑Fi change resets it.
- **Location prompt at first launch.** It is now asked for only once the allowlist is used.
- **Host field** saves when editing ends, not on every keystroke.
- **Dock icon flash at launch.** `LSUIElement` is set for macOS.
- **Cancellation** is detected from `URLError.cancelled`, not by matching error text.
- `project.yml` now holds the signing settings. The team moved from Stella IT (8KP77WKZU8) to Sanghui Park (L645MNBLA5).

## Not checked on a real device

- The `sys:` key check assumes the public endpoint echoes the keys it was asked for.
- Whether polling every 5 s locks the web admin out with `400.002` ("Device In Use").
  If it does, poll slower while the menu and window are closed.

## Signing and notarization

- `scripts/make-app.sh` builds unsigned, then signs with `--options runtime` and the entitlements file.
  It picks only certificates of `DEVELOPMENT_TEAM` in `project.yml` (L645MNBLA5), as the keychain holds other teams' too.
- `.github/workflows/release.yml` follows `../inaba`'s Mac app job: a keychain per run, `notarytool` for the app, then for the disk image, each stapled.
- The pipeline has not run yet. It runs from github.com/Alex4386/scr01tray once the secrets are set and a `v*` tag is pushed.
- The bundle id is `me.alex4386.utils.scr01tray` (was `com.stella-it.utils.scr01tray`, under the old team).
  Builds with the old id keep their settings in their own sandbox container; the new id starts empty.

## Decided

- **No certificate pinning.** The user ruled it out (2026-12-11): the device's certificate cannot be pinned.
  The self-signed certificate is trusted for the configured local host only.

## Still open

- **Shared Swift package.** Models and Services are compiled straight into the one multiplatform target.
  Move them into an `SCR01TrayKit` package before adding a widget or another extension.
- **iOS.** `NEHotspotNetwork.fetchCurrent` needs the `com.apple.developer.networking.wifi-info` entitlement, which is not set.
