import Foundation
import XCTest
@testable import JijmMobile

/// SyncSession tests drive the client against an in-memory peer backed by a
/// second LocalDocs, so the wire shapes, the snapshot handshake and the VV
/// rules are exercised end to end without a socket.
final class SyncSessionTests: XCTestCase {
    // MARK: - Convergence

    func testSessionConvergesWorkspaceAndChatAndIsIdempotent() async throws {
        let host = try makeDocs("host")
        try host.upsertChat(id: "c1", title: "Host chat", createdAt: 10, updatedAt: 20)
        try host.appendChatItem(
            "c1", id: "a1", kind: "assistant", author: "host-author",
            createdMs: 30, text: "hello from host"
        )

        let client = try makeDocs("client")
        try client.resetWorkspace(workspaceId: host.workspaceID)
        let peer = FakeSyncPeer(docs: host)
        let notices = SyncNoticeBox()
        let session = SyncSession(
            transport: peer,
            docs: client,
            workspaceID: host.workspaceID,
            onNotice: { notices.append($0) }
        )

        await session.run()

        XCTAssertEqual(client.workspaceID, host.workspaceID)
        XCTAssertEqual(client.workspaceSnapshot().chats["c1"]?.title, "Host chat")
        let items = try client.loadChatItems("c1")
        XCTAssertEqual(items.map(\.id), ["a1"])
        XCTAssertEqual(items.first?.text, "hello from host")
        XCTAssertEqual(
            try client.syncVV(docID: "chat-c1"),
            try host.syncVV(docID: "chat-c1")
        )
        XCTAssertTrue(notices.notices.isEmpty)

        // A second session over converged state must not duplicate anything.
        await session.run()
        XCTAssertEqual(try client.loadChatItems("c1").map(\.id), ["a1"])
        XCTAssertEqual(try host.loadChatItems("c1").map(\.id), ["a1"])
        XCTAssertEqual(
            try client.syncVV(docID: "workspace"),
            try host.syncVV(docID: "workspace")
        )
    }

    func testSessionPushesQueuedLocalOpsToHost() async throws {
        let host = try makeDocs("host")
        try host.upsertChat(id: "c1", title: "C", createdAt: 1, updatedAt: 1)

        let client = try makeDocs("client")
        try client.resetWorkspace(workspaceId: host.workspaceID)
        let peer = FakeSyncPeer(docs: host)
        let session = SyncSession(
            transport: peer, docs: client, workspaceID: host.workspaceID
        )
        await session.run()

        let queuedID = try client.appendChatItem(
            "c1", kind: "user", author: client.deviceID, text: "waiting for host"
        )
        await session.run()

        let hostItems = try host.loadChatItems("c1")
        XCTAssertEqual(hostItems.map(\.id), [queuedID])
        XCTAssertEqual(hostItems.first?.text, "waiting for host")
        XCTAssertEqual(
            try host.syncVV(docID: "chat-c1"),
            try client.syncVV(docID: "chat-c1")
        )

        // And the same write replayed again stays a single row.
        await session.run()
        XCTAssertEqual(try host.loadChatItems("c1").count, 1)
        XCTAssertEqual(try client.loadChatItems("c1").count, 1)
    }

    func testSessionReassemblesChunkedSnapshots() async throws {
        let host = try makeDocs("host")
        try host.upsertChat(id: "c1", title: "Chunked", createdAt: 1, updatedAt: 1)
        try host.appendChatItem(
            "c1", id: "a1", kind: "assistant", author: "host-author",
            text: String(repeating: "chunked text ", count: 40)
        )
        let client = try makeDocs("client")
        try client.resetWorkspace(workspaceId: host.workspaceID)
        let peer = FakeSyncPeer(docs: host, chunkSnapshots: true, chunkSize: 64)
        let session = SyncSession(
            transport: peer, docs: client, workspaceID: host.workspaceID
        )

        await session.run()

        XCTAssertGreaterThan(peer.chunkFramesSent, 1)
        XCTAssertEqual(try client.loadChatItems("c1").first?.text,
                       try host.loadChatItems("c1").first?.text)
        XCTAssertEqual(
            try client.syncVV(docID: "chat-c1"),
            try host.syncVV(docID: "chat-c1")
        )
    }

    func testSessionChunksLargeOutboundPushes() async throws {
        let host = try makeDocs("host")
        try host.upsertChat(id: "c1", title: "C", createdAt: 1, updatedAt: 1)
        let client = try makeDocs("client")
        try client.resetWorkspace(workspaceId: host.workspaceID)
        let peer = FakeSyncPeer(docs: host)
        let session = SyncSession(
            transport: peer, docs: client, workspaceID: host.workspaceID
        )
        await session.run()

        let body = String(repeating: "x", count: 600 * 1024)
        let itemID = try client.appendChatItem(
            "c1", kind: "user", author: client.deviceID, text: body
        )
        await session.run()

        XCTAssertGreaterThan(peer.chunkFramesReceived, 0)
        let hostItems = try host.loadChatItems("c1")
        XCTAssertEqual(hostItems.first { $0.id == itemID }?.text, body)
    }

    // MARK: - Workspace adoption

