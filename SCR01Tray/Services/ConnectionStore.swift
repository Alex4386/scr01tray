import Foundation
import Network
import Observation
import os
#if os(macOS)
import AppKit
#endif

/// The saved connections (Settings › Connection) and the one in use.
///
/// Each saved connection is a Router (the SCR01's page on its Wi‑Fi, and the companion
/// on the same network) or a Companion (the companion app alone, at an address and port).
/// The two switches at the top of Settings › Connection are the first entry of each
/// kind. Which entry is used is the Go core's rule (connection.choose); this store feeds
/// it the Wi‑Fi state, probes router addresses when it asks, and tells DeviceStore and
/// ADBMonitor when the choice changes. Passwords stay in the Keychain
/// ("connection.<id>"), cached here so no view reads the Keychain.
@MainActor
@Observable
final class ConnectionStore {
    /// Where the choice stands, for the dashboard and Settings.
    enum Phase: Equatable {
        /// Probing router addresses, nothing in use yet.
        case choosing
        /// A connection was chosen; nothing read through it yet.
        case connecting(String)
        /// Something was read through the connection in use.
        case connected
        /// No connection: why, as the core said.
        case none(Scr01_V1_ChoiceReason)
    }

    private(set) var settings: Scr01_V1_ConnectionSettings
    /// Entries whose address is not valid (kept as typed, never chosen).
    private(set) var invalidIDs: Set<String> = []
    /// Disconnect in Settings: no connection until Connect. Not saved.
    var paused = false {
        didSet {
            guard oldValue != paused else { return }
            evaluate("paused", delay: .zero)
        }
    }
    let wifi = WiFiNetworkMonitor()

    /// The connection in use; nil when none.
    private(set) var active: Scr01_V1_SavedConnection?
    /// The active companion entry's address, normalized; nil otherwise.
    private(set) var activeRemote: RemoteCompanion?
    /// The core's last answer.
    private(set) var choice = Scr01_V1_ChooseConnectionResponse()
    private(set) var phase: Phase = .choosing
    /// Entries with a password of their own in the Keychain.
    private(set) var savedPasswordIDs: Set<String> = []
    /// The entry whose password could not be written to the Keychain; nil after a save
    /// that worked. Its old password (if any) stays in use.
    private(set) var passwordSaveFailedID: String?

    /// False from a network change until the choice is made again: nothing is sent to a
    /// router address meanwhile, as it may be someone else's on the new network.
    @ObservationIgnored private(set) var isSettled = true
    /// Bumped at every network change: a reading from a request sent before it says
    /// nothing about the network now.
    @ObservationIgnored private(set) var networkGeneration = 0

    /// The connection in use changed (or its kind or address did): from, to.
    @ObservationIgnored var onActiveChanged: ((Scr01_V1_SavedConnection?, Scr01_V1_SavedConnection?) -> Void)?
    /// The password of the connection in use changed.
    @ObservationIgnored var onPasswordChanged: (() -> Void)?
    /// The connection in use changed in a way that only needs the companion tried again
    /// (its certificate, or Connect at the Wi‑Fi's Gateway).
    @ObservationIgnored var onActiveEdited: (() -> Void)?
    /// After every choice. resumed: the choice holds again after a network change, so
    /// what waited for it can go on.
    @ObservationIgnored var onChoice: ((_ resumed: Bool) -> Void)?
    /// A network change held the router in use back (isSettled went false): drop a
    /// poll in flight, its answer is for the previous network.
    @ObservationIgnored var onUnsettled: (() -> Void)?

    @ObservationIgnored private var passwords: [String: String] = [:]
    @ObservationIgnored private var probes: [String: Scr01_V1_ProbeOutcome] = [:]
    @ObservationIgnored private var evaluation: Task<Void, Never>?
    @ObservationIgnored private var generation = 0
    @ObservationIgnored private var networkChangedAt = Date.distantPast
    @ObservationIgnored private var lastLiveAt = Date.distantPast
    @ObservationIgnored private var localLink = true
    @ObservationIgnored private var pathSignature: String?
    @ObservationIgnored private var pathMonitor: NWPathMonitor?
    @ObservationIgnored private var started = false

    private static let log = Logger(subsystem: Bundle.main.bundleIdentifier ?? "SCR01Tray", category: "connection")

