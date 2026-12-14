import Foundation
import Observation
#if os(macOS)
import AppKit
#endif

struct SignalSample: Identifiable, Equatable, Sendable {
    let date: Date
    let percent: Int
    let technology: RadioAccessTechnology

    var id: Date { date }
}

@MainActor
@Observable
final class DeviceStore {
    private(set) var status = DeviceStatus()
    private(set) var issue: DeviceIssue?
    private(set) var isLoading = false
    private(set) var lastUpdated: Date?
    /// The last hour of signal readings for the chart: at most one point per 5 s,
    /// bucketed to at most 240 points. Changes at most once per 5 s, not with every
    /// reading, so the chart is not drawn again each second.
    private(set) var signalChart: [SignalSample] = []
    @ObservationIgnored private var signalRecorder = HistoryRecorder<SignalSample>()
    /// Set to show the Wi‑Fi sharing sheet in the dashboard.
    var isSharingWiFi = false

    /// The saved connections and the one in use.
    let connections: ConnectionStore
    /// Whether the app posts notifications. Set it with setNotificationsEnabled(_:), which
    /// asks macOS first.
    private(set) var notificationsEnabled: Bool = UserDefaults.standard.bool(forKey: "notificationsEnabled") {
        didSet { UserDefaults.standard.set(notificationsEnabled, forKey: "notificationsEnabled") }
    }

    /// Why notifications can't be on, as the system said: shown under the switch.
    private(set) var notificationProblem: Notifier.Authorization?

    /// Turns notifications on or off. Turning on asks macOS every time, so a switch left on
    /// from before still gets the prompt, and only a refusal turns it back off.
    func setNotificationsEnabled(_ on: Bool) {
        notificationsEnabled = on
        notificationProblem = nil
        guard on else { return }
        Task {
            let answer = await notifier.requestAuthorization()
            Notifier.log.info("authorization request answered: \(String(describing: answer), privacy: .public)")
            apply(answer)
        }
    }

    /// Checks again whether the system still allows notifications: when the settings
    /// show, as the user may have changed them in System Settings.
    func checkNotificationAccess() {
        guard notificationsEnabled else { return }
        Task {
            let answer = await notifier.currentAuthorization()
            Notifier.log.info("authorization now: \(String(describing: answer), privacy: .public)")
            apply(answer)
        }
    }

    private func apply(_ answer: Notifier.Authorization?) {
        switch answer {
        case .allowed:
            notificationProblem = nil
        case .denied, .failed:
            notificationProblem = answer
            notificationsEnabled = false
        case nil:
            // Not decided yet: the prompt is still open, or was never shown. Ask again.
            Task { apply(await notifier.requestAuthorization()) }
        }
    }
    // MARK: Connection

    /// The connection in use is a Companion (Remote) entry: the companion's gRPC only.
    var isRemote: Bool { connections.active?.kind == .companion }
    /// The connection in use is a Router entry: the SCR01's page, the companion on its
    /// network, ADB. Router-only features check this, not !isRemote: with no
    /// connection in use both are false.
    var isRouter: Bool { connections.active?.kind == .router }

    /// The active companion's address; nil when none (or not a companion entry).
    var remote: RemoteCompanion? { connections.activeRemote }

    /// The connection in use changed (Settings, or the choice after a network change):
    /// drops everything read through the old one (no stale alerts across connections)
    /// and connects again. Leaving a router only drops its page session: the switch
    /// usually means the network changed, and a sign-out would go to whatever answers
    /// at that address now. An edit of the live router's address signs out there.
    func connectionChanged(from previous: Scr01_V1_SavedConnection?, to next: Scr01_V1_SavedConnection?) {
        refreshGeneration += 1
        isLoading = false
        if let sessionURL {
            let editedLive = previous?.kind == .router && next?.kind == .router && previous?.id == next?.id
                && lastUpdated != nil && !readsFromCompanion
            if editedLive {
                Task { await Core.forget(baseURL: sessionURL) }
            } else {
                Task { await Core.drop(baseURL: sessionURL) }
            }
        }
        sessionURL = nil
        status = DeviceStatus()
        signalRecorder.reset()
        signalChart = []
        lastUpdated = nil
        issue = connections.noConnectionIssue
        readsFromCompanion = false
        alertReading = .init()
        consecutiveFailures = 0
        passwordRejected = false
        if !isRouter { isSharingWiFi = false }
        adb?.connectionChanged()
        retryNow(includeInfo: true)
    }

