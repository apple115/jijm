import Foundation

extension Notification.Name {
    /// Posted after a sync session stored attachment bytes, so an open chat
    /// can show them without waiting for a reconnect. `userInfo["hostID"]`
    /// names the host whose chats may have changed.
    static let jijmSyncSessionFetchedBlobs =
        Notification.Name("jijm.sync.sessionFetchedBlobs")
    /// Posted after a sync session applied a workspace snapshot or ops, so
    /// an already-running app re-projects rows that were deleted remotely.
    /// `userInfo["workspaceID"]` names the workspace that changed.
    static let jijmSyncSessionAppliedWorkspace =
        Notification.Name("jijm.sync.sessionAppliedWorkspace")
    /// Posted after a sync session finished pushing local documents,
    /// including queued messages restored by workspace adoption. The app model
    /// flushes queued `chat.send` calls on this signal: the host can only
    /// execute a send whose document row has already arrived.
    /// `userInfo["workspaceID"]` and `userInfo["hostID"]` name the exchange.
    static let jijmSyncSessionCompleted =
        Notification.Name("jijm.sync.sessionCompleted")
}

/// One sequential sync session with the paired host (spec 8.3). A session
/// starts with hello, follows the host's plan document by document, and
/// finishes when every document has been pulled, merged and acknowledged.
/// Sessions are serialized: a second trigger while one runs only requests one
/// follow-up pass. Transport failures are non-fatal and are retried on the
/// next ready state.
actor SyncSession {
    private let transport: any SyncClient
    private let docs: LocalDocs
    /// The workspace carried by the pairing link. Empty means an old link;
    /// sync stays off rather than guessing.
    private let workspaceID: String
    /// The paired host's stable id. When set, hello and outbound offers are
    /// scoped to this host's chats; nil keeps the legacy unscoped exchange.
    private let hostID: String?
    private let onNotice: @Sendable (SyncNotice) -> Void

    private var running = false
    private var rerunRequested = false
    private var reassembler = SyncChunkReassembler()
    /// Host vectors learned during this session, keyed by document. Used to
    /// push restored adoption items before the connection goes idle.
    private var hostVVByDoc: [String: VV] = [:]
    /// Settled host vectors from the last completed full session, read by
    /// `SyncCoordinator` to enable incremental pushes while connected.
    private(set) var completedHostVVs: [String: VV]?
    /// Documents this session may offer to the paired host. Nil keeps the
    /// legacy unscoped exchange. Pulls and imports stay unfiltered: a host's
    /// first snapshot may arrive before the workspace row names it.
    private var outboundDocIDs: Set<String>?
    /// Whether the workspace document changed during this session, so the
    /// app re-projects after the exchange.
    private var workspaceApplied = false
    /// Attachment transfers already running in this session, so two chats
    /// that reference the same bytes share one transfer.
    private var fetchingBlobIDs: Set<String> = []
    private var uploadingBlobIDs: Set<String> = []

    init(
        transport: any SyncClient,
        docs: LocalDocs,
        workspaceID: String,
        hostID: String? = nil,
        onNotice: @escaping @Sendable (SyncNotice) -> Void = { _ in }
    ) {
        self.transport = transport
        self.docs = docs
        self.workspaceID = workspaceID
        self.hostID = hostID
        self.onNotice = onNotice
    }

    func run() async {
        if running {
            rerunRequested = true
            return
        }
        running = true
        defer { running = false }
        repeat {
            rerunRequested = false
            await performSession()
        } while rerunRequested
    }

    /// Fast-path incremental push for documents modified locally while the
    /// connection is already ready. Returns the updated host VVs on success,
    /// or `nil` when a full `SyncSession` handshake is required (e.g. missing
    /// `hostVV`, unadopted workspace, or transport failure).
    func pushDirtyDocuments(
        _ docIDs: Set<String>,
        knownHostVVs: [String: VV]
    ) async -> [String: VV]? {
        guard !workspaceID.isEmpty,
              !docIDs.isEmpty,
              docs.workspaceID == workspaceID else {
            return nil
        }
        defer { _ = docs.flushChatIndex() }

        reassembler = SyncChunkReassembler()
        uploadingBlobIDs = []
        do {
            if let hostID, !hostID.isEmpty {
                outboundDocIDs = Set(try docs.syncDocumentIDs(forHost: hostID))
            } else {
                outboundDocIDs = nil
            }
            let ordered = docIDs.sorted { left, right in
                let leftFirst = left == LocalDocs.syncWorkspaceDocID
                let rightFirst = right == LocalDocs.syncWorkspaceDocID
                if leftFirst != rightFirst { return leftFirst }
                return left < right
            }
            var updated = knownHostVVs
            var pushedAny = false
            for docID in ordered {
                guard isOutboundInScope(docID) else { continue }
                guard let hostVV = updated[docID] else {
                    return nil
                }
                if let chatID = LocalDocs.syncChatID(docID),
                   let blobClient = transport as? any BlobClient {
                    await uploadQueuedBlobs(chatIDs: [chatID], client: blobClient)
                }
                if let ackVV = try await pushLocalOps(docID: docID, hostVV: hostVV) {
                    updated[docID] = ackVV
                }
                pushedAny = true
            }
            if pushedAny {
                NotificationCenter.default.post(
                    name: .jijmSyncSessionCompleted,
                    object: nil,
                    userInfo: [
                        "workspaceID": workspaceID,
                        "hostID": hostID ?? "",
                    ]
                )
            }
            return updated
        } catch let error as JijmClientError {
            handle(error)
            return nil
        } catch {
            ConnectionLog.shared.error(
                "incremental sync push error=\(String(describing: error))"
            )
            return nil
        }
    }

    // MARK: - Session

    private func performSession() async {
        guard !workspaceID.isEmpty else {
            onNotice(SyncNotice("此配对链接来自旧版本，请重新生成配对链接后同步"))
            ConnectionLog.shared.info("sync skipped: pairing has no workspace id")
            return
        }
        // Persist any index entries built during hello or updated by exchange,
        // even when a later step throws (e.g., transport disconnect mid-sync).
        defer { _ = docs.flushChatIndex() }

        // A fresh session restarts from version vectors; a half-received
        // chunk transfer from an older connection is never resumed.
        reassembler = SyncChunkReassembler()
        hostVVByDoc = [:]
        outboundDocIDs = nil
        workspaceApplied = false
        fetchingBlobIDs = []
        uploadingBlobIDs = []

        let adopting = docs.workspaceID != workspaceID
        do {
            // Adoption announces no local documents: the host must plan a
            // complete snapshot instead of trusting a vector from another
            // workspace.
            let helloDocs = adopting ? [:] : try localHelloDocs()
            let hello = SyncHello(
                schema: 1,
                workspaceId: workspaceID,
                deviceId: docs.deviceID,
                docs: helloDocs
            )
            let plan = try plan(from: try await send([
                try SyncMessage.make(SyncMessageType.hello, hello)
            ]))

            var skipped = Set<String>()
            if adopting {
                try await adopt(plan: plan)
                if let workspacePlan = plan.docs.first(where: { $0.doc == LocalDocs.syncWorkspaceDocID }) {
                    hostVVByDoc[LocalDocs.syncWorkspaceDocID] = workspacePlan.vv
                }
                skipped.insert(LocalDocs.syncWorkspaceDocID)
            }

            // Adoption just replaced the workspace rows, so the host's scope
            // is read only after it landed.
            if let hostID = hostID, !hostID.isEmpty {
                outboundDocIDs = Set(try docs.syncDocumentIDs(forHost: hostID))
            }

            try await exchange(plan: plan, skipping: skipped)
            if workspaceApplied {
                NotificationCenter.default.post(
                    name: .jijmSyncSessionAppliedWorkspace,
                    object: nil,
                    userInfo: ["workspaceID": workspaceID]
                )
            }

            if docs.hasPendingAdoption {
                let restored = try docs.restorePendingAdoption()
                if restored > 0 {
                    onNotice(SyncNotice(
                        "已恢复 \(restored) 条等待 host 的离线消息",
                        isError: false
                    ))
                    // Deliver the restored rows now instead of waiting for
                    // another reconnect. The vectors were learned while the
                    // plan was exchanged above.
                    for planDoc in plan.docs
                    where planDoc.doc != LocalDocs.syncWorkspaceDocID
                        && isOutboundInScope(planDoc.doc) {
                        try await pushLocalOps(
                            docID: planDoc.doc,
                            hostVV: hostVVByDoc[planDoc.doc] ?? planDoc.vv
                        )
                    }
                }
            }
            await transferBlobs()
            completedHostVVs = hostVVByDoc
            ConnectionLog.shared.info(
                "sync session complete workspace=\(workspaceID) docs=\(plan.docs.count) adopted=\(adopting)"
            )
            NotificationCenter.default.post(
                name: .jijmSyncSessionCompleted,
                object: nil,
                userInfo: [
                    "workspaceID": workspaceID,
                    "hostID": hostID ?? "",
                ]
            )
        } catch let error as JijmClientError {
            handle(error)
        } catch LocalDocsError.adoptionRefused(let message) {
            onNotice(SyncNotice(message))
            ConnectionLog.shared.error("sync adoption refused: \(message)")
        } catch {
            ConnectionLog.shared.error(
                "sync session error=\(String(describing: error))"
            )
        }
    }

    private func handle(_ error: JijmClientError) {
        switch error.code {
        case "workspace_mismatch":
            onNotice(SyncNotice("工作区不匹配，请重新生成配对链接"))
            ConnectionLog.shared.error("sync workspace mismatch")
        case "not_connected", "disconnected", "timeout", "connect_failed",
             "unknown_method", "unsupported", "method_not_found":
            // Offline or an older desktop without the sync method: the local
            // documents stay authoritative and the next ready state retries.
            ConnectionLog.shared.info(
                "sync deferred code=\(error.code) error=\(error.message ?? "")"
            )
        default:
            ConnectionLog.shared.error(
                "sync failed code=\(error.code) error=\(error.message ?? "")"
            )
        }
    }

    // MARK: - Workspace adoption (spec 7.2)

    /// The phone joined a link whose workspace differs from its local store.
    /// Fetch the host's workspace image first, decide whether every queued
    /// message can be preserved, and only then reset. The workspace snapshot
    /// is imported immediately so the subsequent chat pulls have their rows.
    private func adopt(plan: SyncPlan) async throws {
        guard plan.docs.contains(where: { $0.doc == LocalDocs.syncWorkspaceDocID }) else {
            throw SyncProtocolError.missingDocument(LocalDocs.syncWorkspaceDocID)
        }
        let pull = SyncPull(doc: LocalDocs.syncWorkspaceDocID, vv: [:], maxBytes: nil)
        let replies = try await send([
            try SyncMessage.make(SyncMessageType.pull, pull)
        ])
        guard let snapshot = replies.first(where: { $0.type == SyncMessageType.snapshot }) else {
            throw SyncProtocolError.malformed("adoption pull did not return a snapshot")
        }
        let decoded = try snapshot.decodePayload(SyncSnapshot.self)
        try validateSnapshot(decoded)
        guard decoded.doc == LocalDocs.syncWorkspaceDocID else {
            throw SyncProtocolError.malformed("adoption snapshot names \(decoded.doc)")
        }
        let data = try decoded.data.jsonData()
        let hostWorkspace = try SyncCoding.decoder().decode(
            WorkspaceDoc.self, from: data
        )
        guard hostWorkspace.workspaceId == workspaceID else {
            throw JijmClientError(
                code: "workspace_mismatch",
                message: "host workspace is \(hostWorkspace.workspaceId)"
            )
        }

        let preserved = try docs.beginWorkspaceAdoption(
            targetWorkspaceID: workspaceID,
            hostWorkspace: hostWorkspace
        )
        try docs.syncImportSnapshot(docID: LocalDocs.syncWorkspaceDocID, data: data)
        workspaceApplied = true
        ConnectionLog.shared.info(
            "sync adopted workspace=\(workspaceID) preserved_items=\(preserved)"
        )
    }

    // MARK: - Document exchange

    private func exchange(plan: SyncPlan, skipping: Set<String>) async throws {
        // The workspace carries the chat rows a chat snapshot import needs,
        // so it must land first regardless of the order the host planned in.
        let ordered = plan.docs.sorted { left, right in
            let leftFirst = left.doc == LocalDocs.syncWorkspaceDocID
            let rightFirst = right.doc == LocalDocs.syncWorkspaceDocID
            if leftFirst != rightFirst { return leftFirst }
            return left.doc < right.doc
        }
        for planDoc in ordered where !skipping.contains(planDoc.doc) {
            try await exchangeDocument(planDoc)
        }
    }

    private func exchangeDocument(_ planDoc: SyncPlanDoc) async throws {
        let docID = planDoc.doc
        let outbound = isOutboundInScope(docID)

        // The host has nothing for this document: push our complete state.
        guard !planDoc.vv.isEmpty else {
            if outbound, let ackVV = try await pushSnapshotIfPresent(docID: docID) {
                hostVVByDoc[docID] = ackVV
            }
            return
        }

        var hostVV = planDoc.vv
        for _ in 0..<3 {
            let localVV = (try docs.syncVV(docID: docID)) ?? [:]
            let replies = try await send([
                try SyncMessage.make(
                    SyncMessageType.pull,
                    SyncPull(doc: docID, vv: localVV, maxBytes: nil)
                )
            ])
            let result = try await applyPullReplies(
                replies, docID: docID, hostVV: hostVV
            )
            hostVV = result.hostVV
            switch result.outcome {
            case .applied:
                if outbound,
                   let ackVV = try await pushLocalOps(docID: docID, hostVV: hostVV) {
                    hostVV = ackVV
                }
                hostVVByDoc[docID] = hostVV
                return
            case .rejected:
                // Another host's chat is pulled for convergence but never
                // pushed here: its own host owns the write.
                guard outbound else {
                    hostVVByDoc[docID] = hostVV
                    return
                }
                // The host's snapshot does not cover local writes. Push what
                // the host lacks, then pull a snapshot that now covers both.
                if let ackVV = try await pushLocalOps(docID: docID, hostVV: hostVV) {
                    hostVV = ackVV
                }
                hostVVByDoc[docID] = hostVV
                continue
            case .gone:
                hostVVByDoc[docID] = hostVV
                return
            }
        }
        ConnectionLog.shared.error(
            "sync snapshot handshake did not settle doc=\(docID)"
        )
    }

    /// Whether this document may be offered to the paired host. The
    /// workspace always may; a chat only when its row names that host.
    private func isOutboundInScope(_ docID: String) -> Bool {
        guard let outboundDocIDs else { return true }
        return outboundDocIDs.contains(docID)
    }

    private enum PullOutcome {
        case applied
        case rejected
        case gone
    }

    private func applyPullReplies(
        _ replies: [SyncMessage],
        docID: String,
        hostVV initialHostVV: VV
    ) async throws -> (outcome: PullOutcome, hostVV: VV) {
        var hostVV = initialHostVV
        var outcome: PullOutcome = .gone
        var sawPayload = false
        for message in replies {
            switch message.type {
            case SyncMessageType.ops:
                let ops = try message.decodePayload(SyncOps.self)
                guard ops.doc == docID else { continue }
                sawPayload = true
                try docs.syncApply(docID: docID, ops: ops.ops)
                if docID == LocalDocs.syncWorkspaceDocID, !ops.ops.isEmpty {
                    workspaceApplied = true
                }
                outcome = .applied
            case SyncMessageType.snapshot:
                let snapshot = try message.decodePayload(SyncSnapshot.self)
                guard snapshot.doc == docID else { continue }
                sawPayload = true
                try validateSnapshot(snapshot)
                let current = (try docs.syncVV(docID: docID)) ?? [:]
                guard snapshot.vv.covers(current) else {
                    outcome = .rejected
                    continue
                }
                do {
                    try docs.syncImportSnapshot(
                        docID: docID,
                        data: try snapshot.data.jsonData()
                    )
                    hostVV = snapshot.vv
                    outcome = .applied
                    if docID == LocalDocs.syncWorkspaceDocID {
                        workspaceApplied = true
                    }
                } catch LocalDocsError.snapshotStale {
                    // A local write landed between the coverage check and the
                    // import. The store is untouched; treat it as a rejection.
                    outcome = .rejected
                }
            case SyncMessageType.ack:
                let ack = try message.decodePayload(SyncAck.self)
                guard ack.doc == docID else { continue }
                sawPayload = true
                let hasDocument = (try docs.syncVV(docID: docID)) != nil
                if ack.vv.isEmpty && !hasDocument {
                    outcome = .gone
                } else {
                    hostVV = ack.vv
                    outcome = .applied
                }
            default:
                continue
            }
        }
        if !sawPayload {
            throw SyncProtocolError.malformed(
                "pull for \(docID) returned no sync payload"
            )
        }
        return (outcome, hostVV)
    }

    /// Pushes the ops the host lacks. Returns the host's acknowledged vector
    /// when it sent one. When the local log can no longer prove continuity,
    /// the complete local snapshot is the only delta available.
    @discardableResult
    private func pushLocalOps(docID: String, hostVV: VV) async throws -> VV? {
        guard let localVV = try docs.syncVV(docID: docID) else { return nil }
        let (ops, complete) = try docs.syncOpsSince(docID: docID, vv: hostVV)
        if !complete {
            let snapshot = try docs.syncSnapshot(docID: docID)
            let replies = try await send([
                try SyncMessage.make(
                    SyncMessageType.snapshot,
                    SyncSnapshot(
                        doc: docID,
                        vv: snapshot.vv,
                        data: try JSONValue(jsonData: snapshot.data),
                        senderComplete: false
                    )
                )
            ])
            let acknowledgedVV = ackVV(in: replies, docID: docID)
            ConnectionLog.shared.info(
                "sync upload doc=\(docID) kind=snapshot acknowledged=\(acknowledgedVV != nil)"
            )
            return acknowledgedVV ?? localVV
        }
        guard !ops.isEmpty else {
            // Nothing local the host lacks; acknowledge the converged vector.
            _ = try await send([
                try SyncMessage.make(
                    SyncMessageType.ack,
                    SyncAck(doc: docID, vv: localVV)
                )
            ])
            return localVV
        }
        let replies = try await send([
            try SyncMessage.make(
                SyncMessageType.push,
                SyncPush(doc: docID, ops: ops)
            )
        ])
        let acknowledgedVV = ackVV(in: replies, docID: docID)
        ConnectionLog.shared.info(
            "sync upload doc=\(docID) kind=ops count=\(ops.count) acknowledged=\(acknowledgedVV != nil)"
        )
        return acknowledgedVV ?? hostVV
    }

    /// Returns the vector the host acknowledged, when it sent one.
    private func pushSnapshotIfPresent(docID: String) async throws -> VV? {
        guard let snapshot = try? docs.syncSnapshot(docID: docID) else {
            return nil
        }
        // An empty document carries no state; there is nothing to send and
        // the host will ask again if it ever needs it.
        guard !snapshot.vv.isEmpty else { return nil }
        let senderComplete = (try? docs.syncOpsSince(
            docID: docID, vv: [:]
        ))?.complete ?? false
        let replies = try await send([
            try SyncMessage.make(
                SyncMessageType.snapshot,
                SyncSnapshot(
                    doc: docID,
                    vv: snapshot.vv,
                    data: try JSONValue(jsonData: snapshot.data),
                    senderComplete: senderComplete
                )
            )
        ])
        return ackVV(in: replies, docID: docID) ?? snapshot.vv
    }

    // MARK: - Attachments (spec 8.2/8.4)

    /// One blob.check request carries at most this many ids, mirroring the
    /// host's cap; a chat with more attachments is checked in batches.
    private static let blobCheckBatchSize = 256

    /// Attachments follow the document session. After the host and phone
    /// documents converge, fetch bytes this host's chats reference and push
    /// bytes a not-yet-executed local row needs. Every failure is logged and
    /// left to the next ready state: attachments never fail a sync session.
    private func transferBlobs() async {
        guard let client = transport as? any BlobClient,
              let identifying = transport as? any SyncHostIdentifying else {
            return
        }
        guard let hostKey = await identifying.syncHostKey(), !hostKey.isEmpty else {
            return
        }
        let fetched = await fetchMissingBlobs(hostKey: hostKey, client: client)
        await uploadQueuedBlobs(chatIDs: boundChatIDs(hostKey: hostKey), client: client)
        if fetched > 0 {
            NotificationCenter.default.post(
                name: .jijmSyncSessionFetchedBlobs,
                object: nil,
                userInfo: ["hostID": hostKey]
            )
        }
    }

    /// Live chat ids bound to one host: the workspace row names that host and
    /// the chat is not deleted. Other hosts' chats are never scanned.
    private func boundChatIDs(hostKey: String) -> [String] {
        let snapshot = docs.workspaceSnapshot()
        return snapshot.chats
            .filter { !$0.value.deleted && $0.value.hostId == hostKey }
            .map(\.key)
            .sorted()
    }

    /// Downloads every blob a bound chat references that this phone lacks.
    /// Returns how many bytes were stored, for the projection refresh signal.
    private func fetchMissingBlobs(
        hostKey: String,
        client: any BlobClient
    ) async -> Int {
        let ids = docs.indexedBlobIDs(forChatIDs: boundChatIDs(hostKey: hostKey))
        var fetched = 0
        for id in ids {
            if (try? docs.blobs.has(id)) == true { continue }
            if fetchingBlobIDs.contains(id) { continue }
            fetchingBlobIDs.insert(id)
            defer { fetchingBlobIDs.remove(id) }
            do {
                let data = try await client.blobGet(id: id)
                let stored = try docs.blobs.put(data)
                guard stored == id else {
                    ConnectionLog.shared.error(
                        "sync blob hash mismatch id=\(id) stored=\(stored)"
                    )
                    continue
                }
                fetched += 1
                ConnectionLog.shared.info(
                    "sync blob fetched id=\(id) bytes=\(data.count)"
                )
            } catch {
                ConnectionLog.shared.error(
                    "sync blob fetch failed id=\(id) error=\(String(describing: error))"
                )
            }
        }
        return fetched
    }

    /// Asks the host which of a queued local row's attachments it lacks and
    /// uploads them. This is the deterministic path for an image queued while
    /// the host was offline, even if `blob.wanted` was missed.
    private func uploadQueuedBlobs(
        chatIDs: [String],
        client: any BlobClient
    ) async {
        let ids = docs.indexedPendingBlobIDs(
            forChatIDs: chatIDs
        ).sorted()
        var index = 0
        while index < ids.count {
            let end = min(index + Self.blobCheckBatchSize, ids.count)
            let batch = Array(ids[index..<end])
            index = end
            let missing: [String]
            do {
                missing = try await client.blobCheck(ids: batch)
            } catch {
                ConnectionLog.shared.error(
                    "sync blob check failed ids=\(batch.count) error=\(String(describing: error))"
                )
                return
            }
            for id in missing {
                if uploadingBlobIDs.contains(id) { continue }
                uploadingBlobIDs.insert(id)
                defer { uploadingBlobIDs.remove(id) }
                do {
                    let bytes = try await BlobUpload.upload(
                        id: id, docs: docs, client: client
                    )
                    ConnectionLog.shared.info(
                        "sync blob uploaded id=\(id) bytes=\(bytes)"
                    )
                } catch {
                    ConnectionLog.shared.error(
                        "sync blob upload failed id=\(id) error=\(String(describing: error))"
                    )
                }
            }
        }
    }

    // MARK: - Helpers

    /// Checkpoint cadence when building a cold index during hello so progress
    /// survives a kill mid-scan.
    private static let indexCheckpointInterval = 16

    private func localHelloDocs() throws -> [String: VV] {
        var result: [String: VV] = [:]
        var newlyScanned = 0
        for docID in try docs.syncDocumentIDs(forHost: hostID) {
            if let (vv, scanned) = try? docs.syncVVReportingScan(docID: docID),
               let vv {
                result[docID] = vv
                if scanned {
                    newlyScanned += 1
                    if newlyScanned >= Self.indexCheckpointInterval {
                        _ = docs.flushChatIndex()
                        newlyScanned = 0
                    }
                }
            }
        }
        if newlyScanned > 0 {
            _ = docs.flushChatIndex()
        }
        return result
    }

    /// The protocol's hard chunk ceiling (spec 8.3): larger frames travel as
    /// sync.chunk pieces and are reassembled by the host.
    private static let maxChunkSize = 512 * 1024

    private func send(_ messages: [SyncMessage]) async throws -> [SyncMessage] {
        do {
            let outbound = try chunkOutbound(messages)
            let replies = try await transport.sync(messages: outbound)
            return try resolve(replies)
        } catch {
            let types = messages.map(\.type).joined(separator: ",")
            ConnectionLog.shared.error(
                "sync exchange failed types=\(types) code=\(ConnectionLog.errorCode(error))"
            )
            throw error
        }
    }

    /// Splits any message whose encoded form exceeds the chunk ceiling. One
    /// encoded message is carried whole across the chunk frames, exactly like
    /// Go's `Engine.respond`.
    private func chunkOutbound(_ messages: [SyncMessage]) throws -> [SyncMessage] {
        var out: [SyncMessage] = []
        for message in messages {
            let encoded = try SyncCoding.encoder().encode(message)
            guard encoded.count > Self.maxChunkSize else {
                out.append(message)
                continue
            }
            let transferID = UUID().uuidString
                .replacingOccurrences(of: "-", with: "")
                .lowercased()
            let bytes = [UInt8](encoded)
            var seq: UInt64 = 0
            var offset = 0
            while offset < bytes.count {
                let end = min(offset + Self.maxChunkSize, bytes.count)
                let chunk = SyncChunk(
                    transferId: transferID,
                    seq: seq,
                    final: end == bytes.count,
                    data: Data(bytes[offset..<end])
                )
                out.append(try SyncMessage.make(SyncMessageType.chunk, chunk))
                seq += 1
                offset = end
            }
        }
        return out
    }

    /// Dissolves sync.chunk frames into the message they carry. Chunks are
    /// only produced by the host for large snapshots and op batches.
    private func resolve(_ replies: [SyncMessage]) throws -> [SyncMessage] {
        var resolved: [SyncMessage] = []
        for message in replies {
            guard message.type == SyncMessageType.chunk else {
                resolved.append(message)
                continue
            }
            let chunk = try message.decodePayload(SyncChunk.self)
            guard let payload = try reassembler.add(chunk) else { continue }
            let inner = try SyncCoding.decoder().decode(
                SyncMessage.self, from: payload
            )
            resolved.append(inner)
        }
        return resolved
    }

    private func plan(from replies: [SyncMessage]) throws -> SyncPlan {
        guard let message = replies.first(where: { $0.type == SyncMessageType.plan }) else {
            throw SyncProtocolError.missingPlan
        }
        return try message.decodePayload(SyncPlan.self)
    }

    private func ackVV(in replies: [SyncMessage], docID: String) -> VV? {
        for message in replies where message.type == SyncMessageType.ack {
            guard let ack = try? message.decodePayload(SyncAck.self),
                  ack.doc == docID else { continue }
            return ack.vv
        }
        return nil
    }

    /// Mirrors the Go engine's snapshot envelope check: an embedded vector
    /// that disagrees with the envelope means the snapshot is partial or
    /// malformed and must never be applied.
    private func validateSnapshot(_ snapshot: SyncSnapshot) throws {
        struct Probe: Decodable {
            var vv: VV?
        }
        let data = try snapshot.data.jsonData()
        let probe = try JSONDecoder().decode(Probe.self, from: data)
        if let vv = probe.vv, vv != snapshot.vv {
            throw SyncProtocolError.malformed(
                "snapshot for \(snapshot.doc) carries vv \(vv), envelope says \(snapshot.vv)"
            )
        }
    }
}

