# Call audio: debugging an answered call without sound

> This note may be out of date. The source comes first: read it before acting on anything here.

Written 2026-12-14. Outgoing calls with two-way audio work. Answering an incoming call from the Mac connected but gave no audio; the cause was not known.

## Fixed in this build

- The stream may be bandwidth-efficient AMR-WB, not octet-aligned: in an incoming call the caller's offer leads. The session now finds the format per SSRC and packs the uplink and keepalive the same way.
- A codec that is neither format (AMR-NB, EVS) gives "This call uses a codec SCR01 Tray can't play yet" instead of "Connecting…" forever.
- A setup pass cut short by a ringing call no longer marks call audio as not ready for that call.
- If media can't be turned on, joins fail at once with "Couldn't start call audio".
- The library's log now reaches logcat (tag `SCR01Voice`). Before, nothing the Go side logged on Android was visible.

## Still possible

- Samsung IMS keeps incoming media in the modem (the `sipserverDebug` path only seen for outgoing calls).
- RTP on a port outside 1230-1240.
- The network waits for our RTP before it sends (symmetric RTP).
- Something different after falling back from 5G SA.

## What the logs show

All in logcat, tag `SCR01Voice`, no numbers or addresses:

- `call audio: call RINGING->ACTIVE incoming=true armed=… hello=… unarmed=… session=…`
- `call audio: no media: …` when a call is active but media did not start, and why.
- `call audio: join state=… ready=… detail=…`, then `joined`, `ended` or the error.
- `call audio: setup ok=… info=… tested=… armed=…` when it changes.
- `call audio: session: first port=… pt=… len=… head=…… format=…`, a length histogram of the first 50 packets, and counters at 3 s, 10 s and the end (`rx parsed bad speech sid nodata decoded decErr pcmOut enc encErr cmr ft mode format listening`).
- `voice helper: stats t=…s bound=… ifaces=… rx{port:n} tx{port:n} noports4=+… noports6=+… iface_rx{…}` at 1, 2, 3, 5, 10 s, then every 10 s.

## Capture for the next test

Read-only. Nothing here changes the SCR01: no `setprop`, no `resetprop`, no restarts. Mask phone numbers in anything you share.

1. Before the call: the companion version, Settings › Companion's call audio line, `getprop persist.ril.ims.sipserverDebug`, `getprop gsm.network.type`, `ps -A | grep libscr01pty`.
2. Calls, an outgoing one first as a control:
   - incoming on LTE from an LG U+ phone;
   - incoming on LTE from another carrier or a landline;
   - incoming while on 5G SA.
   Answer from the Mac banner each time.
3. On the Mac, note the in-call status line ("Connecting…", a codec, or red text), whether the call dropped after about 10 s, and whether the caller heard you.
4. logcat during the call: `logcat -v threadtime -b main,system,radio | grep -E 'SCR01Voice|SCR01Companion|Fake OK|AudioInterface|Channel [0-9]+ opened|RTP ?[Tt]imeout|audioCodec|ENDED Reason'`.
5. After the call: `grep -aiE 'm=audio|rtpmap|a=fmtp' /data/log/imscr/imscr.log.0 | tail -20`. Never grep `c=` lines: they hold addresses.
6. Mac: `log stream --level debug --predicate 'subsystem == "me.alex4386.utils.scr01tray" AND category == "CallAudio"'`.

## Reading it

| Seen | Likely cause |
|---|---|
| `format=bandwidth-efficient` and sound now works | the payload format (fixed) |
| `rtpmap` AMR/8000 or EVS, the "can't play yet" line | another codec (next build) |
| `rx{}` empty, `noports` rising about 50 a second, call drops after ~10 s | a port outside 1230-1240 |
| `rx{}` empty, `noports` flat, call stays up, no `Fake OK` for the incoming call | Samsung IMS keeps the media |
| `rx{}` and `tx{}` empty, call drops after ~10 s, `noports` flat | symmetric RTP wait |
| works on LTE, fails on 5G SA | the fallback |
| red "Waiting for the call to end" or "Call audio starts with the next call" | setup timing or an old companion |
