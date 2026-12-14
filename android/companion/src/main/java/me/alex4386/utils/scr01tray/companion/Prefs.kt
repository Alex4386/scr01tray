package me.alex4386.utils.scr01tray.companion

import android.content.ComponentName
import android.content.Context
import android.content.pm.PackageManager

/** The companion's own settings. */
object Prefs {
    private const val FILE = "companion"
    private const val AUTO_START = "autoStart"
    private const val BOOT_VERIFIED = "bootVerified"
    private const val ALLOW_REMOTE = "allowRemote"

    private fun prefs(context: Context) = context.getSharedPreferences(FILE, Context.MODE_PRIVATE)

    /** Start at Boot: on unless turned off. */
    fun autoStart(context: Context) = prefs(context).getBoolean(AUTO_START, true)

    /** Also turns the boot receiver off, so Android does not wake the app for nothing. */
    fun setAutoStart(context: Context, on: Boolean) {
        prefs(context).edit().putBoolean(AUTO_START, on).apply()
        context.packageManager.setComponentEnabledSetting(
            ComponentName(context, BootReceiver::class.java),
            if (on) PackageManager.COMPONENT_ENABLED_STATE_DEFAULT else PackageManager.COMPONENT_ENABLED_STATE_DISABLED,
            PackageManager.DONT_KILL_APP,
        )
    }

    /** Whether the app has started by itself after a restart and served. */
    fun bootVerified(context: Context) = prefs(context).getBoolean(BOOT_VERIFIED, false)

    fun markBootVerified(context: Context) {
        prefs(context).edit().putBoolean(BOOT_VERIFIED, true).apply()
    }

    /**
     * Allow remote connections: listen on every network, not only the SCR01's Wi‑Fi. Off
     * unless turned on.
     */
    fun allowRemote(context: Context) = prefs(context).getBoolean(ALLOW_REMOTE, false)

    fun setAllowRemote(context: Context, on: Boolean) {
        prefs(context).edit().putBoolean(ALLOW_REMOTE, on).apply()
    }
}
