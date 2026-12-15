import Foundation
import os

/// The far side's 16 kHz PCM between gRPC and the audio clock. It only smooths Wi‑Fi
/// delivery against this device's output clock; the call's jitter buffer is in Go.
/// Reads run on the render thread, so they take a lock but never allocate.
final class PCMRing: @unchecked Sendable {
    static let sampleRate = 16_000

    private static let capacity = sampleRate
    /// Playout starts at 60 ms buffered, and again after an underrun.
    private static let startAt = sampleRate * 60 / 1000
    /// Past 300 ms buffered, the oldest goes, down to 100 ms: latency stays bounded.
    private static let trimAbove = sampleRate * 300 / 1000
    private static let trimTo = sampleRate * 100 / 1000

    private let lock = OSAllocatedUnfairLock()
    private let samples = UnsafeMutablePointer<Int16>.allocate(capacity: PCMRing.capacity)
    private var head = 0
    private var count = 0
    private var isPriming = true
    /// Frames the render block filled with far-side audio, and with silence, since the
    /// last takeCounts: for the call audio log only.
    private var played = 0
    private var silent = 0
    private var playedSinceReset = false

    deinit { samples.deallocate() }

    /// Appends little-endian signed 16-bit samples.
    func write(_ pcm: Data) {
        lock.lock()
        defer { lock.unlock() }
        pcm.withUnsafeBytes { bytes in
            for offset in stride(from: 0, to: bytes.count - 1, by: 2) {
                if count == Self.capacity { drop(1) }
                let sample = Int16(littleEndian: bytes.loadUnaligned(fromByteOffset: offset, as: Int16.self))
                samples[(head + count) % Self.capacity] = sample
                count += 1
            }
        }
        if count > Self.trimAbove { drop(count - Self.trimTo) }
    }

    /// Fills count samples, as -1...1, with what is buffered, or silence while priming.
    func read(into output: UnsafeMutablePointer<Float>, count wanted: Int) {
        lock.lock()
        defer { lock.unlock() }
        if isPriming {
            guard count >= Self.startAt else {
                output.update(repeating: 0, count: wanted)
                silent += wanted
                return
            }
            isPriming = false
        }
        let available = min(wanted, count)
        for index in 0..<available {
            output[index] = Float(samples[(head + index) % Self.capacity]) / 32_768
        }
        drop(available)
        played += available
        if available > 0 { playedSinceReset = true }
        if available < wanted {
            (output + available).update(repeating: 0, count: wanted - available)
            silent += wanted - available
            isPriming = true
        }
    }

    /// Frames played and zero-filled since the last call, then zeroed.
    func takeCounts() -> (played: Int, silent: Int) {
        lock.lock()
        defer { lock.unlock() }
        defer { played = 0; silent = 0 }
        return (played, silent)
    }

    /// Whether any far-side frame was played since the last reset (a new engine).
    var hasPlayed: Bool {
        lock.lock()
        defer { lock.unlock() }
        return playedSinceReset
    }

    func reset() {
        lock.lock()
        defer { lock.unlock() }
        head = 0
        count = 0
        isPriming = true
        playedSinceReset = false
    }

    private func drop(_ amount: Int) {
        head = (head + amount) % Self.capacity
        count -= amount
    }
}
