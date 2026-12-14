# Saved connections (Settings › Connection)

> This note may be out of date. The source comes first: read it before acting on anything here.

Written 2026-12-14, when Settings › Connection replaced the Connect Through picker of the previous build.

## Model

A saved connection is `scr01.v1.SavedConnection` (`proto/scr01/v1/core.proto`):

- `ROUTER`: the SCR01's page at `router_address` and the companion on the same network (at the router's host, or at the current network's gateway with `use_gateway`). `wifi_names` are the SCR01's Wi‑Fi names; empty means no name check.
- `COMPANION`: the companion app alone at `companion_address` (`host:port`, default port 50551), from any network.
- `fingerprint`: the companion certificate pinned for the entry. A router entry learns it on the first connection; a companion entry gets it when the user compares and trusts it.

The two switches at the top of the pane are the first `ROUTER` entry ("Local Network") and the first `COMPANION` entry ("Remote Companion App"). Turning one on creates the entry when there is none. There is no separate state for the switches.

Advanced lists every entry (Mac: a bordered list with + / −, a checkbox per entry, a context menu to move; iOS: a pushed list with swipe to delete and Edit to move). List order matters: Automatic takes the first matching router and the first companion. Connect Through is Automatic (`selected_id` empty) or one entry's id.

## Where it is stored

- `UserDefaults` `connections.v1`: `ConnectionSettings`, proto-encoded.
- `connections.lastActiveID`: the entry last used, so a VoIP push launch can connect before the first choice.
- Keychain, service `me.alex4386.utils.scr01tray.admin-password`, account `connection.<id>`: each entry's admin password. A companion entry without one uses the first router entry's ("Same as Local Network").
- `companionPins` (`UserDefaults`, by address): still holds pins for gateway addresses only.
- `companionFingerprint`: the SCR01's companion certificate, recorded only from pinned answers at the router's host, a chosen gateway or a companion address. A companion entry without a pin uses it.

`ConnectionStore` (`SCR01Tray/Services/ConnectionStore.swift`) owns all of this. Passwords are cached in memory after the first read, so views never read the Keychain.

## Migration from the previous build

On the first launch without `connections.v1`:

1. The old keys (`connectionMode`, `hostAddress`, `wifiWhitelist`, `companionUsesGateway`, `remoteCompanionAddress`, `companionPins`) go to `connection.migrate` (`internal/model/connection.go`) with two new UUIDs. Router mode gives only the router entry on; remote mode gives only the companion entry on, with the address as typed when it does not parse.
2. `connections.lastActiveID` is the enabled entry; `connections.v1` is written last, so an interrupted launch migrates again.
3. Passwords: the old items (account = router host, or the remote host) are copied to `connection.<id>`. The router password is not copied to the companion entry; the live fallback covers it. A read that fails (a locked iPhone at a push launch) leaves `connections.passwordsMigrated` false; the copy runs again at the next launch (and after `PasswordStore.migrateAccessibility()` on iOS), and the old items are read meanwhile. Once it is true, the old items are no longer read.
4. The old keys and Keychain items stay for one release, so a downgrade still works. Removing an entry deletes only `connection.<id>`.

## Choosing the connection

`connection.choose` (`internal/model/connection.go`, `ChooseConnection`) decides from the entries, the Wi‑Fi state (name readable, name, Wi‑Fi or wired link), probe outcomes, Disconnect, and whether the connection in use answered in the last 30 s. In short: Local Network only uses the router (on any network when it has no names); Remote only uses the companion and never touches the router address; with both, the router on one of its Wi‑Fi names, or when the name can't be read, when its address answers a short probe; otherwise the companion.

`connection.probe` is a TLS handshake with the companion port (compared with the entry's pin) and one request to the page's public endpoint. It sends no password. It runs only for ids the choice asks for (`probe_ids`), never on a cellular-only path.

`ConnectionStore.evaluate` runs the choice, debounced 1 s, one at a time (a newer one cancels an older one and its probes). It runs again on:

- settings edits, Disconnect / Connect;
- a Wi‑Fi name change (`WiFiNetworkMonitor.onNetworkChange`), a path change (interfaces or gateways, `NWPathMonitor` in `ConnectionStore`), the Mac's wake: these count as network changes. Probe outcomes are dropped, the router in use is not taken as live, and `isSettled` is false until the choice is made, so DeviceStore and ADBMonitor send nothing to a router address in between;
- the iOS scene becoming active.

Switching entries on or off, or changing Connect Through, chooses with no debounce, and an entry in use that was switched off stops being used before that (`refreshActive` calls `setActive(nil)`), so a router is not polled a second longer after Local Network goes off.

The first `NWPathMonitor` report sets `local_link`. `choose()` waits up to 1 s for it, and when it disagrees with the default (a link) it chooses again, so an iPhone on cellular only is not treated as on a local network at launch.

Readings that arrive after a network change but came from a request sent before it don't count: `networkGeneration` is bumped at every network change, `onUnsettled` makes DeviceStore drop its fetch in flight, DeviceStore and ADBMonitor check `isSettled` and `networkGeneration` after their awaits, and `markLive()` does nothing while `isSettled` is false. A router kept from the previous network is only taken as live again after a reading made under the new choice. The Go request itself is not cancelled: one already sent finishes, its answer is dropped.

A password the Keychain refuses (`PasswordStore.setPassword` returns false) is not cached: `ConnectionStore.passwordSaveFailedID` names the entry, and the fields show "Couldn't save to the Keychain" and keep the typed text.

On the Mac, the editor under the saved-connections list shows only the name for the first Router or Companion entry while its switch above is on: its fields are already in that section, one editor per setting.

When the entry in use changes, `DeviceStore.connectionChanged(from:to:)` drops what was read. Leaving a router only drops the page session (`mhs.drop`); an address edit of the live router signs out there (`mhs.forget`). ADBMonitor reconnects the companion.

With no entry in use, the dashboard shows why: "No connection turned on", "Not on the SCR01's Wi‑Fi" (with a Location hint when it would help), "Disconnected", or "Remote Companion App isn't set up".
