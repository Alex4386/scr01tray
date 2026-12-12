import SwiftUI

@main
struct SCR01TrayApp: App {
    #if os(macOS)
    @NSApplicationDelegateAdaptor(AppDelegate.self) private var appDelegate
    #endif
    @State private var store = DeviceStore()

    var body: some Scene {
        #if os(macOS)
        Window("SCR01", id: "dashboard") {
            ContentView()
                .environment(store)
                .background(DashboardWindowMarker())
                .task {
                    store.start()
                }
        }
        .defaultSize(width: 720, height: 460)
        .windowResizability(.contentSize)
        #else
        WindowGroup(id: "dashboard") {
            ContentView()
                .environment(store)
                .task {
                    store.start()
                }
        }
        #endif

        #if os(macOS)
        Settings {
            SettingsView()
                .environment(store)
        }

        MenuBarExtra {
            MenuBarStatusView()
                .environment(store)
        } label: {
            MenuBarLabelView()
                .environment(store)
                .task {
                    store.start()
                }
        }
        .menuBarExtraStyle(.window)
        #endif
    }
}

#if os(macOS)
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
            if store.errorMessage != nil, store.status.radioAccessTechnology == .unknown {
                Image(systemName: "exclamationmark.triangle.fill")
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
