package me.alex4386.utils.scr01tray.companion

import android.app.Activity
import android.app.AlertDialog
import android.content.Intent
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.text.InputType
import android.text.format.DateUtils
import android.util.TypedValue
import android.view.View
import android.view.ViewGroup.LayoutParams.MATCH_PARENT
import android.view.ViewGroup.LayoutParams.WRAP_CONTENT
import android.widget.Button
import android.widget.CompoundButton
import android.widget.EditText
import android.widget.LinearLayout
import android.widget.ScrollView
import android.widget.Switch
import android.widget.TextView
import me.alex4386.utils.scr01tray.companion.sms.SmsRole
import me.alex4386.utils.scr01tray.core.Readings
import me.alex4386.utils.scr01tray.proto.HostPushTarget
import me.alex4386.utils.scr01tray.proto.HostStateResponse
import me.alex4386.utils.scr01tray.proto.HostVoiceState
import me.alex4386.utils.scr01tray.proto.MessagingMode
import me.alex4386.utils.scr01tray.proto.MessagingSettings
import me.alex4386.utils.scr01tray.proto.MessagingState
import me.alex4386.utils.scr01tray.proto.RadioAccess
import me.alex4386.utils.scr01tray.proto.SipCall
import me.alex4386.utils.scr01tray.proto.SipSettings
import me.alex4386.utils.scr01tray.proto.SipState
import java.security.SecureRandom
import java.text.DateFormat
import java.util.Date
import kotlin.concurrent.thread