    func testAdoptionResetsHostDerivedDocsAndPreservesQueuedItems() async throws {
        let host = try makeDocs("host")
        try host.upsertChat(id: "c1", title: "New workspace", createdAt: 100, updatedAt: 200)
        try host.appendChatItem(
            "c1", id: "host-new", kind: "assistant", author: "host-author",
            createdMs: 210, text: "host history"
        )

        let client = try makeDocs("client")
        try client.upsertChat(id: "c1", title: "Old workspace", createdAt: 1, updatedAt: 2)
        try client.appendChatItem(
            "c1", id: "host-old", kind: "assistant", author: "old-host-author",
            createdMs: 3, text: "old host history"
        )
        let queuedID = try client.appendChatItem(
            "c1", kind: "user", author: client.deviceID, text: "offline message"
        )

        let peer = FakeSyncPeer(docs: host)
        let notices = SyncNoticeBox()
        let session = SyncSession(
            transport: peer,
            docs: client,
            workspaceID: host.workspaceID,
            onNotice: { notices.append($0) }
        )

        await session.run()

        XCTAssertEqual(client.workspaceID, host.workspaceID)
        let items = try client.loadChatItems("c1")
        XCTAssertEqual(items.map(\.id).sorted(), ["host-new", queuedID].sorted())
        XCTAssertEqual(items.first { $0.id == queuedID }?.text, "offline message")
        XCTAssertEqual(items.first { $0.id == queuedID }?.author, client.deviceID)
        XCTAssertNil(items.first { $0.id == queuedID }?.exec)
        XCTAssertNil(items.first { $0.id == "host-old" })
        XCTAssertFalse(client.hasPendingAdoption)

        // The same session delivers the preserved message to the new host.
        let hostItems = try host.loadChatItems("c1")
        XCTAssertEqual(hostItems.first { $0.id == queuedID }?.text, "offline message")

        // Re-running over converged state must not duplicate anything.
        await session.run()
        XCTAssertEqual(try client.loadChatItems("c1").count, 2)
        XCTAssertEqual(try host.loadChatItems("c1").count, 2)
    }

    func testAdoptionWithoutAuthoredItemsSimplyTakesHostWorkspace() async throws {
        let host = try makeDocs("host")
        try host.upsertChat(id: "c1", title: "Host chat", createdAt: 100, updatedAt: 200)
        try host.appendChatItem(
            "c1", id: "host-item", kind: "assistant", author: "host-author",
            text: "host history"
        )

        let client = try makeDocs("client")
        try client.upsertChat(id: "c1", title: "Mirror of host", createdAt: 100, updatedAt: 200)
        try client.appendChatItem(
            "c1", id: "host-derived", kind: "assistant", author: "host-author",
            text: "old host history"
        )

        let peer = FakeSyncPeer(docs: host)
        let notices = SyncNoticeBox()
        let session = SyncSession(
            transport: peer,
            docs: client,
            workspaceID: host.workspaceID,
            onNotice: { notices.append($0) }
        )

        await session.run()

        XCTAssertEqual(client.workspaceID, host.workspaceID)
        XCTAssertEqual(try client.loadChatItems("c1").map(\.id), ["host-item"])
        XCTAssertNil(try client.loadChatItems("c1").first { $0.id == "host-derived" })
        XCTAssertFalse(client.hasPendingAdoption)
        XCTAssertTrue(notices.notices.isEmpty)
    }

    func testAdoptionIsRefusedWhenAQueuedChatIsNotOnTheHost() async throws {
        let host = try makeDocs("host")
        try host.upsertChat(id: "c1", title: "Host chat", createdAt: 100, updatedAt: 200)

        let client = try makeDocs("client")
        try client.upsertChat(id: "kept", title: "Local chat", createdAt: 1, updatedAt: 2)
        try client.appendChatItem(
            "kept", id: "host-derived", kind: "assistant", author: "host-author", text: "old"
        )
        let queuedID = try client.appendChatItem(
            "kept", kind: "user", author: client.deviceID, text: "must not be lost"
        )
        let oldWorkspaceID = client.workspaceID

        let peer = FakeSyncPeer(docs: host)
        let notices = SyncNoticeBox()
        let session = SyncSession(
            transport: peer,
            docs: client,
            workspaceID: host.workspaceID,
            onNotice: { notices.append($0) }
        )

        await session.run()

        XCTAssertEqual(client.workspaceID, oldWorkspaceID)
        let items = try client.loadChatItems("kept")
        XCTAssertEqual(items.map(\.id).sorted(), ["host-derived", queuedID].sorted())
        XCTAssertEqual(items.first { $0.id == queuedID }?.text, "must not be lost")
        let notice = try XCTUnwrap(notices.notices.last)
        XCTAssertTrue(notice.isError)
        XCTAssertTrue(notice.text.contains("拒绝"))
        XCTAssertFalse(client.hasPendingAdoption)
    }

