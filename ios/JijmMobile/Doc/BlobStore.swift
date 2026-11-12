import CryptoKit
import Foundation

/// Durable, content-addressed bytes for pictures. The chat document stores
/// only a SHA-256, so bytes and document must live in the same private
/// directory. The cache is bounded and evicts the least recently used blob;
/// callers pass the ids a queued message still needs as `keeping` so an
/// unsent attachment is never evicted before the host has it.
final class BlobStore: @unchecked Sendable {
    /// 256 MiB is the phone's cache budget (spec 10.1: clients may LRU).
    static let defaultLimitBytes = 256 * 1024 * 1024

    let directory: URL
    let limitBytes: Int

    private let lock = NSLock()

    init(directory: URL, limitBytes: Int = BlobStore.defaultLimitBytes) {
        self.directory = directory
        self.limitBytes = limitBytes
    }

    static func id(for data: Data) -> String {
        SHA256.hash(data: data).map { String(format: "%02x", $0) }.joined()
    }

    /// The local cache id for one remote picture, derived from its chat/item
    /// key so a relaunch can find it without any extra index.
    static func cacheID(_ key: String) -> String {
        id(for: Data("chat-image\u{1F}\(key)".utf8))
    }

    /// Stores data unless its bytes are already present, and returns the id.
    /// The write is atomic: a partially written file is never visible.
    @discardableResult
    func put(_ data: Data) throws -> String {
        let id = Self.id(for: data)
        try write(data, id: id)
        return id
    }

    /// Caches bytes fetched from a host under a deterministic local key.
    func putCache(_ data: Data, key: String) throws {
        try write(data, id: Self.cacheID(key))
    }

    /// Returns one blob's bytes, or nil when it is not cached. A hit counts
    /// as a use for the LRU order.
    func get(_ id: String) throws -> Data? {
        guard Self.validID(id) else { throw BlobStoreError.invalidID(id) }
        return try read(id)
    }

    /// Returns a cached remote picture, or nil on a miss.
    func getCache(_ key: String) throws -> Data? {
        try read(Self.cacheID(key))
    }

    private func write(_ data: Data, id: String) throws {
        lock.lock()
        defer { lock.unlock() }
        let path = directory.appendingPathComponent(id, isDirectory: false)
        if FileManager.default.fileExists(atPath: path.path) {
            try? touch(path)
            return
        }
        try ensureDirectory()
        let tmp = directory.appendingPathComponent(".put-\(UUID().uuidString)")
        defer { try? FileManager.default.removeItem(at: tmp) }
        try data.write(to: tmp, options: [.atomic])
        try FileManager.default.moveItem(at: tmp, to: path)
        try? FileManager.default.setAttributes(
            [.posixPermissions: 0o600], ofItemAtPath: path.path
        )
    }

    private func read(_ id: String) throws -> Data? {
        guard Self.validID(id) else { throw BlobStoreError.invalidID(id) }
        lock.lock()
        defer { lock.unlock() }
        let path = directory.appendingPathComponent(id, isDirectory: false)
        guard let data = FileManager.default.contents(atPath: path.path) else {
            return nil
        }
        try? touch(path)
        return data
    }

    func has(_ id: String) throws -> Bool {
        guard Self.validID(id) else { throw BlobStoreError.invalidID(id) }
        lock.lock()
        defer { lock.unlock() }
        return FileManager.default.fileExists(
            atPath: directory.appendingPathComponent(id, isDirectory: false).path
        )
    }

    /// Evicts least recently used blobs until the cache fits `limitBytes`.
    /// Ids in `keeping` are never evicted. A non-positive limit disables
    /// eviction.
    func trim(keeping: Set<String> = []) throws {
        guard limitBytes > 0 else { return }
        lock.lock()
        defer { lock.unlock() }
        var entries: [(url: URL, size: Int, used: Date)] = []
        let urls = (try? FileManager.default.contentsOfDirectory(
            at: directory,
            includingPropertiesForKeys: [.fileSizeKey, .contentModificationDateKey]
        )) ?? []
        for url in urls {
            let name = url.lastPathComponent
            guard Self.validID(name) else { continue }
            let values = try? url.resourceValues(
                forKeys: [.fileSizeKey, .contentModificationDateKey]
            )
            entries.append((
                url,
                values?.fileSize ?? 0,
                values?.contentModificationDate ?? .distantPast
            ))
        }
        var total = entries.reduce(0) { $0 + $1.size }
        for entry in entries.sorted(by: { $0.used < $1.used }) {
            guard total > limitBytes else { break }
            if keeping.contains(entry.url.lastPathComponent) { continue }
            try? FileManager.default.removeItem(at: entry.url)
            total -= entry.size
        }
    }

    /// Total bytes currently cached.
    func totalBytes() throws -> Int {
        lock.lock()
        defer { lock.unlock() }
        let urls = (try? FileManager.default.contentsOfDirectory(
            at: directory,
            includingPropertiesForKeys: [.fileSizeKey]
        )) ?? []
        return urls.reduce(0) { sum, url in
            guard Self.validID(url.lastPathComponent) else { return sum }
            return sum + ((try? url.resourceValues(forKeys: [.fileSizeKey]))?.fileSize ?? 0)
        }
    }

    private func ensureDirectory() throws {
        try FileManager.default.createDirectory(
            at: directory,
            withIntermediateDirectories: true,
            attributes: [.posixPermissions: 0o700]
        )
    }

    private func touch(_ url: URL) throws {
        try FileManager.default.setAttributes(
            [.modificationDate: Date()], ofItemAtPath: url.path
        )
    }

    /// Only a lowercase SHA-256 names a blob; anything else could escape the
    /// store directory.
    static func validID(_ id: String) -> Bool {
        guard id.count == 64 else { return false }
        return id.allSatisfy { ("0"..."9").contains($0) || ("a"..."f").contains($0) }
    }
}

enum BlobStoreError: Error, Equatable {
    case invalidID(String)
}
