#if os(macOS) && ADB_SUPPORT
import Foundation

/// Runs the `adb` that the user installed (Android SDK Platform-Tools).
/// Only in the direct build: the App Store build is sandboxed and cannot run it.
struct ADBRunner: Sendable {
    struct Output: Sendable {
        let status: Int32
        let stdout: String
        let stderr: String

        var text: String { stdout.isEmpty ? stderr : stdout }
    }

    enum RunError: LocalizedError {
        case timedOut
        case failed(String)

        var errorDescription: String? {
            switch self {
            case .timedOut: String(localized: "adb did not answer in time.")
            case .failed(let message): message
            }
        }
    }

    let executable: URL

    /// Where Platform-Tools usually is. A GUI app does not get the shell's PATH.
    static func locate() -> URL? {
        let environment = ProcessInfo.processInfo.environment
        let home = FileManager.default.homeDirectoryForCurrentUser.path
        var candidates: [String] = []
        for key in ["ANDROID_HOME", "ANDROID_SDK_ROOT"] {
            if let root = environment[key] { candidates.append("\(root)/platform-tools/adb") }
        }
        candidates += [
            "\(home)/Library/Android/sdk/platform-tools/adb",
            "/opt/homebrew/bin/adb",
            "/usr/local/bin/adb",
            "\(home)/platform-tools/adb",
            "\(home)/Downloads/platform-tools/adb"
        ]
        return candidates
            .first { FileManager.default.isExecutableFile(atPath: $0) }
            .map { URL(fileURLWithPath: $0) }
    }

    /// scrcpy, for mirroring and controlling the screen over ADB.
    static func locateScrcpy() -> URL? {
        ["/opt/homebrew/bin/scrcpy", "/usr/local/bin/scrcpy"]
            .first { FileManager.default.isExecutableFile(atPath: $0) }
            .map { URL(fileURLWithPath: $0) }
    }

    /// Output goes to files, not pipes: `adb` may start its server, which outlives this call
    /// and would hold a pipe open.
    func run(_ arguments: [String], timeout: TimeInterval = 15) async throws -> Output {
        let executable = executable
        // On a dispatch queue, not a detached task: the wait below blocks its thread for
        // up to the timeout, which must not hold a thread of Swift concurrency's
        // cooperative pool.
        return try await withCheckedThrowingContinuation { continuation in
            Self.queue.async {
                continuation.resume(with: Result { try Self.runBlocking(executable, arguments, timeout: timeout) })
            }
        }
    }

    private static let queue = DispatchQueue(label: "scr01tray.adb", qos: .utility, attributes: .concurrent)

    /// Runs on `queue`, from `run`. Blocks until adb exits or times out.
    private static func runBlocking(_ executable: URL, _ arguments: [String], timeout: TimeInterval) throws -> Output {
        let directory = FileManager.default.temporaryDirectory
        let outURL = directory.appendingPathComponent("adb-\(UUID().uuidString).out")
        let errURL = directory.appendingPathComponent("adb-\(UUID().uuidString).err")
        FileManager.default.createFile(atPath: outURL.path, contents: nil)
        FileManager.default.createFile(atPath: errURL.path, contents: nil)
        defer {
            try? FileManager.default.removeItem(at: outURL)
            try? FileManager.default.removeItem(at: errURL)
        }
        let outHandle = try FileHandle(forWritingTo: outURL)
        let errHandle = try FileHandle(forWritingTo: errURL)

        let process = Process()
        process.executableURL = executable
        process.arguments = arguments
        process.standardInput = FileHandle.nullDevice
        process.standardOutput = outHandle
        process.standardError = errHandle

        let finished = DispatchSemaphore(value: 0)
        process.terminationHandler = { _ in finished.signal() }
        do {
            try process.run()
        } catch {
            throw RunError.failed(error.localizedDescription)
        }

        let timedOut = finished.wait(timeout: .now() + timeout) == .timedOut
        if timedOut {
            process.terminate()
            _ = finished.wait(timeout: .now() + 2)
        }
        try? outHandle.close()
        try? errHandle.close()
        if timedOut { throw RunError.timedOut }

        let stdout = (try? String(contentsOf: outURL, encoding: .utf8)) ?? ""
        let stderr = (try? String(contentsOf: errURL, encoding: .utf8)) ?? ""
        return Output(status: process.terminationStatus, stdout: stdout, stderr: stderr)
    }

    func devices() async throws -> [ADBDevice] {
        Core.parseDevices(try await run(["devices", "-l"]).stdout)
    }

    func shell(_ serial: String, _ command: String, timeout: TimeInterval = 15) async throws -> String {
        let output = try await run(["-s", serial, "shell", command], timeout: timeout)
        if output.status != 0, output.stdout.isEmpty {
            throw RunError.failed(output.stderr.trimmingCharacters(in: .whitespacesAndNewlines))
        }
        return output.stdout
    }
}
#endif
