import Foundation
import SQLite3

private let sqliteTransient = unsafeBitCast(-1, to: sqlite3_destructor_type.self)

/// The SQLite read projection cache. It stores only rows the host already
/// published: workspace metadata, chat metadata, transcript rows and the
/// locally queued outbox. It never applies operations, merges stamps or
/// decides document state; the host owns the document.
final class ProjectionStore {
    static let streamRowRepairKey = "chat_stream_row_repair"

    let url: URL
    private(set) var repairedStreamRowChatIDs: Set<String> = []

    private var db: OpaquePointer?

    init(directory: URL) throws {
        guard !directory.path.isEmpty else { throw LocalDocsError.emptyDirectory }
        try FileManager.default.createDirectory(
            at: directory,
            withIntermediateDirectories: true,
            attributes: [.posixPermissions: 0o700]
        )
        try? FileManager.default.setAttributes(
            [.posixPermissions: 0o700], ofItemAtPath: directory.path
        )
        let url = directory.appendingPathComponent("projection.sqlite", isDirectory: false)
        var handle: OpaquePointer?
        let flags = SQLITE_OPEN_CREATE | SQLITE_OPEN_READWRITE | SQLITE_OPEN_FULLMUTEX
        let status = sqlite3_open_v2(url.path, &handle, flags, nil)
        guard status == SQLITE_OK, let handle else {
            if let handle { sqlite3_close(handle) }
            throw LocalDocsError.database("无法打开投影缓存")
        }
        self.url = url
        db = handle
        sqlite3_busy_timeout(handle, 5_000)
        do {
            try exec("PRAGMA journal_mode=WAL")
            try exec("PRAGMA synchronous=NORMAL")
            try migrate()
        } catch {
            sqlite3_close(handle)
            db = nil
            throw error
        }
    }

    deinit {
        if let db { sqlite3_close(db) }
    }

    func close() {
        guard let db else { return }
        sqlite3_close(db)
        self.db = nil
    }

    // MARK: - Schema

    private func migrate() throws {
        try exec("""
            CREATE TABLE IF NOT EXISTS meta (
                key TEXT PRIMARY KEY,
                value TEXT NOT NULL
            );
            CREATE TABLE IF NOT EXISTS projects (
                id TEXT PRIMARY KEY,
                name TEXT NOT NULL DEFAULT '',
                host_id TEXT NOT NULL DEFAULT '',
                path TEXT NOT NULL DEFAULT '',
                created_at INTEGER NOT NULL DEFAULT 0,
                deleted INTEGER NOT NULL DEFAULT 0,
                bot_home INTEGER NOT NULL DEFAULT 0,
                owner_home_id TEXT NOT NULL DEFAULT '',
                owner_bot_id TEXT NOT NULL DEFAULT '',
                bots TEXT
            );
            CREATE TABLE IF NOT EXISTS chats (
                id TEXT PRIMARY KEY,
                title TEXT NOT NULL DEFAULT '',
                project_id TEXT NOT NULL DEFAULT '',
                host_id TEXT NOT NULL DEFAULT '',
                model TEXT NOT NULL DEFAULT '',
                effort TEXT NOT NULL DEFAULT '',
                mode TEXT NOT NULL DEFAULT '',
                session_id TEXT NOT NULL DEFAULT '',
                created_at INTEGER NOT NULL DEFAULT 0,
                updated_at INTEGER NOT NULL DEFAULT 0,
                archived_at INTEGER,
                auto_title INTEGER NOT NULL DEFAULT 0,
                layerfs_project TEXT,
                role TEXT,
                bot_id TEXT,
                parent_chat TEXT,
                deleted INTEGER NOT NULL DEFAULT 0
            );
            CREATE TABLE IF NOT EXISTS hosts (
                id TEXT PRIMARY KEY,
                name TEXT NOT NULL DEFAULT '',
                kind TEXT NOT NULL DEFAULT '',
                last_seen_ms INTEGER NOT NULL DEFAULT 0
            );
            CREATE TABLE IF NOT EXISTS terminal_presets (
                id TEXT PRIMARY KEY,
                name TEXT NOT NULL DEFAULT '',
                command TEXT NOT NULL DEFAULT '',
                host_commands TEXT,
                created_at INTEGER NOT NULL DEFAULT 0,
                deleted INTEGER NOT NULL DEFAULT 0
            );
            CREATE TABLE IF NOT EXISTS chat_items (
                chat_id TEXT NOT NULL,
                position INTEGER NOT NULL,
                item_json TEXT NOT NULL,
                PRIMARY KEY (chat_id, position)
            );
            CREATE TABLE IF NOT EXISTS outbox (
                id TEXT PRIMARY KEY,
                chat_id TEXT NOT NULL,
                item_id TEXT NOT NULL,
                text TEXT NOT NULL,
                blobs TEXT NOT NULL,
                created_ms INTEGER NOT NULL,
                state TEXT NOT NULL,
                error TEXT,
                attempt INTEGER NOT NULL DEFAULT 0
            );
            CREATE INDEX IF NOT EXISTS outbox_chat ON outbox (chat_id, state);
            CREATE INDEX IF NOT EXISTS outbox_state ON outbox (state, created_ms);
            """)
        // Older caches predate these columns; the CREATE above only covers a
        // fresh database, so add each one that is missing.
        for column in [
            "bot_home INTEGER NOT NULL DEFAULT 0",
            "owner_home_id TEXT NOT NULL DEFAULT ''",
            "owner_bot_id TEXT NOT NULL DEFAULT ''",
            "bots TEXT",
        ] {
            try? exec("ALTER TABLE projects ADD COLUMN \(column)")
        }
        try? exec("ALTER TABLE chats ADD COLUMN parent_chat TEXT")
        if meta(Self.streamRowRepairKey) != "1" {
            try repairStaleStreamRows()
        }
    }

