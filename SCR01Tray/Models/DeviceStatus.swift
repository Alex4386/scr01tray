import Foundation

enum RadioAccessTechnology: String, Equatable, Sendable {
    case fiveG = "5G"
    case lte = "LTE"
    case fourG = "4G"
    case unknown = "—"

    var menuBarLabel: String {
        switch self {
        case .fiveG: "5G"
        case .lte: "LTE"
        case .fourG: "4G"
        case .unknown: "—"
        }
    }
}

enum CommunicationMode: Equatable, Sendable {
    case standard
    case plusArea
    case unknown

    var label: String {
        switch self {
        case .standard: String(localized: "Standard (ST)")
        case .plusArea: String(localized: "Plus Area (+A)")
        case .unknown: "—"
        }
    }

    static func from(raw: Int) -> CommunicationMode {
        switch raw {
        case 0: .standard
        case 1: .plusArea
        default: .unknown
        }
    }
}

struct DataUsagePeriod: Equatable, Sendable {
    var cycle: String = ""
    var usedGB: Double = 0
    var maximumGB: Double = 0
    var warningGB: Double = 0
    var limitExceeded: Bool = false

    var progress: Double {
        guard maximumGB > 0 else { return 0 }
        return min(max(usedGB / maximumGB, 0), 1.5)
    }

    var clampedProgress: Double {
        min(progress, 1)
    }

    var isOverLimit: Bool {
        limitExceeded || (maximumGB > 0 && usedGB > maximumGB)
    }

    var cycleLabel: String {
        cycle
            .replacingOccurrences(of: "(", with: "")
            .replacingOccurrences(of: ")", with: "")
    }

    var usedLabel: String {
        "\(Self.format(usedGB))GB"
    }

    var maximumLabel: String {
        "\(Self.format(maximumGB))GB"
    }

    var ratioLabel: String {
        "\(usedLabel) / \(maximumLabel)"
    }

    var summaryLabel: String {
        let usage = ratioLabel
        return cycleLabel.isEmpty ? usage : "\(cycleLabel) · \(usage)"
    }

    static func format(_ value: Double) -> String {
        String(format: value >= 100 ? "%.0f" : "%.2f", value)
    }
}

struct DeviceStatus: Equatable, Sendable {
    var model: String = ""
    var deviceName: String = ""
    var serialNumber: String = ""
    var softwareVersion: String = ""
    var softwareBuildDate: String = ""
    var systemType: String = ""
    var networkMode: String = ""
    var carrier: String = ""
    var wanAddress: String = ""
    var lanIPv4: String = ""
    var lanIPv6: String = ""
    var macAddress: String = ""
    var imei: String = ""
    var uptimeSeconds: Int = 0
    var batteryPercent: Int = 0
    var radioConnected: Bool = false
    var wifiStatusRaw: Int = -1
    var radioStatusRaw: Int = -1
    var signalPercent: Int?
    var signalStrength: String = ""
    var radioAccessTechnology: RadioAccessTechnology = .unknown
    var communicationMode: CommunicationMode = .unknown
    var communicationModeLocked: Bool = false
    var monthlyUsage = DataUsagePeriod()
    var threeDayUsage = DataUsagePeriod()

    var wifiStatusLabel: String {
        switch wifiStatusRaw {
        case 0: "Off"
        case 1: "LTE"
        case 2, 3: "5G"
        default: wifiStatusRaw >= 0 ? "Status \(wifiStatusRaw)" : "Unknown"
        }
    }

    var radioStatusLabel: String {
        radioConnected
            ? String(localized: "Connected")
            : String(localized: "Disconnected")
    }

    var displayName: String {
        if !deviceName.isEmpty { return deviceName }
        return "SCR01"
    }

    var signalBarsLabel: String {
        if let signalPercent {
            return "\(signalPercent)% · \(signalBarCount)/4"
        }
        return "\(signalBarCount)/4"
    }

    var signalBarCount: Int {
        if let signalPercent {
            switch signalPercent {
            case 0: return radioConnected ? 1 : 0
            case 1..<25: return 1
            case 25..<50: return 2
            case 50..<75: return 3
            default: return 4
            }
        }

        switch wifiStatusRaw {
        case 0: return 0
        case 1: return 2
        case 2...: return 4
        default: return radioConnected ? 3 : 0
        }
    }

    var signalVariableValue: Double {
        if let signalPercent {
            return min(max(Double(signalPercent) / 100.0, 0), 1)
        }
        return Double(signalBarCount) / 4.0
    }

    var uptimeLabel: String {
        let total = max(uptimeSeconds, 0)
        let days = total / 86_400
        let hours = (total % 86_400) / 3_600
        let minutes = (total % 3_600) / 60
        if days > 0 {
            return "\(days)d \(hours)h \(minutes)m"
        }
        if hours > 0 {
            return "\(hours)h \(minutes)m"
        }
        return "\(minutes)m"
    }

    var batteryLabel: String {
        batteryPercent > 0 ? "\(batteryPercent)%" : "AC / N/A"
    }

    static func from(mhs payload: [String: Any]) -> DeviceStatus {
        var status = DeviceStatus()
        status.merge(payload)
        return status
    }

