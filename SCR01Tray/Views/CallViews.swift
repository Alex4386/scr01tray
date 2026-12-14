import Contacts
import SwiftUI

/// The SCR01's call as a card: who, how long, Answer and Decline (ringing), Cancel
/// (waiting for LTE) or End (connected), and the call's audio on this device when the
/// companion carries it.
/// The Mac shows it as a banner at the top of the screen, as it does an iPhone's call;
/// iOS shows it over the dashboard.
struct CallCard: View {
    @Environment(ADBMonitor.self) private var adb
    let call: Scr01_V1_Call
    /// Hides the card without touching the call.
    var onHide: (() -> Void)?
    /// Return answers and Escape declines while the card's window is key (the Mac's banner).
    var keyboardShortcuts = false

    @State private var name: String?
    @State private var isEnding = false
    @State private var isAnswering = false
    @State private var error: String?

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            row
            if call.state == .active, adb.canUseCallAudio {
                InCallControls()
            }
        }
        .padding(12)
        .task(id: call.number) { name = await CallerNames.shared.name(for: call.number) }
    }

    private var row: some View {
        HStack(spacing: 12) {
            CallerAvatar(name: name)
            VStack(alignment: .leading, spacing: 2) {
                Text(name ?? number)
                    .font(.headline)
                    .lineLimit(1)
                subtitle
                    .font(.subheadline)
                    .foregroundStyle(.secondary)
                    .lineLimit(1)
                if call.state == .ringing {
                    ringingNote
                        .font(.caption)
                        .foregroundStyle(.secondary)
                        .lineLimit(2)
                }
                if let error {
                    Text(error)
                        .font(.caption)
                        .foregroundStyle(SCRTheme.critical)
                        .lineLimit(2)
                }
            }
            Spacer(minLength: 8)
            if let onHide {
                Button(action: onHide) {
                    Image(systemName: "xmark")
                        .font(.system(size: 13, weight: .semibold))
                        .frame(width: 32, height: 32)
                        .background(.quaternary, in: Circle())
                }
                .buttonStyle(.plain)
                .help("Hide")
                .accessibilityLabel("Hide")
            }
            if call.state == .ringing, adb.canAnswerWithAudio(call), !heldByCallKit {
                Button(action: answer) {
                    Image(systemName: "phone.fill")
                        .font(.system(size: 17, weight: .semibold))
                        .foregroundStyle(.white)
                        .frame(width: 44, height: 44)
                        .background(Color.green, in: Circle())
                }
                .buttonStyle(.plain)
                .disabled(isAnswering || isEnding)
                .help("Answer")
                .accessibilityLabel("Answer")
                .keyboardShortcut(keyboardShortcuts ? .defaultAction : nil)
            }
            if !heldByCallKit {
                endButton
            }
        }
    }

    /// iOS: CallKit shows this call with its own Answer and Decline.
    private var heldByCallKit: Bool {
        call.state == .ringing && adb.callKitHold?.holds(call) == true
    }

    private var endButton: some View {
        Button(action: end) {
            Image(systemName: "phone.down.fill")
                .font(.system(size: 17, weight: .semibold))
                .foregroundStyle(.white)
                .frame(width: 44, height: 44)
                .background(Color.red, in: Circle())
        }
        .buttonStyle(.plain)
        .disabled(isEnding)
        .help(endLabel)
        .accessibilityLabel(endLabel)
        .keyboardShortcut(keyboardShortcuts && call.state == .ringing ? .cancelAction : nil)
    }

    private var endLabel: LocalizedStringKey {
        switch call.state {
        case .ringing: "Decline"
        case .preparing: "Cancel"
        default: "End Call"
        }
    }

    /// Under a ringing call: when it will be answered by itself, or why answering here
    /// brings no audio.
    @ViewBuilder
    private var ringingNote: some View {
        if call.autoAnswerAtMs > 0 {
            let at = Date(timeIntervalSince1970: TimeInterval(call.autoAnswerAtMs) / 1000)
            TimelineView(.periodic(from: .now, by: 1)) { context in
                let seconds = max(0, Int(at.timeIntervalSince(context.date).rounded(.up)))
                Group {
                    if seconds > 0 {
                        Text("Answering automatically in \(seconds) s")
                    } else {
                        Text("Answering automatically…")
                    }
                }
                .monospacedDigit()
            }
        } else if adb.canUseCallAudio, !adb.carriesAudio(call) {
            Text("No audio here for this call")
        }
    }

    private var number: String {
        if !call.displayNumber.isEmpty { return call.displayNumber }
        if !call.number.isEmpty { return call.number }
        return String(localized: "Unknown Caller")
    }

    @ViewBuilder
    private var subtitle: some View {
        switch call.state {
        case .ringing:
            Text("SCR01 · Incoming Call")
        case .preparing:
            HStack(spacing: 6) {
                ProgressView().controlSize(.small)
                Text("Switching to LTE…")
            }
        default:
            let since = Date(timeIntervalSince1970: TimeInterval(call.sinceMs) / 1000)
            TimelineView(.periodic(from: .now, by: 1)) { context in
                let seconds = max(0, Int(context.date.timeIntervalSince(since)))
                Text("SCR01 · \(Duration.seconds(seconds).formatted(.time(pattern: seconds >= 3600 ? .hourMinuteSecond : .minuteSecond)))")
                    .monospacedDigit()
            }
        }
    }

    private func end() {
        isEnding = true
        error = nil
        Task {
            error = await adb.requestEnd()
            isEnding = false
        }
    }

    private func answer() {
        isAnswering = true
        error = nil
        Task {
            error = await adb.requestAnswer()
            isAnswering = false
        }
    }
}

