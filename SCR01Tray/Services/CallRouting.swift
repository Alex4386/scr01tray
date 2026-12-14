import Foundation

/// iOS: the call CallKit holds, as ADBMonitor.callKitHold, so views that read it are
/// redrawn when it changes (PhoneCalls itself is not observed).
struct CallKitHold: Equatable {
    var callID: String
    var incoming: Bool
    /// Matched to the companion's call (a push's call is not until the stream shows it).
    var adopted: Bool

    /// CallKit shows this call (its own ringing UI): the in-app card hides Answer/Decline.
    func holds(_ call: Scr01_V1_Call) -> Bool {
        matches(call) || (call.incoming && !adopted)
    }

    /// The same call: by id, or for older companions that send none, the one call of
    /// the same direction.
    func matches(_ call: Scr01_V1_Call) -> Bool {
        if !callID.isEmpty || !call.id.isEmpty { return callID == call.id }
        return incoming == call.incoming
    }
}

/// iOS: CallKit takes the in-app call actions when it holds the call.
@MainActor protocol CallRouting: AnyObject {
    func answer() async -> String?
    func end() async -> String?
    func place(_ number: String) async -> String?
    func setMuted(_ muted: Bool)
}
