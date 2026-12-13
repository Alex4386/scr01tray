package me.alex4386.utils.scr01tray.companion

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.pm.PackageInstaller
import android.util.Log
import java.io.File

/**
 * Updates without root: hands an APK to Android's installer, which shows its
 * confirmation on the SCR01's screen.
 */
class UpdateReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        val status = intent.getIntExtra(PackageInstaller.EXTRA_STATUS, PackageInstaller.STATUS_FAILURE)
        when (status) {
            PackageInstaller.STATUS_PENDING_USER_ACTION -> {
                @Suppress("DEPRECATION")
                val confirm = intent.getParcelableExtra<Intent>(Intent.EXTRA_INTENT) ?: return
                confirm.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
                // Opens by itself when SCR01 Tray allowed "display over other apps" at
                // install; a notification to tap otherwise.
                try {
                    context.startActivity(confirm)
                } catch (e: Exception) {
                    Log.i(TAG, "installer needs a tap: ${e.message}")
                }
                notify(context, confirm)
            }
            PackageInstaller.STATUS_SUCCESS -> Unit // MY_PACKAGE_REPLACED restarts the service
            else -> Log.w(TAG, "update failed: ${intent.getStringExtra(PackageInstaller.EXTRA_STATUS_MESSAGE)}")
        }
    }

    private fun notify(context: Context, confirm: Intent) {
        val manager = context.getSystemService(NotificationManager::class.java)
        manager.createNotificationChannel(
            NotificationChannel(CHANNEL, context.getString(R.string.update_channel), NotificationManager.IMPORTANCE_HIGH)
        )
        val tap = PendingIntent.getActivity(context, 0, confirm, PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT)
        manager.notify(
            NOTIFICATION,
            Notification.Builder(context, CHANNEL)
                .setSmallIcon(android.R.drawable.stat_sys_download_done)
                .setContentTitle(context.getString(R.string.update_ready))
                .setContentText(context.getString(R.string.update_tap))
                .setContentIntent(tap)
                .setAutoCancel(true)
                .build()
        )
    }

    companion object {
        private const val TAG = "SCR01Companion"
        private const val CHANNEL = "update"
        private const val NOTIFICATION = 2

        /** Writes the APK into an installer session and commits it. */
        fun install(context: Context, path: String) {
            val installer = context.packageManager.packageInstaller
            val params = PackageInstaller.SessionParams(PackageInstaller.SessionParams.MODE_FULL_INSTALL)
            params.setAppPackageName(context.packageName)
            val id = installer.createSession(params)
            installer.openSession(id).use { session ->
                val file = File(path)
                file.inputStream().use { input ->
                    session.openWrite("companion.apk", 0, file.length()).use { output ->
                        input.copyTo(output)
                        session.fsync(output)
                    }
                }
                val done = PendingIntent.getBroadcast(
                    context, id, Intent(context, UpdateReceiver::class.java),
                    PendingIntent.FLAG_MUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
                )
                session.commit(done.intentSender)
            }
        }
    }
}