    static let settingsKey = "connections.v1"
    static let lastActiveKey = "connections.lastActiveID"
    static let passwordsMigratedKey = "connections.passwordsMigrated"
    static let defaultRouterAddress = "https://192.168.1.1"
    /// The SCR01's companion fingerprint, recorded only from pinned answers (ADBMonitor).
    static let knownFingerprintKey = "companionFingerprint"
    /// Pins for gateway addresses (Connect at the Wi‑Fi's Gateway), by address.
    static let gatewayPinsKey = "companionPins"

    init() {
        let defaults = UserDefaults.standard
        if let data = defaults.data(forKey: Self.settingsKey),
           let saved = try? Scr01_V1_ConnectionSettings(serializedBytes: data) {
            settings = saved
        } else {
            settings = Self.migrate()
        }
        if let normalized = Core.normalizeConnections(settings) {
            settings = normalized.settings
            invalidIDs = Set(normalized.invalidIDs)
        }
        migratePasswordsIfNeeded()
        for entry in settings.connections { _ = ownPassword(entry) }
        // A VoIP push launch connects at once: the last connection used, when it is
        // still on. The first choice corrects it; a router waits for that choice.
        if let id = defaults.string(forKey: Self.lastActiveKey), let entry = entry(id), entry.enabled,
           !invalidIDs.contains(id) {
            active = entry
            activeRemote = Self.remote(of: entry)
            phase = .connecting(entry.name)
            isSettled = entry.kind == .companion
        }
    }

    /// Watches the network and makes the first choice. Safe to call again.
    func start() {
        guard !started else { return }
        started = true
        wifi.onNetworkChange = { [weak self] in
            self?.evaluate("ssid", networkChanged: true)
        }
        wifi.start(requestAuthorization: routers.contains { !$0.wifiNames.isEmpty })
        startPathMonitor()
        observeWake()
        evaluate("launch", delay: .zero)
    }

    // MARK: Entries

    var connections: [Scr01_V1_SavedConnection] { settings.connections }

    func entry(_ id: String) -> Scr01_V1_SavedConnection? {
        settings.connections.first { $0.id == id }
    }

    private var routers: [Scr01_V1_SavedConnection] { settings.connections.filter { $0.kind == .router } }

    var firstRouter: Scr01_V1_SavedConnection? { settings.connections.first { $0.kind == .router } }
    var firstCompanion: Scr01_V1_SavedConnection? { settings.connections.first { $0.kind == .companion } }

    /// Local Network: the first router entry is on. Turning it on makes one when there is none.
    var localNetworkOn: Bool {
        get { firstRouter?.enabled ?? false }
        set {
            if let router = firstRouter {
                update(router.id) { $0.enabled = newValue }
            } else if newValue {
                add(.router)
            }
        }
    }

    /// Remote Companion App: the first companion entry is on. Turning it on makes one
    /// when there is none.
    var remoteCompanionOn: Bool {
        get { firstCompanion?.enabled ?? false }
        set {
            if let companion = firstCompanion {
                update(companion.id) { $0.enabled = newValue }
            } else if newValue {
                add(.companion)
            }
        }
    }

    /// Changes one entry and saves.
    func update(_ id: String, _ change: (inout Scr01_V1_SavedConnection) -> Void) {
        guard let index = settings.connections.firstIndex(where: { $0.id == id }) else { return }
        var next = settings
        change(&next.connections[index])
        commit(next)
    }

    /// Adds an entry of a kind, on, with the defaults. Returns its id.
    @discardableResult
    func add(_ kind: Scr01_V1_ConnectionKind) -> String {
        var entry = Scr01_V1_SavedConnection()
        entry.id = UUID().uuidString
        entry.kind = kind
        entry.enabled = true
        // The core names it ("Local Network", "Remote Companion", numbered after the first).
        if kind == .router { entry.routerAddress = Self.defaultRouterAddress }
        var next = settings
        next.connections.append(entry)
        commit(next)
        return entry.id
    }

    /// Removes an entry and its password (never a previous build's Keychain item).
    func remove(_ id: String) {
        var next = settings
        next.connections.removeAll { $0.id == id }
        PasswordStore.setPassword(nil, account: Self.account(id), label: "")
        passwords[id] = nil
        savedPasswordIDs.remove(id)
        commit(next)
    }

    func move(fromOffsets source: IndexSet, toOffset destination: Int) {
        var next = settings
        next.connections.move(fromOffsets: source, toOffset: destination)
        commit(next)
    }

    /// Connect Through: nil is Automatic.
    var selectedID: String? {
        settings.selectedID.isEmpty ? nil : settings.selectedID
    }

