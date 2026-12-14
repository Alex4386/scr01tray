import Charts
import SwiftUI

// MARK: - Radio

/// RSRP, RSRQ and SINR for each radio, read over ADB. Each meter shows where the reading
/// falls against the usual good / fair / poor bands, with the band named next to it.
struct RadioDetailCard: View {
    @Environment(ADBMonitor.self) private var adb

    var body: some View {
        Card("Radio", systemImage: "cellularbars") {
            HStack(spacing: 8) {
                if let radio = adb.radio {
                    Text(summary(radio))
                }
                if adb.isLive {
                    Label("Live", systemImage: "dot.radiowaves.left.and.right")
                        .font(.caption.weight(.medium))
                        .foregroundStyle(.green)
                        .help("The companion sends each change as Android reports it.")
                }
            }
        } content: {
            if !adb.hasReadings {
                ADBStateRow(state: adb.state)
            } else if let radio = adb.radio, radio.hasNr || radio.hasLte {
                VStack(alignment: .leading, spacing: 18) {
                    if let nr = radio.nrCell {
                        CellMetricsView(title: "5G NR", cell: nr)
                    }
                    if let lte = radio.lteCell {
                        CellMetricsView(title: radio.hasNr ? "LTE anchor" : "LTE", cell: lte)
                    }
                    if !chips(radio).isEmpty {
                        HStack(spacing: 6) {
                            ForEach(chips(radio), id: \.self) { chip in
                                Text(chip)
                                    .font(.caption.weight(.medium))
                                    .padding(.horizontal, 8)
                                    .padding(.vertical, 3)
                                    .background(.fill.tertiary, in: Capsule())
                            }
                        }
                    }
                    Divider()
                    VStack(alignment: .leading, spacing: 6) {
                        Text("RSRP, last hour")
                            .font(.subheadline.weight(.semibold))
                        RadioHistorySection()
                    }
                }
            } else {
                Text("Waiting for the first reading…")
                    .foregroundStyle(.secondary)
            }
        }
    }

    private func summary(_ radio: RadioMetrics) -> String {
        var parts: [String] = []
        if radio.access != .unspecified {
            parts.append(radio.access.label)
        } else if radio.dataTechnology == "NR" {
            // An older companion, which doesn't say.
            parts.append("5G SA")
        } else if radio.nrState == "CONNECTED" {
            parts.append("5G NSA")
        } else if radio.hasLte {
            parts.append("LTE")
        }
        // LTE-A says it already.
        if radio.isCarrierAggregation == true, radio.access != .lteCa { parts.append("CA") }
        return parts.joined(separator: " · ")
    }

    private func chips(_ radio: RadioMetrics) -> [String] {
        var chips: [String] = []
        if !radio.bandwidthsMhz.isEmpty {
            let widths = radio.bandwidthsMhz.map { $0.formatted(.number.precision(.fractionLength(0...1))) }
            chips.append(String(localized: "\(widths.joined(separator: " + ")) MHz"))
        }
        if let channel = radio.channel {
            chips.append(String(localized: "Channel \(channel)"))
        }
        if let rssi = radio.lteCell?.rssiValue {
            chips.append("RSSI \(rssi) dBm")
        }
        return chips
    }
}

private struct CellMetricsView: View {
    var title: LocalizedStringKey
    var cell: CellMetrics

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            Text(title)
                .font(.subheadline.weight(.semibold))
            Grid(alignment: .leading, horizontalSpacing: 10, verticalSpacing: 8) {
                ForEach(SignalMetric.allCases, id: \.self) { metric in
                    if let value = metric.value(in: cell) {
                        MetricMeterRow(metric: metric, value: value)
                    }
                }
            }
        }
    }
}

private struct MetricMeterRow: View {
    var metric: SignalMetric
    var value: Int

