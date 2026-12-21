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
    let trace: String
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
    let handshakeVersion: Int?
    let serverNonce: String?
    let serverEphemeral: String?
    let proof: String?
    let error: String?

    enum CodingKeys: String, CodingKey {
        case type = "t"
        case version = "v"
        case handshakeVersion = "hv"
        case serverNonce = "s_nonce"
        case serverEphemeral = "eph"
        case proof
        case error
    }
}

// MARK: - Snapshots (spec §9.5)

struct ChatReplyAttention: Codable, Hashable, Sendable {
    let kind: String
    let itemID: String

    enum CodingKeys: String, CodingKey {
        case kind
        case itemID = "item_id"
    }
}

struct ChatSummaryPayload: Codable, Equatable, Sendable {
    let id: String
    let title: String?
    let projectID: String?
    let projectName: String?
    let updatedMS: Int64?
    let preview: String?
    let status: String?
    /// Additive server field: the chat's own turn is running and can be
    /// stopped, whoever sent it. Older servers omit it; clients fall back to
    /// `status`, which also folds in worker activity.
    let turnRunning: Bool?
    let needsApproval: Bool?
    /// Additive server field: a pending question card. Older servers omit it,
    /// so a missing key means “no answer card” rather than an error.
    let needsAnswer: Bool?
    /// Additive server field: host-owned unread bit for the chat row dot.
    let unread: Bool?
    /// Additive server field: the host reclaimed this chat's engine while it
    /// sat idle. Older servers omit it, which reads as a warm engine rather
    /// than an error.
    let hibernated: Bool?
    let replyAttention: ChatReplyAttention?
    let runIDs: [String]?
    /// Additive server fields: a chat's role (user, bot or work) and the
    /// project bot it belongs to. Older servers omit both, which reads as an
    /// ordinary user chat.
    let role: String?
    let botID: String?
    let hostID: String?
    /// Additive server field: the bot chat a work chat was opened from.
    let parentChat: String?
    /// Additive server field: the chat's archive stamp in milliseconds, 0 for
    /// a chat in the ordinary lists. The host owns it, so archiving on any
    /// device hides the chat everywhere and an archived row still arrives here
    /// with its stamp — the local archive page is that same list. A server
    /// without the field also keeps archived chats out of the frame, so a
    /// missing key means "this phone still owns its own copy".
    let archivedAt: Int64?

    init(
        id: String,
        title: String? = nil,
        projectID: String? = nil,
        projectName: String? = nil,
        updatedMS: Int64? = nil,
        preview: String? = nil,
        status: String? = nil,
        turnRunning: Bool? = nil,
        needsApproval: Bool? = nil,
        needsAnswer: Bool? = nil,
        unread: Bool? = nil,
        hibernated: Bool? = nil,
        replyAttention: ChatReplyAttention? = nil,
        runIDs: [String]? = nil,
        role: String? = nil,
        botID: String? = nil,
        hostID: String? = nil,
        parentChat: String? = nil,
        archivedAt: Int64? = nil
    ) {
        self.id = id
        self.title = title
        self.projectID = projectID
        self.projectName = projectName
        self.updatedMS = updatedMS
        self.preview = preview
        self.status = status
        self.turnRunning = turnRunning
        self.needsApproval = needsApproval
        self.needsAnswer = needsAnswer
        self.unread = unread
        self.hibernated = hibernated
        self.replyAttention = replyAttention
        self.runIDs = runIDs
        self.role = role
        self.botID = botID
        self.hostID = hostID
        self.parentChat = parentChat
        self.archivedAt = archivedAt
    }

    enum CodingKeys: String, CodingKey {
        case id, title, preview, status, role, unread, hibernated
        case replyAttention = "reply_attention"
        case turnRunning = "turn_running"
        case projectID = "project_id"
        case projectName = "project_name"
        case updatedMS = "updated_ms"
        case needsApproval = "needs_approval"
        case needsAnswer = "needs_answer"
        case runIDs = "run_ids"
        case botID = "bot_id"
        case parentChat = "parent_chat"
        case archivedAt = "archived_at"
        case hostID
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

struct ProjectBotPayload: Codable, Equatable, Sendable {
    let id: String
    let name: String?

    init(id: String, name: String? = nil) {
        self.id = id
        self.name = name
    }
}

struct ProjectSummaryPayload: Codable, Equatable, Sendable {
    let id: String
    let name: String?
    let machine: String?
    let path: String?
    let hostID: String?
    /// Additive host fields: a standalone bot's storage home, the bot that
    /// owns a working directory, and the project's bot records. Older hosts
    /// omit them, which reads as an ordinary project with no bots.
    let botHome: Bool?
    let ownerHomeID: String?
    let ownerBotID: String?
    let bots: [ProjectBotPayload]?

    init(
        id: String,
        name: String? = nil,
        machine: String? = nil,
        path: String? = nil,
        hostID: String? = nil,
        botHome: Bool? = nil,
        ownerHomeID: String? = nil,
        ownerBotID: String? = nil,
        bots: [ProjectBotPayload]? = nil
    ) {
        self.id = id
        self.name = name
        self.machine = machine
        self.path = path
        self.hostID = hostID
        self.botHome = botHome
        self.ownerHomeID = ownerHomeID
        self.ownerBotID = ownerBotID
        self.bots = bots
    }

    enum CodingKeys: String, CodingKey {
        case id, name, machine, path, bots
        case hostID
        case botHome = "bot_home"
        case ownerHomeID = "owner_home_id"
        case ownerBotID = "owner_bot_id"
    }
}


/// One generic file attached to a chat.send. The bytes were uploaded through
/// blob.put first; chat.send carries only this content-address reference.
struct ChatAttachmentUpload: Codable, Equatable, Sendable {
    let blobID: String
    let name: String
    let mediaType: String?
    let size: Int64?

    init(blobID: String, name: String, mediaType: String? = nil, size: Int64? = nil) {
        self.blobID = blobID
        self.name = name
        self.mediaType = mediaType
        self.size = size
    }

    enum CodingKeys: String, CodingKey {
        case name, size
        case blobID = "blob_id"
        case mediaType = "media_type"
    }
}

/// One non-image file reference carried by a chat item.
struct ChatAttachmentRefPayload: Codable, Hashable, Equatable, Sendable {
    let index: Int?
    let blobID: String
    let name: String
    let mediaType: String?
    let size: Int64?

    init(index: Int? = nil, blobID: String = "", name: String = "", mediaType: String? = nil, size: Int64? = nil) {
        self.index = index
        self.blobID = blobID
        self.name = name
        self.mediaType = mediaType
        self.size = size
    }

    enum CodingKeys: String, CodingKey {
        case index, name, size
        case blobID = "blob_id"
        case mediaType = "media_type"
    }

    init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        index = try container.decodeIfPresent(Int.self, forKey: .index)
        blobID = try container.decodeIfPresent(String.self, forKey: .blobID) ?? ""
        name = try container.decodeIfPresent(String.self, forKey: .name) ?? ""
        mediaType = try container.decodeIfPresent(String.self, forKey: .mediaType)
        size = try container.decodeIfPresent(Int64.self, forKey: .size)
    }
}

/// One file picked in the composer, still holding its bytes until queued.
struct PendingFileAttachment: Equatable, Sendable {
    let name: String
    let mediaType: String
    let data: Data
}

/// One picture attached to a chat item. `index` identifies it for
/// `chat.image`; `name` is the display name the desktop shows.
struct ChatImageRefPayload: Codable, Hashable, Equatable, Sendable {
    let index: Int
    let name: String
    let mediaType: String?

    init(index: Int = 0, name: String = "", mediaType: String? = nil) {
        self.index = index
        self.name = name
        self.mediaType = mediaType
    }

    enum CodingKeys: String, CodingKey {
        case index, name
        case mediaType = "media_type"
    }

    init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        index = try container.decodeIfPresent(Int.self, forKey: .index) ?? 0
        name = try container.decodeIfPresent(String.self, forKey: .name) ?? ""
        mediaType = try container.decodeIfPresent(String.self, forKey: .mediaType)
    }
}

/// One selectable answer of a chat question. `description` is the desktop's
/// one-line explanation and may be absent.
struct ChatQuestionOptionPayload: Codable, Hashable, Equatable, Sendable {
    let label: String
    let description: String?

    init(label: String = "", description: String? = nil) {
        self.label = label
        self.description = description
    }

    enum CodingKeys: String, CodingKey {
        case label, description
    }

    init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        label = try container.decodeIfPresent(String.self, forKey: .label) ?? ""
        description = try container.decodeIfPresent(String.self, forKey: .description)
    }
}

/// One AskUserQuestion question carried by a permission item. The question
/// text doubles as the key of the answer map on the wire.
struct ChatQuestionPayload: Codable, Hashable, Equatable, Sendable {
    let header: String
    let question: String
    let multiSelect: Bool
    let options: [ChatQuestionOptionPayload]

    init(
        header: String = "",
        question: String = "",
        multiSelect: Bool = false,
        options: [ChatQuestionOptionPayload] = []
    ) {
        self.header = header
        self.question = question
        self.multiSelect = multiSelect
        self.options = options
    }

    enum CodingKeys: String, CodingKey {
        case header, question, options
        case multiSelect = "multi_select"
    }

