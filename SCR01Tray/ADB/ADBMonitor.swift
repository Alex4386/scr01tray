import Foundation
import Network
import Observation
#if os(iOS)
import UIKit
#endif

struct RadioSample: Identifiable, Sendable {
    let date: Date
    let rsrp: Int
    let sinr: Int?

    var id: Date { date }
}

/// Reads what the MHS API does not have (text messages, RSRP/RSRQ/SINR, battery
/// temperature) from Android on the SCR01: from the companion app once it is paired,
/// in every build, or over ADB in the disk image build.
@MainActor
@Observable
final class ADBMonitor {
    static var isSupported: Bool {
        #if os(macOS) && ADB_SUPPORT
        true
        #else
        false
        #endif
    }

    var isEnabled: Bool = UserDefaults.standard.bool(forKey: "adbEnabled") {
        didSet {
            UserDefaults.standard.set(isEnabled, forKey: "adbEnabled")
            if isEnabled { start() } else { stop() }
        }
    }

    /// Reconnect over Wi‑Fi (`adb connect host:5555`) when no cable is plugged in.
    var usesWireless: Bool = UserDefaults.standard.bool(forKey: "adbWireless") {
        didSet { UserDefaults.standard.set(usesWireless, forKey: "adbWireless") }
    }

    private(set) var toolPath: String?
    private(set) var state: ADBConnectionState = .off
    private(set) var devices: [ADBDevice] = []
    private(set) var messages: [SMSMessage] = []
    private(set) var messagesError: String?
    private(set) var radio: RadioMetrics?
    private(set) var battery: ADBBattery?
    private(set) var telephony: ADBTelephony?
    private(set) var radioHistory: [RadioSample] = []
    private(set) var lastUpdated: Date?

    var device: ADBDevice? { state.device }

    /// The companion's answer to the last poll; nil when it is not paired or did not answer.
    private(set) var companionCapabilities: Scr01_V1_Capabilities?
    private(set) var companionError: String?

    /// Whether radio, battery and messages have a source right now.
    var hasReadings: Bool { companionCapabilities != nil || device != nil }

    /// The companion's certificate fingerprint per SCR01 host, pinned on the first
    /// connection.
    private var companionPins: [String: String] = UserDefaults.standard.dictionary(forKey: "companionPins") as? [String: String] ?? [:] {
        didSet { UserDefaults.standard.set(companionPins, forKey: "companionPins") }
    }

    /// How to reach the companion: the SCR01's address and the admin password from
    /// Settings › General. No pairing: the companion checks the password with the
    /// SCR01's web page. Nil without a password.
    var companionLogin: Scr01_V1_CompanionLogin? {
        let host = wirelessHost
        guard let password = PasswordStore.password(for: host), !password.isEmpty else { return nil }
        var login = Scr01_V1_CompanionLogin()
        login.address = companionAddress
        login.fingerprint = companionPins[companionAddress] ?? ""
        login.password = password
        login.clientName = Self.clientName
        return login
    }

    private static var clientName: String {
        #if os(macOS)
        Host.current().localizedName ?? "Mac"
        #else
        UIDevice.current.name
        #endif
    }

    /// Whether the last answer failed on the certificate: the companion was reinstalled,
    /// or something else answers at its address.
    var companionCertificateChanged: Bool {
        companionError?.contains("certificate changed") == true
    }

    /// Trusts the companion's certificate again on the next connection: after
    /// reinstalling it.
    func forgetCompanionCertificate() {
        companionPins[companionAddress] = nil
        companionCapabilities = nil
        companionError = nil
        refreshNow()
    }

    /// su works in `adb shell`: KernelSU allowed the shell. Checked once per connection.
    private(set) var adbRoot = false
    private var adbRootSerial: String?

    /// Which shell the terminal opens: root first, then the companion (which works
    /// on every platform), then ADB.
    enum ShellRoute: Equatable {
        case companion(Scr01_V1_CompanionLogin, root: Bool)
        case adb(executable: String, serial: String, root: Bool)
    }

    var shellRoute: ShellRoute? {
        let companion: ShellRoute? = if let companionLogin, let capabilities = companionCapabilities, capabilities.terminal {
            .companion(companionLogin, root: capabilities.root)
        } else {
            nil
        }
        var adbShell: ShellRoute?
        #if os(macOS) && ADB_SUPPORT
        if isEnabled, let toolPath, let device {
            adbShell = .adb(executable: toolPath, serial: device.serial, root: adbRoot)
        }
        #endif
        if case .companion(_, root: true)? = companion { return companion }
        if case .adb(_, _, root: true)? = adbShell { return adbShell }
        return companion ?? adbShell
    }
    var unreadCount: Int { messages.filter { !$0.read }.count }

    private var pollTask: Task<Void, Never>?
    /// When the poll loop next runs: moved earlier to retry the companion now.
    private var nextRefresh = Date.distantPast
    /// Companion attempts that failed in a row, for the backoff.
    private var companionFailures = 0
    /// When the next attempt to reach the companion is due, while it can't be reached.
    private(set) var companionRetryAt: Date?
    private var isRefreshing = false