    /// The choice was made again. With no connection in use, the issue says why.
    /// resumed: a network change held the router back until now.
    func choiceMade(resumed: Bool) {
        if connections.active == nil {
            issue = connections.noConnectionIssue
            return
        }
        if issue?.isConnectionIssue == true { issue = nil }
        if resumed { retryNow() }
    }

    /// A network change holds the router back until the choice is made again: a poll in
    /// flight was sent on the previous network, so its answer is dropped.
    func networkUnsettled() {
        refreshGeneration += 1
        isLoading = false
    }

    /// The password of the connection in use changed in Settings.
    func passwordChanged() {
        passwordRejected = false
        if isRemote {
            // Never to the page: the companion checks it on the SCR01.
            refreshRemote()
        } else if isRouter {
            let session = sessionURL
            Task {
                if let session { await Core.forget(baseURL: session) }
                retryNow(includeInfo: true)
            }
        }
        // The companion signs in with the same password.
        adb?.companionPasswordChanged()
    }

    /// Set by the app. While the SCR01's screen blocks its web API, ADB fills in.
    @ObservationIgnored weak var adb: ADBMonitor?

    /// The base URL the Go core holds a session for.
    private var sessionURL: String?
    private let notifier = Notifier()
    /// The last reading the alerts were checked against, and what the rules remember.
    private var alertReading = Scr01_V1_AlertReading()
    private var alertState = Scr01_V1_AlertState()
    private var pollTask: Task<Void, Never>?
    private var refreshGeneration = 0
    private var consecutiveFailures = 0
    private var pollsSinceInfo = Int.max
    private var passwordRejected = false
    private var isAsleep = false
    private var viewers: Set<String> = []

    /// While someone looks at the app, every 5 s. Otherwise every 30 s, which still keeps
    /// the SCR01's admin session (5 minutes) alive.
    private static let activeInterval: Duration = .seconds(5)
    private static let idleInterval: Duration = .seconds(30)
    private static let maxPollInterval: Duration = .seconds(60)
    /// Device and Wi‑Fi details rarely change: read them every so many polls.
    private static let infoEvery = 12

    private var nextPollInterval: Duration {
        let base = viewers.isEmpty ? Self.idleInterval : Self.activeInterval
        guard consecutiveFailures > 0 else { return base }
        let factor = 1 << min(consecutiveFailures, 4)
        return min(base * factor, Self.maxPollInterval)
    }

    var menuBarTitle: String {
        if let issue, issue.severity == .critical || !status.detailed && lastUpdated == nil {
            return issue.menuBarText
        }
        return status.radioTechnology.menuBarLabel
    }

    var menuBarSymbol: String? {
        guard let issue else { return nil }
        if issue.severity == .critical || (lastUpdated == nil && issue.severity != .info) {
            return issue.symbol
        }
        return nil
    }

    /// Something was read from the SCR01, even if not all of it.
    var hasReading: Bool {
        lastUpdated != nil && status != DeviceStatus()
    }

    /// When the battery, SIM and devices shown were read, if not by the last poll.
    var detailsAsOf: Date? {
        guard issue != nil, status.detailed, status.hasDetailsReadAt else { return nil }
        let date = Date(timeIntervalSince1970: TimeInterval(status.detailsReadAt))
        return Date().timeIntervalSince(date) > 60 ? date : nil
    }