    func select(_ id: String?) {
        var next = settings
        next.selectedID = id ?? ""
        commit(next)
    }

    private func commit(_ proposed: Scr01_V1_ConnectionSettings) {
        var next = proposed
        if let normalized = Core.normalizeConnections(next) {
            next = normalized.settings
            invalidIDs = Set(normalized.invalidIDs)
        }
        guard next != settings else { return }
        // Turning a connection on or off, or Connect Through, chooses at once: a
        // connection switched off must not be used a second longer.
        let enabledIDs = { (settings: Scr01_V1_ConnectionSettings) in
            settings.connections.filter(\.enabled).map(\.id)
        }
        let switched = enabledIDs(next) != enabledIDs(settings) || next.selectedID != settings.selectedID
        settings = next
        if let data = try? next.serializedData() {
            UserDefaults.standard.set(data, forKey: Self.settingsKey)
        }
        refreshActive()
        evaluate("settings", delay: switched ? .zero : .seconds(1))
    }

    /// The entry in use was edited: its kind or address is another connection; its
    /// certificate or gateway setting only needs the companion tried again.
    private func refreshActive() {
        guard let current = active else { return }
        guard let updated = entry(current.id), updated.enabled else {
            // Removed or switched off: stop using it now, before the choice is made.
            setActive(nil)
            phase = .choosing
            return
        }
        if updated.kind != current.kind || updated.routerAddress != current.routerAddress
            || updated.companionAddress != current.companionAddress {
            setActive(updated)
            return
        }
        guard updated != current else { return }
        active = updated
        if case .connecting = phase { phase = .connecting(updated.name) }
        if updated.fingerprint != current.fingerprint || updated.useGateway != current.useGateway {
            onActiveEdited?()
        }
    }

    private func setActive(_ next: Scr01_V1_SavedConnection?) {
        let previous = active
        active = next
        activeRemote = next.flatMap(Self.remote(of:))
        lastLiveAt = .distantPast
        if let next {
            UserDefaults.standard.set(next.id, forKey: Self.lastActiveKey)
            phase = .connecting(next.name)
        }
        Self.log.info("in use: \(next.map { $0.kind == .router ? "router" : "companion" } ?? "none", privacy: .public)")
        onActiveChanged?(previous, next)
    }

    static func remote(of entry: Scr01_V1_SavedConnection) -> RemoteCompanion? {
        guard entry.kind == .companion, !entry.companionAddress.isEmpty else { return nil }
        return Core.normalizeCompanionAddress(entry.companionAddress)
    }

    /// The router entry's host ("192.168.1.1"), from its address.
    static func routerHost(of entry: Scr01_V1_SavedConnection) -> String? {
        guard entry.kind == .router else { return nil }
        return Core.normalizeAddress(entry.routerAddress)?.host
    }

    // MARK: Passwords

    static func account(_ id: String) -> String { "connection.\(id)" }

    private var passwordsMigrated: Bool {
        UserDefaults.standard.bool(forKey: Self.passwordsMigratedKey)
    }

    /// The SCR01's admin password for an entry: its own, else (a companion entry) the
    /// first router's, "same as Local Network". Cached after the first read.
    func password(for id: String) -> String? {
        guard let entry = entry(id) else { return nil }
        if let own = ownPassword(entry) { return own }
        if entry.kind == .companion, let router = firstRouter { return ownPassword(router) }
        return nil
    }

    /// Whether the entry has a password of its own (else a companion entry falls back).
    func hasOwnPassword(_ id: String) -> Bool { savedPasswordIDs.contains(id) }

    private func ownPassword(_ entry: Scr01_V1_SavedConnection) -> String? {
        if let cached = passwords[entry.id] { return cached.isEmpty ? nil : cached }
        var found: String?
        switch PasswordStore.lookup(Self.account(entry.id)) {
        case .found(let password):
            found = password
        case .failed:
            // Locked, or not readable yet: ask again next time.
            return nil
        case .notFound:
            // Until the copy below has worked, the previous build's item still counts.
            if !passwordsMigrated, let host = Self.legacyHost(of: entry) {
                switch PasswordStore.lookup(host) {
                case .found(let password): found = password
                case .failed: return nil
                case .notFound: break
                }
            }
        }
        passwords[entry.id] = found ?? ""
        let has = found != nil
        if savedPasswordIDs.contains(entry.id) != has {
            if has { savedPasswordIDs.insert(entry.id) } else { savedPasswordIDs.remove(entry.id) }
        }
        return found
    }

