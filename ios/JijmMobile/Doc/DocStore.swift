import Darwin
import Foundation

/// POSIX file stamp used to validate a local chat index entry without reading
/// the document's contents. Including the inode detects same-tick, same-size
/// atomic replacements.
struct ChatIndexFileStamp: Codable, Equatable, Sendable {
    var ino: UInt64
    var bytes: Int64
    var mtimeSec: Int64
    var mtimeNsec: Int64
}

/// Local-only summary of one chat document. Stored in `docs/chat-index.json`
/// and never synced; trusted only when both file stamps match the on-disk files.
struct ChatIndexEntry: Codable, Equatable, Sendable {
    var vv: VV
    var maxHlc: HLC
    var snapshot: ChatIndexFileStamp?
    var ops: ChatIndexFileStamp?
    var hasPendingOps: Bool
    var pendingLocal: Int
    var pendingBlobIds: [String]
    var blobIds: [String]
}

/// Envelope for `docs/chat-index.json`.
struct ChatIndexFile: Codable, Equatable, Sendable {
    var version: Int
    var chats: [String: ChatIndexEntry]
}

/// Current on-disk stamp state for one chat's snapshot and op log.
struct ChatDiskStamps: Equatable, Sendable {
    var snapshot: ChatIndexFileStamp?
    var ops: ChatIndexFileStamp?
    /// True when the primary snapshot is absent but `.snapshot.json.bak`
    /// exists: the store is in backup-recovery state and must not trust an
    /// index entry.
    var usesBackupSnapshot: Bool
}

/// Errors thrown by the file-backed document store.
enum DocStoreError: Error, LocalizedError {
    case emptyDirectory
    case invalidChatID(String)
    case wrongDocument(expected: String, got: String)
    case corruptSnapshot(String)
    case corruptOpLog(path: String, line: Int, underlying: Error)

    var errorDescription: String? {
        switch self {
        case .emptyDirectory:
            return "doc: empty store directory"
        case .invalidChatID(let id):
            return "doc: invalid chat id \(id)"
        case .wrongDocument(let expected, let got):
            return "doc: expected document \(expected), got \(got)"
        case .corruptSnapshot(let path):
            return "doc: \(path) and its backup are unreadable"
        case .corruptOpLog(let path, let line, let error):
            return "doc: read \(path) line \(line): \(error)"
        }
    }
}

/// One document directory: a snapshot plus a JSONL op log per document.
/// Snapshot writes are atomic and keep the previous snapshot as `.bak`.
///
/// Op appends can be buffered with `beginBatch`/`endBatch`: a chat delta
/// creates many small ops, and one append plus one fsync per batch is far
/// cheaper than one per op.
final class DocStore {
    let directory: String

    private let batchLock = NSLock()
    private var batchActive = false
    private var batchedOps: [String: [Op]] = [:]
    /// Diagnostic counter for tests: number of disk append+fsync flushes to
    /// `workspace.ops.jsonl`. Guarded by `batchLock`.
    private var workspaceFlushes = 0

    var workspaceFlushCount: Int {
        batchLock.lock()
        defer { batchLock.unlock() }
        return workspaceFlushes
    }

    init(directory: String) throws {
        guard !directory.isEmpty else { throw DocStoreError.emptyDirectory }
        try FileManager.default.createDirectory(
            atPath: directory,
            withIntermediateDirectories: true,
            attributes: [.posixPermissions: 0o700]
        )
        self.directory = directory
    }

    // MARK: - Workspace

    func saveWorkspace(_ workspace: WorkspaceDoc) throws {
        let data = try makeEncoder().encode(workspace.snapshot())
        let path = workspaceSnapshotPath
        try backupFile(path)
        try writeFileAtomic(path, data)
    }

    func loadWorkspace() throws -> WorkspaceDoc {
        let path = workspaceSnapshotPath
        var workspace = try loadSnapshot(path) {
            try makeDecoder().decode(WorkspaceDoc.self, from: $0)
        } ?? WorkspaceDoc(workspaceId: "", createdAt: 0)
        for op in try readWorkspaceOps() {
            try workspace.apply(op)
        }
        return workspace
    }

    func appendWorkspaceOp(_ op: Op) throws {
        guard op.doc == "workspace" else {
            throw DocStoreError.wrongDocument(expected: "workspace", got: op.doc)
        }
        try appendOps(workspaceOpsPath, [op])
    }