    init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        header = try container.decodeIfPresent(String.self, forKey: .header) ?? ""
        question = try container.decodeIfPresent(String.self, forKey: .question) ?? ""
        multiSelect = try container.decodeIfPresent(Bool.self, forKey: .multiSelect) ?? false
        options = try container.decodeIfPresent(
            [ChatQuestionOptionPayload].self,
            forKey: .options
        ) ?? []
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
    let images: [ChatImageRefPayload]?
    let hasAttachments: Bool?
    let attachments: [ChatAttachmentRefPayload]?
    /// Non-empty on a permission item that asks structured questions; such a
    /// row is answered through `chat.answer_question`, not `approval.resolve`.
    let questions: [ChatQuestionPayload]?
    /// What the person chose once the card settled, keyed by question text.
    let questionAnswers: [String: String]?
    /// Host-owned execution state of a phone-queued row (spec 9). Only rows
    /// the phone queued carry it.
    let execState: String?
    let execAttempt: Int?
    let execError: String?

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
        hasImages: Bool? = nil,
        images: [ChatImageRefPayload]? = nil,
        hasAttachments: Bool? = nil,
        attachments: [ChatAttachmentRefPayload]? = nil,
        questions: [ChatQuestionPayload]? = nil,
        questionAnswers: [String: String]? = nil,
        execState: String? = nil,
        execAttempt: Int? = nil,
        execError: String? = nil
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
        self.images = images
        self.hasAttachments = hasAttachments
        self.attachments = attachments
        self.questions = questions
        self.questionAnswers = questionAnswers
        self.execState = execState
        self.execAttempt = execAttempt
        self.execError = execError
    }

    enum CodingKeys: String, CodingKey {
        case id, kind, text, images, attachments, questions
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
        case hasAttachments = "has_attachments"
        case questionAnswers = "question_answers"
        case execState = "exec_state"
        case execAttempt = "exec_attempt"
        case execError = "exec_error"
    }

    init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        id = try container.decode(String.self, forKey: .id)
        kind = try container.decode(String.self, forKey: .kind)
        text = try container.decodeIfPresent(String.self, forKey: .text)
        runID = try container.decodeIfPresent(String.self, forKey: .runID)
        toolName = try container.decodeIfPresent(String.self, forKey: .toolName)
        toolDetail = try container.decodeIfPresent(String.self, forKey: .toolDetail)
        toolSummary = try container.decodeIfPresent(String.self, forKey: .toolSummary)
        toolDone = try container.decodeIfPresent(Bool.self, forKey: .toolDone)
        toolOK = try container.decodeIfPresent(Bool.self, forKey: .toolOK)
        toolUnknown = try container.decodeIfPresent(Bool.self, forKey: .toolUnknown)
        permissionID = try container.decodeIfPresent(Int.self, forKey: .permissionID)
        permissionState = try container.decodeIfPresent(String.self, forKey: .permissionState)
        permissionNote = try container.decodeIfPresent(String.self, forKey: .permissionNote)
        permissionError = try container.decodeIfPresent(String.self, forKey: .permissionError)
        hasImages = try container.decodeIfPresent(Bool.self, forKey: .hasImages)
        images = try container.decodeIfPresent([ChatImageRefPayload].self, forKey: .images)
        hasAttachments = try container.decodeIfPresent(Bool.self, forKey: .hasAttachments)
        attachments = try container.decodeIfPresent([ChatAttachmentRefPayload].self, forKey: .attachments)
        questions = try container.decodeIfPresent(
            [ChatQuestionPayload].self,
            forKey: .questions
        )
        questionAnswers = try container.decodeIfPresent(
            [String: String].self,
            forKey: .questionAnswers
        )
        execState = try container.decodeIfPresent(String.self, forKey: .execState)
        execAttempt = try container.decodeIfPresent(Int.self, forKey: .execAttempt)
        execError = try container.decodeIfPresent(String.self, forKey: .execError)
    }
}

// MARK: - Chat settings (remote protocol)

/// One selectable value of a chat setting. The default choice always has an
/// empty value.
struct ChatSettingsChoicePayload: Codable, Equatable, Sendable {
    let value: String
    let name: String

    init(value: String = "", name: String = "") {
        self.value = value
        self.name = name
    }

    init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        value = try container.decodeIfPresent(String.self, forKey: .value) ?? ""
        name = try container.decodeIfPresent(String.self, forKey: .name) ?? ""
    }

    enum CodingKeys: String, CodingKey {
        case value, name
    }
}

/// One permission mode with its one-line explanation.
struct ChatSettingsModePayload: Codable, Equatable, Sendable {
    let value: String
    let name: String
    let description: String

    init(value: String = "", name: String = "", description: String = "") {
        self.value = value
        self.name = name
        self.description = description
    }

    init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        value = try container.decodeIfPresent(String.self, forKey: .value) ?? ""
        name = try container.decodeIfPresent(String.self, forKey: .name) ?? ""
        description = try container.decodeIfPresent(String.self, forKey: .description) ?? ""
    }

    enum CodingKeys: String, CodingKey {
        case value, name, description
    }
}

/// Projection of a chat's model, reasoning effort and permission mode, as
/// pushed by `chat.settings` and returned by the setters.
struct ChatSettingsPayload: Codable, Equatable, Sendable {
    let engine: String
    let engineName: String
    let engines: [ChatSettingsChoicePayload]
    let model: String
    let modelName: String
    let modelsLoaded: Bool
    let models: [ChatSettingsChoicePayload]
    let effort: String
    let effortName: String
    let efforts: [ChatSettingsChoicePayload]
    let mode: String
    let modeName: String
    let modes: [ChatSettingsModePayload]
    let modelPending: Bool
    let modelError: String
    let effortPending: Bool
    let effortError: String
    let modePending: Bool
    let modeError: String

    init(
        engine: String = "",
        engineName: String = "",
        engines: [ChatSettingsChoicePayload] = [],
        model: String = "",
        modelName: String = "",
        modelsLoaded: Bool = false,
        models: [ChatSettingsChoicePayload] = [],
        effort: String = "",
        effortName: String = "",
        efforts: [ChatSettingsChoicePayload] = [],
        mode: String = "",
        modeName: String = "",
        modes: [ChatSettingsModePayload] = [],
        modelPending: Bool = false,
        modelError: String = "",
        effortPending: Bool = false,
        effortError: String = "",
        modePending: Bool = false,
        modeError: String = ""
    ) {
        self.engine = engine
        self.engineName = engineName
        self.engines = engines
        self.model = model
        self.modelName = modelName
        self.modelsLoaded = modelsLoaded
        self.models = models
        self.effort = effort
        self.effortName = effortName
        self.efforts = efforts
        self.mode = mode
        self.modeName = modeName
        self.modes = modes
        self.modelPending = modelPending
        self.modelError = modelError
        self.effortPending = effortPending
        self.effortError = effortError
        self.modePending = modePending
        self.modeError = modeError
    }

    enum CodingKeys: String, CodingKey {
        case engine, engines
        case engineName = "engine_name"
        case model, models, effort, efforts, mode, modes
        case modelName = "model_name"
        case modelsLoaded = "models_loaded"
        case effortName = "effort_name"
        case modeName = "mode_name"
        case modelPending = "model_pending"
        case modelError = "model_error"
        case effortPending = "effort_pending"
        case effortError = "effort_error"
        case modePending = "mode_pending"
        case modeError = "mode_error"
    }

    init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        engine = try container.decodeIfPresent(String.self, forKey: .engine) ?? ""
        engineName = try container.decodeIfPresent(String.self, forKey: .engineName) ?? ""
        engines = try container.decodeIfPresent([ChatSettingsChoicePayload].self, forKey: .engines) ?? []
        model = try container.decodeIfPresent(String.self, forKey: .model) ?? ""
        modelName = try container.decodeIfPresent(String.self, forKey: .modelName) ?? ""
        modelsLoaded = try container.decodeIfPresent(Bool.self, forKey: .modelsLoaded) ?? false
        models = try container.decodeIfPresent([ChatSettingsChoicePayload].self, forKey: .models) ?? []
        effort = try container.decodeIfPresent(String.self, forKey: .effort) ?? ""
        effortName = try container.decodeIfPresent(String.self, forKey: .effortName) ?? ""
        efforts = try container.decodeIfPresent([ChatSettingsChoicePayload].self, forKey: .efforts) ?? []
        mode = try container.decodeIfPresent(String.self, forKey: .mode) ?? ""
        modeName = try container.decodeIfPresent(String.self, forKey: .modeName) ?? ""
        modes = try container.decodeIfPresent([ChatSettingsModePayload].self, forKey: .modes) ?? []
        modelPending = try container.decodeIfPresent(Bool.self, forKey: .modelPending) ?? false
        modelError = try container.decodeIfPresent(String.self, forKey: .modelError) ?? ""
        effortPending = try container.decodeIfPresent(Bool.self, forKey: .effortPending) ?? false
        effortError = try container.decodeIfPresent(String.self, forKey: .effortError) ?? ""
        modePending = try container.decodeIfPresent(Bool.self, forKey: .modePending) ?? false
        modeError = try container.decodeIfPresent(String.self, forKey: .modeError) ?? ""
    }
}

// MARK: - Chat commands (remote protocol)

/// One slash command or skill the host's sidecar advertises for a chat.
struct ChatCommandPayload: Codable, Equatable, Sendable, Identifiable {
    let name: String
    let description: String
    let argumentHint: String
    let aliases: [String]
    let builtin: Bool

    var id: String { name }

    init(
        name: String,
        description: String = "",
        argumentHint: String = "",
        aliases: [String] = [],
        builtin: Bool = false
    ) {
        self.name = name
        self.description = description
        self.argumentHint = argumentHint
        self.aliases = aliases
        self.builtin = builtin
    }

