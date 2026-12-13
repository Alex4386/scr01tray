package me.alex4386.utils.scr01tray.companion

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent

/** Start at Boot, and again after an update. Disabled when Start at Boot is off. */
class BootReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        if (!Prefs.autoStart(context)) return
        CompanionService.start(context, fromBoot = intent.action == Intent.ACTION_BOOT_COMPLETED)
    }
}
