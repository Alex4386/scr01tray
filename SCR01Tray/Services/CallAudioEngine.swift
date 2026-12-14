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
    #if os(iOS)
    private var speaker = false
    private var externalSession = false
    #endif

    #if os(iOS)
    /// CallKit activates and deactivates the audio session (a CallKit call): the engine
    /// sets the category but never calls setActive. Set before start: the queue is
    /// serial, so a start enqueued after this sees it. Asynchronous, so the main actor
    /// never waits for an engine build in progress.
    func setSessionManagedExternally(_ external: Bool) {
        queue.async { [self] in externalSession = external }
    }

    /// CallKit activated its session: an engine that already runs builds again on it.
    func sessionActivated() {
        queue.async { [self] in
            externalSession = true
            guard engine != nil else { return }
            scheduleRebuild()
        }
    }
    #endif

    /// Starts playing what receive gets, and, when capturing, sends the microphone.
    /// Returns whether it captures: false too when there is no microphone to capture.
    @discardableResult
    func start(capturing: Bool = true, send: @escaping @Sendable (Data) -> Void) throws -> Bool {
        try queue.sync {
            stopLocked()
            removeSessionObservers()
            self.send = send
            self.capturing = capturing
            try build()
            observeSession()
            return capture != nil
        }
    }

    /// Asynchronous on the engine's serial queue: the main actor never waits for an
    /// engine build in progress, and a start enqueued later still runs after it.
    func stop() {
        queue.async { [self] in
            stopLocked()
            send = nil
            removeSessionObservers()
            #if os(iOS)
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
        observe(engine)
        if capture != nil { startTimer() }
        Self.log(capturing: capture != nil, engine: engine)
    }

    private static func log(capturing: Bool, engine: AVAudioEngine) {
        let rate = capturing ? engine.inputNode.outputFormat(forBus: 0).sampleRate : 0
        let processing = capturing && engine.inputNode.isVoiceProcessingEnabled
        #if os(iOS)
        let session = AVAudioSession.sharedInstance()
        let route = session.currentRoute.outputs.first?.portType.rawValue ?? "none"
        CallAudio.log.info("engine started: capturing \(capturing, privacy: .public), input \(rate, privacy: .public) Hz, voice processing \(processing, privacy: .public), session \(session.sampleRate, privacy: .public) Hz, output \(route, privacy: .public)")
        #else
        CallAudio.log.info("engine started: capturing \(capturing, privacy: .public), input \(rate, privacy: .public) Hz, voice processing \(processing, privacy: .public)")
        #endif
    }

    private func stopLocked() {
        if let engineObserver { NotificationCenter.default.removeObserver(engineObserver) }
        engineObserver = nil
        timer?.cancel()
        timer = nil
        engine?.stop()
        engine = nil
        capture = nil
        playout.reset()
    }

    /// The devices changed (the system default, a headset, an interruption): build
    /// again, once things settle.
    private func scheduleRebuild() {
        guard send != nil, !rebuildPending else { return }
        rebuildPending = true
        queue.asyncAfter(deadline: .now() + 0.25) { [self] in
            rebuildPending = false
            guard send != nil else { return }
            // Building can post a change of its own; a running engine just built stays.
            if let engine, engine.isRunning, Date().timeIntervalSince(builtAt) < 1 { return }
            stopLocked()
            do {
                try build()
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
        sessionObservers.append(center.addObserver(forName: AVAudioSession.interruptionNotification, object: session, queue: nil) { [weak self] note in
            guard let self,
                  let raw = note.userInfo?[AVAudioSessionInterruptionTypeKey] as? UInt,
                  AVAudioSession.InterruptionType(rawValue: raw) == .ended else { return }
            queue.async { self.scheduleRebuild() }
        })
        sessionObservers.append(center.addObserver(forName: AVAudioSession.mediaServicesWereResetNotification, object: session, queue: nil) { [weak self] _ in
            guard let self else { return }
            queue.async { self.scheduleRebuild() }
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
