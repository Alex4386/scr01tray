import AVFoundation
import Observation
import os
#if os(iOS)
import UIKit
#endif

/// This device as the SCR01 call's speaker and microphone: the companion's CallAudio
/// stream in and out of a CallAudioEngine. Ends when the stream ends OK (the call is
/// over) or on leave(); a failed stream is opened again, for a companion restart.
@MainActor
@Observable
final class CallAudio {
    enum State: Equatable {
        case idle
        case connecting
        case live(codec: String)
        /// Playing only: microphone access is off, or there is no microphone.
        case noMicrophone(codec: String?)
        case failed(String)
    }

    /// Why this device joined the call's audio: for the log only.
    enum JoinReason: String {
        case answer, autoAnswer, placed, manual
    }

    #if os(iOS)
    /// CallKit's hold on the audio session. With a CallKit call, CallKit activates the
    /// session: the engine starts only after provider(_:didActivate:), or the session
    /// loses CallKit's priority and the call can stay silent.
    enum CallKitSession {
        /// No CallKit call: the engine activates the session itself.
        case none
        /// CallKit shows the call and has not activated the session yet.
        case waiting
        /// CallKit activated the session.
        case active
    }

    var callKit: CallKitSession = .none {
        didSet {
            guard callKit != oldValue else { return }
            Self.log.info("callkit session \(String(describing: self.callKit), privacy: .public)")
            if callKit == .active {
                resumeActivationWaiter(true)
            } else if callKit == .none {
                // CallKit let go of the call before activating: no point waiting on.
                resumeActivationWaiter(false)
            }
        }
    }

    /// The CallKit call's view of the session, from PhoneCalls: nil with no CallKit
    /// call. Read again at join and leave, so a stale callKit value (a leave() that
    /// reset it mid-answer) never makes the engine activate the session itself.
    @ObservationIgnored var callKitCallSession: (() -> CallKitSession?)?
    /// A join failed (fail()): PhoneCalls tells the user when CallKit shows the call.
    @ObservationIgnored var onFailure: ((String) -> Void)?

    /// Whether CallKit shows a call now.
    var hasCallKitCall: Bool { callKitCallSession?() != nil }
    #endif

    private(set) var state: State = .idle
    /// False once microphone access was refused: Settings, not a device, is the fix.
    private(set) var hasMicrophoneAccess = true
    /// Why there is media but no sound (CallAudioStatus.detail), e.g. a codec SCR01 Tray
    /// can't play yet. Nil when the companion says nothing.
    private(set) var detail: String?
    var isMuted = false {
        didSet { engine.setMuted(isMuted) }
    }
    #if os(iOS)
    var usesSpeaker = false {
        didSet { engine.setSpeaker(usesSpeaker) }
    }
    #endif

    /// Whether call audio holds the audio session: the keypad's tones leave it alone.
    static private(set) var isActive = false

    private static let retries = 5
    nonisolated static let log = Logger(subsystem: Bundle.main.bundleIdentifier ?? "SCR01Tray", category: "CallAudio")

    private let engine = CallAudioEngine()
    @ObservationIgnored private var session: Task<Void, Never>?
    /// The open stream, for the engine's microphone chunks from its own queue.
    private let current = OSAllocatedUnfairLock<CoreStream<Scr01_V1_CallAudioResponse>?>(initialState: nil)
    @ObservationIgnored private var microphone = true
    @ObservationIgnored private var reason: JoinReason = .manual
    #if os(iOS)
    @ObservationIgnored private var activationWaiter: CheckedContinuation<Bool, Never>?
    /// Counts joins: a microphone grant that lands after its join ended changes nothing.
    @ObservationIgnored private var generation = 0
    #endif

    var isJoined: Bool { session != nil }

