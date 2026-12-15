import SwiftUI

/// Where the dashboard and settings open the setup assistant; exists in every build.
enum SetupStep: Hashable { case welcome, companion, wireless }

/// Opens the shell: a window on the Mac, a pushed screen on iOS.
struct OpenTerminalButton: View {
    @Environment(ADBMonitor.self) private var adb
    #if os(macOS)
    @Environment(\.openWindow) private var openWindow
    #endif

    var body: some View {
        let root = adb.tier.hasRootShell
        #if os(macOS)
        Button(root ? "Open Root Shell…" : "Open Shell…", systemImage: "terminal") {
            openWindow(id: "terminal")
        }
        #else
        NavigationLink {
            TerminalScreen()
        } label: {
            Label(root ? "Root Shell" : "Shell", systemImage: "terminal")
        }
        #endif
    }
}

/// Opens the SCR01's screen: scrcpy over ADB, in the disk image build.
struct MirrorScreenButton: View {
    @Environment(ADBMonitor.self) private var adb
    @State private var error: String?

    var body: some View {
        #if os(macOS) && ADB_SUPPORT
        Button("Screen…", systemImage: "rectangle.on.rectangle") {
            error = adb.mirrorScreen()
        }
        .help(adb.scrcpyPath == nil ? "Needs scrcpy: brew install scrcpy" : "Show and control the SCR01's screen")
        .popover(isPresented: Binding(get: { error != nil }, set: { if !$0 { error = nil } })) {
            Text(error ?? "")
                .textSelection(.enabled)
                .padding()
        }
        #endif
    }
}

/// The tier, what it opens, and what to do next.
struct AccessSection: View {
    @Environment(ADBMonitor.self) private var adb
    /// Opens the setup assistant; nil in builds without ADB.
    var setUp: ((SetupStep) -> Void)?

    var body: some View {
        let tier = adb.tier
        Section {
            LabeledContent("Access") {
                Label(tier.title, systemImage: tier.symbol)
            }
            Text(tier.detail)
                .font(.callout)
                .foregroundStyle(.secondary)
            Grid(alignment: .leading, verticalSpacing: 6) {
                feature("Signal, usage, battery, devices", open: true)
                feature("Radio details and messages", open: tier.hasDeviceReadings)
                feature("Shell", open: tier.hasShell)
                feature("Root shell", open: tier.hasRootShell)
                feature("Screen control", open: tier.hasScreenControl)
                feature("iPhone and iPad", open: tier.worksOnIOS)
            }
            if tier.hasShell || tier.hasScreenControl {
                HStack {
                    Spacer()
                    if tier.hasScreenControl { MirrorScreenButton() }
                    if tier.hasShell { OpenTerminalButton() }
                }
            }
            ForEach(adb.suggestions, id: \.self) { suggestion in
                SuggestionRow(suggestion: suggestion, setUp: setUp)
            }
        } header: {
            Text("Access")
        }
    }

    private func feature(_ title: LocalizedStringKey, open: Bool) -> some View {
        GridRow {
            Image(systemName: open ? "checkmark.circle.fill" : "circle")
                .foregroundStyle(open ? SCRTheme.good : .secondary)
                .accessibilityLabel(open ? "Open" : "Not open")
            Text(title)
                .foregroundStyle(open ? .primary : .secondary)
        }
    }
}

/// A next step, with the button that takes it when there is one.
struct SuggestionRow: View {
    @Environment(ADBMonitor.self) private var adb
    let suggestion: AccessTier.Suggestion
    var setUp: ((SetupStep) -> Void)?

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            Label(suggestion.text, systemImage: "lightbulb")
                .font(.callout)
                .foregroundStyle(.secondary)
            if let action {
                HStack {
                    Spacer()
                    action
                }
            }
        }
    }

    private var action: AnyView? {
        switch suggestion {
        case .useWirelessADB:
            guard let setUp else { return nil }
            return AnyView(Button("Use Wi‑Fi…") { setUp(.wireless) })
        case .installCompanion:
            guard let setUp else { return nil }
            return AnyView(Button("Install Companion…") { setUp(.companion) }.buttonStyle(.borderedProminent))
        case .grantCompanionRoot:
            return AnyView(Button("Check Again") { adb.refreshNow() })
        case .updateCompanion:
            return AnyView(UpdateCompanionButton().buttonStyle(.borderedProminent))
        case .turnOnAutoStart, .restartToVerify:
            return nil
        }
    }
}

