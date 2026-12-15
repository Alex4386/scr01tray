import Foundation
import Network
import Observation
import os
#if os(iOS)
import UIKit
#endif
#if os(macOS)
import SystemConfiguration
#endif

struct RadioSample: Identifiable, Equatable, Sendable {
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
    /// The last hour of RSRP for the chart: at most one point per 5 s, bucketed to at
    /// most 240 points. Changes at most once per 5 s, not with every reading.
    private(set) var radioChart: [RadioSample] = []
    @ObservationIgnored private var radioRecorder = HistoryRecorder<RadioSample>()
    private(set) var lastUpdated: Date?

    var device: ADBDevice? { state.device }

    /// The companion's answer to the last poll; nil when it is not paired or did not answer.
    private(set) var companionCapabilities: Scr01_V1_Capabilities?
    private(set) var companionError: String?

    /// Whether radio, battery and messages have a source right now.
    var hasReadings: Bool { companionCapabilities != nil || device != nil }

    /// The last fingerprint the SCR01's companion answered with, pinned, at its own
    /// address: a companion entry without a pin of its own uses it (ConnectionStore),
    /// instead of trusting a first answer over the internet.
    private var knownFingerprint: String? {
        get { UserDefaults.standard.string(forKey: ConnectionStore.knownFingerprintKey).flatMap { $0.isEmpty ? nil : $0 } }
        set { UserDefaults.standard.set(newValue, forKey: ConnectionStore.knownFingerprintKey) }
    }

    // MARK: Connection

    /// The saved connections and the one in use.
    let connections: ConnectionStore

    /// The connection in use is a Companion (Remote) entry.
    var isRemote: Bool { connections.active?.kind == .companion }
    /// The connection in use is a Router entry: only then is anything sent to the
    /// router's address (ADB, the companion there or at the gateway).
    var isRouter: Bool { connections.active?.kind == .router }
    /// The companion's address when a companion entry is in use.
    var remoteCompanion: RemoteCompanion? { isRemote ? connections.activeRemote : nil }

    /// ADB is used: the disk image build, switched on, and a router in use.
    var usesADB: Bool { Self.isSupported && isEnabled && isRouter }

    /// The SCR01's admin password for the remote companion: its own, else the router
    /// entry's (set up at home). Cached by ConnectionStore.
    var remotePassword: String? {
        guard isRemote, let active = connections.active else { return nil }
        return connections.password(for: active.id)
    }

    /// The certificate pinned for the remote companion; nil until one is trusted.
    var remotePin: String? {
        guard isRemote, let active = connections.active else { return nil }
        return connections.effectivePin(for: active)
    }

    /// Why there is no login for a companion entry; nil when there is one, or for a router.
    var remoteLoginProblem: CompanionFailure? {
        guard isRemote else { return nil }
        guard remoteCompanion != nil, remotePassword != nil else { return .notSet }
        return remotePin == nil ? .notTrusted : nil
    }

    /// The certificate pinned for where the companion is reached through a router:
    /// the router entry's own at its host, the gateway's by address.
    private func routerPin(_ address: String) -> String {
        guard let active = connections.active, active.kind == .router else { return "" }
        if address == ConnectionStore.routerHost(of: active) { return active.fingerprint }
        return connections.gatewayPin(address) ?? ""
    }

    /// How to reach the companion: the router's address (or the gateway), or the
    /// companion entry's address, and the admin password from Settings › Connection. No
    /// pairing: the companion checks the password with the SCR01's web page. Nil with
    /// no connection in use, without a password, and for a companion entry without a
    /// trusted certificate: nothing is sent unpinned over another network.
    var companionLogin: Scr01_V1_CompanionLogin? {
        guard let active = connections.active else { return nil }
        var login = Scr01_V1_CompanionLogin()
        if active.kind == .companion {
            guard let remote = remoteCompanion, let password = remotePassword, let pin = remotePin else { return nil }
            login.address = remote.address
            login.fingerprint = pin
            login.password = password
            login.requirePin = true
        } else {
            guard let password = connections.password(for: active.id) else { return nil }
            login.address = companionAddress
            login.fingerprint = routerPin(companionAddress)
            login.password = password
        }
        login.clientName = Self.clientName
        return login
    }

