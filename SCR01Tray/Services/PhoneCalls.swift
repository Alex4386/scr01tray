#if os(iOS)
import AVFoundation
import CallKit
import Contacts
import PushKit
import UIKit
import UserNotifications
import os

/// The SCR01's calls as iPhone calls: CallKit rings and answers them, in the app and,
/// through VoIP pushes from the companion (CallPushRegistration), while it is closed.
/// The SCR01 has one call at a time, so there is at most one CallKit call: `current`.
///
/// CallKit owns the audio session: the app sets the category, CallKit activates it,
/// and CallAudio starts its engine only after provider(_:didActivate:).
@MainActor
final class PhoneCalls: NSObject {
    static let shared = PhoneCalls()

    /// CallKit is not allowed in mainland China: there, the in-app card and the
    /// notifications ring as before, and no VoIP pushes are asked for.
    nonisolated static var isAvailable: Bool {
        Locale.current.region?.identifier != "CN"
    }

    private enum Origin: String {
        case push, stream, outgoing
    }

    /// The CallKit call for the SCR01's call.
    private final class Record {
        let uuid: UUID
        let origin: Origin
        let incoming: Bool
        /// Call.id; empty from older companions, and for a push not opened yet.
        var callID: String
        /// Whether the caller was matched to a call on the companion (a push that did not
        /// open has none until the companion shows it).
        var adopted: Bool
        var answering = false
        var answeredHere = false
        var startedHere = false
        var connectedReported = false
        var reached = false
        var updatedNumber = false
        let reportedAt = Date()

        init(uuid: UUID, origin: Origin, incoming: Bool, callID: String, adopted: Bool) {
            self.uuid = uuid
            self.origin = origin
            self.incoming = incoming
            self.callID = callID
            self.adopted = adopted
        }

        var tag: String { callID.isEmpty ? "-" : String(callID.prefix(8)) }
    }

    private static let log = Logger(subsystem: Bundle.main.bundleIdentifier ?? "SCR01Tray", category: "callkit")
    /// Without reaching the companion for this long, a pushed call is ended.
    private static let reachDeadline: Duration = .seconds(45)
    /// A push older than this, or this far ahead (a wrong clock), is ended at once.
    private static let staleAfter: TimeInterval = 90
    private static let aheadLimit: TimeInterval = 300

    private weak var model: AppModel?
    private var adb: ADBMonitor? { model?.adb }
    private var registry: PKPushRegistry?
    private var provider: CXProvider?
    private let controller = CXCallController()
    private var current: Record? {
        didSet { publishHold() }
    }
    /// The last companion.watchCalls message: ADBMonitor shows it only after this hears it.
    private var lastCall: Scr01_V1_Call?
    private var sessionActive = false
    private var deadline: Task<Void, Never>?
    private var backgroundTask: UIBackgroundTaskIdentifier = .invalid
    /// Calls that ended here, by call id, for 10 min: a push for one of them that comes
    /// late is reported (Apple's rule) and ended at once, never rung again.
    private var endedCalls: [String: (ended: Date, answeredElsewhere: Bool)] = [:]
    /// Outgoing calls placed through CXStartCallAction, waiting for PlaceCall's answer.
    private var placeResults: [UUID: CheckedContinuation<String?, Never>] = [:]
    private var activated = false

    // MARK: Start

