import SwiftUI
#if os(macOS)
import AppKit
#endif

struct ContentView: View {
    @Environment(DeviceStore.self) private var store
    @Environment(ADBMonitor.self) private var adb
    #if os(macOS)
    @Environment(\.openSettings) private var openSettings
    @Environment(\.openWindow) private var openDialWindow
    #else
    @State private var showsSettings = false
    @State private var showsDial = false
    #endif

    var body: some View {
        @Bindable var store = store

        NavigationStack {
            Group {
                if let issue = store.issue, !store.hasReading {
                    unavailable(issue)
                } else if store.lastUpdated == nil {
                    ProgressView("Connecting to SCR01…")
                        .frame(maxWidth: .infinity, maxHeight: .infinity)
                } else {
                    ScrollView {
                        DashboardContent(openSettings: showSettings)
                            .padding(20)
                    }
                }
            }
            #if os(iOS)
            // The SCR01's call over the dashboard; the Mac shows it as a banner.
            .safeAreaInset(edge: .top) {
                if let call = adb.call {
                    CallCard(call: call)
                        .background(.regularMaterial, in: RoundedRectangle(cornerRadius: 20, style: .continuous))
                        .padding(.horizontal, 12)
                        .transition(.move(edge: .top).combined(with: .opacity))
                }
            }
            .animation(.snappy, value: adb.call)
            .sheet(isPresented: $showsDial) {
                NavigationStack { DialView() }
                    .presentationDetents([.medium])
            }
            #endif
            .navigationTitle(store.status.displayName)
            #if os(macOS)
            .navigationSubtitle(store.status.carrier)
            #else
            .navigationBarTitleDisplayMode(.inline)
            .navigationDestination(isPresented: $showsSettings) {
                SettingsView()
            }
            #endif
            .toolbar {
                #if os(iOS)
                ToolbarItem(placement: .topBarLeading) {
                    Button {
                        showsSettings = true
                    } label: {
                        Label("Settings", systemImage: "gearshape")
                    }
                }
                #endif
                ToolbarItemGroup(placement: .primaryAction) {
                    if adb.tier.hasScreenControl {
                        MirrorScreenButton()
                    }
                    if adb.tier.hasShell {
                        OpenTerminalButton()
                            .help("Shell on the SCR01")
                    }
                    if adb.canCall {
                        Button {
                            #if os(macOS)
                            openDialWindow(id: "dial")
                            #else
                            showsDial = true
                            #endif
                        } label: {
                            Label("Call", systemImage: "phone")
                        }
                        .help("Call from the SCR01")
                    }
                    Button {
                        store.isSharingWiFi = true
                    } label: {
                        Label("Share Wi‑Fi", systemImage: "qrcode")
                    }
                    .help("Share Wi‑Fi")

                    Button {
                        store.retryNow(includeInfo: true)
                    } label: {
                        Label("Refresh", systemImage: "arrow.clockwise")
                    }
                    .help("Refresh")
                    .disabled(store.isLoading)
                }
            }
            .sheet(isPresented: $store.isSharingWiFi) {
                WiFiShareView()
                    .environment(store)
            }
        }
        #if os(macOS)
        .frame(minWidth: 700, minHeight: 540)
        #endif
        .onAppear { store.setVisible(true, viewer: "dashboard") }
        .onDisappear { store.setVisible(false, viewer: "dashboard") }
        .task { store.start() }
    }

    private func unavailable(_ issue: DeviceIssue) -> some View {
        ContentUnavailableView {
            Label(issue.title, systemImage: issue.symbol)
        } description: {
            Text(issue.message)
        } actions: {
            if issue.opensSettings {
                Button("Open Settings", action: showSettings)
            }
            Button("Try Again") { store.retryNow(includeInfo: true) }
        }
    }

    private func showSettings() {
        #if os(macOS)
        AppDelegate.prepareForSettings()
        openSettings()
        AppDelegate.activateSettingsAfterOpen()
        #else
        showsSettings = true
        #endif
    }
}

/// Everything the dashboard shows, in rows that wrap to one column when narrow.
private struct DashboardContent: View {
    @Environment(DeviceStore.self) private var store
    @Environment(ADBMonitor.self) private var adb
    @AppStorage("adbTipDismissed") private var adbTipDismissed = false
    #if ADB_SUPPORT
    @State private var setupStart: ADBSetupAssistant.Step?
    #endif
    var openSettings: () -> Void