    func join(login: Scr01_V1_CompanionLogin, reason: JoinReason = .manual) {
        guard session == nil else {
            Self.log.info("join(\(reason.rawValue, privacy: .public)): already joined")
            return
        }
        #if os(iOS)
        generation += 1
        // CallKit's own view wins over a value left by an earlier leave().
        // PhoneCalls' sessionActive follows didActivate/didDeactivate, so a stale
        // .active left here never skips the wait for activation.
        if let derived = callKitCallSession?() {
            callKit = derived
        }
        Self.log.info("join(\(reason.rawValue, privacy: .public)): callkit \(String(describing: self.callKit), privacy: .public), callkit call \(self.hasCallKitCall, privacy: .public), record permission \(Self.describe(AVAudioApplication.shared.recordPermission), privacy: .public), app \(Self.describe(UIApplication.shared.applicationState), privacy: .public)")
        #else
        Self.log.info("join(\(reason.rawValue, privacy: .public))")
        #endif
        self.reason = reason
        state = .connecting
        detail = nil
        Self.isActive = true
        session = Task { await run(login) }
    }

    /// Forgets a failure once its call is over, so the next call starts afresh.
    func clearFailure() {
        if case .failed = state { state = .idle }
    }

    func leave() {
        if session != nil { Self.log.info("leave") }
        session?.cancel()
        session = nil
        closeStream()
        engine.stop()
        state = .idle
        detail = nil
        hasMicrophoneAccess = true
        isMuted = false
        #if os(iOS)
        usesSpeaker = false
        resumeActivationWaiter(false)
        // Still a CallKit call (a leave() while it is answered here): keep its view.
        callKit = callKitCallSession?() ?? .none
        #endif
        Self.isActive = false
    }

    #if os(iOS)
    /// CallKit activated the audio session (provider(_:didActivate:)).
    func callKitActivated() {
        Self.log.info("callkit activate: state \(String(describing: self.state), privacy: .public), joined \(self.isJoined, privacy: .public)")
        callKit = .active
        // Started before CallKit held the call, suspended by a deactivation, or
        // deferred: build (again) on CallKit's session.
        engine.sessionActivated()
    }

    /// CallKit deactivated the session. A joined call keeps its stream and waits for
    /// the next activation (an interruption, a held call): only the engine stops.
    func callKitDeactivated() {
        let joined = session != nil
        Self.log.info("callkit deactivated: state \(String(describing: self.state), privacy: .public), joined \(joined, privacy: .public), callkit call \(self.hasCallKitCall, privacy: .public)")
        if joined {
            engine.suspend()
        } else {
            engine.stop()
            engine.sessionDeactivated()
        }
        resumeActivationWaiter(false)
        callKit = joined && hasCallKitCall ? .waiting : .none
    }

    private func resumeActivationWaiter(_ activated: Bool) {
        let waiter = activationWaiter
        activationWaiter = nil
        waiter?.resume(returning: activated)
    }

    /// Waits for CallKit to activate the session: true when it did.
    private func waitForActivation(timeout: Duration) async -> Bool {
        if callKit == .active { return true }
        let timer = Task { [weak self] in
            try? await Task.sleep(for: timeout)
            guard !Task.isCancelled else { return }
            self?.resumeActivationWaiter(false)
        }
        defer { timer.cancel() }
        return await withCheckedContinuation { continuation in
            if callKit == .active {
                continuation.resume(returning: true)
            } else {
                activationWaiter = continuation
            }
        }
    }

    /// Asks for the microphone ahead of a call, while the app is on screen: a call
    /// answered on the Lock Screen or from a push cannot show the prompt, and would
    /// then join without the microphone.
    static func askForMicrophoneAhead() {
        guard AVAudioApplication.shared.recordPermission == .undetermined,
              UIApplication.shared.applicationState == .active else { return }
        log.info("asking for the microphone ahead of calls")
        Task { _ = await AVAudioApplication.requestRecordPermission() }
    }

    /// Whether to use the microphone. With a CallKit call, never waits for the prompt:
    /// CallKit's answer must not wait on it, and off screen iOS cannot show it. Then
    /// the call plays only, and captures once the prompt (on screen) is granted.
    private func microphonePermission() async -> Bool {
        let permission = AVAudioApplication.shared.recordPermission
        guard callKit != .none || hasCallKitCall else {
            return await AVAudioApplication.requestRecordPermission()
        }
        guard permission == .undetermined else { return permission == .granted }
        Self.log.info("microphone undetermined with a callkit call: playing only")
        if UIApplication.shared.applicationState == .active {
            let joined = generation
            Task { [weak self] in
                let granted = await AVAudioApplication.requestRecordPermission()
                Self.log.info("microphone prompt answered mid-call: granted \(granted, privacy: .public)")
                guard granted, let self, self.generation == joined, self.session != nil else { return }
                self.microphone = true
                self.hasMicrophoneAccess = true
                if case .noMicrophone(let codec) = self.state {
                    self.state = codec.map { .live(codec: $0) } ?? .connecting
                }
                self.engine.enableCapture()
            }
        }
        return false
    }

