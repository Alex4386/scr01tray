import SwiftUI

// The dashboard's tabs, and what every tab shares: the toolbar and the way to Settings.

/// A tab another part of the app asks the dashboard to show (the menu bar's Call
/// button): the dashboard takes it when its window appears or, if open, at once.
@MainActor @Observable
final class DashboardRouter {
    static let shared = DashboardRouter()
    var requested: DashboardTab?
}

/// A tab of the dashboard: a sidebar on the Mac and iPad, a tab bar on the iPhone.
enum DashboardTab: String, Hashable, CaseIterable {
    case overview, network, usage, devices, messages, calls

    var title: LocalizedStringKey {
        switch self {
        case .overview: "Overview"
        case .network: "Network"
        case .usage: "Usage"
        case .devices: "Devices"
        case .messages: "Messages"
        case .calls: "Calls"
        }
    }

    var systemImage: String {
        switch self {
        case .overview: "gauge.with.dots.needle.33percent"
        case .network: "antenna.radiowaves.left.and.right"
        case .usage: "chart.bar.fill"
        case .devices: "laptopcomputer.and.iphone"
        case .messages: "message"
        case .calls: "phone"
        }
    }
}

// MARK: - Opening Settings

/// A pane of Settings, to open at.
enum SettingsPane: String, Hashable {
    case general, connection, companion, notifications, adb
}

/// Opens Settings: the Mac's Settings window at a pane, or the iOS settings sheet
/// (its list when the pane is nil).
struct OpenSettingsPaneAction {
    var action: @MainActor (SettingsPane?) -> Void

    @MainActor
    func callAsFunction(_ pane: SettingsPane? = nil) {
        action(pane)
    }
}

extension EnvironmentValues {
    @Entry var openSettingsPane = OpenSettingsPaneAction { _ in }
    /// Selects a dashboard tab; set by the dashboard.
    @Entry var selectDashboardTab: @MainActor (DashboardTab) -> Void = { _ in }
}

// MARK: - Toolbar

/// The toolbar every tab shows, and the unavailable and connecting screens too.
struct DashboardToolbar: ViewModifier {
    @Environment(DeviceStore.self) private var store
    @Environment(ADBMonitor.self) private var adb
    @Environment(\.openSettingsPane) private var openSettingsPane
    /// More to load on Refresh, for the tab shown.
    var onRefresh: (() -> Void)?

    func body(content: Content) -> some View {
        content.toolbar {
            #if os(iOS)
            ToolbarItem(placement: .topBarLeading) {
                Button {
                    openSettingsPane()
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
                #if os(macOS)
                if adb.canCall {
                    Button {
                        DashboardRouter.shared.requested = .calls
                    } label: {
                        Label("Calls", systemImage: "phone")
                    }
                    .help("Calls from the SCR01")
                }
                #endif
                if store.isRouter {
                    Button {
                        store.isSharingWiFi = true
                    } label: {
                        Label("Share Wi‑Fi", systemImage: "qrcode")
                    }
                    .help("Share Wi‑Fi")
                }
                Button {
                    store.retryNow(includeInfo: true)
                    onRefresh?()
                } label: {
                    Label("Refresh", systemImage: "arrow.clockwise")
                }
                .help("Refresh")
                .disabled(store.isLoading)
            }
        }
    }
}

extension View {
    func dashboardToolbar(onRefresh: (() -> Void)? = nil) -> some View {
        modifier(DashboardToolbar(onRefresh: onRefresh))
    }
}

// MARK: - Layout

/// A tab's scrolling column of cards.
struct TabScroll<Content: View>: View {
    @ViewBuilder var content: Content

    var body: some View {
        ScrollView {
            VStack(spacing: 16) {
                content
            }
            .padding(20)
            .frame(maxWidth: 1100)
            .frame(maxWidth: .infinity)
        }
    }
}

/// Two cards side by side when there is room, else one above the other.
struct AdaptiveRow<Leading: View, Trailing: View>: View {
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

/// A "Network ›" style link in a card's corner, to another tab.
private struct TabLink: View {
    @Environment(\.selectDashboardTab) private var select
    let tab: DashboardTab