/// The companion: whether it answers, its boot check, the shell, and sign-in.
struct CompanionSettingsPane: View {
    @Environment(ADBMonitor.self) private var adb
    #if os(macOS) && ADB_SUPPORT
    @State private var setupStart: ADBSetupAssistant.Step?
    #endif

    var body: some View {
        Form {
            AccessSection(setUp: setUp)
            companionSection
            if adb.companionLogin != nil, let capabilities = adb.companionCapabilities, capabilities.callPolicy {
                CellularNetworkSection(available: capabilities.networkMode, unavailableDetail: capabilities.networkModeDetail)
                if adb.canCall {
                    CallPolicySection()
                }
            }
            if adb.companionLogin != nil, adb.companionCapabilities?.messaging == true {
                TextMessagesSection()
            }
            if adb.companionLogin != nil, adb.companionCapabilities?.sip == true {
                SIPSection()
            }
        }
        .formStyle(.grouped)
        #if os(macOS) && ADB_SUPPORT
        .sheet(item: $setupStart) { start in
            ADBSetupAssistant(start: start)
                .environment(adb)
        }
        #endif
        #if os(iOS)
        .navigationTitle("Companion")
        #endif
    }

    private var setUp: ((SetupStep) -> Void)? {
        #if os(macOS) && ADB_SUPPORT
        return { step in
            setupStart = switch step {
            case .welcome: .welcome
            case .companion: .companion
            case .wireless: .wireless
            }
        }
        #else
        return nil
        #endif
    }

