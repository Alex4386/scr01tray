import SwiftUI

/// The SCR01's network mode and what the radio is on now, set through the companion
/// with root.
struct CellularNetworkSection: View {
    @Environment(ADBMonitor.self) private var adb
    /// Whether the companion can set the mode at all (Capabilities.network_mode).
    var available: Bool
    /// Why not, when it can't.
    var unavailableDetail: String

    @State private var confirmsNROnly = false
    @State private var isSaving = false
    @State private var error: String?

    var body: some View {
        Section {
            LabeledContent("Now") {
                if let network = adb.network {
                    Text(nowLabel(network))
                } else if let error = adb.callSettingsError {
                    Text(error)
                        .foregroundStyle(.secondary)
                } else {
                    ProgressView().controlSize(.small)
                }
            }
            if let network = adb.network {
                picker(network)
                switch network.hold {
                case .lteForCall:
                    Label("Held on LTE for a call", systemImage: "pause.circle")
                        .foregroundStyle(.secondary)
                case .nrNudge:
                    Label("Returning to 5G SA", systemImage: "arrow.uturn.backward.circle")
                        .foregroundStyle(.secondary)
                default:
                    EmptyView()
                }
            }
            if let error {
                Text(error)
                    .font(.caption)
                    .foregroundStyle(SCRTheme.critical)
                    .textSelection(.enabled)
            }
        } header: {
            Text("Cellular Network")
        } footer: {
            Text(footer)
        }
        .confirmationDialog("Use 5G Only?", isPresented: $confirmsNROnly, titleVisibility: .visible) {
            Button("Use 5G Only", role: .destructive) { save(.nrOnly, confirm: true) }
            Button("Cancel", role: .cancel) {}
        } message: {
            Text("On 5G only, the SCR01 can't fall back to LTE, so calls can fail.")
        }
        .task { await adb.refreshNetwork() }
    }

    private func picker(_ network: Scr01_V1_CellularNetwork) -> some View {
        Picker("Network", selection: Binding(get: { network.mode }, set: { choose($0) })) {
            Text("5G and LTE (Recommended)").tag(Scr01_V1_NetworkMode.nrLte)
            Text("LTE Only").tag(Scr01_V1_NetworkMode.lteOnly)
            Text("5G Only").tag(Scr01_V1_NetworkMode.nrOnly)
            switch network.mode {
            case .other:
                Text("Other (mode \(network.hasRilMode ? String(network.rilMode) : "?"))").tag(Scr01_V1_NetworkMode.other)
            case .unspecified:
                Text("Unknown").tag(Scr01_V1_NetworkMode.unspecified)
            default:
                EmptyView()
            }
        }
        .disabled(!available || !network.canSet || isSaving)
    }

    private func nowLabel(_ network: Scr01_V1_CellularNetwork) -> String {
        let access = network.access.label
        return network.imsRegistered ? "\(access) · VoLTE" : access
    }

    private var footer: String {
        if !available, !unavailableDetail.isEmpty { return unavailableDetail }
        if let detail = adb.network?.detail, !detail.isEmpty { return detail }
        return String(localized: "Saved on the SCR01. Changes take effect within seconds.")
    }

    private func choose(_ mode: Scr01_V1_NetworkMode) {
        guard mode != adb.network?.mode else { return }
        if mode == .nrOnly {
            confirmsNROnly = true
        } else {
            save(mode, confirm: false)
        }
    }

    private func save(_ mode: Scr01_V1_NetworkMode, confirm: Bool) {
        isSaving = true
        error = nil
        Task {
            error = await adb.setNetworkMode(mode, confirmNROnly: confirm)
            isSaving = false
        }
    }
}

/// What the companion does around calls: LTE for outgoing calls on 5G SA, back to 5G
/// SA afterwards, and answering by itself.
struct CallPolicySection: View {
    @Environment(ADBMonitor.self) private var adb
    #if os(iOS)
    @AppStorage(AlertPreferences.Key.callNotifications.rawValue) private var notifiesCalls = true
    #endif

    @State private var error: String?
    @State private var confirmsPhoneRestart = false

    private static let delays: [Int32] = [0, 1000, 3000, 5000, 10000]

