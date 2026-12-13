import Foundation
import Network

/// Local Network access (macOS 15, iOS 14). The Go core's sockets are held back without
/// it, and do not make the system ask: a connection through Network.framework does, and
/// says when access was turned off.
enum LocalNetwork {
    enum Access {
        case allowed
        case denied
        /// No answer in time, or a failure that is not about access.
        case unknown
    }

    /// Opens a TCP connection to host:port and reports what the system allowed.
    static func access(host: String, port: UInt16) async -> Access {
        guard let port = NWEndpoint.Port(rawValue: port) else { return .unknown }
        let connection = NWConnection(host: NWEndpoint.Host(host), port: port, using: .tcp)
        let result = await withCheckedContinuation { (continuation: CheckedContinuation<Access, Never>) in
            let once = Once(continuation)
            connection.stateUpdateHandler = { state in
                switch state {
                case .ready:
                    once.resume(.allowed)
                case .waiting:
                    if connection.currentPath?.unsatisfiedReason == .localNetworkDenied {
                        once.resume(.denied)
                    }
                case .failed, .cancelled:
                    once.resume(connection.currentPath?.unsatisfiedReason == .localNetworkDenied ? .denied : .unknown)
                default:
                    break
                }
            }
            connection.start(queue: DispatchQueue(label: "scr01tray.localnetwork"))
            DispatchQueue.global().asyncAfter(deadline: .now() + 4) { once.resume(.unknown) }
        }
        connection.cancel()
        return result
    }

    /// Resumes a continuation once, from whichever callback comes first.
    private final class Once: @unchecked Sendable {
        private let lock = NSLock()
        private var continuation: CheckedContinuation<Access, Never>?

        init(_ continuation: CheckedContinuation<Access, Never>) {
            self.continuation = continuation
        }

        func resume(_ access: Access) {
            lock.lock()
            let pending = continuation
            continuation = nil
            lock.unlock()
            pending?.resume(returning: access)
        }
    }
}