    /// Saves (empty: removes) an entry's own password. False when the Keychain refused:
    /// nothing changes then, and passwordSaveFailedID says which entry.
    @discardableResult
    func setPassword(_ text: String, for id: String) -> Bool {
        guard let entry = entry(id) else { return false }
        let trimmed = text.trimmingCharacters(in: .newlines)
        let name = entry.name.isEmpty ? id : entry.name
        guard PasswordStore.setPassword(trimmed.isEmpty ? nil : trimmed, account: Self.account(id), label: "SCR01 admin password (\(name))") else {
            passwordSaveFailedID = id
            Self.log.error("the Keychain did not save a connection's password")
            return false
        }
        if passwordSaveFailedID == id { passwordSaveFailedID = nil }
        passwords[id] = trimmed
        if trimmed.isEmpty { savedPasswordIDs.remove(id) } else { savedPasswordIDs.insert(id) }
        guard let active else { return true }
        // The active companion may be using the router's password.
        if active.id == id || (active.kind == .companion && id == firstRouter?.id && !hasOwnPassword(active.id)) {
            onPasswordChanged?()
        }
        return true
    }

    /// The previous build's Keychain account for an entry: the router's host, or the
    /// remote companion's host.
    private static func legacyHost(of entry: Scr01_V1_SavedConnection) -> String? {
        switch entry.kind {
        case .router: routerHost(of: entry)
        case .companion: remote(of: entry)?.host
        default: nil
        }
    }

    /// Copies the previous build's Keychain items to the entries ("connection.<id>"),
    /// once. A read that fails (a locked iPhone at a push launch) leaves it for the next
    /// launch; the old items are read meanwhile. The router's password is not copied to
    /// the companion entry: it falls back to the router's live. The old items stay for
    /// a downgrade.
    func migratePasswordsIfNeeded() {
        guard !passwordsMigrated else { return }
        var done = true
        for entry in settings.connections {
            guard let host = Self.legacyHost(of: entry) else { continue }
            switch PasswordStore.lookup(Self.account(entry.id)) {
            case .found: continue
            case .failed:
                done = false
                continue
            case .notFound: break
            }
            switch PasswordStore.lookup(host) {
            case .found(let password):
                let label = "SCR01 admin password (\(entry.name.isEmpty ? host : entry.name))"
                if !PasswordStore.setPassword(password, account: Self.account(entry.id), label: label) { done = false }
            case .failed:
                done = false
            case .notFound:
                break
            }
        }
        if done {
            UserDefaults.standard.set(true, forKey: Self.passwordsMigratedKey)
            passwords = [:]
            Self.log.info("passwords copied to saved connections")
        }
    }

    // MARK: Certificates

    /// The certificate to require for an entry: its own pin, else for a companion entry
    /// the one the SCR01's companion answered with when pinned (recorded by ADBMonitor).
    func effectivePin(for entry: Scr01_V1_SavedConnection) -> String? {
        if !entry.fingerprint.isEmpty { return entry.fingerprint }
        guard entry.kind == .companion else { return nil }
        let known = UserDefaults.standard.string(forKey: Self.knownFingerprintKey) ?? ""
        return known.isEmpty ? nil : known
    }

    /// A certificate met on a first connection: kept in the active router entry when it
    /// is at its host, else (a gateway address) by address.
    func learnedPin(_ fingerprint: String, address: String) {
        let fingerprint = fingerprint.lowercased()
        if let active, active.kind == .router, Self.routerHost(of: active) == address {
            if active.fingerprint.isEmpty { update(active.id) { $0.fingerprint = fingerprint } }
            return
        }
        var pins = gatewayPins
        pins[address] = fingerprint
        UserDefaults.standard.set(pins, forKey: Self.gatewayPinsKey)
    }

    /// The pin for a gateway address; nil when none.
    func gatewayPin(_ address: String) -> String? {
        gatewayPins[address]
    }

    func forgetGatewayPin(_ address: String) {
        var pins = gatewayPins
        pins[address] = nil
        UserDefaults.standard.set(pins, forKey: Self.gatewayPinsKey)
    }

    private var gatewayPins: [String: String] {
        UserDefaults.standard.dictionary(forKey: Self.gatewayPinsKey) as? [String: String] ?? [:]
    }

    // MARK: Choosing

    /// Something was read through the connection in use. Not while a network change
    /// holds the router back: that reading may come from a request sent before it, and
    /// only a reading after the new choice proves the router is on this network.
    func markLive() {
        guard isSettled else { return }
        lastLiveAt = Date()
        switch phase {
        case .connecting, .choosing:
            if active != nil { phase = .connected }
        default:
            break
        }
    }

