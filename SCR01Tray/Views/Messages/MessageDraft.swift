import CoreTransferable
import Foundation
import Observation
import PhotosUI
import SwiftUI
import UniformTypeIdentifiers

/// A picture (or other file) ready to send in an MMS: already made small enough.
struct DraftAttachment: Identifiable, Sendable, Equatable {
    let id = UUID()
    let data: Data
    let contentType: String
    let name: String
    let width: Int
    let height: Int

    var isImage: Bool { contentType.hasPrefix("image/") }

    var proto: Scr01_V1_Attachment {
        var attachment = Scr01_V1_Attachment()
        attachment.contentType = contentType
        attachment.name = name
        attachment.data = data
        return attachment
    }
}

/// Picture bytes from the photo picker or a drop, in any image format.
struct PickedImage: Transferable {
    let data: Data

    static var transferRepresentation: some TransferRepresentation {
        DataRepresentation(importedContentType: .image) { PickedImage(data: $0) }
    }
}

/// A message being written: its text and attachments, and whether it fits what the
/// SCR01 can send (SMS or MMS, the carrier's MMS limits). The rules are the Go core's
/// (messages.chooseKind, messages.mmsBudget).
@MainActor
@Observable
final class MessageDraft {
    var text = ""
    private(set) var attachments: [DraftAttachment] = []
    /// Why a picture could not be added.
    var attachmentError: String?
    private(set) var isAdding = false

    var trimmedText: String { text.trimmingCharacters(in: .whitespacesAndNewlines) }
    var isEmpty: Bool { trimmedText.isEmpty && attachments.isEmpty }
    var attachmentBytes: Int64 { attachments.reduce(0) { $0 + Int64($1.data.count) } }

    func remove(_ attachment: DraftAttachment) {
        attachments.removeAll { $0.id == attachment.id }
        attachmentError = nil
    }

    func clear() {
        text = ""
        attachments = []
        attachmentError = nil
    }

    /// SMS or MMS for this many recipients, or why it can't go.
    func kind(recipients: Int, state: MessagingState?, mmsAvailable: Bool) -> Scr01_V1_ChooseKindResponse {
        Core.chooseMessageKind(
            recipients: recipients, attachments: attachments.count, subject: "", body: trimmedText,
            format: state?.smsFormat ?? "", mmsAvailable: mmsAvailable
        )
    }

    /// Whether the MMS as it is fits the carrier's limits.
    func budget(limits: Scr01_V1_MmsState, recipients: Int, newImages: Int = 0) -> Scr01_V1_MmsBudgetResponse {
        Core.mmsBudget(
            limits: limits, body: trimmedText, subject: "", attachmentSizes: attachments.map { Int64($0.data.count) },
            recipients: recipients, newImages: newImages
        )
    }

    /// Adds photos from the picker, made small enough for what is left of the message.
    func add(_ items: [PhotosPickerItem], limits: Scr01_V1_MmsState, recipients: Int) async {
        var loaded: [(data: Data, name: String?)] = []
        for item in items {
            if let picked = try? await item.loadTransferable(type: PickedImage.self) {
                loaded.append((data: picked.data, name: nil))
            } else {
                attachmentError = String(localized: "A photo couldn't be loaded.")
            }
        }
        await add(loaded, limits: limits, recipients: recipients)
    }

    /// Adds pictures (data and an optional file name), made small enough.
    func add(_ images: [(data: Data, name: String?)], limits: Scr01_V1_MmsState, recipients: Int) async {
        guard !images.isEmpty else { return }
        isAdding = true
        defer { isAdding = false }
        for (index, image) in images.enumerated() {
            let budget = budget(limits: limits, recipients: recipients, newImages: images.count - index)
            if !budget.error.isEmpty, budget.bytesPerNewImage <= 0 {
                attachmentError = budget.error
                return
            }
            if budget.attachmentsLeft <= 0, limits.maxAttachments > 0 {
                attachmentError = String(localized: "No more attachments fit in one message.")
                return
            }
            do {
                let reduced = try await ImageReducer.reduce(
                    image.data, name: image.name,
                    maxWidth: Int(limits.maxImageWidth), maxHeight: Int(limits.maxImageHeight),
                    budget: budget.bytesPerNewImage
                )
                attachments.append(DraftAttachment(
                    data: reduced.data, contentType: reduced.contentType, name: reduced.name,
                    width: reduced.width, height: reduced.height
                ))
                attachmentError = nil
            } catch {
                attachmentError = error.localizedDescription
            }
        }
    }

    /// "320 KB of 1 MB": what the message takes of the carrier's limit; nil without
    /// attachments or a limit.
    func sizeLine(limits: Scr01_V1_MmsState?) -> String? {
        guard !attachments.isEmpty, let limits, limits.maxMessageBytes > 0 else { return nil }
        let used = attachmentBytes + Int64(trimmedText.utf8.count)
        let usedText = ByteCountFormatter.string(fromByteCount: used, countStyle: .file)
        let limitText = ByteCountFormatter.string(fromByteCount: limits.maxMessageBytes, countStyle: .file)
        return String(localized: "\(usedText) of \(limitText)")
    }
}
