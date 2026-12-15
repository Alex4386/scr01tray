import Foundation
import SCR01TrayCore
import SwiftProtobuf

/// The shared Go core, libscr01tray. Every method is named in
/// proto/scr01/v1/core.proto and takes and returns its messages; the rules (the
/// SCR01's API, usage, signal, addresses) live there, not here.
enum Core {
    struct Failure: Error, CustomStringConvertible {
        let description: String
        /// What kind of error, for companion methods; unspecified otherwise.
        let kind: Scr01_V1_ErrorKind
        /// How long the companion holds sign-in back (sign-in limited).
        let retryAfter: TimeInterval?

        init(description: String, kind: Scr01_V1_ErrorKind = .unspecified, retryAfter: TimeInterval? = nil) {
            self.description = description
            self.kind = kind
            self.retryAfter = retryAfter
        }
    }

    // MARK: Methods

    /// Which notifications two readings in a row call for, and what to remember for the
    /// next check. No network: quick enough for the main thread.
    static func checkAlerts(
        previous: Scr01_V1_AlertReading, current: Scr01_V1_AlertReading,
        settings: Scr01_V1_AlertSettings, state: Scr01_V1_AlertState
    ) -> Scr01_V1_CheckAlertsResponse {
        var request = Scr01_V1_CheckAlertsRequest()
        request.previous = previous
        request.current = current
        request.settings = settings
        request.state = state
        return (try? call("alerts.check", request, as: Scr01_V1_CheckAlertsResponse.self)) ?? Scr01_V1_CheckAlertsResponse()
    }

    /// The base URL and host for what the user typed, or nil when it is no address.
    static func normalizeAddress(_ text: String) -> (baseURL: String, host: String)? {
        var request = Scr01_V1_NormalizeAddressRequest()
        request.text = text
        // No network: quick enough to call on the main thread.
        guard let response = try? call("address.normalize", request, as: Scr01_V1_NormalizeAddressResponse.self),
              response.valid
        else {
            return nil
        }
        return (response.baseURL, response.host)
    }

    static func fetch(
        baseURL: String, password: String?, includeInfo: Bool, previous: DeviceStatus?
    ) async throws -> Scr01_V1_FetchResponse {
        var request = Scr01_V1_FetchRequest()
        request.baseURL = baseURL
        request.password = password ?? ""
        request.includeInfo = includeInfo
        if let previous {
            request.previous = previous
        }
        return try await background("mhs.fetch", request, as: Scr01_V1_FetchResponse.self)
    }

    static func signOut(baseURL: String) async {
        var request = Scr01_V1_SignOutRequest()
        request.baseURL = baseURL
        _ = try? await background("mhs.signOut", request, as: Scr01_V1_Empty.self)
    }

    /// Signs out and drops the session, e.g. when the address or password changes.
    static func forget(baseURL: String) async {
        var request = Scr01_V1_ForgetRequest()
        request.baseURL = baseURL
        _ = try? await background("mhs.forget", request, as: Scr01_V1_Empty.self)
    }

    /// Drops the session without sending anything: the address may not be the SCR01's
    /// any more (remote mode on another network). The page ends the session by itself.
    static func drop(baseURL: String) async {
        var request = Scr01_V1_ForgetRequest()
        request.baseURL = baseURL
        _ = try? await background("mhs.drop", request, as: Scr01_V1_Empty.self)
    }

    // MARK: Android output, for the disk image build's ADB

    /// The commands whose output the parsers below read.
    static let androidCommands: Scr01_V1_AndroidCommands = (try? call(
        "android.commands", Scr01_V1_Empty(), as: Scr01_V1_AndroidCommands.self
    )) ?? Scr01_V1_AndroidCommands()

    static func parseDevices(_ text: String) -> [ADBDevice] {
        var request = Scr01_V1_ParseDevicesRequest()
        request.text = text
        return (try? call("android.parseDevices", request, as: Scr01_V1_ParseDevicesResponse.self))?.devices ?? []
    }

    static func parseStatus(battery: String, registry: String, props: String) -> Scr01_V1_AndroidStatus {
        var request = Scr01_V1_ParseStatusRequest()
        request.battery = battery
        request.telephonyRegistry = registry
        request.props = props
        return (try? call("android.parseStatus", request, as: Scr01_V1_AndroidStatus.self)) ?? .init()
    }

    static func parseMessages(_ text: String) -> Scr01_V1_ParseMessagesResponse {
        var request = Scr01_V1_ParseMessagesRequest()
        request.text = text
        return (try? call("android.parseMessages", request, as: Scr01_V1_ParseMessagesResponse.self)) ?? .init()
    }

    // MARK: Companion

