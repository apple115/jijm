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

/// Mirrors the host's `core.ChatPreview`: the first visible line of a message
/// as plain text, with Markdown block and inline markers removed. Used for the
/// local cache and optimistic send rows while the host owns the synced value.
enum ChatPreviewText {
    static let maxLength = 120
    private static let punctuation = Set<Character>("!\"#$%&'()*+,-./:;<=>?@[\\]^_`{|}~")

    static func normalize(_ text: String) -> String {
        let lines = text
            .replacingOccurrences(of: "\r\n", with: "\n")
            .replacingOccurrences(of: "\r", with: "\n")
            .split(separator: "\n", omittingEmptySubsequences: false)
        var inFence = false
        var fenceChar: Character = "`"
        var fenceCount = 0
        for rawSub in lines {
            let raw = String(rawSub).trimmingCharacters(in: .whitespaces)
            if raw.isEmpty { continue }
            let chars = Array(raw)
            if !inFence {
                if let fence = fenceInfo(chars) {
                    inFence = true
                    fenceChar = fence.ch
                    fenceCount = fence.count
                    continue
                }
            } else {
                if let fence = fenceInfo(chars),
                   fence.ch == fenceChar, fence.count >= fenceCount,
                   String(chars[fence.count...]).trimmingCharacters(in: .whitespaces).isEmpty {
                    inFence = false
                    continue
                }
                let flat = collapse(chars)
                if !flat.isEmpty { return truncate(flat) }
                continue
            }
            if isRule(chars) || isTableSeparator(chars) || isLinkDefinition(chars) { continue }
            var line = stripBlockPrefix(chars)
            if line.isEmpty || isRule(line) || isTableSeparator(line) || isLinkDefinition(line) { continue }
            if line.count >= 2, line.first == "|", line.last == "|" {
                line = Array(line.dropFirst().dropLast()).map { $0 == "|" ? " " : $0 }
            }
            var normalized = normalizeInline(line)
            normalized = decodeBasicEntities(normalized)
            normalized = collapse(Array(normalized))
            if normalized.isEmpty { continue }
            return truncate(normalized)
        }
        return ""
    }

    private static func truncate(_ text: String) -> String {
        String(text.prefix(maxLength))
    }

    private static func collapse(_ chars: [Character]) -> String {
        var out = ""
        var pendingSpace = false
        for c in chars {
            if c.isWhitespace {
                pendingSpace = !out.isEmpty
            } else {
                if pendingSpace {
                    out.append(" ")
                    pendingSpace = false
                }
                out.append(c)
            }
        }
        return out
    }

    private static func decodeBasicEntities(_ text: String) -> String {
        text
            .replacingOccurrences(of: "&lt;", with: "<")
            .replacingOccurrences(of: "&gt;", with: ">")
            .replacingOccurrences(of: "&quot;", with: "\"")
            .replacingOccurrences(of: "&#39;", with: "'")
            .replacingOccurrences(of: "&amp;", with: "&")
    }

    private static func fenceInfo(_ chars: [Character]) -> (ch: Character, count: Int)? {
        guard let first = chars.first, first == "`" || first == "~" else { return nil }
        let n = runLength(chars, at: 0, first)
        return n >= 3 ? (first, n) : nil
    }

    private static func isRule(_ chars: [Character]) -> Bool {
        var marker: Character?
        var count = 0
        for c in chars {
            if c.isWhitespace { continue }
            if c != "-" && c != "*" && c != "_" { return false }
            if let marker {
                if c != marker { return false }
            } else {
                marker = c
            }
            count += 1
        }
        return count >= 3
    }

    private static func isTableSeparator(_ chars: [Character]) -> Bool {
        let line = String(chars).trimmingCharacters(in: .whitespaces)
        guard line.contains("|") else { return false }
        var body = line
        if body.hasPrefix("|") { body.removeFirst() }
        if body.hasSuffix("|") { body.removeLast() }
        let cells = body.split(separator: "|", omittingEmptySubsequences: false)
        guard !cells.isEmpty else { return false }
        for cell in cells {
            let c = cell.trimmingCharacters(in: .whitespaces)
            guard !c.isEmpty, c.contains("-"), c.allSatisfy({ $0 == "-" || $0 == ":" }) else {
                return false
            }
        }
        return true
    }

