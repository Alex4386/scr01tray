# Call push and CallKit (iOS)

> This note may be out of date. The source comes first: read it before acting on anything here.

Written 2026-12-14, for the build that added CallKit and VoIP pushes. Updated 2026-12-14 (no push to a client in the foreground; foreground bound to the push target's session).

## Path of one incoming call

1. Android reports RINGING through `host.call`. The companion stamps a call id (`Call.id`, 16 random bytes in hex).
2. For each push target, the companion seals a `CallPush` with the target's 32-byte key (AES-256-GCM, `internal/push`), signs the body with its Ed25519 key and posts it to `<relay>/v1/send` (`high`, `once`).
3. The inaba relay sends it to APNs as a VoIP push (topic `<bundle id>.voip`, expiration now), payload `{"s": sealed}`.
4. iOS wakes the app. `PhoneCalls` opens the payload through the Go core (`push.open`) and reports the call to CallKit right away.
5. It then reaches the companion (`AppModel.startCalls()`), follows `WatchCalls`, and maps CallKit's actions to the RPCs.

The companion pushes only ringing incoming calls whose audio it carries (`Call.call_audio`), and not to a client that is in the foreground with a live calls stream (below).

## Clients in the foreground

- iOS tells the companion its scene phase: `WatchCallsRequest.foreground` as the stream opens, and `ReportClientState(client_id, foreground)` on every change (`companion.reportClientState` in the core). Served when `Capabilities.client_state` is true.
- `internal/companion/clientstate.go`: a client counts as in the foreground only while all hold:
  - a `WatchCalls` stream with its `client_id` is live,
  - its last report says foreground and came from that stream's session,
  - that session is still signed in,
  - that session registered the client's push target, or no signed-in session did (`sessions.ownsClient`, wired as `clientStates.owns`),
  - the report is younger than 45 s (`ReportClientStateResponse.valid_for_ms`). The app renews it every 15 s while in the foreground.
- `PushSender.CallChanged` asks `Server.InForeground` per target (outside the sender's lock) and skips those: log `push: <target hash> skipped: in the foreground`. The call id is still marked pushed: one decision per call.
- Why it errs towards pushing: a wrong "foreground" is a missed ring, a wrong "background" only a second CallKit report that the UUID dedupe absorbs. The 45 s bound covers an iPhone that left the network while in the foreground: its stream stays half-open until the keepalive drops it (1 min + 20 s).
- Only a signed-in client can report, a report counts only for a stream of the same session, and only the session that registered the id's push target speaks for it. So another client can't silence an iPhone's pushes by opening its own stream with the iPhone's id (`TestAnotherSessionCannotSilenceAPush`). Gap: with no signed-in session owning the target (after a companion restart, before the iPhone registers again), any session's stream still counts. Signing a session out drops its reports. At most 64 reports are kept; those without a stream go after 10 minutes.
- The iPhone never skips `reportNewIncomingCall` for a push it gets: the companion's skip is the only way to avoid a ring, and it avoids sending the push at all. A push for a call the stream already showed reuses its UUID (`callUUIDAlreadyExists`); a late push for a call that has already ended is reported and ended at once (`PhoneCalls.endedCalls`).
- Older companions (no `client_state`): no reports; pushes come as before and the UUID dedupe keeps one call.

## Files

- `SCR01Tray/Services/PhoneCalls.swift`: PushKit and CallKit, iOS only.
- `SCR01Tray/Services/CallPushRegistration.swift`: the switch, the relay handle, the push target.
- `SCR01Tray/Core/Core+Push.swift`: `push.*` and `companion.pushKey`, `registerPushTarget`, `unregisterPushTarget`.
- `SCR01Tray/Services/CallAudio.swift`, `CallAudioEngine.swift`: CallKit's audio session.
- `SCR01Tray/Services/PasswordStore.swift`: Keychain accessibility, the seal key.
- Go: `internal/push`, `internal/core/push.go`, `internal/companion/push.go`, `push_rpc.go`, `clientstate.go`.
- Relay: `../inaba`, `internal/pushrelay` (`voip_apps`).

## The rules Apple sets

- Every VoIP push reports a call before PushKit's completion, on every path:
  - Opened and fresh: rings.
  - Older than 90 s, or more than 5 min ahead (a wrong clock): reported, then ended at once.
  - Not readable: rings as "SCR01", Unknown Caller, and takes the companion's ringing call once it is reached. While another call is shown, it is reported and ended at once.
  - `callUUIDAlreadyExists` (the stream reported it first) counts as reported.
- VoIP pushes carry calls only. Messages must use a regular push with a Notification Service Extension.
- `desiredPushTypes` is `[.voIP]` only while the switch is on, so iOS has no token and sends nothing otherwise.
- No CallKit in mainland China (`Locale.current.region` is `CN`): no VoIP pushes, and the in-app card and notifications ring as before.

## Following the call

- One CallKit call at a time (`PhoneCalls.current`): the SCR01 has one call. It is mirrored to `ADBMonitor.callKitHold` for the views.
- The CallKit UUID is the call id, so a push and the stream for the same call meet as one call.
- `ADBMonitor.onCallStream` gives every `WatchCalls` message, IDLE included:
  - RINGING incoming: report it (the app runs), or update the caller.
  - ACTIVE incoming not answered here: if this device was picked to auto-answer, or already plays the audio, it asks CallKit to answer (the action sees the call active and does not answer again). Otherwise it ends as answered elsewhere.
  - ACTIVE outgoing started here: `reportOutgoingCall(connectedAt:)`.
  - IDLE: ends the call (remote ended, or unanswered), and leaves the call audio.
- Older companions send no id: the call is matched by direction.
- Not reached in 45 s after a push: ended as failed.
- A change of connection mode or address ends the call as failed.

## CallKit actions

- Answer: waits until the companion is reached, then `ADBMonitor.answerCall()`, which joins `CallAudio`. Fulfilled after `AnswerCall`; failed when it fails.
- End: fulfilled at once, then `endCall()` in a background task, up to 3 tries.
- Mute: `CallAudio.isMuted`.
- Start (outgoing, from the keypad): `reportOutgoingCall(startedConnectingAt:)`, then `placeCall`.
- In-app Answer, End, Mute and Call go through `ADBMonitor.request*`, which use `CallRouting` (`PhoneCalls`) on iOS.

## Audio session

- The app sets the category (`.playAndRecord`, `.voiceChat`, Bluetooth HFP). CallKit activates the session.
- `CallAudio.callKit`: `none`, `waiting`, `active`. `PhoneCalls` sets `waiting` when it reports a call. `forget()` sets it back to `none` when CallKit never activated the session (a refused report, a call declined or answered elsewhere while ringing).
- With `waiting`, `CallAudio.run()` waits for `provider(_:didActivate:)`: 10 s, or 60 s for an auto-answer join (the companion answers after its delay). Then "The call's audio didn't start."
- `CallAudioEngine.sessionManagedExternally` skips `setActive`. An engine that started before activation builds again.
- No microphone prompt off-screen: with a CallKit call, permission undetermined and the app not active, the call plays only.

## Registration

- Off by default (`callPushEnabled`): it registers the iPhone with an outside relay.
- Turning on asks for the microphone, makes the seal key and asks PushKit for a token.
- `sync` runs when the companion is reached, when the token changes and from the switch:
  - `companion.pushKey`, then `push.register` at the relay when the handle is missing, anything changed, or less than 7 days are left (handles last 30 days).
  - `companion.registerPushTarget` with the handle, the seal key, the client id and the expiry.
- Kept: UserDefaults `callPushRegistration` (token, relay, handle, expiry). The seal key is in the Keychain (`me.alex4386.utils.scr01tray.push-seal-key`, after first unlock, this device only).
- Relay: Info.plist `SCR01PushRelay` (build setting `SCR01_PUSH_RELAY`), or UserDefaults `pushRelay` when it is an https address.
- Sandbox APNs for Debug builds (`aps-environment` development).
- The relay must list the bundle id in `push.relay.serve.apns.voip_apps`, or register answers 400 and Settings says "The push relay doesn't ring this app yet."
- Signing the device out on the companion (one or all) removes its target too. Session idle expiry does not.
- One sync at a time (`syncGeneration`): a sync the switch cancelled changes neither the status nor the target.

## Keychain

- The admin password items are readable after the first unlock on iOS, so a push on a locked iPhone can sign in. Older items are moved once (`passwordAccessibilityV2`).

## Logs

- Category `callkit`: the first 8 characters of the call id, events and reasons. Category `CallAudio`: join reason, stream, first status, PCM counts, engine start.
- Never numbers, names, tokens, handles or keys. Error text goes through `CallLogText.scrub` (7+ digit runs, IP addresses).

## Not done yet

- `INStartCallIntent` (calls in the Phone app's Recents).
- A weekly `BGAppRefreshTask` to refresh the handle when the app is not opened.
- "Use This Device for Audio" for a call answered elsewhere has no CallKit call.
