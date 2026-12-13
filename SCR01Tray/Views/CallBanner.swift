#if os(macOS)
import AppKit
import SwiftUI

/// The SCR01's call at the top right of the screen, over every app and Space, the way
/// a Mac shows an iPhone's call. It rings while the call rings, unless turned off in
/// Settings › Notifications.
@MainActor
final class CallBannerController {
    private let adb: ADBMonitor
    private var panel: NSPanel?
    private var host: NSHostingController<CallBannerContent>?
    private var resizeObserver: NSObjectProtocol?
    private var ringTimer: Timer?
    /// The call hidden with its close button: kept hidden until the next call.
    private var hiddenCall: Int64?

    init(adb: ADBMonitor) {
        self.adb = adb
    }

    func update(_ call: Scr01_V1_Call?) {
        guard let call, AlertPreferences.callsOn(.calls) else {
            close()
            if call == nil { hiddenCall = nil }
            return
        }
        // A new state (ringing, then connected) is a new since: show it again.
        if hiddenCall == call.sinceMs {
            stopRinging()
            return
        }
        show(call)
        if call.state == .ringing, AlertPreferences.callsOn(.ring) {
            startRinging()
        } else {
            stopRinging()
        }
    }

    private func show(_ call: Scr01_V1_Call) {
        let content = CallBannerContent(adb: adb, call: call) { [weak self] in
            self?.hiddenCall = call.sinceMs
            self?.close()
        }
        let panel = self.panel ?? makePanel()
        self.panel = panel
        if let host {
            host.rootView = content
        } else {
            // The panel follows the card's size: the in-call controls come and go.
            let host = NSHostingController(rootView: content)
            host.sizingOptions = [.preferredContentSize]
            panel.contentViewController = host
            self.host = host
        }
        place(panel)
        // Never made key here: a Return typed in another app would answer the call.
        panel.orderFrontRegardless()
    }

    private func makePanel() -> NSPanel {
        let panel = KeyablePanel(
            contentRect: NSRect(x: 0, y: 0, width: 380, height: 90),
            styleMask: [.nonactivatingPanel, .borderless],
            backing: .buffered,
            defer: false
        )
        panel.isFloatingPanel = true
        panel.level = .statusBar
        panel.collectionBehavior = [.canJoinAllSpaces, .fullScreenAuxiliary, .stationary]
        panel.backgroundColor = .clear
        panel.isOpaque = false
        panel.hasShadow = true
        panel.hidesOnDeactivate = false
        panel.isMovableByWindowBackground = true
        resizeObserver = NotificationCenter.default.addObserver(
            forName: NSWindow.didResizeNotification, object: panel, queue: .main
        ) { [weak self] _ in
            MainActor.assumeIsolated {
                guard let self, let panel = self.panel else { return }
                self.place(panel)
            }
        }
        return panel
    }

    /// Top right of the screen with the menu bar, under it.
    private func place(_ panel: NSPanel) {
        guard let screen = NSScreen.main ?? NSScreen.screens.first else { return }
        let visible = screen.visibleFrame
        let size = panel.frame.size
        panel.setFrameOrigin(NSPoint(x: visible.maxX - size.width - 6, y: visible.maxY - size.height - 6))
    }

    private func close() {
        stopRinging()
        panel?.orderOut(nil)
    }

    private func startRinging() {
        guard ringTimer == nil else { return }
        ring()
        ringTimer = Timer.scheduledTimer(withTimeInterval: 2.5, repeats: true) { _ in
            MainActor.assumeIsolated { _ = CallBannerController.ringSound?.play() }
        }
    }

    private func ring() {
        _ = Self.ringSound?.play()
    }

    private func stopRinging() {
        ringTimer?.invalidate()
        ringTimer = nil
        _ = Self.ringSound?.stop()
    }

    private static let ringSound = NSSound(named: NSSound.Name("Glass"))
}

/// Key once clicked, so Return answers and Escape declines; showing it doesn't take key
/// or activate the app.
private final class KeyablePanel: NSPanel {
    override var canBecomeKey: Bool { true }
}

private struct CallBannerContent: View {
    let adb: ADBMonitor
    let call: Scr01_V1_Call
    let onHide: () -> Void

    var body: some View {
        CallCard(call: call, onHide: onHide, keyboardShortcuts: true)
            .environment(adb)
            .frame(width: 360)
            .background(.regularMaterial, in: RoundedRectangle(cornerRadius: 20, style: .continuous))
            .overlay(RoundedRectangle(cornerRadius: 20, style: .continuous).strokeBorder(.separator.opacity(0.5)))
            .padding(10)
    }
}
#endif