    private static func isLinkDefinition(_ chars: [Character]) -> Bool {
        let line = String(chars)
        guard line.hasPrefix("["), let range = line.range(of: "]:") else { return false }
        guard line.distance(from: line.startIndex, to: range.lowerBound) > 1 else { return false }
        return !line[range.upperBound...].trimmingCharacters(in: .whitespaces).isEmpty
    }

    private static func stripBlockPrefix(_ input: [Character]) -> [Character] {
        var line = input
        while true {
            while let f = line.first, f.isWhitespace { line.removeFirst() }
            while let l = line.last, l.isWhitespace { line.removeLast() }
            guard !line.isEmpty else { return [] }
            if line[0] == ">" {
                line.removeFirst()
                continue
            }
            if line[0] == "#" {
                let n = runLength(line, at: 0, "#")
                if n <= 6, n == line.count || line[n].isWhitespace {
                    line = trimHeadingClosers(Array(line.dropFirst(n)))
                    continue
                }
            }
            if let rest = cutListMarker(line) {
                line = rest
                while let f = line.first, f.isWhitespace { line.removeFirst() }
                if line.count >= 3, line[0] == "[",
                   line[1] == " " || line[1] == "x" || line[1] == "X", line[2] == "]",
                   line.count == 3 || line[3].isWhitespace {
                    line = line.count == 3 ? [] : Array(line.dropFirst(4))
                }
                continue
            }
            return line
        }
    }

    private static func trimHeadingClosers(_ line: [Character]) -> [Character] {
        var end = line.count
        while end > 0, line[end - 1] == "#" { end -= 1 }
        if end == line.count { return line }
        if end == 0 { return [] }
        if line[end - 1].isWhitespace {
            return Array(line[..<(end - 1)])
        }
        return line
    }

    private static func cutListMarker(_ line: [Character]) -> [Character]? {
        guard let first = line.first else { return nil }
        if first == "-" || first == "*" || first == "+" {
            if line.count == 1 { return [] }
            if line[1].isWhitespace { return Array(line.dropFirst(2)) }
            return nil
        }
        if first >= "1" && first <= "9" {
            var n = 1
            while n < line.count, n < 9, line[n] >= "0" && line[n] <= "9" { n += 1 }
            if n < line.count, line[n] == "." || line[n] == ")",
               n + 1 == line.count || line[n + 1].isWhitespace {
                return n + 1 == line.count ? [] : Array(line.dropFirst(n + 2))
            }
        }
        return nil
    }

    private static func normalizeInline(_ chars: [Character]) -> String {
        var out = ""
        var i = 0
        while i < chars.count {
            let c = chars[i]
            if c == "\\" {
                if i + 1 < chars.count, punctuation.contains(chars[i + 1]) {
                    out.append(chars[i + 1])
                    i += 2
                } else {
                    out.append(c)
                    i += 1
                }
                continue
            }
            if c == "`" {
                let n = runLength(chars, at: i, "`")
                if let span = findCodeSpan(chars, from: i + n, markerLen: n) {
                    out += span.content
                    i = span.end
                } else {
                    out += String(chars[i..<(i + n)])
                    i += n
                }
                continue
            }
            if c == "<" {
                if let angle = normalizeAngle(chars, at: i) {
                    out += angle.value
                    i = angle.end
                    continue
                }
                out.append(c)
                i += 1
                continue
            }
            if c == "!", i + 1 < chars.count, chars[i + 1] == "[" {
                if let link = parseLink(chars, at: i + 1) {
                    out += link.label
                    i = link.end
                    continue
                }
            }
            if c == "[" {
                if let link = parseLink(chars, at: i) {
                    out += link.label
                    i = link.end
                    continue
                }
                out.append(c)
                i += 1
                continue
            }
            if c == "*" || c == "_" || c == "~" {
                let n = runLength(chars, at: i, c)
                if n <= 3, (c != "~" || n == 2), canOpenDelimiter(chars, at: i, marker: c, len: n),
                   let closeAt = findClosingDelimiter(chars, from: i + n, marker: c, markerLen: n) {
                    out += normalizeInline(Array(chars[(i + n)..<closeAt]))
                    i = closeAt + n
                    continue
                }
                out += String(chars[i..<(i + n)])
                i += n
                continue
            }
            out.append(c)
            i += 1
        }
        return out
    }