    var body: some View {
        Button {
            select(tab)
        } label: {
            HStack(spacing: 2) {
                Text(tab.title)
                Image(systemName: "chevron.right")
                    .imageScale(.small)
            }
        }
        .buttonStyle(.borderless)
        .font(.subheadline)
    }
}

// MARK: - Overview

struct OverviewTab: View {
    @Environment(DeviceStore.self) private var store
    @Environment(ADBMonitor.self) private var adb
    @Environment(\.openSettingsPane) private var openSettingsPane
    @Environment(\.selectDashboardTab) private var select
    #if os(iOS)
    @Environment(\.horizontalSizeClass) private var sizeClass
    #endif
    @AppStorage("adbTipDismissed") private var adbTipDismissed = false
    #if ADB_SUPPORT
    @State private var setupStart: ADBSetupAssistant.Step?
    #endif

    var body: some View {
        TabScroll {
            if let issue = store.issue {
                IssueBanner(issue: issue, action: openConnectionSettings, turnScreenOff: turnScreenOff)
            }
            if let asOf = store.detailsAsOf {
                Text(store.status.signalCurrent ? "Battery, SIM and devices as of \(asOf, format: .dateTime.hour().minute()). Signal and data usage are current." : "Battery, SIM and devices as of \(asOf, format: .dateTime.hour().minute()).")
                    .font(.caption)
                    .foregroundStyle(.secondary)
                    .frame(maxWidth: .infinity, alignment: .leading)
            }

            statTiles

            AdaptiveRow {
                signalSummary
            } trailing: {
                usageSummary
            }

            SuggestionCard(setUp: setUp)

            if ADBMonitor.isSupported, store.isRouter, !adbTipDismissed, !adb.hasReadings {
                ADBTipCard(setUp: { openSetup(.welcome) }, dismiss: { adbTipDismissed = true })
            }

            Text(lastSyncedText)
                .font(.caption)
                .foregroundStyle(.secondary)
                .frame(maxWidth: .infinity, alignment: .trailing)
        }
        #if os(iOS)
        .navigationDestination(for: DashboardTab.self) { tab in
            if tab == .devices {
                DevicesTab()
                    .navigationTitle(tab.title)
            }
        }
        #endif
        #if ADB_SUPPORT
        .sheet(item: $setupStart) { start in
            ADBSetupAssistant(start: start)
                .environment(adb)
        }
        #endif
    }

    private func openConnectionSettings() {
        openSettingsPane(.connection)
    }

    /// Turn Off Screen: ADB only, so only with a router in use.
    private var turnScreenOff: (() -> Void)? {
        guard store.isRouter else { return nil }
        let store = store
        return { store.turnScreenOff() }
    }

