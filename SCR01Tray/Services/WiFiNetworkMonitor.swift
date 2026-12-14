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
    /// The network's name changed (not on the first read).
    @ObservationIgnored var onNetworkChange: (() -> Void)?

    private let locationManager = CLLocationManager()
    @ObservationIgnored private var didStart = false
    @ObservationIgnored private var hasRead = false
    @ObservationIgnored private var ssidRead: Task<String?, Never>?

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

    /// Reads the current network's name again, without waiting for it.
    func refreshSSID() {
        Task { _ = await readSSID() }
    }

    /// The current network's name, read now. Never on the main thread: on the Mac it is
    /// an XPC call to the Wi‑Fi daemon. One read at a time; callers in the meantime get
    /// its answer.
    func readSSID() async -> String? {
        authorizationStatus = locationManager.authorizationStatus
        if let ssidRead { return await ssidRead.value }
        let read = Task<String?, Never> {
            #if os(macOS)
            await Task.detached(priority: .utility) {
                CWWiFiClient.shared().interface()?.ssid()
            }.value
            #elseif os(iOS)
            await withCheckedContinuation { continuation in
                NEHotspotNetwork.fetchCurrent { network in
                    continuation.resume(returning: network?.ssid)
                }
            }
            #else
            nil
            #endif
        }
        ssidRead = read
        let ssid = await read.value
        ssidRead = nil
        applySSID(ssid)
        return currentSSID
    }

    /// Location access was refused: the system shows no second prompt, so Settings
    /// sends the user to System Settings instead.
    var isLocationDenied: Bool {
        authorizationStatus == .denied || authorizationStatus == .restricted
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
        let first = !hasRead
        hasRead = true
        currentSSID = next
        // The first read only sets what the network is: not a change.
        guard previous != next, !first else { return }
        onNetworkChange?()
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
