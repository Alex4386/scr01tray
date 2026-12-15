package me.alex4386.utils.scr01tray.companion.sms

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.telephony.SmsManager
import android.util.Log
import com.google.protobuf.ByteString
import me.alex4386.utils.scr01tray.companion.CompanionHost
import me.alex4386.utils.scr01tray.companion.CompanionService
import me.alex4386.utils.scr01tray.proto.HostMmsResultRequest
import java.io.File

/**
 * The MMS service's result for a send or download (not exported: only this app's
 * PendingIntents reach it). The result is written to files/mms/<uuid>.result first, so it
 * survives the process dying; then libscr01tray reads it, now if it runs, else when the
 * companion starts.
 */
class MmsResultReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        val code = resultCode
        val pending = goAsync()
        val app = context.applicationContext
        smsWork.execute {
            try {
                handle(app, intent, code)
            } catch (e: Exception) {
                Log.i(TAG, "mms: result not kept: ${e.javaClass.simpleName}")
            } finally {
                pending.finish()
            }
        }
    }

    private fun handle(context: Context, intent: Intent, code: Int) {
        val file = intent.getStringExtra(MmsTransport.EXTRA_FILE).orEmpty()
        val pdu = MmsFiles.fileNamed(context, file) ?: return
        val download = intent.getBooleanExtra(MmsTransport.EXTRA_DOWNLOAD, false)
        val request = HostMmsResultRequest.newBuilder()
            .setPurposeValue(intent.getIntExtra(MmsTransport.EXTRA_PURPOSE, 0))
            .setFile(file)
            .setRowId(intent.getLongExtra(MmsTransport.EXTRA_ROW, 0))
            .setResultCode(code)
            .setHttpStatus(intent.getIntExtra(SmsManager.EXTRA_MMS_HTTP_STATUS, 0))
            .setDownload(download)
        intent.getByteArrayExtra(SmsManager.EXTRA_MMS_DATA)?.let { request.setData(ByteString.copyFrom(it)) }
        val result = request.build()
        write(resultFile(pdu), result.toByteArray())
        Log.i(TAG, "mms: result download=$download code=$code")
        val handled = runCatching { CompanionHost.mmsResult(result) }
            .onFailure { Log.i(TAG, "mms: result waits for the companion: ${it.javaClass.simpleName}") }
            .isSuccess
        if (!handled) runCatching { CompanionService.start(context) }
    }

    companion object {
        /** files/mms/<uuid>.result beside files/mms/<uuid>.pdu. */
        fun resultFile(pdu: File): File = File(pdu.parentFile, pdu.name.removeSuffix(".pdu") + ".result")

        /** Whole or not at all: a temporary file renamed into place. */
        private fun write(file: File, bytes: ByteArray) {
            file.parentFile?.mkdirs()
            val temp = File(file.parentFile, file.name + ".tmp")
            temp.writeBytes(bytes)
            if (!temp.renameTo(file)) {
                temp.delete()
                error("rename")
            }
        }
    }
}