    /// The setup assistant, in the disk image build with a router in use.
    private var setUp: ((SetupStep) -> Void)? {
        guard ADBMonitor.isSupported, store.isRouter else { return nil }
        return { openSetup($0) }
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

    private var signalSummary: some View {
        Card("Signal", systemImage: "antenna.radiowaves.left.and.right") {
            TabLink(tab: .network)
        } content: {
            HStack(spacing: 16) {
                SignalGauge(
                    progress: store.status.signalFraction,
                    technology: store.status.radioTechnology.menuBarLabel,
                    detail: store.status.signal.map { "\($0)%" } ?? "",
                    lineWidth: 8,
                    heroSize: 24
                )
                .frame(width: 110)
                VStack(alignment: .leading, spacing: 4) {
                    Text(store.status.carrier.isEmpty ? "—" : store.status.carrier)
                        .font(.headline)
                    Text(store.status.signalBarsLabel)
                        .foregroundStyle(.secondary)
                    if store.status.roaming == true {
                        Label("Roaming", systemImage: "globe")
                            .font(.subheadline)
                            .foregroundStyle(SCRTheme.warning)
                    }
                }
                Spacer(minLength: 0)
            }
        }
    }

    private var usageSummary: some View {
        Card("Data Usage", systemImage: "chart.bar.fill") {
            TabLink(tab: .usage)
        } content: {
            if store.status.monthlyUsage.available {
                UsageMeter(title: "This Month", period: store.status.monthlyUsage, compact: true)
            } else {
                Text("No usage reading yet.")
                    .foregroundStyle(.secondary)
            }
        }
    }

    private var statTiles: some View {
        let status = store.status
        return LazyVGrid(columns: [GridItem(.adaptive(minimum: 150), spacing: 12)], spacing: 12) {
            batteryTile(status)
            devicesTile(status)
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

    /// Opens the Devices tab; on the iPhone, where it is not in the tab bar, it is pushed.
    @ViewBuilder
    private func devicesTile(_ status: DeviceStatus) -> some View {
        let tile = StatTile(
            title: "Devices",
            value: status.devicesLabel,
            systemImage: "laptopcomputer.and.iphone"
        )
        #if os(iOS)
        if sizeClass == .compact {
            NavigationLink(value: DashboardTab.devices) { tile }
                .buttonStyle(.plain)
                .accessibilityHint("Shows the connected devices")
        } else {
            Button { select(.devices) } label: { tile }
                .buttonStyle(.plain)
                .accessibilityHint("Shows the connected devices")
        }
        #else
        Button { select(.devices) } label: { tile }
            .buttonStyle(.plain)
            .accessibilityHint("Shows the connected devices")
        #endif
    }

    /// ADB's or the companion's reading, when there is one, also says whether it
    /// charges and how warm it is.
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
        if store.isRemote {
            return String(localized: "Last synced \(time) via companion (remote)")
        }
        return store.readsFromCompanion
            ? String(localized: "Last synced \(time) via companion")
            : String(localized: "Last synced \(time) via web")
    }
}

// MARK: - Network

struct NetworkTab: View {
    @Environment(DeviceStore.self) private var store
    @Environment(ADBMonitor.self) private var adb

    var body: some View {
        TabScroll {
            AdaptiveRow {
                signalCard
            } trailing: {
                NetworkModeCard()
            }
            if adb.hasReadings {
                RadioDetailCard()
            } else {
                Text("Radio details need ADB or the companion.")
                    .font(.callout)
                    .foregroundStyle(.secondary)
                    .frame(maxWidth: .infinity, alignment: .leading)
            }
        }
        .task { await adb.refreshNetwork() }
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
                    SignalHistorySection()
                }
            }
        }
    }
}

/// The carrier, the network now, and the saved network mode. Settings › Companion
/// stays the only place that changes the mode.
struct NetworkModeCard: View {
    @Environment(DeviceStore.self) private var store
    @Environment(ADBMonitor.self) private var adb
    @Environment(\.openSettingsPane) private var openSettingsPane

    var body: some View {
        Card("Cellular Network", systemImage: "cellularbars") {
            if canChange {
                Button("Change…") { openSettingsPane(.companion) }
                    .buttonStyle(.borderless)
            }
        } content: {
            VStack(alignment: .leading, spacing: 10) {
                LabeledContent("Carrier", value: store.status.carrier.isEmpty ? "—" : store.status.carrier)
                LabeledContent("Network") {
                    Text(store.status.roaming == true
                         ? "\(store.status.radioTechnology.menuBarLabel) · \(String(localized: "Roaming"))"
                         : store.status.radioTechnology.menuBarLabel)
                }
                if adb.companionCapabilities?.callPolicy == true, let network = adb.network {
                    LabeledContent("Mode", value: network.mode.label)
                    LabeledContent("Now") {
                        Text(network.imsRegistered ? "\(network.access.label) · VoLTE" : network.access.label)
                    }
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
                } else if adb.companionCapabilities?.callPolicy != true {
                    Text("The network mode needs the companion.")
                        .font(.callout)
                        .foregroundStyle(.secondary)
                }
            }
        }
    }

    private var canChange: Bool {
        adb.companionCapabilities?.callPolicy == true && adb.companionCapabilities?.networkMode == true
    }
}

// MARK: - Usage

struct UsageTab: View {
    @Environment(DeviceStore.self) private var store

    var body: some View {
        TabScroll {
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
    }
}

// MARK: - Devices

struct DevicesTab: View {
    @Environment(DeviceStore.self) private var store

    var body: some View {
        TabScroll {
            AdaptiveRow {
                ConnectedDevicesCard(status: store.status)
            } trailing: {
                DeviceInfoCard(status: store.status)
            }
        }
    }
}

// MARK: - Calls

/// The Calls tab: recents and the keypad (Mac and iPad side by side, iPhone a list
/// with the keypad as a sheet).
struct CallsTab: View {
    #if os(iOS)
    @Environment(\.horizontalSizeClass) private var sizeClass
    #endif

    var body: some View {
        #if os(macOS)
        CallsView(layout: .split)
        #else
        CallsView(layout: sizeClass == .compact ? .stacked : .split)
        #endif
    }
}