    func testAdoptionIsRefusedWhenALocalItemWasAlreadyExecuted() async throws {
        let host = try makeDocs("host")
        try host.upsertChat(id: "c1", title: "Host chat", createdAt: 100, updatedAt: 200)
        let client = try makeDocs("client")
        try client.upsertChat(id: "c1", title: "Old chat", createdAt: 1, updatedAt: 2)
        let doneID = try client.appendChatItem(
            "c1", kind: "user", author: client.deviceID, text: "already ran"
        )
        try client.setChatItemExec("c1", itemID: doneID, state: "done")
        let oldWorkspaceID = client.workspaceID

        let peer = FakeSyncPeer(docs: host)
        let notices = SyncNoticeBox()
        let session = SyncSession(
            transport: peer,
            docs: client,
            workspaceID: host.workspaceID,
            onNotice: { notices.append($0) }
        )
        await session.run()

        XCTAssertEqual(client.workspaceID, oldWorkspaceID)
        XCTAssertEqual(try client.loadChatItems("c1").map(\.id), [doneID])
        let notice = try XCTUnwrap(notices.notices.last)
        XCTAssertTrue(notice.isError)
        XCTAssertTrue(notice.text.contains("不能切换工作区"))
    }

    // MARK: - Refusals and notices

    func testOldPairingLinkLeavesSyncOffWithNotice() async throws {
        let docs = try makeDocs("client")
        let oldWorkspaceID = docs.workspaceID
        let host = try makeDocs("host")
        let peer = FakeSyncPeer(docs: host)
        let notices = SyncNoticeBox()
        let session = SyncSession(
            transport: peer,
            docs: docs,
            workspaceID: "",
            onNotice: { notices.append($0) }
        )

        await session.run()

        XCTAssertEqual(peer.callCount, 0)
        XCTAssertEqual(docs.workspaceID, oldWorkspaceID)
        let notice = try XCTUnwrap(notices.notices.last)
        XCTAssertTrue(notice.isError)
        XCTAssertTrue(notice.text.contains("重新生成配对链接"))
    }

    // MARK: - Coordinator notices

    func testLegacyPairingNoticeIsPostedOnceAcrossReconnects() async throws {
        let docs = try makeDocs("client")
        let host = try makeDocs("host")
        let peer = FakeSyncPeer(docs: host)
        let notices = SyncNoticeBox()
        let pairing = makePairing(workspaceID: nil)
        let coordinator = SyncCoordinator(
            transport: peer,
            docs: docs,
            currentPairing: { pairing },
            onNotice: { notices.append($0) }
        )

        // A reconnect runs another ready-state pass for the same pairing.
        await coordinator.runLoop()
        await coordinator.runLoop()

        XCTAssertEqual(
            notices.notices.count, 1,
            "a legacy link cannot change between reconnects, so it must warn once"
        )
        XCTAssertTrue(
            notices.notices.first?.text.contains("重新生成配对链接") == true
        )
        XCTAssertEqual(peer.callCount, 0)
    }

    func testCoordinatorWithWorkspaceIDRunsSessionWithoutLegacyNotice() async throws {
        let host = try makeDocs("host")
        try host.upsertChat(id: "c1", title: "C", createdAt: 1, updatedAt: 1)
        let client = try makeDocs("client")
        try client.resetWorkspace(workspaceId: host.workspaceID)
        let peer = FakeSyncPeer(docs: host)
        let notices = SyncNoticeBox()
        let pairing = makePairing(workspaceID: host.workspaceID)
        let coordinator = SyncCoordinator(
            transport: peer,
            docs: client,
            currentPairing: { pairing },
            onNotice: { notices.append($0) }
        )

        await coordinator.runLoop()

        XCTAssertGreaterThan(
            peer.callCount, 0,
            "a current link must run the hello/plan exchange"
        )
        XCTAssertNotNil(peer.helloDocs["workspace"])
        XCTAssertTrue(notices.notices.isEmpty)
    }

    func testWorkspaceMismatchSurfacesNotice() async throws {
        let host = try makeDocs("host")
        let client = try makeDocs("client")
        try client.resetWorkspace(workspaceId: host.workspaceID)
        let peer = FakeSyncPeer(
            docs: host,
            failure: JijmClientError(code: "workspace_mismatch", message: "wrong workspace")
        )
        let notices = SyncNoticeBox()
        let session = SyncSession(
            transport: peer,
            docs: client,
            workspaceID: host.workspaceID,
            onNotice: { notices.append($0) }
        )

        await session.run()

        let notice = try XCTUnwrap(notices.notices.last)
        XCTAssertTrue(notice.isError)
        XCTAssertTrue(notice.text.contains("工作区"))
        XCTAssertEqual(peer.callCount, 1)
    }

    func testOfflineErrorIsNonFatalAndNotShownAsError() async throws {
        let host = try makeDocs("host")
        let client = try makeDocs("client")
        try client.resetWorkspace(workspaceId: host.workspaceID)
        let peer = FakeSyncPeer(docs: host, failure: .notConnected)
        let notices = SyncNoticeBox()
        let session = SyncSession(
            transport: peer,
            docs: client,
            workspaceID: host.workspaceID,
            onNotice: { notices.append($0) }
        )

        await session.run()

        XCTAssertTrue(notices.notices.isEmpty)
        XCTAssertEqual(try client.syncVV(docID: "workspace"), [:])
    }

    // MARK: - Serialization

