import AVFoundation
import os

/// Call audio I/O: plays the far side's 16 kHz PCM and captures the microphone, with
/// voice processing (echo cancellation), as 16 kHz PCM16 in 20 ms chunks. No codec,
/// RTP or jitter logic: that is the Go core's. A fresh AVAudioEngine is built on every
/// start, and again when the devices change.
final class CallAudioEngine: @unchecked Sendable {
    /// 20 ms of 16 kHz mono PCM16: what the companion encodes per RTP packet.
    static let chunkBytes = 640

    private static let playbackFormat = AVAudioFormat(
        commonFormat: .pcmFormatFloat32, sampleRate: Double(PCMRing.sampleRate), channels: 1, interleaved: false
    )!
    private static let sendFormat = AVAudioFormat(
        commonFormat: .pcmFormatInt16, sampleRate: Double(PCMRing.sampleRate), channels: 1, interleaved: true
    )!

    /// Everything below is touched only on this queue.
    private let queue = DispatchQueue(label: "me.alex4386.utils.scr01tray.callaudio", qos: .userInteractive)
    private let playout = PCMRing()

    private var engine: AVAudioEngine?
    private var builtAt = Date.distantPast
    private var capture: Capture?
    private var timer: DispatchSourceTimer?
    private var engineObserver: NSObjectProtocol?
    private var sessionObservers: [NSObjectProtocol] = []
    private var send: (@Sendable (Data) -> Void)?
    private var capturing = false
    private var muted = false
    private var rebuildPending = false
    /// The pending rebuild skips the "just built" check: CallKit activated its session.
    private var rebuildForced = false
    /// Microphone chunks sent since the last stats line, and whether one was sent since
    /// the last build: for the log only.
    private var sentChunks = 0
    private var sentSinceBuild = false
    #if os(iOS)
    private var speaker = false
    private var externalSession = false
    /// CallKit deactivated its session mid-call: no engine until it activates again,
    /// with what start set (send, capturing, observers) kept for then.
    private var suspended = false
    /// CallKit's didActivate came and no didDeactivate since: kept on the engine's
    /// queue, so a start racing an activation still sees it.
    private var sessionActivatedByCallKit = false
    #endif

    #if os(iOS)
    /// CallKit activates and deactivates the audio session (a CallKit call): the engine
    /// sets the category but never calls setActive. Set before start: the queue is
    /// serial, so a start enqueued after this sees it. Asynchronous, so the main actor
    /// never waits for an engine build in progress.
    func setSessionManagedExternally(_ external: Bool) {
        queue.async { [self] in externalSession = external }
    }

    /// CallKit activated its session: an engine that already runs builds again on it,
    /// and a joined call with no engine (suspended by a deactivation, deferred until
    /// activation, or stopped by an interruption) builds now.
    func sessionActivated() {
        queue.async { [self] in
            CallAudio.log.info("callkit activated (engine: \(self.engine != nil, privacy: .public), send: \(self.send != nil, privacy: .public), suspended: \(self.suspended, privacy: .public))")
            externalSession = true
            sessionActivatedByCallKit = true
            suspended = false
            guard send != nil else { return }
            if engine == nil {
                do {
                    try build()
                    CallAudio.log.info("engine built on callkit activation")
                } catch {
                    CallAudio.log.error("engine build on callkit activation failed: \(CallLogText.scrub(String(describing: error)), privacy: .public)")
                    scheduleRebuild(force: true)
                }
            } else {
                scheduleRebuild(force: true)
            }
        }
    }

    /// CallKit deactivated its session while the call's audio is still joined: the
    /// engine stops, and keeps what it needs to build again on the next activation.
    func suspend() {
        queue.async { [self] in
            CallAudio.log.info("engine suspended (engine: \(self.engine != nil, privacy: .public), send: \(self.send != nil, privacy: .public))")
            stopLocked(because: "suspended")
            sessionActivatedByCallKit = false
            suspended = true
        }
    }

    /// CallKit deactivated its session with no call joined: a start that follows waits
    /// for the next activation.
    func sessionDeactivated() {
        queue.async { [self] in sessionActivatedByCallKit = false }
    }

    /// Microphone access was granted after the call's audio started playing only.
    func enableCapture() {
        queue.async { [self] in
            guard !capturing, send != nil else { return }
            CallAudio.log.info("microphone granted mid-call: building with capture")
            capturing = true
            if engine != nil { scheduleRebuild(force: true) }
        }
    }
    #endif

