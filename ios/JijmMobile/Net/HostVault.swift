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
    /// True once this vault switched from the Keychain to local file storage
    /// because the process has no Keychain entitlement. HostPool uses it to
    /// replace the "this launch only" warning with the simulator's real state.
    var usesLocalFileFallback: Bool { get }
}

extension HostVault {
    var usesLocalFileFallback: Bool { false }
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

/// File-backed vault used only when a simulator build has no Keychain
/// entitlement (`errSecMissingEntitlement`). Signed device builds never reach
/// it, so the PSK is never written as plain text there.
///
/// One JSON document holds the ordered hosts and the last-used id. Writes are
/// atomic and the file is chmod 0600 after every write. A corrupt document is
/// moved aside to `hosts.json.bak` and replaced with an empty one, so a bad
/// write never keeps the app from pairing again and the original bytes stay
/// available for inspection.
final class FileHostVault: HostVault, @unchecked Sendable {
    struct Snapshot: Codable, Equatable {
        var version: Int
        var hosts: [JijmPairing]
        var lastUsed: String?
    }

    static let fileName = "hosts.json"
    static let currentVersion = 1

    let fileURL: URL

    private let lock = NSLock()

    init(fileURL: URL) {
        self.fileURL = fileURL
    }

    /// Test seam: a temporary directory keeps one test's hosts out of the
    /// next one. Production opens Application Support.
    init(directory: URL = FileHostVault.defaultDirectory()) {
        fileURL = directory.appendingPathComponent(Self.fileName, isDirectory: false)
    }

    static func defaultDirectory() -> URL {
        let base = FileManager.default.urls(
            for: .applicationSupportDirectory,
            in: .userDomainMask
        ).first ?? URL(fileURLWithPath: NSHomeDirectory())
            .appendingPathComponent("Library/Application Support", isDirectory: true)
        return base.appendingPathComponent("JijmMobile", isDirectory: true)
    }

    func loadAll() throws -> [JijmPairing] {
        lock.lock()
        defer { lock.unlock() }
        return try readSnapshot().hosts
    }

    func save(_ pairing: JijmPairing) throws {
        let key = pairing.hostKey
        guard !key.isEmpty else { throw PairingError.missingDeviceID }
        lock.lock()
        defer { lock.unlock() }
        var snapshot = try readSnapshot()
        if let index = snapshot.hosts.firstIndex(where: { $0.hostKey == key }) {
            snapshot.hosts[index] = pairing
        } else {
            snapshot.hosts.append(pairing)
        }
        try writeSnapshot(snapshot)
    }

    func remove(id: String) throws {
        lock.lock()
        defer { lock.unlock() }
        var snapshot = try readSnapshot()
        snapshot.hosts.removeAll { $0.hostKey == id }
        if snapshot.lastUsed == id {
            snapshot.lastUsed = nil
        }
        try writeSnapshot(snapshot)
    }

    func lastUsedID() throws -> String? {
        lock.lock()
        defer { lock.unlock() }
        return try readSnapshot().lastUsed
    }

    func markUsed(id: String) throws {
        guard !id.isEmpty else { return }
        lock.lock()
        defer { lock.unlock() }
        var snapshot = try readSnapshot()
        snapshot.lastUsed = id
        try writeSnapshot(snapshot)
    }

    // MARK: File

    private func readSnapshot() throws -> Snapshot {
        guard FileManager.default.fileExists(atPath: fileURL.path) else {
            return Snapshot(version: Self.currentVersion, hosts: [], lastUsed: nil)
        }
        let data = try Data(contentsOf: fileURL)
        do {
            var snapshot = try JSONDecoder().decode(Snapshot.self, from: data)
            if snapshot.lastUsed?.isEmpty == true {
                snapshot.lastUsed = nil
            }
            return snapshot
        } catch {
            try backupCorruptFile()
            return Snapshot(version: Self.currentVersion, hosts: [], lastUsed: nil)
        }
    }

