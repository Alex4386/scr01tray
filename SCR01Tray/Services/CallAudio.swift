import AVFoundation
import Observation
import os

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

    private(set) var state: State = .idle
    /// False once microphone access was refused: Settings, not a device, is the fix.
    private(set) var hasMicrophoneAccess = true
    var isMuted = false {
        didSet { engine.isMuted = isMuted }
    }
    #if os(iOS)
    var usesSpeaker = false {
        didSet { engine.setSpeaker(usesSpeaker) }
    }
    #endif

    /// Whether call audio holds the audio session: the keypad's tones leave it alone.
    static private(set) var isActive = false

    private static let retries = 5

    private let engine = CallAudioEngine()
    @ObservationIgnored private var session: Task<Void, Never>?
    /// The open stream, for the engine's microphone chunks from its own queue.
    private let current = OSAllocatedUnfairLock<CoreStream<Scr01_V1_CallAudioResponse>?>(initialState: nil)
    @ObservationIgnored private var microphone = true

    var isJoined: Bool { session != nil }

    func join(login: Scr01_V1_CompanionLogin) {
        guard session == nil else { return }
        state = .connecting
        Self.isActive = true
        session = Task { await run(login) }
    }

    /// Forgets a failure once its call is over, so the next call starts afresh.
    func clearFailure() {
        if case .failed = state { state = .idle }
    }

    func leave() {
        session?.cancel()
        session = nil
        closeStream()
        engine.stop()
        state = .idle
        hasMicrophoneAccess = true
        isMuted = false
        #if os(iOS)
        usesSpeaker = false
        #endif
        Self.isActive = false
    }

    private enum Outcome {
        case ended
        case failed(String, heard: Bool)
    }

    private func run(_ login: Scr01_V1_CompanionLogin) async {
        microphone = await AVAudioApplication.requestRecordPermission()
        guard !Task.isCancelled else { return }
        hasMicrophoneAccess = microphone
        if !microphone { state = .noMicrophone(codec: nil) }
        let current = self.current
        let engine = self.engine
        let wanted = microphone
        let capturing: Bool
        do {
            // Building the engine takes a moment: not on the main thread.
            capturing = try await Task.detached(priority: .userInitiated) {
                try engine.start(capturing: wanted) { pcm in
                    var request = Scr01_V1_CallAudioRequest()
                    request.pcm = pcm
                    // False when Go's input queue was full and dropped it; not a closed stream.
                    _ = current.withLock { $0 }?.send(request)
                }
            }.value
        } catch {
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
        while !Task.isCancelled {
            let stream = CoreStream<Scr01_V1_CallAudioResponse>("companion.callAudio", Core.companionRequest(login))
            current.withLock { $0 = stream }
            let outcome = await consume(stream)
            closeStream()
            guard !Task.isCancelled else { return }
            switch outcome {
            case .ended:
                leave()
                return
            case .failed(let text, let heard):
                failures = heard ? 1 : failures + 1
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
            for await event in stream.events {
                switch event {
                case .message(let response):
                    switch response.event {
                    case .pcm(let pcm):
                        engine.receive(pcm)
                    case .status(let status):
                        heard = true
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
        if microphone {
            state = codec.map { .live(codec: $0) } ?? .connecting
        } else {
            state = .noMicrophone(codec: codec)
        }
    }

    private func fail(_ text: String) {
        session = nil
        closeStream()
        engine.stop()
        state = .failed(text)
        Self.isActive = false
    }

    private func closeStream() {
        let stream = current.withLock { stream in
            defer { stream = nil }
            return stream
        }
        stream?.close()
    }
}