    var body: some View {
        VStack(spacing: 16) {
            if let issue = store.issue {
                IssueBanner(issue: issue, action: openSettings, turnScreenOff: store.turnScreenOff)
            }
            if let asOf = store.detailsAsOf {
                Text(store.status.signalCurrent ? "Battery, SIM and devices as of \(asOf, format: .dateTime.hour().minute()). Signal and data usage are current." : "Battery, SIM and devices as of \(asOf, format: .dateTime.hour().minute()).")
                    .font(.caption)
                    .foregroundStyle(.secondary)
                    .frame(maxWidth: .infinity, alignment: .leading)
            }

            AdaptiveRow {
                signalCard
            } trailing: {
                usageCard
            }

            statTiles

            AdaptiveRow {
                ConnectedDevicesCard(status: store.status)
            } trailing: {
                DeviceInfoCard(status: store.status)
            }

            SuggestionCard(setUp: ADBMonitor.isSupported ? { openSetup($0) } : nil)

            if (ADBMonitor.isSupported && adb.isEnabled) || adb.companionCapabilities != nil {
                AdaptiveRow {
                    RadioDetailCard()
                } trailing: {
                    MessagesCard()
                }
            } else if ADBMonitor.isSupported, !adbTipDismissed {
                ADBTipCard(setUp: { openSetup(.welcome) }, dismiss: { adbTipDismissed = true })
            }

            Text(lastSyncedText)
                .font(.caption)
                .foregroundStyle(.secondary)
                .frame(maxWidth: .infinity, alignment: .trailing)
        }
        #if ADB_SUPPORT
        .sheet(item: $setupStart) { start in
            ADBSetupAssistant(start: start)
                .environment(adb)
        }
        #endif
    }

    /// Opens the setup assistant, at a step or from the start.
    private func openSetup(_ step: SetupStep) {
        #if ADB_SUPPORT
        setupStart = switch step {
        case .welcome: .welcome
        case .companion: .companion
        case .wireless: .wireless
        }
        #endif
    }

    private var signalCard: some View {
        Card("Signal", systemImage: "antenna.radiowaves.left.and.right") {
            if store.status.roaming == true {
                Text("Roaming")
            }
        } content: {
            VStack(spacing: 16) {
                SignalGauge(
                    progress: store.status.signalFraction,
                    technology: store.status.radioTechnology.menuBarLabel,
                    detail: store.status.signalBarsLabel
                )
                .frame(maxWidth: 280)
                .frame(maxWidth: .infinity)

                VStack(alignment: .leading, spacing: 6) {
                    Text("Last hour")
                        .font(.subheadline.weight(.semibold))
                    SignalHistoryChart(samples: store.signalHistory)
                }
            }
        }
    }

    private var usageCard: some View {
        Card("Data Usage", systemImage: "chart.bar.fill") {
            if store.status.communicationMode != .unspecified {
                Text(store.status.communicationMode.label)
            }
        } content: {
            VStack(alignment: .leading, spacing: 18) {
                UsageMeter(title: "This Month", period: store.status.monthlyUsage)
                Divider()
                UsageMeter(title: "3 Days", period: store.status.threeDayUsage, showsProjection: false)
                ThreeDayChart(period: store.status.threeDayUsage)
            }
        }
    }

    private var statTiles: some View {
        let status = store.status
        return LazyVGrid(columns: [GridItem(.adaptive(minimum: 150), spacing: 12)], spacing: 12) {
            batteryTile(status)
            StatTile(
                title: "Devices",
                value: status.devicesLabel,
                systemImage: "laptopcomputer.and.iphone"
            )
            if status.uptime != nil {
                StatTile(
                    title: "Uptime",
                    value: status.uptimeLabel,
                    systemImage: "clock"
                )
            } else {
                StatTile(
                    title: "Roaming",
                    value: roamingLabel(status.roaming),
                    systemImage: "globe",
                    detail: status.roamingCarrier.isEmpty ? nil : status.roamingCarrier
                )
            }
            StatTile(
                title: "SIM",
                value: simLabel(status.simInserted),
                systemImage: "simcard",
                tint: status.simInserted == false ? SCRTheme.critical : SCRTheme.good,
                detail: status.communicationMode == .unspecified ? nil : status.communicationMode.label
            )
        }
    }

