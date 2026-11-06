import Foundation
import Observation

/// Observable application store.
///
/// Views read from this object and mutate it only through the small action
/// methods below. `SampleDataSource` supplies the first-pass data; replacing it
/// with a network-backed `JijmDataSource` is the intended integration point.
@Observable
final class AppModel {
    private(set) var chats: [ChatSummary]
    private(set) var runs: [Run]
    private(set) var threads: [String: [ChatMessage]]
    private(set) var approvals: [String: ApprovalDecision] = [:]

    init(source: any JijmDataSource = SampleDataSource()) {
        self.chats = source.chats
        self.runs = source.runs
        self.threads = source.threads
    }

    // MARK: - Lookups

    func chat(id: String) -> ChatSummary? {
        chats.first { $0.id == id }
    }

    func run(id: String) -> Run? {
        runs.first { $0.id == id }
    }

    func messages(for chatID: String) -> [ChatMessage] {
        threads[chatID] ?? []
    }

    func approval(for chatID: String) -> ApprovalDecision? {
        approvals[chatID]
    }

    func count(for filter: ChatFilter) -> Int {
        chats.filter { filter.project == nil || $0.project == filter.project }.count
    }

    func visibleChats(searchText: String, filter: ChatFilter) -> [ChatSummary] {
        let query = searchText.trimmingCharacters(in: .whitespacesAndNewlines)
        return chats.filter { chat in
            guard filter.project == nil || chat.project == filter.project else { return false }
            guard !query.isEmpty else { return true }
            return chat.title.localizedCaseInsensitiveContains(query)
                || chat.project.localizedCaseInsensitiveContains(query)
                || chat.preview.localizedCaseInsensitiveContains(query)
        }
    }

    func runs(in status: RunStatus) -> [Run] {
        runs.filter { $0.status == status }
    }

    // MARK: - Actions

    @discardableResult
    func startNewChat() -> ChatSummary {
        let suffix = String(UUID().uuidString.prefix(8)).lowercased()
        let chat = ChatSummary(
            id: "new-\(suffix)",
            title: "新对话",
            project: "jijm",
            time: "现在",
            preview: "尚无消息",
            status: .idle,
            day: .today,
            needsApproval: false,
            runID: nil
        )
        chats.insert(chat, at: 0)
        threads[chat.id] = [
            ChatMessage(id: "\(chat.id)-date", kind: .date("今天 现在"))
        ]
        return chat
    }

    func resolveApproval(chatID: String, command: String, decision: ApprovalDecision) {
        guard approvals[chatID] == nil else { return }
        approvals[chatID] = decision

        let suffix = String(UUID().uuidString.prefix(8)).lowercased()
        threads[chatID, default: []].append(
            ChatMessage(
                id: "system-\(suffix)",
                kind: .system("\(decision.rawValue)：\(command)"),
                accessibilityID: "chat.message.system"
            )
        )

        if let index = chats.firstIndex(where: { $0.id == chatID }) {
            chats[index].needsApproval = false
            chats[index].preview = decision.rawValue
            chats[index].status = decision == .allowed ? .running : .blocked
        }
    }

    @discardableResult
    func send(_ raw: String, chatID: String) -> Bool {
        let text = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !text.isEmpty, chat(id: chatID) != nil else { return false }

        let suffix = String(UUID().uuidString.prefix(8)).lowercased()
        threads[chatID, default: []].append(
            ChatMessage(
                id: "sent-\(suffix)",
                kind: .user(text),
                accessibilityID: "chat.message.sent"
            )
        )

        let reply = "收到，我会继续在终端里处理，完成后告诉你。"
        let replySuffix = String(UUID().uuidString.prefix(8)).lowercased()
        threads[chatID, default: []].append(
            ChatMessage(
                id: "canned-\(replySuffix)",
                kind: .orchestrator(reply),
                accessibilityID: "chat.message.canned"
            )
        )

        if let index = chats.firstIndex(where: { $0.id == chatID }) {
            chats[index].preview = reply
            chats[index].time = "现在"
            chats[index].status = .running
        }
        return true
    }
}