    func testSessionsAreSerialized() async throws {
        let host = try makeDocs("host")
        try host.upsertChat(id: "c1", title: "C", createdAt: 1, updatedAt: 1)
        let client = try makeDocs("client")
        try client.resetWorkspace(workspaceId: host.workspaceID)
        let peer = FakeSyncPeer(docs: host, delay: 0.03)
        let session = SyncSession(
            transport: peer, docs: client, workspaceID: host.workspaceID
        )

        async let first: Void = session.run()
        async let second: Void = session.run()
        _ = await (first, second)

        XCTAssertEqual(peer.maxConcurrentCalls, 1)
        XCTAssertGreaterThanOrEqual(peer.callCount, 2)
        XCTAssertEqual(try client.loadChatItems("c1").count, 0)
    }

    // MARK: - Host scoping

    /// The phone shares one workspace with several paired hosts. A session
    /// with host A announces and pushes only A's documents; host B's chat is
    /// neither offered nor written to A.
    func testSessionScopesHelloAndPushesToThePairingHost() async throws {
        let host = try makeDocs("host")
        let hostKey = host.deviceID
        let otherHostKey = "other-host-0001"
        try host.upsertChat(
            id: "mine", title: "Mine", hostID: hostKey,
            createdAt: 1, updatedAt: 1
        )
        try host.upsertChat(
            id: "other", title: "Other", hostID: otherHostKey,
            createdAt: 1, updatedAt: 1
        )
        try host.appendChatItem(
            "other", id: "other-item", kind: "assistant",
            author: otherHostKey, text: "their history"
        )

        let client = try makeDocs("client")
        try client.resetWorkspace(workspaceId: host.workspaceID)
        try client.upsertChat(
            id: "mine", title: "Mine", hostID: hostKey,
            createdAt: 1, updatedAt: 1
        )
        try client.upsertChat(
            id: "other", title: "Other", hostID: otherHostKey,
            createdAt: 1, updatedAt: 1
        )
        let mineID = try client.appendChatItem(
            "mine", kind: "user", author: client.deviceID, text: "mine local"
        )
        let otherID = try client.appendChatItem(
            "other", kind: "user", author: client.deviceID, text: "other local"
        )

        let peer = FakeSyncPeer(docs: host)
        peer.hostKey = hostKey
        let session = SyncSession(
            transport: peer,
            docs: client,
            workspaceID: host.workspaceID,
            hostID: hostKey
        )
        await session.run()

        XCTAssertEqual(
            peer.helloDocs.keys.sorted(), ["chat-mine", "workspace"],
            "hello must announce the workspace and only this host's chats"
        )
        XCTAssertEqual(
            Set(peer.offeredDocs), ["chat-mine", "workspace"],
            "the phone must only push this host's documents"
        )
        XCTAssertNotNil(
            try host.loadChatItems("mine").first { $0.id == mineID },
            "the host's own chat still receives the phone's queued row"
        )
        XCTAssertNil(
            try host.loadChatItems("other").first { $0.id == otherID },
            "another host's chat must never be pushed to this host"
        )
    }

    // MARK: - Attachments (spec 8.2/8.4)

    func testPostSyncFetchesMissingBoundChatBlobs() async throws {
        let host = try makeDocs("host")
        try host.upsertChat(
            id: "c1", title: "C", hostID: "host-1", createdAt: 1, updatedAt: 1
        )
        let data = Data("picture-bytes".utf8)
        let blobID = BlobStore.id(for: data)
        try host.appendChatItem(
            "c1", kind: "user", author: "phone", text: "看图",
            blobs: [BlobRef(
                blobId: blobID, name: "a.png", mediaType: "image/png"
            )]
        )

        let client = try makeDocs("client")
        try client.resetWorkspace(workspaceId: host.workspaceID)
        let peer = FakeSyncPeer(docs: host)
        peer.hostKey = "host-1"
        peer.blobs[blobID] = data
        let session = SyncSession(
            transport: peer, docs: client, workspaceID: host.workspaceID
        )

        await session.run()

        XCTAssertEqual(try client.blobs.get(blobID), data)
        XCTAssertEqual(peer.blobGetCalls, [blobID])
    }

    func testPostSyncFetchSkipsChatsBoundToAnotherHost() async throws {
        let host = try makeDocs("host")
        try host.upsertChat(
            id: "c2", title: "Other", hostID: "host-2", createdAt: 1, updatedAt: 1
        )
        let data = Data("other-picture".utf8)
        let blobID = BlobStore.id(for: data)
        try host.appendChatItem(
            "c2", kind: "user", author: "phone", text: "别的图",
            blobs: [BlobRef(blobId: blobID)]
        )

        let client = try makeDocs("client")
        try client.resetWorkspace(workspaceId: host.workspaceID)
        let peer = FakeSyncPeer(docs: host)
        peer.hostKey = "host-1"
        peer.blobs[blobID] = data
        let session = SyncSession(
            transport: peer, docs: client, workspaceID: host.workspaceID
        )

        await session.run()

        XCTAssertFalse(try client.blobs.has(blobID))
        XCTAssertTrue(peer.blobGetCalls.isEmpty)
    }