/// A circle with the caller's initials, or a person when there is no name.
private struct CallerAvatar: View {
    let name: String?

    var body: some View {
        ZStack {
            Circle().fill(LinearGradient(colors: [.gray.opacity(0.55), .gray.opacity(0.85)], startPoint: .top, endPoint: .bottom))
            if let initials {
                Text(initials)
                    .font(.system(size: 17, weight: .semibold, design: .rounded))
                    .foregroundStyle(.white)
            } else {
                Image(systemName: "person.fill")
                    .font(.system(size: 20))
                    .foregroundStyle(.white)
            }
        }
        .frame(width: 44, height: 44)
        .accessibilityHidden(true)
    }

    private var initials: String? {
        guard let name else { return nil }
        let letters = name.split(separator: " ").prefix(2).compactMap(\.first)
        return letters.isEmpty ? nil : String(letters).uppercased()
    }
}

/// Names for numbers from this device's Contacts, asked once and kept per number.
@MainActor
final class CallerNames {
    static let shared = CallerNames()
    private var names: [String: String?] = [:]

    func name(for number: String) async -> String? {
        guard !number.isEmpty else { return nil }
        if let known = names[number] { return known }
        let store = CNContactStore()
        switch CNContactStore.authorizationStatus(for: .contacts) {
        case .notDetermined:
            guard (try? await store.requestAccess(for: .contacts)) == true else { return nil }
        case .denied, .restricted:
            return nil
        default:
            break
        }
        let found = await Task.detached {
            let predicate = CNContact.predicateForContacts(matching: CNPhoneNumber(stringValue: number))
            let keys = [CNContactFormatter.descriptorForRequiredKeys(for: .fullName)]
            let contact = try? store.unifiedContacts(matching: predicate, keysToFetch: keys).first
            return contact.flatMap { CNContactFormatter.string(from: $0, style: .fullName) }
        }.value
        names[number] = found
        return found
    }
}

/// The Mac's Call window: recents beside the keypad.
struct DialView: View {
    var body: some View {
        CallsView(layout: .split)
            #if os(macOS)
            .frame(width: 640, height: 560)
            #endif
    }
}

