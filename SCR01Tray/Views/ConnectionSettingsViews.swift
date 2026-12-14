import SwiftUI
#if os(iOS)
import UIKit
#endif

/// Settings › Connection: the two switches (Local Network, Remote Companion App) with
/// their fields, the saved connections and Connect Through, and the connection in use.
struct ConnectionSettingsPane: View {
    @Environment(ConnectionStore.self) private var connections
    #if os(macOS)
    @State private var selectedID: String?
    #endif

    var body: some View {
        @Bindable var connections = connections
        Form {
            Section {
                Toggle(isOn: $connections.localNetworkOn) {
                    Text("Local Network")
                    Text("The SCR01's router page and the companion app on its Wi‑Fi.")
                }
                if connections.localNetworkOn, let router = connections.firstRouter {
                    RouterFields(id: router.id)
                        .id(router.id)
                }
            } footer: {
                if connections.localNetworkOn {
                    Text("When the SCR01 Wi‑Fi list is empty, Local Network is used on any Wi‑Fi or wired network. With Remote Companion App on too, the app checks for the SCR01 instead.")
                }
            }

            Section {
                Toggle(isOn: $connections.remoteCompanionOn) {
                    Text("Remote Companion App")
                    Text("Connects straight to the companion app from any network that reaches it, such as over Tailscale.")
                }
                if connections.remoteCompanionOn, let companion = connections.firstCompanion {
                    CompanionFields(id: companion.id)
                        .id(companion.id)
                }
            } footer: {
                VStack(alignment: .leading, spacing: 4) {
                    if connections.remoteCompanionOn {
                        Text("Turn on Allow Remote Connections in the companion app first. The password is the SCR01's admin password: the companion checks it on the SCR01.")
                    }
                    if connections.localNetworkOn, connections.remoteCompanionOn {
                        Text("On the SCR01's Wi‑Fi, Local Network is used; anywhere else, the companion app.")
                    }
                }
            }

            advanced

            ConnectionStatusSection()
        }
        .formStyle(.grouped)
        #if os(macOS)
        .padding()
        #else
        .navigationTitle("Connection")
        .navigationBarTitleDisplayMode(.inline)
        #endif
    }

    @ViewBuilder
    private var advanced: some View {
        Section {
            #if os(macOS)
            SavedConnectionsList(selection: $selectedID)
            if let selectedID, let entry = connections.entry(selectedID) {
                SavedConnectionEditor(entry: entry, fieldsShownAbove: isShownAbove(entry))
                    .id(selectedID)
            }
            #else
            NavigationLink("Saved Connections") {
                SavedConnectionsList()
            }
            #endif
            ConnectThroughPicker()
        } header: {
            Text("Advanced")
        } footer: {
            if connections.selectedID == nil {
                Text("On the SCR01's Wi‑Fi, the first matching Local Network connection; elsewhere the first Companion connection.")
            }
        }
    }

    #if os(macOS)
    /// The first Router or Companion entry, whose fields the switch above already shows:
    /// one editor per setting.
    private func isShownAbove(_ entry: Scr01_V1_SavedConnection) -> Bool {
        switch entry.kind {
        case .router: connections.localNetworkOn && entry.id == connections.firstRouter?.id
        case .companion: connections.remoteCompanionOn && entry.id == connections.firstCompanion?.id
        default: false
        }
    }
    #endif
}

// MARK: - Connect Through

private struct ConnectThroughPicker: View {
    @Environment(ConnectionStore.self) private var connections

    var body: some View {
        Picker("Connect Through", selection: Binding(
            get: { connections.selectedID ?? "" },
            set: { connections.select($0.isEmpty ? nil : $0) }
        )) {
            Text("Automatic").tag("")
            ForEach(choices, id: \.id) { entry in
                // A choice turned off later stays listed, so the picker never goes blank;
                // the rule falls back to Automatic for it.
                Text(entry.enabled ? entry.name : String(localized: "\(entry.name) (Off)"))
                    .tag(entry.id)
            }
        }
    }

