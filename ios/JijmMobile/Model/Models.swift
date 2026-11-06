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
}

enum ChatFilter: String, CaseIterable, Identifiable, Hashable {
    case all
    case jijm
    case designSystem = "design-system"

    var id: String { rawValue }

    var label: String {
        switch self {
        case .all: return "全部"
        case .jijm: return "jijm"
        case .designSystem: return "design-system"
        }
    }

    var project: String? {
        switch self {
        case .all: return nil
        case .jijm: return "jijm"
        case .designSystem: return "design-system"
        }
    }

    var accessibilityID: String { "chats.filter.\(rawValue)" }
}

struct ChatSummary: Identifiable, Hashable {
    let id: String
    var title: String
    var project: String
    var time: String
    var preview: String
    var status: ChatStatus
    var day: DayGroup
    var needsApproval: Bool
    var runID: String?
}

// MARK: - Runs

enum RunStatus: String, CaseIterable, Hashable {
    case running
    case awaitingApproval
    case completed

    var label: String {
        switch self {
        case .running: return "运行中"
        case .awaitingApproval: return "待审批"
        case .completed: return "已完成"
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
    var name: String
    var project: String
    var branch: String
    var machine: String
    var status: RunStatus
    var subtitle: String
    var elapsed: String
    var output: [TerminalLine]
    var changedFiles: [ChangedFile]
    var browserURL: URL?

    var terminalID: String { id }
    var accessibilitySlug: String { "terminal-\(id.dropFirst())" }
    var additions: Int { changedFiles.reduce(0) { $0 + $1.additions } }
    var deletions: Int { changedFiles.reduce(0) { $0 + $1.deletions } }
}

// MARK: - Thread

struct ChatMessage: Identifiable, Hashable {
    enum Kind: Hashable {
        case date(String)
        case user(String)
        case orchestrator(String)
        case tool(summary: String, detail: String)
        case runCard(runID: String)
        case approval(command: String, hint: String)
        case system(String)
    }

    let id: String
    let kind: Kind
    var accessibilityID: String?

    init(id: String, kind: Kind, accessibilityID: String? = nil) {
        self.id = id
        self.kind = kind
        self.accessibilityID = accessibilityID
    }
}

enum ApprovalDecision: String, Hashable {
    case allowed = "已允许"
    case denied = "已拒绝"
}

// MARK: - Navigation & settings

enum AppRoute: Hashable {
    case chat(String)
    case run(runID: String, backTitle: String)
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