    /// The companion's streams (companion.watchStatus, companion.watchMessages): it
    /// sends a reading as soon as Android says it changed, so with them open the poll
    /// only checks the capabilities.
    private var watchTasks: [Task<Void, Never>] = []
    /// Which login and capabilities the streams were opened for.
    private var watchKey: String?
    /// The companion's streams are open and delivering.
    private(set) var isLive = false

    /// The web page's readings from the companion (companion.watchDevice), which reads
    /// the page on the device every second. Set by the app to hand them to DeviceStore.
    @ObservationIgnored var onDeviceReading: ((Scr01_V1_FetchResponse) -> Void)?
    /// The companion stopped sending them: DeviceStore polls the page itself again.
    @ObservationIgnored var onDeviceReadingsEnded: (() -> Void)?
    private var deviceReadingsLive = false
    private var lastMessageID: Int64?
    private let notifier = Notifier()

    private static let pollInterval: Duration = .seconds(15)
    private static let wirelessPort = 5555

    init() {
        locateTool()
        watchGateway()
        #if os(iOS)
        watchAppState()
        #endif
    }

    /// Whether to reach the companion at the gateway of the network this device is on,
    /// rather than at the SCR01's address from Settings › General: for an SCR01 whose
    /// Wi‑Fi has another address.
    var usesGateway: Bool = UserDefaults.standard.bool(forKey: "companionUsesGateway") {
        didSet {
            UserDefaults.standard.set(usesGateway, forKey: "companionUsesGateway")
            retryCompanionNow()
        }
    }

    /// The current network's IPv4 gateway, as the system reports it.
    private(set) var gatewayAddress: String?
    @ObservationIgnored private var pathMonitor: NWPathMonitor?

    /// The gateway, when the companion did not answer at the SCR01's address but did
    /// there: the SCR01's web page can answer at an address its Wi‑Fi is not on.
    private var foundAtGateway = false

    /// Where the companion is reached: the gateway when chosen (or found there) and
    /// known, else the SCR01's address.
    var companionAddress: String {
        if usesGateway || foundAtGateway, let gatewayAddress { return gatewayAddress }
        return wirelessHost
    }

    private func watchGateway() {
        let monitor = NWPathMonitor()
        monitor.pathUpdateHandler = { [weak self] path in
            let gateway = path.gateways.lazy.compactMap { endpoint -> String? in
                guard case .hostPort(let host, _) = endpoint, case .ipv4(let address) = host else { return nil }
                return address.rawValue.map(String.init).joined(separator: ".")
            }.first
            Task { @MainActor in
                guard let self, self.gatewayAddress != gateway else { return }
                self.gatewayAddress = gateway
                // Another network: look at the SCR01's address first again.
                self.foundAtGateway = false
                self.retryCompanionNow()
            }
        }
        monitor.start(queue: DispatchQueue(label: "scr01tray.gateway"))
        pathMonitor = monitor
    }

    /// The SCR01's address, from the host set in Settings.
    var wirelessHost: String {
        let address = UserDefaults.standard.string(forKey: "hostAddress") ?? "https://192.168.1.1"
        return DeviceStore.normalizedAddress(address)?.host ?? "192.168.1.1"
    }

    /// A device the user picked by hand, when it does not name itself an SCR01.
    private var chosenSerial: String? {
        get { UserDefaults.standard.string(forKey: "adbSerial") }
        set { UserDefaults.standard.set(newValue, forKey: "adbSerial") }
    }

    func start() {
        guard pollTask == nil, (Self.isSupported && isEnabled) || companionLogin != nil else { return }
        pollTask = Task { [weak self] in
            while !Task.isCancelled {
                await self?.refresh()
                guard let self else { return }
                self.nextRefresh = Date().addingTimeInterval(self.nextDelay())
                // In short steps, so retryCompanionNow and a dropped stream can bring
                // the next attempt forward.
                while !Task.isCancelled, Date() < self.nextRefresh {
                    try? await Task.sleep(for: .milliseconds(500))
                }
            }
        }
    }

    /// Seconds until the next poll: quickly again while the companion can't be reached
    /// (2, 4, 8, then 15 s), the usual interval otherwise.
    private func nextDelay() -> TimeInterval {
        let usual = TimeInterval(Self.pollInterval.components.seconds)
        guard companionLogin != nil, companionCapabilities == nil, companionFailures > 0 else {
            companionRetryAt = nil
            return usual
        }
        let delay = min(2 * pow(2, Double(companionFailures - 1)), usual)
        companionRetryAt = Date().addingTimeInterval(delay)
        return delay
    }

    // MARK: - Calls

    /// The SCR01's call while one rings, waits for LTE, or is connected; nil when idle
    /// or unknown.
    private(set) var call: Scr01_V1_Call?
    /// Told whenever `call` changes: the call banner and the call notification.
    @ObservationIgnored var onCallChanged: ((Scr01_V1_Call?) -> Void)?

