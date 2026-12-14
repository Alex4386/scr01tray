import Foundation

/// Why the app can't show everything right now. Each case has the words and symbol
/// shown for it, so a state is never told by color alone.
enum DeviceIssue: Equatable, Sendable {
    // No connection in use (Settings › Connection):
    /// Neither Local Network nor Remote Companion App is on.
    case noConnection
    /// Local Network only, and this device isn't on the SCR01's Wi‑Fi. locationHint:
    /// Location access would let the app read the Wi‑Fi name.
    case notOnSCR01WiFi(locationHint: Bool)
    /// The user pressed Disconnect.
    case disconnected
    /// Remote Companion App is on without a valid address. notOnWiFi: Local Network is
    /// on too, but this device isn't on the SCR01's Wi‑Fi.
    case remoteIncomplete(notOnWiFi: Bool)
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
    // Companion (Remote) mode:
    /// No companion address or password yet.
    case companionNotSet
    case companionUnreachable(String)
    case companionWrongPassword
    /// The companion holds sign-in back until then.
    case companionSignInLimited(Date)
    case companionCertificateChanged
    /// No certificate pinned for this address: compare and trust it in Settings.
    case companionNotTrusted

    enum Severity: Comparable, Sendable {
        case info
        case warning
        case critical
    }

    var title: String {
        switch self {
        case .noConnection: String(localized: "No connection turned on")
        case .notOnSCR01WiFi: String(localized: "Not on the SCR01's Wi‑Fi")
        case .disconnected: String(localized: "Disconnected")
        case .remoteIncomplete: String(localized: "Remote Companion App isn't set up")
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
        case .companionNotSet: String(localized: "Set up the companion connection")
        case .companionUnreachable: String(localized: "Companion not reachable")
        case .companionWrongPassword: String(localized: "Password not accepted")
        case .companionSignInLimited: String(localized: "Too many sign-in attempts")
        case .companionCertificateChanged: String(localized: "Companion certificate changed")
        case .companionNotTrusted: String(localized: "Check the companion's certificate")
        }
    }

    var message: String {
        switch self {
        case .noConnection:
            String(localized: "Turn on Local Network or Remote Companion App in Settings › Connection.")
        case .notOnSCR01WiFi(let locationHint):
            locationHint
                ? String(localized: "Not on the SCR01's Wi‑Fi. Turn on Remote Companion App to connect from here. Allow Location access so SCR01 Tray can read the Wi‑Fi name.")
                : String(localized: "Not on the SCR01's Wi‑Fi. Turn on Remote Companion App to connect from here.")
        case .disconnected:
            String(localized: "Connect again in Settings › Connection.")
        case .remoteIncomplete(let notOnWiFi):
            notOnWiFi
                ? String(localized: "Not on the SCR01's Wi‑Fi. Enter the companion's address in Settings › Connection to connect from here.")
                : String(localized: "Enter the companion's address in Settings › Connection.")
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
        case .companionNotSet:
            String(localized: "Enter the companion's address and the SCR01's admin password in Settings › Connection.")
        case .companionUnreachable(let reason):
            [reason, String(localized: "Check that Allow Remote Connections is on in the companion app, and that this device can reach the address.")]
                .filter { !$0.isEmpty }.joined(separator: " ")
        case .companionWrongPassword:
            String(localized: "The companion didn't accept the password. Enter the SCR01's admin password in Settings › Connection.")
        case .companionSignInLimited(let until):
            String(localized: "The companion is holding sign-in back. Trying again at \(until.formatted(date: .omitted, time: .shortened)).")
        case .companionCertificateChanged:
            String(localized: "The companion at this address isn't the one SCR01 Tray met before. If you reinstalled it, trust it again in Settings.")
        case .companionNotTrusted:
            String(localized: "Compare the companion's certificate with the one on its screen, then trust it in Settings › Connection. Nothing is sent before that.")
        }
    }

    var symbol: String {
        switch self {
        case .noConnection: "network.slash"
        case .notOnSCR01WiFi, .remoteIncomplete: "wifi.slash"
        case .disconnected: "pause.circle"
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
        case .companionNotSet: "network"
        case .companionUnreachable: "network.slash"
        case .companionWrongPassword: "exclamationmark.lock.fill"
        case .companionSignInLimited: "hourglass"
        case .companionCertificateChanged: "exclamationmark.shield.fill"
        case .companionNotTrusted: "checkmark.shield"
        }
    }

    var severity: Severity {
        switch self {
        case .screenInUse, .screenInUseADB, .passwordRequired, .disconnected: .info
        case .noConnection, .notOnSCR01WiFi, .remoteIncomplete: .warning
        case .noService, .wrongPassword, .passwordReset, .invalidAddress, .other: .warning
        case .companionNotSet, .companionWrongPassword, .companionSignInLimited, .companionNotTrusted: .warning
        case .unreachable, .notSCR01, .pukLocked, .noSIM: .critical
        case .companionUnreachable, .companionCertificateChanged: .critical
        }
    }

    /// Settings can fix this one.
    var opensSettings: Bool {
        switch self {
        case .passwordRequired, .wrongPassword, .passwordReset, .invalidAddress: true
        case .noConnection, .notOnSCR01WiFi, .disconnected, .remoteIncomplete: true
        case .companionNotSet, .companionUnreachable, .companionWrongPassword, .companionCertificateChanged,
             .companionNotTrusted: true
        default: false
        }
    }

    /// Short text for the menu bar, next to the symbol.
    var menuBarText: String {
        switch self {
        case .noSIM: String(localized: "No SIM")
        case .pukLocked: "PUK"
        case .noService: String(localized: "No Service")
        case .noConnection, .disconnected: String(localized: "Off")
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

extension DeviceIssue {
    /// Why the companion can't be reached, in Companion (Remote) mode.
    init(_ failure: ADBMonitor.CompanionFailure) {
        switch failure {
        case .notSet: self = .companionNotSet
        case .unreachable(let reason): self = .companionUnreachable(reason)
        case .wrongPassword: self = .companionWrongPassword
        case .signInLimited(let until): self = .companionSignInLimited(until)
        case .certificateChanged: self = .companionCertificateChanged
        case .notTrusted: self = .companionNotTrusted
        case .other(let reason): self = .other(reason)
        }
    }

    /// One of the companion issues above: the companion's state decides it, not the page.
    var isCompanionIssue: Bool {
        switch self {
        case .companionNotSet, .companionUnreachable, .companionWrongPassword, .companionSignInLimited,
             .companionCertificateChanged, .companionNotTrusted:
            true
        default:
            false
        }
    }

    /// No connection is in use: Settings › Connection decides, not a reading.
    var isConnectionIssue: Bool {
        switch self {
        case .noConnection, .notOnSCR01WiFi, .disconnected, .remoteIncomplete: true
        default: false
        }
    }
}
