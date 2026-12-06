import Foundation

/// One-time import of the retired JSON document store. It reads only the
/// materialized snapshots the old engine left on disk; it never replays ops,
/// applies stamps or touches the Go conformance data. The files stay in place
/// so a rollback can still open them.
enum LegacyProjectionImporter {
    static func importIfNeeded(
        store: ProjectionStore,
        directory: URL,
        now: () -> Int64
    ) throws {
        if store.meta("legacy_imported") != nil { return }
        let workspaceURL = directory.appendingPathComponent("workspace.snapshot.json")
        guard FileManager.default.fileExists(atPath: workspaceURL.path) else {
            try store.setMeta("legacy_imported", "1")
            return
        }
        let workspace: LegacyWorkspace
        do {
            workspace = try decode(LegacyWorkspace.self, at: workspaceURL)
        } catch {
            // A damaged legacy snapshot must not stop the app from opening.
            try store.setMeta("legacy_imported", "1")
            throw error
        }

        if store.isEmptyWorkspace() {
            if !workspace.workspaceId.isEmpty {
                try store.setMeta("workspace_id", workspace.workspaceId)
            }
            if workspace.createdAt != 0 {
                try store.setMeta("workspace_created_at", String(workspace.createdAt))
            }
            try store.transaction {
                for (id, row) in workspace.projects ?? [:] {
                    try store.saveProject(id, ProjectRow(
                        name: row.name,
                        hostId: row.hostId,
                        path: row.path,
                        createdAt: row.createdAt,
                        deleted: row.deleted
                    ))
                }
                for (id, row) in workspace.chats ?? [:] {
                    try store.saveChat(id, ChatRow(
                        title: row.title,
                        projectId: row.projectId,
                        hostId: row.hostId,
                        model: row.model,
                        effort: row.effort,
                        mode: row.mode,
                        sessionId: row.sessionId,
                        createdAt: row.createdAt,
                        updatedAt: row.updatedAt,
                        archivedAt: row.archivedAt,
                        autoTitle: row.autoTitle,
                        layerfsProject: row.layerfsProject,
                        role: row.role,
                        botId: row.botId,
                        deleted: row.deleted
                    ))
                }
                for (id, row) in workspace.hosts ?? [:] {
                    try store.saveHost(id, HostRow(
                        name: row.name,
                        kind: row.kind,
                        lastSeenMs: row.lastSeenMs
                    ))
                }
                for (id, row) in workspace.terminalPresets ?? [:] {
                    try store.saveTerminalPreset(id, TerminalPresetRow(
                        name: row.name,
                        command: row.command,
                        hostCommands: row.hostCommands,
                        createdAt: row.createdAt,
                        deleted: row.deleted
                    ))
                }
            }

            for (chatID, row) in workspace.chats ?? [:] where !row.deleted {
                guard let snapshot = loadChatSnapshot(chatID: chatID, in: directory) else {
                    continue
                }
                let items = materialize(snapshot)
                if !items.isEmpty {
                    try store.saveChatItems(chatID: chatID, items: items)
                }
            }
        }
        try store.setMeta("legacy_imported", "1")
    }

    private static func loadChatSnapshot(
        chatID: String,
        in directory: URL
    ) -> LegacyChat? {
        let name = "chat-\(chatID).snapshot.json"
        let primary = directory.appendingPathComponent(name)
        if FileManager.default.fileExists(atPath: primary.path) {
            return try? decode(LegacyChat.self, at: primary)
        }
        let backup = directory.appendingPathComponent(name + ".bak")
        if FileManager.default.fileExists(atPath: backup.path) {
            return try? decode(LegacyChat.self, at: backup)
        }
        return nil
    }

    private static func materialize(_ chat: LegacyChat) -> [CachedChatItem] {
        let entries = (chat.items ?? [:]).map { (id: $0.key, item: $0.value) }
        let sorted = entries.sorted { left, right in
            let comparison = compare(left.item.hlc, right.item.hlc)
            if comparison != 0 { return comparison < 0 }
            if left.item.author != right.item.author {
                return left.item.author < right.item.author
            }
            return left.id < right.id
        }
        return sorted.map { id, item in
            CachedChatItem(
                id: id,
                kind: item.kind,
                author: item.author,
                createdMs: item.createdMs != 0 ? item.createdMs : item.hlc?.ms ?? 0,
                text: materializedText(item),
                fields: (item.fields ?? [:]).mapValues(\.value),
                blobs: (item.blobs ?? []).map {
                    BlobRef(
                        blobId: $0.blobId,
                        name: $0.name,
                        mediaType: $0.mediaType,
                        w: $0.w,
                        h: $0.h
                    )
                },
                exec: item.exec.map {
                    Exec(
                        state: $0.state,
                        hostId: $0.hostId,
                        attempt: $0.attempt,
                        error: $0.error
                    )
                }
            )
        }
    }

