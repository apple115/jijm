import Foundation

/// One chat projection write produced by a live event. The payload is kept
/// exactly as it arrived so the writer stays independent of the main-actor
/// projection.
struct ChatDocPersistJob: Sendable {
    let chatID: String
    let items: [ChatItemPayload]
    let version: UInt64?
    let createdMs: Int64
    /// A complete snapshot replaces the cached transcript; a delta or a
    /// truncated window merges into it.
    var replace: Bool = false
    var removedIDs: [String] = []
    /// Set on a truncated full snapshot so retired ephemeral stream rows
    /// (`as:…`) absent from the snapshot are dropped from the cache too.
    var dropStaleStreamRows: Bool = false
}

/// Serial, debounced writer for live chat projection updates. The event path
/// enqueues without touching SQLite; one utility queue applies the jobs in
/// arrival order.
final class ChatDocWritePipeline: @unchecked Sendable {
    /// Streaming commonly produces several deltas per 150 ms; they coalesce
    /// into one write without delaying the in-memory thread by more than a
    /// fraction of a second.
    static let defaultDebounce: TimeInterval = 0.15

    /// What a `flush` learned since the previous flush. Failed chats must not
    /// advertise a document version; successful ones may.
    struct FlushResult: Sendable {
        var failed: Set<String> = []
        var versions: [String: UInt64] = [:]
    }

    /// Returns the chat ids the batch could not store completely.
    typealias Writer = @Sendable ([ChatDocPersistJob]) -> Set<String>
    /// Called on the writer queue with the failed ids and the jobs tried.
    typealias ResultHandler = @Sendable (Set<String>, [ChatDocPersistJob]) -> Void
    /// Kept for callers that coalesce workspace writes; the SQLite projection
    /// writes workspace rows synchronously, so the flush is a no-op.
    typealias WorkspaceFlusher = @Sendable () -> Bool
    typealias WorkspaceFlushResultHandler = @Sendable (Bool) -> Void

    private let writer: Writer
    private let onResult: ResultHandler
    private let workspaceFlusher: WorkspaceFlusher?
    private let onWorkspaceFlushResult: WorkspaceFlushResultHandler?
    private let debounce: TimeInterval
    private let queue = DispatchQueue(
        label: "dev.jijm.mobile.projection-writes",
        qos: .utility
    )
    private let lock = NSLock()
    private var pending: [ChatDocPersistJob] = []
    private var workspaceFlushPending = false
    private var scheduled = false
    private var unflushedFailed: Set<String> = []
    private var unflushedVersions: [String: UInt64] = [:]

    init(
        debounce: TimeInterval = ChatDocWritePipeline.defaultDebounce,
        writer: @escaping Writer,
        onResult: @escaping ResultHandler,
        workspaceFlusher: WorkspaceFlusher? = nil,
        onWorkspaceFlushResult: WorkspaceFlushResultHandler? = nil
    ) {
        self.debounce = debounce
        self.writer = writer
        self.onResult = onResult
        self.workspaceFlusher = workspaceFlusher
        self.onWorkspaceFlushResult = onWorkspaceFlushResult
    }

    func enqueue(_ job: ChatDocPersistJob) {
        lock.lock()
        pending.append(job)
        let start = !scheduled
        scheduled = true
        lock.unlock()
        guard start else { return }
        queue.asyncAfter(deadline: .now() + debounce) { [weak self] in
            self?.drain()
        }
    }

    /// Coalesces buffered workspace writes into one background pass on the
    /// same serial `.utility` queue.
    func scheduleWorkspaceFlush() {
        lock.lock()
        workspaceFlushPending = true
        let start = !scheduled
        scheduled = true
        lock.unlock()
        guard start else { return }
        queue.asyncAfter(deadline: .now() + debounce) { [weak self] in
            self?.drain()
        }
    }

    /// Drains every queued job, waits for an in-flight drain, and returns the
    /// durability outcome accumulated since the previous flush.
    func flush() async -> FlushResult {
        await withCheckedContinuation { continuation in
            queue.async { [weak self] in
                guard let self else {
                    continuation.resume(returning: FlushResult())
                    return
                }
                self.drain()
                self.lock.lock()
                let result = FlushResult(
                    failed: self.unflushedFailed,
                    versions: self.unflushedVersions
                )
                self.unflushedFailed = []
                self.unflushedVersions = [:]
                self.lock.unlock()
                continuation.resume(returning: result)
            }
        }
    }

    private func drain() {
        lock.lock()
        scheduled = false
        let jobs = pending
        pending.removeAll()
        let flushWorkspace = workspaceFlushPending
        workspaceFlushPending = false
        lock.unlock()

        if !jobs.isEmpty {
            let failed = writer(jobs)
            EnergyMonitor.shared.recordDiskWrite(bytes: 0)

            lock.lock()
            unflushedFailed.formUnion(failed)
            for job in jobs where failed.contains(job.chatID) == false {
                guard let version = job.version else { continue }
                unflushedVersions[job.chatID] = max(
                    unflushedVersions[job.chatID] ?? 0,
                    version
                )
            }
            lock.unlock()

            onResult(failed, jobs)
        }

        if flushWorkspace, let workspaceFlusher {
            let ok = workspaceFlusher()
            onWorkspaceFlushResult?(ok)
        }
    }
}

/// Projection-side half of the write pipeline. It only touches `LocalDocs`
/// (thread-safe) and payload values, so it can run off the main actor.
enum ChatDocPersister {
    /// Persists a coalesced batch. A failed chat is reported so the caller
    /// does not advertise a version whose rows may be missing.
    static func write(
        _ jobs: [ChatDocPersistJob],
        docs: LocalDocs
    ) -> Set<String> {
        var failed: Set<String> = []
        do {
            try docs.withBatchedWrites {
                for job in jobs {
                    do {
                        if job.replace {
                            try docs.replaceChatItems(
                                chatID: job.chatID,
                                items: job.items,
                                createdMs: job.createdMs
                            )
                        } else {
                            try docs.mergeChatItems(
                                chatID: job.chatID,
                                items: job.items,
                                removed: job.removedIDs,
                                dropStaleStreamRows: job.dropStaleStreamRows,
                                createdMs: job.createdMs
                            )
                        }
                    } catch {
                        failed.insert(job.chatID)
                    }
                }
            }
        } catch {
            // A failed flush means none of the batch's rows are durable.
            failed.formUnion(jobs.map(\.chatID))
        }
        return failed
    }
}
