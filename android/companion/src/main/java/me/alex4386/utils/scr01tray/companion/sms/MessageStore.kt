package me.alex4386.utils.scr01tray.companion.sms

import android.content.ContentValues
import android.content.Context
import android.database.Cursor
import android.net.Uri
import android.provider.Telephony
import me.alex4386.utils.scr01tray.proto.Conversation
import me.alex4386.utils.scr01tray.proto.HostConversationsRequest
import me.alex4386.utils.scr01tray.proto.HostConversationsResponse
import me.alex4386.utils.scr01tray.proto.HostMessagesRequest
import me.alex4386.utils.scr01tray.proto.HostMessagesResponse
import me.alex4386.utils.scr01tray.proto.MessageBox
import me.alex4386.utils.scr01tray.proto.MessageKind
import me.alex4386.utils.scr01tray.proto.MmsNotification
import me.alex4386.utils.scr01tray.proto.SmsMessage

/**
 * Every read and write of Android's SMS provider. The rows go to libscr01tray raw: what the
 * provider's columns mean (delivery, how a number is written) is the library's to say.
 * Writes only take while this app is the SMS app; otherwise Android drops them silently.
 */
object MessageStore {
    private val SMS: Uri = Telephony.Sms.CONTENT_URI
    private val INBOX: Uri = Telephony.Sms.Inbox.CONTENT_URI
    private val MMS: Uri = Telephony.Mms.CONTENT_URI
    private val CONVERSATIONS: Uri = Uri.parse("content://mms-sms/conversations?simple=true")
    private val ADDRESSES: Uri = Uri.parse("content://mms-sms/canonical-addresses")

    // Telephony.BaseMmsColumns: m-notification-ind, and the FROM address type.
    private const val MMS_NOTIFICATION = 130
    private const val ADDRESS_FROM = 137
    private const val UTF8 = 106

    private val PROJECTION = arrayOf(
        Telephony.Sms._ID, Telephony.Sms.THREAD_ID, Telephony.Sms.ADDRESS, Telephony.Sms.DATE,
        Telephony.Sms.DATE_SENT, Telephony.Sms.BODY, Telephony.Sms.READ, Telephony.Sms.TYPE,
        Telephony.Sms.STATUS, Telephony.Sms.ERROR_CODE,
    )

    /** Rows newest first. The inbox alone unless the request names a conversation, ids or every box. */
    fun messages(context: Context, request: HostMessagesRequest): HostMessagesResponse {
        val limit = if (request.limit > 0) request.limit else Int.MAX_VALUE
        val allBoxes = request.allBoxes || request.threadId != 0L || request.idsCount > 0
        val where = mutableListOf<String>()
        val args = mutableListOf<String>()
        if (request.threadId != 0L) {
            where += "${Telephony.Sms.THREAD_ID} = ?"
            args += request.threadId.toString()
        }
        if (request.beforeDateMs != 0L) {
            where += "${Telephony.Sms.DATE} < ?"
            args += request.beforeDateMs.toString()
        }
        if (request.idsCount > 0) {
            where += "${Telephony.Sms._ID} IN (${request.idsList.joinToString(",") { "?" }})"
            args += request.idsList.map { it.toString() }
        }
        val rows = mutableListOf<SmsMessage>()
        val resolver = context.contentResolver
        resolver.query(
            if (allBoxes) SMS else INBOX, PROJECTION,
            where.joinToString(" AND ").ifEmpty { null }, args.toTypedArray().ifEmpty { null },
            "${Telephony.Sms.DATE} DESC",
        )?.use { cursor ->
            while (rows.size < limit && cursor.moveToNext()) rows += sms(cursor)
        } ?: throw SecurityException("SMS provider unavailable")

        // A conversation also shows the MMS that came in and wait for the next build to download.
        if (request.threadId != 0L && request.idsCount == 0) {
            rows += pendingMms(context, request.threadId, request.beforeDateMs, limit)
            rows.sortByDescending { it.dateMs }
        }
        return HostMessagesResponse.newBuilder().addAllMessages(rows.take(limit)).build()
    }

