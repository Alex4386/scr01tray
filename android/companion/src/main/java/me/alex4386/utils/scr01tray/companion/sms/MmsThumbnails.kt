package me.alex4386.utils.scr01tray.companion.sms

import android.content.Context
import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.graphics.Matrix
import android.media.ExifInterface
import android.net.Uri
import java.io.ByteArrayOutputStream
import java.io.File

/**
 * Small JPEG previews of MMS images, for the clients' message lists: longest side 320 px,
 * at most 24 KB, turned upright. Kept in cache/mms-thumbs (at most 8 MB, oldest used
 * first out), by part id and size, as a part never changes.
 */
object MmsThumbnails {
    const val MAX_SIDE = 320
    const val MAX_BYTES = 24 * 1024
    private const val CACHE_BYTES = 8L * 1024 * 1024
    private const val MAX_PIXELS = 50_000_000L

    /** An image's size as shown (EXIF rotation applied); null when it is not one Android reads. */
    class Size(val width: Int, val height: Int)

    private val sizes = object : LinkedHashMap<Long, Size>(64, 0.75f, true) {
        override fun removeEldestEntry(eldest: MutableMap.MutableEntry<Long, Size>?): Boolean = size > 2048
    }

    fun isImage(contentType: String): Boolean = contentType.lowercase().startsWith("image/")

    /** The image's width and height, from its header only. */
    fun size(context: Context, partId: Long): Size? {
        synchronized(sizes) { sizes[partId]?.let { return it } }
        val uri = partUri(partId)
        val bounds = BitmapFactory.Options().apply { inJustDecodeBounds = true }
        runCatching { context.contentResolver.openInputStream(uri)?.use { BitmapFactory.decodeStream(it, null, bounds) } }
        if (bounds.outWidth <= 0 || bounds.outHeight <= 0) return null
        val turned = rotation(context, uri) % 180 != 0
        val size = if (turned) Size(bounds.outHeight, bounds.outWidth) else Size(bounds.outWidth, bounds.outHeight)
        synchronized(sizes) { sizes[partId] = size }
        return size
    }

    /** The preview, from the cache or made now; null for what cannot be read or is too big. */
    fun get(context: Context, partId: Long, partBytes: Long): ByteArray? {
        val dir = File(context.cacheDir, "mms-thumbs")
        val file = File(dir, "$partId-$partBytes.jpg")
        if (file.isFile) {
            file.setLastModified(System.currentTimeMillis())
            return runCatching { file.readBytes() }.getOrNull()
        }
        val bytes = make(context, partUri(partId)) ?: return null
        runCatching {
            dir.mkdirs()
            val temp = File(dir, file.name + ".tmp")
            temp.writeBytes(bytes)
            temp.renameTo(file)
            trim(dir)
        }
        return bytes
    }

    private fun make(context: Context, uri: Uri): ByteArray? {
        val resolver = context.contentResolver
        val bounds = BitmapFactory.Options().apply { inJustDecodeBounds = true }
        runCatching { resolver.openInputStream(uri)?.use { BitmapFactory.decodeStream(it, null, bounds) } }
        val width = bounds.outWidth
        val height = bounds.outHeight
        if (width <= 0 || height <= 0 || width.toLong() * height > MAX_PIXELS) return null
        var sample = 1
        while (maxOf(width, height) / (sample * 2) >= MAX_SIDE) sample *= 2
        val options = BitmapFactory.Options().apply { inSampleSize = sample }
        val decoded = runCatching { resolver.openInputStream(uri)?.use { BitmapFactory.decodeStream(it, null, options) } }.getOrNull()
            ?: return null
        val scale = MAX_SIDE.toFloat() / maxOf(decoded.width, decoded.height)
        val matrix = Matrix()
        if (scale < 1f) matrix.postScale(scale, scale)
        val degrees = rotation(context, uri)
        if (degrees != 0) matrix.postRotate(degrees.toFloat())
        val bitmap = if (matrix.isIdentity) decoded else Bitmap.createBitmap(decoded, 0, 0, decoded.width, decoded.height, matrix, true)
        if (bitmap !== decoded) decoded.recycle()
        try {
            for (quality in intArrayOf(70, 55, 40, 25)) {
                val out = ByteArrayOutputStream()
                bitmap.compress(Bitmap.CompressFormat.JPEG, quality, out)
                if (out.size() <= MAX_BYTES) return out.toByteArray()
            }
            return null
        } finally {
            bitmap.recycle()
        }
    }

    private fun rotation(context: Context, uri: Uri): Int = runCatching {
        context.contentResolver.openInputStream(uri)?.use {
            when (ExifInterface(it).getAttributeInt(ExifInterface.TAG_ORIENTATION, ExifInterface.ORIENTATION_NORMAL)) {
                ExifInterface.ORIENTATION_ROTATE_90, ExifInterface.ORIENTATION_TRANSPOSE -> 90
                ExifInterface.ORIENTATION_ROTATE_180 -> 180
                ExifInterface.ORIENTATION_ROTATE_270, ExifInterface.ORIENTATION_TRANSVERSE -> 270
                else -> 0
            }
        } ?: 0
    }.getOrDefault(0)

    /** Oldest used first out, down to the cap. */
    private fun trim(dir: File) {
        val files = dir.listFiles()?.filter { it.isFile } ?: return
        var total = files.sumOf { it.length() }
        if (total <= CACHE_BYTES) return
        for (file in files.sortedBy { it.lastModified() }) {
            if (total <= CACHE_BYTES) break
            total -= file.length()
            file.delete()
        }
    }

    fun partUri(partId: Long): Uri = Uri.parse("content://mms/part/$partId")
}
