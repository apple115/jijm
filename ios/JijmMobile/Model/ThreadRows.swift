import Foundation

/// One row of the conversation list. Interleaved narration and tool calls up
/// to a turn's last tool call fold into one scrollable `turnProcess` window
/// keyed by its first step, while the final reply and boundary items stay
/// plain message rows — matching the desktop's `chatRowsAndKeys` rule.
enum ThreadRow: Identifiable, Equatable {
    case message(ChatMessage)
    case turnProcess([ChatMessage])

    var id: String {
        switch self {
        case .message(let message):
            return message.id
        case .turnProcess(let steps):
            return steps.first?.id ?? ""
        }
    }

    static func rows(from messages: [ChatMessage]) -> [ThreadRow] {
        var rows: [ThreadRow] = []
        var index = 0
        while index < messages.count {
            guard messages[index].isTurnProcessCandidate else {
                rows.append(.message(messages[index]))
                index += 1
                continue
            }

            var end = index
            var lastTool: Int?
            while end < messages.count, messages[end].isTurnProcessCandidate {
                if messages[end].isTool {
                    lastTool = end
                }
                end += 1
            }

            guard let lastTool else {
                for cursor in index..<end {
                    rows.append(.message(messages[cursor]))
                }
                index = end
                continue
            }

            rows.append(.turnProcess(Array(messages[index...lastTool])))
            if lastTool + 1 < end {
                for cursor in (lastTool + 1)..<end {
                    rows.append(.message(messages[cursor]))
                }
            }
            index = end
        }
        return rows
    }

    /// A process window's header state across its tool calls. Failure anywhere
    /// wins, then a call still running, then an unknown replayed call. Success
    /// needs every call to carry an explicit successful result; an older source
    /// with no flags reads neutral instead of pretending the calls ran.
    static func status(of steps: [ChatMessage]) -> ToolGroupStatus {
        let tools = steps.filter(\.isTool)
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
    static func failureDetail(of steps: [ChatMessage]) -> String {
        steps.compactMap { tool in
            guard tool.isTool, tool.toolState == .failed else { return nil }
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

    var isOrchestrator: Bool {
        if case .orchestrator = kind { return true }
        return false
    }

    var isTurnProcessCandidate: Bool {
        isTool || isOrchestrator
    }

    var orchestratorText: String? {
        guard case .orchestrator(let text) = kind else { return nil }
        return text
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
