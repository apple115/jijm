import Foundation

/// One visible row of the phone Bot conversation.
enum BotBubble: Identifiable, Equatable {
    case bot(ChatMessage)
    case user(ChatMessage)
    case system(id: String, text: String)

    var id: String {
        switch self {
        case .bot(let message), .user(let message):
            return message.id
        case .system(let id, _):
            return id
        }
    }
}

/// The Bot tab is a conversation, not a work log. Tool calls and run cards
/// stay in the full chat (the same bot chat is listed under 对话), so this
/// projection keeps only what a person reads as a message.
enum BotConversation {
    static func bubbles(from messages: [ChatMessage]) -> [BotBubble] {
        var bubbles: [BotBubble] = []
        for message in messages {
            switch message.kind {
            case .user:
                bubbles.append(.user(message))
            case .orchestrator:
                bubbles.append(.bot(message))
            case .system(let text), .date(let text):
                bubbles.append(.system(id: message.id, text: text))
            case .tool, .runCard:
                continue
            case .approval:
                guard isPending(message) else { continue }
                bubbles.append(.system(
                    id: "\(message.id).pending",
                    text: "等你审批 · 在「对话」里处理"
                ))
            case .question:
                guard isPending(message) else { continue }
                bubbles.append(.system(
                    id: "\(message.id).pending",
                    text: "等你回答 · 在「对话」里处理"
                ))
            }
        }
        return bubbles
    }

    /// The avatar slot each visible row reserves. A run of consecutive user
    /// (or bot) bubbles shows the avatar once, then keeps a same-width empty
    /// slot so the bubbles stay aligned. System rows sit centered with no slot.
    static func avatarSlots(for bubbles: [BotBubble]) -> [BotAvatarSlot] {
        var slots: [BotAvatarSlot] = []
        var previous: BotBubbleOwner?
        for bubble in bubbles {
            let owner = bubble.owner
            switch owner {
            case .bot:
                slots.append(previous == .bot ? .botSpace : .bot)
            case .user:
                slots.append(previous == .user ? .userSpace : .user)
            case .system:
                slots.append(.none)
            }
            previous = owner
        }
        return slots
    }

    /// The conversation as paired rows: the bubble projection and its avatar
    /// slots built together, so a windowed slice can never misalign the two.
    static func rows(from messages: [ChatMessage]) -> [BotRow] {
        let bubbles = bubbles(from: messages)
        let slots = avatarSlots(for: bubbles)
        return zip(bubbles, slots).map { BotRow(bubble: $0, avatar: $1) }
    }

    private static func isPending(_ message: ChatMessage) -> Bool {
        message.permissionState == nil || message.permissionState == .pending
    }
}

/// One rendered row of the Bot conversation: the bubble together with the
/// avatar slot it reserves. The bubble identifies the row.
struct BotRow: Identifiable, Equatable {
    let bubble: BotBubble
    let avatar: BotAvatarSlot

    var id: String { bubble.id }
}

/// The bounded slice of a bot conversation the thread renders: the newest page
/// plus whatever older pages the person revealed. The model keeps every row;
/// only this view of them stays small, so entry cost does not grow with the
/// length of the conversation.
struct BotThreadWindow: Equatable {
    /// Rows one page holds: the first page and every reveal add this many.
    static let pageSize = 60

    let rows: [BotRow]
    let earlierCount: Int

    init(rows: [BotRow], earlierCount: Int = 0) {
        self.rows = rows
        self.earlierCount = earlierCount
    }

    /// How many rows the slice holds, capped by the thread itself.
    var visibleCount: Int {
        min(rows.count, Self.pageSize + max(0, earlierCount))
    }

    var visible: ArraySlice<BotRow> {
        rows.suffix(visibleCount)
    }

    /// Rows hidden above the slice, which is also the count the quiet top
    /// button names.
    var hiddenCount: Int {
        rows.count - visibleCount
    }

    var canShowEarlier: Bool { hiddenCount > 0 }

    /// The next window after one reveal: exactly one more page.
    var revealedMore: BotThreadWindow {
        BotThreadWindow(rows: rows, earlierCount: earlierCount + Self.pageSize)
    }
}

/// The side of the conversation a bubble belongs to, used to group avatar
/// runs without re-reading the message kind everywhere.
private enum BotBubbleOwner {
    case bot
    case user
    case system
}

extension BotBubble {
    fileprivate var owner: BotBubbleOwner {
        switch self {
        case .bot: return .bot
        case .user: return .user
        case .system: return .system
        }
    }
}

/// Which avatar a conversation row draws, or the empty slot that keeps a
/// follow-up bubble aligned under the first one in its run.
enum BotAvatarSlot: Equatable {
    case bot
    case botSpace
    case user
    case userSpace
    case none
}