    /// The capabilities, and the certificate fingerprint seen: to pin when there was none.
    static func companionCapabilities(
        _ login: Scr01_V1_CompanionLogin
    ) async throws -> Scr01_V1_CompanionCapabilitiesResponse {
        try await background("companion.capabilities", companionRequest(login), as: Scr01_V1_CompanionCapabilitiesResponse.self)
    }

    /// Has the companion ask su again now (after granting it in KernelSU).
    static func companionReprobeRoot(
        _ login: Scr01_V1_CompanionLogin
    ) async throws -> Scr01_V1_CompanionCapabilitiesResponse {
        try await background("companion.reprobeRoot", companionRequest(login), as: Scr01_V1_CompanionCapabilitiesResponse.self)
    }

    static func companionEndCall(_ login: Scr01_V1_CompanionLogin) async throws -> Scr01_V1_EndCallResponse {
        try await background("companion.endCall", companionRequest(login), as: Scr01_V1_EndCallResponse.self)
    }

    /// Answers the ringing call; answered is false when none rang.
    static func companionAnswerCall(_ login: Scr01_V1_CompanionLogin) async throws -> Scr01_V1_AnswerCallResponse {
        try await background("companion.answerCall", companionRequest(login), as: Scr01_V1_AnswerCallResponse.self)
    }

    static func companionListCalls(_ login: Scr01_V1_CompanionLogin, limit: Int) async throws -> [Scr01_V1_CallLogEntry] {
        var request = companionRequest(login)
        request.limit = Int32(limit)
        return try await background("companion.listCalls", request, as: Scr01_V1_ListCallsResponse.self).calls
    }

    static func companionPlaceCall(_ login: Scr01_V1_CompanionLogin, number: String) async throws {
        var request = companionRequest(login)
        request.number = number
        _ = try await background("companion.placeCall", request, as: Scr01_V1_PlaceCallResponse.self)
    }

    /// The saved network mode, what the radio is on, and any hold for a call.
    static func companionNetworkMode(_ login: Scr01_V1_CompanionLogin) async throws -> Scr01_V1_CellularNetwork {
        try await background("companion.networkMode", companionRequest(login), as: Scr01_V1_NetworkModeResponse.self).network
    }

    /// Saves a network mode (root). 5G only needs confirmNROnly.
    static func companionSetNetworkMode(
        _ login: Scr01_V1_CompanionLogin, mode: Scr01_V1_NetworkMode, confirmNROnly: Bool
    ) async throws -> Scr01_V1_CellularNetwork {
        var request = companionRequest(login)
        request.networkMode = mode
        request.confirmNrOnly = confirmNROnly
        return try await background("companion.setNetworkMode", request, as: Scr01_V1_NetworkModeResponse.self).network
    }

    static func companionCallPolicy(_ login: Scr01_V1_CompanionLogin) async throws -> Scr01_V1_CallPolicy {
        try await background("companion.callPolicy", companionRequest(login), as: Scr01_V1_CallPolicyResponse.self).policy
    }

    /// Saves the whole policy; returns the one now in force.
    static func companionSetCallPolicy(
        _ login: Scr01_V1_CompanionLogin, _ policy: Scr01_V1_CallPolicy
    ) async throws -> Scr01_V1_CallPolicy {
        var request = companionRequest(login)
        request.callPolicy = policy
        return try await background("companion.setCallPolicy", request, as: Scr01_V1_CallPolicyResponse.self).policy
    }

    /// Makes Samsung IMS register again (root): a kick, then a restart of Samsung IMS,
    /// then, with restartPhone, of the phone service. Takes up to a few minutes.
    static func companionReregisterIMS(
        _ login: Scr01_V1_CompanionLogin, restartPhone: Bool
    ) async throws -> Scr01_V1_ReregisterImsResponse {
        var request = companionRequest(login)
        request.restartPhone = restartPhone
        return try await background("companion.reregisterIms", request, as: Scr01_V1_ReregisterImsResponse.self)
    }

    static func companionStatus(_ login: Scr01_V1_CompanionLogin) async throws -> Scr01_V1_AndroidStatus {
        try await background("companion.status", companionRequest(login), as: Scr01_V1_AndroidStatus.self)
    }

    static func companionMessages(_ login: Scr01_V1_CompanionLogin, limit: Int) async throws -> [SMSMessage] {
        var request = companionRequest(login)
        request.limit = Int32(limit)
        return try await background("companion.messages", request, as: Scr01_V1_ListMessagesResponse.self).messages
    }