    private fun sms(cursor: Cursor): SmsMessage = SmsMessage.newBuilder()
        .setId(cursor.getLong(0))
        .setThreadId(cursor.getLong(1))
        .setAddress(cursor.getString(2).orEmpty())
        .setDateMs(cursor.getLong(3))
        .setDateSentMs(cursor.getLong(4))
        .setBody(cursor.getString(5).orEmpty())
        .setRead(cursor.getInt(6) == 1)
        .setBox(MessageBox.forNumber(cursor.getInt(7)) ?: MessageBox.MESSAGE_BOX_UNSPECIFIED)
        .setRawStatus(if (cursor.isNull(8)) -1 else cursor.getInt(8))
        .setErrorCode(cursor.getInt(9))
        .setKind(MessageKind.MESSAGE_KIND_SMS)
        .build()

    private fun pendingMms(context: Context, threadId: Long, beforeMs: Long, limit: Int): List<SmsMessage> {
        val where = StringBuilder("${Telephony.Mms.MESSAGE_TYPE} = $MMS_NOTIFICATION AND ${Telephony.Mms.THREAD_ID} = ?")
        val args = mutableListOf(threadId.toString())
        if (beforeMs != 0L) {
            // The MMS table counts in seconds.
            where.append(" AND ${Telephony.Mms.DATE} < ?")
            args += (beforeMs / 1000).toString()
        }
        val projection = arrayOf(Telephony.Mms._ID, Telephony.Mms.DATE, Telephony.Mms.READ, Telephony.Mms.EXPIRY)
        val rows = mutableListOf<SmsMessage>()
        runCatching {
            context.contentResolver.query(MMS, projection, where.toString(), args.toTypedArray(), "${Telephony.Mms.DATE} DESC")?.use { cursor ->
                while (rows.size < limit && cursor.moveToNext()) {
                    val id = cursor.getLong(0)
                    rows += SmsMessage.newBuilder()
                        .setId(id)
                        .setThreadId(threadId)
                        .setAddress(mmsSender(context, id))
                        .setDateMs(cursor.getLong(1) * 1000)
                        .setRead(cursor.getInt(2) == 1)
                        .setBox(MessageBox.MESSAGE_BOX_INBOX)
                        .setKind(MessageKind.MESSAGE_KIND_MMS)
                        .setRawStatus(-1)
                        .setMmsPending(true)
                        .setMmsExpiryMs(cursor.getLong(3) * 1000)
                        .build()
                }
            }
        }
        return rows
    }

    private fun mmsSender(context: Context, id: Long): String =
        context.contentResolver.query(
            Uri.parse("content://mms/$id/addr"), arrayOf(Telephony.Mms.Addr.ADDRESS),
            "${Telephony.Mms.Addr.TYPE} = $ADDRESS_FROM", null, null,
        )?.use { if (it.moveToFirst()) it.getString(0).orEmpty() else "" } ?: ""

