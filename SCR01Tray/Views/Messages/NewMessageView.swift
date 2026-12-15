import PhotosUI
import SwiftUI

/// A new message to one number or several (a group MMS), with photos if wanted: checked
/// as it is typed, sent in its conversation when there already is one.
struct NewMessageView: View {
    @Environment(MessagesStore.self) private var store
    @Environment(\.dismiss) private var dismiss
    @State private var to = ""
    /// Numbers added so far (Return or a comma adds the one typed).
    @State private var recipients: [Scr01_V1_NormalizeRecipientResponse] = []
    @State private var draft = MessageDraft()
    @State private var photoItems: [PhotosPickerItem] = []
    @State private var isSending = false
    @State private var error: String?

    private static let maxRecipients = 20

    /// The number being typed, checked.
    private var typed: Scr01_V1_NormalizeRecipientResponse? {
        let trimmed = to.trimmingCharacters(in: .whitespacesAndNewlines.union(CharacterSet(charactersIn: ",;")))
        return trimmed.isEmpty ? nil : Core.normalizeRecipient(trimmed)
    }

    /// Everyone it goes to: the added numbers and a valid one being typed.
    private var allRecipients: [Scr01_V1_NormalizeRecipientResponse] {
        var all = recipients
        if let typed, typed.valid, !all.contains(where: { $0.key == typed.key }) { all.append(typed) }
        return all
    }

    private var existing: Conversation? { store.conversation(matching: allRecipients.map(\.key)) }

    private var choice: Scr01_V1_ChooseKindResponse {
        draft.kind(recipients: max(1, allRecipients.count), state: store.state, mmsAvailable: store.canSendMMS)
    }

    private var isMMS: Bool {
        switch choice.kind {
        case .mms: true
        case .sms: false
        default: !draft.attachments.isEmpty || allRecipients.count > 1
        }
    }

    private var measure: Scr01_V1_MeasureSmsResponse? {
        draft.text.isEmpty || isMMS ? nil : Core.measureSMS(draft.text, format: store.state?.smsFormat ?? "")
    }

    private var problem: String? {
        if draft.isEmpty || allRecipients.isEmpty { return nil }
        if !choice.error.isEmpty { return choice.error }
        if isMMS, let limits = store.mms {
            let budget = draft.budget(limits: limits, recipients: allRecipients.count)
            if !budget.fits, !budget.error.isEmpty { return budget.error }
        }
        if isMMS, !store.canSendMMS {
            let detail = store.mms?.detail ?? ""
            return detail.isEmpty ? String(localized: "MMS isn't available, so photos and group messages can't be sent.") : detail
        }
        if measure?.tooLong == true { return String(localized: "Too long to send") }
        return nil
    }

