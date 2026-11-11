import Foundation

/// Errors thrown by the local document service.
enum LocalDocsError: Error, LocalizedError {
    case emptyDirectory
    case invalidDeviceID(String)
    case invalidChatID(String)
    case unknownChat(String)
    case unknownItem(chatID: String, itemID: String)
    case invalidPayload(String)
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
        case .closed:
            return "local docs: service is closed"
        }
    }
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
    private(set) var workspaceID: String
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

    convenience init() throws {
        try self.init(directory: Self.defaultDirectory())
    }

    init(
        directory: URL,
        now: @escaping () -> Int64 = { Int64(Date().timeIntervalSince1970 * 1000) },
        compactOpLimit: Int = LocalDocs.defaultCompactOpLimit,
        compactByteLimit: Int64 = LocalDocs.defaultCompactByteLimit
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
        self.workspace = workspace
        self.workspaceID = workspace.workspaceId
        self.now = now
        self.compactOpLimit = compactOpLimit
        self.compactByteLimit = compactByteLimit
        self.workspaceOps = workspaceOps.count
        self.workspaceBytes = Self.byteCount(workspaceOps)

        observeWorkspace(workspace)
        for op in workspaceOps {
            observeHLC(op.hlc)
        }
        try loadChats()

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
            try store.saveWorkspace(workspace)
        } catch {
            firstError = error
        }
        for id in chats.keys.sorted() {
            guard let chat = chats[id] else { continue }
            do {
                try store.saveChat(chat)
            } catch {
                if firstError == nil { firstError = error }
            }
        }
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
        guard !id.isEmpty else { throw LocalDocsError.invalidPayload("project id is empty") }

        if let existing = workspace.projects[id] {
            guard !existing.deleted else { return }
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
                try appendWorkspaceOp("project.upsert", payload)
            }
            return
        }

        var payload = Payload()
        payload.id = id
        payload.hostId = hostID ?? deviceID
        payload.name = name ?? ""
        payload.path = path ?? ""
        payload.createdAt = createdAt ?? now()
        try appendWorkspaceOp("project.upsert", payload)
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
        createdAt: Int64? = nil,
        updatedAt: Int64? = nil
    ) throws {
        lock.lock()
        defer { lock.unlock() }
        try ensureOpen()
        guard !id.isEmpty else { throw LocalDocsError.invalidPayload("chat id is empty") }

        if let existing = workspace.chats[id] {
            guard !existing.deleted else { return }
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
            if let updatedAt, updatedAt != existing.updatedAt {
                payload.updatedAt = updatedAt
                changed = true
            }
            if changed {
                try appendWorkspaceOp("chat.upsert", payload)
            }
            return
        }

        let created = createdAt ?? now()
        var payload = Payload()
        payload.id = id
        payload.hostId = hostID ?? chatHost(projectID ?? "")
        payload.title = title ?? ""
        payload.projectId = projectID ?? ""
        payload.model = model ?? ""
        payload.effort = effort ?? ""
        payload.mode = mode ?? ""
        payload.createdAt = created
        payload.updatedAt = updatedAt ?? created
        try appendWorkspaceOp("chat.upsert", payload)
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
        chats.removeValue(forKey: id)
        chatOps.removeValue(forKey: id)
        chatBytes.removeValue(forKey: id)
        removeChatFiles(id)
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
    @discardableResult
    func appendChatItem(
        _ chatID: String,
        id: String? = nil,
        kind: String,
        author: String? = nil,
        createdMs: Int64? = nil,
        text: String? = nil,
        blobs: [BlobRef] = [],
        fields: [String: JSONValue] = [:]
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
            var chunk = Payload()
            chunk.id = itemID
            chunk.device = deviceID
            chunk.seq = 1
            chunk.text = text
            try appendChatOp(chatID, "item.text", chunk)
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
    func setChatItemText(_ chatID: String, itemID: String, text: String) throws {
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
        if !overridden, text.hasPrefix(current) {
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

    // MARK: - Loading

    private func loadChats() throws {
        let ids = try Self.chatDocumentIDs(in: directory)
        var warnings: [String] = []
        for id in ids {
            if workspace.chats[id]?.deleted == true {
                // A deleted chat's document is history the person asked to
                // remove. An orphan without a workspace row is kept: it may
                // be a chat written just before a crash.
                removeChatFiles(id)
                continue
            }
            do {
                let chat = try store.loadChat(id)
                let ops = try store.readChatOps(id)
                chats[id] = chat
                observeChat(chat)
                chatOps[id] = ops.count
                chatBytes[id] = Self.byteCount(ops)
                for op in ops {
                    observeHLC(op.hlc)
                }
            } catch {
                warnings.append("\(id): \(error)")
            }
        }
        if !warnings.isEmpty {
            loadWarning = "unreadable chat documents: " + warnings.joined(separator: "; ")
        }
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
        let chat = try store.loadChat(chatID)
        let ops = try store.readChatOps(chatID)
        chats[chatID] = chat
        observeChat(chat)
        chatOps[chatID] = ops.count
        chatBytes[chatID] = Self.byteCount(ops)
        for op in ops {
            observeHLC(op.hlc)
        }
        return chat
    }

    // MARK: - Op writing

    private func appendWorkspaceOp(_ type: String, _ payload: Payload) throws {
        let seq = workspace.vv[deviceID, default: 0] + 1
        let op = Op(
            v: 1, doc: "workspace", device: deviceID, seq: seq,
            hlc: nextHLC(), type: type, payload: payload
        )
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
    }

    // MARK: - Helpers

    private func ensureOpen() throws {
        if closed { throw LocalDocsError.closed }
    }

    private func ensureWritableChat(_ chatID: String) throws {
        guard Self.validChatID(chatID) else { throw LocalDocsError.invalidChatID(chatID) }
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
