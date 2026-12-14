import Foundation
import Security

/// The SCR01's admin password in the Keychain, one per device host. The web page
/// and the companion both sign in with it.
enum PasswordStore {
    private static let service = "me.alex4386.utils.scr01tray.admin-password"

    static func password(for host: String) -> String? {
        read(service, host)
    }

    @discardableResult
    static func setPassword(_ password: String?, for host: String) -> Bool {
        write(password, service, host, label: "SCR01 admin password (\(host))")
    }

    /// What a Keychain read found: a locked iPhone (before its first unlock) or an
    /// item still readable only while unlocked fails, which is not "none".
    enum Lookup: Equatable {
        case found(String)
        case notFound
        case failed
    }

    /// A saved connection's password ("connection.<id>"), or a legacy host's.
    static func lookup(_ account: String) -> Lookup {
        var query = baseQuery(service, account)
        query[kSecReturnData as String] = true
        query[kSecMatchLimit as String] = kSecMatchLimitOne
        var item: CFTypeRef?
        let status = SecItemCopyMatching(query as CFDictionary, &item)
        switch status {
        case errSecSuccess:
            guard let data = item as? Data, let text = String(data: data, encoding: .utf8) else { return .failed }
            return text.isEmpty ? .notFound : .found(text)
        case errSecItemNotFound:
            return .notFound
        default:
            return .failed
        }
    }

    /// Saves (or, when nil or empty, removes) a saved connection's password. The label
    /// names the connection, never the password.
    @discardableResult
    static func setPassword(_ password: String?, account: String, label: String) -> Bool {
        write(password, service, account, label: label)
    }

    #if os(iOS)
    /// iOS: a VoIP push can wake the app on a locked iPhone, which must still read the
    /// password to reach the companion. Items made before this build were readable only
    /// while unlocked: moved once, at a launch in the foreground.
    static func migrateAccessibility() {
        let key = "passwordAccessibilityV2"
        guard !UserDefaults.standard.bool(forKey: key) else { return }
        let query: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service,
        ]
        let update: [String: Any] = [kSecAttrAccessible as String: kSecAttrAccessibleAfterFirstUnlock]
        let status = SecItemUpdate(query as CFDictionary, update as CFDictionary)
        if status == errSecSuccess || status == errSecItemNotFound {
            UserDefaults.standard.set(true, forKey: key)
        }
    }

    // MARK: Call push seal key

    private static let sealService = "me.alex4386.utils.scr01tray.push-seal-key"
    private static let sealAccount = "seal-key"

    /// The 32-byte key the companion seals this iPhone's call pushes with. Readable
    /// after the first unlock (a push on the Lock Screen), never synced or backed up
    /// to another device.
    static var sealKey: Data? {
        var query = sealQuery
        query[kSecReturnData as String] = true
        query[kSecMatchLimit as String] = kSecMatchLimitOne
        var item: CFTypeRef?
        guard SecItemCopyMatching(query as CFDictionary, &item) == errSecSuccess else { return nil }
        return item as? Data
    }

    @discardableResult
    static func setSealKey(_ key: Data?) -> Bool {
        guard let key else {
            let status = SecItemDelete(sealQuery as CFDictionary)
            return status == errSecSuccess || status == errSecItemNotFound
        }
        let status = SecItemUpdate(sealQuery as CFDictionary, [kSecValueData as String: key] as CFDictionary)
        if status == errSecItemNotFound {
            var add = sealQuery
            add[kSecValueData as String] = key
            add[kSecAttrLabel as String] = "SCR01 Tray call push key"
            add[kSecAttrAccessible as String] = kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly
            return SecItemAdd(add as CFDictionary, nil) == errSecSuccess
        }
        return status == errSecSuccess
    }

    private static var sealQuery: [String: Any] {
        [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: sealService,
            kSecAttrAccount as String: sealAccount,
            kSecAttrSynchronizable as String: false,
        ]
    }
    #endif

    private static func read(_ service: String, _ host: String) -> String? {
        var query = baseQuery(service, host)
        query[kSecReturnData as String] = true
        query[kSecMatchLimit as String] = kSecMatchLimitOne
        var item: CFTypeRef?
        guard SecItemCopyMatching(query as CFDictionary, &item) == errSecSuccess,
              let data = item as? Data
        else {
            return nil
        }
        return String(data: data, encoding: .utf8)
    }

    private static func write(_ password: String?, _ service: String, _ host: String, label: String) -> Bool {
        let query = baseQuery(service, host)
        guard let password, !password.isEmpty else {
            let status = SecItemDelete(query as CFDictionary)
            return status == errSecSuccess || status == errSecItemNotFound
        }
        let data = Data(password.utf8)
        let update = [kSecValueData as String: data]
        let status = SecItemUpdate(query as CFDictionary, update as CFDictionary)
        if status == errSecItemNotFound {
            var add = query
            add[kSecValueData as String] = data
            add[kSecAttrLabel as String] = label
            #if os(iOS)
            // Readable after the first unlock: a VoIP push on a locked iPhone signs in.
            add[kSecAttrAccessible as String] = kSecAttrAccessibleAfterFirstUnlock
            #endif
            return SecItemAdd(add as CFDictionary, nil) == errSecSuccess
        }
        return status == errSecSuccess
    }

    private static func baseQuery(_ service: String, _ host: String) -> [String: Any] {
        [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service,
            kSecAttrAccount as String: host.lowercased()
        ]
    }
}
