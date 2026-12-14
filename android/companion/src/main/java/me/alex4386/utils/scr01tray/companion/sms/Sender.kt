package me.alex4386.utils.scr01tray.companion.sms

import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.net.Uri
import android.provider.Telephony
import android.telephony.SmsManager
import android.telephony.SubscriptionManager
import android.util.Log
import me.alex4386.utils.scr01tray.companion.CompanionHost
import me.alex4386.utils.scr01tray.proto.HostSendSmsResponse
import java.util.concurrent.ExecutorService
import java.util.concurrent.Executors
import java.util.concurrent.atomic.AtomicInteger

/** Where the SMS receivers do their provider work: one at a time, off the main thread. */
internal val smsWork: ExecutorService = Executors.newSingleThreadExecutor()

internal const val TAG = "SCR01Companion"

/** Tells libscr01tray a row changed, so clients watching messages hear of it at once. */
internal fun notifyChanged(id: Long) {
    runCatching { CompanionHost.messagesChanged(id) }.onFailure { Log.d(TAG, "sms: changed: ${it.message}") }
}

/**
 * Sends SMS with Android's SmsManager, on the default SMS subscription. The recipient and
 * body come checked: libscr01tray normalizes the number and counts the parts first.
 */
object Sender {
    const val EXTRA_PART = "part"
    const val EXTRA_PARTS = "parts"

    // For PendingIntents of sends without a row (another app is the SMS app).
    private val nonce = AtomicInteger()

    /**
     * Sends one SMS, in parts when long. While this app is the SMS app it writes the outbox row
     * itself (Android does not for the SMS app), and the sent and delivered receivers move it
     * along; otherwise Android writes the row, and the id is 0.
     */
    fun sendSms(context: Context, address: String, body: String): HostSendSmsResponse {
        require(address.isNotBlank()) { "no recipient" }
        require(body.isNotEmpty()) { "no text" }
        runCatching { MessageStore.expireStale(context) }

        var sub = SubscriptionManager.getDefaultSmsSubscriptionId()
        @Suppress("DEPRECATION")
        val manager = if (SubscriptionManager.isValidSubscriptionId(sub)) {
            SmsManager.getSmsManagerForSubscriptionId(sub)
        } else {
            sub = -1
            SmsManager.getDefault()
        }
        val threadId = Telephony.Threads.getOrCreateThreadId(context, address)
        val id = if (SmsRole.held(context)) MessageStore.insertOutbox(context, address, body, threadId, sub) else 0L
        val parts = manager.divideMessage(body)
        val count = parts.size

        try {
            val key = if (id != 0L) id else nonce.incrementAndGet().toLong()
            val sent = ArrayList<PendingIntent>(count)
            val delivered = ArrayList<PendingIntent>(count)
            for (index in 0 until count) {
                sent += pending(context, SentReceiver::class.java, id, key, index, count)
                delivered += pending(context, DeliveredReceiver::class.java, id, key, index, count)
            }
            if (count == 1) {
                manager.sendTextMessage(address, null, parts[0], sent[0], delivered[0])
            } else {
                manager.sendMultipartTextMessage(address, null, parts, sent, delivered)
            }
        } catch (e: Exception) {
            runCatching { MessageStore.markFailed(context, id, -1) }
            Log.i(TAG, "sms: send failed: ${e.javaClass.simpleName}")
            throw e
        } finally {
            if (id != 0L) notifyChanged(id)
        }
        Log.i(TAG, "sms: sending parts=$count stored=${id != 0L}")
        return HostSendSmsResponse.newBuilder().setId(id).setThreadId(threadId).setParts(count).build()
    }

    private fun pending(context: Context, receiver: Class<*>, id: Long, key: Long, index: Int, count: Int): PendingIntent {
        // The data makes each send's intents distinct; the extras say which part.
        val data = Uri.parse("content://sms/$id").buildUpon().appendQueryParameter("k", key.toString()).build()
        val intent = Intent(context, receiver).setData(data).putExtra(EXTRA_PART, index).putExtra(EXTRA_PARTS, count)
        val code = ((key * 16 + index) and 0x7fffffff).toInt()
        // Mutable: SmsManager fills in the delivery report's pdu and format, and a failed part's
        // errorCode, which an immutable intent would drop. Safe, as the intent names its
        // (not exported) receiver. Android 11 ignores the flag; mutable is its default.
        return PendingIntent.getBroadcast(context, code, intent, PendingIntent.FLAG_MUTABLE or PendingIntent.FLAG_UPDATE_CURRENT)
    }

    /** Sends stuck in the outbox fail: at the service's start. */
    fun expireStale(context: Context) {
        runCatching { MessageStore.expireStale(context) }
            .onSuccess { if (it > 0) Log.i(TAG, "sms: $it stuck sends failed") }
            .onFailure { Log.d(TAG, "sms: expire: ${it.javaClass.simpleName}") }
    }

    /** The row id in a sent or delivered intent's data; 0 without a row. */
    internal fun rowId(intent: Intent): Long = intent.data?.pathSegments?.lastOrNull()?.toLongOrNull() ?: 0L
}
