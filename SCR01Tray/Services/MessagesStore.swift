import Foundation
import Observation
import os

/// Text and multimedia messages through the companion, as the SCR01's SMS app:
/// conversations, their messages, sending (pictures and groups as MMS), MMS parts and
/// downloads, marking read and deleting. ADBMonitor connects it while signed in to a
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
    /// What a bubble shown before the companion had it was sent with, by its (negative)
    /// id: Try Again sends it again as it was.
    @ObservationIgnored private var localDrafts: [Int64: LocalDraft] = [:]
    /// MMS parts fetched, in memory only (no disk cache): "<message>:<part>:<t|f>".
    @ObservationIgnored private var partCache: NSCache<NSString, NSData> = {
        let cache = NSCache<NSString, NSData>()
        cache.totalCostLimit = 48 << 20
        return cache
    }()
    @ObservationIgnored private var partLoads: [String: Task<Data, any Error>] = [:]

    private struct LocalDraft {
        let numbers: [String]
        let body: String
        let subject: String
        let attachments: [DraftAttachment]
    }

    private static let pageSize = 50
    private static let log = Logger(subsystem: Bundle.main.bundleIdentifier ?? "SCR01Tray", category: "messages")

    /// Unread messages over every conversation.
    var unreadCount: Int { conversations.reduce(0) { $0 + Int($1.unread) } }

    var canSend: Bool { state?.canSend == true }
    var canMarkRead: Bool { state?.canMarkRead == true }

    /// MMS on the SCR01: whether it can send now, and the carrier's limits. Nil from
    /// companions without MMS.
    var mms: Scr01_V1_MmsState? { state?.hasMms == true ? state?.mms : nil }
    /// Pictures and group messages can be sent.
    var canSendMMS: Bool { canSend && mms?.available == true }
    /// Messages and conversations can be deleted: the companion is the SMS app and
    /// serves DeleteMessages (it comes with MMS).
    var canDelete: Bool { canMarkRead && state?.hasMms == true }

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
        localDrafts = [:]
        partLoads.values.forEach { $0.cancel() }
        partLoads = [:]
        partCache.removeAllObjects()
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
        if change.event == .deleted {
            remove(keys: [message.key], from: thread)
            if change.hasConversation, change.conversation.threadID != 0 {
                if change.conversation.messageCount == 0 {
                    removeConversation(change.conversation.threadID)
                } else {
                    upsert(change.conversation)
                }
            } else if thread != 0, threads[thread]?.isEmpty == true, hasMore[thread] != true {
                removeConversation(thread)
            }
            return
        }
        if var list = threads[thread] {
            if message.isOutgoing, let index = list.firstIndex(where: { $0.id < 0 && $0.isSameDraft(as: message) }) {
                let removed = list.remove(at: index).id
                pending = pending.filter { $0.value.id != removed }
                localDrafts[removed] = nil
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

    private func removeConversation(_ thread: Int64) {
        conversations.removeAll { $0.threadID == thread }
        threads[thread] = nil
        hasMore[thread] = nil
        if selection == thread { selection = nil }
    }

    /// Messages gone from a conversation (any conversation when thread is 0).
    private func remove(keys: Set<String>, from thread: Int64) {
        let lists = thread != 0 ? [thread] : Array(threads.keys)
        for id in lists {
            guard var list = threads[id] else { continue }
            let before = list.count
            list.removeAll { keys.contains($0.key) }
            if list.count != before { threads[id] = list }
        }
    }

    /// A row the companion answered with, in its conversation.
    private func replace(_ message: SMSMessage) {
        guard message.id != 0, message.threadID != 0, var list = threads[message.threadID] else { return }
        list.removeAll { $0.key == message.key }
        list.append(message)
        threads[message.threadID] = list.sorted(by: Self.order)
    }

    private func update(_ message: SMSMessage, _ change: (inout SMSMessage) -> Void) {
        guard var list = threads[message.threadID], let index = list.firstIndex(where: { $0.key == message.key }) else { return }
        change(&list[index])
        threads[message.threadID] = list
    }

    // MARK: Sending

    /// Sends a message: SMS to one number, MMS with attachments, a subject or several
    /// numbers (a group). Shows a bubble at once when the conversation is known; returns
    /// the conversation's id.
    @discardableResult
    func send(
        _ body: String, to numbers: [String], subject: String = "", attachments: [DraftAttachment] = [],
        thread knownThread: Int64? = nil
    ) async throws -> Int64 {
        guard let login else { throw Core.Failure(description: String(localized: "Not signed in to the companion.")) }
        let ref = UUID().uuidString
        let isMMS = !attachments.isEmpty || !subject.isEmpty || numbers.count > 1
        if let knownThread {
            var bubble = SMSMessage()
            bubble.id = nextPendingID
            nextPendingID -= 1
            bubble.threadID = knownThread
            bubble.address = numbers.first ?? ""
            bubble.addresses = numbers
            bubble.group = numbers.count > 1
            bubble.body = body
            bubble.subject = subject
            bubble.box = .outbox
            bubble.delivery = .sending
            bubble.dateMs = Int64(Date().timeIntervalSince1970 * 1000)
            bubble.read = true
            bubble.kind = isMMS ? .mms : .sms
            if isMMS {
                bubble.parts = Self.parts(body: body, attachments: attachments)
            }
            pending[ref] = (knownThread, bubble.id)
            localDrafts[bubble.id] = LocalDraft(numbers: numbers, body: body, subject: subject, attachments: attachments)
            threads[knownThread, default: []].append(bubble)
        }
        do {
            let response = try await Core.companionSendMessage(
                login, to: numbers, body: body, subject: subject,
                attachments: attachments.map(\.proto), clientRef: ref
            )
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

    /// The parts a bubble shows before the companion has the message: the text, then the
    /// pictures (their data as the thumbnail, so they show at once).
    private static func parts(body: String, attachments: [DraftAttachment]) -> [Scr01_V1_MmsPart] {
        var parts: [Scr01_V1_MmsPart] = []
        for (index, attachment) in attachments.enumerated() {
            var part = Scr01_V1_MmsPart()
            part.id = -Int64(index) - 1
            part.contentType = attachment.contentType
            part.name = attachment.name
            part.size = Int64(attachment.data.count)
            part.width = Int32(clamping: attachment.width)
            part.height = Int32(clamping: attachment.height)
            if attachment.isImage { part.thumbnail = attachment.data }
            parts.append(part)
        }
        if !body.isEmpty {
            var text = Scr01_V1_MmsPart()
            text.id = -Int64(attachments.count) - 1
            text.contentType = "text/plain"
            text.text = body
            text.size = Int64(body.utf8.count)
            parts.append(text)
        }
        return parts
    }

    private func removePending(_ ref: String) {
        guard let entry = pending.removeValue(forKey: ref) else { return }
        threads[entry.thread]?.removeAll { $0.id == entry.id }
        localDrafts[entry.id] = nil
    }

    /// Sends a failed message again: an MMS from its row on the SCR01, anything else as
    /// a new message with the same text and attachments.
    func retry(_ message: SMSMessage) async throws {
        guard let login else { throw Core.Failure(description: String(localized: "Not signed in to the companion.")) }
        if message.id > 0, message.kind == .mms {
            update(message) {
                $0.delivery = .sending
                $0.box = .outbox
            }
            do {
                let response = try await Core.companionRetryMessage(login, mmsID: message.id, clientRef: UUID().uuidString)
                replace(response.message)
            } catch {
                update(message) {
                    $0.delivery = .failed
                    $0.box = .failed
                }
                throw error
            }
            return
        }
        var draft = LocalDraft(numbers: [message.address], body: message.body, subject: "", attachments: [])
        if message.id < 0 {
            draft = localDrafts.removeValue(forKey: message.id) ?? draft
            threads[message.threadID]?.removeAll { $0.id == message.id }
        }
        try await send(
            draft.body, to: draft.numbers, subject: draft.subject, attachments: draft.attachments,
            thread: message.threadID
        )
    }

    // MARK: MMS

    /// One part's bytes, or its thumbnail; kept in memory while signed in.
    func partData(_ message: SMSMessage, _ part: Scr01_V1_MmsPart, thumbnail: Bool) async throws -> Data {
        // A bubble not sent yet carries its pictures whole.
        if message.id < 0 || (thumbnail && !part.thumbnail.isEmpty) { return part.thumbnail }
        let key = "\(message.id):\(part.id):\(thumbnail ? "t" : "f")"
        if let cached = partCache.object(forKey: key as NSString) { return cached as Data }
        if let load = partLoads[key] { return try await load.value }
        guard let login else { throw Core.Failure(description: String(localized: "Not signed in to the companion.")) }
        let messageID = message.id
        let partID = part.id
        let load = Task {
            try await Core.companionMessagePart(login, messageID: messageID, partID: partID, thumbnail: thumbnail).data
        }
        partLoads[key] = load
        defer { partLoads[key] = nil }
        let data = try await load.value
        if login == self.login {
            partCache.setObject(data as NSData, forKey: key as NSString, cost: data.count)
        }
        return data
    }

    /// Downloads an MMS that is waiting, or failed, now.
    func download(_ message: SMSMessage) async {
        guard let login, message.id > 0 else { return }
        update(message) { $0.mmsDownload = .downloading }
        do {
            let row = try await Core.companionDownloadMessage(login, id: message.id)
            guard login == self.login else { return }
            if row.key != message.key, row.id != 0 {
                remove(keys: [message.key], from: message.threadID)
            }
            replace(row)
            loadError = nil
        } catch {
            update(message) { $0.mmsDownload = .failed }
            loadError = ADBMonitor.message(error)
        }
    }

    // MARK: Deleting

    /// Deletes messages on the SCR01 (and bubbles not sent yet here).
    func delete(_ messages: [SMSMessage]) async throws {
        guard !messages.isEmpty else { return }
        let keys = Set(messages.map(\.key))
        for message in messages where message.id < 0 {
            localDrafts[message.id] = nil
            pending = pending.filter { $0.value.id != message.id }
        }
        let thread = messages[0].threadID
        remove(keys: keys, from: thread)
        let remote = messages.filter { $0.id > 0 }.map(\.key)
        guard !remote.isEmpty else { return }
        guard let login else { throw Core.Failure(description: String(localized: "Not signed in to the companion.")) }
        do {
            try await Core.companionDeleteMessages(login, keys: remote)
            if thread != 0, let list = threads[thread], list.isEmpty, hasMore[thread] != true {
                removeConversation(thread)
            }
        } catch {
            if thread != 0 { await loadThread(thread) }
            throw error
        }
    }

    /// Deletes a whole conversation on the SCR01.
    func deleteConversation(_ thread: Int64) async throws {
        guard let login else { throw Core.Failure(description: String(localized: "Not signed in to the companion.")) }
        try await Core.companionDeleteMessages(login, keys: [], threadID: thread)
        removeConversation(thread)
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
        await save { $0.enabled = on }
    }

    /// Changes the messaging settings on the companion. Nil when saved, or why not.
    func save(_ change: (inout Scr01_V1_MessagingSettings) -> Void) async -> String? {
        guard let login else { return String(localized: "Not signed in to the companion.") }
        var settings = state?.settings ?? Scr01_V1_MessagingSettings()
        change(&settings)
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
        conversation(matching: [key])
    }

    /// Finds the conversation with exactly these recipients (normalized keys).
    func conversation(matching keys: [String]) -> Conversation? {
        let wanted = Set(keys.filter { !$0.isEmpty })
        guard !wanted.isEmpty else { return nil }
        return conversations.first { conversation in
            conversation.addresses.count == wanted.count
                && Set(conversation.addresses.map { Core.normalizeRecipient($0).key }) == wanted
        }
    }
}

// MARK: - MMS on messages

extension Scr01_V1_MmsPart {
    var isImage: Bool { contentType.lowercased().hasPrefix("image/") }
    var isText: Bool { contentType.lowercased().hasPrefix("text/plain") }
    var isSMIL: Bool { contentType.lowercased() == "application/smil" }
}

extension SMSMessage {
    /// An MMS, downloaded or not.
    var isMMS: Bool { kind == .mms || mmsPending }

    /// An MMS notification whose message is not here yet.
    var isMMSNotDownloaded: Bool { mmsPending || mmsDownload != .unspecified }

    /// The words to show: an MMS's text parts, else the body.
    var shownText: String {
        guard kind == .mms, !parts.isEmpty else { return body }
        return parts.filter(\.isText).map(\.text).filter { !$0.isEmpty }.joined(separator: "\n")
    }

    /// Pictures and other attachments, in order.
    var attachmentParts: [Scr01_V1_MmsPart] {
        parts.filter { !$0.isText && !$0.isSMIL }
    }

    /// For a notification or a list: the text, else what is attached.
    var summary: String {
        let text = shownText
        if !text.isEmpty { return text }
        let attached = attachmentParts
        let images = attached.filter(\.isImage).count
        if images == 1, attached.count == 1 { return String(localized: "Photo") }
        if images == attached.count, images > 1 { return String(localized: "\(images) Photos") }
        if !attached.isEmpty { return String(localized: "Attachment") }
        return isMMS ? String(localized: "Multimedia Message") : body
    }

    /// The same message as a bubble shown before the companion had it.
    func isSameDraft(as other: SMSMessage) -> Bool {
        guard kind == other.kind else { return false }
        if kind == .mms {
            return shownText == other.shownText && attachmentParts.count == other.attachmentParts.count
        }
        return body == other.body
    }
}
