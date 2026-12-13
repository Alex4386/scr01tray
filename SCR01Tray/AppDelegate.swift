#if os(macOS)
import AppKit

@MainActor
final class AppDelegate: NSObject, NSApplicationDelegate {
    private(set) static weak var shared: AppDelegate?

    override init() {
        super.init()
        AppDelegate.shared = self
    }

    func applicationDidFinishLaunching(_ notification: Notification) {
        NSApp.setActivationPolicy(.accessory)
        // Before any notification is delivered: a call's Answer and Decline.
        CallNotifications.shared.install()

        let center = NotificationCenter.default
        for name in [
            NSWindow.didBecomeKeyNotification,
            NSWindow.didBecomeMainNotification,
            NSWindow.willCloseNotification,
            NSWindow.didMiniaturizeNotification,
            NSApplication.didBecomeActiveNotification
        ] {
            center.addObserver(
                self,
                selector: #selector(scheduleDockUpdate),
                name: name,
                object: nil
            )
        }

        DispatchQueue.main.async {
            for window in NSApp.windows where Self.isDashboardWindow(window) {
                window.close()
            }
            self.updateDockVisibility()
        }
    }

    func applicationShouldTerminateAfterLastWindowClosed(_ sender: NSApplication) -> Bool {
        false
    }

    /// Opens the dashboard; set by the menu bar item, which is always there.
    var openDashboard: (() -> Void)?

    /// Opened again while running (from Finder, Spotlight or `open`): show the dashboard,
    /// as a menu bar app has no window of its own to bring forward.
    func applicationShouldHandleReopen(_ sender: NSApplication, hasVisibleWindows flag: Bool) -> Bool {
        if !flag {
            openDashboard?()
            NSApp.activate()
        }
        return true
    }

    /// Set by the app, so quitting can sign out of the SCR01 first.
    var store: DeviceStore?

    /// Signs out of the SCR01 before quitting, so its admin page is free right away
    /// instead of after 5 minutes. Gives up after 2 seconds.
    func applicationShouldTerminate(_ sender: NSApplication) -> NSApplication.TerminateReply {
        guard let store else { return .terminateNow }
        Task { @MainActor in
            let signOut = Task { await store.signOut() }
            let timeout = Task {
                try? await Task.sleep(for: .seconds(2))
                signOut.cancel()
            }
            _ = await signOut.value
            timeout.cancel()
            sender.reply(toApplicationShouldTerminate: true)
        }
        return .terminateLater
    }

    @objc private func scheduleDockUpdate(_ notification: Notification) {
        DispatchQueue.main.async { [weak self] in
            self?.updateDockVisibility()
        }
    }

    func updateDockVisibility() {
        let showDock = NSApp.windows.contains { window in
            Self.isDashboardWindow(window) && window.isVisible && !window.isMiniaturized
                || Self.isSettingsWindow(window) && window.isVisible
        }
        let policy: NSApplication.ActivationPolicy = showDock ? .regular : .accessory
        guard NSApp.activationPolicy() != policy else { return }
        NSApp.setActivationPolicy(policy)
        if showDock {
            NSApp.activate(ignoringOtherApps: true)
        }
    }

    static func isDashboardWindow(_ window: NSWindow) -> Bool {
        if window.identifier?.rawValue == "dashboard" {
            return true
        }
        let className = String(describing: type(of: window))
        if className.localizedCaseInsensitiveContains("StatusBar") {
            return false
        }
        if isSettingsWindow(window) {
            return false
        }
        return window.styleMask.contains(.titled)
            && window.frame.width > 80
            && window.frame.height > 80
            && (window.title == "SCR01" || window.title.hasPrefix("SCR01"))
    }

    static func isSettingsWindow(_ window: NSWindow) -> Bool {
        if window.identifier?.rawValue == "settings" {
            return true
        }
        let title = window.title.lowercased()
        return title.contains("settings") || title.contains("preferences")
    }

    static func existingSettingsWindow() -> NSWindow? {
        NSApp.windows.first(where: isSettingsWindow)
    }

    static func prepareForSettings() {
        NSApp.setActivationPolicy(.regular)
        NSApp.activate(ignoringOtherApps: true)
    }

    static func activateSettingsAfterOpen() {
        let attempts: [TimeInterval] = [0, 0.05, 0.15, 0.3, 0.5]
        for delay in attempts {
            DispatchQueue.main.asyncAfter(deadline: .now() + delay) {
                if let window = existingSettingsWindow() ?? unlabeledSettingsWindow() {
                    window.identifier = NSUserInterfaceItemIdentifier("settings")
                    bringToFront(window)
                    shared?.updateDockVisibility()
                }
            }
        }
    }

    private static func unlabeledSettingsWindow() -> NSWindow? {
        NSApp.windows.first { window in
            guard window.styleMask.contains(.titled) else { return false }
            guard window.frame.width > 360, window.frame.height > 160 else { return false }
            let className = String(describing: type(of: window))
            if className.localizedCaseInsensitiveContains("StatusBar") {
                return false
            }
            return !isDashboardWindow(window)
        }
    }

    static func isDockRelevant(_ window: NSWindow) -> Bool {
        window.isVisible && (isDashboardWindow(window) || isSettingsWindow(window))
    }

    static func existingDashboardWindow() -> NSWindow? {
        NSApp.windows.first(where: isDashboardWindow)
    }

    static func revealMainWindow() {
        NSApp.setActivationPolicy(.regular)
        if let window = existingDashboardWindow() {
            bringToFront(window)
            shared?.updateDockVisibility()
            return
        }
        NotificationCenter.default.post(name: .openDashboardWindow, object: nil)
    }

    static func bringToFront(_ window: NSWindow) {
        NSApp.setActivationPolicy(.regular)
        if window.isMiniaturized {
            window.deminiaturize(nil)
        }
        window.collectionBehavior.insert(.moveToActiveSpace)
        window.makeKeyAndOrderFront(nil)
        window.orderFrontRegardless()
        NSApp.activate(ignoringOtherApps: true)
    }

    static func activateDashboardAfterOpen() {
        let attempts: [TimeInterval] = [0, 0.05, 0.15, 0.3]
        for delay in attempts {
            DispatchQueue.main.asyncAfter(deadline: .now() + delay) {
                if let window = existingDashboardWindow() {
                    bringToFront(window)
                    shared?.updateDockVisibility()
                }
            }
        }
    }
}

extension Notification.Name {
    static let openDashboardWindow = Notification.Name("openDashboardWindow")
}
#endif