    /// Buffers a workspace op in memory without enabling global `batchActive`
    /// (so unrelated immediate writes like offline chat sends still fsync right
    /// away). `readWorkspaceOps()` merges the buffer, and `flushWorkspaceOps()`
    /// or `endBatch()` persists the coalesced batch in one append + one fsync.
    func bufferWorkspaceOp(_ op: Op) throws {
        guard op.doc == "workspace" else {
            throw DocStoreError.wrongDocument(expected: "workspace", got: op.doc)
        }
        batchLock.lock()
        defer { batchLock.unlock() }
        batchedOps[workspaceOpsPath, default: []].append(op)
    }

    /// Persists any buffered workspace ops in one append + one fsync.
    func flushWorkspaceOps() throws {
        batchLock.lock()
        defer { batchLock.unlock() }
        let path = workspaceOpsPath
        guard let ops = batchedOps[path], !ops.isEmpty else { return }
        try appendOpsLocked(path, ops)
        batchedOps.removeValue(forKey: path)
    }

    /// Buffers every subsequent op until `endBatch`. A streaming delta can
    /// produce dozens of ops; one file append and one fsync per batch keeps
    /// that work off the per-op path. Reads merge the buffer, so a sync
    /// session still sees the newest ops before they reach the log.
    func beginBatch() {
        batchLock.lock()
        defer { batchLock.unlock() }
        // Ops kept from a failed earlier batch stay at the front so the next
        // successful flush preserves their order.
        batchActive = true
    }

    func endBatch() throws {
        batchLock.lock()
        defer { batchLock.unlock() }
        batchActive = false
        var firstError: Error?
        for path in Array(batchedOps.keys) {
            guard let ops = batchedOps[path], !ops.isEmpty else { continue }
            do {
                try appendOpsLocked(path, ops)
                batchedOps.removeValue(forKey: path)
            } catch {
                // Keep the buffer for the next attempt; the caller reports
                // the failure and a later batch retries the same ops.
                if firstError == nil { firstError = error }
            }
        }
        if let firstError { throw firstError }
    }

    /// Drops buffered ops for a document that is being deleted or reset; its
    /// snapshot is gone, so replaying them into a fresh file would be wrong.
    func discardBatchedOps() {
        batchLock.lock()
        defer { batchLock.unlock() }
        batchedOps.removeAll()
    }

    func discardBatchedChatOps(_ id: String) {
        guard validChatID(id) else { return }
        batchLock.lock()
        defer { batchLock.unlock() }
        batchedOps.removeValue(forKey: chatOpsPath(id))
    }

    func readWorkspaceOps() throws -> [Op] {
        try readOps(workspaceOpsPath)
    }

    func compactWorkspace(_ workspace: WorkspaceDoc) throws {
        try saveWorkspace(workspace)
        try writeOps(workspaceOpsPath, workspace.pendingOps())
    }

    // MARK: - Chat

    func saveChat(_ chat: ChatDoc) throws {
        guard validChatID(chat.chatId) else { throw DocStoreError.invalidChatID(chat.chatId) }
        let data = try makeEncoder().encode(chat.snapshot())
        let path = chatSnapshotPath(chat.chatId)
        try backupFile(path)
        try writeFileAtomic(path, data)
    }

    func loadChat(_ id: String) throws -> ChatDoc {
        try loadChatWithOps(id).chat
    }

    /// Loads one chat document and returns the op log alongside it so callers
    /// do not read `chat-<id>.ops.jsonl` a second time for HLC/compaction stats.
    func loadChatWithOps(_ id: String) throws -> (chat: ChatDoc, ops: [Op]) {
        guard validChatID(id) else { throw DocStoreError.invalidChatID(id) }
        let path = chatSnapshotPath(id)
        var chat = try loadSnapshot(path) {
            try makeDecoder().decode(ChatDoc.self, from: $0)
        } ?? ChatDoc(chatId: id)
        let ops = try readChatOps(id)
        for op in ops {
            try chat.apply(op)
        }
        return (chat, ops)
    }

    // MARK: - Local chat index

    /// Reads `chat-index.json` when present and valid. Missing, corrupt, or
    /// mismatched-version files return nil so opening never fails because of
    /// the local index.
    func loadChatIndex() -> ChatIndexFile? {
        guard let data = try? readData(chatIndexPath),
              let file = try? makeDecoder().decode(ChatIndexFile.self, from: data),
              file.version == 1 else {
            return nil
        }
        return file
    }

