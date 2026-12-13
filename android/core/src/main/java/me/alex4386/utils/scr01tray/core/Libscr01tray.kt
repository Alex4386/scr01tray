package me.alex4386.utils.scr01tray.core

/**
 * libscr01tray.so (cmd/libscr01tray, jni.go): the same calls as its C ABI. Methods and
 * their messages are in proto/scr01/v1; Scr01 wraps these with the message types.
 */
object Libscr01tray {
    init {
        System.loadLibrary("scr01tray")
    }

    /** A method's request in, an encoded CallResult out. */
    external fun call(method: ByteArray, request: ByteArray): ByteArray

    /** Opens a stream; sink gets its StreamEvents, on a thread of the library's. Answers its id. */
    external fun openStream(method: ByteArray, request: ByteArray, sink: StreamSink): Long

    /** Input to a stream that takes some. False when it is gone or full. */
    external fun streamSend(id: Long, data: ByteArray): Boolean

    /** Ends a stream: no event comes after it returns. Not from the stream's own sink. */
    external fun streamClose(id: Long)

    /** What answers the library's questions to the app (host.proto's HostOp); null clears it. */
    external fun setHost(host: Host?)
}

/** Gets a stream's encoded StreamEvents. */
fun interface StreamSink {
    fun onEvent(event: ByteArray)
}

/**
 * Answers what the library asks the app, which only an app can do: op is a HostOp, and the
 * request and answer that op's messages. Throw to answer with an error. Called on the
 * library's threads.
 */
fun interface Host {
    fun handle(op: Int, request: ByteArray): ByteArray
}