    /// This install's id for the companion (WatchCallsRequest.client_id): auto-answer
    /// names the client that should join the call's audio.
    static let clientID: String = {
        if let id = UserDefaults.standard.string(forKey: "companionClientID"), !id.isEmpty { return id }
        let id = UUID().uuidString
        UserDefaults.standard.set(id, forKey: "companionClientID")
        return id
    }()

    #if os(iOS)
    /// iOS: call audio only starts while the app is active.
    @ObservationIgnored private var isAppActive = true

    private func watchAppState() {
        let center = NotificationCenter.default
        for (name, active) in [
            (UIApplication.didBecomeActiveNotification, true),
            (UIApplication.didEnterBackgroundNotification, false),
        ] {
            center.addObserver(forName: name, object: nil, queue: .main) { [weak self] _ in
                MainActor.assumeIsolated {
                    guard let self, self.isAppActive != active else { return }
                    self.isAppActive = active
                    self.reopenCallsWatch()
                }
            }
        }
    }
    #endif

    /// Whether this device tells the companion it plays call audio now.
    private var wantsCallAudio: Bool {
        #if os(iOS)
        canUseCallAudio && isAppActive
        #else
        canUseCallAudio
        #endif
    }

    /// Whether the companion carries this call's audio. Older companions don't say:
    /// then it is assumed, as before.
    func carriesAudio(_ call: Scr01_V1_Call) -> Bool {
        #if DEBUG
        if simulatesCallAudio { return true }
        #endif
        return companionCapabilities?.callPolicy == true ? call.callAudio : true
    }

    /// Whether answering here would bring the call's audio here.
    func canAnswerWithAudio(_ call: Scr01_V1_Call) -> Bool {
        canUseCallAudio && carriesAudio(call)
    }

    /// Whether the companion can decline, hang up and dial.
    var canCall: Bool { companionCapabilities?.calls == true && companionLogin != nil }

    /// This device as the call's speaker and microphone.
    let callAudio = CallAudio()

    /// Whether the companion carries the call's audio (root, set up and armed).
    var canUseCallAudio: Bool {
        #if DEBUG
        if simulatesCallAudio { return true }
        #endif
        return companionCapabilities?.callAudio == true && companionLogin != nil
    }

    #if DEBUG
    /// Debug builds' `-SimulateActiveCall`: the in-call controls without a companion.
    @ObservationIgnored var simulatesCallAudio = false
    #endif

    /// This device placed or answered the call: its audio joins once it is active.
    /// Other devices offer "Use This Device for Audio" instead.
    @ObservationIgnored private var joinsNextActiveCall = false
    @ObservationIgnored private var joinExpiry: Task<Void, Never>?
    /// The ringing call (its since) whose audio this device joined for auto-answer.
    @ObservationIgnored private var autoAnswerJoin: Int64?

    private func setCall(_ new: Scr01_V1_Call?) {
        let value = new.flatMap { Self.shownStates.contains($0.state) ? $0 : nil }
        guard value != call else { return }
        let ended = call != nil && value == nil
        // A failure that landed after the last call ended is not this call's: it would
        // show here and keep this call's audio from joining.
        if call == nil, value != nil { callAudio.clearFailure() }
        call = value
        onCallChanged?(value)
        joinForAutoAnswer()
        joinIfWanted()
        // Not callAudio.leave(): a dropped watch stream also gets here, mid-call. The
        // CallAudio stream's own end is the signal.
        if value == nil {
            callAudio.clearFailure()
            expireJoin()
            reopenCallsWatch()
        } else {
            joinExpiry?.cancel()
        }
        // The call is in the log now, and the network may move back.
        if ended {
            Task {
                await loadRecentCalls()
                await refreshNetwork()
            }
            networkRefresh?.cancel()
            networkRefresh = Task { [weak self] in
                // A hold is released 2 s after the call, and the move back to 5G SA
                // takes up to 15 s more.
                try? await Task.sleep(for: .seconds(20))
                guard !Task.isCancelled, let self, self.call == nil else { return }
                await self.refreshNetwork()
            }
        }
    }

    @ObservationIgnored private var networkRefresh: Task<Void, Never>?
    private static let shownStates: Set<Scr01_V1_Call.State> = [.ringing, .active, .preparing]

    /// The companion picked this device to answer by itself: its audio waits for the
    /// call from now, which is what lets the companion answer. Left again when the
    /// companion gives up on answering.
    private func joinForAutoAnswer() {
        // No call: the stream may have dropped (a companion restart). Decided again
        // when the call is back, whose since may then differ.
        guard let call else { return }
        guard call.state == .ringing else {
            autoAnswerJoin = nil
            return
        }
        let picked = call.autoAnswerAtMs > 0 && call.autoAnswerClient == Self.clientID
        if picked, carriesAudio(call), canUseCallAudio, callAudio.state == .idle, let login = companionLogin {
            joinsNextActiveCall = false
            autoAnswerJoin = call.sinceMs
            callAudio.join(login: login)
        } else if !picked, autoAnswerJoin != nil {
            autoAnswerJoin = nil
            if callAudio.state != .idle { callAudio.leave() }
        }
    }

