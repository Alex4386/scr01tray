package me.alex4386.utils.scr01tray.companion

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.Service
import android.content.Context
import android.content.Intent
import android.content.pm.ServiceInfo
import android.os.Build
import android.os.Handler
import android.os.IBinder
import android.os.Looper
import android.util.Log
import me.alex4386.utils.scr01tray.core.Libscr01tray
import java.io.File
import kotlin.concurrent.thread

/**
 * Keeps the Go server running. Android needs a foreground service, and so a
 * notification, for it to stay up.
 */
class CompanionService : Service() {
    private val handler = Handler(Looper.getMainLooper())
    private var started = false
    private var fromBoot = false
    private var changes: ChangeListener? = null

    // The hotspot's address comes up late and changes when it restarts.
    private val check = object : Runnable {
        override fun run() {
            thread {
                val restart = !started || runCatching { CompanionHost.state().needsRestart }.getOrDefault(true)
                if (restart) start()
            }
            handler.postDelayed(this, 30_000)
        }
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        if (intent?.getBooleanExtra(EXTRA_BOOT, false) == true) fromBoot = true
        startForeground()
        handler.removeCallbacks(check)
        handler.post(check)
        return START_STICKY
    }

    override fun onCreate() {
        super.onCreate()
        Libscr01tray.setHost(AppHost(applicationContext))
        changes = ChangeListener(applicationContext).also { it.start() }
    }

    private fun start() {
        copyVoiceOverlay()
        started = try {
            CompanionHost.start(filesDir.absolutePath, applicationInfo.nativeLibraryDir, applicationInfo.sourceDir)
            true
        } catch (e: Exception) {
            Log.i(TAG, "not serving yet: ${e.message}")
            false
        }
        // Started by itself after a restart, and serving: ADB is not needed again.
        if (started && fromBoot) Prefs.markBootVerified(this)
        notificationManager().notify(NOTIFICATION, notification())
    }

    /**
     * The voice overlay goes where the library looks for it, the data directory; the
     * library checks its SHA before using it.
     */
    private fun copyVoiceOverlay() {
        runCatching {
            // A few KB, and compressed in the APK, so no openFd for its length.
            val bytes = assets.open(VOICE_OVERLAY).use { it.readBytes() }
            val file = File(filesDir, VOICE_OVERLAY)
            // By content: an updated overlay may have the same size.
            if (!file.exists() || !file.readBytes().contentEquals(bytes)) file.writeBytes(bytes)
        }.onFailure { Log.i(TAG, "no voice overlay: ${it.message}") }
    }

    override fun onDestroy() {
        changes?.stop()
        changes = null
        handler.removeCallbacks(check)
        thread {
            runCatching { CompanionHost.stop() }
            Libscr01tray.setHost(null)
            // A call's codecs close as its session winds down, which can be after this.
            AmrWbCodecs.closeAll()
        }
        super.onDestroy()
    }

    override fun onBind(intent: Intent?): IBinder? = null

    private fun startForeground() {
        val manager = notificationManager()
        manager.createNotificationChannel(
            NotificationChannel(CHANNEL, getString(R.string.channel_name), NotificationManager.IMPORTANCE_MIN)
        )
        if (Build.VERSION.SDK_INT >= 34) {
            startForeground(NOTIFICATION, notification(), ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE)
        } else {
            startForeground(NOTIFICATION, notification())
        }
    }

    private fun notification(): Notification {
        val text = if (started) getString(R.string.notification_text) else getString(R.string.notification_waiting)
        return Notification.Builder(this, CHANNEL)
            .setSmallIcon(android.R.drawable.stat_sys_data_bluetooth)
            .setContentTitle(getString(R.string.notification_title))
            .setContentText(text)
            .setOngoing(true)
            .build()
    }

    private fun notificationManager() = getSystemService(NotificationManager::class.java)

    companion object {
        private const val TAG = "SCR01Companion"
        private const val CHANNEL = "companion"
        private const val NOTIFICATION = 1

        private const val EXTRA_BOOT = "fromBoot"
        private const val VOICE_OVERLAY = "voice-cinnamon.apk"

        fun start(context: Context, fromBoot: Boolean = false) {
            context.startForegroundService(
                Intent(context, CompanionService::class.java).putExtra(EXTRA_BOOT, fromBoot)
            )
        }
    }
}
