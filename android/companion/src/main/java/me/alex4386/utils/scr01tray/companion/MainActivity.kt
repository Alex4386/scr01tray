package me.alex4386.utils.scr01tray.companion

import android.app.Activity
import android.app.AlertDialog
import android.content.Intent
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.text.format.DateUtils
import android.util.TypedValue
import android.view.View
import android.view.ViewGroup.LayoutParams.MATCH_PARENT
import android.view.ViewGroup.LayoutParams.WRAP_CONTENT
import android.widget.Button
import android.widget.CompoundButton
import android.widget.LinearLayout
import android.widget.ScrollView
import android.widget.Switch
import android.widget.TextView
import me.alex4386.utils.scr01tray.companion.sms.SmsRole
import me.alex4386.utils.scr01tray.core.Readings
import me.alex4386.utils.scr01tray.proto.HostPushTarget
import me.alex4386.utils.scr01tray.proto.HostStateResponse
import me.alex4386.utils.scr01tray.proto.MessagingMode
import me.alex4386.utils.scr01tray.proto.MessagingState
import java.text.DateFormat
import java.util.Date
import kotlin.concurrent.thread

/**
 * The companion's screen: whether it runs and starts at boot, the devices signed
 * in with the SCR01's admin password, remote connections, root, call audio, the iPhones
 * calls ring on, and text messages. Without root it serves status and messages; once
 * KernelSU grants it root, it serves everything, a root shell included.
 */
class MainActivity : Activity() {
    private val handler = Handler(Looper.getMainLooper())
    private lateinit var status: TextView
    private lateinit var certificate: TextView
    private lateinit var readings: LinearLayout
    private lateinit var devices: LinearLayout
    private lateinit var bootSwitch: Switch
    private lateinit var bootText: TextView
    private lateinit var remoteSwitch: Switch
    private lateinit var remoteText: TextView
    private lateinit var remoteWarning: TextView
    private lateinit var root: TextView
    private lateinit var steps: TextView
    private lateinit var openManager: Button
    private lateinit var check: Button
    private lateinit var callAudio: TextView
    private lateinit var pushTargets: LinearLayout
    private lateinit var smsSwitch: Switch
    private lateinit var smsState: TextView
    private lateinit var smsDefault: Button

    // While the screen sets a switch to what is saved: not a tap.
    private var settingSwitches = false

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        CompanionService.start(this)
        // Calls: installed over ADB these come granted; by hand, Android asks once.
        if (!callsAllowed(this)) requestPermissions(CALL_PERMISSIONS, CALL_PERMISSIONS_REQUEST)

