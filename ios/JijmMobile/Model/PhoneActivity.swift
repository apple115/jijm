import SwiftUI

/// Where a chat appears in the phone's Activity inbox. Every chat belongs to
/// at most one group, ordered by what the person has to do.
enum ChatActivityGroup: Int, CaseIterable, Identifiable, Hashable {
    case needsYou, updates, running

    var id: Self { self }

    var title: String {
        switch self {
        case .needsYou: return "待你处理"
        case .updates: return "新回复"
        case .running: return "运行中"
        }
    }

    var emptyHint: String? {
        switch self {
        case .needsYou: return "没有待你处理的事。"
        case .updates: return "没有新回复。"
        case .running: return nil
        }
    }

    var key: String {
        switch self {
        case .needsYou: return "needs"
        case .updates: return "updates"
        case .running: return "running"
        }
    }
}

/// The trailing mark on an Activity row. Updates draw a hollow ring instead
/// of the old solid unread blue dot.
enum ChatActivityMark: Hashable {
    case danger
    case warning
    case running
    case update

    var color: Color {
        switch self {
        case .danger: return Theme.danger
        case .warning: return Theme.warn
        case .running: return Theme.ok
        case .update: return Theme.faint
        }
    }

    var isRing: Bool { self == .update }
}

struct ChatActivityRow: Identifiable, Hashable {
    let chat: ChatSummary
    let group: ChatActivityGroup
    let mark: ChatActivityMark
    let preview: String

    var id: String { chat.id }
}

struct PhoneActivity: Equatable {
    let needsYou: [ChatActivityRow]
    let updates: [ChatActivityRow]
    let running: [ChatActivityRow]

    static let empty = PhoneActivity(needsYou: [], updates: [], running: [])

    var needsCount: Int { needsYou.count }

    var isEmpty: Bool {
        needsYou.isEmpty && updates.isEmpty && running.isEmpty
    }

    func rows(in group: ChatActivityGroup) -> [ChatActivityRow] {
        switch group {
        case .needsYou: return needsYou
        case .updates: return updates
        case .running: return running
        }
    }
}

/// Groups the phone's live chats for the Activity inbox. The precedence
/// mirrors the desktop feed: a pending prompt wins over running, running wins
/// over an unread update, and a quiet chat stays out of the inbox.
enum PhoneActivityBuilder {
    static func build(
        chats: [ChatSummary],
        isUnread: (String) -> Bool,
        isRunning: (ChatSummary) -> Bool,
        promptPreview: (ChatSummary) -> String? = { _ in nil }
    ) -> PhoneActivity {
        let ordered = chats.enumerated()
            .filter { $0.element.archivedAt == 0 }
            .sorted { lhs, rhs in
                if lhs.element.updatedMS != rhs.element.updatedMS {
                    return lhs.element.updatedMS > rhs.element.updatedMS
                }
                return lhs.offset < rhs.offset
            }
            .map(\.element)

        var needsYou: [ChatActivityRow] = []
        var updates: [ChatActivityRow] = []
        var running: [ChatActivityRow] = []

        for chat in ordered {
            guard let (group, mark) = group(
                for: chat,
                isUnread: isUnread(chat.id),
                isRunning: isRunning(chat)
            ) else { continue }
            let row = ChatActivityRow(
                chat: chat,
                group: group,
                mark: mark,
                preview: preview(for: chat, group: group, promptPreview: promptPreview)
            )
            switch group {
            case .needsYou: needsYou.append(row)
            case .updates: updates.append(row)
            case .running: running.append(row)
            }
        }
        return PhoneActivity(needsYou: needsYou, updates: updates, running: running)
    }

    static func group(
        for chat: ChatSummary,
        isUnread: Bool,
        isRunning: Bool
    ) -> (ChatActivityGroup, ChatActivityMark)? {
        if chat.needsAnswer { return (.needsYou, .danger) }
        if chat.needsApproval || chat.status == .blocked { return (.needsYou, .warning) }
        if isRunning { return (.running, .running) }
        if let attention = chat.attentionLabel {
            return (.needsYou, attention == "待回复" ? .danger : .warning)
        }
        if isUnread { return (.updates, .update) }
        return nil
    }

    static func preview(
        for chat: ChatSummary,
        group: ChatActivityGroup,
        promptPreview: (ChatSummary) -> String? = { _ in nil }
    ) -> String {
        if group == .needsYou, let prompt = promptPreview(chat) {
            if let text = normalized(prompt) { return text }
        }
        if let text = normalized(chat.preview) { return text }
        switch group {
        case .needsYou: return "需要你处理"
        case .updates: return "有新回复"
        case .running: return "正在处理…"
        }
    }

    static func normalized(_ text: String, limit: Int = 120) -> String? {
        let collapsed = text.split(whereSeparator: \.isWhitespace).joined(separator: " ")
        guard !collapsed.isEmpty else { return nil }
        return String(collapsed.prefix(limit))
    }
}
