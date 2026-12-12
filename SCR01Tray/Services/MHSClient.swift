import Foundation

enum MHSClientError: LocalizedError, Equatable {
    case invalidURL
    case badStatus(Int)
    case deviceBusy(String)
    case decodingFailed
    case notSCR01
    case transport(String)

    var errorDescription: String? {
        switch self {
        case .invalidURL:
            return "Invalid device address."
        case .badStatus(let code):
            return "HTTP \(code) from the device."
        case .deviceBusy(let message):
            return message.isEmpty ? "Inactive For 5 Mins" : message
        case .decodingFailed:
            return "Could not read the device response."
        case .notSCR01:
            return "No SCR01 found at this address."
        case .transport(let message):
            return message
        }
    }
}

struct MHSClient: Sendable {
    var baseURL: URL
    private let session: URLSession

    nonisolated(unsafe) private static let publicBody: [String: Any] = [
        "sys:carrier:s": "",
        "sys:engbin:b": "",
        "sys:sys_type:s": "",
        "sys:lang:s": "",
        "sys:debug_mode:b": ""
    ]

    nonisolated(unsafe) private static let signInBody: [String: Any] = [
        "signin:wifi_connection:s": "",
        "signin:device_name:s": "",
        "signin:default_password:b": "",
        "communication:mode:i": "",
        "communication:hs_mode:b": "",
        "signin:update_software:s": "",
        "signin:first_time_to_access:b": ""
    ]

    nonisolated(unsafe) private static let chartBody: [String: Any] = [
        "data_usage:o": [
            "one_month:o": [
                "data_usage_cycle:s": "",
                "maximum:s": "",
                "hs_value:s": "",
                "hs_a_value:s": "",
                "total_value:s": "",
                "limit_value:s": "",
                "warning_value:s": "",
                "limit_status:b": "",
                "warning_status:b": "",
                "data_usage_counter:i": ""
            ],
            "three_day:o": [
                "data_usage_cycle:s": "",
                "maximum:s": "",
                "hs_yesterday:s": "",
                "hs_today:s": "",
                "hs_a_yesterday:s": "",
                "hs_a_today:s": "",
                "total_value:s": "",
                "warning_value:s": "",
                "warning_status:b": "",
                "data_usage_counter:i": ""
            ]
        ],
        "sys:strength:o": [
            "signal_percent:s": "",
            "signal_strength:s": ""
        ]
    ]

    init(baseURL: URL = URL(string: "https://192.168.1.1")!) {
        self.baseURL = baseURL
        let configuration = URLSessionConfiguration.default
        configuration.timeoutIntervalForRequest = 8
        configuration.timeoutIntervalForResource = 12
        configuration.waitsForConnectivity = false
        configuration.httpCookieAcceptPolicy = .always
        configuration.httpShouldSetCookies = true
        configuration.httpCookieStorage = HTTPCookieStorage.shared
        let origin = "\(baseURL.scheme ?? "https")://\(baseURL.host ?? "192.168.1.1")"
        configuration.httpAdditionalHeaders = [
            "Origin": origin,
            "Referer": "\(origin)/",
            "Accept": "application/json, text/plain, */*"
        ]
        self.session = URLSession(
            configuration: configuration,
            delegate: LocalDeviceTLSDelegate(trustedHost: baseURL.host),
            delegateQueue: nil
        )
    }

    /// A session keeps its delegate alive until it is invalidated.
    /// Call this before dropping a client.
    func invalidate() {
        session.finishTasksAndInvalidate()
    }

