import PhotosUI
import SwiftUI

/// One conversation: its messages as bubbles, oldest at the top, and a field to reply.
struct ThreadView: View {
    @Environment(MessagesStore.self) private var store
    @Environment(ADBMonitor.self) private var adb
    @Environment(\.scenePhase) private var scenePhase
    let threadID: Int64

    @State private var draft = MessageDraft()
    @State private var sendError: String?
    @State private var isSending = false
    @State private var deleting: SMSMessage?

    private var messages: [SMSMessage] { store.threads[threadID] ?? [] }
    private var conversation: Conversation? { store.conversation(threadID) }

    /// The numbers replies go to: the conversation's (several in a group), else the last
    /// message's.
    private var recipients: [String] {
        let addresses = conversation?.addresses.filter { !$0.isEmpty } ?? []
        if !addresses.isEmpty { return addresses }
        if let last = messages.last(where: { !$0.addresses.isEmpty }) { return last.addresses }
        if let address = messages.last(where: { !$0.address.isEmpty })?.address { return [address] }
        return []
    }

    private var isGroup: Bool { conversation?.group == true || recipients.count > 1 }

    private var title: String {
        if let conversation {
            let shown = conversation.displayAddresses.isEmpty ? conversation.addresses : conversation.displayAddresses
            if !shown.isEmpty { return shown.joined(separator: ", ") }
        }
        return messages.last?.shownAddress ?? String(localized: "Conversation")
    }

    var body: some View {
        ScrollView {
            LazyVStack(spacing: 4) {
                if store.hasMore[threadID] == true {
                    ProgressView()
                        .padding()
                        .onAppear { Task { await store.loadOlder(threadID) } }
                }
                ForEach(Array(messages.enumerated()), id: \.element.key) { index, message in
                    if let separator = separator(at: index) {
                        Text(separator)
                            .font(.caption)
                            .foregroundStyle(.secondary)
                            .frame(maxWidth: .infinity)
                            .padding(.top, 12)
                            .padding(.bottom, 4)
                    }
                    MessageBubble(
                        message: message,
                        sender: sender(at: index),
                        onDelete: store.canDelete || message.id < 0 ? { deleting = message } : nil
                    )
                    if let status = status(at: index) {
                        statusLine(status, for: message)
                    }
                }
            }
            .padding(.horizontal, 16)
            .padding(.vertical, 12)
        }
        .defaultScrollAnchor(.bottom)
        .overlay {
            if messages.isEmpty, store.hasMore[threadID] == nil {
                ProgressView()
            }
        }
        .safeAreaInset(edge: .bottom) {
            MessageComposer(
                draft: draft,
                canSend: store.canSend && !recipients.isEmpty && !isSending,
                mmsAvailable: store.canSendMMS,
                limits: store.mms,
                recipients: recipients.count,
                state: store.state,
                unavailable: unavailable,
                error: sendError,
                send: send
            )
        }
        .navigationTitle(title)
        #if os(iOS)
        .navigationBarTitleDisplayMode(.inline)
        #endif
        .toolbar {
            if adb.canCall, !isGroup, let recipient = recipients.first {
                ToolbarItem(placement: .primaryAction) {
                    Button("Call", systemImage: "phone") {
                        Task { _ = await adb.requestCall(recipient) }
                    }
                    .help("Call from the SCR01")
                }
            }
        }
        .confirmationDialog(
            "Delete this message?",
            isPresented: Binding(get: { deleting != nil }, set: { if !$0 { deleting = nil } }),
            titleVisibility: .visible,
            presenting: deleting
        ) { message in
            Button("Delete", role: .destructive) {
                Task {
                    do {
                        try await store.delete([message])
                    } catch {
                        sendError = ADBMonitor.message(error)
                    }
                }
            }
            Button("Cancel", role: .cancel) {}
        } message: { _ in
            Text("It is deleted from the SCR01 too.")
        }
        .task(id: threadID) {
            await store.loadThread(threadID)
            markReadIfShown()
        }
        .onAppear {
            store.isViewing = scenePhase == .active
            markReadIfShown()
        }
        .onDisappear { store.isViewing = false }
        .onChange(of: scenePhase) { _, phase in
            store.isViewing = phase == .active
            markReadIfShown()
        }
    }

