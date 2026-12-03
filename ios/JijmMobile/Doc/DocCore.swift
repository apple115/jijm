import Foundation

/// Errors thrown by the shared document core.
enum DocError: Error, LocalizedError {
    case unsupportedVersion(Int)
    case invalidOperation(String)
    case wrongDocument(String)
    case unsupportedOperation(String)

    var errorDescription: String? {
        switch self {
        case .unsupportedVersion(let version):
            return "doc: unsupported op version \(version)"
        case .invalidOperation(let message):
            return "doc: \(message)"
        case .wrongDocument(let name):
            return "doc: op names document \(name)"
        case .unsupportedOperation(let type):
            return "doc: unsupported op \(type)"
        }
    }
}

/// A hybrid logical clock. Ordering is (ms, counter).
struct HLC: Codable, Equatable {
    var ms: Int64
    var counter: UInt32

    init(ms: Int64, counter: UInt32) {
        self.ms = ms
        self.counter = counter
    }

    func compare(_ other: HLC) -> Int {
        if ms < other.ms { return -1 }
        if ms > other.ms { return 1 }
        if counter < other.counter { return -1 }
        if counter > other.counter { return 1 }
        return 0
    }
}

/// The LWW version of one field. Device breaks an HLC tie.
struct Stamp: Codable, Equatable {
    var hlc: HLC
    var device: String

    func after(_ other: Stamp) -> Bool {
        let comparison = hlc.compare(other.hlc)
        if comparison != 0 { return comparison > 0 }
        return device > other.device
    }
}

/// The highest contiguous sequence applied for each device in one document.
typealias VV = [String: UInt64]

extension VV {
    func covers(_ other: VV) -> Bool {
        for (device, seq) in other where self[device, default: 0] < seq {
            return false
        }
        return true
    }
}

/// The type-specific part of an op. Fields are optional because the same
/// shape carries workspace, item, text, blob and exec operations.
struct Payload: Codable {
    var id: String? = nil
    var itemId: String? = nil
    var hostId: String? = nil
    var name: String? = nil
    var path: String? = nil
    var createdAt: Int64? = nil
    var title: String? = nil
    var projectId: String? = nil
    var model: String? = nil
    var effort: String? = nil
    var mode: String? = nil
    var updatedAt: Int64? = nil
    var archivedAt: Int64? = nil
    var sessionId: String? = nil
    var autoTitle: Bool? = nil
    var layerfsProject: String? = nil
    var role: String? = nil
    var botId: String? = nil
    var kind: String? = nil
    var command: String? = nil
    var hostCommands: [String: String]? = nil
    var author: String? = nil
    var hlc: HLC? = nil
    var createdMs: Int64? = nil
    var device: String? = nil
    var seq: UInt64? = nil
    var text: String? = nil
    var field: String? = nil
    var value: JSONValue? = nil
    var blobId: String? = nil
    var mediaType: String? = nil
    var w: Int? = nil
    var h: Int? = nil
    var state: String? = nil
    var attempt: Int? = nil
    var error: String? = nil
    var lastSeenMs: Int64? = nil

    enum CodingKeys: String, CodingKey {
        case id
        case itemId
        case hostId
        case name
        case path
        case createdAt
        case title
        case projectId
        case model
        case effort
        case mode
        case updatedAt
        case archivedAt
        case sessionId
        case autoTitle
        case layerfsProject
        case role
        case botId
        case kind
        case author
        case hlc
        case createdMs
        case device
        case seq
        case text
        case field
        case value
        case blobId
        case mediaType
        case w
        case h
        case state
        case attempt
        case error
        case lastSeenMs
    }

}

