package me.alex4386.utils.scr01tray.companion

import android.app.Activity
import android.content.Intent
import android.os.Bundle
import android.text.format.DateUtils
import android.util.TypedValue
import android.view.View
import android.view.ViewGroup.LayoutParams.MATCH_PARENT
import android.view.ViewGroup.LayoutParams.WRAP_CONTENT
import android.widget.Button
import android.widget.LinearLayout
import android.widget.ScrollView
import android.widget.Switch
import android.widget.TextView
import me.alex4386.utils.scr01tray.core.Readings
import kotlin.concurrent.thread

/**
 * The companion's screen: whether it runs and starts at boot, the devices signed
 * in with the SCR01's admin password, and root. Without root it serves status and messages; once
 * KernelSU grants it root, it serves everything, a root shell included.
 */
class MainActivity : Activity() {
    private lateinit var status: TextView
    private lateinit var readings: LinearLayout
    private lateinit var devices: LinearLayout
    private lateinit var bootSwitch: Switch
    private lateinit var bootText: TextView
    private lateinit var root: TextView
    private lateinit var steps: TextView
    private lateinit var openManager: Button
    private lateinit var check: Button
    private lateinit var callAudio: TextView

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
        column.addView(button(R.string.sign_out_all) {
            thread {
                runCatching { CompanionHost.signOut("") }
                runOnUiThread { refreshDevices() }
            }
        }, LinearLayout.LayoutParams(WRAP_CONTENT, WRAP_CONTENT))
        column.addView(text(getString(R.string.sign_out_note), 13f))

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

    private fun refresh(recheck: Boolean) {
        refreshBoot()
        refreshDevices()
        refreshReadings()
        thread {
            val state = runCatching { CompanionHost.state(recheckRoot = recheck) }.getOrNull()
            val supported = state?.rootSupported ?: false
            val granted = state?.rootGranted ?: false
            runOnUiThread {
                val addresses = state?.addressesList.orEmpty()
                status.text = if (state != null && addresses.isEmpty()) {
                    getString(R.string.status_no_address)
                } else {
                    getString(R.string.status_running) + "\n\n" +
                        getString(R.string.status_listening, addresses.joinToString(", "))
                }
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
            }
        }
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
            val sessions = runCatching { CompanionHost.state().sessionsList }.getOrDefault(emptyList())
            runOnUiThread {
                devices.removeAllViews()
                if (sessions.isEmpty()) {
                    devices.addView(text(getString(R.string.devices_none), 15f))
                }
                for (session in sessions) {
                    val row = LinearLayout(this).apply { orientation = LinearLayout.HORIZONTAL }
                    val seen = DateUtils.getRelativeTimeSpanString(session.lastUsedMs)
                    row.addView(
                        text(getString(R.string.device_line, session.name, seen), 15f),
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
        }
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
        // KernelSU Next, then KernelSU.
        val MANAGERS = listOf("com.rifsxd.ksunext", "me.weishu.kernelsu")
    }
}
