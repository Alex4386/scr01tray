import SwiftUI

/// Settings › Companion: text messages through the companion, and Enable SMS (root),
/// which changes the SCR01 and so is off until turned on here or on its screen.
struct TextMessagesSection: View {
    @Environment(MessagesStore.self) private var store
    @State private var confirmsEnable = false
    @State private var isSaving = false
    @State private var error: String?

    var body: some View {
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
