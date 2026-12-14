package me.alex4386.utils.scr01tray.companion.sms

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.provider.Telephony
import android.telephony.SubscriptionManager
import android.util.Log
import me.alex4386.utils.scr01tray.companion.CompanionHost

/**
 * WAP_PUSH_DELIVER: an MMS notification for the SMS app. libscr01tray reads the PDU; the
 * notification is stored as a row waiting for download. This build downloads nothing and
 * sends no notify-response, so the MMSC keeps the message until it expires.
 */
class MmsPushReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        if (intent.action != Telephony.Sms.Intents.WAP_PUSH_DELIVER_ACTION) return
        val pdu = intent.getByteArrayExtra("data") ?: return
        val subId = intent.getIntExtra(
            SubscriptionManager.EXTRA_SUBSCRIPTION_INDEX,
            intent.getIntExtra("subscription", SubscriptionManager.INVALID_SUBSCRIPTION_ID),
        )
        val pending = goAsync()
        val app = context.applicationContext
        smsWork.execute {
            try {
                val notification = CompanionHost.mmsNotification(pdu)
                val id = MessageStore.insertMmsNotification(app, notification, subId)
                Log.i(TAG, "mms: notification stored=${id != 0L}")
                notifyChanged(0)
            } catch (e: Exception) {
                Log.i(TAG, "mms: notification not stored: ${e.javaClass.simpleName}")
            } finally {
                pending.finish()
            }
        }
    }
}
