import Foundation
import Observation

@MainActor
@Observable
final class DeviceStore {
    var status = DeviceStatus()
    var isLoading = false
    var lastUpdated: Date?
    var errorMessage: String?
    var baseAddress: String = UserDefaults.standard.string(forKey: "hostAddress") ?? "https://192.168.1.1" {
        didSet {
            UserDefaults.standard.set(baseAddress, forKey: "hostAddress")
        }
    }
    var wifiWhitelist: [String] = UserDefaults.standard.stringArray(forKey: "wifiWhitelist") ?? [] {
        didSet {
            UserDefaults.standard.set(wifiWhitelist, forKey: "wifiWhitelist")
            guard oldValue != wifiWhitelist else { return }
            if !wifiWhitelist.isEmpty {
                wifiMonitor.requestAuthorization()
            }
            handleAccessChange()
        }
    }

    let wifiMonitor = WiFiNetworkMonitor()

    private var client: MHSClient?
    private var pollTask: Task<Void, Never>?
    private var hasLoadedOnce = false
    private var refreshGeneration = 0
    private var consecutiveFailures = 0

    private static let pollInterval: Duration = .seconds(5)
    private static let maxPollInterval: Duration = .seconds(60)

    /// Poll every 5 s while the device answers. After failures, back off
    /// to at most 60 s, so a network without an SCR01 is not polled hard.
    private var nextPollInterval: Duration {
        guard consecutiveFailures > 0 else { return Self.pollInterval }
        let factor = 1 << min(consecutiveFailures, 4)
        return min(Self.pollInterval * factor, Self.maxPollInterval)
    }

    var menuBarTitle: String {
        if errorMessage != nil, status.radioAccessTechnology == .unknown, !hasLoadedOnce {
            return "!"
        }
        if status.radioAccessTechnology != .unknown {
            return status.radioAccessTechnology.menuBarLabel
        }
        return "—"
    }

    var menuBarSignalValue: Double {
        status.signalVariableValue
    }

    var menuBarHelp: String {
        if let errorMessage, !hasLoadedOnce {
            return errorMessage
        }
        var parts: [String] = [
            status.radioAccessTechnology.menuBarLabel,
            status.signalBarsLabel
        ]
        if !status.carrier.isEmpty {
            parts.insert(status.carrier, at: 0)
        }
        return parts.joined(separator: " · ")
    }

    var isWiFiAllowed: Bool {
        wifiMonitor.isAllowed(by: wifiWhitelist)
    }

    init() {}

    /// Turns what the user typed into a device URL: adds `https://` when no
    /// scheme is given, and rejects anything without a host.
    static func normalizedAddress(_ text: String) -> URL? {
        let trimmed = text.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return nil }
        let withScheme = trimmed.contains("://") ? trimmed : "https://\(trimmed)"
        guard let url = URL(string: withScheme),
              let scheme = url.scheme?.lowercased(), scheme == "https" || scheme == "http",
              let host = url.host, !host.isEmpty
        else {
            return nil
        }
        return url
    }

    func start() {
        wifiMonitor.onNetworkChange = { [weak self] in
            self?.handleAccessChange()
        }
        // Location is only needed to read the SSID for the allowlist.
        wifiMonitor.start(requestAuthorization: !wifiWhitelist.isEmpty)
        guard pollTask == nil else { return }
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

    func refresh() async {
        wifiMonitor.refreshSSID()
        if let reason = wifiMonitor.blockReason(whitelist: wifiWhitelist) {
            revokeAccess(reason: reason)
            return
        }

        if isLoading { return }
        isLoading = true
        refreshGeneration += 1
        let generation = refreshGeneration
        defer {
            if generation == refreshGeneration {
                isLoading = false
            }
        }

        guard let url = Self.normalizedAddress(baseAddress) else {
            consecutiveFailures += 1
            errorMessage = MHSClientError.invalidURL.errorDescription
            return
        }

        do {
            try Task.checkCancellation()
            let fetched = try await currentClient(for: url).fetchStatus()
            try Task.checkCancellation()
            guard generation == refreshGeneration else { return }
            if let reason = wifiMonitor.blockReason(whitelist: wifiWhitelist) {
                revokeAccess(reason: reason)
                return
            }
            status = fetched
            lastUpdated = Date()
            hasLoadedOnce = true
            errorMessage = nil
            consecutiveFailures = 0
        } catch is CancellationError {
            return
        } catch {
            guard generation == refreshGeneration, !Task.isCancelled else { return }
            consecutiveFailures += 1
            errorMessage = (error as? LocalizedError)?.errorDescription ?? error.localizedDescription
        }
    }

    /// Reuses one client per address. Each client owns a URLSession, which
    /// leaks unless invalidated, so the old one is invalidated on change.
    private func currentClient(for url: URL) -> MHSClient {
        if let client, client.baseURL == url {
            return client
        }
        client?.invalidate()
        let next = MHSClient(baseURL: url)
        client = next
        return next
    }

    func addWiFiNetwork(_ ssid: String) {
        guard let trimmed = WiFiNetworkMonitor.canonicalize(ssid) else { return }
        if wifiWhitelist.contains(where: { $0.caseInsensitiveCompare(trimmed) == .orderedSame }) {
            return
        }
        wifiWhitelist.append(trimmed)
    }

    /// Polls again right away at the normal rate, e.g. after the address changed.
    func retryNow() {
        consecutiveFailures = 0
        Task { await refresh() }
    }

    func addCurrentWiFiNetwork() {
        wifiMonitor.requestAuthorization()
        wifiMonitor.refreshSSID()
        guard let ssid = wifiMonitor.currentSSID else { return }
        addWiFiNetwork(ssid)
    }

    func removeWiFiNetwork(at offsets: IndexSet) {
        wifiWhitelist.remove(atOffsets: offsets)
    }

    func removeWiFiNetwork(_ ssid: String) {
        wifiWhitelist.removeAll { $0.caseInsensitiveCompare(ssid) == .orderedSame }
    }

    private func handleAccessChange() {
        wifiMonitor.refreshSSID()
        if let reason = wifiMonitor.blockReason(whitelist: wifiWhitelist) {
            revokeAccess(reason: reason)
            return
        }
        retryNow()
    }

    private func revokeAccess(reason: String) {
        refreshGeneration += 1
        isLoading = false
        status = DeviceStatus()
        lastUpdated = nil
        hasLoadedOnce = false
        errorMessage = reason
    }
}
