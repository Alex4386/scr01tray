# SCR01 MHS API

> This note may be out of date. The source comes first: read `internal/mhs/` before acting on anything here.

Written 2026-12-12. Found by reading the SCR01's own web page scripts
(firmware `SCR01KDU1AVK2`, web app `v1.2.00.053`) and by testing against an LG U+ unit.
Only `_get` calls and sign-in / sign-out were used. No setting was changed.

## Endpoints

- `POST /_get/mhs/public`: no sign-in. Returns a fixed set (`sys:carrier:s`, `sys:sys_type:s`, `sys:lang:s`, ...).
  It ignores what is asked for.
- `POST /_get/mhs`: the body is the keys wanted, with empty values. Most keys need a sign-in.
- `POST /_set/mhs`
  - `{"signin:password:s": "<password>"}` signs in. The reply holds `csrf_token:s`.
  - Later requests send it as the `X-CSRF-TOKEN` header.
  - `{"web:logout:b": true}` signs out.

## Without a sign-in

- The `signin:*` keys and `communication:mode:i`, `communication:hs_mode:b`.
- `data_usage:o` together with `sys:strength:o`, as the sign-in page asks for them.

## Request shapes

- The device answers `500 {"TAG":"Data"}` to key sets its own page never sends.
  Each body in `internal/mhs/bodies.go` copies one request of the page. Do not merge them.
- Signed in, `data_usage:o` asked together with `sys:strength:o` comes back without the usage.
  The page's dashboard asks for `data_usage:o` alone, and so does the app.
- Some replies carry extra keys that were not asked for, with stale values
  (asking for `sys:battery:i` also returns `radio:conn_status:i: 0`).
  The client merges only the keys it asked for.
- `sys:cur_device:i` / `sys:max_device:i` are refused on this firmware. The device list gives the count.

## Error codes

| Code | Meaning |
|---|---|
| `400.002` | The SCR01's screen is on or unlocked. It answers again once the screen is off. |
| `400.004`, `400.005` | SIM locked: the PUK has to be entered on the device. |
| `400.006` | Not signed in, or signed out after 5 minutes without requests. |
| `400.007` | The password was reset. It is the last 6 digits of the IMEI until changed. |

A `200` with `"result": "error"` is a failure too.

## Keys the app reads

- `sys:is_sim_available:b`: false when the SIM is out.
- `sys:battery:i`, `sys:uptime:i`, `sys:model_name:s`, `sys:sw_version:s`, `sys:serial_no:s`
- `radio:conn_status:i`, `radio:status:o` (`imei:s`, `phone_num:s`)
- `network:connected_devices:o` → `device_list:a`, each with `name:s`, `ipv4:s`, `mac:s`,
  `type:s` (`Wi-Fi` or `Ethernet`), `time:s` (connected since), `duration:s`
- `wifi:ap:o`: `ssid:s`, `authentication:s`, `channel:s`, `band:i`, `ssid_stealth:b`,
  and `password_indication:s`, which is the Wi‑Fi password in clear text
- `communication:roaming:o`: `roaming_services:b`, `roaming_carrier:s`

## Not available

- **SMS.** None of the page's 80-odd keys reads or sends messages.

## Debugging

In a Debug build, `SCR01_DEBUG_API=1` prints every reply to stdout.
The output holds the IMEI, phone number and Wi‑Fi password: delete it after use.
