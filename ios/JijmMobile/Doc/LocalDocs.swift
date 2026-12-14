import Foundation

/// Errors thrown by the local projection service.
enum LocalDocsError: Error, LocalizedError {
    case emptyDirectory
    case invalidDeviceID(String)
    case invalidChatID(String)
    case unknownChat(String)
    case unknownItem(chatID: String, itemID: String)
    case invalidPayload(String)
    case closed
    case database(String)

    var errorDescription: String? {
        switch self {
        case .emptyDirectory:
            return "local projection: empty directory"
        case .invalidDeviceID(let path):
            return "local projection: \(path) does not hold 16 lowercase hex"
        case .invalidChatID(let id):
            return "local projection: invalid chat id \(id)"
        case .unknownChat(let id):
            return "local projection: unknown chat \(id)"
        case .unknownItem(let chatID, let itemID):
            return "local projection: chat \(chatID) has no item \(itemID)"
        case .invalidPayload(let message):
            return "local projection: \(message)"
        case .closed:
            return "local projection: service is closed"
        case .database(let message):
            return "local projection: \(message)"
        }
    }
}

/// The local read projection and outbox. It never owns or mutates document
/// state: workspace rows, chat metadata and transcript rows are a cache of
/// what the host published, and locally composed messages wait in the outbox
/// until `chat.send` accepts them.
final class LocalDocs: @unchecked Sendable {
    let directory: URL
    /// Attachment bytes keyed by their SHA-256. The projection stores only the
    /// reference, so bytes and rows can be evicted independently.
    let blobs: BlobStore
    let deviceID: String
    /// Kept for the app's startup policy; chat rows are loaded on demand in
    /// every mode.
    let loadsChatsOnOpen: Bool
    /// A legacy import that could not be completed, reported once at launch.
    private(set) var loadWarning: String?

    var workspaceID: String {
        lock.lock()
        defer { lock.unlock() }
        return workspace.workspaceId
    }

    private let store: ProjectionStore
    private let now: () -> Int64
    private let lock = NSLock()
    private var workspace: WorkspaceProjection
    private var itemCache: [String: [CachedChatItem]] = [:]
    private var dirtyItemChats: Set<String> = []
    private var batchDepth = 0
    private var diskChatReads = 0
    private var closed = false

    /// Ephemeral in-flight assistant replies stream under an engine id (`as:…`)
    /// until the host commits them as a 16-hex document row.
    static let streamReplyRowPrefix = "as:"

    static func isStreamReplyID(_ id: String) -> Bool {
        id.hasPrefix(streamReplyRowPrefix)
    }

    var repairedStreamRowChatIDs: Set<String> { store.repairedStreamRowChatIDs }

    /// Number of chats whose transcript is currently cached in memory.
    var loadedChatCount: Int {
        lock.lock()
        defer { lock.unlock() }
        return itemCache.count
    }

    /// Chat ids whose transcript is currently cached in memory.
    var loadedChatIDs: Set<String> {
        lock.lock()
        defer { lock.unlock() }
        return Set(itemCache.keys)
    }

    /// Transcript reads that had to come from SQLite rather than the cache.
    var diskChatReadCount: Int {
        lock.lock()
        defer { lock.unlock() }
        return diskChatReads
    }

    // MARK: - Init

    convenience init(loadChatsOnOpen: Bool = true) throws {
        try self.init(
            directory: Self.defaultDirectory(),
            loadChatsOnOpen: loadChatsOnOpen
        )
    }

    init(
        directory: URL,
        now: @escaping () -> Int64 = { Int64(Date().timeIntervalSince1970 * 1000) },
        compactOpLimit: Int = 0,
        compactByteLimit: Int64 = 0,
        loadChatsOnOpen: Bool = true
    ) throws {
        _ = compactOpLimit
        _ = compactByteLimit
        guard !directory.path.isEmpty else { throw LocalDocsError.emptyDirectory }
        try FileManager.default.createDirectory(
            at: directory,
            withIntermediateDirectories: true,
            attributes: [.posixPermissions: 0o700]
        )
        try? FileManager.default.setAttributes(
            [.posixPermissions: 0o700], ofItemAtPath: directory.path
        )

        let store = try ProjectionStore(directory: directory)
        let deviceID = try Self.loadOrCreateDeviceID(in: directory)
        var warning: String?
        do {
            try LegacyProjectionImporter.importIfNeeded(
                store: store,
                directory: directory,
                now: now
            )
        } catch {
            warning = "旧版本地缓存未能导入：\(error)"
        }

        var workspace = WorkspaceProjection(
            workspaceId: store.meta("workspace_id") ?? "",
            createdAt: Int64(store.meta("workspace_created_at") ?? "") ?? 0,
            projects: store.loadProjects(),
            chats: store.loadChats(),
            hosts: store.loadHosts(),
            terminalPresets: nil
        )
        let presets = store.loadTerminalPresets()
        if !presets.isEmpty {
            workspace.terminalPresets = presets
        }
        if workspace.workspaceId.isEmpty {
            workspace.workspaceId = Self.newHexID()
            try store.setMeta("workspace_id", workspace.workspaceId)
        }
        if workspace.createdAt == 0 {
            workspace.createdAt = now()
            try store.setMeta("workspace_created_at", String(workspace.createdAt))
        }
        if workspace.hosts[deviceID] == nil {
            let row = HostRow(
                name: Self.localHostname(),
                kind: "ios",
                lastSeenMs: now()
            )
            try store.saveHost(deviceID, row)
            workspace.hosts[deviceID] = row
        }

        self.directory = directory
        self.blobs = BlobStore(
            directory: directory.appendingPathComponent("blobs", isDirectory: true)
        )
        self.store = store
        self.deviceID = deviceID
        self.loadsChatsOnOpen = loadChatsOnOpen
        self.workspace = workspace
        self.now = now
        self.loadWarning = warning
        self.closed = false

        // A send that was in flight when the app stopped must be offered
        // again; the host assigns its own row id, so a repeat is harmless.
        for entry in store.outboxEntries() where entry.state == OutboxState.sending {
            try? store.updateOutbox(id: entry.id, state: OutboxState.queued)
        }

        if loadChatsOnOpen {
            for chatID in workspace.chats.keys where workspace.chats[chatID]?.deleted == false {
                itemCache[chatID] = store.loadChatItems(chatID: chatID)
            }
        }
    }

