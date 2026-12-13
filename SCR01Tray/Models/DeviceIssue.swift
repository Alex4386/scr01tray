import Foundation

/// Why the app can't show everything right now. Each case has the words and symbol
/// shown for it, so a state is never told by color alone.
enum DeviceIssue: Equatable, Sendable {
    /// Wi‑Fi allowlist or Location says not to connect.
    case blocked(String)
    case invalidAddress
    case unreachable(String)
    case notSCR01
    /// The SCR01 is signed in only with its admin password.
    case passwordRequired
    case wrongPassword
    /// 400.002: the SCR01's own screen is on or unlocked.
    case screenInUse
    /// The screen is on, and ADB stands in for the web API.
    case screenInUseADB
    /// 400.004 / 400.005
    case pukLocked
    /// 400.007: the password was reset on the device.
    case passwordReset
    case noSIM
    case noService
    case other(String)

    enum Severity: Comparable, Sendable {
        case info
        case warning
        case critical
    }

    var title: String {
        switch self {
        case .blocked: String(localized: "Paused on this network")
        case .invalidAddress: String(localized: "Check the SCR01 address")
        case .unreachable: String(localized: "SCR01 not reachable")
        case .notSCR01: String(localized: "No SCR01 at this address")
        case .passwordRequired: String(localized: "Sign in for SIM, battery and devices")
        case .wrongPassword: String(localized: "Password not accepted")
        case .screenInUse, .screenInUseADB: String(localized: "SCR01 screen is on")
        case .pukLocked: String(localized: "SIM locked (PUK)")
        case .passwordReset: String(localized: "Admin password was reset")
        case .noSIM: String(localized: "No SIM card")
        case .noService: String(localized: "No mobile service")
        case .other: String(localized: "Can't read the SCR01")
        }
    }

    var message: String {
        switch self {
        case .blocked(let reason):
            reason
        case .invalidAddress:
            String(localized: "Enter an address such as https://192.168.1.1 in Settings.")
        case .unreachable(let reason):
            reason
        case .notSCR01:
            String(localized: "The device at this address doesn't answer like an SCR01.")
        case .passwordRequired:
            String(localized: "Signal and data usage work without it. The SIM, battery, connected devices and Wi‑Fi sharing need the SCR01's admin password: add it in Settings.")
        case .wrongPassword:
            String(localized: "The SCR01 rejected the saved admin password. Update it in Settings.")
        case .screenInUse:
            String(localized: "The SCR01 doesn't answer while its own screen is in use. Lock it or let it turn off; showing the last reading until then.")
        case .screenInUseADB:
            String(localized: "Signal, battery and SIM come over ADB for now. Data usage and connected devices update once the screen turns off.")
        case .pukLocked:
            String(localized: "Enter the PUK on the SCR01 to unlock its SIM.")
        case .passwordReset:
            String(localized: "Sign in with the last 6 digits of the IMEI printed on the device label, then save the new password in Settings.")
        case .noSIM:
            String(localized: "Insert a SIM card into the SCR01 to connect to the mobile network.")
        case .noService:
            String(localized: "The SCR01 isn't connected to the mobile network.")
        case .other(let message):
            message
        }
    }

    var symbol: String {
        switch self {
        case .blocked: "wifi.slash"
        case .invalidAddress: "exclamationmark.triangle.fill"
        case .unreachable: "wifi.router"
        case .notSCR01: "questionmark.circle"
        case .passwordRequired: "key.fill"
        case .wrongPassword: "exclamationmark.lock.fill"
        case .screenInUse, .screenInUseADB: "lock.display"
        case .pukLocked: "lock.fill"
        case .passwordReset: "key.fill"
        case .noSIM: "simcard"
        case .noService: "antenna.radiowaves.left.and.right.slash"
        case .other: "exclamationmark.triangle.fill"
        }
    }

    var severity: Severity {
        switch self {
        case .screenInUse, .screenInUseADB, .passwordRequired, .blocked: .info
        case .noService, .wrongPassword, .passwordReset, .invalidAddress, .other: .warning
        case .unreachable, .notSCR01, .pukLocked, .noSIM: .critical
        }
    }

    /// Settings can fix this one.
    var opensSettings: Bool {
        switch self {
        case .passwordRequired, .wrongPassword, .passwordReset, .invalidAddress, .blocked: true
        default: false
        }
    }

    /// Short text for the menu bar, next to the symbol.
    var menuBarText: String {
        switch self {
        case .noSIM: String(localized: "No SIM")
        case .pukLocked: "PUK"
        case .noService: String(localized: "No Service")
        default: "!"
        }
    }
}

extension DeviceIssue {
    /// An issue as the Go core reports it.
    init(_ issue: Scr01_V1_Issue) {
        switch issue.kind {
        case .invalidAddress: self = .invalidAddress
        case .unreachable: self = .unreachable(issue.message)
        case .notScr01: self = .notSCR01
        case .passwordRequired: self = .passwordRequired
        case .wrongPassword: self = .wrongPassword
        case .screenInUse: self = .screenInUse
        case .pukLocked: self = .pukLocked
        case .passwordReset: self = .passwordReset
        case .noSim: self = .noSIM
        case .noService: self = .noService
        default: self = .other(issue.message)
        }
    }
}
