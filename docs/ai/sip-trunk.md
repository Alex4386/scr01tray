# SIP on the companion

> This note may be out of date. The source comes first: read it before acting on anything here.

Written 2026-12-15 with the first SIP code; updated the same day after a review (transactions, digest uri, guard cap, early BYE, CANCEL racing the dial, bridge timing and teardown). Nothing here has run on the SCR01 yet; the device checks are in `plan.md`'s device test plan (workflow notes) and the list at the end.

## What it does

The companion (root build) can carry its VoLTE calls to SIP phones:

- Registrar: softphones or a PBX register to the companion with a username and password (digest, SHA-256 or MD5). A registered phone can place calls (INVITE to a number) and is rung for incoming calls.
- Trunk: the companion registers to a PBX and keeps the flow open. Incoming VoLTE calls are sent to the PBX's inbound URI; the PBX can place calls by sending INVITE back on that flow.
- One call at a time. Anything more gets 486 Busy Here.

Everything is off by default (`SipSettings.enabled`). The settings warn about toll fraud: a leaked password is calls on the user's bill.

## Code

- `internal/sip/` is pure Go with no build tags: message parsing with limits, URIs, digest (server and client), the registrar, SDP offer and answer with codec choice, the dial policy, the call state machine (`Call.Next(event) []Action`), Android cause to SIP status, the IMS media probe, the source guard and the transport (`Endpoint`: UDP and TCP, RFC 3261 transactions).
  - We use our own stack, not sipgo or pion/sdp: no new dependency, full control over what is logged and over which sources are answered at all. Don't "restore" sipgo.
