import Foundation

/// Errors thrown by the local document service.
enum LocalDocsError: Error, LocalizedError {
    case emptyDirectory
    case invalidDeviceID(String)
    case invalidChatID(String)
    case unknownChat(String)
    case unknownItem(chatID: String, itemID: String)
    case invalidPayload(String)
    case unknownDocument(String)
    case snapshotStale(String)
    case adoptionRefused(String)
    case closed

    var errorDescription: String? {
        switch self {
        case .emptyDirectory:
            return "local docs: empty directory"
        case .invalidDeviceID(let path):
            return "local docs: \(path) does not hold 16 lowercase hex"
        case .invalidChatID(let id):
            return "local docs: invalid chat id \(id)"
        case .unknownChat(let id):
            return "local docs: unknown chat \(id)"
        case .unknownItem(let chatID, let itemID):
            return "local docs: chat \(chatID) has no item \(itemID)"
        case .invalidPayload(let message):
            return "local docs: \(message)"
        case .unknownDocument(let docID):
            return "local docs: document \(docID) is outside sync scope"
        case .snapshotStale(let docID):
            return "local docs: snapshot for \(docID) does not cover the local version vector"
        case .adoptionRefused(let message):
            return "local docs: \(message)"
        case .closed:
            return "local docs: service is closed"
        }
    }
}

/// One locally-authored user item kept across a workspace adoption. The row is
/// exported before the store is reset and re-appended under its original item
/// id so an offline message is never silently dropped (spec 7.2).
struct PreservedChatItem: Codable, Equatable {
    var chatId: String
    var itemId: String
    var kind: String
    var author: String
    var createdMs: Int64
    var text: String
    var fields: [String: JSONValue]
    var blobs: [BlobRef]
    var exec: Exec?
}

/// The durable adoption journal. It survives a crash between the reset and the
/// re-append; the next sync session restores it once the host workspace image
/// is in place.
struct PendingAdoption: Codable, Equatable {
    var workspaceId: String
    var items: [PreservedChatItem]
}

/// A chat deleted on another device but kept readable on this phone. It is a
/// local-only sidecar: it never enters the CRDT, sync or upload. The fields are
/// the projection metadata the list needs after the workspace row tombstoned.
struct RetainedChat: Codable, Equatable {
    var id: String
    var title: String
    var projectId: String
    var projectName: String
    var hostId: String
    var hostName: String
    var createdMs: Int64
    var updatedMs: Int64
    var deletedAt: Int64
    var deletedBy: String
    var deletedByName: String?
}

/// The sidecar file's envelope. `version` lets a future build migrate the
/// list instead of misreading it.
struct RetainedDeletionsFile: Codable, Equatable {
    var version: Int
    var chats: [RetainedChat]
}

/// One caller-facing transcript row, projected from a chat document.
/// `id` is the document item id; text is already materialized.
struct LocalChatItem {
    let id: String
    let kind: String
    let author: String
    let hlc: HLC
    let createdMs: Int64
    let text: String
    let textChunks: [TextChunk]
    let fields: [String: JSONValue]
    let blobs: [BlobRef]
    let exec: Exec?
    /// The effective permission state. A card still `pending` when the
    /// document was loaded is expired: only the live sidecar could answer it.
    let permissionState: String?

    func string(_ field: String) -> String? {
        guard let value = fields[field], case .string(let text) = value else { return nil }
        return text
    }

    func bool(_ field: String) -> Bool? {
        guard let value = fields[field], case .bool(let flag) = value else { return nil }
        return flag
    }

    func int(_ field: String) -> Int? {
        guard let value = fields[field] else { return nil }
        switch value {
        case .int(let number):
            return number
        case .double(let number):
            return Int(number)
        default:
            return nil
        }
    }
}

/// The local document service: one workspace document plus one chat document
/// per chat, stored in a private directory through `DocStore`. It mirrors the
/// desktop local-docs semantics (spec 7.3, 7.4, 10.1) and never talks to hc or
/// the network. Every method is safe to call from the main actor; an internal
/// lock serializes the single writer.
final class LocalDocs: @unchecked Sendable {
    /// Default thresholds from spec 10.1: 4096 applied ops or 4 MiB.
    static let defaultCompactOpLimit = 4_096
    static let defaultCompactByteLimit: Int64 = 4 << 20

    let directory: URL
    /// The bytes behind chat-document blob refs. It lives beside the docs
    /// directory, never inside a snapshot, and is safe to call off the docs
    /// lock.
    let blobs: BlobStore
    let deviceID: String
    /// Whether this instance eagerly loaded chat documents on open.
    let loadsChatsOnOpen: Bool
    /// The workspace id, read under the same lock as every writer. A sync
    /// trigger must never observe the previous workspace while an adoption
    /// reset is installing the new one.
    var workspaceID: String {
        lock.lock()
        defer { lock.unlock() }
        return workspace.workspaceId
    }
    /// Chat documents that could not be read at open. The rest of the local
    /// layer stays usable and the damaged document keeps failing on access.
    private(set) var loadWarning: String?

    private let store: DocStore
    private let now: () -> Int64
    private let compactOpLimit: Int
    private let compactByteLimit: Int64
    private let lock = NSLock()

    private var workspace: WorkspaceDoc
    private var chats: [String: ChatDoc] = [:]
    private var workspaceOps: Int
    private var workspaceBytes: Int64
    private var chatOps: [String: Int] = [:]
    private var chatBytes: [String: Int64] = [:]
    /// The local hybrid logical clock. It starts above every HLC in the
    /// loaded snapshots and op logs, so a wall-clock rollback cannot make a
    /// new op lose an LWW comparison.
    private var hlc = HLC(ms: 0, counter: 0)
    private var closed = false
    /// Chats deleted on another device and kept locally as read-only copies.
    /// Persisted separately from the CRDT in `retained-deletions.json`.
    private var retained: [String: RetainedChat] = [:]
    /// Nesting depth of `withBatchedWrites`; guarded by `lock`.
    private var batchDepth = 0
    /// Local-only summary index loaded from `chat-index.json`; guarded by `lock`.
    private var chatIndex: [String: ChatIndexEntry] = [:]
    /// Loaded chats whose index entry needs derived fields & fresh disk stamps.
    private var dirtyIndexChatIDs: Set<String> = []
    /// Unloaded chats indexed via off-lock scan whose pre-read stamps must be
    /// verified before persisting.
    private var scannedIndexChatIDs: Set<String> = []
    private var indexDirty = false
    private var indexFlushPending = false
    /// Diagnostic counter for tests and benchmarks: number of times a chat
    /// document was decoded from disk.
    private var diskChatReads = 0

    /// Number of chat documents currently materialized in memory.
    var loadedChatCount: Int {
        lock.lock()
        defer { lock.unlock() }
        return chats.count
    }

    /// Chat IDs currently materialized in memory.
    var loadedChatIDs: Set<String> {
        lock.lock()
        defer { lock.unlock() }
        return Set(chats.keys)
    }

    /// Total chat document disk decodes performed by this `LocalDocs` instance.
    var diskChatReadCount: Int {
        lock.lock()
        defer { lock.unlock() }
        return diskChatReads
    }

    /// Total disk append+fsync flushes performed on `workspace.ops.jsonl`.
    var workspaceDiskFlushCount: Int {
        store.workspaceFlushCount
    }

    /// Empty means the phone just wrote the row; queued and waiting_blob are
    /// states the host has not finished with. Terminal states need no bytes.
    static func isQueuedExecState(_ state: String?) -> Bool {
        guard let state else { return true }
        return state.isEmpty || state == "queued" || state == "waiting_blob"
    }

    /// `Application Support/JijmMobile/docs`, the phone's private document
    /// directory (spec 10.1).
    static func defaultDirectory() -> URL {
        let base = FileManager.default
            .urls(for: .applicationSupportDirectory, in: .userDomainMask).first
            ?? FileManager.default.temporaryDirectory
        return base
            .appendingPathComponent("JijmMobile", isDirectory: true)
            .appendingPathComponent("docs", isDirectory: true)
    }

    convenience init(loadChatsOnOpen: Bool = true) throws {
        try self.init(
            directory: Self.defaultDirectory(),
            loadChatsOnOpen: loadChatsOnOpen
        )
    }

    init(
        directory: URL,
        now: @escaping () -> Int64 = { Int64(Date().timeIntervalSince1970 * 1000) },
        compactOpLimit: Int = LocalDocs.defaultCompactOpLimit,
        compactByteLimit: Int64 = LocalDocs.defaultCompactByteLimit,
        loadChatsOnOpen: Bool = true
    ) throws {
        guard !directory.path.isEmpty else { throw LocalDocsError.emptyDirectory }
        try FileManager.default.createDirectory(
            at: directory,
            withIntermediateDirectories: true,
            attributes: [.posixPermissions: 0o700]
        )
        try? FileManager.default.setAttributes(
            [.posixPermissions: 0o700], ofItemAtPath: directory.path
        )

        let store = try DocStore(directory: directory.path)
        let deviceID = try Self.loadOrCreateDeviceID(in: directory)

        var workspace = try store.loadWorkspace()
        let newWorkspace = workspace.workspaceId.isEmpty
        if newWorkspace {
            workspace.workspaceId = Self.newHexID()
            if workspace.createdAt == 0 {
                workspace.createdAt = now()
            }
        }
        let workspaceOps = try store.readWorkspaceOps()

        self.directory = directory
        self.blobs = BlobStore(
            directory: directory.appendingPathComponent("blobs", isDirectory: true)
        )
        self.store = store
        self.deviceID = deviceID
        self.loadsChatsOnOpen = loadChatsOnOpen
        self.workspace = workspace
        self.now = now
        self.compactOpLimit = compactOpLimit
        self.compactByteLimit = compactByteLimit
        self.workspaceOps = workspaceOps.count
        self.workspaceBytes = Self.byteCount(workspaceOps)

        observeWorkspace(workspace)
        for op in workspaceOps {
            observeHLC(op.hlc)
        }
        // Load before chat documents: a retained chat still has a deleted
        // workspace row, and `loadChats` must not prune its readable files.
        loadRetainedChats()
        loadChatIndexLocked()
        if loadChatsOnOpen {
            try loadChats()
        } else {
            pruneDeletedChatFilesOnOpenLocked()
        }

        if self.workspace.hosts[deviceID] == nil {
            var payload = Payload()
            payload.id = deviceID
            payload.name = Self.localHostname()
            payload.kind = "ios"
            payload.lastSeenMs = now()
            try appendWorkspaceOp("host.upsert", payload)
        }
        if newWorkspace {
            // Persist the identity now, not only at close: a crash before the
            // first clean quit must not make the next open mint a new id.
            try store.saveWorkspace(self.workspace)
        }
    }

    // MARK: - Lifecycle

