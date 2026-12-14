package me.alex4386.utils.scr01tray.companion.sms

import android.app.Service
import android.content.Intent
import android.os.IBinder
import android.util.Log
import kotlin.concurrent.thread

/**
 * RESPOND_VIA_MESSAGE: the phone app's quick reply to a ringing call, which the SMS app sends.
 * The SMS role requires it; on the SCR01 nobody uses it.
 */
class RespondViaMessageService : Service() {
    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        val text = intent?.getStringExtra(Intent.EXTRA_TEXT).orEmpty()
        val recipients = intent?.data?.let { ComposeActivity.recipients(it) }.orEmpty()
        if (text.isEmpty() || recipients.isEmpty()) {
            stopSelf(startId)
            return START_NOT_STICKY
        }
        val app = applicationContext
        thread {
            for (to in recipients) {
                runCatching { Sender.sendSms(app, to, text) }
                    .onFailure { Log.i(TAG, "sms: quick reply: ${it.javaClass.simpleName}") }
            }
            stopSelf(startId)
        }
        return START_NOT_STICKY
    }

    override fun onBind(intent: Intent?): IBinder? = null
}
