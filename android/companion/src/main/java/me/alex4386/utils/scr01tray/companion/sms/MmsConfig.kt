package me.alex4386.utils.scr01tray.companion.sms

import android.content.Context
import android.telephony.SmsManager
import android.telephony.SubscriptionManager
import android.telephony.TelephonyManager
import me.alex4386.utils.scr01tray.proto.HostMmsConfigResponse

/**
 * What Android's MMS service will use: the carrier's limits, the User-Agent it sends, and
 * this SCR01's own numbers (to leave them out of group conversations). Nothing here is
 * logged: the numbers never, the User-Agent only as set or empty, by libscr01tray.
 */
object MmsConfig {
    fun read(context: Context): HostMmsConfigResponse {
        val sub = subscription()
        val response = HostMmsConfigResponse.newBuilder().setSubId(sub)
        @Suppress("DEPRECATION")
        val manager = if (SubscriptionManager.isValidSubscriptionId(sub)) SmsManager.getSmsManagerForSubscriptionId(sub) else SmsManager.getDefault()
        runCatching { manager.carrierConfigValues }.getOrNull()?.let { values ->
            response.setMaxMessageSize(values.getInt(SmsManager.MMS_CONFIG_MAX_MESSAGE_SIZE, 0).toLong())
            response.setMaxImageWidth(values.getInt(SmsManager.MMS_CONFIG_MAX_IMAGE_WIDTH, 0))
            response.setMaxImageHeight(values.getInt(SmsManager.MMS_CONFIG_MAX_IMAGE_HEIGHT, 0))
            response.setNotifyWapMmsc(values.getBoolean(SmsManager.MMS_CONFIG_NOTIFY_WAP_MMSC_ENABLED, false))
            values.getString(SmsManager.MMS_CONFIG_USER_AGENT)?.let { response.setUserAgent(it) }
            values.getString(SmsManager.MMS_CONFIG_UA_PROF_URL)?.let { response.setUaprofUrl(it) }
        }
        val telephony = context.getSystemService(TelephonyManager::class.java)?.let {
            if (SubscriptionManager.isValidSubscriptionId(sub)) it.createForSubscriptionId(sub) else it
        }
        if (telephony != null) {
            // Android's own values replace the carrier's when set (MmsRequest.ensureMmsConfigLoaded).
            runCatching { telephony.mmsUserAgent }.getOrNull()?.takeIf { it.isNotEmpty() }?.let { response.setUserAgent(it) }
            runCatching { telephony.mmsUAProfUrl }.getOrNull()?.takeIf { it.isNotEmpty() }?.let { response.setUaprofUrl(it) }
            runCatching { telephony.isDataEnabled }.getOrNull()?.let { response.setMobileData(it) }
        }
        response.addAllOwnNumbers(ownNumbers(context))
        return response.build()
    }

    /** The default SMS subscription, else the default one; -1 when there is none. */
    fun subscription(): Int {
        val sms = SubscriptionManager.getDefaultSmsSubscriptionId()
        if (SubscriptionManager.isValidSubscriptionId(sms)) return sms
        val any = SubscriptionManager.getDefaultSubscriptionId()
        return if (SubscriptionManager.isValidSubscriptionId(any)) any else SubscriptionManager.INVALID_SUBSCRIPTION_ID
    }

    /**
     * This SCR01's numbers as the SIM and the subscriptions know them (READ_SMS is enough
     * for both on Android 11). Often empty on data SIMs. Never logged.
     */
    @Suppress("DEPRECATION", "MissingPermission")
    fun ownNumbers(context: Context): List<String> {
        val numbers = LinkedHashSet<String>()
        runCatching {
            context.getSystemService(TelephonyManager::class.java)?.line1Number
        }.getOrNull()?.takeIf { it.isNotBlank() }?.let { numbers += it }
        runCatching {
            context.getSystemService(SubscriptionManager::class.java)?.activeSubscriptionInfoList
        }.getOrNull()?.forEach { info -> info.number?.takeIf { it.isNotBlank() }?.let { numbers += it } }
        return numbers.toList()
    }

    /**
     * A number as a key to compare: digits only, +82 as a leading 0. Only to tell this
     * SCR01's own numbers apart; libscr01tray does the real normalizing.
     */
    fun numberKey(address: String): String {
        var digits = address.filter { it.isDigit() }
        if (address.trimStart().startsWith("+82") && digits.startsWith("82")) digits = "0" + digits.substring(2)
        return digits
    }

    /** Whether an address is one of these own numbers. */
    fun isOwn(address: String, own: Collection<String>): Boolean {
        val key = numberKey(address)
        if (key.length < 7) return false
        return own.any { numberKey(it) == key }
    }
}