    /// Saves the workspace and every loaded chat snapshot. Idempotent.
    func close() throws {
        lock.lock()
        defer { lock.unlock() }
        if closed { return }
        closed = true
        var firstError: Error?
        do {
            try store.endBatch()
        } catch {
            firstError = error
        }
        do {
            try store.saveWorkspace(workspace)
        } catch {
            firstError = error
        }
        for id in chats.keys.sorted() {
            guard let chat = chats[id] else { continue }
            do {
                try store.saveChat(chat)
                markChatIndexDirtyLocked(id)
            } catch {
                if firstError == nil { firstError = error }
            }
        }
        // Flush the index AFTER saving snapshots so the persisted stamps match
        // the freshly written snapshot files.
        _ = flushChatIndexLocked()
        if let firstError { throw firstError }
    }

    // MARK: - Workspace projection

    /// A materialized copy of the workspace document without pending ops.
    func workspaceSnapshot() -> WorkspaceDoc {
        lock.lock()
        defer { lock.unlock() }
        return workspace.snapshot()
    }

    // MARK: - Project metadata

    struct WorkspaceProjectUpsert: Sendable {
        var id: String
        var name: String?
        var path: String?
        var hostID: String?
        var correctHostID: String?
    }

    struct WorkspaceChatUpsert: Sendable {
        var id: String
        var title: String?
        var projectID: String?
        var hostID: String?
        var correctHostID: String?
        var role: String?
        var botID: String?
        var updatedAt: Int64?
    }

    /// Applies a batch of live project rows under one lock, updating in-memory
    /// workspace state immediately while buffering disk ops for background
    /// flush. Returns true when at least one workspace op was produced.
    @discardableResult
    func applyWorkspaceProjectsBuffered(_ items: [WorkspaceProjectUpsert]) throws -> Bool {
        lock.lock()
        defer { lock.unlock() }
        try ensureOpen()
        var wroteAny = false
        for item in items {
            if try upsertProjectLocked(
                id: item.id,
                name: item.name,
                path: item.path,
                hostID: item.hostID,
                createdAt: nil,
                buffered: true
            ) {
                wroteAny = true
            }
            if let correctHostID = item.correctHostID,
               try correctProjectHostLocked(id: item.id, to: correctHostID, buffered: true) {
                wroteAny = true
            }
        }
        return wroteAny
    }

    /// Applies a batch of live chat rows under one lock, updating in-memory
    /// workspace state immediately while buffering disk ops for background
    /// flush. Returns whether any op was produced plus each chat's resolved
    /// `hostId` so callers avoid taking a second `workspaceSnapshot()`.
    func applyWorkspaceChatsBuffered(
        _ items: [WorkspaceChatUpsert]
    ) throws -> (wroteAny: Bool, hostIDs: [String: String]) {
        lock.lock()
        defer { lock.unlock() }
        try ensureOpen()
        var wroteAny = false
        var hostIDs: [String: String] = [:]
        hostIDs.reserveCapacity(items.count)
        for item in items {
            if try upsertChatLocked(
                id: item.id,
                title: item.title,
                projectID: item.projectID,
                hostID: item.hostID,
                model: nil,
                effort: nil,
                mode: nil,
                role: item.role,
                botID: item.botID,
                fallbackToProjectHost: false,
                createdAt: nil,
                updatedAt: item.updatedAt,
                buffered: true
            ) {
                wroteAny = true
            }
            if let correctHostID = item.correctHostID,
               try correctChatHostLocked(id: item.id, to: correctHostID, buffered: true) {
                wroteAny = true
            }
            if let stored = workspace.chats[item.id] {
                hostIDs[item.id] = stored.hostId
            }
        }
        return (wroteAny, hostIDs)
    }

    /// Writes only the fields that changed. `host_id` and `created_at` are
    /// creation-time fields and are ignored on an existing project.
    func upsertProject(
        id: String,
        name: String? = nil,
        path: String? = nil,
        hostID: String? = nil,
        createdAt: Int64? = nil
    ) throws {
        lock.lock()
        defer { lock.unlock() }
        try ensureOpen()
        _ = try upsertProjectLocked(
            id: id, name: name, path: path, hostID: hostID, createdAt: createdAt, buffered: false
        )
    }

    @discardableResult
    private func upsertProjectLocked(
        id: String,
        name: String?,
        path: String?,
        hostID: String?,
        createdAt: Int64?,
        buffered: Bool
    ) throws -> Bool {
        guard !id.isEmpty else { throw LocalDocsError.invalidPayload("project id is empty") }

        if let existing = workspace.projects[id] {
            guard !existing.deleted else { return false }
            var payload = Payload()
            payload.id = id
            var changed = false
            if let name, name != existing.name {
                payload.name = name
                changed = true
            }
            if let path, path != existing.path {
                payload.path = path
                changed = true
            }
            if changed {
                try appendWorkspaceOp("project.upsert", payload, buffered: buffered)
                return true
            }
            return false
        }

        var payload = Payload()
        payload.id = id
        payload.hostId = hostID
        payload.name = name ?? ""
        payload.path = path ?? ""
        payload.createdAt = createdAt ?? now()
        try appendWorkspaceOp("project.upsert", payload, buffered: buffered)
        return true
    }

    @discardableResult
    func correctProjectHost(id: String, to hostID: String) throws -> Bool {
        lock.lock()
        defer { lock.unlock() }
        try ensureOpen()
        return try correctProjectHostLocked(id: id, to: hostID, buffered: false)
    }

    @discardableResult
    private func correctProjectHostLocked(
        id: String, to hostID: String, buffered: Bool
    ) throws -> Bool {
        guard !id.isEmpty, !hostID.isEmpty else { return false }
        guard let existing = workspace.projects[id], !existing.deleted else { return false }
        guard isClientDeviceHost(existing.hostId), existing.hostId != hostID else { return false }
        var payload = Payload()
        payload.id = id
        payload.hostId = hostID
        try appendWorkspaceOp("project.upsert", payload, buffered: buffered)
        return true
    }

    /// A grow-only tombstone. A deleted project never revives.
    func deleteProject(id: String) throws {
        lock.lock()
        defer { lock.unlock() }
        try ensureOpen()
        guard !id.isEmpty else { throw LocalDocsError.invalidPayload("project id is empty") }
        if let existing = workspace.projects[id], existing.deleted { return }
        var payload = Payload()
        payload.id = id
        try appendWorkspaceOp("project.delete", payload)
    }

    // MARK: - Chat metadata

    func updateChatPresentation(id: String, title: String? = nil, archivedAt: Int64? = nil) throws {
        lock.lock()
        defer { lock.unlock() }
        try ensureOpen()
        guard let chat = workspace.chats[id], !chat.deleted else {
            throw LocalDocsError.invalidPayload("chat is unavailable")
        }
        var payload = Payload()
        payload.id = id
        if let title, title != chat.title {
            payload.title = title
            payload.autoTitle = false
        }
        if let archivedAt, archivedAt != (chat.archivedAt ?? 0) {
            payload.archivedAt = archivedAt
        }
        guard payload.title != nil || payload.archivedAt != nil else { return }
        try appendWorkspaceOp("chat.upsert", payload)
    }

    /// Writes only the fields that changed. `host_id` and `created_at` are
    /// creation-time fields and are ignored on an existing chat.
    func upsertChat(
        id: String,
        title: String? = nil,
        projectID: String? = nil,
        hostID: String? = nil,
        model: String? = nil,
        effort: String? = nil,
        mode: String? = nil,
        role: String? = nil,
        botID: String? = nil,
        fallbackToProjectHost: Bool = true,
        createdAt: Int64? = nil,
        updatedAt: Int64? = nil
    ) throws {
        lock.lock()
        defer { lock.unlock() }
        try ensureOpen()
        _ = try upsertChatLocked(
            id: id, title: title, projectID: projectID, hostID: hostID,
            model: model, effort: effort, mode: mode, role: role, botID: botID,
            fallbackToProjectHost: fallbackToProjectHost,
            createdAt: createdAt, updatedAt: updatedAt,
            buffered: false
        )
    }

    @discardableResult
    private func upsertChatLocked(
        id: String,
        title: String?,
        projectID: String?,
        hostID: String?,
        model: String?,
        effort: String?,
        mode: String?,
        role: String?,
        botID: String?,
        fallbackToProjectHost: Bool,
        createdAt: Int64?,
        updatedAt: Int64?,
        buffered: Bool
    ) throws -> Bool {
        guard !id.isEmpty else { throw LocalDocsError.invalidPayload("chat id is empty") }

        if let existing = workspace.chats[id] {
            guard !existing.deleted else { return false }
            var payload = Payload()
            payload.id = id
            var changed = false
            if let title, title != existing.title {
                payload.title = title
                changed = true
            }
            if let projectID, projectID != existing.projectId {
                payload.projectId = projectID
                changed = true
            }
            if let model, model != existing.model {
                payload.model = model
                changed = true
            }
            if let effort, effort != existing.effort {
                payload.effort = effort
                changed = true
            }
            if let mode, mode != existing.mode {
                payload.mode = mode
                changed = true
            }
            if let role, role != existing.role {
                payload.role = role
                changed = true
            }
            if let botID, botID != existing.botId {
                payload.botId = botID
                changed = true
            }
            if let updatedAt, updatedAt != existing.updatedAt {
                payload.updatedAt = updatedAt
                changed = true
            }
            if changed {
                try appendWorkspaceOp("chat.upsert", payload, buffered: buffered)
                return true
            }
            return false
        }

        let created = createdAt ?? now()
        var payload = Payload()
        payload.id = id
        payload.hostId = fallbackToProjectHost
            ? (hostID ?? chatHost(projectID ?? ""))
            : hostID
        payload.title = title ?? ""
        payload.projectId = projectID ?? ""
        payload.model = model ?? ""
        payload.effort = effort ?? ""
        payload.mode = mode ?? ""
        payload.role = role
        payload.botId = botID
        payload.createdAt = created
        payload.updatedAt = updatedAt ?? created
        try appendWorkspaceOp("chat.upsert", payload, buffered: buffered)
        return true
    }

    @discardableResult
    func correctChatHost(id: String, to hostID: String) throws -> Bool {
        lock.lock()
        defer { lock.unlock() }
        try ensureOpen()
        return try correctChatHostLocked(id: id, to: hostID, buffered: false)
    }

    @discardableResult
    private func correctChatHostLocked(
        id: String, to hostID: String, buffered: Bool
    ) throws -> Bool {
        guard !id.isEmpty, !hostID.isEmpty else { return false }
        guard let existing = workspace.chats[id], !existing.deleted else { return false }
        guard isClientDeviceHost(existing.hostId), existing.hostId != hostID else { return false }
        var payload = Payload()
        payload.id = id
        payload.hostId = hostID
        try appendWorkspaceOp("chat.upsert", payload, buffered: buffered)
        return true
    }

    private func isClientDeviceHost(_ hostID: String) -> Bool {
        guard !hostID.isEmpty else { return false }
        if hostID == deviceID { return true }
        return workspace.hosts[hostID]?.kind == "ios"
    }

