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
        images: [ChatImageRefPayload]? = nil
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
    }

    enum CodingKeys: String, CodingKey {
        case id, kind, text, images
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

// MARK: - Git (remote protocol)

/// One porcelain v1 status row. `orig` is the previous path of a rename or
/// copy and is omitted otherwise.
struct GitEntryPayload: Codable, Equatable, Sendable {
    let x: String
    let y: String
    let path: String
    let orig: String?

    init(x: String = " ", y: String = " ", path: String, orig: String? = nil) {
        self.x = x
        self.y = y
        self.path = path
        self.orig = orig
    }

    init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        x = try container.decodeIfPresent(String.self, forKey: .x) ?? " "
        y = try container.decodeIfPresent(String.self, forKey: .y) ?? " "
        path = try container.decodeIfPresent(String.self, forKey: .path) ?? ""
        orig = try container.decodeIfPresent(String.self, forKey: .orig)
    }

    enum CodingKeys: String, CodingKey {
        case x, y, path, orig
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

// MARK: - Response results

/// One picture a phone attaches to `chat.send`. The Go server decodes `data`
/// as standard base64 and re-serves the bytes through `chat.image`.
struct ChatImageUpload: Codable, Equatable, Sendable {
    let name: String
    let mediaType: String
    let data: Data

    init(name: String = "", mediaType: String, data: Data) {
        self.name = name
        self.mediaType = mediaType
        self.data = data
    }

    enum CodingKeys: String, CodingKey {
        case name, data
        case mediaType = "media_type"
    }
}

/// One picture's bytes. The server caps `data` at 600 KiB; `width` and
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
