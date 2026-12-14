import SwiftUI
#if os(macOS)
import AppKit
#endif

struct SettingsView: View {
    #if os(macOS)
    @AppStorage(SettingsView.tabKey) private var tab: SettingsPane = .general
    #else
    /// The pane to open at, from the dashboard.
    var initialPane: SettingsPane?
    var done: (() -> Void)?
    @State private var path: [SettingsPane] = []
    #endif

    #if os(macOS)
    private static let tabKey = "settingsTab"

    /// The pane the Settings window opens at next.
    static func select(_ pane: SettingsPane) {
        UserDefaults.standard.set(pane.rawValue, forKey: tabKey)
    }
    #endif

    var body: some View {
        #if os(macOS)
        TabView(selection: $tab) {
            GeneralSettingsPane()
                .tabItem {
                    Label("General", systemImage: "gearshape")
                }
                .tag(SettingsPane.general)

            ConnectionSettingsPane()
                .tabItem {
                    Label("Connection", systemImage: "network")
                }
                .tag(SettingsPane.connection)

            CompanionSettingsPane()
                .tabItem {
                    Label("Companion", systemImage: "app.badge.checkmark")
                }
                .tag(SettingsPane.companion)

            NotificationSettingsPane()
                .tabItem {
                    Label("Notifications", systemImage: "bell.badge")
                }
                .tag(SettingsPane.notifications)

            #if ADB_SUPPORT
            ADBSettingsPane()
                .tabItem {
                    Label("ADB", systemImage: "cable.connector")
                }
                .tag(SettingsPane.adb)
            #endif
        }
        .frame(width: 540, height: tab == .connection ? 640 : 600)
        .background(SettingsWindowMarker())
        #else
        NavigationStack(path: $path) {
            List {
                NavigationLink(value: SettingsPane.connection) {
                    Label("Connection", systemImage: "network")
                }

                NavigationLink(value: SettingsPane.companion) {
                    Label("Companion", systemImage: "app.badge.checkmark")
                }
            }
            .navigationTitle("Settings")
            .navigationBarTitleDisplayMode(.inline)
            .navigationDestination(for: SettingsPane.self) { pane in
                switch pane {
                case .general, .connection: ConnectionSettingsPane()
                case .companion, .notifications, .adb: CompanionSettingsPane()
                }
            }
            .toolbar {
                if let done {
                    ToolbarItem(placement: .confirmationAction) {
                        Button("Done", action: done)
                    }
                }
            }
        }
        .onAppear {
            if let initialPane, path.isEmpty { path = [initialPane] }
        }
        #endif
    }
}

#if os(macOS)
/// The app's own items. The connection is in its own tab.
private struct GeneralSettingsPane: View {
    var body: some View {
        Form {
            Section {
                LabeledContent("Version", value: Self.version)
            }
        }
        .formStyle(.grouped)
        .padding()
    }

    private static var version: String {
        let info = Bundle.main.infoDictionary
        let version = info?["CFBundleShortVersionString"] as? String ?? "—"
        let build = info?["CFBundleVersion"] as? String ?? "—"
        return "\(version) (\(build))"
    }
}
#endif

#if os(macOS)
private struct SettingsWindowMarker: NSViewRepresentable {
    func makeNSView(context: Context) -> NSView {
        let view = NSView()
        DispatchQueue.main.async {
            view.window?.identifier = NSUserInterfaceItemIdentifier("settings")
        }
        return view
    }

    func updateNSView(_ nsView: NSView, context: Context) {
        DispatchQueue.main.async {
            nsView.window?.identifier = NSUserInterfaceItemIdentifier("settings")
        }
    }
}
#endif

