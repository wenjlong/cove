import Foundation
import Security
import UIKit

/// Credentials stored securely in the iOS Keychain after pairing with `cove serve`.
public struct PairedHostCredentials: Codable, Equatable, Sendable {
    public var baseURL: String
    public var token: String
    public var deviceID: String
    public var hostName: String

    public init(baseURL: String, token: String, deviceID: String, hostName: String) {
        self.baseURL = baseURL
        self.token = token
        self.deviceID = deviceID
        self.hostName = hostName
    }
}

/// One saved Workspace Host or Bot Host entry in the multi-host vault.
public struct SavedHost: Identifiable, Hashable, Codable, Sendable {
    /// Stable host identifier derived from the normalized base URL.
    public let id: String
    public var credentials: PairedHostCredentials

    public init(id: String? = nil, credentials: PairedHostCredentials) {
        self.id = id ?? HostVaultState.hostKey(for: credentials.baseURL)
        self.credentials = credentials
    }

    public var displayName: String {
        let trimmed = credentials.hostName.trimmingCharacters(in: .whitespacesAndNewlines)
        if !trimmed.isEmpty { return trimmed }
        return credentials.baseURL
    }
}

/// Pure multi-host vault model persisted by `CoveKeychainStore` as a saved host list
/// (`saved-hosts`) plus an `active-host-id`, migrated seamlessly from legacy `primary-host`.
public struct HostVaultState: Equatable, Sendable {
    public static let savedHostsAccount = "saved-hosts"
    public static let activeHostAccount = "active-host-id"
    public static let legacyPrimaryAccount = "primary-host"
    public static let pairingClientAccount = "pairing-client-id"

    public private(set) var hosts: [SavedHost]
    public private(set) var activeHostID: String?

    public init(hosts: [SavedHost] = [], activeHostID: String? = nil) {
        self.hosts = hosts
        self.activeHostID = activeHostID.flatMap { id in
            hosts.contains(where: { $0.id == id }) ? id : nil
        }
    }

    public var activeHost: SavedHost? {
        guard let activeHostID else { return nil }
        return hosts.first(where: { $0.id == activeHostID })
    }

    public static func hostKey(for baseURL: String) -> String {
        var key = baseURL.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        while key.hasSuffix("/") { key.removeLast() }
        return key
    }

    @discardableResult
    public mutating func upsert(_ credentials: PairedHostCredentials) -> SavedHost {
        let id = Self.hostKey(for: credentials.baseURL)
        let host: SavedHost
        if let idx = hosts.firstIndex(where: { $0.id == id }) {
            hosts[idx].credentials = credentials
            host = hosts[idx]
        } else {
            host = SavedHost(id: id, credentials: credentials)
            hosts.append(host)
        }
        activeHostID = host.id
        return host
    }

    @discardableResult
    public mutating func activate(id: String) -> SavedHost? {
        guard let host = hosts.first(where: { $0.id == id }) else { return nil }
        activeHostID = host.id
        return host
    }

    /// Removes a saved host. Removing the active host clears the active slot instead of
    /// silently connecting to a different host; other saved credentials stay intact.
    @discardableResult
    public mutating func remove(id: String) -> Bool {
        guard let idx = hosts.firstIndex(where: { $0.id == id }) else { return false }
        hosts.remove(at: idx)
        if activeHostID == id {
            activeHostID = nil
        }
        if hosts.isEmpty {
            activeHostID = nil
        }
        return true
    }

    public mutating func removeAll() {
        hosts = []
        activeHostID = nil
    }

    public static func encodeHosts(_ hosts: [SavedHost]) -> Data? {
        let encoder = JSONEncoder()
        encoder.outputFormatting = [.sortedKeys]
        return try? encoder.encode(hosts)
    }

    public static func decodeHosts(_ data: Data?) -> [SavedHost]? {
        guard let data, !data.isEmpty else { return nil }
        return try? JSONDecoder().decode([SavedHost].self, from: data)
    }

    /// Pure account-level migration used by `CoveKeychainStore` so the upgrade path is
    /// unit-testable without touching the real Keychain. Unknown accounts (notably
    /// `pairing-client-id`) are always preserved untouched.
    public struct AccountMigration: Equatable, Sendable {
        public let state: HostVaultState
        public let accounts: [String: Data]
        public let changed: Bool
    }