    /// A grow-only tombstone. The chat's local snapshot, backup and op log are
    /// removed with it.
    func deleteChat(id: String) throws {
        lock.lock()
        defer { lock.unlock() }
        try ensureOpen()
        guard Self.validChatID(id) else { throw LocalDocsError.invalidChatID(id) }

        if workspace.chats[id]?.deleted != true {
            var payload = Payload()
            payload.id = id
            try appendWorkspaceOp("chat.delete", payload)
        }
        if retained.removeValue(forKey: id) != nil {
            try? persistRetainedLocked()
        }
        chats.removeValue(forKey: id)
        chatOps.removeValue(forKey: id)
        chatBytes.removeValue(forKey: id)
        removeChatIndexEntryLocked(id)
        store.discardBatchedChatOps(id)
        removeChatFiles(id)
    }

    /// Retained chats in stable newest-first order: most recent activity,
    /// then id.
    func retainedChats() -> [RetainedChat] {
        lock.lock()
        defer { lock.unlock() }
        return retainedChatsLocked()
    }

    func isRetained(id: String) -> Bool {
        lock.lock()
        defer { lock.unlock() }
        return retained[id] != nil
    }

    /// The person's explicit “clear local copy”: drop the sidecar record and
    /// the local document. No new op is written; the remote tombstone already
    /// lives in the CRDT.
    func clearRetainedChat(id: String) throws {
        lock.lock()
        defer { lock.unlock() }
        try ensureOpen()
        guard Self.validChatID(id) else { throw LocalDocsError.invalidChatID(id) }
        guard retained.removeValue(forKey: id) != nil else { return }
        try persistRetainedLocked()
        chats.removeValue(forKey: id)
        chatOps.removeValue(forKey: id)
        chatBytes.removeValue(forKey: id)
        removeChatIndexEntryLocked(id)
        store.discardBatchedChatOps(id)
        removeChatFiles(id)
    }

    private func retainedChatsLocked() -> [RetainedChat] {
        retained.values.sorted {
            if $0.updatedMs != $1.updatedMs { return $0.updatedMs > $1.updatedMs }
            return $0.id < $1.id
        }
    }

    private var retainedDeletionsURL: URL {
        directory.appendingPathComponent("retained-deletions.json")
    }

    private func persistRetainedLocked() throws {
        guard !retained.isEmpty else {
            try? FileManager.default.removeItem(at: retainedDeletionsURL)
            return
        }
        let file = RetainedDeletionsFile(version: 1, chats: retainedChatsLocked())
        let data = try Self.syncSnapshotEncoder().encode(file)
        try data.write(to: retainedDeletionsURL, options: .atomic)
        try? FileManager.default.setAttributes(
            [.posixPermissions: 0o600],
            ofItemAtPath: retainedDeletionsURL.path
        )
    }

    /// Reads the sidecar and drops entries that no longer describe a readable
    /// local document, or whose workspace row is live again after a crash
    /// left a half-written file.
    private func loadRetainedChats() {
        // No sidecar means this phone never retained a remote deletion; do
        // not invent records from workspace history.
        guard FileManager.default.fileExists(atPath: retainedDeletionsURL.path) else {
            return
        }
        guard let data = try? Data(contentsOf: retainedDeletionsURL),
              let file = try? Self.syncSnapshotDecoder()
                .decode(RetainedDeletionsFile.self, from: data),
              file.version == 1 else {
            recoverRetainedChatsFromTombstones()
            return
        }
        let documents = Set((try? Self.chatDocumentIDs(in: directory)) ?? [])
        var loaded: [String: RetainedChat] = [:]
        for chat in file.chats where documents.contains(chat.id) {
            if workspace.chats[chat.id]?.deleted == false { continue }
            loaded[chat.id] = chat
        }
        retained = loaded
        if loaded.count != file.chats.count {
            try? persistRetainedLocked()
        }
    }

    /// The sidecar exists but cannot be read, decoded or versioned. Rebuild
    /// it from remote tombstones that still have a local document, so the
    /// following load/prune keeps those readable copies instead of deleting
    /// them. A failed rewrite is not fatal: the in-memory set keeps them for
    /// this process and the next open recovers the same way.
    private func recoverRetainedChatsFromTombstones() {
        var recovered: [String: RetainedChat] = [:]
        for (id, meta) in workspace.chats where meta.deleted {
            guard let stamp = meta.fields?["deleted"],
                  stamp.device != deviceID else { continue }
            guard chatDocumentExists(id) else { continue }
            recovered[id] = makeRetainedChat(
                id: id, meta: meta,
                deletedAt: stamp.hlc.ms, deletedBy: stamp.device
            )
        }
        retained = recovered
        try? persistRetainedLocked()
    }

    private func chatDocumentExists(_ chatID: String) -> Bool {
        guard Self.validChatID(chatID) else { return false }
        return [
            "chat-\(chatID).snapshot.json",
            "chat-\(chatID).snapshot.json.bak",
            "chat-\(chatID).ops.jsonl",
        ].contains {
            FileManager.default.fileExists(
                atPath: directory.appendingPathComponent($0).path
            )
        }
    }

    /// The host-owned session id. Requires a live chat metadata row.
    func setChatSession(id: String, sessionID: String) throws {
        lock.lock()
        defer { lock.unlock() }
        try ensureOpen()
        guard let existing = workspace.chats[id], !existing.deleted else {
            throw LocalDocsError.unknownChat(id)
        }
        guard existing.sessionId != sessionID else { return }
        var payload = Payload()
        payload.id = id
        payload.sessionId = sessionID
        try appendWorkspaceOp("chat.session", payload)
    }

    // MARK: - Chat items

    /// Whether the chat document holds an item. A missing document reads as
    /// empty rather than an error.
    func chatItemExists(_ chatID: String, itemID: String) throws -> Bool {
        lock.lock()
        defer { lock.unlock() }
        try ensureOpen()
        guard Self.validChatID(chatID) else { throw LocalDocsError.invalidChatID(chatID) }
        return try chatDocument(chatID).items[itemID] != nil
    }

    /// Loads one chat's transcript ordered by `(hlc, author, item id)` with
    /// materialized text and the effective permission state.
    func loadChatItems(_ chatID: String) throws -> [LocalChatItem] {
        lock.lock()
        defer { lock.unlock() }
        try ensureOpen()
        guard Self.validChatID(chatID) else { throw LocalDocsError.invalidChatID(chatID) }
        let chat = try chatDocument(chatID)
        let entries = chat.items.map { (id: $0.key, item: $0.value) }
        let ordered = entries.sorted { left, right in
            let comparison = left.item.hlc.compare(right.item.hlc)
            if comparison != 0 { return comparison < 0 }
            if left.item.author != right.item.author {
                return left.item.author < right.item.author
            }
            return left.id < right.id
        }
        return ordered.map { Self.project(itemID: $0.id, item: $0.item) }
    }

    /// Appends one row and its initial text, blobs and LWW fields. The
    /// returned id is the document item id, reused when `id` is supplied.
    ///
    /// `textAsOverride` stores the text in the LWW `text_override` field
    /// instead of this device's chunk stream. A row projected from a peer's
    /// live event uses it: the peer already carries a chunk for the same item
    /// id, and two chunks would concatenate into duplicated text after sync.
    @discardableResult
    func appendChatItem(
        _ chatID: String,
        id: String? = nil,
        kind: String,
        author: String? = nil,
        createdMs: Int64? = nil,
        text: String? = nil,
        blobs: [BlobRef] = [],
        fields: [String: JSONValue] = [:],
        textAsOverride: Bool = false
    ) throws -> String {
        lock.lock()
        defer { lock.unlock() }
        try ensureOpen()
        try ensureWritableChat(chatID)

        let itemID = id ?? Self.newHexID()
        var add = Payload()
        add.id = itemID
        add.kind = kind
        add.author = author ?? deviceID
        add.createdMs = createdMs ?? now()
        try appendChatOp(chatID, "item.add", add)

        if let text, !text.isEmpty {
            if textAsOverride {
                var field = Payload()
                field.id = itemID
                field.field = "text_override"
                field.value = .string(text)
                try appendChatOp(chatID, "item.field", field)
            } else {
                var chunk = Payload()
                chunk.id = itemID
                chunk.device = deviceID
                chunk.seq = 1
                chunk.text = text
                try appendChatOp(chatID, "item.text", chunk)
            }
        }

        for blob in blobs {
            var payload = Payload()
            payload.id = itemID
            payload.blobId = blob.blobId
            payload.name = blob.name
            payload.mediaType = blob.mediaType
            payload.w = blob.w
            payload.h = blob.h
            try appendChatOp(chatID, "item.blob", payload)
        }

        for name in fields.keys.sorted() {
            var payload = Payload()
            payload.id = itemID
            payload.field = name
            payload.value = fields[name]
            try appendChatOp(chatID, "item.field", payload)
        }
        return itemID
    }

    /// Appends only the suffix when the text grows; any other change becomes
    /// the LWW `text_override` field, so a rewrite never duplicates the
    /// materialized text.
    ///
    /// `asOverride` always writes the LWW field, growth included. A row
    /// authored by another device uses it: a suffix chunk would sit beside
    /// the peer's chunk for the same item id and materialize twice.
    func setChatItemText(
        _ chatID: String, itemID: String, text: String, asOverride: Bool = false
    ) throws {
        lock.lock()
        defer { lock.unlock() }
        try ensureOpen()
        try ensureWritableChat(chatID)
        let chat = try chatDocument(chatID)
        guard let item = chat.items[itemID] else {
            throw LocalDocsError.unknownItem(chatID: chatID, itemID: itemID)
        }
        let current = Self.materializedText(item)
        if text == current { return }

        let overridden = item.fields?["text_override"] != nil
        if !asOverride, !overridden, text.hasPrefix(current) {
            let suffix = String(text.dropFirst(current.count))
            if !suffix.isEmpty {
                var payload = Payload()
                payload.id = itemID
                payload.device = deviceID
                payload.seq = Self.nextTextSeq(item, device: deviceID)
                payload.text = suffix
                try appendChatOp(chatID, "item.text", payload)
                return
            }
        }

        var payload = Payload()
        payload.id = itemID
        payload.field = "text_override"
        payload.value = .string(text)
        try appendChatOp(chatID, "item.field", payload)
    }

    /// The stored row's author, nil when the document has no such item. The
    /// live projection uses it to tell this phone's queued rows (which keep
    /// their chunk stream) from rows another device authored.
    func chatItemAuthor(_ chatID: String, itemID: String) throws -> String? {
        lock.lock()
        defer { lock.unlock() }
        try ensureOpen()
        guard Self.validChatID(chatID) else { throw LocalDocsError.invalidChatID(chatID) }
        return try chatDocument(chatID).items[itemID]?.author
    }

    /// Updates several LWW fields in one call, one op per field.
    func setChatItemFields(
        _ chatID: String, itemID: String, fields: [String: JSONValue]
    ) throws {
        lock.lock()
        defer { lock.unlock() }
        try ensureOpen()
        try ensureWritableChat(chatID)
        let chat = try chatDocument(chatID)
        guard let item = chat.items[itemID] else {
            throw LocalDocsError.unknownItem(chatID: chatID, itemID: itemID)
        }
        for name in fields.keys.sorted() {
            // Full chat snapshots repeat every field. Writing an equal value
            // would append an op per field on every snapshot; skip it.
            if let current = item.fields?[name]?.value, current == fields[name] {
                continue
            }
            var payload = Payload()
            payload.id = itemID
            payload.field = name
            payload.value = fields[name]
            try appendChatOp(chatID, "item.field", payload)
        }
    }