    var body: some View {
        NavigationStack {
            Form {
                recipientsSection
                messageSection
            }
            .formStyle(.grouped)
            .navigationTitle("New Message")
            #if os(iOS)
            .navigationBarTitleDisplayMode(.inline)
            #endif
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button("Cancel") { dismiss() }
                }
                ToolbarItem(placement: .confirmationAction) {
                    if isSending {
                        ProgressView().controlSize(.small)
                    } else {
                        Button("Send", action: send)
                            .disabled(!canSend)
                    }
                }
            }
            .onChange(of: to) { _, text in
                // A comma or a semicolon ends a number.
                if text.contains(where: { $0 == "," || $0 == ";" }) { addTyped() }
            }
            .onChange(of: photoItems) { _, items in
                guard !items.isEmpty, let limits = store.mms else { return }
                photoItems = []
                Task { await draft.add(items, limits: limits, recipients: max(1, allRecipients.count)) }
            }
        }
        #if os(macOS)
        .frame(minWidth: 440, minHeight: 420)
        #endif
    }

    private var recipientsSection: some View {
        Section {
            ForEach(recipients, id: \.key) { recipient in
                HStack {
                    Label(recipient.display, systemImage: "person.crop.circle")
                    Spacer()
                    Button("Remove", systemImage: "minus.circle.fill", role: .destructive) {
                        recipients.removeAll { $0.key == recipient.key }
                    }
                    .labelStyle(.iconOnly)
                    .buttonStyle(.borderless)
                    .foregroundStyle(.red)
                }
            }
            TextField("To", text: $to, prompt: recipients.isEmpty ? Text("Phone number") : Text("Add another number"))
                #if os(iOS)
                .textContentType(.telephoneNumber)
                .keyboardType(.phonePad)
                #endif
                .autocorrectionDisabled()
                .onSubmit(addTyped)
                .disabled(recipients.count >= Self.maxRecipients)
        } header: {
            Text("To")
        } footer: {
            if let typed, !typed.valid, !typed.error.isEmpty {
                Text(typed.error)
                    .foregroundStyle(.red)
            } else if allRecipients.count > 1 {
                Text("Sent as a group MMS: everyone sees the replies.")
            } else if let existing, let recipient = allRecipients.first {
                Text("Sends in your conversation with \(existing.displayAddresses.first ?? recipient.display).")
            }
        }
    }

    private var messageSection: some View {
        Section {
            TextField("Message", text: $draft.text, prompt: isMMS ? Text("MMS") : Text("Text Message"), axis: .vertical)
                .lineLimit(4...10)
            if !draft.attachments.isEmpty || draft.isAdding {
                DraftAttachmentStrip(draft: draft)
            }
            if store.mms != nil {
                PhotosPicker(
                    selection: $photoItems,
                    maxSelectionCount: max(1, attachmentsLeft),
                    matching: .images,
                    photoLibrary: .shared()
                ) {
                    Label("Add Photos", systemImage: "photo.on.rectangle")
                }
                .disabled(!store.canSendMMS || draft.isAdding || attachmentsLeft == 0)
            }
        } footer: {
            VStack(alignment: .leading, spacing: 4) {
                if let problem {
                    Text(problem)
                        .foregroundStyle(.red)
                } else if let size = draft.sizeLine(limits: store.mms) {
                    Text(size)
                        .monospacedDigit()
                } else if let measure, measure.parts > 1 {
                    Text("\(measure.parts) messages")
                }
                if let attachmentError = draft.attachmentError {
                    Text(attachmentError)
                        .foregroundStyle(.red)
                }
                if let error {
                    Text(error)
                        .foregroundStyle(.red)
                        .textSelection(.enabled)
                }
            }
        }
        .dropDestination(for: PickedImage.self) { items, _ in
            guard store.canSendMMS, let limits = store.mms, !items.isEmpty else { return false }
            Task {
                await draft.add(
                    items.map { (data: $0.data, name: nil) }, limits: limits, recipients: max(1, allRecipients.count)
                )
            }
            return true
        }
    }

    private var attachmentsLeft: Int {
        guard let limits = store.mms, limits.maxAttachments > 0 else { return 5 }
        return max(0, Int(limits.maxAttachments) - draft.attachments.count)
    }

    private var canSend: Bool {
        guard store.canSend, !allRecipients.isEmpty, !isSending, !draft.isAdding else { return false }
        if let typed, !typed.valid { return false }
        return !draft.isEmpty && problem == nil
    }

    /// Adds the number typed to the recipients when it is valid.
    private func addTyped() {
        guard let typed, typed.valid else { return }
        if !recipients.contains(where: { $0.key == typed.key }), recipients.count < Self.maxRecipients {
            recipients.append(typed)
        }
        to = ""
    }

    private func send() {
        guard canSend else { return }
        let numbers = allRecipients.map(\.number)
        let body = draft.trimmedText
        let attachments = draft.attachments
        let thread = existing?.threadID
        isSending = true
        error = nil
        Task {
            do {
                let sent = try await store.send(body, to: numbers, attachments: attachments, thread: thread)
                if sent != 0 { store.selection = sent }
                dismiss()
            } catch {
                self.error = ADBMonitor.message(error)
            }
            isSending = false
        }
    }
}