    var body: some View {
        let quality = metric.quality(value)
        GridRow {
            Text(metric.name)
                .font(.caption.weight(.semibold))
                .foregroundStyle(.secondary)
                .help(metric.help)
            BandMeter(
                fraction: metric.fraction(value),
                fair: metric.fraction(of: metric.thresholds.fair),
                good: metric.fraction(of: metric.thresholds.good),
                tint: color(quality)
            )
            .frame(height: 8)
            .gridColumnAlignment(.leading)
            Text("\(value) \(metric.unit)")
                .font(.callout.weight(.semibold))
                .monospacedDigit()
                .gridColumnAlignment(.trailing)
            Label(quality.label, systemImage: quality.symbol)
                .labelStyle(StatusLabelStyle())
                .font(.caption)
                .foregroundStyle(color(quality))
        }
        .accessibilityElement(children: .ignore)
        .accessibilityLabel(Text(metric.name))
        .accessibilityValue(Text("\(value) \(metric.unit), \(quality.label)"))
    }

    private func color(_ quality: SignalQuality) -> Color {
        switch quality {
        case .good: SCRTheme.good
        case .fair: SCRTheme.warning
        case .poor: SCRTheme.critical
        }
    }
}

/// A track with ticks where fair and good begin, filled up to the reading.
private struct BandMeter: View {
    var fraction: Double
    var fair: Double
    var good: Double
    var tint: Color

    var body: some View {
        GeometryReader { proxy in
            let width = proxy.size.width
            ZStack(alignment: .leading) {
                Capsule().fill(SCRTheme.track)
                Capsule().fill(tint)
                    .frame(width: max(proxy.size.height, width * fraction))
                ForEach([fair, good], id: \.self) { mark in
                    Rectangle()
                        .fill(.background)
                        .frame(width: 2)
                        .offset(x: width * mark - 1)
                }
            }
        }
        .frame(minWidth: 80)
    }
}

/// RSRP over the last hour, with dashed lines where good and poor begin.
/// The RSRP chart, in a view of its own that reads only the chart's history: the live
/// readings (every second) don't run its body, only a new history point (every 5 s).
struct RadioHistorySection: View {
    @Environment(ADBMonitor.self) private var adb

    var body: some View {
        RadioHistoryChart(samples: adb.radioChart)
            .equatable()
    }
}

struct RadioHistoryChart: View, Equatable {
    var samples: [RadioSample]
    @State private var selectedDate: Date?

    nonisolated static func == (lhs: Self, rhs: Self) -> Bool {
        lhs.samples == rhs.samples
    }

    private let good = SignalMetric.rsrp.thresholds.good
    private let fair = SignalMetric.rsrp.thresholds.fair

    var body: some View {
        if samples.count < 2 {
            Text("The history fills in as readings arrive.")
                .font(.caption)
                .foregroundStyle(.secondary)
                .frame(maxWidth: .infinity, minHeight: 80)
        } else {
            chart
        }
    }

    private var domain: ClosedRange<Double> {
        let values = samples.map { Double($0.rsrp) }
        let low = min((values.min() ?? fair) - 5, fair - 10)
        let high = max((values.max() ?? good) + 5, good + 10)
        return low...high
    }

    private var selected: RadioSample? {
        guard let selectedDate else { return nil }
        return samples.min { abs($0.date.timeIntervalSince(selectedDate)) < abs($1.date.timeIntervalSince(selectedDate)) }
    }

