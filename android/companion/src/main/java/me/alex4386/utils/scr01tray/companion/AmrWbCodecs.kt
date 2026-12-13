package me.alex4386.utils.scr01tray.companion

import android.media.MediaCodec
import android.media.MediaFormat
import com.google.protobuf.ByteString
import me.alex4386.utils.scr01tray.proto.HostCodecOpenRequest
import me.alex4386.utils.scr01tray.proto.HostCodecOpenResponse
import me.alex4386.utils.scr01tray.proto.HostCodecProcessRequest
import me.alex4386.utils.scr01tray.proto.HostCodecProcessResponse
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.atomic.AtomicLong

/**
 * Android's AMR-WB MediaCodecs for the library's call audio: frames in, frames out, in
 * storage format and 16 kHz PCM16. Go may call from any thread; one id is used by one
 * goroutine at a time. Exceptions reach Go as errors.
 */
object AmrWbCodecs {
    private class Entry(val codec: MediaCodec, var ptsUs: Long = 0)

    private val codecs = ConcurrentHashMap<Long, Entry>()
    private val ids = AtomicLong()

    fun open(request: HostCodecOpenRequest): HostCodecOpenResponse {
        val encoder = when (request.kind) {
            HostCodecOpenRequest.Kind.KIND_AMR_WB_DECODER -> false
            HostCodecOpenRequest.Kind.KIND_AMR_WB_ENCODER -> true
            else -> throw IllegalArgumentException("codec kind ${request.kindValue}")
        }
        val format = MediaFormat.createAudioFormat(MediaFormat.MIMETYPE_AUDIO_AMR_WB, SAMPLE_RATE, 1)
        val codec = if (encoder) {
            format.setInteger(MediaFormat.KEY_BIT_RATE, request.bitRate.takeIf { it > 0 } ?: DEFAULT_BIT_RATE)
            MediaCodec.createEncoderByType(MediaFormat.MIMETYPE_AUDIO_AMR_WB)
        } else {
            MediaCodec.createDecoderByType(MediaFormat.MIMETYPE_AUDIO_AMR_WB)
        }
        try {
            codec.configure(format, null, null, if (encoder) MediaCodec.CONFIGURE_FLAG_ENCODE else 0)
            codec.start()
        } catch (e: Exception) {
            codec.release()
            throw e
        }
        val id = ids.incrementAndGet()
        codecs[id] = Entry(codec)
        return HostCodecOpenResponse.newBuilder().setId(id).setName(codec.name).build()
    }

    /** Queues one input and returns whatever came out, in order. */
    fun process(request: HostCodecProcessRequest): HostCodecProcessResponse {
        val entry = codecs[request.id] ?: throw IllegalArgumentException("no codec ${request.id}")
        val codec = entry.codec
        val response = HostCodecProcessResponse.newBuilder()

        var index = codec.dequeueInputBuffer(TIMEOUT_US)
        if (index < 0) {
            drain(codec, response)
            index = codec.dequeueInputBuffer(TIMEOUT_US)
            if (index < 0) throw IllegalStateException("codec ${request.id} has no input buffer")
        }
        val input = codec.getInputBuffer(index) ?: throw IllegalStateException("codec ${request.id} input $index")
        input.clear()
        request.input.copyTo(input)
        codec.queueInputBuffer(index, 0, request.input.size(), entry.ptsUs, 0)
        entry.ptsUs += FRAME_US

        drain(codec, response)
        return response.build()
    }

    fun close(id: Long) {
        val entry = codecs.remove(id) ?: return
        runCatching { entry.codec.stop() }
        runCatching { entry.codec.release() }
    }

    /** Releases what the library left open, once it has stopped and can no longer ask. */
    fun closeAll() {
        codecs.keys.forEach(::close)
    }

    private fun drain(codec: MediaCodec, response: HostCodecProcessResponse.Builder) {
        val info = MediaCodec.BufferInfo()
        var timeout = TIMEOUT_US
        while (true) {
            val index = codec.dequeueOutputBuffer(info, timeout)
            timeout = 0
            when {
                index == MediaCodec.INFO_TRY_AGAIN_LATER -> return
                index < 0 -> continue // INFO_OUTPUT_FORMAT_CHANGED
                else -> {
                    if (info.flags and MediaCodec.BUFFER_FLAG_CODEC_CONFIG == 0 && info.size > 0) {
                        val output = codec.getOutputBuffer(index) ?: throw IllegalStateException("output $index")
                        output.position(info.offset).limit(info.offset + info.size)
                        response.addOutput(ByteString.copyFrom(output))
                    }
                    codec.releaseOutputBuffer(index, false)
                }
            }
        }
    }

    private const val SAMPLE_RATE = 16_000
    private const val DEFAULT_BIT_RATE = 12_650
    private const val FRAME_US = 20_000L
    private const val TIMEOUT_US = 10_000L
}
