import Foundation
import OSLog
import UserNotifications

/// Posts a notification when the SCR01's state changes in a way worth knowing about
/// while the app is in the background.
@MainActor
final class Notifier {
    static let log = Logger(subsystem: Bundle.main.bundleIdentifier ?? "SCR01Tray", category: "notifications")

    struct Change: Equatable {
        let id: String
        let title: String
        let body: String
    }

    enum Authorization: Equatable {
        case allowed
        /// Turned off for this app in System Settings › Notifications.
        case denied
        /// The system refused the request, with its reason.
        case failed(String)
    }

    /// Whether the app may notify, asking the first time.
    func requestAuthorization() async -> Authorization {
        let center = UNUserNotificationCenter.current()
        switch await center.notificationSettings().authorizationStatus {
        case .authorized, .provisional: return .allowed
        case .denied: return .denied
        default: break
        }
        do {
            return try await center.requestAuthorization(options: [.alert, .sound]) ? .allowed : .denied
        } catch {
            return .failed(error.localizedDescription)
        }
    }

    /// Whether notifications are still allowed, without asking; nil while undecided.
    func currentAuthorization() async -> Authorization? {
        switch await UNUserNotificationCenter.current().notificationSettings().authorizationStatus {
        case .authorized, .provisional: .allowed
        case .denied: .denied
        default: nil
        }
    }

    func post(_ change: Change) {
        let content = UNMutableNotificationContent()
        content.title = change.title
        content.body = change.body
        content.sound = .default
        // One notification per kind of change: a newer one replaces the older.
        let request = UNNotificationRequest(identifier: change.id, content: content, trigger: nil)
        UNUserNotificationCenter.current().add(request)
    }

    /// A new message's notification text: its words, else what it carries ("Photo",
    /// "2 Photos", "Attachment") for an MMS without text.
    static func messageText(_ message: SMSMessage) -> String {
        message.summary
    }

    /// The words for one of the core's alerts (alerts.check).
    static func change(for alert: Scr01_V1_Alert) -> Change {
        let percent = alert.hasBatteryPercent ? "\(alert.batteryPercent)%" : ""
        let device = alert.device.displayName
        let technology = alert.technology.menuBarLabel
        let (title, body): (String, String)
        switch alert.kind {
        case .batteryLow:
            title = String(localized: "SCR01 battery low")
            body = String(localized: "\(percent) left. Plug it in to keep the hotspot on.")
        case .chargingStarted:
            title = String(localized: "SCR01 charging")
            body = percent.isEmpty ? String(localized: "It is plugged in.") : String(localized: "Charging from \(percent).")
        case .chargingStopped:
            title = alert.unplugged ? String(localized: "SCR01 unplugged") : String(localized: "SCR01 stopped charging")
            body = alert.unplugged
                ? String(localized: "On battery at \(percent).")
                : String(localized: "Plugged in, but not charging, at \(percent).")
        case .fullyCharged:
            title = String(localized: "SCR01 fully charged")
            body = String(localized: "You can unplug it.")
        case .deviceConnected:
            title = String(localized: "Device connected")
            body = alert.device.wired
                ? String(localized: "\(device) connected by cable.")
                : String(localized: "\(device) joined the SCR01's Wi‑Fi.")
        case .deviceDisconnected:
            title = String(localized: "Device disconnected")
            body = String(localized: "\(device) left the SCR01.")
        case .connectionLost:
            title = String(localized: "Mobile connection lost")
            body = String(localized: "The SCR01 isn't connected to the mobile network.")
        case .connectionRestored:
            let carrier = alert.carrier.isEmpty ? "" : " (\(alert.carrier))"
            title = String(localized: "Back online")
            body = String(localized: "The SCR01 is on \(technology)\(carrier).")
        case .signalPoor:
            title = String(localized: "Poor signal")
            body = String(localized: "\(technology) is down to \(alert.signalBars) of 4 bars. Moving the SCR01 may help.")
        case .signalGood:
            title = String(localized: "Signal is good again")
            body = String(localized: "\(technology) is back to \(alert.signalBars) of 4 bars.")
        case .simRemoved:
            title = String(localized: "SIM card removed")
            body = String(localized: "The SCR01 has no SIM card, so it can't reach the mobile network.")
        case .simInserted:
            title = String(localized: "SIM card inserted")
            body = String(localized: "The SCR01 found a SIM card.")
        case .usageWarning, .usageLimit:
            let window = alert.window == .threeDays ? String(localized: "the last 3 days") : String(localized: "this month")
            let used = alert.usage.ratioLabel
            if alert.kind == .usageLimit {
                title = String(localized: "Data limit reached")
                body = String(localized: "\(used) used \(window). Speeds may be limited.")
            } else {
                title = String(localized: "Data usage warning")
                body = String(localized: "\(used) used \(window).")
            }
        default:
            title = String(localized: "SCR01")
            body = ""
        }
        return Change(id: alert.group, title: title, body: body)
    }
}