    private var chart: some View {
        Chart {
            RuleMark(y: .value("Good", good))
                .foregroundStyle(.secondary)
                .lineStyle(StrokeStyle(lineWidth: 1.5, dash: [4, 4]))
                .annotation(position: .top, alignment: .leading, spacing: 2) {
                    Text("Good")
                        .font(.caption2)
                        .foregroundStyle(.secondary)
                }
            RuleMark(y: .value("Poor", fair))
                .foregroundStyle(.secondary)
                .lineStyle(StrokeStyle(lineWidth: 1.5, dash: [4, 4]))
                .annotation(position: .bottom, alignment: .leading, spacing: 2) {
                    Text("Poor")
                        .font(.caption2)
                        .foregroundStyle(.secondary)
                }

            ForEach(samples) { sample in
                LineMark(x: .value("Time", sample.date), y: .value("RSRP", sample.rsrp))
                    .foregroundStyle(SCRTheme.accent)
                    .lineStyle(StrokeStyle(lineWidth: 2, lineCap: .round, lineJoin: .round))
                    .interpolationMethod(.monotone)
            }

            if let point = selected ?? samples.last {
                PointMark(x: .value("Time", point.date), y: .value("RSRP", point.rsrp))
                    .symbolSize(64)
                    .foregroundStyle(SCRTheme.accent)
                    .annotation(
                        position: .top,
                        alignment: .trailing,
                        spacing: 4,
                        overflowResolution: .init(x: .fit(to: .chart), y: .disabled)
                    ) {
                        VStack(alignment: .trailing, spacing: 1) {
                            Text("\(point.rsrp) dBm")
                                .font(.caption.weight(.semibold))
                            if selected != nil {
                                Text(point.date, format: .dateTime.hour().minute().second())
                                    .font(.caption2)
                                    .foregroundStyle(.secondary)
                            }
                        }
                        .monospacedDigit()
                    }
            }
            if let selected {
                RuleMark(x: .value("Time", selected.date))
                    .foregroundStyle(.secondary)
                    .lineStyle(StrokeStyle(lineWidth: 1))
            }
        }
        .chartYScale(domain: domain)
        .chartXScale(domain: (samples.last?.date ?? Date()).addingTimeInterval(-3600)...(samples.last?.date ?? Date()))
        .chartYAxis {
            AxisMarks(position: .leading, values: .automatic(desiredCount: 3)) { value in
                AxisGridLine(stroke: StrokeStyle(lineWidth: 1))
                    .foregroundStyle(SCRTheme.grid)
                AxisValueLabel {
                    if let dbm = value.as(Double.self) {
                        Text("\(Int(dbm))")
                    }
                }
            }
        }
        .chartXAxis {
            AxisMarks(values: .stride(by: .minute, count: 15)) { _ in
                AxisValueLabel(format: .dateTime.hour().minute())
            }
        }
        .chartXSelection(value: $selectedDate)
        .frame(minHeight: 120)
        .accessibilityLabel(Text("RSRP over the last hour"))
    }
}

// MARK: - Messages

struct MessagesCard: View {
    @Environment(ADBMonitor.self) private var adb
    @State private var showsAll = false

    var body: some View {
        Card("Messages", systemImage: "message") {
            if adb.unreadCount > 0 {
                Text("\(adb.unreadCount) unread")
            }
        } content: {
            if !adb.hasReadings {
                ADBStateRow(state: adb.state)
            } else if let error = adb.messagesError {
                Label(error, systemImage: "exclamationmark.triangle")
                    .font(.callout)
                    .foregroundStyle(.secondary)
            } else if adb.messages.isEmpty {
                Text(adb.lastUpdated == nil ? "Reading messages…" : "No messages.")
                    .foregroundStyle(.secondary)
            } else {
                VStack(alignment: .leading, spacing: 12) {
                    ForEach(adb.messages.prefix(4)) { message in
                        MessageRow(message: message, lineLimit: 2)
                    }
                    Button("Show All Messages") { showsAll = true }
                        .controlSize(.small)
                }
            }
        }
        .sheet(isPresented: $showsAll) {
            MessagesListView()
                .environment(adb)
        }
    }
}

struct MessageRow: View {
    var message: SMSMessage
    var lineLimit: Int?

    var body: some View {
        HStack(alignment: .firstTextBaseline, spacing: 8) {
            Circle()
                .fill(SCRTheme.accent)
                .frame(width: 8, height: 8)
                .opacity(message.read ? 0 : 1)
                .accessibilityHidden(true)
            VStack(alignment: .leading, spacing: 2) {
                HStack(alignment: .firstTextBaseline) {
                    Text(message.address.isEmpty ? String(localized: "Unknown sender") : message.address)
                        .fontWeight(message.read ? .regular : .semibold)
                        .lineLimit(1)
                    Spacer(minLength: 8)
                    Text(Self.dateText(message.date))
                        .font(.caption)
                        .foregroundStyle(.secondary)
                        .monospacedDigit()
                }
                Text(message.body)
                    .font(.callout)
                    .foregroundStyle(.secondary)
                    .lineLimit(lineLimit)
                    .fixedSize(horizontal: false, vertical: lineLimit == nil)
            }
        }
        .accessibilityElement(children: .combine)
        .accessibilityValue(message.read ? Text("") : Text("Unread"))
    }