    /// Removes stale ephemeral stream rows (`as:…`) left in `chat_items` by
    /// earlier truncated snapshots/deltas once so existing caches heal on open.
    private func repairStaleStreamRows() throws {
        var repaired: Set<String> = []
        try transaction {
            var stale: [(chatID: String, position: Int64)] = []
            do {
                let stmt = try prepare(
                    "SELECT chat_id, position, item_json FROM chat_items WHERE item_json LIKE '%\"as:%'"
                )
                defer { sqlite3_finalize(stmt) }
                let decoder = JSONDecoder()
                while sqlite3_step(stmt) == SQLITE_ROW {
                    let chatID = columnText(stmt, 0)
                    let position = sqlite3_column_int64(stmt, 1)
                    guard let data = columnText(stmt, 2).data(using: .utf8),
                          let item = try? decoder.decode(CachedChatItem.self, from: data),
                          LocalDocs.isStreamReplyID(item.id) else {
                        continue
                    }
                    stale.append((chatID: chatID, position: position))
                }
            }
            if !stale.isEmpty {
                let remove = try prepare(
                    "DELETE FROM chat_items WHERE chat_id = ? AND position = ?"
                )
                defer { sqlite3_finalize(remove) }
                for target in stale {
                    sqlite3_reset(remove)
                    sqlite3_clear_bindings(remove)
                    bindText(remove, 1, target.chatID)
                    bindInt(remove, 2, target.position)
                    try step(remove)
                    repaired.insert(target.chatID)
                }
            }
            try setMeta(Self.streamRowRepairKey, "1")
        }
        repairedStreamRowChatIDs = repaired
    }

    // MARK: - Meta

    func meta(_ key: String) -> String? {
        guard let stmt = try? prepare("SELECT value FROM meta WHERE key = ?") else {
            return nil
        }
        defer { sqlite3_finalize(stmt) }
        bindText(stmt, 1, key)
        guard sqlite3_step(stmt) == SQLITE_ROW else { return nil }
        return columnText(stmt, 0)
    }

    func setMeta(_ key: String, _ value: String) throws {
        let stmt = try prepare(
            "INSERT INTO meta (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value"
        )
        defer { sqlite3_finalize(stmt) }
        bindText(stmt, 1, key)
        bindText(stmt, 2, value)
        try step(stmt)
    }

