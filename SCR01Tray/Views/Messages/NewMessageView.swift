import SwiftUI

/// A text to a number: checked as it is typed, sent in its conversation when there
/// already is one.
struct NewMessageView: View {
    @Environment(MessagesStore.self) private var store
    @Environment(\.dismiss) private var dismiss
    @State private var to = ""
    @State private var text = ""
    @State private var isSending = false
    @State private var error: String?

    private var recipient: Scr01_V1_NormalizeRecipientResponse? {
        let trimmed = to.trimmingCharacters(in: .whitespacesAndNewlines)
        return trimmed.isEmpty ? nil : Core.normalizeRecipient(trimmed)
    }

    private var measure: Scr01_V1_MeasureSmsResponse? {
        text.isEmpty ? nil : Core.measureSMS(text, format: store.state?.smsFormat ?? "")
    }

    var body: some View {
        NavigationStack {
            Form {
                Section {
                    TextField("To", text: $to, prompt: Text("Phone number"))
                        #if os(iOS)
                        .textContentType(.telephoneNumber)
                        .keyboardType(.phonePad)
                        #endif
                        .autocorrectionDisabled()
                } footer: {
                    if let recipient, !recipient.valid, !recipient.error.isEmpty {
                        Text(recipient.error)
                            .foregroundStyle(.red)
                    } else if let recipient, recipient.valid, store.conversation(matching: recipient.key) != nil {
                        Text("Sends in your conversation with \(recipient.display).")
                    }
                }

                Section {
                    TextField("Message", text: $text, prompt: Text("Text Message"), axis: .vertical)
                        .lineLimit(4...10)
                } footer: {
                    VStack(alignment: .leading, spacing: 4) {
                        if let measure, measure.tooLong {
                            Text("Too long to send")
                                .foregroundStyle(.red)
                        } else if let measure, measure.parts > 1 {
                            Text("\(measure.parts) messages")
                        }
                        if let error {
                            Text(error)
                                .foregroundStyle(.red)
                                .textSelection(.enabled)
                        }
                    }
                }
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
        }
        #if os(macOS)
        .frame(minWidth: 420, minHeight: 360)
        #endif
    }

    private var canSend: Bool {
        guard store.canSend, recipient?.valid == true else { return false }
        return !text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty && measure?.tooLong != true
    }

    private func send() {
        guard canSend, let recipient else { return }
        let body = text.trimmingCharacters(in: .whitespacesAndNewlines)
        let existing = store.conversation(matching: recipient.key)
        isSending = true
        error = nil
        Task {
            do {
                let thread = try await store.send(body, to: recipient.number, thread: existing?.threadID)
                if thread != 0 { store.selection = thread }
                dismiss()
            } catch {
                self.error = ADBMonitor.message(error)
            }
            isSending = false
        }
    }
}
