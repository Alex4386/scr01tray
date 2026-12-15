import SwiftUI

/// Settings › Companion: text messages through the companion, and Enable SMS (root),
/// which changes the SCR01 and so is off until turned on here or on its screen.
struct TextMessagesSection: View {
    @Environment(MessagesStore.self) private var store
    @State private var confirmsEnable = false
    @State private var isSaving = false
    @State private var error: String?

    var body: some View {
        smsSection
        if store.mms != nil {
            MultimediaMessagesSection()
        }
    }

    private var smsSection: some View {
        Section {
            Toggle("Enable SMS", isOn: Binding(get: { enabled }, set: { toggle($0) }))
                .disabled(isSaving || (state?.root != true && !enabled))
            LabeledContent("SMS App", value: smsApp)
            if let state {
                LabeledContent("SMS over IMS", value: state.smsOverIms ? String(localized: "On") : String(localized: "Off"))
            }
            if let state, state.setupRunning || !state.detail.isEmpty {
                HStack(spacing: 8) {
                    if state.setupRunning {
                        ProgressView().controlSize(.small)
                    }
                    Text(state.detail.isEmpty ? String(localized: "Setting up…") : state.detail)
                        .font(.caption)
                        .foregroundStyle(.secondary)
                        .textSelection(.enabled)
                }
            }
            if let error {
                Text(error)
                    .font(.caption)
                    .foregroundStyle(SCRTheme.critical)
                    .textSelection(.enabled)
            }
        } header: {
            Text("Text Messages")
        } footer: {
            if state?.root != true {
                Text("Needs root on the SCR01. Without root, use Set as Default SMS App on the companion's screen.")
            } else {
                Text("Without root, use Set as Default SMS App on the companion's screen.")
            }
        }
        .confirmationDialog("Enable SMS?", isPresented: $confirmsEnable, titleVisibility: .visible) {
            Button("Enable SMS") { save(true) }
            Button("Cancel", role: .cancel) {}
        } message: {
            Text("This turns on SMS on the SCR01, makes SCR01 Tray Companion its SMS app, and restarts its phone service once. Hotspot data pauses for about 20 seconds. Turn it off to undo.")
        }
        .task {
            await store.refreshState()
            // While the device steps run, follow them.
            while !Task.isCancelled, store.state?.setupRunning == true {
                try? await Task.sleep(for: .seconds(3))
                await store.refreshState()
            }
        }
    }

    private var state: MessagingState? { store.state }
    private var enabled: Bool { state?.settings.enabled == true }

    private var smsApp: String {
        guard let state else { return "—" }
        switch state.mode {
        case .companion: return String(localized: "Companion")
        case .otherApp: return state.defaultPackage.isEmpty ? String(localized: "Another app") : state.defaultPackage
        case .none: return String(localized: "None")
        case .unavailable: return String(localized: "Not available")
        default: return "—"
        }
    }

    private func toggle(_ on: Bool) {
        if on {
            confirmsEnable = true
        } else {
            save(false)
        }
    }

    private func save(_ on: Bool) {
        isSaving = true
        error = nil
        Task {
            error = await store.setEnabled(on)
            isSaving = false
            // The steps run in the background on the SCR01: follow them for a while.
            for _ in 0..<20 where !Task.isCancelled {
                try? await Task.sleep(for: .seconds(3))
                await store.refreshState()
                if store.state?.setupRunning != true { break }
            }
            await store.reload()
        }
    }
}

/// Settings › Companion: MMS. Set Up MMS APN (root) changes the SCR01's APN, so it is
/// off until turned on here or on its screen, and undone when turned off (or when Enable
/// SMS is turned off).
struct MultimediaMessagesSection: View {
    @Environment(MessagesStore.self) private var store
    @State private var confirmsAPN = false
    @State private var isSaving = false
    @State private var error: String?
    @State private var userAgent = ""
    @State private var uaProfURL = ""

    private var state: MessagingState? { store.state }
    private var settings: Scr01_V1_MessagingSettings { state?.settings ?? .init() }
    private var mms: Scr01_V1_MmsState { store.mms ?? .init() }