    static func dateText(_ date: Date) -> String {
        if Calendar.current.isDateInToday(date) {
            return date.formatted(date: .omitted, time: .shortened)
        }
        return date.formatted(.dateTime.month(.abbreviated).day().hour().minute())
    }
}

/// The messages Android has, newest first, searchable: read-only (over ADB, or from a
/// companion without the messaging RPCs). No navigation stack of its own.
struct MessagesList: View {
    @Environment(ADBMonitor.self) private var adb
    @State private var query = ""

    private var filtered: [SMSMessage] {
        guard !query.isEmpty else { return adb.messages }
        return adb.messages.filter {
            $0.body.localizedCaseInsensitiveContains(query) || $0.address.localizedCaseInsensitiveContains(query)
        }
    }

    var body: some View {
        Group {
            if !adb.hasReadings {
                ContentUnavailableView {
                    Label(adb.state.title, systemImage: adb.state.symbol)
                }
            } else if let error = adb.messagesError {
                ContentUnavailableView {
                    Label("Can't Read Messages", systemImage: "exclamationmark.triangle")
                } description: {
                    Text(error)
                }
            } else if adb.messages.isEmpty {
                ContentUnavailableView(
                    adb.lastUpdated == nil ? LocalizedStringKey("Reading Messages…") : LocalizedStringKey("No Messages"),
                    systemImage: "message"
                )
            } else if filtered.isEmpty {
                ContentUnavailableView.search(text: query)
            } else {
                List(filtered) { message in
                    MessageRow(message: message, lineLimit: nil)
                        .textSelection(.enabled)
                        .padding(.vertical, 4)
                }
            }
        }
        .searchable(text: $query)
    }
}

/// MessagesList as a sheet, with Done.
struct MessagesListView: View {
    @Environment(\.dismiss) private var dismiss

    var body: some View {
        NavigationStack {
            MessagesList()
                .navigationTitle("Messages")
                .toolbar {
                    ToolbarItem(placement: .confirmationAction) {
                        Button("Done") { dismiss() }
                    }
                }
        }
        .frame(minWidth: 480, minHeight: 520)
    }
}

// MARK: - State

struct ADBStateRow: View {
    var state: ADBConnectionState

    var body: some View {
        Label(state.title, systemImage: state.symbol)
            .foregroundStyle(.secondary)
    }
}

/// Offered on the dashboard of the direct build until ADB is set up or dismissed.
struct ADBTipCard: View {
    var setUp: () -> Void
    var dismiss: () -> Void

    var body: some View {
        HStack(spacing: 12) {
            Image(systemName: "cable.connector")
                .font(.title3)
                .foregroundStyle(SCRTheme.accent)
                .frame(width: 24)
            VStack(alignment: .leading, spacing: 2) {
                Text("Read more over ADB")
                    .font(.headline)
                Text("Text messages, RSRP, RSRQ and SINR, and readings while the SCR01's screen is on.")
                    .font(.subheadline)
                    .foregroundStyle(.secondary)
            }
            Spacer(minLength: 8)
            Button("Not Now", action: dismiss)
                .controlSize(.small)
            Button("Set Up…", action: setUp)
                .controlSize(.small)
                .buttonStyle(.borderedProminent)
        }
        .padding(14)
        .background(.fill.quinary, in: RoundedRectangle(cornerRadius: 14, style: .continuous))
    }
}

// MARK: - Settings

// Only the direct build can run adb, so only it gets settings and the assistant.
#if os(macOS) && ADB_SUPPORT

extension ADBSetupAssistant.Step: Identifiable {
    var id: Int { rawValue }
}

struct ADBErrorMessage: Error {
    let message: String
}

struct ADBSettingsPane: View {
    @Environment(ADBMonitor.self) private var adb
    @State private var setupStart: ADBSetupAssistant.Step?