    func isEmptyWorkspace() -> Bool {
        guard let stmt = try? prepare(
            "SELECT (SELECT COUNT(*) FROM projects) + (SELECT COUNT(*) FROM chats) + (SELECT COUNT(*) FROM hosts)"
        ) else {
            return true
        }
        defer { sqlite3_finalize(stmt) }
        guard sqlite3_step(stmt) == SQLITE_ROW else { return true }
        return sqlite3_column_int64(stmt, 0) == 0
    }

    // MARK: - Workspace rows

    func loadProjects() -> [String: ProjectRow] {
        guard let stmt = try? prepare(
            "SELECT id, name, host_id, path, created_at, deleted, bot_home, owner_home_id, owner_bot_id, bots FROM projects"
        ) else {
            return [:]
        }
        defer { sqlite3_finalize(stmt) }
        var rows: [String: ProjectRow] = [:]
        while sqlite3_step(stmt) == SQLITE_ROW {
            let id = columnText(stmt, 0)
            rows[id] = ProjectRow(
                name: columnText(stmt, 1),
                hostId: columnText(stmt, 2),
                path: columnText(stmt, 3),
                createdAt: sqlite3_column_int64(stmt, 4),
                deleted: sqlite3_column_int(stmt, 5) != 0,
                botHome: sqlite3_column_int(stmt, 6) != 0,
                ownerHomeId: columnText(stmt, 7),
                ownerBotId: columnText(stmt, 8),
                bots: Self.bots(from: columnOptionalText(stmt, 9))
            )
        }
        return rows
    }

    /// bots encodes a project's bot records for the one text column.
    static func botsText(_ bots: [ProjectBotRow]) -> String? {
        guard !bots.isEmpty, let data = try? JSONEncoder().encode(bots) else { return nil }
        return String(data: data, encoding: .utf8)
    }

    static func bots(from raw: String?) -> [ProjectBotRow] {
        guard let raw, let data = raw.data(using: .utf8),
              let bots = try? JSONDecoder().decode([ProjectBotRow].self, from: data) else {
            return []
        }
        return bots
    }

    func loadChats() -> [String: ChatRow] {
        guard let stmt = try? prepare("""
            SELECT id, title, project_id, host_id, model, effort, mode, session_id,
                   created_at, updated_at, archived_at, auto_title, layerfs_project,
                   role, bot_id, parent_chat, deleted
            FROM chats
            """) else {
            return [:]
        }
        defer { sqlite3_finalize(stmt) }
        var rows: [String: ChatRow] = [:]
        while sqlite3_step(stmt) == SQLITE_ROW {
            let id = columnText(stmt, 0)
            rows[id] = ChatRow(
                title: columnText(stmt, 1),
                projectId: columnText(stmt, 2),
                hostId: columnText(stmt, 3),
                model: columnText(stmt, 4),
                effort: columnText(stmt, 5),
                mode: columnText(stmt, 6),
                sessionId: columnText(stmt, 7),
                createdAt: sqlite3_column_int64(stmt, 8),
                updatedAt: sqlite3_column_int64(stmt, 9),
                archivedAt: columnOptionalInt64(stmt, 10),
                autoTitle: sqlite3_column_int(stmt, 11) != 0,
                layerfsProject: columnOptionalText(stmt, 12),
                role: columnOptionalText(stmt, 13),
                botId: columnOptionalText(stmt, 14),
                parentChat: columnOptionalText(stmt, 15),
                deleted: sqlite3_column_int(stmt, 16) != 0
            )
        }
        return rows
    }

    func loadHosts() -> [String: HostRow] {
        guard let stmt = try? prepare("SELECT id, name, kind, last_seen_ms FROM hosts") else {
            return [:]
        }
        defer { sqlite3_finalize(stmt) }
        var rows: [String: HostRow] = [:]
        while sqlite3_step(stmt) == SQLITE_ROW {
            let id = columnText(stmt, 0)
            rows[id] = HostRow(
                name: columnText(stmt, 1),
                kind: columnText(stmt, 2),
                lastSeenMs: sqlite3_column_int64(stmt, 3)
            )
        }
        return rows
    }

