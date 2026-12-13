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

            NotificationSettingsPane()
                .tabItem {
                    Label("Notifications", systemImage: "bell.badge")
                }

            WiFiSettingsPane()
                .tabItem {
                    Label("Wi‑Fi", systemImage: "wifi")
                }

            CompanionSettingsPane()
                .tabItem {
                    Label("Companion", systemImage: "app.badge.checkmark")
                }

            #if ADB_SUPPORT
            ADBSettingsPane()
                .tabItem {
                    Label("ADB", systemImage: "cable.connector")
                }
            #endif
        }
        .frame(width: 540, height: 560)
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

            NavigationLink {
                CompanionSettingsPane()
            } label: {
                Label("Companion", systemImage: "app.badge.checkmark")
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
    @State private var draftPassword = ""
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

            Section {
                SecureField(text: $draftPassword, prompt: Text(store.hasPassword ? "Saved in Keychain" : "Not set")) {
                    Text("Admin Password")
                }
                .onSubmit(savePassword)
                HStack {
                    passwordStatus
                    Spacer()
                    if store.hasPassword {
                        Button("Remove") {
                            draftPassword = ""
                            store.setPassword("")
                        }
                    }
                    Button("Save", action: savePassword)
                        .disabled(draftPassword.isEmpty)
                }
            } header: {
                Text("Sign In")
            } footer: {
                Text("The password you use for the SCR01's admin page. Signal, data usage, SIM, battery and connected devices need it. It stays in your Keychain and is sent only to the SCR01.")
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
    @ViewBuilder
    private var passwordStatus: some View {
        switch store.issue {
        case .wrongPassword?:
            Label("Rejected by the SCR01", systemImage: "exclamationmark.lock.fill")
                .foregroundStyle(SCRTheme.critical)
                .labelStyle(StatusLabelStyle())
        case .passwordReset?:
            Label("Reset on the device", systemImage: "key.fill")
                .foregroundStyle(SCRTheme.warning)
                .labelStyle(StatusLabelStyle())
        default:
            if store.hasPassword, store.status.detailed {
                Label("Signed in", systemImage: "checkmark.circle.fill")
                    .foregroundStyle(SCRTheme.good)
                    .labelStyle(StatusLabelStyle())
            } else if store.hasPassword {
                Label("Saved", systemImage: "key.fill")
                    .foregroundStyle(.secondary)
            } else {
                Text("Not set")
                    .foregroundStyle(.secondary)
            }
        }
    }

    private func savePassword() {
        guard !draftPassword.isEmpty else { return }
        store.setPassword(draftPassword)
        draftPassword = ""
    }

    private func commitAddress() {
        guard let address = DeviceStore.normalizedAddress(draftAddress)?.baseURL else { return }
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

