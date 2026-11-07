import Foundation
import Observation

/// Observable application store. It is a pure projection of the desktop state
/// delivered by `JijmClient`: views read it, mutate it only through the action
/// methods below, and never own protocol state themselves.
///
/// `SampleDataSource` is kept for SwiftUI previews only; the runtime model
/// starts empty and shows an honest disconnected state until paired.
@MainActor
@Observable
final class AppModel {
    private(set) var chats: [ChatSummary] = []
    private(set) var runs: [Run] = []
    private(set) var threads: [String: [ChatMessage]] = [:]
    private(set) var projects: [ProjectSummary] = []
    private(set) var filters: [ChatFilter] = [.all]

    private(set) var connection: ConnectionState = .unpaired
    private(set) var lastSync: Date?
    private(set) var pairing: JijmPairing?
    private(set) var currentChatID: String?
    private(set) var terminalTexts: [String: String] = [:]
    private(set) var notice: String?

    private let client: any JijmClientProtocol
    private let now: () -> Date
    private let calendar: Calendar
    private var eventsTask: Task<Void, Never>?

    init(
        client: any JijmClientProtocol = JijmClient(),
        now: @escaping () -> Date = Date.init,
        calendar: Calendar = .current
    ) {
        self.client = client
        self.now = now
        self.calendar = calendar
        startEventLoop()
        Task { [weak self] in
            guard let self else { return }
            let state = await self.client.currentState()
            if self.connection == .unpaired, state != .unpaired {
                self.connection = state
            }
            self.pairing = await self.client.currentPairing()
        }
    }

    private func startEventLoop() {
        eventsTask = Task { [weak self] in
            guard let self else { return }
            for await event in self.client.events {
                self.handle(event)
            }
        }
    }

    // MARK: - Event application

    /// Internal so tests can drive events deterministically.
    func handle(_ event: ClientEvent) {
        switch event {
        case .state(let state):
            connection = state
            if state.isReady {
                lastSync = now()
            }
        case .chats(let payload):
            applyChats(payload)
        case .runs(let payload):
            applyRuns(payload)
        case .projects(let payload):
            applyProjects(payload)
        case .chat(let payload):
            applyChat(payload)
        case .terminal(let payload):
            applyTerminal(payload)
        case .hello:
            lastSync = now()
        case .notice(let payload):
            notice = payload.text
        case .unknown:
            break
        }
    }

    private func applyChats(_ payload: ChatsEventPayload) {
        let current = now()
        let mapped = payload.chats.map { dto -> ChatSummary in
            let updated = dto.updatedMS.map { Date(timeIntervalSince1970: Double($0) / 1000) } ?? current
            return ChatSummary(
                id: dto.id,
                title: dto.title ?? "未命名对话",
                project: dto.projectName ?? dto.projectID ?? "",
                time: timeText(for: updated),
                preview: dto.preview ?? "",
                status: ChatStatus(rawValue: dto.status ?? "") ?? .idle,
                day: dayGroup(for: updated),
                needsApproval: dto.needsApproval ?? false,
                runID: dto.runIDs?.first,
                projectID: dto.projectID ?? "",
                updatedMS: dto.updatedMS ?? 0
            )
        }
        chats = mapped.sorted { $0.updatedMS > $1.updatedMS }
        rebuildFilters()
        lastSync = current
    }

    private func applyProjects(_ payload: ProjectsEventPayload) {
        projects = payload.projects.map {
            ProjectSummary(id: $0.id, name: $0.name, machine: $0.machine, path: $0.path)
        }
        rebuildFilters()
        lastSync = now()
    }

    private func applyRuns(_ payload: RunsEventPayload) {
        runs = payload.runs.map { dto in
            Run(
                id: dto.id,
                name: dto.name ?? dto.terminal ?? dto.id,
                project: projectName(for: dto.projectID),
                branch: "",
                machine: dto.host ?? "",
                status: Self.runStatus(state: dto.state, status: dto.status),
                subtitle: dto.statusMessage ?? dto.status ?? "",
                elapsed: elapsedText(createdMS: dto.createdMS, finishedMS: dto.finishedMS),
                output: [],
                changedFiles: [],
                browserURL: nil,
                terminalText: terminalTexts[dto.id] ?? "",
                createdMS: dto.createdMS ?? 0
            )
        }
        lastSync = now()
    }

    private func applyChat(_ payload: ChatEventPayload) {
        threads[payload.chatID] = payload.items.map(Self.message(from:))
        currentChatID = payload.chatID
        lastSync = now()
    }