    /// Appends one attachment reference. Duplicate blob ids are ignored by
    /// the document core.
    func appendChatItemBlob(
        _ chatID: String,
        itemID: String,
        blobID: String,
        name: String? = nil,
        mediaType: String? = nil,
        w: Int? = nil,
        h: Int? = nil
    ) throws {
        lock.lock()
        defer { lock.unlock() }
        try ensureOpen()
        try ensureWritableChat(chatID)
        guard !blobID.isEmpty else {
            throw LocalDocsError.invalidPayload("blob id is empty")
        }
        let chat = try chatDocument(chatID)
        guard chat.items[itemID] != nil else {
            throw LocalDocsError.unknownItem(chatID: chatID, itemID: itemID)
        }
        var payload = Payload()
        payload.id = itemID
        payload.blobId = blobID
        payload.name = name
        payload.mediaType = mediaType
        payload.w = w
        payload.h = h
        try appendChatOp(chatID, "item.blob", payload)
    }

    /// Host-owned execution state of one item.
    func setChatItemExec(
        _ chatID: String,
        itemID: String,
        state: String,
        hostID: String? = nil,
        attempt: Int? = nil,
        error: String? = nil
    ) throws {
        lock.lock()
        defer { lock.unlock() }
        try ensureOpen()
        try ensureWritableChat(chatID)
        let chat = try chatDocument(chatID)
        guard chat.items[itemID] != nil else {
            throw LocalDocsError.unknownItem(chatID: chatID, itemID: itemID)
        }
        var payload = Payload()
        payload.itemId = itemID
        payload.state = state
        payload.hostId = hostID
        payload.attempt = attempt
        payload.error = error
        try appendChatOp(chatID, "item.exec", payload)
    }

    /// Explicit retry: re-queues the item without copying its text.
    func retryChatItem(_ chatID: String, itemID: String, attempt: Int) throws {
        lock.lock()
        defer { lock.unlock() }
        try ensureOpen()
        try ensureWritableChat(chatID)
        let chat = try chatDocument(chatID)
        guard chat.items[itemID] != nil else {
            throw LocalDocsError.unknownItem(chatID: chatID, itemID: itemID)
        }
        var payload = Payload()
        payload.itemId = itemID
        payload.attempt = attempt
        try appendChatOp(chatID, "item.retry", payload)
    }

    // MARK: - Sync protocol surface (spec 8.2, 10.1)

    /// The workspace document's sync id. Chat documents are "chat-" + chat id.
    static let syncWorkspaceDocID = "workspace"

    /// Documents this store announces to a peer: the workspace first, then
    /// every non-deleted chat with a live workspace row that can be read.
    /// A chat document without a row is outside sync scope.
    func syncDocumentIDs() throws -> [String] {
        try syncDocumentIDs(forHost: nil)
    }

    /// Documents this store announces to one paired host: the workspace plus
    /// live, readable chats whose workspace row names that host (spec 8.4).
    /// A chat bound to another host is that host's document, not this
    /// session's business. Nil or empty `hostID` keeps the legacy list.
    func syncDocumentIDs(forHost hostID: String?) throws -> [String] {
        lock.lock()
        defer { lock.unlock() }
        try ensureOpen()
        var ids = [Self.syncWorkspaceDocID]
        for (id, meta) in workspace.chats where !meta.deleted {
            if let hostID, !hostID.isEmpty, meta.hostId != hostID { continue }
            ids.append("chat-\(id)")
        }
        return ids.sorted { left, right in
            if (left == Self.syncWorkspaceDocID) != (right == Self.syncWorkspaceDocID) {
                return left == Self.syncWorkspaceDocID
            }
            return left < right
        }
    }

    /// The document's current version vector, or nil when the document is
    /// absent or outside sync scope (unknown or tombstoned chat).
    func syncVV(docID: String) throws -> VV? {
        try syncVVReportingScan(docID: docID).vv
    }

    /// Returns the document's version vector along with whether an unloaded
    /// chat had to be scanned from disk to build its summary index entry.
    /// Cold scans decode off `LocalDocs.lock` and do NOT retain the `ChatDoc`
    /// in memory, keeping peak memory O(single chat).
    func syncVVReportingScan(docID: String) throws -> (vv: VV?, scannedDisk: Bool) {
        lock.lock()
        do {
            try ensureOpen()
        } catch {
            lock.unlock()
            throw error
        }
        if docID == Self.syncWorkspaceDocID {
            let vv = workspace.vv
            lock.unlock()
            return (vv, false)
        }
        guard let chatID = Self.syncChatID(docID) else {
            lock.unlock()
            throw LocalDocsError.unknownDocument(docID)
        }
        guard let meta = workspace.chats[chatID], !meta.deleted else {
            lock.unlock()
            return (nil, false)
        }
        if let loaded = chats[chatID] {
            let vv = loaded.vv
            lock.unlock()
            return (vv, false)
        }
        if let entry = validIndexEntryLocked(chatID) {
            let vv = entry.vv
            lock.unlock()
            return (vv, false)
        }
        let preStamps = store.captureChatStampsIfClean(chatID)
        lock.unlock()

        let entry = try scanChatIndexOffLock(chatID: chatID, preStamps: preStamps)
        return (entry.vv, true)
    }

    /// The complete materialized document plus its version vector, encoded
    /// with the same field names as Go's `doc.Workspace.Snapshot` and
    /// `doc.ChatDoc.Snapshot`.
    func syncSnapshot(docID: String) throws -> (data: Data, vv: VV) {
        lock.lock()
        defer { lock.unlock() }
        try ensureOpen()
        if docID == Self.syncWorkspaceDocID {
            let snapshot = workspace.snapshot()
            return (try Self.encodeSyncSnapshot(snapshot), snapshot.vv)
        }
        guard let chatID = Self.syncChatID(docID) else {
            throw LocalDocsError.unknownDocument(docID)
        }
        guard let meta = workspace.chats[chatID], !meta.deleted else {
            throw LocalDocsError.unknownChat(chatID)
        }
        let snapshot = try chatDocument(chatID).snapshot()
        return (try Self.encodeSyncSnapshot(snapshot), snapshot.vv)
    }

    /// The log ops a peer at `vv` has not seen, ordered by (device, seq).
    /// `complete` is false when compaction dropped an applied op the peer
    /// still needs; the caller must send a snapshot instead.
    func syncOpsSince(docID: String, vv peerVV: VV) throws -> (ops: [Op], complete: Bool) {
        lock.lock()
        do {
            try ensureOpen()
        } catch {
            lock.unlock()
            throw error
        }
        if docID == Self.syncWorkspaceDocID {
            defer { lock.unlock() }
            let logOps = try store.readWorkspaceOps()
            let localVV = workspace.vv
            return Self.selectSyncOps(logOps, localVV: localVV, peerVV: peerVV)
        }
        guard let chatID = Self.syncChatID(docID) else {
            lock.unlock()
            throw LocalDocsError.unknownDocument(docID)
        }
        guard let meta = workspace.chats[chatID], !meta.deleted else {
            lock.unlock()
            throw LocalDocsError.unknownDocument(docID)
        }
        var localVV: VV
        var hasPendingOps: Bool
        if let chat = chats[chatID] {
            localVV = chat.vv
            hasPendingOps = !chat.pendingOps().isEmpty
        } else if let entry = validIndexEntryLocked(chatID) {
            localVV = entry.vv
            hasPendingOps = entry.hasPendingOps
        } else {
            let preStamps = store.captureChatStampsIfClean(chatID)
            lock.unlock()
            let scanned = try scanChatIndexOffLock(chatID: chatID, preStamps: preStamps)
            lock.lock()
            do {
                try ensureOpen()
            } catch {
                lock.unlock()
                throw error
            }
            guard let liveMeta = workspace.chats[chatID], !liveMeta.deleted else {
                lock.unlock()
                throw LocalDocsError.unknownDocument(docID)
            }
            if let chat = chats[chatID] {
                localVV = chat.vv
                hasPendingOps = !chat.pendingOps().isEmpty
            } else {
                localVV = scanned.vv
                hasPendingOps = scanned.hasPendingOps
            }
        }
        defer { lock.unlock() }
        // Fast path: when there are no out-of-order pending ops in the log and
        // the peer already covers our local VV, we have nothing to send and
        // avoid reading the op log altogether.
        if !hasPendingOps && peerVV.covers(localVV) {
            return ([], true)
        }
        let logOps = try store.readChatOps(chatID)
        return Self.selectSyncOps(logOps, localVV: localVV, peerVV: peerVV)
    }

    /// Applies remote ops idempotently. Duplicates and already-buffered ops
    /// are skipped; a gap op is validated before it is buffered; an op the
    /// core rejects never reaches the on-disk log.
    func syncApply(docID: String, ops: [Op]) throws {
        lock.lock()
        defer { lock.unlock() }
        try ensureOpen()
        if docID == Self.syncWorkspaceDocID {
            try applyRemoteWorkspaceOps(ops)
            return
        }
        guard let chatID = Self.syncChatID(docID) else {
            throw LocalDocsError.unknownDocument(docID)
        }
        try applyRemoteChatOps(chatID: chatID, docID: docID, ops: ops)
    }

    /// Replaces a document with a peer's complete snapshot. The snapshot must
    /// carry this store's schema, document and workspace ids, and its version
    /// vector must cover the local one; otherwise local state is untouched.
    /// Ops still waiting on a sequence gap are replayed into the imported
    /// state so they are not lost.
    func syncImportSnapshot(docID: String, data: Data) throws {
        lock.lock()
        defer { lock.unlock() }
        try ensureOpen()
        if docID == Self.syncWorkspaceDocID {
            var snapshot = try Self.decodeWorkspaceSnapshot(data)
            guard snapshot.schema == 1 else {
                throw LocalDocsError.invalidPayload(
                    "workspace snapshot schema \(snapshot.schema)"
                )
            }
            guard !workspace.workspaceId.isEmpty,
                  snapshot.workspaceId == workspace.workspaceId else {
                throw LocalDocsError.invalidPayload(
                    "workspace snapshot id \(snapshot.workspaceId) does not match \(workspace.workspaceId)"
                )
            }
            guard snapshot.vv.covers(workspace.vv) else {
                throw LocalDocsError.snapshotStale(docID)
            }
            let liveBefore = workspace.chats.filter {
                !$0.value.deleted && chatDocumentExists($0.key)
            }
            for op in workspace.pendingOps() {
                try snapshot.apply(op)
            }
            try store.compactWorkspace(snapshot)
            workspace = snapshot
            observeWorkspace(snapshot)
            let pending = snapshot.pendingOps()
            workspaceOps = pending.count
            workspaceBytes = Self.byteCount(pending)
            try recordImportedDeletionsLocked(previouslyLive: liveBefore)
            pruneDeletedChats()
            return
        }

        guard let chatID = Self.syncChatID(docID) else {
            throw LocalDocsError.unknownDocument(docID)
        }
        guard let meta = workspace.chats[chatID], !meta.deleted else {
            throw LocalDocsError.unknownDocument(docID)
        }
        var snapshot = try Self.decodeChatSnapshot(data)
        guard snapshot.schema == 1 else {
            throw LocalDocsError.invalidPayload(
                "chat snapshot schema \(snapshot.schema)"
            )
        }
        guard snapshot.chatId == chatID else {
            throw LocalDocsError.invalidPayload(
                "chat snapshot id \(snapshot.chatId) does not match \(chatID)"
            )
        }
        let current = try chatDocument(chatID)
        guard snapshot.vv.covers(current.vv) else {
            throw LocalDocsError.snapshotStale(docID)
        }
        for op in current.pendingOps() {
            try snapshot.apply(op)
        }
        try store.compactChat(snapshot)
        chats[chatID] = snapshot
        observeChat(snapshot)
        let pending = snapshot.pendingOps()
        chatOps[chatID] = pending.count
        chatBytes[chatID] = Self.byteCount(pending)
        markChatIndexDirtyLocked(chatID)
    }