    func testPostSyncFetchRetriesAfterAnOfflineSession() async throws {
        let host = try makeDocs("host")
        try host.upsertChat(
            id: "c1", title: "C", hostID: "host-1", createdAt: 1, updatedAt: 1
        )
        let data = Data("offline-picture".utf8)
        let blobID = BlobStore.id(for: data)
        try host.appendChatItem(
            "c1", kind: "user", author: "phone", text: "离线时写的图",
            blobs: [BlobRef(blobId: blobID)]
        )

        let client = try makeDocs("client")
        try client.resetWorkspace(workspaceId: host.workspaceID)

        let offline = FakeSyncPeer(docs: host, failure: .notConnected)
        offline.hostKey = "host-1"
        offline.blobs[blobID] = data
        await SyncSession(
            transport: offline, docs: client, workspaceID: host.workspaceID
        ).run()
        XCTAssertFalse(try client.blobs.has(blobID))

        let online = FakeSyncPeer(docs: host)
        online.hostKey = "host-1"
        online.blobs[blobID] = data
        await SyncSession(
            transport: online, docs: client, workspaceID: host.workspaceID
        ).run()

        XCTAssertEqual(try client.blobs.get(blobID), data)
    }

    func testSyncChecksAndUploadsQueuedLocalBlob() async throws {
        let host = try makeDocs("host")
        try host.upsertChat(
            id: "c1", title: "C", hostID: "host-1", createdAt: 1, updatedAt: 1
        )
        let client = try makeDocs("client")
        try client.resetWorkspace(workspaceId: host.workspaceID)
        try client.upsertChat(
            id: "c1", title: "C", hostID: "host-1", createdAt: 1, updatedAt: 1
        )
        let data = Data("queued-picture".utf8)
        let blobID = try client.blobs.put(data)
        try client.appendChatItem(
            "c1", kind: "user", author: client.deviceID, text: "离线图片",
            blobs: [BlobRef(
                blobId: blobID, name: "a.png", mediaType: "image/png"
            )]
        )

        let peer = FakeSyncPeer(docs: host)
        peer.hostKey = "host-1"
        let session = SyncSession(
            transport: peer, docs: client, workspaceID: host.workspaceID
        )

        await session.run()

        XCTAssertEqual(peer.blobCheckCalls, [[blobID]])
        XCTAssertEqual(peer.blobs[blobID], data)
        XCTAssertEqual(peer.blobPutCalls.map(\.id), [blobID])
    }

    func testSyncDoesNotUploadForAnExecutedLocalItem() async throws {
        let host = try makeDocs("host")
        try host.upsertChat(
            id: "c1", title: "C", hostID: "host-1", createdAt: 1, updatedAt: 1
        )
        let client = try makeDocs("client")
        try client.resetWorkspace(workspaceId: host.workspaceID)
        try client.upsertChat(
            id: "c1", title: "C", hostID: "host-1", createdAt: 1, updatedAt: 1
        )
        let data = Data("already-done".utf8)
        let blobID = try client.blobs.put(data)
        let itemID = try client.appendChatItem(
            "c1", kind: "user", author: client.deviceID, text: "已完成",
            blobs: [BlobRef(blobId: blobID)]
        )
        try client.setChatItemExec("c1", itemID: itemID, state: "done")

        let peer = FakeSyncPeer(docs: host)
        peer.hostKey = "host-1"
        let session = SyncSession(
            transport: peer, docs: client, workspaceID: host.workspaceID
        )

        await session.run()

        XCTAssertTrue(peer.blobCheckCalls.isEmpty)
        XCTAssertTrue(peer.blobPutCalls.isEmpty)
    }

