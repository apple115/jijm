import Foundation
import Observation
import UIKit

// MARK: - Project bot state

/// One project's bot as the Bot surface lists it: the host that owns it, the
/// project it belongs to, and the bot chat that opens its conversation.
struct BotProject: Identifiable, Hashable, Sendable {
    let hostID: String
    let projectID: String
    let projectName: String
    let botChatID: String
    /// The bot's own name, from the chat's title. An untitled bot falls back to
    /// the project name so a row never shows a blank title.
    let botName: String
    /// The bot record's id, the value a work chat carries in `botID`.
    var botID: String = ""
    /// The name of the host that owns the bot; empty when the host is unknown.
    let hostName: String

    var id: String {
        if botID.isEmpty && !botChatID.isEmpty { return botChatID }
        return projectID + "\u{1F}" + botID
    }
}

/// One standalone bot's storage home: a namespace the host publishes like a
/// project but which owns no directory.
struct BotHomeSummary: Equatable {
    let id: String
    var name: String?
    var hostID: String
    var bots: [ProjectBotRow]
}

/// One project's board plus its load state. The board itself is kept when a
/// refresh fails, so a disconnect leaves the last known board readable.
struct BotBoardState: Equatable, Sendable {
    var board: BotBoardPayload?
    var loading = false
    var error: String?
    var loadedAt: Date?

    var loaded: Bool { board != nil }
}

/// One project's goals plus its load state.
struct BotGoalsState: Equatable, Sendable {
    var goals: BotGoalsPayload?
    var loading = false
    var error: String?

    var loaded: Bool { goals != nil }
}

/// One project's memory plus its load state.
struct BotMemoryState: Equatable, Sendable {
    var memory: BotMemoryPayload?
    var loading = false
    var error: String?

