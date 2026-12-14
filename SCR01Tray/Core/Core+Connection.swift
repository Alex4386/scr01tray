import Foundation

/// Saved connections (Settings › Connection): which one to use, tidying them, and the
/// previous build's settings as one model. The rules are the Go core's
/// (internal/model/connection.go); methods named in proto/scr01/v1/core.proto.
extension Core {
    /// Which saved connection to use now. No network: quick enough for the main thread.
    static func chooseConnection(_ request: Scr01_V1_ChooseConnectionRequest) -> Scr01_V1_ChooseConnectionResponse {
        (try? call("connection.choose", request, as: Scr01_V1_ChooseConnectionResponse.self)) ?? .init()
    }

    /// Checks and tidies saved connections (ids, names, addresses, Wi‑Fi names). Nil
    /// when the core could not answer. No network.
    static func normalizeConnections(
        _ settings: Scr01_V1_ConnectionSettings
    ) -> (settings: Scr01_V1_ConnectionSettings, invalidIDs: [String])? {
        var request = Scr01_V1_NormalizeConnectionsRequest()
        request.settings = settings
        guard let response = try? call("connection.normalize", request, as: Scr01_V1_NormalizeConnectionsResponse.self) else {
            return nil
        }
        return (response.settings, response.invalidIds)
    }

    /// The previous build's settings as saved connections. No network, no Keychain.
    static func migrateConnections(_ legacy: Scr01_V1_LegacyConnectionSettings) -> Scr01_V1_ConnectionSettings? {
        (try? call("connection.migrate", legacy, as: Scr01_V1_MigrateConnectionsResponse.self))?.settings
    }

    /// Whether the SCR01 answers at a router entry's address: a TLS handshake with its
    /// companion (when a certificate is pinned) and its page's public endpoint. Sends no
    /// password. Network, short (1.5 s).
    static func probeRouter(address: String, fingerprint: String?) async -> Scr01_V1_ProbeOutcome {
        var request = Scr01_V1_ProbeRouterRequest()
        request.routerAddress = address
        request.fingerprint = fingerprint ?? ""
        return (try? await background("connection.probe", request, as: Scr01_V1_ProbeRouterResponse.self))?.outcome ?? .noAnswer
    }

    /// A companion address as typed, with the port to use when it has none (0: 50551).
    /// Nil when it is no address. No network.
    static func normalizeCompanionAddress(_ text: String, port: Int) -> RemoteCompanion? {
        var request = Scr01_V1_NormalizeCompanionAddressRequest()
        request.text = text
        request.port = UInt32(clamping: max(0, port))
        guard let response = try? call("address.companion", request, as: Scr01_V1_NormalizeCompanionAddressResponse.self),
              response.valid
        else {
            return nil
        }
        return RemoteCompanion(address: response.address, host: response.host, port: Int(response.port), local: response.local)
    }
}
