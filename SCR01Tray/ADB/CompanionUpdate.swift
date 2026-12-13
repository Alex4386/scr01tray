import Foundation

/// Updating the companion: from the APK bundled in the app, or a GitHub release;
/// over ADB, with su, or through Android's installer on the SCR01's screen.
extension ADBMonitor {
    enum UpdateSource: Hashable {
        case bundled
        case release(Scr01_V1_CompanionRelease)
    }

    enum UpdateOutcome: Equatable {
        /// `adb install`: done.
        case adb
        /// su on the SCR01: done; the companion restarts.
        case root
        /// Android's installer waits for a tap on the SCR01.
        case installer
    }

    /// The APK in the app bundle and its version (disk image build only).
    static var bundledCompanion: (apk: URL, version: String)? {
        guard let apk = Bundle.main.url(forResource: "SCR01TrayCompanion", withExtension: "apk"),
              let file = Bundle.main.url(forResource: "SCR01TrayCompanion", withExtension: "version"),
              let version = try? String(contentsOf: file, encoding: .utf8)
        else { return nil }
        return (apk, version.trimmingCharacters(in: .whitespacesAndNewlines))
    }

    /// The running companion's version, when it answers.
    var companionVersion: String? { companionCapabilities?.version }

    /// Whether the bundled APK is newer than the running companion.
    var bundledCompanionIsNewer: Bool {
        guard let bundled = Self.bundledCompanion, let running = companionVersion else { return false }
        return Core.isNewer(bundled.version, than: running)
    }

    /// Whether an update can go anywhere: ADB, or a companion that answers.
    var canUpdateCompanion: Bool {
        var adb = false
        #if os(macOS) && ADB_SUPPORT
        adb = device != nil
        #endif
        return adb || (companionLogin != nil && companionCapabilities != nil)
    }

    func updateCompanion(from source: UpdateSource) async -> Result<UpdateOutcome, Core.Failure> {
        let apk: URL
        let version: String
        var downloaded: URL?
        switch source {
        case .bundled:
            guard let bundled = Self.bundledCompanion else {
                return .failure(Core.Failure(description: String(localized: "This build has no companion app.")))
            }
            (apk, version) = bundled
        case .release(let release):
            do {
                apk = try await Core.download(release)
            } catch {
                return .failure(Core.Failure(description: String(describing: error)))
            }
            downloaded = apk
            version = release.version
        }
        defer { if let downloaded { try? FileManager.default.removeItem(at: downloaded) } }

        // ADB first: silent, and it works when the companion does not run.
        #if os(macOS) && ADB_SUPPORT
        if device != nil {
            switch await installCompanion(apk: apk) {
            case .success: return .success(.adb)
            case .failure(let error): return .failure(Core.Failure(description: error.localizedDescription))
            }
        }
        #endif
        guard let companionLogin, companionCapabilities != nil else {
            return .failure(Core.Failure(description: String(localized: "Connect ADB, or start the companion on the SCR01.")))
        }
        do {
            switch try await Core.companionUpdate(companionLogin, apk: apk.path, version: version) {
            case .root:
                refreshNow()
                return .success(.root)
            default:
                return .success(.installer)
            }
        } catch {
            return .failure(Core.Failure(description: String(describing: error)))
        }
    }
}