    /// One line with the far side's chunks from CallAudio (every 5 s) and the engine's
    /// own counts: whether it runs, frames played and zero-filled by the render block,
    /// microphone frames from the sink and chunks sent. On the engine's queue, so the
    /// stream reader never waits.
    func logStats(chunks: Int, bytes: Int) {
        queue.async { [self] in
            let running = engine?.isRunning ?? false
            let counts = playout.takeCounts()
            let micFrames = capture?.takeWritten() ?? 0
            let sent = sentChunks
            sentChunks = 0
            CallAudio.log.info("pcm: \(chunks, privacy: .public) chunks, \(bytes, privacy: .public) bytes in 5 s; engine running \(running, privacy: .public), played \(counts.played, privacy: .public) frames, zero-filled \(counts.silent, privacy: .public), mic \(micFrames, privacy: .public) frames, sent \(sent, privacy: .public) chunks")
        }
    }

    /// Whether the render block played any far-side frame on the current engine.
    var hasPlayed: Bool { playout.hasPlayed }

    /// Starts playing what receive gets, and, when capturing, sends the microphone.
    /// Returns whether it captures: false too when there is no microphone to capture.
    /// deferUntilActivation (iOS, a CallKit call): before CallKit's didActivate, nothing
    /// builds (no audio may start before it); send is kept and sessionActivated builds.
    /// After it, a failed build is tried again instead of failing. Returns the capture
    /// wanted then.
    @discardableResult
    func start(capturing: Bool = true, deferUntilActivation: Bool = false, send: @escaping @Sendable (Data) -> Void) throws -> Bool {
        try queue.sync {
            stopLocked(because: "start")
            removeSessionObservers()
            self.send = send
            self.capturing = capturing
            #if os(iOS)
            suspended = false
            if deferUntilActivation, !sessionActivatedByCallKit {
                // Waits like a suspended engine: interruptions and resets build nothing.
                CallAudio.log.info("engine start deferred until callkit activates")
                suspended = true
                observeSession()
                return capturing
            }
            #endif
            do {
                try build()
            } catch where deferUntilActivation {
                CallAudio.log.error("engine start failed on callkit's session, trying again: \(CallLogText.scrub(String(describing: error)), privacy: .public)")
                observeSession()
                scheduleRebuild(force: true)
                return capturing
            }
            observeSession()
            return capture != nil
        }
    }

    /// Asynchronous on the engine's serial queue: the main actor never waits for an
    /// engine build in progress, and a start enqueued later still runs after it.
    func stop() {
        queue.async { [self] in
            stopLocked(because: "stop")
            send = nil
            removeSessionObservers()
            #if os(iOS)
            suspended = false
            // CallKit deactivates its own session.
            if !externalSession {
                try? AVAudioSession.sharedInstance().setActive(false, options: .notifyOthersOnDeactivation)
            }
            #endif
        }
    }

    /// The far side: 16 kHz mono PCM16 little-endian.
    func receive(_ pcm: Data) {
        playout.write(pcm)
    }

    /// Mutes the microphone in voice processing, and sends nothing while muted.
    /// CallAudio keeps the value shown; this only applies it on the engine's queue.
    func setMuted(_ on: Bool) {
        queue.async { [self] in
            muted = on
            // Not on a playback-only engine: reading inputNode would add an input.
            if capture != nil { engine?.inputNode.isVoiceProcessingInputMuted = on }
        }
    }

    #if os(iOS)
    func setSpeaker(_ on: Bool) {
        queue.async { [self] in
            speaker = on
            try? AVAudioSession.sharedInstance().overrideOutputAudioPort(on ? .speaker : .none)
        }
    }
    #endif

    // MARK: Building

    /// Builds with the microphone when capturing; without one (a Mac mini with
    /// none connected), playback only, so the far side is still heard.
    private func build() throws {
        do {
            try build(capturing: capturing)
        } catch where capturing {
            try build(capturing: false)
        }
    }