    private func joinIfWanted() {
        guard call?.state == .active, joinsNextActiveCall, canUseCallAudio, callAudio.state == .idle,
              let login = companionLogin else { return }
        joinsNextActiveCall = false
        callAudio.join(login: login)
    }

    /// Without a call for 10 s, a placed or answered call is not coming back.
    private func expireJoin() {
        guard joinsNextActiveCall else { return }
        joinExpiry?.cancel()
        joinExpiry = Task { [weak self] in
            try? await Task.sleep(for: .seconds(10))
            guard !Task.isCancelled, let self, self.call == nil else { return }
            self.joinsNextActiveCall = false
        }
    }

    /// Plays and records the active call here, though another device placed it.
    func useThisDeviceForAudio() {
        guard let login = companionLogin else { return }
        callAudio.join(login: login)
    }

    /// The SCR01's recent calls, newest first, when loaded.
    private(set) var recentCalls: [Scr01_V1_CallLogEntry] = []
    private(set) var recentCallsError: String?

    func loadRecentCalls() async {
        guard let login = companionLogin, canCall else { return }
        do {
            recentCalls = try await Core.companionListCalls(login, limit: 100)
            recentCallsError = nil
        } catch {
            recentCallsError = Self.message(error)
        }
    }

    /// Declines the ringing call or hangs up the connected one.
    func endCall() async -> String? {
        guard let login = companionLogin else { return String(localized: "Not signed in to the companion.") }
        do {
            // Also cancels a call still waiting for LTE.
            _ = try await Core.companionEndCall(login)
            joinsNextActiveCall = false
            autoAnswerJoin = nil
            if callAudio.state != .idle { callAudio.leave() }
            return nil
        } catch {
            return Self.message(error)
        }
    }

    /// Answers the ringing call, with this device's audio when the companion has it.
    func answerCall() async -> String? {
        guard let login = companionLogin else { return String(localized: "Not signed in to the companion.") }
        let ringing = call
        joinsNextActiveCall = true
        do {
            guard try await Core.companionAnswerCall(login).answered else {
                joinsNextActiveCall = false
                return String(localized: "No call is ringing.")
            }
            autoAnswerJoin = nil
            // A companion that says it carries the call holds the audio stream until
            // media starts: join now rather than when the call shows as active.
            if let ringing, companionCapabilities?.callPolicy == true, canAnswerWithAudio(ringing) {
                joinsNextActiveCall = false
                callAudio.join(login: login)
            } else {
                joinIfWanted()
            }
            return nil
        } catch {
            joinsNextActiveCall = false
            return Self.message(error)
        }
    }

    /// Dials a number from the SCR01. Nil when it went through, or why not.
    func placeCall(_ number: String) async -> String? {
        guard let login = companionLogin else { return String(localized: "Not signed in to the companion.") }
        // Before the call: PlaceCall returns once it is already active.
        joinsNextActiveCall = true
        do {
            try await Core.companionPlaceCall(login, number: number)
            joinIfWanted()
            return nil
        } catch {
            joinsNextActiveCall = false
            // Cancelled while waiting for LTE: what the user asked for.
            if String(describing: error).contains("code = Canceled") { return nil }
            return Self.message(error)
        }
    }

    // MARK: Network mode and call policy

    /// The SCR01's network mode and radio, from a companion with call_policy.
    private(set) var network: Scr01_V1_CellularNetwork?
    private(set) var callPolicy: Scr01_V1_CallPolicy?
    private(set) var callSettingsError: String?

    func refreshCallSettings() async {
        await refreshNetwork()
        await refreshCallPolicy()
    }

    func refreshNetwork() async {
        guard let login = companionLogin, companionCapabilities?.callPolicy == true else {
            network = nil
            return
        }
        do {
            network = try await Core.companionNetworkMode(login)
            callSettingsError = nil
        } catch {
            callSettingsError = Self.message(error)
        }
    }

    func refreshCallPolicy() async {
        guard let login = companionLogin, companionCapabilities?.callPolicy == true, canCall else {
            callPolicy = nil
            return
        }
        do {
            callPolicy = try await Core.companionCallPolicy(login)
            callSettingsError = nil
        } catch {
            callSettingsError = Self.message(error)
        }
    }

    /// Saves the network mode on the SCR01. Nil when saved, or why not.
    func setNetworkMode(_ mode: Scr01_V1_NetworkMode, confirmNROnly: Bool = false) async -> String? {
        guard let login = companionLogin else { return String(localized: "Not signed in to the companion.") }
        do {
            network = try await Core.companionSetNetworkMode(login, mode: mode, confirmNROnly: confirmNROnly)
            return nil
        } catch {
            await refreshNetwork()
            return Self.message(error)
        }
    }

    /// Saves the whole call policy on the companion. Nil when saved, or why not.
    func setCallPolicy(_ policy: Scr01_V1_CallPolicy) async -> String? {
        guard let login = companionLogin else { return String(localized: "Not signed in to the companion.") }
        let previous = callPolicy
        // Shown at once; put back when the companion refuses.
        callPolicy = policy
        do {
            callPolicy = try await Core.companionSetCallPolicy(login, policy)
            return nil
        } catch {
            callPolicy = previous
            return Self.message(error)
        }
    }

