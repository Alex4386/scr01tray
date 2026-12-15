package me.alex4386.utils.scr01tray.companion.sms

import android.content.ContentValues
import android.content.Context
import android.database.Cursor
import android.net.Uri
import android.provider.Telephony
import com.google.protobuf.ByteString
import me.alex4386.utils.scr01tray.proto.Conversation
import me.alex4386.utils.scr01tray.proto.DeleteMessagesResponse
import me.alex4386.utils.scr01tray.proto.HostConversationsRequest
import me.alex4386.utils.scr01tray.proto.HostConversationsResponse
import me.alex4386.utils.scr01tray.proto.HostDeleteMessagesRequest
import me.alex4386.utils.scr01tray.proto.HostMessagesRequest
import me.alex4386.utils.scr01tray.proto.HostMessagesResponse
import me.alex4386.utils.scr01tray.proto.HostMmsFindRequest
import me.alex4386.utils.scr01tray.proto.HostMmsFindResponse
import me.alex4386.utils.scr01tray.proto.HostMmsPartDataRequest
import me.alex4386.utils.scr01tray.proto.HostMmsPartDataResponse
import me.alex4386.utils.scr01tray.proto.HostMmsStoreRequest
import me.alex4386.utils.scr01tray.proto.HostMmsStoreResponse
import me.alex4386.utils.scr01tray.proto.HostMmsUpdateRequest
import me.alex4386.utils.scr01tray.proto.HostThreadIdRequest
import me.alex4386.utils.scr01tray.proto.HostThreadIdResponse
import me.alex4386.utils.scr01tray.proto.MessageBox
import me.alex4386.utils.scr01tray.proto.MessageKind
import me.alex4386.utils.scr01tray.proto.MmsNotification
import me.alex4386.utils.scr01tray.proto.MmsPart
import me.alex4386.utils.scr01tray.proto.SmsMessage
import java.io.FileNotFoundException
import java.nio.ByteBuffer
import java.nio.charset.CodingErrorAction
import java.nio.charset.Charset

/**
 * Every read and write of Android's SMS and MMS provider. The rows go to libscr01tray raw:
 * what the provider's columns mean (delivery, download state, how a number is written) is
 * the library's to say. Writes only take while this app is the SMS app; otherwise Android
 * drops them silently.
 */
object MessageStore {
    private val SMS: Uri = Telephony.Sms.CONTENT_URI
    private val INBOX: Uri = Telephony.Sms.Inbox.CONTENT_URI
    private val MMS: Uri = Telephony.Mms.CONTENT_URI
    private val MMS_PARTS: Uri = Uri.parse("content://mms/part")
    private val CONVERSATIONS: Uri = Uri.parse("content://mms-sms/conversations?simple=true")
    private val ADDRESSES: Uri = Uri.parse("content://mms-sms/canonical-addresses")

    // PduHeaders: message types, address types, statuses.
    private const val MMS_SEND_REQ = 128
    private const val MMS_NOTIFICATION = 130
    private const val MMS_RETRIEVE_CONF = 132
    private const val ADDRESS_FROM = 137
    private const val ADDRESS_TO = 151
    private const val ADDRESS_CC = 130
    private const val ADDRESS_BCC = 129
    private const val RESPONSE_OK = 128
    private const val UTF8 = 106
    // What a sent message's FROM says (PduHeaders' insert-address-token).
    private const val INSERT_ADDRESS_TOKEN = "insert-address-token"

    private const val PART_CHUNK = 256 * 1024
    private const val PART_CHUNK_MAX = 1024 * 1024
    private const val THUMBNAIL_BUDGET = 1024L * 1024

    private val PROJECTION = arrayOf(
        Telephony.Sms._ID, Telephony.Sms.THREAD_ID, Telephony.Sms.ADDRESS, Telephony.Sms.DATE,
        Telephony.Sms.DATE_SENT, Telephony.Sms.BODY, Telephony.Sms.READ, Telephony.Sms.TYPE,
        Telephony.Sms.STATUS, Telephony.Sms.ERROR_CODE,
    )

    private val MMS_PROJECTION = arrayOf(
        Telephony.Mms._ID, Telephony.Mms.THREAD_ID, Telephony.Mms.DATE, Telephony.Mms.DATE_SENT,
        Telephony.Mms.READ, Telephony.Mms.MESSAGE_BOX, Telephony.Mms.MESSAGE_TYPE, Telephony.Mms.SUBJECT,
        Telephony.Mms.SUBJECT_CHARSET, Telephony.Mms.MESSAGE_SIZE, Telephony.Mms.EXPIRY, Telephony.Mms.STATUS,
        Telephony.Mms.RESPONSE_STATUS, Telephony.Mms.RETRIEVE_STATUS,
    )

