import SwiftUI

/// Settings › Companion: SIP on the companion, so softphones and PBXs place and take
/// calls through the SCR01's VoLTE line. Off until turned on here or on its screen.
struct SIPSection: View {
    @Environment(ADBMonitor.self) private var adb
    @State private var model = SIPSettingsModel()
    @State private var confirmsEnable = false
    @State private var confirmsAnywhere = false
    @State private var newSource = ""
    @State private var revealsTrunkPassword = false

    private var state: Scr01_V1_SipState? { model.state }
    private var settings: Scr01_V1_SipSettings { model.settings }

    var body: some View {
        Group {
            serviceSection
            if settings.enabled || state?.running == true {
                if settings.registrar { accountSection }
                if settings.trunk { trunkSection }
                securitySection
                codecSection
                if settings.registrar { devicesSection }
                if let state, state.hasCall { callSection(state.call) }
            }
        }
        .disabled(model.state == nil)
        .task(id: adb.companionLogin) { await model.follow(adb.companionLogin) }
    }

    // MARK: Service

    private var serviceSection: some View {
        Section {
            Toggle("Enable SIP", isOn: Binding(get: { settings.enabled }, set: { toggleEnabled($0) }))
                .disabled(model.isSaving || (!settings.enabled && state?.callAudio != true))
            LabeledContent("Status", value: statusText)
            if let state, !state.detail.isEmpty {
                Text(state.detail)
                    .font(.caption)
                    .foregroundStyle(.secondary)
                    .textSelection(.enabled)
            }
            if let state, !state.listening.isEmpty {
                LabeledContent("Listening") {
                    VStack(alignment: .trailing, spacing: 2) {
                        ForEach(state.listening, id: \.self) { Text($0).monospacedDigit() }
                    }
                    .textSelection(.enabled)
                }
            }
            if settings.enabled {
                Toggle("Softphones Register Here", isOn: Binding(
                    get: { settings.registrar },
                    set: { on in Task { await model.save { $0.registrar = on } } }
                ))
                .disabled(model.isSaving)
                Toggle("Register to a PBX", isOn: Binding(
                    get: { settings.trunk },
                    set: { on in Task { await model.save { $0.trunk = on } } }
                ))
                .disabled(model.isSaving)
            }
            DisclosureGroup("Ports") {
                portField("SIP Port", text: $model.ports.port, prompt: "5060")
                portField("Audio Ports From", text: $model.ports.rtpMin, prompt: "40000")
                portField("Audio Ports To", text: $model.ports.rtpMax, prompt: "40199")
                if model.ports != SIPPortsDraft(settings) {
                    HStack {
                        Spacer()
                        Button("Save Ports") { Task { await model.savePorts() } }
                            .disabled(model.isSaving)
                    }
                }
            }
            if let error = model.error {
                Text(error)
                    .font(.caption)
                    .foregroundStyle(SCRTheme.critical)
                    .textSelection(.enabled)
            }
        } header: {
            Text("SIP")
        } footer: {
            VStack(alignment: .leading, spacing: 4) {
                if state?.callAudio != true, !settings.enabled {
                    Text("Needs root and call audio on the SCR01.")
                }
                Text("Softphones and PBXs on the SCR01's Wi‑Fi call through its SIM. AMR-WB calls pass through as they are; other codecs are transcoded on the SCR01.")
                Text("Anyone who can sign in to SIP can make calls on your SIM's account. Use a strong password and keep SIP on the SCR01's Wi‑Fi. SIP and audio are not encrypted.")
            }
        }
        .confirmationDialog("Enable SIP?", isPresented: $confirmsEnable, titleVisibility: .visible) {
            Button("Enable SIP") { Task { await model.setEnabled(true) } }
            Button("Cancel", role: .cancel) {}
        } message: {
            Text("Softphones and PBXs that sign in can make calls on your SIM's account, including calls that cost money. SIP answers only on the SCR01's Wi‑Fi. If no password is set, SCR01 Tray makes one and shows it once.")
        }
    }

    private var statusText: String {
        guard let state else { return String(localized: "Loading…") }
        if state.running { return String(localized: "Running") }
        return settings.enabled ? String(localized: "Not running") : String(localized: "Off")
    }

    private func toggleEnabled(_ on: Bool) {
        if on {
            confirmsEnable = true
        } else {
            Task { await model.setEnabled(false) }
        }
    }