    /** Conversations newest first, with their unread counts and whether the last send failed. */
    fun conversations(context: Context, request: HostConversationsRequest): HostConversationsResponse {
        val resolver = context.contentResolver
        val limit = if (request.limit > 0) request.limit else Int.MAX_VALUE

        val addresses = HashMap<Long, String>()
        resolver.query(ADDRESSES, arrayOf("_id", "address"), null, null, null)?.use { cursor ->
            while (cursor.moveToNext()) addresses[cursor.getLong(0)] = cursor.getString(1).orEmpty()
        }

        val unread = HashMap<Long, Int>()
        resolver.query(
            SMS, arrayOf(Telephony.Sms.THREAD_ID),
            "${Telephony.Sms.READ} = 0 AND ${Telephony.Sms.TYPE} = ${Telephony.Sms.MESSAGE_TYPE_INBOX}", null, null,
        )?.use { cursor ->
            while (cursor.moveToNext()) unread.merge(cursor.getLong(0), 1) { a, b -> a + b }
        }
        runCatching {
            resolver.query(
                MMS, arrayOf(Telephony.Mms.THREAD_ID),
                "${Telephony.Mms.READ} = 0 AND ${Telephony.Mms.MESSAGE_TYPE} = $MMS_NOTIFICATION", null, null,
            )?.use { cursor ->
                while (cursor.moveToNext()) unread.merge(cursor.getLong(0), 1) { a, b -> a + b }
            }
        }

        // The newest failed send per conversation: the last message failed when it is as new
        // as the conversation.
        val failed = HashMap<Long, Long>()
        resolver.query(
            SMS, arrayOf(Telephony.Sms.THREAD_ID, Telephony.Sms.DATE),
            "${Telephony.Sms.TYPE} = ${Telephony.Sms.MESSAGE_TYPE_FAILED}", null, null,
        )?.use { cursor ->
            while (cursor.moveToNext()) failed.merge(cursor.getLong(0), cursor.getLong(1)) { a, b -> maxOf(a, b) }
        }

        val response = HostConversationsResponse.newBuilder()
        val projection = arrayOf("_id", "date", "message_count", "recipient_ids", "snippet")
        val selection = if (request.threadId != 0L) "_id = ?" else null
        val args = if (request.threadId != 0L) arrayOf(request.threadId.toString()) else null
        resolver.query(CONVERSATIONS, projection, selection, args, "date DESC")?.use { cursor ->
            while (response.conversationsCount < limit && cursor.moveToNext()) {
                val count = cursor.getInt(2)
                // Threads Android has not cleaned up yet.
                if (count == 0) continue
                val id = cursor.getLong(0)
                val date = cursor.getLong(1)
                val recipients = cursor.getString(3).orEmpty().split(' ').mapNotNull { it.toLongOrNull() }
                response.addConversations(
                    Conversation.newBuilder()
                        .setThreadId(id)
                        .addAllAddresses(recipients.mapNotNull { addresses[it] })
                        .setSnippet(cursor.getString(4).orEmpty())
                        .setDateMs(date)
                        .setUnread(unread[id] ?: 0)
                        .setMessageCount(count)
                        .setLastFailed((failed[id] ?: Long.MIN_VALUE) >= date)
                )
            }
        } ?: throw SecurityException("SMS provider unavailable")
        return response.build()
    }

    /** A received SMS, already stored when the same one came in the last 10 minutes. Its id. */
    fun insertInbox(context: Context, sms: Received): Long {
        val resolver = context.contentResolver
        val since = System.currentTimeMillis() - 10 * 60_000
        resolver.query(
            INBOX, arrayOf(Telephony.Sms._ID),
            "${Telephony.Sms.ADDRESS} = ? AND ${Telephony.Sms.DATE_SENT} = ? AND ${Telephony.Sms.BODY} = ? AND ${Telephony.Sms.DATE} > ?",
            arrayOf(sms.address, sms.dateSentMs.toString(), sms.body, since.toString()), null,
        )?.use { if (it.moveToFirst()) return it.getLong(0) }

        val values = ContentValues().apply {
            put(Telephony.Sms.ADDRESS, sms.address)
            put(Telephony.Sms.BODY, sms.body)
            put(Telephony.Sms.DATE, System.currentTimeMillis())
            put(Telephony.Sms.DATE_SENT, sms.dateSentMs)
            put(Telephony.Sms.READ, 0)
            put(Telephony.Sms.SEEN, 0)
            put(Telephony.Sms.SUBSCRIPTION_ID, sms.subId)
            sms.serviceCenter?.let { put(Telephony.Sms.SERVICE_CENTER, it) }
            put(Telephony.Sms.PROTOCOL, sms.protocol)
            put(Telephony.Sms.REPLY_PATH_PRESENT, if (sms.replyPath) 1 else 0)
            if (sms.address.isNotEmpty()) {
                put(Telephony.Sms.THREAD_ID, Telephony.Threads.getOrCreateThreadId(context, sms.address))
            }
        }
        val uri = resolver.insert(INBOX, values) ?: return 0
        return uri.lastPathSegment?.toLongOrNull() ?: 0
    }