/// Calling from the SCR01, laid out like the Phone app: recent calls, and a keypad.
/// Split puts them side by side (the Mac's Call window, the Calls tab on the Mac and
/// iPad); stacked is the iPhone's list of recents with the keypad as a sheet.
struct CallsView: View {
    enum Layout { case split, stacked }

    @Environment(ADBMonitor.self) private var adb
    var layout: Layout
    @State private var number = ""
    @State private var isDialing = false
    @State private var error: String?
    @State private var showsKeypad = false

    var body: some View {
        Group {
            switch layout {
            case .split:
                // Side by side while both fit; a narrower window (the sidebar open on a
                // small screen) gets the recents with the keypad behind a button, as on
                // the iPhone, never a layout wider than the window.
                ViewThatFits(in: .horizontal) {
                    HStack(spacing: 0) {
                        RecentCallsList(number: $number, call: call)
                            .frame(minWidth: 220, maxWidth: .infinity)
                        Divider()
                        keypadOrCall
                            .frame(width: Self.keypadWidth)
                    }
                    .frame(minWidth: 220 + Self.keypadWidth)
                    stacked
                }
            case .stacked:
                stacked
            }
        }
        .task { await adb.loadRecentCalls() }
    }

    /// The keypad's column: three 72 pt keys, the gaps between them, and its margins.
    private static let keypadWidth: CGFloat = 340

    private var stacked: some View {
        RecentCallsList(number: $number, call: call)
            .toolbar {
                ToolbarItem(placement: .primaryAction) {
                    Button {
                        showsKeypad = true
                    } label: {
                        Label("Keypad", systemImage: "circle.grid.3x3.fill")
                    }
                }
            }
            .sheet(isPresented: $showsKeypad) {
                NavigationStack {
                    keypadOrCall
                        .navigationTitle("Keypad")
                        #if os(iOS)
                        .navigationBarTitleDisplayMode(.inline)
                        #endif
                        .toolbar {
                            ToolbarItem(placement: .cancellationAction) {
                                Button("Done") { showsKeypad = false }
                            }
                        }
                }
                #if os(macOS)
                .frame(width: 360, height: 600)
                #endif
                // The whole keypad: number, twelve keys and the call button do not fit
                // a half-height sheet.
                .presentationDetents([.large])
            }
    }

    /// The keypad, or while a call is active, the call and its audio controls: keys
    /// would not reach the call, as there is no in-call DTMF.
    @ViewBuilder
    private var keypadOrCall: some View {
        if let active = adb.call, active.state == .active || active.state == .preparing {
            VStack {
                CallCard(call: active)
                    .background(.quaternary.opacity(0.5), in: RoundedRectangle(cornerRadius: 20, style: .continuous))
                Spacer(minLength: 0)
            }
            .padding(20)
        } else {
            keypadColumn
        }
    }

    private var keypadColumn: some View {
        VStack(spacing: 16) {
            NumberField(number: $number, onCall: { call(number) })
                .padding(.top, 20)
                .frame(maxWidth: 320)
            #if os(iOS)
            // As in Phone: the number at the top, the keys and the call button low,
            // where the thumb is.
            Spacer(minLength: 8)
            #endif
            Keypad(number: $number)
            Button { call(number) } label: {
                Image(systemName: "phone.fill")
                    .font(.system(size: 28, weight: .semibold))
                    .foregroundStyle(.white)
                    .frame(width: 72, height: 72)
                    .background(Color.green, in: Circle())
            }
            .buttonStyle(.plain)
            .disabled(number.isEmpty || isDialing || !adb.canCall)
            .accessibilityLabel("Call")
            Group {
                if isDialing {
                    HStack(spacing: 6) {
                        ProgressView().controlSize(.small)
                        Text("Calling from the SCR01…")
                    }
                    .foregroundStyle(.secondary)
                } else if let error {
                    Text(error)
                        .foregroundStyle(SCRTheme.critical)
                        .fixedSize(horizontal: false, vertical: true)
                        .textSelection(.enabled)
                } else if !adb.canCall {
                    Text("Calls need the companion, signed in, with its phone permissions.")
                        .foregroundStyle(.secondary)
                } else {
                    Text(" ")
                }
            }
            .font(.caption)
            .multilineTextAlignment(.center)
            .frame(maxWidth: 300)
            #if os(macOS)
            Spacer(minLength: 0)
            #endif
        }
        .padding(.horizontal, 20)
        .padding(.bottom, 16)
        .frame(maxWidth: .infinity)
    }