    var menuBarSignalValue: Double {
        status.signalFraction
    }

    var menuBarHelp: String {
        var parts: [String] = []
        if !status.carrier.isEmpty { parts.append(status.carrier) }
        parts.append(status.radioTechnology.menuBarLabel)
        if status.hasSignalPercent { parts.append(status.signalBarsLabel) }
        if let issue { parts.append(issue.title) }
        return parts.joined(separator: " · ")
    }

    /// The router in use's base URL ("https://192.168.1.1"); nil when no router is.
    var baseURL: String? {
        guard let active = connections.active, active.kind == .router else { return nil }
        return Self.normalizedAddress(active.routerAddress)?.baseURL
    }

    /// The admin password of the connection in use (cached by ConnectionStore).
    private var currentPassword: String? {
        connections.active.flatMap { connections.password(for: $0.id) }
    }

    init(connections: ConnectionStore) {
        self.connections = connections
        AlertPreferences.registerDefaults()
    }

    /// What the user typed as a device address: `https://` is added when no scheme is
    /// given, and anything without a host is nil.
    static func normalizedAddress(_ text: String) -> (baseURL: String, host: String)? {
        Core.normalizeAddress(text)
    }

    func start() {
        guard pollTask == nil else { return }
        // Network changes go to ConnectionStore, which chooses again and calls
        // choiceMade(resumed:).
        observeSleep()
        pollTask = Task { [weak self] in
            await self?.refresh()
            while !Task.isCancelled {
                guard let interval = self?.nextPollInterval else { return }
                try? await Task.sleep(for: interval)
                await self?.refresh()
            }
        }
    }

    func stop() {
        pollTask?.cancel()
        pollTask = nil
    }

    /// A view that shows live data says it's on screen, so polling speeds up.
    func setVisible(_ visible: Bool, viewer: String) {
        let wasIdle = viewers.isEmpty
        if visible {
            viewers.insert(viewer)
        } else {
            viewers.remove(viewer)
        }
        if wasIdle, visible {
            retryNow()
        }
    }

    /// Polls again right away at the normal rate, e.g. after the address changed.
    func retryNow(includeInfo: Bool = false) {
        consecutiveFailures = 0
        if isRemote {
            refreshRemote()
            adb?.retryCompanionNow(userAsked: includeInfo)
            return
        }
        if includeInfo { pollsSinceInfo = Int.max }
        guard isRouter else { return }
        Task { await refresh() }
    }

    func refresh() async {
        guard !isAsleep else { return }
        if isRemote {
            refreshRemote()
            return
        }
        // No router in use, or the choice is being made again after a network change:
        // nothing goes to a router address.
        guard isRouter, connections.isSettled else {
            if connections.active == nil { issue = connections.noConnectionIssue }
            return
        }

        if isLoading || readsFromCompanion { return }
        guard let baseURL else {
            consecutiveFailures += 1
            issue = .invalidAddress
            return
        }
        let connectionID = connections.active?.id
        let network = connections.networkGeneration

        isLoading = true
        refreshGeneration += 1
        let generation = refreshGeneration
        defer {
            if generation == refreshGeneration {
                isLoading = false
            }
        }

        let includeInfo = pollsSinceInfo >= Self.infoEvery || !status.hasWifi
        let password = passwordRejected ? nil : currentPassword
        useSession(baseURL)

        do {
            // The core keeps earlier readings for what this poll does not read.
            let response = try await Core.fetch(
                baseURL: baseURL, password: password, includeInfo: includeInfo,
                previous: lastUpdated == nil ? nil : status
            )
            try Task.checkCancellation()
            // Still the same connection, and no network change since the request.
            guard generation == refreshGeneration, connectionID == connections.active?.id,
                  connections.isSettled, network == connections.networkGeneration else { return }
            if response.failed {
                failed(DeviceIssue(response.issue))
            } else {
                apply(response, includedInfo: includeInfo)
            }
        } catch is CancellationError {
            return
        } catch {
            guard generation == refreshGeneration, !Task.isCancelled, connectionID == connections.active?.id,
                  connections.isSettled, network == connections.networkGeneration else { return }
            failed(.other(String(describing: error)))
        }
    }

