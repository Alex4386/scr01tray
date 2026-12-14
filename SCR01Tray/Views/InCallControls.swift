import SwiftUI
#if os(iOS)
import AVKit
#endif

/// The active call's audio on this device: "Use This Device for Audio" until it is
/// joined, then Mute (and on iOS Speaker and the route picker) with a status line.
struct InCallControls: View {
    @Environment(ADBMonitor.self) private var adb
    @Environment(\.openURL) private var openURL

    var body: some View {
        @Bindable var audio = adb.callAudio
        if audio.state == .idle {
            Button {
                adb.useThisDeviceForAudio()
            } label: {
                Label("Use This Device for Audio", systemImage: "speaker.wave.2")
            }
            .buttonStyle(.bordered)
        } else {
            HStack(spacing: 12) {
                RoundToggle(
                    isOn: Binding(get: { audio.isMuted }, set: { adb.requestMute($0) }),
                    systemImage: audio.isMuted ? "mic.slash.fill" : "mic.fill",
                    label: audio.isMuted ? "Unmute" : "Mute"
                )
                .disabled(!hasMicrophone)
                #if os(iOS)
                RoundToggle(isOn: $audio.usesSpeaker, systemImage: "speaker.wave.3.fill", label: "Speaker")
                RoutePicker()
                    .frame(width: 44, height: 44)
                    .accessibilityLabel("Audio Output")
                #endif
                VStack(alignment: .leading, spacing: 2) {
                    status
                    // Media but no sound, e.g. a codec SCR01 Tray can't play yet.
                    if let detail = adb.callAudio.detail, !detail.isEmpty {
                        Text(detail)
                            .foregroundStyle(SCRTheme.warning)
                            .lineLimit(2)
                            .textSelection(.enabled)
                    }
                }
                .font(.caption)
                .foregroundStyle(.secondary)
                .frame(maxWidth: .infinity, alignment: .leading)
            }
        }
    }

    private var hasMicrophone: Bool {
        switch adb.callAudio.state {
        case .connecting, .live: true
        default: false
        }
    }

    @ViewBuilder
    private var status: some View {
        switch adb.callAudio.state {
        case .idle, .connecting:
            HStack(spacing: 6) {
                ProgressView().controlSize(.small)
                Text("Connecting…")
            }
        case .live(let codec):
            Text(codec)
        case .noMicrophone:
            if adb.callAudio.hasMicrophoneAccess {
                Text("No microphone")
            } else {
                VStack(alignment: .leading, spacing: 2) {
                    Text("Microphone access is off")
                    Button("Open Settings") { openPrivacySettings() }
                        .buttonStyle(.borderless)
                        .font(.caption)
                }
            }
        case .failed(let text):
            VStack(alignment: .leading, spacing: 2) {
                Text(text)
                    .foregroundStyle(SCRTheme.critical)
                    .lineLimit(2)
                    .textSelection(.enabled)
                Button("Try Again") { adb.useThisDeviceForAudio() }
                    .buttonStyle(.borderless)
                    .font(.caption)
            }
        }
    }

    private func openPrivacySettings() {
        #if os(macOS)
        let address = "x-apple.systempreferences:com.apple.preference.security?Privacy_Microphone"
        #else
        let address = UIApplication.openSettingsURLString
        #endif
        if let url = URL(string: address) { openURL(url) }
    }
}

/// A round button that stays lit while on, as the Phone app's in-call buttons.
private struct RoundToggle: View {
    @Binding var isOn: Bool
    let systemImage: String
    let label: LocalizedStringKey

    var body: some View {
        Button {
            isOn.toggle()
        } label: {
            Image(systemName: systemImage)
                .font(.system(size: 17, weight: .semibold))
                .foregroundStyle(isOn ? AnyShapeStyle(.white) : AnyShapeStyle(.primary))
                .frame(width: 44, height: 44)
                .background(isOn ? AnyShapeStyle(Color.accentColor) : AnyShapeStyle(.quaternary), in: Circle())
                .contentShape(Circle())
        }
        .buttonStyle(.plain)
        .help(label)
        .accessibilityLabel(label)
        .accessibilityAddTraits(isOn ? .isSelected : [])
    }
}

#if os(iOS)
/// The system's audio route picker: AirPods, the car, the receiver.
private struct RoutePicker: UIViewRepresentable {
    func makeUIView(context: Context) -> AVRoutePickerView {
        let view = AVRoutePickerView()
        view.prioritizesVideoDevices = false
        return view
    }

    func updateUIView(_ view: AVRoutePickerView, context: Context) {}
}
#endif