    private var choices: [Scr01_V1_SavedConnection] {
        connections.connections.filter { $0.enabled || $0.id == connections.selectedID }
    }
}

// MARK: - Saved connections

#if os(macOS)
/// The saved connections, Telephone-style: a list (order decides Automatic), + and −.
private struct SavedConnectionsList: View {
    @Environment(ConnectionStore.self) private var connections
    @Binding var selection: String?
    @State private var removing: Scr01_V1_SavedConnection?

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            List(selection: $selection) {
                ForEach(connections.connections, id: \.id) { entry in
                    row(entry)
                        .tag(entry.id)
                        .contextMenu {
                            Button("Move Up") { move(entry, by: -1) }
                                .disabled(index(of: entry) == 0)
                            Button("Move Down") { move(entry, by: 1) }
                                .disabled(index(of: entry) == connections.connections.count - 1)
                            Divider()
                            Button("Remove…") { removing = entry }
                        }
                }
                .onMove { connections.move(fromOffsets: $0, toOffset: $1) }
            }
            .listStyle(.bordered)
            .alternatingRowBackgrounds()
            .frame(height: 130)

            HStack(spacing: 0) {
                Menu {
                    Button("Router (Local Network)") { selection = connections.add(.router) }
                    Button("Companion (Remote)") { selection = connections.add(.companion) }
                } label: {
                    Image(systemName: "plus")
                        .frame(width: 24, height: 20)
                }
                .menuStyle(.borderlessButton)
                .menuIndicator(.hidden)
                .fixedSize()
                .accessibilityLabel("Add Connection")

                Button {
                    removing = selection.flatMap { connections.entry($0) }
                } label: {
                    Image(systemName: "minus")
                        .frame(width: 24, height: 20)
                }
                .buttonStyle(.borderless)
                .disabled(selection == nil)
                .accessibilityLabel("Remove Connection")

                Spacer()
            }
            .padding(.top, 4)
        }
        .confirmationDialog(
            removing.map { String(localized: "Remove “\($0.name)”?") } ?? "",
            isPresented: Binding(get: { removing != nil }, set: { if !$0 { removing = nil } }),
            presenting: removing
        ) { entry in
            Button("Remove", role: .destructive) {
                if selection == entry.id { selection = nil }
                connections.remove(entry.id)
            }
        } message: { _ in
            Text("Its password is removed from the Keychain too.")
        }
    }

    private func row(_ entry: Scr01_V1_SavedConnection) -> some View {
        HStack {
            Toggle("", isOn: Binding(
                get: { entry.enabled },
                set: { on in connections.update(entry.id) { $0.enabled = on } }
            ))
            .toggleStyle(.checkbox)
            .labelsHidden()
            .accessibilityLabel(Text("Use \(entry.name)"))
            Text(entry.name)
            if connections.invalidIDs.contains(entry.id) {
                Image(systemName: "exclamationmark.triangle.fill")
                    .foregroundStyle(SCRTheme.warning)
                    .accessibilityLabel("Address not valid")
            }
            Spacer()
            Text(ConnectionStore.kindTitle(entry.kind))
                .foregroundStyle(.secondary)
        }
    }

    private func index(of entry: Scr01_V1_SavedConnection) -> Int {
        connections.connections.firstIndex { $0.id == entry.id } ?? 0
    }

    private func move(_ entry: Scr01_V1_SavedConnection, by offset: Int) {
        let from = index(of: entry)
        let to = from + offset
        guard to >= 0, to < connections.connections.count else { return }
        connections.move(fromOffsets: IndexSet(integer: from), toOffset: offset > 0 ? to + 1 : to)
    }
}
#else
/// The saved connections: one row per entry, in the order Automatic uses.
private struct SavedConnectionsList: View {
    @Environment(ConnectionStore.self) private var connections
    @State private var removing: Scr01_V1_SavedConnection?

