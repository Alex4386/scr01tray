import Foundation

// What the app reads from Android on the SCR01, over ADB or from the companion. The
// types are generated from proto/scr01/v1/android.proto and the Go core parses
// adb's output (internal/android). What is here is presentation only.

typealias ADBDevice = Scr01_V1_AdbDevice
typealias SMSMessage = Scr01_V1_SmsMessage
typealias CellMetrics = Scr01_V1_CellMetrics
typealias RadioMetrics = Scr01_V1_RadioMetrics
typealias ADBBattery = Scr01_V1_Battery
typealias ADBTelephony = Scr01_V1_Telephony

extension ADBDevice: Identifiable {
    var id: String { serial }

    var displayName: String {
        if scr01 { return "SCR01" }
        return model.isEmpty ? serial : model.replacingOccurrences(of: "_", with: "-")
    }
}

typealias Conversation = Scr01_V1_Conversation
typealias MessagingState = Scr01_V1_MessagingState

extension SMSMessage: Identifiable {
    var date: Date { Date(timeIntervalSince1970: TimeInterval(dateMs) / 1000) }

    /// Unique over SMS and MMS, whose ids are separate: "sms:<id>" or "mms:<id>".
    var key: String { "\(kind == .mms ? "mms" : "sms"):\(id)" }

    /// Sent from the SCR01 (any box but the inbox). Older companions list the inbox only.
    var isOutgoing: Bool {
        switch box {
        case .sent, .outbox, .queued, .failed, .draft: true
        default: false
        }
    }

    /// The sender or recipient as people write it.
    var shownAddress: String {
        if !displayAddress.isEmpty { return displayAddress }
        return address.isEmpty ? String(localized: "Unknown") : address
    }

    /// Under an outgoing bubble: how far it got; nil for received messages.
    var deliveryText: String? {
        guard isOutgoing else { return nil }
        switch delivery {
        case .sending: return String(localized: "Sending…")
        case .sent: return String(localized: "Sent")
        case .delivered: return String(localized: "Delivered")
        case .failed: return String(localized: "Not Delivered")
        default: return box == .failed ? String(localized: "Not Delivered") : nil
        }
    }

    var deliveryFailed: Bool { delivery == .failed || box == .failed }
}

extension CellMetrics {
    func value(_ metric: SignalMetric) -> Int? {
        switch metric {
        case .rsrp: hasRsrp ? Int(rsrp) : nil
        case .rsrq: hasRsrq ? Int(rsrq) : nil
        case .sinr: hasSinr ? Int(sinr) : nil
        }
    }

    var rssiValue: Int? { hasRssi ? Int(rssi) : nil }
}

extension RadioMetrics {
    var nrCell: CellMetrics? { hasNr ? nr : nil }
    var lteCell: CellMetrics? { hasLte ? lte : nil }
    /// The radio the headline numbers come from: 5G when it has a reading.
    var primary: CellMetrics? { nrCell ?? lteCell }
    var percentValue: Int? { hasPercent ? Int(percent) : nil }
    var isInService: Bool? { hasInService ? inService : nil }
    var isCarrierAggregation: Bool? { hasCarrierAggregation ? carrierAggregation : nil }
    var channel: Int? { hasChannelNumber ? Int(channelNumber) : nil }
}

extension Scr01_V1_RadioAccess {
    var label: String {
        switch self {
        case .nrSa: String(localized: "5G SA")
        case .nrNsa: String(localized: "5G NSA")
        case .lte: String(localized: "LTE")
        case .lteCa: String(localized: "LTE-A")
        case .none: String(localized: "No Service")
        case .other: String(localized: "Other")
        default: String(localized: "Unknown")
        }
    }
}

extension Scr01_V1_NetworkMode {
    var label: String {
        switch self {
        case .nrLte: String(localized: "5G and LTE")
        case .lteOnly: String(localized: "LTE Only")
        case .nrOnly: String(localized: "5G Only")
        case .other: String(localized: "Other")
        default: String(localized: "Unknown")
        }
    }
}