    func loadTerminalPresets() -> [String: TerminalPresetRow] {
        guard let stmt = try? prepare(
            "SELECT id, name, command, host_commands, created_at, deleted FROM terminal_presets"
        ) else {
            return [:]
        }
        defer { sqlite3_finalize(stmt) }
        var rows: [String: TerminalPresetRow] = [:]
        while sqlite3_step(stmt) == SQLITE_ROW {
            let id = columnText(stmt, 0)
            var commands: [String: String]?
            if let raw = columnOptionalText(stmt, 3), let data = raw.data(using: .utf8) {
                commands = try? JSONDecoder().decode([String: String].self, from: data)
            }
            rows[id] = TerminalPresetRow(
                name: columnText(stmt, 1),
                command: columnText(stmt, 2),
                hostCommands: commands,
                createdAt: sqlite3_column_int64(stmt, 4),
                deleted: sqlite3_column_int(stmt, 5) != 0
            )
        }
        return rows
    }

    func saveProject(_ id: String, _ row: ProjectRow) throws {
        let stmt = try prepare("""
            INSERT INTO projects (id, name, host_id, path, created_at, deleted,
                bot_home, owner_home_id, owner_bot_id, bots)
            VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
            ON CONFLICT(id) DO UPDATE SET
                name = excluded.name, host_id = excluded.host_id, path = excluded.path,
                created_at = excluded.created_at, deleted = excluded.deleted,
                bot_home = excluded.bot_home, owner_home_id = excluded.owner_home_id,
                owner_bot_id = excluded.owner_bot_id, bots = excluded.bots
            """)
        defer { sqlite3_finalize(stmt) }
        bindText(stmt, 1, id)
        bindText(stmt, 2, row.name)
        bindText(stmt, 3, row.hostId)
        bindText(stmt, 4, row.path)
        bindInt(stmt, 5, row.createdAt)
        bindInt(stmt, 6, row.deleted ? 1 : 0)
        bindInt(stmt, 7, row.botHome ? 1 : 0)
        bindText(stmt, 8, row.ownerHomeId)
        bindText(stmt, 9, row.ownerBotId)
        bindText(stmt, 10, Self.botsText(row.bots))
        try step(stmt)
    }

    func saveChat(_ id: String, _ row: ChatRow) throws {
        let stmt = try prepare("""
            INSERT INTO chats (id, title, project_id, host_id, model, effort, mode,
                session_id, created_at, updated_at, archived_at, auto_title,
                layerfs_project, role, bot_id, parent_chat, deleted)
            VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
            ON CONFLICT(id) DO UPDATE SET
                title = excluded.title, project_id = excluded.project_id,
                host_id = excluded.host_id, model = excluded.model,
                effort = excluded.effort, mode = excluded.mode,
                session_id = excluded.session_id, created_at = excluded.created_at,
                updated_at = excluded.updated_at, archived_at = excluded.archived_at,
                auto_title = excluded.auto_title,
                layerfs_project = excluded.layerfs_project, role = excluded.role,
                bot_id = excluded.bot_id, parent_chat = excluded.parent_chat,
                deleted = excluded.deleted
            """)
        defer { sqlite3_finalize(stmt) }
        bindText(stmt, 1, id)
        bindText(stmt, 2, row.title)
        bindText(stmt, 3, row.projectId)
        bindText(stmt, 4, row.hostId)
        bindText(stmt, 5, row.model)
        bindText(stmt, 6, row.effort)
        bindText(stmt, 7, row.mode)
        bindText(stmt, 8, row.sessionId)
        bindInt(stmt, 9, row.createdAt)
        bindInt(stmt, 10, row.updatedAt)
        bindOptionalInt(stmt, 11, row.archivedAt)
        bindInt(stmt, 12, row.autoTitle ? 1 : 0)
        bindText(stmt, 13, row.layerfsProject)
        bindText(stmt, 14, row.role)
        bindText(stmt, 15, row.botId)
        bindText(stmt, 16, row.parentChat)
        bindInt(stmt, 17, row.deleted ? 1 : 0)
        try step(stmt)
    }

