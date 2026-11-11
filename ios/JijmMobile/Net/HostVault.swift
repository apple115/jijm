import Foundation
import Security

extension JijmPairing {
    /// The stable key of one paired host. Current links carry a host id; old
    /// links fall back to the pairing device id (spec 8.1).
    var hostKey: String {
        hostID ?? deviceID
    }
}

enum HostVaultError: Error, Equatable {
    case writeFailed
}

/// Persists the ordered list of paired hosts. One host has one pairing; the
/// last-used id is kept separately so a new chat can default to it (spec 8.1,
/// 11.1). Tests use `MemoryHostVault`.
protocol HostVault: Sendable {
    func loadAll() throws -> [JijmPairing]
    func save(_ pairing: JijmPairing) throws
    func remove(id: String) throws
    func lastUsedID() throws -> String?
    func markUsed(id: String) throws
}

/// A `PairingStore` view of one vault entry, so a `JijmClient` created for a
/// host persists hello address/relay refreshes under that host's own key
/// instead of the legacy single-pairing item.
struct HostVaultPairingStore: PairingStore {
    let vault: any HostVault
    let id: String

    func load() throws -> JijmPairing? {
        try vault.loadAll().first { $0.hostKey == id }
    }

    func save(_ pairing: JijmPairing) throws {
        try vault.save(pairing)
    }

    func delete() throws {
        try vault.remove(id: id)
    }
}

/// Keychain-backed vault. Every host is one generic-password item under
/// `dev.jijm.mobile.hosts` keyed by its stable host key; the last-used id sits
/// under a separate account so enumerating hosts never mistakes it for one.
struct KeychainHostVault: HostVault {
    static let defaultService = "dev.jijm.mobile.hosts"
    static let lastUsedAccount = "__last_used__"

    let service: String
    /// The pre-vault single pairing. Its item is imported once and deleted
    /// only after the vault write succeeds.
    let legacyStore: any PairingStore

    init(
        service: String = KeychainHostVault.defaultService,
        legacyStore: any PairingStore = KeychainPairingStore()
    ) {
        self.service = service
        self.legacyStore = legacyStore
    }

    func loadAll() throws -> [JijmPairing] {
        let stored = try readAll()
        guard stored.isEmpty, try lastUsedID() == nil else { return stored }
        guard let legacy = try legacyStore.load() else { return stored }

        // Import first; the legacy item stays as a fallback until both vault
        // writes succeeded.
        try save(legacy)
        try markUsed(id: legacy.hostKey)
        try legacyStore.delete()
        return [legacy]
    }

    func save(_ pairing: JijmPairing) throws {
        let key = pairing.hostKey
        guard !key.isEmpty else { throw PairingError.missingDeviceID }
        try write(try JSONEncoder().encode(pairing), account: key)
    }

    func remove(id: String) throws {
        try delete(account: id)
        if (try? lastUsedID()) == id {
            try delete(account: Self.lastUsedAccount)
        }
    }

    func lastUsedID() throws -> String? {
        guard let data = try read(account: Self.lastUsedAccount) else { return nil }
        let value = String(decoding: data, as: UTF8.self)
        return value.isEmpty ? nil : value
    }

    func markUsed(id: String) throws {
        guard !id.isEmpty else { return }
        try write(Data(id.utf8), account: Self.lastUsedAccount)
    }

    // MARK: Keychain

