# Text messages (SMS and MMS through the companion)

> This note may be out of date. The source comes first: read it before acting on anything here.

Written 2026-12-14, for the build that made the companion the SCR01's SMS app; the MMS sections were added the same day for the MMS build (Go side). Nothing here has run on the device yet.

## What this build does

- The companion can hold Android's SMS role. It stores received SMS, sends SMS (multipart, sent and delivery status), lists conversations and threads, and marks messages read.
- MMS: receive (download as they arrive, or on request), send (text, images, contacts, groups up to 20), read parts, mark read, delete. See MMS below. Only while the companion holds the SMS role.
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

`companion.messaging`, `companion.setMessaging`, `companion.conversations`, `companion.thread`, `companion.sendMessage` (180 s; attachments, subject, `retry_id`), `companion.markRead` (`mms_ids` too), `companion.messagePart` (60 s, the whole part joined, or its thumbnail), `companion.downloadMessage`, `companion.deleteMessages`, stream `companion.watchMessageEvents`. No network: `messages.measure`, `messages.normalizeRecipient`, `messages.mmsBudget`, `messages.chooseKind`.

`companion.sendMessage` uploads attachments first (`UploadAttachment`, 256 KiB chunks with a SHA-256) when their data together is over 512 KiB.

## MMS

PDUs are read and built in Go (`internal/mms`); the app stores rows and calls SmsManager. Android 11 facts this relies on (AOSP, research-0): the default SMS app writes every `content://mms` row itself (outbox, sent, inbox, the notification); `sendMultimediaMessage` / `downloadMultimediaMessage` read and write the PDU through a content URI the app owns (`MmsFiles` provider, `grantUriPermissions`); `RESULT_OK` only means HTTP 200, so the m-send-conf's Response-Status decides.