        val padding = dp(20)
        val column = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            setPadding(padding, padding, padding, padding)
        }
        column.addView(text(getString(R.string.app_name), 22f))
        status = text("", 15f)
        column.addView(status)
        certificate = text("", 13f).apply {
            setPadding(0, dp(8), 0, 0)
            setTextIsSelectable(true)
        }
        column.addView(certificate)

        column.addView(heading(R.string.status_heading))
        readings = LinearLayout(this).apply { orientation = LinearLayout.VERTICAL }
        column.addView(readings)
        column.addView(button(R.string.refresh) { refreshReadings() }, LinearLayout.LayoutParams(WRAP_CONTENT, WRAP_CONTENT))

        column.addView(heading(R.string.boot_heading))
        bootSwitch = Switch(this).apply {
            text = getString(R.string.boot_switch)
            setOnCheckedChangeListener { _, on ->
                Prefs.setAutoStart(this@MainActivity, on)
                refreshBoot()
            }
        }
        column.addView(bootSwitch, LinearLayout.LayoutParams(MATCH_PARENT, WRAP_CONTENT))
        bootText = text("", 14f)
        column.addView(bootText)

        column.addView(heading(R.string.devices_heading))
        devices = LinearLayout(this).apply { orientation = LinearLayout.VERTICAL }
        column.addView(devices)
        column.addView(button(R.string.sign_out_all) { confirmSignOutAll() }, LinearLayout.LayoutParams(WRAP_CONTENT, WRAP_CONTENT))
        column.addView(text(getString(R.string.sign_out_note), 13f))

        column.addView(heading(R.string.remote_heading))
        remoteSwitch = Switch(this).apply {
            text = getString(R.string.remote_switch)
            setOnCheckedChangeListener { _, on -> if (!settingSwitches) remoteTapped(on) }
        }
        column.addView(remoteSwitch, LinearLayout.LayoutParams(MATCH_PARENT, WRAP_CONTENT))
        remoteText = text("", 14f)
        column.addView(remoteText)
        remoteWarning = text(getString(R.string.remote_warning), 14f).apply {
            setPadding(0, dp(6), 0, 0)
            setTypeface(typeface, android.graphics.Typeface.BOLD)
        }
        column.addView(remoteWarning)

        column.addView(heading(R.string.root_heading))
        root = text("", 15f)
        column.addView(root)
        steps = text(getString(R.string.root_steps), 15f).apply { setPadding(0, dp(8), 0, dp(8)) }
        column.addView(steps)
        openManager = button(R.string.open_kernelsu) { openKernelSU() }
        column.addView(openManager, LinearLayout.LayoutParams(WRAP_CONTENT, WRAP_CONTENT))
        check = button(R.string.check_again) { refresh(recheck = true) }
        column.addView(check, LinearLayout.LayoutParams(WRAP_CONTENT, WRAP_CONTENT))

        column.addView(heading(R.string.call_audio_heading))
        callAudio = text("", 15f)
        column.addView(callAudio)

        column.addView(heading(R.string.push_heading))
        pushTargets = LinearLayout(this).apply { orientation = LinearLayout.VERTICAL }
        column.addView(pushTargets)

        column.addView(heading(R.string.sms_heading))
        smsSwitch = Switch(this).apply {
            text = getString(R.string.sms_enable)
            setOnCheckedChangeListener { _, on -> if (!settingSwitches) smsTapped(on) }
        }
        column.addView(smsSwitch, LinearLayout.LayoutParams(MATCH_PARENT, WRAP_CONTENT))
        column.addView(text(getString(R.string.sms_enable_note), 13f))
        smsState = text("", 15f).apply { setPadding(0, dp(8), 0, dp(4)) }
        column.addView(smsState)
        smsDefault = button(R.string.sms_set_default) { askForSmsRole() }
        column.addView(smsDefault, LinearLayout.LayoutParams(WRAP_CONTENT, WRAP_CONTENT))

        column.addView(heading(R.string.about_heading))
        val version = packageManager.getPackageInfo(packageName, 0).versionName ?: "?"
        column.addView(text(getString(R.string.about_version, version), 15f))
        column.addView(text(getString(R.string.about_update), 13f))

        setContentView(ScrollView(this).apply { addView(column, MATCH_PARENT, WRAP_CONTENT) })
    }

    override fun onResume() {
        super.onResume()
        // Back from KernelSU Manager: ask su again.
        refresh(recheck = true)
    }

    override fun onDestroy() {
        handler.removeCallbacksAndMessages(null)
        super.onDestroy()
    }

    // The role dialog answers here.
    @Suppress("DEPRECATION", "OVERRIDE_DEPRECATION")
    override fun onActivityResult(requestCode: Int, resultCode: Int, data: Intent?) {
        super.onActivityResult(requestCode, resultCode, data)
        if (requestCode == SMS_ROLE_REQUEST) refreshMessaging()
    }

    private fun refresh(recheck: Boolean) {
        refreshBoot()
        refreshReadings()
        refreshMessaging()
        thread {
            val state = runCatching { CompanionHost.state(recheckRoot = recheck) }.getOrNull()
            runOnUiThread { if (!isDestroyed) show(state) }
        }
    }

    /** Everything host.state says: the listener, root, call audio, devices and push targets. */
    private fun show(state: HostStateResponse?) {
        val supported = state?.rootSupported ?: false
        val granted = state?.rootGranted ?: false
        val addresses = state?.addressesList.orEmpty()
        status.text = if (state != null && addresses.isEmpty()) {
            getString(R.string.status_no_address)
        } else {
            getString(R.string.status_running) + "\n\n" +
                getString(R.string.status_listening, addresses.joinToString(", "))
        }
        val fingerprint = state?.fingerprint.orEmpty()
        certificate.text = if (fingerprint.isEmpty()) "" else getString(R.string.certificate_line, groups(fingerprint))
        certificate.visibility = if (fingerprint.isEmpty()) View.GONE else View.VISIBLE

        showRemote(state)

        val detail = state?.rootDetail.orEmpty()
        root.text = getString(
            when {
                !supported -> R.string.root_unsupported
                granted -> R.string.root_granted
                else -> R.string.root_not_granted
            }
        ) + if (supported && !granted && detail.isNotEmpty()) "\n\n" + getString(R.string.root_detail, detail) else ""
        val showSteps = supported && !granted
        steps.visibility = if (showSteps) View.VISIBLE else View.GONE
        check.visibility = steps.visibility
        openManager.visibility = if (showSteps && managerIntent() != null) View.VISIBLE else View.GONE
        val audioDetail = state?.callAudioDetail.orEmpty()
        callAudio.text = when {
            state?.callAudio == true -> getString(R.string.call_audio_ready)
            !supported -> getString(R.string.call_audio_no_root_build)
            audioDetail.isEmpty() -> getString(R.string.call_audio_setting_up)
            else -> getString(R.string.call_audio_not_ready, audioDetail)
        }

        showDevices(state)
        showPushTargets(state?.pushTargetsList.orEmpty())
    }

    private fun refreshBoot() {
        val on = Prefs.autoStart(this)
        if (bootSwitch.isChecked != on) bootSwitch.isChecked = on
        bootText.text = getString(
            when {
                !on -> R.string.boot_off
                Prefs.bootVerified(this) -> R.string.boot_verified
                else -> R.string.boot_unverified
            }
        )
    }

    /** The same readings SCR01 Tray shows, read here. */
    private fun refreshReadings() {
        readings.removeAllViews()
        readings.addView(text(getString(R.string.status_reading), 15f))
        thread {
            val status = runCatching { CompanionHost.status() }
            runOnUiThread {
                readings.removeAllViews()
                status.exceptionOrNull()?.let {
                    readings.addView(text(it.message ?: it.toString(), 14f))
                    return@runOnUiThread
                }
                for (line in Readings.lines(status.getOrThrow())) {
                    val label = when (line.label) {
                        Readings.Label.NETWORK -> R.string.status_network
                        Readings.Label.SIGNAL -> R.string.status_signal
                        Readings.Label.CELL -> R.string.status_cell
                        Readings.Label.BATTERY -> R.string.status_battery
                        Readings.Label.SIM -> R.string.status_sim
                    }
                    val value = line.value
                    val row = LinearLayout(this).apply {
                        orientation = LinearLayout.HORIZONTAL
                        setPadding(0, dp(2), 0, dp(2))
                    }
                    row.addView(text(getString(label), 15f).apply { alpha = 0.6f }, LinearLayout.LayoutParams(dp(90), WRAP_CONTENT))
                    row.addView(text(value, 15f), LinearLayout.LayoutParams(0, WRAP_CONTENT, 1f))
                    readings.addView(row)
                }
            }
        }
    }

    private fun refreshDevices() {
        thread {
            val state = runCatching { CompanionHost.state() }.getOrNull()
            runOnUiThread {
                if (isDestroyed) return@runOnUiThread
                showDevices(state)
                showPushTargets(state?.pushTargetsList.orEmpty())
            }
        }
    }

    private fun showDevices(state: HostStateResponse?) {
        val sessions = state?.sessionsList.orEmpty()
        devices.removeAllViews()
        if (sessions.isEmpty()) {
            devices.addView(text(getString(R.string.devices_none), 15f))
        }
        for (session in sessions) {
            val row = LinearLayout(this).apply { orientation = LinearLayout.HORIZONTAL }
            val seen = DateUtils.getRelativeTimeSpanString(session.lastUsedMs)
            val line = if (session.remote) R.string.device_line_remote else R.string.device_line
            row.addView(
                text(getString(line, session.name, seen), 15f),
                LinearLayout.LayoutParams(0, WRAP_CONTENT, 1f),
            )
            row.addView(button(R.string.sign_out) {
                val id = session.id
                thread {
                    runCatching { CompanionHost.signOut(id) }
                    runOnUiThread { refreshDevices() }
                }
            })
            devices.addView(row)
        }
    }

    private fun confirmSignOutAll() {
        AlertDialog.Builder(this)
            .setTitle(R.string.sign_out_all_title)
            .setMessage(R.string.sign_out_all_message)
            .setPositiveButton(R.string.sign_out_all) { _, _ ->
                thread {
                    runCatching { CompanionHost.signOut("") }
                    runOnUiThread { refreshDevices() }
                }
            }
            .setNegativeButton(R.string.cancel, null)
            .show()
    }

    // Remote connections

    private fun showRemote(state: HostStateResponse?) {
        val on = Prefs.allowRemote(this)
        setChecked(remoteSwitch, on)
        val noRoot = on && state != null && !state.rootGranted
        remoteText.text = getString(if (on) R.string.remote_on else R.string.remote_off) +
            if (noRoot) "\n\n" + getString(R.string.remote_no_root) else ""
        remoteWarning.visibility = if (on) View.VISIBLE else View.GONE
    }

    /** Turning it on asks first; turning it off does not. Either way the server starts again. */
    private fun remoteTapped(on: Boolean) {
        if (!on) {
            setRemote(false)
            return
        }
        AlertDialog.Builder(this)
            .setTitle(R.string.remote_confirm_title)
            .setMessage(R.string.remote_warning)
            .setPositiveButton(R.string.remote_confirm_allow) { _, _ -> setRemote(true) }
            .setNegativeButton(R.string.cancel) { _, _ -> setChecked(remoteSwitch, false) }
            .setOnCancelListener { setChecked(remoteSwitch, false) }
            .show()
    }

    private fun setRemote(on: Boolean) {
        Prefs.setAllowRemote(this, on)
        CompanionService.restart(this)
        showRemote(null)
        // host.start runs on the service's thread: read the new addresses after it.
        handler.postDelayed({ if (!isDestroyed) refresh(recheck = false) }, 1_500)
    }

    // Calls Ring On

    private fun showPushTargets(targets: List<HostPushTarget>) {
        pushTargets.removeAllViews()
        if (targets.isEmpty()) {
            pushTargets.addView(text(getString(R.string.push_none), 15f))
            return
        }
        val dates = DateFormat.getDateInstance(DateFormat.MEDIUM)
        for (target in targets) {
            val row = LinearLayout(this).apply { orientation = LinearLayout.HORIZONTAL }
            val lines = mutableListOf(target.name.ifEmpty { getString(R.string.push_unnamed) })
            val details = mutableListOf<String>()
            if (target.sandbox) details += getString(R.string.push_development)
            if (target.expiresMs > 0) details += getString(R.string.push_until, dates.format(Date(target.expiresMs)))
            pushResult(target.lastResult)?.let { details += it }
            if (details.isNotEmpty()) lines += details.joinToString(" · ")
            row.addView(text(lines.joinToString("\n"), 15f), LinearLayout.LayoutParams(0, WRAP_CONTENT, 1f))
            row.addView(button(R.string.push_remove) {
                val id = target.clientId
                thread {
                    runCatching { CompanionHost.removePushTarget(id) }
                    runOnUiThread { refreshDevices() }
                }
            })
            pushTargets.addView(row)
        }
    }

    private fun pushResult(result: String): String? = when (result) {
        "" -> null
        "ok" -> getString(R.string.push_result_ok)
        "gone" -> getString(R.string.push_result_gone)
        "refused" -> getString(R.string.push_result_refused)
        "unreachable" -> getString(R.string.push_result_unreachable)
        else -> getString(R.string.push_result_other, result)
    }

    // Text messages

    private fun refreshMessaging() {
        thread {
            val state = runCatching { CompanionHost.messaging() }
            runOnUiThread { if (!isDestroyed) showMessaging(state.getOrNull(), state.exceptionOrNull()) }
        }
    }

    private fun showMessaging(state: MessagingState?, error: Throwable?) {
        val enabled = state?.settings?.enabled ?: false
        setChecked(smsSwitch, enabled)
        // Turning it off always works; turning it on needs root.
        smsSwitch.isEnabled = state != null && (state.root || enabled)
        if (state == null) {
            smsState.text = getString(R.string.sms_state_unknown, error?.message ?: "?")
            smsDefault.visibility = View.GONE
            return
        }
        val lines = mutableListOf<String>()
        lines += when (state.mode) {
            MessagingMode.MESSAGING_MODE_COMPANION -> getString(R.string.sms_state_companion)
            MessagingMode.MESSAGING_MODE_OTHER_APP -> getString(R.string.sms_state_other, state.defaultPackage)
            MessagingMode.MESSAGING_MODE_NONE -> getString(R.string.sms_state_none)
            else -> getString(R.string.sms_state_unavailable)
        }
        if (state.setupRunning) lines += getString(R.string.sms_state_setting_up)
        if (state.detail.isNotEmpty()) lines += state.detail
        if (!state.root && !enabled) lines += getString(R.string.sms_needs_root)
        smsState.text = lines.joinToString("\n\n")
        smsDefault.visibility = if (SmsRole.requestIntent(this) != null) View.VISIBLE else View.GONE
    }

    /** Turning it on asks first, with the words SCR01 Tray uses; turning it off does not. */
    private fun smsTapped(on: Boolean) {
        if (!on) {
            setMessaging(false)
            return
        }
        AlertDialog.Builder(this)
            .setTitle(R.string.sms_confirm_title)
            .setMessage(R.string.sms_confirm_message)
            .setPositiveButton(R.string.sms_confirm_enable) { _, _ -> setMessaging(true) }
            .setNegativeButton(R.string.cancel) { _, _ -> setChecked(smsSwitch, false) }
            .setOnCancelListener { setChecked(smsSwitch, false) }
            .show()
    }

    private fun setMessaging(on: Boolean) {
        smsSwitch.isEnabled = false
        thread {
            val state = runCatching { CompanionHost.setMessaging(on) }
            runOnUiThread {
                if (isDestroyed) return@runOnUiThread
                val saved = state.getOrNull()
                if (saved != null) showMessaging(saved, null) else refreshMessaging()
                state.exceptionOrNull()?.let { smsState.text = getString(R.string.sms_state_unknown, it.message ?: "?") }
            }
        }
    }

    /** Android's own dialog, for an SCR01 where the role is there without root. */
    private fun askForSmsRole() {
        val intent = SmsRole.requestIntent(this) ?: return refreshMessaging()
        @Suppress("DEPRECATION")
        startActivityForResult(intent, SMS_ROLE_REQUEST)
    }

    // Helpers

    private fun setChecked(view: CompoundButton, on: Boolean) {
        if (view.isChecked == on) return
        settingSwitches = true
        view.isChecked = on
        settingSwitches = false
    }

    private fun managerIntent(): Intent? =
        MANAGERS.firstNotNullOfOrNull { packageManager.getLaunchIntentForPackage(it) }

    private fun openKernelSU() {
        managerIntent()?.let { startActivity(it) }
    }

    private fun heading(id: Int) = text(getString(id), 18f).apply { setPadding(0, dp(24), 0, dp(4)) }

    private fun button(id: Int, action: () -> Unit) = Button(this).apply {
        text = getString(id)
        setOnClickListener { action() }
    }

    private fun text(value: String, size: Float) = TextView(this).apply {
        text = value
        setTextSize(TypedValue.COMPLEX_UNIT_SP, size)
    }

    private fun dp(value: Int) =
        TypedValue.applyDimension(TypedValue.COMPLEX_UNIT_DIP, value.toFloat(), resources.displayMetrics).toInt()

    private companion object {
        const val CALL_PERMISSIONS_REQUEST = 1
        const val SMS_ROLE_REQUEST = 2
        // KernelSU Next, then KernelSU.
        val MANAGERS = listOf("com.rifsxd.ksunext", "me.weishu.kernelsu")

        /** The certificate's SHA-256 as SCR01 Tray shows it: the first 32 hex, in 8 groups of 4. */
        fun groups(fingerprint: String): String =
            fingerprint.filter { it.isLetterOrDigit() }.uppercase().take(32).chunked(4).joinToString(" ")
    }
}