    func fetchStatus() async throws -> DeviceStatus {
        try await warmUp()

        var status = DeviceStatus()
        var lastError: MHSClientError?
        var gotData = false

        // Check the public endpoint first, so a host that is not an SCR01
        // gets one request per poll and not three.
        do {
            let payload = try await post(path: "/_get/mhs/public", body: Self.publicBody)
            guard payload.keys.contains(where: { $0.hasPrefix("sys:") }) else {
                throw MHSClientError.notSCR01
            }
            status.merge(payload)
            gotData = true
        } catch MHSClientError.deviceBusy(let message) {
            lastError = .deviceBusy(message)
        } catch MHSClientError.badStatus, MHSClientError.decodingFailed {
            throw MHSClientError.notSCR01
        }

        for (path, body) in [
            ("/_get/mhs", Self.signInBody),
            ("/_get/mhs", Self.chartBody)
        ] as [(String, [String: Any])] {
            do {
                let payload = try await post(path: path, body: body)
                status.merge(payload)
                gotData = true
            } catch let error as MHSClientError {
                lastError = error
            }
        }

        if !gotData {
            throw lastError ?? MHSClientError.transport("No status data from device.")
        }

        return status
    }

    private func warmUp() async throws {
        var request = URLRequest(url: baseURL)
        request.httpMethod = "GET"
        request.setValue("text/html,application/xhtml+xml", forHTTPHeaderField: "Accept")
        do {
            _ = try await session.data(for: request)
        } catch {
            throw Self.mapTransportError(error)
        }
    }

    private static func mapTransportError(_ error: Error) -> Error {
        if error is CancellationError {
            return error
        }
        if let urlError = error as? URLError, urlError.code == .cancelled {
            return CancellationError()
        }
        return MHSClientError.transport(error.localizedDescription)
    }

    private func post(path: String, body: [String: Any]) async throws -> [String: Any] {
        guard let url = URL(string: path, relativeTo: baseURL)?.absoluteURL else {
            throw MHSClientError.invalidURL
        }

        var request = URLRequest(url: url)
        request.httpMethod = "POST"
        request.setValue("application/json", forHTTPHeaderField: "Content-Type")
        request.setValue("application/json", forHTTPHeaderField: "Accept")
        request.httpBody = try JSONSerialization.data(withJSONObject: body)

        let data: Data
        let response: URLResponse
        do {
            (data, response) = try await session.data(for: request)
        } catch {
            throw Self.mapTransportError(error)
        }

        guard let http = response as? HTTPURLResponse else {
            throw MHSClientError.transport("Unexpected response.")
        }

        let object = (try? JSONSerialization.jsonObject(with: data)) as? [String: Any]

        if let object, let code = object["code"] as? String {
            let message = (object["message"] as? String) ?? ""
            if code == "400.002" || code == "400.006" {
                throw MHSClientError.deviceBusy(message.isEmpty ? code : message)
            }
            throw MHSClientError.transport(message.isEmpty ? code : "\(code): \(message)")
        }

        if !(200..<300).contains(http.statusCode) {
            throw MHSClientError.badStatus(http.statusCode)
        }

        guard let object else {
            throw MHSClientError.decodingFailed
        }

        return object
    }
}

/// The SCR01 serves a self-signed certificate. Accept it only for the host
/// the user configured, and only when that host is on the local network.
private final class LocalDeviceTLSDelegate: NSObject, URLSessionDelegate, Sendable {
    let trustedHost: String?

    init(trustedHost: String?) {
        self.trustedHost = trustedHost?.lowercased()
    }

    func urlSession(
        _ session: URLSession,
        didReceive challenge: URLAuthenticationChallenge,
        completionHandler: @escaping (URLSession.AuthChallengeDisposition, URLCredential?) -> Void
    ) {
        let host = challenge.protectionSpace.host.lowercased()
        guard challenge.protectionSpace.authenticationMethod == NSURLAuthenticationMethodServerTrust,
              let trust = challenge.protectionSpace.serverTrust,
              host == trustedHost,
              Self.isLocalNetworkHost(host)
        else {
            completionHandler(.performDefaultHandling, nil)
            return
        }
        completionHandler(.useCredential, URLCredential(trust: trust))
    }

    static func isLocalNetworkHost(_ host: String) -> Bool {
        if host.hasSuffix(".local") {
            return true
        }
        let octets = host.split(separator: ".").compactMap { UInt8($0) }
        guard octets.count == 4 else { return false }
        switch (octets[0], octets[1]) {
        case (10, _), (192, 168), (169, 254):
            return true
        case (172, let second):
            return (16...31).contains(second)
        default:
            return false
        }
    }
}