    /// An error as a person reads it: the companion's own words, without gRPC's
    /// "rpc error: code = … desc =" in front.
    static func message(_ error: Error) -> String {
        let text = String(describing: error)
        guard let range = text.range(of: "desc = ") else { return text }
        return String(text[range.upperBound...]).trimmingCharacters(in: .whitespacesAndNewlines)
    }

    /// Whether a reprobe of root is under way.
    private(set) var isReprobingRoot = false

    /// Has the companion ask su again now, after the user granted it in KernelSU, and
    /// takes its answer (root, or why not).
    func reprobeRoot() async {
        guard let login = companionLogin, !isReprobingRoot else { return }
        isReprobingRoot = true
        defer { isReprobingRoot = false }
        do {
            let answer = try await Core.companionReprobeRoot(login)
            companionCapabilities = answer.capabilities
            companionError = nil
        } catch {
            companionError = String(describing: error)
        }
    }

    /// Tries the companion again now, from the start of the backoff: the user asked,
    /// the network changed, or the Mac woke.
    func retryCompanionNow() {
        companionFailures = 0
        companionRetryAt = nil
        if pollTask == nil {
            start()
        } else {
            nextRefresh = .distantPast
        }
    }

    func stop() {
        // The companion keeps polling while ADB is off.
        if companionLogin != nil {
            state = .off
            return
        }
        pollTask?.cancel()
        pollTask = nil
        stopWatching()
        state = .off
        messages = []
        radio = nil
        battery = nil
        telephony = nil
        radioHistory = []
        lastMessageID = nil
    }

    func refreshNow() {
        Task { await refresh() }
    }

    func locateTool() {
        #if os(macOS) && ADB_SUPPORT
        toolPath = ADBRunner.locate()?.path
        scrcpyPath = ADBRunner.locateScrcpy()?.path
        #endif
    }

    /// scrcpy, for the screen over ADB; nil when not installed (or without ADB).
    private(set) var scrcpyPath: String?

    #if os(macOS) && ADB_SUPPORT
    /// Opens scrcpy's own window on the SCR01's screen, with mouse and keyboard.
    func mirrorScreen() -> String? {
        guard let scrcpyPath, let toolPath, let device else {
            return String(localized: "Install scrcpy: brew install scrcpy")
        }
        let process = Process()
        process.executableURL = URL(fileURLWithPath: scrcpyPath)
        process.arguments = ["--serial", device.serial, "--window-title", "SCR01"]
        var environment = ProcessInfo.processInfo.environment
        // The same adb, so scrcpy does not start a second server.
        environment["ADB"] = toolPath
        process.environment = environment
        process.standardOutput = FileHandle.nullDevice
        process.standardError = FileHandle.nullDevice
        do {
            try process.run()
            return nil
        } catch {
            return error.localizedDescription
        }
    }
    #endif

    /// Whether a device is an SCR01, or the one the user chose.
    func isUsable(_ device: ADBDevice) -> Bool {
        device.state == .device && (device.scr01 || device.serial == chosenSerial)
    }

    func choose(_ device: ADBDevice) {
        chosenSerial = device.serial
        state = .connected(device)
    }

    #if os(macOS) && ADB_SUPPORT
    private var runner: ADBRunner? {
        toolPath.map { ADBRunner(executable: URL(fileURLWithPath: $0)) }
    }

    /// Lists devices and sets `state` from them. The setup assistant polls this.
    @discardableResult
    func scan(reconnect: Bool = false) async -> [ADBDevice] {
        if toolPath == nil { locateTool() }
        guard let runner else {
            state = .toolMissing
            devices = []
            return []
        }

        var found = (try? await runner.devices()) ?? []
        if reconnect, usesWireless, !found.contains(where: isUsable) {
            _ = try? await runner.run(["connect", "\(wirelessHost):\(Self.wirelessPort)"], timeout: 5)
            found = (try? await runner.devices()) ?? []
        }
        devices = found

        if let device = found.first(where: isUsable) {
            state = .connected(device)
        } else if found.contains(where: { $0.state == .unauthorized }) {
            state = .unauthorized
        } else if found.contains(where: { $0.state == .offline }) {
            state = .offline
        } else {
            state = .noDevice
        }
        return found
    }

