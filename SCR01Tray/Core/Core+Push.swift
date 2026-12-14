import Foundation

/// Call pushes: the seal (AES-256-GCM, in the Go core), the push relay, and the
/// companion's push targets. Methods named in proto/scr01/v1/core.proto.
extension Core {
    /// A new random 32-byte key that the companion seals call pushes with. No network.
    static func pushSealKey() throws -> Data {
        try call("push.sealKey", Scr01_V1_Empty(), as: Scr01_V1_PushSealKeyResponse.self).key
    }

    /// Opens a VoIP push's "s" with this device's seal key. No network: microseconds,
    /// so it runs on the caller's thread before the call is reported.
    static func pushOpen(key: Data, sealed: String) throws -> Scr01_V1_CallPush {
        var request = Scr01_V1_PushOpenRequest()
        request.key = key
        request.sealed = sealed
        return try call("push.open", request, as: Scr01_V1_CallPush.self)
    }

    #if DEBUG
    /// Seals a call push the way the companion does: the Debug call simulation only.
    static func pushSeal(key: Data, call push: Scr01_V1_CallPush) throws -> String {
        var request = Scr01_V1_PushSealRequest()
        request.key = key
        request.call = push
        return try call("push.seal", request, as: Scr01_V1_PushSealResponse.self).sealed
    }
    #endif

    /// Registers this device's push token at the relay, bound to the companion's key.
    static func pushRegister(
        relay: String, token: String, sandbox: Bool, serverKey: String, app: String
    ) async throws -> Scr01_V1_PushRegisterResponse {
        var request = Scr01_V1_PushRegisterRequest()
        request.relay = relay
        request.token = token
        request.sandbox = sandbox
        request.serverKey = serverKey
        request.app = app
        return try await background("push.register", request, as: Scr01_V1_PushRegisterResponse.self)
    }

    /// The companion's Ed25519 public key (base64url), which signs its pushes.
    static func companionPushKey(_ login: Scr01_V1_CompanionLogin) async throws -> String {
        try await background("companion.pushKey", companionRequest(login), as: Scr01_V1_GetPushKeyResponse.self).serverKey
    }

    /// Adds or replaces (by client id) where this device wants ringing calls pushed.
    static func companionRegisterPushTarget(
        _ login: Scr01_V1_CompanionLogin, _ target: Scr01_V1_PushTarget
    ) async throws {
        var request = companionRequest(login)
        request.pushTarget = target
        _ = try await background("companion.registerPushTarget", request, as: Scr01_V1_RegisterPushTargetResponse.self)
    }

    /// Tells the companion whether this app is in the foreground. While it is, with its
    /// calls stream live, ringing calls are not pushed to it. Returns how long a
    /// foreground report holds (ms; 0 when the companion doesn't say).
    @discardableResult
    static func companionReportClientState(
        _ login: Scr01_V1_CompanionLogin, clientID: String, foreground: Bool
    ) async throws -> Int64 {
        var request = companionRequest(login)
        request.clientID = clientID
        request.foreground = foreground
        return try await background(
            "companion.reportClientState", request, as: Scr01_V1_ReportClientStateResponse.self
        ).validForMs
    }

    /// Stops pushes to this device. True when the companion had a target for it.
    @discardableResult
    static func companionUnregisterPushTarget(_ login: Scr01_V1_CompanionLogin, clientID: String) async throws -> Bool {
        var request = companionRequest(login)
        request.clientID = clientID
        return try await background(
            "companion.unregisterPushTarget", request, as: Scr01_V1_UnregisterPushTargetResponse.self
        ).removed
    }
}