    /** What SmsDeliverReceiver stores. */
    class Received(
        val address: String,
        val body: String,
        val dateSentMs: Long,
        val subId: Int,
        val serviceCenter: String?,
        val protocol: Int,
        val replyPath: Boolean,
    )

    /**
     * Marks a conversation's (or these SMS ids') unread rows read. The count changed; 0 when
     * this app is not the SMS app, as Android then drops the write.
     */
    fun markRead(context: Context, threadId: Long, ids: List<Long>): Int {
        if (threadId == 0L && ids.isEmpty()) return 0
        val values = ContentValues().apply {
            put(Telephony.Sms.READ, 1)
            put(Telephony.Sms.SEEN, 1)
        }
        val resolver = context.contentResolver
        var updated = 0
        if (threadId != 0L) {
            updated += resolver.update(SMS, values, "${Telephony.Sms.READ} = 0 AND ${Telephony.Sms.THREAD_ID} = ?", arrayOf(threadId.toString()))
            updated += runCatching {
                resolver.update(MMS, values, "${Telephony.Mms.READ} = 0 AND ${Telephony.Mms.THREAD_ID} = ?", arrayOf(threadId.toString()))
            }.getOrDefault(0)
        }
        if (ids.isNotEmpty()) {
            updated += resolver.update(
                SMS, values,
                "${Telephony.Sms.READ} = 0 AND ${Telephony.Sms._ID} IN (${ids.joinToString(",") { "?" }})",
                ids.map { it.toString() }.toTypedArray(),
            )
        }
        return updated
    }

    /**
     * An MMS notification, stored as Android's own SMS app does before it downloads: a pdu row
     * of type m-notification-ind and its sender. Nothing is downloaded in this build, so the
     * MMSC keeps the message until it expires. Its id, the stored one when the transaction is
     * already there.
     */
    fun insertMmsNotification(context: Context, notification: MmsNotification, subId: Int): Long {
        val resolver = context.contentResolver
        if (notification.transactionId.isNotEmpty()) {
            resolver.query(MMS, arrayOf(Telephony.Mms._ID), "${Telephony.Mms.TRANSACTION_ID} = ?", arrayOf(notification.transactionId), null)
                ?.use { if (it.moveToFirst()) return it.getLong(0) }
        }
        val sender = notification.sender
        val values = ContentValues().apply {
            put(Telephony.Mms.MESSAGE_TYPE, MMS_NOTIFICATION)
            put(Telephony.Mms.CONTENT_LOCATION, notification.contentLocation)
            put(Telephony.Mms.TRANSACTION_ID, notification.transactionId)
            put(Telephony.Mms.EXPIRY, notification.expiryMs / 1000)
            put(Telephony.Mms.MESSAGE_SIZE, notification.size)
            if (notification.subject.isNotEmpty()) {
                put(Telephony.Mms.SUBJECT, notification.subject)
                put(Telephony.Mms.SUBJECT_CHARSET, UTF8)
            }
            put(Telephony.Mms.MESSAGE_BOX, Telephony.Mms.MESSAGE_BOX_INBOX)
            put(Telephony.Mms.READ, 0)
            put(Telephony.Mms.SEEN, 0)
            put(Telephony.Mms.DATE, System.currentTimeMillis() / 1000)
            put(Telephony.Mms.SUBSCRIPTION_ID, subId)
            if (sender.isNotEmpty()) put(Telephony.Mms.THREAD_ID, Telephony.Threads.getOrCreateThreadId(context, sender))
        }
        val uri = resolver.insert(Telephony.Mms.Inbox.CONTENT_URI, values) ?: return 0
        val id = uri.lastPathSegment?.toLongOrNull() ?: return 0
        if (sender.isNotEmpty()) {
            resolver.insert(Uri.parse("content://mms/$id/addr"), ContentValues().apply {
                put(Telephony.Mms.Addr.ADDRESS, sender)
                put(Telephony.Mms.Addr.TYPE, ADDRESS_FROM)
                put(Telephony.Mms.Addr.CHARSET, UTF8)
                put(Telephony.Mms.Addr.MSG_ID, id)
            })
        }
        return id
    }