    var body: some View {
        List {
            ForEach(connections.connections, id: \.id) { entry in
                NavigationLink {
                    Form {
                        SavedConnectionEditor(entry: entry)
                    }
                    .formStyle(.grouped)
                    .navigationTitle(entry.name)
                    .navigationBarTitleDisplayMode(.inline)
                } label: {
                    HStack {
                        VStack(alignment: .leading, spacing: 2) {
                            Text(entry.name)
                            Text(ConnectionStore.kindTitle(entry.kind))
                                .font(.caption)
                                .foregroundStyle(.secondary)
                        }
                        Spacer()
                        Text(entry.enabled ? "On" : "Off")
                            .foregroundStyle(.secondary)
                    }
                }
            }
            .onDelete { offsets in
                removing = offsets.first.map { connections.connections[$0] }
            }
            .onMove { connections.move(fromOffsets: $0, toOffset: $1) }
        }
        .navigationTitle("Saved Connections")
        .navigationBarTitleDisplayMode(.inline)
        .toolbar {
            ToolbarItem(placement: .primaryAction) {
                Menu {
                    Button("Router (Local Network)") { connections.add(.router) }
                    Button("Companion (Remote)") { connections.add(.companion) }
                } label: {
                    Label("Add Connection", systemImage: "plus")
                }
            }
            ToolbarItem(placement: .topBarTrailing) {
                EditButton()
            }
        }
        .confirmationDialog(
            removing.map { String(localized: "Remove “\($0.name)”?") } ?? "",
            isPresented: Binding(get: { removing != nil }, set: { if !$0 { removing = nil } }),
            titleVisibility: .visible,
            presenting: removing
        ) { entry in
            Button("Remove", role: .destructive) { connections.remove(entry.id) }
        } message: { _ in
            Text("Its password is removed from the Keychain too.")
        }
    }
}
#endif

/// One saved connection: its name, whether it is used, and its fields.
private struct SavedConnectionEditor: View {
    @Environment(ConnectionStore.self) private var connections
    var entry: Scr01_V1_SavedConnection
    /// Its fields are already in the Local Network or Remote Companion App section.
    var fieldsShownAbove = false
    @State private var draftName = ""
    @FocusState private var nameFocused: Bool

    var body: some View {
        TextField("Name", text: $draftName)
            .focused($nameFocused)
            .onSubmit(commitName)
            .onAppear { draftName = entry.name }
            .onChange(of: nameFocused) { _, focused in
                if !focused { commitName() }
            }
            .onChange(of: entry.name) { _, name in
                if !nameFocused { draftName = name }
            }
        #if os(iOS)
        Toggle("Use This Connection", isOn: Binding(
            get: { entry.enabled },
            set: { on in connections.update(entry.id) { $0.enabled = on } }
        ))
        #endif
        if fieldsShownAbove {
            Text(entry.kind == .router
                 ? "Its address and password are under Local Network above."
                 : "Its address and password are under Remote Companion App above.")
                .font(.callout)
                .foregroundStyle(.secondary)
        } else {
            switch entry.kind {
            case .router: RouterFields(id: entry.id)
            case .companion: CompanionFields(id: entry.id)
            default: EmptyView()
            }
        }
    }

    private func commitName() {
        let name = draftName.trimmingCharacters(in: .whitespacesAndNewlines)
        guard name != entry.name else { return }
        // Empty: the core names it again.
        connections.update(entry.id) { $0.name = name }
    }
}

// MARK: - Router fields

/// A Router entry's address, admin password, SCR01 Wi‑Fi names and gateway setting.
private struct RouterFields: View {
    @Environment(ConnectionStore.self) private var connections
    @Environment(DeviceStore.self) private var store
    @Environment(ADBMonitor.self) private var adb
    var id: String
    @State private var draftAddress = ""
    @State private var draftPassword = ""
    @State private var draftSSID = ""
    @FocusState private var addressFocused: Bool