    /// At every launch, background (a VoIP push) included: PushKit and CallKit must be
    /// ready before the push is handed over.
    func activate(model: AppModel) {
        guard !activated else { return }
        activated = true
        self.model = model
        PasswordStore.migrateAccessibility()
        // The saved connections' passwords, when the first copy could not read them yet.
        model.connections.migratePasswordsIfNeeded()
        guard Self.isAvailable else {
            Self.log.info("callkit not available in this region")
            return
        }

        let provider = CXProvider(configuration: Self.configuration())
        provider.setDelegate(self, queue: nil)
        self.provider = provider

        let registry = PKPushRegistry(queue: .main)
        registry.delegate = self
        registry.desiredPushTypes = CallPushRegistration.isEnabledSaved ? [.voIP] : []
        self.registry = registry

        let registration = CallPushRegistration.shared
        registration.setPushesWanted = { [weak self] on in
            self?.registry?.desiredPushTypes = on ? [.voIP] : []
        }

        let adb = model.adb
        adb.callRouter = self
        adb.onCallStream = { [weak self] in self?.streamed($0) }
        adb.onCompanionReady = { login, capabilities in
            CallPushRegistration.shared.companionReady(login, capabilities)
        }
        adb.onConnectionChanged = { [weak self] in self?.connectionChanged() }
        adb.callAudio.callKitCallSession = { [weak self] in
            guard let self, self.current != nil else { return nil }
            return self.sessionActive ? .active : .waiting
        }
        adb.callAudio.onFailure = { [weak self] text in self?.callAudioFailed(text) }

        #if DEBUG
        // Debug builds: `-SimulateCallPush` hands a sealed push to the same path as
        // PushKit (the Simulator gets no VoIP pushes).
        if ProcessInfo.processInfo.arguments.contains("-SimulateCallPush") {
            Task { [weak self] in
                try? await Task.sleep(for: .seconds(3))
                self?.simulatePush()
            }
        }
        #endif
    }

    private static func configuration() -> CXProviderConfiguration {
        let configuration = CXProviderConfiguration()
        configuration.supportsVideo = false
        configuration.maximumCallGroups = 1
        configuration.maximumCallsPerCallGroup = 1
        configuration.supportedHandleTypes = [.phoneNumber, .generic]
        // The SCR01's own call log is the Calls tab; Recents would need INStartCallIntent.
        configuration.includesCallsInRecents = false
        configuration.iconTemplateImageData = iconData()
        return configuration
    }

    private static func iconData() -> Data? {
        let symbol = UIImage(
            systemName: "antenna.radiowaves.left.and.right",
            withConfiguration: UIImage.SymbolConfiguration(pointSize: 36, weight: .regular)
        )?.withTintColor(.black, renderingMode: .alwaysOriginal)
        guard let symbol else { return nil }
        let size = CGSize(width: 40, height: 40)
        let image = UIGraphicsImageRenderer(size: size).image { _ in
            let origin = CGPoint(x: (size.width - symbol.size.width) / 2, y: (size.height - symbol.size.height) / 2)
            symbol.draw(at: origin)
        }
        return image.pngData()
    }

    // MARK: VoIP push

    /// Every VoIP push reports a call before `completion`, on every path (Apple ends the
    /// app's VoIP pushes otherwise). Unreadable: "SCR01", Unknown Caller, matched to the
    /// companion's ringing call once it is reached. Stale or from the future: ended at once.
    func handleIncomingPush(sealed: String?, completion: @escaping () -> Void) {
        guard let provider else {
            completion()
            return
        }
        var push: Scr01_V1_CallPush?
        if let sealed, let key = PasswordStore.sealKey {
            push = try? Core.pushOpen(key: key, sealed: sealed)
        }
        let now = Date()
        var stale = false
        if let push {
            let sent = Date(timeIntervalSince1970: TimeInterval(push.sentMs) / 1000)
            stale = now.timeIntervalSince(sent) > Self.staleAfter || sent.timeIntervalSince(now) > Self.aheadLimit
        }
        // Unreadable while a call is shown already: not a second call.
        if push == nil, current != nil { stale = true }
        let callID = push?.callID ?? ""
        let uuid = UUID(callID: callID) ?? UUID()
        // A call that already ended here (the stream showed it while the app was open,
        // and the push came late): reported, then ended as it ended.
        pruneEndedCalls()
        var endReason = CXCallEndedReason.failed
        if !callID.isEmpty, current?.uuid != uuid, let ended = endedCalls[callID] {
            stale = true
            endReason = ended.answeredElsewhere ? .answeredElsewhere : .remoteEnded
        }
        Self.log.info("push \(callID.isEmpty ? "-" : String(callID.prefix(8)), privacy: .public) opened \(push != nil, privacy: .public) stale \(stale, privacy: .public)")

        // Already shown (the stream reported it first): reporting again is still the rule.
        let duplicate = current?.uuid == uuid
        if !duplicate, !stale, let old = current {
            end(old, reason: .remoteEnded, event: "replaced")
        }
        let update = Self.update(number: push?.number ?? "", display: push?.displayNumber ?? "", name: nil)
        if !stale, !duplicate {
            current = Record(uuid: uuid, origin: .push, incoming: true, callID: callID, adopted: push != nil)
            adb?.callAudio.callKit = sessionActive ? .active : .waiting
        }
        let done = PushCompletion(run: completion)
        // Constants for the closure: the vars above are not sent across.
        let isStale = stale
        let reason = endReason
        let opened = push
        provider.reportNewIncomingCall(with: uuid, update: update) { error in
            Task { @MainActor [weak self] in
                self?.reported(uuid, error: error, stale: isStale, endReason: reason, push: opened)
                done.run()
            }
        }
    }

