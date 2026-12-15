package me.alex4386.utils.scr01tray.companion

import android.Manifest
import android.app.usage.NetworkStatsManager
import android.content.pm.PackageManager
import android.os.Bundle
import android.provider.CallLog
import android.telecom.TelecomManager
import android.telecom.VideoProfile
import android.telephony.TelephonyManager
import android.content.Context
import android.content.Intent
import android.net.ConnectivityManager
import android.net.Uri
import android.util.Log
import me.alex4386.utils.scr01tray.companion.sms.MessageStore
import me.alex4386.utils.scr01tray.companion.sms.MmsConfig
import me.alex4386.utils.scr01tray.companion.sms.MmsTransport
import me.alex4386.utils.scr01tray.companion.sms.Sender
import me.alex4386.utils.scr01tray.companion.sms.SmsRole
import me.alex4386.utils.scr01tray.core.Host
import me.alex4386.utils.scr01tray.proto.HostAnswerCallResponse
import me.alex4386.utils.scr01tray.proto.HostBootResponse
import me.alex4386.utils.scr01tray.proto.CallLogEntry
import me.alex4386.utils.scr01tray.proto.HostCallLogRequest
import me.alex4386.utils.scr01tray.proto.HostCallLogResponse
import me.alex4386.utils.scr01tray.proto.HostCallsResponse
import me.alex4386.utils.scr01tray.proto.HostCodecCloseRequest
import me.alex4386.utils.scr01tray.proto.HostCodecOpenRequest
import me.alex4386.utils.scr01tray.proto.HostCodecProcessRequest
import me.alex4386.utils.scr01tray.proto.HostEndCallResponse
import me.alex4386.utils.scr01tray.proto.HostPlaceCallRequest
import me.alex4386.utils.scr01tray.proto.HostInstallRequest
import me.alex4386.utils.scr01tray.proto.HostMessagesRequest
import me.alex4386.utils.scr01tray.proto.HostConversationsRequest
import me.alex4386.utils.scr01tray.proto.HostDeleteMessagesRequest
import me.alex4386.utils.scr01tray.proto.HostMmsDownloadRequest
import me.alex4386.utils.scr01tray.proto.HostMmsFindRequest
import me.alex4386.utils.scr01tray.proto.HostMmsPartDataRequest
import me.alex4386.utils.scr01tray.proto.HostMmsSendRequest
import me.alex4386.utils.scr01tray.proto.HostMmsStoreRequest
import me.alex4386.utils.scr01tray.proto.HostMmsUpdateRequest
import me.alex4386.utils.scr01tray.proto.HostThreadIdRequest
import me.alex4386.utils.scr01tray.proto.HostOp
import me.alex4386.utils.scr01tray.proto.HostRoleRefreshResponse
import me.alex4386.utils.scr01tray.proto.HostSendSmsRequest
import me.alex4386.utils.scr01tray.proto.HostUsageRequest
import me.alex4386.utils.scr01tray.proto.HostUsageResponse
import me.alex4386.utils.scr01tray.proto.MarkReadRequest
import me.alex4386.utils.scr01tray.proto.MarkReadResponse

/**
 * What only the app can answer the library: the SMS and MMS provider, SmsManager (SMS and
 * Android's MMS service) and the SMS role,
 * its own settings, Android's installer, Telecom and MediaCodec (AMR-WB, Opus).
 */
