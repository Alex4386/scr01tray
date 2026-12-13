import Foundation
import SCR01TrayCore
import SwiftProtobuf

/// The shared Go core, libscr01tray. Every method is named in
/// proto/scr01/v1/core.proto and takes and returns its messages; the rules (the
/// SCR01's API, usage, signal, addresses) live there, not here.
enum Core {
    struct Failure: Error, CustomStringConvertible {
        let description: String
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

    static func companionRequest(_ login: Scr01_V1_CompanionLogin) -> Scr01_V1_CompanionCallRequest {
        var request = Scr01_V1_CompanionCallRequest()
        request.login = login
        return request
    }

    /// For companion.watchCalls: whether this device plays call audio now, and its id.
    static func companionWatchCallsRequest(
        _ login: Scr01_V1_CompanionLogin, callAudio: Bool, clientID: String
    ) -> Scr01_V1_CompanionCallRequest {
        var request = companionRequest(login)
        request.callAudio = callAudio
        request.clientID = clientID
        return request
    }

    // MARK: Calling

    /// A call that may wait on the network runs off the caller's thread.
    private static func background<Response: SwiftProtobuf.Message>(
        _ method: String, _ request: some SwiftProtobuf.Message, as type: Response.Type
    ) async throws -> Response {
        let encoded: Data = try request.serializedBytes()
        let reply = try await Task.detached(priority: .utility) {
            try invoke(method, encoded)
        }.value
        return try Response(serializedBytes: reply)
    }

    private static func call<Response: SwiftProtobuf.Message>(
        _ method: String, _ request: some SwiftProtobuf.Message, as type: Response.Type
    ) throws -> Response {
        try Response(serializedBytes: invoke(method, request.serializedBytes() as Data))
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
            throw Failure(description: message)
        case nil:
            throw Failure(description: "\(method) returned no result")
        }
    }
}
