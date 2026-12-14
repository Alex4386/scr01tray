import Foundation

/// The app's long-lived objects, made once and shared by the scenes, the Mac's app
/// delegate and (iOS) PhoneCalls, which may start before any scene for a VoIP push.
@MainActor
final class AppModel {
    static let shared = AppModel()

    let connections: ConnectionStore
    let store: DeviceStore
    let adb: ADBMonitor
    let messages: MessagesStore

    private var wired = false
    private var started = false

    private init() {
        let messages = MessagesStore()
        self.messages = messages
        // First: it migrates the previous build's settings, and knows the connection
        // to use before anything connects.
        let connections = ConnectionStore()
        self.connections = connections
        store = DeviceStore(connections: connections)
        adb = ADBMonitor(messages: messages, connections: connections)
    }

    /// Starts everything: the SCR01's readings and the companion. Safe to call again.
    func start() {
        wire()
        guard !started else { return }
        started = true
        connections.start()
        store.start()
        adb.start()
    }

    /// Only the companion, for calls (a VoIP push in the background): the page is not
    /// polled. Safe to call again, and before or after start().
    func startCalls() {
        wire()
        connections.start()
        adb.start()
        adb.retryCompanionNow()
    }

    /// The callbacks between the objects, once.
    private func wire() {
        guard !wired else { return }
        wired = true
        CallNotifications.shared.adb = adb
        #if os(iOS)
        adb.onCallChanged = { CallNotifications.shared.update($0) }
        #endif
        store.adb = adb
        connections.onActiveChanged = { [weak store] previous, next in
            store?.connectionChanged(from: previous, to: next)
        }
        connections.onPasswordChanged = { [weak store] in store?.passwordChanged() }
        connections.onActiveEdited = { [weak adb] in adb?.retryCompanionNow() }
        connections.onUnsettled = { [weak store] in store?.networkUnsettled() }
        connections.onChoice = { [weak store, weak adb] resumed in
            store?.choiceMade(resumed: resumed)
            if resumed { adb?.retryCompanionNow() }
        }
        adb.onDeviceReading = { [weak store] in store?.applyFromCompanion($0) }
        adb.onDeviceReadingsEnded = { [weak store] in store?.companionReadingsEnded() }
        adb.onCompanionState = { [weak store] in store?.companionStateChanged($0) }
        adb.onAndroidReading = { [weak store] in store?.applyAndroidReading() }
    }
}
