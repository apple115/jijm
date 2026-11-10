import Foundation
import Observation
import UIKit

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
    /// Direct or relay transport behind the ready connection; nil while not
    /// connected.
    private(set) var connectionPath: ConnectionPath?
    private(set) var lastSync: Date?
    private(set) var pairing: JijmPairing?
    /// True while a pairing link is being saved and the first connection
    /// attempt runs. The pairing sheet reads it so a link delivered by the
    /// system camera and a pasted link show the same progress state.
    private(set) var pairingInFlight = false
    private(set) var currentChatID: String?
    private(set) var terminalTexts: [String: String] = [:]
    /// Latest personal-shell projection. The text is kept across transient
    /// disconnects; the state only moves when the desktop reports one.
    private(set) var shellStatus: ShellStatusPayload?
    private(set) var shellText: String = ""
    private(set) var shellWatched = false
    private(set) var notice: String?
    /// Preferences key shared by the Settings toggle and the notifier.
    static let notificationsKey = "jijm.notifications"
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
    /// The desktop application version reported by hello.
    private(set) var serverVersion: String?

    // MARK: Computer
    /// Windows from the last `computer.windows` answer.
    private(set) var computerWindows: [ComputerWindowPayload] = []
    /// The shared mirror's desktop projection, or nil while disconnected.
    private(set) var computerState: ComputerStatePayload?
    /// The newest frame. JPEG frames carry a decoded image; H.264 frames carry
    /// the access unit for `ComputerVideoView` to decode on its own.
    private(set) var computerFrame: ComputerDisplayFrame?
    private(set) var computerFrameSeq: UInt64 = 0
    /// When the newest frame was applied. The page compares it against the
    /// wall clock to tell a paused mirror from a live one.
    private(set) var computerFrameAt: Date?
    /// When the current watch began. The page measures a missing first frame
    /// against this so a stream that never starts cannot spin forever.
    private(set) var computerWatchStartedAt: Date?
    private(set) var computerSelectedWindowID: UInt32?
    private(set) var computerProfile: String
    private(set) var computerProfileManual: Bool
    /// The profile actually sent with watch; cellular `auto` falls back to
    /// `saver` and the status row says so.
    private(set) var computerEffectiveProfile: String
    /// True while this page wants frames. A connection drop does not clear it;
    /// leaving the page or a failed watch does.
    private(set) var computerWatchDesired = false
    private(set) var computerWatching = false
    private(set) var computerWindowsLoading = false
    /// Set when the page leaves while it was watching, so returning (or
    /// foregrounding) resumes the remembered window even after the desktop
    /// released the shared mirror. Cleared on the next watch.
    private var computerResumeWindowID: UInt32?
    /// Bumped on every watch and teardown. A response that lands after a newer
    /// intent must not overwrite the state that intent produced.
    private var computerWatchGeneration = 0

    static let computerProfiles = ["auto", "sharp", "saver"]

    private static let computerProfileKey = "jijm.computer.profile"
    private static let computerProfileManualKey = "jijm.computer.profileManual"

    private let client: any JijmClientProtocol
    private let now: () -> Date
    private let calendar: Calendar
    private let cache: LocalCache
    private let defaults: UserDefaults
    private var eventsTask: Task<Void, Never>?

    /// Raw item payloads behind `threads`, kept so the cache stores protocol
    /// data and deltas can merge without re-projection loss.
    private var threadItems: [String: [ChatItemPayload]] = [:]
    private var cachedChats: ChatsEventPayload?
    private var cachedProjects: ProjectsEventPayload?
    private var recentChatIDs: [String] = []
    /// Whether the app is in the foreground. A pending card that arrives while
    /// the app is active is already on screen; only background arrivals alert.
    private var appIsActive = true
    /// The last attention state per chat, so a repeated chats event does not
    /// post the same local notification twice.
    private var seenAttention: [String: ChatAttention] = [:]

    private enum ChatAttention: Equatable {
        case approval
        case answer
    }
    /// Insertion order of `chatImages`, used to evict the oldest entry.
    private var chatImageOrder: [String] = []

    static let chatImageLimit = 32

    init(
        client: any JijmClientProtocol = JijmClient(),
        now: @escaping () -> Date = Date.init,
        calendar: Calendar = .current,
        cache: LocalCache = LocalCache(),
        defaults: UserDefaults = .standard
    ) {
        self.client = client
        self.now = now
        self.calendar = calendar
        self.cache = cache
        self.defaults = defaults
        let storedProfile = defaults.string(forKey: Self.computerProfileKey)
        let profile = storedProfile.flatMap {
            Self.computerProfiles.contains($0) ? $0 : nil
        } ?? "auto"
        self.computerProfile = profile
        self.computerProfileManual = defaults.bool(forKey: Self.computerProfileManualKey)
        self.computerEffectiveProfile = profile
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
                refreshConnectionPath()
            } else {
                connectionPath = nil
                // Both projections describe the live desktop; do not show
                // them as current while the connection is down. The last
                // computer frame and the chosen window stay for offline use.
                chatSettings.removeAll()
                gitStates.removeAll()
                gitDiffs.removeAll()
                computerState = nil
                computerWatching = false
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
            if let version = payload.serverVersion {
                serverVersion = version
            }
            if let epoch = payload.syncEpoch, epoch != syncEpoch {
                syncEpoch = epoch
                persistCache()
            }
            lastSync = now()
        case .notice(let payload):
            notice = payload.text
        case .chatSettings(let payload):
            applyChatSettings(payload.settings, chatID: payload.chatID)
        case .computerState(let payload):
            applyComputerState(payload)
        case .computerFrame(let frame):
            applyComputerFrame(frame)
        case .unknown:
            break
        }
    }

    /// The client knows which candidate won; read it once per ready state so
    /// Settings can label the path without a second event type.
    private func refreshConnectionPath() {
        Task { [weak self] in
            guard let self else { return }
            let path = await self.client.currentConnectionPath()
            guard self.connection.isReady else { return }
            self.connectionPath = path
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
                needsAnswer: dto.needsAnswer ?? false,
                runID: dto.runIDs?.first,
                projectID: dto.projectID ?? "",
                updatedMS: dto.updatedMS ?? 0
            )
        }
        notifyNewAttention(mapped, cacheRestore: cacheRestore)
        chats = mapped.sorted { $0.updatedMS > $1.updatedMS }
        rebuildFilters()
        if cacheRestore {
            return
        }
        lastSync = current
        persistCache()
    }

    /// Posts a local notification only when a chat moves from “nothing to do”
    /// (or a different kind of card) to a pending approval/question while the
    /// app is in the background. iOS may suspend the app after a short while;
    /// the Settings copy says so instead of promising push delivery.
    private func notifyNewAttention(_ mapped: [ChatSummary], cacheRestore: Bool) {
        var current: [String: ChatAttention] = [:]
        for chat in mapped where chat.needsApproval {
            current[chat.id] = chat.needsAnswer ? .answer : .approval
        }
        let previous = seenAttention
        seenAttention = current
        guard !cacheRestore,
              !appIsActive,
              defaults.bool(forKey: Self.notificationsKey) else { return }
        for chat in mapped {
            guard let kind = current[chat.id], previous[chat.id] != kind else { continue }
            AttentionNotifications.shared.post(
                chatID: chat.id,
                title: chat.title,
                needsAnswer: kind == .answer
            )
        }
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
                cwd: dto.cwd ?? "",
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
            if let questions = item.questions, !questions.isEmpty {
                kind = .question
            } else {
                kind = .approval(
                    command: item.text ?? "",
                    hint: item.permissionNote ?? item.permissionError ?? ""
                )
            }
        default:
            kind = .system(item.text ?? "")
        }
        return ChatMessage(
            id: item.id,
            kind: kind,
            permissionID: item.permissionID,
            permissionState: item.permissionState.flatMap(ApprovalState.init(rawValue:)),
            images: item.images ?? [],
            questions: item.questions ?? [],
            questionAnswers: item.questionAnswers ?? [:]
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
            await self?.refresh()
        }
    }

    /// Re-reads the pairing, asks the client to connect or verify the live
    /// connection, and applies the settled state. Pull-to-refresh on the runs
    /// page awaits this; `connect()` is the fire-and-forget form.
    func refresh() async {
        pairing = await client.currentPairing()
        await client.connect()
        connection = await client.currentState()
        if connection.isReady {
            lastSync = now()
        }
    }

    /// Tracks foreground/background so attention arrivals only raise a local
    /// notification while the person is not already looking at the app.
    func setAppActive(_ active: Bool) {
        appIsActive = active
    }

    func disconnect() {
        Task { [weak self] in
            guard let self else { return }
            await self.client.disconnect()
            self.connection = await self.client.currentState()
        }
    }

    func pair(with pairing: JijmPairing) async -> Bool {
        pairingInFlight = true
        defer { pairingInFlight = false }
        do {
            try await client.pair(with: pairing)
            self.pairing = pairing
            await client.connect()
            connection = await client.currentState()
            // Saving the link can succeed while the first connection attempt
            // still fails; the caller needs the real result, not the save.
            return connection.isReady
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
            self.seenAttention = [:]
            self.chatSettings = [:]
            self.gitStates = [:]
            self.gitDiffs = [:]
            self.chatImages = [:]
            self.chatImagesLoading = []
            self.chatImageOrder = []
            self.computerWindows = []
            self.computerState = nil
            self.computerFrame = nil
            self.computerFrameSeq = 0
            self.computerFrameAt = nil
            self.computerWatchStartedAt = nil
            self.computerSelectedWindowID = nil
            self.computerWatchDesired = false
            self.computerWatching = false
            self.computerResumeWindowID = nil
            self.computerEffectiveProfile = self.computerProfile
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

    /// Submits a question card's answers. The card is not settled locally:
    /// the next chat delta carries the desktop's authoritative state.
    func answerQuestion(
        chatID: String,
        permissionID: Int,
        answers: [String: String]
    ) async {
        guard connection.isReady else {
            setNotice("未连接 Mac，无法回答")
            return
        }
        do {
            try await client.answerQuestion(
                chatID: chatID,
                permissionID: permissionID,
                answers: answers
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

    // MARK: - Computer

    /// The window row and picker show this. It prefers the freshest window
    /// list, then the desktop's mirrored window.
    var computerSelection: ComputerWindowPayload? {
        if let id = computerSelectedWindowID {
            if let window = computerWindows.first(where: { $0.id == id }) {
                return window
            }
            if let window = computerState?.window, window.id == id {
                return window
            }
        }
        return computerState?.window
    }

    /// True when `auto` was silently downgraded for a metered network.
    var computerShowsCellularSaver: Bool {
        computerProfile == "auto"
            && !computerProfileManual
            && computerEffectiveProfile == "saver"
    }

    /// Reads the window list. Also folds its permissions/status into the state
    /// when no live state push has arrived yet, and adopts the desktop's
    /// mirrored window without starting a stream.
    func refreshComputerWindows() async {
        guard connection.isReady else { return }
        if computerWindowsLoading { return }
        computerWindowsLoading = true
        defer { computerWindowsLoading = false }
        do {
            let result = try await client.computerWindows()
            computerWindows = result.windows
            let watching = computerState?.watching ?? computerWatching
            computerState = ComputerStatePayload(
                watching: watching,
                mirrored: result.mirrored != nil,
                window: result.mirrored,
                permissions: result.permissions,
                status: result.status
            )
            if computerSelectedWindowID == nil, let mirrored = result.mirrored {
                // Show the desktop's current mirror; the user still taps to
                // start watching, so opening the tab costs no bandwidth.
                computerSelectedWindowID = mirrored.id
            }
        } catch {
            setNotice(errorText(error))
        }
    }

    /// Watches one window through this phone connection. The desktop keeps
    /// the shared mirror and re-encodes with the profile sent here.
    func watchComputer(windowID: UInt32) async {
        guard connection.isReady else {
            setNotice("未连接 Mac，无法观看窗口")
            return
        }
        computerWatchGeneration += 1
        let generation = computerWatchGeneration
        computerSelectedWindowID = windowID
        computerWatchDesired = true
        computerResumeWindowID = nil
        // A new watch re-arms the encoder: the old picture belongs to the
        // previous stream, and seq may restart at 1.
        computerFrame = nil
        computerFrameAt = nil
        computerWatchStartedAt = now()
        computerFrameSeq = 0
        let effective = await effectiveComputerProfile()
        guard generation == computerWatchGeneration else { return }
        do {
            let state = try await client.computerWatch(
                windowID: windowID,
                profile: effective
            )
            // A newer watch (or a teardown) already owns the stream; this
            // response describes intent that is no longer current.
            guard generation == computerWatchGeneration else { return }
            computerEffectiveProfile = effective
            applyComputerState(state)
        } catch {
            guard generation == computerWatchGeneration else { return }
            computerWatchDesired = false
            computerWatching = false
            setNotice(errorText(error))
        }
    }

    /// Re-lists the windows and re-arms the selected window's stream. The
    /// refresh button uses this: re-listing alone leaves a stalled mirror
    /// stalled. A real teardown before the new watch matters: a re-watch keeps
    /// the desktop's shared encoder alive, and an encoder that is already
    /// running may not start the new watcher on an IDR, leaving a fresh
    /// watcher gated out. Unwatching first lets the last watcher close that
    /// encoder, so the following watch builds a new one whose first frame is
    /// always an IDR. Deliberately bypasses `unwatchComputer()` so the page
    /// keeps its watch intent and resume state.
    func refreshComputer() async {
        guard connection.isReady, !computerWindowsLoading else { return }
        await refreshComputerWindows()
        guard connection.isReady, let windowID = computerSelectedWindowID else {
            return
        }
        // Any watch response still in flight belongs to the stream being torn
        // down; it must not restore that stream after the teardown.
        computerWatchGeneration += 1
        try? await client.computerUnwatch()
        await watchComputer(windowID: windowID)
    }

    /// Stops this connection's stream. The desktop keeps the shared mirror
    /// when its own panel is showing it; the server owns that lease.
    func unwatchComputer() async {
        if computerWatchDesired || computerWatching {
            computerResumeWindowID = computerSelectedWindowID
        }
        computerWatchDesired = false
        computerWatching = false
        computerState = computerState?.notWatching
        // A watch response still in flight was for the stream being torn
        // down; it must not restore `watching` after this.
        computerWatchGeneration += 1
        // A page that came back while this delayed leave was queued has
        // already started a newer watch. Yield once so that watch can claim
        // the flags, then skip the request instead of killing it.
        await Task.yield()
        guard !computerWatchDesired, !computerWatching else {
            computerResumeWindowID = nil
            return
        }
        try? await client.computerUnwatch()
    }

    /// Re-arms a watch after reconnect while the page is still visible and
    /// the user had asked to watch before the drop.
    func resumeComputerWatch() async {
        guard connection.isReady,
              computerWatchDesired,
              let windowID = computerSelectedWindowID else {
            return
        }
        await watchComputer(windowID: windowID)
    }

    /// Page appearance: refresh the list, then resume the window this page was
    /// watching (or one the desktop is still mirroring) per spec §11.1.
    func computerPageAppeared() async {
        await refreshComputerWindows()
        guard connection.isReady else { return }
        if computerWatchDesired, let windowID = computerSelectedWindowID {
            await watchComputer(windowID: windowID)
            return
        }
        if let windowID = computerResumeWindowID {
            // Returning after leaving/backgrounding: resume the window the
            // user had been watching. The desktop already dropped the shared
            // mirror on unwatch, so `mirrored` alone cannot identify it.
            await watchComputer(windowID: windowID)
            return
        }
        if let selected = computerSelectedWindowID,
           let mirrored = computerState?.window,
           mirrored.id == selected,
           computerState?.mirrored == true {
            await watchComputer(windowID: selected)
        }
    }

    /// Persists the quality choice. Choosing `auto` re-enables the cellular
    /// saver fallback; `sharp` and `saver` count as manual choices.
    func setComputerProfile(_ value: String) {
        guard Self.computerProfiles.contains(value) else { return }
        computerProfile = value
        computerProfileManual = value != "auto"
        computerEffectiveProfile = value
        defaults.set(value, forKey: Self.computerProfileKey)
        defaults.set(computerProfileManual, forKey: Self.computerProfileManualKey)
        guard computerWatchDesired,
              connection.isReady,
              let windowID = computerSelectedWindowID else {
            return
        }
        Task { [weak self] in
            await self?.watchComputer(windowID: windowID)
        }
    }

    func sendComputerClick(
        x: Double,
        y: Double,
        button: String = "left",
        clicks: Int = 1
    ) async {
        guard connection.isReady else {
            setNotice("未连接 Mac，无法发送点击")
            return
        }
        do {
            try await client.computerClick(
                x: x,
                y: y,
                button: button,
                clicks: clicks
            )
        } catch {
            setNotice(errorText(error))
        }
    }

    func sendComputerScroll(
        x: Double,
        y: Double,
        dx: Double,
        dy: Double
    ) async {
        guard connection.isReady else { return }
        do {
            try await client.computerScroll(x: x, y: y, dx: dx, dy: dy)
        } catch {
            setNotice(errorText(error))
        }
    }

    /// Sends typed text. The caller has already trimmed empty input; Enter is
    /// a separate key-bar action.
    @discardableResult
    func sendComputerText(_ text: String) async -> Bool {
        guard !text.isEmpty else { return false }
        guard text.utf8.count <= Self.computerTypeLimit else {
            setNotice("一次最多输入 \(Self.computerTypeLimit) 字节")
            return false
        }
        guard connection.isReady else {
            setNotice("未连接 Mac，无法输入文字")
            return false
        }
        do {
            try await client.computerType(text: text, enter: false)
            return true
        } catch {
            setNotice(errorText(error))
            return false
        }
    }

    func sendComputerKeys(_ keys: [String]) async {
        guard !keys.isEmpty else { return }
        guard connection.isReady else {
            setNotice("未连接 Mac，无法发送按键")
            return
        }
        do {
            try await client.computerKeys(keys)
        } catch {
            setNotice(errorText(error))
        }
    }

    static let computerTypeLimit = 512

    private func applyComputerState(_ payload: ComputerStatePayload) {
        if let window = payload.window,
           let selected = computerSelectedWindowID,
           selected != window.id {
            // The desktop or an MCP call switched the shared mirror; follow
            // it and wait for the new window's first frame.
            computerFrame = nil
            computerFrameSeq = 0
        }
        computerState = payload
        computerWatching = payload.watching
        switch (payload.watching, payload.mirrored) {
        case (true, true):
            // The server confirms this connection is streaming, so keep the
            // intent even if a stale push raced the watch response.
            computerWatchDesired = true
        case (false, false):
            // Idle, or the state push that follows our own unwatch. Keep
            // `computerResumeWindowID`: it tells a returning page which
            // window to resume.
            computerWatchDesired = false
        case (true, false):
            // Watching, but the desktop (or MCP) stopped the shared mirror.
            // Follow it instead of quietly starting the old window later.
            computerWatchDesired = false
            computerResumeWindowID = nil
            computerWatching = false
        case (false, true):
            // The desktop is mirroring for its own panel. Do not treat that
            // as this phone's watch.
            computerWatchDesired = false
        }
        if let window = payload.window {
            computerSelectedWindowID = window.id
        }
    }

    private func applyComputerFrame(_ event: ComputerFrameEvent) {
        let header = event.header
        guard header.seq > computerFrameSeq else { return }
        computerFrameSeq = header.seq
        computerFrameAt = now()
        guard !header.isVideo else {
            computerFrame = ComputerDisplayFrame(
                header: header,
                image: nil,
                data: event.data
            )
            return
        }
        let seq = header.seq
        let data = event.data
        Task { [weak self] in
            let image = await Task.detached(priority: .userInitiated) {
                UIImage(data: data)
            }.value
            guard let self, self.computerFrameSeq == seq, let image else { return }
            self.computerFrame = ComputerDisplayFrame(
                header: header,
                image: image,
                data: data
            )
        }
    }

    private func effectiveComputerProfile() async -> String {
        guard computerProfile == "auto", !computerProfileManual else {
            return computerProfile
        }
        return await client.currentNetworkIsExpensive() ? "saver" : "auto"
    }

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
            case "no_window": return "没有镜像窗口"
            case "relay_computer_off": return "中转模式下未开启电脑画面"
            case "permission": return error.message ?? "缺少 Mac 权限"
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

    /// Marketing version and build from the app bundle, e.g. "0.1.1 (4)".
    /// A missing bundle value keeps the UI's placeholder instead of an
    /// empty string.
    var appVersionText: String {
        let version = Bundle.main.object(forInfoDictionaryKey: "CFBundleShortVersionString") as? String ?? "—"
        let build = Bundle.main.object(forInfoDictionaryKey: "CFBundleVersion") as? String ?? "—"
        return "\(version) (\(build))"
    }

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

/// The latest computer frame. JPEG frames arrive decoded; H.264 frames keep
/// the raw access unit for `ComputerVideoView` to decode with VideoToolbox.
struct ComputerDisplayFrame {
    let header: ComputerFrameHeaderPayload
    let image: UIImage?
    let data: Data

    var isVideo: Bool { header.isVideo }
    var size: CGSize { header.pixelSize }
}
