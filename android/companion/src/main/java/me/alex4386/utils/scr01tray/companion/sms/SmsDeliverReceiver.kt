package me.alex4386.utils.scr01tray.companion.sms

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.provider.Telephony
import android.telephony.SubscriptionManager
import android.util.Log

/**
 * SMS_DELIVER: a text for the SMS app, which only comes while this app holds the SMS role.
 * The SMS app stores what it receives; Android does not. There is no SMS_RECEIVED
 * receiver, which would store each one twice.
 */
class SmsDeliverReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        if (intent.action != Telephony.Sms.Intents.SMS_DELIVER_ACTION) return
        val pending = goAsync()
        val app = context.applicationContext
        smsWork.execute {
            try {
                store(app, intent)
            } catch (e: Exception) {
                Log.i(TAG, "sms: not stored: ${e.javaClass.simpleName}")
            } finally {
                pending.finish()
            }
        }
    }

    private fun store(context: Context, intent: Intent) {
        val parts = Telephony.Sms.Intents.getMessagesFromIntent(intent)?.filterNotNull().orEmpty()
        if (parts.isEmpty()) return
        val format = intent.getStringExtra("format")
        SmsRole.rememberFormat(context, format)
        val first = parts[0]
        // A body Android cannot decode (KS C 5601 on 3GPP2) is null: stored empty for now.
        val undecodable = parts.any { it.messageBody == null }
        if (undecodable) Log.i(TAG, "sms: undecodable body, format=${format ?: "?"}")
        val body = parts.joinToString("") { it.messageBody.orEmpty() }
        val subId = intent.getIntExtra(
            SubscriptionManager.EXTRA_SUBSCRIPTION_INDEX,
            intent.getIntExtra("subscription", SubscriptionManager.INVALID_SUBSCRIPTION_ID),
        )
        val id = MessageStore.insertInbox(
            context,
            MessageStore.Received(
                address = first.displayOriginatingAddress.orEmpty(),
                body = body,
                dateSentMs = first.timestampMillis,
                subId = subId,
                serviceCenter = first.serviceCenterAddress,
                protocol = first.protocolIdentifier,
                replyPath = first.isReplyPathPresent,
            ),
        )
        Log.i(TAG, "sms: received parts=${parts.size} stored=${id != 0L}")
        notifyChanged(id)
    }
}