    func saveHost(_ id: String, _ row: HostRow) throws {
        let stmt = try prepare("""
            INSERT INTO hosts (id, name, kind, last_seen_ms) VALUES (?, ?, ?, ?)
            ON CONFLICT(id) DO UPDATE SET
                name = excluded.name, kind = excluded.kind,
                last_seen_ms = excluded.last_seen_ms
            """)
        defer { sqlite3_finalize(stmt) }
        bindText(stmt, 1, id)
        bindText(stmt, 2, row.name)
        bindText(stmt, 3, row.kind)
        bindInt(stmt, 4, row.lastSeenMs)
        try step(stmt)
    }

    func saveTerminalPreset(_ id: String, _ row: TerminalPresetRow) throws {
        let commands: String?
        if let hostCommands = row.hostCommands,
           let data = try? JSONEncoder().encode(hostCommands) {
            commands = String(decoding: data, as: UTF8.self)
        } else {
            commands = nil
        }
        let stmt = try prepare("""
            INSERT INTO terminal_presets
                (id, name, command, host_commands, created_at, deleted)
            VALUES (?, ?, ?, ?, ?, ?)
            ON CONFLICT(id) DO UPDATE SET
                name = excluded.name, command = excluded.command,
                host_commands = excluded.host_commands,
                created_at = excluded.created_at, deleted = excluded.deleted
            """)
        defer { sqlite3_finalize(stmt) }
        bindText(stmt, 1, id)
        bindText(stmt, 2, row.name)
        bindText(stmt, 3, row.command)
        bindText(stmt, 4, commands)
        bindInt(stmt, 5, row.createdAt)
        bindInt(stmt, 6, row.deleted ? 1 : 0)
        try step(stmt)
    }

    func clearWorkspaceRows() throws {
        try exec("""
            DELETE FROM projects;
            DELETE FROM chats;
            DELETE FROM hosts;
            DELETE FROM terminal_presets;
            DELETE FROM chat_items;
            DELETE FROM outbox;
            """)
    }

    // MARK: - Chat items

    func loadChatItems(chatID: String) -> [CachedChatItem] {
        guard let stmt = try? prepare(
            "SELECT item_json FROM chat_items WHERE chat_id = ? ORDER BY position"
        ) else {
            return []
        }
        defer { sqlite3_finalize(stmt) }
        bindText(stmt, 1, chatID)
        var items: [CachedChatItem] = []
        let decoder = JSONDecoder()
        while sqlite3_step(stmt) == SQLITE_ROW {
            guard let data = columnText(stmt, 0).data(using: .utf8),
                  let item = try? decoder.decode(CachedChatItem.self, from: data) else {
                continue
            }
            items.append(item)
        }
        return items
    }

    func saveChatItems(chatID: String, items: [CachedChatItem]) throws {
        let encoder = JSONEncoder()
        try begin()
        do {
            let remove = try prepare("DELETE FROM chat_items WHERE chat_id = ?")
            bindText(remove, 1, chatID)
            try step(remove)
            sqlite3_finalize(remove)
            if !items.isEmpty {
                let insert = try prepare(
                    "INSERT INTO chat_items (chat_id, position, item_json) VALUES (?, ?, ?)"
                )
                defer { sqlite3_finalize(insert) }
                for (position, item) in items.enumerated() {
                    let raw = String(decoding: try encoder.encode(item), as: UTF8.self)
                    sqlite3_reset(insert)
                    sqlite3_clear_bindings(insert)
                    bindText(insert, 1, chatID)
                    bindInt(insert, 2, Int64(position))
                    bindText(insert, 3, raw)
                    try step(insert)
                }
            }
            try commit()
        } catch {
            try? rollback()
            throw error
        }
    }

    func deleteChatItems(chatID: String) throws {
        let stmt = try prepare("DELETE FROM chat_items WHERE chat_id = ?")
        defer { sqlite3_finalize(stmt) }
        bindText(stmt, 1, chatID)
        try step(stmt)
    }

