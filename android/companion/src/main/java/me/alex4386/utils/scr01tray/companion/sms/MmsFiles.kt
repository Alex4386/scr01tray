package me.alex4386.utils.scr01tray.companion.sms

import android.content.ContentProvider
import android.content.ContentValues
import android.content.Context
import android.database.Cursor
import android.net.Uri
import android.os.ParcelFileDescriptor
import java.io.File
import java.io.FileNotFoundException

/**
 * The MMS PDU files libscr01tray writes (files/mms/<uuid>.pdu), handed to Android's MMS
 * service by URI: SmsManager grants com.android.phone read (send) or read and write
 * (download) on one file for one request. Not exported; only those grants reach it.
 */
class MmsFiles : ContentProvider() {
    override fun onCreate(): Boolean = true

    override fun openFile(uri: Uri, mode: String): ParcelFileDescriptor {
        val file = file(context ?: throw FileNotFoundException("no context"), uri)
            ?: throw FileNotFoundException("not an MMS file")
        // The download may ask for any write mode (w, wt, rw, rwt): the file is written whole.
        val flags = if ('w' in mode) {
            ParcelFileDescriptor.MODE_WRITE_ONLY or ParcelFileDescriptor.MODE_CREATE or ParcelFileDescriptor.MODE_TRUNCATE
        } else if (mode == "r") {
            ParcelFileDescriptor.MODE_READ_ONLY
        } else {
            throw FileNotFoundException("mode $mode")
        }
        return ParcelFileDescriptor.open(file, flags)
    }

    override fun getType(uri: Uri): String? = if (NAME.matches(uri.lastPathSegment.orEmpty())) MIME else null

    override fun query(uri: Uri, projection: Array<out String>?, selection: String?, selectionArgs: Array<out String>?, sortOrder: String?): Cursor? = null
    override fun insert(uri: Uri, values: ContentValues?): Uri? = null
    override fun delete(uri: Uri, selection: String?, selectionArgs: Array<out String>?): Int = 0
    override fun update(uri: Uri, values: ContentValues?, selection: String?, selectionArgs: Array<out String>?): Int = 0

    companion object {
        private const val MIME = "application/vnd.wap.mms-message"
        private val NAME = Regex("^[0-9a-f-]{36}\\.pdu$")

        fun authority(context: Context): String = "${context.packageName}.mms"

        /** Where libscr01tray keeps the PDU files: its data directory is filesDir. */
        fun directory(context: Context): File = File(context.filesDir, "mms")

        /**
         * A PDU file by its name, or by a path whose last part is its name (libscr01tray may
         * give either). Null for anything else: no other file is ever opened.
         */
        fun fileNamed(context: Context, nameOrPath: String): File? {
            val name = nameOrPath.substringAfterLast('/')
            if (!NAME.matches(name)) return null
            return File(directory(context), name)
        }

        /** The URI SmsManager gets for a PDU file. */
        fun uri(context: Context, file: File): Uri =
            Uri.Builder().scheme("content").authority(authority(context)).appendPath(file.name).build()

        private fun file(context: Context, uri: Uri): File? {
            if (uri.authority != authority(context) || uri.pathSegments.size != 1) return null
            return fileNamed(context, uri.pathSegments[0])
        }
    }
}
