package me.alex4386.utils.scr01tray.companion.sms

import android.app.Activity
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.util.Log

/**
 * SmsManager's "sent" for each part of a send (not exported: only this app's PendingIntents
 * reach it). A failed part fails the row; the last part sent moves it to Sent.
 */
class SentReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        val result = resultCode
        val id = Sender.rowId(intent)
        val part = intent.getIntExtra(Sender.EXTRA_PART, 0)
        val parts = intent.getIntExtra(Sender.EXTRA_PARTS, 1)
        val pending = goAsync()
        val app = context.applicationContext
        smsWork.execute {
            try {
                if (result != Activity.RESULT_OK) {
                    Log.i(TAG, "sms: part ${part + 1}/$parts not sent: result=$result")
                    MessageStore.markFailed(app, id, result)
                } else if (part == parts - 1) {
                    MessageStore.markSent(app, id)
                }
                notifyChanged(id)
            } catch (e: Exception) {
                Log.i(TAG, "sms: sent: ${e.javaClass.simpleName}")
            } finally {
                pending.finish()
            }
        }
    }
}