    private static func describe(_ permission: AVAudioApplication.recordPermission) -> String {
        switch permission {
        case .granted: "granted"
        case .denied: "denied"
        case .undetermined: "undetermined"
        @unknown default: "unknown"
        }
    }

    private static func describe(_ state: UIApplication.State) -> String {
        switch state {
        case .active: "active"
        case .inactive: "inactive"
        case .background: "background"
        @unknown default: "unknown"
        }
    }
    #endif

    private enum Outcome {
        case ended
        case failed(String, heard: Bool)
    }

    private func run(_ login: Scr01_V1_CompanionLogin) async {
        #if os(iOS)
        microphone = await microphonePermission()
        #else
        microphone = await AVAudioApplication.requestRecordPermission()
        #endif
        guard !Task.isCancelled else { return }
        hasMicrophoneAccess = microphone
        if !microphone { state = .noMicrophone(codec: nil) }
        #if os(iOS)
        if callKit == .waiting {
            // Auto-answer joins while the call rings, so CallKit activates only once the
            // companion answers, after its delay.
            let timeout: Duration = reason == .autoAnswer ? .seconds(60) : .seconds(10)
            Self.log.info("waiting for callkit activation")
            let waitStart = ContinuousClock.now
            let activated = await waitForActivation(timeout: timeout)
            let waited = ContinuousClock.now - waitStart
            guard !Task.isCancelled else { return }
            if activated {
                Self.log.info("callkit activated after \(waited.components.seconds, privacy: .public).\(waited.components.attoseconds / 10_000_000_000_000_000, privacy: .public) s")
            } else if callKit == .waiting {
                // Not a failure: the stream opens, and the engine builds on CallKit's
                // session when didActivate comes (never before it).
                Self.log.error("callkit did not activate the session in \(waited.components.seconds, privacy: .public) s: opening the stream, building on activation")
            } else {
                Self.log.info("callkit let go of the call before activating: the app's own session")
            }
        }
        // A CallKit call owns the session, whatever callKit says now.
        let external = callKit != .none || hasCallKitCall
        engine.setSessionManagedExternally(external)
        // The engine builds only once CallKit's didActivate reached it (its own flag,
        // so an activation racing this start is not missed).
        let deferUntilActivation = external
        #else
        let deferUntilActivation = false
        #endif
        let current = self.current
        let engine = self.engine
        let wanted = microphone
        let capturing: Bool
        do {
            // Building the engine takes a moment: not on the main thread.
            capturing = try await Task.detached(priority: .userInitiated) {
                try engine.start(capturing: wanted, deferUntilActivation: deferUntilActivation) { pcm in
                    var request = Scr01_V1_CallAudioRequest()
                    request.pcm = pcm
                    // False when Go's input queue was full and dropped it; not a closed stream.
                    _ = current.withLock { $0 }?.send(request)
                }
            }.value
        } catch {
            Self.log.error("engine start failed: \(CallLogText.scrub(String(describing: error)), privacy: .public)")
            if !Task.isCancelled { fail(ADBMonitor.message(error)) }
            return
        }
        // Left while the engine started, and not joined again since.
        guard !Task.isCancelled else {
            if session == nil { engine.stop() }
            return
        }
        if microphone, !capturing {
            microphone = false
            state = .noMicrophone(codec: nil)
        }
        var failures = 0
        var attempt = 0
        while !Task.isCancelled {
            attempt += 1
            let stream = CoreStream<Scr01_V1_CallAudioResponse>("companion.callAudio", Core.companionRequest(login))
            current.withLock { $0 = stream }
            Self.log.info("stream opened (attempt \(attempt, privacy: .public))")
            let outcome = await consume(stream)
            closeStream()
            guard !Task.isCancelled else { return }
            switch outcome {
            case .ended:
                Self.log.info("stream ended: the call is over")
                leave()
                return
            case .failed(let text, let heard):
                failures = heard ? 1 : failures + 1
                Self.log.error("stream failed (\(failures, privacy: .public)/\(Self.retries, privacy: .public), heard \(heard, privacy: .public)): \(CallLogText.scrub(text), privacy: .public)")
                // Not ready, or no active call: trying again does not change that.
                if failures > Self.retries || text.contains("FailedPrecondition") {
                    fail(ADBMonitor.message(Core.Failure(description: text)))
                    return
                }
                if case .live = state { state = .connecting }
                try? await Task.sleep(for: .seconds(1))
            }
        }
    }