    init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        name = try container.decodeIfPresent(String.self, forKey: .name) ?? ""
        description = try container.decodeIfPresent(String.self, forKey: .description) ?? ""
        argumentHint = try container.decodeIfPresent(String.self, forKey: .argumentHint) ?? ""
        aliases = try container.decodeIfPresent([String].self, forKey: .aliases) ?? []
        builtin = try container.decodeIfPresent(Bool.self, forKey: .builtin) ?? false
    }

    enum CodingKeys: String, CodingKey {
        case name, description, aliases, builtin
        case argumentHint = "argument_hint"
    }
}

/// One chat's slash-command discovery state, as answered by `chat.commands`
/// and pushed with the same fields by the `chat.commands` event.
struct ChatCommandsPayload: Codable, Equatable, Sendable {
    let commands: [ChatCommandPayload]
    let loaded: Bool
    let error: String
    let revision: UInt64

    init(
        commands: [ChatCommandPayload] = [],
        loaded: Bool = false,
        error: String = "",
        revision: UInt64 = 0
    ) {
        self.commands = commands
        self.loaded = loaded
        self.error = error
        self.revision = revision
    }

    init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        commands = try container.decodeIfPresent([ChatCommandPayload].self, forKey: .commands) ?? []
        loaded = try container.decodeIfPresent(Bool.self, forKey: .loaded) ?? false
        error = try container.decodeIfPresent(String.self, forKey: .error) ?? ""
        revision = try container.decodeIfPresent(UInt64.self, forKey: .revision) ?? 0
    }

    enum CodingKeys: String, CodingKey {
        case commands, loaded, error, revision
    }
}

/// Pushed whenever the open chat's slash-command projection changes. The host
/// embeds the result's fields at the top level next to `chat_id`.
struct ChatCommandsEventPayload: Codable, Equatable, Sendable {
    let chatID: String
    let state: ChatCommandsPayload

    init(chatID: String, state: ChatCommandsPayload) {
        self.chatID = chatID
        self.state = state
    }

    init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        chatID = try container.decode(String.self, forKey: .chatID)
        state = try ChatCommandsPayload(from: decoder)
    }

    func encode(to encoder: Encoder) throws {
        var container = encoder.container(keyedBy: CodingKeys.self)
        try container.encode(chatID, forKey: .chatID)
        try container.encode(state.commands, forKey: .commands)
        try container.encode(state.loaded, forKey: .loaded)
        try container.encode(state.error, forKey: .error)
        try container.encode(state.revision, forKey: .revision)
    }

    enum CodingKeys: String, CodingKey {
        case chatID = "chat_id"
        case commands, loaded, error, revision
    }
}

// MARK: - Git (remote protocol)

struct GitRepositoriesPayload: Decodable, Sendable {
    let root: String
    let paths: [String]
    let limited: Bool?
    let error: String?
}

struct GitWorktreesPayload: Decodable, Sendable {
    let worktrees: [GitWorktreePayload]
    let error: String?
}

struct GitWorktreePayload: Decodable, Identifiable, Sendable {
    let path: String
    let branch: String?
    let head: String?
    let main: Bool?
    let bare: Bool?
    let prunable: Bool?

    var id: String { path }
    var title: String { branch ?? head.map { String($0.prefix(8)) } ?? (path as NSString).lastPathComponent }
}

struct GitBranchesPayload: Decodable, Sendable {
    let branches: [GitBranchPayload]
    let error: String?
}

struct GitBranchPayload: Decodable, Identifiable, Sendable {
    let name: String
    let current: Bool
    let upstream: String?

    var id: String { name }

    init(name: String = "", current: Bool = false, upstream: String? = nil) {
        self.name = name
        self.current = current
        self.upstream = upstream
    }

    init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        name = try container.decodeIfPresent(String.self, forKey: .name) ?? ""
        current = try container.decodeIfPresent(Bool.self, forKey: .current) ?? false
        upstream = try container.decodeIfPresent(String.self, forKey: .upstream)
    }

    enum CodingKeys: String, CodingKey {
        case name, current, upstream
    }
}

struct GitStashesPayload: Decodable, Sendable {
    let stashes: [GitStashPayload]
}

struct GitStashPayload: Decodable, Identifiable, Sendable {
    let ref: String
    let message: String
    let timeMS: Int64

    var id: String { ref }

    init(ref: String = "", message: String = "", timeMS: Int64 = 0) {
        self.ref = ref
        self.message = message
        self.timeMS = timeMS
    }

    init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        ref = try container.decodeIfPresent(String.self, forKey: .ref) ?? ""
        message = try container.decodeIfPresent(String.self, forKey: .message) ?? ""
        timeMS = try container.decodeIfPresent(Int64.self, forKey: .timeMS) ?? 0
    }

    enum CodingKeys: String, CodingKey {
        case ref, message
        case timeMS = "time_ms"
    }
}

struct GitLogSearchPayload: Decodable, Sendable {
    let commits: [GitCommitSummaryPayload]
}

/// One porcelain v1 status row. `orig` is the previous path of a rename or
/// copy and is omitted otherwise. `fold` names the .gitattributes reason the
/// diff list keeps the row folded: vendored, generated or binary.
struct GitEntryPayload: Codable, Equatable, Sendable {
    let x: String
    let y: String
    let path: String
    let orig: String?
    let fold: String?

    init(
        x: String = " ",
        y: String = " ",
        path: String,
        orig: String? = nil,
        fold: String? = nil
    ) {
        self.x = x
        self.y = y
        self.path = path
        self.orig = orig
        self.fold = fold
    }

    init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        x = try container.decodeIfPresent(String.self, forKey: .x) ?? " "
        y = try container.decodeIfPresent(String.self, forKey: .y) ?? " "
        path = try container.decodeIfPresent(String.self, forKey: .path) ?? ""
        orig = try container.decodeIfPresent(String.self, forKey: .orig)
        fold = try container.decodeIfPresent(String.self, forKey: .fold)
    }

    enum CodingKeys: String, CodingKey {
        case x, y, path, orig, fold
    }
}

/// One block of Git output. `truncated` says the text was cut before it could
/// exceed one protocol frame; `note` explains an empty text that still has
/// something to say, such as an untracked directory.
struct GitTextPayload: Codable, Equatable, Sendable {
    let text: String
    let truncated: Bool
    let note: String?

    init(text: String = "", truncated: Bool = false, note: String? = nil) {
        self.text = text
        self.truncated = truncated
        self.note = note
    }

    init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        text = try container.decodeIfPresent(String.self, forKey: .text) ?? ""
        truncated = try container.decodeIfPresent(Bool.self, forKey: .truncated) ?? false
        note = try container.decodeIfPresent(String.self, forKey: .note)
    }

    enum CodingKeys: String, CodingKey {
        case text, truncated, note
    }
}

/// One row of the recent history.
struct GitCommitSummaryPayload: Codable, Equatable, Sendable {
    let hash: String
    let short: String
    let subject: String
    let author: String
    let timeMS: Int64

    init(hash: String = "", short: String = "", subject: String = "", author: String = "", timeMS: Int64 = 0) {
        self.hash = hash
        self.short = short
        self.subject = subject
        self.author = author
        self.timeMS = timeMS
    }

    init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        hash = try container.decodeIfPresent(String.self, forKey: .hash) ?? ""
        short = try container.decodeIfPresent(String.self, forKey: .short) ?? ""
        subject = try container.decodeIfPresent(String.self, forKey: .subject) ?? ""
        author = try container.decodeIfPresent(String.self, forKey: .author) ?? ""
        timeMS = try container.decodeIfPresent(Int64.self, forKey: .timeMS) ?? 0
    }

    enum CodingKeys: String, CodingKey {
        case hash, short, subject, author
        case timeMS = "time_ms"
    }
}

/// One project's working-tree state. `error` carries the first command
/// failure's text; the other sections still fill.
struct GitStatusPayload: Codable, Equatable, Sendable {
    let projectID: String
    let branch: String
    let upstream: String?
    let upstreamGone: Bool
    let detached: Bool
    let noCommits: Bool
    let ahead: Int
    let behind: Int
    let changed: Int
    let untracked: Int
    let truncated: Bool
    let entries: [GitEntryPayload]
    let stat: GitTextPayload
    let log: [GitCommitSummaryPayload]
    let error: String?

    init(
        projectID: String = "",
        branch: String = "",
        upstream: String? = nil,
        upstreamGone: Bool = false,
        detached: Bool = false,
        noCommits: Bool = false,
        ahead: Int = 0,
        behind: Int = 0,
        changed: Int = 0,
        untracked: Int = 0,
        truncated: Bool = false,
        entries: [GitEntryPayload] = [],
        stat: GitTextPayload = GitTextPayload(),
        log: [GitCommitSummaryPayload] = [],
        error: String? = nil
    ) {
        self.projectID = projectID
        self.branch = branch
        self.upstream = upstream
        self.upstreamGone = upstreamGone
        self.detached = detached
        self.noCommits = noCommits
        self.ahead = ahead
        self.behind = behind
        self.changed = changed
        self.untracked = untracked
        self.truncated = truncated
        self.entries = entries
        self.stat = stat
        self.log = log
        self.error = error
    }

    enum CodingKeys: String, CodingKey {
        case branch, upstream, detached, ahead, behind, changed, untracked, truncated, entries, stat, log, error
        case projectID = "project_id"
        case upstreamGone = "upstream_gone"
        case noCommits = "no_commits"
    }