    private static func runLength(_ chars: [Character], at index: Int, _ c: Character) -> Int {
        var n = 0
        while index + n < chars.count, chars[index + n] == c { n += 1 }
        return n
    }

    private static func isWordCharacter(_ c: Character) -> Bool {
        c.isLetter || c.isNumber
    }

    private static func canOpenDelimiter(_ chars: [Character], at i: Int, marker: Character, len n: Int) -> Bool {
        guard i + n < chars.count, !chars[i + n].isWhitespace else { return false }
        if marker == "_", i > 0, isWordCharacter(chars[i - 1]) { return false }
        return true
    }

    private static func canCloseDelimiter(_ chars: [Character], at i: Int, len n: Int, marker: Character) -> Bool {
        guard i > 0, !chars[i - 1].isWhitespace else { return false }
        if marker == "_", i + n < chars.count, isWordCharacter(chars[i + n]) { return false }
        return true
    }

    private static func findCodeSpan(
        _ chars: [Character], from: Int, markerLen: Int
    ) -> (content: String, end: Int)? {
        var i = from
        while i < chars.count {
            if chars[i] == "`" {
                let n = runLength(chars, at: i, "`")
                if n == markerLen {
                    var content = Array(chars[from..<i])
                    if content.count >= 2, content.first == " ", content.last == " ",
                       content.contains(where: { $0 != " " }) {
                        content.removeFirst()
                        content.removeLast()
                    }
                    return (String(content), i + n)
                }
                i += n
                continue
            }
            i += 1
        }
        return nil
    }

    private static func normalizeAngle(_ chars: [Character], at i: Int) -> (value: String, end: Int)? {
        var j = i + 1
        while j < chars.count, chars[j] != ">", chars[j] != "\n" { j += 1 }
        guard j < chars.count, chars[j] == ">" else { return nil }
        let content = String(chars[(i + 1)..<j])
        if content.hasPrefix("http://") || content.hasPrefix("https://") || content.hasPrefix("ftp://") {
            return (content, j + 1)
        }
        if content.hasPrefix("mailto:") {
            return (String(content.dropFirst("mailto:".count)), j + 1)
        }
        if content.contains("@"), !content.contains(where: { $0 == " " || $0 == "\t" || $0 == "<" || $0 == ">" }) {
            return (content, j + 1)
        }
        if content.hasPrefix("!") || content.hasPrefix("?") {
            return ("", j + 1)
        }
        var body = content
        if body.hasPrefix("/") { body.removeFirst() }
        if let first = body.first, first.isLetter {
            return ("", j + 1)
        }
        return nil
    }

