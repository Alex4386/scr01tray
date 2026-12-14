#if os(iOS)
import AVFoundation
import Foundation
import Observation
import os

/// "Ring When SCR01 Tray Is Closed": this iPhone's VoIP push token at the push relay,
/// bound to the companion's key, and the companion's push target for it (the relay
/// handle and the key the companion seals call pushes with). Off by default: it
/// registers this iPhone with an outside relay.
@MainActor
@Observable
final class CallPushRegistration {
    static let shared = CallPushRegistration()

    enum Status: Equatable {
        case off
        /// iOS has not given a push token yet.
        case waitingForToken
        case waitingForCompanion
        case syncing
        case needsNewerCompanion
        case on(until: Date)
        case failed(String)
    }

    /// What was registered, kept across launches. The handle is useless without the
    /// companion's key, so UserDefaults is enough; the seal key is in the Keychain.
    struct Stored: Codable, Equatable {
        var token: String
        var relay: String
        var sandbox: Bool
        var serverKey: String
        var handle: String
        /// When the handle stops working, Unix seconds.
        var expires: Int64
        var companionFingerprint: String
        var syncedAt: Date
    }

    nonisolated private static let enabledKey = "callPushEnabled"
    private static let storedKey = "callPushRegistration"
    /// Registered again at the relay when the handle has less than this left.
    private static let refreshBefore: TimeInterval = 7 * 24 * 3600
    private static let log = Logger(subsystem: Bundle.main.bundleIdentifier ?? "SCR01Tray", category: "callkit")

    /// Whether the setting is on, without the shared instance (PushKit at launch).
    nonisolated static var isEnabledSaved: Bool { UserDefaults.standard.bool(forKey: enabledKey) }

    private(set) var isEnabled = UserDefaults.standard.bool(forKey: enabledKey)
    private(set) var status: Status = .off
    /// The companion turned call audio off, or has none: it pushes only calls whose
    /// audio it carries.
    private(set) var companionLacksCallAudio = false
    private(set) var stored: Stored? = {
        guard let data = UserDefaults.standard.data(forKey: storedKey) else { return nil }
        return try? JSONDecoder().decode(Stored.self, from: data)
    }() {
        didSet {
            if let stored, let data = try? JSONEncoder().encode(stored) {
                UserDefaults.standard.set(data, forKey: Self.storedKey)
            } else {
                UserDefaults.standard.removeObject(forKey: Self.storedKey)
            }
        }
    }

    /// The token PushKit gave at this launch, hex.
    @ObservationIgnored private var token: String?
    /// The companion last reached, for syncs that the token or the switch start.
    @ObservationIgnored private var lastLogin: Scr01_V1_CompanionLogin?
    @ObservationIgnored private var lastCapabilities: Scr01_V1_Capabilities?
    /// Companions (address and fingerprint) given the target at this launch.
    @ObservationIgnored private var syncedThisLaunch: Set<String> = []
    @ObservationIgnored private var syncTask: Task<Void, Never>?
    @ObservationIgnored private var syncAgain = false
    /// Counts sync tasks: a task turnOff cancelled ends without clearing a newer one's
    /// handle, so there is still one sync at a time.
    @ObservationIgnored private var syncGeneration = 0

    /// Set by PhoneCalls: turns PushKit's VoIP pushes on or off.
    @ObservationIgnored var setPushesWanted: ((Bool) -> Void)?

    private init() {
        if isEnabled { status = stored.map { .on(until: Date(timeIntervalSince1970: TimeInterval($0.expires))) } ?? .waitingForToken }
    }

    // MARK: Constants

    /// The relay that registers the token: Info.plist SCR01PushRelay (a build setting),
    /// or UserDefaults pushRelay when that is a usable https address.
    static var relay: String {
        if let override = UserDefaults.standard.string(forKey: "pushRelay"), isUsableRelay(override) {
            return override
        }
        if let built = Bundle.main.object(forInfoDictionaryKey: "SCR01PushRelay") as? String, isUsableRelay(built) {
            return built
        }
        return "https://inaba-relay.alex4386.me"
    }