    private func pruneEndedCalls() {
        let cutoff = Date().addingTimeInterval(-600)
        endedCalls = endedCalls.filter { $0.value.ended > cutoff }
    }

    /// PushKit's completion, called once on the main actor after the report.
    private struct PushCompletion: @unchecked Sendable {
        let run: () -> Void
    }

    private func reported(
        _ uuid: UUID, error: Error?, stale: Bool, endReason: CXCallEndedReason, push: Scr01_V1_CallPush?
    ) {
        if let error = error as? CXErrorCodeIncomingCallError {
            switch error.code {
            case .callUUIDAlreadyExists:
                Self.log.info("reported: already shown")
            default:
                // Do Not Disturb, the block list, or no CallKit now.
                Self.log.info("reported: refused (\(error.code.rawValue, privacy: .public))")
                if current?.uuid == uuid { forget() }
            }
            return
        }
        if let error {
            Self.log.error("reported: failed (\(String(describing: type(of: error)), privacy: .public))")
            if current?.uuid == uuid { forget() }
            return
        }
        Self.log.info("reported \(String(uuid.uuidString.prefix(8)), privacy: .public)")
        if stale {
            // Apple's rule is met; a late ring must not sound.
            provider?.reportCall(with: uuid, endedAt: Date(), reason: endReason)
            Self.log.info("end: stale push (\(endReason.rawValue, privacy: .public))")
            return
        }
        guard let record = current, record.uuid == uuid else { return }
        if let push, !push.number.isEmpty { lookUpName(push.number, display: push.displayNumber, for: record) }
        connect(record)
    }

    /// Reaches the companion for a pushed call: the app may have started for it alone.
    private func connect(_ record: Record) {
        beginBackgroundTask()
        model?.startCalls()
        deadline?.cancel()
        deadline = Task { [weak self] in
            try? await Task.sleep(for: Self.reachDeadline)
            guard !Task.isCancelled, let self, let current = self.current, current === record, !record.reached else { return }
            Self.log.info("deadline: companion not reached")
            self.end(record, reason: .failed, event: "deadline")
            self.adb?.callAudio.leave()
        }
    }

    private func lookUpName(_ number: String, display: String, for record: Record) {
        let status = CNContactStore.authorizationStatus(for: .contacts)
        // Never a Contacts prompt from a push: only when access was given before.
        guard status == .authorized || status == .limited else { return }
        Task { [weak self] in
            guard let name = await CallerNames.shared.name(for: number),
                  let self, self.current === record else { return }
            self.provider?.reportCall(with: record.uuid, updated: Self.update(number: number, display: display, name: name))
        }
    }

    private static func update(number: String, display: String, name: String?) -> CXCallUpdate {
        let update = CXCallUpdate()
        update.remoteHandle = number.isEmpty
            ? CXHandle(type: .generic, value: "SCR01")
            : CXHandle(type: .phoneNumber, value: number)
        if let name {
            update.localizedCallerName = name
        } else if !display.isEmpty {
            update.localizedCallerName = display
        } else {
            update.localizedCallerName = number.isEmpty ? String(localized: "Unknown Caller") : number
        }
        update.hasVideo = false
        update.supportsHolding = false
        update.supportsGrouping = false
        update.supportsUngrouping = false
        // The companion has no in-call DTMF.
        update.supportsDTMF = false
        return update
    }

