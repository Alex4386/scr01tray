import SwiftUI

#if os(macOS)
import AppKit
#endif

#if os(iOS)
import UIKit
#endif

/// Chart colors, from the data-viz reference palette: one blue ramp for magnitude,
/// a gray for context, and the fixed status colors. Each has its own light and dark step.
enum SCRTheme {
    /// Series blue: the fill of every meter and the signal line.
    static let accent = Color(light: 0x257DE0, dark: 0x338CED)
    /// The meter track: a lighter step of the same ramp.
    static let track = Color(light: 0xCCE3FD, dark: 0x0F4A96)
    /// Context marks next to the one that matters.
    static let context = Color(light: 0xC2C2C2, dark: 0x5C5C5C)
    static let good = Color(light: 0x0AAC23, dark: 0x0AAC23)
    static let warning = Color(light: 0xFBB315, dark: 0xFBB315)
    static let critical = Color(light: 0xDC3C3D, dark: 0xDC3C3D)
    /// Hairline grid.
    static let grid = Color(light: 0xE6E6E6, dark: 0x333333)

    static func color(for severity: DeviceIssue.Severity) -> Color {
        switch severity {
        case .info: accent
        case .warning: warning
        case .critical: critical
        }
    }

    static func usageColor(_ period: DataUsagePeriod) -> Color {
        if period.overLimit { return critical }
        if period.overWarning { return warning }
        return accent
    }
}

extension Color {
    init(light: UInt32, dark: UInt32) {
        #if os(macOS)
        self.init(nsColor: NSColor(name: nil) { appearance in
            let isDark = appearance.bestMatch(from: [.aqua, .darkAqua]) == .darkAqua
            return NSColor(rgb: isDark ? dark : light)
        })
        #else
        self.init(uiColor: UIColor { traits in
            UIColor(rgb: traits.userInterfaceStyle == .dark ? dark : light)
        })
        #endif
    }
}

#if os(macOS)
private extension NSColor {
    convenience init(rgb: UInt32) {
        self.init(
            srgbRed: CGFloat((rgb >> 16) & 0xFF) / 255,
            green: CGFloat((rgb >> 8) & 0xFF) / 255,
            blue: CGFloat(rgb & 0xFF) / 255,
            alpha: 1
        )
    }
}
#else
private extension UIColor {
    convenience init(rgb: UInt32) {
        self.init(
            red: CGFloat((rgb >> 16) & 0xFF) / 255,
            green: CGFloat((rgb >> 8) & 0xFF) / 255,
            blue: CGFloat(rgb & 0xFF) / 255,
            alpha: 1
        )
    }
}
#endif

// MARK: - Card

/// A section of the dashboard. Content layer: a standard fill, not Liquid Glass.
struct Card<Content: View, Accessory: View>: View {
    var title: LocalizedStringKey
    var systemImage: String
    @ViewBuilder var accessory: Accessory
    @ViewBuilder var content: Content

    init(
        _ title: LocalizedStringKey,
        systemImage: String,
        @ViewBuilder accessory: () -> Accessory = { EmptyView() },
        @ViewBuilder content: () -> Content
    ) {
        self.title = title
        self.systemImage = systemImage
        self.accessory = accessory()
        self.content = content()
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            HStack(alignment: .firstTextBaseline) {
                Label(title, systemImage: systemImage)
                    .font(.headline)
                    .labelStyle(.titleAndIcon)
                Spacer(minLength: 8)
                accessory
                    .font(.subheadline)
                    .foregroundStyle(.secondary)
            }
            content
        }
        .padding(18)
        .frame(maxWidth: .infinity, alignment: .topLeading)
        .background(.fill.quinary, in: RoundedRectangle(cornerRadius: 18, style: .continuous))
    }
}

// MARK: - Signal gauge

/// The upper half of a ring, filled from the left end clockwise.
struct HalfRing: Shape {
    var progress: Double
    var lineWidth: CGFloat

    var animatableData: Double {
        get { progress }
        set { progress = newValue }
    }

    func path(in rect: CGRect) -> Path {
        let radius = min(rect.width / 2, rect.height) - lineWidth / 2
        let center = CGPoint(x: rect.midX, y: rect.maxY - lineWidth / 2)
        let clamped = min(max(progress, 0), 1)
        var path = Path()
        // In SwiftUI's flipped space, 180° is the left end and 270° the top: going
        // from 180° towards 360° traces the upper half.
        path.addArc(
            center: center,
            radius: radius,
            startAngle: .degrees(180),
            endAngle: .degrees(180 + 180 * clamped),
            clockwise: false
        )
        return path
    }
}

/// The radio's signal as a semicircle meter, with the access technology as its hero figure.
struct SignalGauge: View {
    var progress: Double
    var technology: String
    var detail: String
    var lineWidth: CGFloat = 14
    var heroSize: CGFloat = 48