extension Payload {
    init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        id = try container.decodeIfPresent(String.self, forKey: .id)
        itemId = try container.decodeIfPresent(String.self, forKey: .itemId)
        hostId = try container.decodeIfPresent(String.self, forKey: .hostId)
        name = try container.decodeIfPresent(String.self, forKey: .name)
        path = try container.decodeIfPresent(String.self, forKey: .path)
        createdAt = try container.decodeIfPresent(Int64.self, forKey: .createdAt)
        title = try container.decodeIfPresent(String.self, forKey: .title)
        projectId = try container.decodeIfPresent(String.self, forKey: .projectId)
        model = try container.decodeIfPresent(String.self, forKey: .model)
        effort = try container.decodeIfPresent(String.self, forKey: .effort)
        mode = try container.decodeIfPresent(String.self, forKey: .mode)
        updatedAt = try container.decodeIfPresent(Int64.self, forKey: .updatedAt)
        archivedAt = try container.decodeIfPresent(Int64.self, forKey: .archivedAt)
        sessionId = try container.decodeIfPresent(String.self, forKey: .sessionId)
        autoTitle = try container.decodeIfPresent(Bool.self, forKey: .autoTitle)
        role = try container.decodeIfPresent(String.self, forKey: .role)
        botId = try container.decodeIfPresent(String.self, forKey: .botId)
        kind = try container.decodeIfPresent(String.self, forKey: .kind)
        author = try container.decodeIfPresent(String.self, forKey: .author)
        hlc = try container.decodeIfPresent(HLC.self, forKey: .hlc)
        createdMs = try container.decodeIfPresent(Int64.self, forKey: .createdMs)
        device = try container.decodeIfPresent(String.self, forKey: .device)
        seq = try container.decodeIfPresent(UInt64.self, forKey: .seq)
        text = try container.decodeIfPresent(String.self, forKey: .text)
        field = try container.decodeIfPresent(String.self, forKey: .field)
        if container.contains(.value) {
            value = try container.decode(JSONValue.self, forKey: .value)
        } else {
            value = nil
        }
        blobId = try container.decodeIfPresent(String.self, forKey: .blobId)
        mediaType = try container.decodeIfPresent(String.self, forKey: .mediaType)
        w = try container.decodeIfPresent(Int.self, forKey: .w)
        h = try container.decodeIfPresent(Int.self, forKey: .h)
        state = try container.decodeIfPresent(String.self, forKey: .state)
        attempt = try container.decodeIfPresent(Int.self, forKey: .attempt)
        error = try container.decodeIfPresent(String.self, forKey: .error)
        lastSeenMs = try container.decodeIfPresent(Int64.self, forKey: .lastSeenMs)
    }
}

/// One document operation.
struct Op: Codable {
    var v: Int
    var doc: String
    var device: String
    var seq: UInt64
    var hlc: HLC
    var type: String
    var payload: Payload

    func validate() throws {
        guard v == 1 else { throw DocError.unsupportedVersion(v) }
        guard !doc.isEmpty, !device.isEmpty, seq > 0 else {
            throw DocError.invalidOperation("op missing doc, device or sequence")
        }
    }
}

/// One project row. The map key in `WorkspaceDoc.projects` is its id.
struct Project: Codable {
    var name: String = ""
    var hostId: String = ""
    var path: String = ""
    var createdAt: Int64 = 0
    var deleted: Bool = false
    var fields: [String: Stamp]? = nil
}

/// One chat row in the workspace document.
struct ChatMeta: Codable {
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
    /// Written once by the host at creation; a row from before the field
    /// exists decodes as false. This device only carries it so a snapshot
    /// re-encode cannot drop the host's eligibility flag.
    var autoTitle: Bool = false
    var layerfsProject: String? = nil
    /// "bot" marks a project bot conversation. The host writes it into the
    /// shared workspace; carrying it here lets a relaunch keep the row out
    /// of the ordinary list before the first live chats event. A missing
    /// key stays nil and encodes as absent, matching the host's omitempty.
    var role: String? = nil
    var botId: String? = nil
    var deleted: Bool = false
    var fields: [String: Stamp]? = nil

    enum CodingKeys: String, CodingKey {
        case title
        case projectId
        case hostId
        case model
        case effort
        case mode
        case sessionId
        case createdAt
        case updatedAt
        case archivedAt
        case autoTitle
        case layerfsProject
        case role
        case botId
        case deleted
        case fields
    }
}

