import Foundation
import Observation
import Security

/// Settings › Companion › SIP: the companion's SIP service, loaded and saved through
/// `companion.sip` / `companion.setSip`, refreshed every 5 s while the section is shown.
/// The checks (ports, password length, allowed sources, codecs) are the companion's: a
/// refused change comes back as `error`.
@MainActor
@Observable
final class SIPSettingsModel {
    private(set) var state: Scr01_V1_SipState?
    private(set) var isSaving = false
    var error: String?

    /// What is being typed; each group keeps its text until saved, unless the
    /// companion's settings change under it and nothing was typed.
    var account = SIPAccountDraft()
    var trunk = SIPTrunkDraft()
    var ports = SIPPortsDraft()

    private var login: Scr01_V1_CompanionLogin?

    var settings: Scr01_V1_SipSettings { state?.settings ?? .init() }

    /// The codecs in the order SIP offers and accepts them.
    var codecOrder: [Scr01_V1_SipCodec] {
        SIPCodecs.effectiveOrder(saved: settings.codecOrder, defaults: SIPCodecs.defaultOrder)
    }

    /// Loads, then follows the companion every 5 s until cancelled (the section goes away).
    func follow(_ login: Scr01_V1_CompanionLogin?) async {
        guard let login else {
            self.login = nil
            state = nil
            return
        }
        if login != self.login {
            self.login = login
            state = nil
        }
        while !Task.isCancelled {
            await refresh()
            try? await Task.sleep(for: .seconds(5))
        }
    }

    func refresh() async {
        guard let login else { return }
        guard let fresh = try? await Core.companionSip(login), login == self.login else { return }
        take(fresh)
    }

    /// Changes the settings on the companion; true when saved.
    @discardableResult
    func save(_ change: (inout Scr01_V1_SipSettings) -> Void) async -> Bool {
        guard let login else {
            error = String(localized: "Not signed in to the companion.")
            return false
        }
        // Passwords come back empty, and an empty password keeps the one set.
        var next = settings
        next.password = ""
        next.trunkConfig.password = ""
        change(&next)
        isSaving = true
        error = nil
        defer { isSaving = false }
        do {
            let saved = try await Core.companionSetSip(login, next)
            guard login == self.login else { return false }
            take(saved)
            return true
        } catch {
            self.error = ADBMonitor.message(error)
            await refresh()
            return false
        }
    }

    /// Turns SIP on or off. On: softphones register here unless a PBX is set up, and a
    /// registrar without a password gets a generated one, shown in the Account section.
    func setEnabled(_ on: Bool) async {
        guard on else {
            await save { $0.enabled = false }
            return
        }
        var generated: String?
        let registrar = settings.registrar || !settings.trunk
        if registrar, !settings.passwordSet, account.password.isEmpty {
            generated = SIPPassword.generate()
        }
        let username = account.username.trimmingCharacters(in: .whitespaces)
        let password = generated ?? account.password
        let saved = await save {
            $0.enabled = true
            $0.registrar = registrar
            if $0.username.isEmpty { $0.username = username.isEmpty ? SIPAccountDraft.defaultUsername : username }
            $0.password = password
        }
        if saved, let generated {
            // Kept on screen so it can go into the softphone; never stored here.
            account.password = generated
            account.generatedPassword = generated
            account.revealsPassword = true
        }
    }

    func saveAccount() async {
        let draft = account
        let saved = await save {
            $0.username = draft.username.trimmingCharacters(in: .whitespaces)
            $0.password = draft.password
        }
        guard saved else { return }
        let generated = account.generatedPassword
        account = SIPAccountDraft(settings)
        // A rename re-sends the generated password: still worth showing.
        if let generated, draft.password == generated {
            account.password = generated
            account.generatedPassword = generated
            account.revealsPassword = draft.revealsPassword
        }
    }

    func saveTrunk() async {
        let draft = trunk
        let saved = await save { draft.apply(to: &$0.trunkConfig) }
        if saved { trunk = SIPTrunkDraft(settings.trunkConfig) }
    }