    func renameChat(from oldID: String, to newID: String) throws {
        guard oldID != newID else { return }
        try transaction {
            let updateOutbox = try prepare("UPDATE outbox SET chat_id = ? WHERE chat_id = ?")
            defer { sqlite3_finalize(updateOutbox) }
            bindText(updateOutbox, 1, newID)
            bindText(updateOutbox, 2, oldID)
            try step(updateOutbox)

            let updateItems = try prepare("UPDATE chat_items SET chat_id = ? WHERE chat_id = ?")
            defer { sqlite3_finalize(updateItems) }
            bindText(updateItems, 1, newID)
            bindText(updateItems, 2, oldID)
            try step(updateItems)

            let updateChat = try prepare("UPDATE OR IGNORE chats SET id = ? WHERE id = ?")
            defer { sqlite3_finalize(updateChat) }
            bindText(updateChat, 1, newID)
            bindText(updateChat, 2, oldID)
            try step(updateChat)

            let deleteOld = try prepare("DELETE FROM chats WHERE id = ?")
            defer { sqlite3_finalize(deleteOld) }
            bindText(deleteOld, 1, oldID)
            try step(deleteOld)
        }
    }

    // MARK: - Outbox

    func insertOutbox(_ entry: QueuedChatMessage) throws {
        let blobs = String(
            decoding: try JSONEncoder().encode(entry.blobs),
            as: UTF8.self
        )
        let stmt = try prepare("""
            INSERT OR REPLACE INTO outbox
                (id, chat_id, item_id, text, blobs, created_ms, state, error, attempt)
            VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
            """)
        defer { sqlite3_finalize(stmt) }
        bindText(stmt, 1, entry.id)
        bindText(stmt, 2, entry.chatID)
        bindText(stmt, 3, entry.itemID)
        bindText(stmt, 4, entry.text)
        bindText(stmt, 5, blobs)
        bindInt(stmt, 6, entry.createdMs)
        bindText(stmt, 7, entry.state)
        bindText(stmt, 8, entry.error)
        bindInt(stmt, 9, Int64(entry.attempt))
        try step(stmt)
    }

    func updateOutboxText(id: String, text: String) throws {
        let stmt = try prepare("UPDATE outbox SET text = ? WHERE id = ?")
        defer { sqlite3_finalize(stmt) }
        bindText(stmt, 1, text)
        bindText(stmt, 2, id)
        try step(stmt)
    }

    func transaction(_ body: () throws -> Void) throws {
        try begin()
        do {
            try body()
            try commit()
        } catch {
            try? rollback()
            throw error
        }
    }

    func outboxEntries(chatID: String? = nil) -> [QueuedChatMessage] {
        let sql: String
        if chatID == nil {
            sql = """
                SELECT id, chat_id, item_id, text, blobs, created_ms, state, error, attempt
                FROM outbox ORDER BY created_ms, id
                """
        } else {
            sql = """
                SELECT id, chat_id, item_id, text, blobs, created_ms, state, error, attempt
                FROM outbox WHERE chat_id = ? ORDER BY created_ms, id
                """
        }
        guard let stmt = try? prepare(sql) else { return [] }
        defer { sqlite3_finalize(stmt) }
        if let chatID { bindText(stmt, 1, chatID) }
        var entries: [QueuedChatMessage] = []
        let decoder = JSONDecoder()
        while sqlite3_step(stmt) == SQLITE_ROW {
            var blobs: [BlobRef] = []
            if let data = columnText(stmt, 4).data(using: .utf8) {
                blobs = (try? decoder.decode([BlobRef].self, from: data)) ?? []
            }
            entries.append(QueuedChatMessage(
                id: columnText(stmt, 0),
                itemID: columnText(stmt, 2),
                chatID: columnText(stmt, 1),
                text: columnText(stmt, 3),
                blobs: blobs,
                createdMs: sqlite3_column_int64(stmt, 5),
                state: columnText(stmt, 6),
                attempt: Int(sqlite3_column_int64(stmt, 8)),
                error: columnOptionalText(stmt, 7)
            ))
        }
        return entries
    }