    // MARK: Following the companion's call

    /// Every companion.watchCalls message, IDLE included, before ADBMonitor shows it.
    private func streamed(_ call: Scr01_V1_Call) {
        lastCall = call
        if let current, !current.reached {
            current.reached = true
            deadline?.cancel()
            Self.log.info("reached the companion for \(current.tag, privacy: .public)")
        }
        keepCallKitState()
        switch call.state {
        case .ringing where call.incoming:
            ringing(call)
        case .active, .preparing:
            if call.incoming {
                incomingActive(call)
            } else {
                outgoing(call)
            }
        default:
            // IDLE: the call is over.
            if let current {
                let reason: CXCallEndedReason = current.answeredHere || current.startedHere ? .remoteEnded : .unanswered
                end(current, reason: reason, event: "idle")
                adb?.callAudio.leave()
            }
        }
    }

    private func matches(_ record: Record, _ call: Scr01_V1_Call) -> Bool {
        hold(of: record).matches(call)
    }

    private func hold(of record: Record) -> CallKitHold {
        CallKitHold(callID: record.callID, incoming: record.incoming, adopted: record.adopted)
    }

    /// Copies `current` to ADBMonitor.callKitHold, where views observe it. Called when
    /// `current` or its id changes.
    private func publishHold() {
        let hold = current.map(hold(of:))
        if adb?.callKitHold != hold { adb?.callKitHold = hold }
    }

    private func ringing(_ call: Scr01_V1_Call) {
        if let current, current.incoming, !current.adopted {
            // A push that did not open: this is its call.
            current.callID = call.id
            current.adopted = true
            publishHold()
            Self.log.info("adopted \(current.tag, privacy: .public)")
            refreshCaller(call, for: current)
            return
        }
        if let current, matches(current, call) {
            if !current.updatedNumber { refreshCaller(call, for: current) }
            return
        }
        if let current { end(current, reason: .remoteEnded, event: "replaced") }
        reportFromStream(call)
    }

    private func refreshCaller(_ call: Scr01_V1_Call, for record: Record) {
        record.updatedNumber = true
        guard !call.number.isEmpty || !call.displayNumber.isEmpty else { return }
        provider?.reportCall(with: record.uuid, updated: Self.update(number: call.number, display: call.displayNumber, name: nil))
        if !call.number.isEmpty { lookUpName(call.number, display: call.displayNumber, for: record) }
    }

    /// The app runs and the companion shows a ringing call: CallKit rings for it. A push
    /// for the same call later gets callUUIDAlreadyExists, as the UUID is the call's id.
    private func reportFromStream(_ call: Scr01_V1_Call) {
        guard let provider else { return }
        let uuid = UUID(callID: call.id) ?? UUID()
        let record = Record(uuid: uuid, origin: .stream, incoming: true, callID: call.id, adopted: true)
        record.reached = true
        record.updatedNumber = true
        current = record
        adb?.callAudio.callKit = sessionActive ? .active : .waiting
        let tag = record.tag
        provider.reportNewIncomingCall(with: uuid, update: Self.update(number: call.number, display: call.displayNumber, name: nil)) { error in
            let failed = error.map { ($0 as NSError).code }
            Task { @MainActor [weak self] in
                guard let self else { return }
                let record = self.current?.uuid == uuid ? self.current : nil
                if let failed {
                    Self.log.info("reported from stream: refused (\(failed, privacy: .public))")
                    if record != nil { self.forget() }
                    return
                }
                Self.log.info("reported \(tag, privacy: .public) from stream")
                if let record, !call.number.isEmpty { self.lookUpName(call.number, display: call.displayNumber, for: record) }
            }
        }
    }