    func testWarmIndexSyncSessionTransfersBlobsAndExchangesHelloWithoutLoadingChats() async throws {
        let host = try makeDocs("host")
        let clientDir = FileManager.default.temporaryDirectory
            .appendingPathComponent("jijm-session-warm-\(UUID().uuidString)", isDirectory: true)
        try FileManager.default.createDirectory(at: clientDir, withIntermediateDirectories: true)
        addTeardownBlock { try? FileManager.default.removeItem(at: clientDir) }

        try host.upsertChat(id: "c1", title: "C1", hostID: "host-1", createdAt: 1, updatedAt: 1)
        try host.upsertChat(id: "c2", title: "C2", hostID: "host-1", createdAt: 2, updatedAt: 2)
        let hostBlobBytes = Data("from-host-blob".utf8)
        let hostBlobID = BlobStore.id(for: hostBlobBytes)
        _ = try host.appendChatItem(
            "c1", kind: "assistant", author: host.deviceID, text: "pic",
            blobs: [BlobRef(blobId: hostBlobID)]
        )

        // Seed client with matching workspace & chats, plus a waiting_blob local attachment
        let seedClient = try LocalDocs(directory: clientDir, now: { 1_760_000_000_000 })
        let peer1 = FakeSyncPeer(docs: host)
        peer1.hostKey = "host-1"
        let seedSession = SyncSession(
            transport: peer1, docs: seedClient, workspaceID: host.workspaceID, hostID: "host-1"
        )
        await seedSession.run()

        let uploadBytes = Data("waiting-blob-upload".utf8)
        let uploadBlobID = try seedClient.blobs.put(uploadBytes)
        let queuedItem = try seedClient.appendChatItem(
            "c2", kind: "user", author: seedClient.deviceID, text: "upload me",
            blobs: [BlobRef(blobId: uploadBlobID)]
        )
        try seedClient.setChatItemExec("c2", itemID: queuedItem, state: "waiting_blob")
        // Sync once so host & client converge on the document state (without blobs on host yet)
        await seedSession.run()
        try seedClient.close()

        // Drop chat-index.json to test cold-index first pass (non-retaining!)
        try? FileManager.default.removeItem(at: clientDir.appendingPathComponent("chat-index.json"))
        let coldClient = try LocalDocs(
            directory: clientDir, now: { 1_760_000_000_010 }, loadChatsOnOpen: false
        )
        let peerCold = FakeSyncPeer(docs: host)
        peerCold.hostKey = "host-1"
        let coldSession = SyncSession(
            transport: peerCold, docs: coldClient, workspaceID: host.workspaceID, hostID: "host-1"
        )
        await coldSession.run()
        // Unchanged chats were scanned off-memory and NOT retained in memory!
        XCTAssertEqual(coldClient.loadedChatCount, 0)
        XCTAssertEqual(coldClient.diskChatReadCount, 2)
        // Session persisted chat-index.json automatically (no close() needed)
        XCTAssertTrue(FileManager.default.fileExists(
            atPath: clientDir.appendingPathComponent("chat-index.json").path
        ))

        // Reopen lazily with warm index: hello + fetchMissingBlobs + uploadQueuedBlobs
        // must all succeed with ZERO chat document loads!
        let warmClient = try LocalDocs(
            directory: clientDir, now: { 1_760_000_000_020 }, loadChatsOnOpen: false
        )
        defer { try? warmClient.close() }
        let peerWarm = FakeSyncPeer(docs: host)
        peerWarm.hostKey = "host-1"
        peerWarm.blobs[hostBlobID] = hostBlobBytes

        let warmSession = SyncSession(
            transport: peerWarm, docs: warmClient, workspaceID: host.workspaceID, hostID: "host-1"
        )
        await warmSession.run()

        XCTAssertEqual(warmClient.loadedChatCount, 0, "warm sync must not materialize any chat")
        XCTAssertEqual(warmClient.diskChatReadCount, 0, "warm sync must not decode any chat from disk")
        XCTAssertEqual(try warmClient.blobs.get(hostBlobID), hostBlobBytes, "missing host blob fetched via index")
        XCTAssertEqual(peerWarm.blobs[uploadBlobID], uploadBytes, "waiting_blob uploaded via index")
    }

    func testIncrementalSyncOnLocalDocsDidChangePushesWithoutFullHello() async throws {
        let host = try makeDocs("inc-host")
        let client = try makeDocs("inc-client")
        try host.upsertChat(id: "bot-1", title: "Bot", hostID: "pairing-host-0001")
        try host.appendChatItem("bot-1", id: "h1", kind: "assistant", text: "ready")

        let peer = FakeSyncPeer(docs: host)
        peer.hostKey = "pairing-host-0001"
        let pairing = makePairing(workspaceID: host.workspaceID)

        let coordinator = SyncCoordinator(
            transport: peer,
            docs: client,
            currentPairing: { pairing },
            onNotice: { _ in }
        )

        // Initial connection ready runs a full handshake.
        await coordinator.runLoop()
        XCTAssertEqual(peer.helloCallCount, 1)

        // Appending a bot message locally while connected triggers an incremental
        // push without repeating sync.hello.
        try client.appendChatItem("bot-1", id: "p1", kind: "user", text: "hello bot")
        coordinator.localDocsDidChange(docIDs: ["chat-bot-1", LocalDocs.syncWorkspaceDocID])

        // Wait briefly for the fire-and-forget Task to settle on the coordinator.
        for _ in 0..<40 {
            if (try? host.loadChatItems("bot-1").contains(where: { $0.id == "p1" })) == true {
                break
            }
            try await Task.sleep(nanoseconds: 25_000_000)
        }

        let hostItems = try host.loadChatItems("bot-1")
        XCTAssertTrue(hostItems.contains(where: { $0.id == "p1" && $0.text == "hello bot" }))
        XCTAssertEqual(peer.helloCallCount, 1, "incremental push must not re-run full hello")
    }

    // MARK: - Helpers

    private func makeDocs(_ label: String) throws -> LocalDocs {
        let url = FileManager.default.temporaryDirectory
            .appendingPathComponent("jijm-session-\(label)-\(UUID().uuidString)", isDirectory: true)
        try FileManager.default.createDirectory(at: url, withIntermediateDirectories: true)
        addTeardownBlock { try? FileManager.default.removeItem(at: url) }
        return try LocalDocs(directory: url, now: { 1_760_000_000_000 })
    }

    private func makePairing(workspaceID: String?) -> JijmPairing {
        JijmPairing(
            deviceID: "pairing-host-0001",
            deviceName: "Mac",
            certFingerprint: String(repeating: "ab", count: 32),
            psk: Data(repeating: 7, count: JijmPairing.pskSize),
            port: JijmPairing.defaultPort,
            hosts: ["127.0.0.1"],
            workspaceID: workspaceID
        )
    }
}

// MARK: - Fake peer

