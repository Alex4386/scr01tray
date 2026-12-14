import SwiftUI
#if os(macOS)
import AppKit
#endif

/// The dashboard: tabs (a sidebar on the Mac and iPad, a tab bar on the iPhone), or
/// while nothing has been read, why not.
struct ContentView: View {
    @Environment(ConnectionStore.self) private var connections
    @Environment(DeviceStore.self) private var store
    @Environment(ADBMonitor.self) private var adb
    @SceneStorage("dashboardTab") private var selection: DashboardTab = .overview
    #if os(iOS)
    @Environment(\.horizontalSizeClass) private var horizontalSizeClass
    #endif
    #if os(macOS)
    @Environment(\.openSettings) private var openSettings
    #else
    @State private var showsSettings = false
    @State private var settingsPane: SettingsPane?
    #endif

    var body: some View {
        @Bindable var store = store

        Group {
            if let issue = store.issue, !store.hasReading {
                NavigationStack {
                    unavailable(issue)
                        .navigationTitle(store.status.displayName)
                        .dashboardToolbar()
                }
            } else if store.lastUpdated == nil {
                NavigationStack {
                    ProgressView(connectingText)
                        .frame(maxWidth: .infinity, maxHeight: .infinity)
                        .navigationTitle(store.status.displayName)
                        .dashboardToolbar()
                }
            } else {
                tabs
            }
        }
        #if os(iOS)
        // The SCR01's call over the dashboard (without CallKit, or once it is
        // connected); the Mac shows it as a banner.
        .safeAreaInset(edge: .top) {
            if let call = adb.call {
                CallCard(call: call)
                    .background(.regularMaterial, in: RoundedRectangle(cornerRadius: 20, style: .continuous))
                    .padding(.horizontal, 12)
                    .transition(.move(edge: .top).combined(with: .opacity))
            }
        }
        .animation(.snappy, value: adb.call)
        .sheet(isPresented: $showsSettings) {
            SettingsView(initialPane: settingsPane, done: { showsSettings = false })
                .environment(connections)
                .environment(store)
                .environment(adb)
                .environment(adb.messagesStore)
        }
        #endif
        .sheet(isPresented: $store.isSharingWiFi) {
            WiFiShareView()
                .environment(store)
        }
        .environment(\.openSettingsPane, OpenSettingsPaneAction(action: showSettings))
        .environment(\.selectDashboardTab, { selection = $0 })
        .onAppear { takeRequestedTab() }
        .onChange(of: DashboardRouter.shared.requested) { _, _ in takeRequestedTab() }
        #if os(macOS)
        .frame(minWidth: 780, minHeight: 560)
        #endif
        .onChange(of: showsMessages) { _, shown in
            if !shown, selection == .messages { selection = .overview }
        }
        .onChange(of: showsCalls) { _, shown in
            if !shown, selection == .calls { selection = .overview }
        }
        .onChange(of: showsDevicesTab, initial: true) { _, shown in
            if !shown, selection == .devices { selection = .overview }
        }
        .onAppear { store.setVisible(true, viewer: "dashboard") }
        .onDisappear { store.setVisible(false, viewer: "dashboard") }
        .task { store.start() }
    }

    /// "Connecting through Local Network…", or while router addresses are probed,
    /// "Looking for the SCR01…".
    private var connectingText: String {
        switch connections.phase {
        case .choosing:
            String(localized: "Looking for the SCR01…")
        case .connecting(let name):
            String(localized: "Connecting through \(name)…")
        default:
            if let active = connections.active {
                String(localized: "Connecting through \(active.name)…")
            } else {
                String(localized: "Looking for the SCR01…")
            }
        }
    }

    /// Messages: with ADB or the companion.
    private var showsMessages: Bool {
        adb.usesADB || adb.companionCapabilities != nil
    }

    /// Calls: when the companion can call.
    private var showsCalls: Bool { adb.canCall }

    /// Devices as a tab: not on an iPhone's tab bar (see tabs).
    private var showsDevicesTab: Bool {
        #if os(iOS)
        horizontalSizeClass != .compact
        #else
        true
        #endif
    }

