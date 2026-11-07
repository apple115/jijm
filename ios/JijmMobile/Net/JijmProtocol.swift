import Foundation

/// Wire protocol types for spec §9. JSON keys stay in snake_case on purpose:
/// the Go server emits them verbatim.
enum JijmProtocol {
    static let version = 1
    static let alpn = "jijm/1"
    static let maxHandshakeLine = 4096
}

// MARK: - Minimal JSON value

/// Event payloads arrive as heterogeneous objects; `JSONValue` keeps decoding
/// resilient and lets callers decode a typed payload on demand.
enum JSONValue: Codable, Equatable, Sendable {
    case null
    case bool(Bool)
    case int(Int)
    case double(Double)
    case string(String)
    case array([JSONValue])
    case object([String: JSONValue])

    init(from decoder: Decoder) throws {
        let container = try decoder.singleValueContainer()
        if container.decodeNil() {
            self = .null
        } else if let value = try? container.decode(Bool.self) {
            self = .bool(value)
        } else if let value = try? container.decode(Int.self) {
            self = .int(value)
        } else if let value = try? container.decode(Double.self) {
            self = .double(value)
        } else if let value = try? container.decode(String.self) {
            self = .string(value)
        } else if let value = try? container.decode([JSONValue].self) {
            self = .array(value)
        } else if let value = try? container.decode([String: JSONValue].self) {
            self = .object(value)
        } else {
            throw DecodingError.dataCorruptedError(
                in: container,
                debugDescription: "unsupported JSON value"
            )
        }
    }

    func encode(to encoder: Encoder) throws {
        var container = encoder.singleValueContainer()
        switch self {
        case .null: try container.encodeNil()
        case .bool(let value): try container.encode(value)
        case .int(let value): try container.encode(value)
        case .double(let value): try container.encode(value)
        case .string(let value): try container.encode(value)
        case .array(let value): try container.encode(value)
        case .object(let value): try container.encode(value)
        }
    }

    func decode<T: Decodable>(_ type: T.Type) throws -> T {
        let data = try JSONEncoder().encode(self)
        return try JSONDecoder().decode(type, from: data)
    }
}

// MARK: - Envelopes

struct RequestMessage: Encodable, Sendable {
    let id: Int
    let method: String
    let params: [String: JSONValue]?
}

struct RPCErrorBody: Codable, Equatable, Sendable {
    let code: String
    let message: String?
}

/// One decrypted inbound frame. Responses carry `id`/`ok`; pushes carry
/// `event`/`data`.
struct InboundEnvelope: Decodable, Sendable {
    let id: Int?
    let ok: Bool?
    let result: JSONValue?
    let error: RPCErrorBody?
    let event: String?
    let data: JSONValue?
}

struct WelcomeMessage: Decodable, Sendable {
    let type: String?
    let version: Int?
    let serverNonce: String?
    let proof: String?

    enum CodingKeys: String, CodingKey {
        case type = "t"
        case version = "v"
        case serverNonce = "s_nonce"
        case proof
    }
}

// MARK: - Snapshots (spec §9.5)

struct ChatSummaryPayload: Codable, Equatable, Sendable {
    let id: String
    let title: String?
    let projectID: String?
    let projectName: String?
    let updatedMS: Int64?
    let preview: String?
    let status: String?
    let needsApproval: Bool?
    let runIDs: [String]?

    init(
        id: String,
        title: String? = nil,
        projectID: String? = nil,
        projectName: String? = nil,
        updatedMS: Int64? = nil,
        preview: String? = nil,
        status: String? = nil,
        needsApproval: Bool? = nil,
        runIDs: [String]? = nil
    ) {
        self.id = id
        self.title = title
        self.projectID = projectID
        self.projectName = projectName
        self.updatedMS = updatedMS
        self.preview = preview
        self.status = status
        self.needsApproval = needsApproval
        self.runIDs = runIDs
    }

    enum CodingKeys: String, CodingKey {
        case id, title, preview, status
        case projectID = "project_id"
        case projectName = "project_name"
        case updatedMS = "updated_ms"
        case needsApproval = "needs_approval"
        case runIDs = "run_ids"
    }
}