    /// The relay's host, for Settings.
    static var relayHost: String { URLComponents(string: relay)?.host ?? relay }

    /// As the companion checks it: https, a host, no user, query or fragment, 200 chars.
    private static func isUsableRelay(_ text: String) -> Bool {
        guard text.count <= 200, let url = URLComponents(string: text) else { return false }
        return url.scheme == "https" && !(url.host ?? "").isEmpty && url.user == nil && url.password == nil
            && url.query == nil && url.fragment == nil
    }

    /// Debug builds are signed with the development APNs environment.
    static var sandbox: Bool {
        #if DEBUG
        true
        #else
        false
        #endif
    }

    private static var app: String { "voip:" + (Bundle.main.bundleIdentifier ?? "me.alex4386.utils.scr01tray") }

    // MARK: The switch

    func setEnabled(_ on: Bool) async {
        guard on != isEnabled else { return }
        isEnabled = on
        UserDefaults.standard.set(on, forKey: Self.enabledKey)
        Self.log.info("call push \(on ? "on" : "off", privacy: .public)")
        if on {
            CallAudio.askForMicrophoneAhead()
            await turnOn()
        } else {
            await turnOff()
        }
    }

    private func turnOn() async {
        // Asked now: iOS cannot ask on the Lock Screen when a call rings.
        _ = await AVAudioApplication.requestRecordPermission()
        guard isEnabled else { return }
        if PasswordStore.sealKey == nil {
            do {
                PasswordStore.setSealKey(try Core.pushSealKey())
            } catch {
                status = .failed(ADBMonitor.message(error))
                return
            }
        }
        status = token == nil ? .waitingForToken : .waitingForCompanion
        setPushesWanted?(true)
        sync()
    }

    private func turnOff() async {
        syncTask?.cancel()
        syncTask = nil
        setPushesWanted?(false)
        status = .off
        stored = nil
        syncedThisLaunch = []
        // Best effort: a companion not reached now drops the target once the relay
        // answers 410 for it.
        if let login = lastLogin ?? AppModel.shared.adb.companionLogin {
            _ = try? await Core.companionUnregisterPushTarget(login, clientID: ADBMonitor.clientID)
        }
    }

    // MARK: From PushKit and the companion

    func tokenChanged(_ hex: String) {
        guard hex != token else { return }
        Self.log.info("push token updated")
        token = hex
        if stored?.token != hex { syncedThisLaunch = [] }
        sync()
    }

    func tokenInvalidated() {
        Self.log.info("push token invalidated")
        token = nil
        let login = lastLogin
        stored = nil
        syncedThisLaunch = []
        if isEnabled { status = .waitingForToken }
        if let login {
            Task { _ = try? await Core.companionUnregisterPushTarget(login, clientID: ADBMonitor.clientID) }
        }
    }

    /// The companion answered (ADBMonitor.onCompanionReady): sync with it.
    func companionReady(_ login: Scr01_V1_CompanionLogin, _ capabilities: Scr01_V1_Capabilities) {
        let changed = lastLogin?.address != login.address || lastLogin?.fingerprint != login.fingerprint
            || lastCapabilities?.callPush != capabilities.callPush
        lastLogin = login
        lastCapabilities = capabilities
        companionLacksCallAudio = !capabilities.callAudio
        guard isEnabled else { return }
        if changed || !syncedThisLaunch.contains(Self.companionKey(login)) || needsRelayRefresh {
            sync()
        }
    }

    /// The connection mode or address changed: the companion is another one.
    func connectionChanged() {
        lastLogin = nil
        lastCapabilities = nil
        syncedThisLaunch = []
        if isEnabled { status = .waitingForCompanion }
    }

    private var needsRelayRefresh: Bool {
        guard let stored else { return true }
        return TimeInterval(stored.expires) - Date().timeIntervalSince1970 < Self.refreshBefore
    }