    /// Keep the unreadable bytes for diagnosis and let the next write start a
    /// fresh document. Called with `lock` held.
    private func backupCorruptFile() throws {
        let backupURL = fileURL.appendingPathExtension("bak")
        let manager = FileManager.default
        if manager.fileExists(atPath: backupURL.path) {
            try? manager.removeItem(at: backupURL)
        }
        try manager.moveItem(at: fileURL, to: backupURL)
        try? manager.setAttributes(
            [.posixPermissions: 0o600],
            ofItemAtPath: backupURL.path
        )
    }

    private func writeSnapshot(_ snapshot: Snapshot) throws {
        try ensureDirectory()
        let encoder = JSONEncoder()
        encoder.outputFormatting = [.sortedKeys]
        guard let data = try? encoder.encode(snapshot) else {
            throw HostVaultError.writeFailed
        }
        do {
            try data.write(to: fileURL, options: .atomic)
            try FileManager.default.setAttributes(
                [.posixPermissions: 0o600],
                ofItemAtPath: fileURL.path
            )
        } catch {
            throw HostVaultError.writeFailed
        }
    }

    private func ensureDirectory() throws {
        let directory = fileURL.deletingLastPathComponent()
        guard !directory.path.isEmpty else { throw HostVaultError.writeFailed }
        let manager = FileManager.default
        do {
            try manager.createDirectory(
                at: directory,
                withIntermediateDirectories: true,
                attributes: [.posixPermissions: 0o700]
            )
            try? manager.setAttributes(
                [.posixPermissions: 0o700],
                ofItemAtPath: directory.path
            )
        } catch {
            throw HostVaultError.writeFailed
        }
    }
}

/// Keeps the Keychain as the primary vault and switches once, for the rest of
/// the process, to a fallback when the Keychain reports a missing entitlement.
/// Any other Keychain error is rethrown untouched: a locked device must not
/// silently start writing plain text. Without a fallback the entitlement error
/// is rethrown too.
final class FallbackHostVault: HostVault, @unchecked Sendable {
    private let lock = NSLock()
    private let primary: any HostVault
    private let fallback: (any HostVault)?
    private var switched = false

    init(primary: any HostVault, fallback: (any HostVault)? = nil) {
        self.primary = primary
        self.fallback = fallback
    }

    var usesLocalFileFallback: Bool {
        lock.lock()
        defer { lock.unlock() }
        return switched
    }

    func loadAll() throws -> [JijmPairing] {
        try perform { try $0.loadAll() }
    }

    func save(_ pairing: JijmPairing) throws {
        try perform { try $0.save(pairing) }
    }

    func remove(id: String) throws {
        try perform { try $0.remove(id: id) }
    }

    func lastUsedID() throws -> String? {
        try perform { try $0.lastUsedID() }
    }

    func markUsed(id: String) throws {
        try perform { try $0.markUsed(id: id) }
    }

    private func perform<T>(_ body: (any HostVault) throws -> T) throws -> T {
        lock.lock()
        defer { lock.unlock() }
        if switched, let fallback {
            return try body(fallback)
        }
        do {
            return try body(primary)
        } catch {
            guard let fallback,
                  let keychainError = error as? KeychainError,
                  keychainError.status == errSecMissingEntitlement else {
                throw error
            }
            switched = true
            return try body(fallback)
        }
    }
}

/// The one production entry point for the host vault. An unsigned simulator
/// build has no Keychain entitlement, so only that build may fall back to the
/// Application Support file. A signed device build always uses the Keychain,
/// even if it somehow reports the same error, so a PSK never lands in plain
/// text on a real phone.
enum HostVaultFactory {
    static func make() -> any HostVault {
        #if targetEnvironment(simulator)
        return FallbackHostVault(
            primary: KeychainHostVault(),
            fallback: FileHostVault()
        )
        #else
        return KeychainHostVault()
        #endif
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