struct RunSummaryPayload: Decodable, Equatable, Sendable {
    let id: String
    let terminal: String?
    let kind: String?
    let projectID: String?
    let chatID: String?
    let host: String?
    let name: String?
    let cwd: String?
    let state: String?
    let status: String?
    let statusKind: String?
    let statusMessage: String?
    let turn: Int?
    let createdMS: Int64?
    let finishedMS: Int64?

    init(
        id: String,
        terminal: String? = nil,
        kind: String? = nil,
        projectID: String? = nil,
        chatID: String? = nil,
        host: String? = nil,
        name: String? = nil,
        cwd: String? = nil,
        state: String? = nil,
        status: String? = nil,
        statusKind: String? = nil,
        statusMessage: String? = nil,
        turn: Int? = nil,
        createdMS: Int64? = nil,
        finishedMS: Int64? = nil
    ) {
        self.id = id
        self.terminal = terminal
        self.kind = kind
        self.projectID = projectID
        self.chatID = chatID
        self.host = host
        self.name = name
        self.cwd = cwd
        self.state = state
        self.status = status
        self.statusKind = statusKind
        self.statusMessage = statusMessage
        self.turn = turn
        self.createdMS = createdMS
        self.finishedMS = finishedMS
    }

    enum CodingKeys: String, CodingKey {
        case id, terminal, kind, host, name, cwd, state, status, turn
        case projectID = "project_id"
        case chatID = "chat_id"
        case statusKind = "status_kind"
        case statusMessage = "status_msg"
        case createdMS = "created_ms"
        case finishedMS = "finished_ms"
    }
}

struct ProjectSummaryPayload: Codable, Equatable, Sendable {
    let id: String
    let name: String?
    let machine: String?
    let path: String?

    init(id: String, name: String? = nil, machine: String? = nil, path: String? = nil) {
        self.id = id
        self.name = name
        self.machine = machine
        self.path = path
    }
}

struct ChatItemPayload: Codable, Equatable, Sendable {
    let id: String
    let kind: String
    let text: String?
    let runID: String?
    let toolName: String?
    let toolDetail: String?
    let toolSummary: String?
    let toolDone: Bool?
    let toolOK: Bool?
    let toolUnknown: Bool?
    let permissionID: Int?
    let permissionState: String?
    let permissionNote: String?
    let permissionError: String?
    let hasImages: Bool?

    init(
        id: String,
        kind: String,
        text: String? = nil,
        runID: String? = nil,
        toolName: String? = nil,
        toolDetail: String? = nil,
        toolSummary: String? = nil,
        toolDone: Bool? = nil,
        toolOK: Bool? = nil,
        toolUnknown: Bool? = nil,
        permissionID: Int? = nil,
        permissionState: String? = nil,
        permissionNote: String? = nil,
        permissionError: String? = nil,
        hasImages: Bool? = nil
    ) {
        self.id = id
        self.kind = kind
        self.text = text
        self.runID = runID
        self.toolName = toolName
        self.toolDetail = toolDetail
        self.toolSummary = toolSummary
        self.toolDone = toolDone
        self.toolOK = toolOK
        self.toolUnknown = toolUnknown
        self.permissionID = permissionID
        self.permissionState = permissionState
        self.permissionNote = permissionNote
        self.permissionError = permissionError
        self.hasImages = hasImages
    }

    enum CodingKeys: String, CodingKey {
        case id, kind, text
        case runID = "run_id"
        case toolName = "tool_name"
        case toolDetail = "tool_detail"
        case toolSummary = "tool_summary"
        case toolDone = "tool_done"
        case toolOK = "tool_ok"
        case toolUnknown = "tool_unknown"
        case permissionID = "permission_id"
        case permissionState = "permission_state"
        case permissionNote = "permission_note"
        case permissionError = "permission_error"
        case hasImages = "has_images"
    }
}

// MARK: - Event payloads

struct ChatsEventPayload: Codable, Equatable, Sendable {
    let version: UInt64?
    let chats: [ChatSummaryPayload]

    init(version: UInt64? = nil, chats: [ChatSummaryPayload]) {
        self.version = version
        self.chats = chats
    }
}

struct RunsEventPayload: Decodable, Equatable, Sendable {
    let version: UInt64?
    let runs: [RunSummaryPayload]

    init(version: UInt64? = nil, runs: [RunSummaryPayload]) {
        self.version = version
        self.runs = runs
    }
}

