import Foundation

/// One project row in the local read projection.
struct ProjectRow: Codable, Equatable, Sendable {
    var name: String = ""
    var hostId: String = ""
    var path: String = ""
    var createdAt: Int64 = 0
    var deleted: Bool = false
    /// A standalone bot's storage home: no working directory.
    var botHome: Bool = false
    /// The bot that owns this directory; both empty for the project's own
    /// primary bot.
    var ownerHomeId: String = ""
    var ownerBotId: String = ""
    /// The project's bot records the host published, so a bot is listable
    /// before its first chat has been opened.
    var bots: [ProjectBotRow] = []
}

/// One bot record as the host published it with its project.
struct ProjectBotRow: Codable, Equatable, Sendable {
    var id: String = ""
    var name: String = ""
}

/// One chat row in the local read projection.
struct ChatRow: Codable, Equatable, Sendable {
    var title: String = ""
    var projectId: String = ""
    var hostId: String = ""
    var model: String = ""
    var effort: String = ""
    var mode: String = ""
    var sessionId: String = ""
    var createdAt: Int64 = 0
    var updatedAt: Int64 = 0
    var archivedAt: Int64? = nil
    var autoTitle: Bool = false
    var layerfsProject: String? = nil
    var role: String? = nil
    var botId: String? = nil
    /// The bot chat a work chat was opened from.
    var parentChat: String? = nil
    var deleted: Bool = false
}

/// One host row carried by the workspace projection.
struct HostRow: Codable, Equatable, Sendable {
    var name: String = ""
    var kind: String = ""
    var lastSeenMs: Int64 = 0
}

/// One terminal preset row carried by the workspace projection.
struct TerminalPresetRow: Codable, Equatable, Sendable {
    var name: String = ""
    var command: String = ""
    var hostCommands: [String: String]? = nil
    var createdAt: Int64 = 0
    var deleted: Bool = false
}

/// The workspace rows as the app reads them. It is a projection of the host's
/// live `chats`/`projects` events plus whatever the legacy store carried; the
/// host stays the only writer of the real workspace document.
struct WorkspaceProjection {
    var workspaceId: String
    var createdAt: Int64
    var projects: [String: ProjectRow]
    var chats: [String: ChatRow]
    var hosts: [String: HostRow]
    var terminalPresets: [String: TerminalPresetRow]?
}

/// One attachment reference. Bytes live in `BlobStore` under the same id.
struct BlobRef: Codable, Equatable, Sendable {
    var blobId: String
    var name: String? = nil
    var mediaType: String? = nil
    var size: Int64? = nil
    var w: Int? = nil
    var h: Int? = nil
}

/// The host-owned execution state of one item.
struct Exec: Codable, Equatable, Sendable {
    var state: String
    var hostId: String? = nil
    var attempt: Int? = nil
    var error: String? = nil
}

/// One cached transcript row. Text is already materialized by the host; the
/// projection never concatenates chunks or merges stamps.
struct CachedChatItem: Codable, Equatable, Sendable {
    var id: String
    var kind: String
    var author: String
    var createdMs: Int64
    var text: String
    var fields: [String: JSONValue]
    var blobs: [BlobRef]
    var exec: Exec?
}

/// One caller-facing transcript row read from the projection.
struct LocalChatItem {
    let id: String
    let kind: String
    let author: String
    let createdMs: Int64
    let text: String
    let fields: [String: JSONValue]
    let blobs: [BlobRef]
    let exec: Exec?
    /// The effective permission state. A card still `pending` when the row was
    /// loaded is expired: only the live sidecar could answer it.
    let permissionState: String?
    /// The outbox lifecycle of a locally queued user row, nil for host rows.
    let outboxState: String?
    let outboxID: String?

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

/// One user message waiting in the outbox. `itemID` is the local placeholder
/// row id; the host assigns the real row id when it accepts the send.
struct QueuedChatMessage: Equatable, Sendable {
    var id: String
    var itemID: String
    var chatID: String
    var text: String
    var blobs: [BlobRef]
    var createdMs: Int64
    var state: String
    var attempt: Int
    var error: String?
}

enum OutboxState {
    static let queued = "queued"
    static let sending = "sending"
    static let sent = "sent"
    static let failed = "error"
}

enum LocalProjection {
    static func item(
        from payload: ChatItemPayload,
        author: String,
        createdMs: Int64
    ) -> CachedChatItem {
        CachedChatItem(
            id: payload.id,
            kind: payload.kind,
            author: author,
            createdMs: createdMs,
            text: payload.text ?? "",
            fields: fields(from: payload),
            blobs: (payload.attachments ?? []).map { ref in
                BlobRef(
                    blobId: ref.blobID,
                    name: ref.name,
                    mediaType: ref.mediaType,
                    size: ref.size
                )
            },
            exec: exec(from: payload)
        )
    }

