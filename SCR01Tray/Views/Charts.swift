import Charts
import SwiftUI

/// The last hour of signal readings: a 2 pt line over a 10% wash, one series, so no
/// legend. Hovering shows the reading under the pointer.
/// The signal chart, in a view of its own that reads only the chart's history: the live
/// readings (every second) don't run its body, only a new history point (every 5 s).
struct SignalHistorySection: View {
    @Environment(DeviceStore.self) private var store

    var body: some View {
        SignalHistoryChart(samples: store.signalChart)
            .equatable()
    }
}

struct SignalHistoryChart: View, Equatable {
    var samples: [SignalSample]
    @State private var selectedDate: Date?

    nonisolated static func == (lhs: Self, rhs: Self) -> Bool {
        lhs.samples == rhs.samples
    }

    var body: some View {
        if samples.count < 2 {
            Text("The signal history fills in as readings arrive.")
                .font(.caption)
                .foregroundStyle(.secondary)
                .frame(maxWidth: .infinity, minHeight: 80)
        } else {
            chart
        }
    }

    private var selected: SignalSample? {
        guard let selectedDate else { return nil }
        return samples.min { abs($0.date.timeIntervalSince(selectedDate)) < abs($1.date.timeIntervalSince(selectedDate)) }
    }

    private var chart: some View {
        Chart {
            ForEach(samples) { sample in
                AreaMark(
                    x: .value("Time", sample.date),
                    y: .value("Signal", sample.percent)
                )
                .foregroundStyle(SCRTheme.accent.opacity(0.1))
                .interpolationMethod(.monotone)

                LineMark(
                    x: .value("Time", sample.date),
                    y: .value("Signal", sample.percent)
                )
                .foregroundStyle(SCRTheme.accent)
                .lineStyle(StrokeStyle(lineWidth: 2, lineCap: .round, lineJoin: .round))
                .interpolationMethod(.monotone)
            }

            if let last = samples.last, selected == nil {
                PointMark(x: .value("Time", last.date), y: .value("Signal", last.percent))
                    .symbolSize(64)
                    .foregroundStyle(SCRTheme.accent)
                    .annotation(position: .top, alignment: .trailing, spacing: 4) {
                        Text("\(last.percent)%")
                            .font(.caption.weight(.semibold))
                            .monospacedDigit()
                    }
            }

            if let selected {
                RuleMark(x: .value("Time", selected.date))
                    .foregroundStyle(.secondary)
                    .lineStyle(StrokeStyle(lineWidth: 1))
                    .annotation(
                        position: .top,
                        spacing: 0,
                        overflowResolution: .init(x: .fit(to: .chart), y: .disabled)
                    ) {
                        VStack(alignment: .leading, spacing: 2) {
                            Text("\(selected.percent)% · \(selected.technology.menuBarLabel)")
                                .font(.caption.weight(.semibold))
                            Text(selected.date, format: .dateTime.hour().minute().second())
                                .font(.caption2)
                                .foregroundStyle(.secondary)
                        }
                        .monospacedDigit()
                        .padding(.horizontal, 8)
                        .padding(.vertical, 5)
                        .background(.regularMaterial, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
                    }
                PointMark(x: .value("Time", selected.date), y: .value("Signal", selected.percent))
                    .symbolSize(64)
                    .foregroundStyle(SCRTheme.accent)
            }
        }
        .chartYScale(domain: 0...100)
        // Always the whole hour, so the axis reads as time and new readings enter at the right.
        .chartXScale(domain: (samples.last?.date ?? Date()).addingTimeInterval(-3600)...(samples.last?.date ?? Date()))
        .chartYAxis {
            AxisMarks(position: .leading, values: [0, 50, 100]) { value in
                AxisGridLine(stroke: StrokeStyle(lineWidth: 1))
                    .foregroundStyle(SCRTheme.grid)
                AxisValueLabel {
                    if let percent = value.as(Int.self) {
                        Text("\(percent)%")
                    }
                }
            }
        }
        .chartXAxis {
            AxisMarks(values: .stride(by: .minute, count: 15)) { _ in
                AxisValueLabel(format: .dateTime.hour().minute())
            }
        }
        .chartXSelection(value: $selectedDate)
        .frame(minHeight: 110)
        .accessibilityLabel(Text("Signal over the last hour"))
    }
}

/// The three days the SCR01 counts, one column each: today is the one that matters,
/// the two before it are context. The window's limit is a meter of its own.
struct ThreeDayChart: View {
    var period: DataUsagePeriod

    private struct Day: Identifiable {
        let id: Int
        let label: String
        let gigabytes: Double
        let isToday: Bool
    }

    private var days: [Day] {
        guard let today = period.today, let yesterday = period.yesterday else { return [] }
        return [
            Day(id: 0, label: String(localized: "2 days ago"), gigabytes: period.earlier ?? 0, isToday: false),
            Day(id: 1, label: String(localized: "Yesterday"), gigabytes: yesterday, isToday: false),
            Day(id: 2, label: String(localized: "Today"), gigabytes: today, isToday: true)
        ]
    }

    var body: some View {
        if days.isEmpty {
            EmptyView()
        } else {
            Chart(days) { day in
                BarMark(
                    x: .value("Day", day.label),
                    y: .value("Usage", day.gigabytes),
                    width: .fixed(24)
                )
                .foregroundStyle(day.isToday ? SCRTheme.accent : SCRTheme.context)
                .clipShape(UnevenRoundedRectangle(topLeadingRadius: 4, topTrailingRadius: 4))
                .annotation(position: .top, spacing: 4) {
                    Text(DataUsagePeriod.formatGB(day.gigabytes))
                        .font(.caption2.weight(day.isToday ? .semibold : .regular))
                        .foregroundStyle(day.isToday ? .primary : .secondary)
                        .monospacedDigit()
                }
            }
            .chartYAxis(.hidden)
            .chartXAxis {
                AxisMarks { _ in
                    AxisValueLabel()
                }
            }
            .chartYScale(domain: 0...max(days.map(\.gigabytes).max() ?? 0, 0.01) * 1.25)
            .frame(height: 110)
            .accessibilityLabel(Text("Usage per day over the last three days"))
        }
    }
}
