import SwiftUI

// MARK: - Chats

enum ChatStatus: String, Hashable {
    case running
    case done
    case blocked
    case idle
}

enum DayGroup: String, CaseIterable, Hashable {
    case today = "今天"
    case yesterday = "昨天"
    case earlier = "更早"
}

/// Data-driven project filter (spec §10.3). `project` is the server's project
/// id; nil means “全部”.
struct ChatFilter: Identifiable, Hashable {
    enum Kind: Hashable {
        case projects
        case bots
    }

    static let bots = ChatFilter(id: "bots", label: "Bot", project: nil, kind: .bots)
    /// Matches every non-bot chat across projects.
    static let allChats = ChatFilter(id: "all", label: "全部", project: nil)

    let id: String
    let label: String
    let project: String?
    let kind: Kind

    init(id: String, label: String, project: String?, kind: Kind = .projects) {
        self.id = id
        self.label = label
        self.project = project
        self.kind = kind
    }

    var accessibilityID: String { "chats.filter.\(id)" }
}

struct ChatSummary: Identifiable, Hashable {
    let id: String
    var title: String
    var project: String
    var time: String
    var preview: String
    var status: ChatStatus
    /// The host's own-turn flag, nil on a host that predates it.
    var turnRunning: Bool? = nil
    var day: DayGroup
    var needsApproval: Bool
    /// A pending permission row that asks questions. It also sets
    /// `needsApproval`; this flag only changes the wording to “需要你回答”.
    var needsAnswer: Bool = false
    var replyAttention: ChatReplyAttention? = nil
    /// Host-owned unread flag: turns true when a turn finishes and clears
    /// across all devices on the first explicit read interaction.
    var unread: Bool = false
    /// The host reclaimed this chat's engine while it sat idle: the process
    /// is gone and the next message starts it again. Older hosts omit the
    /// field, which reads as a warm engine.
    var hibernated: Bool = false
    var runID: String?
    var projectID: String = ""
    /// The host's role for the chat: user, bot or work. Empty reads as an
    /// ordinary user chat, exactly as an unstored role does on the desktop.
    var role: String = ""
    /// The project bot a bot or work chat belongs to; empty when none does.
    var botID: String = ""
    /// The bot chat a work chat was opened from; empty when none.
    var parentChat: String = ""
    var updatedMS: Int64 = 0
    var archivedAt: Int64 = 0
    /// The host this chat is bound to, empty for a phone-local placeholder.
    var hostID: String = ""
    /// The host's display name; empty when the row has no remote host.
    var hostName: String = ""
    /// Whether the bound host is connected now. A row whose host is offline
    /// reads as “waiting for host” instead of a live status.
    var hostOnline: Bool = true
}

extension ChatSummary {
    var attentionLabel: String? {
        if needsAnswer { return "待回复" }
        if needsApproval { return "待确认" }
        if status == .blocked { return "待处理" }
        switch replyAttention?.kind {
        case "review": return "待验收"
        case "blocked": return "待处理"
        default: return nil
        }
    }

    var projectKey: String {
        let key = projectID.isEmpty ? project : projectID
        return key.isEmpty ? "local" : key
    }

    /// The row's second line. A chat with no text yet keeps the line with a
    /// placeholder, so the two-line rhythm never collapses.
    var rowPreviewText: String {
        preview.isEmpty ? "还没有消息" : preview
    }
}

struct RecentOperation: Identifiable, Hashable {
    let id: String
    let projectID: String
    let text: String
    let detail: String
    let date: Date
}

// MARK: - Runs

enum RunStatus: String, CaseIterable, Hashable {
    case running
    case awaitingApproval
    case completed
    case unknown

    var label: String {
        switch self {
        case .running: return "运行中"
        case .awaitingApproval: return "待审批"
        case .completed: return "已完成"
        case .unknown: return "未知"
        }
    }
}

enum TerminalLineKind: Hashable {
    case plain
    case dim
    case prompt
    case bullet
    case ok
    case warn
}

struct TerminalLine: Hashable {
    let text: String
    let kind: TerminalLineKind

    init(_ text: String, _ kind: TerminalLineKind = .plain) {
        self.text = text
        self.kind = kind
    }
}

struct ChangedFile: Identifiable, Hashable {
    let id: String
    let path: String
    let additions: Int
    let deletions: Int
}