    deinit {
        store.close()
    }

    // MARK: - Lifecycle

    func close() throws {
        lock.lock()
        defer { lock.unlock() }
        if closed { return }
        closed = true
        let error = flushDirtyItemsLocked()
        store.close()
        if let error { throw error }
    }

    func flushWorkspaceWrites() throws {
        lock.lock()
        defer { lock.unlock() }
        try ensureOpen()
    }

    func flushPendingWrites() throws {
        lock.lock()
        defer { lock.unlock() }
        try ensureOpen()
        if let error = flushDirtyItemsLocked() { throw error }
    }

    /// Kept for callers that used to persist a derived chat index. The SQLite
    /// projection is written synchronously, so there is nothing to flush.
    @discardableResult
    func flushChatIndex() -> Bool {
        lock.lock()
        defer { lock.unlock() }
        return !closed
    }

    /// Runs a write batch. Transcript edits update the in-memory cache
    /// immediately; each touched chat is written to SQLite once when the
    /// outermost batch ends. A streaming delta or a seed of thousands of rows
    /// therefore costs one row-set write per chat instead of one per row.
    func withBatchedWrites(_ body: () throws -> Void) throws {
        lock.lock()
        do {
            try ensureOpen()
        } catch {
            lock.unlock()
            throw error
        }
        batchDepth += 1
        lock.unlock()

        var bodyError: Error?
        do {
            try body()
        } catch {
            bodyError = error
        }

        lock.lock()
        batchDepth -= 1
        var flushError: Error?
        if batchDepth == 0 {
            flushError = flushDirtyItemsLocked()
        }
        lock.unlock()

        if let flushError { throw flushError }
        if let bodyError { throw bodyError }
    }

    // MARK: - Workspace projection

    func workspaceSnapshot() -> WorkspaceProjection {
        lock.lock()
        defer { lock.unlock() }
        return workspace
    }

    struct WorkspaceProjectUpsert: Sendable {
        var id: String
        var name: String?
        var path: String?
        var hostID: String?
        var correctHostID: String?
        /// nil leaves the stored value alone; the host sends every field on
        /// every project frame, so a cleared owner arrives as empty strings.
        var botHome: Bool?
        var ownerHomeID: String?
        var ownerBotID: String?
        var bots: [ProjectBotRow]?
    }

    struct WorkspaceChatUpsert: Sendable {
        var id: String
        var title: String?
        var projectID: String?
        var hostID: String?
        var correctHostID: String?
        var role: String?
        var botID: String?
        var parentChat: String?
        var updatedAt: Int64?
        /// The host's archive stamp, when the host sends one. A host that
        /// predates the field omits it and the row keeps what it had.
        var archivedAt: Int64?
    }

    @discardableResult
    func applyWorkspaceProjectsBuffered(_ items: [WorkspaceProjectUpsert]) throws -> Bool {
        lock.lock()
        defer { lock.unlock() }
        try ensureOpen()
        var changed: [(String, ProjectRow)] = []
        for item in items {
            guard !item.id.isEmpty else { continue }
            if var existing = workspace.projects[item.id] {
                guard !existing.deleted else { continue }
                var row = existing
                var dirty = false
                if let name = item.name, name != row.name {
                    row.name = name
                    dirty = true
                }
                if let path = item.path, path != row.path {
                    row.path = path
                    dirty = true
                }
                if let correct = item.correctHostID, !correct.isEmpty,
                   isClientDeviceHost(row.hostId), correct != row.hostId {
                    row.hostId = correct
                    dirty = true
                }
                if let botHome = item.botHome, botHome != row.botHome {
                    row.botHome = botHome
                    dirty = true
                }
                if let ownerHomeID = item.ownerHomeID, let ownerBotID = item.ownerBotID,
                   ownerHomeID != row.ownerHomeId || ownerBotID != row.ownerBotId {
                    row.ownerHomeId = ownerHomeID
                    row.ownerBotId = ownerBotID
                    dirty = true
                }
                if let bots = item.bots, bots != row.bots {
                    row.bots = bots
                    dirty = true
                }
                if dirty {
                    existing = row
                    changed.append((item.id, row))
                }
            } else {
                var row = ProjectRow()
                row.name = item.name ?? ""
                row.path = item.path ?? ""
                row.hostId = item.hostID ?? ""
                row.createdAt = now()
                row.botHome = item.botHome ?? false
                row.ownerHomeId = item.ownerHomeID ?? ""
                row.ownerBotId = item.ownerBotID ?? ""
                row.bots = item.bots ?? []
                changed.append((item.id, row))
            }
        }
        guard !changed.isEmpty else { return false }
        try store.transaction {
            for (id, row) in changed {
                try store.saveProject(id, row)
            }
        }
        for (id, row) in changed {
            workspace.projects[id] = row
        }
        return true
    }