    mutating func merge(_ payload: [String: Any]) {
        if let value = Self.nonEmptyString(payload["sys:model:s"]) { model = value }
        if let value = Self.nonEmptyString(payload["signin:device_name:s"]) { deviceName = value }
        if let value = Self.nonEmptyString(payload["sys:serial_no:s"]) { serialNumber = value }
        if let value = Self.nonEmptyString(payload["sys:sw_version:s"]) {
            softwareVersion = value
        } else if let value = Self.nonEmptyString(payload["signin:update_software:s"]) {
            softwareVersion = value
        }
        if let value = Self.nonEmptyString(payload["sys:sw_build_date:s"]) { softwareBuildDate = value }
        if let value = Self.nonEmptyString(payload["sys:system_type:s"]) { systemType = value }
        if let value = Self.nonEmptyString(payload["radio:network_mode:s"]) { networkMode = value }
        if let value = Self.nonEmptyString(payload["sys:carrier:s"]) { carrier = value }
        if let value = Self.nonEmptyString(payload["sys:wan:s"]) { wanAddress = value }
        if let value = Self.nonEmptyString(payload["network:macaddr:s"]) { macAddress = value }
        if let value = Self.nonEmptyString(payload["radio:imei:s"]) { imei = value }

        if payload["sys:uptime:i"] != nil {
            uptimeSeconds = Self.int(payload["sys:uptime:i"])
        }
        if payload["sys:battery:i"] != nil {
            batteryPercent = Self.int(payload["sys:battery:i"])
        }
        if payload["radio:conn_status:i"] != nil {
            radioStatusRaw = Self.int(payload["radio:conn_status:i"], fallback: -1)
            radioConnected = radioStatusRaw == 1
        }
        if payload["network:wifi_status:i"] != nil {
            wifiStatusRaw = Self.int(payload["network:wifi_status:i"], fallback: -1)
        }
        if payload["communication:mode:i"] != nil {
            communicationMode = .from(raw: Self.int(payload["communication:mode:i"], fallback: -1))
        }
        if let locked = payload["communication:hs_mode:b"] as? Bool {
            communicationModeLocked = locked
        }
        if payload["signin:wifi_connection:s"] != nil {
            let connection = Self.int(payload["signin:wifi_connection:s"], fallback: 0)
            wifiStatusRaw = connection
            radioConnected = connection != 0
            radioStatusRaw = connection != 0 ? 1 : 0
        }

        if let ip = payload["network:rep_ipaddr:o"] as? [String: Any] {
            if let value = Self.nonEmptyString(ip["ipv4:s"]) { lanIPv4 = value }
            if let value = Self.nonEmptyString(ip["ipv6:s"]) { lanIPv6 = value }
        }

        applyStrength(payload["sys:strength:o"])
        applyDataUsage(payload["data_usage:o"])
        radioAccessTechnology = resolvedRadioAccessTechnology()
    }

    private mutating func applyStrength(_ value: Any?) {
        guard let strength = value as? [String: Any] else { return }
        let percentText = Self.string(strength["signal_percent:s"])
            .replacingOccurrences(of: " %", with: "")
            .trimmingCharacters(in: .whitespaces)
        if let percent = Int(percentText) {
            signalPercent = percent
        }
        let label = Self.string(strength["signal_strength:s"])
        if !label.isEmpty {
            signalStrength = label
        }
    }

    private mutating func applyDataUsage(_ value: Any?) {
        guard let usage = value as? [String: Any] else { return }
        if let month = usage["one_month:o"] as? [String: Any] {
            monthlyUsage = Self.period(from: month, usedKeys: ["total_value:s", "hs_value:s"])
        }
        if let threeDay = usage["three_day:o"] as? [String: Any] {
            threeDayUsage = Self.period(from: threeDay, usedKeys: ["total_value:s", "hs_today:s"])
        }
    }

    private static func period(from object: [String: Any], usedKeys: [String]) -> DataUsagePeriod {
        var period = DataUsagePeriod()
        period.cycle = string(object["data_usage_cycle:s"])
        period.maximumGB = double(object["maximum:s"])
        period.warningGB = double(object["warning_value:s"])
        period.limitExceeded = bool(object["limit_status:b"])
        for key in usedKeys {
            let value = double(object[key])
            if value > 0 || object[key] != nil {
                period.usedGB = value
                break
            }
        }
        return period
    }

    private func resolvedRadioAccessTechnology() -> RadioAccessTechnology {
        let fromStrength = Self.technology(from: signalStrength)
        if fromStrength != .unknown {
            return fromStrength
        }

        switch wifiStatusRaw {
        case 0:
            return .unknown
        case 1:
            return .lte
        case 2...:
            return .fiveG
        default:
            return radioConnected ? .fiveG : .unknown
        }
    }

    private static func technology(from text: String) -> RadioAccessTechnology {
        let normalized = text.uppercased()
        if normalized.contains("5G") || normalized.contains("NR") {
            return .fiveG
        }
        if normalized.contains("LTE") {
            return .lte
        }
        if normalized.contains("4G") {
            return .fourG
        }
        return .unknown
    }

    private static func nonEmptyString(_ value: Any?) -> String? {
        let text = string(value)
        return text.isEmpty ? nil : text
    }

    private static func string(_ value: Any?) -> String {
        switch value {
        case let text as String:
            return text
        case let number as NSNumber:
            return number.stringValue
        default:
            return ""
        }
    }

    private static func int(_ value: Any?, fallback: Int = 0) -> Int {
        switch value {
        case let number as Int:
            return number
        case let number as NSNumber:
            return number.intValue
        case let text as String:
            return Int(text) ?? fallback
        default:
            return fallback
        }
    }

    private static func double(_ value: Any?) -> Double {
        switch value {
        case let number as Double:
            return number
        case let number as NSNumber:
            return number.doubleValue
        case let text as String:
            return Double(text) ?? 0
        default:
            return 0
        }
    }

    private static func bool(_ value: Any?) -> Bool {
        switch value {
        case let flag as Bool:
            return flag
        case let number as NSNumber:
            return number.boolValue
        case let text as String:
            return text == "true" || text == "1"
        default:
            return false
        }
    }
}