    init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        projectID = try container.decodeIfPresent(String.self, forKey: .projectID) ?? ""
        branch = try container.decodeIfPresent(String.self, forKey: .branch) ?? ""
        upstream = try container.decodeIfPresent(String.self, forKey: .upstream)
        upstreamGone = try container.decodeIfPresent(Bool.self, forKey: .upstreamGone) ?? false
        detached = try container.decodeIfPresent(Bool.self, forKey: .detached) ?? false
        noCommits = try container.decodeIfPresent(Bool.self, forKey: .noCommits) ?? false
        ahead = try container.decodeIfPresent(Int.self, forKey: .ahead) ?? 0
        behind = try container.decodeIfPresent(Int.self, forKey: .behind) ?? 0
        changed = try container.decodeIfPresent(Int.self, forKey: .changed) ?? 0
        untracked = try container.decodeIfPresent(Int.self, forKey: .untracked) ?? 0
        truncated = try container.decodeIfPresent(Bool.self, forKey: .truncated) ?? false
        entries = try container.decodeIfPresent([GitEntryPayload].self, forKey: .entries) ?? []
        stat = try container.decodeIfPresent(GitTextPayload.self, forKey: .stat) ?? GitTextPayload()
        log = try container.decodeIfPresent([GitCommitSummaryPayload].self, forKey: .log) ?? []
        error = try container.decodeIfPresent(String.self, forKey: .error)
    }
}

/// One status entry's patch, split by where the change is.
struct GitFileDiffPayload: Codable, Equatable, Sendable {
    let path: String
    let untracked: Bool
    let staged: GitTextPayload
    let work: GitTextPayload
    let error: String?

    init(
        path: String = "",
        untracked: Bool = false,
        staged: GitTextPayload = GitTextPayload(),
        work: GitTextPayload = GitTextPayload(),
        error: String? = nil
    ) {
        self.path = path
        self.untracked = untracked
        self.staged = staged
        self.work = work
        self.error = error
    }

    enum CodingKeys: String, CodingKey {
        case path, untracked, staged, work, error
    }

    init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        path = try container.decodeIfPresent(String.self, forKey: .path) ?? ""
        untracked = try container.decodeIfPresent(Bool.self, forKey: .untracked) ?? false
        staged = try container.decodeIfPresent(GitTextPayload.self, forKey: .staged) ?? GitTextPayload()
        work = try container.decodeIfPresent(GitTextPayload.self, forKey: .work) ?? GitTextPayload()
        error = try container.decodeIfPresent(String.self, forKey: .error)
    }
}

/// One commit's patch, the `git.commit` answer.
struct GitCommitResultPayload: Codable, Equatable, Sendable {
    let projectID: String
    let hash: String
    let patch: GitTextPayload
    let error: String?

    init(
        projectID: String = "",
        hash: String = "",
        patch: GitTextPayload = GitTextPayload(),
        error: String? = nil
    ) {
        self.projectID = projectID
        self.hash = hash
        self.patch = patch
        self.error = error
    }

    enum CodingKeys: String, CodingKey {
        case hash, patch, error
        case projectID = "project_id"
    }

    init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        projectID = try container.decodeIfPresent(String.self, forKey: .projectID) ?? ""
        hash = try container.decodeIfPresent(String.self, forKey: .hash) ?? ""
        patch = try container.decodeIfPresent(GitTextPayload.self, forKey: .patch) ?? GitTextPayload()
        error = try container.decodeIfPresent(String.self, forKey: .error)
    }
}

// MARK: - Project files (remote protocol)

/// One row of a `files.list` answer. `path` is project-relative, so a folder
/// tap loads it directly and a file tap reads it without joining names.
struct FileEntryPayload: Codable, Equatable, Sendable {
    let name: String
    let path: String
    let dir: Bool
    let size: Int64

    init(name: String = "", path: String = "", dir: Bool = false, size: Int64 = 0) {
        self.name = name
        self.path = path
        self.dir = dir
        self.size = size
    }

    enum CodingKeys: String, CodingKey {
        case name, path, dir, size
    }

    init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        name = try container.decodeIfPresent(String.self, forKey: .name) ?? ""
        path = try container.decodeIfPresent(String.self, forKey: .path) ?? ""
        dir = try container.decodeIfPresent(Bool.self, forKey: .dir) ?? false
        size = try container.decodeIfPresent(Int64.self, forKey: .size) ?? 0
    }
}

/// One directory's listing. `path` echoes the requested project-relative
/// directory, empty for the project root.
struct FilesListPayload: Codable, Equatable, Sendable {
    let path: String
    let entries: [FileEntryPayload]

    init(path: String = "", entries: [FileEntryPayload] = []) {
        self.path = path
        self.entries = entries
    }

    enum CodingKeys: String, CodingKey {
        case path, entries
    }

    init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        path = try container.decodeIfPresent(String.self, forKey: .path) ?? ""
        entries = try container.decodeIfPresent([FileEntryPayload].self, forKey: .entries) ?? []
    }
}

/// One file's content. `size` is the size on disk; `binary` means the host
/// withheld the text; `truncated` says only the first bytes are included.
struct FilesReadPayload: Codable, Equatable, Sendable {
    let path: String
    let size: Int64
    let binary: Bool
    let truncated: Bool
    let text: String
    let imageMediaType: String?
    let imageData: Data?

    init(
        path: String = "",
        size: Int64 = 0,
        binary: Bool = false,
        truncated: Bool = false,
        text: String = "",
        imageMediaType: String? = nil,
        imageData: Data? = nil
    ) {
        self.path = path
        self.size = size
        self.binary = binary
        self.truncated = truncated
        self.text = text
        self.imageMediaType = imageMediaType
        self.imageData = imageData
    }

    enum CodingKeys: String, CodingKey {
        case path, size, binary, truncated, text
        case imageMediaType = "image_media_type"
        case imageData = "image_data"
    }

    init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        path = try container.decodeIfPresent(String.self, forKey: .path) ?? ""
        size = try container.decodeIfPresent(Int64.self, forKey: .size) ?? 0
        binary = try container.decodeIfPresent(Bool.self, forKey: .binary) ?? false
        truncated = try container.decodeIfPresent(Bool.self, forKey: .truncated) ?? false
        text = try container.decodeIfPresent(String.self, forKey: .text) ?? ""
        imageMediaType = try container.decodeIfPresent(String.self, forKey: .imageMediaType)
        imageData = try container.decodeIfPresent(Data.self, forKey: .imageData)
    }
}

/// Answer to `files.search`.
struct FilesSearchPayload: Codable, Equatable, Sendable {
    let paths: [String]
    let truncated: Bool

    init(paths: [String] = [], truncated: Bool = false) {
        self.paths = paths
        self.truncated = truncated
    }

    enum CodingKeys: String, CodingKey {
        case paths, truncated
    }

    init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        paths = try container.decodeIfPresent([String].self, forKey: .paths) ?? []
        truncated = try container.decodeIfPresent(Bool.self, forKey: .truncated) ?? false
    }
}

/// Resolved file, directory, image, or candidate list from `chat.file`.
struct ChatFilePayload: Codable, Equatable, Sendable {
    let path: String
    let dir: Bool
    let entries: [FileEntryPayload]
    let size: Int64
    let binary: Bool
    let truncated: Bool
    let text: String
    let imageMediaType: String?
    let imageWidth: Int
    let imageHeight: Int
    let imageData: Data?
    let candidates: [String]
    let notice: String

    init(
        path: String = "",
        dir: Bool = false,
        entries: [FileEntryPayload] = [],
        size: Int64 = 0,
        binary: Bool = false,
        truncated: Bool = false,
        text: String = "",
        imageMediaType: String? = nil,
        imageWidth: Int = 0,
        imageHeight: Int = 0,
        imageData: Data? = nil,
        candidates: [String] = [],
        notice: String = ""
    ) {
        self.path = path
        self.dir = dir
        self.entries = entries
        self.size = size
        self.binary = binary
        self.truncated = truncated
        self.text = text
        self.imageMediaType = imageMediaType
        self.imageWidth = imageWidth
        self.imageHeight = imageHeight
        self.imageData = imageData
        self.candidates = candidates
        self.notice = notice
    }

    enum CodingKeys: String, CodingKey {
        case path, dir, entries, size, binary, truncated, text, candidates, notice
        case imageMediaType = "image_media_type"
        case imageWidth = "image_width"
        case imageHeight = "image_height"
        case imageData = "image_data"
    }

    init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        path = try container.decodeIfPresent(String.self, forKey: .path) ?? ""
        dir = try container.decodeIfPresent(Bool.self, forKey: .dir) ?? false
        entries = try container.decodeIfPresent([FileEntryPayload].self, forKey: .entries) ?? []
        size = try container.decodeIfPresent(Int64.self, forKey: .size) ?? 0
        binary = try container.decodeIfPresent(Bool.self, forKey: .binary) ?? false
        truncated = try container.decodeIfPresent(Bool.self, forKey: .truncated) ?? false
        text = try container.decodeIfPresent(String.self, forKey: .text) ?? ""
        imageMediaType = try container.decodeIfPresent(String.self, forKey: .imageMediaType)
        imageWidth = try container.decodeIfPresent(Int.self, forKey: .imageWidth) ?? 0
        imageHeight = try container.decodeIfPresent(Int.self, forKey: .imageHeight) ?? 0
        imageData = try container.decodeIfPresent(Data.self, forKey: .imageData)
        candidates = try container.decodeIfPresent([String].self, forKey: .candidates) ?? []
        notice = try container.decodeIfPresent(String.self, forKey: .notice) ?? ""
    }
}

// MARK: - Personal shell (remote protocol)

