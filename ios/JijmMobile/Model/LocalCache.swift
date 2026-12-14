import Foundation

/// One cached thread. Raw protocol payloads are kept (not projected
/// `ChatMessage`s) so a restored thread goes through the same mapping as a
/// live event and deltas can keep merging into it.
struct CachedThread: Codable, Equatable, Sendable {
    var items: [ChatItemPayload]
}

/// Everything the app can show before the network connects.
struct LocalCacheState: Codable, Equatable, Sendable {
    var chats: ChatsEventPayload?
    var projects: ProjectsEventPayload?
    var threads: [String: CachedThread]
    var chatVersions: [String: UInt64]
    var recentChatIDs: [String]
    var syncEpoch: String?
    var previews: [String: String]?
    /// Chats with locally queued user messages awaiting delivery. Persisted
    /// synchronously before offline append to cover the crash window before
    /// `chat-index.json` flushes.
    var pendingSendChatIDs: [String]?

    init(
        chats: ChatsEventPayload? = nil,
        projects: ProjectsEventPayload? = nil,
        threads: [String: CachedThread] = [:],
        chatVersions: [String: UInt64] = [:],
        recentChatIDs: [String] = [],
        syncEpoch: String? = nil,
        previews: [String: String]? = nil,
        pendingSendChatIDs: [String]? = nil
    ) {
        self.chats = chats
        self.projects = projects
        self.threads = threads
        self.chatVersions = chatVersions
        self.recentChatIDs = recentChatIDs
        self.syncEpoch = syncEpoch
        self.previews = previews
        self.pendingSendChatIDs = pendingSendChatIDs
    }
}

/// A single JSON file under Application Support. Loading is synchronous
/// because the model wants the cached list on screen during the first frame;
/// writes are debounced and run off the main actor, since streaming produces
/// updates many times per second.
final class LocalCache: @unchecked Sendable {
    /// Only the most recently opened threads are worth the disk.
    static let chatLimit = 5
    /// Streaming coalesces bursts into one write per half second.
    static let defaultDebounce: TimeInterval = 0.5

    let url: URL
    private let debounce: TimeInterval
    private let queue: DispatchQueue
    private let lock = NSLock()
    private var pending: DispatchWorkItem?
    private var pendingState: LocalCacheState?

    init(
        url: URL = LocalCache.defaultURL(),
        debounce: TimeInterval = LocalCache.defaultDebounce,
        queue: DispatchQueue = DispatchQueue(label: "dev.jijm.mobile.cache", qos: .utility)
    ) {
        self.url = url
        self.debounce = debounce
        self.queue = queue
    }

    /// Application Support/JijmMobile/cache.json.
    static func defaultURL() -> URL {
        let base = FileManager.default.urls(
            for: .applicationSupportDirectory,
            in: .userDomainMask
        ).first ?? FileManager.default.temporaryDirectory
        return base
            .appendingPathComponent("JijmMobile", isDirectory: true)
            .appendingPathComponent("cache.json", isDirectory: false)
    }

    /// Reads the single cache file. A missing or unreadable file is normal
    /// on first launch; the caller simply starts empty.
    func load() -> LocalCacheState? {
        try? FileManager.default.createDirectory(
            at: url.deletingLastPathComponent(),
            withIntermediateDirectories: true
        )
        guard let data = try? Data(contentsOf: url) else { return nil }
        return try? JSONDecoder().decode(LocalCacheState.self, from: data)
    }

    /// Replaces any pending write with this state and stores it after the
    /// debounce interval. Cancelling the previous item is what turns a
    /// streaming burst into one disk write.
    func scheduleSave(_ state: LocalCacheState) {
        lock.lock()
        pending?.cancel()
        pendingState = state
        let item = DispatchWorkItem { [weak self] in
            self?.writePending()
        }
        pending = item
        lock.unlock()
        queue.asyncAfter(deadline: .now() + debounce, execute: item)
    }

    /// Writes the newest scheduled state immediately and waits for any write
    /// already running. Used when the app leaves the foreground.
    func flush() {
        queue.sync { [weak self] in
            self?.writePending()
        }
    }

    private func writePending() {
        lock.lock()
        let state = pendingState
        pendingState = nil
        pending = nil
        lock.unlock()
        guard let state else { return }
        LocalCache.write(state, to: url)
    }

    private static func write(_ state: LocalCacheState, to url: URL) {
        do {
            try FileManager.default.createDirectory(
                at: url.deletingLastPathComponent(),
                withIntermediateDirectories: true
            )
            let data = try JSONEncoder().encode(state)
            try data.write(to: url, options: .atomic)
            EnergyMonitor.shared.recordDiskWrite(bytes: data.count)
        } catch {
            // The cache is an optimization; a failed write must not surface.
        }
    }
}