    private static func companionKey(_ login: Scr01_V1_CompanionLogin) -> String {
        "\(login.address)|\(login.fingerprint)"
    }

    // MARK: Sync

    /// Registers at the relay when needed, then gives the companion the target. One at
    /// a time; a request meanwhile runs once more after it.
    func sync() {
        guard isEnabled else { return }
        if syncTask != nil {
            syncAgain = true
            return
        }
        syncGeneration += 1
        let generation = syncGeneration
        syncTask = Task { [weak self] in
            guard let self else { return }
            repeat {
                syncAgain = false
                await syncOnce()
            } while syncAgain && !Task.isCancelled
            if syncGeneration == generation { syncTask = nil }
        }
    }

    private func syncOnce() async {
        guard isEnabled else { return }
        guard let token else {
            status = .waitingForToken
            return
        }
        guard let login = lastLogin, let capabilities = lastCapabilities else {
            status = .waitingForCompanion
            return
        }
        guard capabilities.callPush else {
            status = .needsNewerCompanion
            return
        }
        guard let sealKey = PasswordStore.sealKey else {
            status = .failed(String(localized: "The key for call pushes is missing. Turn the switch off and on again."))
            return
        }
        let wasOn = status
        if case .on = wasOn {} else { status = .syncing }
        do {
            let serverKey = try await Core.companionPushKey(login)
            let relay = Self.relay
            var registered = stored
            let stale = registered.map {
                $0.token != token || $0.serverKey != serverKey || $0.relay != relay || $0.sandbox != Self.sandbox
                    || TimeInterval($0.expires) - Date().timeIntervalSince1970 < Self.refreshBefore
            } ?? true
            if stale {
                let answer = try await Core.pushRegister(
                    relay: relay, token: token, sandbox: Self.sandbox, serverKey: serverKey, app: Self.app
                )
                Self.log.info("registered at the relay")
                registered = Stored(
                    token: token, relay: relay, sandbox: Self.sandbox, serverKey: serverKey,
                    handle: answer.handle, expires: answer.expires,
                    companionFingerprint: login.fingerprint, syncedAt: .distantPast
                )
            }
            guard var registered, isEnabled, !Task.isCancelled else { return }
            let key = Self.companionKey(login)
            if stale || !syncedThisLaunch.contains(key) || registered.companionFingerprint != login.fingerprint {
                var target = Scr01_V1_PushTarget()
                target.clientID = ADBMonitor.clientID
                target.clientName = login.clientName
                target.relay = registered.relay
                target.handle = registered.handle
                target.sealKey = sealKey
                target.expiresMs = registered.expires * 1000
                target.sandbox = registered.sandbox
                try await Core.companionRegisterPushTarget(login, target)
                if Task.isCancelled {
                    // Turned off meanwhile: take back what this stale sync just gave.
                    if !isEnabled {
                        _ = try? await Core.companionUnregisterPushTarget(login, clientID: ADBMonitor.clientID)
                    }
                    return
                }
                Self.log.info("push target given to the companion")
                registered.companionFingerprint = login.fingerprint
                registered.syncedAt = Date()
                syncedThisLaunch.insert(key)
            }
            guard isEnabled, !Task.isCancelled else { return }
            stored = registered
            status = .on(until: Date(timeIntervalSince1970: TimeInterval(registered.expires)))
        } catch {
            // A sync turnOff cancelled says nothing: the switch is off, or a newer
            // sync owns the status.
            guard isEnabled, !Task.isCancelled else { return }
            let text = ADBMonitor.message(error)
            Self.log.error("call push sync failed: \(CallLogText.scrub(text), privacy: .public)")
            // The relay does not list this app for VoIP yet (400 "...ring...").
            if text.contains("this relay rings") {
                status = .failed(String(localized: "The push relay doesn't ring this app yet."))
            } else {
                status = .failed(text)
            }
        }
    }
}
#endif