    var body: some View {
        let value = min(max(progress, 0), 1)
        GeometryReader { proxy in
            // The text sits inside the ring, so it is sized from the ring's inner radius:
            // the same gauge reads right at 280 pt on the dashboard and 96 pt in the menu.
            let inner = max(min(proxy.size.width / 2, proxy.size.height) - lineWidth, 1)
            let hero = min(heroSize, inner * 0.55)
            let detailSize = min(15, max(9, hero * 0.48))
            ZStack(alignment: .bottom) {
                HalfRing(progress: 1, lineWidth: lineWidth)
                    .stroke(SCRTheme.track, style: StrokeStyle(lineWidth: lineWidth, lineCap: .round))
                HalfRing(progress: value, lineWidth: lineWidth)
                    .stroke(SCRTheme.accent, style: StrokeStyle(lineWidth: lineWidth, lineCap: .round))
                    .animation(.easeInOut(duration: 0.5), value: value)
                VStack(spacing: 0) {
                    Text(technology)
                        .font(.system(size: hero, weight: .bold, design: .rounded))
                        .minimumScaleFactor(0.5)
                        .lineLimit(1)
                    if !detail.isEmpty {
                        Text(detail)
                            .font(.system(size: detailSize, weight: .semibold))
                            .foregroundStyle(.secondary)
                            .monospacedDigit()
                            .lineLimit(1)
                            .minimumScaleFactor(0.7)
                    }
                }
                .frame(maxWidth: inner * 1.5)
            }
            .frame(width: proxy.size.width, height: proxy.size.height)
        }
        .aspectRatio(2, contentMode: .fit)
        .accessibilityElement(children: .ignore)
        .accessibilityLabel(Text("Signal"))
        .accessibilityValue(Text("\(technology), \(detail)"))
    }
}

// MARK: - Usage meter

/// One usage window as a meter against its limit, with the pace so far as a dashed
/// reference mark where it would end the cycle.
struct UsageMeter: View {
    var title: LocalizedStringKey
    var period: DataUsagePeriod
    var showsProjection = true
    var compact = false

    var body: some View {
        let tint = SCRTheme.usageColor(period)
        let projected = showsProjection ? period.projected : nil
        VStack(alignment: .leading, spacing: compact ? 6 : 8) {
            HStack(alignment: .firstTextBaseline) {
                Text(title)
                    .font(compact ? .subheadline.weight(.semibold) : .headline)
                if !period.cycleLabel.isEmpty {
                    Text(period.cycleLabel)
                        .font(.caption)
                        .foregroundStyle(.secondary)
                        .monospacedDigit()
                }
                Spacer(minLength: 8)
                Text(period.usedLabel)
                    .font(compact ? .subheadline.weight(.semibold) : .title3.weight(.semibold))
                    .monospacedDigit()
                if period.available, period.maximumGb > 0 {
                    Text("of \(period.maximumLabel)")
                        .font(.caption)
                        .foregroundStyle(.secondary)
                        .monospacedDigit()
                }
            }

            MeterBar(
                value: period.available ? period.clampedProgress : 0,
                tint: tint,
                marker: projected.flatMap { period.maximumGb > 0 ? min($0 / period.maximumGb, 1) : nil },
                warning: period.maximumGb > 0 && period.warningGb > 0 ? period.warningGb / period.maximumGb : nil,
                height: compact ? 8 : 10
            )
            .help(meterHelp(projected: projected))

            if !compact || period.overWarning {
                footer(projected: projected)
            }
        }
        .accessibilityElement(children: .combine)
    }

    private func meterHelp(projected: Double?) -> String {
        var parts = [period.ratioLabel]
        if period.warningGb > 0 {
            parts.append(String(localized: "Warning at \(DataUsagePeriod.formatGB(period.warningGb))"))
        }
        if let projected {
            parts.append(String(localized: "On pace for \(DataUsagePeriod.formatGB(projected)) by the end of the cycle"))
        }
        return parts.joined(separator: " · ")
    }

    @ViewBuilder
    private func footer(projected: Double?) -> some View {
        HStack(spacing: 6) {
            if period.overLimit {
                Label("Limit reached", systemImage: "exclamationmark.octagon.fill")
                    .foregroundStyle(SCRTheme.critical)
                    .labelStyle(StatusLabelStyle())
            } else if period.overWarning {
                Label("Over warning level", systemImage: "exclamationmark.triangle.fill")
                    .foregroundStyle(SCRTheme.warning)
                    .labelStyle(StatusLabelStyle())
            } else if let remaining = period.remaining {
                Text("\(DataUsagePeriod.formatGB(remaining)) left")
                    .foregroundStyle(.secondary)
            }
            Spacer(minLength: 8)
            if let projected {
                HStack(spacing: 4) {
                    DashedTick()
                        .stroke(.secondary, style: StrokeStyle(lineWidth: 1.5, dash: [3, 2]))
                        .frame(width: 2, height: 10)
                    Text("On pace for \(DataUsagePeriod.formatGB(projected))")
                }
                .foregroundStyle(.secondary)
            }
        }
        .font(.caption)
        .monospacedDigit()
    }
}

