import SwiftUI

@main
struct SCR01TrayApp: App {
    #if os(macOS)
    @NSApplicationDelegateAdaptor(AppDelegate.self) private var appDelegate
    #endif
    @State private var connections = AppModel.shared.connections
    @State private var store = AppModel.shared.store
    @State private var adb = AppModel.shared.adb
    @State private var messages = AppModel.shared.messages
    #if os(macOS)
    @State private var callBanner: CallBannerController?
    #else
    @Environment(\.scenePhase) private var scenePhase
    #endif

    #if os(iOS)
    init() {
        // Before any notification is delivered: a call's Answer and Decline.
        CallNotifications.shared.install()
        PhoneCalls.shared.activate(model: AppModel.shared)
    }
    #endif

    var body: some Scene {
        #if os(macOS)
        Window("SCR01", id: "dashboard") {
            ContentView()
                .environment(connections)
                .environment(store)
                .environment(adb)
                .environment(messages)
                .background(DashboardWindowMarker())
                .task {
                    startMonitoring()
                }
        }
        .defaultSize(width: 940, height: 820)
        #else
        WindowGroup(id: "dashboard") {
            ContentView()
                .environment(connections)
                .environment(store)
                .environment(adb)
                .environment(messages)
                .task {
                    startMonitoring()
                }
                // The one source of the app's foreground state: the companion pushes no
                // ringing call to this iPhone while it is in the foreground.
                .onChange(of: scenePhase, initial: true) { _, phase in
                    switch phase {
                    case .active:
                        adb.setForeground(true)
                        connections.evaluate("active", delay: .zero)
                    case .background:
                        adb.setForeground(false)
                    default:
                        break
                    }
                }
                .task(id: adb.canCall) {
                    if adb.canCall { await CallNotifications.shared.requestAuthorizationIfNeeded() }
                }
        }
        #endif

        #if os(macOS)
        Window("Call", id: "dial") {
            DialView()
                .environment(adb)
        }
        .windowResizability(.contentSize)
        .defaultPosition(.center)

        Window("SCR01 Terminal", id: "terminal") {
            TerminalScreen()
                .environment(adb)
        }
        .defaultSize(width: 760, height: 480)

        Settings {
            SettingsView()
                .environment(connections)
                .environment(store)
                .environment(adb)
                .environment(messages)
        }

        MenuBarExtra {
            MenuBarStatusView()
                .environment(connections)
                .environment(store)
                .environment(adb)
                .environment(messages)
        } label: {
            MenuBarLabelView()
                .environment(store)
                .background(DashboardOpener())
                .task {
                    startMonitoring()
                }
        }
        .menuBarExtraStyle(.window)
        #endif
    }

    private func startMonitoring() {
        #if os(macOS)
        if callBanner == nil {
            let banner = CallBannerController(adb: adb)
            adb.onCallChanged = {
                banner.update($0)
                CallNotifications.shared.update($0)
            }
            callBanner = banner
            #if DEBUG
            // Debug builds: `-SimulateCall` shows the banner with a ringing call, to look at.
            if ProcessInfo.processInfo.arguments.contains("-SimulateCall") {
                var call = Scr01_V1_Call()
                call.state = .ringing
                call.incoming = true
                call.number = "01012345678"
                call.displayNumber = "010-1234-5678"
                call.sinceMs = Int64(Date().timeIntervalSince1970 * 1000)
                banner.update(call)
            }
            // `-SimulateActiveCall`: a connected call, with the in-call controls but no audio.
            if ProcessInfo.processInfo.arguments.contains("-SimulateActiveCall") {
                var call = Scr01_V1_Call()
                call.state = .active
                call.number = "01012345678"
                call.displayNumber = "010-1234-5678"
                call.sinceMs = Int64(Date().timeIntervalSince1970 * 1000)
                adb.simulatesCallAudio = true
                banner.update(call)
            }
            #endif
        }
        #endif
        AppModel.shared.start()
    }
}

#if os(macOS)
/// Hands the app delegate a way to open the dashboard, for a reopen.
private struct DashboardOpener: View {
    @Environment(\.openWindow) private var openWindow

    var body: some View {
        Color.clear
            .frame(width: 0, height: 0)
            .task {
                AppDelegate.shared?.openDashboard = { openWindow(id: "dashboard") }
                #if DEBUG
                // Debug builds: `-OpenCallWindow` opens the Call window, to look at.
                if ProcessInfo.processInfo.arguments.contains("-OpenCallWindow") {
                    openWindow(id: "dial")
                }
                #endif
            }
    }
}

private struct DashboardWindowMarker: NSViewRepresentable {
    func makeNSView(context: Context) -> NSView {
        let view = NSView()
        DispatchQueue.main.async {
            tag(view.window)
        }
        return view
    }

    func updateNSView(_ nsView: NSView, context: Context) {
        DispatchQueue.main.async {
            tag(nsView.window)
        }
    }

    private func tag(_ window: NSWindow?) {
        guard let window else { return }
        window.identifier = NSUserInterfaceItemIdentifier("dashboard")
        window.title = "SCR01"
    }
}

private struct MenuBarLabelView: View {
    @Environment(DeviceStore.self) private var store

    var body: some View {
        HStack(spacing: 3) {
            if let symbol = store.menuBarSymbol {
                Image(systemName: symbol)
            } else {
                Image(systemName: "cellularbars", variableValue: store.menuBarSignalValue)
                    .symbolRenderingMode(.hierarchical)
                    .opacity(store.menuBarSignalValue > 0 ? 1 : 0.35)
            }

            Text(store.menuBarTitle)
                .font(.body.weight(.semibold))
                .monospacedDigit()
        }
        .help(store.menuBarHelp)
    }
}
#endif
