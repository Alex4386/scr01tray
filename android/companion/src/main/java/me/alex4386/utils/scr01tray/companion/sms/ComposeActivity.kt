package me.alex4386.utils.scr01tray.companion.sms

import android.app.Activity
import android.net.Uri
import android.os.Bundle
import android.text.InputType
import android.util.TypedValue
import android.view.ViewGroup.LayoutParams.MATCH_PARENT
import android.view.ViewGroup.LayoutParams.WRAP_CONTENT
import android.widget.Button
import android.widget.EditText
import android.widget.LinearLayout
import android.widget.TextView
import android.widget.Toast
import android.content.Intent
import me.alex4386.utils.scr01tray.companion.R
import kotlin.concurrent.thread

/**
 * SENDTO sms:/smsto: — the SMS role requires an app to take it. A small form: the number
 * and text from the intent, and Send. Messages are read and written from SCR01 Tray.
 */
class ComposeActivity : Activity() {
    private lateinit var to: EditText
    private lateinit var body: EditText
    private lateinit var send: Button

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        val padding = dp(20)
        val column = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            setPadding(padding, padding, padding, padding)
        }
        column.addView(TextView(this).apply {
            text = getString(R.string.compose_title)
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 22f)
        })
        to = EditText(this).apply {
            hint = getString(R.string.compose_to)
            inputType = InputType.TYPE_CLASS_PHONE
            setText(intent.data?.let { recipients(it) }.orEmpty().joinToString(", "))
        }
        column.addView(to, LinearLayout.LayoutParams(MATCH_PARENT, WRAP_CONTENT))
        body = EditText(this).apply {
            hint = getString(R.string.compose_body)
            inputType = InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_FLAG_MULTI_LINE or InputType.TYPE_TEXT_FLAG_CAP_SENTENCES
            minLines = 3
            setText(initialBody(intent))
        }
        column.addView(body, LinearLayout.LayoutParams(MATCH_PARENT, WRAP_CONTENT))
        send = Button(this).apply {
            text = getString(R.string.compose_send)
            setOnClickListener { send() }
        }
        column.addView(send, LinearLayout.LayoutParams(WRAP_CONTENT, WRAP_CONTENT))
        setContentView(column)
    }

    private fun send() {
        val recipients = split(to.text.toString())
        val text = body.text.toString()
        if (recipients.isEmpty() || text.isEmpty()) {
            Toast.makeText(this, R.string.compose_missing, Toast.LENGTH_SHORT).show()
            return
        }
        send.isEnabled = false
        val app = applicationContext
        thread {
            val failed = recipients.count { runCatching { Sender.sendSms(app, it, text) }.isFailure }
            runOnUiThread {
                Toast.makeText(this, if (failed == 0) R.string.compose_sent else R.string.compose_failed, Toast.LENGTH_SHORT).show()
                if (failed == 0) finish() else send.isEnabled = true
            }
        }
    }

    private fun initialBody(intent: Intent): String =
        intent.getStringExtra("sms_body")
            ?: intent.getStringExtra(Intent.EXTRA_TEXT)
            ?: intent.data?.let { bodyOf(it) }
            ?: ""

    private fun dp(value: Int) =
        TypedValue.applyDimension(TypedValue.COMPLEX_UNIT_DIP, value.toFloat(), resources.displayMetrics).toInt()

    companion object {
        /** The numbers in sms:, smsto:, mms: or mmsto: data, without the ?body= part. */
        fun recipients(uri: Uri): List<String> = split(uri.schemeSpecificPart.orEmpty().substringBefore('?'))

        private fun bodyOf(uri: Uri): String? =
            uri.schemeSpecificPart.orEmpty().substringAfter('?', "").split('&')
                .firstOrNull { it.startsWith("body=") }?.removePrefix("body=")?.let { Uri.decode(it) }

        private fun split(text: String): List<String> =
            text.split(',', ';').map { it.trim() }.filter { it.isNotEmpty() }
    }
}
