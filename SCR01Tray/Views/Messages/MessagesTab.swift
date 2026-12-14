import SwiftUI

/// The Messages tab: conversations with a companion that is the SCR01's SMS app (or
/// can send through another), otherwise the read-only list from ADB or an older
/// companion.
struct MessagesTab: View {
    @Environment(ADBMonitor.self) private var adb

    var body: some View {
        if adb.companionCapabilities?.messaging == true {
            ConversationsView()
        } else {
            NavigationStack {
                MessagesList()
                    .navigationTitle("Messages")
                    .safeAreaInset(edge: .bottom) {
                        if adb.companionCapabilities != nil {
                            Text("Sending messages needs a newer SCR01 Tray Companion.")
                                .font(.caption)
                                .foregroundStyle(.secondary)
                                .frame(maxWidth: .infinity)
                                .padding(8)
                                .background(.bar)
                        }
                    }
                    .dashboardToolbar()
            }
        }
    }
}