    private func build(capturing: Bool) throws {
        #if os(iOS)
        let session = AVAudioSession.sharedInstance()
        try session.setCategory(.playAndRecord, mode: .voiceChat, options: [.allowBluetoothHFP])
        try? session.setPreferredIOBufferDuration(0.01)
        // With CallKit, CallKit activates the session (before this runs).
        if !externalSession { try session.setActive(true) }
        if speaker { try? session.overrideOutputAudioPort(.speaker) }
        #endif
        let engine = AVAudioEngine()
        var capture: Capture?
        if capturing {
            // Before any format is read or anything connected: it changes both.
            try engine.inputNode.setVoiceProcessingEnabled(true)
            engine.inputNode.voiceProcessingOtherAudioDuckingConfiguration = .init(
                enableAdvancedDucking: false, duckingLevel: .min
            )
            engine.inputNode.isVoiceProcessingInputMuted = muted
        }

        let playout = self.playout
        let source = AVAudioSourceNode(format: Self.playbackFormat) { _, _, frameCount, bufferList in
            let buffers = UnsafeMutableAudioBufferListPointer(bufferList)
            if let data = buffers.first?.mData {
                playout.read(into: data.assumingMemoryBound(to: Float.self), count: Int(frameCount))
            }
            return noErr
        }
        engine.attach(source)
        engine.connect(source, to: engine.mainMixerNode, format: Self.playbackFormat)

        if capturing {
            let format = engine.inputNode.outputFormat(forBus: 0)
            guard format.sampleRate > 0, format.channelCount > 0 else {
                throw CocoaError(.featureUnsupported, userInfo: [NSLocalizedDescriptionKey: String(localized: "No microphone.")])
            }
            let made = try Capture(format: format, output: Self.sendFormat)
            engine.attach(made.sink)
            engine.connect(engine.inputNode, to: made.sink, format: format)
            capture = made
        }

        engine.prepare()
        try engine.start()
        self.engine = engine
        self.capture = capture
        builtAt = Date()
        sentSinceBuild = false
        observe(engine)
        if capture != nil { startTimer() }
        Self.log(capturing: capture != nil, engine: engine)
    }

    private static func log(capturing: Bool, engine: AVAudioEngine) {
        let input = capturing ? engine.inputNode.outputFormat(forBus: 0) : nil
        let rate = input?.sampleRate ?? 0
        let channels = input?.channelCount ?? 0
        let processing = capturing && engine.inputNode.isVoiceProcessingEnabled
        let output = engine.outputNode.outputFormat(forBus: 0)
        #if os(iOS)
        let session = AVAudioSession.sharedInstance()
        let route = describe(session.currentRoute.outputs)
        let inputs = describe(session.currentRoute.inputs)
        CallAudio.log.info("engine started: running \(engine.isRunning, privacy: .public), capturing \(capturing, privacy: .public), input \(rate, privacy: .public) Hz x\(channels, privacy: .public), output \(output.sampleRate, privacy: .public) Hz x\(output.channelCount, privacy: .public), voice processing \(processing, privacy: .public), session \(session.category.rawValue, privacy: .public)/\(session.mode.rawValue, privacy: .public) \(session.sampleRate, privacy: .public) Hz, output \(route, privacy: .public), input \(inputs, privacy: .public)")
        #else
        CallAudio.log.info("engine started: running \(engine.isRunning, privacy: .public), capturing \(capturing, privacy: .public), input \(rate, privacy: .public) Hz x\(channels, privacy: .public), output \(output.sampleRate, privacy: .public) Hz x\(output.channelCount, privacy: .public), voice processing \(processing, privacy: .public)")
        #endif
    }

    #if os(iOS)
    /// Port types only (Receiver, Speaker, BluetoothHFP): port names can name a person.
    private static func describe(_ ports: [AVAudioSessionPortDescription]) -> String {
        ports.isEmpty ? "none" : ports.map(\.portType.rawValue).joined(separator: "+")
    }
    #endif

    private func stopLocked(because reason: String) {
        if let engineObserver { NotificationCenter.default.removeObserver(engineObserver) }
        engineObserver = nil
        timer?.cancel()
        timer = nil
        if let engine {
            engine.stop()
            CallAudio.log.info("engine stopped (\(reason, privacy: .public))")
        }
        engine = nil
        capture = nil
        playout.reset()
    }

    /// The devices changed (the system default, a headset, an interruption): build
    /// again, once things settle. force: CallKit activated its session, so even an
    /// engine just built builds again on it.
    private func scheduleRebuild(force: Bool = false) {
        if force { rebuildForced = true }
        #if os(iOS)
        guard !suspended else { return }
        #endif
        guard send != nil, !rebuildPending else { return }
        rebuildPending = true
        queue.asyncAfter(deadline: .now() + 0.25) { [self] in
            rebuildPending = false
            let forced = rebuildForced
            rebuildForced = false
            guard send != nil else { return }
            #if os(iOS)
            guard !suspended else { return }
            #endif
            // Building can post a change of its own; a running engine just built stays.
            if !forced, let engine, engine.isRunning, Date().timeIntervalSince(builtAt) < 1 { return }
            stopLocked(because: "rebuild")
            do {
                try build()
                CallAudio.log.info("engine rebuilt (forced \(forced, privacy: .public))")
            } catch {
                CallAudio.log.error("engine rebuild failed: \(CallLogText.scrub(String(describing: error)), privacy: .public)")
                // No device for a moment: try again.
                queue.asyncAfter(deadline: .now() + 1) { [self] in scheduleRebuild() }
            }
        }
    }

