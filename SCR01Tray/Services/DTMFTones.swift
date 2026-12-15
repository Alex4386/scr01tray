import AVFoundation

/// The keypad's touch tones: DTMF, each key the sum of its row's and column's
/// frequencies (ITU-T Q.23), played for 150 ms the way a phone's keypad sounds.
/// Rendered once per key; a new key interrupts the last.
@MainActor
final class DTMFTones {
    static let shared = DTMFTones()

    /// Row and column frequencies, in Hz, by key.
    static let frequencies: [Character: (low: Double, high: Double)] = [
        "1": (697, 1209), "2": (697, 1336), "3": (697, 1477),
        "4": (770, 1209), "5": (770, 1336), "6": (770, 1477),
        "7": (852, 1209), "8": (852, 1336), "9": (852, 1477),
        "*": (941, 1209), "0": (941, 1336), "#": (941, 1477),
    ]

    private static let sampleRate = 44_100.0
    private static let duration = 0.15
    /// Fade in and out, so a tone neither clicks on nor off.
    private static let fade = 0.005
    /// Each of the two tones, of a full-scale 1.
    private static let amplitude: Float = 0.18

    private let engine = AVAudioEngine()
    private let player = AVAudioPlayerNode()
    private let format = AVAudioFormat(standardFormatWithSampleRate: DTMFTones.sampleRate, channels: 1)!
    private var buffers: [Character: AVAudioPCMBuffer] = [:]
    /// The player is attached and connected: done once, whether or not the engine runs.
    private var isConfigured = false
    /// Pauses the engine once the tones go quiet, so the output does not stay open.
    private var idle: Task<Void, Never>?
    private static let idleAfter: Duration = .seconds(2)

    private init() {}

    /// Plays the key's tone; '+' sounds as 0, which it is held from. Other keys are silent.
    func play(_ key: Character) {
        let key: Character = key == "+" ? "0" : key
        guard Self.frequencies[key] != nil, start(), let buffer = buffer(for: key) else { return }
        player.scheduleBuffer(buffer, at: nil, options: .interrupts)
        if !player.isPlaying { player.play() }
        idle?.cancel()
        idle = Task { [weak self] in
            try? await Task.sleep(for: Self.idleAfter)
            guard !Task.isCancelled, let self else { return }
            self.player.stop()
            self.engine.pause()
            #if os(iOS)
            // An app-owned session left active can keep CallKit from activating its
            // own for the next call (no didActivate): let it go when nothing else uses it.
            if !CallAudio.isActive, !PhoneCalls.shared.hasCall {
                try? AVAudioSession.sharedInstance().setActive(false, options: .notifyOthersOnDeactivation)
            }
            #endif
        }
    }

    /// Starts the engine the first time: no audio hardware is touched until a key is.
    private func start() -> Bool {
        if !isConfigured {
            engine.attach(player)
            engine.connect(player, to: engine.mainMixerNode, format: format)
            isConfigured = true
        }
        if engine.isRunning { return true }
        #if os(iOS)
        // Alongside whatever plays, silent with the ringer switch, as keypad tones are.
        // Every start, so a finished call does not leave .playAndRecord in place; never
        // during one, which owns the session.
        if !CallAudio.isActive {
            try? AVAudioSession.sharedInstance().setCategory(.ambient, options: [.mixWithOthers])
        }
        try? AVAudioSession.sharedInstance().setActive(true)
        #endif
        // A failed start (the output changing over) is tried again at the next key.
        return (try? engine.start()) != nil
    }

    private func buffer(for key: Character) -> AVAudioPCMBuffer? {
        if let buffer = buffers[key] { return buffer }
        guard let (low, high) = Self.frequencies[key] else { return nil }
        let frames = AVAudioFrameCount(Self.sampleRate * Self.duration)
        guard let buffer = AVAudioPCMBuffer(pcmFormat: format, frameCapacity: frames),
              let samples = buffer.floatChannelData?[0] else { return nil }
        buffer.frameLength = frames
        let fadeFrames = Int(Self.sampleRate * Self.fade)
        for frame in 0..<Int(frames) {
            let t = Double(frame) / Self.sampleRate
            let tone = sin(2 * .pi * low * t) + sin(2 * .pi * high * t)
            let edge = min(frame, Int(frames) - 1 - frame)
            let envelope = edge < fadeFrames ? Double(edge) / Double(fadeFrames) : 1
            samples[frame] = Float(tone * envelope) * Self.amplitude
        }
        buffers[key] = buffer
        return buffer
    }
}