extension ChatMeta {
    /// A snapshot written before auto_title existed has no such key; it must
    /// still load, and the missing field means the chat is ineligible.
    /// Every other key stays required, as the synthesized decoder had it.
    init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        title = try container.decode(String.self, forKey: .title)
        projectId = try container.decode(String.self, forKey: .projectId)
        hostId = try container.decode(String.self, forKey: .hostId)
        model = try container.decode(String.self, forKey: .model)
        effort = try container.decode(String.self, forKey: .effort)
        mode = try container.decode(String.self, forKey: .mode)
        sessionId = try container.decode(String.self, forKey: .sessionId)
        createdAt = try container.decode(Int64.self, forKey: .createdAt)
        updatedAt = try container.decode(Int64.self, forKey: .updatedAt)
        archivedAt = try container.decodeIfPresent(Int64.self, forKey: .archivedAt)
        autoTitle = try container.decodeIfPresent(Bool.self, forKey: .autoTitle) ?? false
        layerfsProject = try container.decodeIfPresent(String.self, forKey: .layerfsProject)
        role = try container.decodeIfPresent(String.self, forKey: .role)
        botId = try container.decodeIfPresent(String.self, forKey: .botId)
        deleted = try container.decode(Bool.self, forKey: .deleted)
        fields = try container.decodeIfPresent([String: Stamp].self, forKey: .fields)
    }
}

/// One executor in the workspace host list.
struct Host: Codable {
    var name: String = ""
    var kind: String = ""
    var lastSeenMs: Int64 = 0
    var fields: [String: Stamp]? = nil
}

struct TerminalPresetDoc: Codable, Equatable {
    var name: String = ""
    var command: String = ""
    var hostCommands: [String: String]? = nil
    var createdAt: Int64 = 0
    var deleted: Bool = false
    var fields: [String: Stamp]? = nil
}

/// The small document shared by every paired device.
struct WorkspaceDoc: Codable {
    var schema: Int
    var workspaceId: String
    var createdAt: Int64
    var projects: [String: Project]
    var chats: [String: ChatMeta]
    var hosts: [String: Host]
    var terminalPresets: [String: TerminalPresetDoc]? = nil
    var vv: VV
    private var pending: [String: [UInt64: Op]] = [:]

    enum CodingKeys: String, CodingKey {
        case schema
        case workspaceId
        case createdAt
        case projects
        case chats
        case hosts
        case terminalPresets
        case vv
    }

    init(workspaceId: String, createdAt: Int64) {
        self.schema = 1
        self.workspaceId = workspaceId
        self.createdAt = createdAt
        self.projects = [:]
        self.chats = [:]
        self.hosts = [:]
        self.vv = [:]
    }

    /// The materialized state without the pending out-of-order buffer.
    func snapshot() -> WorkspaceDoc {
        var copy = self
        copy.pending = [:]
        return copy
    }

    /// Buffered out-of-order ops in deterministic (device, seq) order.
    func pendingOps() -> [Op] {
        pending.values.flatMap { $0.values }.sorted {
            if $0.device != $1.device { return $0.device < $1.device }
            return $0.seq < $1.seq
        }
    }

    mutating func apply(_ op: Op) throws {
        try op.validate()
        guard op.doc == "workspace" else { throw DocError.wrongDocument(op.doc) }
        try applySequenced(op)
    }

    private mutating func applySequenced(_ op: Op) throws {
        let current = vv[op.device, default: 0]
        if op.seq <= current { return }
        if op.seq > current + 1 {
            var bySeq = pending[op.device] ?? [:]
            bySeq[op.seq] = op
            pending[op.device] = bySeq
            return
        }
        try applyOne(op)
        vv[op.device] = op.seq
        while let next = pending[op.device]?.removeValue(forKey: vv[op.device, default: 0] + 1) {
            try applyOne(next)
            vv[op.device] = next.seq
        }
    }