    private func call(_ number: String) {
        guard !number.isEmpty, adb.canCall, !isDialing else { return }
        isDialing = true
        error = nil
        Task {
            error = await adb.requestCall(number)
            isDialing = false
            if error == nil {
                self.number = ""
                showsKeypad = false
            }
        }
    }
}

/// The number being dialed, large, with a delete key: a tap deletes the last digit,
/// holding it clears the number. On the Mac the keyboard types into it too.
private struct NumberField: View {
    @Binding var number: String
    let onCall: () -> Void

    var body: some View {
        HStack(spacing: 8) {
            Color.clear.frame(width: 32, height: 32)
            Text(number.isEmpty ? " " : number)
                .font(.system(size: 32, weight: .light, design: .rounded))
                .lineLimit(1)
                .minimumScaleFactor(0.5)
                .frame(maxWidth: .infinity)
                .textSelection(.enabled)
            Image(systemName: "delete.backward.fill")
                .font(.system(size: 20))
                .foregroundStyle(.secondary)
                .frame(width: 32, height: 32)
                .contentShape(Rectangle())
                .onTapGesture {
                    if !number.isEmpty { number.removeLast() }
                }
                .onLongPressGesture(minimumDuration: 0.6) { number = "" }
                .opacity(number.isEmpty ? 0 : 1)
                .allowsHitTesting(!number.isEmpty)
                .help("Delete; hold to clear")
                .accessibilityElement()
                .accessibilityLabel("Delete")
                .accessibilityAddTraits(.isButton)
                .accessibilityAction {
                    if !number.isEmpty { number.removeLast() }
                }
        }
        .frame(height: 44)
        #if os(macOS)
        .background(DialKeyboard(number: $number, onCall: onCall))
        // Edit › Paste, and ⌘V wherever the key monitor did not take it.
        .onPasteCommand(of: [.plainText]) { providers in
            for provider in providers {
                _ = provider.loadObject(ofClass: NSString.self) { text, _ in
                    guard let text = text as? String else { return }
                    let digits = text.filter { "0123456789*#+".contains($0) }
                    Task { @MainActor in number += digits }
                }
            }
        }
        #endif
    }
}

#if os(macOS)
/// The keyboard on the Call window, whatever has focus in it: digits, * # +, Delete
/// (with ⌘ to clear), Return to call, ⌘V to paste a number. Only while its window is key.
private struct DialKeyboard: NSViewRepresentable {
    @Binding var number: String
    let onCall: () -> Void

    func makeNSView(context: Context) -> NSView {
        let view = NSView()
        context.coordinator.view = view
        context.coordinator.monitor = NSEvent.addLocalMonitorForEvents(matching: .keyDown) { [weak coordinator = context.coordinator] event in
            guard let coordinator, let window = coordinator.view?.window, event.window === window, window.isKeyWindow else {
                return event
            }
            return MainActor.assumeIsolated { coordinator.handle(event) } ? nil : event
        }
        return view
    }

    func updateNSView(_ view: NSView, context: Context) {
        context.coordinator.parent = self
    }

    static func dismantleNSView(_ view: NSView, coordinator: Coordinator) {
        if let monitor = coordinator.monitor { NSEvent.removeMonitor(monitor) }
    }

    func makeCoordinator() -> Coordinator { Coordinator(parent: self) }

