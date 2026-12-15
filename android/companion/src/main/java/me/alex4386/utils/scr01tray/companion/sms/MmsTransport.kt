package me.alex4386.utils.scr01tray.companion.sms

import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.os.Bundle
import android.telephony.SmsManager
import android.telephony.SubscriptionManager
import android.util.Log
import me.alex4386.utils.scr01tray.proto.HostMmsDownloadRequest
import me.alex4386.utils.scr01tray.proto.HostMmsSendRequest
import java.io.FileNotFoundException

/**
 * Sends and downloads MMS through Android's MMS service (SmsManager). libscr01tray builds
 * and reads the PDUs; this only hands the file over. Each result comes to
 * MmsResultReceiver, maybe much later (Android waits up to 30 minutes for the MMS network).
 */
object MmsTransport {
    const val EXTRA_PURPOSE = "purpose"
    const val EXTRA_FILE = "file"
    const val EXTRA_ROW = "row"
    const val EXTRA_DOWNLOAD = "download"

    /** An m-send-req, m-notifyresp-ind or m-acknowledge-ind: POSTed to the MMSC. */
    fun send(context: Context, request: HostMmsSendRequest) {
        val file = MmsFiles.fileNamed(context, request.file) ?: throw IllegalArgumentException("not an MMS file")
        if (!file.isFile) throw FileNotFoundException("no PDU file")
        val intent = resultIntent(context, file.name, request.file, request.rowId, request.purposeValue, download = false)
        manager(request.subId).sendMultimediaMessage(
            context,
            MmsFiles.uri(context, file),
            request.locationUrl.ifEmpty { null },
            overrides(request.userAgent, request.uaprofUrl),
            intent,
        )
        Log.i(TAG, "mms: send handed over purpose=${request.purpose.number}")
    }

    /** An m-retrieve-conf, written by Android's MMS service into the (empty) file. */
    fun download(context: Context, request: HostMmsDownloadRequest) {
        require(request.locationUrl.startsWith("http://") || request.locationUrl.startsWith("https://")) { "not an MMS location" }
        val file = MmsFiles.fileNamed(context, request.file) ?: throw IllegalArgumentException("not an MMS file")
        file.parentFile?.mkdirs()
        if (!file.exists()) file.createNewFile()
        val intent = resultIntent(context, file.name, request.file, request.rowId, 0, download = true)
        manager(request.subId).downloadMultimediaMessage(
            context,
            request.locationUrl,
            MmsFiles.uri(context, file),
            overrides(request.userAgent, request.uaprofUrl),
            intent,
        )
        Log.i(TAG, "mms: download handed over")
    }

    @Suppress("DEPRECATION")
    private fun manager(subId: Int): SmsManager {
        var sub = subId
        if (!SubscriptionManager.isValidSubscriptionId(sub)) sub = SubscriptionManager.getDefaultSmsSubscriptionId()
        return if (SubscriptionManager.isValidSubscriptionId(sub)) SmsManager.getSmsManagerForSubscriptionId(sub) else SmsManager.getDefault()
    }

    /** Only what is set: an override wins over the carrier's and Android's own values. */
    private fun overrides(userAgent: String, uaProfUrl: String): Bundle? {
        if (userAgent.isEmpty() && uaProfUrl.isEmpty()) return null
        return Bundle().apply {
            if (userAgent.isNotEmpty()) putString(SmsManager.MMS_CONFIG_USER_AGENT, userAgent)
            if (uaProfUrl.isNotEmpty()) putString(SmsManager.MMS_CONFIG_UA_PROF_URL, uaProfUrl)
        }
    }

    private fun resultIntent(context: Context, name: String, file: String, rowId: Long, purpose: Int, download: Boolean): PendingIntent {
        // The data makes each request's intent distinct; the extras say what it was.
        val data = MmsFiles.uri(context, MmsFiles.directory(context).resolve(name)).buildUpon()
            .appendQueryParameter("p", purpose.toString())
            .appendQueryParameter("d", if (download) "1" else "0")
            .build()
        val intent = Intent(context, MmsResultReceiver::class.java)
            .setData(data)
            .putExtra(EXTRA_PURPOSE, purpose)
            .putExtra(EXTRA_FILE, file)
            .putExtra(EXTRA_ROW, rowId)
            .putExtra(EXTRA_DOWNLOAD, download)
        val code = (name.hashCode() * 31 + purpose * 2 + if (download) 1 else 0) and 0x7fffffff
        // Mutable: the MMS service fills in the m-send-conf and the HTTP status. Safe, as the
        // intent names its (not exported) receiver.
        return PendingIntent.getBroadcast(context, code, intent, PendingIntent.FLAG_MUTABLE or PendingIntent.FLAG_UPDATE_CURRENT)
    }
}