    /// Chooses the connection again, after `delay` (later calls replace earlier ones).
    /// networkChanged: the Wi‑Fi, the path or the Mac's wake: what was probed is
    /// forgotten, the router in use is not taken as live, and nothing goes to a router
    /// address until the choice is made.
    func evaluate(_ why: String, networkChanged: Bool = false, delay: Duration = .seconds(1)) {
        if networkChanged {
            networkChangedAt = Date()
            networkGeneration += 1
            probes = [:]
            if active?.kind == .router {
                isSettled = false
                onUnsettled?()
            }
        }
        generation += 1
        let generation = generation
        evaluation?.cancel()
        evaluation = Task { [weak self] in
            if delay > .zero { try? await Task.sleep(for: delay) }
            guard !Task.isCancelled else { return }
            await self?.choose(generation, why: why)
        }
    }

    private func choose(_ generation: Int, why: String) async {
        // local_link comes from the path monitor's first report, which usually arrives
        // within milliseconds of start(): wait up to a second rather than assume a link.
        for _ in 0..<20 where pathSignature == nil && !Task.isCancelled {
            try? await Task.sleep(for: .milliseconds(50))
        }
        guard generation == self.generation, !Task.isCancelled else { return }
        let ssid = await wifi.readSSID()
        guard generation == self.generation, !Task.isCancelled else { return }
        var request = Scr01_V1_ChooseConnectionRequest()
        request.settings = settings
        var state = Scr01_V1_WiFiState()
        state.readable = wifi.isLocationReady
        state.ssid = ssid ?? ""
        state.localLink = localLink
        request.wifi = state
        request.paused = paused
        request.currentID = active?.id ?? ""
        request.currentLive = active != nil && lastLiveAt > networkChangedAt && Date().timeIntervalSince(lastLiveAt) < 30
        request.probes = probeList()
        var answer = Core.chooseConnection(request)
        if answer.reason == .needsProbe, !answer.probeIds.isEmpty {
            if active == nil || !isSettled { phase = .choosing }
            let targets = answer.probeIds.compactMap { entry($0) }.map {
                (key: Self.probeKey($0), address: $0.routerAddress, pin: effectivePin(for: $0))
            }
            Self.log.info("probing \(targets.count, privacy: .public) router address(es) (\(why, privacy: .public))")
            let results = await withTaskGroup(of: (String, Scr01_V1_ProbeOutcome).self) { group in
                for target in targets {
                    group.addTask { (target.key, await Core.probeRouter(address: target.address, fingerprint: target.pin)) }
                }
                var results: [(String, Scr01_V1_ProbeOutcome)] = []
                for await result in group { results.append(result) }
                return results
            }
            guard generation == self.generation, !Task.isCancelled else { return }
            for (key, outcome) in results { probes[key] = outcome }
            request.probes = probeList()
            answer = Core.chooseConnection(request)
        }
        apply(answer)
    }

    private func apply(_ answer: Scr01_V1_ChooseConnectionResponse) {
        choice = answer
        let next = answer.connectionID.isEmpty ? nil : entry(answer.connectionID)
        if next?.id != active?.id {
            setActive(next)
        }
        if active == nil {
            phase = answer.reason == .needsProbe ? .choosing : .none(answer.reason)
        }
        let resumed = !isSettled
        isSettled = true
        onChoice?(resumed)
    }

    /// The probe outcomes that still hold, by entry id.
    private func probeList() -> [Scr01_V1_ConnectionProbe] {
        routers.compactMap { entry in
            guard let outcome = probes[Self.probeKey(entry)] else { return nil }
            var probe = Scr01_V1_ConnectionProbe()
            probe.id = entry.id
            probe.outcome = outcome
            return probe
        }
    }

    /// A probe holds for the entry's address and pin it was made with.
    private static func probeKey(_ entry: Scr01_V1_SavedConnection) -> String {
        "\(entry.id)|\(entry.routerAddress)|\(entry.fingerprint)"
    }

    /// The router in use was found by a probe, the Wi‑Fi name can be read and is not in
    /// its list: Settings offers to add it, so the next choice needs no probe.
    var currentNetworkToAdd: String? {
        guard let active, active.kind == .router, choice.reason == .routerAnswered,
              wifi.isLocationReady, let ssid = wifi.currentSSID,
              !active.wifiNames.contains(where: { $0.caseInsensitiveCompare(ssid) == .orderedSame })
        else { return nil }
        return ssid
    }

