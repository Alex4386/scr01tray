import Foundation
import Observation
import os

/// Text messages through the companion, as the SCR01's SMS app: conversations, their
/// messages, sending and marking read. ADBMonitor connects it while signed in to a
/// companion that serves messaging; without one the Messages tab shows ADBMonitor's
/// read-only list instead.
@MainActor
@Observable
final class MessagesStore {
    typealias Conversation = Scr01_V1_Conversation

    private(set) var state: Scr01_V1_MessagingState?
    /// Newest first.
    private(set) var conversations: [Conversation] = []
    /// Per conversation, oldest first, as far as loaded.
    private(set) var threads: [Int64: [SMSMessage]] = [:]
    /// Whether a conversation has older messages than those loaded.
    private(set) var hasMore: [Int64: Bool] = [:]
    /// The conversation shown.
    var selection: Int64?
    private(set) var loadError: String?
    /// Signed in, with the messaging RPCs: the tab shows conversations.
    private(set) var isConnected = false
    private(set) var isLoading = false

    @ObservationIgnored private var login: Scr01_V1_CompanionLogin?
    @ObservationIgnored private var connectKey: String?
    @ObservationIgnored private var watchTask: Task<Void, Never>?
    /// Bubbles shown before the companion has the message, by client_ref.
    @ObservationIgnored private var pending: [String: (thread: Int64, id: Int64)] = [:]
    @ObservationIgnored private var nextPendingID: Int64 = -1

    private static let pageSize = 50
    private static let log = Logger(subsystem: Bundle.main.bundleIdentifier ?? "SCR01Tray", category: "messages")

    /// Unread messages over every conversation.
    var unreadCount: Int { conversations.reduce(0) { $0 + Int($1.unread) } }

    var canSend: Bool { state?.canSend == true }
    var canMarkRead: Bool { state?.canMarkRead == true }

    /// Why messages can't be sent or received in full, for the top of the list; nil
    /// when the companion is the SMS app.
    var limitation: String? {
        guard let state else { return nil }
        switch state.mode {
        case .companion:
            return nil
        case .otherApp:
            return String(localized: "Incoming texts go to another SMS app on the SCR01. They show here, but can't be marked as read.")
        case .none:
            return String(localized: "Incoming texts are not stored: SCR01 Tray Companion is not the SMS app.")
        case .unavailable:
            return state.detail.isEmpty
                ? String(localized: "The SCR01 can't send or receive texts yet. Turn on Enable SMS in Settings › Companion.")
                : state.detail
        default:
            return state.detail.isEmpty ? nil : state.detail
        }
    }

    // MARK: Connection

    /// Loads the conversations and follows the companion's message events. Called on
    /// every successful poll; does nothing while already connected with this login.
    func connect(_ login: Scr01_V1_CompanionLogin) {
        let key = "\(login.address)|\(login.fingerprint)|\(login.password.hashValue)"
        if key == connectKey, watchTask != nil { return }
        disconnect(keepingData: key == connectKey)
        connectKey = key
        self.login = login
        isConnected = true
        let events = CoreStream<Scr01_V1_WatchMessagesResponse>(
            "companion.watchMessageEvents", Core.companionMessageEventsRequest(login)
        )
        watchTask = Task { [weak self] in
            await self?.reload()
            for await event in events.events {
                guard let self else { break }
                switch event {
                case .message(let change):
                    self.apply(change)
                case .failed(let text):
                    Self.log.info("message events ended: \(text.count) chars of error")
                }
            }
            events.close()
            // The next poll connects again.
            guard let self, !Task.isCancelled else { return }
            self.watchTask = nil
        }
    }

    /// Stops following; the list is cleared unless the same companion comes back.
    func disconnect(keepingData: Bool = false) {
        watchTask?.cancel()
        watchTask = nil
        guard !keepingData else { return }
        connectKey = nil
        login = nil
        isConnected = false
        state = nil
        conversations = []
        threads = [:]
        hasMore = [:]
        pending = [:]
        selection = nil
        loadError = nil
    }

