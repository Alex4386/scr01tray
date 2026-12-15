package me.alex4386.utils.scr01tray.companion

import android.media.MediaCodec
import android.media.MediaCodecList
import android.media.MediaFormat
import android.util.Log
import com.google.protobuf.ByteString
import me.alex4386.utils.scr01tray.proto.HostCodecListResponse
import me.alex4386.utils.scr01tray.proto.HostCodecOpenRequest
import me.alex4386.utils.scr01tray.proto.HostCodecOpenResponse
import me.alex4386.utils.scr01tray.proto.HostCodecProcessRequest
import me.alex4386.utils.scr01tray.proto.HostCodecProcessResponse
import java.nio.ByteBuffer
import java.nio.ByteOrder
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.atomic.AtomicLong

/**
 * Android's audio MediaCodecs for the library's call audio and SIP: AMR-WB (storage-format
 * frames <-> 16 kHz PCM16) and Opus (packets <-> PCM16; the decoder's output rate is reported
 * back, the library resamples). Only AOSP codecs through MediaCodec: nothing proprietary.
 * Go may call from any thread; one id is used by one goroutine at a time. Exceptions reach
 * Go as errors.
 */
object AudioCodecs {
    private class Entry(val codec: MediaCodec, val outputRate: Int, var ptsUs: Long = 0)

    private val codecs = ConcurrentHashMap<Long, Entry>()
    private val ids = AtomicLong()

    fun open(request: HostCodecOpenRequest): HostCodecOpenResponse {
        val (mime, encoder) = when (request.kind) {
            HostCodecOpenRequest.Kind.KIND_AMR_WB_DECODER -> MediaFormat.MIMETYPE_AUDIO_AMR_WB to false
            HostCodecOpenRequest.Kind.KIND_AMR_WB_ENCODER -> MediaFormat.MIMETYPE_AUDIO_AMR_WB to true
            HostCodecOpenRequest.Kind.KIND_OPUS_DECODER -> MediaFormat.MIMETYPE_AUDIO_OPUS to false
            HostCodecOpenRequest.Kind.KIND_OPUS_ENCODER -> MediaFormat.MIMETYPE_AUDIO_OPUS to true
            else -> throw IllegalArgumentException("codec kind ${request.kindValue}")
        }
        val opus = mime == MediaFormat.MIMETYPE_AUDIO_OPUS
        val format = if (opus) opusFormat(request, encoder) else amrWbFormat(request, encoder)
        val codec = if (encoder) MediaCodec.createEncoderByType(mime) else MediaCodec.createDecoderByType(mime)
        val outputRate = try {
            codec.configure(format, null, null, if (encoder) MediaCodec.CONFIGURE_FLAG_ENCODE else 0)
            codec.start()
            outputSampleRate(codec, if (opus && !encoder) OPUS_DECODER_RATE else SAMPLE_RATE)
        } catch (e: Exception) {
            codec.release()
            throw e
        }
        val id = ids.incrementAndGet()
        codecs[id] = Entry(codec, outputRate)
        return HostCodecOpenResponse.newBuilder()
            .setId(id)
            .setName(codec.name)
            .setOutputSampleRate(outputRate)
            .build()
    }