/// A status word beside its icon: the icon wears the status color, the text stays in the text ink.
struct StatusLabelStyle: LabelStyle {
    func makeBody(configuration: Configuration) -> some View {
        HStack(spacing: 4) {
            configuration.icon
            configuration.title
                .foregroundStyle(.primary)
        }
    }
}

struct DashedTick: Shape {
    func path(in rect: CGRect) -> Path {
        var path = Path()
        path.move(to: CGPoint(x: rect.midX, y: rect.minY))
        path.addLine(to: CGPoint(x: rect.midX, y: rect.maxY))
        return path
    }
}

/// A horizontal meter: a same-ramp track, a fill, and optional reference marks.
struct MeterBar: View {
    var value: Double
    var tint: Color
    var marker: Double?
    var warning: Double?
    var height: CGFloat = 10

    var body: some View {
        GeometryReader { geo in
            let width = geo.size.width
            ZStack(alignment: .leading) {
                Capsule()
                    .fill(tint == SCRTheme.accent ? SCRTheme.track : tint.opacity(0.25))
                Capsule()
                    .fill(tint)
                    .frame(width: max(value > 0 ? height : 0, width * min(max(value, 0), 1)))
                    .animation(.easeInOut(duration: 0.5), value: value)
                if let warning, warning > 0, warning < 1 {
                    Rectangle()
                        .fill(.background)
                        .frame(width: 2, height: height)
                        .offset(x: width * warning - 1)
                }
                if let marker, marker > 0 {
                    DashedTick()
                        .stroke(.secondary, style: StrokeStyle(lineWidth: 1.5, dash: [3, 2]))
                        .frame(width: 2, height: height + 8)
                        .offset(x: min(width * marker, width - 1) - 1)
                }
            }
            .frame(height: height + 8)
        }
        .frame(height: height + 8)
    }
}

// MARK: - Stat tile

/// One headline number with its label: battery, devices, uptime.
struct StatTile: View {
    var title: LocalizedStringKey
    var value: String
    var systemImage: String
    var variableValue: Double?
    var tint: Color = SCRTheme.accent
    var detail: String?

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            Label {
                Text(title)
            } icon: {
                Image(systemName: systemImage, variableValue: variableValue)
                    .symbolRenderingMode(.hierarchical)
                    .foregroundStyle(tint)
            }
            .font(.subheadline)
            .foregroundStyle(.secondary)

            Text(value)
                .font(.title2.weight(.semibold))
                .lineLimit(1)
                .minimumScaleFactor(0.6)
                .contentTransition(.numericText())

            if let detail {
                Text(detail)
                    .font(.caption)
                    .foregroundStyle(.secondary)
                    .lineLimit(1)
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .padding(14)
        .background(.fill.quinary, in: RoundedRectangle(cornerRadius: 14, style: .continuous))
        .accessibilityElement(children: .combine)
    }
}

// MARK: - Issue banner

/// A problem the app can't solve on its own: icon, title and what to do.
struct IssueBanner: View {
    var issue: DeviceIssue
    var action: (() -> Void)?
    /// Offered when the screen is on and ADB can turn it off.
    var turnScreenOff: (() -> Void)?

    var body: some View {
        HStack(alignment: .top, spacing: 12) {
            Image(systemName: issue.symbol)
                .font(.title3)
                .foregroundStyle(SCRTheme.color(for: issue.severity))
                .frame(width: 24)
            VStack(alignment: .leading, spacing: 3) {
                Text(issue.title)
                    .font(.headline)
                Text(issue.message)
                    .font(.subheadline)
                    .foregroundStyle(.secondary)
                    .fixedSize(horizontal: false, vertical: true)
            }
            Spacer(minLength: 8)
            if let action, issue.opensSettings {
                Button("Open Settings", action: action)
                    .controlSize(.small)
            }
            if let turnScreenOff, issue == .screenInUseADB {
                Button("Turn Off Screen", action: turnScreenOff)
                    .controlSize(.small)
                    .help("Turns the SCR01's screen off over ADB, so data usage and devices update again.")
            }
        }
        .padding(14)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(
            SCRTheme.color(for: issue.severity).opacity(0.12),
            in: RoundedRectangle(cornerRadius: 14, style: .continuous)
        )
        .accessibilityElement(children: .combine)
    }
}

// MARK: - Signal bars glyph

/// Four bars for a client's Wi‑Fi signal.
struct SignalBarsGlyph: View {
    var fraction: Double?

    var body: some View {
        if let fraction {
            Image(systemName: "wifi", variableValue: fraction)
                .symbolRenderingMode(.hierarchical)
                .foregroundStyle(SCRTheme.accent)
                .accessibilityLabel(Text("Signal \(Int(fraction * 100))%"))
        } else {
            Image(systemName: "cable.connector")
                .foregroundStyle(.secondary)
                .accessibilityLabel(Text("Wired"))
        }
    }
}
