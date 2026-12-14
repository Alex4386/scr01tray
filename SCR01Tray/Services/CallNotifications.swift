import Foundation
import UserNotifications
#if os(macOS)
import AppKit
#endif

/// The SCR01's ringing call as a system notification, with Answer and Decline that work
/// without opening a window. On iOS, CallKit (PhoneCalls) rings instead; these are the
/// fallback where CallKit is not available, and show only while the app runs.
@MainActor
final class CallNotifications: NSObject, UNUserNotificationCenterDelegate {
    static let shared = CallNotifications()

    weak var adb: ADBMonitor?

    private nonisolated static let answerCategory = "incoming-call"
    /// When answering here would bring no audio: Decline only, as on the call card.
    private nonisolated static let declineCategory = "incoming-call-decline"
    private nonisolated static let answerAction = "answer"
    private nonisolated static let declineAction = "decline"

    /// The notification posted for the ringing call: its since and category.
    private var posted: (since: Int64, category: String)?
    /// The ringing call being posted, while the caller's name is looked up.
    private var pending: Int64?

    /// Sets the delegate and the actions. At launch, so an action on a notification
    /// from before is handled too.
    func install() {
        let center = UNUserNotificationCenter.current()
        center.delegate = self
        #if os(iOS)
        // The microphone can't start capturing from the background.
        let answerOptions: UNNotificationActionOptions = [.foreground]
        #else
        let answerOptions: UNNotificationActionOptions = []
        #endif
        let answer = UNNotificationAction(
            identifier: Self.answerAction, title: String(localized: "Answer"), options: answerOptions,
            icon: UNNotificationActionIcon(systemImageName: "phone.fill")
        )
        let decline = UNNotificationAction(
            identifier: Self.declineAction, title: String(localized: "Decline"), options: [.destructive],
            icon: UNNotificationActionIcon(systemImageName: "phone.down.fill")
        )
        center.setNotificationCategories([
            UNNotificationCategory(identifier: Self.answerCategory, actions: [answer, decline], intentIdentifiers: []),
            UNNotificationCategory(identifier: Self.declineCategory, actions: [decline], intentIdentifiers: []),
        ])
    }

    /// iOS asks once, the first time calls can come in.
    func requestAuthorizationIfNeeded() async {
        #if os(iOS)
        // CallKit rings without notifications.
        guard !PhoneCalls.isAvailable,
              UserDefaults.standard.bool(forKey: AlertPreferences.Key.callNotifications.rawValue) else { return }
        _ = await Notifier().requestAuthorization()
        #endif
    }

    /// Posts a new ringing call, and removes it once it stops ringing.
    func update(_ call: Scr01_V1_Call?) {
        #if os(iOS)
        // CallKit rings: a notification as well would ring twice.
        let call = PhoneCalls.isAvailable ? nil : call
        #endif
        let ringing = call.flatMap { $0.state == .ringing && $0.incoming ? $0 : nil }
        let category = ringing.map(category(for:))
        if let posted, posted.since != ringing?.sinceMs || posted.category != category {
            remove(posted.since)
            self.posted = nil
        }
        guard let ringing, let category, posted == nil, pending != ringing.sinceMs,
              AlertPreferences.callNotificationsOn else {
            if ringing == nil { pending = nil }
            return
        }
        pending = ringing.sinceMs
        Task { await post(ringing, category: category) }
    }

    private func category(for call: Scr01_V1_Call) -> String {
        adb?.canAnswerWithAudio(call) == true ? Self.answerCategory : Self.declineCategory
    }

    private func post(_ call: Scr01_V1_Call, category: String) async {
        let name = await CallerNames.shared.name(for: call.number)
        // Still ringing, and not posted meanwhile.
        guard pending == call.sinceMs, adb?.call?.state == .ringing, adb?.call?.sinceMs == call.sinceMs else { return }
        pending = nil
        let content = UNMutableNotificationContent()
        if let name {
            content.title = name
        } else if !call.displayNumber.isEmpty {
            content.title = call.displayNumber
        } else {
            content.title = call.number.isEmpty ? String(localized: "Unknown Caller") : call.number
        }
        content.body = String(localized: "SCR01 · Incoming Call")
        content.categoryIdentifier = category
        content.threadIdentifier = "calls"
        content.userInfo = ["since": NSNumber(value: call.sinceMs)]
        #if os(macOS)
        // The banner rings already.
        content.sound = AlertPreferences.callsOn(.calls) && AlertPreferences.callsOn(.ring) ? nil : .default
        #else
        content.sound = .defaultRingtone
        #endif
        let request = UNNotificationRequest(identifier: Self.identifier(call.sinceMs), content: content, trigger: nil)
        posted = (call.sinceMs, category)
        do {
            try await UNUserNotificationCenter.current().add(request)
        } catch {
            Notifier.log.error("call notification failed: \(error.localizedDescription, privacy: .public)")
        }
        // The call stopped ringing while the request was added.
        if posted?.since == call.sinceMs, adb?.call?.sinceMs != call.sinceMs || adb?.call?.state != .ringing {
            remove(call.sinceMs)
            posted = nil
        }
    }

    private func remove(_ since: Int64) {
        let center = UNUserNotificationCenter.current()
        center.removeDeliveredNotifications(withIdentifiers: [Self.identifier(since)])
        center.removePendingNotificationRequests(withIdentifiers: [Self.identifier(since)])
    }

    private static func identifier(_ since: Int64) -> String { "call-\(since)" }

    // MARK: UNUserNotificationCenterDelegate

    nonisolated func userNotificationCenter(
        _ center: UNUserNotificationCenter, didReceive response: UNNotificationResponse
    ) async {
        let content = response.notification.request.content
        guard content.categoryIdentifier == Self.answerCategory || content.categoryIdentifier == Self.declineCategory,
              let since = (content.userInfo["since"] as? NSNumber)?.int64Value else { return }
        await handle(response.actionIdentifier, since: since)
    }

    private func handle(_ action: String, since: Int64) async {
        // Only the call this notification was for, while it still rings.
        guard let adb, let call = adb.call, call.state == .ringing, call.sinceMs == since else { return }
        switch action {
        case Self.answerAction:
            _ = await adb.requestAnswer()
        case Self.declineAction:
            _ = await adb.requestEnd()
        case UNNotificationDefaultActionIdentifier:
            #if os(macOS)
            AppDelegate.shared?.openDashboard?()
            NSApp.activate()
            #endif
        default:
            break
        }
    }

    nonisolated func userNotificationCenter(
        _ center: UNUserNotificationCenter, willPresent notification: UNNotification
    ) async -> UNNotificationPresentationOptions {
        guard notification.request.content.categoryIdentifier == Self.answerCategory
                || notification.request.content.categoryIdentifier == Self.declineCategory else {
            // Other notifications while the app is in front: as before the delegate.
            return [.list]
        }
        #if os(macOS)
        // The sound is nil when the banner rings.
        return [.banner, .list, .sound]
        #else
        // The call card is on screen.
        return [.list]
        #endif
    }
}
