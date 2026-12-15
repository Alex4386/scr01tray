package me.alex4386.utils.scr01tray.companion.sms

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.provider.Telephony
import android.telephony.SubscriptionManager
import android.util.Log
import me.alex4386.utils.scr01tray.companion.CompanionHost
import me.alex4386.utils.scr01tray.companion.CompanionService

/**
 * WAP_PUSH_DELIVER: an MMS notification for the SMS app. libscr01tray reads the PDU, stores
 * the notification as a row waiting for download and starts the download (host.mmsReceived).
 * When the companion is not running (the process woke for this broadcast only), the row is
 * stored here as before and the companion, once started, downloads it.
 */
class MmsPushReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        if (intent.action != Telephony.Sms.Intents.WAP_PUSH_DELIVER_ACTION) return
        val pdu = intent.getByteArrayExtra("data") ?: return
        val subId = intent.getIntExtra(
            SubscriptionManager.EXTRA_SUBSCRIPTION_INDEX,
            intent.getIntExtra("subscription", SubscriptionManager.INVALID_SUBSCRIPTION_ID),
        )
        // The push SMS's originator; the PDU's From is what counts.
        val address = intent.getStringExtra("address").orEmpty()
        val pending = goAsync()
        val app = context.applicationContext
        smsWork.execute {
            try {
                val received = runCatching { CompanionHost.mmsReceived(pdu, subId, address) }
                if (received.isSuccess) {
                    val response = received.getOrThrow()
                    Log.i(TAG, "mms: notification stored=${response.id != 0L} download=${response.queuedDownload}")
                } else {
                    Log.i(TAG, "mms: companion not ready: ${received.exceptionOrNull()?.javaClass?.simpleName}")
                    val notification = CompanionHost.mmsNotification(pdu)
                    val id = MessageStore.insertMmsNotification(app, notification, subId)
                    Log.i(TAG, "mms: notification stored=${id != 0L}")
                    notifyChanged(0)
                    runCatching { CompanionService.start(app) }
                }
            } catch (e: Exception) {
                Log.i(TAG, "mms: notification not stored: ${e.javaClass.simpleName}")
            } finally {
                pending.finish()
            }
        }
    }
}
