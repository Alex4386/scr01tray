import CoreImage
import CoreImage.CIFilterBuiltins
import SwiftUI
#if os(macOS)
import AppKit
#else
import UIKit
#endif

/// The SCR01's Wi‑Fi as a QR code a phone camera joins from, as the device's own
/// "QR code" screen does, with the name and password beside it.
struct WiFiShareView: View {
    @Environment(DeviceStore.self) private var store
    @Environment(\.dismiss) private var dismiss
    @State private var revealsPassword = false

    var body: some View {
        VStack(spacing: 18) {
            Text("Share Wi‑Fi")
                .font(.title2.weight(.semibold))

            if let wifi = store.status.network, !wifi.ssid.isEmpty {
                content(wifi)
            } else if store.status.detailed {
                ContentUnavailableView {
                    Label("Reading Wi‑Fi settings", systemImage: "wifi")
                } description: {
                    Text("The SCR01's Wi‑Fi name and password appear here in a moment.")
                }
                .frame(minHeight: 220)
            } else {
                ContentUnavailableView {
                    Label("Sign in to share Wi‑Fi", systemImage: "key.fill")
                } description: {
                    Text("The Wi‑Fi password needs the SCR01's admin password. Add it in Settings.")
                }
                .frame(minHeight: 220)
            }

            HStack {
                Spacer()
                Button("Done") { dismiss() }
                    .keyboardShortcut(.defaultAction)
            }
        }
        .padding(24)
        .frame(minWidth: 360)
        .onAppear {
            if !store.status.hasWifi {
                store.retryNow(includeInfo: true)
            }
        }
    }

    @ViewBuilder
    private func content(_ wifi: WiFiAccessPoint) -> some View {
        if let image = QRCode.image(for: wifi.qrPayload) {
            Image(decorative: image, scale: 1)
                .interpolation(.none)
                .resizable()
                .frame(width: 220, height: 220)
                .padding(12)
                .background(.white, in: RoundedRectangle(cornerRadius: 16, style: .continuous))
                .accessibilityLabel(Text("QR code to join \(wifi.ssid)"))
        }

        Text("Scan with a phone camera to join.")
            .font(.subheadline)
            .foregroundStyle(.secondary)

        Grid(alignment: .leading, horizontalSpacing: 14, verticalSpacing: 8) {
            GridRow {
                Text("Network").foregroundStyle(.secondary)
                Text(wifi.ssid)
                    .textSelection(.enabled)
            }
            if !wifi.open {
                GridRow {
                    Text("Password").foregroundStyle(.secondary)
                    HStack(spacing: 8) {
                        Text(revealsPassword ? wifi.password : String(repeating: "•", count: max(wifi.password.count, 8)))
                            .monospaced()
                            .textSelection(.enabled)
                        Button {
                            revealsPassword.toggle()
                        } label: {
                            Image(systemName: revealsPassword ? "eye.slash" : "eye")
                        }
                        .buttonStyle(.borderless)
                        .accessibilityLabel(revealsPassword ? Text("Hide Password") : Text("Show Password"))
                        Button {
                            Clipboard.copy(wifi.password)
                        } label: {
                            Image(systemName: "doc.on.doc")
                        }
                        .buttonStyle(.borderless)
                        .accessibilityLabel(Text("Copy Password"))
                    }
                }
            }
            GridRow {
                Text("Security").foregroundStyle(.secondary)
                Text(wifi.open ? String(localized: "None") : wifi.security)
            }
            if let band = wifi.band {
                GridRow {
                    Text("Band").foregroundStyle(.secondary)
                    Text("\(band) · Channel \(wifi.channel)")
                        .monospacedDigit()
                }
            }
        }
        .font(.subheadline)
    }
}

enum QRCode {
    static func image(for payload: String) -> CGImage? {
        let filter = CIFilter.qrCodeGenerator()
        filter.message = Data(payload.utf8)
        filter.correctionLevel = "M"
        guard let output = filter.outputImage else { return nil }
        // Scaled by whole pixels, so modules stay sharp.
        let scaled = output.transformed(by: CGAffineTransform(scaleX: 10, y: 10))
        return CIContext().createCGImage(scaled, from: scaled.extent)
    }
}

enum Clipboard {
    static func copy(_ text: String) {
        #if os(macOS)
        NSPasteboard.general.clearContents()
        NSPasteboard.general.setString(text, forType: .string)
        #else
        UIPasteboard.general.string = text
        #endif
    }
}