    private mutating func applyOne(_ op: Op) throws {
        let payload = op.payload
        switch op.type {
        case "project.upsert":
            guard let id = payload.id, !id.isEmpty else {
                throw DocError.invalidOperation("project.upsert payload missing id")
            }
            applyProjectUpsert(id: id, op: op, payload: payload)
        case "project.delete":
            guard let id = payload.id, !id.isEmpty else {
                throw DocError.invalidOperation("project.delete payload missing id")
            }
            applyProjectDelete(id: id, op: op)
        case "chat.upsert":
            guard let id = payload.id, !id.isEmpty else {
                throw DocError.invalidOperation("chat.upsert payload missing id")
            }
            applyChatUpsert(id: id, op: op, payload: payload)
        case "chat.delete":
            guard let id = payload.id, !id.isEmpty else {
                throw DocError.invalidOperation("chat.delete payload missing id")
            }
            applyChatDelete(id: id, op: op)
        case "chat.session":
            guard let id = payload.id, !id.isEmpty, let sessionId = payload.sessionId else {
                throw DocError.invalidOperation("chat.session payload missing id or session_id")
            }
            applyChatSession(id: id, op: op, sessionId: sessionId)
        case "host.upsert":
            guard let id = payload.id, !id.isEmpty else {
                throw DocError.invalidOperation("host.upsert payload missing id")
            }
            applyHostUpsert(id: id, op: op, payload: payload)
        case "terminal_preset.upsert":
            guard let id = payload.id, !id.isEmpty else {
                throw DocError.invalidOperation("terminal_preset.upsert payload missing id")
            }
            applyTerminalPresetUpsert(id: id, op: op, payload: payload)
        case "terminal_preset.delete":
            guard let id = payload.id, !id.isEmpty else {
                throw DocError.invalidOperation("terminal_preset.delete payload missing id")
            }
            applyTerminalPresetDelete(id: id, op: op)
        default:
            throw DocError.unsupportedOperation(op.type)
        }
    }

    private mutating func applyTerminalPresetUpsert(id: String, op: Op, payload: Payload) {
        var presets = terminalPresets ?? [:]
        var preset = presets[id] ?? TerminalPresetDoc()
        guard !preset.deleted else { return }
        var fields = preset.fields ?? [:]
        let stamp = Stamp(hlc: op.hlc, device: op.device)
        if let name = payload.name, setField(&fields, "name", stamp) {
            preset.name = name
        }
        if let command = payload.command, setField(&fields, "command", stamp) {
            preset.command = command
        }
        if let hostCommands = payload.hostCommands, setField(&fields, "host_commands", stamp) {
            preset.hostCommands = hostCommands
        }
        if preset.createdAt == 0, let createdAt = payload.createdAt {
            preset.createdAt = createdAt
            fields["created_at"] = stamp
        }
        if !fields.isEmpty {
            preset.fields = fields
        }
        presets[id] = preset
        terminalPresets = presets
    }

    private mutating func applyTerminalPresetDelete(id: String, op: Op) {
        var presets = terminalPresets ?? [:]
        var preset = presets[id] ?? TerminalPresetDoc()
        guard !preset.deleted else { return }
        preset.deleted = true
        var fields = preset.fields ?? [:]
        fields["deleted"] = Stamp(hlc: op.hlc, device: op.device)
        preset.fields = fields
        presets[id] = preset
        terminalPresets = presets
    }

    private mutating func applyProjectUpsert(id: String, op: Op, payload: Payload) {
        var project = projects[id] ?? Project()
        guard !project.deleted else { return }
        var fields = project.fields ?? [:]
        let stamp = Stamp(hlc: op.hlc, device: op.device)
        // host_id is an ordinary last-writer-wins field: a reinstalled host
        // mints a new id, and an explicit rebind must reach every replica. An
        // empty value is a real write too (the legacy local binding).
        if let hostId = payload.hostId, setField(&fields, "host_id", stamp) {
            project.hostId = hostId
        }
        if let name = payload.name, setField(&fields, "name", stamp) {
            project.name = name
        }
        if let path = payload.path, setField(&fields, "path", stamp) {
            project.path = path
        }
        if project.createdAt == 0, let createdAt = payload.createdAt {
            project.createdAt = createdAt
            fields["created_at"] = stamp
        }
        if !fields.isEmpty {
            project.fields = fields
        }
        projects[id] = project
    }