/// The personal shell's state projection. `state` is one of none, starting,
/// connected, reconnecting, exited or failed; `status` is the desktop
/// drawer's own sentence, so it is shown verbatim. `running` is true only
/// while the shell accepts input.
struct ShellStatusPayload: Codable, Equatable, Sendable {
    let state: String
    let status: String
    let host: String
    let cwd: String
    let running: Bool

    init(
        state: String = "",
        status: String = "",
        host: String = "",
        cwd: String = "",
        running: Bool = false
    ) {
        self.state = state
        self.status = status
        self.host = host
        self.cwd = cwd
        self.running = running
    }

    enum CodingKeys: String, CodingKey {
        case state, status, host, cwd, running
    }

    init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        state = try container.decodeIfPresent(String.self, forKey: .state) ?? ""
        status = try container.decodeIfPresent(String.self, forKey: .status) ?? ""
        host = try container.decodeIfPresent(String.self, forKey: .host) ?? ""
        cwd = try container.decodeIfPresent(String.self, forKey: .cwd) ?? ""
        running = try container.decodeIfPresent(Bool.self, forKey: .running) ?? false
    }
}

/// `shell.watch`'s answer and every `shell` push: the state projection plus
/// the screen's plain text and the time the desktop read it.
struct ShellTextPayload: Codable, Equatable, Sendable {
    let state: String
    let status: String
    let host: String
    let cwd: String
    let running: Bool
    let text: String
    let atMS: Int64

    init(
        state: String = "",
        status: String = "",
        host: String = "",
        cwd: String = "",
        running: Bool = false,
        text: String = "",
        atMS: Int64 = 0
    ) {
        self.state = state
        self.status = status
        self.host = host
        self.cwd = cwd
        self.running = running
        self.text = text
        self.atMS = atMS
    }

    enum CodingKeys: String, CodingKey {
        case state, status, host, cwd, running, text
        case atMS = "at_ms"
    }

    init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        state = try container.decodeIfPresent(String.self, forKey: .state) ?? ""
        status = try container.decodeIfPresent(String.self, forKey: .status) ?? ""
        host = try container.decodeIfPresent(String.self, forKey: .host) ?? ""
        cwd = try container.decodeIfPresent(String.self, forKey: .cwd) ?? ""
        running = try container.decodeIfPresent(Bool.self, forKey: .running) ?? false
        text = try container.decodeIfPresent(String.self, forKey: .text) ?? ""
        atMS = try container.decodeIfPresent(Int64.self, forKey: .atMS) ?? 0
    }

    /// The non-text half, for stores that keep status and text apart.
    var statusPayload: ShellStatusPayload {
        ShellStatusPayload(state: state, status: status, host: host, cwd: cwd, running: running)
    }
}

/// Reply to `shell.attach` and `terminal.attach`: the size the host's screen
/// is currently drawn at.
struct TerminalAttachPayload: Codable, Equatable, Sendable {
    let cols: Int
    let rows: Int

    init(cols: Int = 80, rows: Int = 24) {
        self.cols = cols
        self.rows = rows
    }

    init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        cols = try container.decodeIfPresent(Int.self, forKey: .cols) ?? 80
        rows = try container.decodeIfPresent(Int.self, forKey: .rows) ?? 24
    }
}

/// One `shell.frame` or `terminal.frame` event carrying VT/ANSI bytes from the
/// host's mirrored terminal emulator.
struct TerminalFramePayload: Codable, Equatable, Sendable {
    let runID: String
    let cols: Int
    let rows: Int
    let data: Data
    let atMS: Int64
    let closed: Bool
    let exitCode: Int?
    let error: String

    init(
        runID: String = "",
        cols: Int = 0,
        rows: Int = 0,
        data: Data = Data(),
        atMS: Int64 = 0,
        closed: Bool = false,
        exitCode: Int? = nil,
        error: String = ""
    ) {
        self.runID = runID
        self.cols = cols
        self.rows = rows
        self.data = data
        self.atMS = atMS
        self.closed = closed
        self.exitCode = exitCode
        self.error = error
    }

    enum CodingKeys: String, CodingKey {
        case runID = "run_id"
        case cols, rows, data
        case atMS = "at_ms"
        case closed
        case exitCode = "exit_code"
        case error
    }

    init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        runID = try container.decodeIfPresent(String.self, forKey: .runID) ?? ""
        cols = try container.decodeIfPresent(Int.self, forKey: .cols) ?? 0
        rows = try container.decodeIfPresent(Int.self, forKey: .rows) ?? 0
        data = try container.decodeIfPresent(Data.self, forKey: .data) ?? Data()
        atMS = try container.decodeIfPresent(Int64.self, forKey: .atMS) ?? 0
        closed = try container.decodeIfPresent(Bool.self, forKey: .closed) ?? false
        exitCode = try container.decodeIfPresent(Int.self, forKey: .exitCode)
        error = try container.decodeIfPresent(String.self, forKey: .error) ?? ""
    }
}


/// JSON header of one binary `computer.frame`. The raw payload follows the
/// header in the same encrypted frame.
struct ComputerFrameHeaderPayload: Codable, Equatable, Sendable {
    let seq: UInt64
    let width: Int
    let height: Int
    let atMS: Int64
    let mediaType: String
    let keyframe: Bool
    let screenRegion: ScreenCastRegion?
    let screenAspect: CGFloat?
    let screenCanControl: Bool?
    let screenCanType: Bool?

    init(
        seq: UInt64 = 0,
        width: Int = 0,
        height: Int = 0,
        atMS: Int64 = 0,
        mediaType: String = "image/jpeg",
        keyframe: Bool = true,
        screenRegion: ScreenCastRegion? = nil,
        screenAspect: CGFloat? = nil,
        screenCanControl: Bool? = nil,
        screenCanType: Bool? = nil
    ) {
        self.seq = seq
        self.width = width
        self.height = height
        self.atMS = atMS
        self.mediaType = mediaType
        self.keyframe = keyframe
        self.screenRegion = screenRegion
        self.screenAspect = screenAspect
        self.screenCanControl = screenCanControl
        self.screenCanType = screenCanType
    }

    enum CodingKeys: String, CodingKey {
        case seq, width, height, keyframe
        case atMS = "at_ms"
        case mediaType = "media_type"
        case screenRegion = "screen_region"
        case screenAspect = "screen_aspect"
        case screenCanControl = "screen_can_control"
        case screenCanType = "screen_can_type"
    }

    init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        seq = try container.decodeIfPresent(UInt64.self, forKey: .seq) ?? 0
        width = try container.decodeIfPresent(Int.self, forKey: .width) ?? 0
        height = try container.decodeIfPresent(Int.self, forKey: .height) ?? 0
        atMS = try container.decodeIfPresent(Int64.self, forKey: .atMS) ?? 0
        mediaType = try container.decodeIfPresent(String.self, forKey: .mediaType) ?? "image/jpeg"
        keyframe = try container.decodeIfPresent(Bool.self, forKey: .keyframe) ?? true
        screenRegion = try container.decodeIfPresent(ScreenCastRegion.self, forKey: .screenRegion)
        screenAspect = try container.decodeIfPresent(CGFloat.self, forKey: .screenAspect)
        screenCanControl = try container.decodeIfPresent(Bool.self, forKey: .screenCanControl)
        screenCanType = try container.decodeIfPresent(Bool.self, forKey: .screenCanType)
    }

    var isVideo: Bool {
        mediaType == "video/h264" || mediaType == "video/hevc"
    }

    var pixelSize: CGSize {
        CGSize(width: CGFloat(width), height: CGFloat(height))
    }
}

/// One decoded binary event: the JSON header plus the untouched payload bytes.
struct ComputerFrameEvent: Equatable, Sendable {
    let header: ComputerFrameHeaderPayload
    let data: Data

    init(header: ComputerFrameHeaderPayload, data: Data) {
        self.header = header
        self.data = data
    }
}

/// Binary frame layout (spec §9.4):
///
///     0   0x00 marker
///     1   uint32 big-endian header length N
///     5   N bytes of UTF-8 JSON event envelope
///     5+N payload bytes
///
/// `parse` returns nil for a JSON frame or for a binary frame that carries
/// some other event, so the receive loop can ignore both without treating
/// them as malformed.
enum JijmBinaryFrame {
    static let marker: UInt8 = 0x00
    static let prefixBytes = 5