    @MainActor
    final class Coordinator {
        var parent: DialKeyboard
        weak var view: NSView?
        var monitor: Any?

        init(parent: DialKeyboard) {
            self.parent = parent
        }

        /// True when the key was the keypad's.
        func handle(_ event: NSEvent) -> Bool {
            let flags = event.modifierFlags.intersection([.command, .control, .option])
            switch event.keyCode {
            case 51, 117: // Delete, Forward Delete
                if flags == .command {
                    parent.number = ""
                } else if flags.isEmpty, !parent.number.isEmpty {
                    parent.number.removeLast()
                }
                return flags.isEmpty || flags == .command
            case 36, 76: // Return, Enter
                guard flags.isEmpty else { return false }
                parent.onCall()
                return true
            default:
                break
            }
            // ⌘V by key position too: a Cyrillic or Greek layout's letter is not "v".
            if flags == .command, event.charactersIgnoringModifiers == "v" || event.keyCode == 9 {
                let pasted = NSPasteboard.general.string(forType: .string) ?? ""
                let digits = pasted.filter { "0123456789*#+".contains($0) }
                guard !digits.isEmpty else { return false }
                parent.number += digits
                return true
            }
            // Option may be how a layout types # * or + (⌥3 is # on a British keyboard):
            // the character it gives is what counts.
            guard flags.subtracting(.option).isEmpty, let characters = event.characters, characters.count == 1,
                  let key = characters.first, "0123456789*#+".contains(key) else { return false }
            parent.number.append(key)
            DTMFTones.shared.play(key)
            return true
        }
    }
}
#endif

/// The phone keypad: round keys with their letters and tones; hold 0 for +.
private struct Keypad: View {
    @Binding var number: String

    private static let keys: [(String, String)] = [
        ("1", ""), ("2", "ABC"), ("3", "DEF"),
        ("4", "GHI"), ("5", "JKL"), ("6", "MNO"),
        ("7", "PQRS"), ("8", "TUV"), ("9", "WXYZ"),
        ("*", ""), ("0", "+"), ("#", ""),
    ]

    var body: some View {
        Grid(horizontalSpacing: 18, verticalSpacing: 14) {
            ForEach(0..<4, id: \.self) { row in
                GridRow {
                    ForEach(0..<3, id: \.self) { column in
                        let key = Self.keys[row * 3 + column]
                        KeypadKey(digit: key.0, letters: key.1, onTap: {
                            number += key.0
                            DTMFTones.shared.play(Character(key.0))
                        }, onHold: key.0 == "0" ? {
                            number += "+"
                            DTMFTones.shared.play("+")
                        } : nil)
                    }
                }
            }
        }
    }
}

private struct KeypadKey: View {
    let digit: String
    let letters: String
    let onTap: () -> Void
    /// What holding the key does instead (0 gives +); nil when holding is a press.
    let onHold: (() -> Void)?

    @State private var isPressed = false
    @State private var hold: Task<Void, Never>?
    @State private var held = false

    var body: some View {
        VStack(spacing: 0) {
            Text(digit)
                .font(.system(size: digit == "*" ? 36 : 32, weight: .regular, design: .default))
            Text(letters.isEmpty ? " " : letters)
                .font(.system(size: 10, weight: .bold))
                .tracking(2)
                .opacity(letters.isEmpty ? 0 : 1)
        }
        .frame(width: 72, height: 72)
        .background(Circle().fill(isPressed ? AnyShapeStyle(.tertiary) : AnyShapeStyle(.quaternary)))
        .contentShape(Circle())
        // On touch-down, as a phone keypad: the digit and its tone at once, unless the
        // key has a hold action, which waits to see which it is.
        .gesture(
            DragGesture(minimumDistance: 0)
                .onChanged { _ in
                    guard !isPressed else { return }
                    isPressed = true
                    held = false
                    guard let onHold else {
                        onTap()
                        return
                    }
                    hold = Task {
                        try? await Task.sleep(for: .milliseconds(500))
                        guard !Task.isCancelled else { return }
                        held = true
                        onHold()
                    }
                }
                .onEnded { _ in
                    isPressed = false
                    hold?.cancel()
                    if onHold != nil, !held { onTap() }
                }
        )
        .accessibilityElement(children: .ignore)
        .accessibilityLabel(digit)
        .accessibilityAddTraits(.isButton)
        .accessibilityAction { onTap() }
    }
}

