import Foundation

/// Which notifications are on (Settings › Notifications), stored in UserDefaults.
enum AlertPreferences {
    enum Key: String, CaseIterable {
        case batteryLow = "notify.batteryLow"
        case batteryLowPercent = "notify.batteryLowPercent"
        case chargingStarted = "notify.chargingStarted"
        case chargingStopped = "notify.chargingStopped"
        case fullyCharged = "notify.fullyCharged"
        case deviceConnected = "notify.deviceConnected"
        case deviceDisconnected = "notify.deviceDisconnected"
        case connection = "notify.connection"
        case signal = "notify.signal"
        case sim = "notify.sim"
        case usage = "notify.usage"
        case messages = "notify.messages"
        /// The call banner, and its ring: not system notifications, so on without them.
        case calls = "notify.calls"
        case ring = "notify.ring"
        /// Incoming calls in the system's notifications, with Answer and Decline.
        case callNotifications = "notify.callNotifications"
    }

    /// The thresholds offered for low battery.
    static let batteryLowChoices = [10, 15, 20, 25, 30]

    static func registerDefaults() {
        UserDefaults.standard.register(defaults: [
            Key.batteryLow.rawValue: true,
            Key.batteryLowPercent.rawValue: 20,
            Key.chargingStarted.rawValue: false,
            Key.chargingStopped.rawValue: false,
            Key.fullyCharged.rawValue: true,
            Key.deviceConnected.rawValue: true,
            Key.deviceDisconnected.rawValue: false,
            Key.connection.rawValue: true,
            Key.signal.rawValue: true,
            Key.sim.rawValue: true,
            Key.usage.rawValue: true,
            Key.messages.rawValue: true,
            Key.calls.rawValue: true,
            Key.ring.rawValue: true,
            Key.callNotifications.rawValue: true,
        ])
    }

    /// Notifications are macOS only: iOS stops polling in the background, so it could not
    /// notify in time.
    static var available: Bool {
        #if os(macOS)
        true
        #else
        false
        #endif
    }

    /// The call banner's settings, which do not need notifications allowed.
    static func callsOn(_ key: Key) -> Bool {
        available && UserDefaults.standard.bool(forKey: key.rawValue)
    }

    /// Whether a ringing call goes to the system's notifications. On iOS too, while the
    /// app runs: the system asks for permission on its own there.
    static var callNotificationsOn: Bool {
        let on = UserDefaults.standard.bool(forKey: Key.callNotifications.rawValue)
        #if os(macOS)
        return on && UserDefaults.standard.bool(forKey: "notificationsEnabled")
        #else
        return on
        #endif
    }

    static func isOn(_ key: Key) -> Bool {
        available && UserDefaults.standard.bool(forKey: "notificationsEnabled") && UserDefaults.standard.bool(forKey: key.rawValue)
    }

    /// The core's settings for alerts.check.
    static var settings: Scr01_V1_AlertSettings {
        let d = UserDefaults.standard
        var s = Scr01_V1_AlertSettings()
        s.batteryLow = d.bool(forKey: Key.batteryLow.rawValue)
        s.batteryLowPercent = Int32(d.integer(forKey: Key.batteryLowPercent.rawValue))
        s.chargingStarted = d.bool(forKey: Key.chargingStarted.rawValue)
        s.chargingStopped = d.bool(forKey: Key.chargingStopped.rawValue)
        s.fullyCharged = d.bool(forKey: Key.fullyCharged.rawValue)
        s.deviceConnected = d.bool(forKey: Key.deviceConnected.rawValue)
        s.deviceDisconnected = d.bool(forKey: Key.deviceDisconnected.rawValue)
        s.connection = d.bool(forKey: Key.connection.rawValue)
        s.signal = d.bool(forKey: Key.signal.rawValue)
        s.sim = d.bool(forKey: Key.sim.rawValue)
        s.usage = d.bool(forKey: Key.usage.rawValue)
        return s
    }
}