    func updateOutbox(
        id: String,
        state: String,
        error: String? = nil,
        attempt: Int? = nil
    ) throws {
        let stmt: OpaquePointer
        if let attempt {
            stmt = try prepare(
                "UPDATE outbox SET state = ?, error = ?, attempt = ? WHERE id = ?"
            )
            bindText(stmt, 1, state)
            bindText(stmt, 2, error)
            bindInt(stmt, 3, Int64(attempt))
            bindText(stmt, 4, id)
        } else {
            stmt = try prepare("UPDATE outbox SET state = ?, error = ? WHERE id = ?")
            bindText(stmt, 1, state)
            bindText(stmt, 2, error)
            bindText(stmt, 3, id)
        }
        defer { sqlite3_finalize(stmt) }
        try step(stmt)
    }

    func deleteOutbox(id: String) throws {
        let stmt = try prepare("DELETE FROM outbox WHERE id = ?")
        defer { sqlite3_finalize(stmt) }
        bindText(stmt, 1, id)
        try step(stmt)
    }

    func deleteOutbox(chatID: String) throws {
        let stmt = try prepare("DELETE FROM outbox WHERE chat_id = ?")
        defer { sqlite3_finalize(stmt) }
        bindText(stmt, 1, chatID)
        try step(stmt)
    }

    // MARK: - SQLite helpers

    private func exec(_ sql: String) throws {
        guard let db else { throw LocalDocsError.closed }
        var error: UnsafeMutablePointer<CChar>?
        let status = sqlite3_exec(db, sql, nil, nil, &error)
        guard status == SQLITE_OK else {
            let message = error.map { String(cString: $0) } ?? "sqlite \(status)"
            sqlite3_free(error)
            throw LocalDocsError.database(message)
        }
    }

    private func prepare(_ sql: String) throws -> OpaquePointer {
        guard let db else { throw LocalDocsError.closed }
        var stmt: OpaquePointer?
        guard sqlite3_prepare_v2(db, sql, -1, &stmt, nil) == SQLITE_OK, let stmt else {
            throw LocalDocsError.database("sqlite prepare failed")
        }
        return stmt
    }

    private func step(_ stmt: OpaquePointer) throws {
        let status = sqlite3_step(stmt)
        guard status == SQLITE_DONE || status == SQLITE_ROW else {
            let message = db.map { String(cString: sqlite3_errmsg($0)) } ?? "sqlite \(status)"
            throw LocalDocsError.database(message)
        }
    }

    private func begin() throws { try exec("BEGIN IMMEDIATE") }
    private func commit() throws { try exec("COMMIT") }
    private func rollback() throws { try exec("ROLLBACK") }

    private func bindText(_ stmt: OpaquePointer, _ index: Int32, _ value: String?) {
        if let value {
            value.withCString {
                sqlite3_bind_text(stmt, index, $0, -1, sqliteTransient)
            }
        } else {
            sqlite3_bind_null(stmt, index)
        }
    }

    private func bindInt(_ stmt: OpaquePointer, _ index: Int32, _ value: Int64) {
        sqlite3_bind_int64(stmt, index, value)
    }

    private func bindOptionalInt(_ stmt: OpaquePointer, _ index: Int32, _ value: Int64?) {
        if let value {
            sqlite3_bind_int64(stmt, index, value)
        } else {
            sqlite3_bind_null(stmt, index)
        }
    }

    private func columnText(_ stmt: OpaquePointer, _ index: Int32) -> String {
        guard let value = sqlite3_column_text(stmt, index) else { return "" }
        return String(cString: value)
    }

    private func columnOptionalText(_ stmt: OpaquePointer, _ index: Int32) -> String? {
        guard sqlite3_column_type(stmt, index) != SQLITE_NULL else { return nil }
        guard let value = sqlite3_column_text(stmt, index) else { return nil }
        return String(cString: value)
    }

    private func columnOptionalInt64(_ stmt: OpaquePointer, _ index: Int32) -> Int64? {
        guard sqlite3_column_type(stmt, index) != SQLITE_NULL else { return nil }
        return sqlite3_column_int64(stmt, index)
    }
}