/**
 * The companion's screen: whether it runs and starts at boot, the devices signed
 * in with the SCR01's admin password, remote connections, root, call audio, the iPhones
 * calls ring on, text messages and SIP. Without root it serves status and messages; once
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
    private lateinit var volteSwitch: Switch
    private lateinit var imsState: TextView
    private lateinit var reregister: Button
    private lateinit var restartPhone: Button
    private lateinit var reregisterResult: TextView
    private lateinit var pushTargets: LinearLayout
    private lateinit var smsSwitch: Switch
    private lateinit var smsState: TextView
    private lateinit var smsDefault: Button
    private lateinit var mmsApnSwitch: Switch
    private lateinit var mmsApnNote: TextView
    private lateinit var mmsState: TextView
    private lateinit var sipSwitch: Switch
    private lateinit var sipWarning: TextView
    private lateinit var sipState: TextView
    private lateinit var sipDevices: LinearLayout
    private lateinit var sipAccount: LinearLayout
    private lateinit var sipUsername: EditText
    private lateinit var sipPassword: EditText
    private lateinit var sipPasswordNote: TextView
    private lateinit var sipAnywhereSwitch: Switch
    private lateinit var sipAnywhereNote: TextView

    // The messaging settings as last read: a switch changes one of them and saves them whole.
    private var messagingSettings: MessagingSettings = MessagingSettings.getDefaultInstance()

    // VoLTE Calls and IMS as last read: the switch saves the policy whole.
    private var voiceState: HostVoiceState? = null
    private var reregistering = false

    // The SIP settings as last read (passwords never come back), and whether a password is set.
    private var sipSettings: SipSettings = SipSettings.getDefaultInstance()
    private var sipPasswordSet = false
    private var sipLoaded = false

    // SIP's state is read again every 5 s while the screen shows.
    private val sipTick = object : Runnable {
        override fun run() {
            refreshSip()
            handler.postDelayed(this, SIP_REFRESH_MS)
        }
    }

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

        column.addView(heading(R.string.volte_heading))
        volteSwitch = Switch(this).apply {
            text = getString(R.string.volte_switch)
            setOnCheckedChangeListener { _, on -> if (!settingSwitches) volteTapped(on) }
        }
        column.addView(volteSwitch, LinearLayout.LayoutParams(MATCH_PARENT, WRAP_CONTENT))
        column.addView(text(getString(R.string.volte_note), 13f))
        imsState = text("", 15f).apply { setPadding(0, dp(8), 0, dp(4)) }
        column.addView(imsState)
        reregister = button(R.string.ims_reregister) { reregisterIms(restartPhone = false) }
        column.addView(reregister, LinearLayout.LayoutParams(WRAP_CONTENT, WRAP_CONTENT))
        reregisterResult = text("", 14f).apply { visibility = View.GONE }
        column.addView(reregisterResult)
        restartPhone = button(R.string.ims_restart_phone) { confirmRestartPhone() }.apply { visibility = View.GONE }
        column.addView(restartPhone, LinearLayout.LayoutParams(WRAP_CONTENT, WRAP_CONTENT))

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
        mmsApnSwitch = Switch(this).apply {
            text = getString(R.string.mms_apn)
            setOnCheckedChangeListener { _, on -> if (!settingSwitches) mmsApnTapped(on) }
        }
        column.addView(mmsApnSwitch, LinearLayout.LayoutParams(MATCH_PARENT, WRAP_CONTENT).apply { topMargin = dp(12) })
        mmsApnNote = text(getString(R.string.mms_apn_note), 13f)
        column.addView(mmsApnNote)
        mmsState = text("", 15f).apply { setPadding(0, dp(8), 0, dp(4)) }
        column.addView(mmsState)

        column.addView(heading(R.string.sip_heading))
        sipSwitch = Switch(this).apply {
            text = getString(R.string.sip_enable)
            setOnCheckedChangeListener { _, on -> if (!settingSwitches) sipTapped(on) }
        }
        column.addView(sipSwitch, LinearLayout.LayoutParams(MATCH_PARENT, WRAP_CONTENT))
        column.addView(text(getString(R.string.sip_note), 13f))
        sipWarning = text(getString(R.string.sip_warning), 14f).apply {
            setPadding(0, dp(6), 0, 0)
            setTypeface(typeface, android.graphics.Typeface.BOLD)
        }
        column.addView(sipWarning)
        sipState = text("", 15f).apply { setPadding(0, dp(8), 0, dp(4)) }
        column.addView(sipState)
        sipDevices = LinearLayout(this).apply { orientation = LinearLayout.VERTICAL }
        column.addView(sipDevices)
        sipAccount = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            setPadding(0, dp(8), 0, 0)
        }
        sipUsername = EditText(this).apply {
            hint = getString(R.string.sip_username)
            inputType = InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_FLAG_NO_SUGGESTIONS
            isSingleLine = true
        }
        sipAccount.addView(sipUsername, LinearLayout.LayoutParams(MATCH_PARENT, WRAP_CONTENT))
        // Shown as typed: a generated password has to be copied into the softphone.
        sipPassword = EditText(this).apply {
            hint = getString(R.string.sip_password)
            inputType = InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_VARIATION_VISIBLE_PASSWORD
            isSingleLine = true
        }
        sipAccount.addView(sipPassword, LinearLayout.LayoutParams(MATCH_PARENT, WRAP_CONTENT))
        sipPasswordNote = text("", 13f)
        sipAccount.addView(sipPasswordNote)
        val sipButtons = LinearLayout(this).apply { orientation = LinearLayout.HORIZONTAL }
        sipButtons.addView(button(R.string.sip_generate) {
            sipPassword.setText(generatePassword())
            sipPasswordNote.text = getString(R.string.sip_password_generated)
        })
        sipButtons.addView(button(R.string.sip_save) { saveSipAccount() })
        sipAccount.addView(sipButtons)
        column.addView(sipAccount, LinearLayout.LayoutParams(MATCH_PARENT, WRAP_CONTENT))
        sipAnywhereSwitch = Switch(this).apply {
            text = getString(R.string.sip_anywhere)
            setOnCheckedChangeListener { _, on -> if (!settingSwitches) sipAnywhereTapped(on) }
        }
        column.addView(sipAnywhereSwitch, LinearLayout.LayoutParams(MATCH_PARENT, WRAP_CONTENT).apply { topMargin = dp(12) })
        sipAnywhereNote = text(getString(R.string.sip_anywhere_note), 13f)
        column.addView(sipAnywhereNote)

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
        handler.removeCallbacks(sipTick)
        handler.postDelayed(sipTick, SIP_REFRESH_MS)
    }

    override fun onPause() {
        handler.removeCallbacks(sipTick)
        super.onPause()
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
        refreshSip()
        refreshVoice()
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

    // VoLTE Calls

    private fun refreshVoice() {
        thread {
            val state = runCatching { CompanionHost.voice() }
            runOnUiThread { if (!isDestroyed) showVoice(state.getOrNull(), state.exceptionOrNull()) }
        }
    }

    /** The VoLTE Calls switch (unset means on), IMS registration, the setup's detail, Re-register. */
    private fun showVoice(state: HostVoiceState?, error: Throwable?) {
        voiceState = state
        if (state == null) {
            volteSwitch.isEnabled = false
            imsState.text = getString(R.string.ims_unknown, error?.message ?: "?")
            reregister.isEnabled = false
            restartPhone.isEnabled = false
            return
        }
        val on = !state.policy.hasVolteSetup() || state.policy.volteSetup
        setChecked(volteSwitch, on)
        volteSwitch.isEnabled = true
        val network = state.network
        val lines = mutableListOf(
            when {
                !network.imsRegistered && !network.imsKnown -> getString(R.string.ims_state_unknown)
                !network.imsRegistered -> getString(R.string.ims_not_registered)
                network.imsAccess == RadioAccess.RADIO_ACCESS_NR_SA ||
                    network.imsAccess == RadioAccess.RADIO_ACCESS_NR_NSA -> getString(R.string.ims_registered_5g)
                network.imsAccess == RadioAccess.RADIO_ACCESS_LTE ||
                    network.imsAccess == RadioAccess.RADIO_ACCESS_LTE_CA -> getString(R.string.ims_registered_lte)
                else -> getString(R.string.ims_registered)
            }
        )
        if (!network.imsRegistered && !state.setupReady && state.setupDetail.isNotEmpty()) lines += state.setupDetail
        if (reregistering || state.reregistering) lines += getString(R.string.ims_reregistering)
        imsState.text = lines.joinToString("\n")
        reregister.isEnabled = state.canReregister && !reregistering && !state.reregistering
        restartPhone.isEnabled = reregister.isEnabled
    }

    private fun volteTapped(on: Boolean) {
        val state = voiceState ?: return
        volteSwitch.isEnabled = false
        val policy = state.policy.toBuilder().setVolteSetup(on).build()
        thread {
            val saved = runCatching { CompanionHost.setCallPolicy(policy) }
            runOnUiThread {
                if (isDestroyed) return@runOnUiThread
                showVoice(saved.getOrNull() ?: voiceState, saved.exceptionOrNull())
                // Why the switch went back.
                saved.exceptionOrNull()?.let {
                    reregisterResult.text = getString(R.string.volte_save_failed, it.message ?: "?")
                    reregisterResult.visibility = View.VISIBLE
                    this.restartPhone.visibility = View.GONE
                }
            }
            if (saved.isFailure) refreshVoice()
        }
    }

    private fun reregisterIms(restartPhone: Boolean) {
        reregistering = true
        reregister.isEnabled = false
        this.restartPhone.isEnabled = false
        reregisterResult.visibility = View.GONE
        voiceState?.let { showVoice(it, null) }
        thread {
            val result = runCatching { CompanionHost.reregisterIms(restartPhone) }
            runOnUiThread {
                if (isDestroyed) return@runOnUiThread
                reregistering = false
                val response = result.getOrNull()
                reregisterResult.text = response?.detail ?: (result.exceptionOrNull()?.message ?: "?")
                reregisterResult.visibility = View.VISIBLE
                // Only once a Re-register restarted Samsung IMS and IMS still didn't
                // register: the phone service is the last resort. Not after a refusal.
                this.restartPhone.visibility = if (response?.canRestartPhone == true) View.VISIBLE else View.GONE
                refreshVoice()
            }
        }
    }

    private fun confirmRestartPhone() {
        AlertDialog.Builder(this)
            .setTitle(R.string.ims_restart_phone_title)
            .setMessage(R.string.ims_restart_phone_message)
            .setPositiveButton(R.string.ims_restart_phone) { _, _ -> reregisterIms(restartPhone = true) }
            .setNegativeButton(R.string.cancel, null)
            .show()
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
        showMms(state)
        if (state == null) {
            smsState.text = getString(R.string.sms_state_unknown, error?.message ?: "?")
            smsDefault.visibility = View.GONE
            return
        }
        messagingSettings = state.settings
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

    /**
     * MMS: the Set Up MMS APN switch, offered while Enable SMS is on (or to turn it off), and
     * a line on whether MMS works.
     */
    private fun showMms(state: MessagingState?) {
        val settings = state?.settings
        val apn = settings?.mmsApn ?: false
        setChecked(mmsApnSwitch, apn)
        val offered = settings != null && (settings.enabled || apn)
        mmsApnSwitch.visibility = if (offered) View.VISIBLE else View.GONE
        mmsApnNote.visibility = mmsApnSwitch.visibility
        mmsApnSwitch.isEnabled = state != null && (apn || (state.root && settings?.enabled == true)) && !state.mms.apnSetupRunning
        if (state == null || !state.hasMms()) {
            mmsState.visibility = View.GONE
            return
        }
        val mms = state.mms
        val lines = mutableListOf<String>()
        lines += if (mms.available) getString(R.string.mms_state_available) else getString(R.string.mms_state_unavailable)
        if (mms.apnSetupRunning) lines += getString(R.string.mms_state_apn_running)
        else if (apn && mms.apnReady) lines += getString(R.string.mms_state_apn_ready)
        if (mms.detail.isNotEmpty()) lines += mms.detail
        mmsState.text = lines.joinToString("\n")
        mmsState.visibility = View.VISIBLE
    }

    /** Turning it on asks first, with the words SCR01 Tray uses; turning it off does not. */
    private fun smsTapped(on: Boolean) {
        if (!on) {
            setMessaging { it.setEnabled(false) }
            return
        }
        AlertDialog.Builder(this)
            .setTitle(R.string.sms_confirm_title)
            .setMessage(R.string.sms_confirm_message)
            .setPositiveButton(R.string.sms_confirm_enable) { _, _ -> setMessaging { it.setEnabled(true) } }
            .setNegativeButton(R.string.cancel) { _, _ -> setChecked(smsSwitch, false) }
            .setOnCancelListener { setChecked(smsSwitch, false) }
            .show()
    }

    /** Changing the APN can pause the SCR01's internet for a moment: asked first, both ways. */
    private fun mmsApnTapped(on: Boolean) {
        AlertDialog.Builder(this)
            .setTitle(if (on) R.string.mms_apn_confirm_title else R.string.mms_apn_undo_title)
            .setMessage(R.string.mms_apn_confirm_message)
            .setPositiveButton(if (on) R.string.mms_apn_confirm_set_up else R.string.mms_apn_confirm_undo) { _, _ ->
                setMessaging { it.setMmsApn(on) }
            }
            .setNegativeButton(R.string.cancel) { _, _ -> setChecked(mmsApnSwitch, !on) }
            .setOnCancelListener { setChecked(mmsApnSwitch, !on) }
            .show()
    }

    /** Saves the settings as last read with one change. */
    private fun setMessaging(change: (MessagingSettings.Builder) -> MessagingSettings.Builder) {
        smsSwitch.isEnabled = false
        mmsApnSwitch.isEnabled = false
        val settings = change(messagingSettings.toBuilder()).build()
        thread {
            val state = runCatching { CompanionHost.setMessaging(settings) }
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

    // SIP

    private fun refreshSip() {
        thread {
            val state = runCatching { CompanionHost.sip() }
            runOnUiThread { if (!isDestroyed) showSip(state.getOrNull(), state.exceptionOrNull()) }
        }
    }

    /**
     * SIP's switches, what it listens on, the devices registered, the PBX and the call. Phone
     * numbers never show here: the call line is direction and codec only.
     */
    private fun showSip(state: SipState?, error: Throwable?) {
        if (state == null) {
            sipState.text = getString(R.string.sip_state_unknown, error?.message ?: "?")
            sipSwitch.isEnabled = false
            sipAccount.visibility = View.GONE
            sipAnywhereSwitch.visibility = View.GONE
            sipAnywhereNote.visibility = View.GONE
            sipDevices.removeAllViews()
            return
        }
        val settings = state.settings
        sipSettings = settings
        sipPasswordSet = settings.passwordSet
        val enabled = settings.enabled
        setChecked(sipSwitch, enabled)
        // Turning it off always works; turning it on needs call audio (Go says why not).
        sipSwitch.isEnabled = true
        sipWarning.visibility = View.VISIBLE
        sipAccount.visibility = View.VISIBLE
        sipAnywhereSwitch.visibility = View.VISIBLE
        sipAnywhereNote.visibility = View.VISIBLE
        setChecked(sipAnywhereSwitch, settings.allowAnywhere)
        // The fields are filled once, then only an empty, unfocused username: not while someone types.
        if (!sipLoaded || !sipUsername.hasFocus() && sipUsername.text.isEmpty()) {
            sipUsername.setText(settings.username)
        }
        if (!sipLoaded) {
            if (settings.passwordSet) {
                sipPassword.setText("")
                sipPasswordNote.text = getString(R.string.sip_password_set)
            } else {
                sipPassword.setText(generatePassword())
                sipPasswordNote.text = getString(R.string.sip_password_generated)
            }
        }
        sipPassword.hint = getString(if (settings.passwordSet) R.string.sip_password_keep else R.string.sip_password)
        sipLoaded = true

        val lines = mutableListOf<String>()
        lines += getString(
            when {
                !enabled -> R.string.sip_state_off
                state.running -> R.string.sip_state_running
                else -> R.string.sip_state_not_running
            }
        )
        if (enabled && state.listeningCount > 0) lines += getString(R.string.sip_state_listening, state.listeningList.joinToString(", "))
        if (!state.callAudio) lines += getString(R.string.sip_state_no_call_audio)
        if (state.detail.isNotEmpty()) lines += state.detail
        if (settings.trunk && state.hasTrunk()) {
            val trunk = getString(if (state.trunk.registered) R.string.sip_state_trunk_registered else R.string.sip_state_trunk_not_registered)
            lines += if (state.trunk.detail.isEmpty()) trunk else "$trunk (${state.trunk.detail})"
        }
        if (state.hasCall()) lines += callLine(state.call)
        if (state.authFailuresLastHour > 0) lines += getString(R.string.sip_state_failures, state.authFailuresLastHour)
        if (state.callsLastHour > 0) lines += getString(R.string.sip_state_calls, state.callsLastHour)
        sipState.text = lines.joinToString("\n")
        showSipDevices(state, enabled)
    }

    private fun callLine(call: SipCall): String {
        val detail = mutableListOf<String>()
        if (call.detail.isNotEmpty()) detail += call.detail
        if (call.viaTrunk) detail += getString(R.string.sip_state_call_trunk)
        if (call.sinceMs > 0) detail += DateUtils.getRelativeTimeSpanString(call.sinceMs).toString()
        val joined = detail.joinToString(", ")
        return getString(
            if (call.direction == SipCall.Direction.DIRECTION_INCOMING) R.string.sip_state_call_incoming else R.string.sip_state_call_outgoing,
            joined,
        )
    }

    private fun showSipDevices(state: SipState, enabled: Boolean) {
        sipDevices.removeAllViews()
        if (!enabled || !state.settings.registrar) return
        sipDevices.addView(text(getString(R.string.sip_devices_heading), 15f).apply { setPadding(0, dp(8), 0, dp(2)) })
        if (state.registrationsCount == 0) {
            sipDevices.addView(text(getString(R.string.sip_devices_none), 14f))
            return
        }
        val times = DateFormat.getTimeInstance(DateFormat.SHORT)
        for (registration in state.registrationsList) {
            val parts = mutableListOf(registration.userAgent.ifEmpty { getString(R.string.sip_device_unnamed) })
            parts += registration.transport.name.removePrefix("SIP_TRANSPORT_").takeIf { it != "UNSPECIFIED" } ?: ""
            if (registration.remote) parts += getString(R.string.sip_device_remote)
            if (registration.expiresMs > 0) parts += getString(R.string.sip_device_until, times.format(Date(registration.expiresMs)))
            val row = LinearLayout(this).apply { orientation = LinearLayout.HORIZONTAL }
            row.addView(text(parts.filter { it.isNotEmpty() }.joinToString(" · "), 14f), LinearLayout.LayoutParams(0, WRAP_CONTENT, 1f))
            row.addView(button(R.string.push_remove) {
                val id = registration.id
                thread {
                    runCatching { CompanionHost.removeSipRegistration(id) }
                    runOnUiThread { if (!isDestroyed) refreshSip() }
                }
            })
            sipDevices.addView(row)
        }
    }

    /** Turning it on asks first, with the toll-fraud warning; turning it off does not. */
    private fun sipTapped(on: Boolean) {
        if (!on) {
            setSip { it.setEnabled(false) }
            return
        }
        // The registrar needs an account; with only a PBX trunk, the PBX's credentials do.
        val account = sipAccountChange(requirePassword = !sipPasswordSet)
        if (account == null && !sipSettings.trunk) {
            setChecked(sipSwitch, false)
            return
        }
        AlertDialog.Builder(this)
            .setTitle(R.string.sip_confirm_title)
            .setMessage(R.string.sip_warning)
            .setPositiveButton(R.string.sip_confirm_enable) { _, _ ->
                setSip {
                    account?.invoke(it)
                    // Softphones register here unless only a PBX trunk is set up.
                    if (!it.registrar && !it.trunk) it.setRegistrar(true)
                    it.setEnabled(true)
                }
            }
            .setNegativeButton(R.string.cancel) { _, _ -> setChecked(sipSwitch, false) }
            .setOnCancelListener { setChecked(sipSwitch, false) }
            .show()
    }

    private fun sipAnywhereTapped(on: Boolean) {
        if (!on) {
            setSip { it.setAllowAnywhere(false) }
            return
        }
        AlertDialog.Builder(this)
            .setTitle(R.string.sip_anywhere_confirm_title)
            .setMessage(R.string.sip_anywhere_confirm_message)
            .setPositiveButton(R.string.sip_anywhere_confirm_allow) { _, _ -> setSip { it.setAllowAnywhere(true) } }
            .setNegativeButton(R.string.cancel) { _, _ -> setChecked(sipAnywhereSwitch, false) }
            .setOnCancelListener { setChecked(sipAnywhereSwitch, false) }
            .show()
    }

    private fun saveSipAccount() {
        val change = sipAccountChange(requirePassword = false) ?: return
        setSip(saved = true) { change(it) }
    }

    /**
     * The username and password as typed, checked; null (with the reason shown) when they
     * cannot be saved. An empty password keeps the saved one, except with a new username:
     * the stored digest is per username.
     */
    private fun sipAccountChange(requirePassword: Boolean): ((SipSettings.Builder) -> Unit)? {
        val username = sipUsername.text.toString().trim()
        val password = sipPassword.text.toString()
        val problem = when {
            username.isEmpty() -> R.string.sip_need_username
            password.isEmpty() && requirePassword -> R.string.sip_need_account
            password.isEmpty() && username != sipSettings.username -> R.string.sip_need_password
            password.isNotEmpty() && password.length < SIP_PASSWORD_MIN -> R.string.sip_password_short
            else -> null
        }
        if (problem != null) {
            sipPasswordNote.text = getString(problem)
            return null
        }
        return { builder ->
            builder.setUsername(username)
            if (password.isNotEmpty()) builder.setPassword(password)
        }
    }

    /** Saves the settings as last read with one change; passwords go only when one was typed. */
    private fun setSip(saved: Boolean = false, change: (SipSettings.Builder) -> Unit) {
        sipSwitch.isEnabled = false
        sipAnywhereSwitch.isEnabled = false
        val builder = sipSettings.toBuilder().clearPassword().clearPasswordSet()
        change(builder)
        val settings = builder.build()
        val sentPassword = settings.password.isNotEmpty()
        thread {
            val state = runCatching { CompanionHost.setSip(settings) }
            runOnUiThread {
                if (isDestroyed) return@runOnUiThread
                sipAnywhereSwitch.isEnabled = true
                val result = state.getOrNull()
                if (result == null) {
                    refreshSip()
                    sipPasswordNote.text = getString(R.string.sip_state_unknown, state.exceptionOrNull()?.message ?: "?")
                    return@runOnUiThread
                }
                if (sentPassword) sipPassword.setText("")
                showSip(result, null)
                if (saved || sentPassword) sipPasswordNote.text = getString(R.string.sip_saved)
            }
        }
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
        const val SIP_REFRESH_MS = 5_000L
        const val SIP_PASSWORD_MIN = 12
        const val SIP_PASSWORD_LENGTH = 20
        // No 0/O, 1/l/I: typed by hand into a softphone.
        const val SIP_PASSWORD_ALPHABET = "abcdefghijkmnopqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"
        val random = SecureRandom()

        fun generatePassword(): String =
            String(CharArray(SIP_PASSWORD_LENGTH) { SIP_PASSWORD_ALPHABET[random.nextInt(SIP_PASSWORD_ALPHABET.length)] })
        // KernelSU Next, then KernelSU.
        val MANAGERS = listOf("com.rifsxd.ksunext", "me.weishu.kernelsu")

        /** The certificate's SHA-256 as SCR01 Tray shows it: the first 32 hex, in 8 groups of 4. */
        fun groups(fingerprint: String): String =
            fingerprint.filter { it.isLetterOrDigit() }.uppercase().take(32).chunked(4).joinToString(" ")
    }
}