    /** Queues one input and returns whatever came out, in order. */
    fun process(request: HostCodecProcessRequest): HostCodecProcessResponse {
        val entry = codecs[request.id] ?: throw IllegalArgumentException("no codec ${request.id}")
        val codec = entry.codec
        val response = HostCodecProcessResponse.newBuilder()

        var index = codec.dequeueInputBuffer(TIMEOUT_US)
        if (index < 0) {
            drain(entry, response)
            index = codec.dequeueInputBuffer(TIMEOUT_US)
            if (index < 0) throw IllegalStateException("codec ${request.id} has no input buffer")
        }
        val input = codec.getInputBuffer(index) ?: throw IllegalStateException("codec ${request.id} input $index")
        input.clear()
        request.input.copyTo(input)
        codec.queueInputBuffer(index, 0, request.input.size(), entry.ptsUs, 0)
        entry.ptsUs += FRAME_US

        drain(entry, response)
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

    /**
     * The kinds this SCR01 can open, with the codec Android would pick for each (the first
     * regular codec of that type and direction, as createDecoderByType/createEncoderByType
     * choose). kinds and names are parallel.
     */
    fun list(): HostCodecListResponse {
        val response = HostCodecListResponse.newBuilder()
        val infos = MediaCodecList(MediaCodecList.REGULAR_CODECS).codecInfos
        for ((kind, mime, encoder) in KINDS) {
            val info = infos.firstOrNull { info ->
                info.isEncoder == encoder && info.supportedTypes.any { it.equals(mime, ignoreCase = true) }
            } ?: continue
            response.addKinds(kind).addNames(info.name)
        }
        return response.build()
    }

    private fun amrWbFormat(request: HostCodecOpenRequest, encoder: Boolean): MediaFormat =
        MediaFormat.createAudioFormat(MediaFormat.MIMETYPE_AUDIO_AMR_WB, SAMPLE_RATE, 1).apply {
            if (encoder) setInteger(MediaFormat.KEY_BIT_RATE, request.bitRate.takeIf { it > 0 } ?: DEFAULT_BIT_RATE)
        }

    /**
     * Opus, mono. The encoder runs at the library's rate (16 kHz by default), takes 20 ms of
     * PCM16 per input, and its first output (codec config) is dropped in drain. The decoder is
     * configured at 48 kHz, the rate Android's Opus decoders put out whatever the stream's
     * input rate, so the rate reported at open is the one that comes out. It needs the
     * OpusHead from the library as csd-0 and the pre-skip and seek pre-roll, in nanoseconds, as
     * csd-1 and csd-2 (native-order 64-bit, as MediaExtractor gives them).
     */
    private fun opusFormat(request: HostCodecOpenRequest, encoder: Boolean): MediaFormat {
        val rate = if (encoder) request.sampleRate.takeIf { it > 0 } ?: SAMPLE_RATE else OPUS_DECODER_RATE
        val channels = request.channels.takeIf { it > 0 } ?: 1
        val format = MediaFormat.createAudioFormat(MediaFormat.MIMETYPE_AUDIO_OPUS, rate, channels)
        if (encoder) {
            format.setInteger(MediaFormat.KEY_BIT_RATE, request.bitRate.takeIf { it > 0 } ?: OPUS_BIT_RATE)
            format.setInteger(MediaFormat.KEY_COMPLEXITY, OPUS_COMPLEXITY)
        } else {
            require(!request.csd0.isEmpty) { "Opus decoder needs an OpusHead" }
            format.setByteBuffer("csd-0", ByteBuffer.wrap(request.csd0.toByteArray()))
            format.setByteBuffer("csd-1", nanos(request.codecDelayNs))
            format.setByteBuffer("csd-2", nanos(request.seekPrerollNs.takeIf { it > 0 } ?: OPUS_SEEK_PREROLL_NS))
        }
        return format
    }

    private fun nanos(value: Long): ByteBuffer =
        ByteBuffer.allocate(8).order(ByteOrder.nativeOrder()).putLong(value).apply { flip() }

    /** What the codec says it puts out; the fallback when it does not say yet. */
    private fun outputSampleRate(codec: MediaCodec, fallback: Int): Int =
        runCatching { codec.outputFormat.getInteger(MediaFormat.KEY_SAMPLE_RATE) }.getOrNull()?.takeIf { it > 0 } ?: fallback

    private fun drain(entry: Entry, response: HostCodecProcessResponse.Builder) {
        val codec = entry.codec
        val info = MediaCodec.BufferInfo()
        var timeout = TIMEOUT_US
        while (true) {
            val index = codec.dequeueOutputBuffer(info, timeout)
            timeout = 0
            when {
                index == MediaCodec.INFO_TRY_AGAIN_LATER -> return
                index == MediaCodec.INFO_OUTPUT_FORMAT_CHANGED -> {
                    // The rate went to Go at open; say so if the codec changed its mind.
                    val rate = outputSampleRate(codec, entry.outputRate)
                    if (rate != entry.outputRate) Log.w(TAG, "${codec.name}: output ${rate} Hz, not ${entry.outputRate}")
                }
                index < 0 -> continue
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

    private val KINDS = listOf(
        Triple(HostCodecOpenRequest.Kind.KIND_AMR_WB_DECODER, MediaFormat.MIMETYPE_AUDIO_AMR_WB, false),
        Triple(HostCodecOpenRequest.Kind.KIND_AMR_WB_ENCODER, MediaFormat.MIMETYPE_AUDIO_AMR_WB, true),
        Triple(HostCodecOpenRequest.Kind.KIND_OPUS_DECODER, MediaFormat.MIMETYPE_AUDIO_OPUS, false),
        Triple(HostCodecOpenRequest.Kind.KIND_OPUS_ENCODER, MediaFormat.MIMETYPE_AUDIO_OPUS, true),
    )

    private const val TAG = "SCR01Voice"
    private const val SAMPLE_RATE = 16_000
    private const val DEFAULT_BIT_RATE = 12_650
    private const val OPUS_BIT_RATE = 24_000
    private const val OPUS_COMPLEXITY = 5
    // Android's Opus decoder (c2.android.opus.decoder) puts out 48 kHz whatever the stream's rate.
    private const val OPUS_DECODER_RATE = 48_000
    private const val OPUS_SEEK_PREROLL_NS = 80_000_000L
    private const val FRAME_US = 20_000L
    private const val TIMEOUT_US = 10_000L
}