    var body: some View {
        @Bindable var adb = adb
        Form {
            if !adb.isRouter {
                Section {
                    Label("ADB is used only through a Local Network connection.", systemImage: "info.circle")
                        .foregroundStyle(.secondary)
                }
            }
            Section {
                LabeledContent("Status") {
                    Label(adb.state.title, systemImage: adb.state.symbol)
                }
                if let device = adb.device {
                    LabeledContent("Device") {
                        Text("\(device.displayName) (\(device.serial))")
                            .textSelection(.enabled)
                    }
                }
                HStack {
                    Spacer()
                    Button("Set Up…") { setupStart = .welcome }
                }
            } header: {
                Text("ADB")
            } footer: {
                Text("Over ADB, SCR01 Tray also reads text messages, RSRP, RSRQ and SINR, and the battery temperature, and keeps reading while the SCR01's screen is on. It needs USB debugging on the SCR01.")
            }

            Section {
                Toggle("Use ADB", isOn: $adb.isEnabled)
                Toggle("Reconnect over Wi‑Fi", isOn: $adb.usesWireless)
            } footer: {
                Text("Wi‑Fi debugging lasts until the SCR01 restarts. After a restart, connect the cable once and choose Set Up again.")
            }

            Section {
                LabeledContent("Location") {
                    Text(adb.toolPath ?? String(localized: "Not found"))
                        .textSelection(.enabled)
                }
                HStack {
                    Spacer()
                    Button("Check Again") {
                        adb.locateTool()
                        Task { await adb.scan() }
                    }
                }
            } header: {
                Text("Platform Tools")
            }
        }
        .formStyle(.grouped)
        .disabled(!adb.isRouter)
        .sheet(item: $setupStart) { start in
            ADBSetupAssistant(start: start)
                .environment(adb)
        }
        .task { if adb.isRouter { await adb.scan() } }
    }
}

// MARK: - Setup assistant

/// Walks through turning on USB debugging on the SCR01, connecting it with a cable,
/// and then, if wanted, switching ADB over to Wi‑Fi.
struct ADBSetupAssistant: View {
    @Environment(ADBMonitor.self) private var adb
    @Environment(\.dismiss) private var dismiss
    @Environment(\.openURL) private var openURL

    enum Step: Int, CaseIterable {
        case welcome
        case install
        case developerOptions
        case usbDebugging
        case connect
        case companion
        case wireless
        case done
    }

    @State private var step: Step

    init(start: Step = .welcome) {
        _step = State(initialValue: start)
    }
    @State private var isSwitching = false
    @State private var wirelessResult: Result<String, ADBErrorMessage>?
    @State private var showsInstall = false
    @State private var companionResult: Result<Void, ADBErrorMessage>?
    @State private var showsManualInstall = false
    @State private var savedAPK: Result<URL, ADBErrorMessage>?

    private static let releasesURL = URL(string: "https://github.com/Alex4386/scr01tray/releases/latest")!

    private static let brewCommand = "brew install --cask android-platform-tools"

    var body: some View {
        VStack(spacing: 0) {
            ScrollView {
                // One leading column: a step's pieces are siblings, and a ScrollView
                // would centre each on its own.
                VStack(alignment: .leading, spacing: 14) {
                    content
                }
                .frame(maxWidth: .infinity, alignment: .leading)
                .padding(28)
            }
            Divider()
            HStack {
                Button("Cancel") { dismiss() }
                    .keyboardShortcut(.cancelAction)
                Spacer()
                Text("Step \(step.rawValue + 1) of \(Step.allCases.count)")
                    .font(.caption)
                    .foregroundStyle(.secondary)
                    .monospacedDigit()
                Spacer()
                if step != .welcome && step != .done {
                    Button("Back") { move(-1) }
                }
                Button(continueTitle) { advance() }
                    .keyboardShortcut(.defaultAction)
                    .disabled(!canContinue)
            }
            .padding(16)
        }
        .frame(width: 580, height: 520)
        .sheet(isPresented: $showsInstall) {
            CompanionUpdateSheet(installing: true) { outcome in
                companionResult = outcome.map { _ in () }.mapError { ADBErrorMessage(message: $0.description) }
            }
            .environment(adb)
        }
        .task(id: step) {
            // Poll while a step waits on something outside the app.
            while !Task.isCancelled, step == .install || step == .connect {
                if step == .install { adb.locateTool() } else { await adb.scan() }
                try? await Task.sleep(for: .seconds(2))
            }
        }
    }