    public static func migrateAccounts(_ accounts: [String: Data]) -> AccountMigration {
        let storedHosts = decodeHosts(accounts[savedHostsAccount])
        let legacyCredentials = accounts[legacyPrimaryAccount].flatMap { data -> PairedHostCredentials? in
            guard !data.isEmpty else { return nil }
            return try? JSONDecoder().decode(PairedHostCredentials.self, from: data)
        }
        let storedActive = accounts[activeHostAccount]
            .flatMap { String(data: $0, encoding: .utf8) }?
            .trimmingCharacters(in: .whitespacesAndNewlines)

        var hosts: [SavedHost]
        var activeID: String?
        if let storedHosts {
            hosts = storedHosts
            // A missing/stale active ID means no host is currently active (e.g. after disconnecting
            // the active host while keeping other saved credentials). Do not auto-connect another host.
            if let storedActive, !storedActive.isEmpty, hosts.contains(where: { $0.id == storedActive }) {
                activeID = storedActive
            } else {
                activeID = nil
            }
        } else if let legacyCredentials {
            let migrated = SavedHost(id: hostKey(for: legacyCredentials.baseURL), credentials: legacyCredentials)
            hosts = [migrated]
            activeID = migrated.id
        } else {
            hosts = []
            activeID = nil
        }

        let state = HostVaultState(hosts: hosts, activeHostID: activeID)
        var updated = accounts
        if let encoded = encodeHosts(state.hosts) {
            updated[savedHostsAccount] = encoded
        } else {
            updated.removeValue(forKey: savedHostsAccount)
        }
        if let active = state.activeHostID, !active.isEmpty {
            updated[activeHostAccount] = Data(active.utf8)
        } else {
            updated.removeValue(forKey: activeHostAccount)
        }
        // Legacy single-host record is retired only after its credentials are safely
        // represented in the new saved host list (or when it was unreadable).
        if accounts[legacyPrimaryAccount] != nil {
            updated.removeValue(forKey: legacyPrimaryAccount)
        }
        // Never add/modify the pairing client identity (or any other unknown account).
        return AccountMigration(state: state, accounts: updated, changed: updated != accounts)
    }
}

/// Thin Keychain wrapper so paired device bearer tokens are never stored in plaintext UserDefaults.
public enum CoveKeychainStore {
    private static let service = "dev.cove.mobile.host"
    private static let managedHostAccounts: Set<String> = [
        HostVaultState.savedHostsAccount,
        HostVaultState.activeHostAccount,
        HostVaultState.legacyPrimaryAccount
    ]

    static func pairingID(stored: String?, vendor: String?) -> String {
        if let stored, !stored.isEmpty { return stored }
        if let vendor, !vendor.isEmpty { return vendor }
        return UUID().uuidString
    }

    @MainActor
    static func clientID() -> String {
        // Keep the identity separate so disconnecting or switching hosts never touches it.
        let key = HostVaultState.pairingClientAccount
        let stored = read(account: key).flatMap { String(data: $0, encoding: .utf8) }
        let id = pairingID(stored: stored, vendor: UIDevice.current.identifierForVendor?.uuidString)
        if stored == nil {
            // An unavailable Keychain must never overwrite an existing identity.
            write(Data(id.utf8), account: key)
        }
        return id
    }

