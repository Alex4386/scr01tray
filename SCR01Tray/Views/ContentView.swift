import SwiftUI
#if os(macOS)
import AppKit
#endif

struct ContentView: View {
    @Environment(DeviceStore.self) private var store

    var body: some View {
        #if os(macOS)
        macDashboard
        #else
        phoneDashboard
        #endif
    }

    private var macDashboard: some View {
        NavigationStack {
            VStack(alignment: .leading, spacing: 16) {
                if let errorMessage = store.errorMessage {
                    VStack(alignment: .leading, spacing: 8) {
                        Label(errorMessage, systemImage: "exclamationmark.triangle.fill")
                            .foregroundStyle(.orange)

                        if !store.isWiFiAllowed, store.wifiMonitor.currentSSID != nil {
                            Button("Allow This Network") {
                                store.addCurrentWiFiNetwork()
                                Task { await store.refresh() }
                            }
                            .buttonStyle(.bordered)
                        }
                    }
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(12)
                    .background(Color.orange.opacity(0.12), in: RoundedRectangle(cornerRadius: 12, style: .continuous))
                }

                HStack(alignment: .top, spacing: 16) {
                    signalCard(fillsHeight: true)
                    usagePanel
                }
                .frame(height: 320)

                Text(lastSyncedText)
                    .font(.caption)
                    .foregroundStyle(.secondary)
                    .frame(maxWidth: .infinity, alignment: .trailing)
            }
            .padding(20)
            .frame(width: 720)
            .fixedSize(horizontal: true, vertical: true)
            .background {
                LinearGradient(
                    colors: SCRTheme.canvas,
                    startPoint: .top,
                    endPoint: .bottom
                )
                .ignoresSafeArea()
            }
            .navigationTitle("SCR01")
            #if os(macOS)
            .navigationSubtitle(store.status.carrier.isEmpty ? " " : store.status.carrier)
            #endif
            .toolbar {
                ToolbarItem(placement: .primaryAction) {
                    Button {
                        Task { await store.refresh() }
                    } label: {
                        Image(systemName: "arrow.clockwise")
                    }
                    .disabled(store.isLoading)
                }
            }
            .overlay {
                if store.isLoading && store.lastUpdated == nil {
                    ProgressView()
                        .padding(18)
                        .background(.regularMaterial, in: RoundedRectangle(cornerRadius: 14, style: .continuous))
                }
            }
        }
        .task {
            store.start()
        }
    }

    private var phoneDashboard: some View {
        NavigationStack {
            ScrollView {
                VStack(alignment: .leading, spacing: 16) {
                    if let errorMessage = store.errorMessage {
                        errorBanner(errorMessage)
                    }

                    if !store.status.carrier.isEmpty {
                        Text(store.status.carrier)
                            .font(.subheadline)
                            .foregroundStyle(.secondary)
                    }

                    signalCard(fillsHeight: false)
                    phoneUsagePanel

                    Text(lastSyncedText)
                        .font(.caption)
                        .foregroundStyle(.secondary)
                        .frame(maxWidth: .infinity, alignment: .trailing)
                }
                .padding(16)
            }
            .background {
                LinearGradient(colors: SCRTheme.canvas, startPoint: .top, endPoint: .bottom)
                    .ignoresSafeArea()
            }
            .navigationTitle("SCR01")
            #if os(iOS)
            .navigationBarTitleDisplayMode(.inline)
            #endif
            .toolbar {
                #if os(iOS)
                ToolbarItem(placement: .topBarLeading) {
                    NavigationLink {
                        SettingsView()
                    } label: {
                        Image(systemName: "gearshape")
                    }
                }
                #endif
                ToolbarItem(placement: .primaryAction) {
                    Button {
                        Task { await store.refresh() }
                    } label: {
                        Image(systemName: "arrow.clockwise")
                    }
                    .disabled(store.isLoading)
                }
            }
            .overlay {
                if store.isLoading && store.lastUpdated == nil {
                    ProgressView()
                        .padding(18)
                        .background(.regularMaterial, in: RoundedRectangle(cornerRadius: 14, style: .continuous))
                }
            }
        }
        .task {
            store.start()
        }
    }