    private val PART_PROJECTION = arrayOf(
        Telephony.Mms.Part._ID, Telephony.Mms.Part.MSG_ID, Telephony.Mms.Part.SEQ, Telephony.Mms.Part.CONTENT_TYPE,
        Telephony.Mms.Part.NAME, Telephony.Mms.Part.FILENAME, Telephony.Mms.Part.CONTENT_LOCATION,
        Telephony.Mms.Part.CONTENT_ID, Telephony.Mms.Part.TEXT,
    )

    /**
     * Rows newest first. The inbox alone unless the request names a conversation, ids or every
     * box. MMS rows (sent, received and waiting for download) only with include_mms; without
     * it a conversation still shows the MMS waiting for download, as before.
     */
    fun messages(context: Context, request: HostMessagesRequest): HostMessagesResponse {
        val limit = if (request.limit > 0) request.limit else Int.MAX_VALUE
        val byIds = request.idsCount > 0 || request.mmsIdsCount > 0
        val allBoxes = request.allBoxes || request.threadId != 0L || byIds
        val rows = mutableListOf<SmsMessage>()
        if (!byIds || request.idsCount > 0) rows += smsRows(context, request, allBoxes, limit)

        val withMms = request.includeMms || request.mmsIdsCount > 0
        if (withMms && (!byIds || request.mmsIdsCount > 0)) {
            rows += mmsRows(context, MmsQuery(request.threadId, request.beforeDateMs, !allBoxes, request.mmsIdsList, limit, notificationsOnly = false))
        } else if (!withMms && request.threadId != 0L && !byIds) {
            rows += mmsRows(context, MmsQuery(request.threadId, request.beforeDateMs, false, emptyList(), limit, notificationsOnly = true))
        }
        rows.sortByDescending { it.dateMs }
        var out = rows.take(limit)
        if (request.includeThumbnails) {
            out = withThumbnails(context, out, if (request.thumbnailBudget > 0) request.thumbnailBudget else THUMBNAIL_BUDGET)
        }
        return HostMessagesResponse.newBuilder().addAllMessages(out).build()
    }

