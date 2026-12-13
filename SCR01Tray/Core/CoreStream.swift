import Foundation
import SCR01TrayCore
import SwiftProtobuf

/// What the C callback reaches: bytes in, decoded by the stream. Not generic, as a C
/// function pointer cannot capture generic parameters.
private final class Box: @unchecked Sendable {
    let handle: (Data) -> Void
    let finish: () -> Void
    init(handle: @escaping (Data) -> Void, finish: @escaping () -> Void) {
        self.handle = handle
        self.finish = finish
    }
}

private let streamCallback: scr01_event_fn = { context, event, length in
    guard let context, let event else { return }
    Unmanaged<Box>.fromOpaque(context).takeUnretainedValue().handle(Data(bytes: event, count: Int(length)))
}

/// A stream from the Go core (companion.watchMessages, companion.terminal, ...). Its
/// events arrive as an AsyncStream of the method's message; it ends with the stream.
final class CoreStream<Message: SwiftProtobuf.Message>: @unchecked Sendable {
    enum Event: Sendable {
        case message(Message)
        case failed(String)
    }

    let events: AsyncStream<Event>
    private let id: Int64
    private let lock = NSLock()
    private var closed = false

    private let box: Unmanaged<Box>

    init(_ method: String, _ request: some SwiftProtobuf.Message) {
        let (events, continuation) = AsyncStream<Event>.makeStream(bufferingPolicy: .bufferingNewest(256))
        self.events = events
        let box = Unmanaged.passRetained(Box(handle: { data in
            guard let decoded = try? Scr01_V1_StreamEvent(serializedBytes: data) else { return }
            switch decoded.event {
            case .message(let bytes):
                if let message = try? Message(serializedBytes: bytes) {
                    continuation.yield(.message(message))
                }
            case .error(let text):
                continuation.yield(.failed(text))
                continuation.finish()
            case .end, nil:
                continuation.finish()
            }
        }, finish: { continuation.finish() }))
        self.box = box
        let encoded: Data = (try? request.serializedBytes()) ?? Data()
        id = method.withCString { name in
            encoded.withUnsafeBytes { bytes in
                scr01_stream_open(name, bytes.baseAddress, Int32(bytes.count), streamCallback, box.toOpaque())
            }
        }
        continuation.onTermination = { [weak self] _ in self?.close() }
    }

    /// Sends input, for streams that take it. False when the stream is gone.
    @discardableResult
    func send(_ input: some SwiftProtobuf.Message) -> Bool {
        guard let encoded: Data = try? input.serializedBytes() else { return false }
        return encoded.withUnsafeBytes { bytes in
            scr01_stream_send(id, bytes.baseAddress, Int32(bytes.count)) == 1
        }
    }

    /// Ends the stream. Safe to call more than once, from any thread.
    func close() {
        lock.lock()
        let wasClosed = closed
        closed = true
        lock.unlock()
        guard !wasClosed else { return }
        // No callback runs once this returns, so the box can go.
        scr01_stream_close(id)
        box.takeUnretainedValue().finish()
        box.release()
    }

    deinit { close() }
}
