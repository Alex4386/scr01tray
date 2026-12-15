# MMS service notes

> This note may be out of date. The source comes first: read it before acting on anything here.

Written 2026-12-15 after a review of the MMS code. Nothing here has run on the SCR01 yet. The full flow (receive, download, send, rows, APN) is in `text-messages.md`; this note covers the contracts that are easy to break.

## HOST_OP_MMS_FIND

- Go asks it by `id` (the scan's retry of pending notifications, `DownloadMessage`), by `content_location` and by `transaction_id` (a repeated WAP push).
- `MessageStore.findMms` (Kotlin) looks up the first key that is set, in the order id, content location, transaction id, message id, and answers every field of `HostMmsFindResponse`: `id`, `message_type`, `status`, `retrieve_status`, `content_location`, `transaction_id`, `expiry_s`, `size`, `sub_id` (-1 when null), `box`.
- Go downloads with the answered `content_location`, `transaction_id` and `sub_id`. An answer without them marks the row failed and never asks MmsService. The Go tests' fake host answers every field, so only a device test catches a Kotlin side that answers less.

## Answering the MMSC

Every m-notification-ind gets an m-notifyresp-ind (OMA MMS ENC):

| Case | What is sent |
|---|---|
| Automatic download stored | notifyresp, Status Retrieved |
| Not downloaded now (Download MMS Automatically off, expired, more than twice the size limit, not http(s)) | notifyresp, Status Deferred, at once |
| Automatic download failed (MmsService error, the MMSC's Retrieve-Status, unreadable, not stored) | notifyresp, Status Deferred |
| Manual download stored | m-acknowledge-ind |

Nothing is sent without a transaction id, or when the companion is not the SMS app. The PDU goes to the notification's content location only when the carrier config says `NotifyWapMmsc`. Results of these sends are ignored (`ack` op files, removed by the scan).

## Uploads

`UploadAttachment` ids are single-use: `SendMessage` removes them when it returns, sent or not. The Go core uploads again for each `SendMessage` call (`uploadLarge`, over 512 KiB inline), so keeping them after a failed send would only fill the session's quota (10 uploads or 16 MiB, 30 minutes).

## Budget

`mms.Budget` answers an error whenever new images are asked for and there is no room for them (`BytesPerNewImage` would be 0). Clients treat `BytesPerNewImage` 0 as "no limit" only when the error is empty, so this case must carry an error.