    static func parse(_ data: Data) throws -> ComputerFrameEvent? {
        guard let first = data.first else {
            throw JijmClientError.malformed
        }
        guard first == marker else { return nil }
        guard data.count >= prefixBytes else {
            throw JijmClientError.malformed
        }

        var headerLength: UInt32 = 0
        for offset in 1..<prefixBytes {
            headerLength = (headerLength << 8) | UInt32(data[data.startIndex + offset])
        }
        let available = data.count - prefixBytes
        guard headerLength > 0, Int(headerLength) <= available else {
            throw JijmClientError.malformed
        }

        let headerStart = data.startIndex + prefixBytes
        let headerEnd = headerStart + Int(headerLength)
        let envelope: InboundEnvelope
        do {
            envelope = try JSONDecoder().decode(
                InboundEnvelope.self,
                from: Data(data[headerStart..<headerEnd])
            )
        } catch {
            throw JijmClientError.malformed
        }
        guard envelope.event == "computer.frame" else { return nil }
        guard let value = envelope.data else {
            throw JijmClientError.malformed
        }
        let header: ComputerFrameHeaderPayload
        do {
            header = try value.decode(ComputerFrameHeaderPayload.self)
        } catch {
            throw JijmClientError.malformed
        }
        return ComputerFrameEvent(
            header: header,
            data: Data(data[headerEnd..<data.endIndex])
        )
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

struct ScreenCastCapability: Decodable, Equatable, Sendable {
    let available: Bool
    let canControl: Bool
    let virtualDisplay: Bool?
    let codecs: [String]?
    let reason: String?

    enum CodingKeys: String, CodingKey {
        case available
        case canControl = "can_control"
        case virtualDisplay = "virtual_display"
        case codecs
        case reason
    }
}

struct ScreenCastVirtualDisplay: Codable, Equatable, Sendable {
    let width: Int
    let height: Int
    let scale: Int
}

struct ScreenCastWindow: Decodable, Equatable, Identifiable, Sendable {
    let id: UInt32
    let title: String
    let owner: String
    let preview: Data?

    var label: String { title.isEmpty ? owner : "\(owner) · \(title)" }
}

struct ScreenCastApp: Decodable, Equatable, Identifiable, Sendable {
    let bundleID: String
    let name: String
    let icon: Data?
    let running: Bool

    var id: String { bundleID }

    enum CodingKeys: String, CodingKey {
        case bundleID = "bundle_id"
        case name, icon, running
    }
}

struct ScreenCastInput: Encodable, Sendable {
    let action: String
    var x: Double? = nil
    var y: Double? = nil
    var dx: Double? = nil
    var dy: Double? = nil
    var text: String? = nil
    var key: String? = nil
    var modifiers: UInt8? = nil
    var viewport: ScreenCastViewport? = nil
    var windowID: UInt32? = nil
    var bundleID: String? = nil
    // "cast_stats" delivery statistics for host bitrate adaptation.
    var receivedFrames: Int? = nil
    var seqGaps: Int? = nil
    var freezes: Int? = nil
    var keyframeRequests: Int? = nil
    var windowMS: Int? = nil

    enum CodingKeys: String, CodingKey {
        case action, x, y, dx, dy, text, key, modifiers, viewport, freezes
        case windowID = "window_id"
        case bundleID = "bundle_id"
        case receivedFrames = "received_frames"
        case seqGaps = "seq_gaps"
        case keyframeRequests = "keyframe_requests"
        case windowMS = "window_ms"
    }
}

struct ScreenCastRegion: Codable, Equatable, Sendable {
    let x: CGFloat
    let y: CGFloat
    let width: CGFloat
    let height: CGFloat

    static let full = Self(x: 0, y: 0, width: 1, height: 1)

    func inImage(_ image: CGRect) -> CGRect {
        CGRect(x: image.minX + x * image.width, y: image.minY + y * image.height,
               width: width * image.width, height: height * image.height)
    }
}

struct ScreenCastViewport: Encodable, Equatable, Sendable {
    let region: ScreenCastRegion
    let pixelsWide: Int
    let pixelsHigh: Int

    enum CodingKeys: String, CodingKey {
        case region
        case pixelsWide = "pixels_wide"
        case pixelsHigh = "pixels_high"
    }
}

struct HelloEventPayload: Decodable, Equatable, Sendable {
    let serverVersion: String?
    let deviceName: String?
    let hosts: [String]?
    let screenCast: ScreenCastCapability?
    let chatRestart: Bool?
    let chatBlobImages: Bool?
    let chatAttachments: Bool?
    /// Optional relay base and room for already-paired phones. A legacy
    /// desktop omits both.
    let relay: String?
    let room: String?
    /// Identifies the desktop process. Cached thread versions are only
    /// resumable while this value matches.
    let syncEpoch: String?

    init(
        serverVersion: String? = nil,
        deviceName: String? = nil,
        hosts: [String]? = nil,
        relay: String? = nil,
        room: String? = nil,
        syncEpoch: String? = nil,
        screenCast: ScreenCastCapability? = nil,
        chatRestart: Bool? = nil,
        chatBlobImages: Bool? = nil,
        chatAttachments: Bool? = nil
    ) {
        self.serverVersion = serverVersion
        self.deviceName = deviceName
        self.hosts = hosts
        self.relay = relay
        self.room = room
        self.syncEpoch = syncEpoch
        self.screenCast = screenCast
        self.chatRestart = chatRestart
        self.chatBlobImages = chatBlobImages
        self.chatAttachments = chatAttachments
    }

    enum CodingKeys: String, CodingKey {
        case serverVersion = "server_version"
        case deviceName = "device_name"
        case hosts
        case relay
        case room
        case syncEpoch = "sync_epoch"
        case screenCast = "screen_cast"
        case chatRestart = "chat_restart"
        case chatBlobImages = "chat_blob_images"
        case chatAttachments = "chat_attachments"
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

/// Pushed whenever the open chat's model, effort or permission mode changes.
struct ChatSettingsEventPayload: Codable, Equatable, Sendable {
    let chatID: String
    let settings: ChatSettingsPayload

    init(chatID: String, settings: ChatSettingsPayload) {
        self.chatID = chatID
        self.settings = settings
    }

    enum CodingKeys: String, CodingKey {
        case settings
        case chatID = "chat_id"
    }
}

/// One question/answer turn inside a chat's ephemeral `/btw` floating side session.
struct ChatBtwTurnPayload: Codable, Equatable, Sendable, Identifiable {
    let id: String
    let question: String
    let answer: String?
    let tools: [String]?
    let working: Bool
    let error: String?

    init(
        id: String,
        question: String,
        answer: String? = nil,
        tools: [String]? = nil,
        working: Bool = false,
        error: String? = nil
    ) {
        self.id = id
        self.question = question
        self.answer = answer
        self.tools = tools
        self.working = working
        self.error = error
    }
}

/// Host projection of one chat's ephemeral `/btw` side session.
struct ChatBtwStatePayload: Codable, Equatable, Sendable {
    let chatID: String
    let version: UInt64?
    let open: Bool
    let working: Bool
    let error: String?
    let turns: [ChatBtwTurnPayload]

    init(
        chatID: String,
        version: UInt64? = nil,
        open: Bool,
        working: Bool,
        error: String? = nil,
        turns: [ChatBtwTurnPayload] = []
    ) {
        self.chatID = chatID
        self.version = version
        self.open = open
        self.working = working
        self.error = error
        self.turns = turns
    }

    enum CodingKeys: String, CodingKey {
        case version, open, working, error, turns
        case chatID = "chat_id"
    }
}

/// How one activity ends: a native engine tool called with an id, or the hc
/// terminal named by id.
struct ChatStopPayload: Codable, Equatable, Sendable {
    let tool: String
    let id: String

    init(tool: String, id: String) {
        self.tool = tool
        self.id = id
    }
}

/// One thing a chat has running or planned. `kind` is "loop" (time will bring
/// it back), "todo" (part of the plan) or "task" (a background command, a
/// monitor stream, a subagent or an hc worker); `status` is one lifecycle for
/// all of them, so the chip and its controls never special-case a tool.
struct ChatActivityPayload: Codable, Equatable, Sendable, Identifiable {
    let id: String
    let kind: String
    let tool: String
    let status: String
    let source: String
    let engine: String?
    let title: String
    let detail: String?
    let schedule: String?
    let recurring: Bool?
    let createdAtMs: Int64?
    let expiresAtMs: Int64?
    let stop: ChatStopPayload?

    init(
        id: String,
        kind: String,
        tool: String = "",
        status: String,
        source: String = "engine",
        engine: String? = nil,
        title: String,
        detail: String? = nil,
        schedule: String? = nil,
        recurring: Bool? = nil,
        createdAtMs: Int64? = nil,
        expiresAtMs: Int64? = nil,
        stop: ChatStopPayload? = nil
    ) {
        self.id = id
        self.kind = kind
        self.tool = tool
        self.status = status
        self.source = source
        self.engine = engine
        self.title = title
        self.detail = detail
        self.schedule = schedule
        self.recurring = recurring
        self.createdAtMs = createdAtMs
        self.expiresAtMs = expiresAtMs
        self.stop = stop
    }

    enum CodingKeys: String, CodingKey {
        case id, kind, tool, status, source, engine, title, detail, schedule, recurring, stop
        case createdAtMs = "created_at_ms"
        case expiresAtMs = "expires_at_ms"
    }

    static let kindLoop = "loop"
    static let kindTodo = "todo"
    static let kindTask = "task"

    static let statusPending = "pending"
    static let statusRunning = "running"
    static let statusDone = "done"
    static let statusFailed = "failed"
    static let statusCancelled = "cancelled"

    var isLoop: Bool { kind == Self.kindLoop }
    var isTodo: Bool { kind == Self.kindTodo }
    var isTask: Bool { kind == Self.kindTask }
    var isRunning: Bool { status == Self.statusRunning }
    var isPending: Bool { status == Self.statusPending }
    var isDone: Bool { status == Self.statusDone }
    var isFailed: Bool { status == Self.statusFailed }
    var isCancelled: Bool { status == Self.statusCancelled }
    var isFromHost: Bool { source == "host" }

    /// Whether a stop control belongs on this row: it is still going, and
    /// something knows how to end it.
    var isStoppable: Bool { (isRunning || isPending) && stop != nil }

    func isExpired(at now: Date = Date()) -> Bool {
        guard let expiresAtMs, expiresAtMs > 0 else { return false }
        let nowMs = Int64(now.timeIntervalSince1970 * 1000)
        return nowMs > expiresAtMs + 30_000
    }
}

/// Host projection of one chat's activities. Activities is never nil on the
/// wire; empty means the chip hides.
struct ChatAgentStatusPayload: Codable, Equatable, Sendable {
    let chatID: String
    let version: UInt64?
    let activities: [ChatActivityPayload]

    init(chatID: String, version: UInt64? = nil, activities: [ChatActivityPayload] = []) {
        self.chatID = chatID
        self.version = version
        self.activities = activities
    }

    enum CodingKeys: String, CodingKey {
        case version, activities
        case chatID = "chat_id"
    }

    func activeActivities(at now: Date = Date()) -> [ChatActivityPayload] {
        activities.filter { !$0.isExpired(at: now) }
    }

    func runningTasks(at now: Date = Date()) -> [ChatActivityPayload] {
        activeActivities(at: now).filter { $0.isTask && $0.isRunning }
    }

    func loops(at now: Date = Date()) -> [ChatActivityPayload] {
        activeActivities(at: now).filter(\.isLoop)
    }

    func todos(at now: Date = Date()) -> [ChatActivityPayload] {
        activeActivities(at: now).filter(\.isTodo)
    }

    func isEmpty(at now: Date = Date()) -> Bool {
        activeActivities(at: now).isEmpty
    }
}

// MARK: - Response results

/// One picture a phone attaches to `chat.send`. The Go server decodes `data`
/// as standard base64 and re-serves the bytes through `chat.image`.
struct ChatImageUpload: Codable, Equatable, Sendable {
    let name: String
    let mediaType: String
    /// Legacy inline bytes for hosts that predate blob-backed chat images.
    let data: Data?
    /// Content address uploaded separately through blob.put.
    let blobID: String?

    init(name: String = "", mediaType: String, data: Data) {
        self.name = name
        self.mediaType = mediaType
        self.data = data
        self.blobID = nil
    }

    init(name: String = "", mediaType: String, blobID: String) {
        self.name = name
        self.mediaType = mediaType
        self.data = nil
        self.blobID = blobID
    }

    enum CodingKeys: String, CodingKey {
        case name, data
        case mediaType = "media_type"
        case blobID = "blob_id"
    }
}

/// One picture's bytes. The server caps `data` at 720 KiB; `width` and
/// `height` describe the decoded picture when the desktop knows them.
struct ChatImagePayload: Codable, Equatable, Sendable {
    let mediaType: String?
    let width: Int?
    let height: Int?
    let data: Data?

    init(
        mediaType: String? = nil,
        width: Int? = nil,
        height: Int? = nil,
        data: Data? = nil
    ) {
        self.mediaType = mediaType
        self.width = width
        self.height = height
        self.data = data
    }

    enum CodingKeys: String, CodingKey {
        case width, height, data
        case mediaType = "media_type"
    }

    init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        mediaType = try container.decodeIfPresent(String.self, forKey: .mediaType)
        width = try container.decodeIfPresent(Int.self, forKey: .width)
        height = try container.decodeIfPresent(Int.self, forKey: .height)
        // JSONDecoder turns the wire's base64 string into raw bytes.
        data = try container.decodeIfPresent(Data.self, forKey: .data)
    }
}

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

// MARK: - Project bot

/// One board line: the title, the deterministic status and the relative last
/// activity the design allows, plus the chat the row opens. A host that has no
/// project bot never answers `bot.board`, so an older client never sees this.
struct BotBoardRowPayload: Codable, Equatable, Sendable, Identifiable {
    let chatID: String
    let title: String
    let status: String
    let lastActivityMS: Int64

    var id: String { chatID }

    init(
        chatID: String,
        title: String = "",
        status: String = "",
        lastActivityMS: Int64 = 0
    ) {
        self.chatID = chatID
        self.title = title
        self.status = status
        self.lastActivityMS = lastActivityMS
    }

    enum CodingKeys: String, CodingKey {
        case title, status
        case chatID = "chat_id"
        case lastActivityMS = "last_activity_ms"
    }

    init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        chatID = try container.decodeIfPresent(String.self, forKey: .chatID) ?? ""
        title = try container.decodeIfPresent(String.self, forKey: .title) ?? ""
        status = try container.decodeIfPresent(String.self, forKey: .status) ?? ""
        lastActivityMS = try container.decodeIfPresent(Int64.self, forKey: .lastActivityMS) ?? 0
    }
}

/// One board heading and its rows. The host always sends the four groups in
/// 进行中/等你/完成/异常 order, so the view can draw them without sorting.
struct BotBoardGroupPayload: Codable, Equatable, Sendable, Identifiable {
    let key: String
    let title: String
    let rows: [BotBoardRowPayload]

    var id: String { key }

    init(key: String, title: String = "", rows: [BotBoardRowPayload] = []) {
        self.key = key
        self.title = title
        self.rows = rows
    }

    enum CodingKeys: String, CodingKey {
        case key, title, rows
    }

    init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        key = try container.decodeIfPresent(String.self, forKey: .key) ?? ""
        title = try container.decodeIfPresent(String.self, forKey: .title) ?? key
        rows = try container.decodeIfPresent([BotBoardRowPayload].self, forKey: .rows) ?? []
    }
}

/// `bot.board`'s reply: one project's deterministic board.
struct BotBoardPayload: Codable, Equatable, Sendable {
    let projectID: String
    let groups: [BotBoardGroupPayload]