    private func observe(_ engine: AVAudioEngine) {
        engineObserver = NotificationCenter.default.addObserver(
            forName: .AVAudioEngineConfigurationChange, object: engine, queue: nil
        ) { [weak self] _ in
            guard let self else { return }
            queue.async { self.scheduleRebuild() }
        }
    }

    private func removeSessionObservers() {
        for observer in sessionObservers { NotificationCenter.default.removeObserver(observer) }
        sessionObservers = []
    }

    /// Interruptions and media server resets, once per start.
    private func observeSession() {
        #if os(iOS)
        let center = NotificationCenter.default
        let session = AVAudioSession.sharedInstance()
        // A call resumes after any interruption, whether or not it says .shouldResume.
        // Began: the system stopped the engine; it builds again on .ended or on
        // CallKit's next activation, whichever comes first.
        sessionObservers.append(center.addObserver(forName: AVAudioSession.interruptionNotification, object: session, queue: nil) { [weak self] note in
            guard let self,
                  let raw = note.userInfo?[AVAudioSessionInterruptionTypeKey] as? UInt,
                  let type = AVAudioSession.InterruptionType(rawValue: raw) else { return }
            let options = (note.userInfo?[AVAudioSessionInterruptionOptionKey] as? UInt).map(AVAudioSession.InterruptionOptions.init(rawValue:))
            let shouldResume = options?.contains(.shouldResume) ?? false
            queue.async {
                switch type {
                case .began:
                    CallAudio.log.info("interruption began (engine: \(self.engine != nil, privacy: .public))")
                    self.stopLocked(because: "interruption")
                case .ended:
                    CallAudio.log.info("interruption ended (shouldResume \(shouldResume, privacy: .public))")
                    self.scheduleRebuild(force: true)
                @unknown default:
                    break
                }
            }
        })
        sessionObservers.append(center.addObserver(forName: AVAudioSession.mediaServicesWereResetNotification, object: session, queue: nil) { [weak self] _ in
            guard let self else { return }
            CallAudio.log.info("media services were reset")
            queue.async { self.scheduleRebuild(force: true) }
        })
        // Log only: a device change reaches the engine as a configuration change.
        sessionObservers.append(center.addObserver(forName: AVAudioSession.routeChangeNotification, object: session, queue: nil) { note in
            let reason = (note.userInfo?[AVAudioSessionRouteChangeReasonKey] as? UInt) ?? 0
            let previous = (note.userInfo?[AVAudioSessionRouteChangePreviousRouteKey] as? AVAudioSessionRouteDescription).map { Self.describe($0.outputs) } ?? "none"
            let current = Self.describe(AVAudioSession.sharedInstance().currentRoute.outputs)
            CallAudio.log.info("route changed (reason \(reason, privacy: .public)): output \(previous, privacy: .public) -> \(current, privacy: .public)")
        })
        #endif
    }

    // MARK: Sending

    private func startTimer() {
        let timer = DispatchSource.makeTimerSource(queue: queue)
        timer.schedule(deadline: .now() + .milliseconds(10), repeating: .milliseconds(10), leeway: .milliseconds(2))
        timer.setEventHandler { [weak self] in self?.drain() }
        timer.resume()
        self.timer = timer
    }

    private func drain() {
        guard let capture else { return }
        let chunks = capture.drain()
        guard !muted, let send else { return }
        for chunk in chunks { send(chunk) }
        sentChunks += chunks.count
        if !sentSinceBuild, !chunks.isEmpty {
            sentSinceBuild = true
            CallAudio.log.info("first mic chunk sent")
        }
    }
}

/// The microphone side: an AVAudioSinkNode copies channel 0 into a ring on the
/// realtime thread, and drain converts it on the engine's queue to 16 kHz PCM16 with
/// one persistent converter. A sink, not a tap: a tap delivers 100–400 ms at a time,
/// which would delay the uplink and make it bursty.
private final class Capture {
    let sink: AVAudioSinkNode
    private let ring: FloatRing
    private let converter: AVAudioConverter
    private let input: AVAudioPCMBuffer
    private let output: AVAudioPCMBuffer
    private var pending = Data()