struct Run: Identifiable, Hashable {
    let id: String // terminal id, e.g. "t7"
    /// The host that owns this run. Terminal ids are numbered per host, so
    /// `id` alone is not unique across hosts; every run-scoped call routes by
    /// this host.
    var hostID: String = ""
    var name: String
    var project: String
    var projectID: String = ""
    var branch: String
    var machine: String
    /// Working directory reported by the run snapshot, when the desktop
    /// carries it. Approval cards show it so the command has its context.
    var cwd: String = ""
    var status: RunStatus
    var subtitle: String
    var elapsed: String
    var output: [TerminalLine]
    var changedFiles: [ChangedFile]
    var browserURL: URL?
    var terminalText: String = ""
    var createdMS: Int64 = 0

    var terminalID: String { id }
    /// Unique across hosts.
    var key: String { hostID.isEmpty ? id : hostID + "\u{1F}" + id }
    var accessibilitySlug: String { "terminal-\(id.dropFirst())" }
    var additions: Int { changedFiles.reduce(0) { $0 + $1.additions } }
    var deletions: Int { changedFiles.reduce(0) { $0 + $1.deletions } }
}

// MARK: - Git

/// One project's read-only Git projection plus the request state around it.
struct GitProjectState: Equatable {
    var status: GitStatusPayload?
    var loading = false
    var error: String?
}

/// One file's diff, keyed by project and path in `AppModel.gitDiffs`.
struct GitDiffState: Equatable {
    var entry: GitEntryPayload
    var diff: GitFileDiffPayload?
    var loading = false
    var error: String?
}

/// One commit's patch, keyed by project and hash in `AppModel.gitCommits`.
struct GitCommitState: Equatable {
    var patch: GitCommitResultPayload?
    var loading = false
    var error: String?
}

// MARK: - Thread

/// The phone's honest view of one message's progress. `pendingSync` exists
/// only locally (the host has not seen the item); the rest mirror the
/// host-owned `item.exec.state` in the chat document.
enum ItemSyncStatus: Hashable {
    case pendingSync
    case queued
    case waitingAttachment
    case running
    case done
    case failed
    case interrupted

    var label: String {
        switch self {
        case .pendingSync: return "待同步"
        case .queued: return "排队中"
        case .waitingAttachment: return "等待附件"
        case .running: return "运行中"
        case .done: return "完成"
        case .failed: return "失败"
        case .interrupted: return "已中断"
        }
    }

    var isWaitingForModel: Bool {
        self == .pendingSync || self == .queued || self == .waitingAttachment
    }

    var canRetry: Bool {
        self == .failed || self == .interrupted
    }
}

/// The result of one tool call, independent of whether it arrived over the
/// wire or came back from the local document cache. `nil` on a message means
/// the source had no result flags at all: that call is neutral, never
/// running. A call that is explicitly not done is running; a done call is
/// successful only when the source says it is OK.
enum ToolCallState: Hashable {
    case running
    case succeeded
    case failed
    case unknown

    init?(done: Bool?, ok: Bool?, unknown: Bool?) {
        guard let done else {
            if unknown == true {
                self = .unknown
            } else {
                return nil
            }
            return
        }
        if done {
            self = ok == true ? .succeeded : .failed
        } else {
            self = unknown == true ? .unknown : .running
        }
    }
}

struct ChatMessage: Identifiable, Hashable {
    enum Kind: Hashable {
        case date(String)
        case user(String)
        case orchestrator(String)
        case tool(summary: String, detail: String)
        case runCard(runID: String)
        case approval(command: String, hint: String)
        /// A permission item that asks structured questions. Its payload
        /// lives in `ChatMessage.questions`, not in the kind.
        case question
        case system(String)
    }

    let id: String
    let kind: Kind
    var accessibilityID: String?
    /// Result flags of a `.tool` row. Kept beside the kind so every other
    /// row keeps its existing shape; nil is the neutral, no-flags state.
    var toolState: ToolCallState?
    var permissionID: Int?
    var permissionState: ApprovalState?
    /// Pictures attached to this item, in the desktop's display order.
    var images: [ChatImageRefPayload] = []
    /// Questions of a `.question` item, in display order.
    var questions: [ChatQuestionPayload] = []
    /// Answers of a settled `.question` item, keyed by question text.
    var questionAnswers: [String: String] = [:]
    /// Local execution status, when the item carries one.
    var itemStatus: ItemSyncStatus?