    /// ADB's reading, when there is one, also says whether it charges and how warm it is.
    private func batteryTile(_ status: DeviceStatus) -> some View {
        let battery = adb.hasReadings ? adb.battery : nil
        let level = battery?.percent ?? status.battery
        var details: [String] = []
        if let battery {
            if !battery.chargeLabel.isEmpty { details.append(battery.chargeLabel) }
            if let temperature = battery.temperature {
                details.append(Measurement(value: temperature, unit: UnitTemperature.celsius)
                    .formatted(.measurement(width: .abbreviated, usage: .asProvided,
                                            numberFormatStyle: .number.precision(.fractionLength(1)))))
            }
        }
        let charging = battery?.charge == .charging || battery?.charge == .full
        return StatTile(
            title: "Battery",
            value: level.map { "\($0)%" } ?? "—",
            systemImage: charging ? "battery.100percent.bolt" : status.batterySymbol(for: level),
            tint: batteryTint(level),
            detail: details.isEmpty ? nil : details.joined(separator: " · ")
        )
    }

    private func roamingLabel(_ enabled: Bool?) -> String {
        switch enabled {
        case true: String(localized: "On")
        case false: String(localized: "Off")
        default: "—"
        }
    }

    private func simLabel(_ available: Bool?) -> String {
        switch available {
        case true: String(localized: "Ready")
        case false: String(localized: "Missing")
        default: "—"
        }
    }

    private func batteryTint(_ percent: Int?) -> Color {
        guard let percent else { return .secondary }
        if percent <= 10 { return SCRTheme.critical }
        if percent <= 20 { return SCRTheme.warning }
        return SCRTheme.good
    }

    private var lastSyncedText: String {
        guard let lastUpdated = store.lastUpdated else { return String(localized: "Last synced —") }
        let time = lastUpdated.formatted(date: .omitted, time: .standard)
        return store.readsFromCompanion
            ? String(localized: "Last synced \(time) via companion")
            : String(localized: "Last synced \(time) via web")
    }
}

/// Two cards side by side when there is room, else one above the other.
private struct AdaptiveRow<Leading: View, Trailing: View>: View {
    @ViewBuilder var leading: Leading
    @ViewBuilder var trailing: Trailing

    var body: some View {
        ViewThatFits(in: .horizontal) {
            HStack(alignment: .top, spacing: 16) {
                leading.frame(minWidth: 320)
                trailing.frame(minWidth: 320)
            }
            VStack(spacing: 16) {
                leading
                trailing
            }
        }
    }
}

#if os(macOS)
struct MenuBarStatusView: View {
    @Environment(DeviceStore.self) private var store
    @Environment(ADBMonitor.self) private var adb
    @Environment(\.openWindow) private var openWindow
    @Environment(\.openSettings) private var openSettings

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            header

            if let issue = store.issue {
                compactIssue(issue)
            }

            if adb.unreadCount > 0 {
                Button {
                    openDashboard()
                } label: {
                    Label("\(adb.unreadCount) unread messages", systemImage: "message.badge")
                        .frame(maxWidth: .infinity, alignment: .leading)
                }
                .buttonStyle(.borderless)
            }

            if store.status.monthlyUsage.available || store.status.threeDayUsage.available {
                VStack(alignment: .leading, spacing: 10) {
                    UsageMeter(title: "This Month", period: store.status.monthlyUsage, compact: true)
                    UsageMeter(title: "3 Days", period: store.status.threeDayUsage, showsProjection: false, compact: true)
                }
            }

            if store.status.detailed {
                HStack(spacing: 14) {
                    miniStat(store.status.batterySymbol, store.status.batteryLabel, "Battery")
                    miniStat("laptopcomputer.and.iphone", store.status.devicesLabel, "Devices")
                    miniStat("simcard", simValue, "SIM")
                }
                .font(.caption)
            }

            Divider()