    private func incomingActive(_ call: Scr01_V1_Call) {
        guard let current, current.incoming, matches(current, call) || !current.adopted else { return }
        if !current.adopted {
            current.callID = call.id
            current.adopted = true
            publishHold()
        }
        guard !current.answeredHere, !current.answering else { return }
        // This device was picked to answer by itself, or plays the audio already: CallKit
        // takes the call, so its session carries the audio. The answer action sees the
        // call already active and does not answer again.
        if call.autoAnswerClient == ADBMonitor.clientID || adb?.callAudio.isJoined == true {
            Self.log.info("answer: auto-answered here \(current.tag, privacy: .public)")
            current.answering = true
            let uuid = current.uuid
            controller.request(CXTransaction(action: CXAnswerCallAction(call: uuid))) { error in
                guard error != nil else { return }
                Task { @MainActor [weak self] in
                    Self.log.error("answer request refused")
                    guard let self, let record = self.current, record.uuid == uuid else { return }
                    record.answering = false
                    self.end(record, reason: .failed, event: "answer refused")
                }
            }
            return
        }
        end(current, reason: .answeredElsewhere, event: "answered elsewhere")
    }

    private func outgoing(_ call: Scr01_V1_Call) {
        guard let current else { return }
        guard !current.incoming, current.startedHere else {
            // A call placed elsewhere replaced ours.
            if !matches(current, call) { end(current, reason: .remoteEnded, event: "replaced") }
            return
        }
        if current.callID.isEmpty, !call.id.isEmpty {
            current.callID = call.id
            publishHold()
        }
        guard matches(current, call) else {
            end(current, reason: .remoteEnded, event: "replaced")
            return
        }
        if call.state == .active, !current.connectedReported {
            current.connectedReported = true
            provider?.reportOutgoingCall(with: current.uuid, connectedAt: Date())
            Self.log.info("connected \(current.tag, privacy: .public)")
        }
    }

    /// Whether CallKit shows a call: the keypad's tones leave the session alone then.
    var hasCall: Bool { current != nil }

    /// The call's audio failed while CallKit shows it connected here: CallKit has no
    /// place for the reason, so a notification says it (the app may be off screen).
    private func callAudioFailed(_ text: String) {
        guard let current, current.answeredHere || current.answering || current.startedHere,
              adb?.call?.state == .active else { return }
        Self.log.error("call audio failed during \(current.tag, privacy: .public)")
        let content = UNMutableNotificationContent()
        content.title = String(localized: "No call audio")
        content.body = text
        content.threadIdentifier = "calls"
        let request = UNNotificationRequest(identifier: "call-audio-failed", content: content, trigger: nil)
        let log = Self.log
        UNUserNotificationCenter.current().add(request) { error in
            guard let error else { return }
            log.error("call audio notification failed: \(error.localizedDescription, privacy: .public)")
        }
    }

    /// CallAudio's view of the session, kept right when CallAudio left a call meanwhile.
    private func keepCallKitState() {
        guard let adb, current != nil else { return }
        if adb.callAudio.callKit == .none {
            adb.callAudio.callKit = sessionActive ? .active : .waiting
        }
    }

    private func connectionChanged() {
        Self.log.info("connection changed")
        CallPushRegistration.shared.connectionChanged()
        if let current { end(current, reason: .failed, event: "connection changed") }
        adb?.callAudio.leave()
        lastCall = nil
    }

    // MARK: Ending

    /// Ends the CallKit call from our side: CallKit sends no action for it.
    private func end(_ record: Record, reason: CXCallEndedReason, event: String) {
        Self.log.info("end \(record.tag, privacy: .public): \(event, privacy: .public) (\(reason.rawValue, privacy: .public))")
        remember(record, answeredElsewhere: reason == .answeredElsewhere)
        provider?.reportCall(with: record.uuid, endedAt: Date(), reason: reason)
        if current === record { forget() }
        placeResults.removeValue(forKey: record.uuid)?.resume(returning: nil)
    }

    /// Keeps an ended call's id, so a late push for it doesn't ring.
    private func remember(_ record: Record, answeredElsewhere: Bool) {
        guard !record.callID.isEmpty, endedCalls[record.callID] == nil else { return }
        endedCalls[record.callID] = (Date(), answeredElsewhere)
    }