    private static func parseLink(
        _ chars: [Character], at i: Int
    ) -> (label: String, end: Int)? {
        guard i < chars.count, chars[i] == "[" else { return nil }
        var depth = 0
        var closeAt = -1
        var j = i
        while j < chars.count {
            let c = chars[j]
            if c == "\\", j + 1 < chars.count {
                j += 2
                continue
            }
            if c == "`" {
                let n = runLength(chars, at: j, "`")
                if let span = findCodeSpan(chars, from: j + n, markerLen: n) {
                    j = span.end
                    continue
                }
                j += n
                continue
            }
            if c == "[" {
                depth += 1
            } else if c == "]" {
                depth -= 1
                if depth == 0 {
                    closeAt = j
                    break
                }
            }
            j += 1
        }
        guard closeAt >= 0 else { return nil }
        var end = -1
        if closeAt + 1 < chars.count, chars[closeAt + 1] == "(" {
            var pDepth = 1
            var k = closeAt + 2
            while k < chars.count {
                let c = chars[k]
                if c == "\\", k + 1 < chars.count {
                    k += 2
                    continue
                }
                if c == "(" {
                    pDepth += 1
                } else if c == ")" {
                    pDepth -= 1
                    if pDepth == 0 {
                        end = k + 1
                        break
                    }
                }
                k += 1
            }
        } else if closeAt + 1 < chars.count, chars[closeAt + 1] == "[" {
            var k = closeAt + 2
            while k < chars.count {
                if chars[k] == "\\", k + 1 < chars.count {
                    k += 2
                    continue
                }
                if chars[k] == "]" {
                    end = k + 1
                    break
                }
                k += 1
            }
        }
        guard end >= 0 else { return nil }
        let label = normalizeInline(Array(chars[(i + 1)..<closeAt]))
        return (label, end)
    }

    private static func findClosingDelimiter(
        _ chars: [Character], from: Int, marker: Character, markerLen: Int
    ) -> Int? {
        var i = from
        while i < chars.count {
            let c = chars[i]
            if c == "\\", i + 1 < chars.count, punctuation.contains(chars[i + 1]) {
                i += 2
                continue
            }
            if c == "`" {
                let n = runLength(chars, at: i, "`")
                if let span = findCodeSpan(chars, from: i + n, markerLen: n) {
                    i = span.end
                    continue
                }
                i += n
                continue
            }
            if c == "<" {
                if let angle = normalizeAngle(chars, at: i) {
                    i = angle.end
                    continue
                }
                i += 1
                continue
            }
            if c == "!", i + 1 < chars.count, chars[i + 1] == "[" {
                if let link = parseLink(chars, at: i + 1) {
                    i = link.end
                    continue
                }
            }
            if c == "[" {
                if let link = parseLink(chars, at: i) {
                    i = link.end
                    continue
                }
            }
            if c == marker {
                let n = runLength(chars, at: i, marker)
                if n == markerLen, canCloseDelimiter(chars, at: i, len: n, marker: marker) {
                    return i
                }
                i += n
                continue
            }
            i += 1
        }
        return nil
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
    /// Generic files attached to this item; the host keeps their bytes.
    var attachments: [ChatAttachmentRefPayload] = []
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
        attachments: [ChatAttachmentRefPayload] = [],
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
        self.attachments = attachments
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

// MARK: - Chat Terminals

struct ChatTerminal: Identifiable, Hashable, Codable, Sendable {
    var address: String
    var chatID: String
    var name: String
    var status: String = "running"
    var cwd: String = ""
    var startedAt: Int64 = 0

    var id: String { "\(chatID):\(address)" }

    enum CodingKeys: String, CodingKey {
        case address
        case chatID = "chat_id"
        case name
        case status
        case cwd
        case startedAt = "started_at"
    }

    init(
        address: String,
        chatID: String,
        name: String,
        status: String = "running",
        cwd: String = "",
        startedAt: Int64 = 0
    ) {
        self.address = address
        self.chatID = chatID
        self.name = name
        self.status = status
        self.cwd = cwd
        self.startedAt = startedAt
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        address = try c.decodeIfPresent(String.self, forKey: .address) ?? ""
        chatID = try c.decodeIfPresent(String.self, forKey: .chatID) ?? ""
        name = try c.decodeIfPresent(String.self, forKey: .name) ?? address
        status = try c.decodeIfPresent(String.self, forKey: .status) ?? "running"
        cwd = try c.decodeIfPresent(String.self, forKey: .cwd) ?? ""
        startedAt = try c.decodeIfPresent(Int64.self, forKey: .startedAt) ?? 0
    }
}

struct ChatTerminalListPayload: Codable, Sendable {
    var terminals: [ChatTerminal]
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
