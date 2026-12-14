package me.alex4386.utils.scr01tray.companion.sms

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.util.Log
import android.telephony.SmsMessage as TelephonySmsMessage

/**
 * The network's delivery report for each part (not exported). The last part's status goes
 * into the row raw, as AOSP's Messaging writes it; libscr01tray says what it means.
 */
class DeliveredReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        val id = Sender.rowId(intent)
        val part = intent.getIntExtra(Sender.EXTRA_PART, 0)
        val parts = intent.getIntExtra(Sender.EXTRA_PARTS, 1)
        if (part != parts - 1) return
        val pdu = intent.getByteArrayExtra("pdu") ?: return
        val format = intent.getStringExtra("format")
        val pending = goAsync()
        val app = context.applicationContext
        smsWork.execute {
            try {
                val status = TelephonySmsMessage.createFromPdu(pdu, format)?.status
                if (status != null) {
                    MessageStore.setStatus(app, id, status)
                    Log.i(TAG, "sms: delivery status=$status")
                }
                notifyChanged(id)
            } catch (e: Exception) {
                Log.i(TAG, "sms: delivered: ${e.javaClass.simpleName}")
            } finally {
                pending.finish()
            }
        }
    }
}
