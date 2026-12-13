import SwiftTerm
import SwiftUI
#if os(macOS)
import AppKit
#else
import UIKit
#endif

/// A shell on the SCR01: the companion's terminal (any platform), or `adb shell`
/// (disk image build). Root when su works on that route.
struct TerminalScreen: View {
    @Environment(ADBMonitor.self) private var adb
    @State private var session = 0
    @State private var ended: String?
    /// The route the session started on: a change of route starts a new session,
    /// but a refresh of the same one does not.
    @State private var route: ADBMonitor.ShellRoute?

    var body: some View {
        Group {
            if let route {
                ShellView(route: route) { reason in ended = reason }
                    .id(session)
                    .overlay(alignment: .bottom) {
                        if let ended {
                            HStack {
                                Text(ended)
                                Button("Reconnect") { reconnect() }
                            }
                            .padding(10)
                            .background(.regularMaterial, in: Capsule())
                            .padding()
                        }
                    }
            } else {
                ContentUnavailableView {
                    Label("No shell", systemImage: "terminal")
                } description: {
                    Text(ADBMonitor.isSupported
                         ? "Connect ADB, or install the companion on the SCR01."
                         : "Install the companion on the SCR01, and set the admin password in Settings.")
                }
            }
        }
        #if os(macOS)
        .frame(minWidth: 560, minHeight: 360)
        #else
        .navigationBarTitleDisplayMode(.inline)
        #endif
        .navigationTitle(title)
        .onAppear { if route == nil { route = adb.shellRoute } }
        .onChange(of: adb.shellRoute) { _, new in
            if route == nil, let new { route = new }
        }
    }

    private var title: String {
        switch route {
        case .companion(_, let root)?: root ? String(localized: "SCR01 — root") : String(localized: "SCR01")
        case .adb(_, _, let root)?: root ? String(localized: "SCR01 — root over ADB") : String(localized: "SCR01 — ADB")
        case nil: String(localized: "SCR01")
        }
    }

    private func reconnect() {
        ended = nil
        route = adb.shellRoute
        session += 1
    }
}

// MARK: - The terminal view

#if os(macOS)
private typealias PlatformViewRepresentable = NSViewRepresentable
#else
private typealias PlatformViewRepresentable = UIViewRepresentable
#endif

private struct ShellView: PlatformViewRepresentable {
    let route: ADBMonitor.ShellRoute
    let onEnd: (String) -> Void

    func makeCoordinator() -> ShellCoordinator { ShellCoordinator(onEnd: onEnd) }

    #if os(macOS)
    func makeNSView(context: Context) -> TerminalView { make(context) }
    func updateNSView(_ view: TerminalView, context: Context) {}
    static func dismantleNSView(_ view: TerminalView, coordinator: ShellCoordinator) { coordinator.close() }
    #else
    func makeUIView(context: Context) -> TerminalView { make(context) }
    func updateUIView(_ view: TerminalView, context: Context) {}
    static func dismantleUIView(_ view: TerminalView, coordinator: ShellCoordinator) { coordinator.close() }
    #endif

    private func make(_ context: Context) -> TerminalView {
        let coordinator = context.coordinator
        let view: TerminalView
        switch route {
        case .companion(let login, _):
            view = TerminalView(frame: .zero)
            view.terminalDelegate = coordinator
            coordinator.open(view, login: login)
        case .adb(let executable, let serial, let root):
            #if os(macOS)
            let local = LocalProcessTerminalView(frame: .zero)
            local.processDelegate = coordinator.process
            // -t: a PTY on the SCR01, so the shell is interactive.
            local.startProcess(executable: executable, args: ["-s", serial, "shell", "-t"] + (root ? ["su"] : []))
            coordinator.local = local
            view = local
            #else
            view = TerminalView(frame: .zero)
            #endif
        }
        #if os(macOS)
        view.font = .monospacedSystemFont(ofSize: NSFont.systemFontSize, weight: .regular)
        DispatchQueue.main.async { view.window?.makeFirstResponder(view) }
        #else
        view.font = .monospacedSystemFont(ofSize: 13, weight: .regular)
        DispatchQueue.main.async { _ = view.becomeFirstResponder() }
        #endif
        return view
    }
}

@MainActor
private final class ShellCoordinator: NSObject, TerminalViewDelegate {
    private var stream: CoreStream<Scr01_V1_OpenTerminalResponse>?
    private var reader: Task<Void, Never>?
    private let onEnd: (String) -> Void
    #if os(macOS)
    var local: LocalProcessTerminalView?
    /// `adb shell`'s delegate: a separate object, as SwiftTerm's two delegate
    /// protocols have methods of the same names.
    lazy var process = ADBProcessDelegate(onEnd: onEnd)
    #endif

    init(onEnd: @escaping (String) -> Void) { self.onEnd = onEnd }

    /// The companion's terminal, through the core's companion.terminal stream.
    func open(_ view: TerminalView, login: Scr01_V1_CompanionLogin) {
        // A first size; the view reports its real one through sizeChanged.
        var request = Core.companionRequest(login)
        request.rows = 24
        request.columns = 80
        let stream = CoreStream<Scr01_V1_OpenTerminalResponse>("companion.terminal", request)
        self.stream = stream
        reader = Task { [weak view, onEnd] in
            for await event in stream.events {
                switch event {
                case .message(let output):
                    switch output.output {
                    case .data(let data):
                        view?.feed(byteArray: ArraySlice(data))
                    case .exitCode(let code):
                        onEnd(String(localized: "The shell exited (\(code))."))
                    case nil:
                        break
                    }
                case .failed(let reason):
                    onEnd(reason)
                }
            }
        }
    }

    func close() {
        reader?.cancel()
        stream?.close()
        #if os(macOS)
        if let local, local.process?.running == true { local.terminate() }
        #endif
    }

    // Keys typed into the companion's terminal.
    func send(source: TerminalView, data: ArraySlice<UInt8>) {
        var input = Scr01_V1_OpenTerminalRequest()
        input.data = Data(data)
        _ = stream?.send(input)
    }

    func sizeChanged(source: TerminalView, newCols: Int, newRows: Int) {
        var size = Scr01_V1_TerminalSize()
        size.rows = UInt32(newRows)
        size.columns = UInt32(newCols)
        var input = Scr01_V1_OpenTerminalRequest()
        input.resize = size
        _ = stream?.send(input)
    }

    func setTerminalTitle(source: TerminalView, title: String) {}
    func hostCurrentDirectoryUpdate(source: TerminalView, directory: String?) {}
    func scrolled(source: TerminalView, position: Double) {}
    func rangeChanged(source: TerminalView, startY: Int, endY: Int) {}
}

#if os(macOS)
/// `adb shell`, run locally in a PTY by SwiftTerm.
@MainActor
private final class ADBProcessDelegate: LocalProcessTerminalViewDelegate {
    private let onEnd: (String) -> Void

    init(onEnd: @escaping (String) -> Void) { self.onEnd = onEnd }

    func sizeChanged(source: LocalProcessTerminalView, newCols: Int, newRows: Int) {}
    func setTerminalTitle(source: LocalProcessTerminalView, title: String) {}
    func hostCurrentDirectoryUpdate(source: TerminalView, directory: String?) {}
    func processTerminated(source: TerminalView, exitCode: Int32?) {
        onEnd(String(localized: "The shell exited (\(exitCode.map(String.init) ?? "?"))."))
    }
}
#endif