    /// Atomically persists `chat-index.json` under `batchLock`. Refuses (and
    /// returns nil) whenever a batch is open or buffered ops remain, ensuring
    /// no persisted entry can describe a VV that has not reached disk.
    ///
    /// - `refreshStampIDs`: loaded chats whose stamps are freshly read from
    ///   disk inside `batchLock` (eliminating any TOCTOU race with `endBatch`).
    /// - `verifyStampIDs`: unloaded chats indexed off-lock whose pre-read
    ///   stamps must still match disk; mismatched entries are dropped rather
    ///   than persisted stale.
    func saveChatIndex(
        entries: [String: ChatIndexEntry],
        refreshStampIDs: Set<String>,
        verifyStampIDs: Set<String>
    ) throws -> [String: ChatIndexEntry]? {
        batchLock.lock()
        defer { batchLock.unlock() }
        let hasChatBatchedOps = batchedOps.contains { path, ops in
            path != workspaceOpsPath && !ops.isEmpty
        }
        guard !batchActive && !hasChatBatchedOps else {
            return nil
        }
        var finalized = entries
        for id in refreshStampIDs {
            guard validChatID(id), var entry = finalized[id] else { continue }
            let disk = chatDiskStampsLocked(id)
            if disk.usesBackupSnapshot {
                finalized.removeValue(forKey: id)
                continue
            }
            entry.snapshot = disk.snapshot
            entry.ops = disk.ops
            finalized[id] = entry
        }
        for id in verifyStampIDs {
            guard validChatID(id), let entry = finalized[id] else { continue }
            let disk = chatDiskStampsLocked(id)
            if disk.usesBackupSnapshot
                || disk.snapshot != entry.snapshot
                || disk.ops != entry.ops {
                finalized.removeValue(forKey: id)
            }
        }
        let file = ChatIndexFile(version: 1, chats: finalized)
        let data = try makeOpEncoder().encode(file)
        try writeFileAtomic(chatIndexPath, data)
        return finalized
    }

    func removeChatIndex() {
        batchLock.lock()
        defer { batchLock.unlock() }
        try? FileManager.default.removeItem(atPath: chatIndexPath)
    }

    func hasBatchedOps(forChat id: String) -> Bool {
        guard validChatID(id) else { return false }
        batchLock.lock()
        defer { batchLock.unlock() }
        return batchedOps[chatOpsPath(id)]?.isEmpty == false
    }

    /// Captures a chat's on-disk stamps under `batchLock` when no buffered ops
    /// are pending for that chat; returns nil if buffered ops exist.
    func captureChatStampsIfClean(_ id: String) -> ChatDiskStamps? {
        guard validChatID(id) else { return nil }
        batchLock.lock()
        defer { batchLock.unlock() }
        if batchedOps[chatOpsPath(id)]?.isEmpty == false {
            return nil
        }
        return chatDiskStampsLocked(id)
    }

    func chatStampsMatch(
        _ id: String,
        snapshot: ChatIndexFileStamp?,
        ops: ChatIndexFileStamp?
    ) -> Bool {
        guard validChatID(id) else { return false }
        let disk = chatDiskStampsLocked(id)
        if disk.usesBackupSnapshot { return false }
        return disk.snapshot == snapshot && disk.ops == ops
    }

    private func chatDiskStampsLocked(_ id: String) -> ChatDiskStamps {
        let snapPath = chatSnapshotPath(id)
        let snapStamp = Self.statFile(snapPath)
        let opsStamp = Self.statFile(chatOpsPath(id))
        let usesBackup = snapStamp == nil && Self.statFile(snapPath + ".bak") != nil
        return ChatDiskStamps(
            snapshot: snapStamp,
            ops: opsStamp,
            usesBackupSnapshot: usesBackup
        )
    }

    private static func statFile(_ path: String) -> ChatIndexFileStamp? {
        var info = stat()
        guard stat(path, &info) == 0 else { return nil }
        return ChatIndexFileStamp(
            ino: info.st_ino,
            bytes: info.st_size,
            mtimeSec: Int64(info.st_mtimespec.tv_sec),
            mtimeNsec: Int64(info.st_mtimespec.tv_nsec)
        )
    }

    func appendChatOp(_ id: String, _ op: Op) throws {
        guard validChatID(id) else { throw DocStoreError.invalidChatID(id) }
        let expected = "chat-\(id)"
        guard op.doc == expected else {
            throw DocStoreError.wrongDocument(expected: expected, got: op.doc)
        }
        try appendOps(chatOpsPath(id), [op])
    }