    /// Why nothing can be sent, for the field's placeholder; nil when sending works.
    private var unavailable: String? {
        guard let state = store.state, !state.canSend else { return nil }
        return state.detail.isEmpty ? String(localized: "Sending isn't available") : state.detail
    }

    private func markReadIfShown() {
        guard scenePhase == .active else { return }
        Task { await store.markRead(threadID) }
    }

    /// A date line before a message when the day changed or an hour passed.
    private func separator(at index: Int) -> String? {
        let date = messages[index].date
        if index > 0 {
            let previous = messages[index - 1].date
            if Calendar.current.isDate(previous, inSameDayAs: date), date.timeIntervalSince(previous) < 3600 {
                return nil
            }
        }
        if Calendar.current.isDateInToday(date) {
            return date.formatted(date: .omitted, time: .shortened)
        }
        return date.formatted(.dateTime.weekday(.abbreviated).month(.abbreviated).day().hour().minute())
    }

    /// In a group: who sent a received message, above the first of a run from them.
    private func sender(at index: Int) -> String? {
        guard isGroup else { return nil }
        let message = messages[index]
        guard !message.isOutgoing else { return nil }
        if index > 0 {
            let previous = messages[index - 1]
            if !previous.isOutgoing, previous.address == message.address, separator(at: index) == nil {
                return nil
            }
        }
        return message.shownAddress
    }

    /// Under the last outgoing message, and under every failed one: how far it got.
    private func status(at index: Int) -> String? {
        let message = messages[index]
        guard message.isOutgoing else { return nil }
        if message.deliveryFailed { return message.deliveryText }
        let lastOutgoing = messages.lastIndex(where: \.isOutgoing)
        return index == lastOutgoing ? message.deliveryText : nil
    }

    private func statusLine(_ text: String, for message: SMSMessage) -> some View {
        HStack(spacing: 6) {
            Spacer(minLength: 0)
            if message.deliveryFailed {
                Image(systemName: "exclamationmark.circle.fill")
                    .foregroundStyle(SCRTheme.critical)
                Text(text)
                    .foregroundStyle(SCRTheme.critical)
                Button("Try Again") {
                    Task {
                        do {
                            try await store.retry(message)
                            sendError = nil
                        } catch {
                            sendError = ADBMonitor.message(error)
                        }
                    }
                }
                .buttonStyle(.borderless)
                .disabled(!store.canSend || (message.isMMS && !store.canSendMMS))
            } else {
                Text(text)
                    .foregroundStyle(.secondary)
            }
        }
        .font(.caption)
        .padding(.bottom, 4)
    }

    private func send() {
        let body = draft.trimmedText
        let attachments = draft.attachments
        guard !body.isEmpty || !attachments.isEmpty, !recipients.isEmpty, !isSending else { return }
        let to = recipients
        draft.clear()
        sendError = nil
        isSending = true
        Task {
            do {
                try await store.send(body, to: to, attachments: attachments, thread: threadID)
            } catch {
                sendError = ADBMonitor.message(error)
            }
            isSending = false
        }
    }
}

/// A message as a bubble: received on the leading side, sent on the trailing side in
/// the accent color. An MMS shows its pictures above its text. SwiftUI has no chat
/// bubble, so this is drawn here, with system colors only.
struct MessageBubble: View {
    @Environment(MessagesStore.self) private var store
    let message: SMSMessage
    /// In a group, who sent it (received messages, first of a run).
    var sender: String?
    var onDelete: (() -> Void)?