/// Runs one session per ready state. A burst of ready events collapses into
/// at most one follow-up pass, and a fresh pairing is read every time so a
/// re-pair adopts the new workspace on the next connection.
actor SyncCoordinator {
    private let transport: any SyncClient
    private let docs: LocalDocs
    private let currentPairing: @Sendable () async -> JijmPairing?
    private let onNotice: @Sendable (SyncNotice) -> Void

    private var running = false
    private var queued = false
    private var needsFullSync = true
    private var dirtyDocIDs: Set<String> = []
    private var hostVVByDoc: [String: VV] = [:]
    /// A legacy link cannot gain a workspace id without re-pairing, and a
    /// re-pairing installs a fresh coordinator. Warn once per coordinator
    /// instead of covering the chat title on every reconnect.
    private var legacyPairingNoticed = false

    init(
        transport: any SyncClient,
        docs: LocalDocs,
        currentPairing: @escaping @Sendable () async -> JijmPairing?,
        onNotice: @escaping @Sendable (SyncNotice) -> Void
    ) {
        self.transport = transport
        self.docs = docs
        self.currentPairing = currentPairing
        self.onNotice = onNotice
    }

    /// Called from the app model on every ready state. Fire-and-forget so the
    /// event loop is never blocked by a sync session.
    nonisolated func connectionBecameReady() {
        Task { await self.enqueueFullSync() }
    }

    /// Called after a local document write while connected so newly appended
    /// ops push immediately instead of waiting for the next reconnect.
    nonisolated func localDocsDidChange(docIDs: Set<String>? = nil) {
        Task { await self.enqueueLocalChange(docIDs: docIDs) }
    }

    private func enqueueFullSync() async {
        needsFullSync = true
        hostVVByDoc.removeAll()
        await runLoop()
    }

    private func enqueueLocalChange(docIDs: Set<String>?) async {
        if let docIDs, !docIDs.isEmpty {
            dirtyDocIDs.formUnion(docIDs)
        } else {
            needsFullSync = true
        }
        await runLoop()
    }

    /// Internal so tests can await one ready-state pass deterministically.
    func runLoop() async {
        if running {
            queued = true
            return
        }
        running = true
        defer { running = false }
        repeat {
            queued = false
            await runOnce()
        } while queued
    }

    private func runOnce() async {
        guard let pairing = await currentPairing() else { return }
        let workspaceID = pairing.workspaceID ?? ""
        if workspaceID.isEmpty {
            // The first session posts SyncSession's legacy notice and returns
            // at its workspace-id guard; later passes would only repeat it.
            guard !legacyPairingNoticed else { return }
            legacyPairingNoticed = true
        }
        let session = SyncSession(
            transport: transport,
            docs: docs,
            workspaceID: workspaceID,
            hostID: pairing.hostKey,
            onNotice: onNotice
        )
        let shouldRunFull = needsFullSync || hostVVByDoc.isEmpty || dirtyDocIDs.isEmpty
        if !shouldRunFull {
            let batch = dirtyDocIDs
            dirtyDocIDs.removeAll()
            if let updated = await session.pushDirtyDocuments(
                batch,
                knownHostVVs: hostVVByDoc
            ) {
                hostVVByDoc = updated
                return
            }
        }
        needsFullSync = false
        dirtyDocIDs.removeAll()
        await session.run()
        if let settled = await session.completedHostVVs {
            hostVVByDoc = settled
        }
    }
}
