package me.alex4386.utils.scr01tray.companion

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

/** The companion's calls into libscr01tray (host.proto). They block: off the main thread. */
object CompanionHost {
    /** apkPath is the app's APK: RadioTool runs from it under app_process as root. */
    fun start(dataDir: String, nativeLibraryDir: String, apkPath: String) {
        Scr01.call(
            "host.start",
            HostStartRequest.newBuilder()
                .setDataDir(dataDir)
                .setNativeLibraryDir(nativeLibraryDir)
                .setApkPath(apkPath)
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
}