    private func errorBanner(_ errorMessage: String) -> some View {
        VStack(alignment: .leading, spacing: 8) {
            Label(errorMessage, systemImage: "exclamationmark.triangle.fill")
                .foregroundStyle(.orange)

            if !store.isWiFiAllowed, store.wifiMonitor.currentSSID != nil {
                Button("Allow This Network") {
                    store.addCurrentWiFiNetwork()
                    Task { await store.refresh() }
                }
                .buttonStyle(.bordered)
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .padding(12)
        .background(Color.orange.opacity(0.12), in: RoundedRectangle(cornerRadius: 12, style: .continuous))
    }

    private var phoneUsagePanel: some View {
        DashboardPanel(title: "Usage", fillsHeight: false) {
            ViewThatFits(in: .horizontal) {
                usageRings(diameter: 140, spacing: 28)
                usageRings(diameter: 120, spacing: 24)
                usageRings(diameter: 104, spacing: 16)
            }
            .frame(maxWidth: .infinity)
        }
    }

    private func usageRings(diameter: CGFloat, spacing: CGFloat) -> some View {
        HStack(alignment: .top, spacing: spacing) {
            UsageRing(title: "1 Month", period: store.status.monthlyUsage, diameter: diameter)
            UsageRing(title: "3 Days", period: store.status.threeDayUsage, diameter: diameter)
        }
    }

    private var lastSyncedText: String {
        if let lastUpdated = store.lastUpdated {
            return "Last synced \(lastUpdated.formatted(date: .abbreviated, time: .standard))"
        }
        return "Last synced —"
    }

    private func signalCard(fillsHeight: Bool) -> some View {
        DashboardPanel(title: "Signal", fillsHeight: fillsHeight) {
            VStack(spacing: 12) {
                SignalGauge(
                    progress: store.status.signalVariableValue,
                    rat: store.status.radioAccessTechnology.menuBarLabel,
                    detail: store.status.signalPercent.map { "\($0)%" } ?? store.status.signalBarsLabel
                )
                .frame(maxWidth: 220)

                HStack(spacing: 10) {
                    Image(systemName: "cellularbars", variableValue: store.menuBarSignalValue)
                        .font(.title2)
                        .symbolRenderingMode(.hierarchical)
                        .foregroundStyle(SCRTheme.signal)
                    Text(store.status.signalBarsLabel)
                        .font(.subheadline.weight(.semibold))
                        .monospacedDigit()
                }
            }
            .frame(maxWidth: .infinity, maxHeight: fillsHeight ? .infinity : nil)
        }
    }

    private var usagePanel: some View {
        DashboardPanel(title: "Usage") {
            GeometryReader { geo in
                let gap: CGFloat = 36
                let diameter = max(88, floor((geo.size.width - gap) / 2))
                HStack(alignment: .top, spacing: gap) {
                    UsageRing(title: "1 Month", period: store.status.monthlyUsage, diameter: diameter)
                    UsageRing(title: "3 Days", period: store.status.threeDayUsage, diameter: diameter)
                }
                .frame(width: geo.size.width, height: geo.size.height, alignment: .center)
            }
        }
    }
}

#if os(macOS)
struct MenuBarStatusView: View {
    @Environment(DeviceStore.self) private var store
    @Environment(\.openWindow) private var openWindow
    @Environment(\.openSettings) private var openSettings

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            HStack(spacing: 8) {
                Image(systemName: "cellularbars", variableValue: store.menuBarSignalValue)
                    .font(.title2)
                    .symbolRenderingMode(.hierarchical)
                    .foregroundStyle(SCRTheme.signal)

                Text(store.status.radioAccessTechnology.menuBarLabel)
                    .font(.title3.weight(.semibold))
                    .monospacedDigit()

                Spacer(minLength: 0)

                Button {
                    Task { await store.refresh() }
                } label: {
                    Image(systemName: "arrow.clockwise")
                }
                .buttonStyle(.borderless)
            }

            Grid(alignment: .leading, horizontalSpacing: 14, verticalSpacing: 5) {
                row("Network", store.status.carrier.isEmpty ? "—" : store.status.carrier)
                row("Signal", store.status.signalBarsLabel)
                row("1 Month", store.status.monthlyUsage.ratioLabel, warn: store.status.monthlyUsage.isOverLimit)
                row("3 Days", store.status.threeDayUsage.ratioLabel, warn: store.status.threeDayUsage.isOverLimit)
                row("Last synced", lastSyncedValue)
            }
            .font(.caption)

            if let errorMessage = store.errorMessage {
                Text(errorMessage)
                    .font(.caption2)
                    .foregroundStyle(.orange)
            }

            Divider()

            Button {
                openDashboard()
            } label: {
                Label("Open Window", systemImage: "macwindow")
                    .frame(maxWidth: .infinity)
            }
            .keyboardShortcut("o")

            Button {
                openSettingsWindow()
            } label: {
                Label("Settings…", systemImage: "gearshape")
                    .frame(maxWidth: .infinity)
            }
        }
        .padding(12)
        .frame(width: 260)
        .task {
            store.start()
        }
        .onReceive(NotificationCenter.default.publisher(for: .openDashboardWindow)) { _ in
            openDashboard()
        }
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

    private var lastSyncedValue: String {
        store.lastUpdated?.formatted(date: .omitted, time: .standard) ?? "—"
    }

    @ViewBuilder
    private func row(_ title: String, _ value: String, warn: Bool = false) -> some View {
        GridRow {
            Text(title)
                .foregroundStyle(.secondary)
            Text(value)
                .foregroundStyle(warn ? .red : .primary)
                .monospacedDigit()
                .textSelection(.enabled)
        }
    }
}
#endif