extension ADBBattery {
    var percent: Int? { hasLevel ? Int(level) : nil }
    var temperature: Double? { hasTemperatureC ? temperatureC : nil }

    var chargeLabel: String {
        switch charge {
        case .charging: String(localized: "Charging")
        case .discharging: String(localized: "On battery")
        case .notCharging: String(localized: "Not charging")
        case .full: String(localized: "Full")
        default: ""
        }
    }
}

extension ADBTelephony {
    var isSIMReady: Bool? { hasSimReady ? simReady : nil }
    var carrierName: String? { operatorName.isEmpty ? nil : operatorName }
}

enum ADBConnectionState: Equatable, Sendable {
    /// ADB is off in Settings, or this build has no ADB.
    case off
    case toolMissing
    case noDevice
    case unauthorized
    case offline
    case connected(ADBDevice)

    var device: ADBDevice? {
        if case .connected(let device) = self { return device }
        return nil
    }

    var title: String {
        switch self {
        case .off: String(localized: "Off")
        case .toolMissing: String(localized: "adb not found")
        case .noDevice: String(localized: "SCR01 not connected")
        case .unauthorized: String(localized: "Waiting for approval on the SCR01")
        case .offline: String(localized: "SCR01 offline")
        case .connected(let device):
            device.wireless
                ? String(localized: "Connected over Wi‑Fi")
                : String(localized: "Connected over USB")
        }
    }

    var symbol: String {
        switch self {
        case .off: "powersleep"
        case .toolMissing: "wrench.and.screwdriver"
        case .noDevice: "cable.connector.slash"
        case .unauthorized: "hand.raised"
        case .offline: "exclamationmark.triangle"
        case .connected(let device): device.wireless ? "wifi" : "cable.connector"
        }
    }
}

/// How good a reading is. The bands are the usual field-test ones for LTE and 5G NR.
enum SignalQuality: Sendable {
    case good
    case fair
    case poor

    var label: String {
        switch self {
        case .good: String(localized: "Good")
        case .fair: String(localized: "Fair")
        case .poor: String(localized: "Poor")
        }
    }

    var symbol: String {
        switch self {
        case .good: "checkmark.circle.fill"
        case .fair: "exclamationmark.circle.fill"
        case .poor: "xmark.circle.fill"
        }
    }
}

enum SignalMetric: CaseIterable, Sendable {
    case rsrp
    case rsrq
    case sinr

    var name: String {
        switch self {
        case .rsrp: "RSRP"
        case .rsrq: "RSRQ"
        case .sinr: "SINR"
        }
    }

    var help: String {
        switch self {
        case .rsrp: String(localized: "Reference signal power: how strong the cell is.")
        case .rsrq: String(localized: "Reference signal quality: strength against interference and load.")
        case .sinr: String(localized: "Signal to noise: how clean the signal is. It sets the top speed.")
        }
    }

    var unit: String {
        switch self {
        case .rsrp: "dBm"
        case .rsrq, .sinr: "dB"
        }
    }

    /// The meter's ends.
    var range: ClosedRange<Double> {
        switch self {
        case .rsrp: -140 ... -44
        case .rsrq: -20 ... -3
        case .sinr: -10 ... 30
        }
    }

    /// Readings at or above `good` are good, at or above `fair` fair, the rest poor.
    var thresholds: (good: Double, fair: Double) {
        switch self {
        case .rsrp: (-90, -105)
        case .rsrq: (-10, -15)
        case .sinr: (13, 0)
        }
    }

    func value(in cell: CellMetrics) -> Int? {
        cell.value(self)
    }

    func quality(_ value: Int) -> SignalQuality {
        let value = Double(value)
        if value >= thresholds.good { return .good }
        if value >= thresholds.fair { return .fair }
        return .poor
    }

    func fraction(_ value: Int) -> Double {
        let clamped = min(max(Double(value), range.lowerBound), range.upperBound)
        return (clamped - range.lowerBound) / (range.upperBound - range.lowerBound)
    }

    func fraction(of threshold: Double) -> Double {
        (threshold - range.lowerBound) / (range.upperBound - range.lowerBound)
    }
}