Files: `data_dir/mms/<uuid>.pdu` (the PDU, served by the app's provider), `<uuid>.op` (JSON: what it is for, the row, when it started; Go only), `<uuid>.result` (the app writes `HostMmsResultRequest` bytes there before calling `host.mmsResult`, so a result survives the process dying). Uploads: `data_dir/mms/up/<session hash>/<id>`, cleared at start.

Receive:

1. `MmsPushReceiver` calls `host.mmsReceived`. Go decodes the m-notification-ind, skips a repeat (`HOST_OP_MMS_FIND` by content location), stores the `m_type=130` row (`HOST_OP_MMS_STORE`).
2. Automatic download (unless `mms_manual_download`): role held, not expired, size at most twice the limit, an http(s) location. A location on a host other than LG U+'s MMSC is logged as such (no URL) and still downloaded, until device test M4 shows which hosts LG U+ uses. Go writes an empty PDU file, sets `st` = 0x81 (downloading) and asks `HOST_OP_MMS_DOWNLOAD`.
3. Result OK: Go decodes the m-retrieve-conf (at most 8 MiB, 32 parts, nested multiparts 2 deep, every length checked), stores the inbox row (`m_type=132`, parts, addresses, `replace_id` = the notification row, which the app deletes), then sends m-notifyresp-ind (automatic) or m-acknowledge-ind (manual) through `HOST_OP_MMS_SEND`; that result is ignored. The notification row goes as `DELETED`, the new row comes as `ADDED`.
4. Failure: `retr_st` = the MMSC's Retrieve-Status or 0xE0 (ours: transport), `st` cleared. Clients show Download (`DownloadMessage`). An automatic download that fails answers the notification with m-notifyresp-ind X-Mms-Status Deferred.
   Not downloaded at all (manual download, expired, too large, a bad location): the notification is answered Deferred right away, as AOSP's NotificationTransaction does. See `mms.md`.
5. The scan (at start, every 10 min, on role changes) processes `.result` files, fails sends and downloads without a result after 35 min (MmsService waits up to 30 min for the MMS network), resets rows left "downloading" by a dead process, downloads untried notifications, and removes PDU files no operation points to after 1 h.

Group participants: everyone in From, To and Cc but our numbers (`HostMmsConfigResponse.own_numbers`, `getLine1Number`). Without our numbers and with a single To, the thread is the sender alone; otherwise every To and Cc stays (a known limit).

Send (`SendMessage` with attachments, a subject, several numbers, `retry_id`, or text over 10 SMS parts while MMS is available):

- Checks: role, recipients (`model.NormalizeRecipients`, 20 at most), types (JPEG, PNG, GIF, vCard), attachments (5), text (2,000 bytes counted as EUC-KR: 2 per non-ASCII character), PDU size against the carrier config's `maxMessageSize` (LG U+ 1 MiB; Go does not recompress: clients reduce images first with `messages.mmsBudget`), 5 MMS and 20 messages a minute, `client_ref` dedupe.
- m-send-req: From insert-address-token, To `<number>/TYPE=PLMN` (the number as given), subject UTF-8, `multipart.related` with SMIL first (one image per slide, text on the first), UTF-8 text, 7-day expiry, no reports.
- Go stores the outbox row (`m_type=128`, `msg_box=4`, read) and asks `HOST_OP_MMS_SEND`. Result: Response-Status 0x80 moves it to sent with `m_id`; otherwise `resp_st` keeps the status (0x82 "MMS isn't available on this line" in `MmsState.detail`). No result after 10 min: "Waiting for the MMS network"; after 35 min: failed. A later OK still moves it to sent.
- Retry (`retry_id`): only a failed row; Go reads its parts (`HOST_OP_MMS_PART_DATA`), composes a new PDU with a new transaction id, and reuses the row.

Row status (Go owns the meaning; `mms.Delivery`, `mms.Download`): the app passes `st` as `raw_status`, `resp_st`/`retr_st` as `mms_status` (0 for null), `mms_pending` for `m_type=130`.

| Row | Client sees |
|---|---|
| 130, nothing set | Pending (auto) or Download |
| 130, `st` 0x81 | Downloading |
| 130, `retr_st` set, not 0x80 | Couldn't download, Download |
| 130, `exp` passed | Expired |
| 128, box 4, `resp_st` null | Sending |
| 128, box 4, `resp_st` not 0x80 | Not sent, Retry |
| box 2 | Sent |
| 132, box 1 | the message |

Reading: `HostMessagesRequest.include_mms` merges MMS rows with SMS. Thumbnails (JPEG, 320 px) go only with the rows a response or event carries, 1 MiB per response (clients keep gRPC's 4 MiB limit); the rest come by `GetMessagePart(thumbnail)`. `GetMessagePart`: 256 KiB chunks, 8 MiB per part, the part must belong to the message. `WatchMessages(all_boxes)` sends `DELETED` for rows that are gone: hinted rows (deletes, downloads) not found, and rows that left the newest-100 window and are not found by id (a row merely pushed out by newer ones is not deleted). `DeleteMessages`: keys or a thread, only as the SMS app.

## Set Up MMS APN (root)

`MessagingSettings.mms_apn`, off by default, acts only while Enable SMS is on (after the role step) and while idle; turning Enable SMS off undoes it first. `mms.APNProbeCommand` reads `content://telephony/carriers/preferapn` (or the one current LG U+ `internet.lguplus.co.kr` row when none is preferred) and the records. When the row lacks the `mms` type or the MMSC `http://omammsc.uplus.co.kr:9084` (no proxy; `mmsproxy`, `mmsport`, `apn` and the IMS row are never touched), Go records the original `type` and `mmsc` once in `/data/adb/scr01_voice/sms/apn.orig`, runs `content update ... --bind` (colons escaped as `\:`: android11's `Content.java` splits `--bind` with backslash escaping into exactly three parts), writes `apn.applied`, and reads the row back; a row that does not read what was written is put back and the state says "Couldn't set the MMS APN". Every pass checks again (Reset to default or a SIM swap removes it).

Undo: only when the row still reads what `apn.applied` says, `type` and `mmsc` (`mmsc:n:` for null) go back and both files go. If the user changed the row since, the files go and the state says so. Android re-establishes the data connection when the preferred APN changes, so the SCR01's internet may blip for a few seconds both ways.

Manual undo (uninstalling the companion leaves the row edited): Settings > Mobile networks > Access Point Names > Reset to default, or `content update --uri content://telephony/carriers --where _id=<id> --bind type:s:<type>` with the values in `apn.orig`.

`mms_user_agent` and `mms_uaprof_url` (empty by default) go to MmsService only as `configOverrides` (`userAgent`, `uaProfUrl`), for device test M3 if the MMSC refuses the device.

## Privacy

Logs carry no number and no message text. The setup's step logs mask 7+ digit runs. MMS logs carry no content location, transaction id, message id or address; the APN step logs only exit codes.