    private var entry: Scr01_V1_SavedConnection? { connections.entry(id) }
    private var isActive: Bool { connections.active?.id == id }

    var body: some View {
        if let entry {
            TextField(text: $draftAddress, prompt: Text(verbatim: ConnectionStore.defaultRouterAddress)) {
                Text("Router Address")
            }
            #if os(iOS)
            .textInputAutocapitalization(.never)
            .keyboardType(.URL)
            #endif
            .autocorrectionDisabled()
            .focused($addressFocused)
            .onSubmit(commitAddress)
            .onAppear { draftAddress = entry.routerAddress }
            .onChange(of: addressFocused) { _, focused in
                if !focused { commitAddress() }
            }
            .onChange(of: entry.routerAddress) { _, address in
                if !addressFocused { draftAddress = address }
            }
            .onDisappear(perform: commitAddress)
            if connections.invalidIDs.contains(id) || !draftValid {
                Text("Enter an address such as https://192.168.1.1")
                    .font(.caption)
                    .foregroundStyle(.red)
            }

            SecureField(text: $draftPassword, prompt: Text(hasPassword ? "Saved in Keychain" : "Not set")) {
                Text("Admin Password")
            }
            .onSubmit(savePassword)
            HStack {
                passwordStatus
                Spacer()
                if hasPassword {
                    Button("Remove") {
                        draftPassword = ""
                        connections.setPassword("", for: id)
                    }
                }
                Button("Save", action: savePassword)
                    .disabled(draftPassword.isEmpty)
            }

            wifiNames(entry)

            Toggle(isOn: Binding(
                get: { entry.useGateway },
                set: { on in connections.update(id) { $0.useGateway = on } }
            )) {
                Text("Connect at the Wi‑Fi's Gateway")
                Text(entry.useGateway && isActive
                     ? "Now \(adb.companionAddress)\(adb.gatewayAddress == nil ? String(localized: " (no gateway found: the router address)") : "")"
                     : "Reaches the companion at the gateway of the network this device is on instead of the router address.")
            }
        }
    }

    private var hasPassword: Bool { connections.hasOwnPassword(id) }

    private var draftValid: Bool {
        draftAddress.trimmingCharacters(in: .whitespaces).isEmpty || DeviceStore.normalizedAddress(draftAddress) != nil
    }