    var loaded: Bool { memory != nil }
}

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
    private(set) var mutedChatIDs: Set<String> = []
    /// Reply items the person already answered or acknowledged, newest per chat.
    private var resolvedReplyItems: [String: String] = [:]
    private(set) var unreadChatIDs: Set<String> = []
    private(set) var runs: [Run] = []
    private(set) var threads: [String: [ChatMessage]] = [:]
    /// The newest authoritative thread per chat. Event handlers update this
    /// immediately; `threads` is the observed presentation copy, republished
    /// at a display cadence so a streaming burst cannot invalidate the chat
    /// body once per delta.
    @ObservationIgnored private var threadContents: [String: [ChatMessage]] = [:]
    /// Bumped once per publish of `threads[chatID]`. Views observe this
    /// instead of comparing the whole message array.
    private(set) var threadRevisions: [String: Int] = [:]
    @ObservationIgnored private var pendingThreadPublishes: Set<String> = []
    @ObservationIgnored private var threadPublishTask: Task<Void, Never>?
    @ObservationIgnored private var lastThreadPublishUptime: TimeInterval = 0
    /// Per-chat memoized presentation of the thread. Keyed by the authoritative
    /// revision, so repeated body passes reuse the same rows.
    @ObservationIgnored private var threadProjections: [String: ThreadProjection] = [:]
    @ObservationIgnored private var threadContentRevisions: [String: Int] = [:]
    /// Build count for tests; proves the projection is memoized between
    /// revisions rather than rebuilt per body pass.
    @ObservationIgnored private(set) var threadProjectionBuilds: [String: Int] = [:]
    /// Per-chat memoized Bot conversation rows (bubble plus avatar slot pairs),
    /// keyed by the authoritative revision so a repeated body pass reuses them.
    @ObservationIgnored private var botRowProjections: [String: BotRowProjection] = [:]
    /// Bot row build count for tests, mirroring `threadProjectionBuilds`.
    @ObservationIgnored private(set) var botThreadRowBuilds: [String: Int] = [:]
    private(set) var projects: [ProjectSummary] = []
    /// Standalone bots' storage homes. They are not projects: no directory,
    /// no project rows, no filters; only their bots are listed.
    private(set) var botHomes: [BotHomeSummary] = []
    private(set) var filters: [ChatFilter] = [.bots]

    private(set) var connection: ConnectionState = .unpaired
    /// Direct or relay transport behind the ready connection; nil while not
    /// connected.
    private(set) var connectionPath: ConnectionPath?
    /// Per-host transport, refreshed with `connectionPath` so each Settings
    /// row can name the network its own client won on.
    @ObservationIgnored private var hostPaths: [String: ConnectionPath] = [:]
    private(set) var lastSync: Date?
    /// The last-used host, kept as the single pairing older views read.
    private(set) var pairing: JijmPairing?
    /// Every paired host in vault order. `pairing` is the last-used entry.
    private(set) var pairings: [JijmPairing] = []
    /// The settings projection: one row per paired host, in vault order.
    private(set) var hostEntries: [HostEntry] = []
    /// The host new chats default to, remembered across launches (spec 11.1).
    private(set) var lastUsedHostID: String?
    /// Explicit host for the personal shell; nil follows last-used.
    private(set) var toolHostID: String?
    private var watchedTerminalHostID: String?
    /// True while a pairing link is being saved and the first connection
    /// attempt runs. The pairing sheet reads it so a link delivered by the
    /// system camera and a pasted link show the same progress state.
    private(set) var pairingInFlight = false
    private(set) var currentChatID: String?
    private(set) var terminalTexts: [String: String] = [:]
    private struct ShellHostState {
        var status: ShellStatusPayload?
        var text: String = ""
        var watched = false
    }

    private var shellHostStates: [String: ShellHostState] = [:]
    @ObservationIgnored private var shellFrameHandler: ((TerminalFramePayload) -> Void)?
    private(set) var hostReadyEpoch: [String: Int] = [:]

    /// Latest personal-shell projection for the active tool host.
    var shellStatus: ShellStatusPayload? {
        shellHostStates[activeToolKey]?.status
    }
    var shellText: String {
        shellHostStates[activeToolKey]?.text ?? ""
    }
    var shellWatched: Bool {
        shellHostStates[activeToolKey]?.watched ?? false
    }
    private struct TerminalFrameKey: Hashable {
        let hostID: String
        let runID: String
    }
    private struct ChatTerminalSessionKey: Hashable {
        let chatID: String
        let runID: String
    }
    private struct RunTerminalSessionKey: Hashable {
        let hostID: String
        let runID: String
    }
    @ObservationIgnored private var terminalFrameHandlers: [TerminalFrameKey: (TerminalFramePayload) -> Void] = [:]
    @ObservationIgnored private var attachedChatTerminalHost: [ChatTerminalSessionKey: String] = [:]
    @ObservationIgnored private var attachedRunTerminalHost: [RunTerminalSessionKey: String] = [:]
    private(set) var notice: String?
    /// Re-runs the action whose transient failure produced `notice`. A view
    /// offers retry only while this is set.
    private var noticeRetryAction: (() async -> Void)?
    var noticeHasRetry: Bool { noticeRetryAction != nil }
    /// The undo bar's text, e.g. 已归档「发布检查」. Archiving is a reversible
    /// hide, so the bar is the way back until it lapses; the archive list is
    /// the other. One pending undo at a time: a second archive replaces it.
    private(set) var undoText: String?
    @ObservationIgnored private var undoAction: (() -> Void)?
    @ObservationIgnored private var undoReset: Task<Void, Never>?
    /// Maps locally created pending chat IDs (`local:...`) to their
    /// host-assigned IDs once synced on reconnect.
    private(set) var migratedChatIDs: [String: String] = [:]

    static let localPendingChatPrefix = "local:"
    static func isLocalPendingChatID(_ id: String) -> Bool {
        id.hasPrefix(localPendingChatPrefix)
    }
    func resolvedChatID(for chatID: String) -> String {
        var current = chatID
        var seen: Set<String> = [current]
        while let next = migratedChatIDs[current], seen.insert(next).inserted {
            current = next
        }
        return current
    }
    private(set) var recentOperations: [RecentOperation] = []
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
    /// Latest slash-command projection per chat, applied from `chat.commands`
    /// pushes and looks. The palette stays quiet until someone types `/`.
    private(set) var chatCommands: [String: ChatCommandsPayload] = [:]
    /// Chats whose command snapshot is being fetched, so the palette can show
    /// a spinner without repeating the request on every keystroke.
    private(set) var chatCommandsLoading: Set<String> = []
    /// Chats whose host answered `unsupported`; the palette shows that once
    /// instead of offering a retry that can never succeed.
    private(set) var chatCommandsUnsupported: Set<String> = []
    /// Chats that already asked the host for discovery this connection, so a
    /// palette reopened on a timeout does not wait again by itself.
    @ObservationIgnored private var chatCommandsRequested: Set<String> = []
    /// The project bot's read-only projections, one per host and project. A
    /// successful answer survives a disconnect so the last board stays
    /// readable offline; unpairing the host clears it (spec: bot surface).
    private(set) var botBoards: [String: BotBoardState] = [:]
    private(set) var chatTerminals: [String: [ChatTerminal]] = [:]
    private(set) var botGoals: [String: BotGoalsState] = [:]
    private(set) var botMemories: [String: BotMemoryState] = [:]
    /// Chats the host marked as a project bot. `role` is additive on the wire
    /// and is not stored in the local document, so this refills from every
    /// chats event and is pruned against the live list.
    @ObservationIgnored private var botChatIDs: Set<String> = []
    /// Read-only Git state per project, loaded on demand by the run page.
    private(set) var gitStates: [String: GitProjectState] = [:]
    /// File diffs keyed by project and path.
    private(set) var gitDiffs: [String: GitDiffState] = [:]
    /// Commit patches keyed by project and hash.
    private(set) var gitCommits: [String: GitCommitState] = [:]
    /// Last workbench segment per chat, remembered for the app session so the
    /// 工作区 page reopens where the person left it.
    private(set) var workbenchSegments: [String: WorkbenchSegment] = [:]
    /// Picture bytes keyed by chat, item and index. In-memory only, bounded to
    /// the newest `chatImageLimit` entries so a long thread cannot grow it
    /// without end; an evicted picture is fetched again when it reappears.
    private(set) var chatImages: [String: Data] = [:]
    /// Keys with a `chat.image` request in flight, so duplicate views join the
    /// first fetch instead of issuing another.
    private(set) var chatImagesLoading: Set<String> = []
    /// Keys whose latest `chat.image` attempt failed without cached bytes, so a
    /// tile can show tap-to-retry instead of an inert placeholder.
    private(set) var chatImagesFailed: Set<String> = []
    /// Last thread version per chat, so a relaunch or reconnect can ask the
    /// desktop for a delta instead of the whole thread.
    private(set) var chatVersions: [String: UInt64] = [:]
    /// Ephemeral `/btw` side-query state per chat (in-memory only, pushed by host).
    private(set) var chatBtwStates: [String: ChatBtwStatePayload] = [:]
    /// Native engine status (loops, todos, subagents) per chat (in-memory only, pushed by host).
    private(set) var chatAgentStatuses: [String: ChatAgentStatusPayload] = [:]
    /// The desktop process epoch learned from hello.
    private(set) var syncEpoch: String?
    /// The desktop application version reported by hello.
    private(set) var serverVersion: String?

    private(set) var screenCastSupportedHosts: Set<String> = []
    private(set) var screenCastHosts: Set<String> = []
    private(set) var screenCastControlHosts: Set<String> = []
    private(set) var screenCastVirtualDisplayHosts: Set<String> = []
    private(set) var screenCastHevcHosts: Set<String> = []
    private(set) var screenCastUnavailableReasons: [String: String] = [:]
    private(set) var chatRestartHosts: Set<String> = []
    private(set) var chatBlobImageHosts: Set<String> = []
    private(set) var chatAttachmentHosts: Set<String> = []

    var screenCastHostID: String? {
        preferredHostID(in: screenCastHosts)
    }

    /// The menu keeps a supported host visible even when the current transport
    /// cannot carry video, so the person can see why casting is unavailable.
    var screenCastMenuHostID: String? {
        preferredHostID(in: screenCastSupportedHosts)
    }

    /// The host a chat's 投屏 entry casts: this chat's own Mac when it
    /// supports casting, otherwise the preferred supported host (the list
    /// menu's choice).
    func screenCastHostID(forChat chatID: String) -> String? {
        let hostID = chatHostID(for: chatID)
        if screenCastSupportedHosts.contains(hostID) {
            return hostID
        }
        return screenCastMenuHostID
    }

    private func preferredHostID(in hosts: Set<String>) -> String? {
        if let pool {
            if let primary = pool.lastUsedID, hosts.contains(primary) {
                return primary
            }
            return hosts.sorted().first
        }
        return hosts.contains("") ? "" : nil
    }

    func chatRestartSupported(chatID: String) -> Bool {
        chatRestartHosts.contains(chatCapabilityHostID(chatID))
    }

    func chatBlobImagesSupported(chatID: String) -> Bool {
        chatBlobImageHosts.contains(chatCapabilityHostID(chatID))
    }

    func chatAttachmentsSupported(chatID: String) -> Bool {
        chatAttachmentHosts.contains(chatCapabilityHostID(chatID))
    }

    private func chatCapabilityHostID(_ chatID: String) -> String {
        pool?.hostID(forChat: chatID) ?? ""
    }

    func screenCastUnavailableMessage(hostID: String) -> String? {
        guard screenCastSupportedHosts.contains(hostID),
              !screenCastHosts.contains(hostID) else {
            return nil
        }
        switch screenCastUnavailableReasons[hostID] {
        case "direct_connection_required":
            return "当前网络连接不允许投屏。请通过同一局域网、Tailscale 或已配置的 jijm Relay 重新连接。"
        case "screen_recording_permission_required":
            return "Mac 尚未授予录屏权限。请在系统设置的“隐私与安全性”中允许“jijm 投屏”；授权后会自动重新连接。"
        default:
            return "当前连接暂时无法投屏。请确认 Mac 已开启投屏，并重新连接后重试。"
        }
    }

    func screenCastUnavailableDetail(hostID: String) -> String? {
        guard screenCastUnavailableMessage(hostID: hostID) != nil else {
            return nil
        }
        switch screenCastUnavailableReasons[hostID] {
        case "screen_recording_permission_required":
            return "需要录屏权限"
        case "direct_connection_required":
            return "网络连接受限"
        default:
            return "暂不可用"
        }
    }

    func screenCastClient(hostID: String) -> (any JijmClientProtocol)? {
        if let pool {
            return pool.client(forHost: hostID)
        }
        return client
    }

    /// The single injected client used by tests and previews. Production runs
    /// through `pool`, which owns one client per paired host.
    private let client: (any JijmClientProtocol)?
    /// One client per paired host (spec 8.1).
    private let pool: HostPool?
    private let now: () -> Date
    private let calendar: Calendar
    /// Date formatters reused by every list row; rebuilt only if the calendar
    /// identity or time zone changes.
    @ObservationIgnored private var timeFormatters: (
        identifier: Calendar.Identifier,
        timeZone: TimeZone,
        time: DateFormatter,
        day: DateFormatter
    )?
    /// The phone's durable document store; nil when it could not be opened.
    private let docs: LocalDocs?
    private let defaults: UserDefaults
    private var eventsTask: Task<Void, Never>?
    /// Last-seen sync epoch per host, so a chat opens with the right epoch.
    private var syncEpochByHost: [String: String] = [:]
    /// The in-flight flush of queued local writes. One at a time keeps the
    /// host's chat order and avoids two sends racing on the same row.
    private var flushTask: Task<Void, Never>?
    /// A flush request that arrived while a pass was running. The next pass
    /// covers these chats; an all-chats request wins over a scoped one.
    private var pendingFlushChatIDs: Set<String> = []
    private var pendingFlushAllChats = false
    /// Test hooks: passes started, and the chats the last pass enumerated.
    @ObservationIgnored private(set) var queuedFlushPasses = 0
    @ObservationIgnored private(set) var lastFlushScannedChatIDs: Set<String> = []
    private enum FlushScope {
        case all
        case chatIDs(Set<String>)
    }
    /// A scheduled retry of a flush that hit a retryable host refusal. Only
    /// one timer runs at a time; a new failure doubles the wait up to the cap.
    private var flushRetryTask: Task<Void, Never>?
    private var flushRetryAttempt = 0
    private var queuedSendRefusals: [String: [String: String]] = [:]
    /// Base delay for a retryable flush failure. Production starts at 3 s and
    /// doubles up to 48 s; tests shorten it.
    @ObservationIgnored var flushRetryBaseDelay: TimeInterval = 3
    /// Threads already hydrated from `docs`, so repeated view calls do not
    /// re-read and re-sort a document they have seen.
    private var loadedThreadIDs: Set<String> = []
    /// Chats whose thread an async load/prewarm is currently reading off the
    /// main actor. Observable so views show/clear a loading indicator cleanly.
    private var prewarmingThreadIDs: Set<String> = []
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

    private enum ChatAttention: Equatable {
        case approval
        case answer
    }
    /// Insertion order of `chatImages`, used to evict the oldest entry.
    private var chatImageOrder: [String] = []

    /// Serial writes of live chat rows. Nil when the document store could not
    /// be opened.
    private var chatPipeline: ChatDocWritePipeline?
    /// Small on-disk cache for the chat versions and desktop epoch. It is only
    /// used by the production initializer; tests inject their own or none.
    private var localCache: LocalCache?
    @ObservationIgnored private var previewCache: [String: String] = [:]
    @ObservationIgnored private var recentChatIDs: [String] = []
    @ObservationIgnored private var pendingSendChatIDs: Set<String> = []
    @ObservationIgnored private var pendingWarmupDocs: LocalDocs?
    @ObservationIgnored private let defersChatDocumentLoad: Bool
    private static let boundedPrewarmLimit = 3
    /// Versions known to be covered by a durable document batch. A relaunch
    /// only asks for a delta when both these and the matching epoch survive.
    @ObservationIgnored private var persistedChatVersions: [String: UInt64] = [:]
    @ObservationIgnored private var persistedSyncEpoch: String?
    /// A failed batch makes that chat's version unsafe to advertise until a
    /// full snapshot succeeds; a relaunch then asks for the whole thread.
    @ObservationIgnored private var versionBlockedChats: Set<String> = []
    @ObservationIgnored private var markReadInFlight: [String: Int] = [:]

    static let chatImageLimit = 32

    private struct ThreadProjection {
        let revision: Int
        let rows: [ThreadRow]
        let needsAnswer: Bool
    }

    /// The Bot conversation's memoized rows, keyed by the authoritative thread
    /// revision the way `threadProjections` is.
    private struct BotRowProjection {
        let revision: Int
        let rows: [BotRow]
    }

    init(
        client: (any JijmClientProtocol)? = nil,
        pool: HostPool? = nil,
        now: @escaping () -> Date = Date.init,
        calendar: Calendar = .current,
        docs: LocalDocs? = nil,
        docsDirectory: URL? = nil,
        defaults: UserDefaults = .standard,
        cache: LocalCache? = nil
    ) {
        self.client = client
        self.now = now
        self.calendar = calendar
        self.defaults = defaults
        self.mutedChatIDs = Set(defaults.stringArray(forKey: "jijm.mutedChats") ?? [])
        self.resolvedReplyItems = defaults.dictionary(forKey: "jijm.resolvedReplies") as? [String: String] ?? [:]
        // Tests and previews pass a client, pool or document store; only the
        // production initializer opts into the shared version cache. That
        // keeps parallel test cases from reading each other's file.
        if let cache {
            self.localCache = cache
        } else if docs == nil, docsDirectory == nil, pool == nil, client == nil {
            self.localCache = LocalCache()
        } else {
            self.localCache = nil
        }
        // `docsDirectory` is a test seam: production opens the default
        // Application Support directory. A failed open leaves the model
        // usable for live events and says offline storage is unavailable.
        let localDocs: LocalDocs?
        let deferChatLoad: Bool
        if let docs {
            localDocs = docs
            deferChatLoad = !docs.loadsChatsOnOpen
        } else if let docsDirectory {
            localDocs = try? LocalDocs(directory: docsDirectory)
            deferChatLoad = false
        } else {
            localDocs = try? LocalDocs(loadChatsOnOpen: false)
            deferChatLoad = true
        }
        defersChatDocumentLoad = deferChatLoad

        // Production runs one client per paired host. Tests keep injecting a
        // single fake client so the existing view-state tests stay direct.
        let resolvedPool: HostPool?
        if let pool {
            resolvedPool = pool
        } else if client == nil {
            resolvedPool = HostPool(vault: HostVaultFactory.make(), docs: localDocs)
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
        let cachedState = localCache?.load()
        previewCache = cachedState?.previews ?? [:]
        restoreFromDocs()
        seedPersistedChatVersions(cached: cachedState)
        chatPipeline = makeChatPipeline(docs: localDocs)
        startEventLoop()
        // Warm the restored bot conversations once, now that the workspace
        // names them: the Bot tab's first body pass then reads memoized rows
        // instead of loading a document inside the tap. Workspace
        // re-projections deliberately do not re-run this.
        if deferChatLoad, let localDocs {
            pendingWarmupDocs = localDocs
        } else {
            prewarmBotThreads()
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


    // MARK: - Document writes and chat-version cache

    private func makeChatPipeline(docs: LocalDocs?) -> ChatDocWritePipeline? {
        guard let docs else { return nil }
        return ChatDocWritePipeline(
            writer: { jobs in
                ChatDocPersister.write(jobs, docs: docs)
            },
            onResult: { [weak self] failed, jobs in
                Task { @MainActor [weak self] in
                    self?.applyDocWriteResult(failed: failed, jobs: jobs)
                }
            },
            workspaceFlusher: {
                do {
                    try docs.flushWorkspaceWrites()
                    return true
                } catch {
                    return false
                }
            },
            onWorkspaceFlushResult: { [weak self] ok in
                Task { @MainActor [weak self] in
                    if ok {
                        self?.localDocsWriteFailed = false
                    } else {
                        self?.noteLocalDocsWriteFailure()
                    }
                }
            }
        )
    }

    /// Seeds the delta handshake from the last launch. Both the version and
    /// the desktop process epoch must survive; a new desktop epoch makes the
    /// host answer with a full snapshot instead.
    private func seedPersistedChatVersions(cached: LocalCacheState?) {
        guard let docs, let cached else { return }
        let live = Set(
            docs.workspaceSnapshot().chats.filter { !$0.value.deleted }.keys
        )
        let repaired = docs.repairedStreamRowChatIDs
        chatVersions = cached.chatVersions.filter { live.contains($0.key) && !repaired.contains($0.key) }
        persistedChatVersions = chatVersions
        persistedSyncEpoch = cached.syncEpoch
        if let epoch = cached.syncEpoch {
            syncEpoch = epoch
        }
        recentChatIDs = cached.recentChatIDs.filter { live.contains($0) && !botChatIDs.contains($0) }
        pendingSendChatIDs = Set((cached.pendingSendChatIDs ?? []).filter { live.contains($0) })
        pendingSendChatIDs.formUnion(docs.indexedPendingLocalChatIDs().filter { live.contains($0) })
    }

    private func applyDocWriteResult(
        failed: Set<String>,
        jobs: [ChatDocPersistJob]
    ) {
        var versions: [String: UInt64] = [:]
        for job in jobs where failed.contains(job.chatID) == false {
            guard let version = job.version else { continue }
            versions[job.chatID] = max(versions[job.chatID] ?? 0, version)
        }
        recordDocWriteOutcome(failed: failed, versions: versions)
    }

    private func applyFlushResult(_ result: ChatDocWritePipeline.FlushResult) {
        recordDocWriteOutcome(failed: result.failed, versions: result.versions)
    }

    private func recordDocWriteOutcome(
        failed: Set<String>,
        versions: [String: UInt64]
    ) {
        if failed.isEmpty {
            localDocsWriteFailed = false
        } else {
            // Never advertise a version whose preceding rows may be missing:
            // a relaunch will ask for the full thread instead.
            for chatID in failed {
                versionBlockedChats.insert(chatID)
                persistedChatVersions.removeValue(forKey: chatID)
            }
            noteLocalDocsWriteFailure()
        }
        for (chatID, version) in versions
        where versionBlockedChats.contains(chatID) == false {
            if let known = persistedChatVersions[chatID], known >= version {
                continue
            }
            persistedChatVersions[chatID] = version
        }
        savePersistedChatVersions()
        if !failed.isEmpty {
            // The failure must also reach the tiny version cache now: a
            // suspension must not leave a version that claims unwritten rows.
            localCache?.flush()
        }
    }

    private func savePersistedChatVersions() {
        guard let localCache else { return }
        let state = LocalCacheState(
            chatVersions: persistedChatVersions,
            recentChatIDs: recentChatIDs,
            syncEpoch: persistedSyncEpoch,
            previews: previewCache,
            pendingSendChatIDs: pendingSendChatIDs.isEmpty ? nil : pendingSendChatIDs.sorted()
        )
        localCache.scheduleSave(state)
    }

    /// Tells the chat's host which projection version the app applied. A
    /// dropped delta never advances the cursor, so the host sees the gap and
    /// answers with a full snapshot instead of another delta on an unseen
    /// base. The call is best-effort: the persisted version still drives the
    /// next chat.open when the ack cannot be sent.
    private func acknowledgeChat(_ chatID: String, version: UInt64) {
        guard let client = chatClient(chatID) else { return }
        Task { try? await client.ackChat(chatID, version: version) }
    }

    /// Records a chat open so the next launch's bounded prewarm loads the
    /// person's most recent non-bot conversations first.
    private func recordChatOpen(_ chatID: String) {
        guard !botChatIDs.contains(chatID) else { return }
        var updated = recentChatIDs.filter { $0 != chatID }
        updated.insert(chatID, at: 0)
        if updated.count > LocalCache.chatLimit {
            updated = Array(updated.prefix(LocalCache.chatLimit))
        }
        guard updated != recentChatIDs else { return }
        recentChatIDs = updated
        savePersistedChatVersions()
    }

    /// Records the desktop epoch that came with hello, so a relaunch against
    /// the same desktop process can still receive deltas.
    private func rememberPersistedEpoch(_ epoch: String) {
        guard persistedSyncEpoch != epoch else { return }
        persistedSyncEpoch = epoch
        savePersistedChatVersions()
    }

    /// The client for a chat: its bound host, or the last-used host for an
    /// unbound chat. Single-client mode always answers with the injected fake.
    func chatClient(_ chatID: String) -> (any JijmClientProtocol)? {
        if let pool {
            return pool.client(forChat: chatID)
        }
        return client
    }

    // MARK: - Host routing
    //
    // Every host-scoped call resolves its host from the thing it acts on:
    // a chat, a project, a run, or the explicitly selected tool host. There
    // is no "all hosts" or implicit last-used client; an unresolvable target
    // yields nil and the caller reports "not connected".

    /// The client of one paired host. Single-host mode has only `client`.
    func hostClient(_ hostID: String?) -> (any JijmClientProtocol)? {
        guard let pool else { return client }
        guard let hostID, !hostID.isEmpty else { return nil }
        return pool.client(forHost: hostID)
    }

    func isHostReady(_ hostID: String?) -> Bool {
        guard let pool else { return connection.isReady }
        guard let hostID, !hostID.isEmpty else { return false }
        return pool.state(for: hostID).isReady
    }

    /// The host that owns a run: the caller's host, or the one the run list
    /// reported it from.
    private func runHostID(runID: String, hostID: String?) -> String? {
        if let hostID, !hostID.isEmpty { return hostID }
        guard pool != nil else { return nil }
        let owners = runs.filter { $0.id == runID && !$0.hostID.isEmpty }
        return owners.count == 1 ? owners[0].hostID : nil
    }

    private func readyClient(forRun runID: String, hostID: String?) -> (any JijmClientProtocol)? {
        let owner = runHostID(runID: runID, hostID: hostID)
        guard isHostReady(owner), let client = hostClient(owner) else {
            setNotice("未连接 Mac，无法操作该运行")
            return nil
        }
        return client
    }

    /// A project's client: the host that owns the project, else (a project
    /// no host has claimed yet) whichever host is ready.
    func projectClient(for projectID: String) -> (any JijmClientProtocol)? {
        guard let pool else { return client }
        let hostID = projectHostID(for: projectID)
        if !hostID.isEmpty {
            return pool.client(forHost: hostID)
        }
        return pool.readyClient() ?? pool.lastUsedClient()
    }

    func projectHostReady(_ projectID: String) -> Bool {
        guard pool != nil else { return connection.isReady }
        let hostID = projectHostID(for: projectID)
        if !hostID.isEmpty { return isHostReady(hostID) }
        return connection.isReady
    }

    // MARK: Tool host (shell)

    /// The one host the personal shell talks to. It is an explicit selection,
    /// defaulting to the last-used host, and every shell call and event is
    /// scoped to it.
    var effectiveToolHostID: String? {
        guard let pool else { return nil }
        if let id = toolHostID, pool.entries.contains(where: { $0.id == id }) {
            return id
        }
        return lastUsedHostID
    }

    var toolHostReady: Bool {
        guard pool != nil else { return connection.isReady }
        return isHostReady(effectiveToolHostID)
    }

    var toolHostReadyEpoch: Int {
        let key = pool == nil ? "" : (effectiveToolHostID ?? "")
        return hostReadyEpoch[key] ?? 0
    }

    func toolClient() -> (any JijmClientProtocol)? {
        hostClient(effectiveToolHostID)
    }

    private var activeToolKey: String {
        toolStateKey(for: effectiveToolHostID)
    }

    private func toolStateKey(for hostID: String?) -> String {
        guard pool != nil else { return "" }
        return hostID ?? effectiveToolHostID ?? ""
    }

    /// Switches the shell to another host. Each host keeps its own cached shell
    /// state; only the active VT stream on the previous host is released.
    func selectToolHost(_ hostID: String) async {
        guard pool != nil, hostID != effectiveToolHostID else { return }
        let oldHostID = effectiveToolHostID
        let oldKey = toolStateKey(for: oldHostID)
        let old = hostClient(oldHostID)
        shellFrameHandler = nil
        shellHostStates[oldKey]?.watched = false
        toolHostID = hostID
        try? await old?.shellDetach()
        try? await old?.shellUnwatch()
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

    /// The host bound to a chat, in the three states a person's own row
    /// distinguishes. An unbound chat reads the aggregate connection, exactly
    /// like `isChatHostReady`.
    func chatHostHealth(_ chatID: String) -> ChatHostHealth {
        guard let pool else { return ChatHostHealth.from(connection) }
        guard let hostID = pool.hostID(forChat: chatID) else {
            return ChatHostHealth.from(connection)
        }
        return ChatHostHealth.from(pool.state(for: hostID))
    }

    /// The label under one of the person's own rows, or nil when the row has
    /// nothing beyond live progress to report.
    func userRowStatusText(_ status: ItemSyncStatus, chatID: String, itemID: String? = nil) -> String? {
        let health = chatHostHealth(chatID)
        if status == .pendingSync, health.isOnline, let itemID,
           let refusal = queuedSendRefusals[chatID]?[itemID] {
            return "未送达 · \(refusal)"
        }
        return ChatUserExecLabel.text(for: status, health: health)
    }

    // MARK: - Hosts

    /// One row per paired host, projected from the pool in vault order. A
    /// single injected fake client gets a one-row projection from its pairing.
    private func refreshHostState() {
        if let pool {
            var projected = pool.entries
            for index in projected.indices {
                projected[index].path = hostPaths[projected[index].id]
            }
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
            state: connection,
            path: hostPaths[pairing.hostKey]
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
        // The host's role travels in the shared workspace. Restoring it here
        // keeps a bot conversation out of the ordinary list on the very first
        // frame, before any live chats event can arrive.
        botChatIDs = Set(
            snapshot.chats
                .filter { !$0.value.deleted && $0.value.role == "bot" }
                .map(\.key)
        )

        let projectRows = snapshot.projects
            .filter { !$0.value.deleted }
            .sorted { left, right in
                if left.value.createdAt != right.value.createdAt {
                    return left.value.createdAt < right.value.createdAt
                }
                return left.key < right.key
            }
        projects = projectRows
            .filter { !$0.value.botHome }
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
                    path: project.path,
                    hostID: project.hostId,
                    ownerHomeID: project.ownerHomeId,
                    ownerBotID: project.ownerBotId
                )
            }
        // A standalone bot's storage home is not a project row on this phone;
        // only its bot records are kept, so the Bots list survives a launch
        // before the bot's chat has ever been opened.
        botHomes = projectRows
            .filter { $0.value.botHome }
            .map { (id, home) in
                BotHomeSummary(id: id, name: home.name, hostID: home.hostId, bots: home.bots)
            }

        // The workspace document carries no live activity: the status,
        // attention flags and run id come from the host's chats frame. A
        // projection rebuild keeps them by chat, or a workspace re-projection
        // drops every active row out of 动态 until the next live frame.
        let liveRows = Dictionary(uniqueKeysWithValues: chats.map { ($0.id, $0) })
        let mapped = snapshot.chats
            .filter { !$0.value.deleted }
            .map { (id, chat) -> ChatSummary in
                let hostID = chat.hostId == docs.deviceID ? "" : chat.hostId
                let live = liveRows[id].flatMap { previous in
                    previous.hostID == hostID ? previous : nil
                }
                let updatedMS = chat.updatedAt
                let updated = Date(timeIntervalSince1970: Double(updatedMS) / 1000)
                let projectName: String
                if let project = snapshot.projects[chat.projectId], !project.name.isEmpty {
                    projectName = project.name
                } else {
                    projectName = chat.projectId
                }
                let host = hostInfo(hostID)
                return ChatSummary(
                    id: id,
                    title: chat.title.isEmpty ? "未命名对话" : chat.title,
                    project: projectName,
                    time: timeText(for: updated),
                    preview: previewCache[id]
                        ?? (defersChatDocumentLoad ? "" : Self.preview(chatID: id, docs: docs)),
                    status: live?.status ?? .idle,
                    turnRunning: live?.turnRunning,
                    day: dayGroup(for: updated),
                    needsApproval: live?.needsApproval ?? false,
                    needsAnswer: live?.needsAnswer ?? false,
                    replyAttention: replyAttention(live?.replyAttention, chatID: id, running: live?.turnRunning == true),
                    unread: live?.unread ?? false,
                    hibernated: live?.hibernated ?? false,
                    runID: live?.runID,
                    projectID: chat.projectId,
                    role: chat.role ?? "",
                    botID: chat.botId ?? "",
                    parentChat: chat.parentChat ?? "",
                    updatedMS: updatedMS,
                    archivedAt: chat.archivedAt ?? 0,
                    hostID: hostID,
                    hostName: host.name,
                    hostOnline: host.online
                )
            }
        // Remote deletions already left both the workspace and the local
        // store, so the list is exactly the live rows.
        chats = mapped.sorted { $0.updatedMS > $1.updatedMS }
        rebuildFilters()
    }

    /// Re-projects the workspace after a local reset or delete. Rows that
    /// were deleted or are missing leave the list, their
    /// cached thread and per-chat state go, and a selection inside one of
    /// them is closed instead of leaving the reader in a dead chat.
    private func applyWorkspaceProjection() {
        guard let docs else { return }
        let snapshot = docs.workspaceSnapshot()
        restoreFromDocs()

        let live = Set(snapshot.chats.filter { !$0.value.deleted }.map(\.key))
        let dropped = Set(threads.keys)
            .union(threadContents.keys)
            .union(chatVersions.keys)
            .subtracting(live)
        for chatID in dropped {
            threads.removeValue(forKey: chatID)
            threadContents.removeValue(forKey: chatID)
            queuedSendRefusals.removeValue(forKey: chatID)
            threadRevisions.removeValue(forKey: chatID)
            threadContentRevisions.removeValue(forKey: chatID)
            threadProjections.removeValue(forKey: chatID)
            threadProjectionBuilds.removeValue(forKey: chatID)
            botRowProjections.removeValue(forKey: chatID)
            botThreadRowBuilds.removeValue(forKey: chatID)
            pendingThreadPublishes.remove(chatID)
            persistedChatVersions.removeValue(forKey: chatID)
            loadedThreadIDs.remove(chatID)
        }
        if !dropped.isEmpty {
            savePersistedChatVersions()
        }
        chatVersions = Dictionary(uniqueKeysWithValues:
            chatVersions.filter { live.contains($0.key) }
        )
        previewCache = previewCache.filter { live.contains($0.key) }
        chatSettings = Dictionary(uniqueKeysWithValues:
            chatSettings.filter { live.contains($0.key) }
        )
        chatCommands = Dictionary(uniqueKeysWithValues:
            chatCommands.filter { live.contains($0.key) }
        )
        chatCommandsUnsupported = chatCommandsUnsupported.filter { live.contains($0) }
        chatCommandsRequested = chatCommandsRequested.filter { live.contains($0) }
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
        chatImagesFailed = Set(chatImagesFailed.filter { key in
            !prefixes.contains { key.hasPrefix($0) }
        })
        chatImageOrder.removeAll { key in
            prefixes.contains { key.hasPrefix($0) }
        }
        if let current = currentChatID, !live.contains(current) {
            currentChatID = nil
        }
        syncUnreadChatIDs()
        applyHostStatesToChats()
    }

    /// The latest item's plain-text row preview; the host owns the synced
    /// value, and this keeps the local cache and optimistic rows in step.
    private nonisolated static func preview(chatID: String, docs: LocalDocs) -> String {
        guard let items = try? docs.loadChatItems(chatID) else { return "" }
        for item in items.reversed() {
            let line = previewLine(item.text)
            if !line.isEmpty { return line }
        }
        return ""
    }

    private nonisolated static func previewLine(_ text: String) -> String {
        ChatPreviewText.normalize(text)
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
            handle(hostEvent.event, from: hostEvent.hostID)
            return
        }
        if case .state(let state) = hostEvent.event {
            if state.isReady {
                bumpHostReadyEpoch(for: hostEvent.hostID)
            } else {
                screenCastSupportedHosts.remove(hostEvent.hostID)
                screenCastHosts.remove(hostEvent.hostID)
                screenCastControlHosts.remove(hostEvent.hostID)
                screenCastVirtualDisplayHosts.remove(hostEvent.hostID)
                screenCastHevcHosts.remove(hostEvent.hostID)
                screenCastUnavailableReasons.removeValue(forKey: hostEvent.hostID)
                chatRestartHosts.remove(hostEvent.hostID)
                chatBlobImageHosts.remove(hostEvent.hostID)
                chatAttachmentHosts.remove(hostEvent.hostID)
            }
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
            if state.isReady {
                if pool == nil {
                    bumpHostReadyEpoch(for: nil)
                }
            } else {
                screenCastSupportedHosts.remove(hostID ?? "")
                screenCastHosts.remove(hostID ?? "")
                screenCastControlHosts.remove(hostID ?? "")
                screenCastVirtualDisplayHosts.remove(hostID ?? "")
                screenCastHevcHosts.remove(hostID ?? "")
                screenCastUnavailableReasons.removeValue(forKey: hostID ?? "")
                chatRestartHosts.remove(hostID ?? "")
                chatBlobImageHosts.remove(hostID ?? "")
                chatAttachmentHosts.remove(hostID ?? "")
            }
            applyConnectionState(state)
        case .chats(let payload):
            applyChats(payload, from: hostID)
        case .runs(let payload):
            applyRuns(payload, from: hostID)
        case .projects(let payload):
            applyProjects(payload, from: hostID)
        case .chat(let payload):
            applyChat(payload)
        case .chatDelta(let payload):
            applyChatDelta(payload)
        case .terminal(let payload):
            applyTerminal(payload, from: hostID)
        case .shell(let payload):
            applyShell(payload, from: hostID)
        case .shellFrame(let frame):
            shellFrameHandler?(frame)
        case .terminalFrame(let frame):
            let key = TerminalFrameKey(hostID: hostID ?? "", runID: frame.runID)
            terminalFrameHandlers[key]?(frame)
        case .hello(let payload):
            let capabilityHostID = hostID ?? ""
            if let capability = payload.screenCast {
                screenCastSupportedHosts.insert(capabilityHostID)
                if capability.available {
                    screenCastHosts.insert(capabilityHostID)
                    screenCastUnavailableReasons.removeValue(forKey: capabilityHostID)
                } else {
                    screenCastHosts.remove(capabilityHostID)
                    if let reason = capability.reason {
                        screenCastUnavailableReasons[capabilityHostID] = reason
                    } else {
                        screenCastUnavailableReasons.removeValue(forKey: capabilityHostID)
                    }
                }
                if capability.available, capability.canControl {
                    screenCastControlHosts.insert(capabilityHostID)
                } else {
                    screenCastControlHosts.remove(capabilityHostID)
                }
                if capability.available, capability.virtualDisplay == true {
                    screenCastVirtualDisplayHosts.insert(capabilityHostID)
                } else {
                    screenCastVirtualDisplayHosts.remove(capabilityHostID)
                }
                if capability.available, capability.codecs?.contains("hevc") == true {
                    screenCastHevcHosts.insert(capabilityHostID)
                } else {
                    screenCastHevcHosts.remove(capabilityHostID)
                }
            } else {
                screenCastSupportedHosts.remove(capabilityHostID)
                screenCastHosts.remove(capabilityHostID)
                screenCastControlHosts.remove(capabilityHostID)
                screenCastVirtualDisplayHosts.remove(capabilityHostID)
                screenCastHevcHosts.remove(capabilityHostID)
                screenCastUnavailableReasons.removeValue(forKey: capabilityHostID)
            }
            if payload.chatRestart == true {
                chatRestartHosts.insert(capabilityHostID)
            } else {
                chatRestartHosts.remove(capabilityHostID)
            }
            if payload.chatBlobImages == true {
                chatBlobImageHosts.insert(capabilityHostID)
            } else {
                chatBlobImageHosts.remove(capabilityHostID)
            }
            if payload.chatAttachments == true {
                chatAttachmentHosts.insert(capabilityHostID)
            } else {
                chatAttachmentHosts.remove(capabilityHostID)
            }
            if let version = payload.serverVersion, isPrimaryHost(hostID) {
                serverVersion = version
            }
            if let epoch = payload.syncEpoch {
                syncEpochByHost[hostID ?? ""] = epoch
                if isPrimaryHost(hostID) {
                    syncEpoch = epoch
                    rememberPersistedEpoch(epoch)
                }
            }
            lastSync = now()
        case .notice(let payload):
            notice = payload.text
        case .chatSettings(let payload):
            applyChatSettings(payload.settings, chatID: payload.chatID)
        case .chatCommands(let payload):
            applyChatCommands(payload.state, chatID: payload.chatID)
        case .chatBtw(let payload):
            applyChatBtw(payload)
        case .chatAgentStatus(let payload):
            applyChatAgentStatus(payload)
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
        } else {
            resetFlushRetry()
            connectionPath = nil
            hostPaths.removeAll()
            // Both projections describe the live desktop; do not show them as
            // current while the connection is down.
            chatSettings.removeAll()
            chatCommands.removeAll()
            chatCommandsLoading.removeAll()
            chatCommandsUnsupported.removeAll()
            chatCommandsRequested.removeAll()
            chatAgentStatuses.removeAll()
            gitStates.removeAll()
            gitDiffs.removeAll()
            gitCommits.removeAll()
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
        case .chatCommands(let payload):
            return chatBelongs(payload.chatID, to: hostID)
        case .chatBtw(let payload):
            return chatBelongs(payload.chatID, to: hostID)
        case .chatAgentStatus(let payload):
            return chatBelongs(payload.chatID, to: hostID)
        case .shellFrame:
            // Only the active tool host's VT stream is attached to ShellView.
            return hostID == effectiveToolHostID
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
    /// Settings can label the path without a second event type. Every ready
    /// host answers for its own row; the card itself follows the last-used
    /// ready host, then the first ready one.
    private func refreshConnectionPath() {
        Task { [weak self] in
            guard let self else { return }
            guard let pool = self.pool else {
                let path: ConnectionPath?
                if let client = self.client {
                    path = await client.currentConnectionPath()
                } else {
                    path = nil
                }
                guard self.connection.isReady else { return }
                self.connectionPath = path
                if let path, let key = self.pairing?.hostKey {
                    self.hostPaths = [key: path]
                } else {
                    self.hostPaths = [:]
                }
                self.refreshHostState()
                return
            }

            var paths: [String: ConnectionPath] = [:]
            for entry in pool.entries where entry.state.isReady {
                guard let client = pool.client(forHost: entry.id) else { continue }
                if let path = await client.currentConnectionPath() {
                    paths[entry.id] = path
                }
            }
            guard self.connection.isReady else { return }
            self.hostPaths = paths
            let readyID = pool.lastUsedID.flatMap { paths[$0] != nil ? $0 : nil }
                ?? pool.entries.first { paths[$0.id] != nil }?.id
            self.connectionPath = readyID.flatMap { paths[$0] }
            self.refreshHostState()
        }
    }

    private func applyChats(_ payload: ChatsEventPayload, from hostID: String? = nil) {
        // A payload from one host must not tombstone rows another host owns,
        // so an omitted chat simply stays as it is. A locally deleted chat
        // also stays gone even if the host still lists it until the tombstone
        // reaches the desktop.
        if let docs {
            let incomingIDs = Set(payload.chats.map(\.id))
            let pending = docs.workspaceSnapshot().chats.filter {
                Self.isLocalPendingChatID($0.key) && !$0.value.deleted
            }
            for (oldID, row) in pending {
                let hostChatID = Self.clientChatID(forLocalChatID: oldID)
                guard incomingIDs.contains(hostChatID) else { continue }
                if let hostID, !hostID.isEmpty,
                   !row.hostId.isEmpty, row.hostId != hostID {
                    continue
                }
                do {
                    try adoptLocalPendingChatID(oldID, to: hostChatID, docs: docs)
                    ConnectionLog.shared.info(
                        "local pending chat adopted from host old=\(oldID) new=\(hostChatID)"
                    )
                } catch {
                    noteLocalDocsWriteFailure()
                }
            }
        }
        let initialChats = docs?.workspaceSnapshot().chats ?? [:]
        let tombstoned = Set(
            initialChats
                .filter { $0.value.deleted }
                .map { $0.key }
        )
        let dtos = payload.chats.filter {
            chatBelongs($0.id, to: hostID) && !tombstoned.contains($0.id)
        }
        // A host that sends archived_at owns the archive state, and it sends the
        // archived rows with it. One that omits the field hides them instead,
        // so the rows the person archived here stay their own.
        let hostOwnsArchive = payload.chats.contains { $0.archivedAt != nil }
        var storedHostIDs: [String: String] = [:]
        if let docs {
            let upserts = dtos.map { dto -> LocalDocs.WorkspaceChatUpsert in
                let role = dto.role?.trimmingCharacters(in: .whitespacesAndNewlines)
                let wireRole = (role?.isEmpty == false) ? role : nil
                return LocalDocs.WorkspaceChatUpsert(
                    id: dto.id,
                    title: dto.title,
                    projectID: dto.projectID,
                    hostID: dto.hostID ?? hostID,
                    correctHostID: dto.hostID,
                    role: wireRole,
                    botID: dto.botID,
                    parentChat: dto.parentChat,
                    updatedAt: dto.updatedMS,
                    archivedAt: dto.archivedAt
                )
            }
            do {
                let result = try docs.applyWorkspaceChatsBuffered(upserts)
                storedHostIDs = result.hostIDs
                if result.wroteAny {
                    chatPipeline?.scheduleWorkspaceFlush()
                }
                localDocsWriteFailed = false
            } catch {
                noteLocalDocsWriteFailure()
                storedHostIDs = initialChats.mapValues(\.hostId)
            }
        }
        // A role of bot marks the project's own chat; the Bot surface lists
        // one entry per project from these rows. The field is additive, so an
        // older host simply never fills it: in that case the set keeps what
        // the phone already learned, including the role restored from the
        // local document.
        for dto in dtos {
            guard let role = dto.role?.trimmingCharacters(in: .whitespacesAndNewlines),
                  !role.isEmpty else { continue }
            if role == "bot" {
                botChatIDs.insert(dto.id)
            } else {
                botChatIDs.remove(dto.id)
            }
        }
        let current = now()
        let mapped = dtos.map { dto -> ChatSummary in
            let updated = dto.updatedMS.map { Date(timeIntervalSince1970: Double($0) / 1000) } ?? current
            let storedHostID = storedHostIDs[dto.id] ?? ""
            let rowHostID: String
            if !storedHostID.isEmpty, storedHostID != docs?.deviceID {
                rowHostID = storedHostID
            } else {
                rowHostID = hostID ?? ""
            }
            let host = hostInfo(rowHostID)
            // Older hosts omit the additive bot fields. The row the phone
            // already holds (and persisted) keeps them rather than losing
            // which bot a work chat belongs to.
            let cached = initialChats[dto.id]
            let role = (dto.role ?? cached?.role ?? "")
                .trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
            return ChatSummary(
                id: dto.id,
                title: dto.title ?? "未命名对话",
                project: dto.projectName ?? dto.projectID ?? "",
                time: timeText(for: updated),
                preview: dto.preview ?? "",
                status: ChatStatus(rawValue: dto.status ?? "") ?? .idle,
                turnRunning: dto.turnRunning,
                day: dayGroup(for: updated),
                needsApproval: dto.needsApproval ?? false,
                needsAnswer: dto.needsAnswer ?? false,
                replyAttention: replyAttention(dto.replyAttention, chatID: dto.id, running: dto.turnRunning == true),
                unread: (markReadInFlight[dto.id, default: 0] > 0) ? false : (dto.unread ?? false),
                hibernated: dto.hibernated ?? false,
                runID: dto.runIDs?.first,
                projectID: dto.projectID ?? cached?.projectId ?? "",
                role: role,
                botID: dto.botID ?? cached?.botId ?? "",
                parentChat: dto.parentChat ?? cached?.parentChat ?? "",
                updatedMS: dto.updatedMS ?? 0,
                // The host owns the stamp. Only a host without the field
                // leaves the row the phone remembers in place.
                archivedAt: dto.archivedAt ?? cached?.archivedAt ?? 0,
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
            // A host that sends archived_at also sends the archived rows, so a
            // row it leaves out is gone rather than hidden. A host without the
            // field hides them, and a row the person archived here stays put.
            let keptRows = hostOwnsArchive ? [] : chats.filter { $0.archivedAt > 0 }
            let missing = keptRows.filter { row in
                !mapped.contains { $0.id == row.id }
            }
            chats = (mapped + missing).sorted { $0.updatedMS > $1.updatedMS }
        }
        syncUnreadChatIDs()
        for summary in mapped where !summary.preview.isEmpty {
            previewCache[summary.id] = summary.preview
        }
        rebuildFilters()
        botChatIDs.formIntersection(Set(chats.map(\.id)))
        lastSync = current
        savePersistedChatVersions()
    }

    /// Posts a local notification only when a chat moves from “nothing to do”
    /// (or a different kind of card) to a pending approval/question while the
    /// app is in the background. iOS may suspend the app after a short while;
    /// the Settings copy says so instead of promising push delivery.
    ///
    /// An archived chat never notifies: hiding a chat is the person saying they
    /// are not watching it, the same rule the desktop applies, and archived
    /// rows now arrive with their stamp instead of being left out.
    private func notifyNewAttention(_ mapped: [ChatSummary]) {
        var current: [String: ChatAttention] = [:]
        for chat in mapped where chat.needsApproval && chat.archivedAt == 0 {
            current[chat.id] = chat.needsAnswer ? .answer : .approval
        }
        let previous = seenAttention
        seenAttention = current
        guard !appIsActive,
              defaults.bool(forKey: Self.notificationsKey) else { return }
        for chat in mapped where chat.archivedAt == 0 {
            guard !mutedChatIDs.contains(chat.id),
                  let kind = current[chat.id], previous[chat.id] != kind else { continue }
            AttentionNotifications.shared.post(
                chatID: chat.id,
                title: chat.title,
                needsAnswer: kind == .answer
            )
        }
    }

    private func applyProjects(_ payload: ProjectsEventPayload, from hostID: String? = nil) {
        if let docs {
            let upserts = payload.projects.map { dto in
                LocalDocs.WorkspaceProjectUpsert(
                    id: dto.id,
                    name: dto.name,
                    path: dto.path,
                    hostID: dto.hostID ?? hostID,
                    correctHostID: dto.hostID,
                    botHome: dto.botHome,
                    ownerHomeID: dto.ownerHomeID,
                    ownerBotID: dto.ownerBotID,
                    bots: dto.bots.map { bots in
                        bots.map { ProjectBotRow(id: $0.id, name: $0.name ?? "") }
                    }
                )
            }
            do {
                if try docs.applyWorkspaceProjectsBuffered(upserts) {
                    chatPipeline?.scheduleWorkspaceFlush()
                }
                localDocsWriteFailed = false
            } catch {
                noteLocalDocsWriteFailure()
            }
        }
        let work = payload.projects.filter { $0.botHome != true }.map {
            ProjectSummary(
                id: $0.id, name: $0.name, machine: $0.machine, path: $0.path,
                hostID: $0.hostID ?? hostID ?? "",
                ownerHomeID: $0.ownerHomeID ?? "", ownerBotID: $0.ownerBotID ?? ""
            )
        }
        let homes = payload.projects.filter { $0.botHome == true }.map {
            BotHomeSummary(
                id: $0.id, name: $0.name, hostID: $0.hostID ?? hostID ?? "",
                bots: ($0.bots ?? []).map { ProjectBotRow(id: $0.id, name: $0.name ?? "") }
            )
        }
        if pool != nil {
            var merged = projects
            for project in work {
                if let index = merged.firstIndex(where: { $0.id == project.id }) {
                    merged[index] = project
                } else {
                    merged.append(project)
                }
            }
            projects = merged
            var mergedHomes = botHomes
            for home in homes {
                if let index = mergedHomes.firstIndex(where: { $0.id == home.id }) {
                    mergedHomes[index] = home
                } else {
                    mergedHomes.append(home)
                }
            }
            botHomes = mergedHomes
        } else {
            projects = work
            botHomes = homes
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
                hostID: hostID ?? "",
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
                terminalText: terminalTexts[Self.terminalKey(host: hostID, runID: dto.id)] ?? "",
                createdMS: dto.createdMS ?? 0
            )
        }
        if pool != nil {
            var merged = runs
            for run in mapped {
                if let index = merged.firstIndex(where: { $0.key == run.key }) {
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
        // A snapshot that was already in flight when the chat was deleted must
        // not restore its thread or re-select it.
        guard !isTombstoned(payload.chatID) else { return }
        let traceStart = BotEntryTrace.enabled ? BotEntryTrace.now() : 0
        let echoed = docs?.reconcileOutboxEcho(
            chatID: payload.chatID, items: payload.items
        ) ?? []
        enqueuePersist(
            items: payload.items,
            chatID: payload.chatID,
            version: payload.version,
            replace: payload.truncated != true,
            dropStaleStreamRows: payload.truncated == true
        )
        if payload.truncated == true {
            mergeChatWindow(payload, dropping: echoed)
        } else {
            var items = payload.items.map(Self.message(from:))
            // The snapshot is the host's document, which cannot hold a write it
            // has not consumed yet. Keep queued local rows in the projection.
            items.append(contentsOf: queuedLocalMessages(
                chatID: payload.chatID,
                excluding: Set(payload.items.map(\.id))
            ))
            items.removeAll { echoed.contains($0.id) }
            setThreadContents(items, for: payload.chatID, immediate: false)
        }
        loadedThreadIDs.insert(payload.chatID)
        if let version = payload.version {
            chatVersions[payload.chatID] = version
            acknowledgeChat(payload.chatID, version: version)
        }
        currentChatID = payload.chatID
        lastSync = now()
        startQueuedFlushIfPending(chatID: payload.chatID)
        if BotEntryTrace.enabled {
            BotEntryTrace.event("applyChat", [
                "chat": payload.chatID,
                "items": "\(payload.items.count)",
                "truncated": payload.truncated == true ? "true" : "false",
                "publish": "scheduled",
                "ms": BotEntryTrace.millis(BotEntryTrace.now() - traceStart),
            ])
        }
    }

    /// A truncated chat event carries only the host's newest window, not the
    /// whole thread. Merge it into the restored history instead of replacing:
    /// the older rows stay readable and a relaunch does not lose them, while
    /// retired ephemeral stream rows (`as:…`) absent from the snapshot drop.
    private func mergeChatWindow(_ payload: ChatEventPayload, dropping: Set<String> = []) {
        if !loadedThreadIDs.contains(payload.chatID) {
            loadThread(payload.chatID)
        }
        var items = threadContents[payload.chatID] ?? []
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
        let incomingIDs = Set(payload.items.map(\.id))
        items.removeAll {
            dropping.contains($0.id) || (LocalDocs.isStreamReplyID($0.id) && !incomingIDs.contains($0.id))
        }
        setThreadContents(items, for: payload.chatID, immediate: false)
    }

    /// Applies an incremental thread update. Items replace by ID, new IDs
    /// append in payload order, and removed IDs disappear from the projection
    /// only: the document model is grow-only, so stored history keeps them.
    /// A reset replaces the thread with the payload's full snapshot.
    private func applyChatDelta(_ payload: ChatDeltaPayload) {
        guard !isTombstoned(payload.chatID) else { return }
        if !payload.reset {
            let applied = chatVersions[payload.chatID]
            if payload.baseVersion != (applied ?? 0) {
                // A delta may only merge onto the exact projection it was
                // built from. Do not guess: report what this app holds so the
                // host repairs the thread with a full snapshot.
                acknowledgeChat(payload.chatID, version: applied ?? 0)
                return
            }
        }
        let traceStart = BotEntryTrace.enabled ? BotEntryTrace.now() : 0
        let echoed = docs?.reconcileOutboxEcho(
            chatID: payload.chatID, items: payload.upsert
        ) ?? []
        enqueuePersist(
            items: payload.upsert,
            chatID: payload.chatID,
            version: payload.version,
            replace: payload.reset,
            removedIDs: payload.remove
        )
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
            // Merge into the authoritative copy: the presentation copy may
            // still be one display tick behind a previous delta.
            items = threadContents[payload.chatID] ?? []
            var indexByID: [String: Int] = [:]
            indexByID.reserveCapacity(items.count + payload.upsert.count)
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
        items.removeAll { echoed.contains($0.id) }
        setThreadContents(items, for: payload.chatID, immediate: false)
        loadedThreadIDs.insert(payload.chatID)
        chatVersions[payload.chatID] = payload.version
        acknowledgeChat(payload.chatID, version: payload.version)
        currentChatID = payload.chatID
        lastSync = now()
        startQueuedFlushIfPending(chatID: payload.chatID)
        if BotEntryTrace.enabled {
            BotEntryTrace.event("applyChatDelta", [
                "chat": payload.chatID,
                "upsert": "\(payload.upsert.count)",
                "remove": "\(payload.remove.count)",
                "reset": payload.reset ? "true" : "false",
                "items_after": "\(items.count)",
                "publish": "scheduled",
                "ms": BotEntryTrace.millis(BotEntryTrace.now() - traceStart),
            ])
        }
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

    /// Hands the rows to the serial document writer. The in-memory thread is
    /// already updated; the disk write coalesces with other deltas and runs
    /// off the main actor in event order.
    private func enqueuePersist(
        items: [ChatItemPayload],
        chatID: String,
        version: UInt64?,
        replace: Bool = false,
        removedIDs: [String] = [],
        dropStaleStreamRows: Bool = false
    ) {
        guard !items.isEmpty || version != nil || replace || !removedIDs.isEmpty || dropStaleStreamRows else { return }
        chatPipeline?.enqueue(ChatDocPersistJob(
            chatID: chatID,
            items: items,
            version: version,
            createdMs: Int64(now().timeIntervalSince1970 * 1000),
            replace: replace,
            removedIDs: removedIDs,
            dropStaleStreamRows: dropStaleStreamRows
        ))
    }

    // MARK: - Thread presentation

    /// Stores the authoritative thread and schedules one presentation update
    /// for the next display tick. Bursts coalesce into the newest contents;
    /// the last update is always published.
    private func setThreadContents(
        _ items: [ChatMessage],
        for chatID: String,
        immediate: Bool
    ) {
        if let refusals = queuedSendRefusals[chatID] {
            let pendingIDs = Set(items.lazy.filter { $0.itemStatus == .pendingSync }.map(\.id))
            let remaining = refusals.filter { pendingIDs.contains($0.key) }
            if remaining != refusals {
                queuedSendRefusals[chatID] = remaining.isEmpty ? nil : remaining
            }
        }
        threadContents[chatID] = items
        threadContentRevisions[chatID, default: 0] &+= 1
        if immediate {
            publishThreads([chatID])
            return
        }
        pendingThreadPublishes.insert(chatID)
        scheduleThreadPublish()
    }

    private func scheduleThreadPublish() {
        guard threadPublishTask == nil else { return }
        let elapsed = ProcessInfo.processInfo.systemUptime - lastThreadPublishUptime
        let interval = PowerMonitor.shared.tier.threadPublishInterval
        let delay = max(0, interval - elapsed)
        threadPublishTask = Task { [weak self] in
            if delay > 0 {
                try? await Task.sleep(
                    nanoseconds: UInt64(delay * 1_000_000_000)
                )
            } else {
                await Task.yield()
            }
            guard let self else { return }
            self.threadPublishTask = nil
            let ids = self.pendingThreadPublishes
            self.pendingThreadPublishes.removeAll()
            self.publishThreads(ids)
            if !self.pendingThreadPublishes.isEmpty {
                self.scheduleThreadPublish()
            }
        }
    }

    private func publishThreads(_ ids: Set<String>) {
        guard !ids.isEmpty else { return }
        for chatID in ids {
            guard let items = threadContents[chatID] else { continue }
            threads[chatID] = items
            threadRevisions[chatID, default: 0] &+= 1
        }
        lastThreadPublishUptime = ProcessInfo.processInfo.systemUptime
    }

    /// Publishes every pending thread right away. Used by tests and by
    /// transitions that must not wait for a display tick.
    func flushThreadPresentation() {
        threadPublishTask?.cancel()
        threadPublishTask = nil
        let ids = pendingThreadPublishes
        pendingThreadPublishes.removeAll()
        publishThreads(ids)
    }

    private func threadProjection(for chatID: String, hydrateIfNeeded: Bool) -> ThreadProjection {
        let messages = hydrateIfNeeded ? messages(for: chatID) : loadedMessages(for: chatID)
        let revision = threadContentRevisions[chatID, default: 0]
        if let cached = threadProjections[chatID], cached.revision == revision {
            return cached
        }
        let rows = ThreadRow.rows(from: messages)
        let needsAnswer = messages.contains { message in
            guard case .question = message.kind else { return false }
            return message.permissionState == nil || message.permissionState == .pending
        }
        let projection = ThreadProjection(
            revision: revision,
            rows: rows,
            needsAnswer: needsAnswer
        )
        threadProjections[chatID] = projection
        threadProjectionBuilds[chatID, default: 0] += 1
        return projection
    }

    /// The conversation rows for one chat, rebuilt only when the authoritative
    /// thread revision changes. Hydrates synchronously when not yet loaded.
    func threadRows(for chatID: String) -> [ThreadRow] {
        threadProjection(for: chatID, hydrateIfNeeded: true).rows
    }

    /// Non-blocking view read: returns memoized rows without touching disk on
    /// the main actor. Unloaded chats read as empty until `prewarmThread`
    /// publishes them.
    func loadedThreadRows(for chatID: String) -> [ThreadRow] {
        threadProjection(for: chatID, hydrateIfNeeded: false).rows
    }

    /// Non-blocking view read of already-hydrated messages. Never triggers
    /// synchronous disk I/O during a SwiftUI body pass.
    func loadedMessages(for chatID: String) -> [ChatMessage] {
        _ = threads[chatID]
        _ = threadRevisions[chatID]
        return threadContents[chatID] ?? []
    }

    /// Non-blocking check for whether the chat currently has a running row.
    func loadedChatTurnRunning(_ chatID: String) -> Bool {
        loadedMessages(for: chatID).contains { $0.itemStatus == .running }
    }

    /// Whether the composer should offer the stop control. Exec rows exist
    /// only for turns this phone sent, so a turn started on the Mac must fall
    /// back to the host-owned chat status; the host's interrupt accepts
    /// either.
    func chatTurnInterruptible(_ chatID: String) -> Bool {
        if loadedChatTurnRunning(chatID) { return true }
        guard let chat = chat(id: chatID) else { return false }
        if let turnRunning = chat.turnRunning { return turnRunning }
        return chat.status == .running
    }

    func threadNeedsAnswer(for chatID: String) -> Bool {
        threadProjection(for: chatID, hydrateIfNeeded: true).needsAnswer
    }

    /// A cheap change signal for the view: the whole message array is never
    /// compared, and the value moves once per published display tick.
    func threadRevision(for chatID: String) -> Int {
        threadRevisions[chatID, default: 0]
    }

    // MARK: - Bot thread presentation

    /// The Bot conversation rows for one chat. Unlike `messages(for:)` this
    /// never loads the thread synchronously: a chat whose document has not
    /// been published yet reads as empty, and `prewarmThread` fills it in
    /// without the tap paying for file I/O or message mapping. The rows are
    /// memoized per authoritative revision, so repeated body passes reuse one
    /// projection.
    func botThreadRows(for chatID: String) -> [BotRow] {
        // Reading the published thread is what makes a body re-evaluate when
        // the prewarm lands; the memo itself is keyed by the authoritative
        // revision.
        _ = threads[chatID]
        _ = threadRevisions[chatID]
        let revision = threadContentRevisions[chatID, default: 0]
        if let cached = botRowProjections[chatID], cached.revision == revision {
            return cached.rows
        }
        let rows = BotConversation.rows(from: threadContents[chatID] ?? [])
        botRowProjections[chatID] = BotRowProjection(revision: revision, rows: rows)
        botThreadRowBuilds[chatID, default: 0] += 1
        return rows
    }

    /// Whether a prewarm is still loading this chat's document.
    func isThreadPrewarming(_ chatID: String) -> Bool {
        prewarmingThreadIDs.contains(chatID)
    }

    /// Loads, maps and projects a chat's document entirely off the main actor,
    /// then publishes the ready messages and memoized `ThreadProjection`. Safe
    /// to call from several places: the chat is claimed first, and a live
    /// snapshot published while disk I/O was in flight wins over this result.
    func prewarmThread(_ chatID: String) {
        guard !loadedThreadIDs.contains(chatID) else { return }
        guard prewarmingThreadIDs.insert(chatID).inserted else { return }
        guard let docs else {
            prewarmingThreadIDs.remove(chatID)
            return
        }
        let deviceID = docs.deviceID
        let start = BotEntryTrace.enabled ? BotEntryTrace.now() : 0
        Task { [weak self] in
            // Decode, sort, map to `ChatMessage`, and fold `ThreadRow`s off the
            // main actor so even a 12+ MB chat never stalls UI animation.
            let built: (messages: [ChatMessage], rows: [ThreadRow], needsAnswer: Bool) =
                await Task.detached(priority: .userInitiated) {
                    let items: [LocalChatItem]
                    do {
                        items = try docs.loadChatItems(chatID)
                    } catch {
                        // A failed read publishes an empty thread: the view
                        // shows an honest state instead of waiting forever.
                        items = []
                    }
                    let messages = items.map {
                        AppModel.message(fromStored: $0, deviceID: deviceID)
                    }
                    let rows = ThreadRow.rows(from: messages)
                    let needsAnswer = messages.contains { message in
                        guard case .question = message.kind else { return false }
                        return message.permissionState == nil || message.permissionState == .pending
                    }
                    return (messages, rows, needsAnswer)
                }.value
            guard let self else { return }
            self.prewarmingThreadIDs.remove(chatID)
            // An event snapshot or synchronous caller may have published newer
            // contents meanwhile; discard the stale document result.
            guard !self.loadedThreadIDs.contains(chatID) else { return }
            // A chat dropped by a workspace projection must not come back as
            // an empty thread; a relaunch restores it from the document.
            guard self.chats.contains(where: { $0.id == chatID }) else { return }
            self.loadedThreadIDs.insert(chatID)
            let nextRevision = self.threadContentRevisions[chatID, default: 0] &+ 1
            self.threadProjections[chatID] = ThreadProjection(
                revision: nextRevision,
                rows: built.rows,
                needsAnswer: built.needsAnswer
            )
            self.threadProjectionBuilds[chatID, default: 0] += 1
            self.setThreadContents(
                built.messages,
                for: chatID,
                immediate: self.currentChatID == chatID
            )
            BotEntryTrace.event("prewarm.publish", [
                "chat": chatID,
                "items": "\(built.messages.count)",
                "ms": BotEntryTrace.millis(BotEntryTrace.now() - start),
            ])
        }
    }

    /// Schedules one prewarm per restored bot chat. Called once from `init`,
    /// never from a workspace projection.
    private func prewarmBotThreads() {
        for chatID in botChatIDs {
            prewarmThread(chatID)
        }
    }

    /// Runs once after the first frame: prewarms bot chats plus at most three
    /// recently opened (or most recently updated) non-bot chats, then flushes
    /// their index entries so they survive a relaunch. Never scans the whole
    /// store.
    func startDeferredWarmup() {
        guard let docs = pendingWarmupDocs else { return }
        pendingWarmupDocs = nil
        let targetIDs = boundedPrewarmChatIDs()
        guard !targetIDs.isEmpty else { return }
        for chatID in targetIDs {
            prewarmThread(chatID)
        }
        Task.detached(priority: .utility) {
            // Load the same bounded set off the main actor if any prewarm
            // finished already (or wait via `loadChatItems` cache hit), then
            // persist the index entries produced by warmup.
            for chatID in targetIDs {
                _ = try? docs.loadChatItems(chatID)
            }
            _ = docs.flushChatIndex()
        }
    }

    /// Bot conversations plus up to `boundedPrewarmLimit` recent non-bot chats
    /// (falling back to the most recently updated live non-bot chats).
    private func boundedPrewarmChatIDs() -> [String] {
        var ids: [String] = []
        var seen: Set<String> = []
        for chatID in botChatIDs.sorted() where seen.insert(chatID).inserted {
            ids.append(chatID)
        }
        let liveNonBot = chats.filter { !botChatIDs.contains($0.id) }
        let liveNonBotSet = Set(liveNonBot.map(\.id))
        var recentCount = 0
        for chatID in recentChatIDs
        where liveNonBotSet.contains(chatID) && seen.insert(chatID).inserted {
            ids.append(chatID)
            recentCount += 1
            if recentCount >= Self.boundedPrewarmLimit { break }
        }
        if recentCount < Self.boundedPrewarmLimit {
            for chat in liveNonBot where seen.insert(chat.id).inserted {
                ids.append(chat.id)
                recentCount += 1
                if recentCount >= Self.boundedPrewarmLimit { break }
            }
        }
        return ids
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
    /// stay appended after the payload in outbox age order so an open thread
    /// never loses a queued message when the connection returns.
    private func queuedLocalMessages(
        chatID: String,
        excluding payloadIDs: Set<String>
    ) -> [ChatMessage] {
        // An already-loaded thread is the cheapest source: its pending-sync
        // rows are exactly the local writes the host has not consumed. This
        // avoids projecting and sorting the whole chat document on every
        // snapshot.
        if loadedThreadIDs.contains(chatID) {
            return (threadContents[chatID] ?? []).filter { message in
                message.itemStatus == .pendingSync
                    && !payloadIDs.contains(message.id)
            }
        }
        guard let docs else { return [] }
        // Fast path: when neither the queue registry nor the validated index
        // reports any pending local writes, skip loading the chat document on
        // the main thread.
        if !pendingSendChatIDs.contains(chatID),
           docs.hasPendingLocal(chatID) == false {
            return []
        }
        guard let stored = try? docs.loadChatItems(chatID) else { return [] }
        return stored
            .filter { item in
                item.kind == "user"
                    && item.author == docs.deviceID
                    && item.exec == nil
                    && !payloadIDs.contains(item.id)
            }
            .map { message(fromStored: $0) }
    }

    /// Rebuilds a row from its cached projection, with the same kind mapping as
    /// the wire payload path and the host-owned execution status.
    private func message(fromStored item: LocalChatItem) -> ChatMessage {
        Self.message(fromStored: item, deviceID: docs?.deviceID)
    }

    private nonisolated static func message(
        fromStored item: LocalChatItem,
        deviceID: String?
    ) -> ChatMessage {
        let questions = Self.questions(from: item.fields["questions"])
        let kind: ChatMessage.Kind
        switch item.kind {
        case "user":
            kind = .user(item.text)
        case "assistant":
            kind = .orchestrator(item.text)
        case "tool":
            let detail = item.string("tool_detail") ?? ""
            let summary = Self.toolDisplaySummary(
                summary: item.string("tool_summary"),
                detail: detail,
                name: item.string("tool_name")
            )
            kind = .tool(
                summary: summary,
                detail: detail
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
            toolState: ToolCallState(
                done: item.bool("tool_done"),
                ok: item.bool("tool_ok"),
                unknown: item.bool("tool_unknown")
            ),
            permissionID: item.int("permission_id"),
            permissionState: item.permissionState.flatMap(ApprovalState.init(rawValue:)),
            images: Self.imageRefs(for: item),
            attachments: Self.attachmentRefs(for: item),
            questions: questions,
            questionAnswers: Self.answers(from: item.fields["question_answers"]),
            itemStatus: Self.status(for: item, deviceID: deviceID)
        )
    }

    private nonisolated static func toolDisplaySummary(
        summary: String?,
        detail: String?,
        name: String?
    ) -> String {
        for candidate in [summary, name, detail] {
            guard let raw = candidate else { continue }
            let firstLine = raw
                .split(whereSeparator: \.isNewline)
                .map { $0.trimmingCharacters(in: .whitespacesAndNewlines) }
                .first { !$0.isEmpty }
            if let firstLine, !firstLine.isEmpty {
                return firstLine
            }
        }
        return "工具"
    }

    private nonisolated static func status(
        for item: LocalChatItem,
        deviceID: String?
    ) -> ItemSyncStatus? {
        if let exec = item.exec {
            return Self.status(execState: exec.state)
        }
        if item.kind == "user", item.author == deviceID {
            return .pendingSync
        }
        return nil
    }

    /// Host execution state from either the wire payload or the stored item.
    private nonisolated static func status(execState: String?) -> ItemSyncStatus? {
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

    /// Picture refs of a stored row. Host rows keep them as an LWW field; a
    /// row this phone queued keeps blob refs instead, so both sources must
    /// project to the same tiles.
    private nonisolated static func imageRefs(for item: LocalChatItem) -> [ChatImageRefPayload] {
        let stored = Self.images(from: item.fields["images"])
        if !stored.isEmpty { return stored }
        return item.blobs.enumerated().compactMap { index, blob in
            guard (blob.mediaType ?? "").lowercased().hasPrefix("image/") else { return nil }
            return ChatImageRefPayload(
                index: index,
                name: blob.name ?? "",
                mediaType: blob.mediaType
            )
        }
    }

    private nonisolated static func attachmentRefs(for item: LocalChatItem) -> [ChatAttachmentRefPayload] {
        item.blobs.enumerated().compactMap { index, blob in
            guard !(blob.mediaType ?? "").lowercased().hasPrefix("image/") else { return nil }
            return ChatAttachmentRefPayload(
                index: index,
                blobID: blob.blobId,
                name: blob.name ?? "",
                mediaType: blob.mediaType,
                size: blob.size
            )
        }
    }

    /// Returns the original bytes from the local cache or the chat's host,
    /// whichever has them. Used by attachment cards to save and preview files.
    func attachmentBytes(blobID: String, chatID: String) async -> Data? {
        if let docs, let local = try? docs.blobs.get(blobID), !local.isEmpty {
            return local
        }
        guard let client = chatClient(chatID) as? any BlobClient else { return nil }
        return try? await client.blobGet(id: blobID)
    }

    private nonisolated static func images(from value: JSONValue?) -> [ChatImageRefPayload] {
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

    private nonisolated static func questions(from value: JSONValue?) -> [ChatQuestionPayload] {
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

    private nonisolated static func answers(from value: JSONValue?) -> [String: String] {
        guard case .object(let object)? = value else { return [:] }
        var answers: [String: String] = [:]
        for (key, entry) in object {
            if let text = stringValue(entry) {
                answers[key] = text
            }
        }
        return answers
    }

    private nonisolated static func stringValue(_ value: JSONValue?) -> String? {
        guard let value, case .string(let text) = value else { return nil }
        return text
    }

    private nonisolated static func intValue(_ value: JSONValue?) -> Int? {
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

    private nonisolated static func boolValue(_ value: JSONValue?) -> Bool? {
        guard let value, case .bool(let flag) = value else { return nil }
        return flag
    }

    nonisolated static func terminalKey(host: String?, runID: String) -> String {
        guard let host, !host.isEmpty else { return runID }
        return host + "\u{1F}" + runID
    }

    private func applyTerminal(_ payload: TerminalEventPayload, from hostID: String?) {
        // Spec §10.2 caps the buffer at 200 KiB.
        let capped = String(payload.text.suffix(200 * 1024))
        terminalTexts[Self.terminalKey(host: hostID, runID: payload.runID)] = capped
        if let index = runs.firstIndex(where: {
            $0.id == payload.runID && $0.hostID == (hostID ?? "")
        }) {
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
            let detail = item.toolDetail ?? ""
            let summary = Self.toolDisplaySummary(
                summary: item.toolSummary,
                detail: detail,
                name: item.toolName
            )
            kind = .tool(
                summary: summary,
                detail: detail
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
            toolState: ToolCallState(
                done: item.toolDone,
                ok: item.toolOK,
                unknown: item.toolUnknown
            ),
            permissionID: item.permissionID,
            permissionState: item.permissionState.flatMap(ApprovalState.init(rawValue:)),
            images: item.images ?? [],
            attachments: item.attachments ?? [],
            questions: item.questions ?? [],
            questionAnswers: item.questionAnswers ?? [:],
            itemStatus: Self.status(execState: item.execState)
        )
    }

    // MARK: - Lookups

    func chat(id: String) -> ChatSummary? {
        chats.first { $0.id == id }
    }

    /// A run is addressed by host and terminal id: ids are per host. A caller
    /// without a host (single-host mode, previews) matches by id alone.
    func run(id: String, hostID: String? = nil) -> Run? {
        guard let hostID, !hostID.isEmpty else {
            return runs.first { $0.id == id }
        }
        return runs.first { $0.id == id && $0.hostID == hostID }
    }

    /// The run a chat points at, looked up on the chat's own host.
    func run(id: String, chatID: String) -> Run? {
        run(id: id, hostID: pool?.hostID(forChat: chatID))
    }

    /// The thread, hydrated from the cached projection on first access so stored
    /// history is visible before any event. Reads return the authoritative
    /// contents immediately; touching `threads`/`threadRevisions` is what
    /// makes a view re-evaluate on each published display tick.
    func messages(for chatID: String) -> [ChatMessage] {
        if !loadedThreadIDs.contains(chatID) {
            loadThread(chatID)
        }
        _ = threads[chatID]
        _ = threadRevisions[chatID]
        return threadContents[chatID] ?? []
    }

    /// Read-only view of the first-access hydration flag. The Bot entry trace
    /// uses it to tell a cold projection from a warm one; it mutates nothing.
    func isThreadLoaded(_ chatID: String) -> Bool {
        loadedThreadIDs.contains(chatID)
    }

    /// Whether the chat is executing a turn on its host, mirroring the
    /// desktop's `remoteChatWorking`: only a row the host reports as running
    /// counts. A queued or blob-bound row is waiting, not running, and
    /// `ChatSummary.status` is ignored because it also folds in worker
    /// activity that has nothing to do with this turn.
    func chatTurnRunning(_ chatID: String) -> Bool {
        messages(for: chatID).contains { $0.itemStatus == .running }
    }

    private func loadThread(_ chatID: String) {
        loadedThreadIDs.insert(chatID)
        guard BotEntryTrace.enabled else {
            guard let docs, let items = try? docs.loadChatItems(chatID) else { return }
            let messages = items.map { message(fromStored: $0) }
            setThreadContents(messages, for: chatID, immediate: false)
            return
        }
        // Trace branch: identical work, split into the document load and the
        // row-to-message mapping so the cold cost is attributable.
        let loadSpan = BotEntryTrace.begin(.loadChatItems)
        let loadStart = BotEntryTrace.now()
        guard let docs, let items = try? docs.loadChatItems(chatID) else {
            BotEntryTrace.end(.loadChatItems, loadSpan, event: "loadThread.items", [
                "chat": chatID,
                "ok": "false",
                "ms": BotEntryTrace.millis(BotEntryTrace.now() - loadStart),
            ])
            return
        }
        let loadMS = BotEntryTrace.millis(BotEntryTrace.now() - loadStart)
        BotEntryTrace.end(.loadChatItems, loadSpan, event: "loadThread.items", [
            "chat": chatID,
            "ok": "true",
            "items": "\(items.count)",
            "ms": loadMS,
        ])
        let mapSpan = BotEntryTrace.begin(.mapMessages)
        let mapStart = BotEntryTrace.now()
        let messages = items.map { message(fromStored: $0) }
        BotEntryTrace.end(.mapMessages, mapSpan, event: "loadThread.messages", [
            "chat": chatID,
            "items": "\(items.count)",
            "ms": BotEntryTrace.millis(BotEntryTrace.now() - mapStart),
        ])
        // Coalesced like an event: the authoritative read is already correct,
        // and publishing from inside a view update would mutate observed
        // state mid-layout.
        setThreadContents(messages, for: chatID, immediate: false)
        BotEntryTrace.event("loadThread.publish", [
            "chat": chatID,
            "publish": "scheduled",
            "ms_total": BotEntryTrace.millis(BotEntryTrace.now() - loadStart),
        ])
    }

    /// Whether the composer may send the current draft. Offline, a text-only
    /// draft can queue into a chat that has a live local row; pictures still
    /// need the connection until the phone has a blob store, so a draft with
    /// attachments is never sendable offline.
    func canSend(chatID: String, hasText: Bool, hasImages: Bool, hasFiles: Bool = false) -> Bool {
        guard hasText || hasImages || hasFiles else { return false }
        if isChatHostReady(chatID) { return true }
        // Offline, text and pictures both queue into the local document; an
        // already-opened or locally stored chat accepts input and queues it.
        return canAcceptOfflineInput(chatID)
    }

    /// The composer's placeholder states the local-first promise while the
    /// host is away: a restored or open chat keeps accepting text.
    func composerPlaceholder(chatID: String) -> String {
        if isChatHostReady(chatID) { return "回复编排器…" }
        return canAcceptOfflineInput(chatID) ? "离线 · 保存在本地" : "未连接"
    }

    private func canAcceptOfflineInput(_ chatID: String) -> Bool {
        if hasLocalChatRow(chatID) { return true }
        guard let docs else { return false }
        if docs.workspaceSnapshot().chats[chatID]?.deleted == true { return false }
        return chat(id: chatID) != nil || currentChatID == chatID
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

    func terminalText(for runID: String, hostID: String? = nil) -> String? {
        terminalTexts[Self.terminalKey(host: hostID, runID: runID)]
    }

    func approvalState(for message: ChatMessage) -> ApprovalState? {
        message.permissionState
    }

    func count(for filter: ChatFilter) -> Int {
        if filter.kind == .bots {
            return botProjects.count
        }
        return chats.filter {
            !botChatIDs.contains($0.id) && matches(filter: filter, chat: $0)
        }.count
    }

    /// True for the project bot's own conversation. The BOT section owns it;
    /// the ordinary rows, their counts and their search leave it out.
    func isBotChat(_ chatID: String) -> Bool {
        if botChatIDs.contains(chatID) { return true }
        return (docs?.workspaceSnapshot().chats[chatID]?.role ?? "") == "bot"
    }

    func visibleChats(searchText: String, filter: ChatFilter) -> [ChatSummary] {
        guard filter.kind != .bots else { return [] }
        let query = searchText.trimmingCharacters(in: .whitespacesAndNewlines)
        return chats.filter { chat in
            // A project bot conversation is never an ordinary chat row; it is
            // listed under BOT and opened as its own page. The row stays in
            // `chats` so `botProjects` can resolve and open it.
            guard !botChatIDs.contains(chat.id) else { return false }
            guard matches(filter: filter, chat: chat) else { return false }
            guard !query.isEmpty else { return true }
            return chat.title.localizedCaseInsensitiveContains(query)
                || chat.project.localizedCaseInsensitiveContains(query)
                || chat.preview.localizedCaseInsensitiveContains(query)
        }
    }

    /// The phone's Activity inbox: the same live rows the list shows, grouped
    /// into Needs you, Updates and Running the way the desktop feed does.
    /// Unread updates never include archived chats.
    var phoneActivity: PhoneActivity {
        PhoneActivityBuilder.build(
            chats: chats,
            isUnread: { isChatUnread($0) },
            isRunning: { chat in
                chat.status == .running || chat.turnRunning == true || loadedChatTurnRunning(chat.id)
            },
            promptPreview: { loadedPromptPreview(for: $0) }
        )
    }

    /// The pending prompt's own words, so a Needs you row says what it waits
    /// for before falling back to the chat's newest message.
    private func loadedPromptPreview(for chat: ChatSummary) -> String? {
        guard chat.needsAnswer || chat.needsApproval else { return nil }
        for message in loadedMessages(for: chat.id).reversed() {
            guard message.permissionState == nil || message.permissionState == .pending else { continue }
            switch message.kind {
            case .question where chat.needsAnswer:
                if let question = message.questions.first(where: {
                    !$0.question.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
                }) {
                    return question.question
                }
            case .approval(let command, let hint) where chat.needsApproval:
                let text = command.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty ? hint : command
                if !text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty { return text }
            default:
                break
            }
        }
        return nil
    }

    /// The host repeats its last attention line until the chat moves on. A
    /// reply the person answered stays dismissed on every later frame, while a
    /// new one asks again.
    private func replyAttention(_ reply: ChatReplyAttention?, chatID: String, running: Bool) -> ChatReplyAttention? {
        guard let reply, !running, !reply.itemID.isEmpty,
              reply.kind == "review" || reply.kind == "blocked",
              resolvedReplyItems[chatID] != reply.itemID else { return nil }
        return reply
    }

    /// The host repeats its last attention item even after a read. Acknowledge
    /// only this reply, leaving approval cards and future replies untouched.
    func resolveReply(_ chat: ChatSummary) {
        guard let reply = chat.replyAttention,
              let index = chats.firstIndex(where: { $0.id == chat.id }),
              chats[index].replyAttention == reply else { return }
        resolvedReplyItems[chat.id] = reply.itemID
        defaults.set(resolvedReplyItems, forKey: "jijm.resolvedReplies")
        chats[index].replyAttention = nil
    }

    func visibleBots(searchText: String) -> [BotProject] {
        let query = searchText.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !query.isEmpty else { return botProjects }
        return botProjects.filter { bot in
            if bot.botName.localizedCaseInsensitiveContains(query)
                || bot.projectName.localizedCaseInsensitiveContains(query)
                || bot.hostName.localizedCaseInsensitiveContains(query) {
                return true
            }
            // A bot is also found by a project assigned to it, not only by
            // its own home's name.
            return projects.contains { project in
                project.ownerHomeID == bot.projectID
                    && project.ownerBotID == bot.botID
                    && (project.hostID.isEmpty || bot.hostID.isEmpty || project.hostID == bot.hostID)
                    && (project.name ?? project.id).localizedCaseInsensitiveContains(query)
            }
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

    func setTailscaleMode(_ mode: TailscaleMode) {
        switch mode {
        case .embedded:
            EmbeddedTailscale.shared.setMode(.embedded)
            if EmbeddedTailscale.isSupported {
                connectEmbeddedTailscale()
            }
        case .system:
            Task { [weak self] in
                await EmbeddedTailscale.shared.stop()
                await self?.leaveEmbeddedTailscale()
            }
        }
    }

    func connectEmbeddedTailscale() {
        EmbeddedTailscale.shared.start { [weak self] in
            await self?.preferEmbeddedTailscale(preserveHealthyConnection: false)
        }
    }

    private func preferEmbeddedTailscale(preserveHealthyConnection: Bool) async {
        if let pool {
            await pool.preferEmbeddedTailscale(preserveHealthyConnection: preserveHealthyConnection)
        } else if let client = client as? JijmClient {
            await client.preferEmbeddedTailscale(preserveHealthyConnection: preserveHealthyConnection)
        }
        refreshHostState()
        refreshConnectionPath()
    }

    private func leaveEmbeddedTailscale() async {
        if let pool {
            await pool.leaveEmbeddedTailscale()
        } else if let client = client as? JijmClient {
            await client.leaveEmbeddedTailscale()
        }
        refreshHostState()
        refreshConnectionPath()
    }

    func connect() {
        EmbeddedTailscale.shared.startIfEnabled { [weak self] in
            await self?.preferEmbeddedTailscale(preserveHealthyConnection: true)
        }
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
            refreshConnectionPath()
        }
    }

    /// Tracks foreground/background so attention arrivals only raise a local
    /// notification while the person is not already looking at the app.
    func setAppActive(_ active: Bool) {
        appIsActive = active
        if !active {
            Task { [weak self] in
                await self?.flushPendingWrites()
            }
        }
    }

    /// Drains coalesced document writes and any leftover op batch. Called
    /// when the app leaves the foreground so a suspension cannot strand the
    /// newest rows in memory.
    func flushPendingWrites() async {
        if let result = await chatPipeline?.flush() {
            applyFlushResult(result)
        }
        try? docs?.flushPendingWrites()
        savePersistedChatVersions()
        localCache?.flush()
        await ConnectionLog.shared.flushAndWait()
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

    /// The explicit recovery for a refused workspace mismatch on the phone's
    /// only host: back up and reset the local documents, then let that host's
    /// coordinator adopt its workspace again. Returns after the request; the
    /// host's live events fill the list back in.
    func resetLocalWorkspace(forHost id: String) async {
        guard let pool else { return }
        let name = hostEntries.first { $0.id == id }?.name ?? id
        do {
            try await pool.resetLocalWorkspace(hostID: id)
            applyWorkspaceProjection()
            setNotice("已备份本机旧对话，正在从 \(name) 重新同步")
        } catch {
            setNotice(errorText(error))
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
            } else {
                pruneBotState()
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
        threadContents = [:]
        threadRevisions = [:]
        threadContentRevisions = [:]
        threadProjections = [:]
        threadProjectionBuilds = [:]
        botRowProjections = [:]
        botThreadRowBuilds = [:]
        prewarmingThreadIDs = []
        pendingThreadPublishes = []
        threadPublishTask?.cancel()
        threadPublishTask = nil
        persistedChatVersions = [:]
        persistedSyncEpoch = nil
        versionBlockedChats = []
        savePersistedChatVersions()
        projects = []
        botHomes = []
        terminalTexts = [:]
        shellHostStates = [:]
        filters = [.bots]
        loadedThreadIDs = []
        chatVersions = [:]
        syncEpoch = nil
        syncEpochByHost = [:]
        seenAttention = [:]
        chatSettings = [:]
        chatBtwStates = [:]
        chatAgentStatuses = [:]
        botBoards = [:]
        botGoals = [:]
        botMemories = [:]
        botChatIDs = []
        gitStates = [:]
        gitDiffs = [:]
        gitCommits = [:]
        chatImages = [:]
        chatImagesLoading = []
        chatImagesFailed = []
        chatImageOrder = []
    }

    /// Whether the local workspace already holds this chat's tombstone. A
    /// late host snapshot or thread event must not revive it.
    private func isTombstoned(_ chatID: String) -> Bool {
        docs?.workspaceSnapshot().chats[chatID]?.deleted == true
    }

    func renameChat(id: String, title: String) {
        let clean = title.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !clean.isEmpty, let index = chats.firstIndex(where: { $0.id == id }) else { return }
        let title = String(clean.prefix(128))
        let previous = chats[index].title
        guard storePresentation(id: id, title: title) else {
            setNotice("无法重命名对话")
            return
        }
        sendPresentation(chatID: id, title: title, failure: "电脑没有改名") { [weak self] in
            self?.storePresentation(id: id, title: previous)
        }
    }

    /// Why the chat cannot be archived at all, or nil when archiving is
    /// available. Only the bot's own conversation is refused; a running turn,
    /// pending question or worker stays archivable, and its activity shows
    /// beside the menu entry via chatArchiveStatus. Restoring has no blocker.
    func chatArchiveBlocker(id: String) -> String? {
        guard let chat = chats.first(where: { $0.id == id }) else { return "对话不存在" }
        if chat.archivedAt > 0 { return nil }
        if chat.role == "bot" { return "Bot 对话不能归档" }
        return nil
    }

    /// What the chat is still doing, in the short wording a menu shows beside
    /// 归档, or nil when it is settled. This is display state, not a refusal:
    /// the entry stays clickable and archiving puts the chat's workers away.
    func chatArchiveStatus(id: String) -> String? {
        guard let chat = chats.first(where: { $0.id == id }) else { return nil }
        if chat.archivedAt > 0 || chat.role == "bot" { return nil }
        if chat.needsAnswer { return "等待回答" }
        if chat.needsApproval { return "等待确认" }
        if chat.status == .running || chat.turnRunning == true || loadedChatTurnRunning(id) {
            return "运行中"
        }
        return nil
    }

    /// Applies the requested state and persists it. Idempotent: a chat already
    /// in that state changes nothing. Returns whether the chat is now in the
    /// requested state, so a caller can tell a refusal from a no-op.
    @discardableResult
    func setChatArchived(id: String, archived: Bool) -> Bool {
        guard let chat = chats.first(where: { $0.id == id }) else { return false }
        if archived {
            if let blocker = chatArchiveBlocker(id: id) {
                setNotice("\(blocker)，无法归档")
                return false
            }
            if chat.archivedAt != 0 { return true }
        } else if chat.archivedAt == 0 {
            return true
        }
        let previous = chat.archivedAt
        let stamp = archived ? Int64(now().timeIntervalSince1970 * 1000) : 0
        guard storePresentation(id: id, archivedAt: stamp) else {
            setNotice("无法更新归档状态")
            return false
        }
        // The host owns the stamp and writes its own time, so the row this
        // phone shows is the copy that holds until its next chats frame. A
        // refusal puts that copy back and says why.
        sendPresentation(
            chatID: id,
            archived: archived,
            failure: archived ? "电脑没有归档这条对话" : "电脑没有恢复这条对话"
        ) { [weak self] in
            self?.storePresentation(id: id, archivedAt: previous)
            // The undo bar named a hide the host refused, so it goes with the
            // state it offered to undo.
            self?.dismissUndo()
        }
        return true
    }

    /// Writes one row's presentation fields into the phone's own copy without
    /// telling the host: the row the list shows until the host's frame arrives,
    /// and the row a refused change is put back to.
    @discardableResult
    private func storePresentation(id: String, title: String? = nil, archivedAt: Int64? = nil) -> Bool {
        guard let docs, let index = chats.firstIndex(where: { $0.id == id }) else { return false }
        do {
            try docs.updateChatPresentation(id: id, title: title, archivedAt: archivedAt)
        } catch {
            return false
        }
        if let title { chats[index].title = title }
        if let archivedAt {
            chats[index].archivedAt = archivedAt
            if archivedAt > 0 { clearLocalChatUnread(id) }
        }
        return true
    }

    /// Sends one presentation change to the host that owns the row. A host that
    /// predates the call answers `unsupported`, and the phone then keeps its own
    /// copy — what every host did before the call existed. Any other failure
    /// puts the row back and names it, so the phone never shows a state the
    /// desktop does not have.
    private func sendPresentation(
        chatID: String,
        title: String? = nil,
        archived: Bool? = nil,
        failure: String,
        revert: @escaping @MainActor () -> Void
    ) {
        guard let client = chatClient(chatID) else {
            // The host owns the row, so a change it never heard cannot stand:
            // archiving here would hide a chat the Mac still shows.
            revert()
            setNotice("还没连上电脑，无法同步这次修改")
            return
        }
        Task { @MainActor in
            do {
                try await client.updateChatPresentation(chatID: chatID, title: title, archived: archived)
            } catch {
                if let clientError = error as? JijmClientError {
                    switch clientError.code {
                    // A host without the call lets the phone own its copy.
                    case "unsupported":
                        return
                    // The host owns the row, so a change it never heard cannot
                    // stand: keeping it would show a state the Mac does not have.
                    case "not_connected", "disconnected", "connect_failed", "timeout":
                        revert()
                        setNotice("还没连上电脑，无法同步这次修改")
                        return
                    default:
                        break
                    }
                }
                revert()
                setNotice(failure)
            }
        }
    }

    /// Archives one chat and offers the undo bar, the way the desktop does.
    /// Every entry point (the list's menu and the chat's own menu) goes
    /// through here so the undo reads the same wherever the archive happened.
    @discardableResult
    func archiveChat(id: String) -> Bool {
        guard let chat = chats.first(where: { $0.id == id }) else { return false }
        let title = chat.title
        guard setChatArchived(id: id, archived: true) else { return false }
        chatTerminals.removeValue(forKey: id)
        Task { await closeAllChatTerminals(chatID: id) }
        showUndo("已归档「\(title)」") { [weak self] in
            self?.setChatArchived(id: id, archived: false)
        }
        return true
    }

    func showUndo(_ text: String, action: @escaping () -> Void) {
        undoReset?.cancel()
        undoText = text
        undoAction = action
        undoReset = Task { [weak self] in
            try? await Task.sleep(nanoseconds: 6_000_000_000)
            guard !Task.isCancelled else { return }
            self?.dismissUndo()
        }
    }

    func runUndo() {
        let action = undoAction
        dismissUndo()
        action?()
    }

    func dismissUndo() {
        undoReset?.cancel()
        undoReset = nil
        undoText = nil
        undoAction = nil
    }

    func isChatUnread(_ id: String) -> Bool {
        unreadChatIDs.contains(id)
    }

    private func syncUnreadChatIDs() {
        let next = Set(chats.compactMap { chat -> String? in
            guard chat.unread, chat.archivedAt == 0 else { return nil }
            return chat.id
        })
        if next != unreadChatIDs {
            unreadChatIDs = next
        }
    }

    private func clearLocalChatUnread(_ id: String) {
        guard !id.isEmpty else { return }
        if let index = chats.firstIndex(where: { $0.id == id }), chats[index].unread {
            chats[index].unread = false
        }
        if unreadChatIDs.contains(id) {
            unreadChatIDs.remove(id)
        }
    }

    /// Marks a chat read on its host after an explicit user interaction.
    /// Passive foreground presence never clears unread; only opening, tapping,
    /// scrolling, focusing the composer, sending, or answering a prompt does.
    func markChatRead(_ id: String) async {
        guard !id.isEmpty, isChatUnread(id) else { return }
        clearLocalChatUnread(id)
        await sendChatRead(id)
    }

    /// Tells the chat's host the row was read, keeping unread off while the
    /// write is in flight so an older chats frame cannot flash it back.
    private func sendChatRead(_ id: String) async {
        guard let client = chatClient(id) else { return }
        markReadInFlight[id, default: 0] += 1
        defer {
            if let remaining = markReadInFlight[id], remaining > 1 {
                markReadInFlight[id] = remaining - 1
            } else {
                markReadInFlight.removeValue(forKey: id)
            }
        }
        try? await client.markChatRead(chatID: id)
    }

    /// Marks every Update in the Activity inbox as seen. Chats waiting on the
    /// person and running chats stay where they are.
    func markAllActivitySeen() async {
        let ids = phoneActivity.updates.map(\.id)
        guard !ids.isEmpty else { return }
        for id in ids {
            clearLocalChatUnread(id)
        }
        for id in ids {
            await sendChatRead(id)
        }
    }

    func toggleChatMuted(_ id: String) {
        if mutedChatIDs.remove(id) == nil { mutedChatIDs.insert(id) }
        defaults.set(mutedChatIDs.sorted(), forKey: "jijm.mutedChats")
    }

    /// Deletes a chat from the local projection. The tombstone keeps the host's
    /// live `chats` events from reviving it, so this works offline as well as
    /// online; there is no host delete RPC, so the desktop copy stays. The
    /// cached thread, settings, pictures and an open selection all leave with
    /// the row.
    @discardableResult
    func deleteChat(id: String) -> Bool {
        guard let docs else {
            setNotice("本地文档不可用，无法删除对话")
            return false
        }
        do {
            try docs.deleteChat(id: id)
        } catch {
            setNotice("无法删除对话")
            return false
        }
        clearLocalChatUnread(id)
        chatTerminals.removeValue(forKey: id)
        Task { await closeAllChatTerminals(chatID: id) }
        applyWorkspaceProjection()
        return true
    }

    func openChat(_ rawChatID: String, markRead: Bool = true) async {
        let chatID = resolvedChatID(for: rawChatID)
        guard !isTombstoned(chatID) else {
            BotEntryTrace.event("openChat.skip", ["chat": chatID, "reason": "tombstoned"])
            return
        }
        if markRead {
            await markChatRead(chatID)
        }
        currentChatID = chatID
        recordChatOpen(chatID)
        prewarmThread(chatID)
        // A locally created pending chat does not exist on the host yet; it
        // opens immediately and will be created when the outbox flushes.
        guard !Self.isLocalPendingChatID(chatID) else { return }
        // The client records the desired subscription even while offline and
        // replays it after reconnect; always tell it what the user is viewing.
        // A version learned this session lets the desktop answer with a delta;
        // a restored thread has no desktop version, so the nil version and nil
        // epoch correctly request the full thread.
        guard let client = chatClient(chatID) else {
            BotEntryTrace.event("openChat.skip", ["chat": chatID, "reason": "no_client"])
            return
        }
        let version = chatVersions[chatID]
        let rpcSpan = BotEntryTrace.begin(.openChatRPC)
        let rpcStart = BotEntryTrace.enabled ? BotEntryTrace.now() : 0
        do {
            try await client.openChat(
                chatID,
                haveVersion: version,
                syncEpoch: chatEpoch(chatID)
            )
        } catch {
            BotEntryTrace.end(.openChatRPC, rpcSpan, event: "openChat.result", [
                "chat": chatID,
                "ok": "false",
                "ms": BotEntryTrace.millis(BotEntryTrace.now() - rpcStart),
                "error": errorText(error),
            ])
            if isChatHostReady(chatID), !Self.isOfflineError(error) {
                setNotice(for: error, retry: { [weak self] in
                    await self?.openChat(chatID, markRead: markRead)
                })
            }
            return
        }
        BotEntryTrace.end(.openChatRPC, rpcSpan, event: "openChat.result", [
            "chat": chatID,
            "ok": "true",
            "ms": BotEntryTrace.millis(BotEntryTrace.now() - rpcStart),
            "version": version.map(String.init) ?? "nil",
        ])
        // The desktop also pushes settings after chat.open; fetching once
        // here covers a connection that came up between open and the push.
        if isChatHostReady(chatID) {
            if let settings = try? await client.chatSettings(chatID: chatID) {
                applyChatSettings(settings, chatID: chatID)
            }
        }
    }

    func closeChat() async {
        let opened = currentChatID
        currentChatID = nil
        if let opened { try? await chatClient(opened)?.closeChat() }
    }

    func send(
        _ raw: String,
        chatID: String,
        images: [ChatImageUpload] = [],
        files: [PendingFileAttachment] = []
    ) async -> Bool {
        let text = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !text.isEmpty || !images.isEmpty || !files.isEmpty else { return false }
        if images.isEmpty && files.isEmpty {
            let btw = Self.parseBtwCommand(text)
            if btw.matched {
                guard !btw.question.isEmpty else {
                    setNotice("请在 /btw 后输入问题")
                    return false
                }
                return await sendChatBtw(chatID: chatID, text: btw.question)
            }
        }
        let hostReady = isChatHostReady(chatID)
        let previous = chat(id: chatID)
        await markChatRead(chatID)
        guard appendQueuedSend(
            text,
            chatID: chatID,
            images: images,
            files: files,
            requiresLocalChat: !hostReady
        ) else { return false }
        if let previous { resolveReply(previous) }
        if hostReady {
            startQueuedFlushIfPending(chatID: chatID)
        }
        return true
    }

    private func appendQueuedSend(
        _ text: String,
        chatID: String,
        images: [ChatImageUpload],
        files: [PendingFileAttachment],
        requiresLocalChat: Bool
    ) -> Bool {
        guard let docs else {
            setNotice("未连接 Mac，无法发送")
            return false
        }
        var row = docs.workspaceSnapshot().chats[chatID]
        if row == nil {
            if let existing = chat(id: chatID) {
                try? docs.upsertChat(
                    id: chatID,
                    title: existing.title,
                    projectID: existing.projectID,
                    hostID: existing.hostID
                )
                row = docs.workspaceSnapshot().chats[chatID]
            } else if currentChatID == chatID {
                try? docs.upsertChat(id: chatID)
                row = docs.workspaceSnapshot().chats[chatID]
            }
        }
        if row == nil {
            guard !requiresLocalChat else {
                setNotice("未连接 Mac，无法发送")
                return false
            }
        } else if row?.deleted == true {
            setNotice("对话已在其他设备删除，只能查看")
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
                guard let bytes = image.data else {
                    setNotice("图片附件为空")
                    return false
                }
                let blobID = try docs.blobs.put(bytes)
                refs.append(BlobRef(
                    blobId: blobID,
                    name: image.name,
                    mediaType: image.mediaType
                ))
            }
            var queuedAttachments: [ChatAttachmentRefPayload] = []
            for file in files {
                guard !file.data.isEmpty else {
                    setNotice("文件附件为空")
                    return false
                }
                let blobID = try docs.blobs.put(file.data)
                refs.append(BlobRef(
                    blobId: blobID,
                    name: file.name,
                    mediaType: file.mediaType,
                    size: Int64(file.data.count)
                ))
                queuedAttachments.append(ChatAttachmentRefPayload(
                    blobID: blobID,
                    name: file.name,
                    mediaType: file.mediaType,
                    size: Int64(file.data.count)
                ))
            }
            // Persist the queue registry before appending the row so a crash
            // between append and the next index flush leaves at most a
            // harmless false positive, never a stranded queued send.
            if pendingSendChatIDs.insert(chatID).inserted {
                savePersistedChatVersions()
                localCache?.flush()
            }
            let itemID = try docs.appendChatItem(
                chatID,
                kind: "user",
                author: docs.deviceID,
                text: text,
                blobs: refs
            )
            ConnectionLog.shared.info(
                "chat send queued chat=\(chatID) item=\(itemID) waiting_for_host=\(requiresLocalChat)"
            )
            var items = threadContents[chatID] ?? []
            items.append(ChatMessage(
                id: itemID,
                kind: .user(text),
                images: images.enumerated().map { index, image in
                    ChatImageRefPayload(
                        index: index,
                        name: image.name,
                        mediaType: image.mediaType
                    )
                },
                attachments: queuedAttachments.map { attachment in
                    ChatAttachmentRefPayload(
                        blobID: attachment.blobID,
                        name: attachment.name,
                        mediaType: attachment.mediaType,
                        size: attachment.size
                    )
                },
                itemStatus: .pendingSync
            ))
            setThreadContents(items, for: chatID, immediate: true)
            loadedThreadIDs.insert(chatID)
            // The write is the chat's newest activity; the list row must show
            // it now and after a relaunch, not only the thread.
            let sentAt = Int64(now().timeIntervalSince1970 * 1000)
            do {
                try docs.upsertChat(id: chatID, updatedAt: sentAt)
            } catch {
                noteLocalDocsWriteFailure()
            }
            _ = docs.flushChatIndex()
            refreshChatRow(chatID: chatID, preview: Self.previewLine(text), updatedMS: sentAt)
            trimBlobsSafely(docs: docs)
            return true
        } catch {
            // The append failed, so nothing was stored; the old disconnected
            // refusal would hide a disk problem behind the connection state.
            ConnectionLog.shared.error(
                "chat send queue failed chat=\(chatID) code=\(ConnectionLog.errorCode(error))"
            )
            setNotice("保存到本地失败，消息未发送")
            return false
        }
    }

    /// The event path only flushes the chat it just applied, and only while a
    /// local row is still waiting: scanning other chats here is a main-thread
    /// cost paid at the event rate.
    private func startQueuedFlushIfPending(chatID: String) {
        guard docs?.hasPendingLocal(chatID) == true else { return }
        startQueuedFlush(chatIDs: [chatID])
    }

    /// Starts one flush of queued local writes if one is not already running.
    /// `chatIDs` nil covers the whole workspace for connection-ready and
    /// sync-complete signals; a chat event passes its own chat. A request that
    /// arrives mid-pass is remembered for one more pass.
    private func startQueuedFlush(chatIDs: Set<String>? = nil) {
        if flushTask != nil {
            if let chatIDs {
                pendingFlushChatIDs.formUnion(chatIDs)
            } else {
                pendingFlushAllChats = true
                pendingFlushChatIDs.removeAll()
            }
            return
        }
        guard connection.isReady, docs != nil else { return }
        // This pass replaces the scheduled retry: a failure of this pass
        // schedules the next one, so two timers must never race a flush.
        flushRetryTask?.cancel()
        flushRetryTask = nil
        flushTask = Task { [weak self] in
            guard let self else { return }
            let firstScope: FlushScope = chatIDs.map { .chatIDs($0) } ?? .all
            var next: FlushScope? = firstScope
            while let scope = next {
                switch scope {
                case .all:
                    await self.flushQueuedMessages(chatIDs: nil)
                case .chatIDs(let ids):
                    await self.flushQueuedMessages(chatIDs: ids)
                }
                if self.pendingFlushAllChats {
                    self.pendingFlushAllChats = false
                    self.pendingFlushChatIDs.removeAll()
                    next = .all
                } else if !self.pendingFlushChatIDs.isEmpty {
                    next = .chatIDs(self.pendingFlushChatIDs)
                    self.pendingFlushChatIDs.removeAll()
                } else {
                    next = nil
                }
            }
            self.flushTask = nil
        }
    }

    /// Test hook: waits for the flush started by an event.
    func awaitPendingFlush() async {
        await flushTask?.value
    }

    /// Delivers every queued outbox message, oldest first. `chat.send` assigns
    /// the host row id; the local placeholder is reconciled when the host
    /// echoes the row. A failed send stops the chat's pass and leaves the row
    /// queued; a retryable refusal is retried on a bounded backoff.
    func flushQueuedMessages(chatIDs requestedChatIDs: Set<String>? = nil) async {
        guard let docs else { return }
        queuedFlushPasses += 1
        var retryableFailure = false
        let chatIDs: [String]
        if let requestedChatIDs {
            chatIDs = requestedChatIDs.sorted()
        } else {
            let liveIDs = Set(
                docs.workspaceSnapshot().chats
                    .filter { !$0.value.deleted }
                    .keys
            )
            var candidates = docs.indexedPendingLocalChatIDs()
            candidates.formUnion(pendingSendChatIDs.intersection(liveIDs))
            chatIDs = candidates.sorted()
        }
        lastFlushScannedChatIDs = Set(chatIDs)
        var attemptedSend = false
        var pendingRegistryChanged = false
        for rawChatID in chatIDs {
            var chatID = resolvedChatID(for: rawChatID)
            // A chat whose host is offline leaves its rows queued; another
            // host's chat still flushes.
            guard isChatHostReady(chatID), let client = chatClient(chatID) else {
                continue
            }
            var entries = docs.queuedMessages(chatIDs: [chatID])
            if Self.isLocalPendingChatID(chatID) {
                guard !entries.isEmpty else { continue }
                switch await promoteLocalPendingChat(chatID, client: client, docs: docs) {
                case .promoted(let realChatID):
                    chatID = realChatID
                    entries = docs.queuedMessages(chatIDs: [chatID])
                case .retryLater:
                    retryableFailure = true
                    continue
                case .failed(let reason):
                    for entry in entries {
                        try? docs.markOutboxError(entry.id, error: reason)
                        if queuedSendRefusals[chatID]?[entry.itemID] != reason {
                            queuedSendRefusals[chatID, default: [:]][entry.itemID] = reason
                        }
                        markQueuedMessageFailed(chatID: chatID, itemID: entry.itemID)
                    }
                    continue
                }
            }
            for entry in entries {
                guard isChatHostReady(chatID) else { break }
                guard !entry.text.isEmpty || !entry.blobs.isEmpty else { continue }
                // A queued picture whose bytes are gone must not turn into a
                // silent text-only message: leave the row queued. On a
                // blob-capable host the bytes upload separately and chat.send
                // carries only their content addresses.
                let imageBlobs = entry.blobs.filter {
                    ($0.mediaType ?? "").lowercased().hasPrefix("image/")
                }
                let fileBlobs = entry.blobs.filter {
                    !($0.mediaType ?? "").lowercased().hasPrefix("image/")
                }
                if !fileBlobs.isEmpty, !chatAttachmentsSupported(chatID: chatID) {
                    let reason = "host 不支持文件附件，请升级 host"
                    try? docs.markOutboxError(entry.id, error: reason)
                    if queuedSendRefusals[chatID]?[entry.itemID] != reason {
                        queuedSendRefusals[chatID, default: [:]][entry.itemID] = reason
                    }
                    markQueuedMessageFailed(chatID: chatID, itemID: entry.itemID)
                    continue
                }
                let uploads: [ChatImageUpload]?
                let fileUploads: [ChatAttachmentUpload]?
                do {
                    uploads = try await queuedImageUploads(
                        blobs: imageBlobs,
                        docs: docs,
                        client: client,
                        useBlobs: chatBlobImagesSupported(chatID: chatID)
                    )
                    fileUploads = try await queuedFileUploads(
                        blobs: fileBlobs,
                        docs: docs,
                        client: client
                    )
                } catch {
                    ConnectionLog.shared.error(
                        "flush attachment upload failed chat=\(chatID) outbox=\(entry.id) code=\(ConnectionLog.errorCode(error))"
                    )
                    if Self.isRetryableFlushError(error) {
                        retryableFailure = true
                        continue
                    }
                    let reason = (error as? JijmClientError)?.code == "bad_request"
                        ? "主机拒绝了这条消息"
                        : errorText(error)
                    try? docs.markOutboxError(entry.id, error: reason)
                    if queuedSendRefusals[chatID]?[entry.itemID] != reason {
                        queuedSendRefusals[chatID, default: [:]][entry.itemID] = reason
                    }
                    markQueuedMessageFailed(chatID: chatID, itemID: entry.itemID)
                    break
                }
                guard let uploads, let fileUploads else { continue }
                attemptedSend = true
                do {
                    try docs.markOutboxSending(entry.id)
                } catch {
                    break
                }
                do {
                    try await client.send(
                        text: entry.text,
                        chatID: chatID,
                        itemID: nil,
                        clientMsgID: entry.id,
                        images: uploads,
                        attachments: fileUploads
                    )
                    try? docs.markOutboxSent(entry.id)
                    clearQueuedSendRefusal(chatID: chatID, itemID: entry.itemID)
                    lastSync = now()
                    ConnectionLog.shared.info(
                        "chat send accepted chat=\(chatID) outbox=\(entry.id)"
                    )
                } catch {
                    ConnectionLog.shared.error(
                        "flush queued message failed chat=\(chatID) outbox=\(entry.id) code=\(ConnectionLog.errorCode(error))"
                    )
                    if Self.isRetryableFlushError(error) {
                        try? docs.markOutboxQueued(entry.id)
                        clearQueuedSendRefusal(chatID: chatID, itemID: entry.itemID)
                        retryableFailure = true
                    } else {
                        let reason = (error as? JijmClientError)?.code == "bad_request"
                            ? "主机拒绝了这条消息"
                            : errorText(error)
                        try? docs.markOutboxError(entry.id, error: reason)
                        if queuedSendRefusals[chatID]?[entry.itemID] != reason {
                            queuedSendRefusals[chatID, default: [:]][entry.itemID] = reason
                        }
                        markQueuedMessageFailed(
                            chatID: chatID, itemID: entry.itemID
                        )
                    }
                    break
                }
            }
            if !(docs.hasPendingLocal(chatID) ?? false),
               pendingSendChatIDs.remove(chatID) != nil {
                pendingRegistryChanged = true
            }
        }
        if pendingRegistryChanged {
            savePersistedChatVersions()
        }
        if attemptedSend {
            trimBlobsSafely(docs: docs)
        }
        if retryableFailure {
            scheduleFlushRetry()
        } else {
            resetFlushRetry()
        }
    }

    /// A non-retryable refusal settles the visible placeholder so the retry
    /// control appears without waiting for a relaunch.
    private func markQueuedMessageFailed(chatID: String, itemID: String) {
        guard var items = threadContents[chatID],
              let index = items.firstIndex(where: { $0.id == itemID }) else { return }
        items[index].itemStatus = .failed
        // Keep the refusal recorded for this row: `setThreadContents` prunes
        // refusals whose row is no longer pending.
        threadContents[chatID] = items
        threadContentRevisions[chatID, default: 0] &+= 1
        pendingThreadPublishes.insert(chatID)
        scheduleThreadPublish()
    }

    private func clearQueuedSendRefusal(chatID: String, itemID: String) {
        guard var refusals = queuedSendRefusals[chatID],
              refusals.removeValue(forKey: itemID) != nil else { return }
        queuedSendRefusals[chatID] = refusals.isEmpty ? nil : refusals
    }

    /// Host refusals that mean "not yet", not "never": the desktop is busy, or
    /// the request timed out. The row is
    /// still queued, so retrying cannot lose or duplicate a message.
    private enum LocalChatPromotionResult {
        case promoted(String)
        case retryLater
        case failed(String)
    }

    /// Moves a local pending row and every in-memory table keyed by it onto
    /// the host-assigned id. The host id is either the client-chosen id echoed
    /// back by `chat.new`, or that same id arriving in a host chats frame.
    private func adoptLocalPendingChatID(
        _ oldID: String,
        to realChatID: String,
        docs: LocalDocs
    ) throws {
        try docs.renameChat(from: oldID, to: realChatID)
        migratedChatIDs[oldID] = realChatID
        if let items = threadContents.removeValue(forKey: oldID) {
            threadContents[realChatID] = items
        }
        if loadedThreadIDs.remove(oldID) != nil {
            loadedThreadIDs.insert(realChatID)
        }
        if pendingSendChatIDs.remove(oldID) != nil {
            pendingSendChatIDs.insert(realChatID)
            savePersistedChatVersions()
        }
        if unreadChatIDs.remove(oldID) != nil {
            unreadChatIDs.insert(realChatID)
        }
        if let v = chatVersions.removeValue(forKey: oldID) {
            chatVersions[realChatID] = v
        }
        if let s = chatSettings.removeValue(forKey: oldID) {
            chatSettings[realChatID] = s
        }
        if let r = queuedSendRefusals.removeValue(forKey: oldID) {
            queuedSendRefusals[realChatID] = r
        }
        if currentChatID == oldID {
            currentChatID = realChatID
        }
    }

    private func promoteLocalPendingChat(
        _ oldID: String,
        client: any JijmClientProtocol,
        docs: LocalDocs
    ) async -> LocalChatPromotionResult {
        let row = docs.workspaceSnapshot().chats[oldID]
        let rawProject = row?.projectId ?? ""
        let projectID = rawProject.isEmpty ? nil : rawProject
        let clientChatID = Self.clientChatID(forLocalChatID: oldID)
        do {
            let realChatID = try await client.newChat(
                projectID: projectID,
                chatID: clientChatID
            )
            guard !realChatID.isEmpty else { return .retryLater }
            let wasCurrent = currentChatID == oldID
            try adoptLocalPendingChatID(oldID, to: realChatID, docs: docs)
            applyWorkspaceProjection()
            if wasCurrent {
                try? await client.openChat(
                    realChatID,
                    haveVersion: nil,
                    syncEpoch: chatEpoch(realChatID)
                )
            }
            ConnectionLog.shared.info("local pending chat promoted old=\(oldID) new=\(realChatID)")
            return .promoted(realChatID)
        } catch {
            if Self.isRetryableFlushError(error) {
                return .retryLater
            }
            return .failed(errorText(error))
        }
    }

    private static func isConnectionOrTransientError(_ error: Error) -> Bool {
        if error is CancellationError { return true }
        return (error as? JijmClientError)?.isTransient ?? false
    }

    private static func isOfflineError(_ error: Error) -> Bool {
        if error is CancellationError { return true }
        guard let error = error as? JijmClientError else { return false }
        switch error.code {
        case "not_connected", "disconnected", "connect_failed":
            return true
        default:
            return false
        }
    }

    private static func isRetryableFlushError(_ error: Error) -> Bool {
        (error as? JijmClientError)?.isTransient ?? false
    }

    /// Retries a flush that hit a retryable refusal. The wait starts at
    /// `flushRetryBaseDelay` and doubles, capped at 48 s; only one timer runs.
    private func scheduleFlushRetry() {
        guard connection.isReady, flushRetryTask == nil else { return }
        flushRetryAttempt += 1
        let exponent = Double(max(flushRetryAttempt - 1, 0))
        let delay = min(flushRetryBaseDelay * pow(2, exponent), 48)
        ConnectionLog.shared.info(
            "flush retry scheduled attempt=\(flushRetryAttempt) delay=\(Int(delay))s"
        )
        flushRetryTask = Task { [weak self] in
            try? await Task.sleep(nanoseconds: UInt64(delay * 1_000_000_000))
            guard !Task.isCancelled, let self else { return }
            self.flushRetryTask = nil
            guard self.connection.isReady else { return }
            self.startQueuedFlush()
        }
    }

    /// A clean pass or a lost connection restarts the backoff at its shortest wait.
    private func resetFlushRetry() {
        flushRetryTask?.cancel()
        flushRetryTask = nil
        flushRetryAttempt = 0
    }

    /// Loads a queued message's pictures. On blob-capable hosts it uploads
    /// missing bytes through blob.put and returns content-address references;
    /// older hosts get the legacy inline bytes. Nil means at least one local
    /// blob is missing, so the whole message must wait rather than lose its
    /// picture.
    private func queuedFileUploads(
        blobs: [BlobRef],
        docs: LocalDocs,
        client: any JijmClientProtocol
    ) async throws -> [ChatAttachmentUpload]? {
        guard !blobs.isEmpty else { return [] }
        guard let blobClient = client as? any BlobClient else { return nil }
        let ids = blobs.map(\.blobId)
        let missing = Set(try await blobClient.blobCheck(ids: ids))
        for blob in blobs where missing.contains(blob.blobId) {
            guard let data = try? docs.blobs.get(blob.blobId) else { return nil }
            try await blobClient.blobPut(id: blob.blobId, data: data)
        }
        return blobs.map {
            ChatAttachmentUpload(
                blobID: $0.blobId,
                name: $0.name ?? "attachment",
                mediaType: $0.mediaType ?? "application/octet-stream",
                size: $0.size ?? 0
            )
        }
    }

    private func queuedImageUploads(
        blobs: [BlobRef],
        docs: LocalDocs,
        client: any JijmClientProtocol,
        useBlobs: Bool
    ) async throws -> [ChatImageUpload]? {
        guard useBlobs else {
            var uploads: [ChatImageUpload] = []
            for blob in blobs {
                guard let data = try? docs.blobs.get(blob.blobId) else { return nil }
                uploads.append(ChatImageUpload(
                    name: blob.name ?? "",
                    mediaType: blob.mediaType ?? "image/jpeg",
                    data: data
                ))
            }
            return uploads
        }
        guard let blobClient = client as? any BlobClient else { return nil }
        let ids = blobs.map(\.blobId)
        let missing = Set(try await blobClient.blobCheck(ids: ids))
        for blob in blobs where missing.contains(blob.blobId) {
            guard let data = try? docs.blobs.get(blob.blobId) else { return nil }
            try await blobClient.blobPut(id: blob.blobId, data: data)
        }
        return blobs.map {
            ChatImageUpload(
                name: $0.name ?? "",
                mediaType: $0.mediaType ?? "image/jpeg",
                blobID: $0.blobId
            )
        }
    }

    /// Trims the LRU blob cache without scanning cached transcripts. The
    /// outbox names every queued attachment, so eviction never drops bytes a
    /// waiting message still needs.
    private func trimBlobsSafely(docs: LocalDocs) {
        guard docs.blobs.limitBytes > 0 else { return }
        guard let total = try? docs.blobs.totalBytes(),
              total > docs.blobs.limitBytes else { return }
        guard !docs.hasIncompleteChatIndex() else { return }
        let keeping = docs.indexedPendingBlobIDs()
        try? docs.blobs.trim(keeping: keeping)
    }

    /// Moves one list row to the local write's time and preview, keeping the
    /// list ordered by newest activity without waiting for a desktop event.
    private func refreshChatRow(chatID: String, preview: String, updatedMS: Int64) {
        guard let index = chats.firstIndex(where: { $0.id == chatID }) else { return }
        let updated = Date(timeIntervalSince1970: Double(updatedMS) / 1000)
        chats[index].preview = preview
        if !preview.isEmpty {
            previewCache[chatID] = preview
        }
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
            _ = try docs.retryChatItem(chatID, itemID: itemID, attempt: attempt)
            loadedThreadIDs.remove(chatID)
            loadThread(chatID)
            if isChatHostReady(chatID) {
                startQueuedFlushIfPending(chatID: chatID)
            }
        } catch {
            noteLocalDocsWriteFailure()
        }
    }

    @discardableResult
    func resolveApproval(chatID: String, permissionID: Int, allow: Bool) async -> Bool {
        guard isChatHostReady(chatID), let client = chatClient(chatID) else {
            setNotice("未连接 Mac，无法审批")
            return false
        }
        await markChatRead(chatID)
        do {
            try await client.resolveApproval(
                chatID: chatID,
                permissionID: permissionID,
                allow: allow
            )
            lastSync = now()
            return true
        } catch {
            setNotice(errorText(error))
            return false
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
        await markChatRead(chatID)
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

    /// Stops the chat's running turn on its host. The host settles the row
    /// and streams the new exec state back, so nothing is written locally.
    func interruptChat(chatID: String) async {
        guard isChatHostReady(chatID), let client = chatClient(chatID) else {
            setNotice("未连接 Mac，无法中断运行")
            return
        }
        do {
            try await client.interruptChat(chatID: chatID)
            lastSync = now()
        } catch {
            setNotice(errorText(error))
        }
    }

    // MARK: - Ephemeral /btw side query

    func chatBtw(for chatID: String) -> ChatBtwStatePayload? {
        chatBtwStates[chatID]
    }

    // MARK: - Native Agent Status (Loops / Todos / Subagents)

    func chatAgentStatus(for chatID: String) -> ChatAgentStatusPayload? {
        guard let status = chatAgentStatuses[chatID], !status.isEmpty(at: now()) else {
            return nil
        }
        return status
    }

    private func applyChatAgentStatus(_ payload: ChatAgentStatusPayload) {
        if let existing = chatAgentStatuses[payload.chatID],
           let newV = payload.version,
           let oldV = existing.version,
           newV < oldV {
            return
        }
        if payload.isEmpty(at: now()) {
            chatAgentStatuses.removeValue(forKey: payload.chatID)
        } else {
            chatAgentStatuses[payload.chatID] = payload
        }
        lastSync = now()
    }

    /// Parses `/btw <question>` or `/btw\n<question>`, matching the desktop
    /// `parseBtwCommand`.
    nonisolated static func parseBtwCommand(_ raw: String) -> (matched: Bool, question: String) {
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard trimmed.hasPrefix("/btw") else { return (false, "") }
        let rest = trimmed.dropFirst(4)
        guard let first = rest.first else { return (true, "") }
        guard first == " " || first == "\t" || first == "\n" || first == "\r" else {
            return (false, "")
        }
        return (true, String(rest).trimmingCharacters(in: .whitespacesAndNewlines))
    }

    private func applyChatBtw(_ payload: ChatBtwStatePayload) {
        if let existing = chatBtwStates[payload.chatID],
           let newV = payload.version,
           let oldV = existing.version,
           newV < oldV {
            return
        }
        if !payload.open && payload.turns.isEmpty {
            chatBtwStates.removeValue(forKey: payload.chatID)
        } else {
            chatBtwStates[payload.chatID] = payload
        }
        lastSync = now()
    }

    @discardableResult
    func sendChatBtw(chatID: String, text: String) async -> Bool {
        let question = text.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !question.isEmpty else { return false }
        guard isChatHostReady(chatID), let client = chatClient(chatID) else {
            setNotice("未连接 Mac，无法发送 /btw")
            return false
        }
        do {
            try await client.sendChatBtw(chatID: chatID, text: question)
            lastSync = now()
            return true
        } catch {
            setNotice(errorText(error))
            return false
        }
    }

    func interruptChatBtw(chatID: String) async {
        guard isChatHostReady(chatID), let client = chatClient(chatID) else {
            setNotice("未连接 Mac，无法中断 /btw")
            return
        }
        do {
            try await client.interruptChatBtw(chatID: chatID)
            lastSync = now()
        } catch {
            setNotice(errorText(error))
        }
    }

    func closeChatBtw(chatID: String) async {
        guard isChatHostReady(chatID), let client = chatClient(chatID) else {
            chatBtwStates.removeValue(forKey: chatID)
            return
        }
        do {
            try await client.closeChatBtw(chatID: chatID)
            chatBtwStates.removeValue(forKey: chatID)
            lastSync = now()
        } catch {
            setNotice(errorText(error))
        }
    }

    private static func newClientChatID() -> String {
        String(format: "%08x", UInt32.random(in: 0...UInt32.max))
    }

    /// The host-visible chat id a local pending row asks `chat.new` to create.
    /// It is derived from the row id so every retry sends the same id and the
    /// host returns the chat it already created instead of making a duplicate.
    private static func clientChatID(forLocalChatID id: String) -> String {
        let suffix = id.hasPrefix(localPendingChatPrefix)
            ? String(id.dropFirst(localPendingChatPrefix.count))
            : id
        let candidate = suffix.lowercased().prefix(8)
        if candidate.count == 8, candidate.allSatisfy(\.isHexDigit) {
            return String(candidate)
        }
        var hash: UInt32 = 2166136261
        for byte in id.utf8 {
            hash = (hash ^ UInt32(byte)) &* 16777619
        }
        return String(format: "%08x", hash)
    }

    func newChat(projectID: String?, hostID: String? = nil) async -> String? {
        let clientChatID = Self.newClientChatID()
        if let pool {
            var chosenHostID = hostID
            if let projectID, !projectID.isEmpty {
                let bound = projectHostID(for: projectID)
                if !bound.isEmpty {
                    chosenHostID = bound
                }
            }
            let targetID = chosenHostID ?? lastUsedHostID ?? pool.entries.first?.id
            if let targetID,
               let entry = pool.entries.first(where: { $0.id == targetID }),
               entry.state.isReady,
               let client = pool.client(forHost: targetID) {
                do {
                    let chatID = try await client.newChat(
                        projectID: projectID,
                        chatID: clientChatID
                    )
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
                        restoreFromDocs()
                    } catch {
                        noteLocalDocsWriteFailure()
                    }
                    return chatID
                } catch {
                    if Self.isConnectionOrTransientError(error),
                       let localID = createLocalPendingChat(
                            projectID: projectID,
                            hostID: targetID,
                            clientChatID: clientChatID
                       ) {
                        return localID
                    }
                    setNotice(errorText(error))
                    return nil
                }
            }
            return createLocalPendingChat(
                projectID: projectID,
                hostID: targetID,
                clientChatID: clientChatID
            )
        }
        if connection.isReady, let client {
            do {
                let chatID = try await client.newChat(
                    projectID: projectID,
                    chatID: clientChatID
                )
                return chatID
            } catch {
                if Self.isConnectionOrTransientError(error),
                   let localID = createLocalPendingChat(
                        projectID: projectID,
                        hostID: pairing?.hostKey,
                        clientChatID: clientChatID
                   ) {
                    return localID
                }
                setNotice(errorText(error))
                return nil
            }
        }
        return createLocalPendingChat(
            projectID: projectID,
            hostID: pairing?.hostKey,
            clientChatID: clientChatID
        )
    }

    private func createLocalPendingChat(
        projectID: String?,
        hostID: String?,
        clientChatID: String
    ) -> String? {
        guard let docs else { return nil }
        let localID = "\(Self.localPendingChatPrefix)\(clientChatID)"
        let nowMS = Int64(now().timeIntervalSince1970 * 1000)
        do {
            try docs.upsertChat(
                id: localID,
                title: "新对话",
                projectID: projectID,
                hostID: hostID,
                createdAt: nowMS,
                updatedAt: nowMS
            )
            restoreFromDocs()
            ConnectionLog.shared.info("local pending chat created id=\(localID) project=\(projectID ?? "")")
            return localID
        } catch {
            noteLocalDocsWriteFailure()
            return nil
        }
    }

    /// Compatibility wrapper for callers that use the default host.
    func startNewChat(projectID: String?) async -> String? {
        await newChat(projectID: projectID)
    }

    func interrupt(runID: String, hostID: String? = nil) async {
        guard let client = readyClient(forRun: runID, hostID: hostID) else {
            setNotice("未连接 Mac，无法中断运行")
            return
        }
        do {
            try await client.interrupt(runID: runID)
        } catch {
            setNotice(errorText(error))
        }
    }

    func sendKeys(runID: String, hostID: String? = nil, keys: [String]) async {
        guard let client = readyClient(forRun: runID, hostID: hostID) else {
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
            setNotice(for: error, retry: { [weak self] in
                await self?.setChatModel(chatID: chatID, value: value)
            })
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
            setNotice(for: error, retry: { [weak self] in
                await self?.setChatEffort(chatID: chatID, value: value)
            })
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
            setNotice(for: error, retry: { [weak self] in
                await self?.setChatPermission(chatID: chatID, value: value)
            })
        }
    }

    func setChatEngine(chatID: String, value: String) async {
        guard isChatHostReady(chatID), let client = chatClient(chatID) else {
            setNotice("未连接 Mac，无法切换引擎")
            return
        }
        do {
            applyChatSettings(
                try await client.setChatEngine(chatID: chatID, value: value),
                chatID: chatID
            )
        } catch {
            setNotice(for: error, retry: { [weak self] in
                await self?.setChatEngine(chatID: chatID, value: value)
            })
        }
    }

    func restartChat(chatID: String) async {
        guard isChatHostReady(chatID), let client = chatClient(chatID) else {
            setNotice("未连接 Mac，无法重启会话")
            return
        }
        do {
            try await client.restartChat(chatID: chatID)
        } catch {
            setNotice(for: error, retry: { [weak self] in
                await self?.restartChat(chatID: chatID)
            })
        }
    }

    private func applyChatSettings(_ settings: ChatSettingsPayload, chatID: String) {
        chatSettings[chatID] = settings
    }

    // MARK: - Slash commands

    /// Looks the chat's commands up the first time its palette opens. A
    /// loaded host projection already answers, so no request is made.
    func prepareChatCommands(chatID: String) async {
        guard isChatHostReady(chatID), !chatCommandsUnsupported.contains(chatID) else { return }
        if let state = chatCommands[chatID], state.loaded { return }
        guard chatCommandsRequested.insert(chatID).inserted else { return }
        await loadChatCommands(chatID: chatID, refresh: true)
    }

    /// The palette's retry. It always asks the host to rediscover, including
    /// after an earlier timeout.
    func retryChatCommands(chatID: String) async {
        guard isChatHostReady(chatID) else { return }
        chatCommandsUnsupported.remove(chatID)
        chatCommandsRequested.insert(chatID)
        await loadChatCommands(chatID: chatID, refresh: true)
    }

    private func loadChatCommands(chatID: String, refresh: Bool) async {
        guard isChatHostReady(chatID), let client = chatClient(chatID) else { return }
        guard !chatCommandsLoading.contains(chatID) else { return }
        chatCommandsLoading.insert(chatID)
        defer { chatCommandsLoading.remove(chatID) }
        do {
            let state = try await client.chatCommands(chatID: chatID, refresh: refresh)
            guard isChatHostReady(chatID) else { return }
            chatCommandsUnsupported.remove(chatID)
            applyChatCommands(state, chatID: chatID)
        } catch {
            if let clientError = error as? JijmClientError, clientError.code == "unsupported" {
                chatCommandsUnsupported.insert(chatID)
                chatCommands[chatID] = ChatCommandsPayload(
                    commands: chatCommands[chatID]?.commands ?? [],
                    loaded: false,
                    error: "此宿主机版本较旧，暂不支持命令列表"
                )
                return
            }
            chatCommands[chatID] = ChatCommandsPayload(
                commands: chatCommands[chatID]?.commands ?? [],
                loaded: false,
                error: errorText(error)
            )
        }
    }

    /// A slower answer must not replace a newer projection; an equal revision
    /// never trades a loaded list for one that is still waiting.
    private func applyChatCommands(_ state: ChatCommandsPayload, chatID: String) {
        if let current = chatCommands[chatID] {
            if state.revision < current.revision { return }
            if state.revision == current.revision, current.loaded, !state.loaded { return }
        }
        chatCommands[chatID] = state
    }

    // MARK: - Project bot

    var botProjects: [BotProject] {
        var seen: Set<String> = []
        var out: [BotProject] = []
        let homes = Dictionary(botHomes.map { ($0.id, $0) }, uniquingKeysWith: { _, last in last })
        func add(homeID: String, key: String, name: String, chat: ChatSummary?) {
            let home = homes[homeID]
            let host = home.flatMap { $0.hostID.isEmpty ? nil : $0.hostID } ?? chat?.hostID ?? ""
            let fallback = chat.flatMap { $0.project.isEmpty ? nil : $0.project } ?? homeID
            let title = name.trimmingCharacters(in: .whitespacesAndNewlines)
            let assigned = projects.compactMap { row -> String? in
                guard row.ownerHomeID == homeID, row.ownerBotID == key,
                      row.hostID.isEmpty || host.isEmpty || row.hostID == host else { return nil }
                return row.name ?? row.id
            }
            let label = home == nil ? fallback : assigned.joined(separator: "、")
            let bot = BotProject(hostID: host, projectID: homeID, projectName: label,
                                 botChatID: chat?.id ?? "", botName: title.isEmpty ? (home?.name ?? fallback) : title,
                                 botID: key, hostName: hostInfo(host).name)
            if seen.insert(bot.id).inserted { out.append(bot) }
        }
        for chat in chats where botChatIDs.contains(chat.id) && !chat.projectID.isEmpty {
            let records = homes[chat.projectID]?.bots ?? []
            let key = chat.botID.isEmpty && records.count == 1 ? records[0].id : chat.botID
            add(homeID: chat.projectID, key: key, name: chat.title, chat: chat)
        }
        for home in botHomes {
            for bot in home.bots where !bot.id.isEmpty {
                add(homeID: home.id, key: bot.id, name: bot.name, chat: nil)
            }
        }
        return out.sorted { left, right in
            if left.projectName != right.projectName {
                return left.projectName.localizedStandardCompare(right.projectName) == .orderedAscending
            }
            if left.hostID != right.hostID { return left.hostID < right.hostID }
            if left.projectID != right.projectID { return left.projectID < right.projectID }
            return left.botID < right.botID
        }
    }

    /// True when more than one connected host is online, so the picker names
    /// the host next to the project instead of pretending there is one Mac.
    var botShowsHostLabel: Bool {
        hostEntries.filter(\.isOnline).count > 1
    }

    func botHostOnline(_ project: BotProject) -> Bool {
        project.hostID.isEmpty ? connection.isReady : isHostOnline(project.hostID)
    }

    /// The bot that opened a work chat, for the row's source tag. Bot chats
    /// themselves and user chats have no source mark.
    func botSource(for chat: ChatSummary) -> BotProject? {
        guard chat.role == "work" else { return nil }
        if !chat.parentChat.isEmpty,
           let bot = botProjects.first(where: { $0.botChatID == chat.parentChat }) {
            return bot
        }
        guard !chat.botID.isEmpty else { return nil }
        let candidates = botProjects.filter { $0.botID == chat.botID }
        if let bot = candidates.first(where: { !chat.hostID.isEmpty && $0.hostID == chat.hostID })
            ?? candidates.first {
            return bot
        }
        return botProjects.first { $0.projectID == chat.botID }
    }

    func botBoardState(_ project: BotProject) -> BotBoardState {
        botBoards[project.id] ?? BotBoardState()
    }

    func botGoalsState(_ project: BotProject) -> BotGoalsState {
        botGoals[project.id] ?? BotGoalsState()
    }

    func botMemoryState(_ project: BotProject) -> BotMemoryState {
        botMemories[project.id] ?? BotMemoryState()
    }

    /// Renames one project's bot. The name is validated here so an empty or
    /// over-long name costs no network round trip; the host's trimmed answer is
    /// what lands in the chat row and the local document, so a relaunch keeps it.
    func renameBot(_ project: BotProject, to name: String) async {
        let trimmed = name.trimmingCharacters(in: .whitespacesAndNewlines)
        if trimmed.isEmpty {
            setNotice("名称不能为空")
            return
        }
        if trimmed.count > 60 {
            setNotice("名称最多 60 个字符")
            return
        }
        guard botHostOnline(project), let client = botClient(project) else {
            setNotice("未连接 Mac，无法重命名 bot")
            return
        }
        do {
            let result = try await client.renameBot(chatID: project.botChatID, name: trimmed)
            if let index = chats.firstIndex(where: { $0.id == result.chatID }) {
                chats[index].title = result.name
            }
            do {
                try docs?.upsertChat(id: result.chatID, title: result.name)
                localDocsWriteFailed = false
            } catch {
                noteLocalDocsWriteFailure()
            }
        } catch {
            setNotice(errorText(error))
        }
    }

    func createBot(name: String = "", instructions: String = "", model: String = "") async -> BotCreatePayload? {
        let targetClient: (any JijmClientProtocol)?
        let boundHostID: String
        if let pool {
            guard let ready = pool.readyHostID() else {
                setNotice("暂时离线，无法新建 Bot")
                return nil
            }
            boundHostID = ready
            targetClient = pool.client(forHost: ready)
        } else {
            boundHostID = pairing?.hostKey ?? ""
            targetClient = connection.isReady ? client : nil
        }
        guard let targetClient else {
            setNotice("未连接 Mac，无法新建 Bot")
            return nil
        }
        do {
            let result = try await targetClient.createBot(projectID: "", name: name, instructions: instructions, model: model)
            guard !result.chatID.isEmpty, !result.projectID.isEmpty, !result.botID.isEmpty else {
                setNotice("主机未返回完整的 Bot 信息")
                return nil
            }
            let home = BotHomeSummary(id: result.projectID, name: result.name, hostID: boundHostID,
                                      bots: [ProjectBotRow(id: result.botID, name: result.name)])
            if !isBotHome(home.id) { botHomes.append(home) }
            botChatIDs.insert(result.chatID)
            if let i = chats.firstIndex(where: { $0.id == result.chatID }) {
                chats[i].role = "bot"
                chats[i].botID = result.botID
                chats[i].projectID = result.projectID
            } else {
                let chat = ChatSummary(id: result.chatID, title: result.name, project: result.name,
                                       time: "刚刚", preview: "", status: .idle, day: .today,
                                       needsApproval: false, projectID: result.projectID, role: "bot",
                                       botID: result.botID, hostID: boundHostID)
                chats.insert(chat, at: 0)
            }
            do {
                try docs?.applyWorkspaceProjectsBuffered([.init(id: home.id, name: home.name, path: "",
                    hostID: boundHostID, botHome: true, bots: home.bots)])
                try docs?.upsertChat(id: result.chatID, title: result.name, projectID: home.id,
                                     hostID: boundHostID, role: "bot", botID: result.botID)
                localDocsWriteFailed = false
            } catch {
                noteLocalDocsWriteFailure()
            }
            return result
        } catch {
            setNotice(errorText(error))
            return nil
        }
    }

    /// The client that owns this bot. A project's bot lives on the host that
    /// delivered its bot chat, so a request never wanders to another Mac; an
    /// unbound row falls back to whichever host is ready.
    func botClient(_ project: BotProject) -> (any JijmClientProtocol)? {
        guard let pool else { return client }
        if !project.hostID.isEmpty {
            return pool.client(forHost: project.hostID)
        }
        return pool.readyClient() ?? pool.lastUsedClient()
    }

    /// Reads one project's board. A refresh that fails keeps the previous
    /// board, so the offline view still shows what was last true.
    func refreshBotBoard(_ project: BotProject) async {
        let key = project.id
        let traceSpan = BotEntryTrace.begin(.board)
        let traceStart = BotEntryTrace.enabled ? BotEntryTrace.now() : 0
        if botBoards[key]?.loading == true {
            BotEntryTrace.end(.board, traceSpan, event: "board.load", [
                "project": project.projectID,
                "result": "busy",
                "ms": BotEntryTrace.millis(BotEntryTrace.now() - traceStart),
            ])
            return
        }
        var state = botBoards[key] ?? BotBoardState()
        state.error = nil
        // Offline is not an error: the last board stays readable and the view
        // shows one offline note instead of a failure.
        guard botHostOnline(project), let client = botClient(project) else {
            state.loading = false
            botBoards[key] = state
            BotEntryTrace.end(.board, traceSpan, event: "board.load", [
                "project": project.projectID,
                "result": "offline",
                "ms": BotEntryTrace.millis(BotEntryTrace.now() - traceStart),
            ])
            return
        }
        state.loading = true
        botBoards[key] = state
        do {
            let board = try await client.botBoard(projectID: project.projectID)
            guard var latest = botBoards[key] else { return }
            latest.board = board
            latest.loading = false
            latest.error = nil
            latest.loadedAt = now()
            botBoards[key] = latest
            BotEntryTrace.end(.board, traceSpan, event: "board.load", [
                "project": project.projectID,
                "result": "ok",
                "rows": "\(board.rowCount)",
                "ms": BotEntryTrace.millis(BotEntryTrace.now() - traceStart),
            ])
        } catch {
            guard var latest = botBoards[key] else { return }
            latest.loading = false
            latest.error = errorText(error)
            botBoards[key] = latest
            BotEntryTrace.end(.board, traceSpan, event: "board.load", [
                "project": project.projectID,
                "result": "error",
                "ms": BotEntryTrace.millis(BotEntryTrace.now() - traceStart),
            ])
        }
    }

    /// Reads one project's goals. The sheet calls this when it opens and when
    /// the person asks for a refresh.
    func loadBotGoals(_ project: BotProject) async {
        let key = project.id
        let traceSpan = BotEntryTrace.begin(.goals)
        let traceStart = BotEntryTrace.enabled ? BotEntryTrace.now() : 0
        if botGoals[key]?.loading == true {
            BotEntryTrace.end(.goals, traceSpan, event: "goals.load", [
                "project": project.projectID,
                "result": "busy",
                "ms": BotEntryTrace.millis(BotEntryTrace.now() - traceStart),
            ])
            return
        }
        var state = botGoals[key] ?? BotGoalsState()
        state.error = nil
        guard botHostOnline(project), let client = botClient(project) else {
            state.loading = false
            botGoals[key] = state
            BotEntryTrace.end(.goals, traceSpan, event: "goals.load", [
                "project": project.projectID,
                "result": "offline",
                "ms": BotEntryTrace.millis(BotEntryTrace.now() - traceStart),
            ])
            return
        }
        state.loading = true
        botGoals[key] = state
        do {
            let payload = try await client.botGoals(projectID: project.projectID)
            guard var latest = botGoals[key] else { return }
            latest.goals = payload
            latest.loading = false
            latest.error = nil
            botGoals[key] = latest
            BotEntryTrace.end(.goals, traceSpan, event: "goals.load", [
                "project": project.projectID,
                "result": "ok",
                "ms": BotEntryTrace.millis(BotEntryTrace.now() - traceStart),
            ])
        } catch {
            guard var latest = botGoals[key] else { return }
            latest.loading = false
            latest.error = errorText(error)
            botGoals[key] = latest
            BotEntryTrace.end(.goals, traceSpan, event: "goals.load", [
                "project": project.projectID,
                "result": "error",
                "ms": BotEntryTrace.millis(BotEntryTrace.now() - traceStart),
            ])
        }
    }

    /// Reads one project's memory. Like the Goals sheet this is explicit: the
    /// host reads its small Markdown/JSON files, so the phone never polls it.
    func loadBotMemory(_ project: BotProject) async {
        let key = project.id
        let traceSpan = BotEntryTrace.begin(.memory)
        let traceStart = BotEntryTrace.enabled ? BotEntryTrace.now() : 0
        if botMemories[key]?.loading == true {
            BotEntryTrace.end(.memory, traceSpan, event: "memory.load", [
                "project": project.projectID,
                "result": "busy",
                "ms": BotEntryTrace.millis(BotEntryTrace.now() - traceStart),
            ])
            return
        }
        var state = botMemories[key] ?? BotMemoryState()
        state.error = nil
        guard botHostOnline(project), let client = botClient(project) else {
            state.loading = false
            botMemories[key] = state
            BotEntryTrace.end(.memory, traceSpan, event: "memory.load", [
                "project": project.projectID,
                "result": "offline",
                "ms": BotEntryTrace.millis(BotEntryTrace.now() - traceStart),
            ])
            return
        }
        state.loading = true
        botMemories[key] = state
        do {
            let payload = try await client.botMemory(projectID: project.projectID)
            guard var latest = botMemories[key] else { return }
            latest.memory = payload
            latest.loading = false
            latest.error = nil
            botMemories[key] = latest
            BotEntryTrace.end(.memory, traceSpan, event: "memory.load", [
                "project": project.projectID,
                "result": "ok",
                "ms": BotEntryTrace.millis(BotEntryTrace.now() - traceStart),
            ])
        } catch {
            guard var latest = botMemories[key] else { return }
            latest.loading = false
            latest.error = errorText(error)
            botMemories[key] = latest
            BotEntryTrace.end(.memory, traceSpan, event: "memory.load", [
                "project": project.projectID,
                "result": "error",
                "ms": BotEntryTrace.millis(BotEntryTrace.now() - traceStart),
            ])
        }
    }

    /// Opens the bot conversation. The iPad rail calls this so the main chat
    /// switches to the bot chat while the rail stays open.
    func openBotChat(_ project: BotProject) async {
        guard !project.botChatID.isEmpty else { return }
        await openChat(project.botChatID)
    }

    /// Drops the bot state of hosts that are no longer paired, keeping the
    /// remaining hosts' last boards.
    private func pruneBotState() {
        guard let pool else { return }
        let hosts = Set(pool.entries.map(\.id))
        botHomes.removeAll { !hosts.contains($0.hostID) && !$0.hostID.isEmpty }
        let live = Set(botProjects.filter { hosts.contains($0.hostID) }.map(\.id))
        botBoards = botBoards.filter { live.contains($0.key) }
        botGoals = botGoals.filter { live.contains($0.key) }
        botMemories = botMemories.filter { live.contains($0.key) }
    }

    // MARK: - Git

    /// Reads one project's working-tree state. A second call while a read is
    /// in flight joins the first instead of queuing another git process.
    func gitRepositories(projectID: String) async throws -> GitRepositoriesPayload {
        guard projectHostReady(projectID), let client = projectClient(for: projectID) else {
            throw JijmClientError.notConnected
        }
        return try await client.gitRepositories(projectID: projectID)
    }

    func gitWorktrees(projectID: String, repo: String) async throws -> GitWorktreesPayload {
        guard projectHostReady(projectID), let client = projectClient(for: projectID) else {
            throw JijmClientError.notConnected
        }
        return try await client.gitWorktrees(projectID: projectID, repo: repo)
    }

    func gitBranches(projectID: String, repo: String) async throws -> GitBranchesPayload {
        guard projectHostReady(projectID), let client = projectClient(for: projectID) else {
            throw JijmClientError.notConnected
        }
        return try await client.gitBranches(projectID: projectID, repo: repo)
    }

    func gitStashes(projectID: String, repo: String) async throws -> GitStashesPayload {
        guard projectHostReady(projectID), let client = projectClient(for: projectID) else {
            throw JijmClientError.notConnected
        }
        return try await client.gitStashes(projectID: projectID, repo: repo)
    }

    func gitLog(
        projectID: String,
        repo: String,
        text: String,
        author: String = "",
        limit: Int = 50
    ) async throws -> GitLogSearchPayload {
        guard projectHostReady(projectID), let client = projectClient(for: projectID) else {
            throw JijmClientError.notConnected
        }
        return try await client.gitLog(
            projectID: projectID,
            repo: repo,
            text: text,
            author: author,
            limit: limit
        )
    }

    func scheduleList(projectID: String) async throws -> ScheduleResponsePayload {
        guard projectHostReady(projectID), let client = projectClient(for: projectID) else {
            throw JijmClientError.notConnected
        }
        return try await client.scheduleList(projectID: projectID)
    }

    func scheduleSave(projectID: String, task: ScheduleTaskPayload) async throws -> ScheduleResponsePayload {
        guard projectHostReady(projectID), let client = projectClient(for: projectID) else {
            throw JijmClientError.notConnected
        }
        return try await client.scheduleSave(projectID: projectID, task: task)
    }

    func schedulePreview(projectID: String, task: ScheduleTaskPayload) async throws -> ScheduleResponsePayload {
        guard projectHostReady(projectID), let client = projectClient(for: projectID) else {
            throw JijmClientError.notConnected
        }
        return try await client.schedulePreview(projectID: projectID, task: task)
    }

    func scheduleDelete(projectID: String, task: ScheduleTaskPayload) async throws -> ScheduleResponsePayload {
        guard projectHostReady(projectID), let client = projectClient(for: projectID) else {
            throw JijmClientError.notConnected
        }
        return try await client.scheduleDelete(projectID: projectID, task: task)
    }

    func scheduleRun(projectID: String, task: ScheduleTaskPayload) async throws -> ScheduleResponsePayload {
        guard projectHostReady(projectID), let client = projectClient(for: projectID) else {
            throw JijmClientError.notConnected
        }
        return try await client.scheduleRun(projectID: projectID, task: task)
    }

    func scheduleParse(projectID: String, text: String) async throws -> ScheduleResponsePayload {
        guard projectHostReady(projectID), let client = projectClient(for: projectID) else {
            throw JijmClientError.notConnected
        }
        return try await client.scheduleParse(projectID: projectID, text: text)
    }

    func loadGit(projectID: String, repo: String? = nil) async {
        guard !projectID.isEmpty else { return }
        let key = Self.gitStatusKey(projectID: projectID, repo: repo)
        if gitStates[key]?.loading == true { return }
        var state = gitStates[key] ?? GitProjectState()
        guard projectHostReady(projectID), let client = projectClient(for: projectID) else {
            state.loading = false
            state.error = "未连接 Mac"
            gitStates[key] = state
            return
        }
        state.loading = true
        state.error = nil
        gitStates[key] = state
        do {
            let status: GitStatusPayload
            if let repo {
                status = try await client.gitStatus(projectID: projectID, repo: repo)
            } else {
                status = try await client.gitStatus(projectID: projectID)
            }
            state = gitStates[key] ?? state
            state.status = status
            state.error = nil
            state.loading = false
            gitStates[key] = state
        } catch {
            state = gitStates[key] ?? state
            state.error = repo == nil ? errorText(error) : gitReadError(error)
            state.loading = false
            gitStates[key] = state
        }
    }

    /// Reads one file's patch. The sheet calls this when it is presented.
    func loadGitDiff(projectID: String, repo: String? = nil, entry: GitEntryPayload) async {
        guard !projectID.isEmpty else { return }
        let key = Self.gitDiffKey(projectID: projectID, repo: repo, path: entry.path)
        if gitDiffs[key]?.loading == true { return }
        var state = gitDiffs[key] ?? GitDiffState(entry: entry)
        state.entry = entry
        state.error = nil
        guard projectHostReady(projectID), let client = projectClient(for: projectID) else {
            state.loading = false
            state.error = "未连接 Mac"
            gitDiffs[key] = state
            return
        }
        state.loading = true
        gitDiffs[key] = state
        do {
            if let repo {
                state.diff = try await client.gitDiff(projectID: projectID, repo: repo, entry: entry)
            } else {
                state.diff = try await client.gitDiff(projectID: projectID, entry: entry)
            }
        } catch {
            state.error = repo == nil ? errorText(error) : gitReadError(error)
        }
        state.loading = false
        gitDiffs[key] = state
    }

    /// Reads one commit's patch. The sheet calls this when it is presented.
    func loadGitCommit(projectID: String, repo: String? = nil, hash: String) async {
        guard !projectID.isEmpty, !hash.isEmpty else { return }
        let key = Self.gitCommitKey(projectID: projectID, repo: repo, hash: hash)
        if gitCommits[key]?.loading == true { return }
        var state = gitCommits[key] ?? GitCommitState()
        state.error = nil
        guard projectHostReady(projectID), let client = projectClient(for: projectID) else {
            state.loading = false
            state.error = "未连接 Mac"
            gitCommits[key] = state
            return
        }
        state.loading = true
        gitCommits[key] = state
        do {
            if let repo {
                state.patch = try await client.gitCommit(projectID: projectID, repo: repo, hash: hash)
            } else {
                state.patch = try await client.gitCommit(projectID: projectID, hash: hash)
            }
        } catch {
            state.error = repo == nil ? errorText(error) : gitReadError(error)
        }
        state.loading = false
        gitCommits[key] = state
    }

    nonisolated static func gitStatusKey(projectID: String, repo: String?) -> String {
        guard let repo else { return projectID }
        return "\u{1E}\(projectID.utf8.count):\(projectID)\(repo)"
    }

    nonisolated static func gitDiffKey(projectID: String, repo: String? = nil, path: String) -> String {
        if let repo {
            return "\u{1E}\(projectID.utf8.count):\(projectID)\(repo.utf8.count):\(repo)\(path)"
        }
        return "\(projectID)\u{1F}\(path)"
    }

    nonisolated static func gitCommitKey(projectID: String, repo: String? = nil, hash: String) -> String {
        if let repo {
            return "\u{1E}\(projectID.utf8.count):\(projectID)\(repo.utf8.count):\(repo)\(hash)"
        }
        return "\(projectID)\u{1F}\(hash)"
    }

    func gitReadError(_ error: Error) -> String {
        if let error = error as? JijmClientError, let transport = error.transportMessage {
            return transport
        }
        return (error as? JijmClientError)?.message ?? errorText(error)
    }

    // MARK: - Workbench

    /// The segment the workbench opens on; the terminal is the default for a
    /// chat that has never opened one.
    func workbenchSegment(for chatID: String) -> WorkbenchSegment {
        workbenchSegments[chatID] ?? .terminal
    }

    func rememberWorkbenchSegment(_ segment: WorkbenchSegment, chatID: String) {
        workbenchSegments[chatID] = segment
    }

    // MARK: - Project files

    func project(id: String) -> ProjectSummary? {
        projects.first { $0.id == id }
    }

    /// One directory of a project's worktree. The pane owns the loading and
    /// error state, so a failure is thrown with the host's message intact.
    func filesList(projectID: String, dir: String) async throws -> FilesListPayload {
        guard projectHostReady(projectID), let client = projectClient(for: projectID) else {
            throw JijmClientError.notConnected
        }
        return try await client.filesList(projectID: projectID, dir: dir)
    }

    func filesRead(projectID: String, path: String) async throws -> FilesReadPayload {
        guard projectHostReady(projectID), let client = projectClient(for: projectID) else {
            throw JijmClientError.notConnected
        }
        return try await client.filesRead(projectID: projectID, path: path)
    }

    /// Resolves and reads a file, directory, or image referenced from a chat
    /// message via `chat.file`, falling back to `files.read`/`files.list`/
    /// `files.search` for older hosts that answer `unsupported`.
    func chatFile(
        chatID: String,
        projectID: String?,
        path: String,
        isDirectory: Bool = false
    ) async throws -> ChatFilePayload {
        let resolvedClient: (any JijmClientProtocol)?
        if !chatID.isEmpty, isChatHostReady(chatID), let client = chatClient(chatID) {
            resolvedClient = client
        } else if let projectID, !projectID.isEmpty, projectHostReady(projectID),
                  let client = projectClient(for: projectID) {
            resolvedClient = client
        } else {
            resolvedClient = nil
        }
        guard let client = resolvedClient else {
            throw JijmClientError.notConnected
        }
        do {
            guard !chatID.isEmpty else {
                throw JijmClientError(code: "unsupported", message: nil)
            }
            return try await client.chatFile(chatID: chatID, path: path)
        } catch let err as JijmClientError where err.code == "unsupported" {
            guard let pid = projectID, !pid.isEmpty else {
                throw JijmClientError(code: "unsupported", message: "宿主机版本较旧，无法打开此文件")
            }
            guard let rel = ChatLinkDestination.projectRelativePath(
                for: path,
                projectRoot: project(id: pid)?.path
            ) else {
                throw JijmClientError(code: "unsupported", message: "文件在项目外，需要更新宿主机才能打开")
            }
            if isDirectory {
                let list = try await client.filesList(projectID: pid, dir: rel)
                return ChatFilePayload(
                    path: list.path.isEmpty ? rel : list.path,
                    dir: true,
                    entries: list.entries
                )
            }
            do {
                let read = try await client.filesRead(projectID: pid, path: rel)
                return Self.chatFilePayload(from: read, fallbackPath: rel)
            } catch let readError {
                if let clientErr = readError as? JijmClientError,
                   ["not_connected", "disconnected", "timeout", "unknown_project"].contains(clientErr.code) {
                    throw readError
                }
                if let list = try? await client.filesList(projectID: pid, dir: rel) {
                    return ChatFilePayload(
                        path: list.path.isEmpty ? rel : list.path,
                        dir: true,
                        entries: list.entries
                    )
                }
                if !path.hasPrefix("/"), !path.hasPrefix("~"), !rel.isEmpty,
                   let search = try? await client.filesSearch(projectID: pid, query: rel, limit: 20) {
                    let hits = search.paths.filter { candidate in
                        ("/" + candidate).hasSuffix("/" + rel)
                    }
                    if hits.count == 1, let only = hits.first,
                       let read = try? await client.filesRead(projectID: pid, path: only) {
                        return Self.chatFilePayload(
                            from: read,
                            fallbackPath: only,
                            notice: "精确路径不存在，已匹配到 \(only)"
                        )
                    }
                    if hits.count > 1 {
                        return ChatFilePayload(
                            path: rel,
                            candidates: hits,
                            notice: "精确路径不存在，找到 \(hits.count) 个匹配"
                        )
                    }
                }
                throw readError
            }
        }
    }

    private nonisolated static func chatFilePayload(
        from read: FilesReadPayload,
        fallbackPath: String,
        notice: String = ""
    ) -> ChatFilePayload {
        ChatFilePayload(
            path: read.path.isEmpty ? fallbackPath : read.path,
            size: read.size,
            binary: read.binary,
            truncated: read.truncated,
            text: read.text,
            imageMediaType: read.imageMediaType,
            imageData: read.imageData,
            notice: notice
        )
    }

    // MARK: - Images

    nonisolated static func chatImageKey(chatID: String, itemID: String, index: Int) -> String {
        "\(chatID)\u{1F}\(itemID)\u{1F}\(index)"
    }

    /// Fetches one picture lazily. A cached or in-flight key returns at once;
    /// a failure leaves the retryable placeholder and records the failed key.
    func loadChatImage(chatID: String, itemID: String, index: Int) async {
        let key = Self.chatImageKey(chatID: chatID, itemID: itemID, index: index)
        guard chatImages[key] == nil, !chatImagesLoading.contains(key) else { return }
        chatImagesFailed.remove(key)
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
            guard let data = image.data, !data.isEmpty else {
                chatImagesFailed.insert(key)
                return
            }
            storeChatImage(data, key: key)
            if let docs {
                try? docs.blobs.putCache(data, key: key)
                trimBlobsSafely(docs: docs)
            }
        } catch {
            // A durable copy from an earlier fetch may still be readable.
            if let data = try? docs?.blobs.getCache(key) {
                storeChatImage(data, key: key)
            } else {
                chatImagesFailed.insert(key)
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
        chatImagesFailed.remove(key)
        if chatImages[key] == nil {
            chatImageOrder.append(key)
        }
        chatImages[key] = data
        while chatImageOrder.count > Self.chatImageLimit {
            let evicted = chatImageOrder.removeFirst()
            chatImages.removeValue(forKey: evicted)
        }
    }

    func watchTerminal(runID: String, hostID: String? = nil) async {
        // Offline the client records the subscription and replays it after
        // reconnect, so this needs the owning client, not a ready one.
        let owner = runHostID(runID: runID, hostID: hostID)
        guard let client = hostClient(owner) else { return }
        watchedTerminalHostID = owner
        do {
            _ = try await client.watchTerminal(runID: runID)
        } catch {
            setNotice(for: error, retry: { [weak self] in
                await self?.watchTerminal(runID: runID, hostID: hostID)
            })
        }
    }

    func unwatchTerminal() async {
        let hostID = watchedTerminalHostID
        watchedTerminalHostID = nil
        try? await hostClient(hostID)?.unwatchTerminal()
    }

    // MARK: - Worker run VT stream

    func runHostReady(runID: String, hostID: String?) -> Bool {
        let owner = runHostID(runID: runID, hostID: hostID)
        return isHostReady(owner)
    }

    func runHostReadyEpoch(runID: String, hostID: String?) -> Int {
        hostReadyEpoch[resolvedRunHostID(runID: runID, hostID: hostID)] ?? 0
    }

    func runClient(runID: String, hostID: String?) -> (any JijmClientProtocol)? {
        let owner = runHostID(runID: runID, hostID: hostID)
        return hostClient(owner)
    }

    private func resolvedRunHostID(runID: String, hostID: String?) -> String {
        guard let pool else { return "" }
        if let owner = runHostID(runID: runID, hostID: hostID), !owner.isEmpty {
            return owner
        }
        return pool.readyHostID() ?? pool.lastUsedID ?? ""
    }

    private func resolvedRunHost(runID: String, hostID: String?) -> (hostID: String, client: any JijmClientProtocol)? {
        guard let pool else {
            guard let client else { return nil }
            return ("", client)
        }
        let resolvedID = resolvedRunHostID(runID: runID, hostID: hostID)
        guard !resolvedID.isEmpty, let hostClient = pool.client(forHost: resolvedID) else {
            return nil
        }
        return (resolvedID, hostClient)
    }

    private func runTerminalSessionTarget(runID: String, hostID: String?) -> (hostID: String, client: any JijmClientProtocol)? {
        let sessionKey = RunTerminalSessionKey(hostID: hostID ?? "", runID: runID)
        if let boundHostID = attachedRunTerminalHost[sessionKey] {
            if let pool {
                if let hostClient = pool.client(forHost: boundHostID) {
                    return (boundHostID, hostClient)
                }
            } else if let client {
                return (boundHostID, client)
            }
        }
        return resolvedRunHost(runID: runID, hostID: hostID)
    }

    /// Attaches to a worker run's terminal as a live VT/ANSI byte stream via
    /// `terminal.attach`. Distinguishes `.unsupported` (hosts lacking VT
    /// mirroring) from transient `.failed` errors.
    func attachRunTerminal(
        runID: String,
        hostID: String?,
        cols: Int,
        rows: Int,
        onFrame: @escaping (TerminalFramePayload) -> Void
    ) async -> TerminalAttachOutcome {
        guard !runID.isEmpty,
              runHostReady(runID: runID, hostID: hostID),
              let resolved = resolvedRunHost(runID: runID, hostID: hostID) else {
            return .failed("主机未连接")
        }
        let frameKey = TerminalFrameKey(hostID: resolved.hostID, runID: runID)
        let sessionKey = RunTerminalSessionKey(hostID: hostID ?? "", runID: runID)
        terminalFrameHandlers[frameKey] = onFrame
        attachedRunTerminalHost[sessionKey] = resolved.hostID
        do {
            let payload = try await resolved.client.terminalAttach(runID: runID, cols: cols, rows: rows)
            return .attached(payload)
        } catch {
            terminalFrameHandlers.removeValue(forKey: frameKey)
            if attachedRunTerminalHost[sessionKey] == resolved.hostID {
                attachedRunTerminalHost.removeValue(forKey: sessionKey)
            }
            if let clientError = error as? JijmClientError, clientError.code == "unsupported" {
                return .unsupported
            }
            return .failed(errorText(error))
        }
    }

    func sendRunTerminalRaw(runID: String, hostID: String?, data: Data) async {
        guard !runID.isEmpty, !data.isEmpty,
              let target = runTerminalSessionTarget(runID: runID, hostID: hostID) else {
            return
        }
        try? await target.client.terminalRaw(runID: runID, data: data)
    }

    func resizeRunTerminal(runID: String, hostID: String?, cols: Int, rows: Int) async {
        guard !runID.isEmpty, cols > 0, rows > 0,
              let target = runTerminalSessionTarget(runID: runID, hostID: hostID) else {
            return
        }
        try? await target.client.terminalResize(runID: runID, cols: cols, rows: rows)
    }

    func detachRunTerminal(runID: String, hostID: String?) async {
        guard !runID.isEmpty else { return }
        let sessionKey = RunTerminalSessionKey(hostID: hostID ?? "", runID: runID)
        let target = runTerminalSessionTarget(runID: runID, hostID: hostID)
        let boundHostID = attachedRunTerminalHost.removeValue(forKey: sessionKey) ?? target?.hostID ?? ""
        terminalFrameHandlers.removeValue(forKey: TerminalFrameKey(hostID: boundHostID, runID: runID))
        if let target {
            terminalFrameHandlers.removeValue(forKey: TerminalFrameKey(hostID: target.hostID, runID: runID))
            try? await target.client.terminalDetach(runID: runID)
        } else {
            try? await runClient(runID: runID, hostID: hostID)?.terminalDetach(runID: runID)
        }
    }

    // MARK: - Personal shell

    /// Quietly refreshes the entry row's projection. A failure leaves the
    /// last known state in place and raises no notice.
    func refreshShellStatus() async {
        let hostID = effectiveToolHostID
        guard isHostReady(hostID), let client = hostClient(hostID) else { return }
        guard let status = try? await client.shellStatus() else { return }
        applyShellStatus(status, from: hostID)
    }

    /// `shell.watch` answers with both the state projection and the screen
    /// text, so one call fills the whole view. Offline it records the
    /// subscription; the client replays it after reconnect.
    func watchShell() async {
        let hostID = effectiveToolHostID
        let key = toolStateKey(for: hostID)
        var state = shellHostStates[key] ?? ShellHostState()
        state.watched = true
        shellHostStates[key] = state
        guard let client = hostClient(hostID) else { return }
        do {
            let payload = try await client.shellWatch()
            // Offline the client answers with an empty projection; applying
            // it would erase the last screen, so only a live answer lands.
            guard isHostReady(hostID) else { return }
            guard !payload.state.isEmpty || !payload.text.isEmpty else { return }
            applyShell(payload, from: hostID)
        } catch {
            setNotice(errorText(error))
        }
    }

    func unwatchShell() async {
        let hostID = effectiveToolHostID
        let key = toolStateKey(for: hostID)
        shellHostStates[key]?.watched = false
        try? await hostClient(hostID)?.shellUnwatch()
    }

    private func bumpHostReadyEpoch(for hostID: String?) {
        let key = hostID ?? ""
        hostReadyEpoch[key, default: 0] += 1
    }

    /// Attaches to the host's personal shell as a live VT/ANSI stream.
    /// Distinguish explicit `.unsupported` (older builds that lack VT mirroring)
    /// from transient `.failed` errors so callers do not permanently degrade.
    func attachShell(
        cols: Int,
        rows: Int,
        onFrame: @escaping (TerminalFramePayload) -> Void
    ) async -> TerminalAttachOutcome {
        guard toolHostReady, let client = toolClient() else {
            return .failed("主机未连接")
        }
        shellFrameHandler = onFrame
        do {
            return .attached(try await client.shellAttach(cols: cols, rows: rows))
        } catch {
            shellFrameHandler = nil
            if let clientError = error as? JijmClientError, clientError.code == "unsupported" {
                return .unsupported
            }
            return .failed(errorText(error))
        }
    }

    func sendShellRaw(_ data: Data) async {
        guard !data.isEmpty, toolHostReady, let client = toolClient() else { return }
        try? await client.shellRaw(data: data)
    }

    func resizeShell(cols: Int, rows: Int) async {
        guard cols > 0, rows > 0, toolHostReady, let client = toolClient() else { return }
        try? await client.shellResize(cols: cols, rows: rows)
    }

    func detachShell() async {
        shellFrameHandler = nil
        try? await toolClient()?.shellDetach()
    }

    func startShell() async {
        let hostID = effectiveToolHostID
        guard isHostReady(hostID), let client = hostClient(hostID) else {
            setNotice("未连接 Mac，无法启动 Shell")
            return
        }
        do {
            applyShellStatus(try await client.shellStart(), from: hostID)
        } catch {
            setNotice(errorText(error))
        }
    }

    func restartShell() async {
        let hostID = effectiveToolHostID
        guard isHostReady(hostID), let client = hostClient(hostID) else {
            setNotice("未连接 Mac，无法重启 Shell")
            return
        }
        do {
            applyShellStatus(try await client.shellRestart(), from: hostID)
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
        guard toolHostReady, let client = toolClient() else {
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
        guard toolHostReady, let client = toolClient() else {
            setNotice("未连接 Mac，无法发送按键")
            return
        }
        do {
            try await client.shellKeys(keys: keys)
        } catch {
            setNotice(errorText(error))
        }
    }

    private func applyShell(_ payload: ShellTextPayload, from hostID: String? = nil) {
        let key = toolStateKey(for: hostID)
        var state = shellHostStates[key] ?? ShellHostState()
        // The desktop caps the screen tail at 64 KiB; keep the same bound if
        // a malformed frame ever carries more.
        state.text = String(payload.text.suffix(Self.shellTextLimit))
        state.status = payload.statusPayload
        shellHostStates[key] = state
    }

    private func applyShellStatus(_ status: ShellStatusPayload, from hostID: String? = nil) {
        let key = toolStateKey(for: hostID)
        var state = shellHostStates[key] ?? ShellHostState()
        state.status = status
        shellHostStates[key] = state
    }

    static let shellTextLimit = 64 * 1024


    func dismissNotice() {
        notice = nil
        noticeRetryAction = nil
    }

    /// Runs the failed action again after a transient error. The notice is
    /// cleared first so the retry's own outcome decides what is shown next.
    func retryNotice() async {
        guard let action = noticeRetryAction else { return }
        dismissNotice()
        await action()
    }

    private func setNotice(_ text: String, retry: (() async -> Void)? = nil) {
        notice = text
        noticeRetryAction = retry
    }

    /// A notice for a failed request, with retry attached only when another
    /// attempt could clear it. A refusal such as an unknown chat would just
    /// repeat itself, so it stays a plain error.
    private func setNotice(for error: Error, retry: (() async -> Void)? = nil) {
        let transient = (error as? JijmClientError)?.isTransient ?? false
        setNotice(errorText(error), retry: transient ? retry : nil)
    }

    private func recordRecentOperation(text: String, detail: String, projectID: String) {
        recentOperations.insert(
            RecentOperation(
                id: UUID().uuidString,
                projectID: projectID,
                text: text,
                detail: detail,
                date: now()
            ),
            at: 0
        )
        if recentOperations.count > 8 {
            recentOperations.removeLast(recentOperations.count - 8)
        }
    }

    private func errorText(_ error: Error) -> String {
        if let error = error as? JijmClientError {
            if let transport = error.transportMessage { return transport }
            switch error.code {
            case "busy": return "上一条消息还在处理"
            case "unknown_chat": return "找不到这个对话"
            case "bad_request": return error.message ?? "名字不可用"
            case "stale": return "审批已失效"
            case "unsupported": return "此操作不受支持"
            case "chat_refused": return "电脑上这条对话还在忙，先处理完再试"
            case "unknown_run": return "找不到这次运行"
            case "unknown_project": return "这个项目还没有 bot"
            case "permission": return error.message ?? "缺少 Mac 权限"
            default: return error.message ?? "操作失败，请稍后重试"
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
        var seen: Set<String> = []
        var built: [ChatFilter] = [.bots]
        for chat in chats where !botChatIDs.contains(chat.id) {
            let key = chat.projectID.isEmpty ? chat.project : chat.projectID
            guard seen.insert(key).inserted else { continue }
            let label = chat.project.isEmpty ? key : chat.project
            built.append(ChatFilter(
                id: key.isEmpty ? "local" : "project.\(key)",
                label: label.isEmpty ? "其他" : label,
                project: key
            ))
        }
        filters = built
    }

    private func timeText(for date: Date) -> String {
        let formatters = timeFormattersForCurrentCalendar()
        let formatter = calendar.isDate(date, inSameDayAs: now())
            ? formatters.time
            : formatters.day
        return formatter.string(from: date)
    }

    private func timeFormattersForCurrentCalendar() -> (
        identifier: Calendar.Identifier,
        timeZone: TimeZone,
        time: DateFormatter,
        day: DateFormatter
    ) {
        if let cached = timeFormatters,
           cached.identifier == calendar.identifier,
           cached.timeZone == calendar.timeZone {
            return cached
        }
        func make(_ format: String) -> DateFormatter {
            let formatter = DateFormatter()
            formatter.calendar = calendar
            formatter.timeZone = calendar.timeZone
            formatter.locale = Locale(identifier: "en_US_POSIX")
            formatter.dateFormat = format
            return formatter
        }
        let made = (
            identifier: calendar.identifier,
            timeZone: calendar.timeZone,
            time: make("HH:mm"),
            day: make("MM-dd")
        )
        timeFormatters = made
        return made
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

    // MARK: - Chat Terminals

    func projectHostID(for projectID: String) -> String {
        if let hostID = docs?.workspaceSnapshot().projects[projectID]?.hostId, !hostID.isEmpty {
            return hostID
        }
        if let chat = chats.first(where: { $0.projectID == projectID && !$0.hostID.isEmpty }) {
            return chat.hostID
        }
        return ""
    }

    /// True when the id names a standalone bot's storage home rather than a
    /// work directory.
    func isBotHome(_ projectID: String) -> Bool {
        botHomes.contains { $0.id == projectID }
    }

    func chatHostID(for chatID: String) -> String {
        let resolved = resolvedChatID(for: chatID)
        if let chat = chats.first(where: { $0.id == resolved }), !chat.hostID.isEmpty {
            return chat.hostID
        }
        if let chat = chats.first(where: { $0.id == resolved }), !chat.projectID.isEmpty {
            let pidHost = projectHostID(for: chat.projectID)
            if !pidHost.isEmpty { return pidHost }
        }
        return pool?.readyHostID() ?? pool?.lastUsedID ?? ""
    }

    func chatHostReady(for chatID: String) -> Bool {
        guard let pool else { return connection.isReady }
        let hostID = chatHostID(for: chatID)
        guard !hostID.isEmpty else { return false }
        return pool.state(for: hostID).isReady
    }

    func chatHostReadyEpoch(for chatID: String) -> Int {
        hostReadyEpoch[chatHostID(for: chatID)] ?? 0
    }

    private func resolvedChatHost(for chatID: String) -> (hostID: String, client: any JijmClientProtocol)? {
        let resolved = resolvedChatID(for: chatID)
        guard let pool else {
            guard let client else { return nil }
            return ("", client)
        }
        let hostID = chatHostID(for: resolved)
        if !hostID.isEmpty, let hostClient = pool.client(forHost: hostID) {
            return (hostID, hostClient)
        }
        if let hostClient = pool.client(forChat: resolved) {
            return (hostID, hostClient)
        }
        return nil
    }

    func chatTerminal(chatID: String, address: String) -> ChatTerminal? {
        let resolved = resolvedChatID(for: chatID)
        return chatTerminals[resolved]?.first(where: { $0.address == address })
    }

    func refreshChatTerminals(chatID: String) async {
        let resolved = resolvedChatID(for: chatID)
        guard !resolved.isEmpty, !Self.isLocalPendingChatID(resolved),
              let client = chatClient(resolved) else { return }
        do {
            let list = try await client.chatTerminalList(chatID: resolved)
            chatTerminals[resolved] = list
        } catch {
            // Keep cached list on transient error or older host.
        }
    }

    @discardableResult
    func createChatTerminal(chatID: String) async -> ChatTerminal? {
        let resolved = resolvedChatID(for: chatID)
        guard !resolved.isEmpty, let client = chatClient(resolved) else {
            notice = "主机离线，无法新建终端"
            return nil
        }
        let projectID = chats.first(where: { $0.id == resolved })?.projectID
        do {
            let created = try await client.chatTerminalCreate(chatID: resolved, projectID: projectID)
            var list = chatTerminals[resolved] ?? []
            list.removeAll { $0.address == created.address }
            list.append(created)
            chatTerminals[resolved] = list
            return created
        } catch {
            notice = "新建终端失败：\(error.localizedDescription)"
            return nil
        }
    }

    private func chatTerminalSessionTarget(
        chatID: String,
        runID: String
    ) -> (hostID: String, client: any JijmClientProtocol)? {
        let sessionKey = ChatTerminalSessionKey(chatID: chatID, runID: runID)
        if let boundHostID = attachedChatTerminalHost[sessionKey] {
            if let pool {
                if let hostClient = pool.client(forHost: boundHostID) {
                    return (boundHostID, hostClient)
                }
            } else if let client {
                return (boundHostID, client)
            }
        }
        return resolvedChatHost(for: chatID)
    }

    func attachChatTerminal(
        chatID: String,
        address: String,
        cols: Int,
        rows: Int,
        onFrame: @escaping (TerminalFramePayload) -> Void
    ) async -> TerminalAttachOutcome {
        let resolvedID = resolvedChatID(for: chatID)
        guard chatHostReady(for: resolvedID), let resolved = resolvedChatHost(for: resolvedID) else {
            return .failed("主机未连接")
        }
        let runID = "term:\(address)"
        let key = TerminalFrameKey(hostID: resolved.hostID, runID: runID)
        let sessionKey = ChatTerminalSessionKey(chatID: resolvedID, runID: runID)
        terminalFrameHandlers[key] = onFrame
        attachedChatTerminalHost[sessionKey] = resolved.hostID
        do {
            let payload = try await resolved.client.terminalAttach(runID: runID, cols: cols, rows: rows)
            return .attached(payload)
        } catch {
            terminalFrameHandlers.removeValue(forKey: key)
            if attachedChatTerminalHost[sessionKey] == resolved.hostID {
                attachedChatTerminalHost.removeValue(forKey: sessionKey)
            }
            if let clientError = error as? JijmClientError, clientError.code == "unsupported" {
                return .unsupported
            }
            return .failed(errorText(error))
        }
    }

    func sendChatTerminalRaw(chatID: String, address: String, data: Data) async {
        let resolvedID = resolvedChatID(for: chatID)
        let runID = "term:\(address)"
        guard !data.isEmpty, let target = chatTerminalSessionTarget(chatID: resolvedID, runID: runID) else {
            return
        }
        try? await target.client.terminalRaw(runID: runID, data: data)
    }

    func resizeChatTerminal(chatID: String, address: String, cols: Int, rows: Int) async {
        let resolvedID = resolvedChatID(for: chatID)
        let runID = "term:\(address)"
        guard cols > 0, rows > 0, let target = chatTerminalSessionTarget(chatID: resolvedID, runID: runID) else {
            return
        }
        try? await target.client.terminalResize(runID: runID, cols: cols, rows: rows)
    }

    func detachChatTerminal(chatID: String, address: String) async {
        let resolvedID = resolvedChatID(for: chatID)
        let runID = "term:\(address)"
        let sessionKey = ChatTerminalSessionKey(chatID: resolvedID, runID: runID)
        let target = chatTerminalSessionTarget(chatID: resolvedID, runID: runID)
        let boundHostID = attachedChatTerminalHost.removeValue(forKey: sessionKey) ?? target?.hostID ?? ""
        terminalFrameHandlers.removeValue(forKey: TerminalFrameKey(hostID: boundHostID, runID: runID))
        if let target {
            terminalFrameHandlers.removeValue(forKey: TerminalFrameKey(hostID: target.hostID, runID: runID))
            try? await target.client.terminalDetach(runID: runID)
        } else {
            try? await chatClient(resolvedID)?.terminalDetach(runID: runID)
        }
    }

    func closeChatTerminal(chatID: String, address: String) async {
        let resolved = resolvedChatID(for: chatID)
        await detachChatTerminal(chatID: resolved, address: address)
        chatTerminals[resolved]?.removeAll { $0.address == address }
        guard let client = chatClient(resolved) else { return }
        do {
            try await client.chatTerminalClose(chatID: resolved, address: address)
        } catch {
            notice = "关闭终端失败：\(error.localizedDescription)"
        }
    }

    func closeAllChatTerminals(chatID: String) async {
        let resolved = resolvedChatID(for: chatID)
        chatTerminals.removeValue(forKey: resolved)
        guard !resolved.isEmpty, let client = chatClient(resolved) else { return }
        try? await client.chatTerminalCloseAll(chatID: resolved)
    }
}

/// Result of attempting to attach to a live VT/ANSI stream (`shell.attach` or
/// `terminal.attach`). Distinguishes old hosts that lack VT mirroring from
/// transient connection or timeout failures.
enum TerminalAttachOutcome: Equatable, Sendable {
    case attached(TerminalAttachPayload)
    case unsupported
    case failed(String)
}

/// Project row from the `projects` push.
struct ProjectSummary: Identifiable, Hashable {
    let id: String
    var name: String?
    var machine: String?
    var path: String?
    /// The host this row came from; empty for the phone's own device.
    var hostID: String = ""
    /// The bot that owns this directory. Both empty means the project's own
    /// primary bot owns it.
    var ownerHomeID: String = ""
    var ownerBotID: String = ""
}