    func applyWorkspaceChatsBuffered(
        _ items: [WorkspaceChatUpsert]
    ) throws -> (wroteAny: Bool, hostIDs: [String: String]) {
        lock.lock()
        defer { lock.unlock() }
        try ensureOpen()
        var changed: [(String, ChatRow)] = []
        var hostIDs: [String: String] = [:]
        for item in items {
            guard !item.id.isEmpty else { continue }
            if var existing = workspace.chats[item.id] {
                if existing.deleted {
                    hostIDs[item.id] = existing.hostId
                    continue
                }
                var row = existing
                var dirty = false
                if let title = item.title, title != row.title {
                    row.title = title
                    dirty = true
                }
                if let projectID = item.projectID, projectID != row.projectId {
                    row.projectId = projectID
                    dirty = true
                }
                if let role = item.role, role != row.role {
                    row.role = role
                    dirty = true
                }
                if let botID = item.botID, botID != row.botId {
                    row.botId = botID
                    dirty = true
                }
                if let parentChat = item.parentChat, parentChat != row.parentChat {
                    row.parentChat = parentChat
                    dirty = true
                }
                if let updatedAt = item.updatedAt, updatedAt != row.updatedAt {
                    row.updatedAt = updatedAt
                    dirty = true
                }
                if let archivedAt = item.archivedAt, archivedAt != (row.archivedAt ?? 0) {
                    row.archivedAt = archivedAt
                    dirty = true
                }
                if let correct = item.correctHostID, !correct.isEmpty,
                   isClientDeviceHost(row.hostId), correct != row.hostId {
                    row.hostId = correct
                    dirty = true
                }
                if dirty {
                    existing = row
                    changed.append((item.id, row))
                }
                hostIDs[item.id] = row.hostId
            } else {
                var row = ChatRow()
                row.title = item.title ?? ""
                row.projectId = item.projectID ?? ""
                row.hostId = item.hostID ?? ""
                row.role = item.role
                row.botId = item.botID
                row.parentChat = item.parentChat
                row.createdAt = now()
                row.updatedAt = item.updatedAt ?? row.createdAt
                row.archivedAt = item.archivedAt
                changed.append((item.id, row))
                hostIDs[item.id] = row.hostId
            }
        }
        guard !changed.isEmpty else { return (false, hostIDs) }
        try store.transaction {
            for (id, row) in changed {
                try store.saveChat(id, row)
            }
        }
        for (id, row) in changed {
            workspace.chats[id] = row
        }
        return (true, hostIDs)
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
        guard !id.isEmpty else {
            throw LocalDocsError.invalidPayload("chat id is empty")
        }
        if var row = workspace.chats[id] {
            guard !row.deleted else { return }
            var dirty = false
            if let title, title != row.title {
                row.title = title
                dirty = true
            }
            if let projectID, projectID != row.projectId {
                row.projectId = projectID
                dirty = true
            }
            if let model, model != row.model {
                row.model = model
                dirty = true
            }
            if let effort, effort != row.effort {
                row.effort = effort
                dirty = true
            }
            if let mode, mode != row.mode {
                row.mode = mode
                dirty = true
            }
            if let role, role != row.role {
                row.role = role
                dirty = true
            }
            if let botID, botID != row.botId {
                row.botId = botID
                dirty = true
            }
            if let updatedAt, updatedAt != row.updatedAt {
                row.updatedAt = updatedAt
                dirty = true
            }
            guard dirty else { return }
            try store.saveChat(id, row)
            workspace.chats[id] = row
            return
        }
        let created = createdAt ?? now()
        var row = ChatRow()
        row.title = title ?? ""
        row.projectId = projectID ?? ""
        row.hostId = fallbackToProjectHost
            ? (hostID ?? chatHost(projectID ?? ""))
            : (hostID ?? "")
        row.model = model ?? ""
        row.effort = effort ?? ""
        row.mode = mode ?? ""
        row.role = role
        row.botId = botID
        row.createdAt = created
        row.updatedAt = updatedAt ?? created
        try store.saveChat(id, row)
        workspace.chats[id] = row
    }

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
        guard !id.isEmpty else {
            throw LocalDocsError.invalidPayload("project id is empty")
        }
        if var row = workspace.projects[id] {
            guard !row.deleted else { return }
            var dirty = false
            if let name, name != row.name {
                row.name = name
                dirty = true
            }
            if let path, path != row.path {
                row.path = path
                dirty = true
            }
            guard dirty else { return }
            try store.saveProject(id, row)
            workspace.projects[id] = row
            return
        }
        var row = ProjectRow()
        row.name = name ?? ""
        row.path = path ?? ""
        row.hostId = hostID ?? ""
        row.createdAt = createdAt ?? now()
        try store.saveProject(id, row)
        workspace.projects[id] = row
    }

    func updateChatPresentation(
        id: String,
        title: String? = nil,
        archivedAt: Int64? = nil
    ) throws {
        lock.lock()
        defer { lock.unlock() }
        try ensureOpen()
        guard var row = workspace.chats[id], !row.deleted else {
            throw LocalDocsError.invalidPayload("chat is unavailable")
        }
        var dirty = false
        if let title, title != row.title {
            row.title = title
            row.autoTitle = false
            dirty = true
        }
        if let archivedAt, archivedAt != (row.archivedAt ?? 0) {
            row.archivedAt = archivedAt
            dirty = true
        }
        guard dirty else { return }
        try store.saveChat(id, row)
        workspace.chats[id] = row
    }

    func deleteChat(id: String) throws {
        lock.lock()
        defer { lock.unlock() }
        try ensureOpen()
        guard Self.validChatID(id) else { throw LocalDocsError.invalidChatID(id) }
        var row = workspace.chats[id] ?? ChatRow()
        row.deleted = true
        try store.saveChat(id, row)
        workspace.chats[id] = row
        itemCache.removeValue(forKey: id)
        dirtyItemChats.remove(id)
        try store.deleteChatItems(chatID: id)
        try store.deleteOutbox(chatID: id)
    }

    /// Migrates a locally created pending chat (`local:...`) to the host-assigned
    /// chat ID once the host creates it on reconnect.
    func renameChat(from oldID: String, to newID: String) throws {
        lock.lock()
        defer { lock.unlock() }
        try ensureOpen()
        guard Self.validChatID(oldID), Self.validChatID(newID), oldID != newID else {
            return
        }
        try store.renameChat(from: oldID, to: newID)
        if let oldRow = workspace.chats.removeValue(forKey: oldID),
           workspace.chats[newID] == nil {
            workspace.chats[newID] = oldRow
        }
        if let cached = itemCache.removeValue(forKey: oldID), itemCache[newID] == nil {
            itemCache[newID] = cached
        }
        if dirtyItemChats.remove(oldID) != nil {
            dirtyItemChats.insert(newID)
        }
    }

    /// The host-owned session id. It is kept locally for the chat.open
    /// handshake; there is no document write behind it anymore.
    func setChatSession(id: String, sessionID: String) throws {
        lock.lock()
        defer { lock.unlock() }
        try ensureOpen()
        guard var row = workspace.chats[id], !row.deleted else {
            throw LocalDocsError.unknownChat(id)
        }
        guard row.sessionId != sessionID else { return }
        row.sessionId = sessionID
        try store.saveChat(id, row)
        workspace.chats[id] = row
    }

    @discardableResult
    func correctChatHost(id: String, to hostID: String) throws -> Bool {
        lock.lock()
        defer { lock.unlock() }
        try ensureOpen()
        guard !id.isEmpty, !hostID.isEmpty,
              var row = workspace.chats[id], !row.deleted,
              isClientDeviceHost(row.hostId), row.hostId != hostID else {
            return false
        }
        row.hostId = hostID
        try store.saveChat(id, row)
        workspace.chats[id] = row
        return true
    }

    @discardableResult
    func correctProjectHost(id: String, to hostID: String) throws -> Bool {
        lock.lock()
        defer { lock.unlock() }
        try ensureOpen()
        guard !id.isEmpty, !hostID.isEmpty,
              var row = workspace.projects[id], !row.deleted,
              isClientDeviceHost(row.hostId), row.hostId != hostID else {
            return false
        }
        row.hostId = hostID
        try store.saveProject(id, row)
        workspace.projects[id] = row
        return true
    }

    func upsertHost(id: String, name: String, kind: String, lastSeenMs: Int64) throws {
        lock.lock()
        defer { lock.unlock() }
        try ensureOpen()
        guard !id.isEmpty else {
            throw LocalDocsError.invalidPayload("host id is empty")
        }
        let row = HostRow(name: name, kind: kind, lastSeenMs: lastSeenMs)
        try store.saveHost(id, row)
        workspace.hosts[id] = row
    }

    private func isClientDeviceHost(_ hostID: String) -> Bool {
        if hostID.isEmpty || hostID == deviceID { return true }
        return workspace.hosts[hostID]?.kind == "ios"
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

    // MARK: - Chat items (host projection)

    /// Replaces one chat's cached transcript with a complete host snapshot.
    /// Sent outbox rows echoed by the snapshot are removed and their local
    /// placeholder ids returned so the foreground can drop them.
    @discardableResult
    func replaceChatItems(
        chatID: String,
        items: [ChatItemPayload],
        createdMs: Int64
    ) throws -> Set<String> {
        lock.lock()
        defer { lock.unlock() }
        try ensureOpen()
        guard Self.validChatID(chatID) else { throw LocalDocsError.invalidChatID(chatID) }
        let reconciled = reconcileOutboxEchoLocked(chatID: chatID, incoming: items)
        let author = itemAuthorLocked(chatID)
        let cached = items.map {
            LocalProjection.item(from: $0, author: author, createdMs: createdMs)
        }
        try saveItemsLocked(chatID: chatID, items: cached)
        return reconciled
    }

    /// Merges an incremental or truncated host update into the cache.
    /// Matching ids replace in place; new ids append in payload order.
    @discardableResult
    func mergeChatItems(
        chatID: String,
        items: [ChatItemPayload],
        removed: [String] = [],
        dropStaleStreamRows: Bool = false,
        createdMs: Int64
    ) throws -> Set<String> {
        lock.lock()
        defer { lock.unlock() }
        try ensureOpen()
        guard Self.validChatID(chatID) else { throw LocalDocsError.invalidChatID(chatID) }
        let reconciled = reconcileOutboxEchoLocked(chatID: chatID, incoming: items)
        let author = itemAuthorLocked(chatID)
        var current = try itemsLocked(chatID)
        let removedSet = Set(removed)
        let incomingSet = dropStaleStreamRows ? Set(items.map(\.id)) : []
        if !removedSet.isEmpty || dropStaleStreamRows {
            current.removeAll { item in
                removedSet.contains(item.id) ||
                    (dropStaleStreamRows && Self.isStreamReplyID(item.id) && !incomingSet.contains(item.id))
            }
        }
        var indexByID: [String: Int] = [:]
        indexByID.reserveCapacity(current.count + items.count)
        for (index, item) in current.enumerated() {
            indexByID[item.id] = index
        }
        for payload in items where !removedSet.contains(payload.id) {
            let item = LocalProjection.item(
                from: payload,
                author: author,
                createdMs: createdMs
            )
            if let index = indexByID[item.id] {
                current[index] = item
            } else {
                indexByID[item.id] = current.count
                current.append(item)
            }
        }
        try saveItemsLocked(chatID: chatID, items: current)
        return reconciled
    }

    /// The effective author for rows this host published. A phone placeholder
    /// row falls back to the literal "host" the wire projection uses.
    private func itemAuthorLocked(_ chatID: String) -> String {
        let hostID = workspace.chats[chatID]?.hostId ?? ""
        if !hostID.isEmpty, hostID != deviceID {
            return hostID
        }
        return "host"
    }

    func loadChatItems(_ chatID: String) throws -> [LocalChatItem] {
        lock.lock()
        defer { lock.unlock() }
        try ensureOpen()
        guard Self.validChatID(chatID) else { throw LocalDocsError.invalidChatID(chatID) }
        let cached = try itemsLocked(chatID)
        var result = cached.map { LocalChatItem(cached: $0) }
        let storedIDs = Set(result.map(\.id))
        for entry in store.outboxEntries(chatID: chatID) where !storedIDs.contains(entry.itemID) {
            result.append(LocalChatItem(queued: entry, deviceID: deviceID))
        }
        return result
    }

    /// Appends a row this phone composed. A user row goes to the outbox; any
    /// other row is cached directly (previews and tests use this path).
    /// Returns the local row id shown until the host echoes the real one.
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
        _ = textAsOverride
        lock.lock()
        defer { lock.unlock() }
        try ensureOpen()
        guard Self.validChatID(chatID) else { throw LocalDocsError.invalidChatID(chatID) }
        if workspace.chats[chatID]?.deleted == true {
            throw LocalDocsError.unknownChat(chatID)
        }
        let author = author ?? deviceID
        let created = createdMs ?? now()
        if author == deviceID, kind == "user" {
            let entry = QueuedChatMessage(
                id: Self.newHexID(),
                itemID: id ?? "",
                chatID: chatID,
                text: text ?? "",
                blobs: blobs,
                createdMs: created,
                state: OutboxState.queued,
                attempt: 0,
                error: nil
            )
            var stored = entry
            if stored.itemID.isEmpty {
                stored.itemID = "outbox:\(stored.id)"
            }
            try store.insertOutbox(stored)
            return stored.itemID
        }
        let itemID = id ?? Self.newHexID()
        var current = try itemsLocked(chatID)
        guard !current.contains(where: { $0.id == itemID }) else { return itemID }
        current.append(CachedChatItem(
            id: itemID,
            kind: kind,
            author: author,
            createdMs: created,
            text: text ?? "",
            fields: fields,
            blobs: blobs,
            exec: nil
        ))
        try saveItemsLocked(chatID: chatID, items: current)
        return itemID
    }

    func chatItemExists(_ chatID: String, itemID: String) throws -> Bool {
        lock.lock()
        defer { lock.unlock() }
        try ensureOpen()
        guard Self.validChatID(chatID) else { throw LocalDocsError.invalidChatID(chatID) }
        if try itemsLocked(chatID).contains(where: { $0.id == itemID }) { return true }
        return store.outboxEntries(chatID: chatID).contains { $0.itemID == itemID }
    }

    func chatItemAuthor(_ chatID: String, itemID: String) throws -> String? {
        lock.lock()
        defer { lock.unlock() }
        try ensureOpen()
        guard Self.validChatID(chatID) else { throw LocalDocsError.invalidChatID(chatID) }
        if let item = try itemsLocked(chatID).first(where: { $0.id == itemID }) {
            return item.author
        }
        if store.outboxEntries(chatID: chatID).contains(where: { $0.itemID == itemID }) {
            return deviceID
        }
        return nil
    }

    func chatItemExec(_ chatID: String, itemID: String) throws -> Exec? {
        lock.lock()
        defer { lock.unlock() }
        try ensureOpen()
        guard Self.validChatID(chatID) else { throw LocalDocsError.invalidChatID(chatID) }
        return try itemsLocked(chatID).first(where: { $0.id == itemID })?.exec
    }

    func setChatItemText(
        _ chatID: String,
        itemID: String,
        text: String,
        asOverride: Bool = false
    ) throws {
        _ = asOverride
        lock.lock()
        defer { lock.unlock() }
        try ensureOpen()
        guard Self.validChatID(chatID) else { throw LocalDocsError.invalidChatID(chatID) }
        var current = try itemsLocked(chatID)
        if let index = current.firstIndex(where: { $0.id == itemID }) {
            current[index].text = text
            try saveItemsLocked(chatID: chatID, items: current)
            return
        }
        if let entry = store.outboxEntries(chatID: chatID).first(where: { $0.itemID == itemID }) {
            try store.updateOutboxText(id: entry.id, text: text)
            return
        }
        throw LocalDocsError.unknownItem(chatID: chatID, itemID: itemID)
    }

    func setChatItemFields(
        _ chatID: String,
        itemID: String,
        fields: [String: JSONValue]
    ) throws {
        lock.lock()
        defer { lock.unlock() }
        try ensureOpen()
        guard Self.validChatID(chatID) else { throw LocalDocsError.invalidChatID(chatID) }
        var current = try itemsLocked(chatID)
        guard let index = current.firstIndex(where: { $0.id == itemID }) else {
            throw LocalDocsError.unknownItem(chatID: chatID, itemID: itemID)
        }
        for (name, value) in fields {
            current[index].fields[name] = value
        }
        try saveItemsLocked(chatID: chatID, items: current)
    }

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
        guard Self.validChatID(chatID) else { throw LocalDocsError.invalidChatID(chatID) }
        guard !blobID.isEmpty else {
            throw LocalDocsError.invalidPayload("blob id is empty")
        }
        let ref = BlobRef(blobId: blobID, name: name, mediaType: mediaType, w: w, h: h)
        var current = try itemsLocked(chatID)
        if let index = current.firstIndex(where: { $0.id == itemID }) {
            if current[index].blobs.contains(where: { $0.blobId == blobID }) { return }
            current[index].blobs.append(ref)
            try saveItemsLocked(chatID: chatID, items: current)
            return
        }
        if var entry = store.outboxEntries(chatID: chatID).first(where: { $0.itemID == itemID }) {
            if entry.blobs.contains(where: { $0.blobId == blobID }) { return }
            entry.blobs.append(ref)
            try store.insertOutbox(entry)
            return
        }
        throw LocalDocsError.unknownItem(chatID: chatID, itemID: itemID)
    }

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
        guard Self.validChatID(chatID) else { throw LocalDocsError.invalidChatID(chatID) }
        var current = try itemsLocked(chatID)
        if let index = current.firstIndex(where: { $0.id == itemID }) {
            current[index].exec = Exec(
                state: state,
                hostId: hostID,
                attempt: attempt,
                error: error
            )
            try saveItemsLocked(chatID: chatID, items: current)
            return
        }
        // A queued row turns into a cached row once the host has executed it.
        guard let entry = store.outboxEntries(chatID: chatID).first(where: { $0.itemID == itemID }) else {
            throw LocalDocsError.unknownItem(chatID: chatID, itemID: itemID)
        }
        try store.deleteOutbox(id: entry.id)
        current.append(CachedChatItem(
            id: entry.itemID,
            kind: "user",
            author: deviceID,
            createdMs: entry.createdMs,
            text: entry.text,
            fields: [:],
            blobs: entry.blobs,
            exec: Exec(state: state, hostId: hostID, attempt: attempt, error: error)
        ))
        try saveItemsLocked(chatID: chatID, items: current)
    }

    /// Re-queues an item through the outbox. A host row that failed is
    /// replaced by a fresh local placeholder; a queued row just resets its
    /// retry counter. Returns the placeholder id now shown for the message.
    @discardableResult
    func retryChatItem(_ chatID: String, itemID: String, attempt: Int) throws -> String? {
        lock.lock()
        defer { lock.unlock() }
        try ensureOpen()
        guard Self.validChatID(chatID) else { throw LocalDocsError.invalidChatID(chatID) }
        if let entry = store.outboxEntries(chatID: chatID).first(where: { $0.itemID == itemID }) {
            try store.updateOutbox(
                id: entry.id,
                state: OutboxState.queued,
                error: nil,
                attempt: attempt
            )
            return entry.itemID
        }
        var current = try itemsLocked(chatID)
        guard let index = current.firstIndex(where: { $0.id == itemID }) else {
            throw LocalDocsError.unknownItem(chatID: chatID, itemID: itemID)
        }
        let old = current.remove(at: index)
        try saveItemsLocked(chatID: chatID, items: current)
        let outboxID = Self.newHexID()
        let entry = QueuedChatMessage(
            id: outboxID,
            itemID: "outbox:\(outboxID)",
            chatID: chatID,
            text: old.text,
            blobs: old.blobs,
            createdMs: now(),
            state: OutboxState.queued,
            attempt: attempt,
            error: nil
        )
        try store.insertOutbox(entry)
        return entry.itemID
    }

    // MARK: - Projection queries

    /// Chats with at least one queued or in-flight outbox entry.
    func indexedPendingLocalChatIDs() -> Set<String> {
        lock.lock()
        defer { lock.unlock() }
        guard !closed else { return [] }
        return Set(
            store.outboxEntries()
                .filter { $0.state == OutboxState.queued || $0.state == OutboxState.sending }
                .map(\.chatID)
        )
    }

    /// Whether one chat has a queued or in-flight outbox entry.
    func hasPendingLocal(_ chatID: String) -> Bool? {
        lock.lock()
        defer { lock.unlock() }
        guard !closed else { return nil }
        return store.outboxEntries(chatID: chatID).contains {
            $0.state == OutboxState.queued || $0.state == OutboxState.sending
        }
    }

    /// Blob ids every outbox entry still references. Callers keep these out
    /// of LRU eviction until the host has the message.
    func indexedPendingBlobIDs(forChatIDs chatIDs: [String]? = nil) -> Set<String> {
        lock.lock()
        defer { lock.unlock() }
        guard !closed else { return [] }
        let entries: [QueuedChatMessage]
        if let chatIDs {
            let wanted = Set(chatIDs)
            entries = store.outboxEntries().filter { wanted.contains($0.chatID) }
        } else {
            entries = store.outboxEntries()
        }
        var ids: Set<String> = []
        for entry in entries {
            for ref in entry.blobs { ids.insert(ref.blobId) }
        }
        return ids
    }

    /// Blob ids referenced by the cached transcripts of the given chats.
    func indexedBlobIDs(forChatIDs chatIDs: [String]) -> [String] {
        lock.lock()
        defer { lock.unlock() }
        guard !closed else { return [] }
        var result: [String] = []
        var seen: Set<String> = []
        for chatID in chatIDs {
            let items = (try? itemsLocked(chatID)) ?? []
            for item in items {
                for ref in item.blobs where seen.insert(ref.blobId).inserted {
                    result.append(ref.blobId)
                }
            }
            for entry in store.outboxEntries(chatID: chatID) {
                for ref in entry.blobs where seen.insert(ref.blobId).inserted {
                    result.append(ref.blobId)
                }
            }
        }
        return result
    }

    /// The projection is one SQLite database, so there is no partial index to
    /// race against eviction.
    func hasIncompleteChatIndex() -> Bool {
        false
    }

    // MARK: - Outbox

    /// Queued entries in age order. Only `queued` rows are offered; a row in
    /// flight is picked up again after a relaunch resets it.
    func queuedMessages(chatIDs: Set<String>? = nil) -> [QueuedChatMessage] {
        lock.lock()
        defer { lock.unlock() }
        guard !closed else { return [] }
        let entries = store.outboxEntries()
            .filter { $0.state == OutboxState.queued }
        guard let chatIDs else { return entries }
        return entries.filter { chatIDs.contains($0.chatID) }
    }

    func markOutboxSending(_ id: String) throws {
        lock.lock()
        defer { lock.unlock() }
        try ensureOpen()
        try store.updateOutbox(id: id, state: OutboxState.sending)
    }

    func markOutboxQueued(_ id: String) throws {
        lock.lock()
        defer { lock.unlock() }
        try ensureOpen()
        try store.updateOutbox(id: id, state: OutboxState.queued)
    }

    func markOutboxSent(_ id: String) throws {
        lock.lock()
        defer { lock.unlock() }
        try ensureOpen()
        try store.updateOutbox(id: id, state: OutboxState.sent)
    }

    func markOutboxError(_ id: String, error: String) throws {
        lock.lock()
        defer { lock.unlock() }
        try ensureOpen()
        try store.updateOutbox(id: id, state: OutboxState.failed, error: error)
    }

    /// Removes sent outbox rows that the host's projection now contains.
    /// Matching is the host echo rule: same user text and same picture
    /// presence. Returns the local placeholder row ids the caller must drop.
    @discardableResult
    func reconcileOutboxEcho(
        chatID: String,
        items: [ChatItemPayload]
    ) -> Set<String> {
        lock.lock()
        defer { lock.unlock() }
        guard !closed else { return [] }
        return reconcileOutboxEchoLocked(chatID: chatID, incoming: items)
    }

    private func reconcileOutboxEchoLocked(
        chatID: String,
        incoming: [ChatItemPayload]
    ) -> Set<String> {
        let entries = store.outboxEntries(chatID: chatID)
            .filter { $0.state == OutboxState.sent }
        guard !entries.isEmpty else { return [] }
        var used = Set<Int>()
        var removed = Set<String>()
        for entry in entries {
            let text = entry.text.trimmingCharacters(in: .whitespacesAndNewlines)
            guard let index = incoming.indices.first(where: { index in
                guard !used.contains(index) else { return false }
                let item = incoming[index]
                guard item.kind == "user" else { return false }
                guard (item.text ?? "").trimmingCharacters(in: .whitespacesAndNewlines) == text else {
                    return false
                }
                let incomingHasImages = item.hasImages == true || item.images?.isEmpty == false
                return incomingHasImages == !entry.blobs.isEmpty
            }) else { continue }
            used.insert(index)
            try? store.deleteOutbox(id: entry.id)
            removed.insert(entry.itemID)
        }
        return removed
    }

    // MARK: - Repair

    /// Backs up the projection and legacy files, then starts a fresh local
    /// projection. Device identity and blob bytes are kept.
    @discardableResult
    func resetForRepair() throws -> URL? {
        lock.lock()
        defer { lock.unlock() }
        try ensureOpen()
        let backup = try backupProjection()
        try resetLocked()
        return backup
    }

    func resetWorkspace(workspaceId: String) throws {
        lock.lock()
        defer { lock.unlock() }
        try ensureOpen()
        guard !workspaceId.isEmpty else {
            throw LocalDocsError.invalidPayload("workspace id is empty")
        }
        try resetLocked(workspaceId: workspaceId)
    }

    private func resetLocked(workspaceId: String? = nil) throws {
        try store.clearWorkspaceRows()
        itemCache.removeAll()
        dirtyItemChats.removeAll()
        let freshID = workspaceId ?? Self.newHexID()
        let created = now()
        workspace = WorkspaceProjection(
            workspaceId: freshID,
            createdAt: created,
            projects: [:],
            chats: [:],
            hosts: [:],
            terminalPresets: nil
        )
        try store.setMeta("workspace_id", freshID)
        try store.setMeta("workspace_created_at", String(created))
        try store.setMeta("legacy_imported", "1")
        let host = HostRow(name: Self.localHostname(), kind: "ios", lastSeenMs: created)
        try store.saveHost(deviceID, host)
        workspace.hosts[deviceID] = host
    }

    private func backupProjection() throws -> URL? {
        let manager = FileManager.default
        let base = directory.deletingLastPathComponent()
        let stamp = Int64(Date().timeIntervalSince1970 * 1000)
        var backup = base.appendingPathComponent(
            "jijm-repair-backup-\(stamp)",
            isDirectory: true
        )
        var suffix = 2
        while manager.fileExists(atPath: backup.path) {
            backup = base.appendingPathComponent(
                "jijm-repair-backup-\(stamp)-\(suffix)",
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
        for name in names where Self.isProjectionBackupName(name) {
            try manager.copyItem(
                at: directory.appendingPathComponent(name),
                to: backup.appendingPathComponent(name)
            )
        }
        return backup
    }

    private static func isProjectionBackupName(_ name: String) -> Bool {
        if name == "projection.sqlite" || name == "projection.sqlite-wal"
            || name == "projection.sqlite-shm" || name == "workspace.snapshot.json"
            || name == "workspace.ops.jsonl" || name == "adoption-pending.json" {
            return true
        }
        return name.hasPrefix("chat-")
    }

    // MARK: - Item cache

    private func itemsLocked(_ chatID: String) throws -> [CachedChatItem] {
        if let cached = itemCache[chatID] { return cached }
        let items = store.loadChatItems(chatID: chatID)
        diskChatReads += 1
        itemCache[chatID] = items
        return items
    }

    /// Writes every chat whose transcript changed while a batch was open.
    /// A failed chat stays dirty so the next flush retries it.
    private func flushDirtyItemsLocked() -> Error? {
        guard !dirtyItemChats.isEmpty else { return nil }
        var stillDirty: Set<String> = []
        var firstError: Error?
        for chatID in dirtyItemChats {
            guard let items = itemCache[chatID] else { continue }
            do {
                try store.saveChatItems(chatID: chatID, items: items)
            } catch {
                stillDirty.insert(chatID)
                if firstError == nil { firstError = error }
            }
        }
        dirtyItemChats = stillDirty
        return firstError
    }

    private func saveItemsLocked(chatID: String, items: [CachedChatItem]) throws {
        itemCache[chatID] = items
        if batchDepth > 0 {
            dirtyItemChats.insert(chatID)
            return
        }
        try store.saveChatItems(chatID: chatID, items: items)
    }

    // MARK: - Helpers

    private func ensureOpen() throws {
        if closed { throw LocalDocsError.closed }
    }

    static func isQueuedExecState(_ state: String?) -> Bool {
        guard let state else { return true }
        return state.isEmpty || state == "queued" || state == "waiting_blob"
    }

    static func defaultDirectory() -> URL {
        let base = FileManager.default
            .urls(for: .applicationSupportDirectory, in: .userDomainMask).first
            ?? FileManager.default.temporaryDirectory
        return base
            .appendingPathComponent("JijmMobile", isDirectory: true)
            .appendingPathComponent("docs", isDirectory: true)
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

    static func newHexID() -> String {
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
}