    var body: some View {
        Group {
            policySection
            #if os(iOS)
            if PhoneCalls.isAvailable {
                CallPushSection()
            }
            #endif
        }
    }

    private var policySection: some View {
        Section {
            if let policy = adb.callPolicy {
                if servesVoLTESetup {
                    volteRows(policy)
                }
                Toggle(isOn: binding(\.lteForOutgoingCalls)) {
                    Text("Use LTE for Outgoing Calls")
                    Text("On 5G SA the SCR01 moves to LTE before dialing, as calls on 5G SA drop.")
                }
                Toggle("Return to 5G SA After a Call", isOn: binding(\.backToSaAfterCall))
                Toggle(isOn: binding(\.autoAnswer)) {
                    Text("Answer Automatically")
                    Text("Only while a Mac, iPhone or iPad that can play call audio is connected. That device starts its audio while the call rings.")
                }
                Picker("After", selection: binding(\.autoAnswerAfterMs)) {
                    ForEach(delayChoices(policy.autoAnswerAfterMs), id: \.self) { ms in
                        Text(delayLabel(ms)).tag(ms)
                    }
                }
                .disabled(!policy.autoAnswer)
            } else if let error = adb.callSettingsError {
                Text(error)
                    .font(.callout)
                    .foregroundStyle(.secondary)
            } else {
                ProgressView()
            }
            #if os(iOS)
            // CallKit rings where it is available: the notifications are its fallback.
            if !PhoneCalls.isAvailable {
                Toggle(isOn: $notifiesCalls) {
                    Text("Show Incoming Calls in Notifications")
                    Text("While SCR01 Tray is open or in a call. Answer or decline from the notification.")
                }
                .onChange(of: notifiesCalls) { _, on in
                    if on { Task { await CallNotifications.shared.requestAuthorizationIfNeeded() } }
                }
            }
            #endif
            if let error {
                Text(error)
                    .font(.caption)
                    .foregroundStyle(SCRTheme.critical)
                    .textSelection(.enabled)
            }
        } header: {
            Text("Calls")
        } footer: {
            if servesVoLTESetup {
                Text("VoLTE Calls sets up VoLTE on the SCR01 as root and keeps it applied. Turning it off stops keeping it; nothing is undone. Enable SMS still applies its own steps.")
            }
        }
        .confirmationDialog("Restart the Phone Service?", isPresented: $confirmsPhoneRestart, titleVisibility: .visible) {
            Button("Restart Phone Service", role: .destructive) { reregister(restartPhone: true) }
            Button("Cancel", role: .cancel) {}
        } message: {
            Text("The SCR01 can't make or take calls or texts for up to a minute.")
        }
        .task { await adb.refreshCallPolicy() }
    }

    /// Whether the companion serves VoLTE Calls and Re-register (Capabilities.ims_reregister).
    private var servesVoLTESetup: Bool { adb.companionCapabilities?.imsReregister == true }

    @ViewBuilder
    private func volteRows(_ policy: Scr01_V1_CallPolicy) -> some View {
        let isOn = !policy.hasVolteSetup || policy.volteSetup
        Toggle("VoLTE Calls", isOn: Binding(
            get: { isOn },
            set: { on in
                guard var changed = adb.callPolicy else { return }
                changed.volteSetup = on
                error = nil
                adb.clearIMSReregistration()
                Task { error = await adb.setCallPolicy(changed) }
            }
        ))
        LabeledContent("IMS") {
            VStack(alignment: .trailing, spacing: 2) {
                Text(imsLabel)
                if let detail = adb.companionCapabilities?.voiceSetupDetail, !detail.isEmpty,
                   adb.network?.imsRegistered != true {
                    Text(detail)
                        .font(.caption)
                        .foregroundStyle(.secondary)
                        .multilineTextAlignment(.trailing)
                }
            }
        }
        HStack {
            Button("Re-register") { reregister(restartPhone: false) }
                .disabled(!canReregister(isOn))
            if adb.isReregisteringIMS {
                ProgressView().controlSize(.small)
            }
        }
        if let reregistration = adb.imsReregistration {
            Text(reregistration.detail)
                .font(.caption)
                .foregroundStyle(reregistration.registered ? Color.secondary : SCRTheme.critical)
                .textSelection(.enabled)
            // Only once a Re-register restarted Samsung IMS and IMS still didn't register.
            if reregistration.canRestartPhone {
                Button("Restart Phone Service…") { confirmsPhoneRestart = true }
                    .disabled(!canReregister(isOn))
            }
        }
    }

