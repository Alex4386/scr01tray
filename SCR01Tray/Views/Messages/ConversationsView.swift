import SwiftUI

/// Conversations beside the one shown, as in Messages; a stack on the iPhone.
struct ConversationsView: View {
    @Environment(MessagesStore.self) private var store
    @Environment(\.openSettingsPane) private var openSettingsPane
    @State private var query = ""
    @State private var showsNewMessage = false
    @State private var deleting: Conversation?
    @State private var deleteError: String?

    private var filtered: [Conversation] {
        guard !query.isEmpty else { return store.conversations }
        return store.conversations.filter { conversation in
            conversation.snippet.localizedCaseInsensitiveContains(query)
                || conversation.displayAddresses.contains { $0.localizedCaseInsensitiveContains(query) }
                || conversation.addresses.contains { $0.localizedCaseInsensitiveContains(query) }
        }
    }

    var body: some View {
        @Bindable var store = store
        NavigationSplitView {
            List(selection: $store.selection) {
                if let limitation = store.limitation {
                    Section {
                        Label(limitation, systemImage: "info.circle")
                            .font(.callout)
                            .foregroundStyle(.secondary)
                        Button("Text Message Settings…") { openSettingsPane(.companion) }
                    }
                }
                if let error = deleteError ?? store.loadError {
                    Section {
                        Label(error, systemImage: "exclamationmark.triangle")
                            .font(.callout)
                            .foregroundStyle(.secondary)
                            .textSelection(.enabled)
                    }
                }
                Section {
                    ForEach(filtered, id: \.threadID) { conversation in
                        ConversationRow(conversation: conversation)
                            .tag(conversation.threadID)
                            .swipeActions(edge: .leading) {
                                if store.canMarkRead, conversation.unread > 0 {
                                    Button("Mark as Read", systemImage: "envelope.open") {
                                        Task { await store.markRead(conversation.threadID) }
                                    }
                                    .tint(.blue)
                                }
                            }
                            .swipeActions(edge: .trailing) {
                                if store.canDelete {
                                    Button("Delete", systemImage: "trash", role: .destructive) {
                                        deleting = conversation
                                    }
                                }
                            }
                            .contextMenu {
                                if store.canMarkRead, conversation.unread > 0 {
                                    Button("Mark as Read", systemImage: "envelope.open") {
                                        Task { await store.markRead(conversation.threadID) }
                                    }
                                }
                                if store.canDelete {
                                    Divider()
                                    Button("Delete Conversation…", systemImage: "trash", role: .destructive) {
                                        deleting = conversation
                                    }
                                }
                            }
                    }
                }
            }
            .overlay {
                if store.conversations.isEmpty, !store.isLoading {
                    ContentUnavailableView("No Messages", systemImage: "message")
                } else if !query.isEmpty, filtered.isEmpty {
                    ContentUnavailableView.search(text: query)
                }
            }
            .searchable(text: $query)
            .refreshable { await store.reload() }
            .navigationTitle("Messages")
            #if os(macOS)
            .navigationSplitViewColumnWidth(min: 240, ideal: 300, max: 380)
            #endif
            .toolbar {
                ToolbarItem(placement: .primaryAction) {
                    Button("New Message", systemImage: "square.and.pencil") { showsNewMessage = true }
                        .disabled(!store.canSend)
                        .help("New Message")
                }
            }
            .dashboardToolbar(onRefresh: { Task { await store.reload() } })
        } detail: {
            if let selection = store.selection {
                ThreadView(threadID: selection)
                    .id(selection)
            } else {
                ContentUnavailableView("No Conversation Selected", systemImage: "message")
            }
        }
        .sheet(isPresented: $showsNewMessage) {
            NewMessageView()
                .environment(store)
        }
        .confirmationDialog(
            "Delete this conversation?",
            isPresented: Binding(get: { deleting != nil }, set: { if !$0 { deleting = nil } }),
            titleVisibility: .visible,
            presenting: deleting
        ) { conversation in
            Button("Delete", role: .destructive) {
                Task {
                    do {
                        try await store.deleteConversation(conversation.threadID)
                        deleteError = nil
                    } catch {
                        deleteError = ADBMonitor.message(error)
                    }
                }
            }
            Button("Cancel", role: .cancel) {}
        } message: { _ in
            Text("Its messages are deleted from the SCR01 too.")
        }
    }
}

/// A conversation in the list: who, the last message, when, and whether it is unread
/// or its last message failed.
private struct ConversationRow: View {
    let conversation: Conversation

    var body: some View {
        HStack(alignment: .top, spacing: 10) {
            Image(systemName: isGroup ? "person.2.circle.fill" : "person.crop.circle.fill")
                .font(.system(size: 32))
                .foregroundStyle(.secondary)
                .accessibilityHidden(true)
            VStack(alignment: .leading, spacing: 2) {
                HStack(alignment: .firstTextBaseline) {
                    Text(name)
                        .fontWeight(conversation.unread > 0 ? .semibold : .regular)
                        .lineLimit(1)
                    Spacer(minLength: 6)
                    Text(MessageRow.dateText(date))
                        .font(.caption)
                        .foregroundStyle(.secondary)
                        .monospacedDigit()
                }
                HStack(alignment: .top, spacing: 6) {
                    if conversation.hasAttachment_p {
                        Image(systemName: "paperclip")
                            .font(.caption)
                            .foregroundStyle(.secondary)
                            .accessibilityLabel("Attachment")
                    }
                    Text(snippet)
                        .font(.callout)
                        .foregroundStyle(.secondary)
                        .lineLimit(2)
                    Spacer(minLength: 0)
                    if conversation.lastFailed {
                        Image(systemName: "exclamationmark.circle")
                            .foregroundStyle(SCRTheme.critical)
                            .accessibilityLabel("Not Delivered")
                    } else if conversation.unread > 0 {
                        Circle()
                            .fill(SCRTheme.accent)
                            .frame(width: 9, height: 9)
                            .padding(.top, 4)
                            .accessibilityLabel("Unread")
                    }
                }
            }
        }
        .padding(.vertical, 2)
        .accessibilityElement(children: .combine)
    }

    private var isGroup: Bool { conversation.group || conversation.addresses.count > 1 }

    private var snippet: String {
        if !conversation.snippet.isEmpty { return conversation.snippet }
        return conversation.hasAttachment_p ? String(localized: "Attachment") : ""
    }

    private var name: String {
        let shown = conversation.displayAddresses.isEmpty ? conversation.addresses : conversation.displayAddresses
        return shown.isEmpty ? String(localized: "Unknown") : shown.joined(separator: ", ")
    }

    private var date: Date {
        Date(timeIntervalSince1970: TimeInterval(conversation.dateMs) / 1000)
    }
}
