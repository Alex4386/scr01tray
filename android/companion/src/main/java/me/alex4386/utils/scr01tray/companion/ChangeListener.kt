package me.alex4386.utils.scr01tray.companion

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.database.ContentObserver
import android.net.Uri
import android.os.Handler
import android.os.Looper
import android.provider.Telephony
import android.telephony.PhoneStateListener
import android.telephony.ServiceState
import android.telephony.SignalStrength
import android.telephony.TelephonyManager
import android.util.Log
import me.alex4386.utils.scr01tray.proto.Call
import me.alex4386.utils.scr01tray.proto.HostChange
import java.util.concurrent.Executors

/**
 * Tells libscr01tray when Android says the readings changed, so signed-in clients
 * hear of it at once: the signal, the service (and with it the SIM), the battery and
 * power, a new or changed SMS or MMS, and the SMS app. The streams also read on their own every few seconds, which
 * covers anything these miss.
 */
class ChangeListener(private val context: Context) {
    private val main = Handler(Looper.getMainLooper())
    // One at a time, off the main thread: the call is quick, but it is JNI.
    private val calls = Executors.newSingleThreadExecutor()
    private val telephony = context.getSystemService(TelephonyManager::class.java)

    private fun changed(change: HostChange) {
        calls.execute {
            runCatching { CompanionHost.changed(change) }
                .onFailure { Log.d(TAG, "changed: ${it.message}") }
        }
    }

    // PhoneStateListener, not TelephonyCallback: the SCR01 runs Android 11 (API 30).
    @Suppress("DEPRECATION")
    private val phone = object : PhoneStateListener(context.mainExecutor) {
        override fun onSignalStrengthsChanged(signalStrength: SignalStrength?) = changed(HostChange.HOST_CHANGE_STATUS)
        override fun onServiceStateChanged(serviceState: ServiceState?) = changed(HostChange.HOST_CHANGE_STATUS)
        override fun onDataConnectionStateChanged(state: Int, networkType: Int) = changed(HostChange.HOST_CHANGE_STATUS)
    }

    // The call, on its own listener: it needs READ_PHONE_STATE, and its number
    // READ_CALL_LOG, which a refusal must not cost the signal listener.
    @Suppress("DEPRECATION")
    private val call = object : PhoneStateListener(context.mainExecutor) {
        private var ringing = false

        override fun onCallStateChanged(state: Int, phoneNumber: String?) {
            val builder = Call.newBuilder().setSinceMs(System.currentTimeMillis()).setNumber(phoneNumber.orEmpty())
            when (state) {
                TelephonyManager.CALL_STATE_RINGING -> {
                    ringing = true
                    builder.setState(Call.State.STATE_RINGING).setIncoming(true)
                }
                TelephonyManager.CALL_STATE_OFFHOOK -> builder.setState(Call.State.STATE_ACTIVE).setIncoming(ringing)
                else -> {
                    ringing = false
                    builder.setState(Call.State.STATE_IDLE)
                }
            }
            val update = builder.build()
            // For the call audio log; never the number.
            Log.i(TAG, "call state ${stateName(state)} incoming=${update.incoming}")
            calls.execute {
                runCatching { CompanionHost.call(update) }.onFailure { Log.d(TAG, "call: ${it.message}") }
            }
        }
    }

    private val power = object : BroadcastReceiver() {
        // ACTION_BATTERY_CHANGED comes on every level, temperature and plug change.
        private var last = ""
        override fun onReceive(context: Context, intent: Intent) {
            val key = listOf(
                intent.getIntExtra("level", -1), intent.getIntExtra("status", -1), intent.getIntExtra("plugged", -1)
            ).joinToString()
            if (intent.action == Intent.ACTION_BATTERY_CHANGED && key == last) return
            last = key
            changed(HostChange.HOST_CHANGE_STATUS)
        }
    }

    private val messages = object : ContentObserver(main) {
        override fun onChange(selfChange: Boolean, uri: Uri?) = changed(HostChange.HOST_CHANGE_MESSAGES)
    }

    // The SMS app changed (to or from this app), or, while this is the SMS app, another app
    // wrote to the SMS provider.
    private val smsApp = object : BroadcastReceiver() {
        override fun onReceive(context: Context, intent: Intent) = when (intent.action) {
            Telephony.Sms.Intents.ACTION_EXTERNAL_PROVIDER_CHANGE -> changed(HostChange.HOST_CHANGE_MESSAGES)
            else -> changed(HostChange.HOST_CHANGE_MESSAGING_STATE)
        }
    }

    @Suppress("DEPRECATION")
    fun start() {
        runCatching {
            telephony?.listen(
                phone,
                PhoneStateListener.LISTEN_SIGNAL_STRENGTHS or PhoneStateListener.LISTEN_SERVICE_STATE or
                    PhoneStateListener.LISTEN_DATA_CONNECTION_STATE,
            )
        }.onFailure { Log.i(TAG, "no phone listener: ${it.message}") }
        runCatching { telephony?.listen(call, PhoneStateListener.LISTEN_CALL_STATE) }
            .onFailure { Log.i(TAG, "no call listener: ${it.message}") }
        context.registerReceiver(power, IntentFilter().apply {
            addAction(Intent.ACTION_BATTERY_CHANGED)
            addAction(Intent.ACTION_POWER_CONNECTED)
            addAction(Intent.ACTION_POWER_DISCONNECTED)
        })
        // Needs READ_SMS, which the install grants; without it there is nothing to watch.
        runCatching {
            context.contentResolver.registerContentObserver(Uri.parse("content://sms"), true, messages)
        }.onFailure { Log.i(TAG, "no SMS observer: ${it.message}") }
        // MMS rows (and conversations), which the SMS observer does not see.
        runCatching {
            context.contentResolver.registerContentObserver(Uri.parse("content://mms-sms/"), true, messages)
        }.onFailure { Log.i(TAG, "no MMS observer: ${it.message}") }
        // Exported: Android sends them; Android 11 ignores the flag.
        context.registerReceiver(smsApp, IntentFilter().apply {
            addAction(Telephony.Sms.Intents.ACTION_DEFAULT_SMS_PACKAGE_CHANGED)
            addAction(Telephony.Sms.Intents.ACTION_EXTERNAL_PROVIDER_CHANGE)
        }, Context.RECEIVER_EXPORTED)
    }

    @Suppress("DEPRECATION")
    fun stop() {
        runCatching { telephony?.listen(phone, PhoneStateListener.LISTEN_NONE) }
        runCatching { telephony?.listen(call, PhoneStateListener.LISTEN_NONE) }
        runCatching { context.unregisterReceiver(power) }
        runCatching { context.unregisterReceiver(smsApp) }
        runCatching { context.contentResolver.unregisterContentObserver(messages) }
        calls.shutdown()
    }

    private companion object {
        const val TAG = "SCR01Companion"

        fun stateName(state: Int) = when (state) {
            TelephonyManager.CALL_STATE_RINGING -> "RINGING"
            TelephonyManager.CALL_STATE_OFFHOOK -> "OFFHOOK"
            else -> "IDLE"
        }
    }
}