    init(projectID: String = "", groups: [BotBoardGroupPayload] = []) {
        self.projectID = projectID
        self.groups = groups
    }

    enum CodingKeys: String, CodingKey {
        case groups
        case projectID = "project_id"
    }

    init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        projectID = try container.decodeIfPresent(String.self, forKey: .projectID) ?? ""
        groups = try container.decodeIfPresent([BotBoardGroupPayload].self, forKey: .groups) ?? []
    }

    /// One group by key, or an empty heading when the host omitted it.
    func group(_ key: String) -> BotBoardGroupPayload {
        groups.first { $0.key == key } ?? BotBoardGroupPayload(key: key, title: key)
    }

    var rowCount: Int { groups.reduce(0) { $0 + $1.rows.count } }
}

/// One plan step of a goal.
struct BotGoalStepPayload: Codable, Equatable, Sendable, Identifiable {
    let text: String
    let done: Bool

    var id: String { text }

    init(text: String, done: Bool = false) {
        self.text = text
        self.done = done
    }

    enum CodingKeys: String, CodingKey {
        case text, done
    }

    init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        text = try container.decodeIfPresent(String.self, forKey: .text) ?? ""
        done = try container.decodeIfPresent(Bool.self, forKey: .done) ?? false
    }
}

/// One conclusion recorded after a run.
struct BotGoalProgressPayload: Codable, Equatable, Sendable, Identifiable {
    let atMS: Int64
    let conclusion: String

    var id: String { "\(atMS)-\(conclusion)" }

    init(atMS: Int64 = 0, conclusion: String = "") {
        self.atMS = atMS
        self.conclusion = conclusion
    }

    enum CodingKeys: String, CodingKey {
        case conclusion
        case atMS = "at_ms"
    }

    init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        atMS = try container.decodeIfPresent(Int64.self, forKey: .atMS) ?? 0
        conclusion = try container.decodeIfPresent(String.self, forKey: .conclusion) ?? ""
    }
}

/// One project goal with its plan, progress and links.
struct BotGoalPayload: Codable, Equatable, Sendable, Identifiable {
    let id: String
    let title: String
    let status: String
    let plan: [BotGoalStepPayload]
    let progress: [BotGoalProgressPayload]
    let chats: [String]
    let runs: [String]
    let updatedMS: Int64

    init(
        id: String,
        title: String = "",
        status: String = "",
        plan: [BotGoalStepPayload] = [],
        progress: [BotGoalProgressPayload] = [],
        chats: [String] = [],
        runs: [String] = [],
        updatedMS: Int64 = 0
    ) {
        self.id = id
        self.title = title
        self.status = status
        self.plan = plan
        self.progress = progress
        self.chats = chats
        self.runs = runs
        self.updatedMS = updatedMS
    }

    enum CodingKeys: String, CodingKey {
        case id, title, status, plan, progress, chats, runs
        case updatedMS = "updated_ms"
    }

    init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        id = try container.decodeIfPresent(String.self, forKey: .id) ?? ""
        title = try container.decodeIfPresent(String.self, forKey: .title) ?? ""
        status = try container.decodeIfPresent(String.self, forKey: .status) ?? ""
        plan = try container.decodeIfPresent([BotGoalStepPayload].self, forKey: .plan) ?? []
        progress = try container.decodeIfPresent([BotGoalProgressPayload].self, forKey: .progress) ?? []
        chats = try container.decodeIfPresent([String].self, forKey: .chats) ?? []
        runs = try container.decodeIfPresent([String].self, forKey: .runs) ?? []
        updatedMS = try container.decodeIfPresent(Int64.self, forKey: .updatedMS) ?? 0
    }

    var doneSteps: Int { plan.filter(\.done).count }
}

/// `bot.goals`' reply.
struct BotGoalsPayload: Codable, Equatable, Sendable {
    let projectID: String
    let goals: [BotGoalPayload]
    let truncated: Bool

    init(projectID: String = "", goals: [BotGoalPayload] = [], truncated: Bool = false) {
        self.projectID = projectID
        self.goals = goals
        self.truncated = truncated
    }

    enum CodingKeys: String, CodingKey {
        case goals, truncated
        case projectID = "project_id"
    }

    init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        projectID = try container.decodeIfPresent(String.self, forKey: .projectID) ?? ""
        goals = try container.decodeIfPresent([BotGoalPayload].self, forKey: .goals) ?? []
        truncated = try container.decodeIfPresent(Bool.self, forKey: .truncated) ?? false
    }
}