    /// The companion's state, for DeviceStore in remote mode (the page decides in router
    /// mode).
    enum CompanionState: Equatable {
        case connecting
        case live
        case failed(CompanionFailure)
    }

    /// Why the companion did not answer, from the Go core's error kinds.
    enum CompanionFailure: Equatable {
        case notSet
        case unreachable(String)
        case wrongPassword
        case signInLimited(until: Date)
        case certificateChanged
        case notTrusted
        case other(String)
    }

    @ObservationIgnored var onCompanionState: ((CompanionState) -> Void)?
    /// Remote mode, a companion without device readings: an Android reading came, for
    /// DeviceStore to build the status from.
    @ObservationIgnored var onAndroidReading: (() -> Void)?

    /// The last failure, kept until the companion answers.
    private(set) var companionFailure: CompanionFailure?
    /// The companion refused the password: it is not tried again until the password
    /// changes or the user asks, so the poll does not lock itself out.
    private(set) var companionPasswordRejected = false
    /// While the companion holds sign-in back.
    private(set) var signInLimitedUntil: Date?

    private static let log = Logger(subsystem: Bundle.main.bundleIdentifier ?? "SCR01Tray", category: "CallAudio")

    /// The failure an error from the Go core stands for.
    static func failure(_ error: Error) -> CompanionFailure {
        let text = message(error)
        guard let failure = error as? Core.Failure else { return .other(text) }
        switch failure.kind {
        case .unreachable: return .unreachable(text)
        case .wrongPassword: return .wrongPassword
        case .signInLimited: return .signInLimited(until: Date().addingTimeInterval(failure.retryAfter ?? 60))
        case .certificateChanged: return .certificateChanged
        case .notTrusted: return .notTrusted
        default:
            return failure.description.contains("certificate changed") ? .certificateChanged : .other(text)
        }
    }

    /// The SCR01's admin password changed in Settings: try the companion with it now.
    func companionPasswordChanged() {
        companionPasswordRejected = false
        retryCompanionNow()
    }

    /// Trusts this certificate for a companion entry (compared with the companion's
    /// screen), and connects when it is the one in use.
    func trustCompanion(fingerprint: String, for id: String) {
        guard !fingerprint.isEmpty else { return }
        connections.update(id) { $0.fingerprint = fingerprint.lowercased() }
        guard connections.active?.id == id else { return }
        companionFailure = nil
        companionError = nil
        retryCompanionNow()
    }

    /// The connection in use changed: drop what was connected and start again.
    func connectionChanged() {
        // A refresh still in flight was for the previous connection: it drops its answer.
        connectionGeneration += 1
        onConnectionChanged?()
        stopWatching()
        stopClientStateRenewal()
        messagesStore.disconnect()
        companionCapabilities = nil
        companionError = nil
        companionFailure = nil
        companionFailures = 0
        companionRetryAt = nil
        companionPasswordRejected = false
        signInLimitedUntil = nil
        foundAtGateway = false
        messages = []
        messagesError = nil
        radio = nil
        battery = nil
        telephony = nil
        radioRecorder.reset()
        radioChart = []
        recentCalls = []
        network = nil
        callPolicy = nil
        lastMessageID = nil
        if callAudio.state != .idle { callAudio.leave() }
        if !isRouter { state = .off }
        start()
        retryCompanionNow()
    }

    /// This device's name, for the companion's list of clients. Once: on the Mac from
    /// SystemConfiguration (no network; Host.current() resolves names and can block).
    private static let clientName: String = {
        #if os(macOS)
        (SCDynamicStoreCopyComputerName(nil, nil) as String?) ?? "Mac"
        #else
        UIDevice.current.name
        #endif
    }()

    /// Whether the last answer failed on the certificate: the companion was reinstalled,
    /// or something else answers at its address.
    var companionCertificateChanged: Bool {
        companionFailure == .certificateChanged
    }