    /// Sends the APK at path to the companion: it installs with su, or asks on its screen.
    static func companionUpdate(
        _ login: Scr01_V1_CompanionLogin, apk path: String, version: String
    ) async throws -> Scr01_V1_InstallUpdateResponse.Method {
        var request = Scr01_V1_CompanionUpdateRequest()
        request.login = login
        request.apkPath = path
        request.version = version
        return try await background("companion.update", request, as: Scr01_V1_InstallUpdateResponse.self).method
    }

    /// The companion's releases and pre-releases on GitHub, newest first.
    static func companionReleases() async throws -> [Scr01_V1_CompanionRelease] {
        try await background("releases.list", Scr01_V1_Empty(), as: Scr01_V1_ListReleasesResponse.self).releases
    }

    /// Downloads a release's APK to a temporary file, checked against its checksum.
    static func download(_ release: Scr01_V1_CompanionRelease) async throws -> URL {
        var request = Scr01_V1_DownloadReleaseRequest()
        request.apkURL = release.apkURL
        request.sha256 = release.sha256
        let path = try await background("releases.download", request, as: Scr01_V1_DownloadReleaseResponse.self).path
        return URL(fileURLWithPath: path)
    }

    /// Whether candidate is a newer version than current; pre-releases come before
    /// their release.
    static func isNewer(_ candidate: String, than current: String) -> Bool {
        var request = Scr01_V1_VersionNewerRequest()
        request.candidate = candidate
        request.current = current
        return (try? call("version.newer", request, as: Scr01_V1_VersionNewerResponse.self))?.newer ?? false
    }

    // MARK: Companion (Remote)

    /// A companion address as typed (host, host:port, [v6]:port), or nil when it is
    /// none; the port is 50551 when it names none. No network: quick enough for the
    /// main thread.
    static func normalizeCompanionAddress(_ text: String) -> RemoteCompanion? {
        normalizeCompanionAddress(text, port: 0)
    }

    /// The certificate fingerprint of the companion at address (SHA-256, hex), from a
    /// TLS handshake only: no password is sent.
    static func companionCertificate(_ address: String) async throws -> String {
        var login = Scr01_V1_CompanionLogin()
        login.address = address
        return try await background("companion.certificate", companionRequest(login), as: Scr01_V1_CompanionCertificateResponse.self).fingerprint
    }

    // MARK: Text messages

    static func companionMessaging(_ login: Scr01_V1_CompanionLogin) async throws -> Scr01_V1_MessagingState {
        try await background("companion.messaging", companionRequest(login), as: Scr01_V1_MessagingResponse.self).state
    }

    /// Saves Enable SMS; the device steps run on the SCR01 in the background.
    static func companionSetMessaging(
        _ login: Scr01_V1_CompanionLogin, _ settings: Scr01_V1_MessagingSettings
    ) async throws -> Scr01_V1_MessagingState {
        var request = companionRequest(login)
        request.messagingSettings = settings
        return try await background("companion.setMessaging", request, as: Scr01_V1_MessagingResponse.self).state
    }

    /// Conversations, newest first; one when threadID is set.
    static func companionConversations(
        _ login: Scr01_V1_CompanionLogin, limit: Int, threadID: Int64 = 0
    ) async throws -> Scr01_V1_ListConversationsResponse {
        var request = companionRequest(login)
        request.limit = Int32(limit)
        request.threadID = threadID
        return try await background("companion.conversations", request, as: Scr01_V1_ListConversationsResponse.self)
    }

    /// A conversation's messages, every box, newest first; before a date for older ones.
    static func companionThread(
        _ login: Scr01_V1_CompanionLogin, threadID: Int64, before: Int64 = 0, limit: Int
    ) async throws -> [SMSMessage] {
        var request = companionRequest(login)
        request.threadID = threadID
        request.beforeDateMs = before
        request.limit = Int32(limit)
        request.allBoxes = true
        return try await background("companion.thread", request, as: Scr01_V1_ListMessagesResponse.self).messages
    }

    /// Sends one SMS; a retry with the same ref is not sent twice.
    static func companionSendMessage(
        _ login: Scr01_V1_CompanionLogin, to number: String, body: String, clientRef: String
    ) async throws -> Scr01_V1_SendMessageResponse {
        var request = companionRequest(login)
        request.to = [number]
        request.body = body
        request.clientRef = clientRef
        return try await background("companion.sendMessage", request, as: Scr01_V1_SendMessageResponse.self)
    }

    @discardableResult
    static func companionMarkRead(
        _ login: Scr01_V1_CompanionLogin, threadID: Int64, ids: [Int64] = []
    ) async throws -> Int {
        var request = companionRequest(login)
        request.threadID = threadID
        request.messageIds = ids
        return Int(try await background("companion.markRead", request, as: Scr01_V1_MarkReadResponse.self).updated)
    }