    private func portField(_ title: LocalizedStringKey, text: Binding<String>, prompt: String) -> some View {
        TextField(title, text: text, prompt: Text(prompt))
            .monospacedDigit()
            #if os(iOS)
            .keyboardType(.numberPad)
            #endif
            .onSubmit { Task { await model.savePorts() } }
    }

    // MARK: Account

    private var accountSection: some View {
        Section {
            TextField("Username", text: $model.account.username)
                .autocorrectionDisabled()
                #if os(iOS)
                .textInputAutocapitalization(.never)
                #endif
            PasswordField(
                title: "Password",
                text: $model.account.password,
                reveals: $model.account.revealsPassword,
                prompt: settings.passwordSet ? "Unchanged" : "Required"
            )
            LabeledContent("Password", value: settings.passwordSet ? String(localized: "Set") : String(localized: "Not set"))
            if model.account.generatedPassword != nil, model.account.password == model.account.generatedPassword {
                Text("Enter this password in your softphone now. The companion keeps only a hash of it, so it can't be shown again.")
                    .font(.caption)
                    .foregroundStyle(.secondary)
            }
            HStack {
                Button("Generate Password") {
                    model.account.password = SIPPassword.generate()
                    model.account.revealsPassword = true
                }
                Spacer()
                Button("Save") { Task { await model.saveAccount() } }
                    .disabled(model.isSaving || !model.account.changed(from: settings) || model.account.needsPassword(settings))
            }
        } header: {
            Text("Account")
        } footer: {
            Text("Softphones sign in with this username and password, using one of the addresses SIP listens on. A new username needs the password again. Use at least 12 characters.")
        }
    }

    // MARK: PBX

    private var trunkSection: some View {
        Section {
            if let status = state?.trunk {
                LabeledContent("Status") {
                    if status.registered {
                        Label("Registered", systemImage: "checkmark.circle.fill")
                            .foregroundStyle(SCRTheme.good)
                    } else {
                        Text("Not registered")
                    }
                }
                if !status.detail.isEmpty {
                    Text(status.detail)
                        .font(.caption)
                        .foregroundStyle(.secondary)
                        .textSelection(.enabled)
                }
                if status.registered, status.expiresMs > 0 {
                    LabeledContent("Renews") {
                        Text(Date(timeIntervalSince1970: Double(status.expiresMs) / 1000), style: .relative)
                    }
                }
            }
            plainField("Server", text: $model.trunk.server, prompt: "pbx.example.com:5060")
            Picker("Transport", selection: $model.trunk.transport) {
                Text("UDP").tag(Scr01_V1_SipTransport.udp)
                Text("TCP").tag(Scr01_V1_SipTransport.tcp)
            }
            plainField("Username", text: $model.trunk.username, prompt: "")
            plainField("Auth Username", text: $model.trunk.authUsername, prompt: "Same as username")
            PasswordField(
                title: "Password",
                text: $model.trunk.password,
                reveals: $revealsTrunkPassword,
                prompt: settings.trunkConfig.passwordSet ? "Unchanged" : "Required"
            )
            plainField("Domain", text: $model.trunk.domain, prompt: "Server's host")
            plainField("Incoming Calls To", text: $model.trunk.inboundURI, prompt: "sip:username@domain")
            HStack {
                Spacer()
                Button("Save") { Task { await model.saveTrunk() } }
                    .disabled(model.isSaving || model.trunk == SIPTrunkDraft(settings.trunkConfig))
            }
        } header: {
            Text("PBX")
        } footer: {
            Text("SIP registers to this PBX. Calls from it go out through the SIM; calls to the SIM ring there.")
        }
    }

    private func plainField(_ title: LocalizedStringKey, text: Binding<String>, prompt: LocalizedStringKey) -> some View {
        TextField(title, text: text, prompt: Text(prompt))
            .autocorrectionDisabled()
            #if os(iOS)
            .textInputAutocapitalization(.never)
            #endif
    }

    // MARK: Security