- `internal/voice/`: `bridge.go` joins a SIP RTP leg to the call engine's session; `g711.go`, `g722.go`, `resample.go`, `opus.go` (OpusHead for MediaCodec), `dtmf.go` (RFC 4733 and in-band tones), `cn.go`, `rtcp.go`. `session.go` has the tap (downlink AMR-WB frames) and `QueueUplink` (AMR-WB frames to send as they are).
- `internal/companion/`: `sip.go` (service, settings in `sip.json`, listeners, admit and auth), `sip_call.go` (the call driver on one loop goroutine), `sip_media.go` (RTP/RTCP sockets), `sip_register.go` (registrar handler, trunk client), `sip_firewall.go`, `sip_rpc.go`. `callaudio.go` has `AttachSIP` and the `sipLeg`.
- `internal/core/sip.go`: the backend (current server's Place/Answer/End, precise call state through `dumpsys`), the app's codecs, `host.sip`, `host.setSip`, `host.removeSipRegistration`. `core/companion.go`: `companion.sip`, `companion.setSip`, `companion.removeSipRegistration`.
- Proto: `sip.proto`; `companion.proto` rpcs `GetSip`, `SetSip`, `RemoveSipRegistration`, `Capabilities.sip = 26`; `core.proto` `CompanionCallRequest.sip_settings = 29`, `sip_registration_id = 30`; `host.proto` Opus codec kinds, `HOST_OP_CODEC_LIST`.

## Who is answered

- Listeners bind to exact addresses, never a wildcard: the Wi‑Fi (hotspot) addresses, plus the default route's addresses only with "Allow SIP from anywhere". The IMS network's own SIP port is never touched.
- Before parsing, a packet's source must be a Wi‑Fi peer (or anywhere is allowed), inside the allowed source list when there is one, and not held by the guard: 5 free failures per source, then backoff; 30 failures in 10 minutes holds everyone; 50 messages per second per source. Refused sources get no answer at all.
  - The Wi‑Fi and allowed-source checks come before the guard, so only sources that would be answered get guard state. The guard remembers at most 4096 sources (least recently seen goes first, preferring one that is not held back).
- Digest: the `uri` parameter must be the Request-URI (same string, or same scheme, user, host, port and parameters), or the request fails. Without this a captured INVITE could be replayed to another number.
- Server transactions are keyed by branch plus the source (transport and address:port). A CANCEL or a retransmission from another source matches nothing. Only an ACK from where the 2xx went stops its retransmissions, and the call driver takes an ACK only when it matches the dialog (Call-ID, both tags) and its flow.
- Firewall: ACCEPT rules with `-d <bound address>` for the SIP port (UDP, TCP) and the RTP range. They are written to `sip-firewall.json` before they are added and removed when SIP is turned off or when the companion starts with SIP off.
- Only HA1 values are stored, never the password. A trunk password is stored as given (the PBX needs it).

## Dialing

- `sip.Policy`: `+82` becomes `0`; emergency short numbers get 380 with a warning to dial from a phone; anything not 8 to 15 digits gets 484; international is 403 unless allowed; `060` premium is 403; at most N calls an hour (default 10).
- Outgoing: 100 Trying, then `Server.Place` (the same path as the app, LTE hold included). A CANCEL, or a BYE on the early dialog (after 180/183), ends the call: 487 to the INVITE, Android's call ended. If the SIP side ends before Android reports the dial, the late call is ended too: `Place` returning after the call's context was cancelled calls `End`, and an outgoing call to the same number (last 8 digits) that Android reports active within 30 s of the SIP call ending unconnected is ended. Progress comes from the precise call state (polled every 500 ms): alerting gives 180 or 183 with SDP once media flows, active gives 200. If the precise state can't be read, 200 goes at media start. A failed call's status comes from the precise disconnect cause (busy 486, declined 603, unreachable 480, and so on).
- Incoming: on RINGING, the IMS side's codec is read from the IMS log (`IMSMediaCommand`, only m=, rtpmap, fmtp, ptime lines), then INVITE goes to each registered contact (over the flow it registered from) and to the trunk. The caller id goes in From and P-Asserted-Identity, or anonymous with Privacy: id. The first 2xx is acknowledged, the call is answered, and the other branches are cancelled with "Call completed elsewhere". Answered on the Mac or phone first: all branches are cancelled.

## Media

- Codec order (settable): AMR-WB, EVS, Opus, G.722, PCMA, PCMU. AMR-WB is offered bandwidth-efficient (PT 96) and octet-aligned (PT 97); EVS only when the IMS side is EVS; Opus only when the app reports its MediaCodec Opus encoder and decoder.
- AMR-WB to AMR-WB is passed through: the IMS frames are repacked for the peer and the peer's frames are queued for the uplink, no decoding. Passthrough falls back to the PCM path when a frame is outside the peer's mode-set (both directions: once the PCM path is on, the session encodes the mix every 20 ms and drops queued frames) or when an app client joins the call (the uplink then has to be mixed).
- Passed-through packets keep the IMS stream's timing: the outgoing timestamp is our base plus the IMS timestamp's offset (both 16 kHz), so DTX silences and IMS-side losses keep their length; a gap or the IMS marker sets the marker. A new IMS SSRC or a jump over 60 s rebases. `voice.Tap` carries the IMS RTP header for this.
- EVS passthrough: the session takes the IMS port from the first packet even when it does not parse as AMR-WB, so queued EVS uplink frames go out.
- Other codecs go through the 16 kHz PCM path with the engine's MediaCodec AMR-WB. G.711 and G.722 are pure Go; 8 kHz codecs are resampled.
- RTP is only ever sent to the signalling peer's IP: to the SDP port when the c= address is that IP, otherwise to where its first packet came from (2 s latch). RTCP sender reports every 5 s.
- DTMF from SIP (RFC 4733 events or INFO) is played as in-band tones into the call, with 60 ms of silence between digits. It is not sent as an IMS telephone-event yet.
- Teardown: after the bridge's Run exits no new app decoder is opened, and each decoder's MediaCodec is closed under its own lock, so a late packet can't race or leak one.
- No RTP for 60 s (not on hold) or a call over 4 hours ends the call.

## Not done yet

- Sending DTMF as an IMS telephone-event (needs a helper event); VoLTE to SIP DTMF.
- Comfort noise to the peer; a jitter buffer for the transcoded uplink beyond the mixer's input buffer.
- A notification when a SIP call is placed with no app connected.
- Kotlin: Opus codec kinds and `HOST_OP_CODEC_LIST` in `AppHost.kt`, the companion's SIP screen. Swift: `sip.pb.swift` in the project, Settings > Companion > SIP.
- Device checks: the IMS log probe's output on the SCR01, the precise call state's fields on Android 11, the firewall rules against the SCR01's own chains, Opus MediaCodec on the MT6853, a real softphone (Linphone, Zoiper) and a PBX (Asterisk) trunk.