    @ViewBuilder
    private var content: some View {
        switch step {
        case .welcome:
            header("cable.connector", "Set Up ADB",
                   "ADB, the Android debug bridge, lets SCR01 Tray read what the SCR01's web page doesn't give:")
            bullets([
                "Text messages the SCR01 receives",
                "RSRP, RSRQ and SINR for 5G and LTE, and carrier aggregation",
                "Battery temperature and charging",
                "Readings while the SCR01's screen is on, when its web page refuses"
            ])
            note("You need a USB cable that carries data, and a few minutes on the SCR01's touch screen. Once it works over the cable, ADB can move to Wi‑Fi.")

        case .install:
            header("wrench.and.screwdriver", "Install Platform Tools",
                   "SCR01 Tray talks to the SCR01 through Google's adb tool.")
            if let path = adb.toolPath {
                statusLine(.good, "Found adb at \(path)")
            } else {
                Text("Install it with Homebrew in Terminal:")
                HStack {
                    Text(Self.brewCommand)
                        .font(.body.monospaced())
                        .textSelection(.enabled)
                        .padding(8)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .background(.fill.tertiary, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
                    Button("Copy") { Clipboard.copy(Self.brewCommand) }
                }
                Button("Download Platform Tools from Android Developers") {
                    if let url = URL(string: "https://developer.android.com/tools/releases/platform-tools") {
                        openURL(url)
                    }
                }
                .buttonStyle(.link)
                statusLine(nil, "Looking for adb…")
            }

        case .developerOptions:
            header("hammer", "Turn On Developer Options",
                   "On the SCR01's touch screen:")
            numbered([
                "Open **Settings › About › Status**.",
                "Tap **IMEI** seven times. On some firmware it is **Build number**, under Software information.",
                "Enter the lock code if asked. A message says developer mode is on."
            ])
            note("The menu names differ a little between firmware versions.")

        case .usbDebugging:
            header("ladybug", "Turn On USB Debugging",
                   "Still on the SCR01:")
            numbered([
                "Go back to **Settings** and open **Developer options**.",
                "Turn on **USB debugging**, and confirm."
            ])

        case .connect:
            header("cable.connector", "Connect and Allow")
            numbered([
                "Connect the SCR01 to this Mac with a data USB cable.",
                "Unlock the SCR01's screen.",
                "When **Allow USB debugging?** appears, check **Always allow from this computer**, then tap **Allow**."
            ])
            connectStatus
            if adb.device == nil {
                note("Nothing after plugging in? macOS may be holding the SCR01 back: in System Settings › Privacy & Security, set **Allow accessories to connect** to ask, then plug it in again and allow it. If the cable still won't do, install the companion by hand: it needs no USB.")
                Button("Install by Hand Instead") {
                    showsManualInstall = true
                    step = .companion
                }
            }

        case .companion:
            header("app.badge.checkmark", "Install the Companion",
                   "A small app on the SCR01 serves its radio, battery and messages over Wi‑Fi, with or without ADB. It survives restarts, unlike ADB over Wi‑Fi.")
            if adb.companionCapabilities != nil, companionResult == nil {
                statusLine(.good, "The companion is running.")
                Button("Install Again…") { showsInstall = true }
                    .disabled(adb.device == nil)
            } else {
                Button {
                    showsInstall = true
                } label: {
                    Label("Install…", systemImage: "arrow.down.app")
                }
                .disabled(adb.device == nil)
            }
            if adb.device == nil || showsManualInstall {
                manualInstall
            }
            switch companionResult {
            case .success?:
                statusLine(.good, "Installed.")
                note("A notification on the SCR01 shows the companion is running. It starts by itself when the SCR01 turns on: restart the SCR01 once to check, and after that nothing needs ADB. With root (KernelSU), it also offers a root shell.")
            case .failure(let error)?:
                statusLine(.poor, error.message)
            case nil:
                note("Optional. It installs SCR01 Tray Companion and lets it read messages. Your Mac, iPhone and iPad sign in to it with the SCR01's admin password from Settings › Connection.")
            }

        case .wireless:
            header("wifi", "Use Without the Cable",
                   "ADB can move to Wi‑Fi, so the cable can come out. This Mac stays on the SCR01's Wi‑Fi, as it is now.")
            if adb.device?.wireless == true {
                statusLine(.good, "Connected over Wi‑Fi at \(adb.wirelessHost)")
            } else {
                Button {
                    switchToWireless()
                } label: {
                    Label("Switch to Wi‑Fi", systemImage: "wifi")
                }
                .disabled(isSwitching || adb.device == nil)
                if isSwitching {
                    statusLine(nil, "Switching…")
                }
            }
            switch wirelessResult {
            case .success(let message)?:
                statusLine(.good, message)
                note("You can unplug the cable. Wi‑Fi debugging lasts until the SCR01 restarts; after that, connect the cable and choose Set Up again.")
            case .failure(let error)?:
                statusLine(.poor, error.message)
            case nil:
                note("Optional. Skip it to keep using the cable.")
            }

        case .done:
            header("checkmark.circle", "ADB Is Ready",
                   "Messages and radio details appear on the dashboard. When the SCR01's screen is on, signal, battery and SIM keep updating over ADB.")
        }
    }

    /// Installing the companion without ADB: the APK onto the SCR01 by any means, then
    /// Android's installer. Root (KernelSU) then grants it the rest itself.
    @ViewBuilder
    private var manualInstall: some View {
        Text("Install by Hand")
            .font(.headline)
            .padding(.top, 6)
        numbered([
            "Get the APK onto the SCR01: save it below and copy it over, or open the latest release on the SCR01 and download **scr01tray-companion-….apk** there.",
            "Open it on the SCR01 and allow installing from that app when Android asks.",
            "Open **SCR01 Tray Companion** once. It starts by itself after that, at every restart.",
            "With KernelSU, allow the companion under **Superuser**: it then grants itself what it needs. Without root or ADB it still serves messages, but not radio details or the device list.",
        ])
        HStack {
            if ADBMonitor.bundledCompanion != nil {
                Button {
                    saveAPK()
                } label: {
                    Label("Save APK…", systemImage: "square.and.arrow.down")
                }
            }
            Button {
                openURL(Self.releasesURL)
            } label: {
                Label("Open Releases", systemImage: "safari")
            }
        }
        switch savedAPK {
        case .success(let url)?:
            statusLine(.good, String(localized: "Saved to \(url.path(percentEncoded: false))"))
        case .failure(let error)?:
            statusLine(.poor, error.message)
        case nil:
            EmptyView()
        }
        note("Once it runs, this Mac finds it on the SCR01's Wi‑Fi and signs in with the admin password from Settings › Connection.")
    }

    private func saveAPK() {
        guard let bundled = ADBMonitor.bundledCompanion else { return }
        let panel = NSSavePanel()
        panel.nameFieldStringValue = "scr01tray-companion-\(bundled.version).apk"
        panel.canCreateDirectories = true
        guard panel.runModal() == .OK, let destination = panel.url else { return }
        do {
            if FileManager.default.fileExists(atPath: destination.path) {
                try FileManager.default.removeItem(at: destination)
            }
            try FileManager.default.copyItem(at: bundled.apk, to: destination)
            savedAPK = .success(destination)
        } catch {
            savedAPK = .failure(ADBErrorMessage(message: error.localizedDescription))
        }
    }

    @ViewBuilder
    private var connectStatus: some View {
        switch adb.state {
        case .connected(let device):
            statusLine(.good, "Connected: \(device.displayName) (\(device.serial))")
        case .unauthorized:
            statusLine(.fair, "Tap Allow on the SCR01's screen.")
        case .toolMissing:
            statusLine(.poor, "adb is not installed. Go back a few steps.")
        default:
            let others = adb.devices.filter { $0.state == .device && !adb.isUsable($0) }
            if others.isEmpty {
                statusLine(nil, "Waiting for the SCR01…")
            } else {
                ForEach(others) { device in
                    HStack {
                        statusLine(.fair, "Found \(device.displayName), which doesn't name itself an SCR01.")
                        Button("Use It") { adb.choose(device) }
                            .controlSize(.small)
                    }
                }
            }
        }
    }

    private var continueTitle: LocalizedStringKey {
        switch step {
        case .welcome: "Get Started"
        case .wireless: adb.device?.wireless == true ? "Continue" : "Skip"
        case .companion: adb.companionCapabilities != nil ? "Continue" : "Skip"
        case .done: "Done"
        default: "Continue"
        }
    }

    private var canContinue: Bool {
        switch step {
        case .install: adb.toolPath != nil
        case .connect: adb.device != nil
        case .wireless: !isSwitching
        case .companion: true
        default: true
        }
    }

    private func advance() {
        if step == .done {
            adb.isEnabled = true
            adb.refreshNow()
            dismiss()
        } else {
            move(1)
        }
    }

    private func move(_ delta: Int) {
        if let next = Step(rawValue: step.rawValue + delta) {
            step = next
        }
    }


    private func switchToWireless() {
        isSwitching = true
        wirelessResult = nil
        Task {
            let result = await adb.enableWireless()
            wirelessResult = result.mapError { ADBErrorMessage(message: $0.localizedDescription) }
            isSwitching = false
        }
    }

    // MARK: Pieces

    private func header(_ symbol: String, _ title: LocalizedStringKey, _ text: LocalizedStringKey? = nil) -> some View {
        VStack(alignment: .leading, spacing: 10) {
            Image(systemName: symbol)
                .font(.system(size: 36))
                .foregroundStyle(SCRTheme.accent)
                .accessibilityHidden(true)
            Text(title)
                .font(.title2.weight(.semibold))
            if let text {
                Text(text)
                    .foregroundStyle(.secondary)
            }
        }
        .padding(.bottom, 12)
    }

    private func bullets(_ items: [LocalizedStringKey]) -> some View {
        VStack(alignment: .leading, spacing: 6) {
            ForEach(items.indices, id: \.self) { index in
                Label {
                    Text(items[index])
                } icon: {
                    Image(systemName: "checkmark")
                        .foregroundStyle(SCRTheme.accent)
                }
            }
        }
        .padding(.bottom, 12)
    }

    private func numbered(_ items: [LocalizedStringKey]) -> some View {
        VStack(alignment: .leading, spacing: 10) {
            ForEach(items.indices, id: \.self) { index in
                HStack(alignment: .firstTextBaseline, spacing: 10) {
                    Text("\(index + 1)")
                        .font(.callout.weight(.semibold))
                        .monospacedDigit()
                        .frame(width: 22, height: 22)
                        .background(SCRTheme.track, in: Circle())
                    Text(items[index])
                        .fixedSize(horizontal: false, vertical: true)
                }
            }
        }
        .padding(.bottom, 14)
    }

    private func note(_ text: LocalizedStringKey) -> some View {
        Text(text)
            .font(.callout)
            .foregroundStyle(.secondary)
            .fixedSize(horizontal: false, vertical: true)
            .padding(.top, 4)
    }

    /// A state line: icon and words, never color alone. Nil quality is "in progress".
    private func statusLine(_ quality: SignalQuality?, _ text: String) -> some View {
        HStack(spacing: 8) {
            if let quality {
                Image(systemName: quality.symbol)
                    .foregroundStyle(quality == .good ? SCRTheme.good : quality == .fair ? SCRTheme.warning : SCRTheme.critical)
            } else {
                ProgressView().controlSize(.small)
            }
            Text(text)
                .fixedSize(horizontal: false, vertical: true)
        }
        .padding(.vertical, 4)
    }
}
#endif