    private var tabs: some View {
        TabView(selection: $selection) {
            Tab(DashboardTab.overview.title, systemImage: DashboardTab.overview.systemImage, value: .overview) {
                tabStack(.overview) { OverviewTab() }
            }
            Tab(DashboardTab.network.title, systemImage: DashboardTab.network.systemImage, value: .network) {
                tabStack(.network, onRefresh: { Task { await adb.refreshNetwork() } }) { NetworkTab() }
            }
            Tab(DashboardTab.usage.title, systemImage: DashboardTab.usage.systemImage, value: .usage) {
                tabStack(.usage) { UsageTab() }
            }
            // iPhone: a sixth tab would put Messages and Calls under More, with its own
            // navigation bar on top of theirs. Devices is reached from the Overview's
            // Devices tile there; sidebars (Mac, iPad) list it.
            if showsDevicesTab {
                Tab(DashboardTab.devices.title, systemImage: DashboardTab.devices.systemImage, value: .devices) {
                    tabStack(.devices) { DevicesTab() }
                }
            }
            if showsMessages {
                Tab(DashboardTab.messages.title, systemImage: DashboardTab.messages.systemImage, value: .messages) {
                    // Its own split view, title and toolbar.
                    MessagesTab()
                }
                .badge(adb.unreadCount)
            }
            if showsCalls {
                Tab(DashboardTab.calls.title, systemImage: DashboardTab.calls.systemImage, value: .calls) {
                    tabStack(.calls, onRefresh: { Task { await adb.loadRecentCalls() } }) { CallsTab() }
                }
            }
        }
        .tabViewStyle(.sidebarAdaptable)
    }

    private func tabStack<Content: View>(
        _ tab: DashboardTab, onRefresh: (() -> Void)? = nil, @ViewBuilder content: () -> Content
    ) -> some View {
        NavigationStack {
            content()
                .navigationTitle(tab.title)
                #if os(macOS)
                .navigationSubtitle(subtitle)
                #else
                .navigationBarTitleDisplayMode(.large)
                #endif
                .dashboardToolbar(onRefresh: onRefresh)
        }
    }

    /// The device and its carrier, under the Mac's title.
    private func takeRequestedTab() {
        guard let tab = DashboardRouter.shared.requested else { return }
        selection = tab
        DashboardRouter.shared.requested = nil
    }

    private var subtitle: String {
        let carrier = store.status.carrier
        return carrier.isEmpty ? store.status.displayName : "\(store.status.displayName) · \(carrier)"
    }

    private func unavailable(_ issue: DeviceIssue) -> some View {
        ContentUnavailableView {
            Label(issue.title, systemImage: issue.symbol)
        } description: {
            Text(issue.message)
        } actions: {
            if issue.opensSettings {
                Button("Open Settings") { showSettings(.connection) }
            }
            if issue == .disconnected {
                Button("Connect") {
                    connections.paused = false
                    store.retryNow(includeInfo: true)
                }
            } else if !issue.isConnectionIssue {
                Button("Try Again") { store.retryNow(includeInfo: true) }
            }
        }
    }

    private func showSettings(_ pane: SettingsPane?) {
        #if os(macOS)
        if let pane { SettingsView.select(pane) }
        AppDelegate.prepareForSettings()
        openSettings()
        AppDelegate.activateSettingsAfterOpen()
        #else
        settingsPane = pane
        showsSettings = true
        #endif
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

            // One row of icon buttons, as in Control Center: each names itself in its
            // tooltip and to VoiceOver.
            HStack(spacing: 8) {
                iconButton("Open Dashboard", systemImage: "macwindow") { openDashboard() }
                    .keyboardShortcut("o")
                if store.isRouter {
                    iconButton("Share Wi‑Fi…", systemImage: "qrcode") {
                        store.isSharingWiFi = true
                        openDashboard()
                    }
                }
                if adb.canCall {
                    iconButton("Calls", systemImage: "phone") {
                        DashboardRouter.shared.requested = .calls
                        openDashboard()
                    }
                }
                iconButton("Settings…", systemImage: "gearshape") { openSettingsWindow() }
                    .keyboardShortcut(",")
                Spacer(minLength: 0)
                iconButton("Quit SCR01 Tray", systemImage: "power") { NSApp.terminate(nil) }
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
                    Button("Open Settings…") {
                        SettingsView.select(.connection)
                        openSettingsWindow()
                    }
                        .controlSize(.small)
                        .padding(.top, 2)
                }
                if issue == .screenInUseADB, store.isRouter {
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

    private func iconButton(_ title: LocalizedStringKey, systemImage: String, action: @escaping () -> Void) -> some View {
        Button(action: action) {
            Label(title, systemImage: systemImage)
                .labelStyle(.iconOnly)
                .font(.system(size: 15, weight: .medium))
                .frame(width: 36, height: 36)
        }
        .iconButtonStyle()
        .buttonBorderShape(.circle)
        .help(title)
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
        if store.isRemote { return String(localized: "Synced \(time) via companion (remote)") }
        return store.readsFromCompanion
            ? String(localized: "Synced \(time) via companion")
            : String(localized: "Synced \(time) via web")
    }
}
#endif

private extension View {
    /// Liquid Glass buttons on macOS 26 and later, bordered ones on macOS 15.
    @ViewBuilder
    func iconButtonStyle() -> some View {
        if #available(macOS 26, iOS 26, *) {
            buttonStyle(.glass)
        } else {
            buttonStyle(.bordered)
        }
    }
}
