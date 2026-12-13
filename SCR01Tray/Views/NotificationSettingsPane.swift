import SwiftUI

#if os(macOS)
/// Settings › Notifications: what the app tells you about, by kind. macOS only: iOS stops
/// polling in the background, so it could not notify in time.
struct NotificationSettingsPane: View {
    @Environment(DeviceStore.self) private var store

    @AppStorage(AlertPreferences.Key.batteryLow.rawValue) private var batteryLow = true
    @AppStorage(AlertPreferences.Key.batteryLowPercent.rawValue) private var batteryLowPercent = 20
    @AppStorage(AlertPreferences.Key.chargingStarted.rawValue) private var chargingStarted = false
    @AppStorage(AlertPreferences.Key.chargingStopped.rawValue) private var chargingStopped = false
    @AppStorage(AlertPreferences.Key.fullyCharged.rawValue) private var fullyCharged = true
    @AppStorage(AlertPreferences.Key.deviceConnected.rawValue) private var deviceConnected = true
    @AppStorage(AlertPreferences.Key.deviceDisconnected.rawValue) private var deviceDisconnected = false
    @AppStorage(AlertPreferences.Key.connection.rawValue) private var connection = true
    @AppStorage(AlertPreferences.Key.signal.rawValue) private var signal = true
    @AppStorage(AlertPreferences.Key.sim.rawValue) private var sim = true
    @AppStorage(AlertPreferences.Key.usage.rawValue) private var usage = true
    @AppStorage(AlertPreferences.Key.messages.rawValue) private var messages = true
    @AppStorage(AlertPreferences.Key.calls.rawValue) private var calls = true
    @AppStorage(AlertPreferences.Key.ring.rawValue) private var ring = true
    @AppStorage(AlertPreferences.Key.callNotifications.rawValue) private var callNotifications = true

    @Environment(\.openURL) private var openURL

    private func openNotificationSettings() {
        let id = Bundle.main.bundleIdentifier ?? ""
        if let url = URL(string: "x-apple.systempreferences:com.apple.Notifications-Settings.extension?id=\(id)") {
            openURL(url)
        }
    }

    var body: some View {
        Form {
            Section {
                Toggle("Allow Notifications", isOn: Binding(
                    get: { store.notificationsEnabled },
                    set: { store.setNotificationsEnabled($0) }
                ))
                switch store.notificationProblem {
                case .denied?:
                    LabeledContent {
                        Button("Open Notification Settings") { openNotificationSettings() }
                    } label: {
                        Label("Notifications for SCR01 Tray are off in System Settings.", systemImage: "bell.slash")
                            .foregroundStyle(SCRTheme.warning)
                    }
                case .failed(let reason)? where !reason.isEmpty:
                    Label("macOS refused: \(reason)", systemImage: "exclamationmark.triangle")
                        .foregroundStyle(SCRTheme.warning)
                        .textSelection(.enabled)
                default:
                    EmptyView()
                }
            } footer: {
                Text("While SCR01 Tray is running. If none arrive, check that SCR01 Tray is allowed in System Settings › Notifications.")
            }

            Section {
                Toggle("Show Incoming Calls", isOn: $calls)
                Toggle("Ring on This Mac", isOn: $ring)
                    .disabled(!calls)
                Toggle(isOn: $callNotifications) {
                    Text("Show Incoming Calls in Notification Center")
                    Text("Answer or decline from the notification.")
                }
                .disabled(!store.notificationsEnabled)
            } header: {
                Text("Calls")
            } footer: {
                Text("A banner at the top of the screen while the SCR01 rings. Once you click it, Return answers and Escape declines. Needs the companion.")
            }

            Group {
                Section {
                    Toggle("Low Battery", isOn: $batteryLow)
                    Picker("Below", selection: $batteryLowPercent) {
                        ForEach(AlertPreferences.batteryLowChoices, id: \.self) { percent in
                            Text("\(percent)%").tag(percent)
                        }
                    }
                    .disabled(!batteryLow)
                    Toggle("Charging Started", isOn: $chargingStarted)
                    Toggle("Charging Stopped", isOn: $chargingStopped)
                    Toggle("Fully Charged", isOn: $fullyCharged)
                } header: {
                    Text("Battery")
                } footer: {
                    Text("Charging needs ADB or the companion: the SCR01's web page doesn't say whether it is charging. Without them, Fully Charged comes at 100%.")
                }

                Section("Devices") {
                    Toggle("Device Connected", isOn: $deviceConnected)
                    Toggle("Device Disconnected", isOn: $deviceDisconnected)
                }

                Section {
                    Toggle("Connection Lost or Restored", isOn: $connection)
                    Toggle("Poor Signal", isOn: $signal)
                    Toggle("SIM Card Removed or Inserted", isOn: $sim)
                } header: {
                    Text("Mobile Network")
                } footer: {
                    Text("Poor at one bar or none, and good again at three.")
                }

                Section {
                    Toggle("Warning Level and Limit", isOn: $usage)
                } header: {
                    Text("Data Usage")
                } footer: {
                    Text("This month and the last 3 days, at the levels set on the SCR01.")
                }

                Section {
                    Toggle("New Text Messages", isOn: $messages)
                } header: {
                    Text("Messages")
                } footer: {
                    Text("Needs ADB or the companion.")
                }
            }
            .disabled(!store.notificationsEnabled)
        }
        .formStyle(.grouped)
        .onAppear { store.checkNotificationAccess() }
        .padding()
    }
}
#endif