    /// Switches the USB-connected SCR01 to ADB over Wi‑Fi and connects to it.
    /// It lasts until the SCR01 restarts.
    func enableWireless() async -> Result<String, ADBRunner.RunError> {
        guard let runner, let device = devices.first(where: { isUsable($0) && !$0.wireless }) else {
            return .failure(.failed(String(localized: "Connect the SCR01 with a USB cable first.")))
        }
        do {
            let tcpip = try await runner.run(["-s", device.serial, "tcpip", "\(Self.wirelessPort)"])
            if tcpip.status != 0 {
                return .failure(.failed(tcpip.text.trimmingCharacters(in: .whitespacesAndNewlines)))
            }
            // adbd restarts on the device before it listens.
            try? await Task.sleep(for: .seconds(2))
            let target = "\(wirelessHost):\(Self.wirelessPort)"
            let connect = try await runner.run(["connect", target], timeout: 10)
            let text = connect.text.trimmingCharacters(in: .whitespacesAndNewlines)
            guard text.contains("connected to") else {
                return .failure(.failed(text.isEmpty ? String(localized: "Could not connect to \(target).") : text))
            }
            usesWireless = true
            await scan()
            return .success(text)
        } catch let error as ADBRunner.RunError {
            return .failure(error)
        } catch {
            return .failure(.failed(error.localizedDescription))
        }
    }

    /// Turns the SCR01's screen off, so its web API answers again (it refuses while
    /// the screen is on). Only on the user's request.
    func turnScreenOff() async {
        guard let runner, let device else { return }
        _ = try? await runner.shell(device.serial, Core.androidCommands.screenOff)
    }

    #endif

    private func refresh() async {
        guard !isRefreshing else { return }
        isRefreshing = true
        defer { isRefreshing = false }

        if let companionLogin, await refreshTryingGateway(companionLogin) {
            lastUpdated = Date()
            // ADB still counts for the tier, and for root over ADB.
            #if os(macOS) && ADB_SUPPORT
            if isEnabled {
                await scan(reconnect: true)
                await probeADBRoot()
            }
            #endif
            return
        }
        #if os(macOS) && ADB_SUPPORT
        if isEnabled { await refreshOverADB() }
        #endif
    }

    /// The companion at its address, and when it doesn't answer there, at the gateway:
    /// kept once it answers there.
    private func refreshTryingGateway(_ login: Scr01_V1_CompanionLogin) async -> Bool {
        if await localNetworkDenied(login.address) { return false }
        if await refresh(from: login) { return true }
        guard !usesGateway, !foundAtGateway, let gatewayAddress, gatewayAddress != login.address else {
            return false
        }
        if await localNetworkDenied(gatewayAddress) { return false }
        var atGateway = login
        atGateway.address = gatewayAddress
        atGateway.fingerprint = companionPins[gatewayAddress] ?? ""
        let failure = companionError
        let failures = companionFailures
        if await refresh(from: atGateway) {
            foundAtGateway = true
            return true
        }
        // Report the SCR01's address's failure, and count the attempt once.
        companionError = failure
        companionFailures = failures
        return false
    }

    /// Whether the system holds this app back from the local network, asked through
    /// Network.framework until the companion answers once: that also makes the system
    /// ask for access, which the Go core's sockets don't.
    private func localNetworkDenied(_ address: String) async -> Bool {
        guard companionCapabilities == nil else { return false }
        guard await LocalNetwork.access(host: address, port: 50551) == .denied else { return false }
        companionCapabilities = nil
        companionError = String(localized: "SCR01 Tray isn't allowed on the local network. Turn it on in System Settings › Privacy & Security › Local Network.")
        companionFailures += 1
        stopWatching()
        return true
    }

    /// False when the companion did not answer, so ADB can try.
    private func refresh(from login: Scr01_V1_CompanionLogin) async -> Bool {
        do {
            let answer = try await Core.companionCapabilities(login)
            let capabilities = answer.capabilities
            if login.fingerprint.isEmpty, !answer.fingerprint.isEmpty {
                companionPins[login.address] = answer.fingerprint
            }
            companionCapabilities = capabilities
            companionError = nil
            companionFailures = 0
            companionRetryAt = nil
            var login = login
            login.fingerprint = answer.fingerprint
            let key = Self.watchKey(login, messages: capabilities.messages, device: capabilities.deviceReadings) + "|\(capabilities.calls)"
            // The streams keep the readings and messages current: no need to ask.
            if key == watchKey, isLive {
                // Call audio may have come or gone: only the calls stream says so.
                reopenCallsWatch()
                return true
            }
            apply(try await Core.companionStatus(login))
            if capabilities.messages {
                apply(try await Core.companionMessages(login, limit: 200))
                messagesError = nil
            } else {
                messagesError = String(localized: "The companion can't read messages. Install it again from Settings › ADB to grant access.")
            }
            watch(login, messages: capabilities.messages, device: capabilities.deviceReadings, calls: capabilities.calls, key: key)
            return true
        } catch {
            companionCapabilities = nil
            companionError = String(describing: error)
            companionFailures += 1
            stopWatching()
            return false
        }
    }

    private static func watchKey(_ login: Scr01_V1_CompanionLogin, messages: Bool, device: Bool) -> String {
        "\(login.address)|\(login.fingerprint)|\(login.password.hashValue)|\(messages)|\(device)"
    }

