import SwiftUI
#if os(macOS)
import AppKit
#endif

struct SettingsView: View {
    var body: some View {
        #if os(macOS)
        TabView {
            GeneralSettingsPane()
                .tabItem {
                    Label("General", systemImage: "gearshape")
                }

            WiFiSettingsPane()
                .tabItem {
                    Label("Wi‑Fi", systemImage: "wifi")
                }
        }
        .frame(width: 520, height: 380)
        .background(SettingsWindowMarker())
        #else
        List {
            NavigationLink {
                GeneralSettingsPane()
            } label: {
                Label("General", systemImage: "gearshape")
            }

            NavigationLink {
                WiFiSettingsPane()
            } label: {
                Label("Wi‑Fi", systemImage: "wifi")
            }
        }
        .navigationTitle("Settings")
        .navigationBarTitleDisplayMode(.inline)
        #endif
    }
}

private struct GeneralSettingsPane: View {
    @Environment(DeviceStore.self) private var store
    @State private var draftAddress = ""
    @FocusState private var isAddressFocused: Bool

    var body: some View {
        Form {
            Section {
                TextField(text: $draftAddress) {
                    Text("Host")
                }
                #if os(iOS)
                .textInputAutocapitalization(.never)
                .keyboardType(.URL)
                #endif
                .autocorrectionDisabled()
                .focused($isAddressFocused)
                .onSubmit(commitAddress)
            } header: {
                Text("Connection")
            } footer: {
                if isDraftValid {
                    Text("SCR01 address on your local network. Example: https://192.168.1.1")
                } else {
                    Text("Enter an address such as https://192.168.1.1")
                        .foregroundStyle(.red)
                }
            }
        }
        .onAppear {
            draftAddress = store.baseAddress
        }
        .onChange(of: isAddressFocused) { _, focused in
            if !focused { commitAddress() }
        }
        .onDisappear(perform: commitAddress)
        .formStyle(.grouped)
        #if os(macOS)
        .padding()
        #else
        .navigationTitle("General")
        .navigationBarTitleDisplayMode(.inline)
        #endif
    }
}

extension GeneralSettingsPane {
    private var isDraftValid: Bool {
        DeviceStore.normalizedAddress(draftAddress) != nil
    }

    /// Saves the address only when editing ends, so a half-typed address
    /// is never polled.
    private func commitAddress() {
        guard let url = DeviceStore.normalizedAddress(draftAddress) else { return }
        let address = url.absoluteString
        draftAddress = address
        guard address != store.baseAddress else { return }
        store.baseAddress = address
        store.retryNow()
    }
}

private struct WiFiSettingsPane: View {
    @Environment(DeviceStore.self) private var store
    @State private var draftSSID = ""

    var body: some View {
        Form {
            Section {
                if store.wifiWhitelist.isEmpty {
                    Text("Any Wi‑Fi network")
                        .foregroundStyle(.secondary)
                } else {
                    ForEach(store.wifiWhitelist, id: \.self) { ssid in
                        HStack {
                            Text(ssid)
                            Spacer()
                            Button {
                                store.removeWiFiNetwork(ssid)
                            } label: {
                                Image(systemName: "minus.circle.fill")
                                    .foregroundStyle(.red)
                            }
                            .buttonStyle(.borderless)
                        }
                    }
                }

                HStack {
                    TextField("Network name", text: $draftSSID)
                        #if os(iOS)
                        .textInputAutocapitalization(.never)
                        #endif
                        .autocorrectionDisabled()
                        .onSubmit(addDraft)

                    Button("Add", action: addDraft)
                        .disabled(draftSSID.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
                }

                Button("Add Current Network") {
                    store.addCurrentWiFiNetwork()
                }
                .disabled(!canAddCurrent)

                LabeledContent("Current Network") {
                    Text(currentNetworkLabel)
                        .foregroundStyle(.secondary)
                        .textSelection(.enabled)
                }
            } header: {
                Text("Allowed Networks")
            } footer: {
                Text("When the list is empty, any network is allowed. Otherwise the app only works on listed networks. Detecting the current network name requires Location access.")
            }
        }
        .formStyle(.grouped)
        #if os(macOS)
        .padding()
        #else
        .navigationTitle("Wi‑Fi")
        .navigationBarTitleDisplayMode(.inline)
        #endif
        .onAppear {
            store.wifiMonitor.start()
            store.wifiMonitor.requestAuthorization()
        }
    }

    private var canAddCurrent: Bool {
        guard let ssid = store.wifiMonitor.currentSSID?.trimmingCharacters(in: .whitespacesAndNewlines), !ssid.isEmpty else {
            return false
        }
        return !store.wifiWhitelist.contains { $0.caseInsensitiveCompare(ssid) == .orderedSame }
    }

    private var currentNetworkLabel: String {
        if let ssid = store.wifiMonitor.currentSSID?.trimmingCharacters(in: .whitespacesAndNewlines), !ssid.isEmpty {
            return ssid
        }
        if !store.wifiMonitor.isLocationReady {
            return String(localized: "Location access needed")
        }
        return "—"
    }

    private func addDraft() {
        store.addWiFiNetwork(draftSSID)
        draftSSID = ""
    }
}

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