    private func forget() {
        if let current { remember(current, answeredElsewhere: false) }
        current = nil
        deadline?.cancel()
        deadline = nil
        endBackgroundTask()
        // CallKit never activated the session for this call (refused under Do Not
        // Disturb, declined or answered elsewhere while ringing): drop the hold, or the
        // next in-app join waits for a didActivate that never comes. With the session
        // active, provider(_:didDeactivate:) resets it.
        if !sessionActive, adb?.callAudio.callKit == .waiting {
            adb?.callAudio.callKit = .none
        }
    }

    private func beginBackgroundTask() {
        guard backgroundTask == .invalid else { return }
        backgroundTask = UIApplication.shared.beginBackgroundTask(withName: "SCR01 call") { [weak self] in
            MainActor.assumeIsolated { self?.endBackgroundTask() }
        }
    }

    private func endBackgroundTask() {
        guard backgroundTask != .invalid else { return }
        UIApplication.shared.endBackgroundTask(backgroundTask)
        backgroundTask = .invalid
    }

    /// The app sets the category; CallKit activates the session.
    private func configureAudioSession() {
        try? AVAudioSession.sharedInstance().setCategory(.playAndRecord, mode: .voiceChat, options: [.allowBluetoothHFP])
    }

    /// Until the companion was reached for this call, or the deadline.
    private func waitUntilReached(_ record: Record) async -> Bool {
        while !record.reached, current === record {
            if Date().timeIntervalSince(record.reportedAt) > 45 { return false }
            try? await Task.sleep(for: .milliseconds(250))
        }
        return record.reached && current === record
    }

    #if DEBUG
    private func simulatePush() {
        var key = PasswordStore.sealKey
        if key == nil, let made = try? Core.pushSealKey() {
            PasswordStore.setSealKey(made)
            key = made
        }
        guard let key else { return }
        var push = Scr01_V1_CallPush()
        push.callID = (0..<16).map { _ in String(format: "%02x", UInt8.random(in: 0...255)) }.joined()
        push.number = "01012345678"
        push.displayNumber = "010-1234-5678"
        push.sinceMs = Int64(Date().timeIntervalSince1970 * 1000)
        push.sentMs = push.sinceMs
        push.callAudio = true
        let sealed = try? Core.pushSeal(key: key, call: push)
        handleIncomingPush(sealed: sealed) {}
    }
    #endif
}

// MARK: - In-app call actions

extension PhoneCalls: CallRouting {
    func holdsCall(_ call: Scr01_V1_Call) -> Bool {
        guard let current else { return false }
        return hold(of: current).holds(call)
    }

    func answer() async -> String? {
        guard let current, current.incoming, let call = adb?.call, holdsCall(call) else {
            return await adb?.answerCall() ?? String(localized: "Not signed in to the companion.")
        }
        return await request(CXAnswerCallAction(call: current.uuid))
    }

    func end() async -> String? {
        guard let current else {
            return await adb?.endCall() ?? String(localized: "Not signed in to the companion.")
        }
        return await request(CXEndCallAction(call: current.uuid))
    }

    func place(_ number: String) async -> String? {
        guard provider != nil, current == nil else {
            return await adb?.placeCall(number) ?? String(localized: "Not signed in to the companion.")
        }
        let uuid = UUID()
        let action = CXStartCallAction(call: uuid, handle: CXHandle(type: .phoneNumber, value: number))
        return await withCheckedContinuation { continuation in
            placeResults[uuid] = continuation
            controller.request(CXTransaction(action: action)) { error in
                guard let error else { return }
                Task { @MainActor [weak self] in
                    guard let self, let waiting = self.placeResults.removeValue(forKey: uuid) else { return }
                    Self.log.error("start call request refused")
                    waiting.resume(returning: (error as NSError).localizedDescription)
                }
            }
        }
    }

    func setMuted(_ muted: Bool) {
        guard let current else {
            adb?.callAudio.isMuted = muted
            return
        }
        controller.request(CXTransaction(action: CXSetMutedCallAction(call: current.uuid, muted: muted))) { error in
            guard error != nil else { return }
            Task { @MainActor [weak self] in self?.adb?.callAudio.isMuted = muted }
        }
    }