    func readChatOps(_ id: String) throws -> [Op] {
        guard validChatID(id) else { throw DocStoreError.invalidChatID(id) }
        return try readOps(chatOpsPath(id))
    }

    func compactChat(_ chat: ChatDoc) throws {
        try saveChat(chat)
        try writeOps(chatOpsPath(chat.chatId), chat.pendingOps())
    }

    // MARK: - Paths

    private var workspaceSnapshotPath: String {
        path("workspace.snapshot.json")
    }

    private var workspaceOpsPath: String {
        path("workspace.ops.jsonl")
    }

    private func chatSnapshotPath(_ id: String) -> String {
        path("chat-\(id).snapshot.json")
    }

    private func chatOpsPath(_ id: String) -> String {
        path("chat-\(id).ops.jsonl")
    }

    private var chatIndexPath: String {
        path("chat-index.json")
    }

    private func path(_ name: String) -> String {
        URL(fileURLWithPath: directory).appendingPathComponent(name).path
    }

    private func validChatID(_ id: String) -> Bool {
        !id.isEmpty && id != "." && id != ".." &&
            !id.contains("/") && !id.contains("\\") && !id.contains("..")
    }

    // MARK: - JSON

    private func makeEncoder() -> JSONEncoder {
        let encoder = JSONEncoder()
        encoder.keyEncodingStrategy = .convertToSnakeCase
        encoder.outputFormatting = [.prettyPrinted, .sortedKeys]
        return encoder
    }

    private func makeOpEncoder() -> JSONEncoder {
        let encoder = JSONEncoder()
        encoder.keyEncodingStrategy = .convertToSnakeCase
        encoder.outputFormatting = [.sortedKeys]
        return encoder
    }

    private func makeDecoder() -> JSONDecoder {
        let decoder = JSONDecoder()
        decoder.keyDecodingStrategy = .convertFromSnakeCase
        return decoder
    }

    // MARK: - Files

    /// Decodes `path`, falling back to its `.bak` copy. Returns nil only when
    /// neither file exists (a fresh document). A corrupt primary with a
    /// readable backup is moved to `.corrupt` before the backup is used, so
    /// the next save cannot copy it over the good backup.
    private func loadSnapshot<T>(
        _ path: String, decode: (Data) throws -> T
    ) throws -> T? {
        if let primary = try readData(path) {
            if let value = try? decode(primary) { return value }
            if let backup = try readData(path + ".bak"),
               let value = try? decode(backup) {
                try preserveCorrupt(path)
                return value
            }
            throw DocStoreError.corruptSnapshot(path)
        }
        if let backup = try readData(path + ".bak") {
            if let value = try? decode(backup) { return value }
            throw DocStoreError.corruptSnapshot(path)
        }
        return nil
    }

    private func readData(_ path: String) throws -> Data? {
        guard FileManager.default.fileExists(atPath: path) else { return nil }
        return try Data(contentsOf: URL(fileURLWithPath: path))
    }

    private func preserveCorrupt(_ path: String) throws {
        let corrupt = path + ".corrupt"
        if FileManager.default.fileExists(atPath: corrupt) {
            try FileManager.default.removeItem(atPath: corrupt)
        }
        try FileManager.default.moveItem(atPath: path, toPath: corrupt)
    }

    private func backupFile(_ path: String) throws {
        guard FileManager.default.fileExists(atPath: path) else { return }
        let data = try Data(contentsOf: URL(fileURLWithPath: path))
        try writeFileAtomic(path + ".bak", data)
    }

    private func writeFileAtomic(_ path: String, _ data: Data) throws {
        try data.write(to: URL(fileURLWithPath: path), options: .atomic)
        try? FileManager.default.setAttributes([.posixPermissions: 0o600], ofItemAtPath: path)
    }

    private func appendOps(_ path: String, _ ops: [Op]) throws {
        guard !ops.isEmpty else { return }
        batchLock.lock()
        defer { batchLock.unlock() }
        if batchActive {
            batchedOps[path, default: []].append(contentsOf: ops)
            return
        }
        if let pending = batchedOps[path], !pending.isEmpty {
            // Preserve strict op-log order when an immediate write arrives
            // while buffered ops for the same path are still waiting to flush.
            try appendOpsLocked(path, pending + ops)
            batchedOps.removeValue(forKey: path)
            return
        }
        try appendOpsLocked(path, ops)
    }

