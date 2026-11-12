import Foundation

/// One row of the conversation list. A lone tool call stays a message; two
/// or more consecutive calls fold into a group keyed by the first call, the
/// same rule the desktop's chatRows uses.
enum ThreadRow: Identifiable, Equatable {
    case message(ChatMessage)
    case toolGroup([ChatMessage])

    var id: String {
        switch self {
        case .message(let message):
            return message.id
        case .toolGroup(let tools):
            return tools.first?.id ?? ""
        }
    }

    static func rows(from messages: [ChatMessage]) -> [ThreadRow] {
        var rows: [ThreadRow] = []
        var index = 0
        while index < messages.count {
            guard messages[index].isTool else {
                rows.append(.message(messages[index]))
                index += 1
                continue
            }

            var end = index + 1
            while end < messages.count, messages[end].isTool {
                end += 1
            }
            if end - index == 1 {
                rows.append(.message(messages[index]))
            } else {
                rows.append(.toolGroup(Array(messages[index..<end])))
            }
            index = end
        }
        return rows
    }

    /// A group's header state. Failure anywhere wins, then a call still
    /// running, then an unknown replayed call. Success needs every call to
    /// carry an explicit successful result; an older source with no flags
    /// reads neutral instead of pretending the calls ran.
    static func status(of tools: [ChatMessage]) -> ToolGroupStatus {
        if tools.contains(where: { $0.toolState == .failed }) {
            return .failed
        }
        if tools.contains(where: { $0.toolState == .running }) {
            return .running
        }
        if tools.contains(where: { $0.toolState == .unknown }) {
            return .unknown
        }
        guard !tools.isEmpty, tools.allSatisfy({ $0.toolState == .succeeded }) else {
            return .neutral
        }
        return .succeeded
    }

    /// One line per failed call, naming the call and its first output line.
    /// It is the header's help text, so a collapsed failure still says which
    /// command failed.
    static func failureDetail(of tools: [ChatMessage]) -> String {
        tools.compactMap { tool in
            guard tool.toolState == .failed else { return nil }
            let detail = tool.toolDetail?
                .split(separator: "\n", omittingEmptySubsequences: true)
                .first
                .map(String.init) ?? ""
            let parts = [tool.toolSummary ?? "", detail].filter { !$0.isEmpty }
            return parts.isEmpty ? nil : parts.joined(separator: " ")
        }
        .joined(separator: "\n")
    }
}

enum ToolGroupStatus: Hashable {
    case failed
    case running
    case unknown
    case succeeded
    case neutral
}

extension ChatMessage {
    var isTool: Bool {
        if case .tool = kind { return true }
        return false
    }

    var toolSummary: String? {
        guard case .tool(let summary, _) = kind else { return nil }
        return summary
    }

    var toolDetail: String? {
        guard case .tool(_, let detail) = kind else { return nil }
        return detail
    }
}