    private mutating func applyProjectDelete(id: String, op: Op) {
        var project = projects[id] ?? Project()
        guard !project.deleted else { return }
        project.deleted = true
        var fields = project.fields ?? [:]
        fields["deleted"] = Stamp(hlc: op.hlc, device: op.device)
        project.fields = fields
        projects[id] = project
    }

    private mutating func applyChatUpsert(id: String, op: Op, payload: Payload) {
        var chat = chats[id] ?? ChatMeta()
        guard !chat.deleted else { return }
        var fields = chat.fields ?? [:]
        let stamp = Stamp(hlc: op.hlc, device: op.device)
        // See applyProjectUpsert: the binding follows the newest write.
        if let hostId = payload.hostId, setField(&fields, "host_id", stamp) {
            chat.hostId = hostId
        }
        if let title = payload.title, setField(&fields, "title", stamp) {
            chat.title = title
        }
        if let projectId = payload.projectId, setField(&fields, "project_id", stamp) {
            chat.projectId = projectId
        }
        if let model = payload.model, setField(&fields, "model", stamp) {
            chat.model = model
        }
        if let effort = payload.effort, setField(&fields, "effort", stamp) {
            chat.effort = effort
        }
        if let mode = payload.mode, setField(&fields, "mode", stamp) {
            chat.mode = mode
        }
        if chat.createdAt == 0, let createdAt = payload.createdAt {
            chat.createdAt = createdAt
            fields["created_at"] = stamp
        }
        if let updatedAt = payload.updatedAt, setField(&fields, "updated_at", stamp) {
            chat.updatedAt = updatedAt
        }
        if let archivedAt = payload.archivedAt, setField(&fields, "archived_at", stamp) {
            chat.archivedAt = archivedAt
        }
        if let layerfsProject = payload.layerfsProject, setField(&fields, "layerfs_project", stamp) {
            chat.layerfsProject = layerfsProject
        }
        if let autoTitle = payload.autoTitle, setField(&fields, "auto_title", stamp) {
            chat.autoTitle = autoTitle
        }
        if let role = payload.role, setField(&fields, "role", stamp) {
            chat.role = role
        }
        if let botId = payload.botId, setField(&fields, "bot_id", stamp) {
            chat.botId = botId
        }
        if !fields.isEmpty {
            chat.fields = fields
        }
        chats[id] = chat
    }

    private mutating func applyChatDelete(id: String, op: Op) {
        var chat = chats[id] ?? ChatMeta()
        guard !chat.deleted else { return }
        chat.deleted = true
        var fields = chat.fields ?? [:]
        fields["deleted"] = Stamp(hlc: op.hlc, device: op.device)
        chat.fields = fields
        chats[id] = chat
    }

    private mutating func applyChatSession(id: String, op: Op, sessionId: String) {
        var chat = chats[id] ?? ChatMeta()
        guard !chat.deleted else { return }
        var fields = chat.fields ?? [:]
        let stamp = Stamp(hlc: op.hlc, device: op.device)
        if setField(&fields, "session_id", stamp) {
            chat.sessionId = sessionId
        }
        chat.fields = fields
        chats[id] = chat
    }

    private mutating func applyHostUpsert(id: String, op: Op, payload: Payload) {
        var host = hosts[id] ?? Host()
        var fields = host.fields ?? [:]
        let stamp = Stamp(hlc: op.hlc, device: op.device)
        if let name = payload.name, setField(&fields, "name", stamp) {
            host.name = name
        }
        if let kind = payload.kind, setField(&fields, "kind", stamp) {
            host.kind = kind
        }
        if let lastSeenMs = payload.lastSeenMs, setField(&fields, "last_seen_ms", stamp) {
            host.lastSeenMs = lastSeenMs
        }
        if !fields.isEmpty {
            host.fields = fields
        }
        hosts[id] = host
    }
}

/// One append-only piece of an item's text.
struct TextChunk: Codable, Equatable {
    var device: String
    var seq: UInt64
    var hlc: HLC
    var text: String
}

/// One LWW item field.
struct Field: Codable {
    var value: JSONValue
    var stamp: Stamp
}

/// One attachment reference.
struct BlobRef: Codable, Equatable {
    var blobId: String
    var name: String? = nil
    var mediaType: String? = nil
    var w: Int? = nil
    var h: Int? = nil
}