    private static func read(account: String) -> Data? {
        let query: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service,
            kSecAttrAccount as String: account,
            kSecReturnData as String: true,
            kSecMatchLimit as String: kSecMatchLimitOne
        ]
        var result: AnyObject?
        let status = SecItemCopyMatching(query as CFDictionary, &result)
        guard status == errSecSuccess, let data = result as? Data else {
            return nil
        }
        return data
    }

    private static func write(_ data: Data, account: String) {
        let query: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service,
            kSecAttrAccount as String: account
        ]
        let attrs: [String: Any] = [
            kSecValueData as String: data,
            kSecAttrAccessible as String: kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly
        ]
        let status = SecItemUpdate(query as CFDictionary, attrs as CFDictionary)
        if status == errSecItemNotFound {
            var addQuery = query
            addQuery[kSecValueData as String] = data
            addQuery[kSecAttrAccessible as String] = kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly
            SecItemAdd(addQuery as CFDictionary, nil)
        }
    }

    private static func delete(account: String) {
        let query: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service,
            kSecAttrAccount as String: account
        ]
        SecItemDelete(query as CFDictionary)
    }

    /// Loads the saved host list and active host, migrating legacy `primary-host`
    /// credentials on first access without disturbing `pairing-client-id`.
    public static func loadState() -> HostVaultState {
        var accounts: [String: Data] = [:]
        for key in [
            HostVaultState.savedHostsAccount,
            HostVaultState.activeHostAccount,
            HostVaultState.legacyPrimaryAccount,
            HostVaultState.pairingClientAccount
        ] {
            if let data = read(account: key) {
                accounts[key] = data
            }
        }
        let migration = HostVaultState.migrateAccounts(accounts)
        if migration.changed {
            for key in managedHostAccounts {
                let old = accounts[key]
                let new = migration.accounts[key]
                guard old != new else { continue }
                if let new {
                    write(new, account: key)
                } else {
                    delete(account: key)
                }
            }
        }
        return migration.state
    }

    private static func persist(_ state: HostVaultState) {
        if let encoded = HostVaultState.encodeHosts(state.hosts) {
            write(encoded, account: HostVaultState.savedHostsAccount)
        } else {
            delete(account: HostVaultState.savedHostsAccount)
        }
        if let active = state.activeHostID, !active.isEmpty {
            write(Data(active.utf8), account: HostVaultState.activeHostAccount)
        } else {
            delete(account: HostVaultState.activeHostAccount)
        }
        delete(account: HostVaultState.legacyPrimaryAccount)
    }

    public static func loadHosts() -> [SavedHost] {
        loadState().hosts
    }

    public static func activeHostID() -> String? {
        loadState().activeHostID
    }

    public static func load() -> PairedHostCredentials? {
        loadState().activeHost?.credentials
    }

    /// Saves or updates a host and marks it as the active host, keeping other saved hosts.
    @discardableResult
    public static func save(_ creds: PairedHostCredentials) -> SavedHost {
        // Capture any legacy record into the new schema before mutating.
        var state = loadState()
        let host = state.upsert(creds)
        persist(state)
        return host
    }

    @discardableResult
    public static func activateHost(id: String) -> SavedHost? {
        var state = loadState()
        guard let host = state.activate(id: id) else { return nil }
        persist(state)
        return host
    }

    public static func removeHost(id: String) {
        var state = loadState()
        if state.remove(id: id) {
            persist(state)
        }
    }

    public static func credentials(matchingBaseURL baseURL: String) -> PairedHostCredentials? {
        let key = HostVaultState.hostKey(for: baseURL)
        return loadState().hosts.first(where: { $0.id == key })?.credentials
    }

    /// Clears every saved host credential while preserving the pairing client identity.
    public static func clear() {
        var state = loadState()
        state.removeAll()
        persist(state)
        delete(account: HostVaultState.legacyPrimaryAccount)
    }
}

/// Injectable seam for `CoveStore` host vault reads/writes.
@MainActor
public protocol CoveHostVaultStoring: AnyObject {
    func loadActiveHost() -> PairedHostCredentials?
    func loadHosts() -> [SavedHost]
    func activeHostID() -> String?
    func saveHost(_ credentials: PairedHostCredentials) -> SavedHost
    func activateHost(id: String) -> SavedHost?
    func removeHost(id: String)
    func credentials(matchingBaseURL baseURL: String) -> PairedHostCredentials?
}

@MainActor
public final class CoveKeychainHostVault: CoveHostVaultStoring {
    public static let shared = CoveKeychainHostVault()

    public init() {}

    public func loadActiveHost() -> PairedHostCredentials? { CoveKeychainStore.load() }
    public func loadHosts() -> [SavedHost] { CoveKeychainStore.loadHosts() }
    public func activeHostID() -> String? { CoveKeychainStore.activeHostID() }
    public func saveHost(_ credentials: PairedHostCredentials) -> SavedHost {
        CoveKeychainStore.save(credentials)
    }
    public func activateHost(id: String) -> SavedHost? { CoveKeychainStore.activateHost(id: id) }
    public func removeHost(id: String) { CoveKeychainStore.removeHost(id: id) }
    public func credentials(matchingBaseURL baseURL: String) -> PairedHostCredentials? {
        CoveKeychainStore.credentials(matchingBaseURL: baseURL)
    }
}
