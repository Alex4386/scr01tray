package me.alex4386.utils.scr01tray.companion

import com.google.protobuf.ByteString
import me.alex4386.utils.scr01tray.core.Scr01
import me.alex4386.utils.scr01tray.proto.AndroidStatus
import me.alex4386.utils.scr01tray.proto.Call
import me.alex4386.utils.scr01tray.proto.HostCallRequest
import me.alex4386.utils.scr01tray.proto.Empty
import me.alex4386.utils.scr01tray.proto.HostChange
import me.alex4386.utils.scr01tray.proto.HostChangedRequest
import me.alex4386.utils.scr01tray.proto.HostSignOutRequest
import me.alex4386.utils.scr01tray.proto.HostStartRequest
import me.alex4386.utils.scr01tray.proto.HostStateRequest
import me.alex4386.utils.scr01tray.proto.HostStateResponse
import me.alex4386.utils.scr01tray.proto.HostMmsPushRequest
import me.alex4386.utils.scr01tray.proto.HostRemovePushTargetRequest
import me.alex4386.utils.scr01tray.proto.MessagingSettings
import me.alex4386.utils.scr01tray.proto.MessagingState
import me.alex4386.utils.scr01tray.proto.MmsNotification

/** The companion's calls into libscr01tray (host.proto). They block: off the main thread. */
object CompanionHost {
    /**
     * apkPath is the app's APK: RadioTool runs from it under app_process as root. allowRemote
     * listens on every interface ("Allow remote connections"); otherwise on the Wi‑Fi only.
     * Starting again stops the server that runs.
     */
    fun start(dataDir: String, nativeLibraryDir: String, apkPath: String, allowRemote: Boolean) {
        Scr01.call(
            "host.start",
            HostStartRequest.newBuilder()
                .setDataDir(dataDir)
                .setNativeLibraryDir(nativeLibraryDir)
                .setApkPath(apkPath)
                .setAllowRemote(allowRemote)
                .build(),
            Empty.parser(),
        )
    }

    fun stop() {
        Scr01.call("host.stop", null, Empty.parser())
    }

    fun state(recheckRoot: Boolean = false): HostStateResponse =
        Scr01.call("host.state", HostStateRequest.newBuilder().setRecheckRoot(recheckRoot).build(), HostStateResponse.parser())

    /** One device, or every device when id is empty. */
    fun signOut(id: String) {
        Scr01.call("host.signOut", HostSignOutRequest.newBuilder().setId(id).build(), Empty.parser())
    }

    fun status(): AndroidStatus = Scr01.call("host.status", null, AndroidStatus.parser())

    /** The call changed: clients watching calls hear of it at once. Quick. */
    fun call(call: Call) {
        Scr01.call("host.call", HostCallRequest.newBuilder().setCall(call).build(), Empty.parser())
    }

    /** Android said something changed: the streams read again at once. Quick. */
    fun changed(change: HostChange) {
        Scr01.call("host.changed", HostChangedRequest.newBuilder().setChange(change).build(), Empty.parser())
    }

    /** An SMS row changed (0 when not known): clients watching messages read it at once. Quick. */
    fun messagesChanged(id: Long) {
        Scr01.call(
            "host.changed",
            HostChangedRequest.newBuilder().setChange(HostChange.HOST_CHANGE_MESSAGES).setMessageId(id).build(),
            Empty.parser(),
        )
    }

    /** The SMS app, the Enable SMS setting and how its setup goes. */
    fun messaging(): MessagingState = Scr01.call("host.messaging", null, MessagingState.parser())

    /** Saves Enable SMS; its device steps run in the background. Refused turning on without root. */
    fun setMessaging(enabled: Boolean): MessagingState =
        Scr01.call("host.setMessaging", MessagingSettings.newBuilder().setEnabled(enabled).build(), MessagingState.parser())

    /** Reads a WAP push's MMS notification (m-notification-ind). */
    fun mmsNotification(pdu: ByteArray): MmsNotification =
        Scr01.call("host.mmsNotification", HostMmsPushRequest.newBuilder().setPdu(ByteString.copyFrom(pdu)).build(), MmsNotification.parser())

    /** Stops ringing calls being pushed to one client's iPhone. */
    fun removePushTarget(clientId: String) {
        Scr01.call("host.removePushTarget", HostRemovePushTargetRequest.newBuilder().setClientId(clientId).build(), Empty.parser())
    }
}