    /// Remote mode: no network here, the companion's state sets the issue. Only a
    /// missing address or password is known without it.
    private func refreshRemote() {
        if remote == nil || currentPassword == nil {
            issue = .companionNotSet
        } else if issue == .companionNotSet {
            issue = nil
        }
    }

    /// The companion's state, from ADBMonitor. Remote mode only: in router mode the
    /// page decides the issue.
    func companionStateChanged(_ state: ADBMonitor.CompanionState) {
        guard isRemote else { return }
        switch state {
        case .connecting:
            break
        case .live:
            if issue?.isCompanionIssue == true { issue = nil }
        case .failed(let failure):
            issue = DeviceIssue(failure)
        }
    }

    /// Remote mode with a companion that sends no page readings: the status from
    /// Android's own readings (signal, battery, SIM). Usage and devices stay empty.
    func applyAndroidReading() {
        guard isRemote, !readsFromCompanion else { return }
        if fillInFromADB() {
            lastUpdated = Date()
            if issue?.isCompanionIssue == true { issue = nil }
        }
    }

    /// Nothing came back: not even the sign-in-free endpoints answered.
    private func failed(_ failure: DeviceIssue) {
        consecutiveFailures += 1
        if failure == .notSCR01 || lastUpdated == nil {
            status = DeviceStatus()
        }
        issue = failure
    }

    private func apply(_ response: Scr01_V1_FetchResponse, includedInfo: Bool) {
        connections.markLive()
        let found = response.hasIssue ? DeviceIssue(response.issue) : nil
        // Without a sign-in, the core puts what this poll read (the signal, usage) over
        // the last signed-in reading, which keeps the rest.
        let signedIn = response.status.detailed && (found == nil || found == .noSIM || found == .noService)
        status = response.status
        if signedIn {
            // Int.max means never: it stays there rather than overflow.
            pollsSinceInfo = includedInfo ? 0 : (pollsSinceInfo == .max ? .max : pollsSinceInfo + 1)
        }
        if status.signalCurrent {
            recordSignal(status)
        }
        checkAlerts(status)

        switch found {
        case .wrongPassword:
            passwordRejected = true
            consecutiveFailures += 1
        case .passwordRequired, .pukLocked, .passwordReset, .other:
            consecutiveFailures += 1
        default:
            // Including the screen being on, which clears by itself: keep polling at
            // the normal rate.
            consecutiveFailures = 0
        }
        issue = found
        if found == .screenInUse, fillInFromADB() {
            issue = .screenInUseADB
        }
        lastUpdated = Date()
    }

    /// Puts ADB's readings where the web API's would be. Data usage and the device list
    /// have no ADB source, so they keep their last reading.
    /// Goes away with the companion app, which reads these on the SCR01 itself.
    private func fillInFromADB() -> Bool {
        guard let adb, adb.hasReadings else { return false }
        var next = status
        if let radio = adb.radio {
            // Android's own signal level, 0–4, is the bars; its percent is level × 25.
            if let percent = radio.percentValue {
                next.signalPercent = Int32(percent)
                next.signalBars = Int32(percent / 25)
                next.signalFraction = Double(percent) / 100
            }
            if radio.fiveG {
                next.radioTechnology = .fiveG
            } else if radio.hasLte {
                next.radioTechnology = .lte
            }
            if let inService = radio.isInService {
                next.radioConnected = inService
                next.radioStatusKnown = true
            }
        }
        connections.markLive()
        if let level = adb.battery?.percent {
            next.batteryPercent = Int32(level)
        }
        if let ready = adb.telephony?.isSIMReady {
            next.simAvailable = ready
        }
        if next.carrier.isEmpty, let name = adb.telephony?.carrierName {
            next.carrier = name
        }
        next.detailed = true
        status = next
        recordSignal(next)
        checkAlerts(next)
        return true
    }