    /// Opens the companion's streams. When one ends (the companion restarted, Wi‑Fi
    /// dropped), the next poll opens them again.
    private func watch(_ login: Scr01_V1_CompanionLogin, messages: Bool, device: Bool, calls: Bool, key: String) {
        stopWatching()
        watchKey = key
        watchLogin = login
        let request = Core.companionRequest(login)
        if calls {
            watchCalls(login, key: key)
        }
        if device {
            let readings = CoreStream<Scr01_V1_FetchResponse>("companion.watchDevice", request)
            watchTasks.append(Task { [weak self] in
                for await event in readings.events {
                    guard let self, case .message(let reading) = event else { continue }
                    self.deviceReadingsLive = true
                    self.onDeviceReading?(reading)
                }
                readings.close()
                self?.streamEnded(key)
            })
        }
        let status = CoreStream<Scr01_V1_AndroidStatus>("companion.watchStatus", request)
        watchTasks.append(Task { [weak self] in
            for await event in status.events {
                guard let self, case .message(let reading) = event else { continue }
                self.apply(reading)
                self.isLive = true
                self.lastUpdated = Date()
            }
            status.close()
            self?.streamEnded(key)
        })
        guard messages else { return }
        let incoming = CoreStream<SMSMessage>("companion.watchMessages", request)
        watchTasks.append(Task { [weak self] in
            for await event in incoming.events {
                guard let self, case .message(let message) = event else { continue }
                self.arrived(message)
            }
            incoming.close()
            self?.streamEnded(key)
        })
    }

    /// The login the streams were opened with (its fingerprint pinned).
    private var watchLogin: Scr01_V1_CompanionLogin?
    /// companion.watchCalls, on its own task: it is opened again when this device starts
    /// or stops playing call audio, without dropping the call shown.
    private var callsTask: Task<Void, Never>?
    private var callsKey: String?

    private func watchCalls(_ login: Scr01_V1_CompanionLogin, key: String) {
        let audio = wantsCallAudio
        let callsKey = "\(key)|\(audio)"
        guard callsKey != self.callsKey else { return }
        callsTask?.cancel()
        self.callsKey = callsKey
        let changes = CoreStream<Scr01_V1_Call>(
            "companion.watchCalls",
            Core.companionWatchCallsRequest(login, callAudio: audio, clientID: Self.clientID)
        )
        callsTask = Task { [weak self] in
            for await event in changes.events {
                guard let self, case .message(let call) = event else { continue }
                self.setCall(call)
            }
            changes.close()
            // Replaced by a newer calls stream, or stopped: not a dropped connection.
            guard !Task.isCancelled else { return }
            self?.streamEnded(key)
        }
    }

    /// Not while this device plays or waits for the call's audio: auto-answer counts on
    /// its watcher, and the change waits for the call to end. Otherwise at once, so an
    /// iOS app sent to the background while a call rings stops being picked to answer.
    private func reopenCallsWatch() {
        guard call == nil || !callAudio.isJoined, let watchKey, let watchLogin,
              companionCapabilities?.calls == true else { return }
        watchCalls(watchLogin, key: watchKey)
    }

    /// A stream ended (the companion restarted, Wi‑Fi dropped): reconnect in a couple
    /// of seconds rather than at the next poll.
    private func streamEnded(_ key: String) {
        guard key == watchKey else { return }
        stopWatching()
        nextRefresh = min(nextRefresh, Date().addingTimeInterval(2))
    }

    private func stopWatching() {
        for task in watchTasks { task.cancel() }
        watchTasks = []
        callsTask?.cancel()
        callsTask = nil
        callsKey = nil
        watchKey = nil
        watchLogin = nil
        isLive = false
        setCall(nil)
        if deviceReadingsLive {
            deviceReadingsLive = false
            onDeviceReadingsEnded?()
        }
    }

    /// One message from the stream: newer than any the list had.
    private func arrived(_ message: SMSMessage) {
        guard !messages.contains(where: { $0.id == message.id }) else { return }
        apply([message] + messages)
    }

    private func apply(_ status: Scr01_V1_AndroidStatus) {
        battery = status.hasBattery ? status.battery : nil
        telephony = status.hasTelephony ? status.telephony : nil
        radio = status.hasRadio ? status.radio : nil
        if let radio { record(radio) }
    }

    #if os(macOS) && ADB_SUPPORT
    private func probeADBRoot(force: Bool = false) async {
        guard let runner, let device else {
            adbRoot = false
            adbRootSerial = nil
            return
        }
        guard force || adbRootSerial != device.serial else { return }
        adbRootSerial = device.serial
        let output = try? await runner.shell(device.serial, "su -c 'id -u' 2>/dev/null", timeout: 8)
        adbRoot = output?.trimmingCharacters(in: .whitespacesAndNewlines) == "0"
    }

    /// Asks su again, e.g. after the user allowed the shell in KernelSU.
    func recheckADBRoot() async {
        await probeADBRoot(force: true)
    }

