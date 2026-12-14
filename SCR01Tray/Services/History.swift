import Foundation

/// A reading kept for a history chart.
protocol HistorySample: Sendable, Equatable {
    var date: Date { get }
    /// One point for several in a row, oldest first (never empty): for drawing.
    static func merged(_ samples: ArraySlice<Self>) -> Self
}

/// The last hour of readings for a chart, kept cheap to draw: at most one point per
/// window (5 s), and at most `maxDrawn` points handed to the chart.
///
/// The first reading of a window is committed at once. Later readings in the same
/// window wait as `pending` and replace that point when the next window starts (or on
/// `flush`), so the committed history, and the chart drawn from it, changes at most
/// once per window however often readings come.
struct HistoryRecorder<Sample: HistorySample> {
    /// At most one point per this many seconds.
    var window: TimeInterval = 5
    /// How much history is kept: one hour, so at most 720 points.
    var span: TimeInterval = 3600
    /// Points handed to a chart; more are bucketed (15 s buckets for an hour).
    var maxDrawn = 240

    /// Oldest first.
    private(set) var committed: [Sample] = []
    /// What the chart draws: `committed`, bucketed to at most `maxDrawn` points. Its last
    /// point is the last committed one, unchanged.
    private(set) var drawn: [Sample] = []
    /// The latest reading in the last point's window, not committed yet.
    private var pending: Sample?

    init(window: TimeInterval = 5, span: TimeInterval = 3600, maxDrawn: Int = 240) {
        self.window = window
        self.span = span
        self.maxDrawn = maxDrawn
    }

    /// Takes a reading. True when the committed history (and `drawn`) changed.
    @discardableResult
    mutating func record(_ sample: Sample) -> Bool {
        if let last = committed.last, sample.date < last.date.addingTimeInterval(-window) {
            // The clock went back: start again rather than wait for it to catch up.
            committed = []
            pending = nil
        }
        if let last = committed.last, sample.date < last.date.addingTimeInterval(window) {
            // Same window, or a clock that went back a little: wait.
            if sample.date >= last.date { pending = sample }
            return false
        }
        if let pending, !committed.isEmpty {
            committed[committed.count - 1] = pending
        }
        pending = nil
        committed.append(sample)
        prune(before: sample.date.addingTimeInterval(-span))
        rebuild()
        return true
    }

    /// Readings stopped: the waiting reading replaces its window's point, so the last
    /// value is not lost. True when the history changed.
    @discardableResult
    mutating func flush() -> Bool {
        guard let pending, !committed.isEmpty else { return false }
        self.pending = nil
        guard committed[committed.count - 1] != pending else { return false }
        committed[committed.count - 1] = pending
        rebuild()
        return true
    }

    /// Forgets everything (another connection). True when there was something.
    @discardableResult
    mutating func reset() -> Bool {
        pending = nil
        guard !committed.isEmpty else { return false }
        committed = []
        drawn = []
        return true
    }

    private mutating func prune(before cutoff: Date) {
        if let first = committed.firstIndex(where: { $0.date >= cutoff }), first > 0 {
            committed.removeFirst(first)
        }
    }

    /// Buckets of about span / maxDrawn seconds, aligned to the clock so a bucket keeps
    /// its points as the history moves on. The last point stays on its own; the span
    /// can cross one bucket more than it holds, hence maxDrawn - 2.
    private mutating func rebuild() {
        guard committed.count > maxDrawn, maxDrawn > 2 else {
            drawn = committed
            return
        }
        let size = span / Double(maxDrawn - 2)
        var result: [Sample] = []
        result.reserveCapacity(maxDrawn + 1)
        let body = committed.dropLast()
        var start = body.startIndex
        while start < body.endIndex {
            let key = (body[start].date.timeIntervalSince1970 / size).rounded(.down)
            var end = start + 1
            while end < body.endIndex, (body[end].date.timeIntervalSince1970 / size).rounded(.down) == key {
                end += 1
            }
            result.append(Sample.merged(body[start..<end]))
            start = end
        }
        if let last = committed.last { result.append(last) }
        drawn = result
    }
}

extension SignalSample: HistorySample {
    /// The mean percent, and the last technology.
    static func merged(_ samples: ArraySlice<SignalSample>) -> SignalSample {
        guard let last = samples.last else { preconditionFailure("merged needs a sample") }
        let mean = Double(samples.reduce(0) { $0 + $1.percent }) / Double(samples.count)
        return SignalSample(date: last.date, percent: Int(mean.rounded()), technology: last.technology)
    }
}

extension RadioSample: HistorySample {
    /// The mean RSRP and SINR (of the readings that have one).
    static func merged(_ samples: ArraySlice<RadioSample>) -> RadioSample {
        guard let last = samples.last else { preconditionFailure("merged needs a sample") }
        let rsrp = Double(samples.reduce(0) { $0 + $1.rsrp }) / Double(samples.count)
        let sinrs = samples.compactMap(\.sinr)
        let sinr = sinrs.isEmpty ? nil : Int((Double(sinrs.reduce(0, +)) / Double(sinrs.count)).rounded())
        return RadioSample(date: last.date, rsrp: Int(rsrp.rounded()), sinr: sinr)
    }
}