    @ViewBuilder
    private func wifiNames(_ entry: Scr01_V1_SavedConnection) -> some View {
        LabeledContent("SCR01 Wi‑Fi Networks") {
            if entry.wifiNames.isEmpty {
                Text("Any network")
                    .foregroundStyle(.secondary)
            }
        }
        ForEach(entry.wifiNames, id: \.self) { ssid in
            HStack {
                Text(ssid)
                Spacer()
                Button {
                    connections.update(id) { entry in
                        entry.wifiNames.removeAll { $0.caseInsensitiveCompare(ssid) == .orderedSame }
                    }
                } label: {
                    Image(systemName: "minus.circle.fill")
                        .foregroundStyle(.red)
                }
                .buttonStyle(.borderless)
                .accessibilityLabel(Text("Remove \(ssid)"))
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
        HStack {
            LabeledContent("Current Network") {
                Text(currentNetworkLabel)
                    .foregroundStyle(.secondary)
                    .textSelection(.enabled)
            }
            Button("Add Current Network", action: addCurrent)
                .disabled(!canAddCurrent(entry))
        }
    }

    private var currentNetworkLabel: String {
        if let ssid = connections.wifi.currentSSID, !ssid.isEmpty { return ssid }
        if !connections.wifi.isLocationReady { return String(localized: "Location access needed") }
        return "—"
    }

    /// Asks for Location (which the name needs) when it is not decided yet.
    private func canAddCurrent(_ entry: Scr01_V1_SavedConnection) -> Bool {
        guard connections.wifi.isLocationReady else { return !connections.wifi.isLocationDenied }
        guard let ssid = connections.wifi.currentSSID, !ssid.isEmpty else { return false }
        return !entry.wifiNames.contains { $0.caseInsensitiveCompare(ssid) == .orderedSame }
    }

    private func addCurrent() {
        connections.wifi.requestAuthorization()
        Task {
            guard let ssid = await connections.wifi.readSSID() else { return }
            add(ssid)
        }
    }

    private func addDraft() {
        add(draftSSID)
        draftSSID = ""
    }

    private func add(_ ssid: String) {
        guard let name = WiFiNetworkMonitor.canonicalize(ssid) else { return }
        connections.update(id) { entry in
            guard !entry.wifiNames.contains(where: { $0.caseInsensitiveCompare(name) == .orderedSame }) else { return }
            entry.wifiNames.append(name)
        }
        connections.wifi.requestAuthorization()
    }

    @ViewBuilder
    private var passwordStatus: some View {
        switch isActive ? store.issue : nil {
        case .wrongPassword?:
            Label("Rejected by the SCR01", systemImage: "exclamationmark.lock.fill")
                .foregroundStyle(SCRTheme.critical)
                .labelStyle(StatusLabelStyle())
        case .passwordReset?:
            Label("Reset on the device", systemImage: "key.fill")
                .foregroundStyle(SCRTheme.warning)
                .labelStyle(StatusLabelStyle())
        default:
            if connections.passwordSaveFailedID == id {
                PasswordSaveFailedLabel()
            } else if hasPassword, isActive, store.status.detailed {
                Label("Signed in", systemImage: "checkmark.circle.fill")
                    .foregroundStyle(SCRTheme.good)
                    .labelStyle(StatusLabelStyle())
            } else if hasPassword {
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
        // Kept in the field when the Keychain refused, to try again.
        if connections.setPassword(draftPassword, for: id) { draftPassword = "" }
    }

    /// Only when editing ends, so a half-typed address is never polled. An address that
    /// is not one is kept as typed (and never used) so it can be fixed.
    private func commitAddress() {
        guard let entry else { return }
        let typed = draftAddress.trimmingCharacters(in: .whitespacesAndNewlines)
        let address = DeviceStore.normalizedAddress(typed)?.baseURL ?? typed
        guard !typed.isEmpty else {
            draftAddress = entry.routerAddress
            return
        }
        draftAddress = address
        guard address != entry.routerAddress else { return }
        connections.update(id) { $0.routerAddress = address }
    }
}

// MARK: - Companion fields

/// A Companion entry's address and port, password, and certificate, compared with the
/// companion's screen before anything is sent.
private struct CompanionFields: View {
    @Environment(ConnectionStore.self) private var connections
    @Environment(ADBMonitor.self) private var adb
    var id: String
    @State private var draftAddress = ""
    @State private var draftPort = RemoteCompanion.defaultPort
    @State private var draftPassword = ""
    @FocusState private var addressFocused: Bool
    @FocusState private var portFocused: Bool
    /// The certificate the companion showed, to compare before trusting it.
    @State private var offered: String?
    @State private var isChecking = false
    @State private var checkError: String?

    private var entry: Scr01_V1_SavedConnection? { connections.entry(id) }
    private var isActive: Bool { connections.active?.id == id }
    private var remote: RemoteCompanion? { entry.flatMap(ConnectionStore.remote(of:)) }

    var body: some View {
        if let entry {
            TextField(text: $draftAddress, prompt: Text(verbatim: "scr01.example.ts.net or 100.64.0.1")) {
                Text("Address")
            }
            #if os(iOS)
            .textInputAutocapitalization(.never)
            .keyboardType(.URL)
            #endif
            .autocorrectionDisabled()
            .focused($addressFocused)
            .onSubmit(commitAddress)
            .onAppear(perform: loadDrafts)
            .onDisappear(perform: commitAddress)
            .onChange(of: addressFocused) { _, focused in
                if !focused { commitAddress() }
            }
            .onChange(of: entry.companionAddress) { _, _ in
                offered = nil
                checkError = nil
                if !addressFocused, !portFocused { loadDrafts() }
            }

            TextField("Port", value: $draftPort, format: .number.grouping(.never))
                #if os(iOS)
                .keyboardType(.numberPad)
                #endif
                .focused($portFocused)
                .onSubmit(commitAddress)
                .onChange(of: portFocused) { _, focused in
                    if !focused { commitAddress() }
                }

            if connections.invalidIDs.contains(id), !entry.companionAddress.isEmpty {
                Text("Enter a host name or IP address, and a port from 1 to 65535.")
                    .font(.caption)
                    .foregroundStyle(.red)
            }

            SecureField(text: $draftPassword, prompt: Text(passwordPrompt)) {
                Text("Password")
            }
            .onSubmit(savePassword)
            HStack {
                passwordStatus
                Spacer()
                if hasOwnPassword {
                    Button("Remove") {
                        draftPassword = ""
                        connections.setPassword("", for: id)
                    }
                }
                Button("Save", action: savePassword)
                    .disabled(draftPassword.isEmpty)
            }

            certificateRows(entry)
        }
    }

    private var hasOwnPassword: Bool { connections.hasOwnPassword(id) }

    private var passwordPrompt: LocalizedStringKey {
        if hasOwnPassword { return "Saved in Keychain" }
        if let router = connections.firstRouter, connections.hasOwnPassword(router.id) { return "Same as Local Network" }
        return "Not set"
    }

    private func loadDrafts() {
        if let remote {
            draftAddress = remote.host
            draftPort = remote.port
        } else {
            draftAddress = entry?.companionAddress ?? ""
            draftPort = RemoteCompanion.defaultPort
        }
    }

    private func commitAddress() {
        guard let entry else { return }
        let typed = draftAddress.trimmingCharacters(in: .whitespacesAndNewlines)
        let address: String
        if typed.isEmpty {
            address = ""
        } else if let normalized = Core.normalizeCompanionAddress(typed, port: draftPort) {
            address = normalized.address
            draftAddress = normalized.host
            draftPort = normalized.port
        } else {
            // Kept as typed, never used: the field says what is wrong.
            address = typed
        }
        guard address != entry.companionAddress else { return }
        connections.update(id) { $0.companionAddress = address }
    }

    // MARK: Certificate

    /// Not trusted yet, or changed: show what the companion offers, to compare.
    private func needsTrust(_ entry: Scr01_V1_SavedConnection) -> Bool {
        if isActive, adb.companionFailure == .notTrusted || adb.companionFailure == .certificateChanged { return true }
        return remote != nil && connections.effectivePin(for: entry) == nil
    }

    private var certificateChanged: Bool { isActive && adb.companionFailure == .certificateChanged }

    @ViewBuilder
    private func certificateRows(_ entry: Scr01_V1_SavedConnection) -> some View {
        if remote != nil {
            if needsTrust(entry) {
                LabeledContent("Certificate") {
                    if certificateChanged {
                        Label("Changed", systemImage: "exclamationmark.shield.fill")
                            .foregroundStyle(SCRTheme.critical)
                    } else {
                        Text("Not trusted yet")
                            .foregroundStyle(.secondary)
                    }
                }
                if let offered {
                    VStack(alignment: .leading, spacing: 6) {
                        Text(Self.grouped(offered))
                            .font(.body.monospaced())
                            .textSelection(.enabled)
                        Text("Compare with the certificate on the companion's screen.")
                            .font(.caption)
                            .foregroundStyle(.secondary)
                    }
                    HStack {
                        Spacer()
                        Button("Cancel") { self.offered = nil }
                        Button("Trust") {
                            adb.trustCompanion(fingerprint: offered, for: id)
                            self.offered = nil
                        }
                        .buttonStyle(.borderedProminent)
                    }
                } else {
                    HStack {
                        if let checkError {
                            Text(checkError)
                                .font(.caption)
                                .foregroundStyle(SCRTheme.critical)
                                .textSelection(.enabled)
                        }
                        Spacer()
                        if isChecking {
                            ProgressView().controlSize(.small)
                        } else {
                            Button(certificateChanged ? "Trust Again…" : "Show Certificate…", action: check)
                        }
                    }
                }
            } else if let pin = connections.effectivePin(for: entry) {
                LabeledContent("Certificate") {
                    Text(Self.grouped(pin))
                        .font(.caption.monospaced())
                        .multilineTextAlignment(.trailing)
                        .textSelection(.enabled)
                }
            }
        }
    }

    /// The certificate as the companion's screen shows it: 32 hex digits in 8 groups.
    static func grouped(_ fingerprint: String) -> String {
        let hex = Array(fingerprint.uppercased().filter(\.isHexDigit).prefix(32))
        return stride(from: 0, to: hex.count, by: 4)
            .map { String(hex[$0..<min($0 + 4, hex.count)]) }
            .joined(separator: " ")
    }

    private func check() {
        guard let remote else { return }
        isChecking = true
        checkError = nil
        Task {
            do {
                offered = try await Core.companionCertificate(remote.address)
            } catch {
                checkError = ADBMonitor.message(error)
            }
            isChecking = false
        }
    }

    // MARK: Password

    @ViewBuilder
    private var passwordStatus: some View {
        if isActive, adb.companionCapabilities != nil {
            Label("Signed in", systemImage: "checkmark.circle.fill")
                .foregroundStyle(SCRTheme.good)
                .labelStyle(StatusLabelStyle())
        } else if isActive, adb.companionPasswordRejected {
            Label("Not accepted", systemImage: "exclamationmark.lock.fill")
                .foregroundStyle(SCRTheme.critical)
                .labelStyle(StatusLabelStyle())
        } else if isActive, let until = adb.signInLimitedUntil, until > Date() {
            TimelineView(.periodic(from: .now, by: 1)) { context in
                let seconds = max(0, Int(until.timeIntervalSince(context.date).rounded(.up)))
                Label(
                    seconds > 0 ? LocalizedStringKey("Too many attempts, trying again in \(seconds) s") : LocalizedStringKey("Trying again…"),
                    systemImage: "hourglass"
                )
                .foregroundStyle(SCRTheme.warning)
                .labelStyle(StatusLabelStyle())
                .monospacedDigit()
            }
        } else if connections.passwordSaveFailedID == id {
            PasswordSaveFailedLabel()
        } else if hasOwnPassword {
            Label("Saved", systemImage: "key.fill")
                .foregroundStyle(.secondary)
        } else {
            Text("Not set")
                .foregroundStyle(.secondary)
        }
    }

    private func savePassword() {
        guard !draftPassword.isEmpty else { return }
        // Kept in the field when the Keychain refused, to try again.
        if connections.setPassword(draftPassword, for: id) { draftPassword = "" }
    }
}

/// The Keychain did not take the password: it would be gone at the next launch.
private struct PasswordSaveFailedLabel: View {
    var body: some View {
        Label("Couldn't save to the Keychain", systemImage: "exclamationmark.triangle.fill")
            .foregroundStyle(SCRTheme.critical)
            .labelStyle(StatusLabelStyle())
    }
}

// MARK: - Status

/// The connection in use and how it is doing, with Connect / Disconnect.
private struct ConnectionStatusSection: View {
    @Environment(ConnectionStore.self) private var connections
    @Environment(DeviceStore.self) private var store
    @Environment(ADBMonitor.self) private var adb
    @Environment(\.openURL) private var openURL

    var body: some View {
        Section {
            LabeledContent("Connection") {
                if let active = connections.active {
                    Text("\(active.name) · \(ConnectionStore.kindTitle(active.kind))")
                } else {
                    Text("None")
                }
            }
            LabeledContent("Status") {
                status
            }
            if connections.choice.locationWouldHelp {
                HStack {
                    Text("Allow Location access so SCR01 Tray can tell the SCR01's Wi‑Fi by name.")
                        .font(.callout)
                        .foregroundStyle(.secondary)
                    Spacer()
                    Button("Allow…", action: allowLocation)
                }
            }
            if let ssid = connections.currentNetworkToAdd, let active = connections.active {
                Button("Add “\(ssid)” to SCR01 Wi‑Fi Networks") {
                    connections.update(active.id) { $0.wifiNames.append(ssid) }
                }
            }
            if connections.choice.companionIncomplete {
                Text("Remote Companion App isn't set up: enter the companion's address above.")
                    .font(.callout)
                    .foregroundStyle(SCRTheme.warning)
            }
            HStack {
                Spacer()
                if connections.paused {
                    Button("Connect") {
                        connections.paused = false
                        store.retryNow(includeInfo: true)
                    }
                } else {
                    if failed {
                        Button("Try Again") { store.retryNow(includeInfo: true) }
                    }
                    Button("Disconnect") { connections.paused = true }
                        .disabled(connections.active == nil)
                }
            }
        } header: {
            Text("Status")
        }
    }

    private var failed: Bool {
        guard let active = connections.active else { return false }
        if active.kind == .companion { return adb.companionFailure != nil }
        return (store.issue?.severity ?? .info) > .info
    }

    @ViewBuilder
    private var status: some View {
        if let active = connections.active {
            if active.kind == .companion {
                companionStatus(active)
            } else {
                routerStatus(active)
            }
        } else if connections.phase == .choosing {
            Text("Looking for the SCR01…")
                .foregroundStyle(.secondary)
        } else if let issue = connections.noConnectionIssue {
            Label(issue.title, systemImage: issue.symbol)
                .foregroundStyle(SCRTheme.color(for: issue.severity))
                .labelStyle(StatusLabelStyle())
        } else {
            Text("No connection")
                .foregroundStyle(.secondary)
        }
    }

    @ViewBuilder
    private func routerStatus(_ active: Scr01_V1_SavedConnection) -> some View {
        if let issue = store.issue, issue.severity > .info {
            Label(issue.title, systemImage: issue.symbol)
                .foregroundStyle(SCRTheme.color(for: issue.severity))
                .labelStyle(StatusLabelStyle())
        } else if connections.phase == .connected {
            connected
        } else {
            Text("Connecting through \(active.name)…")
                .foregroundStyle(.secondary)
        }
    }

    @ViewBuilder
    private func companionStatus(_ active: Scr01_V1_SavedConnection) -> some View {
        if adb.companionCapabilities != nil {
            connected
        } else if let failure = adb.companionFailure {
            let issue = DeviceIssue(failure)
            Label(issue.title, systemImage: issue.symbol)
                .foregroundStyle(SCRTheme.color(for: issue.severity))
                .labelStyle(StatusLabelStyle())
        } else if adb.companionLogin != nil {
            Text("Signing in…")
                .foregroundStyle(.secondary)
        } else {
            Text("Connecting through \(active.name)…")
                .foregroundStyle(.secondary)
        }
    }

    private var connected: some View {
        Label("Connected", systemImage: "checkmark.circle.fill")
            .foregroundStyle(SCRTheme.good)
            .labelStyle(StatusLabelStyle())
    }

    /// Asks once; after a refusal the system shows no prompt, so its settings open.
    private func allowLocation() {
        if connections.wifi.isLocationDenied {
            #if os(macOS)
            if let url = URL(string: "x-apple.systempreferences:com.apple.preference.security?Privacy_LocationServices") {
                openURL(url)
            }
            #else
            if let url = URL(string: UIApplication.openSettingsURLString) {
                openURL(url)
            }
            #endif
        } else {
            connections.wifi.requestAuthorization()
        }
    }
}
