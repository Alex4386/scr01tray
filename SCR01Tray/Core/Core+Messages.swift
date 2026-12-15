import Foundation

/// MMS through the companion: sending with attachments or to a group, parts, download,
/// delete, and the composing rules (what fits, SMS or MMS). The rules are the Go core's
/// (internal/mms); methods named in proto/scr01/v1/core.proto.
extension Core {
    /// Sends an SMS or an MMS: an MMS when there are attachments, a subject or several
    /// numbers. The core uploads attachments first when they are large. A retry with the
    /// same ref is not sent twice.
    static func companionSendMessage(
        _ login: Scr01_V1_CompanionLogin, to numbers: [String], body: String, subject: String = "",
        attachments: [Scr01_V1_Attachment] = [], clientRef: String
    ) async throws -> Scr01_V1_SendMessageResponse {
        var request = companionRequest(login)
        request.to = numbers
        request.body = body
        request.subject = subject
        request.attachments = attachments
        request.clientRef = clientRef
        return try await background("companion.sendMessage", request, as: Scr01_V1_SendMessageResponse.self)
    }

    /// Sends an MMS that failed again, from its row on the SCR01.
    static func companionRetryMessage(
        _ login: Scr01_V1_CompanionLogin, mmsID: Int64, clientRef: String
    ) async throws -> Scr01_V1_SendMessageResponse {
        var request = companionRequest(login)
        request.retryID = mmsID
        request.clientRef = clientRef
        return try await background("companion.sendMessage", request, as: Scr01_V1_SendMessageResponse.self)
    }

    /// Marks SMS and MMS rows read (by id), or a whole conversation (threadID).
    @discardableResult
    static func companionMarkMessagesRead(
        _ login: Scr01_V1_CompanionLogin, threadID: Int64, smsIDs: [Int64], mmsIDs: [Int64]
    ) async throws -> Int {
        var request = companionRequest(login)
        request.threadID = threadID
        request.messageIds = smsIDs
        request.mmsIds = mmsIDs
        return Int(try await background("companion.markRead", request, as: Scr01_V1_MarkReadResponse.self).updated)
    }

    /// One MMS part's bytes, whole; or its thumbnail (images only).
    static func companionMessagePart(
        _ login: Scr01_V1_CompanionLogin, messageID: Int64, partID: Int64, thumbnail: Bool
    ) async throws -> Scr01_V1_GetMessagePartResponse {
        var request = companionRequest(login)
        request.messageID = messageID
        request.partID = partID
        request.thumbnail = thumbnail
        return try await background("companion.messagePart", request, as: Scr01_V1_GetMessagePartResponse.self)
    }

    /// Downloads a pending MMS now; the row as it is after.
    static func companionDownloadMessage(_ login: Scr01_V1_CompanionLogin, id: Int64) async throws -> SMSMessage {
        var request = companionRequest(login)
        request.messageID = id
        return try await background("companion.downloadMessage", request, as: Scr01_V1_DownloadMessageResponse.self).message
    }

    /// Deletes messages by key ("sms:<id>", "mms:<id>"), or a whole conversation.
    @discardableResult
    static func companionDeleteMessages(
        _ login: Scr01_V1_CompanionLogin, keys: [String], threadID: Int64 = 0
    ) async throws -> Int {
        var request = companionRequest(login)
        request.messageKeys = keys
        request.threadID = threadID
        return Int(try await background("companion.deleteMessages", request, as: Scr01_V1_DeleteMessagesResponse.self).deleted)
    }

    /// What a message being composed leaves for new pictures. No network.
    static func mmsBudget(
        limits: Scr01_V1_MmsState, body: String, subject: String, attachmentSizes: [Int64],
        recipients: Int, newImages: Int
    ) -> Scr01_V1_MmsBudgetResponse {
        var request = Scr01_V1_MmsBudgetRequest()
        request.limits = limits
        request.body = body
        request.subject = subject
        request.attachmentSizes = attachmentSizes
        request.recipients = Int32(clamping: recipients)
        request.newImages = Int32(clamping: newImages)
        return (try? call("messages.mmsBudget", request, as: Scr01_V1_MmsBudgetResponse.self)) ?? .init()
    }

    /// Whether a message goes as SMS or MMS, or why it can't go. No network.
    static func chooseMessageKind(
        recipients: Int, attachments: Int, subject: String, body: String, format: String, mmsAvailable: Bool
    ) -> Scr01_V1_ChooseKindResponse {
        var request = Scr01_V1_ChooseKindRequest()
        request.recipients = Int32(clamping: recipients)
        request.attachments = Int32(clamping: attachments)
        request.subject = subject
        request.body = body
        request.format = format
        request.mmsAvailable = mmsAvailable
        return (try? call("messages.chooseKind", request, as: Scr01_V1_ChooseKindResponse.self)) ?? .init()
    }
}