/// A sync peer backed by the same LocalDocs API the production store uses.
/// It implements the host half of `internal/localsync` closely enough to prove
/// the client's hello/plan/pull/push/ack loop.
final class FakeSyncPeer: SyncClient, @unchecked Sendable {
    let docs: LocalDocs
    private let chunkSnapshots: Bool
    private let chunkSize: Int
    private let failure: JijmClientError?
    private let delay: TimeInterval
    private let lock = NSLock()
    private var activeCalls = 0
    private var maxActiveCalls = 0
    private var calls = 0
    private var helloCalls = 0
    private var chunksSent = 0
    private var chunksReceived = 0
    private var helloDocsValue: [String: VV] = [:]
    private var offeredDocsValue: [String] = []
    private var reassembler = SyncChunkReassembler()

    init(
        docs: LocalDocs,
        chunkSnapshots: Bool = false,
        chunkSize: Int = 64,
        failure: JijmClientError? = nil,
        delay: TimeInterval = 0
    ) {
        self.docs = docs
        self.chunkSnapshots = chunkSnapshots
        self.chunkSize = chunkSize
        self.failure = failure
        self.delay = delay
    }

    var callCount: Int {
        lock.lock()
        defer { lock.unlock() }
        return calls
    }

    var helloCallCount: Int {
        lock.lock()
        defer { lock.unlock() }
        return helloCalls
    }

    var maxConcurrentCalls: Int {
        lock.lock()
        defer { lock.unlock() }
        return maxActiveCalls
    }

    var chunkFramesSent: Int {
        lock.lock()
        defer { lock.unlock() }
        return chunksSent
    }

    var chunkFramesReceived: Int {
        lock.lock()
        defer { lock.unlock() }
        return chunksReceived
    }

    /// Documents the phone announced in its last hello.
    var helloDocs: [String: VV] {
        lock.lock()
        defer { lock.unlock() }
        return helloDocsValue
    }

    /// Documents the phone pushed or handed over as a snapshot.
    var offeredDocs: [String] {
        lock.lock()
        defer { lock.unlock() }
        return offeredDocsValue
    }

    /// The host this peer speaks for. Sync-side blob work scopes itself to
    /// chats bound to this key.
    var hostKey: String?
    /// The host's durable attachment store, content-addressed.
    var blobs: [String: Data] = [:]
    var blobCheckCalls: [[String]] = []
    var blobPutCalls: [(id: String, data: Data)] = []
    var blobGetCalls: [String] = []

    func sync(messages: [SyncMessage]) async throws -> [SyncMessage] {
        lock.lock()
        activeCalls += 1
        maxActiveCalls = max(maxActiveCalls, activeCalls)
        calls += 1
        lock.unlock()
        defer {
            lock.lock()
            activeCalls -= 1
            lock.unlock()
        }

        if let failure { throw failure }
        if delay > 0 {
            try? await Task.sleep(nanoseconds: UInt64(delay * 1_000_000_000))
        }

        var out: [SyncMessage] = []
        for message in messages {
            guard message.type == SyncMessageType.chunk else {
                out.append(contentsOf: try handle(message))
                continue
            }
            lock.lock()
            chunksReceived += 1
            lock.unlock()
            let chunk = try message.decodePayload(SyncChunk.self)
            guard let payload = try reassembler.add(chunk) else { continue }
            let inner = try SyncCoding.decoder().decode(
                SyncMessage.self, from: payload
            )
            out.append(contentsOf: try handle(inner))
        }
        return out
    }

    private func handle(_ message: SyncMessage) throws -> [SyncMessage] {
        switch message.type {
        case SyncMessageType.hello:
            lock.lock()
            helloCalls += 1
            lock.unlock()
            return [try handleHello(message)]
        case SyncMessageType.pull:
            return try chunkIfNeeded(handlePull(message))
        case SyncMessageType.snapshot:
            return try handleSnapshot(message)
        case SyncMessageType.push:
            return try handleApply(message, isOps: false)
        case SyncMessageType.ops:
            return try handleApply(message, isOps: true)
        case SyncMessageType.plan, SyncMessageType.ack, SyncMessageType.chunk:
            return []
        default:
            throw JijmClientError(code: "unsupported", message: message.type)
        }
    }

    private func handleHello(_ message: SyncMessage) throws -> SyncMessage {
        let hello = try message.decodePayload(SyncHello.self)
        guard hello.schema == 1 else {
            throw JijmClientError(code: "schema_mismatch")
        }
        guard hello.workspaceId == docs.workspaceID else {
            throw JijmClientError(code: "workspace_mismatch")
        }
        lock.lock()
        helloDocsValue = hello.docs
        lock.unlock()

        var ids = Set(try docs.syncDocumentIDs())
        ids.formUnion(hello.docs.keys)
        let ordered = ids.sorted { left, right in
            if (left == "workspace") != (right == "workspace") {
                return left == "workspace"
            }
            return left < right
        }

        var planDocs: [SyncPlanDoc] = []
        for id in ordered {
            guard let hostVV = try docs.syncVV(docID: id) else {
                planDocs.append(SyncPlanDoc(doc: id, vv: [:], mode: SyncMode.snapshot))
                continue
            }
            let peerVV = hello.docs[id]
            if peerVV == nil || peerVV?.isEmpty == true || !hostVV.covers(peerVV ?? [:]) {
                planDocs.append(SyncPlanDoc(doc: id, vv: hostVV, mode: SyncMode.snapshot))
                continue
            }
            let (_, complete) = try docs.syncOpsSince(docID: id, vv: peerVV ?? [:])
            planDocs.append(SyncPlanDoc(
                doc: id,
                vv: hostVV,
                mode: complete ? SyncMode.updates : SyncMode.snapshot
            ))
        }
        return try .make(SyncMessageType.plan, SyncPlan(docs: planDocs))
    }