    /// Replaces the local workspace with an empty document carrying
    /// `workspaceId` and removes every chat document. Used only when joining
    /// an existing workspace (spec 7.2); a caller must preserve anything worth
    /// keeping first.
    func resetWorkspace(workspaceId: String) throws {
        lock.lock()
        defer { lock.unlock() }
        try ensureOpen()
        guard !workspaceId.isEmpty else {
            throw LocalDocsError.invalidPayload("workspace id is empty")
        }
        try resetWorkspaceLocked(workspaceId: workspaceId)
    }

    /// Repairs a phone stuck on a workspace its only host does not have:
    /// copies the sync documents into `jijm-repair-backup-<ms>/` beside the
    /// docs directory, drops any pending adoption journal, and resets to a
    /// fresh random workspace id so the next ready sync runs the empty→
    /// adoption path. Device identity and blobs stay untouched.
    @discardableResult
    func resetForRepair() throws -> URL? {
        lock.lock()
        defer { lock.unlock() }
        try ensureOpen()
        let backup = try backupDocumentsForRepair()
        try? FileManager.default.removeItem(at: pendingAdoptionURL)
        try resetWorkspaceLocked(workspaceId: Self.newHexID())
        // A repair reset is explicit: `resetWorkspaceLocked` also drops the
        // retained remote-deleted copies with the rest of the old workspace.
        // A fresh reset has no host rows; seed this phone again the same way
        // `init` does so the workspace names itself after the next sync.
        var payload = Payload()
        payload.id = deviceID
        payload.name = Self.localHostname()
        payload.kind = "ios"
        payload.lastSeenMs = now()
        try appendWorkspaceOp("host.upsert", payload)
        return backup
    }

    /// Copies the sync documents (workspace, chats, adoption journal) into a
    /// new directory beside the docs directory. Blobs and lock files are not
    /// part of the backup: blobs are content-addressed and untouched by a
    /// reset. Caller holds `lock`.
    private func backupDocumentsForRepair() throws -> URL? {
        let manager = FileManager.default
        let base = directory.deletingLastPathComponent()
        var backup = base.appendingPathComponent(
            "jijm-repair-backup-\(Int64(Date().timeIntervalSince1970 * 1000))",
            isDirectory: true
        )
        var suffix = 2
        while manager.fileExists(atPath: backup.path) {
            backup = base.appendingPathComponent(
                "jijm-repair-backup-\(Int64(Date().timeIntervalSince1970 * 1000))-\(suffix)",
                isDirectory: true
            )
            suffix += 1
        }
        try manager.createDirectory(
            at: backup,
            withIntermediateDirectories: true,
            attributes: [.posixPermissions: 0o700]
        )
        let names = (try? manager.contentsOfDirectory(atPath: directory.path)) ?? []
        for name in names where Self.isRepairBackupDocument(name) {
            try manager.copyItem(
                at: directory.appendingPathComponent(name),
                to: backup.appendingPathComponent(name)
            )
        }
        return backup
    }

    private static func isRepairBackupDocument(_ name: String) -> Bool {
        if name == "workspace.snapshot.json" || name == "workspace.ops.jsonl"
            || name == "adoption-pending.json"
            || name == "retained-deletions.json" {
            return true
        }
        guard name.hasPrefix("chat-") else { return false }
        for suffix in [".snapshot.json", ".snapshot.json.bak", ".ops.jsonl"]
        where name.hasSuffix(suffix) {
            return true
        }
        return false
    }

    /// Prepares a workspace adoption: checks every locally-authored user item,
    /// journals the queued ones, then resets the store to the host workspace.
    /// Returns the number of journaled items. A non-empty authored item or a
    /// queued message whose chat the host does not have refuses adoption and
    /// leaves local state untouched.
    @discardableResult
    func beginWorkspaceAdoption(
        targetWorkspaceID: String,
        hostWorkspace: WorkspaceDoc
    ) throws -> Int {
        lock.lock()
        defer { lock.unlock() }
        try ensureOpen()
        guard !targetWorkspaceID.isEmpty,
              hostWorkspace.workspaceId == targetWorkspaceID else {
            throw LocalDocsError.adoptionRefused("host 工作区 id 不匹配")
        }
        guard targetWorkspaceID != workspace.workspaceId else { return 0 }

        var preserved: [PreservedChatItem] = []
        var chatIDs = Set(workspace.chats.keys)
        chatIDs.formUnion(try Self.chatDocumentIDs(in: directory))
        for chatID in chatIDs.sorted() {
            // A retained copy is read-only and local-only. It must not make
            // adoption refuse, and it survives the reset below.
            if retained[chatID] != nil { continue }
            let meta = workspace.chats[chatID]
            if meta?.deleted == true { continue }
            let chat = try chatDocument(chatID)
            for (itemID, item) in chat.items.sorted(by: { $0.key < $1.key })
            where item.kind == "user" && item.author == deviceID {
                guard item.exec == nil else {
                    throw LocalDocsError.adoptionRefused(
                        "手机上有已同步的消息，不能切换工作区"
                    )
                }
                guard let hostRow = hostWorkspace.chats[chatID], !hostRow.deleted else {
                    throw LocalDocsError.adoptionRefused(
                        "离线消息所在的对话不在 host 工作区，已拒绝切换工作区"
                    )
                }
                preserved.append(Self.preserve(chatID: chatID, itemID: itemID, item: item))
            }
        }

        if !preserved.isEmpty {
            let pending = PendingAdoption(
                workspaceId: targetWorkspaceID,
                items: preserved
            )
            try writePendingAdoption(pending)
        }
        try resetWorkspaceLocked(workspaceId: targetWorkspaceID, preserveRetained: true)
        return preserved.count
    }

    /// Re-appends journaled user items under their original item ids once the
    /// host workspace image is in place. Every component is idempotent (item
    /// rows only fill empty fields, text chunks dedupe by device and seq,
    /// blobs by id), so a crash midway through restoration is safe to replay.
    /// The journal is removed only after every item landed.
    @discardableResult
    func restorePendingAdoption() throws -> Int {
        lock.lock()
        defer { lock.unlock() }
        try ensureOpen()
        guard let pending = try readPendingAdoption() else { return 0 }

        var restored = 0
        for item in pending.items {
            guard let meta = workspace.chats[item.chatId], !meta.deleted else {
                throw LocalDocsError.adoptionRefused(
                    "恢复离线消息失败：对话 \(item.chatId) 不在新工作区"
                )
            }
            var add = Payload()
            add.id = item.itemId
            add.kind = item.kind
            add.author = item.author
            add.createdMs = item.createdMs
            try appendChatOp(item.chatId, "item.add", add)

            if !item.text.isEmpty {
                var chunk = Payload()
                chunk.id = item.itemId
                chunk.device = deviceID
                chunk.seq = 1
                chunk.text = item.text
                try appendChatOp(item.chatId, "item.text", chunk)
            }
            for blob in item.blobs {
                var payload = Payload()
                payload.id = item.itemId
                payload.blobId = blob.blobId
                payload.name = blob.name
                payload.mediaType = blob.mediaType
                payload.w = blob.w
                payload.h = blob.h
                try appendChatOp(item.chatId, "item.blob", payload)
            }
            for name in item.fields.keys.sorted() where name != "text_override" {
                var payload = Payload()
                payload.id = item.itemId
                payload.field = name
                payload.value = item.fields[name]
                try appendChatOp(item.chatId, "item.field", payload)
            }
            restored += 1
        }
        try? FileManager.default.removeItem(at: pendingAdoptionURL)
        return restored
    }

    /// Whether a crash left queued user items waiting to be re-appended.
    var hasPendingAdoption: Bool {
        FileManager.default.fileExists(atPath: pendingAdoptionURL.path)
    }

    // MARK: Sync internals

    static func syncChatID(_ docID: String) -> String? {
        let prefix = "chat-"
        guard docID.hasPrefix(prefix) else { return nil }
        let id = String(docID.dropFirst(prefix.count))
        return validChatID(id) ? id : nil
    }

    /// Picks ops above `peerVV` and proves per-device continuity through the
    /// local vector. A missing applied seq means compaction (or a failed
    /// append) left a hole and the peer must receive a snapshot.
    private static func selectSyncOps(
        _ logOps: [Op], localVV: VV, peerVV: VV
    ) -> (ops: [Op], complete: Bool) {
        let ordered = logOps.sorted { left, right in
            if left.device != right.device { return left.device < right.device }
            return left.seq < right.seq
        }
        var present: [String: Set<UInt64>] = [:]
        for op in ordered {
            present[op.device, default: []].insert(op.seq)
        }
        let selected = ordered.filter { $0.seq > peerVV[$0.device, default: 0] }
        for (device, local) in localVV {
            let peer = peerVV[device, default: 0]
            guard peer < local else { continue }
            var seq = peer + 1
            while seq <= local {
                if present[device]?.contains(seq) != true {
                    return (selected, false)
                }
                seq += 1
            }
        }
        return (selected, true)
    }

    private static func checkSyncOp(_ op: Op, docID: String) throws {
        guard op.doc == docID else {
            throw LocalDocsError.invalidPayload(
                "op names document \(op.doc), want \(docID)"
            )
        }
        guard op.v == 1 else { throw DocError.unsupportedVersion(op.v) }
        guard !op.device.isEmpty, op.seq > 0 else {
            throw LocalDocsError.invalidPayload("op missing device or sequence")
        }
    }

    /// The core buffers a gap op without decoding its payload, so a scratch
    /// document with the sequence forced contiguous is what validates it.
    private func validateGapWorkspaceOp(_ op: Op) throws {
        var scratch = WorkspaceDoc(workspaceId: "", createdAt: 0)
        scratch.vv[op.device] = op.seq - 1
        try scratch.apply(op)
    }

    private func validateGapChatOp(_ op: Op, chatID: String) throws {
        var scratch = ChatDoc(chatId: chatID)
        scratch.vv[op.device] = op.seq - 1
        try scratch.apply(op)
    }