    private func request(_ action: CXCallAction) async -> String? {
        await withCheckedContinuation { continuation in
            controller.request(CXTransaction(action: action)) { error in
                continuation.resume(returning: error.map { ($0 as NSError).localizedDescription })
            }
        }
    }
}

// MARK: - PushKit

extension PhoneCalls: PKPushRegistryDelegate {
    nonisolated func pushRegistry(_ registry: PKPushRegistry, didUpdate credentials: PKPushCredentials, for type: PKPushType) {
        guard type == .voIP else { return }
        let hex = credentials.token.map { String(format: "%02x", $0) }.joined()
        MainActor.assumeIsolated {
            CallPushRegistration.shared.tokenChanged(hex)
        }
    }

    nonisolated func pushRegistry(_ registry: PKPushRegistry, didInvalidatePushTokenFor type: PKPushType) {
        guard type == .voIP else { return }
        MainActor.assumeIsolated {
            CallPushRegistration.shared.tokenInvalidated()
        }
    }

    nonisolated func pushRegistry(
        _ registry: PKPushRegistry, didReceiveIncomingPushWith payload: PKPushPayload,
        for type: PKPushType, completion: @escaping () -> Void
    ) {
        let sealed = payload.dictionaryPayload["s"] as? String
        // The registry's queue is main.
        MainActor.assumeIsolated {
            handleIncomingPush(sealed: sealed, completion: completion)
        }
    }
}

// MARK: - CallKit

extension PhoneCalls: CXProviderDelegate {
    nonisolated func providerDidReset(_ provider: CXProvider) {
        MainActor.assumeIsolated {
            Self.log.info("provider reset")
            forget()
            sessionActive = false
            adb?.callAudio.leave()
            for waiting in placeResults.values { waiting.resume(returning: nil) }
            placeResults = [:]
        }
    }

    nonisolated func provider(_ provider: CXProvider, perform action: CXAnswerCallAction) {
        MainActor.assumeIsolated { performAnswer(action) }
    }

    nonisolated func provider(_ provider: CXProvider, perform action: CXEndCallAction) {
        MainActor.assumeIsolated { performEnd(action) }
    }

    nonisolated func provider(_ provider: CXProvider, perform action: CXSetMutedCallAction) {
        MainActor.assumeIsolated {
            adb?.callAudio.isMuted = action.isMuted
            action.fulfill()
        }
    }

    nonisolated func provider(_ provider: CXProvider, perform action: CXStartCallAction) {
        MainActor.assumeIsolated { performStart(action) }
    }

    nonisolated func provider(_ provider: CXProvider, timedOutPerforming action: CXAction) {
        MainActor.assumeIsolated {
            Self.log.error("action timed out: \(String(describing: type(of: action)), privacy: .public)")
            if action is CXAnswerCallAction, let current { end(current, reason: .failed, event: "answer timed out") }
        }
    }

    nonisolated func provider(_ provider: CXProvider, didActivate audioSession: AVAudioSession) {
        MainActor.assumeIsolated {
            Self.log.info("activate (call \(self.current?.tag ?? "-", privacy: .public), answered here \(self.current?.answeredHere == true, privacy: .public))")
            sessionActive = true
            adb?.callAudio.callKitActivated()
            // Answered here, and its audio failed or never joined: join on this session.
            if let current, current.answeredHere, current.incoming {
                adb?.rejoinCallAudioAfterActivation()
            }
        }
    }

    nonisolated func provider(_ provider: CXProvider, didDeactivate audioSession: AVAudioSession) {
        MainActor.assumeIsolated {
            Self.log.info("deactivate")
            sessionActive = false
            adb?.callAudio.callKitDeactivated()
        }
    }