    var body: some View {
        HStack {
            if message.isOutgoing { Spacer(minLength: 48) }
            VStack(alignment: message.isOutgoing ? .trailing : .leading, spacing: 4) {
                if let sender {
                    Text(sender)
                        .font(.caption)
                        .foregroundStyle(.secondary)
                        .padding(.horizontal, 12)
                }
                if message.isMMSNotDownloaded {
                    bubble { MmsNoticeView(message: message) }
                } else {
                    ForEach(message.attachmentParts, id: \.id) { part in
                        if part.isImage {
                            MmsImageThumbnail(message: message, part: part)
                                .opacity(message.delivery == .sending ? 0.7 : 1)
                                .contextMenu { menu(part) }
                        } else {
                            bubble { AttachmentFileRow(message: message, part: part) }
                        }
                    }
                    if !text.isEmpty || !message.subject.isEmpty {
                        bubble {
                            VStack(alignment: .leading, spacing: 2) {
                                if !message.subject.isEmpty {
                                    Text(message.subject).fontWeight(.semibold)
                                }
                                if !text.isEmpty {
                                    Text(text)
                                }
                            }
                        }
                        .textSelection(.enabled)
                    }
                }
            }
            .accessibilityElement(children: .contain)
            .accessibilityLabel(message.isOutgoing ? Text("Sent") : Text("Received"))
            .accessibilityValue(Text(message.summary))
            if !message.isOutgoing { Spacer(minLength: 48) }
        }
    }

    private var text: String { message.shownText }

    private func bubble<Content: View>(@ViewBuilder _ content: () -> Content) -> some View {
        content()
            .padding(.horizontal, 12)
            .padding(.vertical, 8)
            .foregroundStyle(message.isOutgoing ? AnyShapeStyle(.white) : AnyShapeStyle(.primary))
            .tint(message.isOutgoing ? .white : nil)
            .background(
                message.isOutgoing ? AnyShapeStyle(.tint) : AnyShapeStyle(.fill.secondary),
                in: RoundedRectangle(cornerRadius: 18, style: .continuous)
            )
            .opacity(message.delivery == .sending ? 0.7 : 1)
            .contextMenu { menu(nil) }
    }

    @ViewBuilder
    private func menu(_ part: Scr01_V1_MmsPart?) -> some View {
        if !text.isEmpty {
            Button("Copy", systemImage: "doc.on.doc") { copy(text) }
        }
        if let part, message.id > 0 {
            SaveAttachmentButton(message: message, part: part)
        }
        if let onDelete {
            Divider()
            Button("Delete…", systemImage: "trash", role: .destructive, action: onDelete)
        }
    }

    private func copy(_ text: String) {
        #if os(macOS)
        NSPasteboard.general.clearContents()
        NSPasteboard.general.setString(text, forType: .string)
        #else
        UIPasteboard.general.string = text
        #endif
    }
}

/// The reply field: grows to six lines; Return sends on the Mac (Option-Return for a
/// new line). Pictures come from the photo picker or a drop and make it an MMS; shows
/// how many texts a long message takes, or how much of the MMS limit it uses.
struct MessageComposer: View {
    let draft: MessageDraft
    var canSend: Bool
    /// The companion can send MMS now.
    var mmsAvailable: Bool
    /// The carrier's MMS limits; nil from companions without MMS.
    var limits: Scr01_V1_MmsState?
    var recipients: Int
    var state: MessagingState?
    /// Why nothing can be sent, as the placeholder.
    var unavailable: String?
    var error: String?
    var send: () -> Void

    @State private var photoItems: [PhotosPickerItem] = []

    private var choice: Scr01_V1_ChooseKindResponse {
        draft.kind(recipients: max(1, recipients), state: state, mmsAvailable: mmsAvailable)
    }

    private var isMMS: Bool {
        switch choice.kind {
        case .mms: true
        case .sms: false
        default: !draft.attachments.isEmpty || recipients > 1
        }
    }

    private var measure: Scr01_V1_MeasureSmsResponse? {
        draft.text.isEmpty || isMMS ? nil : Core.measureSMS(draft.text, format: state?.smsFormat ?? "")
    }

    private var budget: Scr01_V1_MmsBudgetResponse? {
        guard isMMS, let limits else { return nil }
        return draft.budget(limits: limits, recipients: max(1, recipients))
    }

    /// Why this message can't go as it is, for the line above the field.
    private var problem: String? {
        if draft.isEmpty { return nil }
        if !choice.error.isEmpty { return choice.error }
        if let budget, !budget.fits, !budget.error.isEmpty { return budget.error }
        if measure?.tooLong == true { return String(localized: "Too long to send") }
        return nil
    }

    private var placeholder: String {
        if let unavailable { return unavailable }
        return isMMS ? String(localized: "MMS") : String(localized: "Text Message")
    }