    private var companionSection: some View {
        return Section {
            if adb.connections.active == nil {
                LabeledContent("Status") {
                    Label("No connection", systemImage: "network.slash")
                }
                Text("Turn on Local Network or Remote Companion App in Settings › Connection.")
                    .font(.callout)
                    .foregroundStyle(.secondary)
            } else if adb.remoteLoginProblem == .notTrusted {
                LabeledContent("Status") {
                    Label("Certificate not trusted yet", systemImage: "checkmark.shield")
                }
                Text("Compare the companion's certificate with its screen in Settings › Connection, then trust it. Nothing is sent before that.")
                    .font(.callout)
                    .foregroundStyle(.secondary)
            } else if adb.companionLogin == nil {
                LabeledContent("Status") {
                    Label(adb.isRemote && adb.remoteCompanion == nil ? LocalizedStringKey("Needs the address") : LocalizedStringKey("Needs the admin password"), systemImage: "key")
                }
                Text(adb.isRemote
                     ? LocalizedStringKey("Set the companion's address and the SCR01's admin password in Settings › Connection. SCR01 Tray signs in to the companion with it.")
                     : LocalizedStringKey("Set the SCR01's admin password in Settings › Connection. SCR01 Tray signs in to the companion with it."))
                    .font(.callout)
                    .foregroundStyle(.secondary)
            } else if let capabilities = adb.companionCapabilities {
                LabeledContent("Status") {
                    Label("Signed in", systemImage: "checkmark.circle.fill")
                        .foregroundStyle(SCRTheme.good)
                }
                LabeledContent("Version", value: capabilities.version)
                LabeledContent("Root") {
                    HStack {
                        Text(capabilities.root ? "Granted" : "Not granted")
                        if capabilities.features.contains("root") {
                            if adb.isReprobingRoot {
                                ProgressView().controlSize(.small)
                            } else {
                                Button("Reprobe Root") { Task { await adb.reprobeRoot() } }
                                    .controlSize(.small)
                            }
                        }
                    }
                }
                LabeledContent("Calls") {
                    if capabilities.calls {
                        Text(capabilities.callsMissing.contains("READ_CALL_LOG") ? "On, without caller numbers" : "On")
                    } else {
                        Text("Off")
                    }
                }
                LabeledContent("Call Audio") {
                    if capabilities.callAudio {
                        Text("Ready")
                    } else {
                        Text(capabilities.root ? "Not ready" : "Needs root")
                    }
                }
                if !capabilities.callAudioDetail.isEmpty {
                    Text(capabilities.callAudioDetail)
                        .font(.caption)
                        .foregroundStyle(.secondary)
                        .textSelection(.enabled)
                }
                if !capabilities.callsMissing.isEmpty {
                    Text("The companion lacks \(capabilities.callsMissing.joined(separator: ", ")). Installing it over ADB grants these; so does root.")
                        .font(.caption)
                        .foregroundStyle(.secondary)
                        .textSelection(.enabled)
                }
                if !capabilities.root, !capabilities.rootDetail.isEmpty {
                    Text("What su answered: \(capabilities.rootDetail)")
                        .font(.caption)
                        .foregroundStyle(.secondary)
                        .textSelection(.enabled)
                }
                if let boot = adb.tier.boot {
                    LabeledContent("Start at Boot", value: boot.label)
                }
                LabeledContent("Remote Connections", value: capabilities.remoteAccess ? String(localized: "On") : String(localized: "Off"))
                HStack {
                    Spacer()
                    UpdateCompanionButton()
                }
            } else if adb.companionCertificateChanged {
                LabeledContent("Status") {
                    Label("Certificate changed", systemImage: "exclamationmark.shield.fill")
                        .foregroundStyle(SCRTheme.critical)
                }
                if adb.isRemote {
                    Text("The companion answering at this address is not the one SCR01 Tray met before. If you reinstalled it, compare its certificate and trust it again in Settings › Connection.")
                        .font(.callout)
                        .foregroundStyle(.secondary)
                } else {
                    Text("The companion answering at this address is not the one SCR01 Tray met before. If you reinstalled it, trust it again.")
                        .font(.callout)
                        .foregroundStyle(.secondary)
                    HStack {
                        Spacer()
                        Button("Trust Again") { adb.forgetCompanionCertificate() }
                    }
                }
            } else {
                LabeledContent("Status") {
                    Label("Not found", systemImage: "app.dashed")
                }
                if let error = adb.companionError {
                    Text(error)
                        .font(.caption)
                        .foregroundStyle(.secondary)
                        .textSelection(.enabled)
                }
                if adb.companionLogin != nil {
                    HStack {
                        if let retryAt = adb.companionRetryAt {
                            TimelineView(.periodic(from: .now, by: 1)) { context in
                                let seconds = max(0, Int(retryAt.timeIntervalSince(context.date).rounded(.up)))
                                Text(seconds > 0 ? "Trying again in \(seconds) s" : "Trying again…")
                                    .font(.caption)
                                    .foregroundStyle(.secondary)
                                    .monospacedDigit()
                            }
                        }
                        Spacer()
                        Button("Retry Now") { adb.retryCompanionNow(userAsked: true) }
                    }
                }
            }
        } header: {
            Text("Companion")
        } footer: {
            VStack(alignment: .leading, spacing: 4) {
                Text("An app on the SCR01 that serves radio details, messages and a shell over its Wi‑Fi, also while its screen is on. Every Mac, iPhone and iPad with the admin password can sign in; the companion app lists them and signs them out.")
                if adb.isRemote, let remote = adb.remoteCompanion {
                    Text("Connected over \(remote.host).")
                }
            }
        }
    }
}