    /// For companion.watchMessageEvents: every box, ADDED and UPDATED.
    static func companionMessageEventsRequest(_ login: Scr01_V1_CompanionLogin) -> Scr01_V1_CompanionCallRequest {
        var request = companionRequest(login)
        request.allBoxes = true
        return request
    }

    /// How many SMS parts a body takes. No network.
    static func measureSMS(_ body: String, format: String) -> Scr01_V1_MeasureSmsResponse {
        var request = Scr01_V1_MeasureSmsRequest()
        request.body = body
        request.format = format
        return (try? call("messages.measure", request, as: Scr01_V1_MeasureSmsResponse.self)) ?? .init()
    }

    /// A recipient as typed, checked and normalized. No network.
    static func normalizeRecipient(_ text: String) -> Scr01_V1_NormalizeRecipientResponse {
        var request = Scr01_V1_NormalizeRecipientRequest()
        request.text = text
        return (try? call("messages.normalizeRecipient", request, as: Scr01_V1_NormalizeRecipientResponse.self)) ?? .init()
    }

    static func companionRequest(_ login: Scr01_V1_CompanionLogin) -> Scr01_V1_CompanionCallRequest {
        var request = Scr01_V1_CompanionCallRequest()
        request.login = login
        return request
    }

    /// For companion.watchCalls: whether this device plays call audio now, its id, and
    /// whether the app is in the foreground (iOS; the companion pushes no ringing call
    /// to it while this stream is live and it says so).
    static func companionWatchCallsRequest(
        _ login: Scr01_V1_CompanionLogin, callAudio: Bool, clientID: String, foreground: Bool
    ) -> Scr01_V1_CompanionCallRequest {
        var request = companionRequest(login)
        request.callAudio = callAudio
        request.clientID = clientID
        request.foreground = foreground
        return request
    }

    // MARK: Calling

    /// Where calls that may wait on the network run. Not Swift concurrency's cooperative
    /// pool (one thread per core): a Go call blocks its thread for the whole network
    /// wait, up to the Go timeouts after a connection drops, and a few of them at once
    /// would stall every other task, the ones that hop back to the main actor too.
    private static let queue = DispatchQueue(label: "scr01tray.core", qos: .utility, attributes: .concurrent)

    /// A call that may wait on the network runs off the caller's thread, on `queue`.
    static func background<Response: SwiftProtobuf.Message>(
        _ method: String, _ request: some SwiftProtobuf.Message, as type: Response.Type
    ) async throws -> Response {
        let encoded: Data = try request.serializedBytes()
        let reply: Data = try await withCheckedThrowingContinuation { continuation in
            queue.async {
                continuation.resume(with: Result { try invoke(method, encoded) })
            }
        }
        return try Response(serializedBytes: reply)
    }

    /// The methods that never touch the network or a lock a network call holds, so
    /// they may run on the caller's thread (the main thread too). Everything else goes
    /// through `background`.
    static let syncMethods: Set<String> = [
        "alerts.check", "address.normalize", "address.companion",
        "android.commands", "android.parseDevices", "android.parseStatus", "android.parseMessages",
        "version.newer", "messages.measure", "messages.normalizeRecipient",
        "messages.mmsBudget", "messages.chooseKind",
        "push.open", "push.sealKey", "push.seal",
        "connection.choose", "connection.normalize", "connection.migrate",
    ]

    static func call<Response: SwiftProtobuf.Message>(
        _ method: String, _ request: some SwiftProtobuf.Message, as type: Response.Type
    ) throws -> Response {
        #if DEBUG
        assert(syncMethods.contains(method), "\(method) may wait on the network: call it through Core.background")
        #endif
        return try Response(serializedBytes: invoke(method, request.serializedBytes() as Data))
    }

    private static func invoke(_ method: String, _ request: Data) throws -> Data {
        var length: Int32 = 0
        let pointer = method.withCString { name in
            request.withUnsafeBytes { bytes in
                scr01_call(name, bytes.baseAddress, Int32(bytes.count), &length)
            }
        }
        guard let pointer else { throw Failure(description: "libscr01tray returned nothing") }
        defer { scr01_free(pointer) }
        let result = try Scr01_V1_CallResult(serializedBytes: Data(bytes: pointer, count: Int(length)))
        switch result.result {
        case .ok(let bytes):
            return bytes
        case .error(let message):
            throw Failure(
                description: message, kind: result.errorKind,
                retryAfter: result.retryAfterMs > 0 ? TimeInterval(result.retryAfterMs) / 1000 : nil
            )
        case nil:
            throw Failure(description: "\(method) returned no result")
        }
    }
}
