# Text messages (SMS through the companion)

> This note may be out of date. The source comes first: read it before acting on anything here.

Written 2026-12-14, for the build that made the companion the SCR01's SMS app. Nothing here has run on the device yet.

## What this build does

- The companion can hold Android's SMS role. It stores received SMS, sends SMS (multipart, sent and delivery status), lists conversations and threads, and marks messages read.
- MMS is not in this build. The WAP push receiver keeps the MMS notification only (`internal/mms` decodes it), so the next build can download it.
- Clients: the Messages tab lists conversations and threads, with a composer and New Message. With ADB only, it stays read-only.

## Modes

`MessagingState.mode`, from the app's `HOST_OP_MESSAGING_STATE`:

- `UNAVAILABLE`: Android is not SMS capable and has no SMS role.
- `NONE`: no app holds the role.
- `OTHER_APP`: another app holds it. The companion can still read and, with `SEND_SMS`, send; Android's framework writes the sent row.
- `COMPANION`: the companion holds it. Only then can it mark messages read.

`can_send` needs `sms_capable` and `SEND_SMS`.

## Enable SMS (root)

A companion setting, off by default, kept in `messaging.pb`. Turning it on needs the root build and su.

While it is on, the call audio engine's pass runs these after the voice setup, each only while the phone is idle (`smsSetup.on`):

1. D1: grant the SMS permissions and note which ones we granted (`/data/adb/scr01_voice/sms/granted`).
2. D2, D3: the voice setup binds the overlay's SMS variant (`voice-sms-cinnamon.apk`, adds `config_sms_capable`) and restarts the phone process. A switch between our two variants happens at most once every 10 minutes. A device that holds anything else at the target is left alone (exit 5).
3. The permission controller is stopped once per overlay change, as it caches whether the SMS role exists.
4. D4: turn on `smsip` and `enableServiceSmsip` in Samsung IMS's `imsswitch_0.xml`, restart IMS, wait for it to register. Once per IMS process. If LG U+ does not register SMS over IMS, the state says so; SMS may still go over the CS fallback.
5. D5: save the current holder, then `cmd role add-role-holder` (flag 1: don't kill us).

Turning it off undoes them in order (`smsSetup.off`): SMS over IMS off (only the switches we changed), the role back to the saved holder, the permissions we granted revoked (never `READ_SMS`). Then the voice setup puts the voice-only overlay back, and the state is cleared. A step that kills the companion is safe: the next pass carries on from the probe.

Never done: killing `system_server`, a soft reboot, `setprop`, airplane mode.

Without root, the companion screen has **Set as Default SMS App** (RoleManager), for a device whose role is available.

## RPCs

- `ListConversations`, `ListMessages` (with `thread_id`, `before_date_ms`, `all_boxes`), `WatchMessages(all_boxes)` (ADDED and UPDATED events, each with its conversation), `SendMessage`, `MarkRead`, `GetMessaging`, `SetMessaging`.
- `ListMessages` and `WatchMessages` without the new fields are unchanged: inbox SMS, ADDED only.
- `SendMessage`: one recipient (`model.NormalizeRecipient`), at most 10 parts (`model.MeasureSMS`), 20 sends a minute per companion. A repeated `client_ref` within 10 minutes gets the first answer and sends nothing.
- Message keys: `sms:<id>` and `mms:<id>`. Conversations are Android `thread_id`s.

## Client methods (Go core)

`companion.messaging`, `companion.setMessaging`, `companion.conversations`, `companion.thread`, `companion.sendMessage` (60 s), `companion.markRead`, stream `companion.watchMessageEvents`. No network: `messages.measure`, `messages.normalizeRecipient`.

## Privacy

Logs carry no number and no message text. The setup's step logs mask 7+ digit runs.
