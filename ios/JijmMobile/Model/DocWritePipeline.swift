import Foundation

/// One chat-document write produced by a live event. The payload is kept
/// exactly as it arrived so the document writer stays independent of the
/// main-actor projection.
struct ChatDocPersistJob: Sendable {
    let chatID: String
    let items: [ChatItemPayload]
    let version: UInt64?
    let createdMs: Int64
}

/// Serial, debounced writer for live chat-document updates. The event path
/// enqueues without touching disk; one utility queue applies the jobs in
/// order, and every drain is one document batch (one append per file, one
/// fsync). `flush` drains the queue before returning so a background
/// transition can wait for durability.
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
    /// Flushes buffered workspace ops off the main actor; returns true on success.
    typealias WorkspaceFlusher = @Sendable () -> Bool
    /// Reports whether the background workspace flush succeeded.
    typealias WorkspaceFlushResultHandler = @Sendable (Bool) -> Void

    private let writer: Writer
    private let onResult: ResultHandler
    private let workspaceFlusher: WorkspaceFlusher?
    private let onWorkspaceFlushResult: WorkspaceFlushResultHandler?
    private let debounce: TimeInterval
    private let queue = DispatchQueue(
        label: "dev.jijm.mobile.doc-writes",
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

    /// Coalesces buffered workspace writes (`applyChats` / `applyProjects`) into
    /// one background append + fsync on the same serial `.utility` queue.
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

/// Document-side half of the write pipeline. It only touches `LocalDocs`
/// (thread-safe) and payload values, so it can run off the main actor.
enum ChatDocPersister {
    /// Persists a coalesced batch. One `withBatchedWrites` means the store
    /// appends each touched op log once, no matter how many rows changed.
    static func write(
        _ jobs: [ChatDocPersistJob],
        docs: LocalDocs
    ) -> Set<String> {
        var failed: Set<String> = []
        do {
            try docs.withBatchedWrites {
                for job in jobs {
                    if !persist(job, docs: docs) {
                        failed.insert(job.chatID)
                    }
                }
            }
        } catch {
            // A batch-level failure (disk full, document closed) means none
            // of the chat ids can claim this version was stored.
            failed.formUnion(jobs.map(\.chatID))
        }
        return failed
    }

    /// Writes the upserted rows into the chat document. New rows append;
    /// existing rows update their text and only changed LWW fields, so a full
    /// snapshot does not grow the op log with duplicate values.
    private static func persist(
        _ job: ChatDocPersistJob,
        docs: LocalDocs
    ) -> Bool {
        let author = itemAuthor(chatID: job.chatID, docs: docs)
        var stored = true
        for item in job.items {
            let fields = fields(from: item)
            do {
                if let storedAuthor = try docs.chatItemAuthor(
                    job.chatID, itemID: item.id
                ) {
                    // A row this phone queued keeps its chunk stream; a row
                    // another device authored stores text in the LWW override
                    // so its chunk never materializes twice beside the peer's.
                    let peerAuthored = storedAuthor != docs.deviceID
                    if let text = item.text {
                        try docs.setChatItemText(
                            job.chatID,
                            itemID: item.id,
                            text: text,
                            asOverride: peerAuthored
                        )
                    }
                    if !fields.isEmpty {
                        try docs.setChatItemFields(
                            job.chatID, itemID: item.id, fields: fields
                        )
                    }
                } else {
                    // Rows arrive from the host's live projection; only rows
                    // this phone appended itself write a local text chunk.
                    try docs.appendChatItem(
                        job.chatID,
                        id: item.id,
                        kind: item.kind,
                        author: author,
                        createdMs: job.createdMs,
                        text: item.text,
                        fields: fields,
                        textAsOverride: true
                    )
                }
                if let state = item.execState {
                    let current = try docs.chatItemExec(
                        job.chatID, itemID: item.id
                    )
                    if current?.state != state
                        || current?.attempt != item.execAttempt
                        || current?.error != item.execError {
                        try docs.setChatItemExec(
                            job.chatID,
                            itemID: item.id,
                            state: state,
                            hostID: author,
                            attempt: item.execAttempt,
                            error: item.execError
                        )
                    }
                }
            } catch {
                // The document is the offline copy; a failed row must not
                // break the rest of the batch. The caller reports the chat.
                stored = false
            }
        }
        return stored
    }

    /// The chat row's host, or "host" when the row only carries this phone's
    /// placeholder id (a phone-created row defaults to the device id).
    static func itemAuthor(chatID: String, docs: LocalDocs) -> String {
        let hostID = docs.workspaceSnapshot().chats[chatID]?.hostId ?? ""
        if !hostID.isEmpty, hostID != docs.deviceID {
            return hostID
        }
        return "host"
    }

    /// Wire payload fields stored as LWW item fields, so a relaunch can
    /// rebuild the row without the desktop.
    static func fields(from item: ChatItemPayload) -> [String: JSONValue] {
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
}
