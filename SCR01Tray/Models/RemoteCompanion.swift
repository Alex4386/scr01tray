import Foundation

/// A companion address (Settings › Connection, Remote Companion App), as the Go core
/// normalized it.
struct RemoteCompanion: Equatable {
    /// host:port, IPv6 in brackets: what CompanionLogin.address takes.
    var address: String
    /// The host alone: the legacy Keychain account of its password, and what is shown.
    var host: String
    var port: Int
    /// A local-network host: only then the Local Network check runs.
    var local: Bool

    /// The port when an address names none.
    static let defaultPort = 50551
}