    /// Asks the core which notifications this reading calls for, against the last one.
    /// The battery's charging state comes from ADB or the companion, when there is one.
    private func checkAlerts(_ reading: DeviceStatus) {
        var current = Scr01_V1_AlertReading()
        current.status = reading
        if let battery = adb?.battery {
            current.battery = battery
        }
        let result = Core.checkAlerts(
            previous: alertReading, current: current,
            settings: AlertPreferences.settings, state: alertState
        )
        alertReading = current
        alertState = result.state
        guard AlertPreferences.available, notificationsEnabled else { return }
        for alert in result.alerts {
            notifier.post(Notifier.change(for: alert))
        }
    }

    func turnScreenOff() {
        guard isRouter else { return }
        Task {
            await adb?.turnScreenOff()
            try? await Task.sleep(for: .seconds(1))
            retryNow()
        }
    }

    /// At most one chart point per 5 s: the chart changes only when the history does.
    private func recordSignal(_ status: DeviceStatus) {
        guard let percent = status.signal else { return }
        if signalRecorder.record(SignalSample(date: Date(), percent: percent, technology: status.radioTechnology)) {
            signalChart = signalRecorder.drawn
        }
    }

    /// Readings stopped: the last one waiting in its window goes into the chart.
    private func flushSignal() {
        if signalRecorder.flush() { signalChart = signalRecorder.drawn }
    }

    // MARK: - Readings from the companion

    /// Set while the companion streams the web page's readings (it reads the page on the
    /// SCR01 every second): the store does not poll the page itself, and holds no
    /// session of its own there.
    private(set) var readsFromCompanion = false

    func applyFromCompanion(_ response: Scr01_V1_FetchResponse) {
        guard connections.active != nil else { return }
        if !readsFromCompanion {
            readsFromCompanion = true
            // Drop a poll in flight, and the page session: the companion has its own.
            refreshGeneration += 1
            isLoading = false
            if let sessionURL { Task { await Core.signOut(baseURL: sessionURL) } }
        }
        if response.failed {
            failed(DeviceIssue(response.issue))
        } else {
            apply(response, includedInfo: false)
        }
    }

    func companionReadingsEnded() {
        guard readsFromCompanion else { return }
        readsFromCompanion = false
        flushSignal()
        // Only a router has a page to poll; a companion keeps the last reading.
        guard isRouter else { return }
        retryNow(includeInfo: true)
    }

    /// Frees the SCR01's admin session, e.g. before the app quits.
    func signOut() async {
        guard isRouter else { return }
        if let sessionURL { await Core.signOut(baseURL: sessionURL) }
    }

    /// The core keeps one session per address. A new address signs the old one out
    /// and starts from an empty status.
    private func useSession(_ baseURL: String) {
        guard sessionURL != baseURL else { return }
        if let old = sessionURL {
            Task { await Core.forget(baseURL: old) }
        }
        sessionURL = baseURL
        status = DeviceStatus()
        signalRecorder.reset()
        signalChart = []
        lastUpdated = nil
    }

    // MARK: - Sleep

    /// No polls while the Mac sleeps. After the wake, ConnectionStore chooses the
    /// connection again (the network may be another) and then polls resume.
    private func observeSleep() {
        #if os(macOS)
        let center = NSWorkspace.shared.notificationCenter
        center.addObserver(forName: NSWorkspace.willSleepNotification, object: nil, queue: .main) { [weak self] _ in
            MainActor.assumeIsolated { self?.isAsleep = true }
        }
        center.addObserver(forName: NSWorkspace.didWakeNotification, object: nil, queue: .main) { [weak self] _ in
            MainActor.assumeIsolated {
                self?.isAsleep = false
            }
        }
        #endif
    }
}