    private func query(account: String?) -> [String: Any] {
        var query: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service
        ]
        if let account {
            query[kSecAttrAccount as String] = account
        }
        return query
    }

    private func readAll() throws -> [JijmPairing] {
        var query = query(account: nil)
        query[kSecReturnData as String] = true
        query[kSecReturnAttributes as String] = true
        query[kSecMatchLimit as String] = kSecMatchLimitAll

        var result: CFTypeRef?
        let status = SecItemCopyMatching(query as CFDictionary, &result)
        if status == errSecItemNotFound { return [] }
        guard status == errSecSuccess else { throw KeychainError(status: status) }
        guard let rawEntries = result as? [Any] else { return [] }

        var decoded: [(created: Date, account: String, pairing: JijmPairing)] = []
        for case let entry as [String: Any] in rawEntries {
            guard let account = entry[kSecAttrAccount as String] as? String,
                  account != Self.lastUsedAccount,
                  let data = entry[kSecValueData as String] as? Data,
                  let pairing = try? JSONDecoder().decode(JijmPairing.self, from: data) else {
                continue
            }
            let created = entry[kSecAttrCreationDate as String] as? Date ?? .distantPast
            decoded.append((created, account, pairing))
        }
        // Keychain enumeration order is unspecified; creation date keeps the
        // pairing order people saw. A re-save updates in place and keeps it.
        return decoded.sorted { left, right in
            if left.created != right.created { return left.created < right.created }
            return left.account < right.account
        }.map(\.pairing)
    }

    private func read(account: String) throws -> Data? {
        var query = query(account: account)
        query[kSecReturnData as String] = true
        query[kSecMatchLimit as String] = kSecMatchLimitOne

        var item: CFTypeRef?
        let status = SecItemCopyMatching(query as CFDictionary, &item)
        if status == errSecItemNotFound { return nil }
        guard status == errSecSuccess else { throw KeychainError(status: status) }
        return item as? Data
    }

    private func write(_ data: Data, account: String) throws {
        let attributes: [String: Any] = [
            kSecValueData as String: data,
            kSecAttrAccessible as String: kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly
        ]
        let base = query(account: account)
        let updateStatus = SecItemUpdate(base as CFDictionary, attributes as CFDictionary)
        if updateStatus == errSecSuccess { return }
        guard updateStatus == errSecItemNotFound else {
            throw KeychainError(status: updateStatus)
        }
        var insert = base
        insert.merge(attributes) { _, new in new }
        let addStatus = SecItemAdd(insert as CFDictionary, nil)
        guard addStatus == errSecSuccess else { throw KeychainError(status: addStatus) }
    }

    private func delete(account: String) throws {
        let status = SecItemDelete(query(account: account) as CFDictionary)
        guard status == errSecSuccess || status == errSecItemNotFound else {
            throw KeychainError(status: status)
        }
    }
}

/// In-memory vault for tests and previews. The optional legacy store lets the
/// migration path be exercised without touching the Keychain.
final class MemoryHostVault: HostVault, @unchecked Sendable {
    private let lock = NSLock()
    private var items: [JijmPairing] = []
    private var lastUsed: String?
    private let legacyStore: (any PairingStore)?
    private var failNextSaveStorage = false

    init(legacy: (any PairingStore)? = nil) {
        legacyStore = legacy
    }

    /// Test seam: the next `save` (including a migration write) fails.
    var failNextSave: Bool {
        get {
            lock.lock()
            defer { lock.unlock() }
            return failNextSaveStorage
        }
        set {
            lock.lock()
            failNextSaveStorage = newValue
            lock.unlock()
        }
    }

    func loadAll() throws -> [JijmPairing] {
        lock.lock()
        defer { lock.unlock() }
        if items.isEmpty, lastUsed == nil, let legacyStore,
           let legacy = try legacyStore.load() {
            try saveLocked(legacy)
            try markUsedLocked(id: legacy.hostKey)
            try legacyStore.delete()
        }
        return items
    }

    func save(_ pairing: JijmPairing) throws {
        lock.lock()
        defer { lock.unlock() }
        try saveLocked(pairing)
    }

    func remove(id: String) throws {
        lock.lock()
        defer { lock.unlock() }
        items.removeAll { $0.hostKey == id }
        if lastUsed == id {
            lastUsed = nil
        }
    }

    func lastUsedID() throws -> String? {
        lock.lock()
        defer { lock.unlock() }
        return lastUsed
    }

    func markUsed(id: String) throws {
        lock.lock()
        defer { lock.unlock() }
        try markUsedLocked(id: id)
    }

    private func saveLocked(_ pairing: JijmPairing) throws {
        if failNextSaveStorage {
            failNextSaveStorage = false
            throw HostVaultError.writeFailed
        }
        if let index = items.firstIndex(where: { $0.hostKey == pairing.hostKey }) {
            items[index] = pairing
        } else {
            items.append(pairing)
        }
    }

    private func markUsedLocked(id: String) throws {
        guard !id.isEmpty else { return }
        lastUsed = id
    }
}