/// The SCR01's recent calls: who, which way, when. Clicking one puts its number on the
/// keypad; double-clicking (or the phone button) calls it back.
private struct RecentCallsList: View {
    @Environment(ADBMonitor.self) private var adb
    @Binding var number: String
    let call: (String) -> Void

    var body: some View {
        List {
            ForEach(adb.recentCalls, id: \.id) { entry in
                RecentCallRow(entry: entry)
                    .contentShape(Rectangle())
                    #if os(macOS)
                    // Beside the keypad: a click puts the number there, a double-click calls.
                    .onTapGesture(count: 2) { call(entry.number) }
                    .onTapGesture { number = entry.number }
                    #else
                    // Its own screen, as in Phone: a tap calls back.
                    .onTapGesture { call(entry.number) }
                    #endif
                    .contextMenu {
                        Button("Call") { call(entry.number) }
                        Button("Copy Number") { copy(entry.number) }
                    }
            }
        }
        .overlay {
            if adb.recentCalls.isEmpty {
                ContentUnavailableView {
                    Label("No Recent Calls", systemImage: "phone")
                } description: {
                    if let error = adb.recentCallsError { Text(error) }
                }
            }
        }
        #if os(macOS)
        // The window's own background, as the keypad beside it: not a second sidebar.
        .listStyle(.inset)
        .scrollContentBackground(.hidden)
        .safeAreaInset(edge: .top) {
            Text("Recents")
                .font(.title2.bold())
                .frame(maxWidth: .infinity, alignment: .leading)
                .padding(.horizontal, 20)
                .padding(.top, 14)
        }
        #endif
        .refreshable { await adb.loadRecentCalls() }
    }

    private func copy(_ text: String) {
        #if os(macOS)
        NSPasteboard.general.clearContents()
        NSPasteboard.general.setString(text, forType: .string)
        #else
        UIPasteboard.general.string = text
        #endif
    }
}

private struct RecentCallRow: View {
    let entry: Scr01_V1_CallLogEntry
    @State private var name: String?

    var body: some View {
        HStack(spacing: 12) {
            CallerAvatar(name: name)
            VStack(alignment: .leading, spacing: 2) {
                Text(name ?? displayNumber)
                    .font(.body.weight(.semibold))
                    .foregroundStyle(entry.kind == .missed || entry.kind == .rejected ? SCRTheme.critical : .primary)
                    .lineLimit(1)
                Label(kindLabel, systemImage: entry.kind == .outgoing ? "arrow.up.right" : "arrow.down.left")
                    .font(.subheadline)
                    .foregroundStyle(.secondary)
                    .labelStyle(.titleAndIcon)
            }
            Spacer(minLength: 4)
            Text(Date(timeIntervalSince1970: TimeInterval(entry.dateMs) / 1000), format: .relative(presentation: .named))
                .font(.caption)
                .foregroundStyle(.secondary)
        }
        .padding(.vertical, 4)
        .task(id: entry.number) { name = await CallerNames.shared.name(for: entry.number) }
    }

    private var displayNumber: String {
        if !entry.displayNumber.isEmpty { return entry.displayNumber }
        return entry.number.isEmpty ? String(localized: "Unknown") : entry.number
    }

    private var kindLabel: String {
        switch entry.kind {
        case .outgoing: String(localized: "Outgoing")
        case .missed: String(localized: "Missed")
        case .rejected: String(localized: "Declined")
        case .blocked: String(localized: "Blocked")
        default: String(localized: "Incoming")
        }
    }
}