    /// Reads the stream off the main actor: PCM goes straight to the engine.
    private func consume(_ stream: CoreStream<Scr01_V1_CallAudioResponse>) async -> Outcome {
        let engine = self.engine
        return await Task.detached(priority: .userInitiated) { [weak self] in
            var heard = false
            var firstStatus = true
            var sawPCM = false
            var chunks = 0
            var bytes = 0
            var loggedPlayed = false
            var windowStart = ContinuousClock.now
            for await event in stream.events {
                switch event {
                case .message(let response):
                    switch response.event {
                    case .pcm(let pcm):
                        if !sawPCM {
                            sawPCM = true
                            windowStart = ContinuousClock.now
                            CallAudio.log.info("first downlink pcm: \(pcm.count, privacy: .public) bytes")
                        }
                        chunks += 1
                        bytes += pcm.count
                        let now = ContinuousClock.now
                        if now - windowStart >= .seconds(5) {
                            engine.logStats(chunks: chunks, bytes: bytes)
                            chunks = 0
                            bytes = 0
                            windowStart = now
                        }
                        engine.receive(pcm)
                        if !loggedPlayed, engine.hasPlayed {
                            loggedPlayed = true
                            CallAudio.log.info("first downlink frame played")
                        }
                    case .status(let status):
                        heard = true
                        if firstStatus {
                            firstStatus = false
                            CallAudio.log.info("first status: media \(status.media, privacy: .public), codec \(status.codec, privacy: .public), detail \(status.detail, privacy: .public)")
                        }
                        await self?.apply(status)
                    case nil:
                        break
                    }
                case .failed(let text):
                    return .failed(text, heard: heard)
                }
            }
            return .ended
        }.value
    }

    private func apply(_ status: Scr01_V1_CallAudioStatus) {
        guard session != nil else { return }
        let codec = status.media ? status.codec : nil
        let newDetail = status.detail.isEmpty ? nil : status.detail
        if newDetail != detail {
            Self.log.info("status: media \(status.media, privacy: .public), codec \(status.codec, privacy: .public), detail \(status.detail, privacy: .public)")
            detail = newDetail
        }
        if microphone {
            // Media with no codec (one SCR01 Tray can't play): connected, nothing to hear.
            state = codec.map { .live(codec: $0) } ?? .connecting
        } else {
            state = .noMicrophone(codec: codec)
        }
    }

    private func fail(_ text: String) {
        Self.log.error("failed: \(CallLogText.scrub(text), privacy: .public)")
        session = nil
        closeStream()
        engine.stop()
        state = .failed(text)
        Self.isActive = false
        #if os(iOS)
        resumeActivationWaiter(false)
        onFailure?(text)
        #endif
    }

    private func closeStream() {
        let stream = current.withLock { stream in
            defer { stream = nil }
            return stream
        }
        stream?.close()
    }
}

/// Text for the call logs: runs of 7 or more digits (also split by "-" or spaces), and
/// IP addresses, never reach the log.
enum CallLogText {
    private static let address = try! NSRegularExpression(
        pattern: #"\b\d{1,3}(\.\d{1,3}){3}(:\d+)?\b|\[[0-9A-Fa-f:.%a-z]+\](:\d+)?"#
    )
    private static let digits = try! NSRegularExpression(pattern: #"\+?\d(?:[\s-]?\d){6,}"#)

    static func scrub(_ text: String) -> String {
        var result = text
        for (pattern, replacement) in [(address, "<addr>"), (digits, "***")] {
            let range = NSRange(result.startIndex..., in: result)
            result = pattern.stringByReplacingMatches(in: result, range: range, withTemplate: replacement)
        }
        return String(result.prefix(300))
    }
}