/// One curated memory. `core` mirrors 核心 (injected behavior memory) and
/// `fact` mirrors 事实 (retrieved data); a superseded entry stays visible with
/// `active` false.
struct BotMemoryEntryPayload: Codable, Equatable, Sendable, Identifiable {
    let id: String
    let scope: String
    let kind: String
    let body: String
    let tags: [String]
    let active: Bool
    let core: Bool
    let fact: Bool
    let updatedMS: Int64

    init(
        id: String,
        scope: String = "",
        kind: String = "",
        body: String = "",
        tags: [String] = [],
        active: Bool = true,
        core: Bool = false,
        fact: Bool = false,
        updatedMS: Int64 = 0
    ) {
        self.id = id
        self.scope = scope
        self.kind = kind
        self.body = body
        self.tags = tags
        self.active = active
        self.core = core
        self.fact = fact
        self.updatedMS = updatedMS
    }

    enum CodingKeys: String, CodingKey {
        case id, scope, kind, body, tags, active, core, fact
        case updatedMS = "updated_ms"
    }

    init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        id = try container.decodeIfPresent(String.self, forKey: .id) ?? ""
        scope = try container.decodeIfPresent(String.self, forKey: .scope) ?? ""
        kind = try container.decodeIfPresent(String.self, forKey: .kind) ?? ""
        body = try container.decodeIfPresent(String.self, forKey: .body) ?? ""
        tags = try container.decodeIfPresent([String].self, forKey: .tags) ?? []
        active = try container.decodeIfPresent(Bool.self, forKey: .active) ?? true
        core = try container.decodeIfPresent(Bool.self, forKey: .core) ?? false
        fact = try container.decodeIfPresent(Bool.self, forKey: .fact) ?? false
        updatedMS = try container.decodeIfPresent(Int64.self, forKey: .updatedMS) ?? 0
    }
}

/// One extracted candidate waiting for the person's approval. A candidate has no stored
/// id; the host names it by its position in the project's file.
struct BotMemoryPendingPayload: Codable, Equatable, Sendable, Identifiable {
    let id: String
    let scope: String
    let kind: String
    let body: String
    let createdMS: Int64

    init(
        id: String,
        scope: String = "",
        kind: String = "",
        body: String = "",
        createdMS: Int64 = 0
    ) {
        self.id = id
        self.scope = scope
        self.kind = kind
        self.body = body
        self.createdMS = createdMS
    }

    enum CodingKeys: String, CodingKey {
        case id, scope, kind, body
        case createdMS = "created_ms"
    }

    init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        id = try container.decodeIfPresent(String.self, forKey: .id) ?? ""
        scope = try container.decodeIfPresent(String.self, forKey: .scope) ?? ""
        kind = try container.decodeIfPresent(String.self, forKey: .kind) ?? ""
        body = try container.decodeIfPresent(String.self, forKey: .body) ?? ""
        createdMS = try container.decodeIfPresent(Int64.self, forKey: .createdMS) ?? 0
    }
}

/// One deletion record. `body` carries the reason the record was removed.
struct BotMemoryTombstonePayload: Codable, Equatable, Sendable, Identifiable {
    let id: String
    let body: String
    let deletedMS: Int64

    init(id: String, body: String = "", deletedMS: Int64 = 0) {
        self.id = id
        self.body = body
        self.deletedMS = deletedMS
    }

    enum CodingKeys: String, CodingKey {
        case id, body
        case deletedMS = "deleted_ms"
    }

    init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        id = try container.decodeIfPresent(String.self, forKey: .id) ?? ""
        body = try container.decodeIfPresent(String.self, forKey: .body) ?? ""
        deletedMS = try container.decodeIfPresent(Int64.self, forKey: .deletedMS) ?? 0
    }
}

/// `bot.memory`'s reply.
struct BotMemoryPayload: Codable, Equatable, Sendable {
    let projectID: String
    let entries: [BotMemoryEntryPayload]
    let goals: [BotGoalPayload]
    let pending: [BotMemoryPendingPayload]
    let tombstones: [BotMemoryTombstonePayload]
    let truncated: Bool

    init(
        projectID: String = "",
        entries: [BotMemoryEntryPayload] = [],
        goals: [BotGoalPayload] = [],
        pending: [BotMemoryPendingPayload] = [],
        tombstones: [BotMemoryTombstonePayload] = [],
        truncated: Bool = false
    ) {
        self.projectID = projectID
        self.entries = entries
        self.goals = goals
        self.pending = pending
        self.tombstones = tombstones
        self.truncated = truncated
    }

    enum CodingKeys: String, CodingKey {
        case entries, goals, pending, tombstones, truncated
        case projectID = "project_id"
    }

    init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        projectID = try container.decodeIfPresent(String.self, forKey: .projectID) ?? ""
        entries = try container.decodeIfPresent([BotMemoryEntryPayload].self, forKey: .entries) ?? []
        goals = try container.decodeIfPresent([BotGoalPayload].self, forKey: .goals) ?? []
        pending = try container.decodeIfPresent([BotMemoryPendingPayload].self, forKey: .pending) ?? []
        tombstones = try container.decodeIfPresent([BotMemoryTombstonePayload].self, forKey: .tombstones) ?? []
        truncated = try container.decodeIfPresent(Bool.self, forKey: .truncated) ?? false
    }

    var isEmpty: Bool {
        entries.isEmpty && goals.isEmpty && pending.isEmpty && tombstones.isEmpty
    }
}

/// `bot.rename`'s reply: the effective name after the host trimmed it. The
/// chat id echoes the request so the app updates exactly the row that was
/// renamed, even when the answer arrives after other chats events.
struct BotRenamePayload: Codable, Equatable, Sendable {
    let chatID: String
    let name: String

    init(chatID: String = "", name: String = "") {
        self.chatID = chatID
        self.name = name
    }

    enum CodingKeys: String, CodingKey {
        case name
        case chatID = "chat_id"
    }

    init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        chatID = try container.decodeIfPresent(String.self, forKey: .chatID) ?? ""
        name = try container.decodeIfPresent(String.self, forKey: .name) ?? ""
    }
}

struct PreviewOpenPayload: Codable, Equatable, Sendable {
    let url: String
    let host: String
    let port: Int
    let tailscale: Bool?
}

/// `bot.create`'s reply: the newly created project bot and its dedicated chat.
struct BotCreatePayload: Codable, Equatable, Sendable {
    let botID: String
    let projectID: String
    let chatID: String
    let name: String

    init(botID: String = "", projectID: String = "", chatID: String = "", name: String = "") {
        self.botID = botID
        self.projectID = projectID
        self.chatID = chatID
        self.name = name
    }

    enum CodingKeys: String, CodingKey {
        case botID = "bot_id"
        case projectID = "project_id"
        case chatID = "chat_id"
        case name
    }
}

struct ScheduleTaskPayload: Codable, Equatable, Identifiable, Sendable {
    var id: String
    var projectID: String
    var title: String
    var message: String
    var expression: String
    var zone: String
    var enabled: Bool
    var bypassPermissions: Bool
    var next: String?

    init(
        id: String = "",
        projectID: String = "",
        title: String = "",
        message: String = "",
        expression: String = "",
        zone: String = "",
        enabled: Bool = true,
        bypassPermissions: Bool = false,
        next: String? = nil
    ) {
        self.id = id
        self.projectID = projectID
        self.title = title
        self.message = message
        self.expression = expression
        self.zone = zone
        self.enabled = enabled
        self.bypassPermissions = bypassPermissions
        self.next = next
    }

    enum CodingKeys: String, CodingKey {
        case id
        case projectID = "project_id"
        case title
        case message
        case expression
        case zone
        case enabled
        case bypassPermissions = "bypass_permissions"
        case next
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        id = try c.decodeIfPresent(String.self, forKey: .id) ?? ""
        projectID = try c.decodeIfPresent(String.self, forKey: .projectID) ?? ""
        title = try c.decodeIfPresent(String.self, forKey: .title) ?? ""
        message = try c.decodeIfPresent(String.self, forKey: .message) ?? ""
        expression = try c.decodeIfPresent(String.self, forKey: .expression) ?? ""
        zone = try c.decodeIfPresent(String.self, forKey: .zone) ?? ""
        enabled = try c.decodeIfPresent(Bool.self, forKey: .enabled) ?? false
        bypassPermissions = try c.decodeIfPresent(Bool.self, forKey: .bypassPermissions) ?? false
        next = try c.decodeIfPresent(String.self, forKey: .next)
    }
}

struct ScheduleDraftPayload: Codable, Equatable, Sendable {
    let title: String
    let expression: String
    let message: String

    init(title: String = "", expression: String = "", message: String = "") {
        self.title = title
        self.expression = expression
        self.message = message
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        title = try c.decodeIfPresent(String.self, forKey: .title) ?? ""
        expression = try c.decodeIfPresent(String.self, forKey: .expression) ?? ""
        message = try c.decodeIfPresent(String.self, forKey: .message) ?? ""
    }
}

struct ScheduleResponsePayload: Codable, Equatable, Sendable {
    let tasks: [ScheduleTaskPayload]
    let draft: ScheduleDraftPayload?
    let times: [String]

    init(tasks: [ScheduleTaskPayload] = [], draft: ScheduleDraftPayload? = nil, times: [String] = []) {
        self.tasks = tasks
        self.draft = draft
        self.times = times
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        tasks = try c.decodeIfPresent([ScheduleTaskPayload].self, forKey: .tasks) ?? []
        draft = try c.decodeIfPresent(ScheduleDraftPayload.self, forKey: .draft)
        times = try c.decodeIfPresent([String].self, forKey: .times) ?? []
    }
}