    private var imsLabel: String {
        guard let network = adb.network, network.imsKnown || network.imsRegistered else {
            return String(localized: "Unknown")
        }
        guard network.imsRegistered else { return String(localized: "Not registered") }
        switch network.imsAccess {
        case .nrSa, .nrNsa:
            return String(localized: "Registered · 5G")
        case .lte, .lteCa:
            return String(localized: "Registered · LTE")
        default:
            return String(localized: "Registered")
        }
    }

    /// Re-register needs root, VoLTE Calls on and no call.
    private func canReregister(_ volteOn: Bool) -> Bool {
        volteOn && !adb.isReregisteringIMS && adb.call == nil && adb.companionCapabilities?.root == true
    }

    private func reregister(restartPhone: Bool) {
        error = nil
        Task { await adb.reregisterIMS(restartPhone: restartPhone) }
    }

    private func binding<Value>(_ keyPath: WritableKeyPath<Scr01_V1_CallPolicy, Value>) -> Binding<Value> {
        Binding(
            get: { (adb.callPolicy ?? Scr01_V1_CallPolicy())[keyPath: keyPath] },
            set: { value in
                guard var policy = adb.callPolicy else { return }
                policy[keyPath: keyPath] = value
                error = nil
                Task { error = await adb.setCallPolicy(policy) }
            }
        )
    }

    /// The usual choices, and the saved one when it is another.
    private func delayChoices(_ current: Int32) -> [Int32] {
        Self.delays.contains(current) ? Self.delays : (Self.delays + [current]).sorted()
    }

    private func delayLabel(_ ms: Int32) -> String {
        if ms == 0 { return String(localized: "Immediately") }
        let seconds = Double(ms) / 1000
        return String(localized: "\(seconds.formatted(.number.precision(.fractionLength(0...1)))) s")
    }
}

#if os(iOS)
/// "Ring When SCR01 Tray Is Closed": VoIP pushes through the push relay, so calls ring
/// through CallKit while the app is not running.
struct CallPushSection: View {
    @Environment(ADBMonitor.self) private var adb
    @State private var registration = CallPushRegistration.shared
    @State private var isSwitching = false

    var body: some View {
        Section {
            Toggle(isOn: Binding(get: { registration.isEnabled }, set: { on in
                isSwitching = true
                Task {
                    await registration.setEnabled(on)
                    isSwitching = false
                }
            })) {
                Text("Ring When SCR01 Tray Is Closed")
            }
            .disabled(isSwitching)
            if registration.isEnabled {
                LabeledContent("Status") {
                    Text(statusText)
                        .foregroundStyle(isFailure ? SCRTheme.critical : .secondary)
                        .textSelection(.enabled)
                }
                if registration.companionLacksCallAudio {
                    Label("Needs call audio on the SCR01", systemImage: "exclamationmark.triangle")
                        .foregroundStyle(.secondary)
                }
                LabeledContent("Push Relay", value: CallPushRegistration.relayHost)
            }
        } header: {
            Text("Ringing")
        } footer: {
            VStack(alignment: .leading, spacing: 4) {
                Text("Calls to the SCR01 ring here like phone calls. The alert goes through SCR01 Tray's push relay, which carries only a sealed copy of the call.")
                if !adb.isRemote {
                    Text("Rings only when this iPhone can reach the SCR01. Remote Companion App works anywhere.")
                }
            }
        }
    }

    private var isFailure: Bool {
        if case .failed = registration.status { return true }
        return false
    }

    private var statusText: String {
        switch registration.status {
        case .off:
            String(localized: "Off")
        case .waitingForToken:
            String(localized: "Waiting for iOS")
        case .waitingForCompanion:
            String(localized: "Waiting for the companion")
        case .syncing:
            String(localized: "Setting Up…")
        case .needsNewerCompanion:
            String(localized: "Needs a newer companion")
        case .on(let until):
            String(localized: "On until \(until.formatted(date: .abbreviated, time: .omitted))")
        case .failed(let text):
            text
        }
    }
}
#endif