    private var securitySection: some View {
        Section {
            Toggle("Allow SIP from Anywhere", isOn: Binding(
                get: { settings.allowAnywhere },
                set: { on in
                    if on {
                        confirmsAnywhere = true
                    } else {
                        Task { await model.save { $0.allowAnywhere = false } }
                    }
                }
            ))
            .disabled(model.isSaving)
            ForEach(settings.allowedSources, id: \.self) { source in
                HStack {
                    Text(source).monospacedDigit()
                    Spacer()
                    Button("Remove", systemImage: "minus.circle", role: .destructive) {
                        Task { await model.removeAllowedSource(source) }
                    }
                    .labelStyle(.iconOnly)
                    .buttonStyle(.borderless)
                    .disabled(model.isSaving)
                }
            }
            HStack {
                TextField("Allowed Source", text: $newSource, prompt: Text("Address or range, like 10.0.0.0/24"))
                    .autocorrectionDisabled()
                    #if os(iOS)
                    .textInputAutocapitalization(.never)
                    .keyboardType(.numbersAndPunctuation)
                    #endif
                    .onSubmit(addSource)
                Button("Add", action: addSource)
                    .disabled(model.isSaving || SIPSources.adding(newSource, to: settings.allowedSources) == nil)
            }
            Toggle("Allow International Calls", isOn: Binding(
                get: { settings.allowInternational },
                set: { on in Task { await model.save { $0.allowInternational = on } } }
            ))
            .disabled(model.isSaving)
            Stepper(value: Binding(
                get: { Int(settings.maxCallsPerHour == 0 ? 10 : settings.maxCallsPerHour) },
                set: { value in Task { await model.save { $0.maxCallsPerHour = Int32(value) } } }
            ), in: 1...60) {
                LabeledContent("Calls per Hour", value: "\(settings.maxCallsPerHour == 0 ? 10 : settings.maxCallsPerHour)")
            }
            .disabled(model.isSaving)
            Toggle("Ring SIP for Incoming Calls", isOn: Binding(
                get: { !settings.noIncoming },
                set: { on in Task { await model.save { $0.noIncoming = !on } } }
            ))
            .disabled(model.isSaving)
            if let state {
                LabeledContent("Failed Sign-Ins, Last Hour", value: "\(state.authFailuresLastHour)")
                LabeledContent("Calls Placed, Last Hour", value: "\(state.callsLastHour)")
            }
        } header: {
            Text("Security")
        } footer: {
            Text("Without Allow SIP from Anywhere, only the SCR01's Wi‑Fi reaches SIP. With allowed sources, only those addresses do. Short codes, service codes and premium-rate numbers are always refused.")
        }
        .confirmationDialog("Allow SIP from Anywhere?", isPresented: $confirmsAnywhere, titleVisibility: .visible) {
            Button("Allow from Anywhere", role: .destructive) {
                Task { await model.save { $0.allowAnywhere = true } }
            }
            Button("Cancel", role: .cancel) {}
        } message: {
            Text("SIP also answers on the SCR01's mobile network address. Anyone who finds it can try passwords and, with the right one, make calls on your SIM's account. Add allowed sources to limit who can reach it.")
        }
    }

    private func addSource() {
        let text = newSource
        Task {
            if await model.addAllowedSource(text) { newSource = "" }
        }
    }

    // MARK: Codecs

    private var codecSection: some View {
        Section {
            #if os(iOS)
            NavigationLink {
                SIPCodecOrderScreen(model: model)
            } label: {
                LabeledContent("Order", value: model.codecOrder.map(SIPCodecs.title).joined(separator: ", "))
            }
            #else
            ForEach(Array(model.codecOrder.enumerated()), id: \.element) { index, codec in
                HStack {
                    SIPCodecRow(codec: codec, available: available(codec))
                    Spacer()
                    Button("Move Up", systemImage: "chevron.up") {
                        Task { await model.moveCodec(at: index, by: -1) }
                    }
                    .disabled(index == 0 || model.isSaving)
                    Button("Move Down", systemImage: "chevron.down") {
                        Task { await model.moveCodec(at: index, by: 1) }
                    }
                    .disabled(index == model.codecOrder.count - 1 || model.isSaving)
                }
                .labelStyle(.iconOnly)
                .buttonStyle(.borderless)
            }
            if model.codecOrder != SIPCodecs.defaultOrder {
                HStack {
                    Spacer()
                    Button("Reset Order") { Task { await model.setCodecOrder(SIPCodecs.defaultOrder) } }
                        .disabled(model.isSaving)
                }
            }
            #endif
        } header: {
            Text("Codecs")
        } footer: {
            Text("Offered and accepted in this order. AMR-WB is the call's own HD Voice codec and passes through unchanged; the others are transcoded.")
        }
    }

    private func available(_ codec: Scr01_V1_SipCodec) -> Bool {
        guard let state else { return true }
        return state.availableCodecs.isEmpty || state.availableCodecs.contains(codec)
    }

    // MARK: Devices and call