    /// Caller holds `batchLock`. Buffered ops are still in `batchedOps`, so a
    /// concurrent read sees them exactly once.
    private func appendOpsLocked(_ path: String, _ ops: [Op]) throws {
        guard !ops.isEmpty else { return }
        // A crash can leave a partial final line. Check only the last byte
        // here; the whole-log scan only runs for that rare torn tail.
        try repairTornTail(path)
        var data = Data()
        let encoder = makeOpEncoder()
        for op in ops {
            data.append(try encoder.encode(op))
            data.append(0x0A)
        }
        if !FileManager.default.fileExists(atPath: path) {
            FileManager.default.createFile(
                atPath: path, contents: nil, attributes: [.posixPermissions: 0o600]
            )
        }
        let handle = try FileHandle(forWritingTo: URL(fileURLWithPath: path))
        defer { try? handle.close() }
        _ = try handle.seekToEnd()
        try handle.write(contentsOf: data)
        // One fsync per batch, not per op.
        try handle.synchronize()
        if path == workspaceOpsPath {
            workspaceFlushes += 1
        }
    }

    /// A normal log always ends with a newline. Reading a single byte keeps
    /// the common path cheap; `repairOpLog` is the recovery path only.
    private func repairTornTail(_ path: String) throws {
        guard FileManager.default.fileExists(atPath: path) else { return }
        let url = URL(fileURLWithPath: path)
        let end: UInt64
        do {
            let handle = try FileHandle(forReadingFrom: url)
            defer { try? handle.close() }
            end = try handle.seekToEnd()
            guard end > 0 else { return }
            try handle.seek(toOffset: end - 1)
            if try handle.read(upToCount: 1) == Data([0x0A]) { return }
        }
        try repairOpLog(path)
    }

    private func readOps(_ path: String) throws -> [Op] {
        batchLock.lock()
        defer { batchLock.unlock() }
        var ops = try readOpsLocked(path)
        if let buffered = batchedOps[path], !buffered.isEmpty {
            ops.append(contentsOf: buffered)
        }
        return ops
    }

    private func readOpsLocked(_ path: String) throws -> [Op] {
        guard FileManager.default.fileExists(atPath: path) else { return [] }
        let data = try Data(contentsOf: URL(fileURLWithPath: path))
        guard !data.isEmpty else { return [] }
        let endsWithNewline = data.last == 0x0A
        let lines = String(decoding: data, as: UTF8.self)
            .split(separator: "\n", omittingEmptySubsequences: false)
        var last = -1
        for index in stride(from: lines.count - 1, through: 0, by: -1) {
            if !lines[index].allSatisfy({ $0.isWhitespace }) {
                last = index
                break
            }
        }
        var ops: [Op] = []
        for (index, line) in lines.enumerated() {
            if line.allSatisfy({ $0.isWhitespace }) { continue }
            do {
                ops.append(try makeDecoder().decode(Op.self, from: Data(line.utf8)))
            } catch let error {
                if index == last && !endsWithNewline {
                    // A crash can leave a partial final line; the snapshot plus
                    // the earlier ops are still a consistent state.
                    continue
                }
                throw DocStoreError.corruptOpLog(path: path, line: index + 1, underlying: error)
            }
        }
        return ops
    }

    private func repairOpLog(_ path: String) throws {
        guard FileManager.default.fileExists(atPath: path) else { return }
        let data = try Data(contentsOf: URL(fileURLWithPath: path))
        if data.isEmpty || data.last == 0x0A { return }
        let keep: Int
        if let lastNewline = data.lastIndex(of: 0x0A) {
            keep = data.prefix(through: lastNewline).count
        } else {
            keep = 0
        }
        let handle = try FileHandle(forWritingTo: URL(fileURLWithPath: path))
        defer { try? handle.close() }
        try handle.truncate(atOffset: UInt64(keep))
        try handle.synchronize()
    }

    private func writeOps(_ path: String, _ ops: [Op]) throws {
        // The snapshot that accompanies a compaction already carries every
        // applied op, so buffered ops for this path are superseded.
        batchLock.lock()
        defer { batchLock.unlock() }
        batchedOps.removeValue(forKey: path)
        if ops.isEmpty {
            try truncateFile(path)
            return
        }
        var data = Data()
        let encoder = makeOpEncoder()
        for op in ops {
            data.append(try encoder.encode(op))
            data.append(0x0A)
        }
        try writeFileAtomic(path, data)
    }

    private func truncateFile(_ path: String) throws {
        try Data().write(to: URL(fileURLWithPath: path), options: .atomic)
        try? FileManager.default.setAttributes([.posixPermissions: 0o600], ofItemAtPath: path)
    }
}