    private func applyRemoteWorkspaceOps(_ ops: [Op]) throws {
        if ops.isEmpty { return }
        // A delete may arrive as this op or from the gap buffer while this op
        // lands. Capture the live metadata for candidate rows before applying
        // anything, then read the winning delete stamp afterwards.
        let watchesDeletes = ops.contains { $0.type == "chat.delete" }
            || workspace.pendingOps().contains { $0.type == "chat.delete" }
        let liveBefore = watchesDeletes
            ? workspace.chats.filter { !$0.value.deleted && chatDocumentExists($0.key) }
            : [:]
        for op in ops {
            try Self.checkSyncOp(op, docID: Self.syncWorkspaceDocID)
            if op.seq <= workspace.vv[op.device, default: 0] { continue }
            let pending = workspace.pendingOps()
            if pending.contains(where: { $0.device == op.device && $0.seq == op.seq }) {
                continue
            }
            if op.seq > workspace.vv[op.device, default: 0] + 1 {
                try validateGapWorkspaceOp(op)
            }
            try workspace.apply(op)
            try store.appendWorkspaceOp(op)
            observeHLC(op.hlc)
            noteWorkspaceOp(op)
        }
        if watchesDeletes {
            try recordRemoteDeletionsLocked(previouslyLive: liveBefore)
        }
        maybeCompactWorkspace()
        pruneDeletedChats()
    }

    private func applyRemoteChatOps(chatID: String, docID: String, ops: [Op]) throws {
        guard let meta = workspace.chats[chatID] else {
            throw LocalDocsError.unknownDocument(docID)
        }
        if meta.deleted { return }
        if ops.isEmpty { return }
        var chat = try chatDocument(chatID)
        for op in ops {
            try Self.checkSyncOp(op, docID: docID)
            if op.seq <= chat.vv[op.device, default: 0] { continue }
            let pending = chat.pendingOps()
            if pending.contains(where: { $0.device == op.device && $0.seq == op.seq }) {
                continue
            }
            if op.seq > chat.vv[op.device, default: 0] + 1 {
                try validateGapChatOp(op, chatID: chatID)
            }
            try chat.apply(op)
            try store.appendChatOp(chatID, op)
            // Keep the in-memory document current per op: a rejected op later
            // in the batch must not leave the cache behind the on-disk log.
            chats[chatID] = chat
            markChatIndexDirtyLocked(chatID)
            observeHLC(op.hlc)
            noteChatOp(chatID, op)
        }
        chats[chatID] = chat
        maybeCompactChat(chatID)
    }

    /// A workspace `chat.delete` tombstone from another device keeps a
    /// read-only local copy when this phone actually held the chat. The copy
    /// is a sidecar record plus its untouched chat document; only the person's
    /// explicit clear removes it.
    private func recordRemoteDeletionsLocked(previouslyLive: [String: ChatMeta]) throws {
        var changed = false
        for (id, old) in previouslyLive {
            guard let row = workspace.chats[id], row.deleted else { continue }
            guard let stamp = row.fields?["deleted"], stamp.device != deviceID else {
                continue
            }
            retained[id] = makeRetainedChat(
                id: id, meta: old,
                deletedAt: stamp.hlc.ms, deletedBy: stamp.device
            )
            changed = true
        }
        if changed { try persistRetainedLocked() }
    }

    /// A workspace snapshot can jump a live chat straight to deleted without
    /// an observable op. The remote device is unknown here, so the record
    /// carries an empty deleter.
    private func recordImportedDeletionsLocked(previouslyLive: [String: ChatMeta]) throws {
        var changed = false
        for (id, old) in previouslyLive {
            guard let row = workspace.chats[id], row.deleted else { continue }
            guard chatDocumentExists(id) else { continue }
            retained[id] = makeRetainedChat(
                id: id, meta: old,
                deletedAt: row.fields?["deleted"]?.hlc.ms ?? now(),
                deletedBy: ""
            )
            changed = true
        }
        if changed { try persistRetainedLocked() }
    }

    private func makeRetainedChat(
        id: String, meta: ChatMeta, deletedAt: Int64, deletedBy: String
    ) -> RetainedChat {
        let project = workspace.projects[meta.projectId]
        let host = workspace.hosts[meta.hostId]
        let deleterName = workspace.hosts[deletedBy]?.name
        return RetainedChat(
            id: id,
            title: meta.title,
            projectId: meta.projectId,
            projectName: project?.name ?? "",
            hostId: meta.hostId,
            hostName: host?.name ?? "",
            createdMs: meta.createdAt,
            updatedMs: meta.updatedAt,
            deletedAt: deletedAt,
            deletedBy: deletedBy,
            deletedByName: (deleterName?.isEmpty == false) ? deleterName : nil
        )
    }

    /// A workspace `chat.delete` tombstone removes the chat document, its
    /// backup and its op log, not only the metadata row (spec 8.3). A
    /// retained remote-deleted chat keeps its document.
    private func pruneDeletedChats() {
        for (id, meta) in workspace.chats where meta.deleted {
            if retained[id] != nil { continue }
            chats.removeValue(forKey: id)
            chatOps.removeValue(forKey: id)
            chatBytes.removeValue(forKey: id)
            removeChatIndexEntryLocked(id)
            store.discardBatchedChatOps(id)
            removeChatFiles(id)
        }
    }

    /// Resets the workspace to an empty document. An adoption reset is the
    /// automatic self-heal path and keeps retained read-only copies; every
    /// other reset is explicit and drops them with the old workspace.
    private func resetWorkspaceLocked(
        workspaceId: String,
        preserveRetained: Bool = false
    ) throws {
        let fresh = WorkspaceDoc(workspaceId: workspaceId, createdAt: now())
        workspace = fresh
        workspaceOps = 0
        workspaceBytes = 0
        let kept = preserveRetained ? Set(retained.keys) : []
        let onDisk = (try? Self.chatDocumentIDs(in: directory)) ?? []
        let doomed = Set(chats.keys)
            .union(retained.keys)
            .union(chatIndex.keys)
            .union(onDisk)
            .subtracting(kept)
        for id in doomed {
            removeChatFiles(id)
        }
        chats = chats.filter { kept.contains($0.key) }
        chatOps = chatOps.filter { kept.contains($0.key) }
        chatBytes = chatBytes.filter { kept.contains($0.key) }
        chatIndex.removeAll()
        dirtyIndexChatIDs.removeAll()
        scannedIndexChatIDs.removeAll()
        indexDirty = false
        indexFlushPending = false
        store.removeChatIndex()
        if !preserveRetained {
            retained.removeAll()
            try? FileManager.default.removeItem(at: retainedDeletionsURL)
        }
        store.discardBatchedOps()
        try store.compactWorkspace(fresh)
    }

    private static func preserve(
        chatID: String, itemID: String, item: Item
    ) -> PreservedChatItem {
        PreservedChatItem(
            chatId: chatID,
            itemId: itemID,
            kind: item.kind,
            author: item.author,
            createdMs: item.createdMs,
            text: materializedText(item),
            fields: (item.fields ?? [:]).mapValues(\.value),
            blobs: item.blobs ?? [],
            exec: item.exec
        )
    }

    private var pendingAdoptionURL: URL {
        directory.appendingPathComponent("adoption-pending.json")
    }

    private func writePendingAdoption(_ pending: PendingAdoption) throws {
        let data = try Self.syncSnapshotEncoder().encode(pending)
        try data.write(to: pendingAdoptionURL, options: .atomic)
        try? FileManager.default.setAttributes(
            [.posixPermissions: 0o600], ofItemAtPath: pendingAdoptionURL.path
        )
    }

    private func readPendingAdoption() throws -> PendingAdoption? {
        guard FileManager.default.fileExists(atPath: pendingAdoptionURL.path) else {
            return nil
        }
        let data = try Data(contentsOf: pendingAdoptionURL)
        return try Self.syncSnapshotDecoder().decode(PendingAdoption.self, from: data)
    }

    private static func encodeSyncSnapshot<T: Encodable>(_ value: T) throws -> Data {
        try syncSnapshotEncoder().encode(value)
    }

    private static func decodeWorkspaceSnapshot(_ data: Data) throws -> WorkspaceDoc {
        try syncSnapshotDecoder().decode(WorkspaceDoc.self, from: data)
    }

    private static func decodeChatSnapshot(_ data: Data) throws -> ChatDoc {
        try syncSnapshotDecoder().decode(ChatDoc.self, from: data)
    }

    private static func syncSnapshotEncoder() -> JSONEncoder {
        let encoder = JSONEncoder()
        encoder.keyEncodingStrategy = .convertToSnakeCase
        encoder.outputFormatting = [.sortedKeys]
        return encoder
    }

    private static func syncSnapshotDecoder() -> JSONDecoder {
        let decoder = JSONDecoder()
        decoder.keyDecodingStrategy = .convertFromSnakeCase
        return decoder
    }

    // MARK: - Loading

    private func loadChats() throws {
        let ids = try Self.chatDocumentIDs(in: directory)
        var warnings: [String] = []
        for id in ids {
            if workspace.chats[id]?.deleted == true {
                // A deleted chat's document is history the person asked to
                // remove, unless this phone keeps it as a retained remote
                // copy. An orphan without a workspace row is kept: it may
                // be a chat written just before a crash.
                if retained[id] != nil {
                    // fall through and load the readable copy
                } else {
                    removeChatFiles(id)
                    chats.removeValue(forKey: id)
                    chatOps.removeValue(forKey: id)
                    chatBytes.removeValue(forKey: id)
                    continue
                }
            }
            if chats[id] != nil { continue }
            do {
                let (chat, ops) = try store.loadChatWithOps(id)
                diskChatReads += 1
                chats[id] = chat
                observeChat(chat)
                chatOps[id] = ops.count
                chatBytes[id] = Self.byteCount(ops)
                for op in ops {
                    observeHLC(op.hlc)
                }
                if validIndexEntryLocked(id) == nil {
                    markChatIndexDirtyLocked(id)
                }
            } catch {
                warnings.append("\(id): \(error)")
            }
        }
        if !warnings.isEmpty {
            loadWarning = "unreadable chat documents: " + warnings.joined(separator: "; ")
        }
    }

    /// Cheap filename-only cleanup on lazy open: removes files of already
    /// tombstoned non-retained chats without reading any chat document.
    private func pruneDeletedChatFilesOnOpenLocked() {
        guard let ids = try? Self.chatDocumentIDs(in: directory) else { return }
        for id in ids {
            guard workspace.chats[id]?.deleted == true, retained[id] == nil else {
                continue
            }
            removeChatFiles(id)
            removeChatIndexEntryLocked(id)
        }
    }

    // MARK: - Chat index

    /// Flushes dirty and scanned chat index entries to `docs/chat-index.json`.
    /// Returns false if deferred due to an active/unflushed batch or disk error.
    @discardableResult
    func flushChatIndex() -> Bool {
        lock.lock()
        defer { lock.unlock() }
        guard !closed else { return false }
        return flushChatIndexLocked()
    }

