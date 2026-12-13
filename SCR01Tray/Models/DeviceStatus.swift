import Foundation

// The status types are generated from proto/scr01/v1/status.proto, and the Go core
// fills them in (internal/mhs, internal/model). What is here is presentation only:
// labels, symbols, and Swift optionals over the messages' optional fields.

typealias DeviceStatus = Scr01_V1_DeviceStatus
typealias DataUsagePeriod = Scr01_V1_UsagePeriod
typealias ConnectedDevice = Scr01_V1_ConnectedDevice
typealias WiFiAccessPoint = Scr01_V1_WifiAccessPoint
typealias RadioAccessTechnology = Scr01_V1_RadioTechnology
typealias CommunicationMode = Scr01_V1_CommunicationMode

extension RadioAccessTechnology {
    var menuBarLabel: String {
        switch self {
        case .fiveG: "5G"
        case .lte: "LTE"
        case .fourG: "4G"
        default: "—"
        }
    }
}

extension CommunicationMode {
    var label: String {
        switch self {
        case .standard: String(localized: "Standard (ST)")
        case .plusArea: String(localized: "Plus Area (+A)")
        default: "—"
        }
    }
}

// MARK: - Usage

extension DataUsagePeriod {
    var progress: Double {
        guard maximumGb > 0 else { return 0 }
        return min(max(usedGb / maximumGb, 0), 1.5)
    }

    var clampedProgress: Double {
        min(progress, 1)
    }

    var cycleLabel: String { cycle }

    var usedLabel: String {
        available ? Self.formatGB(usedGb) : "—"
    }

    var maximumLabel: String {
        available && maximumGb > 0 ? Self.formatGB(maximumGb) : "—"
    }

    var ratioLabel: String {
        guard available else { return "—" }
        return maximumGb > 0 ? "\(usedLabel) / \(maximumLabel)" : usedLabel
    }

    var remaining: Double? { hasRemainingGb ? remainingGb : nil }
    /// Where the cycle ends at this pace; none early in the cycle.
    var projected: Double? { hasProjectedGb ? projectedGb : nil }
    var today: Double? { hasTodayGb ? todayGb : nil }
    var yesterday: Double? { hasYesterdayGb ? yesterdayGb : nil }
    var earlier: Double? { hasEarlierGb ? earlierGb : nil }

    static func formatGB(_ value: Double) -> String {
        if value >= 100 {
            return String(format: "%.0f GB", value)
        }
        if value >= 10 {
            return String(format: "%.1f GB", value)
        }
        return String(format: "%.2f GB", value)
    }
}

// MARK: - Clients and Wi‑Fi

extension ConnectedDevice: Identifiable {
    var id: String {
        macAddress.isEmpty ? "\(name)-\(ipv4)" : macAddress
    }

    var displayName: String {
        name.isEmpty || name == "-" ? String(localized: "Unknown device") : name
    }

    /// 0...1 for the signal glyph.
    var signal: Double? { hasSignalFraction ? signalFraction : nil }
}

extension WiFiAccessPoint {
    var band: String? { bandLabel.isEmpty ? nil : bandLabel }
}

// MARK: - Device

extension DeviceStatus {
    var battery: Int? { hasBatteryPercent ? Int(batteryPercent) : nil }
    var signal: Int? { hasSignalPercent ? Int(signalPercent) : nil }
    var simInserted: Bool? { hasSimAvailable ? simAvailable : nil }
    var roaming: Bool? { hasRoamingEnabled ? roamingEnabled : nil }
    var uptime: Int? { hasUptimeSeconds ? Int(uptimeSeconds) : nil }
    var deviceLimit: Int? { hasMaxDevices && maxDevices > 0 ? Int(maxDevices) : nil }
    var network: WiFiAccessPoint? { hasWifi ? wifi : nil }

    var displayName: String {
        if !deviceName.isEmpty { return deviceName }
        if !modelName.isEmpty { return modelName }
        return "SCR01"
    }

    var signalBarsLabel: String {
        if let signal {
            return "\(signal)% · \(signalBars)/4"
        }
        return "\(signalBars)/4"
    }

    var uptimeLabel: String {
        guard let uptime else { return "—" }
        let total = max(uptime, 0)
        let days = total / 86_400
        let hours = (total % 86_400) / 3_600
        let minutes = (total % 3_600) / 60
        if days > 0 {
            return "\(days)d \(hours)h"
        }
        if hours > 0 {
            return "\(hours)h \(minutes)m"
        }
        return "\(minutes)m"
    }

    var batteryLabel: String {
        guard let battery, battery > 0 else { return "—" }
        return "\(battery)%"
    }

    var batterySymbol: String {
        batterySymbol(for: battery)
    }

    func batterySymbol(for percent: Int?) -> String {
        guard let percent else { return "battery.0percent" }
        switch percent {
        case ..<13: return "battery.0percent"
        case ..<38: return "battery.25percent"
        case ..<63: return "battery.50percent"
        case ..<88: return "battery.75percent"
        default: return "battery.100percent"
        }
    }

    /// The device list is the count: the firmware refuses `sys:cur_device:i`.
    var deviceCount: Int? {
        if hasConnectedCount { return Int(connectedCount) }
        return detailed ? devices.count : nil
    }

    var devicesLabel: String {
        guard let count = deviceCount else { return "—" }
        if let deviceLimit {
            return "\(count) / \(deviceLimit)"
        }
        return "\(count)"
    }
}