    /// Trusts the companion's certificate again on the next connection: after
    /// reinstalling it. In remote mode this leaves no pin: Settings then shows the
    /// certificate to compare before anything is sent.
    func forgetCompanionCertificate() {
        if let active = connections.active {
            if active.kind == .companion || companionAddress == ConnectionStore.routerHost(of: active) {
                connections.update(active.id) { $0.fingerprint = "" }
            } else {
                connections.forgetGatewayPin(companionAddress)
            }
        }
        knownFingerprint = nil
        companionCapabilities = nil
        companionError = nil
        companionFailure = nil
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
        if usesADB, let toolPath, let device {
            adbShell = .adb(executable: toolPath, serial: device.serial, root: adbRoot)
        }
        #endif
        if case .companion(_, root: true)? = companion { return companion }
        if case .adb(_, _, root: true)? = adbShell { return adbShell }
        return companion ?? adbShell
    }
    var unreadCount: Int {
        messagesStore.isConnected ? messagesStore.unreadCount : messages.filter { !$0.read }.count
    }

    /// Conversations, sending and marking read, with a companion that serves them.
    let messagesStore: MessagesStore

    private var pollTask: Task<Void, Never>?
    /// When the poll loop next runs: moved earlier to retry the companion now.
    private var nextRefresh = Date.distantPast
    /// Companion attempts that failed in a row, for the backoff.
    private var companionFailures = 0
    /// When the next attempt to reach the companion is due, while it can't be reached.
    private(set) var companionRetryAt: Date?
    private var isRefreshing = false
    /// Bumped when the connection in use changes, so a refresh in flight can tell.
    private var connectionGeneration = 0

    /// The connection a refresh started for. Its answers are used only while it is
    /// still the one in use (and, for a router, no network change came since).
    private struct RefreshToken {
        let connection: Int
        let network: Int
        let id: String
    }

    private func refreshToken() -> RefreshToken? {
        guard let id = connections.active?.id else { return nil }
        return RefreshToken(connection: connectionGeneration, network: connections.networkGeneration, id: id)
    }

    private func isCurrent(_ token: RefreshToken) -> Bool {
        guard token.connection == connectionGeneration, token.id == connections.active?.id else { return false }
        return isRemote || (connections.isSettled && token.network == connections.networkGeneration)
    }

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

    init(messages: MessagesStore, connections: ConnectionStore) {
        messagesStore = messages
        self.connections = connections
        #if os(iOS)
        isForeground = UIApplication.shared.applicationState == .active
        #endif
        locateTool()
        watchGateway()
    }