    // MARK: Network

    /// Wi‑Fi or wired Ethernet (not a VPN tunnel alone): only then can a router entry be
    /// reached. A change of interfaces or gateways is a network change.
    private func startPathMonitor() {
        let monitor = NWPathMonitor()
        monitor.pathUpdateHandler = { [weak self] path in
            let link = path.status == .satisfied
                && path.availableInterfaces.contains { $0.type == .wifi || $0.type == .wiredEthernet }
            let signature = "\(path.status)|\(path.availableInterfaces.map(\.name).sorted())|\(path.gateways.map { "\($0)" }.sorted())"
            Task { @MainActor in
                guard let self else { return }
                let wasLink = self.localLink
                self.localLink = link
                let first = self.pathSignature == nil
                guard self.pathSignature != signature else { return }
                self.pathSignature = signature
                if !first {
                    self.evaluate("path", networkChanged: true)
                } else if link != wasLink {
                    // The launch choice may have assumed a local link (the default)
                    // before this first report: choose again with the real one.
                    self.evaluate("path", delay: .zero)
                }
            }
        }
        monitor.start(queue: DispatchQueue(label: "scr01tray.connection.path"))
        pathMonitor = monitor
    }

    private func observeWake() {
        #if os(macOS)
        NSWorkspace.shared.notificationCenter.addObserver(
            forName: NSWorkspace.didWakeNotification, object: nil, queue: .main
        ) { [weak self] _ in
            MainActor.assumeIsolated {
                self?.evaluate("wake", networkChanged: true)
            }
        }
        #endif
    }

    // MARK: Migration

    /// The previous build's settings (UserDefaults, kept for a downgrade) as saved
    /// connections, saved once. Never an empty list.
    private static func migrate() -> Scr01_V1_ConnectionSettings {
        let defaults = UserDefaults.standard
        var legacy = Scr01_V1_LegacyConnectionSettings()
        legacy.connectionMode = defaults.string(forKey: "connectionMode") ?? ""
        legacy.hostAddress = defaults.string(forKey: "hostAddress") ?? ""
        legacy.wifiWhitelist = defaults.stringArray(forKey: "wifiWhitelist") ?? []
        legacy.usesGateway = defaults.bool(forKey: "companionUsesGateway")
        legacy.remoteAddress = defaults.string(forKey: "remoteCompanionAddress") ?? ""
        legacy.pins = defaults.dictionary(forKey: gatewayPinsKey) as? [String: String] ?? [:]
        legacy.routerID = UUID().uuidString
        legacy.companionID = UUID().uuidString
        var settings: Scr01_V1_ConnectionSettings
        if let migrated = Core.migrateConnections(legacy), !migrated.connections.isEmpty {
            settings = migrated
        } else {
            var router = Scr01_V1_SavedConnection()
            router.id = legacy.routerID
            router.kind = .router
            router.enabled = true
            router.routerAddress = defaultRouterAddress
            settings = Scr01_V1_ConnectionSettings()
            settings.connections = [router]
        }
        if let normalized = Core.normalizeConnections(settings) { settings = normalized.settings }
        if let enabled = settings.connections.first(where: \.enabled) {
            defaults.set(enabled.id, forKey: lastActiveKey)
        }
        // Last: an interrupted first launch migrates again.
        if let data = try? settings.serializedData() {
            defaults.set(data, forKey: settingsKey)
        }
        log.info("migrated the previous settings (\(settings.connections.count, privacy: .public) connections)")
        return settings
    }
}

extension ConnectionStore {
    /// The dashboard's words for no connection, when there is none.
    var noConnectionIssue: DeviceIssue? {
        guard active == nil, case .none(let reason) = phase else { return nil }
        switch reason {
        case .paused:
            return .disconnected
        case .notOnScr01Wifi:
            return choice.companionIncomplete
                ? .remoteIncomplete(notOnWiFi: true)
                : .notOnSCR01WiFi(locationHint: choice.locationWouldHelp)
        default:
            return choice.companionIncomplete ? .remoteIncomplete(notOnWiFi: false) : .noConnection
        }
    }

    /// "Router" or "Companion (Remote)".
    static func kindTitle(_ kind: Scr01_V1_ConnectionKind) -> String {
        switch kind {
        case .router: String(localized: "Router")
        case .companion: String(localized: "Companion (Remote)")
        default: String(localized: "Unknown")
        }
    }
}