class AppHost(private val context: Context) : Host {
    override fun handle(op: Int, request: ByteArray): ByteArray = when (HostOp.forNumber(op)) {
        HostOp.HOST_OP_MESSAGES -> MessageStore.messages(context, HostMessagesRequest.parseFrom(request)).toByteArray()
        HostOp.HOST_OP_MESSAGING_STATE -> SmsRole.state(context).toByteArray()
        HostOp.HOST_OP_CONVERSATIONS -> MessageStore.conversations(context, HostConversationsRequest.parseFrom(request)).toByteArray()
        HostOp.HOST_OP_SEND_SMS -> HostSendSmsRequest.parseFrom(request).let {
            Sender.sendSms(context, it.address, it.body).toByteArray()
        }
        HostOp.HOST_OP_MARK_READ -> MarkReadRequest.parseFrom(request).let {
            MarkReadResponse.newBuilder().setUpdated(MessageStore.markRead(context, it.threadId, it.idsList, it.mmsIdsList)).build().toByteArray()
        }
        HostOp.HOST_OP_MMS_CONFIG -> MmsConfig.read(context).toByteArray()
        HostOp.HOST_OP_MMS_STORE -> MessageStore.storeMms(context, HostMmsStoreRequest.parseFrom(request)).toByteArray()
        HostOp.HOST_OP_MMS_SEND -> {
            MmsTransport.send(context, HostMmsSendRequest.parseFrom(request))
            ByteArray(0)
        }
        HostOp.HOST_OP_MMS_DOWNLOAD -> {
            MmsTransport.download(context, HostMmsDownloadRequest.parseFrom(request))
            ByteArray(0)
        }
        HostOp.HOST_OP_MMS_UPDATE -> {
            MessageStore.updateMms(context, HostMmsUpdateRequest.parseFrom(request))
            ByteArray(0)
        }
        HostOp.HOST_OP_MMS_PART_DATA -> MessageStore.partData(context, HostMmsPartDataRequest.parseFrom(request)).toByteArray()
        HostOp.HOST_OP_DELETE_MESSAGES -> MessageStore.delete(context, HostDeleteMessagesRequest.parseFrom(request)).toByteArray()
        HostOp.HOST_OP_THREAD_ID -> MessageStore.threadId(context, HostThreadIdRequest.parseFrom(request)).toByteArray()
        HostOp.HOST_OP_MMS_FIND -> MessageStore.findMms(context, HostMmsFindRequest.parseFrom(request)).toByteArray()
        HostOp.HOST_OP_SMS_ROLE_REFRESH -> HostRoleRefreshResponse.newBuilder().setToggled(SmsRole.refresh(context)).build().toByteArray()
        HostOp.HOST_OP_BOOT -> HostBootResponse.newBuilder()
            .setAutoStart(Prefs.autoStart(context))
            .setVerified(Prefs.bootVerified(context))
            .build().toByteArray()
        HostOp.HOST_OP_USAGE -> usage(HostUsageRequest.parseFrom(request)).toByteArray()
        HostOp.HOST_OP_CALLS -> HostCallsResponse.newBuilder()
            .setAvailable(callsAllowed(context))
            .addAllMissing(CALL_PERMISSIONS.filter { context.checkSelfPermission(it) != PackageManager.PERMISSION_GRANTED }.map { it.substringAfterLast('.') })
            .setVoiceCapable(context.getSystemService(TelephonyManager::class.java)?.isVoiceCapable ?: false)
            .build().toByteArray()
        HostOp.HOST_OP_CALL_LOG -> callLog(HostCallLogRequest.parseFrom(request).limit).toByteArray()
        HostOp.HOST_OP_END_CALL -> HostEndCallResponse.newBuilder().setEnded(endCall()).build().toByteArray()
        HostOp.HOST_OP_ANSWER_CALL -> HostAnswerCallResponse.newBuilder().setAnswered(answerCall()).build().toByteArray()
        HostOp.HOST_OP_CODEC_OPEN -> AudioCodecs.open(HostCodecOpenRequest.parseFrom(request)).toByteArray()
        HostOp.HOST_OP_CODEC_PROCESS -> AudioCodecs.process(HostCodecProcessRequest.parseFrom(request)).toByteArray()
        HostOp.HOST_OP_CODEC_CLOSE -> {
            AudioCodecs.close(HostCodecCloseRequest.parseFrom(request).id)
            ByteArray(0)
        }
        HostOp.HOST_OP_CODEC_LIST -> AudioCodecs.list().toByteArray()
        HostOp.HOST_OP_PLACE_CALL -> {
            placeCall(HostPlaceCallRequest.parseFrom(request).number)
            ByteArray(0)
        }
        HostOp.HOST_OP_INSTALL -> {
            UpdateReceiver.install(context, HostInstallRequest.parseFrom(request).path)
            ByteArray(0)
        }
        else -> throw UnsupportedOperationException("op $op")
    }

    /**
     * Mobile bytes per window. A null subscriber id counts every mobile network (API 29+).
     * Needs the GET_USAGE_STATS app op; without it Android throws, and the library keeps
     * the page's count.
     */
    private fun usage(request: HostUsageRequest): HostUsageResponse {
        val stats = context.getSystemService(NetworkStatsManager::class.java)
        val response = HostUsageResponse.newBuilder()
        for (window in request.windowsList) {
            val bucket = stats.querySummaryForDevice(ConnectivityManager.TYPE_MOBILE, null, window.startMs, window.endMs)
            response.addBytes(bucket.rxBytes + bucket.txBytes)
        }
        return response.build()
    }

