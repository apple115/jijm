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
    /// Latest personal-shell projection. The text is kept across transient
    /// disconnects; the state only moves when the desktop reports one.
    private(set) var shellStatus: ShellStatusPayload?
    private(set) var shellText: String = ""
    private(set) var shellWatched = false
    private(set) var notice: String?
    /// Latest settings projection per chat, applied from `chat.settings`
    /// pushes and setter responses.
    private(set) var chatSettings: [String: ChatSettingsPayload] = [:]
    /// Read-only Git state per project, loaded on demand by the run page.
    private(set) var gitStates: [String: GitProjectState] = [:]
    /// File diffs keyed by project and path.
    private(set) var gitDiffs: [String: GitDiffState] = [:]
    /// Picture bytes keyed by chat, item and index. In-memory only, bounded to
    /// the newest `chatImageLimit` entries so a long thread cannot grow it
    /// without end; an evicted picture is fetched again when it reappears.
    private(set) var chatImages: [String: Data] = [:]
    /// Keys with a `chat.image` request in flight, so duplicate views join the
    /// first fetch instead of issuing another.
    private(set) var chatImagesLoading: Set<String> = []
    /// Last thread version per chat, so a relaunch or reconnect can ask the
    /// desktop for a delta instead of the whole thread.
    private(set) var chatVersions: [String: UInt64] = [:]
    /// The desktop process epoch learned from hello.
    private(set) var syncEpoch: String?

    private let client: any JijmClientProtocol
    private let now: () -> Date
    private let calendar: Calendar
    private let cache: LocalCache
    private var eventsTask: Task<Void, Never>?

    /// Raw item payloads behind `threads`, kept so the cache stores protocol
    /// data and deltas can merge without re-projection loss.
    private var threadItems: [String: [ChatItemPayload]] = [:]
    private var cachedChats: ChatsEventPayload?
    private var cachedProjects: ProjectsEventPayload?
    private var recentChatIDs: [String] = []
    /// Insertion order of `chatImages`, used to evict the oldest entry.
    private var chatImageOrder: [String] = []

    static let chatImageLimit = 32

    init(
        client: any JijmClientProtocol = JijmClient(),
        now: @escaping () -> Date = Date.init,
        calendar: Calendar = .current,
        cache: LocalCache = LocalCache()
    ) {
        self.client = client
        self.now = now
        self.calendar = calendar
        self.cache = cache
        // Restore synchronously: the list and recent threads should exist on
        // the first frame, before the event loop or the network does anything.
        loadCache()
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

    private func loadCache() {
        guard let state = cache.load() else { return }
        if let chats = state.chats {
            applyChats(chats, cacheRestore: true)
        }
        if let projects = state.projects {
            applyProjects(projects, cacheRestore: true)
        }
        for (chatID, thread) in state.threads {
            threadItems[chatID] = thread.items
            threads[chatID] = thread.items.map(Self.message(from:))
        }
        chatVersions = state.chatVersions
        syncEpoch = state.syncEpoch
        recentChatIDs = state.recentChatIDs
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
            } else {
                // Both projections describe the live desktop; do not show
                // them as current while the connection is down.
                chatSettings.removeAll()
                gitStates.removeAll()
                gitDiffs.removeAll()
            }
        case .chats(let payload):
            applyChats(payload)
        case .runs(let payload):
            applyRuns(payload)
        case .projects(let payload):
            applyProjects(payload)
        case .chat(let payload):
            applyChat(payload)
        case .chatDelta(let payload):
            applyChatDelta(payload)
        case .terminal(let payload):
            applyTerminal(payload)
        case .shell(let payload):
            applyShell(payload)
        case .hello(let payload):
            if let epoch = payload.syncEpoch, epoch != syncEpoch {
                syncEpoch = epoch
                persistCache()
            }
            lastSync = now()
        case .notice(let payload):
            notice = payload.text
        case .chatSettings(let payload):
            applyChatSettings(payload.settings, chatID: payload.chatID)
        case .unknown:
            break
        }
    }

    private func applyChats(_ payload: ChatsEventPayload, cacheRestore: Bool = false) {
        cachedChats = payload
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
        if cacheRestore {
            return
        }
        lastSync = current
        persistCache()
    }

    private func applyProjects(_ payload: ProjectsEventPayload, cacheRestore: Bool = false) {
        cachedProjects = payload
        projects = payload.projects.map {
            ProjectSummary(id: $0.id, name: $0.name, machine: $0.machine, path: $0.path)
        }
        rebuildFilters()
        if cacheRestore {
            return
        }
        lastSync = now()
        persistCache()
    }

    private func applyRuns(_ payload: RunsEventPayload) {
        runs = payload.runs.map { dto in
            Run(
                id: dto.id,
                name: dto.name ?? dto.terminal ?? dto.id,
                project: projectName(for: dto.projectID),
                projectID: dto.projectID ?? "",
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
        threadItems[payload.chatID] = payload.items
        threads[payload.chatID] = payload.items.map(Self.message(from:))
        if let version = payload.version {
            chatVersions[payload.chatID] = version
        }
        currentChatID = payload.chatID
        lastSync = now()
        persistCache()
    }

    /// Applies an incremental thread update. Items replace by ID, new IDs
    /// append in payload order, and removed IDs disappear. A reset replaces
    /// the thread with the payload's full snapshot.
    private func applyChatDelta(_ payload: ChatDeltaPayload) {
        let removed = Set(payload.remove)
        var items: [ChatItemPayload]
        if payload.reset {
            items = payload.upsert.filter { !removed.contains($0.id) }
        } else {
            items = threadItems[payload.chatID] ?? []
            var indexByID: [String: Int] = [:]
            for (index, item) in items.enumerated() {
                indexByID[item.id] = index
            }
            for item in payload.upsert {
                if let index = indexByID[item.id] {
                    items[index] = item
                } else {
                    indexByID[item.id] = items.count
                    items.append(item)
                }
            }
            if !removed.isEmpty {
                items.removeAll { removed.contains($0.id) }
            }
        }
        threadItems[payload.chatID] = items
        threads[payload.chatID] = items.map(Self.message(from:))
        chatVersions[payload.chatID] = payload.version
        currentChatID = payload.chatID
        lastSync = now()
        persistCache()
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
            permissionState: item.permissionState.flatMap(ApprovalState.init(rawValue:)),
            images: item.images ?? []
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
            self.shellStatus = nil
            self.shellText = ""
            self.shellWatched = false
            self.filters = [.all]
            self.threadItems = [:]
            self.chatVersions = [:]
            self.syncEpoch = nil
            self.recentChatIDs = []
            self.cachedChats = nil
            self.cachedProjects = nil
            self.chatSettings = [:]
            self.gitStates = [:]
            self.gitDiffs = [:]
            self.chatImages = [:]
            self.chatImagesLoading = []
            self.chatImageOrder = []
            self.persistCache()
        }
    }

    func openChat(_ chatID: String) async {
        currentChatID = chatID
        rememberRecentChat(chatID)
        // The client records the desired subscription even while offline and
        // replays it after reconnect; always tell it what the user is viewing.
        // The cached version and epoch let the desktop answer with a delta.
        let version = threadItems[chatID] != nil ? chatVersions[chatID] : nil
        do {
            try await client.openChat(chatID, haveVersion: version, syncEpoch: syncEpoch)
        } catch {
            setNotice(errorText(error))
            return
        }
        // The desktop also pushes settings after chat.open; fetching once
        // here covers a connection that came up between open and the push.
        if connection.isReady {
            if let settings = try? await client.chatSettings(chatID: chatID) {
                applyChatSettings(settings, chatID: chatID)
            }
        }
    }

    func closeChat() async {
        currentChatID = nil
        try? await client.closeChat()
    }

    /// Sends through the client. Text, images, or both are accepted; a send
    /// with neither is ignored. No optimistic row is inserted: the user
    /// message arrives with the next `chat` snapshot (spec §10.2).
    func send(
        _ raw: String,
        chatID: String,
        images: [ChatImageUpload] = []
    ) async -> Bool {
        let text = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !text.isEmpty || !images.isEmpty else { return false }
        guard connection.isReady else {
            setNotice("未连接 Mac，无法发送")
            return false
        }
        do {
            try await client.send(text: text, chatID: chatID, images: images)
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

    func sendKeys(runID: String, keys: [String]) async {
        guard connection.isReady else {
            setNotice("未连接 Mac，无法发送按键")
            return
        }
        do {
            try await client.sendKeys(runID: runID, keys: keys)
        } catch {
            setNotice(errorText(error))
        }
    }

    // MARK: - Chat settings

    func setChatModel(chatID: String, value: String) async {
        guard connection.isReady else {
            setNotice("未连接 Mac，无法切换模型")
            return
        }
        do {
            applyChatSettings(
                try await client.setChatModel(chatID: chatID, value: value),
                chatID: chatID
            )
        } catch {
            setNotice(errorText(error))
        }
    }

    func setChatEffort(chatID: String, value: String) async {
        guard connection.isReady else {
            setNotice("未连接 Mac，无法调整推理强度")
            return
        }
        do {
            applyChatSettings(
                try await client.setChatEffort(chatID: chatID, value: value),
                chatID: chatID
            )
        } catch {
            setNotice(errorText(error))
        }
    }

    func setChatPermission(chatID: String, value: String) async {
        guard connection.isReady else {
            setNotice("未连接 Mac，无法切换权限模式")
            return
        }
        do {
            applyChatSettings(
                try await client.setChatPermission(chatID: chatID, value: value),
                chatID: chatID
            )
        } catch {
            setNotice(errorText(error))
        }
    }

    private func applyChatSettings(_ settings: ChatSettingsPayload, chatID: String) {
        chatSettings[chatID] = settings
    }

    // MARK: - Git

    /// Reads one project's working-tree state. A second call while a read is
    /// in flight joins the first instead of queuing another git process.
    func loadGit(projectID: String) async {
        guard !projectID.isEmpty else { return }
        if gitStates[projectID]?.loading == true { return }
        var state = gitStates[projectID] ?? GitProjectState()
        guard connection.isReady else {
            state.loading = false
            state.error = "未连接 Mac"
            gitStates[projectID] = state
            return
        }
        state.loading = true
        state.error = nil
        gitStates[projectID] = state
        do {
            let status = try await client.gitStatus(projectID: projectID)
            state = gitStates[projectID] ?? state
            state.status = status
            state.error = nil
            state.loading = false
            gitStates[projectID] = state
        } catch {
            state = gitStates[projectID] ?? state
            state.error = errorText(error)
            state.loading = false
            gitStates[projectID] = state
        }
    }

    /// Reads one file's patch. The sheet calls this when it is presented.
    func loadGitDiff(projectID: String, entry: GitEntryPayload) async {
        guard !projectID.isEmpty else { return }
        let key = Self.gitDiffKey(projectID: projectID, path: entry.path)
        if gitDiffs[key]?.loading == true { return }
        var state = gitDiffs[key] ?? GitDiffState(entry: entry)
        state.entry = entry
        state.error = nil
        guard connection.isReady else {
            state.loading = false
            state.error = "未连接 Mac"
            gitDiffs[key] = state
            return
        }
        state.loading = true
        gitDiffs[key] = state
        do {
            state.diff = try await client.gitDiff(projectID: projectID, entry: entry)
        } catch {
            state.error = errorText(error)
        }
        state.loading = false
        gitDiffs[key] = state
    }

    nonisolated static func gitDiffKey(projectID: String, path: String) -> String {
        "\(projectID)\u{1F}\(path)"
    }

    // MARK: - Images

    nonisolated static func chatImageKey(chatID: String, itemID: String, index: Int) -> String {
        "\(chatID)\u{1F}\(itemID)\u{1F}\(index)"
    }

    /// Fetches one picture lazily. A cached or in-flight key returns at once;
    /// a failure stays quiet and leaves the placeholder in place, and the next
    /// view appearance retries.
    func loadChatImage(chatID: String, itemID: String, index: Int) async {
        let key = Self.chatImageKey(chatID: chatID, itemID: itemID, index: index)
        guard chatImages[key] == nil, !chatImagesLoading.contains(key) else { return }
        // A request made while the connection is down would fail quietly and
        // leave the placeholder forever; the tile's task re-runs on reconnect.
        guard connection.isReady else { return }
        chatImagesLoading.insert(key)
        defer { chatImagesLoading.remove(key) }
        do {
            let image = try await client.chatImage(chatID: chatID, itemID: itemID, index: index)
            guard let data = image.data, !data.isEmpty else { return }
            storeChatImage(data, key: key)
        } catch {
            // The thumbnail placeholder already communicates the failure.
        }
    }

    private func storeChatImage(_ data: Data, key: String) {
        if chatImages[key] == nil {
            chatImageOrder.append(key)
        }
        chatImages[key] = data
        while chatImageOrder.count > Self.chatImageLimit {
            let evicted = chatImageOrder.removeFirst()
            chatImages.removeValue(forKey: evicted)
        }
    }

    func watchTerminal(runID: String) async {
        do {
            _ = try await client.watchTerminal(runID: runID)
        } catch {
            setNotice(errorText(error))
        }
    }

    func unwatchTerminal() async {
        try? await client.unwatchTerminal()
    }

    // MARK: - Personal shell

    /// Quietly refreshes the entry row's projection. A failure leaves the
    /// last known state in place and raises no notice.
    func refreshShellStatus() async {
        guard connection.isReady else { return }
        guard let status = try? await client.shellStatus() else { return }
        applyShellStatus(status)
    }

    /// `shell.watch` answers with both the state projection and the screen
    /// text, so one call fills the whole view. Offline it records the
    /// subscription; the client replays it after reconnect.
    func watchShell() async {
        shellWatched = true
        do {
            let payload = try await client.shellWatch()
            // Offline the client answers with an empty projection; applying
            // it would erase the last screen, so only a live answer lands.
            guard connection.isReady else { return }
            guard !payload.state.isEmpty || !payload.text.isEmpty else { return }
            applyShell(payload)
        } catch {
            setNotice(errorText(error))
        }
    }

    func unwatchShell() async {
        shellWatched = false
        try? await client.shellUnwatch()
    }

    func startShell() async {
        guard connection.isReady else {
            setNotice("未连接 Mac，无法启动 Shell")
            return
        }
        do {
            applyShellStatus(try await client.shellStart())
        } catch {
            setNotice(errorText(error))
        }
    }

    func restartShell() async {
        guard connection.isReady else {
            setNotice("未连接 Mac，无法重启 Shell")
            return
        }
        do {
            applyShellStatus(try await client.shellRestart())
        } catch {
            setNotice(errorText(error))
        }
    }

    /// Sends one command. Whitespace-only input is ignored quietly; the raw
    /// text is kept so leading spaces reach the shell unchanged.
    @discardableResult
    func sendShellInput(_ text: String, enter: Bool) async -> Bool {
        guard !text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty else {
            return false
        }
        guard connection.isReady else {
            setNotice("未连接 Mac，无法发送命令")
            return false
        }
        do {
            try await client.shellInput(text: text, enter: enter)
            lastSync = now()
            return true
        } catch {
            setNotice(errorText(error))
            return false
        }
    }

    func sendShellKeys(_ keys: [String]) async {
        guard !keys.isEmpty else { return }
        guard connection.isReady else {
            setNotice("未连接 Mac，无法发送按键")
            return
        }
        do {
            try await client.shellKeys(keys: keys)
        } catch {
            setNotice(errorText(error))
        }
    }

    private func applyShell(_ payload: ShellTextPayload) {
        // The desktop caps the screen tail at 64 KiB; keep the same bound if
        // a malformed frame ever carries more.
        shellText = String(payload.text.suffix(Self.shellTextLimit))
        applyShellStatus(payload.statusPayload)
    }

    private func applyShellStatus(_ status: ShellStatusPayload) {
        shellStatus = status
    }

    static let shellTextLimit = 64 * 1024

    func dismissNotice() {
        notice = nil
    }

    private func setNotice(_ text: String) {
        notice = text
    }

    // MARK: - Cache

    private func rememberRecentChat(_ chatID: String) {
        recentChatIDs.removeAll { $0 == chatID }
        recentChatIDs.insert(chatID, at: 0)
        if recentChatIDs.count > LocalCache.chatLimit {
            recentChatIDs.removeLast(recentChatIDs.count - LocalCache.chatLimit)
        }
        persistCache()
    }

    /// Snapshots the current state into the debounced writer. Only the most
    /// recently opened threads are stored; other chats keep their list row
    /// but not their transcript.
    private func persistCache() {
        let recent = Array(recentChatIDs.prefix(LocalCache.chatLimit))
        var cachedThreads: [String: CachedThread] = [:]
        var versions: [String: UInt64] = [:]
        for chatID in recent {
            guard let items = threadItems[chatID] else { continue }
            cachedThreads[chatID] = CachedThread(items: items)
            if let version = chatVersions[chatID] {
                versions[chatID] = version
            }
        }
        cache.scheduleSave(LocalCacheState(
            chats: cachedChats,
            projects: cachedProjects,
            threads: cachedThreads,
            chatVersions: versions,
            recentChatIDs: recent,
            syncEpoch: syncEpoch
        ))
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