    private func refreshOverADB() async {
        await scan(reconnect: true)
        await probeADBRoot()
        guard let runner, let device else {
            radio = nil
            battery = nil
            telephony = nil
            return
        }

        // One shell for the readings, as each `adb shell` costs a round trip. The
        // commands and their parsing are the companion's too (internal/android).
        let commands = Core.androidCommands
        let split = "__SCR01_SPLIT__"
        if let output = try? await runner.shell(
            device.serial,
            "\(commands.battery); echo \(split); \(commands.telephonyRegistry); echo \(split); \(commands.props)"
        ) {
            let parts = output.components(separatedBy: split)
            apply(Core.parseStatus(
                battery: parts[0],
                registry: parts.count > 1 ? parts[1] : "",
                props: parts.count > 2 ? parts[2] : ""
            ))
        }

        do {
            let text = try await runner.shell(device.serial, commands.messages, timeout: 20)
            let parsed = Core.parseMessages(text)
            if parsed.denied.isEmpty {
                apply(Array(parsed.messages.prefix(200)))
                messagesError = nil
            } else {
                messagesError = String(localized: "The SCR01 does not let ADB read messages: \(parsed.denied)")
            }
        } catch {
            messagesError = error.localizedDescription
        }

        lastUpdated = Date()
    }

    // MARK: Companion over ADB

    static let companionPackage = "me.alex4386.utils.scr01tray.companion"

    /// Installs the companion on the SCR01 connected over ADB, grants what it needs,
    /// and starts it. No pairing: clients sign in with the admin password.
    func installCompanion(apk given: URL? = nil) async -> Result<Void, ADBRunner.RunError> {
        guard let runner, let device else {
            return .failure(.failed(String(localized: "Connect the SCR01 over ADB first.")))
        }
        guard let apk = given ?? Self.bundledCompanion?.apk else {
            return .failure(.failed(String(localized: "This build has no companion app.")))
        }
        do {
            // -g grants its runtime permissions (SMS) at install.
            let install = try await runner.run(["-s", device.serial, "install", "-r", "-g", apk.path], timeout: 120)
            guard install.text.contains("Success") else {
                return .failure(.failed(install.text.trimmingCharacters(in: .whitespacesAndNewlines)))
            }
            // For dumpsys, without root. Only adb can grant it. And off Doze's list, so
            // its background service keeps serving.
            _ = try await runner.shell(device.serial, "pm grant \(Self.companionPackage) android.permission.DUMP")
            // For Android's own count of mobile data (NetworkStatsManager), which goes
            // on when the SCR01's web page refuses.
            _ = try await runner.shell(device.serial, "appops set \(Self.companionPackage) GET_USAGE_STATS allow")
            _ = try await runner.shell(device.serial, "cmd deviceidle whitelist +\(Self.companionPackage)")
            // Updates without root or ADB: Android's installer, opened by itself. Android
            // kills the app whenever REQUEST_INSTALL_PACKAGES changes, and drops the
            // restart that follows an update: so only when not allowed yet, and before
            // starting it.
            for op in ["REQUEST_INSTALL_PACKAGES", "SYSTEM_ALERT_WINDOW"] {
                let current = try await runner.shell(device.serial, "appops get \(Self.companionPackage) \(op)")
                if !current.contains("allow") {
                    _ = try await runner.shell(device.serial, "appops set \(Self.companionPackage) \(op) allow")
                }
            }

            // Start it now; after this it starts by itself at boot and after updates.
            // The service takes starts from holders of DUMP: adb's shell and the system.
            // A refusal can come on stderr alone, which shell() throws.
            let started = (try? await runner.shell(
                device.serial,
                "am start-foreground-service -n \(Self.companionPackage)/.CompanionService 2>&1"
            )) ?? "Error"
            if started.contains("Error") || started.contains("Denial") {
                // An older companion, whose service takes no start from adb: open its app.
                _ = try await runner.shell(device.serial, "am start -n \(Self.companionPackage)/.MainActivity")
            }
            companionCapabilities = nil
            start()
            refreshNow()
            return .success(())
        } catch let error as ADBRunner.RunError {
            return .failure(error)
        } catch {
            return .failure(.failed(error.localizedDescription))
        }
    }

    #else
    @discardableResult
    func scan(reconnect: Bool = false) async -> [ADBDevice] { [] }
    func turnScreenOff() async {}
    #endif

    private func apply(_ newMessages: [SMSMessage]) {
        let newestID = newMessages.map(\.id).max()
        defer {
            messages = newMessages
            if let newestID { lastMessageID = max(lastMessageID ?? newestID, newestID) }
        }
        // The first read only sets the mark: what is already there is not news.
        guard let lastMessageID else { return }
        let fresh = newMessages.filter { $0.id > lastMessageID }
        guard !fresh.isEmpty, AlertPreferences.isOn(.messages) else { return }
        for message in fresh.prefix(3) {
            notifier.post(Notifier.Change(
                id: "sms-\(message.id)",
                title: message.address.isEmpty ? String(localized: "New message") : message.address,
                body: message.body
            ))
        }
    }

    private func record(_ metrics: RadioMetrics) {
        guard let rsrp = metrics.primary?.value(.rsrp) else { return }
        let now = Date()
        radioHistory.append(RadioSample(date: now, rsrp: rsrp, sinr: metrics.primary?.value(.sinr)))
        let cutoff = now.addingTimeInterval(-3600)
        radioHistory.removeAll { $0.date < cutoff }
    }
}
