package me.alex4386.utils.scr01tray.companion.sms

import android.Manifest
import android.app.role.RoleManager
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.provider.Telephony
import android.telephony.TelephonyManager
import me.alex4386.utils.scr01tray.proto.HostMessagingStateResponse

/**
 * The SMS role: who holds it, whether this SCR01 has it at all, and Android's own dialog
 * to ask for it. Changing the role with root is libscr01tray's (Enable SMS); this only reads,
 * and nudges the role service with the RoleRefresh alias when the library asks.
 */
object SmsRole {
    /** What the SMS role needs granted, as the library's Enable SMS step grants them. */
    val PERMISSIONS = arrayOf(
        Manifest.permission.READ_SMS,
        Manifest.permission.RECEIVE_SMS,
        Manifest.permission.SEND_SMS,
        Manifest.permission.RECEIVE_MMS,
        Manifest.permission.RECEIVE_WAP_PUSH,
    )

    private const val ALIAS = "me.alex4386.utils.scr01tray.companion.sms.RoleRefresh"
    private const val PREFS = "sms"
    private const val FORMAT = "format"

    fun state(context: Context): HostMessagingStateResponse {
        val roles = context.getSystemService(RoleManager::class.java)
        val telephony = context.getSystemService(TelephonyManager::class.java)
        return HostMessagingStateResponse.newBuilder()
            .setDefaultPackage(runCatching { Telephony.Sms.getDefaultSmsPackage(context) }.getOrNull().orEmpty())
            .setRoleAvailable(runCatching { roles?.isRoleAvailable(RoleManager.ROLE_SMS) }.getOrNull() ?: false)
            .setRoleHeld(held(context))
            .setSmsCapable(telephony?.isSmsCapable ?: false)
            .addAllMissingPermissions(missing(context))
            .setSmsFormat(format(context))
            .build()
    }

    /** Whether this app is the SMS app: it then writes its own rows and may mark them read. */
    fun held(context: Context): Boolean {
        val roles = context.getSystemService(RoleManager::class.java)
        val byRole = runCatching { roles?.isRoleHeld(RoleManager.ROLE_SMS) }.getOrNull() ?: false
        return byRole || runCatching { Telephony.Sms.getDefaultSmsPackage(context) }.getOrNull() == context.packageName
    }

    fun missing(context: Context): List<String> =
        PERMISSIONS.filter { context.checkSelfPermission(it) != PackageManager.PERMISSION_GRANTED }
            .map { it.substringAfterLast('.') }

    /**
     * Android's dialog asking to make this the SMS app, when the role exists and someone else
     * (or nobody) holds it; null otherwise.
     */
    fun requestIntent(context: Context): Intent? {
        val roles = context.getSystemService(RoleManager::class.java) ?: return null
        val available = runCatching { roles.isRoleAvailable(RoleManager.ROLE_SMS) }.getOrDefault(false)
        if (!available || held(context)) return null
        return roles.createRequestRoleIntent(RoleManager.ROLE_SMS)
    }

    /**
     * Turns the RoleRefresh alias off and on again. Each change is a package change, on which
     * the role service looks at this app again: after the SMS overlay makes the SCR01 SMS
     * capable, that is what lists the role. Refused (false) while the SCR01 is not SMS capable.
     * Ends with the alias as the manifest has it.
     */
    fun refresh(context: Context): Boolean {
        val telephony = context.getSystemService(TelephonyManager::class.java)
        if (telephony?.isSmsCapable != true) return false
        val pm = context.packageManager
        val alias = ComponentName(context.packageName, ALIAS)
        pm.setComponentEnabledSetting(alias, PackageManager.COMPONENT_ENABLED_STATE_DISABLED, PackageManager.DONT_KILL_APP)
        Thread.sleep(500)
        pm.setComponentEnabledSetting(alias, PackageManager.COMPONENT_ENABLED_STATE_DEFAULT, PackageManager.DONT_KILL_APP)
        return true
    }

    /**
     * "3gpp" or "3gpp2", for counting parts. Android keeps the format SMS go out in to
     * itself; the format of the last SMS that came in is the best guess, then the radio's type.
     */
    fun format(context: Context): String {
        context.getSharedPreferences(PREFS, Context.MODE_PRIVATE).getString(FORMAT, null)?.let { return it }
        val type = context.getSystemService(TelephonyManager::class.java)?.phoneType
        return if (type == TelephonyManager.PHONE_TYPE_CDMA) "3gpp2" else "3gpp"
    }

    fun rememberFormat(context: Context, format: String?) {
        if (format != "3gpp" && format != "3gpp2") return
        val prefs = context.getSharedPreferences(PREFS, Context.MODE_PRIVATE)
        if (prefs.getString(FORMAT, null) != format) prefs.edit().putString(FORMAT, format).apply()
    }
}