    init(
        id: String,
        kind: Kind,
        accessibilityID: String? = nil,
        toolState: ToolCallState? = nil,
        permissionID: Int? = nil,
        permissionState: ApprovalState? = nil,
        images: [ChatImageRefPayload] = [],
        questions: [ChatQuestionPayload] = [],
        questionAnswers: [String: String] = [:],
        itemStatus: ItemSyncStatus? = nil
    ) {
        self.id = id
        self.kind = kind
        self.accessibilityID = accessibilityID
        self.toolState = toolState
        self.permissionID = permissionID
        self.permissionState = permissionState
        self.images = images
        self.questions = questions
        self.questionAnswers = questionAnswers
        self.itemStatus = itemStatus
    }
}

/// Matches `permission_state` from the server (spec §9.5).
enum ApprovalState: String, Hashable {
    case pending
    case allowed
    case denied
    case expired
    case answered

    var decision: ApprovalDecision? {
        switch self {
        case .allowed: return .allowed
        case .denied: return .denied
        case .pending, .expired, .answered: return nil
        }
    }
}

enum ApprovalDecision: String, Hashable {
    case allowed = "已允许"
    case denied = "已拒绝"
}

// MARK: - Project Terminals

struct ProjectTerminal: Identifiable, Hashable, Codable, Sendable {
    var address: String
    var projectID: String
    var name: String
    var presetID: String = ""
    var status: String = "running"
    var cwd: String = ""
    var startedAt: Int64 = 0

    var id: String { "\(projectID):\(address)" }

    enum CodingKeys: String, CodingKey {
        case address
        case projectID = "project_id"
        case name
        case presetID = "preset_id"
        case status
        case cwd
        case startedAt = "started_at"
    }

    init(
        address: String,
        projectID: String,
        name: String,
        presetID: String = "",
        status: String = "running",
        cwd: String = "",
        startedAt: Int64 = 0
    ) {
        self.address = address
        self.projectID = projectID
        self.name = name
        self.presetID = presetID
        self.status = status
        self.cwd = cwd
        self.startedAt = startedAt
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        address = try c.decodeIfPresent(String.self, forKey: .address) ?? ""
        projectID = try c.decodeIfPresent(String.self, forKey: .projectID) ?? ""
        name = try c.decodeIfPresent(String.self, forKey: .name) ?? address
        presetID = try c.decodeIfPresent(String.self, forKey: .presetID) ?? ""
        status = try c.decodeIfPresent(String.self, forKey: .status) ?? "running"
        cwd = try c.decodeIfPresent(String.self, forKey: .cwd) ?? ""
        startedAt = try c.decodeIfPresent(Int64.self, forKey: .startedAt) ?? 0
    }
}

struct ProjectTerminalListPayload: Codable, Sendable {
    var terminals: [ProjectTerminal]
}

struct ProjectTerminalReadPayload: Codable, Sendable {
    var address: String
    var text: String
    var truncated: Bool? = nil
}

struct TerminalPreset: Identifiable, Hashable, Sendable {
    var id: String
    var name: String
    var command: String
    var hostCommands: [String: String] = [:]
    var createdAt: Int64 = 0

    func resolveCommand(hostID: String) -> String {
        let trimmedHost = hostID.trimmingCharacters(in: .whitespacesAndNewlines)
        if !trimmedHost.isEmpty,
           let override = hostCommands[trimmedHost]?.trimmingCharacters(in: .whitespacesAndNewlines),
           !override.isEmpty {
            return override
        }
        return command.trimmingCharacters(in: .whitespacesAndNewlines)
    }
}

// MARK: - Navigation & settings

enum AppRoute: Hashable {
    case chat(String)
    /// One chat's read-only workspace: terminal, changes and files. It is
    /// pushed from the chat, so the chat is always the screen behind it.
    case workbench(chatID: String)
    case projectTerminal(projectID: String, address: String)
    case projectGit(projectID: String, repo: String?, title: String)
    case bot(String)
    case settings
}

/// The workbench's three read-only panes. The last one opened is remembered
/// per chat for the session, so returning lands where the person left off.
enum WorkbenchSegment: String, CaseIterable, Identifiable {
    case terminal
    case changes
    case files

    var id: String { rawValue }

    var title: String {
        switch self {
        case .terminal: return "终端"
        case .changes: return "变更"
        case .files: return "文件"
        }
    }

    var accessibilityID: String {
        "workbench.segment.\(rawValue)"
    }
}

enum AppearanceMode: String, CaseIterable, Identifiable {
    case system
    case light
    case dark

    var id: String { rawValue }

    var label: String {
        switch self {
        case .system: return "跟随系统"
        case .light: return "浅色"
        case .dark: return "深色"
        }
    }

    var colorScheme: ColorScheme? {
        switch self {
        case .system: return nil
        case .light: return .light
        case .dark: return .dark
        }
    }
}
