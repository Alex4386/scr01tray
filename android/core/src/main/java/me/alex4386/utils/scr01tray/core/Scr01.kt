package me.alex4386.utils.scr01tray.core

import com.google.protobuf.MessageLite
import com.google.protobuf.Parser
import me.alex4386.utils.scr01tray.proto.CallResult
import me.alex4386.utils.scr01tray.proto.StreamEvent

/** A method's error, as libscr01tray gave it. */
class Scr01Exception(message: String) : Exception(message)

/** libscr01tray's calls with their messages. They block: call them off the main thread. */
object Scr01 {
    fun <T : MessageLite> call(method: String, request: MessageLite?, parser: Parser<T>): T {
        val result = CallResult.parseFrom(
            Libscr01tray.call(method.toByteArray(), request?.toByteArray() ?: ByteArray(0))
        )
        return when (result.resultCase) {
            CallResult.ResultCase.OK -> parser.parseFrom(result.ok)
            CallResult.ResultCase.ERROR -> throw Scr01Exception(result.error)
            else -> throw Scr01Exception("$method answered nothing")
        }
    }

    /**
     * Opens a stream: onMessage gets each of its messages, then onEnd once, with the error
     * when it failed. Both run on the library's threads.
     */
    fun <T : MessageLite> stream(
        method: String,
        request: MessageLite?,
        parser: Parser<T>,
        onMessage: (T) -> Unit,
        onEnd: (Scr01Exception?) -> Unit,
    ): Stream {
        val id = Libscr01tray.openStream(method.toByteArray(), request?.toByteArray() ?: ByteArray(0)) { bytes ->
            val event = StreamEvent.parseFrom(bytes)
            when (event.eventCase) {
                StreamEvent.EventCase.MESSAGE -> onMessage(parser.parseFrom(event.message))
                StreamEvent.EventCase.ERROR -> onEnd(Scr01Exception(event.error))
                else -> onEnd(null)
            }
        }
        return Stream(id)
    }

    class Stream internal constructor(private val id: Long) : AutoCloseable {
        fun send(message: MessageLite): Boolean = Libscr01tray.streamSend(id, message.toByteArray())
        override fun close() = Libscr01tray.streamClose(id)
    }
}