    static func exec(from payload: ChatItemPayload) -> Exec? {
        guard let state = payload.execState, !state.isEmpty else { return nil }
        return Exec(
            state: state,
            hostId: nil,
            attempt: payload.execAttempt,
            error: payload.execError
        )
    }

    static func fields(from item: ChatItemPayload) -> [String: JSONValue] {
        var fields: [String: JSONValue] = [:]
        if let value = item.runID { fields["run_id"] = .string(value) }
        if let value = item.toolName { fields["tool_name"] = .string(value) }
        if let value = item.toolDetail { fields["tool_detail"] = .string(value) }
        if let value = item.toolSummary { fields["tool_summary"] = .string(value) }
        if let value = item.toolDone { fields["tool_done"] = .bool(value) }
        if let value = item.toolOK { fields["tool_ok"] = .bool(value) }
        if let value = item.toolUnknown { fields["tool_unknown"] = .bool(value) }
        if let value = item.permissionID { fields["permission_id"] = .int(value) }
        if let value = item.permissionState { fields["permission_state"] = .string(value) }
        if let value = item.permissionNote { fields["permission_note"] = .string(value) }
        if let value = item.permissionError { fields["permission_error"] = .string(value) }
        if let value = item.hasImages { fields["has_images"] = .bool(value) }
        if let images = item.images {
            fields["images"] = .array(images.map { image in
                var object: [String: JSONValue] = [
                    "index": .int(image.index),
                    "name": .string(image.name),
                ]
                if let mediaType = image.mediaType {
                    object["media_type"] = .string(mediaType)
                }
                return .object(object)
            })
        }
        if let questions = item.questions {
            fields["questions"] = .array(questions.map { question in
                .object([
                    "header": .string(question.header),
                    "question": .string(question.question),
                    "multi_select": .bool(question.multiSelect),
                    "options": .array(question.options.map { option in
                        var object: [String: JSONValue] = ["label": .string(option.label)]
                        if let description = option.description {
                            object["description"] = .string(description)
                        }
                        return .object(object)
                    }),
                ])
            })
        }
        if let answers = item.questionAnswers {
            fields["question_answers"] = .object(answers.mapValues { .string($0) })
        }
        return fields
    }
}

extension LocalChatItem {
    init(cached item: CachedChatItem) {
        let storedPermission: String?
        if case .string(let text)? = item.fields["permission_state"] {
            storedPermission = text
        } else {
            storedPermission = nil
        }
        var permissionState = storedPermission
        if item.kind == "permission",
           storedPermission == nil || storedPermission == "" || storedPermission == "pending" {
            permissionState = "expired"
        }
        self.init(
            id: item.id,
            kind: item.kind,
            author: item.author,
            createdMs: item.createdMs,
            text: item.text,
            fields: item.fields,
            blobs: item.blobs,
            exec: item.exec,
            permissionState: permissionState,
            outboxState: nil,
            outboxID: nil
        )
    }

    init(queued entry: QueuedChatMessage, deviceID: String) {
        let exec: Exec?
        if entry.state == OutboxState.failed {
            exec = Exec(state: "error", hostId: nil, attempt: entry.attempt, error: entry.error)
        } else {
            exec = nil
        }
        self.init(
            id: entry.itemID,
            kind: "user",
            author: deviceID,
            createdMs: entry.createdMs,
            text: entry.text,
            fields: [:],
            blobs: entry.blobs,
            exec: exec,
            permissionState: nil,
            outboxState: entry.state,
            outboxID: entry.id
        )
    }
}