    var body: some View {
        Section {
            LabeledContent("MMS", value: mms.available ? String(localized: "Ready") : String(localized: "Not available"))
            if !mms.detail.isEmpty {
                Text(mms.detail)
                    .font(.caption)
                    .foregroundStyle(.secondary)
                    .textSelection(.enabled)
            }
            Toggle("Set Up MMS APN", isOn: Binding(get: { settings.mmsApn }, set: { toggleAPN($0) }))
                .disabled(isSaving || (!settings.mmsApn && (state?.root != true || !settings.enabled)))
            if settings.mmsApn || mms.apnReady || mms.apnSetupRunning {
                HStack(spacing: 8) {
                    if mms.apnSetupRunning {
                        ProgressView().controlSize(.small)
                    }
                    LabeledContent("MMS APN", value: apnText)
                }
            }
            Toggle("Download MMS Automatically", isOn: Binding(
                get: { !settings.mmsManualDownload },
                set: { on in save { $0.mmsManualDownload = !on } }
            ))
            .disabled(isSaving)
            if mms.maxMessageBytes > 0 {
                LabeledContent(
                    "Size Limit",
                    value: ByteCountFormatter.string(fromByteCount: mms.maxMessageBytes, countStyle: .file)
                )
            }
            DisclosureGroup("Advanced") {
                TextField("MMS User Agent", text: $userAgent, prompt: Text("Android's"))
                    .autocorrectionDisabled()
                    .onSubmit(saveAdvanced)
                TextField("UAProf URL", text: $uaProfURL, prompt: Text("Android's"))
                    .autocorrectionDisabled()
                    #if os(iOS)
                    .textInputAutocapitalization(.never)
                    .keyboardType(.URL)
                    #endif
                    .onSubmit(saveAdvanced)
                if advancedChanged {
                    Button("Save", action: saveAdvanced)
                        .disabled(isSaving)
                }
            }
            if let error {
                Text(error)
                    .font(.caption)
                    .foregroundStyle(SCRTheme.critical)
                    .textSelection(.enabled)
            }
        } header: {
            Text("Multimedia Messages")
        } footer: {
            Text("Set Up MMS APN adds MMS to LG U+'s APN on the SCR01 and needs root and Enable SMS. Changing the APN may interrupt the SCR01's internet for a few seconds. Leave the user agent fields empty unless your carrier refuses MMS.")
        }
        .confirmationDialog("Set Up MMS APN?", isPresented: $confirmsAPN, titleVisibility: .visible) {
            Button("Set Up MMS APN") { save { $0.mmsApn = true } }
            Button("Cancel", role: .cancel) {}
        } message: {
            Text("This changes the SCR01's LG U+ APN so it can send and receive MMS. The SCR01's internet may stop for a few seconds. Turn it off to put the APN back as it was.")
        }
        .onAppear(perform: loadAdvanced)
        .onChange(of: settings) { _, _ in loadAdvanced() }
    }

    private var apnText: String {
        if mms.apnSetupRunning { return String(localized: "Setting up…") }
        return mms.apnReady ? String(localized: "Ready") : String(localized: "Not set up")
    }

    private var advancedChanged: Bool {
        userAgent != settings.mmsUserAgent || uaProfURL != settings.mmsUaprofURL
    }

    private func loadAdvanced() {
        userAgent = settings.mmsUserAgent
        uaProfURL = settings.mmsUaprofURL
    }

    private func toggleAPN(_ on: Bool) {
        if on {
            confirmsAPN = true
        } else {
            save { $0.mmsApn = false }
        }
    }

    private func saveAdvanced() {
        guard advancedChanged else { return }
        let agent = userAgent.trimmingCharacters(in: .whitespacesAndNewlines)
        let profile = uaProfURL.trimmingCharacters(in: .whitespacesAndNewlines)
        save {
            $0.mmsUserAgent = agent
            $0.mmsUaprofURL = profile
        }
    }

    private func save(_ change: @escaping (inout Scr01_V1_MessagingSettings) -> Void) {
        isSaving = true
        error = nil
        Task {
            error = await store.save(change)
            isSaving = false
            // The APN step runs in the background on the SCR01: follow it for a while.
            for _ in 0..<20 where !Task.isCancelled {
                try? await Task.sleep(for: .seconds(3))
                await store.refreshState()
                if store.state?.setupRunning != true, store.mms?.apnSetupRunning != true { break }
            }
        }
    }
}
