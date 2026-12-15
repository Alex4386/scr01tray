import Foundation

/// SIP on the companion: its settings and state, and removing a registered device. The
/// SIP service, its checks (ports, password length, allowed sources) and the codec
/// negotiation are the Go core's (internal/sip, internal/companion/sip*.go); methods named
/// in internal/core/companion.go.
extension Core {
    /// SIP's settings (passwords empty) and what it is doing now.
    static func companionSip(_ login: Scr01_V1_CompanionLogin) async throws -> Scr01_V1_SipState {
        try await background("companion.sip", companionRequest(login), as: Scr01_V1_SipResponse.self).state
    }

    /// Saves SIP's settings. A password left empty keeps the one set; FAILED_PRECONDITION
    /// when turning SIP on without root or call audio.
    static func companionSetSip(
        _ login: Scr01_V1_CompanionLogin, _ settings: Scr01_V1_SipSettings
    ) async throws -> Scr01_V1_SipState {
        var request = companionRequest(login)
        request.sipSettings = settings
        return try await background("companion.setSip", request, as: Scr01_V1_SipResponse.self).state
    }

    /// Signs a registered softphone or PBX out (by the opaque id in SipState).
    static func companionRemoveSipRegistration(_ login: Scr01_V1_CompanionLogin, id: String) async throws {
        var request = companionRequest(login)
        request.sipRegistrationID = id
        _ = try await background(
            "companion.removeSipRegistration", request, as: Scr01_V1_RemoveSipRegistrationResponse.self
        )
    }
}