    private static func materializedText(_ item: LegacyItem) -> String {
        if let value = item.fields?["text_override"]?.value,
           case .string(let text) = value {
            return text
        }
        if let value = item.fields?["textOverride"]?.value,
           case .string(let text) = value {
            return text
        }
        let chunks = (item.text ?? []).sorted { left, right in
            let comparison = compare(left.hlc, right.hlc)
            if comparison != 0 { return comparison < 0 }
            if left.device != right.device { return left.device < right.device }
            return left.seq < right.seq
        }
        return chunks.map(\.text).joined()
    }

    private static func compare(_ left: LegacyHLC?, _ right: LegacyHLC?) -> Int {
        let leftMS = left?.ms ?? 0
        let rightMS = right?.ms ?? 0
        if leftMS != rightMS { return leftMS < rightMS ? -1 : 1 }
        let leftCounter = left?.counter ?? 0
        let rightCounter = right?.counter ?? 0
        if leftCounter != rightCounter { return leftCounter < rightCounter ? -1 : 1 }
        return 0
    }

    private static func decode<T: Decodable>(_ type: T.Type, at url: URL) throws -> T {
        let data = try Data(contentsOf: url)
        return try JSONDecoder().decode(type, from: data)
    }
}

// MARK: - Legacy snapshot shapes

private struct LegacyWorkspace: Decodable {
    var workspaceId: String = ""
    var createdAt: Int64 = 0
    var projects: [String: LegacyProject]?
    var chats: [String: LegacyChatRow]?
    var hosts: [String: LegacyHost]?
    var terminalPresets: [String: LegacyPreset]?

    enum CodingKeys: String, CodingKey {
        case projects, chats, hosts
        case workspaceId = "workspace_id"
        case createdAt = "created_at"
        case terminalPresets = "terminal_presets"
    }
}

private struct LegacyProject: Decodable {
    var name: String = ""
    var hostId: String = ""
    var path: String = ""
    var createdAt: Int64 = 0
    var deleted: Bool = false

    enum CodingKeys: String, CodingKey {
        case name, path, deleted
        case hostId = "host_id"
        case createdAt = "created_at"
    }
}

private struct LegacyChatRow: Decodable {
    var title: String = ""
    var projectId: String = ""
    var hostId: String = ""
    var model: String = ""
    var effort: String = ""
    var mode: String = ""
    var sessionId: String = ""
    var createdAt: Int64 = 0
    var updatedAt: Int64 = 0
    var archivedAt: Int64?
    var autoTitle: Bool = false
    var layerfsProject: String?
    var role: String?
    var botId: String?
    var deleted: Bool = false

    enum CodingKeys: String, CodingKey {
        case title, model, effort, mode, role, deleted
        case projectId = "project_id"
        case hostId = "host_id"
        case sessionId = "session_id"
        case createdAt = "created_at"
        case updatedAt = "updated_at"
        case archivedAt = "archived_at"
        case autoTitle = "auto_title"
        case layerfsProject = "layerfs_project"
        case botId = "bot_id"
    }
}

private struct LegacyHost: Decodable {
    var name: String = ""
    var kind: String = ""
    var lastSeenMs: Int64 = 0

    enum CodingKeys: String, CodingKey {
        case name, kind
        case lastSeenMs = "last_seen_ms"
    }
}

private struct LegacyPreset: Decodable {
    var name: String = ""
    var command: String = ""
    var hostCommands: [String: String]?
    var createdAt: Int64 = 0
    var deleted: Bool = false

    enum CodingKeys: String, CodingKey {
        case name, command, deleted
        case hostCommands = "host_commands"
        case createdAt = "created_at"
    }
}

private struct LegacyChat: Decodable {
    var chatId: String?
    var items: [String: LegacyItem]?

    enum CodingKeys: String, CodingKey {
        case items
        case chatId = "chat_id"
    }
}

private struct LegacyHLC: Decodable {
    var ms: Int64 = 0
    var counter: UInt32 = 0
}

private struct LegacyTextChunk: Decodable {
    var device: String = ""
    var seq: UInt64 = 0
    var hlc: LegacyHLC?
    var text: String = ""
}

private struct LegacyField: Decodable {
    var value: JSONValue
}

private struct LegacyBlobRef: Decodable {
    var blobId: String
    var name: String?
    var mediaType: String?
    var w: Int?
    var h: Int?

    enum CodingKeys: String, CodingKey {
        case name, w, h
        case blobId = "blob_id"
        case mediaType = "media_type"
    }
}

private struct LegacyExec: Decodable {
    var state: String
    var hostId: String?
    var attempt: Int?
    var error: String?

    enum CodingKeys: String, CodingKey {
        case state, attempt, error
        case hostId = "host_id"
    }
}

private struct LegacyItem: Decodable {
    var kind: String = ""
    var author: String = ""
    var hlc: LegacyHLC?
    var createdMs: Int64 = 0
    var text: [LegacyTextChunk]?
    var fields: [String: LegacyField]?
    var blobs: [LegacyBlobRef]?
    var exec: LegacyExec?

    enum CodingKeys: String, CodingKey {
        case kind, author, hlc, text, fields, blobs, exec
        case createdMs = "created_ms"
    }
}