    private var canAttach: Bool {
        mmsAvailable && limits != nil && !draft.isAdding && (limits.map { draft.attachments.count < Int($0.maxAttachments) || $0.maxAttachments <= 0 } ?? false)
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 4) {
            if let error {
                Text(error)
                    .font(.caption)
                    .foregroundStyle(SCRTheme.critical)
                    .textSelection(.enabled)
                    .padding(.horizontal, 6)
            }
            if let attachmentError = draft.attachmentError {
                Text(attachmentError)
                    .font(.caption)
                    .foregroundStyle(SCRTheme.critical)
                    .padding(.horizontal, 6)
            }
            if let problem {
                Text(problem)
                    .font(.caption)
                    .foregroundStyle(SCRTheme.critical)
                    .padding(.horizontal, 6)
            } else if let size = draft.sizeLine(limits: limits) {
                Text(size)
                    .font(.caption)
                    .foregroundStyle(.secondary)
                    .monospacedDigit()
                    .padding(.horizontal, 6)
            } else if let measure, measure.parts > 1 {
                Text("\(measure.parts) messages")
                    .font(.caption)
                    .foregroundStyle(.secondary)
                    .monospacedDigit()
                    .padding(.horizontal, 6)
            }
            HStack(alignment: .bottom, spacing: 8) {
                if limits != nil {
                    PhotosPicker(
                        selection: $photoItems,
                        maxSelectionCount: max(1, attachmentsLeft),
                        matching: .images,
                        photoLibrary: .shared()
                    ) {
                        Label("Add Photos", systemImage: "photo.on.rectangle")
                            .labelStyle(.iconOnly)
                            .font(.title3)
                    }
                    .buttonStyle(.borderless)
                    .disabled(!canAttach)
                    .help(mmsAvailable ? Text("Add Photos") : Text("MMS isn't available"))
                    .padding(.bottom, 4)
                }
                VStack(alignment: .leading, spacing: 6) {
                    if !draft.attachments.isEmpty || draft.isAdding {
                        DraftAttachmentStrip(draft: draft)
                            .padding(.top, 4)
                    }
                    field
                }
                Button("Send", systemImage: "arrow.up.circle.fill", action: trySend)
                    .labelStyle(.iconOnly)
                    .font(.title2)
                    .buttonStyle(.borderless)
                    .disabled(!sendable)
                    .keyboardShortcut(.return, modifiers: .command)
            }
            .padding(.leading, 14)
            .padding(.trailing, 6)
            .padding(.vertical, 6)
            .composerBackground()
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 8)
        .dropDestination(for: PickedImage.self) { items, _ in
            guard canAttach, let limits, !items.isEmpty else { return false }
            Task { await draft.add(items.map { (data: $0.data, name: nil) }, limits: limits, recipients: max(1, recipients)) }
            return true
        }
        .onChange(of: photoItems) { _, items in
            guard !items.isEmpty, let limits else { return }
            photoItems = []
            Task { await draft.add(items, limits: limits, recipients: max(1, recipients)) }
        }
    }

    private var attachmentsLeft: Int {
        guard let limits, limits.maxAttachments > 0 else { return 5 }
        return max(0, Int(limits.maxAttachments) - draft.attachments.count)
    }

    @ViewBuilder
    private var field: some View {
        @Bindable var draft = draft
        let field = TextField(placeholder, text: $draft.text, axis: .vertical)
            .lineLimit(1...6)
            .textFieldStyle(.plain)
            .padding(.vertical, 4)
            .disabled(!canSend && draft.text.isEmpty)
        #if os(macOS)
        field.onSubmit(trySend)
        #else
        field
        #endif
    }

    private var sendable: Bool {
        canSend && !draft.isEmpty && !draft.isAdding && problem == nil
            && (!isMMS || mmsAvailable)
    }

    private func trySend() {
        guard sendable else { return }
        send()
    }
}

private extension View {
    /// Liquid Glass behind the composer on OS 26; the bar material before.
    @ViewBuilder
    func composerBackground() -> some View {
        if #available(iOS 26, macOS 26, *) {
            glassEffect(.regular.interactive(), in: RoundedRectangle(cornerRadius: 20, style: .continuous))
        } else {
            background(.bar, in: RoundedRectangle(cornerRadius: 20, style: .continuous))
        }
    }
}