    private func applyTerminal(_ payload: TerminalEventPayload) {
        // Spec §10.2 caps the buffer at 200 KiB.
        let capped = String(payload.text.suffix(200 * 1024))
        terminalTexts[payload.runID] = capped
        if let index = runs.firstIndex(where: { $0.id == payload.runID }) {
            runs[index].terminalText = capped
        }
        lastSync = now()
    }

    private static func message(from item: ChatItemPayload) -> ChatMessage {
        let kind: ChatMessage.Kind
        switch item.kind {
        case "user":
            kind = .user(item.text ?? "")
        case "assistant":
            kind = .orchestrator(item.text ?? "")
        case "tool":
            kind = .tool(
                summary: item.toolSummary ?? item.toolName ?? "工具",
                detail: item.toolDetail ?? ""
            )
        case "run":
            kind = .runCard(runID: item.runID ?? "")
        case "permission":
            kind = .approval(
                command: item.text ?? "",
                hint: item.permissionNote ?? item.permissionError ?? ""
            )
        default:
            kind = .system(item.text ?? "")
        }
        return ChatMessage(
            id: item.id,
            kind: kind,
            permissionID: item.permissionID,
            permissionState: item.permissionState.flatMap(ApprovalState.init(rawValue:))
        )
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

    func terminalText(for runID: String) -> String? {
        terminalTexts[runID]
    }

    func approvalState(for message: ChatMessage) -> ApprovalState? {
        message.permissionState
    }

    func count(for filter: ChatFilter) -> Int {
        chats.filter { matches(filter: filter, chat: $0) }.count
    }

    func visibleChats(searchText: String, filter: ChatFilter) -> [ChatSummary] {
        let query = searchText.trimmingCharacters(in: .whitespacesAndNewlines)
        return chats.filter { chat in
            guard matches(filter: filter, chat: chat) else { return false }
            guard !query.isEmpty else { return true }
            return chat.title.localizedCaseInsensitiveContains(query)
                || chat.project.localizedCaseInsensitiveContains(query)
                || chat.preview.localizedCaseInsensitiveContains(query)
        }
    }

    func runs(in status: RunStatus) -> [Run] {
        runs.filter { $0.status == status }
    }

    private func matches(filter: ChatFilter, chat: ChatSummary) -> Bool {
        guard let project = filter.project else { return true }
        return chat.projectID == project || chat.project == project
    }

    // MARK: - Actions

    func connect() {
        Task { [weak self] in
            guard let self else { return }
            self.pairing = await self.client.currentPairing()
            await self.client.connect()
            self.connection = await self.client.currentState()
        }
    }

    func disconnect() {
        Task { [weak self] in
            guard let self else { return }
            await self.client.disconnect()
            self.connection = await self.client.currentState()
        }
    }

    func pair(with pairing: JijmPairing) async -> Bool {
        do {
            try await client.pair(with: pairing)
            self.pairing = pairing
            await client.connect()
            connection = await client.currentState()
            return true
        } catch {
            setNotice("配对失败：\(errorText(error))")
            return false
        }
    }

    func handlePairingURL(_ url: URL) async -> Bool {
        guard let pairing = try? JijmPairing(url: url) else {
            setNotice("配对链接无效")
            return false
        }
        return await pair(with: pairing)
    }

    func unpair() {
        Task { [weak self] in
            guard let self else { return }
            await self.client.unpair()
            self.pairing = nil
            self.connection = await self.client.currentState()
            self.chats = []
            self.runs = []
            self.threads = [:]
            self.projects = []
            self.terminalTexts = [:]
            self.filters = [.all]
        }
    }

    func openChat(_ chatID: String) async {
        currentChatID = chatID
        guard connection.isReady else { return }
        do {
            try await client.openChat(chatID)
        } catch {
            setNotice(errorText(error))
        }
    }

    func closeChat() async {
        currentChatID = nil
        guard connection.isReady else { return }
        try? await client.closeChat()
    }

    /// Sends through the client. No optimistic row is inserted: the user
    /// message arrives with the next `chat` snapshot (spec §10.2).
    func send(_ raw: String, chatID: String) async -> Bool {
        let text = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !text.isEmpty else { return false }
        guard connection.isReady else {
            setNotice("未连接 Mac，无法发送")
            return false
        }
        do {
            try await client.send(text: text, chatID: chatID)
            lastSync = now()
            return true
        } catch {
            setNotice(errorText(error))
            return false
        }
    }

    func resolveApproval(chatID: String, permissionID: Int, allow: Bool) async {
        guard connection.isReady else {
            setNotice("未连接 Mac，无法审批")
            return
        }
        do {
            try await client.resolveApproval(
                chatID: chatID,
                permissionID: permissionID,
                allow: allow
            )
            lastSync = now()
        } catch {
            setNotice(errorText(error))
        }
    }

    func startNewChat(projectID: String?) async -> String? {
        guard connection.isReady else {
            setNotice("未连接 Mac，无法新建对话")
            return nil
        }
        do {
            let chatID = try await client.newChat(projectID: projectID)
            await openChat(chatID)
            return chatID
        } catch {
            setNotice(errorText(error))
            return nil
        }
    }

    func interrupt(runID: String) async {
        guard connection.isReady else {
            setNotice("未连接 Mac，无法中断运行")
            return
        }
        do {
            try await client.interrupt(runID: runID)
        } catch {
            setNotice(errorText(error))
        }
    }

    func watchTerminal(runID: String) async {
        guard connection.isReady else { return }
        do {
            _ = try await client.watchTerminal(runID: runID)
        } catch {
            setNotice(errorText(error))
        }
    }

    func unwatchTerminal() async {
        guard connection.isReady else { return }
        try? await client.unwatchTerminal()
    }

    func dismissNotice() {
        notice = nil
    }

    private func setNotice(_ text: String) {
        notice = text
    }

    private func errorText(_ error: Error) -> String {
        if let error = error as? JijmClientError {
            switch error.code {
            case "busy": return "上一条消息还在处理"
            case "not_ready": return "编排器未就绪"
            case "unknown_chat": return "找不到这个对话"
            case "stale": return "审批已失效"
            case "unsupported": return "此操作不受支持"
            case "unknown_run": return "找不到这次运行"
            case "not_connected": return "未连接 Mac"
            default: return error.message ?? "操作失败（\(error.code)）"
            }
        }
        if let error = error as? QUICTransport.TransportError {
            switch error {
            case .pinMismatch: return "服务器证书与配对信息不一致"
            case .connectTimeout: return "连接超时"
            default: return "连接失败"
            }
        }
        return "操作失败"
    }

    // MARK: - Formatting

    private func projectName(for projectID: String?) -> String {
        guard let projectID, !projectID.isEmpty else { return "" }
        return projects.first { $0.id == projectID }?.name ?? projectID
    }

    private func rebuildFilters() {
        var result: [ChatFilter] = [.all]
        if projects.isEmpty {
            var seen = Set<String>()
            for chat in chats where !chat.projectID.isEmpty && !seen.contains(chat.projectID) {
                seen.insert(chat.projectID)
                result.append(ChatFilter(
                    id: chat.projectID,
                    label: chat.project.isEmpty ? chat.projectID : chat.project,
                    project: chat.projectID
                ))
            }
        } else {
            for project in projects {
                result.append(ChatFilter(
                    id: project.id,
                    label: project.name ?? project.id,
                    project: project.id
                ))
            }
        }
        filters = result
    }

    private func timeText(for date: Date) -> String {
        let formatter = DateFormatter()
        formatter.calendar = calendar
        formatter.timeZone = calendar.timeZone
        formatter.locale = Locale(identifier: "en_US_POSIX")
        formatter.dateFormat = calendar.isDate(date, inSameDayAs: now()) ? "HH:mm" : "MM-dd"
        return formatter.string(from: date)
    }

    private func dayGroup(for date: Date) -> DayGroup {
        if calendar.isDate(date, inSameDayAs: now()) {
            return .today
        }
        if let yesterday = calendar.date(byAdding: .day, value: -1, to: now()),
           calendar.isDate(date, inSameDayAs: yesterday) {
            return .yesterday
        }
        return .earlier
    }

    private func elapsedText(createdMS: Int64?, finishedMS: Int64?) -> String {
        guard let createdMS, createdMS > 0 else { return "—" }
        let created = Date(timeIntervalSince1970: Double(createdMS) / 1000)
        let end: Date
        if let finishedMS, finishedMS > 0 {
            end = Date(timeIntervalSince1970: Double(finishedMS) / 1000)
        } else {
            end = now()
        }
        let seconds = max(0, Int(end.timeIntervalSince(created)))
        if seconds < 60 { return "\(seconds)s" }
        let minutes = seconds / 60
        if minutes < 60 { return "\(minutes)m" }
        let hours = minutes / 60
        if hours < 24 { return "\(hours)h" }
        return "\(hours / 24)d"
    }

    private static func runStatus(state: String?, status: String?) -> RunStatus {
        switch state {
        case "live":
            return status == "blocked" ? .awaitingApproval : .running
        case "finished":
            return .completed
        case "lost", "removed":
            return .unknown
        default:
            if status == "blocked" { return .awaitingApproval }
            if status == "done" { return .completed }
            return .running
        }
    }
}

/// Project row from the `projects` push.
struct ProjectSummary: Identifiable, Hashable {
    let id: String
    var name: String?
    var machine: String?
    var path: String?
}
