package me.alex4386.utils.scr01tray.companion

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent

/**
 * Start at Boot, and again after an update. Disabled when Start at Boot is off. Nothing about
 * the SMS role here: with Enable SMS on, libscr01tray takes the role again once the SMS overlay
 * is back after a restart.
 */
class BootReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        if (!Prefs.autoStart(context)) return
        CompanionService.start(context, fromBoot = intent.action == Intent.ACTION_BOOT_COMPLETED)
    }
}