struct ProjectsEventPayload: Codable, Equatable, Sendable {
    let version: UInt64?
    let projects: [ProjectSummaryPayload]

    init(version: UInt64? = nil, projects: [ProjectSummaryPayload]) {
        self.version = version
        self.projects = projects
    }
}

struct ChatEventPayload: Decodable, Equatable, Sendable {
    let chatID: String
    let version: UInt64?
    let items: [ChatItemPayload]
    let truncated: Bool?

    init(chatID: String, version: UInt64? = nil, items: [ChatItemPayload], truncated: Bool? = nil) {
        self.chatID = chatID
        self.version = version
        self.items = items
        self.truncated = truncated
    }

    enum CodingKeys: String, CodingKey {
        case version, items, truncated
        case chatID = "chat_id"
    }
}

/// Incremental thread update. `upsert` replaces items with matching IDs and
/// appends new ones in order; `remove` drops IDs; `reset` replaces the whole
/// thread with `upsert`. `baseVersion` is the version the server believes the
/// client holds.
struct ChatDeltaPayload: Decodable, Equatable, Sendable {
    let chatID: String
    let baseVersion: UInt64
    let version: UInt64
    let upsert: [ChatItemPayload]
    let remove: [String]
    let reset: Bool

    init(
        chatID: String,
        baseVersion: UInt64,
        version: UInt64,
        upsert: [ChatItemPayload] = [],
        remove: [String] = [],
        reset: Bool = false
    ) {
        self.chatID = chatID
        self.baseVersion = baseVersion
        self.version = version
        self.upsert = upsert
        self.remove = remove
        self.reset = reset
    }

    enum CodingKeys: String, CodingKey {
        case version, upsert, remove, reset
        case chatID = "chat_id"
        case baseVersion = "base_version"
    }

    init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        chatID = try container.decode(String.self, forKey: .chatID)
        baseVersion = try container.decode(UInt64.self, forKey: .baseVersion)
        version = try container.decode(UInt64.self, forKey: .version)
        upsert = try container.decodeIfPresent([ChatItemPayload].self, forKey: .upsert) ?? []
        remove = try container.decodeIfPresent([String].self, forKey: .remove) ?? []
        reset = try container.decodeIfPresent(Bool.self, forKey: .reset) ?? false
    }
}

struct TerminalEventPayload: Decodable, Equatable, Sendable {
    let runID: String
    let text: String
    let complete: Bool?
    let atMS: Int64?

    init(runID: String, text: String, complete: Bool? = nil, atMS: Int64? = nil) {
        self.runID = runID
        self.text = text
        self.complete = complete
        self.atMS = atMS
    }

    enum CodingKeys: String, CodingKey {
        case text, complete
        case runID = "run_id"
        case atMS = "at_ms"
    }
}

struct HelloEventPayload: Decodable, Equatable, Sendable {
    let serverVersion: String?
    let deviceName: String?
    let hosts: [String]?
    /// Identifies the desktop process. Cached thread versions are only
    /// resumable while this value matches.
    let syncEpoch: String?

    init(
        serverVersion: String? = nil,
        deviceName: String? = nil,
        hosts: [String]? = nil,
        syncEpoch: String? = nil
    ) {
        self.serverVersion = serverVersion
        self.deviceName = deviceName
        self.hosts = hosts
        self.syncEpoch = syncEpoch
    }

    enum CodingKeys: String, CodingKey {
        case serverVersion = "server_version"
        case deviceName = "device_name"
        case hosts
        case syncEpoch = "sync_epoch"
    }
}

struct NoticeEventPayload: Decodable, Equatable, Sendable {
    let text: String
    let isError: Bool?

    init(text: String, isError: Bool? = nil) {
        self.text = text
        self.isError = isError
    }

    enum CodingKeys: String, CodingKey {
        case text
        case isError = "is_error"
    }
}

// MARK: - Response results

struct ChatNewResult: Decodable, Sendable {
    let chatID: String

    enum CodingKeys: String, CodingKey {
        case chatID = "chat_id"
    }
}

struct TerminalWatchResult: Decodable, Sendable {
    let address: String
}

struct PingResult: Decodable, Sendable {
    let serverMS: Int64?

    enum CodingKeys: String, CodingKey {
        case serverMS = "server_ms"
    }
}