    func savePorts() async {
        guard let parsed = ports.parsed() else {
            error = String(localized: "Ports are numbers from 1024 to 65535, or empty for the default.")
            return
        }
        let saved = await save {
            $0.port = parsed.port
            $0.rtpPortMin = parsed.rtpMin
            $0.rtpPortMax = parsed.rtpMax
        }
        if saved { ports = SIPPortsDraft(settings) }
    }

    func setCodecOrder(_ order: [Scr01_V1_SipCodec]) async {
        await save { $0.codecOrder = order == SIPCodecs.defaultOrder ? [] : order }
    }

    func moveCodec(at index: Int, by offset: Int) async {
        await setCodecOrder(SIPCodecs.moved(codecOrder, from: index, by: offset))
    }

    func addAllowedSource(_ text: String) async -> Bool {
        guard let sources = SIPSources.adding(text, to: settings.allowedSources) else { return false }
        return await save { $0.allowedSources = sources }
    }

    func removeAllowedSource(_ source: String) async {
        await save { $0.allowedSources.removeAll { $0 == source } }
    }

    func removeRegistration(_ id: String) async {
        guard let login else { return }
        error = nil
        do {
            try await Core.companionRemoveSipRegistration(login, id: id)
        } catch {
            self.error = ADBMonitor.message(error)
        }
        await refresh()
    }

    /// Takes a state from the companion; drafts nobody typed into follow it.
    private func take(_ fresh: Scr01_V1_SipState) {
        let old = state?.settings ?? .init()
        state = fresh
        let new = fresh.settings
        if account.isUnchanged(from: old) { account = SIPAccountDraft(new) }
        if trunk == SIPTrunkDraft(old.trunkConfig) { trunk = SIPTrunkDraft(new.trunkConfig) }
        if ports == SIPPortsDraft(old) { ports = SIPPortsDraft(new) }
    }
}

// MARK: Drafts

struct SIPAccountDraft: Equatable {
    static let defaultUsername = "scr01"

    var username = ""
    var password = ""
    var revealsPassword = false
    /// The password generated and saved when SIP was turned on, kept on screen so it can
    /// go into a softphone. Never stored on this device.
    var generatedPassword: String?

    init() {}

    init(_ settings: Scr01_V1_SipSettings) {
        username = settings.username
    }

    private var trimmedUsername: String { username.trimmingCharacters(in: .whitespaces) }
    /// A password typed here that the companion doesn't have yet.
    private var newPassword: Bool { !password.isEmpty && password != generatedPassword }

    /// Nothing typed: follows the companion's settings.
    func isUnchanged(from settings: Scr01_V1_SipSettings) -> Bool {
        username == settings.username && password.isEmpty
    }

    func changed(from settings: Scr01_V1_SipSettings) -> Bool {
        trimmedUsername != settings.username || newPassword
    }

    /// A new username needs the password again (the companion keeps only hashes of
    /// username and password together), and so does a registrar without one.
    func needsPassword(_ settings: Scr01_V1_SipSettings) -> Bool {
        password.isEmpty && (trimmedUsername != settings.username || !settings.passwordSet)
    }
}

struct SIPTrunkDraft: Equatable {
    var server = ""
    var transport: Scr01_V1_SipTransport = .udp
    var username = ""
    var authUsername = ""
    var password = ""
    var domain = ""
    var inboundURI = ""

    init() {}

    init(_ trunk: Scr01_V1_SipTrunk) {
        server = trunk.server
        transport = trunk.transport == .tcp ? .tcp : .udp
        username = trunk.username
        authUsername = trunk.authUsername
        domain = trunk.domain
        inboundURI = trunk.inboundUri
    }

    func apply(to trunk: inout Scr01_V1_SipTrunk) {
        let trim: (String) -> String = { $0.trimmingCharacters(in: .whitespacesAndNewlines) }
        trunk.server = trim(server)
        trunk.transport = transport
        trunk.username = trim(username)
        trunk.authUsername = trim(authUsername)
        trunk.password = password
        trunk.domain = trim(domain)
        trunk.inboundUri = trim(inboundURI)
    }
}

struct SIPPortsDraft: Equatable {
    var port = ""
    var rtpMin = ""
    var rtpMax = ""

    init() {}