    /** A send's row in the outbox, pending its delivery report (status 32). Its id. */
    fun insertOutbox(context: Context, address: String, body: String, threadId: Long, subId: Int): Long {
        val values = ContentValues().apply {
            put(Telephony.Sms.ADDRESS, address)
            put(Telephony.Sms.BODY, body)
            put(Telephony.Sms.DATE, System.currentTimeMillis())
            put(Telephony.Sms.READ, 1)
            put(Telephony.Sms.SEEN, 1)
            put(Telephony.Sms.TYPE, Telephony.Sms.MESSAGE_TYPE_OUTBOX)
            put(Telephony.Sms.THREAD_ID, threadId)
            put(Telephony.Sms.SUBSCRIPTION_ID, subId)
            put(Telephony.Sms.STATUS, Telephony.Sms.STATUS_PENDING)
        }
        val uri = context.contentResolver.insert(Telephony.Sms.Outbox.CONTENT_URI, values) ?: return 0
        return uri.lastPathSegment?.toLongOrNull() ?: 0
    }

    /** Failed: type 5 with Android's result code. */
    fun markFailed(context: Context, id: Long, errorCode: Int) {
        if (id == 0L) return
        context.contentResolver.update(
            SMS,
            ContentValues().apply {
                put(Telephony.Sms.TYPE, Telephony.Sms.MESSAGE_TYPE_FAILED)
                put(Telephony.Sms.ERROR_CODE, errorCode)
            },
            "${Telephony.Sms._ID} = ?", arrayOf(id.toString()),
        )
    }

    /** Sent, once every part went: outbox to sent. A failed row stays failed. */
    fun markSent(context: Context, id: Long) {
        if (id == 0L) return
        context.contentResolver.update(
            SMS,
            ContentValues().apply { put(Telephony.Sms.TYPE, Telephony.Sms.MESSAGE_TYPE_SENT) },
            "${Telephony.Sms._ID} = ? AND ${Telephony.Sms.TYPE} = ${Telephony.Sms.MESSAGE_TYPE_OUTBOX}", arrayOf(id.toString()),
        )
    }

    /** The delivery report's status, raw, as AOSP's Messaging writes it. */
    fun setStatus(context: Context, id: Long, status: Int) {
        if (id == 0L) return
        context.contentResolver.update(
            SMS, ContentValues().apply { put(Telephony.Sms.STATUS, status) },
            "${Telephony.Sms._ID} = ?", arrayOf(id.toString()),
        )
    }

    /**
     * Sends still in the outbox after 3 minutes failed (error -1): stuck behind Android's
     * "send many messages?" dialog, which nobody on the SCR01 answers, or lost in a restart.
     */
    fun expireStale(context: Context): Int {
        val before = System.currentTimeMillis() - 3 * 60_000
        return context.contentResolver.update(
            SMS,
            ContentValues().apply {
                put(Telephony.Sms.TYPE, Telephony.Sms.MESSAGE_TYPE_FAILED)
                put(Telephony.Sms.ERROR_CODE, -1)
            },
            "${Telephony.Sms.TYPE} = ${Telephony.Sms.MESSAGE_TYPE_OUTBOX} AND ${Telephony.Sms.DATE} < ?",
            arrayOf(before.toString()),
        )
    }
}
