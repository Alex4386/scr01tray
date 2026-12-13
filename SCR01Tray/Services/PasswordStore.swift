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