    private fun smsRows(context: Context, request: HostMessagesRequest, allBoxes: Boolean, limit: Int): List<SmsMessage> {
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
        context.contentResolver.query(
            if (allBoxes) SMS else INBOX, PROJECTION,
            where.joinToString(" AND ").ifEmpty { null }, args.toTypedArray().ifEmpty { null },
            "${Telephony.Sms.DATE} DESC",
        )?.use { cursor ->
            while (rows.size < limit && cursor.moveToNext()) rows += sms(cursor)
        } ?: throw SecurityException("SMS provider unavailable")
        return rows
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

    private class MmsQuery(
        val threadId: Long,
        val beforeMs: Long,
        val inboxOnly: Boolean,
        val ids: List<Long>,
        val limit: Int,
        val notificationsOnly: Boolean,
    )

    /** One pdu row as read, before its addr and part rows. */
    private class MmsRow(
        val id: Long,
        val threadId: Long,
        val dateS: Long,
        val dateSentS: Long,
        val read: Boolean,
        val box: Int,
        val type: Int,
        val subject: String,
        val size: Long,
        val expiryS: Long,
        val status: Int?,
        val responseStatus: Int?,
        val retrieveStatus: Int?,
    )

    private class Address(val address: String, val type: Int)

    /**
     * MMS rows as SmsMessage: raw_status is the st column (-1 when null), mms_status the
     * Response-Status of a sent message or the Retrieve-Status of a received one (0 when
     * null). libscr01tray turns those into delivery and download state.
     */
    private fun mmsRows(context: Context, query: MmsQuery): List<SmsMessage> {
        val where = mutableListOf<String>()
        val args = mutableListOf<String>()
        where += if (query.notificationsOnly) {
            "${Telephony.Mms.MESSAGE_TYPE} = $MMS_NOTIFICATION"
        } else {
            "${Telephony.Mms.MESSAGE_TYPE} IN ($MMS_SEND_REQ, $MMS_NOTIFICATION, $MMS_RETRIEVE_CONF)"
        }
        // Drafts are no one's message yet.
        where += "${Telephony.Mms.MESSAGE_BOX} != ${Telephony.Mms.MESSAGE_BOX_DRAFTS}"
        if (query.threadId != 0L) {
            where += "${Telephony.Mms.THREAD_ID} = ?"
            args += query.threadId.toString()
        }
        if (query.beforeMs != 0L) {
            // The MMS table counts in seconds.
            where += "${Telephony.Mms.DATE} * 1000 < ?"
            args += query.beforeMs.toString()
        }
        if (query.inboxOnly) where += "${Telephony.Mms.MESSAGE_BOX} = ${Telephony.Mms.MESSAGE_BOX_INBOX}"
        if (query.ids.isNotEmpty()) {
            where += "${Telephony.Mms._ID} IN (${query.ids.joinToString(",") { "?" }})"
            args += query.ids.map { it.toString() }
        }
        val rows = mutableListOf<MmsRow>()
        runCatching {
            context.contentResolver.query(MMS, MMS_PROJECTION, where.joinToString(" AND "), args.toTypedArray(), "${Telephony.Mms.DATE} DESC")?.use { cursor ->
                while (rows.size < query.limit && cursor.moveToNext()) {
                    rows += MmsRow(
                        id = cursor.getLong(0),
                        threadId = cursor.getLong(1),
                        dateS = cursor.getLong(2),
                        dateSentS = cursor.getLong(3),
                        read = cursor.getInt(4) == 1,
                        box = cursor.getInt(5),
                        type = cursor.getInt(6),
                        subject = if (cursor.isNull(7)) "" else decodeStored(cursor.getString(7), cursor.getInt(8)),
                        size = cursor.getLong(9),
                        expiryS = cursor.getLong(10),
                        status = intOrNull(cursor, 11),
                        responseStatus = intOrNull(cursor, 12),
                        retrieveStatus = intOrNull(cursor, 13),
                    )
                }
            }
        }
        if (rows.isEmpty()) return emptyList()

        val own = MmsConfig.ownNumbers(context)
        val parts = parts(context, rows.filter { it.type != MMS_NOTIFICATION }.map { it.id })
        return rows.map { row ->
            val addresses = addresses(context, row.id)
            val rowParts = parts[row.id].orEmpty()
            val inbox = row.box == Telephony.Mms.MESSAGE_BOX_INBOX
            val from = addresses.firstOrNull { it.type == ADDRESS_FROM }?.address.orEmpty()
            val firstTo = addresses.firstOrNull { it.type == ADDRESS_TO }?.address.orEmpty()
            val others = LinkedHashMap<String, String>()
            for (a in addresses.sortedBy { if (it.type == ADDRESS_FROM) 0 else 1 }) {
                if (a.type == ADDRESS_BCC || a.address.isBlank() || a.address == INSERT_ADDRESS_TOKEN) continue
                if (MmsConfig.isOwn(a.address, own)) continue
                val key = MmsConfig.numberKey(a.address).ifEmpty { a.address.lowercase() }
                others.putIfAbsent(key, a.address)
            }
            val status = if (inbox) row.retrieveStatus else row.responseStatus
            SmsMessage.newBuilder()
                .setId(row.id)
                .setThreadId(row.threadId)
                .setAddress(if (inbox) from else firstTo)
                .setDateMs(row.dateS * 1000)
                .setDateSentMs(row.dateSentS * 1000)
                .setBody(rowParts.filter { it.contentType == "text/plain" }.joinToString("\n") { it.text })
                .setRead(row.read)
                .setBox(MessageBox.forNumber(row.box) ?: MessageBox.MESSAGE_BOX_UNSPECIFIED)
                .setKind(MessageKind.MESSAGE_KIND_MMS)
                .setRawStatus(row.status ?: -1)
                .setMmsStatus(status ?: 0)
                .setMmsPending(row.type == MMS_NOTIFICATION)
                .setMmsExpiryMs(if (row.expiryS > 0) row.expiryS * 1000 else 0)
                .setMmsSize(row.size)
                .setSubject(row.subject)
                .addAllParts(rowParts)
                .addAllAddresses(others.values)
                .build()
        }
    }

    private fun intOrNull(cursor: Cursor, column: Int): Int? = if (cursor.isNull(column)) null else cursor.getInt(column)

    private fun addresses(context: Context, id: Long): List<Address> {
        val list = mutableListOf<Address>()
        runCatching {
            context.contentResolver.query(
                Uri.parse("content://mms/$id/addr"), arrayOf(Telephony.Mms.Addr.ADDRESS, Telephony.Mms.Addr.TYPE, Telephony.Mms.Addr.CHARSET),
                null, null, "${Telephony.Mms.Addr._ID} ASC",
            )?.use { cursor ->
                while (cursor.moveToNext()) {
                    val raw = cursor.getString(0) ?: continue
                    list += Address(decodeStored(raw, cursor.getInt(2)), cursor.getInt(1))
                }
            }
        }
        return list
    }

    /** The parts of these rows, by row, in order, without SMIL; text inline, images sized. */
    private fun parts(context: Context, ids: List<Long>): Map<Long, List<MmsPart>> {
        val result = HashMap<Long, MutableList<MmsPart>>()
        // SQLite takes at most 999 arguments.
        for (chunk in ids.chunked(500)) {
            runCatching {
                context.contentResolver.query(
                    MMS_PARTS, PART_PROJECTION,
                    "${Telephony.Mms.Part.MSG_ID} IN (${chunk.joinToString(",") { "?" }})", chunk.map { it.toString() }.toTypedArray(),
                    "${Telephony.Mms.Part.MSG_ID}, ${Telephony.Mms.Part.SEQ}, ${Telephony.Mms.Part._ID}",
                )?.use { cursor ->
                    while (cursor.moveToNext()) {
                        val type = cursor.getString(3).orEmpty().lowercase()
                        if (type == "application/smil") continue
                        val id = cursor.getLong(0)
                        val text = if (type == "text/plain") cursor.getString(8).orEmpty() else ""
                        val part = MmsPart.newBuilder()
                            .setId(id)
                            .setContentType(type)
                            .setName(partName(cursor.getString(4), cursor.getString(5), cursor.getString(6), cursor.getString(7)))
                            .setText(text)
                            .setSize(if (type == "text/plain") text.toByteArray().size.toLong() else partSize(context, id))
                        if (MmsThumbnails.isImage(type)) {
                            MmsThumbnails.size(context, id)?.let { part.setWidth(it.width).setHeight(it.height) }
                        }
                        result.getOrPut(cursor.getLong(1)) { mutableListOf() } += part.build()
                    }
                }
            }
        }
        return result
    }

    private fun partName(name: String?, filename: String?, location: String?, contentId: String?): String {
        val chosen = listOf(name, filename, location, contentId?.trim('<', '>')).firstOrNull { !it.isNullOrBlank() }.orEmpty()
        // A name only, never a path; no control characters.
        return chosen.substringAfterLast('/').filter { it >= ' ' }.take(100)
    }

    private val partSizes = object : LinkedHashMap<Long, Long>(64, 0.75f, true) {
        override fun removeEldestEntry(eldest: MutableMap.MutableEntry<Long, Long>?): Boolean = size > 4096
    }

    /** A binary part's size in bytes; parts never change, so it is kept. */
    private fun partSize(context: Context, partId: Long): Long {
        synchronized(partSizes) { partSizes[partId]?.let { return it } }
        val size = runCatching {
            context.contentResolver.openFileDescriptor(MmsThumbnails.partUri(partId), "r")?.use { it.statSize }
        }.getOrNull() ?: return 0
        if (size >= 0) synchronized(partSizes) { partSizes[partId] = size }
        return maxOf(size, 0)
    }

    /** Thumbnails for image parts, newest message first, until the budget is spent. */
    private fun withThumbnails(context: Context, rows: List<SmsMessage>, budget: Long): List<SmsMessage> {
        var used = 0L
        return rows.map { row ->
            if (row.kind != MessageKind.MESSAGE_KIND_MMS || row.partsCount == 0 || used >= budget) return@map row
            val builder = row.toBuilder()
            for (index in 0 until builder.partsCount) {
                val part = builder.getParts(index)
                if (!MmsThumbnails.isImage(part.contentType) || used >= budget) continue
                val thumbnail = MmsThumbnails.get(context, part.id, part.size) ?: continue
                if (used + thumbnail.size > budget) continue
                used += thumbnail.size
                builder.setParts(index, part.toBuilder().setThumbnail(ByteString.copyFrom(thumbnail)))
            }
            builder.build()
        }
    }

    /**
     * Conversations newest first, with their unread counts, whether the last send failed,
     * whether they are groups and whether the newest message has an attachment.
     */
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
                "${Telephony.Mms.READ} = 0 AND ${Telephony.Mms.MESSAGE_BOX} = ${Telephony.Mms.MESSAGE_BOX_INBOX}" +
                    " AND ${Telephony.Mms.MESSAGE_TYPE} IN ($MMS_NOTIFICATION, $MMS_RETRIEVE_CONF)",
                null, null,
            )?.use { cursor ->
                while (cursor.moveToNext()) unread.merge(cursor.getLong(0), 1) { a, b -> a + b }
            }
        }

        // The newest failed send per conversation: the last message failed when it is as new
        // as the conversation. An MMS failed when the MMSC answered anything but OK.
        val failed = HashMap<Long, Long>()
        resolver.query(
            SMS, arrayOf(Telephony.Sms.THREAD_ID, Telephony.Sms.DATE),
            "${Telephony.Sms.TYPE} = ${Telephony.Sms.MESSAGE_TYPE_FAILED}", null, null,
        )?.use { cursor ->
            while (cursor.moveToNext()) failed.merge(cursor.getLong(0), cursor.getLong(1)) { a, b -> maxOf(a, b) }
        }
        runCatching {
            resolver.query(
                MMS, arrayOf(Telephony.Mms.THREAD_ID, Telephony.Mms.DATE),
                "${Telephony.Mms.MESSAGE_TYPE} = $MMS_SEND_REQ AND ${Telephony.Mms.MESSAGE_BOX} = ${Telephony.Mms.MESSAGE_BOX_OUTBOX}" +
                    " AND ${Telephony.Mms.RESPONSE_STATUS} IS NOT NULL AND ${Telephony.Mms.RESPONSE_STATUS} != $RESPONSE_OK",
                null, null,
            )?.use { cursor ->
                while (cursor.moveToNext()) failed.merge(cursor.getLong(0), cursor.getLong(1) * 1000) { a, b -> maxOf(a, b) }
            }
        }

        val response = HostConversationsResponse.newBuilder()
        val selection = if (request.threadId != 0L) "_id = ?" else null
        val args = if (request.threadId != 0L) arrayOf(request.threadId.toString()) else null
        // has_attachment is AOSP's threads column; a provider without it still lists.
        val projection = arrayOf("_id", "date", "message_count", "recipient_ids", "snippet", "has_attachment")
        val cursor = runCatching { resolver.query(CONVERSATIONS, projection, selection, args, "date DESC") }.getOrNull()
            ?: resolver.query(CONVERSATIONS, projection.copyOf(5).requireNoNulls(), selection, args, "date DESC")
        cursor?.use {
            val attachments = it.columnCount > 5
            while (response.conversationsCount < limit && it.moveToNext()) {
                val count = it.getInt(2)
                // Threads Android has not cleaned up yet.
                if (count == 0) continue
                val id = it.getLong(0)
                val date = it.getLong(1)
                val recipients = it.getString(3).orEmpty().split(' ').mapNotNull { r -> r.toLongOrNull() }
                response.addConversations(
                    Conversation.newBuilder()
                        .setThreadId(id)
                        .addAllAddresses(recipients.mapNotNull { r -> addresses[r] })
                        .setSnippet(it.getString(4).orEmpty())
                        .setDateMs(date)
                        .setUnread(unread[id] ?: 0)
                        .setMessageCount(count)
                        .setLastFailed((failed[id] ?: Long.MIN_VALUE) >= date)
                        .setGroup(recipients.size > 1)
                        .setHasAttachment(attachments && it.getInt(5) != 0)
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
     * Marks a conversation's (or these SMS and MMS ids') unread rows read. The count changed;
     * 0 when this app is not the SMS app, as Android then drops the write.
     */
    fun markRead(context: Context, threadId: Long, ids: List<Long>, mmsIds: List<Long> = emptyList()): Int {
        if (threadId == 0L && ids.isEmpty() && mmsIds.isEmpty()) return 0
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
        if (mmsIds.isNotEmpty()) {
            updated += runCatching {
                resolver.update(
                    MMS, values,
                    "${Telephony.Mms.READ} = 0 AND ${Telephony.Mms._ID} IN (${mmsIds.joinToString(",") { "?" }})",
                    mmsIds.map { it.toString() }.toTypedArray(),
                )
            }.getOrDefault(0)
        }
        return updated
    }

    /**
     * An MMS notification, stored as Android's own SMS app does before it downloads: a pdu row
     * of type m-notification-ind and its sender. The fallback while the companion is not
     * running; libscr01tray downloads it when it starts. Its id, the stored one when the
     * transaction is already there.
     */
    fun insertMmsNotification(context: Context, notification: MmsNotification, subId: Int): Long {
        val resolver = context.contentResolver
        if (notification.contentLocation.isNotEmpty()) {
            resolver.query(
                MMS, arrayOf(Telephony.Mms._ID),
                "${Telephony.Mms.MESSAGE_TYPE} = $MMS_NOTIFICATION AND ${Telephony.Mms.CONTENT_LOCATION} = ?", arrayOf(notification.contentLocation), null,
            )?.use { if (it.moveToFirst()) return it.getLong(0) }
        }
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
                put(Telephony.Mms.SUBJECT, encodeStored(notification.subject, UTF8))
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

    /**
     * Writes an MMS as libscr01tray planned it: the pdu row, its addr rows and its part rows
     * (text and SMIL in the text column, the rest written to the part's file). All or
     * nothing: a failure removes what was written. Then the row it replaces goes (the
     * notification a download replaces).
     */
    fun storeMms(context: Context, request: HostMmsStoreRequest): HostMmsStoreResponse {
        val resolver = context.contentResolver
        val threadAddresses = request.threadAddressesList.filter { it.isNotBlank() }.ifEmpty {
            request.addressesList.map { it.address }.filter { it.isNotBlank() && it != INSERT_ADDRESS_TOKEN }
        }
        val threadId = if (threadAddresses.isNotEmpty()) Telephony.Threads.getOrCreateThreadId(context, threadAddresses.toSet()) else 0L
        val values = ContentValues().apply {
            put(Telephony.Mms.MESSAGE_BOX, request.box)
            put(Telephony.Mms.MESSAGE_TYPE, request.messageType)
            put(Telephony.Mms.DATE, if (request.dateS > 0) request.dateS else System.currentTimeMillis() / 1000)
            if (request.dateSentS > 0) put(Telephony.Mms.DATE_SENT, request.dateSentS)
            if (request.messageId.isNotEmpty()) put(Telephony.Mms.MESSAGE_ID, request.messageId)
            if (request.transactionId.isNotEmpty()) put(Telephony.Mms.TRANSACTION_ID, request.transactionId)
            if (request.contentLocation.isNotEmpty()) put(Telephony.Mms.CONTENT_LOCATION, request.contentLocation)
            if (request.contentType.isNotEmpty()) put(Telephony.Mms.CONTENT_TYPE, request.contentType)
            if (request.subject.isNotEmpty()) {
                val charset = if (charsetOf(request.subjectCharset) != null) request.subjectCharset else UTF8
                put(Telephony.Mms.SUBJECT, encodeStored(request.subject, charset))
                put(Telephony.Mms.SUBJECT_CHARSET, charset)
            }
            if (request.size > 0) put(Telephony.Mms.MESSAGE_SIZE, request.size)
            if (request.expiryS > 0) put(Telephony.Mms.EXPIRY, request.expiryS)
            put(Telephony.Mms.READ, if (request.read) 1 else 0)
            put(Telephony.Mms.SEEN, if (request.read) 1 else 0)
            if (request.subId > 0) put(Telephony.Mms.SUBSCRIPTION_ID, request.subId)
            if (request.priority != 0) put(Telephony.Mms.PRIORITY, request.priority)
            messageClass(request.messageClass)?.let { put(Telephony.Mms.MESSAGE_CLASS, it) }
            if (request.status != 0) put(Telephony.Mms.STATUS, request.status)
            if (request.version != 0) put(Telephony.Mms.MMS_VERSION, request.version)
            if (threadId != 0L) put(Telephony.Mms.THREAD_ID, threadId)
        }
        val uri = resolver.insert(MMS, values) ?: throw IllegalStateException("MMS row not written")
        val id = uri.lastPathSegment?.toLongOrNull() ?: throw IllegalStateException("MMS row not written")
        try {
            for (address in request.addressesList) {
                val charset = if (address.charset != 0) address.charset else UTF8
                resolver.insert(Uri.parse("content://mms/$id/addr"), ContentValues().apply {
                    put(Telephony.Mms.Addr.ADDRESS, encodeStored(address.address, charset))
                    put(Telephony.Mms.Addr.TYPE, address.type)
                    put(Telephony.Mms.Addr.CHARSET, charset)
                    put(Telephony.Mms.Addr.MSG_ID, id)
                }) ?: throw IllegalStateException("MMS address not written")
            }
            var files = 0
            for (part in request.partsList) {
                val type = part.contentType.lowercase()
                val inline = type == "text/plain" || type == "application/smil"
                val charset = if (part.charset != 0) part.charset else if (inline) UTF8 else 0
                val partValues = ContentValues().apply {
                    put(Telephony.Mms.Part.SEQ, part.seq)
                    put(Telephony.Mms.Part.CONTENT_TYPE, type)
                    if (part.name.isNotEmpty()) {
                        put(Telephony.Mms.Part.NAME, part.name)
                        put(Telephony.Mms.Part.FILENAME, part.name)
                    }
                    if (charset != 0) put(Telephony.Mms.Part.CHARSET, charset)
                    if (part.contentId.isNotEmpty()) put(Telephony.Mms.Part.CONTENT_ID, part.contentId)
                    if (part.contentLocation.isNotEmpty()) put(Telephony.Mms.Part.CONTENT_LOCATION, part.contentLocation)
                    if (inline) put(Telephony.Mms.Part.TEXT, part.text.ifEmpty { decodeText(part.data.toByteArray(), part.charset) })
                }
                // The provider names a part's file by the millisecond (and its location):
                // two in the same millisecond would share one file.
                if (!inline && files++ > 0) Thread.sleep(2)
                val partUri = resolver.insert(Uri.parse("content://mms/$id/part"), partValues)
                    ?: throw IllegalStateException("MMS part not written")
                if (!inline) {
                    val partId = partUri.lastPathSegment?.toLongOrNull() ?: throw IllegalStateException("MMS part not written")
                    resolver.openOutputStream(MmsThumbnails.partUri(partId), "w")?.use { part.data.writeTo(it) }
                        ?: throw IllegalStateException("MMS part data not written")
                }
            }
        } catch (e: Exception) {
            runCatching { resolver.delete(Uri.parse("content://mms/$id"), null, null) }
            throw e
        }
        if (request.replaceId != 0L && request.replaceId != id) {
            runCatching { resolver.delete(Uri.parse("content://mms/${request.replaceId}"), null, null) }
        }
        return HostMmsStoreResponse.newBuilder().setId(id).setThreadId(threadId).build()
    }

    /** PduHeaders' message classes, as AOSP stores them (m_cls is text). */
    private fun messageClass(value: Int): String? = when (value) {
        128 -> "personal"
        129 -> "advertisement"
        130 -> "informational"
        131 -> "auto"
        else -> null
    }

    /** Changes a pdu row's box and statuses: 0 or empty leaves a column, the clear flags null it. */
    fun updateMms(context: Context, request: HostMmsUpdateRequest) {
        val values = ContentValues().apply {
            if (request.box != 0) put(Telephony.Mms.MESSAGE_BOX, request.box)
            if (request.messageId.isNotEmpty()) put(Telephony.Mms.MESSAGE_ID, request.messageId)
            if (request.clearResponseStatus) putNull(Telephony.Mms.RESPONSE_STATUS)
            else if (request.responseStatus != 0) put(Telephony.Mms.RESPONSE_STATUS, request.responseStatus)
            if (request.clearRetrieveStatus) putNull(Telephony.Mms.RETRIEVE_STATUS)
            else if (request.retrieveStatus != 0) put(Telephony.Mms.RETRIEVE_STATUS, request.retrieveStatus)
            if (request.clearStatus) putNull(Telephony.Mms.STATUS)
            else if (request.status != 0) put(Telephony.Mms.STATUS, request.status)
            if (request.dateS != 0L) put(Telephony.Mms.DATE, request.dateS)
        }
        if (values.size() == 0) return
        context.contentResolver.update(Uri.parse("content://mms/${request.id}"), values, null, null)
    }

    /**
     * A part's bytes from offset (at most 1 MiB at a time), or its thumbnail. "not found" for a
     * part that is gone or an image Android cannot read.
     */
    fun partData(context: Context, request: HostMmsPartDataRequest): HostMmsPartDataResponse {
        val resolver = context.contentResolver
        val partUri = MmsThumbnails.partUri(request.partId)
        var messageId = 0L
        var type = ""
        var name = ""
        var text: String? = null
        resolver.query(partUri, PART_PROJECTION, null, null, null)?.use { cursor ->
            if (!cursor.moveToFirst()) return@use
            messageId = cursor.getLong(1)
            type = cursor.getString(3).orEmpty().lowercase()
            name = partName(cursor.getString(4), cursor.getString(5), cursor.getString(6), cursor.getString(7))
            if (type == "text/plain" || type == "application/smil") text = cursor.getString(8).orEmpty()
        }
        if (messageId == 0L) throw FileNotFoundException("part not found")
        val response = HostMmsPartDataResponse.newBuilder().setContentType(type).setName(name).setMessageId(messageId)

        if (request.thumbnail) {
            if (!MmsThumbnails.isImage(type)) throw FileNotFoundException("thumbnail not found")
            val thumbnail = MmsThumbnails.get(context, request.partId, partSize(context, request.partId))
                ?: throw FileNotFoundException("thumbnail not found")
            return response.setData(ByteString.copyFrom(thumbnail)).setTotal(thumbnail.size.toLong()).setContentType("image/jpeg").build()
        }

        val wanted = when {
            request.length <= 0 -> PART_CHUNK
            else -> minOf(request.length, PART_CHUNK_MAX)
        }
        val offset = maxOf(request.offset, 0)
        text?.let {
            val bytes = it.toByteArray()
            val start = minOf(offset, bytes.size.toLong()).toInt()
            val end = minOf(start + wanted, bytes.size)
            return response.setData(ByteString.copyFrom(bytes, start, end - start)).setTotal(bytes.size.toLong()).build()
        }
        val total = partSize(context, request.partId)
        val data = resolver.openInputStream(partUri)?.use { input ->
            var skip = offset
            while (skip > 0) {
                val skipped = input.skip(skip)
                if (skipped <= 0) break
                skip -= skipped
            }
            val buffer = ByteArray(wanted)
            var read = 0
            while (read < wanted) {
                val n = input.read(buffer, read, wanted - read)
                if (n < 0) break
                read += n
            }
            ByteString.copyFrom(buffer, 0, read)
        } ?: throw FileNotFoundException("part not found")
        return response.setData(data).setTotal(total).build()
    }

    /**
     * Deletes SMS rows, MMS rows (with their parts and addresses) or a whole conversation.
     * The count Android removed; 0 when this app is not the SMS app.
     */
    fun delete(context: Context, request: HostDeleteMessagesRequest): DeleteMessagesResponse {
        val resolver = context.contentResolver
        var deleted = 0
        if (request.threadId != 0L) {
            deleted += resolver.delete(Uri.parse("content://mms-sms/conversations/${request.threadId}"), null, null)
        }
        for (chunk in request.smsIdsList.chunked(500)) {
            deleted += resolver.delete(SMS, "${Telephony.Sms._ID} IN (${chunk.joinToString(",") { "?" }})", chunk.map { it.toString() }.toTypedArray())
        }
        for (id in request.mmsIdsList) {
            // By id: the provider removes the parts' files and the addresses with the row.
            deleted += resolver.delete(Uri.parse("content://mms/$id"), null, null)
        }
        return DeleteMessagesResponse.newBuilder().setDeleted(deleted).build()
    }

    /** The conversation for a set of addresses, made when there is none. */
    fun threadId(context: Context, request: HostThreadIdRequest): HostThreadIdResponse {
        val addresses = request.addressesList.filter { it.isNotBlank() }.toSet()
        require(addresses.isNotEmpty()) { "no addresses" }
        return HostThreadIdResponse.newBuilder().setThreadId(Telephony.Threads.getOrCreateThreadId(context, addresses)).build()
    }

    /** An MMS row by id, then content location, then transaction id, then message id; id 0 when none. */
    fun findMms(context: Context, request: HostMmsFindRequest): HostMmsFindResponse {
        val keys = listOf(
            Telephony.Mms._ID to if (request.id > 0) request.id.toString() else "",
            Telephony.Mms.CONTENT_LOCATION to request.contentLocation,
            Telephony.Mms.TRANSACTION_ID to request.transactionId,
            Telephony.Mms.MESSAGE_ID to request.messageId,
        )
        val projection = arrayOf(
            Telephony.Mms._ID, Telephony.Mms.MESSAGE_TYPE, Telephony.Mms.STATUS, Telephony.Mms.RETRIEVE_STATUS,
            Telephony.Mms.CONTENT_LOCATION, Telephony.Mms.TRANSACTION_ID, Telephony.Mms.EXPIRY,
            Telephony.Mms.MESSAGE_SIZE, Telephony.Mms.SUBSCRIPTION_ID, Telephony.Mms.MESSAGE_BOX,
        )
        for ((column, value) in keys) {
            if (value.isEmpty()) continue
            context.contentResolver.query(MMS, projection, "$column = ?", arrayOf(value), "${Telephony.Mms._ID} DESC")?.use { cursor ->
                if (cursor.moveToFirst()) {
                    return HostMmsFindResponse.newBuilder()
                        .setId(cursor.getLong(0))
                        .setMessageType(cursor.getInt(1))
                        .setStatus(intOrNull(cursor, 2) ?: 0)
                        .setRetrieveStatus(intOrNull(cursor, 3) ?: 0)
                        .setContentLocation(cursor.getString(4) ?: "")
                        .setTransactionId(cursor.getString(5) ?: "")
                        .setExpiryS(if (cursor.isNull(6)) 0 else cursor.getLong(6))
                        .setSize(if (cursor.isNull(7)) 0 else cursor.getLong(7))
                        .setSubId(intOrNull(cursor, 8) ?: -1)
                        .setBox(intOrNull(cursor, 9) ?: 0)
                        .build()
                }
            }
        }
        return HostMmsFindResponse.getDefaultInstance()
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

    // Encoded strings (subject, addresses): AOSP's PduPersister keeps their raw bytes as an
    // ISO-8859-1 string beside the charset, and reads them back the same way.

    /** A MIBenum's charset; null for one this app does not know. */
    internal fun charsetOf(mib: Int): Charset? = when (mib) {
        106 -> Charsets.UTF_8
        3 -> Charsets.US_ASCII
        4 -> Charsets.ISO_8859_1
        1015 -> Charsets.UTF_16
        1013 -> Charsets.UTF_16BE
        1014 -> Charsets.UTF_16LE
        36, 38 -> runCatching { Charset.forName("EUC-KR") }.getOrNull()
        else -> null
    }

    /** A stored encoded string as text. A value that is not ISO bytes (written as text) stays. */
    internal fun decodeStored(value: String, mib: Int): String {
        if (value.any { it.code > 0xFF }) return value
        val bytes = value.toByteArray(Charsets.ISO_8859_1)
        return strictDecode(bytes, mib) ?: value
    }

    /** Text as AOSP stores an encoded string with this charset. */
    internal fun encodeStored(value: String, mib: Int): String =
        String(value.toByteArray(charsetOf(mib) ?: Charsets.UTF_8), Charsets.ISO_8859_1)

    /** A text part's bytes as text: its charset, else UTF-8 when valid, else EUC-KR. */
    internal fun decodeText(bytes: ByteArray, mib: Int): String =
        strictDecode(bytes, mib) ?: String(bytes, charsetOf(mib) ?: Charsets.UTF_8)

    private fun strictDecode(bytes: ByteArray, mib: Int): String? {
        val charsets = charsetOf(mib)?.let { listOf(it) }
            ?: listOfNotNull(Charsets.UTF_8, charsetOf(38))
        for (charset in charsets) {
            val decoded = runCatching {
                charset.newDecoder()
                    .onMalformedInput(CodingErrorAction.REPORT)
                    .onUnmappableCharacter(CodingErrorAction.REPORT)
                    .decode(ByteBuffer.wrap(bytes)).toString()
            }.getOrNull()
            if (decoded != null) return decoded
        }
        return null
    }
}