/// The dashboard's card for the next step, when there is one.
struct SuggestionCard: View {
    @Environment(ADBMonitor.self) private var adb
    @AppStorage("dismissedSuggestions") private var dismissed = ""
    var setUp: ((SetupStep) -> Void)?

    var body: some View {
        if let suggestion = adb.suggestions.first(where: { !dismissed.split(separator: ",").contains(Substring(key($0))) }) {
            HStack(alignment: .top, spacing: 12) {
                Image(systemName: "lightbulb")
                    .font(.title3)
                    .foregroundStyle(SCRTheme.accent)
                    .frame(width: 24)
                SuggestionRow(suggestion: suggestion, setUp: setUp)
                Button("Not Now") {
                    dismissed = (dismissed.isEmpty ? "" : dismissed + ",") + key(suggestion)
                }
                .controlSize(.small)
            }
            .padding(14)
            .background(.fill.quinary, in: RoundedRectangle(cornerRadius: 14, style: .continuous))
        }
    }

    private func key(_ suggestion: AccessTier.Suggestion) -> String { String(describing: suggestion) }
}

/// Opens the update sheet.
struct UpdateCompanionButton: View {
    @Environment(ADBMonitor.self) private var adb
    @State private var showsUpdate = false

    var body: some View {
        Button("Update Companion…") { showsUpdate = true }
            .disabled(!adb.canUpdateCompanion)
            .sheet(isPresented: $showsUpdate) {
                CompanionUpdateSheet()
                    .environment(adb)
            }
    }
}

/// Where the update comes from, which version, then installing it.
struct CompanionUpdateSheet: View {
    @Environment(ADBMonitor.self) private var adb
    @Environment(\.dismiss) private var dismiss

    /// The first install (the setup assistant), not an update.
    var installing = false
    /// Told how it went, once it has.
    var finished: ((Result<ADBMonitor.UpdateOutcome, Core.Failure>) -> Void)?

    private enum Source: Hashable { case bundled, github }

    @State private var source: Source = ADBMonitor.bundledCompanion == nil ? .github : .bundled
    @State private var releases: [Scr01_V1_CompanionRelease]?
    @State private var releasesError: String?
    @State private var showsPrereleases = false
    @State private var selected: Scr01_V1_CompanionRelease?
    @State private var isInstalling = false
    @State private var outcome: Result<ADBMonitor.UpdateOutcome, Core.Failure>?