    private var devicesSection: some View {
        Section {
            if let registrations = state?.registrations, !registrations.isEmpty {
                ForEach(registrations, id: \.id) { registration in
                    HStack(alignment: .firstTextBaseline) {
                        VStack(alignment: .leading, spacing: 2) {
                            Text(registration.userAgent.isEmpty ? String(localized: "Softphone") : registration.userAgent)
                            HStack(spacing: 6) {
                                Text(registration.transport == .tcp ? "TCP" : "UDP")
                                if registration.remote {
                                    Text("Not on Wi‑Fi")
                                        .foregroundStyle(SCRTheme.warning)
                                }
                                if registration.expiresMs > 0 {
                                    Text("Expires \(Date(timeIntervalSince1970: Double(registration.expiresMs) / 1000), style: .relative)")
                                }
                            }
                            .font(.caption)
                            .foregroundStyle(.secondary)
                        }
                        Spacer()
                        Button("Remove", role: .destructive) {
                            Task { await model.removeRegistration(registration.id) }
                        }
                        .controlSize(.small)
                    }
                }
            } else {
                Text("No softphones registered.")
                    .foregroundStyle(.secondary)
            }
        } header: {
            Text("Registered Devices")
        }
    }

    private func callSection(_ call: Scr01_V1_SipCall) -> some View {
        Section {
            LabeledContent("Direction") {
                Text(call.direction == .incoming ? "Incoming" : "Outgoing")
            }
            LabeledContent("Codec", value: SIPCodecs.title(call.codec))
            LabeledContent("Audio", value: call.passthrough ? String(localized: "Passed through") : String(localized: "Transcoded"))
            if !call.detail.isEmpty {
                Text(call.detail)
                    .font(.caption)
                    .foregroundStyle(.secondary)
            }
            if call.viaTrunk {
                LabeledContent("Through", value: String(localized: "PBX"))
            }
            if call.sinceMs > 0 {
                LabeledContent("Duration") {
                    Text(Date(timeIntervalSince1970: Double(call.sinceMs) / 1000), style: .timer)
                        .monospacedDigit()
                }
            }
        } header: {
            Text("Active SIP Call")
        }
    }
}

/// A codec, and whether this SCR01 can use it.
private struct SIPCodecRow: View {
    let codec: Scr01_V1_SipCodec
    let available: Bool

    var body: some View {
        VStack(alignment: .leading, spacing: 2) {
            Text(SIPCodecs.title(codec))
                .foregroundStyle(available ? .primary : .secondary)
            Text(available ? SIPCodecs.detail(codec) : String(localized: "Not available on this SCR01"))
                .font(.caption)
                .foregroundStyle(.secondary)
        }
    }
}

#if os(iOS)
/// The codec order, dragged into place.
private struct SIPCodecOrderScreen: View {
    let model: SIPSettingsModel

    var body: some View {
        List {
            Section {
                ForEach(model.codecOrder, id: \.self) { codec in
                    SIPCodecRow(codec: codec, available: available(codec))
                }
                .onMove { from, to in
                    var order = model.codecOrder
                    order.move(fromOffsets: from, toOffset: to)
                    Task { await model.setCodecOrder(order) }
                }
            } footer: {
                Text("Offered and accepted from the top. AMR-WB passes through unchanged; the others are transcoded.")
            }
            if model.codecOrder != SIPCodecs.defaultOrder {
                Button("Reset Order") { Task { await model.setCodecOrder(SIPCodecs.defaultOrder) } }
            }
        }
        .environment(\.editMode, .constant(.active))
        .disabled(model.isSaving)
        .navigationTitle("Codecs")
    }

    private func available(_ codec: Scr01_V1_SipCodec) -> Bool {
        guard let codecs = model.state?.availableCodecs, !codecs.isEmpty else { return true }
        return codecs.contains(codec)
    }
}
#endif

/// A password field that can show what was typed.
private struct PasswordField: View {
    let title: LocalizedStringKey
    @Binding var text: String
    @Binding var reveals: Bool
    let prompt: LocalizedStringKey

    var body: some View {
        HStack {
            Group {
                if reveals {
                    TextField(title, text: $text, prompt: Text(prompt))
                        .monospaced()
                        .textSelection(.enabled)
                } else {
                    SecureField(title, text: $text, prompt: Text(prompt))
                }
            }
            .autocorrectionDisabled()
            #if os(iOS)
            .textInputAutocapitalization(.never)
            #endif
            .textContentType(.password)
            if !text.isEmpty {
                Button(reveals ? "Hide Password" : "Show Password", systemImage: reveals ? "eye.slash" : "eye") {
                    reveals.toggle()
                }
                .labelStyle(.iconOnly)
                .buttonStyle(.borderless)
            }
        }
    }
}