    private func handlePull(_ message: SyncMessage) throws -> [SyncMessage] {
        let pull = try message.decodePayload(SyncPull.self)
        guard let snapshot = try? docs.syncSnapshot(docID: pull.doc) else {
            return [try .make(SyncMessageType.ack, SyncAck(doc: pull.doc, vv: [:]))]
        }
        let (data, localVV) = snapshot
        if !pull.vv.isEmpty {
            let (ops, complete) = try docs.syncOpsSince(docID: pull.doc, vv: pull.vv)
            if localVV.covers(pull.vv) && complete {
                return [try .make(SyncMessageType.ops, SyncOps(doc: pull.doc, ops: ops))]
            }
        }
        let senderComplete: Bool
        if pull.vv.isEmpty {
            senderComplete = false
        } else {
            senderComplete = (try docs.syncOpsSince(docID: pull.doc, vv: pull.vv)).complete
        }
        return [try .make(SyncMessageType.snapshot, SyncSnapshot(
            doc: pull.doc,
            vv: localVV,
            data: try JSONValue(jsonData: data),
            senderComplete: senderComplete
        ))]
    }

    private func handleSnapshot(_ message: SyncMessage) throws -> [SyncMessage] {
        let snapshot = try message.decodePayload(SyncSnapshot.self)
        lock.lock()
        offeredDocsValue.append(snapshot.doc)
        lock.unlock()
        do {
            try docs.syncImportSnapshot(
                docID: snapshot.doc,
                data: try snapshot.data.jsonData()
            )
            return [try .make(SyncMessageType.ack, SyncAck(doc: snapshot.doc, vv: snapshot.vv))]
        } catch {
            let read = try? docs.syncVV(docID: snapshot.doc)
            let current = read.flatMap { $0 } ?? [:]
            return [try .make(SyncMessageType.ack, SyncAck(doc: snapshot.doc, vv: current))]
        }
    }

    private func handleApply(_ message: SyncMessage, isOps: Bool) throws -> [SyncMessage] {
        let docID: String
        let ops: [Op]
        if isOps {
            let value = try message.decodePayload(SyncOps.self)
            docID = value.doc
            ops = value.ops
        } else {
            let value = try message.decodePayload(SyncPush.self)
            docID = value.doc
            ops = value.ops
        }
        lock.lock()
        offeredDocsValue.append(docID)
        lock.unlock()
        try docs.syncApply(docID: docID, ops: ops)
        let vv = (try docs.syncVV(docID: docID)) ?? [:]
        return [try .make(SyncMessageType.ack, SyncAck(doc: docID, vv: vv))]
    }

    /// Splits large responses into sync.chunk frames, as the Go engine does.
    private func chunkIfNeeded(_ messages: [SyncMessage]) throws -> [SyncMessage] {
        guard chunkSnapshots else { return messages }
        var out: [SyncMessage] = []
        for message in messages {
            let encoded = try SyncCoding.encoder().encode(message)
            guard encoded.count > chunkSize else {
                out.append(message)
                continue
            }
            let transferID = UUID().uuidString.lowercased()
            let bytes = [UInt8](encoded)
            var seq: UInt64 = 0
            var offset = 0
            while offset < bytes.count {
                let end = min(offset + chunkSize, bytes.count)
                let final = end == bytes.count
                let chunk = SyncChunk(
                    transferId: transferID,
                    seq: seq,
                    final: final,
                    data: Data(bytes[offset..<end])
                )
                out.append(try .make(SyncMessageType.chunk, chunk))
                lock.lock()
                chunksSent += 1
                lock.unlock()
                seq += 1
                offset = end
            }
        }
        return out
    }
}

extension FakeSyncPeer: BlobClient, SyncHostIdentifying {
    func syncHostKey() async -> String? {
        hostKey
    }

    func blobCheck(ids: [String]) async throws -> [String] {
        blobCheckCalls.append(ids)
        return ids.filter { blobs[$0] == nil }
    }

    func blobPut(id: String, data: Data) async throws {
        blobPutCalls.append((id, data))
        blobs[id] = data
    }

    func blobGet(id: String) async throws -> Data {
        blobGetCalls.append(id)
        guard let data = blobs[id] else {
            throw JijmClientError(code: "unknown_blob")
        }
        return data
    }
}

final class SyncNoticeBox: @unchecked Sendable {
    private let lock = NSLock()
    private var values: [SyncNotice] = []

    func append(_ notice: SyncNotice) {
        lock.lock()
        values.append(notice)
        lock.unlock()
    }

    var notices: [SyncNotice] {
        lock.lock()
        defer { lock.unlock() }
        return values
    }
}