    init(format: AVAudioFormat, output outputFormat: AVAudioFormat) throws {
        let ring = FloatRing(capacity: Int(format.sampleRate))
        let stride = format.isInterleaved ? Int(format.channelCount) : 1
        sink = AVAudioSinkNode { _, frameCount, bufferList in
            let buffers = UnsafeMutableAudioBufferListPointer(UnsafeMutablePointer(mutating: bufferList))
            if let data = buffers.first?.mData {
                ring.write(data.assumingMemoryBound(to: Float.self), count: Int(frameCount), stride: stride)
            }
            return noErr
        }
        self.ring = ring
        // 50 ms in at a time, so the output buffer always has room.
        guard format.commonFormat == .pcmFormatFloat32,
              let mono = AVAudioFormat(commonFormat: .pcmFormatFloat32, sampleRate: format.sampleRate, channels: 1, interleaved: false),
              let converter = AVAudioConverter(from: mono, to: outputFormat),
              let input = AVAudioPCMBuffer(pcmFormat: mono, frameCapacity: AVAudioFrameCount(format.sampleRate / 20)),
              let output = AVAudioPCMBuffer(pcmFormat: outputFormat, frameCapacity: AVAudioFrameCount(outputFormat.sampleRate / 10))
        else {
            throw CocoaError(.featureUnsupported, userInfo: [NSLocalizedDescriptionKey: String(localized: "The microphone's format is not supported.")])
        }
        self.converter = converter
        self.input = input
        self.output = output
    }

    /// Microphone frames the sink got since the last call: for the log only.
    func takeWritten() -> Int { ring.takeWritten() }

    /// What the microphone gave since the last drain, as whole 640-byte chunks.
    func drain() -> [Data] {
        guard let samples = input.floatChannelData?[0] else { return [] }
        while true {
            let frames = ring.read(into: samples, count: Int(input.frameCapacity))
            guard frames > 0 else { break }
            input.frameLength = AVAudioFrameCount(frames)
            // The block runs synchronously, within convert, on this queue.
            nonisolated(unsafe) var supplied = false
            nonisolated(unsafe) let input = input
            output.frameLength = 0
            _ = converter.convert(to: output, error: nil) { _, status in
                if supplied {
                    status.pointee = .noDataNow
                    return nil
                }
                supplied = true
                status.pointee = .haveData
                return input
            }
            if output.frameLength > 0, let data = output.int16ChannelData?[0] {
                pending.append(UnsafeBufferPointer(start: data, count: Int(output.frameLength)))
            }
        }
        var chunks: [Data] = []
        while pending.count >= CallAudioEngine.chunkBytes {
            chunks.append(Data(pending.prefix(CallAudioEngine.chunkBytes)))
            pending.removeFirst(CallAudioEngine.chunkBytes)
        }
        return chunks
    }
}

/// Mono float samples from the realtime thread: a lock, and no allocation once made.
private final class FloatRing: @unchecked Sendable {
    private let lock = OSAllocatedUnfairLock()
    private let capacity: Int
    private let samples: UnsafeMutablePointer<Float>
    private var head = 0
    private var count = 0
    private var written = 0

    init(capacity: Int) {
        self.capacity = max(capacity, 1)
        samples = .allocate(capacity: self.capacity)
    }

    deinit { samples.deallocate() }

    /// Every stride-th sample from source; the oldest goes when full.
    func write(_ source: UnsafePointer<Float>, count frames: Int, stride: Int) {
        lock.lock()
        defer { lock.unlock() }
        for frame in 0..<frames {
            if count == capacity {
                head = (head + 1) % capacity
                count -= 1
            }
            samples[(head + count) % capacity] = source[frame * stride]
            count += 1
        }
        written += frames
    }

    func takeWritten() -> Int {
        lock.lock()
        defer { lock.unlock() }
        defer { written = 0 }
        return written
    }

    /// Takes up to count samples; returns how many.
    func read(into destination: UnsafeMutablePointer<Float>, count wanted: Int) -> Int {
        lock.lock()
        defer { lock.unlock() }
        let taken = min(wanted, count)
        for index in 0..<taken {
            destination[index] = samples[(head + index) % capacity]
        }
        head = (head + taken) % capacity
        count -= taken
        return taken
    }
}
