import SwiftUI

#if os(macOS)
import AppKit
#endif

#if os(iOS)
import UIKit
#endif

enum SCRTheme {
    static let signal = Color(red: 0.22, green: 0.55, blue: 0.98)
    static let signalTrack = Color(red: 0.22, green: 0.55, blue: 0.98).opacity(0.28)
    static let usage = Color(red: 0.18, green: 0.72, blue: 0.62)
    static let usageOver = Color(red: 0.95, green: 0.35, blue: 0.32)

    static var panel: Color {
        #if os(macOS)
        Color(nsColor: .controlBackgroundColor)
        #else
        Color(uiColor: .secondarySystemBackground)
        #endif
    }

    static var canvas: [Color] {
        #if os(macOS)
        [
            Color(nsColor: .windowBackgroundColor),
            Color(nsColor: .underPageBackgroundColor)
        ]
        #else
        [
            Color(uiColor: .systemBackground),
            Color(uiColor: .secondarySystemBackground)
        ]
        #endif
    }

    static var stroke: Color {
        #if os(macOS)
        Color(nsColor: .separatorColor)
        #else
        Color(uiColor: .separator)
        #endif
    }
}

struct SemiArc: Shape {
    var progress: Double

    var animatableData: Double {
        get { progress }
        set { progress = newValue }
    }

    func path(in rect: CGRect) -> Path {
        let radius = min(rect.width, rect.height * 1.15) * 0.42
        let center = CGPoint(x: rect.midX, y: rect.midY + radius * 0.35)
        let start = Angle.degrees(180)
        let end = Angle.degrees(180 - 180 * min(max(progress, 0), 1))
        var path = Path()
        path.addArc(center: center, radius: radius, startAngle: start, endAngle: end, clockwise: false)
        return path
    }
}

struct SignalGauge: View {
    var progress: Double
    var rat: String
    var detail: String

    var body: some View {
        let value = min(max(progress, 0), 1)
        ZStack {
            SemiArc(progress: 1)
                .stroke(SCRTheme.signalTrack, style: StrokeStyle(lineWidth: 14, lineCap: .round))
            SemiArc(progress: value)
                .stroke(SCRTheme.signal, style: StrokeStyle(lineWidth: 14, lineCap: .round))
                .animation(.easeInOut(duration: 0.4), value: value)
            VStack(spacing: 4) {
                Text(rat)
                    .font(.system(size: 42, weight: .bold, design: .rounded))
                Text(detail)
                    .font(.caption.weight(.semibold))
                    .foregroundStyle(.secondary)
                    .monospacedDigit()
            }
            .offset(y: 10)
        }
        .aspectRatio(1.35, contentMode: .fit)
    }
}

struct UsageRing: View {
    var title: LocalizedStringKey
    var period: DataUsagePeriod
    var diameter: CGFloat

    var body: some View {
        let tint = period.isOverLimit ? SCRTheme.usageOver : SCRTheme.usage
        VStack(spacing: 10) {
            ZStack {
                Circle()
                    .stroke(tint.opacity(0.28), lineWidth: 10)
                Circle()
                    .trim(from: 0, to: period.clampedProgress)
                    .stroke(tint, style: StrokeStyle(lineWidth: 10, lineCap: .round))
                    .rotationEffect(.degrees(-90))
                    .animation(.easeInOut(duration: 0.4), value: period.clampedProgress)
                VStack(spacing: 2) {
                    Text(period.usedLabel)
                        .font(.system(size: 15, weight: .semibold, design: .rounded))
                        .foregroundStyle(period.isOverLimit ? SCRTheme.usageOver : .primary)
                        .monospacedDigit()
                        .minimumScaleFactor(0.6)
                        .lineLimit(1)
                    Text(period.maximumLabel)
                        .font(.caption2.weight(.medium))
                        .foregroundStyle(.secondary)
                        .monospacedDigit()
                        .minimumScaleFactor(0.6)
                        .lineLimit(1)
                }
                .padding(.horizontal, 14)
            }
            .padding(6)
            .frame(width: diameter, height: diameter)

            VStack(spacing: 2) {
                Text(title)
                    .font(.subheadline.weight(.semibold))
                    .lineLimit(1)
                Text(period.cycleLabel.isEmpty ? "—" : period.cycleLabel)
                    .font(.caption2)
                    .foregroundStyle(.secondary)
                    .monospacedDigit()
                    .lineLimit(1)
            }
            .frame(width: diameter)
        }
        .frame(width: diameter)
    }
}

struct DashboardPanel<Content: View>: View {
    var title: LocalizedStringKey
    var fillsHeight = true
    @ViewBuilder var content: Content

    var body: some View {
        VStack(alignment: .leading, spacing: 16) {
            Text(title)
                .font(.headline)
            content
                .frame(maxWidth: .infinity, maxHeight: fillsHeight ? .infinity : nil)
        }
        .padding(18)
        .frame(
            maxWidth: .infinity,
            maxHeight: fillsHeight ? .infinity : nil,
            alignment: .topLeading
        )
        .background(SCRTheme.panel, in: RoundedRectangle(cornerRadius: 20, style: .continuous))
        .overlay(
            RoundedRectangle(cornerRadius: 20, style: .continuous)
                .strokeBorder(SCRTheme.stroke)
        )
    }
}

#if os(macOS)
enum AppWindow {
    @MainActor
    static func openMain() {
        AppDelegate.revealMainWindow()
    }
}
#endif