    /// Loads the conversations and the shown thread again.
    func reload() async {
        guard let login else { return }
        isLoading = true
        defer { isLoading = false }
        do {
            let response = try await Core.companionConversations(login, limit: 200)
            guard login == self.login else { return }
            conversations = response.conversations.sorted { $0.dateMs > $1.dateMs }
            if response.hasState { state = response.state }
            loadError = nil
            if let selection, threads[selection] != nil {
                await loadThread(selection)
            }
        } catch {
            loadError = ADBMonitor.message(error)
        }
    }

    /// The messaging state again: after Enable SMS changed, while setup runs.
    func refreshState() async {
        guard let login else { return }
        if let state = try? await Core.companionMessaging(login), login == self.login {
            self.state = state
        }
    }

    // MARK: Threads

    func conversation(_ id: Int64) -> Conversation? {
        conversations.first { $0.threadID == id }
    }

    /// The newest page of a conversation.
    func loadThread(_ id: Int64) async {
        guard let login else { return }
        do {
            let page = try await Core.companionThread(login, threadID: id, limit: Self.pageSize)
            guard login == self.login else { return }
            let kept = (threads[id] ?? []).filter { $0.id < 0 }
            threads[id] = merge(page.reversed(), kept)
            hasMore[id] = page.count >= Self.pageSize
            loadError = nil
        } catch {
            loadError = ADBMonitor.message(error)
        }
    }

    /// The page before the oldest loaded.
    func loadOlder(_ id: Int64) async {
        guard let login, hasMore[id] == true, let oldest = threads[id]?.first(where: { $0.id >= 0 }) else { return }
        hasMore[id] = false
        do {
            let page = try await Core.companionThread(login, threadID: id, before: oldest.dateMs, limit: Self.pageSize)
            guard login == self.login else { return }
            threads[id] = merge(page.reversed(), threads[id] ?? [])
            hasMore[id] = page.count >= Self.pageSize
        } catch {
            hasMore[id] = true
            loadError = ADBMonitor.message(error)
        }
    }

    /// Two lists of one conversation as one, by key, oldest first; pending bubbles last.
    private func merge(_ a: some Sequence<SMSMessage>, _ b: [SMSMessage]) -> [SMSMessage] {
        var byKey: [String: SMSMessage] = [:]
        for message in a { byKey[message.key] = message }
        for message in b where byKey[message.key] == nil { byKey[message.key] = message }
        return byKey.values.sorted(by: Self.order)
    }

    private static func order(_ a: SMSMessage, _ b: SMSMessage) -> Bool {
        if (a.id < 0) != (b.id < 0) { return b.id < 0 }
        if a.dateMs != b.dateMs { return a.dateMs < b.dateMs }
        return a.id < b.id
    }

    // MARK: Events

    private func apply(_ change: Scr01_V1_WatchMessagesResponse) {
        let message = change.message
        let thread = message.threadID
        if var list = threads[thread] {
            if message.isOutgoing, let index = list.firstIndex(where: { $0.id < 0 && $0.body == message.body }) {
                let removed = list.remove(at: index).id
                pending = pending.filter { $0.value.id != removed }
            }
            if let index = list.firstIndex(where: { $0.key == message.key }) {
                list[index] = message
            } else {
                list.append(message)
            }
            threads[thread] = list.sorted(by: Self.order)
        }
        if change.hasConversation {
            upsert(change.conversation)
        } else if thread != 0, conversation(thread) == nil {
            // A conversation this list has not seen: the companion lists it.
            Task { await reload() }
        }
        // A message that arrives in the conversation on screen is read there.
        if thread == selection, !message.read, !message.isOutgoing, isViewing {
            Task { await markRead(thread) }
        }
    }