    private func performAnswer(_ action: CXAnswerCallAction) {
        guard let record = current, record.uuid == action.callUUID, let adb else {
            action.fail()
            return
        }
        Self.log.info("answer \(record.tag, privacy: .public)")
        record.answering = true
        configureAudioSession()
        adb.callAudio.callKit = sessionActive ? .active : .waiting
        Task { [weak self] in
            guard let self else { return }
            guard await self.waitUntilReached(record) else {
                Self.log.error("answer: companion not reached")
                action.fail()
                record.answering = false
                if self.current === record { self.end(record, reason: .failed, event: "answer unreached") }
                return
            }
            // Answered by the companion already (auto-answer picked this device).
            if let call = self.lastCall, call.state == .active, call.incoming, self.matches(record, call) {
                Self.log.info("answer: already active, joining audio (joined \(adb.callAudio.isJoined, privacy: .public))")
                self.keepCallKitState()
                adb.joinAnsweredCallAudio(call)
                record.answeredHere = true
                record.answering = false
                action.fulfill()
                return
            }
            // A leave() meanwhile (auto-answer giving up) reset CallAudio's view.
            self.keepCallKitState()
            if let error = await adb.answerCall() {
                Self.log.error("answer failed: \(CallLogText.scrub(error), privacy: .public)")
                record.answering = false
                action.fail()
                if self.current === record { self.end(record, reason: .failed, event: "answer failed") }
                return
            }
            record.answeredHere = true
            record.answering = false
            action.fulfill()
            Self.log.info("answered \(record.tag, privacy: .public)")
        }
    }

    private func performEnd(_ action: CXEndCallAction) {
        // At once: the system's call screen must not wait on the network.
        action.fulfill()
        let record = current
        Self.log.info("end action \(record?.tag ?? "-", privacy: .public)")
        if let record, current === record { forget() }
        placeResults.removeValue(forKey: action.callUUID)?.resume(returning: nil)
        guard let adb else { return }
        let ending = UIApplication.shared.beginBackgroundTask(withName: "SCR01 end call", expirationHandler: nil)
        Task {
            defer { UIApplication.shared.endBackgroundTask(ending) }
            for attempt in 0..<3 {
                // Nothing rings or is connected any more: done.
                if let lastCall, record?.reached == true, lastCall.state == .idle { break }
                guard let error = await adb.endCall() else { break }
                Self.log.error("end failed (attempt \(attempt + 1, privacy: .public)): \(CallLogText.scrub(error), privacy: .public)")
                try? await Task.sleep(for: .seconds(1))
            }
            if adb.callAudio.state != .idle { adb.callAudio.leave() }
        }
    }

    private func performStart(_ action: CXStartCallAction) {
        guard let provider, let adb else {
            action.fail()
            placeResults.removeValue(forKey: action.callUUID)?.resume(returning: String(localized: "Not signed in to the companion."))
            return
        }
        let number = action.handle.value
        let record = Record(uuid: action.callUUID, origin: .outgoing, incoming: false, callID: "", adopted: true)
        record.startedHere = true
        record.reached = true
        current = record
        configureAudioSession()
        provider.reportOutgoingCall(with: record.uuid, startedConnectingAt: nil)
        action.fulfill()
        Self.log.info("start call")
        Task { [weak self] in
            let error = await adb.placeCall(number)
            guard let self else { return }
            self.placeResults.removeValue(forKey: record.uuid)?.resume(returning: error)
            if let error {
                Self.log.error("place failed: \(CallLogText.scrub(error), privacy: .public)")
                if self.current === record { self.end(record, reason: .failed, event: "place failed") }
            }
        }
    }
}

extension UUID {
    /// The CallKit UUID of a call: its id is 16 random bytes in hex. Nil for anything else.
    init?(callID: String) {
        guard callID.count == 32 else { return nil }
        var bytes = [UInt8]()
        bytes.reserveCapacity(16)
        var index = callID.startIndex
        while index < callID.endIndex {
            let next = callID.index(index, offsetBy: 2)
            guard let byte = UInt8(callID[index..<next], radix: 16) else { return nil }
            bytes.append(byte)
            index = next
        }
        self.init(uuid: (
            bytes[0], bytes[1], bytes[2], bytes[3], bytes[4], bytes[5], bytes[6], bytes[7],
            bytes[8], bytes[9], bytes[10], bytes[11], bytes[12], bytes[13], bytes[14], bytes[15]
        ))
    }
}
#endif
