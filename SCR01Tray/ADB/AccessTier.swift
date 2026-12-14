import Foundation

/// What is set up on the SCR01, and so what the app can do with it. Three things
/// combine: ADB (disk image build only), the companion app, and root from KernelSU,
/// through the companion or with su over ADB.
struct AccessTier: Equatable {
    enum ADBLink: Equatable { case none, wired, wireless }

    var adb: ADBLink
    var companion: Bool
    /// su works: through the companion when it is there, else over ADB.
    var root: Bool
    /// The companion's Start at Boot; nil without the companion.
    var boot: BootState?
    /// Companion (Remote) mode: the companion is the only source.
    var remote = false

    enum BootState: Equatable {
        case off, unverified, verified
    }

    // MARK: What is open

    /// Radio details (RSRP, RSRQ, SINR, LTE and 5G cells), messages, readings while
    /// the screen is on.
    var hasDeviceReadings: Bool { adb != .none || companion }
    /// A shell on the SCR01: the companion's terminal, or `adb shell`.
    var hasShell: Bool { adb != .none || companion }
    /// The shell is root, and root-only features are open.
    var hasRootShell: Bool { hasShell && root }
    /// The SCR01's screen, seen and controlled from here: scrcpy over ADB.
    var hasScreenControl: Bool { adb != .none }
    /// The iPhone and iPad, which have no ADB, can use it.
    var worksOnIOS: Bool { companion }

    // MARK: Labels

    var title: String {
        if remote {
            return root ? String(localized: "Companion with root (Remote)") : String(localized: "Companion (Remote)")
        }
        return switch (companion, root, adb) {
        case (true, true, _): String(localized: "Companion with root")
        case (true, false, _): String(localized: "Companion")
        case (false, true, _): String(localized: "ADB with root")
        case (false, false, .wired): String(localized: "ADB over USB")
        case (false, false, .wireless): String(localized: "ADB over Wi‑Fi")
        case (false, false, .none): String(localized: "Basic")
        }
    }

    var symbol: String {
        if root { return "lock.open.fill" }
        if companion { return "app.badge.checkmark" }
        switch adb {
        case .wired: return "cable.connector"
        case .wireless: return "wifi"
        case .none: return "globe"
        }
    }

    var detail: String {
        if remote {
            return String(localized: "Everything comes from the companion app on the SCR01.")
        }
        if !hasDeviceReadings {
            return String(localized: "Signal, usage, battery, SIM and devices from the SCR01's web page.")
        }
        if root {
            return String(localized: "Everything: radio details, messages, and a root shell.")
        }
        return String(localized: "Adds radio details (LTE and 5G cells, RSRP, RSRQ, SINR), messages, readings while the screen is on, and a shell.")
    }

    // MARK: Next steps

    enum Suggestion: Hashable {
        /// On USB: move ADB to Wi‑Fi, so the cable can come off.
        case useWirelessADB
        /// ADB without the companion: install it, so it survives a restart and works on iOS.
        case installCompanion
        /// su works over ADB but not for the companion: allow it in KernelSU.
        case grantCompanionRoot
        /// The companion does not start by itself.
        case turnOnAutoStart
        /// Start at Boot is on but has not been seen to work.
        case restartToVerify
        /// The app bundles a newer companion than the one running.
        case updateCompanion
    }

    var suggestions: [Suggestion] {
        var result: [Suggestion] = []
        if !companion {
            if adb == .wired { result.append(.useWirelessADB) }
            if adb != .none { result.append(.installCompanion) }
            return result
        }
        switch boot {
        case .off?: result.append(.turnOnAutoStart)
        case .unverified?: result.append(.restartToVerify)
        case .verified?, nil: break
        }
        return result
    }
}

extension AccessTier.Suggestion {
    var text: String {
        switch self {
        case .useWirelessADB:
            String(localized: "Switch ADB to Wi‑Fi to take the cable off. It lasts until the SCR01 restarts.")
        case .installCompanion:
            String(localized: "Install the companion: it keeps serving after a restart, without ADB, and to the iPhone and iPad too.")
        case .grantCompanionRoot:
            String(localized: "Root works over ADB but not for the companion. On the SCR01, open KernelSU › Superuser and allow SCR01 Tray Companion.")
        case .turnOnAutoStart:
            String(localized: "Start at Boot is off. Turn it on in the companion app on the SCR01, or it stops at the next restart.")
        case .restartToVerify:
            String(localized: "Restart the SCR01 once. When the companion comes back by itself, ADB isn't needed any more.")
        case .updateCompanion:
            String(localized: "A newer companion is available.")
        }
    }
}

extension AccessTier.BootState {
    var label: String {
        switch self {
        case .off: String(localized: "Off")
        case .unverified: String(localized: "On, not checked yet")
        case .verified: String(localized: "On, checked after a restart")
        }
    }
}

extension ADBMonitor {
    var tier: AccessTier {
        let link: AccessTier.ADBLink = usesADB ? device.map { $0.wireless ? .wireless : .wired } ?? .none : .none
        let adbRoot = usesADB && self.adbRoot
        guard let capabilities = companionCapabilities else {
            return AccessTier(adb: link, companion: false, root: adbRoot, boot: nil, remote: isRemote)
        }
        let boot: AccessTier.BootState = !capabilities.autoStart ? .off
            : capabilities.bootVerified ? .verified : .unverified
        return AccessTier(adb: link, companion: true, root: capabilities.root || adbRoot, boot: boot, remote: isRemote)
    }

    /// Suggestions that need more than the tier knows.
    var suggestions: [AccessTier.Suggestion] {
        var result = tier.suggestions
        if let capabilities = companionCapabilities, usesADB, adbRoot, !capabilities.root,
           capabilities.features.contains("root") {
            result.insert(.grantCompanionRoot, at: 0)
        }
        if bundledCompanionIsNewer {
            result.insert(.updateCompanion, at: 0)
        }
        return result
    }
}