    init(_ settings: Scr01_V1_SipSettings) {
        port = settings.port == 0 ? "" : String(settings.port)
        rtpMin = settings.rtpPortMin == 0 ? "" : String(settings.rtpPortMin)
        rtpMax = settings.rtpPortMax == 0 ? "" : String(settings.rtpPortMax)
    }

    /// Empty fields are 0 (the companion's default). Nil when a field is not a port.
    /// The companion checks the rest (range order, clashes).
    func parsed() -> (port: UInt32, rtpMin: UInt32, rtpMax: UInt32)? {
        guard let port = Self.port(port), let rtpMin = Self.port(rtpMin), let rtpMax = Self.port(rtpMax) else {
            return nil
        }
        return (port, rtpMin, rtpMax)
    }

    static func port(_ text: String) -> UInt32? {
        let text = text.trimmingCharacters(in: .whitespaces)
        if text.isEmpty { return 0 }
        guard let value = UInt32(text), (1024...65535).contains(value) else { return nil }
        return value
    }
}

// MARK: Helpers without the network

enum SIPCodecs {
    /// AMR-WB first (the VoLTE side's codec, passed through), then the nearest HD voice
    /// codecs, then narrowband. The same default as the companion's.
    static let defaultOrder: [Scr01_V1_SipCodec] = [.amrWb, .evs, .opus, .g722, .pcma, .pcmu]

    /// The saved order with unknown and repeated codecs dropped and missing ones added
    /// at the end in the default order; the default when nothing is saved.
    static func effectiveOrder<Codec: Hashable>(saved: [Codec], defaults: [Codec]) -> [Codec] {
        var seen = Set<Codec>()
        var order = saved.filter { defaults.contains($0) && seen.insert($0).inserted }
        order += defaults.filter { !seen.contains($0) }
        return order
    }

    /// The order with one item moved up (negative) or down; unchanged at the ends.
    static func moved<Item>(_ items: [Item], from index: Int, by offset: Int) -> [Item] {
        let target = index + offset
        guard items.indices.contains(index), items.indices.contains(target) else { return items }
        var items = items
        let item = items.remove(at: index)
        items.insert(item, at: target)
        return items
    }

    static func title(_ codec: Scr01_V1_SipCodec) -> String {
        switch codec {
        case .amrWb: "AMR-WB"
        case .evs: "EVS"
        case .opus: "Opus"
        case .g722: "G.722"
        case .pcma: "G.711 A-law"
        case .pcmu: "G.711 μ-law"
        default: String(localized: "Unknown")
        }
    }

    static func detail(_ codec: Scr01_V1_SipCodec) -> String {
        switch codec {
        case .amrWb: String(localized: "HD Voice, passed through without transcoding")
        case .evs: String(localized: "Only when the call itself uses EVS")
        case .opus: String(localized: "Wideband, transcoded")
        case .g722: String(localized: "Wideband, transcoded")
        case .pcma, .pcmu: String(localized: "Narrowband, transcoded")
        default: ""
        }
    }
}

enum SIPSources {
    /// The list with one more address or CIDR range (trimmed, not repeated); nil when
    /// there is nothing to add. The companion checks the syntax.
    static func adding(_ text: String, to sources: [String]) -> [String]? {
        let source = text.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !source.isEmpty, !source.contains(where: \.isWhitespace), !sources.contains(source) else { return nil }
        return sources + [source]
    }
}

enum SIPPassword {
    /// Without look-alike characters, so it can be typed into a softphone by hand.
    static let alphabet = Array("abcdefghijkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789")

    /// A random password, 20 characters by default (about 116 bits).
    static func generate(length: Int = 20) -> String {
        var result = ""
        result.reserveCapacity(length)
        // Rejection sampling: no bias toward the first characters.
        let limit = UInt8(256 - 256 % alphabet.count)
        while result.count < length {
            var bytes = [UInt8](repeating: 0, count: length * 2)
            guard SecRandomCopyBytes(kSecRandomDefault, bytes.count, &bytes) == errSecSuccess else { continue }
            for byte in bytes where byte < limit && result.count < length {
                result.append(alphabet[Int(byte) % alphabet.count])
            }
        }
        return result
    }
}