    /** The call log, newest first (READ_CALL_LOG). */
    private fun callLog(limit: Int): HostCallLogResponse {
        val response = HostCallLogResponse.newBuilder()
        val projection = arrayOf(CallLog.Calls._ID, CallLog.Calls.NUMBER, CallLog.Calls.TYPE, CallLog.Calls.DATE, CallLog.Calls.DURATION)
        context.contentResolver.query(CallLog.Calls.CONTENT_URI, projection, null, null, "${CallLog.Calls.DATE} DESC")?.use { cursor ->
            while (cursor.moveToNext() && response.callsCount < limit) {
                val kind = when (cursor.getInt(2)) {
                    CallLog.Calls.INCOMING_TYPE -> CallLogEntry.Kind.KIND_INCOMING
                    CallLog.Calls.OUTGOING_TYPE -> CallLogEntry.Kind.KIND_OUTGOING
                    CallLog.Calls.MISSED_TYPE -> CallLogEntry.Kind.KIND_MISSED
                    CallLog.Calls.REJECTED_TYPE -> CallLogEntry.Kind.KIND_REJECTED
                    CallLog.Calls.BLOCKED_TYPE -> CallLogEntry.Kind.KIND_BLOCKED
                    else -> CallLogEntry.Kind.KIND_UNSPECIFIED
                }
                response.addCalls(
                    CallLogEntry.newBuilder()
                        .setId(cursor.getLong(0))
                        .setNumber(cursor.getString(1) ?: "")
                        .setKind(kind)
                        .setDateMs(cursor.getLong(3))
                        .setDurationSeconds(cursor.getLong(4))
                )
            }
        }
        return response.build()
    }

    /** Declines the ringing call or hangs up (ANSWER_PHONE_CALLS). */
    @Suppress("DEPRECATION")
    private fun endCall(): Boolean =
        context.getSystemService(TelecomManager::class.java)?.endCall() ?: false

    /** Answers the ringing call, audio only (READ_PHONE_STATE, ANSWER_PHONE_CALLS); false when none rings. */
    @Suppress("DEPRECATION")
    private fun answerCall(): Boolean {
        val telephony = context.getSystemService(TelephonyManager::class.java)
        val state = telephony?.callState ?: -1
        val telecom = context.getSystemService(TelecomManager::class.java)
        val accepted = state == TelephonyManager.CALL_STATE_RINGING && telecom != null
        if (accepted) telecom?.acceptRingingCall(VideoProfile.STATE_AUDIO_ONLY)
        // For the call audio log: Android's call state (0 idle, 1 ringing, 2 off hook).
        Log.i(TAG, "answerCall: state=$state accepted=$accepted")
        return accepted
    }

    /**
     * Dials (CALL_PHONE): the call intent first, which an app may start from the
     * background with "display over other apps" (granted at install over ADB); Telecom's
     * placeCall when that is refused. libscr01tray checks the call starts.
     */
    private fun placeCall(number: String) {
        val uri = Uri.fromParts("tel", number, null)
        val intent = Intent(Intent.ACTION_CALL, uri).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
        runCatching { context.startActivity(intent) }.getOrElse {
            val telecom = context.getSystemService(TelecomManager::class.java) ?: error("no Telecom")
            telecom.placeCall(uri, Bundle())
        }
    }

    private companion object {
        const val TAG = "SCR01Companion"
    }
}

/** The phone permissions calls need. */
val CALL_PERMISSIONS = arrayOf(
    Manifest.permission.READ_PHONE_STATE,
    Manifest.permission.READ_CALL_LOG,
    Manifest.permission.ANSWER_PHONE_CALLS,
    Manifest.permission.CALL_PHONE,
)

/**
 * Whether calls work. READ_CALL_LOG only adds the caller's number: it is hard-restricted,
 * so Android's prompt cannot grant it (an install over ADB, or root, can).
 */
fun callsAllowed(context: Context): Boolean =
    CALL_PERMISSIONS.filter { it != Manifest.permission.READ_CALL_LOG }
        .all { context.checkSelfPermission(it) == PackageManager.PERMISSION_GRANTED }