            VStack(spacing: 6) {
                menuButton("Open Dashboard", systemImage: "macwindow") { openDashboard() }
                    .keyboardShortcut("o")
                menuButton("Share Wi‑Fi…", systemImage: "qrcode") {
                    store.isSharingWiFi = true
                    openDashboard()
                }
                if adb.canCall {
                    menuButton("Call…", systemImage: "phone") {
                        openWindow(id: "dial")
                        NSApp.activate()
                    }
                }
                menuButton("Settings…", systemImage: "gearshape") { openSettingsWindow() }
                    .keyboardShortcut(",")
                menuButton("Quit SCR01 Tray", systemImage: "power") { NSApp.terminate(nil) }
                    .keyboardShortcut("q")
            }
        }
        .padding(14)
        .frame(width: 300)
        .onAppear { store.setVisible(true, viewer: "menu") }
        .onDisappear { store.setVisible(false, viewer: "menu") }
        .onReceive(NotificationCenter.default.publisher(for: .openDashboardWindow)) { _ in
            openDashboard()
        }
    }

    private var header: some View {
        HStack(spacing: 12) {
            SignalGauge(
                progress: store.status.signalFraction,
                technology: store.status.radioTechnology.menuBarLabel,
                detail: store.status.signal.map { "\($0)%" } ?? "",
                lineWidth: 7,
                heroSize: 24
            )
            .frame(width: 96)

            VStack(alignment: .leading, spacing: 2) {
                Text(store.status.displayName)
                    .font(.headline)
                Text(store.status.carrier.isEmpty ? "—" : store.status.carrier)
                    .font(.subheadline)
                    .foregroundStyle(.secondary)
                    .lineLimit(1)
                Text(lastSyncedValue)
                    .font(.caption)
                    .foregroundStyle(.tertiary)
                    .monospacedDigit()
            }

            Spacer(minLength: 0)

            Button {
                store.retryNow(includeInfo: true)
            } label: {
                Label("Refresh", systemImage: "arrow.clockwise")
                    .labelStyle(.iconOnly)
            }
            .buttonStyle(.borderless)
            .disabled(store.isLoading)
        }
    }

    private func compactIssue(_ issue: DeviceIssue) -> some View {
        HStack(alignment: .top, spacing: 8) {
            Image(systemName: issue.symbol)
                .foregroundStyle(SCRTheme.color(for: issue.severity))
            VStack(alignment: .leading, spacing: 2) {
                Text(issue.title)
                    .font(.subheadline.weight(.semibold))
                Text(issue.message)
                    .font(.caption)
                    .foregroundStyle(.secondary)
                    .fixedSize(horizontal: false, vertical: true)
                if issue.opensSettings {
                    Button("Open Settings…") { openSettingsWindow() }
                        .controlSize(.small)
                        .padding(.top, 2)
                }
                if issue == .screenInUseADB {
                    Button("Turn Off Screen") { store.turnScreenOff() }
                        .controlSize(.small)
                        .padding(.top, 2)
                }
            }
        }
        .padding(10)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(
            SCRTheme.color(for: issue.severity).opacity(0.12),
            in: RoundedRectangle(cornerRadius: 10, style: .continuous)
        )
    }

    private func miniStat(_ symbol: String, _ value: String, _ name: LocalizedStringKey) -> some View {
        Label {
            Text(value).monospacedDigit()
        } icon: {
            Image(systemName: symbol)
                .foregroundStyle(.secondary)
        }
        .accessibilityLabel(Text(name))
        .accessibilityValue(Text(value))
    }

    private func menuButton(_ title: LocalizedStringKey, systemImage: String, action: @escaping () -> Void) -> some View {
        Button(action: action) {
            Label(title, systemImage: systemImage)
                .labelStyle(MenuRowLabelStyle())
                .frame(maxWidth: .infinity, alignment: .leading)
        }
        .controlSize(.large)
    }

    private func openDashboard() {
        if let window = AppDelegate.existingDashboardWindow() {
            AppDelegate.bringToFront(window)
            AppDelegate.shared?.updateDockVisibility()
            return
        }
        openWindow(id: "dashboard")
        AppDelegate.activateDashboardAfterOpen()
    }

    private func openSettingsWindow() {
        AppDelegate.prepareForSettings()
        DispatchQueue.main.async {
            openSettings()
            AppDelegate.activateSettingsAfterOpen()
        }
    }

    private var simValue: String {
        switch store.status.simInserted {
        case true: String(localized: "Ready")
        case false: String(localized: "Missing")
        default: "—"
        }
    }

    private var lastSyncedValue: String {
        guard let lastUpdated = store.lastUpdated else { return String(localized: "Not synced yet") }
        let time = lastUpdated.formatted(date: .omitted, time: .standard)
        return store.readsFromCompanion
            ? String(localized: "Synced \(time) via companion")
            : String(localized: "Synced \(time) via web")
    }
}
/// Icons in one fixed-width column, so the titles line up whatever each symbol's width.
private struct MenuRowLabelStyle: LabelStyle {
    func makeBody(configuration: Configuration) -> some View {
        HStack(spacing: 8) {
            configuration.icon
                .frame(width: 20, alignment: .center)
            configuration.title
        }
    }
}
#endif
