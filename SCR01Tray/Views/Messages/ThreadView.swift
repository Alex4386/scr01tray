import SwiftUI

/// One conversation: its messages as bubbles, oldest at the top, and a field to reply.
struct ThreadView: View {
    @Environment(MessagesStore.self) private var store
    @Environment(ADBMonitor.self) private var adb
    @Environment(\.scenePhase) private var scenePhase
    let threadID: Int64

    @State private var draft = ""
    @State private var sendError: String?
    @State private var isSending = false

    private var messages: [SMSMessage] { store.threads[threadID] ?? [] }
    private var conversation: Conversation? { store.conversation(threadID) }

    /// The number replies go to: the conversation's, else the last message's.
    private var recipient: String? {
        if let address = conversation?.addresses.first, !address.isEmpty { return address }
        return messages.last(where: { !$0.address.isEmpty })?.address
    }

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
                    MessageBubble(message: message)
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
                text: $draft,
                canSend: store.canSend && recipient != nil && !isSending,
                placeholder: placeholder,
                format: store.state?.smsFormat ?? "",
                error: sendError,
                send: send
            )
        }
        .navigationTitle(title)
        #if os(iOS)
        .navigationBarTitleDisplayMode(.inline)
        #endif
        .toolbar {
            if adb.canCall, let recipient {
                ToolbarItem(placement: .primaryAction) {
                    Button("Call", systemImage: "phone") {
                        Task { _ = await adb.requestCall(recipient) }
                    }
                    .help("Call from the SCR01")
                }
            }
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

    private var placeholder: String {
        guard let state = store.state else { return String(localized: "Text Message") }
        if !state.canSend {
            return state.detail.isEmpty ? String(localized: "Sending isn't available") : state.detail
        }
        return String(localized: "Text Message")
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
                .disabled(!store.canSend)
            } else {
                Text(text)
                    .foregroundStyle(.secondary)
            }
        }
        .font(.caption)
        .padding(.bottom, 4)
    }

    private func send() {
        let body = draft.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !body.isEmpty, let recipient, !isSending else { return }
        draft = ""
        sendError = nil
        isSending = true
        Task {
            do {
                try await store.send(body, to: recipient, thread: threadID)
            } catch {
                sendError = ADBMonitor.message(error)
            }
            isSending = false
        }
    }
}

/// A message as a bubble: received on the leading side, sent on the trailing side in
/// the accent color. SwiftUI has no chat bubble, so this is drawn here, with system
/// colors only.
struct MessageBubble: View {
    let message: SMSMessage

    var body: some View {
        HStack {
            if message.isOutgoing { Spacer(minLength: 48) }
            content
                .padding(.horizontal, 12)
                .padding(.vertical, 8)
                .foregroundStyle(message.isOutgoing ? AnyShapeStyle(.white) : AnyShapeStyle(.primary))
                .background(
                    message.isOutgoing ? AnyShapeStyle(.tint) : AnyShapeStyle(.fill.secondary),
                    in: RoundedRectangle(cornerRadius: 18, style: .continuous)
                )
                .opacity(message.delivery == .sending ? 0.7 : 1)
                .textSelection(.enabled)
                .contextMenu {
                    Button("Copy", systemImage: "doc.on.doc") { copy(message.body) }
                }
                .accessibilityElement(children: .combine)
                .accessibilityLabel(message.isOutgoing ? Text("Sent") : Text("Received"))
                .accessibilityValue(Text(message.body))
            if !message.isOutgoing { Spacer(minLength: 48) }
        }
    }

    @ViewBuilder
    private var content: some View {
        if message.kind == .mms || message.mmsPending {
            Label("Multimedia message: downloading comes in a later version", systemImage: "photo")
                .font(.callout)
        } else {
            Text(message.body)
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
/// new line). Shows how many texts a long message takes.
struct MessageComposer: View {
    @Binding var text: String
    var canSend: Bool
    var placeholder: String
    /// MessagingState.sms_format, for counting parts.
    var format: String
    var error: String?
    var send: () -> Void

    private var measure: Scr01_V1_MeasureSmsResponse? {
        text.isEmpty ? nil : Core.measureSMS(text, format: format)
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
            if let measure, measure.tooLong || measure.parts > 1 {
                Text(measure.tooLong ? LocalizedStringKey("Too long to send") : LocalizedStringKey("\(measure.parts) messages"))
                    .font(.caption)
                    .foregroundStyle(measure.tooLong ? SCRTheme.critical : .secondary)
                    .monospacedDigit()
                    .padding(.horizontal, 6)
            }
            HStack(alignment: .bottom, spacing: 8) {
                field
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
    }

    @ViewBuilder
    private var field: some View {
        let field = TextField(placeholder, text: $text, axis: .vertical)
            .lineLimit(1...6)
            .textFieldStyle(.plain)
            .padding(.vertical, 4)
            .disabled(!canSend && text.isEmpty)
        #if os(macOS)
        field.onSubmit(trySend)
        #else
        field
        #endif
    }

    private var sendable: Bool {
        canSend && !text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty && measure?.tooLong != true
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