    private func upsert(_ conversation: Conversation) {
        conversations.removeAll { $0.threadID == conversation.threadID }
        conversations.append(conversation)
        conversations.sort { $0.dateMs > $1.dateMs }
    }

    // MARK: Sending

    /// Sends a text to one number. Shows a bubble at once when the conversation is
    /// known; returns the conversation's id.
    @discardableResult
    func send(_ body: String, to number: String, thread knownThread: Int64? = nil) async throws -> Int64 {
        guard let login else { throw Core.Failure(description: String(localized: "Not signed in to the companion.")) }
        let ref = UUID().uuidString
        if let knownThread {
            var bubble = SMSMessage()
            bubble.id = nextPendingID
            nextPendingID -= 1
            bubble.threadID = knownThread
            bubble.address = number
            bubble.body = body
            bubble.box = .outbox
            bubble.delivery = .sending
            bubble.dateMs = Int64(Date().timeIntervalSince1970 * 1000)
            bubble.read = true
            bubble.kind = .sms
            pending[ref] = (knownThread, bubble.id)
            threads[knownThread, default: []].append(bubble)
        }
        do {
            let response = try await Core.companionSendMessage(login, to: number, body: body, clientRef: ref)
            let message = response.message
            removePending(ref)
            let thread = message.threadID != 0 ? message.threadID : (knownThread ?? 0)
            if thread != 0 {
                var list = threads[thread] ?? []
                if message.id != 0 {
                    list.removeAll { $0.key == message.key }
                    list.append(message)
                }
                threads[thread] = list.sorted(by: Self.order)
                if conversation(thread) == nil {
                    await reload()
                }
            }
            return thread
        } catch {
            // The bubble stays, failed, with Try Again.
            if let entry = pending[ref], var list = threads[entry.thread],
               let index = list.firstIndex(where: { $0.id == entry.id }) {
                list[index].delivery = .failed
                list[index].box = .failed
                threads[entry.thread] = list
            }
            pending[ref] = nil
            throw error
        }
    }

    private func removePending(_ ref: String) {
        guard let entry = pending.removeValue(forKey: ref) else { return }
        threads[entry.thread]?.removeAll { $0.id == entry.id }
    }

    /// Sends a failed message's text again, as a new message.
    func retry(_ message: SMSMessage) async throws {
        if message.id < 0 {
            threads[message.threadID]?.removeAll { $0.id == message.id }
        }
        try await send(message.body, to: message.address, thread: message.threadID)
    }

    // MARK: Read

    /// Set by the thread view while it is on screen in an active scene.
    @ObservationIgnored var isViewing = false

    /// Marks a conversation read on the SCR01, when the companion is the SMS app.
    func markRead(_ thread: Int64) async {
        guard let login, canMarkRead, let index = conversations.firstIndex(where: { $0.threadID == thread }),
              conversations[index].unread > 0 else { return }
        conversations[index].unread = 0
        if var list = threads[thread] {
            for i in list.indices { list[i].read = true }
            threads[thread] = list
        }
        do {
            try await Core.companionMarkRead(login, threadID: thread)
        } catch {
            loadError = ADBMonitor.message(error)
        }
    }

    // MARK: Settings

    /// Saves Enable SMS on the companion. Nil when saved, or why not.
    func setEnabled(_ on: Bool) async -> String? {
        guard let login else { return String(localized: "Not signed in to the companion.") }
        var settings = state?.settings ?? Scr01_V1_MessagingSettings()
        settings.enabled = on
        do {
            state = try await Core.companionSetMessaging(login, settings)
            return nil
        } catch {
            await refreshState()
            return ADBMonitor.message(error)
        }
    }

    /// Finds a conversation with this recipient (by its normalized key).
    func conversation(matching key: String) -> Conversation? {
        guard !key.isEmpty else { return nil }
        return conversations.first { conversation in
            conversation.addresses.count == 1
                && conversation.addresses.contains { Core.normalizeRecipient($0).key == key }
        }
    }
}