    /// All blob IDs referenced by the specified chats. Loaded documents answer
    /// directly from memory; unloaded documents answer from validated index
    /// entries without materializing.
    func indexedBlobIDs(forChatIDs chatIDs: [String]) -> [String] {
        lock.lock()
        defer { lock.unlock() }
        guard !closed else { return [] }
        var ids: [String] = []
        var seen: Set<String> = []
        for chatID in chatIDs {
            if let chat = chats[chatID] {
                for (_, item) in chat.items.sorted(by: { $0.key < $1.key }) {
                    for ref in item.blobs ?? [] where seen.insert(ref.blobId).inserted {
                        ids.append(ref.blobId)
                    }
                }
            } else if let entry = validIndexEntryLocked(chatID) {
                for id in entry.blobIds where seen.insert(id).inserted {
                    ids.append(id)
                }
            }
        }
        return ids
    }

    /// Blob IDs referenced by locally-authored user items still in a queued
    /// exec state (`nil`, `""`, `"queued"`, `"waiting_blob"`). Memory first,
    /// validated index second.
    func indexedPendingBlobIDs(forChatIDs chatIDs: [String]? = nil) -> Set<String> {
        lock.lock()
        defer { lock.unlock() }
        guard !closed else { return [] }
        let ids = chatIDs ?? liveChatIDsLocked()
        var result: Set<String> = []
        for chatID in ids {
            if let chat = chats[chatID] {
                for item in chat.items.values
                where item.kind == "user"
                    && item.author == deviceID
                    && Self.isQueuedExecState(item.exec?.state) {
                    for ref in item.blobs ?? [] {
                        result.insert(ref.blobId)
                    }
                }
            } else if let entry = validIndexEntryLocked(chatID) {
                result.formUnion(entry.pendingBlobIds)
            }
        }
        return result
    }

    /// Live chats that currently have at least one locally-authored user item
    /// with `exec == nil`. Memory first, validated index second.
    func indexedPendingLocalChatIDs() -> Set<String> {
        lock.lock()
        defer { lock.unlock() }
        guard !closed else { return [] }
        var result: Set<String> = []
        for chatID in liveChatIDsLocked() {
            if let chat = chats[chatID] {
                let hasPending = chat.items.values.contains {
                    $0.kind == "user" && $0.author == deviceID && $0.exec == nil
                }
                if hasPending { result.insert(chatID) }
            } else if let entry = validIndexEntryLocked(chatID), entry.pendingLocal > 0 {
                result.insert(chatID)
            }
        }
        return result
    }

    /// Whether one chat has any locally-authored user item with `exec == nil`.
    /// Returns nil when the chat is neither loaded nor validly indexed.
    func hasPendingLocal(_ chatID: String) -> Bool? {
        lock.lock()
        defer { lock.unlock() }
        guard !closed else { return nil }
        if let chat = chats[chatID] {
            return chat.items.values.contains {
                $0.kind == "user" && $0.author == deviceID && $0.exec == nil
            }
        }
        if let entry = validIndexEntryLocked(chatID) {
            return entry.pendingLocal > 0
        }
        return nil
    }

    /// True when at least one live chat is neither loaded in memory nor covered
    /// by a valid index entry. Used to keep `BlobStore.trim` from evicting
    /// queued attachments before a cold index finishes building.
    func hasIncompleteChatIndex() -> Bool {
        lock.lock()
        defer { lock.unlock() }
        guard !closed else { return true }
        for chatID in liveChatIDsLocked() {
            if chats[chatID] != nil { continue }
            if validIndexEntryLocked(chatID) == nil {
                return true
            }
        }
        return false
    }

    private func liveChatIDsLocked() -> [String] {
        workspace.chats
            .filter { !$0.value.deleted }
            .keys
            .sorted()
    }

    private func loadChatIndexLocked() {
        guard let file = store.loadChatIndex() else { return }
        var loaded: [String: ChatIndexEntry] = [:]
        var pruned = false
        for (id, entry) in file.chats {
            if workspace.chats[id]?.deleted == true, retained[id] == nil {
                pruned = true
                continue
            }
            loaded[id] = entry
            observeHLC(entry.maxHlc)
        }
        chatIndex = loaded
        if pruned {
            indexDirty = true
        }
    }

    private func validIndexEntryLocked(_ chatID: String) -> ChatIndexEntry? {
        guard let entry = chatIndex[chatID] else { return nil }
        if store.hasBatchedOps(forChat: chatID) {
            return nil
        }
        if store.chatStampsMatch(chatID, snapshot: entry.snapshot, ops: entry.ops) {
            return entry
        }
        chatIndex.removeValue(forKey: chatID)
        scannedIndexChatIDs.remove(chatID)
        indexDirty = true
        return nil
    }

    private func markChatIndexDirtyLocked(_ chatID: String) {
        dirtyIndexChatIDs.insert(chatID)
        scannedIndexChatIDs.remove(chatID)
        indexDirty = true
    }

    private func removeChatIndexEntryLocked(_ chatID: String) {
        if chatIndex.removeValue(forKey: chatID) != nil {
            indexDirty = true
        }
        dirtyIndexChatIDs.remove(chatID)
        scannedIndexChatIDs.remove(chatID)
    }

    private func flushChatIndexLocked() -> Bool {
        guard indexDirty
            || !dirtyIndexChatIDs.isEmpty
            || !scannedIndexChatIDs.isEmpty
            || indexFlushPending else {
            return true
        }
        var snapshot = chatIndex
        for id in dirtyIndexChatIDs {
            if let chat = chats[id] {
                snapshot[id] = Self.makeIndexEntry(
                    from: chat,
                    deviceID: deviceID,
                    maxHlc: Self.maxHLC(in: chat),
                    snapshot: nil,
                    ops: nil
                )
            } else {
                snapshot.removeValue(forKey: id)
            }
        }
        do {
            guard let finalized = try store.saveChatIndex(
                entries: snapshot,
                refreshStampIDs: dirtyIndexChatIDs,
                verifyStampIDs: scannedIndexChatIDs
            ) else {
                indexFlushPending = true
                return false
            }
            chatIndex = finalized
            dirtyIndexChatIDs.removeAll()
            scannedIndexChatIDs.removeAll()
            indexDirty = false
            indexFlushPending = false
            return true
        } catch {
            return false
        }
    }

    /// Decodes an unloaded chat off `LocalDocs.lock`, extracts its summary
    /// entry, and discards the `ChatDoc` instead of retaining it in `chats`.
    private func scanChatIndexOffLock(
        chatID: String,
        preStamps: ChatDiskStamps?
    ) throws -> ChatIndexEntry {
        let (chat, ops) = try store.loadChatWithOps(chatID)
        var maxHlc = Self.maxHLC(in: chat)
        for op in ops where op.hlc.compare(maxHlc) > 0 {
            maxHlc = op.hlc
        }
        let entry = Self.makeIndexEntry(
            from: chat,
            deviceID: deviceID,
            maxHlc: maxHlc,
            snapshot: preStamps?.snapshot,
            ops: preStamps?.ops
        )

        lock.lock()
        defer { lock.unlock() }
        diskChatReads += 1
        observeHLC(maxHlc)
        if let loaded = chats[chatID] {
            return Self.makeIndexEntry(
                from: loaded,
                deviceID: deviceID,
                maxHlc: Self.maxHLC(in: loaded),
                snapshot: nil,
                ops: nil
            )
        }
        if !closed,
           workspace.chats[chatID]?.deleted != true,
           let preStamps,
           !preStamps.usesBackupSnapshot,
           !store.hasBatchedOps(forChat: chatID),
           store.chatStampsMatch(chatID, snapshot: preStamps.snapshot, ops: preStamps.ops) {
            chatIndex[chatID] = entry
            scannedIndexChatIDs.insert(chatID)
            indexDirty = true
        }
        return entry
    }

    private static func makeIndexEntry(
        from chat: ChatDoc,
        deviceID: String,
        maxHlc: HLC,
        snapshot: ChatIndexFileStamp?,
        ops: ChatIndexFileStamp?
    ) -> ChatIndexEntry {
        var pendingLocal = 0
        var pendingBlobs: Set<String> = []
        var allBlobs: Set<String> = []
        for item in chat.items.values {
            let isLocalUser = item.kind == "user" && item.author == deviceID
            if isLocalUser && item.exec == nil {
                pendingLocal += 1
            }
            let queuedForBlob = isLocalUser && isQueuedExecState(item.exec?.state)
            for ref in item.blobs ?? [] {
                allBlobs.insert(ref.blobId)
                if queuedForBlob {
                    pendingBlobs.insert(ref.blobId)
                }
            }
        }
        return ChatIndexEntry(
            vv: chat.vv,
            maxHlc: maxHlc,
            snapshot: snapshot,
            ops: ops,
            hasPendingOps: !chat.pendingOps().isEmpty,
            pendingLocal: pendingLocal,
            pendingBlobIds: pendingBlobs.sorted(),
            blobIds: allBlobs.sorted()
        )
    }

    private static func maxHLC(in chat: ChatDoc) -> HLC {
        var best = HLC(ms: 0, counter: 0)
        func fold(_ hlc: HLC) {
            if hlc.compare(best) > 0 { best = hlc }
        }
        for item in chat.items.values {
            fold(item.hlc)
            for chunk in item.text ?? [] { fold(chunk.hlc) }
            if let fields = item.fields {
                for field in fields.values { fold(field.stamp.hlc) }
            }
            if let exec = item.exec { fold(exec.stamp.hlc) }
        }
        for op in chat.pendingOps() {
            fold(op.hlc)
        }
        return best
    }

    /// Lists the chat documents present in the directory. Both files of a
    /// document are considered so an ops-only document is not skipped.
    private static func chatDocumentIDs(in directory: URL) throws -> [String] {
        let names = try FileManager.default.contentsOfDirectory(atPath: directory.path)
        var ids = Set<String>()
        for name in names where name.hasPrefix("chat-") {
            for suffix in [".snapshot.json", ".ops.jsonl"] where name.hasSuffix(suffix) {
                let start = name.index(name.startIndex, offsetBy: "chat-".count)
                let end = name.index(name.endIndex, offsetBy: -suffix.count)
                if start <= end {
                    ids.insert(String(name[start..<end]))
                }
                break
            }
        }
        return ids.sorted()
    }

    private func chatDocument(_ chatID: String) throws -> ChatDoc {
        if let chat = chats[chatID] { return chat }
        let (chat, ops) = try store.loadChatWithOps(chatID)
        diskChatReads += 1
        chats[chatID] = chat
        observeChat(chat)
        chatOps[chatID] = ops.count
        chatBytes[chatID] = Self.byteCount(ops)
        for op in ops {
            observeHLC(op.hlc)
        }
        if validIndexEntryLocked(chatID) == nil {
            markChatIndexDirtyLocked(chatID)
        }
        return chat
    }

    // MARK: - Op writing