    /// Whether to reach the companion at the gateway of the network this device is on,
    /// rather than at the router entry's address: for an SCR01 whose Wi‑Fi has another
    /// address. A setting of the router entry in use (Settings › Connection).
    var usesGateway: Bool {
        guard let active = connections.active, active.kind == .router else { return false }
        return active.useGateway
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

    /// The SCR01's address: the router entry in use's host (else the first router
    /// entry's, for ADB's texts). Nothing is sent there unless a router is in use.
    var wirelessHost: String {
        let router = isRouter ? connections.active : connections.firstRouter
        return router.flatMap(ConnectionStore.routerHost(of:)) ?? "192.168.1.1"
    }

    /// A device the user picked by hand, when it does not name itself an SCR01.
    private var chosenSerial: String? {
        get { UserDefaults.standard.string(forKey: "adbSerial") }
        set { UserDefaults.standard.set(newValue, forKey: "adbSerial") }
    }

    func start() {
        guard pollTask == nil, usesADB || isRemote || companionLogin != nil else { return }
        pollTask = Task { [weak self] in
            while !Task.isCancelled {
                // A retry asked for while refresh() runs (the connection changed, a
                // stream ended) moves nextRefresh earlier; keep it.
                self?.nextRefresh = .distantFuture
                await self?.refresh()
                guard let self else { return }
                self.nextRefresh = min(self.nextRefresh, Date().addingTimeInterval(self.nextDelay()))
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
        if let until = signInLimitedUntil, until > Date() {
            companionRetryAt = until
            return until.timeIntervalSinceNow
        }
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

    /// iOS: the app is in the foreground (the scene's phase, set by SCR01TrayApp). Call
    /// audio only starts then, and the companion pushes no ringing call to this iPhone
    /// while it says so on a live calls stream. Always false on the Mac, which gets no
    /// pushes.
    @ObservationIgnored private(set) var isForeground = false

    /// Whether this device tells the companion it plays call audio now.
    private var wantsCallAudio: Bool {
        #if os(iOS)
        canUseCallAudio && isForeground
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
    @ObservationIgnored private var joinsNextActiveCall = false {
        didSet { if !joinsNextActiveCall { joinReason = .manual } }
    }
    /// Why joinsNextActiveCall was set: answered or placed here.
    @ObservationIgnored private var joinReason: CallAudio.JoinReason = .manual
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
            callAudio.join(login: login, reason: .autoAnswer)
        } else if !picked, autoAnswerJoin != nil {
            autoAnswerJoin = nil
            if callAudio.state != .idle { callAudio.leave() }
        }
    }

    private func joinIfWanted() {
        guard call?.state == .active, joinsNextActiveCall, !callAudio.isJoined else { return }
        guard canUseCallAudio, callAudio.state == .idle, let login = companionLogin else {
            // Kept: capabilities that arrive later, or a call audio that goes idle, join then.
            Self.log.info("joinIfWanted: skipped (callAudio capability \(self.companionCapabilities?.callAudio == true, privacy: .public), signed in \(self.companionLogin != nil, privacy: .public), audio \(String(describing: self.callAudio.state), privacy: .public))")
            return
        }
        let reason = joinReason
        joinsNextActiveCall = false
        callAudio.join(login: login, reason: reason)
    }

    #if os(iOS)
    /// CallKit answered a call the companion had already answered (auto-answer picked
    /// this device): joins its audio now, or as soon as capabilities allow.
    func joinAnsweredCallAudio(_ call: Scr01_V1_Call) {
        guard !callAudio.isJoined else { return }
        if canAnswerWithAudio(call), let login = companionLogin {
            callAudio.clearFailure()
            callAudio.join(login: login, reason: .answer)
            return
        }
        Self.log.info("joinAnsweredCallAudio: not now (canAnswerWithAudio \(self.canAnswerWithAudio(call), privacy: .public), carries \(self.carriesAudio(call), privacy: .public)): joining when allowed")
        joinsNextActiveCall = true
        joinReason = .answer
        joinIfWanted()
    }

    /// CallKit activated the session for a call answered here whose audio failed or
    /// never joined: joins it again on the activated session.
    func rejoinCallAudioAfterActivation() {
        guard let call, call.state == .active, !callAudio.isJoined else { return }
        switch callAudio.state {
        case .failed, .idle: break
        default: return
        }
        guard canAnswerWithAudio(call), let login = companionLogin else {
            Self.log.info("rejoin after activation: skipped (canAnswerWithAudio \(self.canAnswerWithAudio(call), privacy: .public))")
            return
        }
        Self.log.info("rejoin after activation (audio \(String(describing: self.callAudio.state), privacy: .public))")
        callAudio.clearFailure()
        callAudio.join(login: login, reason: .answer)
    }
    #endif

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
        callAudio.join(login: login, reason: .manual)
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

    // MARK: Call actions from the UI

    /// iOS: CallKit, when it holds the call, takes the actions below. Set by PhoneCalls.
    @ObservationIgnored weak var callRouter: (any CallRouting)?
    /// iOS: the call CallKit holds now, kept by PhoneCalls. Observed, so the call card
    /// shows Answer and Decline again when CallKit lets go (refused under Do Not Disturb).
    var callKitHold: CallKitHold?
    /// Every companion.watchCalls message (IDLE included), before it is shown. Set by
    /// PhoneCalls.
    @ObservationIgnored var onCallStream: ((Scr01_V1_Call) -> Void)?
    /// The companion answered, with the login the streams use (its pin set) and its
    /// capabilities. Set by PhoneCalls.
    @ObservationIgnored var onCompanionReady: ((Scr01_V1_CompanionLogin, Scr01_V1_Capabilities) -> Void)?
    /// The connection mode or address changed: what was connected is gone. Set by PhoneCalls.
    @ObservationIgnored var onConnectionChanged: (() -> Void)?

    /// What views and notifications call to answer: through CallKit when it routes calls.
    func requestAnswer() async -> String? {
        if let callRouter { return await callRouter.answer() }
        return await answerCall()
    }

    /// Declines or hangs up, through CallKit when it routes calls.
    func requestEnd() async -> String? {
        if let callRouter { return await callRouter.end() }
        return await endCall()
    }

    /// Dials, through CallKit when it routes calls.
    func requestCall(_ number: String) async -> String? {
        if let callRouter { return await callRouter.place(number) }
        return await placeCall(number)
    }

    /// Mutes this device's microphone in the call, through CallKit when it routes calls.
    func requestMute(_ on: Bool) {
        if let callRouter {
            callRouter.setMuted(on)
        } else {
            callAudio.isMuted = on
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
        joinReason = .answer
        // No number: the state, and what decides whether this device joins the audio.
        Self.log.info("answerCall: ringing=\(ringing != nil, privacy: .public) callPolicy=\(self.companionCapabilities?.callPolicy == true, privacy: .public) callAudio=\(self.companionCapabilities?.callAudio == true, privacy: .public) carries=\(ringing.map { self.carriesAudio($0) } ?? false, privacy: .public) canAnswerWithAudio=\(ringing.map { self.canAnswerWithAudio($0) } ?? false, privacy: .public) audioState=\(String(describing: self.callAudio.state), privacy: .public)")
        do {
            guard try await Core.companionAnswerCall(login).answered else {
                joinsNextActiveCall = false
                Self.log.info("answerCall: the companion had no ringing call")
                return String(localized: "No call is ringing.")
            }
            autoAnswerJoin = nil
            // A companion that says it carries the call holds the audio stream until
            // media starts: join now rather than when the call shows as active.
            if let ringing, companionCapabilities?.callPolicy == true, canAnswerWithAudio(ringing) {
                joinsNextActiveCall = false
                Self.log.info("answerCall: joining call audio now")
                callAudio.join(login: login, reason: .answer)
            } else {
                Self.log.info("answerCall: joining when the call is active (\(self.joinsNextActiveCall, privacy: .public))")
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
        joinReason = .placed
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

    /// The outcome of a Re-register: whether IMS registered, what was done or why not,
    /// and whether restarting the phone service is the next step.
    struct IMSReregistration {
        var registered: Bool
        var detail: String
        var canRestartPhone: Bool
    }

    /// A Re-register runs. Kept here, not in a view, as it can take minutes.
    private(set) var isReregisteringIMS = false
    /// The last Re-register's outcome.
    private(set) var imsReregistration: IMSReregistration?

    /// Forgets the last Re-register's outcome, e.g. after VoLTE Calls changed.
    func clearIMSReregistration() {
        imsReregistration = nil
    }

    /// Makes IMS on the SCR01 register again.
    func reregisterIMS(restartPhone: Bool) async {
        guard !isReregisteringIMS else { return }
        guard let login = companionLogin else {
            imsReregistration = IMSReregistration(
                registered: false, detail: String(localized: "Not signed in to the companion."), canRestartPhone: false)
            return
        }
        isReregisteringIMS = true
        defer { isReregisteringIMS = false }
        do {
            let response = try await Core.companionReregisterIMS(login, restartPhone: restartPhone)
            if response.hasNetwork { network = response.network }
            imsReregistration = IMSReregistration(
                registered: response.registered, detail: response.detail, canRestartPhone: response.canRestartPhone)
        } catch {
            await refreshNetwork()
            imsReregistration = IMSReregistration(registered: false, detail: Self.message(error), canRestartPhone: false)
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
    /// the network changed, or the Mac woke. Only the user's ask tries a refused
    /// password again, and nothing goes before a sign-in hold ends.
    func retryCompanionNow(userAsked: Bool = false) {
        if userAsked { companionPasswordRejected = false }
        if let until = signInLimitedUntil, until > Date() {
            if pollTask == nil { start() }
            return
        }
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
        if companionLogin != nil || isRemote {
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
        radioRecorder.reset()
        radioChart = []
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
        guard !isRefreshing else {
            // Another refresh is in flight (maybe for a connection no longer in use):
            // come back soon rather than at the next poll.
            nextRefresh = min(nextRefresh, Date().addingTimeInterval(1))
            return
        }
        isRefreshing = true
        defer { isRefreshing = false }

        // No connection in use, or a router held back while the connection is chosen
        // again after a network change: nothing is sent.
        guard let token = refreshToken(), isRemote || connections.isSettled else {
            if connections.active == nil, companionCapabilities != nil || isLive {
                companionCapabilities = nil
                stopWatching()
            }
            return
        }
        if let problem = remoteLoginProblem {
            companionCapabilities = nil
            companionFailure = problem
            stopWatching()
            onCompanionState?(.failed(problem))
            return
        }
        if companionPasswordRejected {
            onCompanionState?(.failed(.wrongPassword))
        } else if let companionLogin, await refreshTryingGateway(companionLogin, token: token) {
            guard isCurrent(token) else { return }
            lastUpdated = Date()
            // ADB still counts for the tier, and for root over ADB.
            #if os(macOS) && ADB_SUPPORT
            if usesADB {
                await scan(reconnect: true)
                await probeADBRoot()
            }
            #endif
            return
        }
        guard isCurrent(token) else { return }
        #if os(macOS) && ADB_SUPPORT
        if usesADB { await refreshOverADB(token: token) }
        #endif
    }

    /// The companion at its address, and when it doesn't answer there, at the gateway:
    /// kept once it answers there.
    private func refreshTryingGateway(_ login: Scr01_V1_CompanionLogin, token: RefreshToken) async -> Bool {
        guard isRouter || isRemote else { return false }
        if isRemote {
            // Only a local-network address needs the system's Local Network access.
            if let remote = remoteCompanion, remote.local,
               await localNetworkDenied(remote.host, port: UInt16(clamping: remote.port), token: token) {
                return false
            }
            guard isCurrent(token) else { return false }
            return await refresh(from: login, token: token)
        }
        if await localNetworkDenied(login.address, token: token) { return false }
        guard isCurrent(token) else { return false }
        if await refresh(from: login, token: token) { return true }
        guard isCurrent(token), !usesGateway, !foundAtGateway, let gatewayAddress, gatewayAddress != login.address else {
            return false
        }
        if await localNetworkDenied(gatewayAddress, token: token) { return false }
        guard isCurrent(token) else { return false }
        var atGateway = login
        atGateway.address = gatewayAddress
        atGateway.fingerprint = connections.gatewayPin(gatewayAddress) ?? ""
        let failure = companionError
        let failures = companionFailures
        if await refresh(from: atGateway, token: token) {
            foundAtGateway = true
            return true
        }
        guard isCurrent(token) else { return false }
        // Report the SCR01's address's failure, and count the attempt once.
        companionError = failure
        companionFailures = failures
        return false
    }

    /// Whether the system holds this app back from the local network, asked through
    /// Network.framework until the companion answers once: that also makes the system
    /// ask for access, which the Go core's sockets don't.
    private func localNetworkDenied(_ address: String, port: UInt16 = 50551, token: RefreshToken) async -> Bool {
        guard companionCapabilities == nil else { return false }
        guard await LocalNetwork.access(host: address, port: port) == .denied else { return false }
        // Asked for a connection no longer in use: its answer says nothing now.
        guard isCurrent(token) else { return true }
        companionCapabilities = nil
        let text = String(localized: "SCR01 Tray isn't allowed on the local network. Turn it on in System Settings › Privacy & Security › Local Network.")
        companionError = text
        companionFailure = .other(text)
        companionFailures += 1
        stopWatching()
        onCompanionState?(.failed(.other(text)))
        return true
    }

    /// False when the companion did not answer, so ADB can try. After every await, an
    /// answer for a connection no longer in use (see isCurrent) changes nothing.
    private func refresh(from login: Scr01_V1_CompanionLogin, token: RefreshToken) async -> Bool {
        if companionCapabilities == nil { onCompanionState?(.connecting) }
        do {
            let answer = try await Core.companionCapabilities(login)
            guard isCurrent(token) else { return false }
            let capabilities = answer.capabilities
            if login.fingerprint.isEmpty, !answer.fingerprint.isEmpty, isRouter {
                connections.learnedPin(answer.fingerprint, address: login.address)
            }
            // Remote mode trusts knownFingerprint without the compare step, so only a
            // pinned answer from the SCR01's own address (or the gateway the user chose)
            // sets it: never a first answer, nor the gateway fallback on another network.
            let fromSCR01 = isRemote || login.address == wirelessHost || usesGateway
            if fromSCR01, !login.fingerprint.isEmpty, !answer.fingerprint.isEmpty {
                knownFingerprint = answer.fingerprint
            }
            companionCapabilities = capabilities
            #if os(iOS)
            // Calls with audio are possible: the microphone is asked for now, on
            // screen, not when a call is answered on the Lock Screen.
            if capabilities.callAudio { CallAudio.askForMicrophoneAhead() }
            #endif
            // A call answered or placed while capabilities were unknown joins now.
            joinIfWanted()
            companionError = nil
            companionFailure = nil
            companionFailures = 0
            companionRetryAt = nil
            companionPasswordRejected = false
            signInLimitedUntil = nil
            connections.markLive()
            var login = login
            login.fingerprint = answer.fingerprint
            onCompanionReady?(login, capabilities)
            onCompanionState?(.live)
            if capabilities.messaging {
                messagesStore.connect(login)
            } else if messagesStore.isConnected {
                messagesStore.disconnect()
            }
            let key = Self.watchKey(login, messages: capabilities.messages, device: capabilities.deviceReadings) + "|\(capabilities.calls)"
            // The streams keep the readings and messages current: no need to ask.
            if key == watchKey, isLive {
                // Call audio may have come or gone: only the calls stream says so.
                reopenCallsWatch()
                return true
            }
            let androidStatus = try await Core.companionStatus(login)
            guard isCurrent(token) else { return false }
            apply(androidStatus)
            if isRemote, !capabilities.deviceReadings { onAndroidReading?() }
            if capabilities.messages {
                let recent = try await Core.companionMessages(login, limit: 200)
                guard isCurrent(token) else { return false }
                apply(recent)
                messagesError = nil
            } else {
                messagesError = String(localized: "The companion can't read messages. Install it again from Settings › ADB to grant access.")
            }
            watch(login, messages: capabilities.messages, device: capabilities.deviceReadings, calls: capabilities.calls, key: key)
            return true
        } catch {
            guard isCurrent(token) else { return false }
            let failure = Self.failure(error)
            companionCapabilities = nil
            companionError = String(describing: error)
            companionFailure = failure
            companionFailures += 1
            switch failure {
            case .wrongPassword:
                companionPasswordRejected = true
            case .signInLimited(let until):
                signInLimitedUntil = until
                companionRetryAt = until
                nextRefresh = until
            default:
                break
            }
            stopWatching()
            onCompanionState?(.failed(failure))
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
        let androidOnly = isRemote && !device
        watchTasks.append(Task { [weak self] in
            for await event in status.events {
                guard let self, case .message(let reading) = event else { continue }
                self.apply(reading)
                self.isLive = true
                self.lastUpdated = Date()
                if androidOnly { self.onAndroidReading?() }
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
        let foreground = isForeground
        // The foreground flag too: the stream reopens when it changes.
        let callsKey = "\(key)|\(audio)|\(foreground)"
        guard callsKey != self.callsKey else { return }
        callsTask?.cancel()
        self.callsKey = callsKey
        let changes = CoreStream<Scr01_V1_Call>(
            "companion.watchCalls",
            Core.companionWatchCallsRequest(login, callAudio: audio, clientID: Self.clientID, foreground: foreground)
        )
        renewClientState()
        callsTask = Task { [weak self] in
            for await event in changes.events {
                guard let self, case .message(let call) = event else { continue }
                self.onCallStream?(call)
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
        stopClientStateRenewal()
        if radioRecorder.flush() { radioChart = radioRecorder.drawn }
        messagesStore.disconnect(keepingData: true)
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

    private func refreshOverADB(token: RefreshToken) async {
        await scan(reconnect: true)
        await probeADBRoot()
        guard isCurrent(token) else { return }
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
        ), isCurrent(token) {
            let parts = output.components(separatedBy: split)
            apply(Core.parseStatus(
                battery: parts[0],
                registry: parts.count > 1 ? parts[1] : "",
                props: parts.count > 2 ? parts[2] : ""
            ))
        }

        do {
            let text = try await runner.shell(device.serial, commands.messages, timeout: 20)
            guard isCurrent(token) else { return }
            let parsed = Core.parseMessages(text)
            if parsed.denied.isEmpty {
                apply(Array(parsed.messages.prefix(200)))
                messagesError = nil
            } else {
                messagesError = String(localized: "The SCR01 does not let ADB read messages: \(parsed.denied)")
            }
        } catch {
            guard isCurrent(token) else { return }
            messagesError = error.localizedDescription
        }
        guard isCurrent(token) else { return }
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
                body: Notifier.messageText(message)
            ))
        }
    }

    /// At most one chart point per 5 s: the chart changes only when the history does.
    private func record(_ metrics: RadioMetrics) {
        guard let rsrp = metrics.primary?.value(.rsrp) else { return }
        if radioRecorder.record(RadioSample(date: Date(), rsrp: rsrp, sinr: metrics.primary?.value(.sinr))) {
            radioChart = radioRecorder.drawn
        }
    }

    // MARK: - Foreground (iOS)

    /// The app's scene moved to the foreground or the background (iOS). The companion
    /// then pushes ringing calls to this iPhone only while it is in the background: a
    /// report first (it counts while call audio is joined, when the calls stream is not
    /// reopened), then the calls stream reopens with the new flag.
    func setForeground(_ foreground: Bool) {
        #if os(iOS)
        guard foreground != isForeground else { return }
        isForeground = foreground
        if foreground {
            reportClientState()
        } else {
            stopClientStateRenewal()
            // Before the app is suspended. Not retried in the background: the
            // companion's report expires by itself (45 s).
            endClientStateBackgroundTask()
            clientStateBackgroundTask = UIApplication.shared.beginBackgroundTask(withName: "Client state") { [weak self] in
                MainActor.assumeIsolated { self?.endClientStateBackgroundTask() }
            }
            reportClientState { [weak self] in self?.endClientStateBackgroundTask() }
        }
        reopenCallsWatch()
        #endif
    }

    @ObservationIgnored private var clientStateRenewal: Task<Void, Never>?
    #if os(iOS)
    @ObservationIgnored private var clientStateBackgroundTask = UIBackgroundTaskIdentifier.invalid

    private func endClientStateBackgroundTask() {
        guard clientStateBackgroundTask != .invalid else { return }
        UIApplication.shared.endBackgroundTask(clientStateBackgroundTask)
        clientStateBackgroundTask = .invalid
    }
    #endif

    /// Tells the companion whether this app is in the foreground, when it serves that.
    private func reportClientState(done: (@MainActor () -> Void)? = nil) {
        guard companionCapabilities?.clientState == true, let login = watchLogin ?? companionLogin else {
            done?()
            return
        }
        let foreground = isForeground
        Task { [weak self] in
            let validFor = try? await Core.companionReportClientState(login, clientID: Self.clientID, foreground: foreground)
            done?()
            if foreground, let validFor { self?.renewClientState(every: validFor) }
        }
    }

    /// While in the foreground with the calls stream open, the report is renewed before
    /// it expires (every third of its validity; 15 s when the companion doesn't say).
    private func renewClientState(every validForMs: Int64 = 0) {
        #if os(iOS)
        guard isForeground, callsTask != nil, companionCapabilities?.clientState == true else { return }
        let interval: Duration = validForMs > 0 ? .milliseconds(max(validForMs / 3, 5000)) : .seconds(15)
        clientStateRenewal?.cancel()
        clientStateRenewal = Task { [weak self] in
            try? await Task.sleep(for: interval)
            guard !Task.isCancelled, let self, self.isForeground, self.callsTask != nil else { return }
            self.reportClientState()
        }
        #endif
    }

    private func stopClientStateRenewal() {
        clientStateRenewal?.cancel()
        clientStateRenewal = nil
    }
}