/// The host-owned execution state of one item.
struct Exec: Codable, Equatable {
    var state: String
    var hostId: String? = nil
    var attempt: Int? = nil
    var error: String? = nil
    var stamp: Stamp
}

/// One transcript row. The map key in `ChatDoc.items` is its id.
struct Item: Codable {
    var kind: String = ""
    var author: String = ""
    var hlc: HLC = HLC(ms: 0, counter: 0)
    var createdMs: Int64 = 0
    var text: [TextChunk]? = nil
    var fields: [String: Field]? = nil
    var blobs: [BlobRef]? = nil
    var exec: Exec? = nil

    /// Text chunks sorted by (HLC, device, seq).
    func materializedText() -> String {
        (text ?? []).sorted { left, right in
            let comparison = left.hlc.compare(right.hlc)
            if comparison != 0 { return comparison < 0 }
            if left.device != right.device { return left.device < right.device }
            return left.seq < right.seq
        }.map(\.text).joined()
    }
}

/// One chat's document.
struct ChatDoc: Codable {
    var schema: Int
    var chatId: String
    var vv: VV
    var items: [String: Item]
    private var pending: [String: [UInt64: Op]] = [:]

    enum CodingKeys: String, CodingKey {
        case schema
        case chatId
        case vv
        case items
    }

    init(chatId: String) {
        self.schema = 1
        self.chatId = chatId
        self.vv = [:]
        self.items = [:]
    }

    /// The materialized state without the pending out-of-order buffer.
    func snapshot() -> ChatDoc {
        var copy = self
        copy.pending = [:]
        return copy
    }

    /// Buffered out-of-order ops in deterministic (device, seq) order.
    func pendingOps() -> [Op] {
        pending.values.flatMap { $0.values }.sorted {
            if $0.device != $1.device { return $0.device < $1.device }
            return $0.seq < $1.seq
        }
    }

    mutating func apply(_ op: Op) throws {
        try op.validate()
        guard op.doc == "chat-\(chatId)" else { throw DocError.wrongDocument(op.doc) }
        try applySequenced(op)
    }

    private mutating func applySequenced(_ op: Op) throws {
        let current = vv[op.device, default: 0]
        if op.seq <= current { return }
        if op.seq > current + 1 {
            var bySeq = pending[op.device] ?? [:]
            bySeq[op.seq] = op
            pending[op.device] = bySeq
            return
        }
        try applyOne(op)
        vv[op.device] = op.seq
        while let next = pending[op.device]?.removeValue(forKey: vv[op.device, default: 0] + 1) {
            try applyOne(next)
            vv[op.device] = next.seq
        }
    }

    private mutating func applyOne(_ op: Op) throws {
        let payload = op.payload
        switch op.type {
        case "item.add":
            guard let id = payload.id, !id.isEmpty else {
                throw DocError.invalidOperation("item.add payload missing id")
            }
            applyItemAdd(id: id, op: op, payload: payload)
        case "item.text":
            guard let id = payload.id, !id.isEmpty, let text = payload.text else {
                throw DocError.invalidOperation("item.text payload missing id or text")
            }
            applyItemText(id: id, op: op, payload: payload, text: text)
        case "item.field":
            guard let id = payload.id, !id.isEmpty,
                  let field = payload.field,
                  let value = payload.value else {
                throw DocError.invalidOperation("item.field payload missing id, field or value")
            }
            applyItemField(id: id, op: op, field: field, value: value, payload: payload)
        case "item.blob":
            guard let id = payload.id, !id.isEmpty,
                  let blobId = payload.blobId, !blobId.isEmpty else {
                throw DocError.invalidOperation("item.blob payload missing id or blob_id")
            }
            applyItemBlob(id: id, payload: payload, blobId: blobId)
        case "item.exec":
            guard let itemId = payload.itemId, !itemId.isEmpty, let state = payload.state else {
                throw DocError.invalidOperation("item.exec payload missing item_id or state")
            }
            applyItemExec(id: itemId, op: op, payload: payload, state: state)
        case "item.retry":
            guard let itemId = payload.itemId, !itemId.isEmpty, let attempt = payload.attempt else {
                throw DocError.invalidOperation("item.retry payload missing item_id or attempt")
            }
            applyItemRetry(id: itemId, op: op, attempt: attempt)
        default:
            throw DocError.unsupportedOperation(op.type)
        }
    }