    /// Runs `body` with every op it creates buffered in the store, then writes
    /// the whole set with one append and one fsync. A live delta that touches
    /// twenty rows therefore reaches disk once. Reads inside the body still
    /// see the applied in-memory documents, and the store's reads merge the
    /// buffer, so a concurrent sync session is never behind.
    func withBatchedWrites(_ body: () throws -> Void) throws {
        lock.lock()
        batchDepth += 1
        let startBatch = batchDepth == 1
        lock.unlock()
        if startBatch { store.beginBatch() }

        var bodyError: Error?
        do {
            try body()
        } catch {
            bodyError = error
        }

        lock.lock()
        batchDepth -= 1
        let endBatch = batchDepth == 0
        lock.unlock()

        var flushError: Error?
        if endBatch {
            do {
                try store.endBatch()
                // If an index flush was deferred while this batch was open,
                // persist it now that every buffered op is durable on disk.
                lock.lock()
                if indexFlushPending && !closed {
                    _ = flushChatIndexLocked()
                }
                lock.unlock()
            } catch {
                flushError = error
            }
        }
        if let flushError { throw flushError }
        if let bodyError { throw bodyError }
    }

    /// The item's stored execution state, without projecting or sorting the
    /// whole chat. The live path uses it to skip redundant `item.exec` ops.
    func chatItemExec(_ chatID: String, itemID: String) throws -> Exec? {
        lock.lock()
        defer { lock.unlock() }
        try ensureOpen()
        guard Self.validChatID(chatID) else { throw LocalDocsError.invalidChatID(chatID) }
        return try chatDocument(chatID).items[itemID]?.exec
    }

    /// Persists buffered workspace ops (from live `chats`/`projects` events) in
    /// one append + one fsync, and compacts the workspace log if needed.
    func flushWorkspaceWrites() throws {
        lock.lock()
        defer { lock.unlock() }
        try ensureOpen()
        try store.flushWorkspaceOps()
        maybeCompactWorkspace()
    }

    /// Writes any op batch left by a failed flush. Normal callers end their
    /// batch; this is the background/termination safety net.
    func flushPendingWrites() throws {
        lock.lock()
        defer { lock.unlock() }
        try ensureOpen()
        try store.endBatch()
        maybeCompactWorkspace()
        _ = flushChatIndexLocked()
    }

    private func appendWorkspaceOp(
        _ type: String,
        _ payload: Payload,
        buffered: Bool = false
    ) throws {
        let seq = workspace.vv[deviceID, default: 0] + 1
        let op = Op(
            v: 1, doc: "workspace", device: deviceID, seq: seq,
            hlc: nextHLC(), type: type, payload: payload
        )
        if buffered {
            try store.bufferWorkspaceOp(op)
            try workspace.apply(op)
            noteWorkspaceOp(op)
            return
        }
        try store.appendWorkspaceOp(op)
        try workspace.apply(op)
        noteWorkspaceOp(op)
        maybeCompactWorkspace()
    }

    private func appendChatOp(_ chatID: String, _ type: String, _ payload: Payload) throws {
        var chat = try chatDocument(chatID)
        let seq = chat.vv[deviceID, default: 0] + 1
        let op = Op(
            v: 1, doc: "chat-\(chatID)", device: deviceID, seq: seq,
            hlc: nextHLC(), type: type, payload: payload
        )
        try store.appendChatOp(chatID, op)
        try chat.apply(op)
        chats[chatID] = chat
        markChatIndexDirtyLocked(chatID)
        noteChatOp(chatID, op)
        maybeCompactChat(chatID)
    }

    // MARK: - Clock

    /// Advances the local clock. It never returns a stamp at or below one
    /// already observed, even when the wall clock moved backwards.
    private func nextHLC() -> HLC {
        let milliseconds = now()
        if milliseconds > hlc.ms {
            hlc = HLC(ms: milliseconds, counter: 0)
        } else {
            hlc = HLC(ms: hlc.ms, counter: hlc.counter &+ 1)
        }
        return hlc
    }

    private func observeHLC(_ other: HLC) {
        if other.compare(hlc) > 0 {
            hlc = other
        }
    }

    private func observeWorkspace(_ workspace: WorkspaceDoc) {
        for project in workspace.projects.values {
            if let fields = project.fields {
                for stamp in fields.values { observeHLC(stamp.hlc) }
            }
        }
        for chat in workspace.chats.values {
            if let fields = chat.fields {
                for stamp in fields.values { observeHLC(stamp.hlc) }
            }
        }
        for host in workspace.hosts.values {
            if let fields = host.fields {
                for stamp in fields.values { observeHLC(stamp.hlc) }
            }
        }
        for op in workspace.pendingOps() {
            observeHLC(op.hlc)
        }
    }

    private func observeChat(_ chat: ChatDoc) {
        for item in chat.items.values {
            observeHLC(item.hlc)
            for chunk in item.text ?? [] {
                observeHLC(chunk.hlc)
            }
            if let fields = item.fields {
                for field in fields.values { observeHLC(field.stamp.hlc) }
            }
            if let exec = item.exec {
                observeHLC(exec.stamp.hlc)
            }
        }
        for op in chat.pendingOps() {
            observeHLC(op.hlc)
        }
    }

    // MARK: - Compaction

    private func noteWorkspaceOp(_ op: Op) {
        workspaceOps += 1
        workspaceBytes += Self.opBytes(op)
    }

    private func noteChatOp(_ chatID: String, _ op: Op) {
        chatOps[chatID, default: 0] += 1
        chatBytes[chatID, default: 0] += Self.opBytes(op)
    }

    private func maybeCompactWorkspace() {
        // A compact rewrites the op log from the in-memory document, so it
        // must not run while a batch still holds ops for that same file.
        guard batchDepth == 0 else { return }
        guard workspaceOps >= compactOpLimit || workspaceBytes > compactByteLimit else {
            return
        }
        do {
            try store.compactWorkspace(workspace)
        } catch {
            // The op is already durable; a later write retries the snapshot.
            return
        }
        let pending = workspace.pendingOps()
        workspaceOps = pending.count
        workspaceBytes = Self.byteCount(pending)
    }

    private func maybeCompactChat(_ chatID: String) {
        guard batchDepth == 0 else { return }
        let ops = chatOps[chatID, default: 0]
        let bytes = chatBytes[chatID, default: 0]
        guard ops >= compactOpLimit || bytes > compactByteLimit else { return }
        guard let chat = chats[chatID] else { return }
        do {
            try store.compactChat(chat)
        } catch {
            return
        }
        let pending = chat.pendingOps()
        chatOps[chatID] = pending.count
        chatBytes[chatID] = Self.byteCount(pending)
        markChatIndexDirtyLocked(chatID)
    }

    // MARK: - Helpers

    private func ensureOpen() throws {
        if closed { throw LocalDocsError.closed }
    }

    private func ensureWritableChat(_ chatID: String) throws {
        guard Self.validChatID(chatID) else { throw LocalDocsError.invalidChatID(chatID) }
        // A retained remote-deleted copy is read-only: its local document is
        // a viewing copy, not a writable chat.
        if retained[chatID] != nil { throw LocalDocsError.unknownChat(chatID) }
        if workspace.chats[chatID]?.deleted == true {
            throw LocalDocsError.unknownChat(chatID)
        }
    }

    private func chatHost(_ projectID: String) -> String {
        if !projectID.isEmpty,
           let project = workspace.projects[projectID],
           !project.deleted,
           !project.hostId.isEmpty {
            return project.hostId
        }
        return deviceID
    }

    private func removeChatFiles(_ id: String) {
        for name in [
            "chat-\(id).snapshot.json",
            "chat-\(id).snapshot.json.bak",
            "chat-\(id).ops.jsonl",
        ] {
            try? FileManager.default.removeItem(
                at: directory.appendingPathComponent(name)
            )
        }
    }

    private static func project(itemID: String, item: Item) -> LocalChatItem {
        let fields = (item.fields ?? [:]).mapValues { $0.value }
        var storedPermission: String?
        if let value = fields["permission_state"], case .string(let text) = value {
            storedPermission = text
        }
        var permissionState = storedPermission
        if item.kind == "permission",
           storedPermission == nil || storedPermission == "" || storedPermission == "pending" {
            permissionState = "expired"
        }
        return LocalChatItem(
            id: itemID,
            kind: item.kind,
            author: item.author,
            hlc: item.hlc,
            createdMs: item.createdMs,
            text: materializedText(item),
            textChunks: item.text ?? [],
            fields: fields,
            blobs: item.blobs ?? [],
            exec: item.exec,
            permissionState: permissionState
        )
    }

    /// The LWW override a rewrite wrote supersedes the append-only chunks.
    private static func materializedText(_ item: Item) -> String {
        if let field = item.fields?["text_override"],
           case .string(let text) = field.value {
            return text
        }
        return item.materializedText()
    }

    private static func nextTextSeq(_ item: Item, device: String) -> UInt64 {
        var maxSeq: UInt64 = 0
        for chunk in item.text ?? [] where chunk.device == device {
            if chunk.seq > maxSeq { maxSeq = chunk.seq }
        }
        return maxSeq + 1
    }

    private static func validChatID(_ id: String) -> Bool {
        !id.isEmpty && id != "." && id != ".." &&
            !id.contains("/") && !id.contains("\\") && !id.contains("..")
    }

    private static func loadOrCreateDeviceID(in directory: URL) throws -> String {
        let url = directory.appendingPathComponent("device")
        if FileManager.default.fileExists(atPath: url.path) {
            let raw = try Data(contentsOf: url)
            let id = String(decoding: raw, as: UTF8.self)
                .trimmingCharacters(in: .whitespacesAndNewlines)
            guard isHexID(id) else { throw LocalDocsError.invalidDeviceID(url.path) }
            return id
        }
        let id = newHexID()
        try Data(id.utf8).write(to: url, options: .atomic)
        try? FileManager.default.setAttributes(
            [.posixPermissions: 0o600], ofItemAtPath: url.path
        )
        return id
    }

    /// 8 bytes of system randomness as 16 lowercase hex characters.
    private static func newHexID() -> String {
        var generator = SystemRandomNumberGenerator()
        let value = UInt64.random(in: UInt64.min...UInt64.max, using: &generator)
        let hex = String(value, radix: 16)
        return String(repeating: "0", count: 16 - hex.count) + hex
    }

    private static func isHexID(_ id: String) -> Bool {
        id.count == 16 && id.utf8.allSatisfy {
            ($0 >= 0x30 && $0 <= 0x39) || ($0 >= 0x61 && $0 <= 0x66)
        }
    }

    private static func localHostname() -> String {
        let name = ProcessInfo.processInfo.hostName
            .trimmingCharacters(in: .whitespacesAndNewlines)
        return name.isEmpty ? "ios" : name
    }

    private static func opBytes(_ op: Op) -> Int64 {
        let encoder = JSONEncoder()
        encoder.keyEncodingStrategy = .convertToSnakeCase
        encoder.outputFormatting = [.sortedKeys]
        guard let data = try? encoder.encode(op) else { return 0 }
        return Int64(data.count + 1)
    }

    private static func byteCount(_ ops: [Op]) -> Int64 {
        ops.reduce(0) { $0 + opBytes($1) }
    }
}
