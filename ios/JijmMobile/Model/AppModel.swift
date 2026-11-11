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
    /// The last-used host, kept as the single pairing older views read.
    private(set) var pairing: JijmPairing?
    /// Every paired host in vault order. `pairing` is the last-used entry.
    private(set) var pairings: [JijmPairing] = []
    /// The settings projection: one row per paired host, in vault order.
    private(set) var hostEntries: [HostEntry] = []
    /// The host new chats default to, remembered across launches (spec 11.1).
    private(set) var lastUsedHostID: String?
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
    /// True when the local document directory could not be opened. Live
    /// events still project, but nothing is stored for offline use.
    private(set) var localDocsUnavailable = false
    /// Set after the first failed document write, so a full disk or a damaged
    /// store is reported once instead of failing silently on every event.
    private var localDocsWriteFailed = false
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

    /// The single injected client used by tests and previews. Production runs
    /// through `pool`, which owns one client per paired host.
    private let client: (any JijmClientProtocol)?
    /// One client and one sync session per host (spec 8.1, 8.4).
    private let pool: HostPool?
    private let now: () -> Date
    private let calendar: Calendar
    /// The phone's durable document store; nil when it could not be opened.
    private let docs: LocalDocs?
    private let defaults: UserDefaults
    private var eventsTask: Task<Void, Never>?
    /// Runs one document sync session per ready state in single-client mode.
    /// The pool owns one coordinator per host in production.
    private var syncCoordinator: SyncCoordinator?
    /// Last-seen sync epoch per host, so a chat opens with the right epoch.
    private var syncEpochByHost: [String: String] = [:]
    /// The in-flight flush of queued local writes. One at a time keeps the
    /// host's chat order and avoids two sends racing on the same row.
    private var flushTask: Task<Void, Never>?
    /// Items this phone already sent during the current connection. The host
    /// dedupes by item id anyway; the set keeps a chat event from re-sending
    /// a row whose exec state has not reached this phone yet.
    private var flushedItemIDs: Set<String> = []
    /// Threads already hydrated from `docs`, so repeated view calls do not
    /// re-read and re-sort a document they have seen.
    private var loadedThreadIDs: Set<String> = []
    /// Whether the app is in the foreground. A pending card that arrives while
    /// the app is active is already on screen; only background arrivals alert.
    private var appIsActive = true
    /// The last attention state per chat, so a repeated chats event does not
    /// post the same local notification twice.
    private var seenAttention: [String: ChatAttention] = [:]
    /// In-flight attachment uploads, keyed by host and blob id. A repeated
    /// `blob.wanted` joins the first upload instead of sending the same
    /// bytes twice; the same bytes may still be wanted by another host.
    private var blobUploadsInFlight: Set<String> = []
    /// The last attachment upload queued per host. Chaining new work onto it
    /// keeps one connection to one transfer at a time: the host refuses more
    /// than four, and a burst would also starve the link.
    private var blobUploadTails: [String: Task<Void, Never>] = [:]
    /// Holds the fetched-blob notification token so `deinit` can unregister
    /// it without touching main-actor state.
    private final class NotificationToken: @unchecked Sendable {
        var value: NSObjectProtocol?
    }
    private let fetchedBlobsToken = NotificationToken()
    /// Holds the workspace-applied notification token, so a remote delete
    /// re-projects the running app instead of waiting for a relaunch.
    private let workspaceSyncToken = NotificationToken()

    private enum ChatAttention: Equatable {
        case approval
        case answer
    }
    /// Insertion order of `chatImages`, used to evict the oldest entry.
    private var chatImageOrder: [String] = []

    static let chatImageLimit = 32

    init(
        client: (any JijmClientProtocol)? = nil,
        pool: HostPool? = nil,
        now: @escaping () -> Date = Date.init,
        calendar: Calendar = .current,
        docs: LocalDocs? = nil,
        docsDirectory: URL? = nil,
        defaults: UserDefaults = .standard
    ) {
        self.client = client
        self.now = now
        self.calendar = calendar
        self.defaults = defaults
        let storedProfile = defaults.string(forKey: Self.computerProfileKey)
        let profile = storedProfile.flatMap {
            Self.computerProfiles.contains($0) ? $0 : nil
        } ?? "auto"
        self.computerProfile = profile
        self.computerProfileManual = defaults.bool(forKey: Self.computerProfileManualKey)
        self.computerEffectiveProfile = profile
        // `docsDirectory` is a test seam: production opens the default
        // Application Support directory. A failed open leaves the model
        // usable for live events and says offline storage is unavailable.
        let localDocs: LocalDocs?
        if let docs {
            localDocs = docs
        } else if let docsDirectory {
            localDocs = try? LocalDocs(directory: docsDirectory)
        } else {
            localDocs = try? LocalDocs()
        }

        // Production runs one client per paired host. Tests keep injecting a
        // single fake client so the existing view-state tests stay direct.
        let resolvedPool: HostPool?
        if let pool {
            resolvedPool = pool
        } else if client == nil {
            resolvedPool = HostPool(vault: KeychainHostVault(), docs: localDocs)
        } else {
            resolvedPool = nil
        }
        self.pool = resolvedPool
        self.docs = localDocs

        if let localDocs {
            if let warning = localDocs.loadWarning {
                self.notice = warning
            }
        } else {
            self.localDocsUnavailable = true
            self.notice = "本地文档不可用，离线内容不会保存"
        }

        if let resolvedPool {
            resolvedPool.onNotice = { [weak self] notice in
                Task { @MainActor [weak self] in
                    self?.setNotice(notice.text)
                }
            }
            pairings = resolvedPool.pairings
            pairing = resolvedPool.currentPairing()
            connection = resolvedPool.aggregateState
        }
        refreshHostState()

        // Restore synchronously: the chat list and projects should exist on
        // the first frame, before the event loop or the network does anything.
        restoreFromDocs()
        startEventLoop()
        fetchedBlobsToken.value = NotificationCenter.default.addObserver(
            forName: .jijmSyncSessionFetchedBlobs,
            object: nil,
            queue: .main
        ) { [weak self] note in
            let hostID = note.userInfo?["hostID"] as? String
            Task { @MainActor [weak self] in
                self?.refreshFetchedBlobs(hostID: hostID)
            }
        }
        workspaceSyncToken.value = NotificationCenter.default.addObserver(
            forName: .jijmSyncSessionAppliedWorkspace,
            object: nil,
            queue: .main
        ) { [weak self] _ in
            Task { @MainActor [weak self] in
                self?.applyWorkspaceProjection()
            }
        }
        if resolvedPool == nil, let localDocs, let client,
           let syncClient = client as? any SyncClient {
            syncCoordinator = SyncCoordinator(
                transport: syncClient,
                docs: localDocs,
                currentPairing: { [client] in await client.currentPairing() },
                onNotice: { [weak self] notice in
                    Task { @MainActor [weak self] in
                        self?.setNotice(notice.text)
                    }
                }
            )
        }
        if resolvedPool == nil, let client {
            Task { [weak self, client] in
                guard let self else { return }
                let state = await client.currentState()
                if self.connection == .unpaired, state != .unpaired {
                    self.connection = state
                }
                self.pairing = await client.currentPairing()
                if let pairing = self.pairing {
                    self.pairings = [pairing]
                }
                self.refreshHostState()
            }
        }
    }

    deinit {
        if let token = fetchedBlobsToken.value {
            NotificationCenter.default.removeObserver(token)
        }
        if let token = workspaceSyncToken.value {
            NotificationCenter.default.removeObserver(token)
        }
    }

    /// The client for a chat: its bound host, or the last-used host for an
    /// unbound chat. Single-client mode always answers with the injected fake.
    private func chatClient(_ chatID: String) -> (any JijmClientProtocol)? {
        if let pool {
            return pool.client(forChat: chatID)
        }
        return client
    }

    /// The client for host-wide calls (shell, computer, git, runs, new chat).
    private func globalClient() -> (any JijmClientProtocol)? {
        if let pool {
            return pool.lastUsedClient()
        }
        return client
    }

    /// Whether the host bound to this chat is ready. An unbound chat uses the
    /// aggregate state.
    private func isChatHostReady(_ chatID: String) -> Bool {
        guard let pool else { return connection.isReady }
        if let hostID = pool.hostID(forChat: chatID) {
            return pool.state(for: hostID).isReady
        }
        return connection.isReady
    }

    /// The hello epoch of the host that owns this chat.
    private func chatEpoch(_ chatID: String) -> String? {
        guard let pool, let hostID = pool.hostID(forChat: chatID) else {
            return syncEpoch
        }
        return syncEpochByHost[hostID] ?? syncEpoch
    }

    // MARK: - Hosts

    /// One row per paired host, projected from the pool in vault order. A
    /// single injected fake client gets a one-row projection from its pairing.
    private func refreshHostState() {
        if let pool {
            var projected = pool.entries
            if let docs {
                let snapshot = docs.workspaceSnapshot()
                for index in projected.indices {
                    if let name = snapshot.hosts[projected[index].id]?.name, !name.isEmpty {
                        projected[index].name = name
                    }
                    if let kind = snapshot.hosts[projected[index].id]?.kind, !kind.isEmpty {
                        projected[index].kind = kind
                    }
                }
            }
            hostEntries = projected
            lastUsedHostID = pool.lastUsedID ?? projected.first?.id
            return
        }
        guard let pairing else {
            hostEntries = []
            lastUsedHostID = nil
            return
        }
        hostEntries = [HostEntry(
            id: pairing.hostKey,
            name: singleHostName(pairing),
            kind: singleHostKind(pairing),
            state: connection
        )]
        lastUsedHostID = pairing.hostKey
    }

    private func singleHostName(_ pairing: JijmPairing) -> String {
        if let name = docs?.workspaceSnapshot().hosts[pairing.hostKey]?.name, !name.isEmpty {
            return name
        }
        if !pairing.deviceName.isEmpty { return pairing.deviceName }
        return pairing.hostKey
    }

    private func singleHostKind(_ pairing: JijmPairing) -> String {
        if let kind = docs?.workspaceSnapshot().hosts[pairing.hostKey]?.kind, !kind.isEmpty {
            return kind
        }
        return pairing.kind ?? "unknown"
    }

    /// Host entries for the new-chat picker; the projection is empty for one
    /// host so the existing one-tap flow stays (spec 11.1). Last used first.
    var newChatHostOptions: [HostEntry] {
        guard hostEntries.count > 1 else { return [] }
        guard let lastUsedHostID,
              let index = hostEntries.firstIndex(where: { $0.id == lastUsedHostID }) else {
            return hostEntries
        }
        var ordered = hostEntries
        let preferred = ordered.remove(at: index)
        ordered.insert(preferred, at: 0)
        return ordered
    }

    /// Name and live state for one chat's bound host. A phone placeholder is
    /// not a host and stays unlabeled.
    private func hostInfo(_ hostID: String) -> (name: String, online: Bool) {
        guard !hostID.isEmpty, hostID != docs?.deviceID else { return ("", true) }
        let name = hostEntries.first(where: { $0.id == hostID })?.name
            ?? docs?.workspaceSnapshot().hosts[hostID]?.name
            ?? hostID
        return (name, isHostOnline(hostID))
    }

    private func isHostOnline(_ hostID: String) -> Bool {
        guard !hostID.isEmpty else { return true }
        if let pool { return pool.state(for: hostID).isReady }
        return connection.isReady
    }

    /// Keeps every row's host state honest while hosts come and go.
    private func applyHostStatesToChats() {
        for index in chats.indices {
            let hostID = chats[index].hostID
            guard !hostID.isEmpty else { continue }
            chats[index].hostOnline = isHostOnline(hostID)
        }
    }

    /// Projects the workspace document into the list and project rows.
    /// Threads hydrate lazily through `messages(for:)`; both happen before any
    /// event arrives.
    private func restoreFromDocs() {
        guard let docs else { return }
        let snapshot = docs.workspaceSnapshot()

        projects = snapshot.projects
            .filter { !$0.value.deleted }
            .sorted { left, right in
                if left.value.createdAt != right.value.createdAt {
                    return left.value.createdAt < right.value.createdAt
                }
                return left.key < right.key
            }
            .map { (id, project) in
                // The phone's own host row describes the phone, not the
                // machine the project lives on; an unknown machine is honest,
                // its own hostname is not.
                let machine: String?
                if !project.hostId.isEmpty, project.hostId != docs.deviceID {
                    let hostName = snapshot.hosts[project.hostId]?.name ?? ""
                    machine = hostName.isEmpty ? project.hostId : hostName
                } else {
                    machine = nil
                }
                return ProjectSummary(
                    id: id,
                    name: project.name,
                    machine: machine,
                    path: project.path
                )
            }

        let mapped = snapshot.chats
            .filter { !$0.value.deleted }
            .map { (id, chat) -> ChatSummary in
                let updated = Date(timeIntervalSince1970: Double(chat.updatedAt) / 1000)
                let projectName: String
                if let project = snapshot.projects[chat.projectId], !project.name.isEmpty {
                    projectName = project.name
                } else {
                    projectName = chat.projectId
                }
                let hostID = chat.hostId == docs.deviceID ? "" : chat.hostId
                let host = hostInfo(hostID)
                return ChatSummary(
                    id: id,
                    title: chat.title.isEmpty ? "未命名对话" : chat.title,
                    project: projectName,
                    time: timeText(for: updated),
                    preview: Self.preview(chatID: id, docs: docs),
                    status: .idle,
                    day: dayGroup(for: updated),
                    needsApproval: false,
                    runID: nil,
                    projectID: chat.projectId,
                    updatedMS: chat.updatedAt,
                    hostID: hostID,
                    hostName: host.name,
                    hostOnline: host.online
                )
            }
        chats = mapped.sorted { $0.updatedMS > $1.updatedMS }
        rebuildFilters()
    }

    /// Re-projects the workspace after a sync session applied remote snapshot
    /// or ops. Rows that were deleted or are missing leave the list, their
    /// cached thread and per-chat state go, and a selection inside one of
    /// them is closed instead of leaving the reader in a dead chat.
    private func applyWorkspaceProjection() {
        guard let docs else { return }
        let snapshot = docs.workspaceSnapshot()
        restoreFromDocs()

        let live = Set(snapshot.chats.filter { !$0.value.deleted }.map(\.key))
        let dropped = Set(threads.keys).union(chatVersions.keys)
            .subtracting(live)
        for chatID in dropped {
            threads.removeValue(forKey: chatID)
            loadedThreadIDs.remove(chatID)
        }
        chatVersions = Dictionary(uniqueKeysWithValues:
            chatVersions.filter { live.contains($0.key) }
        )
        chatSettings = Dictionary(uniqueKeysWithValues:
            chatSettings.filter { live.contains($0.key) }
        )
        seenAttention = Dictionary(uniqueKeysWithValues:
            seenAttention.filter { live.contains($0.key) }
        )
        loadedThreadIDs = Set(loadedThreadIDs.filter { live.contains($0) })
        let prefixes = dropped.map { $0 + "\u{1F}" }
        chatImages = Dictionary(uniqueKeysWithValues:
            chatImages.filter { key, _ in
                !prefixes.contains { key.hasPrefix($0) }
            }
        )
        chatImagesLoading = Set(chatImagesLoading.filter { key in
            !prefixes.contains { key.hasPrefix($0) }
        })
        chatImageOrder.removeAll { key in
            prefixes.contains { key.hasPrefix($0) }
        }
        if let current = currentChatID, !live.contains(current) {
            currentChatID = nil
        }
        applyHostStatesToChats()
    }

    /// The last non-empty item text, first line only, for the list row.
    private static func preview(chatID: String, docs: LocalDocs) -> String {
        guard let items = try? docs.loadChatItems(chatID) else { return "" }
        for item in items.reversed() {
            guard !item.text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty else {
                continue
            }
            return previewLine(item.text)
        }
        return ""
    }

    private static func previewLine(_ text: String) -> String {
        let firstLine = text
            .split(separator: "\n", maxSplits: 1, omittingEmptySubsequences: false)
            .first
            .map(String.init) ?? ""
        return String(firstLine.trimmingCharacters(in: .whitespaces).prefix(80))
    }

    private func startEventLoop() {
        if let pool {
            eventsTask = Task { [weak self] in
                guard let self else { return }
                for await hostEvent in pool.events {
                    self.handle(hostEvent: hostEvent)
                }
            }
            return
        }
        guard let client else { return }
        eventsTask = Task { [weak self] in
            guard let self else { return }
            for await event in client.events {
                self.handle(event)
            }
        }
    }

    // MARK: - Event application

    /// Applies one host's event. Connection state is aggregated across hosts;
    /// chat events only land when the chat's workspace row names that host.
    func handle(hostEvent: HostEvent) {
        guard let pool else {
            handle(hostEvent.event)
            return
        }
        if case .state = hostEvent.event {
            // One host changing state moves the aggregate and that host's row
            // even when another host keeps the aggregate ready.
            applyConnectionState(pool.aggregateState)
            return
        }
        guard shouldApply(hostEvent.event, from: hostEvent.hostID) else { return }
        handle(hostEvent.event, from: hostEvent.hostID)
    }

    /// Internal so tests can drive events deterministically.
    func handle(_ event: ClientEvent, from hostID: String? = nil) {
        switch event {
        case .state(let state):
            applyConnectionState(state)
        case .chats(let payload):
            applyChats(payload, from: hostID)
        case .runs(let payload):
            applyRuns(payload, from: hostID)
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
            if let version = payload.serverVersion, isPrimaryHost(hostID) {
                serverVersion = version
            }
            if let epoch = payload.syncEpoch {
                syncEpochByHost[hostID ?? ""] = epoch
                if isPrimaryHost(hostID) {
                    syncEpoch = epoch
                }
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
        case .blobWanted(let ids):
            handleBlobWanted(ids, hostID: hostID)
        case .unknown:
            break
        }
    }

    private func applyConnectionState(_ state: ConnectionState) {
        connection = state
        if state.isReady {
            lastSync = now()
            refreshConnectionPath()
            startQueuedFlush()
            syncCoordinator?.connectionBecameReady()
        } else {
            // A new connection is a new chance to deliver a row whose earlier
            // reply was lost.
            flushedItemIDs.removeAll()
            connectionPath = nil
            // Both projections describe the live desktop; do not show them as
            // current while the connection is down. The last computer frame
            // and the chosen window stay for offline use.
            chatSettings.removeAll()
            gitStates.removeAll()
            gitDiffs.removeAll()
            computerState = nil
            computerWatching = false
        }
        refreshHostState()
        applyHostStatesToChats()
    }

    /// A chat event belongs to the host when its workspace row names that
    /// host. Unknown/unbound rows are accepted so the first event can create
    /// the projection.
    private func shouldApply(_ event: ClientEvent, from hostID: String) -> Bool {
        guard pool != nil else { return true }
        switch event {
        case .chat(let payload):
            return chatBelongs(payload.chatID, to: hostID)
        case .chatDelta(let payload):
            return chatBelongs(payload.chatID, to: hostID)
        case .chatSettings(let payload):
            return chatBelongs(payload.chatID, to: hostID)
        default:
            return true
        }
    }

    private func chatBelongs(_ chatID: String, to hostID: String?) -> Bool {
        guard pool != nil, let hostID else { return true }
        guard let rowHost = pool?.hostID(forChat: chatID) else { return true }
        return rowHost == hostID
    }

    /// App-level singletons (server version, sync epoch) follow the last-used
    /// host; a single-client event has no host id and always applies.
    private func isPrimaryHost(_ hostID: String?) -> Bool {
        guard let pool, let hostID else { return true }
        return hostID == pool.lastUsedID
    }

    /// The client knows which candidate won; read it once per ready state so
    /// Settings can label the path without a second event type.
    private func refreshConnectionPath() {
        Task { [weak self] in
            guard let self else { return }
            let path: ConnectionPath?
            if let pool = self.pool {
                guard let client = pool.readyClient() else {
                    self.connectionPath = nil
                    return
                }
                path = await client.currentConnectionPath()
            } else if let client = self.client {
                path = await client.currentConnectionPath()
            } else {
                self.connectionPath = nil
                return
            }
            guard self.connection.isReady else { return }
            self.connectionPath = path
        }
    }

    private func applyChats(_ payload: ChatsEventPayload, from hostID: String? = nil) {
        // A payload from one host must not tombstone rows another host owns,
        // so an omitted chat simply stays as it is.
        let dtos = payload.chats.filter { chatBelongs($0.id, to: hostID) }
        if let docs {
            for dto in dtos {
                do {
                    // A row this phone has not stored yet is bound to the host
                    // that delivered it; an existing row keeps its host.
                    try docs.upsertChat(
                        id: dto.id,
                        title: dto.title,
                        projectID: dto.projectID,
                        hostID: hostID,
                        updatedAt: dto.updatedMS
                    )
                    localDocsWriteFailed = false
                } catch {
                    noteLocalDocsWriteFailure()
                }
            }
        }
        let current = now()
        let storedHosts = docs?.workspaceSnapshot().chats
        let mapped = dtos.map { dto -> ChatSummary in
            let updated = dto.updatedMS.map { Date(timeIntervalSince1970: Double($0) / 1000) } ?? current
            let storedHostID = storedHosts?[dto.id]?.hostId ?? ""
            let rowHostID: String
            if !storedHostID.isEmpty, storedHostID != docs?.deviceID {
                rowHostID = storedHostID
            } else {
                rowHostID = hostID ?? ""
            }
            let host = hostInfo(rowHostID)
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
                updatedMS: dto.updatedMS ?? 0,
                hostID: rowHostID,
                hostName: host.name,
                hostOnline: host.online
            )
        }
        notifyNewAttention(mapped)
        if pool != nil {
            // Each host owns its rows; merge so one host's list cannot erase
            // another host's chats.
            var merged = chats
            for summary in mapped {
                if let index = merged.firstIndex(where: { $0.id == summary.id }) {
                    merged[index] = summary
                } else {
                    merged.append(summary)
                }
            }
            chats = merged.sorted { $0.updatedMS > $1.updatedMS }
        } else {
            chats = mapped.sorted { $0.updatedMS > $1.updatedMS }
        }
        rebuildFilters()
        lastSync = current
    }

    /// Posts a local notification only when a chat moves from “nothing to do”
    /// (or a different kind of card) to a pending approval/question while the
    /// app is in the background. iOS may suspend the app after a short while;
    /// the Settings copy says so instead of promising push delivery.
    private func notifyNewAttention(_ mapped: [ChatSummary]) {
        var current: [String: ChatAttention] = [:]
        for chat in mapped where chat.needsApproval {
            current[chat.id] = chat.needsAnswer ? .answer : .approval
        }
        let previous = seenAttention
        seenAttention = current
        guard !appIsActive,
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

    private func applyProjects(_ payload: ProjectsEventPayload) {
        if let docs {
            for dto in payload.projects {
                do {
                    try docs.upsertProject(id: dto.id, name: dto.name, path: dto.path)
                    localDocsWriteFailed = false
                } catch {
                    noteLocalDocsWriteFailure()
                }
            }
        }
        let mapped = payload.projects.map {
            ProjectSummary(id: $0.id, name: $0.name, machine: $0.machine, path: $0.path)
        }
        if pool != nil {
            var merged = projects
            for project in mapped {
                if let index = merged.firstIndex(where: { $0.id == project.id }) {
                    merged[index] = project
                } else {
                    merged.append(project)
                }
            }
            projects = merged
        } else {
            projects = mapped
        }
        rebuildFilters()
        lastSync = now()
    }

    private func applyRuns(_ payload: RunsEventPayload, from hostID: String? = nil) {
        let dtos = payload.runs.filter { dto in
            guard let chatID = dto.chatID, !chatID.isEmpty else { return true }
            return chatBelongs(chatID, to: hostID)
        }
        let mapped = dtos.map { dto in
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
        if pool != nil {
            var merged = runs
            for run in mapped {
                if let index = merged.firstIndex(where: { $0.id == run.id }) {
                    merged[index] = run
                } else {
                    merged.append(run)
                }
            }
            runs = merged
        } else {
            runs = mapped
        }
        lastSync = now()
    }

    private func applyChat(_ payload: ChatEventPayload) {
        persist(items: payload.items, chatID: payload.chatID)
        if payload.truncated == true {
            mergeChatWindow(payload)
        } else {
            var items = payload.items.map(Self.message(from:))
            // The snapshot is the host's document, which cannot hold a write it
            // has not consumed yet. Keep queued local rows in the projection.
            items.append(contentsOf: queuedLocalMessages(
                chatID: payload.chatID,
                excluding: Set(payload.items.map(\.id))
            ))
            threads[payload.chatID] = items
        }
        loadedThreadIDs.insert(payload.chatID)
        if let version = payload.version {
            chatVersions[payload.chatID] = version
        }
        currentChatID = payload.chatID
        lastSync = now()
        startQueuedFlush()
    }

    /// A truncated chat event carries only the host's newest window, not the
    /// whole thread. Merge it into the restored history instead of replacing:
    /// the older rows stay readable and a relaunch does not lose them.
    private func mergeChatWindow(_ payload: ChatEventPayload) {
        if !loadedThreadIDs.contains(payload.chatID) {
            loadThread(payload.chatID)
        }
        var items = threads[payload.chatID] ?? []
        var indexByID: [String: Int] = [:]
        for (index, item) in items.enumerated() {
            indexByID[item.id] = index
        }
        for item in payload.items {
            let message = Self.message(from: item)
            if let index = indexByID[item.id] {
                items[index] = message
            } else {
                indexByID[item.id] = items.count
                items.append(message)
            }
        }
        items.append(contentsOf: queuedLocalMessages(
            chatID: payload.chatID,
            excluding: Set(items.map(\.id))
        ))
        threads[payload.chatID] = items
    }

    /// Applies an incremental thread update. Items replace by ID, new IDs
    /// append in payload order, and removed IDs disappear from the projection
    /// only: the document model is grow-only, so stored history keeps them.
    /// A reset replaces the thread with the payload's full snapshot.
    private func applyChatDelta(_ payload: ChatDeltaPayload) {
        persist(items: payload.upsert, chatID: payload.chatID)
        let removed = Set(payload.remove)
        var items: [ChatMessage]
        if payload.reset {
            items = payload.upsert
                .filter { !removed.contains($0.id) }
                .map(Self.message(from:))
            // A reset replaces the projection with the host's view; a queued
            // local write is absent from it until the desktop consumes it.
            items.append(contentsOf: queuedLocalMessages(
                chatID: payload.chatID,
                excluding: Set(payload.upsert.map(\.id)).union(removed)
            ))
        } else {
            if !loadedThreadIDs.contains(payload.chatID) {
                loadThread(payload.chatID)
            }
            items = threads[payload.chatID] ?? []
            var indexByID: [String: Int] = [:]
            for (index, item) in items.enumerated() {
                indexByID[item.id] = index
            }
            for item in payload.upsert {
                let message = Self.message(from: item)
                if let index = indexByID[item.id] {
                    items[index] = message
                } else {
                    indexByID[item.id] = items.count
                    items.append(message)
                }
            }
            if !removed.isEmpty {
                items.removeAll { removed.contains($0.id) }
            }
        }
        threads[payload.chatID] = items
        loadedThreadIDs.insert(payload.chatID)
        chatVersions[payload.chatID] = payload.version
        currentChatID = payload.chatID
        lastSync = now()
        startQueuedFlush()
    }

    /// Upload bookkeeping is private to the event path; tests read it to
    /// wait for a failed transfer to clear before firing the retry event.
    var blobUploadsInFlightCount: Int { blobUploadsInFlight.count }

    /// The host is parked on an item whose attachment bytes it lacks (spec
    /// 9). Upload the ids this phone holds; a repeated event or a busy id
    /// joins the transfer already running. Failures only log: the next
    /// reconnect or sync asks again, and the event stream stays alive.
    private func handleBlobWanted(_ ids: [String], hostID: String?) {
        guard let docs, !ids.isEmpty else { return }
        let client: (any JijmClientProtocol)?
        if let pool, let hostID {
            client = pool.client(forHost: hostID)
        } else {
            client = self.client ?? pool?.lastUsedClient()
        }
        guard let blobClient = client as? any BlobClient else { return }
        let hostKey = hostID ?? ""
        for id in ids {
            let uploadKey = Self.blobUploadKey(host: hostKey, id: id)
            guard !blobUploadsInFlight.contains(uploadKey),
                  (try? docs.blobs.has(id)) == true else { continue }
            blobUploadsInFlight.insert(uploadKey)
            let previous = blobUploadTails[hostKey]
            let task = Task.detached(priority: .utility) {
                [weak self, docs, blobClient, previous] in
                // One transfer at a time per host: the host refuses more
                // than four, and a burst would also starve the link.
                await previous?.value
                do {
                    let bytes = try await BlobUpload.upload(
                        id: id, docs: docs, client: blobClient
                    )
                    ConnectionLog.shared.info(
                        "blob upload complete id=\(id) bytes=\(bytes)"
                    )
                } catch {
                    ConnectionLog.shared.error(
                        "blob upload failed id=\(id) error=\(String(describing: error))"
                    )
                }
                await MainActor.run { [weak self] in
                    self?.blobUploadsInFlight.remove(uploadKey)
                }
            }
            blobUploadTails[hostKey] = task
        }
    }

    /// One key per host and content id: the hash alone is not enough, because
    /// two hosts can need the same bytes while the first upload runs.
    private static func blobUploadKey(host: String, id: String) -> String {
        "\(host)\u{0}\(id)"
    }

    /// A sync session stored new attachment bytes. Re-project the affected
    /// chats and reload their picture tiles through the existing BlobStore
    /// fallback, so an already-open thread shows the image without a
    /// reconnect.
    private func refreshFetchedBlobs(hostID: String?) {
        guard let docs else { return }
        let snapshot = docs.workspaceSnapshot()
        for (chatID, meta) in snapshot.chats where !meta.deleted {
            if let hostID, !hostID.isEmpty, meta.hostId != hostID { continue }
            // An unopened chat loads its pictures on first appearance; only
            // an already-visible thread needs the projection rebuilt now.
            guard loadedThreadIDs.contains(chatID) else { continue }
            guard let items = try? docs.loadChatItems(chatID) else { continue }
            var hasLocalImage = false
            for item in items {
                for (index, ref) in item.blobs.enumerated()
                where (try? docs.blobs.has(ref.blobId)) == true {
                    hasLocalImage = true
                    Task { [weak self] in
                        await self?.loadChatImage(
                            chatID: chatID,
                            itemID: item.id,
                            index: index
                        )
                    }
                }
            }
            if hasLocalImage {
                loadThread(chatID)
            }
        }
    }

    /// Writes the upserted rows into the chat document. New rows append;
    /// existing rows update their text and only changed LWW fields, so a full
    /// snapshot does not grow the op log with duplicate values.
    private func persist(items: [ChatItemPayload], chatID: String) {
        guard let docs else { return }
        let author = itemAuthor(chatID: chatID, docs: docs)
        let createdMs = Int64(now().timeIntervalSince1970 * 1000)
        // Executions change far less often than the row list itself; reading
        // the stored states once keeps an unchanged snapshot from growing the
        // op log with a duplicate item.exec on every event.
        var storedExec: [String: Exec] = [:]
        if items.contains(where: { $0.execState != nil }),
           let stored = try? docs.loadChatItems(chatID) {
            for item in stored {
                if let exec = item.exec { storedExec[item.id] = exec }
            }
        }
        for item in items {
            let fields = Self.fields(from: item)
            do {
                if let storedAuthor = try docs.chatItemAuthor(
                    chatID, itemID: item.id
                ) {
                    // A row this phone queued keeps its chunk stream; a row
                    // another device authored stores text in the LWW override
                    // so its chunk never materializes twice beside the peer's.
                    let peerAuthored = storedAuthor != docs.deviceID
                    if let text = item.text {
                        try docs.setChatItemText(
                            chatID,
                            itemID: item.id,
                            text: text,
                            asOverride: peerAuthored
                        )
                    }
                    if !fields.isEmpty {
                        try docs.setChatItemFields(chatID, itemID: item.id, fields: fields)
                    }
                } else {
                    // Rows arrive from the host's live projection; only rows
                    // this phone appended itself write a local text chunk.
                    try docs.appendChatItem(
                        chatID,
                        id: item.id,
                        kind: item.kind,
                        author: author,
                        createdMs: createdMs,
                        text: item.text,
                        fields: fields,
                        textAsOverride: true
                    )
                }
                if let state = item.execState {
                    let current = storedExec[item.id]
                    if current?.state != state
                        || current?.attempt != item.execAttempt
                        || current?.error != item.execError {
                        try docs.setChatItemExec(
                            chatID,
                            itemID: item.id,
                            state: state,
                            hostID: author,
                            attempt: item.execAttempt,
                            error: item.execError
                        )
                    }
                }
                localDocsWriteFailed = false
            } catch {
                // The document is the offline copy; a failed write must not
                // break the live projection, but it must not be silent either:
                // this row will not survive a relaunch.
                noteLocalDocsWriteFailure()
            }
        }
    }

    /// One notice per failure streak: a successful write clears the flag, so a
    /// later failure is reported again instead of staying silent forever.
    private func noteLocalDocsWriteFailure() {
        if localDocsWriteFailed { return }
        localDocsWriteFailed = true
        setNotice("本地文档写入失败，离线内容可能丢失")
    }

    /// Local user writes the host has not consumed yet: authored by this
    /// phone, no execution state, and absent from a snapshot or reset. They
    /// stay appended after the payload in document (HLC) order so an open
    /// thread never loses a queued message when the connection returns.
    private func queuedLocalMessages(
        chatID: String,
        excluding payloadIDs: Set<String>
    ) -> [ChatMessage] {
        guard let docs,
              let stored = try? docs.loadChatItems(chatID) else { return [] }
        return stored
            .filter { item in
                item.kind == "user"
                    && item.author == docs.deviceID
                    && item.exec == nil
                    && !payloadIDs.contains(item.id)
            }
            .map { message(fromStored: $0) }
    }

    /// The chat row's host, or "host" when the row only carries this phone's
    /// placeholder id (a phone-created row defaults to the device id).
    private func itemAuthor(chatID: String, docs: LocalDocs) -> String {
        let hostID = docs.workspaceSnapshot().chats[chatID]?.hostId ?? ""
        if !hostID.isEmpty, hostID != docs.deviceID {
            return hostID
        }
        return "host"
    }

    /// Rebuilds a row from its chat document, with the same kind mapping as
    /// the wire payload path and the host-owned execution status.
    private func message(fromStored item: LocalChatItem) -> ChatMessage {
        let questions = Self.questions(from: item.fields["questions"])
        let kind: ChatMessage.Kind
        switch item.kind {
        case "user":
            kind = .user(item.text)
        case "assistant":
            kind = .orchestrator(item.text)
        case "tool":
            kind = .tool(
                summary: item.string("tool_summary") ?? item.string("tool_name") ?? "工具",
                detail: item.string("tool_detail") ?? ""
            )
        case "run":
            kind = .runCard(runID: item.string("run_id") ?? "")
        case "permission":
            if !questions.isEmpty {
                kind = .question
            } else {
                kind = .approval(
                    command: item.text,
                    hint: item.string("permission_note")
                        ?? item.string("permission_error")
                        ?? ""
                )
            }
        default:
            kind = .system(item.text)
        }
        return ChatMessage(
            id: item.id,
            kind: kind,
            permissionID: item.int("permission_id"),
            permissionState: item.permissionState.flatMap(ApprovalState.init(rawValue:)),
            images: Self.imageRefs(for: item),
            questions: questions,
            questionAnswers: Self.answers(from: item.fields["question_answers"]),
            itemStatus: status(for: item)
        )
    }

    private func status(for item: LocalChatItem) -> ItemSyncStatus? {
        if let exec = item.exec {
            return Self.status(execState: exec.state)
        }
        if item.kind == "user", item.author == docs?.deviceID {
            return .pendingSync
        }
        return nil
    }

    /// Host execution state from either the wire payload or the stored item.
    private static func status(execState: String?) -> ItemSyncStatus? {
        switch execState {
        case "queued": return .queued
        // `waiting_blob` is the document state written by the host executor
        // (spec 9); the older spelling stays accepted for stored rows.
        case "waiting_blob", "waiting_attachment": return .waitingAttachment
        case "running": return .running
        case "done": return .done
        case "error", "failed": return .failed
        case "interrupted": return .interrupted
        default: return nil
        }
    }

    /// Wire payload fields stored as LWW item fields, so a relaunch can
    /// rebuild the row without the desktop.
    private static func fields(from item: ChatItemPayload) -> [String: JSONValue] {
        var fields: [String: JSONValue] = [:]
        if let value = item.runID { fields["run_id"] = .string(value) }
        if let value = item.toolName { fields["tool_name"] = .string(value) }
        if let value = item.toolDetail { fields["tool_detail"] = .string(value) }
        if let value = item.toolSummary { fields["tool_summary"] = .string(value) }
        if let value = item.toolDone { fields["tool_done"] = .bool(value) }
        if let value = item.toolOK { fields["tool_ok"] = .bool(value) }
        if let value = item.toolUnknown { fields["tool_unknown"] = .bool(value) }
        if let value = item.permissionID { fields["permission_id"] = .int(value) }
        if let value = item.permissionState { fields["permission_state"] = .string(value) }
        if let value = item.permissionNote { fields["permission_note"] = .string(value) }
        if let value = item.permissionError { fields["permission_error"] = .string(value) }
        if let value = item.hasImages { fields["has_images"] = .bool(value) }
        if let images = item.images {
            fields["images"] = .array(images.map { image in
                var object: [String: JSONValue] = [
                    "index": .int(image.index),
                    "name": .string(image.name),
                ]
                if let mediaType = image.mediaType {
                    object["media_type"] = .string(mediaType)
                }
                return .object(object)
            })
        }
        if let questions = item.questions {
            fields["questions"] = .array(questions.map { question in
                .object([
                    "header": .string(question.header),
                    "question": .string(question.question),
                    "multi_select": .bool(question.multiSelect),
                    "options": .array(question.options.map { option in
                        var object: [String: JSONValue] = ["label": .string(option.label)]
                        if let description = option.description {
                            object["description"] = .string(description)
                        }
                        return .object(object)
                    }),
                ])
            })
        }
        if let answers = item.questionAnswers {
            fields["question_answers"] = .object(answers.mapValues { .string($0) })
        }
        return fields
    }

    /// Picture refs of a stored row. Host rows keep them as an LWW field; a
    /// row this phone queued keeps blob refs instead, so both sources must
    /// project to the same tiles.
    private static func imageRefs(for item: LocalChatItem) -> [ChatImageRefPayload] {
        let stored = Self.images(from: item.fields["images"])
        if !stored.isEmpty { return stored }
        return item.blobs.enumerated().map { index, blob in
            ChatImageRefPayload(
                index: index,
                name: blob.name ?? "",
                mediaType: blob.mediaType
            )
        }
    }

    private static func images(from value: JSONValue?) -> [ChatImageRefPayload] {
        guard case .array(let entries)? = value else { return [] }
        return entries.compactMap { entry in
            guard case .object(let object) = entry else { return nil }
            return ChatImageRefPayload(
                index: intValue(object["index"]) ?? 0,
                name: stringValue(object["name"]) ?? "",
                mediaType: stringValue(object["media_type"])
            )
        }
    }

    private static func questions(from value: JSONValue?) -> [ChatQuestionPayload] {
        guard case .array(let entries)? = value else { return [] }
        return entries.compactMap { entry in
            guard case .object(let object) = entry else { return nil }
            let options: [ChatQuestionOptionPayload]
            if case .array(let entries)? = object["options"] {
                options = entries.compactMap { entry in
                    guard case .object(let option) = entry else { return nil }
                    return ChatQuestionOptionPayload(
                        label: stringValue(option["label"]) ?? "",
                        description: stringValue(option["description"])
                    )
                }
            } else {
                options = []
            }
            return ChatQuestionPayload(
                header: stringValue(object["header"]) ?? "",
                question: stringValue(object["question"]) ?? "",
                multiSelect: boolValue(object["multi_select"]) ?? false,
                options: options
            )
        }
    }

    private static func answers(from value: JSONValue?) -> [String: String] {
        guard case .object(let object)? = value else { return [:] }
        var answers: [String: String] = [:]
        for (key, entry) in object {
            if let text = stringValue(entry) {
                answers[key] = text
            }
        }
        return answers
    }

    private static func stringValue(_ value: JSONValue?) -> String? {
        guard let value, case .string(let text) = value else { return nil }
        return text
    }

    private static func intValue(_ value: JSONValue?) -> Int? {
        guard let value else { return nil }
        switch value {
        case .int(let number):
            return number
        case .double(let number):
            return Int(number)
        case .string(let text):
            return Int(text)
        default:
            return nil
        }
    }

    private static func boolValue(_ value: JSONValue?) -> Bool? {
        guard let value, case .bool(let flag) = value else { return nil }
        return flag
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
            questionAnswers: item.questionAnswers ?? [:],
            itemStatus: Self.status(execState: item.execState)
        )
    }

    // MARK: - Lookups

    func chat(id: String) -> ChatSummary? {
        chats.first { $0.id == id }
    }

    func run(id: String) -> Run? {
        runs.first { $0.id == id }
    }

    /// The thread, hydrated from the chat document on first access so stored
    /// history is visible before any event. Later events update `threads`
    /// incrementally and mark the thread loaded.
    func messages(for chatID: String) -> [ChatMessage] {
        if !loadedThreadIDs.contains(chatID) {
            loadThread(chatID)
        }
        return threads[chatID] ?? []
    }

    private func loadThread(_ chatID: String) {
        loadedThreadIDs.insert(chatID)
        guard let docs, let items = try? docs.loadChatItems(chatID) else { return }
        threads[chatID] = items.map { message(fromStored: $0) }
    }

    /// Whether the composer may send the current draft. Offline, a text-only
    /// draft can queue into a chat that has a live local row; pictures still
    /// need the connection until the phone has a blob store, so a draft with
    /// attachments is never sendable offline.
    func canSend(chatID: String, hasText: Bool, hasImages: Bool) -> Bool {
        guard hasText || hasImages else { return false }
        if isChatHostReady(chatID) { return true }
        // Offline, text and pictures both queue into the local document; a
        // chat with no local row still has nowhere to store them.
        return hasLocalChatRow(chatID)
    }

    /// The composer's placeholder states the local-first promise while the
    /// host is away: a restored chat keeps accepting text.
    func composerPlaceholder(chatID: String) -> String {
        if isChatHostReady(chatID) { return "回复编排器…" }
        return hasLocalChatRow(chatID) ? "离线 · 保存在本地" : "未连接"
    }

    /// The chat list banner's copy. Restored content is readable and writable
    /// whenever the host is away; a retry adds that detail without taking the
    /// promise away.
    var offlineBannerText: String {
        let hasLocalContent = !chats.isEmpty
        let paired = pairing != nil || connection.isPaired
        switch connection {
        case .reconnecting(let attempt):
            if paired, hasLocalContent {
                return "离线 · 本地可用 · 正在重试"
            }
            return "未连接 · 正在重试（第 \(attempt) 次）"
        default:
            if !paired {
                return "未连接 · 显示上次同步的内容"
            }
            return hasLocalContent ? "离线 · 本地可用" : "未连接 Mac"
        }
    }

    /// A live local chat row: present in the workspace document and not
    /// tombstoned. Writing a queued message needs one.
    private func hasLocalChatRow(_ chatID: String) -> Bool {
        guard let docs else { return false }
        return docs.workspaceSnapshot().chats[chatID]?.deleted == false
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
        if let pool {
            await pool.connect()
            pairing = pool.currentPairing()
            pairings = pool.pairings
            connection = pool.aggregateState
        } else if let client {
            pairing = await client.currentPairing()
            await client.connect()
            connection = await client.currentState()
        }
        refreshHostState()
        applyHostStatesToChats()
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
            if let pool = self.pool {
                await pool.disconnect()
                self.connection = pool.aggregateState
                self.refreshHostState()
                self.applyHostStatesToChats()
                return
            }
            guard let client = self.client else { return }
            await client.disconnect()
            self.connection = await client.currentState()
            self.refreshHostState()
            self.applyHostStatesToChats()
        }
    }

    /// Stops one host without forgetting its pairing. Other hosts stay up.
    func disconnectHost(id: String) async {
        guard let pool else {
            disconnect()
            return
        }
        await pool.disconnect(hostID: id)
        connection = pool.aggregateState
        refreshHostState()
        applyHostStatesToChats()
    }

    /// Removes one host pairing and keeps every other host's connection.
    func removeHost(id: String) async {
        guard let pool else {
            guard pairing?.hostKey == id else { return }
            await unpairNow()
            return
        }
        await pool.unpair(hostID: id)
        pairings = pool.pairings
        pairing = pool.currentPairing()
        connection = pool.aggregateState
        refreshHostState()
        applyHostStatesToChats()
        if pool.pairings.isEmpty {
            clearProjections()
        }
    }

    func pair(with pairing: JijmPairing) async -> Bool {
        pairingInFlight = true
        defer { pairingInFlight = false }
        if let pool {
            do {
                let ready = try await pool.pair(with: pairing)
                self.pairing = pool.currentPairing()
                self.pairings = pool.pairings
                self.connection = pool.aggregateState
                self.refreshHostState()
                return ready
            } catch {
                setNotice("配对失败：\(errorText(error))")
                return false
            }
        }
        guard let client else {
            setNotice("配对失败：未连接 Mac")
            return false
        }
        do {
            try await client.pair(with: pairing)
            self.pairing = pairing
            self.pairings = [pairing]
            await client.connect()
            connection = await client.currentState()
            refreshHostState()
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

    /// Removes the current (last-used) host, or every host when `all` is
    /// true. Removing one host keeps the others connected.
    func unpair(all: Bool = false) {
        Task { [weak self] in
            await self?.unpairNow(all: all)
        }
    }

    private func unpairNow(all: Bool = false) async {
        if let pool {
            await pool.unpair(all: all)
            pairings = pool.pairings
            pairing = pool.currentPairing()
            connection = pool.aggregateState
            refreshHostState()
            applyHostStatesToChats()
            if pool.pairings.isEmpty {
                clearProjections()
            }
            return
        }
        guard let client else { return }
        await client.unpair()
        pairing = nil
        pairings = []
        connection = await client.currentState()
        refreshHostState()
        applyHostStatesToChats()
        clearProjections()
    }

    /// Drops every live projection. Host-independent document data (chats,
    /// threads) is reread from `docs` on the next access.
    private func clearProjections() {
        chats = []
        runs = []
        threads = [:]
        projects = []
        terminalTexts = [:]
        shellStatus = nil
        shellText = ""
        shellWatched = false
        filters = [.all]
        loadedThreadIDs = []
        chatVersions = [:]
        syncEpoch = nil
        syncEpochByHost = [:]
        seenAttention = [:]
        chatSettings = [:]
        gitStates = [:]
        gitDiffs = [:]
        chatImages = [:]
        chatImagesLoading = []
        chatImageOrder = []
        computerWindows = []
        computerState = nil
        computerFrame = nil
        computerFrameSeq = 0
        computerFrameAt = nil
        computerWatchStartedAt = nil
        computerSelectedWindowID = nil
        computerWatchDesired = false
        computerWatching = false
        computerResumeWindowID = nil
        computerEffectiveProfile = computerProfile
    }

    func openChat(_ chatID: String) async {
        currentChatID = chatID
        // The client records the desired subscription even while offline and
        // replays it after reconnect; always tell it what the user is viewing.
        // A version learned this session lets the desktop answer with a delta;
        // a restored thread has no desktop version, so the nil version and nil
        // epoch correctly request the full thread.
        guard let client = chatClient(chatID) else { return }
        let version = chatVersions[chatID]
        do {
            try await client.openChat(
                chatID,
                haveVersion: version,
                syncEpoch: chatEpoch(chatID)
            )
        } catch {
            setNotice(errorText(error))
            return
        }
        // The desktop also pushes settings after chat.open; fetching once
        // here covers a connection that came up between open and the push.
        if isChatHostReady(chatID) {
            if let settings = try? await client.chatSettings(chatID: chatID) {
                applyChatSettings(settings, chatID: chatID)
            }
        }
    }

    func closeChat() async {
        let client = currentChatID.flatMap { chatClient($0) } ?? globalClient()
        currentChatID = nil
        try? await client?.closeChat()
    }

    /// Sends through the chat's host while it is connected. Offline, the text
    /// and any picture bytes are written to the chat document and its blob
    /// store, shown immediately as pending sync, and delivered on reconnect.
    func send(
        _ raw: String,
        chatID: String,
        images: [ChatImageUpload] = []
    ) async -> Bool {
        let text = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !text.isEmpty || !images.isEmpty else { return false }
        guard isChatHostReady(chatID), let client = chatClient(chatID) else {
            return sendOffline(text, chatID: chatID, images: images)
        }
        do {
            try await client.send(text: text, chatID: chatID, itemID: nil, images: images)
            lastSync = now()
            return true
        } catch {
            setNotice(errorText(error))
            return false
        }
    }

    /// A queued local write. Only a chat with a live local row can queue;
    /// everything else keeps the honest disconnected refusal.
    private func sendOffline(
        _ text: String,
        chatID: String,
        images: [ChatImageUpload]
    ) -> Bool {
        guard let docs,
              docs.workspaceSnapshot().chats[chatID]?.deleted == false else {
            setNotice("未连接 Mac，无法发送")
            return false
        }
        do {
            // Hydrate first: the append below must not be read back twice.
            if !loadedThreadIDs.contains(chatID) {
                loadThread(chatID)
            }
            // Picture bytes land in the blob store before the row references
            // them, so a queued message can never point at bytes this phone
            // cannot produce when it flushes.
            var refs: [BlobRef] = []
            for image in images {
                let blobID = try docs.blobs.put(image.data)
                refs.append(BlobRef(
                    blobId: blobID,
                    name: image.name,
                    mediaType: image.mediaType
                ))
            }
            let itemID = try docs.appendChatItem(
                chatID,
                kind: "user",
                author: docs.deviceID,
                text: text,
                blobs: refs
            )
            threads[chatID, default: []].append(
                ChatMessage(
                    id: itemID,
                    kind: .user(text),
                    images: images.enumerated().map { index, image in
                        ChatImageRefPayload(
                            index: index,
                            name: image.name,
                            mediaType: image.mediaType
                        )
                    },
                    itemStatus: .pendingSync
                )
            )
            loadedThreadIDs.insert(chatID)
            // The write is the chat's newest activity; the list row must show
            // it now and after a relaunch, not only the thread.
            let sentAt = Int64(now().timeIntervalSince1970 * 1000)
            var rowStored = true
            do {
                try docs.upsertChat(id: chatID, updatedAt: sentAt)
            } catch {
                // The message is stored; only the list row's time and preview
                // are stale. Say so instead of claiming a clean save.
                rowStored = false
                noteLocalDocsWriteFailure()
            }
            refreshChatRow(chatID: chatID, preview: Self.previewLine(text), updatedMS: sentAt)
            try? docs.blobs.trim(keeping: queuedBlobIDs(docs: docs))
            if rowStored {
                setNotice("已保存在本地，等待 host")
            }
            return true
        } catch {
            // The append failed, so nothing was stored; the old disconnected
            // refusal would hide a disk problem behind the connection state.
            setNotice("保存到本地失败，消息未发送")
            return false
        }
    }

    /// Starts one flush of queued local writes if one is not already running.
    /// Called when the connection comes up and after every chat event: the
    /// host writes `item.exec` for the rows it consumed, so a row still
    /// without exec state is still waiting to be delivered.
    private func startQueuedFlush() {
        guard connection.isReady, docs != nil, flushTask == nil else { return }
        flushTask = Task { [weak self] in
            guard let self else { return }
            await self.flushQueuedMessages()
            self.flushTask = nil
        }
    }

    /// Test hook: waits for the flush started by an event.
    func awaitPendingFlush() async {
        await flushTask?.value
    }

    /// Delivers every queued local user row, oldest first, with its document
    /// id. The host is idempotent by that id, so a retry after a lost reply
    /// never duplicates the message. A failed send stops the pass and leaves
    /// the row queued for the next ready state or chat event.
    func flushQueuedMessages() async {
        guard let docs else { return }
        let chatIDs = docs.workspaceSnapshot().chats
            .filter { !$0.value.deleted }
            .keys
            .sorted()
        for chatID in chatIDs {
            // A chat whose host is offline leaves its rows queued; another
            // host's chat still flushes.
            guard isChatHostReady(chatID), let client = chatClient(chatID) else {
                continue
            }
            guard let stored = try? docs.loadChatItems(chatID) else { continue }
            for item in stored {
                guard item.kind == "user",
                      item.author == docs.deviceID,
                      item.exec == nil,
                      !flushedItemIDs.contains(item.id) else { continue }
                guard isChatHostReady(chatID) else { break }
                // A queued picture whose bytes are gone must not turn into a
                // silent text-only message: leave the row queued.
                guard let uploads = queuedImageUploads(item, docs: docs) else { continue }
                do {
                    try await client.send(
                        text: item.text,
                        chatID: chatID,
                        itemID: item.id,
                        images: uploads
                    )
                    flushedItemIDs.insert(item.id)
                    lastSync = now()
                } catch {
                    break
                }
            }
        }
        try? docs.blobs.trim(keeping: queuedBlobIDs(docs: docs))
    }

    /// Loads a queued row's picture bytes. Nil means at least one blob is
    /// missing, so the whole row must wait rather than lose its picture.
    private func queuedImageUploads(
        _ item: LocalChatItem,
        docs: LocalDocs
    ) -> [ChatImageUpload]? {
        var uploads: [ChatImageUpload] = []
        for blob in item.blobs {
            guard let data = try? docs.blobs.get(blob.blobId) else { return nil }
            uploads.append(ChatImageUpload(
                name: blob.name ?? "",
                mediaType: blob.mediaType ?? "image/jpeg",
                data: data
            ))
        }
        return uploads
    }

    /// Blob ids queued rows still need, so the LRU cache pins them.
    private func queuedBlobIDs(docs: LocalDocs) -> Set<String> {
        var ids: Set<String> = []
        for chatID in docs.workspaceSnapshot().chats.keys {
            guard let items = try? docs.loadChatItems(chatID) else { continue }
            for item in items
            where item.kind == "user" && item.author == docs.deviceID && item.exec == nil {
                ids.formUnion(item.blobs.map(\.blobId))
            }
        }
        return ids
    }

    /// Moves one list row to the local write's time and preview, keeping the
    /// list ordered by newest activity without waiting for a desktop event.
    private func refreshChatRow(chatID: String, preview: String, updatedMS: Int64) {
        guard let index = chats.firstIndex(where: { $0.id == chatID }) else { return }
        let updated = Date(timeIntervalSince1970: Double(updatedMS) / 1000)
        chats[index].preview = preview
        chats[index].updatedMS = updatedMS
        chats[index].time = timeText(for: updated)
        chats[index].day = dayGroup(for: updated)
        chats.sort { $0.updatedMS > $1.updatedMS }
    }

    /// Re-queues a failed or interrupted message. The retry is a document op
    /// for the host to consume; the local projection keeps its status until a
    /// host writes a new exec state (M5).
    func retryMessage(chatID: String, itemID: String) {
        guard let docs else { return }
        guard let item = try? docs.loadChatItems(chatID).first(where: { $0.id == itemID }) else {
            return
        }
        let attempt = (item.exec?.attempt ?? 0) + 1
        do {
            try docs.retryChatItem(chatID, itemID: itemID, attempt: attempt)
        } catch {
            noteLocalDocsWriteFailure()
        }
    }

    func resolveApproval(chatID: String, permissionID: Int, allow: Bool) async {
        guard isChatHostReady(chatID), let client = chatClient(chatID) else {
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
        guard isChatHostReady(chatID), let client = chatClient(chatID) else {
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

    /// Creates a chat on `hostID`, or on the last-used host when nil. The
    /// chosen host is remembered for the next new chat (spec 11.1).
    func newChat(projectID: String?, hostID: String? = nil) async -> String? {
        if let pool {
            guard let targetID = hostID ?? lastUsedHostID,
                  let entry = pool.entries.first(where: { $0.id == targetID }) else {
                setNotice("没有可用的 host，无法新建对话")
                return nil
            }
            guard entry.state.isReady, let client = pool.client(forHost: targetID) else {
                setNotice("\(entry.name) 当前离线，无法新建对话")
                return nil
            }
            do {
                let chatID = try await client.newChat(projectID: projectID)
                pool.markUsed(hostID: targetID)
                lastUsedHostID = targetID
                pairing = pool.currentPairing()
                // Bind the row before the host's list arrives so opening and
                // later sends already route to the host that created it.
                do {
                    try docs?.upsertChat(
                        id: chatID,
                        projectID: projectID,
                        hostID: targetID
                    )
                } catch {
                    noteLocalDocsWriteFailure()
                }
                await openChat(chatID)
                return chatID
            } catch {
                setNotice(errorText(error))
                return nil
            }
        }
        guard connection.isReady, let client = globalClient() else {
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

    /// Compatibility wrapper for callers that use the default host.
    func startNewChat(projectID: String?) async -> String? {
        await newChat(projectID: projectID)
    }

    func interrupt(runID: String) async {
        guard connection.isReady, let client = globalClient() else {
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
        guard connection.isReady, let client = globalClient() else {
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
        guard isChatHostReady(chatID), let client = chatClient(chatID) else {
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
        guard isChatHostReady(chatID), let client = chatClient(chatID) else {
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
        guard isChatHostReady(chatID), let client = chatClient(chatID) else {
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
        guard connection.isReady, let client = globalClient() else {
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
        guard connection.isReady, let client = globalClient() else {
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
        // Local sources need no connection: a queued attachment's bytes are
        // in the chat document's blob store, and a picture fetched before is
        // in the durable LRU cache.
        if let data = localChatImage(chatID: chatID, itemID: itemID, index: index, key: key) {
            storeChatImage(data, key: key)
            return
        }
        // A request made while the chat's host is down would fail quietly and
        // leave the placeholder forever; the tile's task re-runs on reconnect.
        guard isChatHostReady(chatID), let client = chatClient(chatID) else { return }
        chatImagesLoading.insert(key)
        defer { chatImagesLoading.remove(key) }
        do {
            let image = try await client.chatImage(chatID: chatID, itemID: itemID, index: index)
            guard let data = image.data, !data.isEmpty else { return }
            storeChatImage(data, key: key)
            if let docs {
                try? docs.blobs.putCache(data, key: key)
                try? docs.blobs.trim(keeping: queuedBlobIDs(docs: docs))
            }
        } catch {
            // The thumbnail placeholder already communicates the failure; a
            // durable copy from an earlier fetch may still be readable.
            if let data = try? docs?.blobs.getCache(key) {
                storeChatImage(data, key: key)
            }
        }
    }

    /// A queued row's own bytes first, then the durable page cache.
    private func localChatImage(
        chatID: String,
        itemID: String,
        index: Int,
        key: String
    ) -> Data? {
        guard let docs else { return nil }
        if let items = try? docs.loadChatItems(chatID),
           let item = items.first(where: { $0.id == itemID }),
           index >= 0, index < item.blobs.count,
           let data = try? docs.blobs.get(item.blobs[index].blobId) {
            return data
        }
        return try? docs.blobs.getCache(key)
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
        guard let client = globalClient() else { return }
        do {
            _ = try await client.watchTerminal(runID: runID)
        } catch {
            setNotice(errorText(error))
        }
    }

    func unwatchTerminal() async {
        try? await globalClient()?.unwatchTerminal()
    }

    // MARK: - Personal shell

    /// Quietly refreshes the entry row's projection. A failure leaves the
    /// last known state in place and raises no notice.
    func refreshShellStatus() async {
        guard connection.isReady, let client = globalClient() else { return }
        guard let status = try? await client.shellStatus() else { return }
        applyShellStatus(status)
    }

    /// `shell.watch` answers with both the state projection and the screen
    /// text, so one call fills the whole view. Offline it records the
    /// subscription; the client replays it after reconnect.
    func watchShell() async {
        shellWatched = true
        guard let client = globalClient() else { return }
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
        try? await globalClient()?.shellUnwatch()
    }

    func startShell() async {
        guard connection.isReady, let client = globalClient() else {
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
        guard connection.isReady, let client = globalClient() else {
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
        guard connection.isReady, let client = globalClient() else {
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
        guard connection.isReady, let client = globalClient() else {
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
        guard connection.isReady, let client = globalClient() else { return }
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
        guard let client = globalClient() else {
            computerWatchDesired = false
            computerWatching = false
            return
        }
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
        guard connection.isReady, !computerWindowsLoading,
              let client = globalClient() else { return }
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
        try? await globalClient()?.computerUnwatch()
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
        guard connection.isReady, let client = globalClient() else {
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
        guard connection.isReady, let client = globalClient() else { return }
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
        guard connection.isReady, let client = globalClient() else {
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
        guard connection.isReady, let client = globalClient() else {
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
        guard let client = globalClient() else { return computerProfile }
        return await client.currentNetworkIsExpensive() ? "saver" : "auto"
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