    private mutating func applyItemAdd(id: String, op: Op, payload: Payload) {
        var item = items[id] ?? Item()
        if let kind = payload.kind, item.kind.isEmpty {
            item.kind = kind
        }
        if let author = payload.author, item.author.isEmpty {
            item.author = author
        }
        if item.hlc == HLC(ms: 0, counter: 0) {
            item.hlc = op.hlc
        }
        if item.createdMs == 0, let createdMs = payload.createdMs {
            item.createdMs = createdMs
        }
        items[id] = item
    }

    private mutating func applyItemText(id: String, op: Op, payload: Payload, text: String) {
        var item = items[id] ?? Item()
        var device = op.device
        if let payloadDevice = payload.device, !payloadDevice.isEmpty {
            device = payloadDevice
        }
        let seq = payload.seq ?? op.seq
        let hlc = payload.hlc ?? op.hlc
        if let chunks = item.text, chunks.contains(where: { $0.device == device && $0.seq == seq }) {
            return
        }
        var chunks = item.text ?? []
        chunks.append(TextChunk(device: device, seq: seq, hlc: hlc, text: text))
        item.text = chunks
        items[id] = item
    }

    private mutating func applyItemField(
        id: String, op: Op, field: String, value: JSONValue, payload: Payload
    ) {
        var item = items[id] ?? Item()
        var fields = item.fields ?? [:]
        let stamp = Stamp(hlc: payload.hlc ?? op.hlc, device: op.device)
        if let current = fields[field], !stamp.after(current.stamp) {
            return
        }
        fields[field] = Field(value: value, stamp: stamp)
        item.fields = fields
        items[id] = item
    }

    private mutating func applyItemBlob(id: String, payload: Payload, blobId: String) {
        var item = items[id] ?? Item()
        if let blobs = item.blobs, blobs.contains(where: { $0.blobId == blobId }) {
            return
        }
        var blobs = item.blobs ?? []
        blobs.append(BlobRef(
            blobId: blobId,
            name: payload.name.flatMap { $0.isEmpty ? nil : $0 },
            mediaType: payload.mediaType.flatMap { $0.isEmpty ? nil : $0 },
            w: payload.w.flatMap { $0 == 0 ? nil : $0 },
            h: payload.h.flatMap { $0 == 0 ? nil : $0 }
        ))
        item.blobs = blobs
        items[id] = item
    }

    private mutating func applyItemExec(id: String, op: Op, payload: Payload, state: String) {
        var item = items[id] ?? Item()
        let stamp = Stamp(hlc: op.hlc, device: op.device)
        if let current = item.exec, !stamp.after(current.stamp) {
            return
        }
        item.exec = Exec(
            state: state,
            hostId: payload.hostId.flatMap { $0.isEmpty ? nil : $0 },
            attempt: payload.attempt.flatMap { $0 == 0 ? nil : $0 },
            error: payload.error.flatMap { $0.isEmpty ? nil : $0 },
            stamp: stamp
        )
        items[id] = item
    }

    private mutating func applyItemRetry(id: String, op: Op, attempt: Int) {
        var item = items[id] ?? Item()
        let stamp = Stamp(hlc: op.hlc, device: op.device)
        if let current = item.exec, !stamp.after(current.stamp) {
            return
        }
        item.exec = Exec(
            state: "queued",
            hostId: item.exec?.hostId,
            attempt: attempt == 0 ? nil : attempt,
            error: item.exec?.error,
            stamp: stamp
        )
        items[id] = item
    }
}

/// Applies an LWW field update and reports whether it won.
@discardableResult
private func setField(_ fields: inout [String: Stamp], _ name: String, _ stamp: Stamp) -> Bool {
    if let current = fields[name], !stamp.after(current) {
        return false
    }
    fields[name] = stamp
    return true
}
