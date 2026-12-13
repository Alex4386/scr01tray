import SwiftUI

/// The SCR01's clients, strongest signal first, with how many of its slots are used.
struct ConnectedDevicesCard: View {
    var status: DeviceStatus

    private var sortedDevices: [ConnectedDevice] {
        status.devices.sorted {
            ($0.signal ?? 2) > ($1.signal ?? 2)
        }
    }

    var body: some View {
        Card("Connected Devices", systemImage: "laptopcomputer.and.iphone") {
            Text(status.devicesLabel)
                .monospacedDigit()
        } content: {
            VStack(alignment: .leading, spacing: 10) {
                if let count = status.deviceCount, let max = status.deviceLimit {
                    MeterBar(value: Double(count) / Double(max), tint: SCRTheme.accent, height: 6)
                        .accessibilityLabel(Text("\(count) of \(max) device slots used"))
                }

                if sortedDevices.isEmpty {
                    Text(status.detailed ? "No devices connected." : "Sign in to see connected devices.")
                        .font(.subheadline)
                        .foregroundStyle(.secondary)
                        .padding(.vertical, 6)
                } else {
                    VStack(spacing: 0) {
                        ForEach(Array(sortedDevices.enumerated()), id: \.element.id) { index, device in
                            if index > 0 {
                                Divider()
                            }
                            DeviceRow(device: device)
                        }
                    }
                }
            }
        }
    }
}

private struct DeviceRow: View {
    var device: ConnectedDevice

    var body: some View {
        HStack(spacing: 12) {
            Image(systemName: device.wired ? "cable.connector" : "laptopcomputer.and.iphone")
                .foregroundStyle(.secondary)
                .frame(width: 22)
            VStack(alignment: .leading, spacing: 2) {
                Text(device.displayName)
                    .font(.subheadline.weight(.medium))
                    .lineLimit(1)
                Text([device.ipv4, device.macAddress].filter { !$0.isEmpty && $0 != "-" }.joined(separator: " · "))
                    .font(.caption)
                    .foregroundStyle(.secondary)
                    .monospaced()
                    .lineLimit(1)
                    .textSelection(.enabled)
            }
            Spacer(minLength: 8)
            if !device.duration.isEmpty {
                Text(device.duration)
                    .font(.caption)
                    .foregroundStyle(.secondary)
                    .monospacedDigit()
            }
            if !device.wired {
                SignalBarsGlyph(fraction: device.signal)
                    .frame(width: 22)
            }
        }
        .padding(.vertical, 7)
        .accessibilityElement(children: .combine)
    }
}

/// What the SCR01's About page lists, read-only.
struct DeviceInfoCard: View {
    var status: DeviceStatus

    private var rows: [(LocalizedStringKey, String)] {
        var rows: [(LocalizedStringKey, String)] = []
        let model = [status.modelName, status.model].first { !$0.isEmpty } ?? ""
        rows.append(("Model", model))
        rows.append(("Carrier", status.carrier))
        rows.append(("Phone Number", status.phoneNumber))
        rows.append(("Mode", status.communicationMode == .unspecified ? "" : status.communicationMode.label))
        if let roaming = status.roaming {
            let carrier = status.roamingCarrier.isEmpty ? "" : " (\(status.roamingCarrier))"
            rows.append(("Roaming", (roaming ? String(localized: "On") : String(localized: "Off")) + carrier))
        }
        rows.append(("Firmware", status.softwareVersion))
        rows.append(("IP Address", status.lanIpv4))
        rows.append(("WAN", status.wanAddress))
        rows.append(("MAC Address", status.macAddress))
        rows.append(("IMEI", status.imei))
        rows.append(("Serial Number", status.serialNumber))
        return rows.filter { !$0.1.isEmpty }
    }

    var body: some View {
        Card("Device", systemImage: "wifi.router") {
            Text(status.displayName)
        } content: {
            if rows.isEmpty {
                Text("Device details appear once signed in.")
                    .font(.subheadline)
                    .foregroundStyle(.secondary)
            } else {
                Grid(alignment: .leading, horizontalSpacing: 16, verticalSpacing: 7) {
                    ForEach(Array(rows.enumerated()), id: \.offset) { _, row in
                        GridRow {
                            Text(row.0)
                                .foregroundStyle(.secondary)
                            Text(row.1)
                                .monospacedDigit()
                                .textSelection(.enabled)
                                .lineLimit(1)
                                .truncationMode(.middle)
                        }
                    }
                }
                .font(.subheadline)
            }
        }
    }
}