    var body: some View {
        NavigationStack {
            Form {
                if !installing {
                    Section {
                        LabeledContent("Installed", value: adb.companionVersion ?? String(localized: "Not running"))
                    }
                }

                Section {
                    Picker("Source", selection: $source) {
                        if let bundled = ADBMonitor.bundledCompanion {
                            Text("Bundled with SCR01 Tray (\(bundled.version))").tag(Source.bundled)
                        }
                        Text("GitHub").tag(Source.github)
                    }
                    .pickerStyle(.inline)
                    .labelsHidden()
                } header: {
                    Text("Source")
                }

                if source == .github {
                    githubSection
                }

                Section {
                    switch outcome {
                    case .success(.adb)?:
                        Label("Installed over ADB.", systemImage: "checkmark.circle.fill")
                            .foregroundStyle(SCRTheme.good)
                    case .success(.root)?:
                        Label("Installing with root. The companion restarts by itself.", systemImage: "checkmark.circle.fill")
                            .foregroundStyle(SCRTheme.good)
                    case .success(.installer)?:
                        Label("Confirm the installation on the SCR01's screen.", systemImage: "hand.tap")
                    case .failure(let error)?:
                        Text(error.description)
                            .foregroundStyle(SCRTheme.critical)
                            .textSelection(.enabled)
                    case nil:
                        Text(method)
                            .font(.callout)
                            .foregroundStyle(.secondary)
                    }
                }
            }
            .formStyle(.grouped)
            .navigationTitle(installing ? "Install Companion" : "Update Companion")
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button(outcome == nil ? "Cancel" : "Done") { dismiss() }
                }
                ToolbarItem(placement: .confirmationAction) {
                    if isInstalling {
                        ProgressView().controlSize(.small)
                    } else {
                        Button("Install", action: install)
                            .disabled(source == .github && selected == nil)
                    }
                }
            }
            .task(id: source) {
                if source == .github, releases == nil { await loadReleases() }
            }
        }
        #if os(macOS)
        .frame(minWidth: 460, minHeight: 480)
        #endif
    }

    private var visibleReleases: [Scr01_V1_CompanionRelease] {
        (releases ?? []).filter { showsPrereleases || !$0.prerelease }
    }

    @ViewBuilder
    private var githubSection: some View {
        Section {
            Toggle("Show pre-releases", isOn: $showsPrereleases)
            if let releasesError {
                Text(releasesError)
                    .foregroundStyle(SCRTheme.critical)
                Button("Try Again") { Task { await loadReleases() } }
            } else if releases == nil {
                ProgressView()
            } else if visibleReleases.isEmpty {
                Text("No releases with the companion yet.")
                    .foregroundStyle(.secondary)
            }
            ForEach(visibleReleases, id: \.self) { release in
                Button {
                    selected = release
                } label: {
                    ReleaseRow(release: release, installed: adb.companionVersion, selected: selected == release)
                }
                .buttonStyle(.plain)
            }
        } header: {
            Text("Releases on GitHub")
        }
    }

    /// How it will install, before it does.
    private var method: String {
        #if os(macOS) && ADB_SUPPORT
        if adb.device != nil {
            return String(localized: "Installs over ADB.")
        }
        #endif
        if adb.companionCapabilities?.root == true {
            return String(localized: "The companion installs it with root.")
        }
        return String(localized: "The SCR01 shows Android's installer: confirm there.")
    }

    private func loadReleases() async {
        releasesError = nil
        do {
            let list = try await Core.companionReleases()
            releases = list
            selected = selected ?? list.first { !$0.prerelease }
        } catch {
            releasesError = String(describing: error)
        }
    }

    private func install() {
        let chosen: ADBMonitor.UpdateSource
        switch source {
        case .bundled: chosen = .bundled
        case .github:
            guard let selected else { return }
            chosen = .release(selected)
        }
        isInstalling = true
        outcome = nil
        Task {
            let result = await adb.updateCompanion(from: chosen)
            outcome = result
            isInstalling = false
            finished?(result)
        }
    }
}

private struct ReleaseRow: View {
    let release: Scr01_V1_CompanionRelease
    let installed: String?
    let selected: Bool

    var body: some View {
        HStack(alignment: .firstTextBaseline, spacing: 10) {
            Image(systemName: selected ? "checkmark.circle.fill" : "circle")
                .foregroundStyle(selected ? SCRTheme.accent : .secondary)
            VStack(alignment: .leading, spacing: 3) {
                HStack(spacing: 6) {
                    Text(release.version)
                        .font(.headline)
                    if release.prerelease {
                        Text("Pre-release")
                            .font(.caption2.weight(.semibold))
                            .padding(.horizontal, 6)
                            .padding(.vertical, 1)
                            .background(SCRTheme.warning.opacity(0.2), in: Capsule())
                    }
                    if installed == release.version {
                        Text("Installed")
                            .font(.caption)
                            .foregroundStyle(.secondary)
                    } else if let installed, Core.isNewer(release.version, than: installed) {
                        Text("Newer")
                            .font(.caption)
                            .foregroundStyle(SCRTheme.good)
                    }
                }
                Text(Date(timeIntervalSince1970: Double(release.publishedMs) / 1000), style: .date)
                    .font(.caption)
                    .foregroundStyle(.secondary)
                if !release.notes.isEmpty {
                    Text(release.notes)
                        .font(.caption)
                        .foregroundStyle(.secondary)
                        .lineLimit(3)
                }
            }
            Spacer(minLength: 0)
        }
        .contentShape(Rectangle())
    }
}
