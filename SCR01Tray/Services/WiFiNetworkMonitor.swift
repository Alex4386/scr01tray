import CoreLocation
import Foundation
import Observation

#if os(macOS)
import CoreWLAN
#endif

#if os(iOS)
import NetworkExtension
#endif

@MainActor
@Observable
final class WiFiNetworkMonitor: NSObject {
    private(set) var currentSSID: String?
    private(set) var authorizationStatus: CLAuthorizationStatus = .notDetermined
    var onNetworkChange: (() -> Void)?

    private let locationManager = CLLocationManager()
    private var didStart = false

    override init() {
        super.init()
        authorizationStatus = locationManager.authorizationStatus
    }

    func start(requestAuthorization: Bool = false) {
        guard !didStart else {
            if requestAuthorization {
                self.requestAuthorization()
            } else {
                refreshSSID()
            }
            return
        }
        didStart = true
        locationManager.delegate = self
        authorizationStatus = locationManager.authorizationStatus
        if requestAuthorization, authorizationStatus == .notDetermined {
            locationManager.requestWhenInUseAuthorization()
        }
        #if os(macOS)
        let client = CWWiFiClient.shared()
        client.delegate = self
        try? client.startMonitoringEvent(with: .ssidDidChange)
        try? client.startMonitoringEvent(with: .linkDidChange)
        #endif
        refreshSSID()
    }

    func requestAuthorization() {
        authorizationStatus = locationManager.authorizationStatus
        if authorizationStatus == .notDetermined {
            locationManager.requestWhenInUseAuthorization()
        }
        refreshSSID()
    }

    func refreshSSID() {
        authorizationStatus = locationManager.authorizationStatus
        #if os(macOS)
        applySSID(CWWiFiClient.shared().interface()?.ssid())
        #elseif os(iOS)
        NEHotspotNetwork.fetchCurrent { [weak self] network in
            let ssid = network?.ssid
            Task { @MainActor in
                self?.applySSID(ssid)
            }
        }
        #else
        applySSID(nil)
        #endif
    }

    func isAllowed(by whitelist: [String]) -> Bool {
        let allowed = Self.normalized(whitelist)
        guard !allowed.isEmpty else { return true }
        guard let ssid = Self.canonicalize(currentSSID) else { return false }
        return allowed.contains { $0.caseInsensitiveCompare(ssid) == .orderedSame }
    }

    func blockReason(whitelist: [String]) -> String? {
        let allowed = Self.normalized(whitelist)
        guard !allowed.isEmpty else { return nil }
        if isAllowed(by: whitelist) { return nil }
        if !isLocationReady {
            return String(localized: "Allow Location access to detect the current Wi‑Fi network.")
        }
        if let ssid = Self.canonicalize(currentSSID) {
            return String(localized: "Not on an allowed Wi‑Fi network (connected to \(ssid)).")
        }
        return String(localized: "Not on an allowed Wi‑Fi network.")
    }

    var isLocationReady: Bool {
        switch authorizationStatus {
        case .authorizedAlways, .authorizedWhenInUse:
            return true
        default:
            return false
        }
    }

    private func applySSID(_ ssid: String?) {
        let next = Self.canonicalize(ssid)
        let previous = Self.canonicalize(currentSSID)
        currentSSID = next
        guard previous != next else { return }
        onNetworkChange?()
    }

    private static func normalized(_ whitelist: [String]) -> [String] {
        whitelist.compactMap(canonicalize)
    }

    static func canonicalize(_ value: String?) -> String? {
        guard let value else { return nil }
        let trimmed = value
            .trimmingCharacters(in: .whitespacesAndNewlines)
            .precomposedStringWithCanonicalMapping
        return trimmed.isEmpty ? nil : trimmed
    }
}

extension WiFiNetworkMonitor: CLLocationManagerDelegate {
    nonisolated func locationManagerDidChangeAuthorization(_ manager: CLLocationManager) {
        let status = manager.authorizationStatus
        Task { @MainActor in
            authorizationStatus = status
            refreshSSID()
        }
    }
}

#if os(macOS)
extension WiFiNetworkMonitor: CWEventDelegate {
    nonisolated func ssidDidChangeForWiFiInterface(withName interfaceName: String) {
        Task { @MainActor in
            refreshSSID()
        }
    }

    nonisolated func linkDidChangeForWiFiInterface(withName interfaceName: String) {
        Task { @MainActor in
            refreshSSID()
        }
    }
}
#endif
