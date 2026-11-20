import Foundation
import XCTest
@testable import JijmMobile

/// LocalDocs' sync surface must produce and consume the same snapshot JSON,
/// version vectors and op selection as `internal/localsync`'s Store.
final class LocalDocsSyncTests: XCTestCase {
    // MARK: - Snapshot JSON shape

    func testWorkspaceSnapshotUsesGoJSONShape() throws {
        let docs = try makeDocs()
        try docs.upsertProject(id: "1a2b3c4d", name: "jijm", path: "/tmp/jijm", hostID: docs.deviceID, createdAt: 1_762_764_000_000)
        try docs.upsertChat(
            id: "9f8e7d6c", title: "refine", projectID: "1a2b3c4d",
            createdAt: 1_762_764_000_000, updatedAt: 1_762_764_000_500
        )
        try docs.setChatSession(id: "9f8e7d6c", sessionID: "session-uuid")

        let (data, vv) = try docs.syncSnapshot(docID: "workspace")
        XCTAssertEqual(vv, try docs.syncVV(docID: "workspace"))
        XCTAssertFalse(vv.isEmpty)

        let root = try object(data)
        XCTAssertEqual(
            Set(root.keys),
            ["schema", "workspace_id", "created_at", "projects", "chats", "hosts", "vv"]
        )
        XCTAssertEqual(root["workspace_id"] as? String, docs.workspaceID)
        XCTAssertEqual(root["schema"] as? Int, 1)

        let projects = try XCTUnwrap(root["projects"] as? [String: [String: Any]])
        let project = try XCTUnwrap(projects["1a2b3c4d"])
        XCTAssertEqual(project["name"] as? String, "jijm")
        XCTAssertEqual(project["path"] as? String, "/tmp/jijm")
        XCTAssertEqual(project["host_id"] as? String, docs.deviceID)
        XCTAssertEqual(project["created_at"] as? Int64, 1_762_764_000_000)
        XCTAssertEqual(project["deleted"] as? Bool, false)
        let projectFields = try XCTUnwrap(project["fields"] as? [String: Any])
        XCTAssertNotNil(projectFields["host_id"])

        let chats = try XCTUnwrap(root["chats"] as? [String: [String: Any]])
        let chat = try XCTUnwrap(chats["9f8e7d6c"])
        XCTAssertEqual(chat["title"] as? String, "refine")
        XCTAssertEqual(chat["project_id"] as? String, "1a2b3c4d")
        XCTAssertEqual(chat["session_id"] as? String, "session-uuid")
        XCTAssertEqual(chat["updated_at"] as? Int64, 1_762_764_000_500)

        let hosts = try XCTUnwrap(root["hosts"] as? [String: [String: Any]])
        let host = try XCTUnwrap(hosts[docs.deviceID])
        XCTAssertEqual(host["kind"] as? String, "ios")
    }

    func testChatSnapshotCarriesChunksAndPerFieldStamps() throws {
        let docs = try makeDocs()
        try docs.upsertChat(id: "c1", title: "C", createdAt: 1, updatedAt: 1)
        let itemID = try docs.appendChatItem(
            "c1",
            id: "a1b2c3d4e5f60718",
            kind: "assistant",
            author: "host001",
            createdMs: 1_762_764_000_123,
            text: "hello",
            fields: ["final": .bool(true)]
        )

        let (data, vv) = try docs.syncSnapshot(docID: "chat-c1")
        XCTAssertEqual(vv, try docs.syncVV(docID: "chat-c1"))
        let root = try object(data)
        XCTAssertEqual(Set(root.keys), ["schema", "chat_id", "vv", "items"])
        XCTAssertEqual(root["chat_id"] as? String, "c1")
        let rawVV = try XCTUnwrap(root["vv"] as? [String: NSNumber])
        XCTAssertEqual(rawVV.mapValues(\.uint64Value), vv)

        let items = try XCTUnwrap(root["items"] as? [String: [String: Any]])
        let item = try XCTUnwrap(items[itemID])
        XCTAssertEqual(item["kind"] as? String, "assistant")
        XCTAssertEqual(item["author"] as? String, "host001")
        XCTAssertEqual(item["created_ms"] as? Int64, 1_762_764_000_123)
        XCTAssertNil(item["exec"])

        let chunks = try XCTUnwrap(item["text"] as? [[String: Any]])
        XCTAssertEqual(chunks.count, 1)
        XCTAssertEqual(Set(chunks[0].keys), ["device", "seq", "hlc", "text"])
        XCTAssertEqual(chunks[0]["text"] as? String, "hello")
        XCTAssertEqual(chunks[0]["device"] as? String, docs.deviceID)

        let fields = try XCTUnwrap(item["fields"] as? [String: [String: Any]])
        let final = try XCTUnwrap(fields["final"])
        XCTAssertEqual(Set(final.keys), ["value", "stamp"])
        XCTAssertEqual(final["value"] as? Bool, true)
        let stamp = try XCTUnwrap(final["stamp"] as? [String: Any])
        XCTAssertEqual(Set(stamp.keys), ["hlc", "device"])
        XCTAssertEqual(stamp["device"] as? String, docs.deviceID)
        let hlc = try XCTUnwrap(stamp["hlc"] as? [String: Any])
        XCTAssertEqual(Set(hlc.keys), ["ms", "counter"])
    }

    func testUnknownAndDeletedDocumentsAreOutsideSyncScope() throws {
        let docs = try makeDocs()
        XCTAssertNil(try docs.syncVV(docID: "chat-missing"))
        XCTAssertThrowsError(try docs.syncSnapshot(docID: "chat-missing"))
        XCTAssertThrowsError(try docs.syncSnapshot(docID: "notes"))
        XCTAssertEqual(try docs.syncDocumentIDs(), ["workspace"])

        try docs.upsertChat(id: "c1", title: "C")
        XCTAssertEqual(try docs.syncDocumentIDs(), ["workspace", "chat-c1"])
        try docs.deleteChat(id: "c1")
        XCTAssertEqual(try docs.syncDocumentIDs(), ["workspace"])
        XCTAssertNil(try docs.syncVV(docID: "chat-c1"))
    }

    // MARK: - Import acceptance

    func testWorkspaceSnapshotImportAcceptsCoveringAndRejectsStale() throws {
        let source = try makeDocs()
        try source.upsertProject(id: "p1", name: "one", path: "/p", hostID: source.deviceID, createdAt: 5)
        let (data, sourceVV) = try source.syncSnapshot(docID: "workspace")

        let receiver = try makeDocs()
        try receiver.resetWorkspace(workspaceId: source.workspaceID)
        XCTAssertEqual(try receiver.syncVV(docID: "workspace"), [:])
        try receiver.syncImportSnapshot(docID: "workspace", data: data)
        XCTAssertEqual(try receiver.syncVV(docID: "workspace"), sourceVV)
        XCTAssertEqual(receiver.workspaceSnapshot().projects["p1"]?.name, "one")

        // A receiver with an op the snapshot does not cover must not import.
        let stale = try makeDocs()
        try stale.resetWorkspace(workspaceId: source.workspaceID)
        try stale.upsertProject(id: "local", name: "kept", hostID: stale.deviceID)
        let staleVV = try stale.syncVV(docID: "workspace")
        XCTAssertThrowsError(try stale.syncImportSnapshot(docID: "workspace", data: data))
        XCTAssertEqual(try stale.syncVV(docID: "workspace"), staleVV)
        XCTAssertEqual(stale.workspaceSnapshot().projects.keys.sorted(), ["local"])
        XCTAssertNil(stale.workspaceSnapshot().projects["p1"])
    }

    func testWorkspaceSnapshotImportRejectsWrongWorkspaceID() throws {
        let source = try makeDocs()
        try source.upsertProject(id: "p1", name: "one", path: "/p", hostID: source.deviceID, createdAt: 5)
        let (data, _) = try source.syncSnapshot(docID: "workspace")

        let receiver = try makeDocs()
        let before = receiver.workspaceID
        XCTAssertThrowsError(try receiver.syncImportSnapshot(docID: "workspace", data: data))
        XCTAssertEqual(receiver.workspaceID, before)
        XCTAssertTrue(receiver.workspaceSnapshot().projects.isEmpty)
    }

    func testChatSnapshotImportAcceptsCoveringAndRejectsStale() throws {
        let source = try makeDocs()
        try source.upsertChat(id: "c1", title: "C", createdAt: 1, updatedAt: 1)
        try source.appendChatItem("c1", id: "a1", kind: "assistant", author: "host1", text: "hello")
        let (chatData, chatVV) = try source.syncSnapshot(docID: "chat-c1")

        let receiver = try makeDocs()
        try receiver.resetWorkspace(workspaceId: source.workspaceID)
        try receiver.upsertChat(id: "c1", title: "C", createdAt: 1, updatedAt: 1)
        try receiver.syncImportSnapshot(docID: "chat-c1", data: chatData)
        XCTAssertEqual(try receiver.syncVV(docID: "chat-c1"), chatVV)
        let imported = try receiver.loadChatItems("c1")
        XCTAssertEqual(imported.map(\.id), ["a1"])
        XCTAssertEqual(imported.first?.text, "hello")

        let stale = try makeDocs()
        try stale.resetWorkspace(workspaceId: source.workspaceID)
        try stale.upsertChat(id: "c1", title: "C", createdAt: 1, updatedAt: 1)
        try stale.appendChatItem("c1", id: "local", kind: "user", text: "mine")
        let staleVV = try stale.syncVV(docID: "chat-c1")
        XCTAssertThrowsError(try stale.syncImportSnapshot(docID: "chat-c1", data: chatData))
        XCTAssertEqual(try stale.syncVV(docID: "chat-c1"), staleVV)
        XCTAssertEqual(try stale.loadChatItems("c1").map(\.id), ["local"])
    }

    // MARK: - Op selection

    func testOpsSinceSelectsAndProvesContinuity() throws {
        let docs = try makeDocs()
        try docs.upsertChat(id: "c1", title: "C", createdAt: 1, updatedAt: 1)
        let itemID = try docs.appendChatItem("c1", kind: "user", text: "hi")
        let localVV = try XCTUnwrap(docs.syncVV(docID: "chat-c1"))
        XCTAssertEqual(localVV[docs.deviceID], 2)

        let (all, complete) = try docs.syncOpsSince(docID: "chat-c1", vv: [:])
        XCTAssertTrue(complete)
        XCTAssertEqual(all.map(\.seq), [1, 2])
        XCTAssertEqual(all.map(\.type), ["item.add", "item.text"])
        XCTAssertTrue(all.allSatisfy { $0.payload.id == itemID })

        let (afterOne, completeAfterOne) = try docs.syncOpsSince(
            docID: "chat-c1", vv: [docs.deviceID: 1]
        )
        XCTAssertTrue(completeAfterOne)
        XCTAssertEqual(afterOne.map(\.seq), [2])

        let (none, completeAtHead) = try docs.syncOpsSince(
            docID: "chat-c1", vv: localVV
        )
        XCTAssertTrue(completeAtHead)
        XCTAssertTrue(none.isEmpty)
    }

    func testOpsSinceReportsCompactedLogIncomplete() throws {
        // Compaction after every op truncates the applied log, exactly like
        // the Go store after its thresholds are crossed.
        let docs = try LocalDocs(
            directory: try makeDirectory(),
            now: { 1_760_000_000_000 },
            compactOpLimit: 1
        )
        try docs.upsertChat(id: "c1", title: "C", createdAt: 1, updatedAt: 1)
        try docs.appendChatItem("c1", kind: "user", text: "hi")
        let localVV = try XCTUnwrap(docs.syncVV(docID: "chat-c1"))
        XCTAssertFalse(localVV.isEmpty)

        let (ops, complete) = try docs.syncOpsSince(docID: "chat-c1", vv: [:])
        XCTAssertFalse(complete)
        XCTAssertTrue(ops.isEmpty)

        let (atHead, completeAtHead) = try docs.syncOpsSince(
            docID: "chat-c1", vv: localVV
        )
        XCTAssertTrue(completeAtHead)
        XCTAssertTrue(atHead.isEmpty)
    }

    // MARK: - Adoption journal

    func testAdoptionJournalSurvivesRestartAndRestoresOnce() throws {
        let host = try makeDocs()
        try host.upsertChat(id: "c1", title: "Host chat", createdAt: 5, updatedAt: 6)
        let directory = try makeDirectory()
        let client = try LocalDocs(directory: directory, now: { 1_760_000_000_000 })
        try client.upsertChat(id: "c1", title: "Old chat", createdAt: 1, updatedAt: 2)
        let queuedID = try client.appendChatItem(
            "c1", kind: "user", author: client.deviceID, text: "offline message"
        )
        let oldWorkspaceID = client.workspaceID

        let preserved = try client.beginWorkspaceAdoption(
            targetWorkspaceID: host.workspaceID,
            hostWorkspace: host.workspaceSnapshot()
        )
        XCTAssertEqual(preserved, 1)
        XCTAssertTrue(client.hasPendingAdoption)
        XCTAssertEqual(client.workspaceID, host.workspaceID)
        XCTAssertNotEqual(client.workspaceID, oldWorkspaceID)

        // A crash before the host snapshot arrives leaves a durable journal:
        // reopening the store still knows about the queued item.
        let reopened = try LocalDocs(directory: directory, now: { 1_760_000_000_000 })
        XCTAssertTrue(reopened.hasPendingAdoption)
        XCTAssertTrue(try reopened.loadChatItems("c1").isEmpty)

        // The reopened store registered its own device in the reset
        // workspace, so the host must acknowledge that op before its snapshot
        // covers the local vector — same handshake a session performs.
        let (localOps, complete) = try reopened.syncOpsSince(docID: "workspace", vv: [:])
        XCTAssertTrue(complete)
        try host.syncApply(docID: "workspace", ops: localOps)

        let (workspaceData, _) = try host.syncSnapshot(docID: "workspace")
        try reopened.syncImportSnapshot(docID: "workspace", data: workspaceData)
        let (chatData, chatVV) = try host.syncSnapshot(docID: "chat-c1")
        try reopened.syncImportSnapshot(docID: "chat-c1", data: chatData)
        XCTAssertEqual(try reopened.restorePendingAdoption(), 1)
        XCTAssertFalse(reopened.hasPendingAdoption)

        let items = try reopened.loadChatItems("c1")
        XCTAssertEqual(items.map(\.id), [queuedID])
        XCTAssertEqual(items.first?.text, "offline message")
        XCTAssertEqual(items.first?.author, client.deviceID)
        let restoredVV = try XCTUnwrap(reopened.syncVV(docID: "chat-c1"))
        XCTAssertGreaterThan(
            restoredVV[client.deviceID] ?? 0,
            chatVV[client.deviceID] ?? 0
        )
        XCTAssertEqual(try reopened.restorePendingAdoption(), 0)
    }

    // MARK: - Remote apply

    func testRemoteApplyIsIdempotentAndBuffersGaps() throws {
        let source = try makeDocs()
        try source.upsertChat(id: "c1", title: "C", createdAt: 1, updatedAt: 1)
        let itemID = try source.appendChatItem("c1", kind: "user", text: "hello")
        let (ops, complete) = try source.syncOpsSince(docID: "chat-c1", vv: [:])
        XCTAssertTrue(complete)
        XCTAssertEqual(ops.count, 2)

        let receiver = try makeDocs()
        try receiver.resetWorkspace(workspaceId: source.workspaceID)
        try receiver.upsertChat(id: "c1", title: "C", createdAt: 1, updatedAt: 1)

        // Reverse order: seq 2 arrives first and waits for the gap.
        try receiver.syncApply(docID: "chat-c1", ops: [ops[1]])
        XCTAssertTrue(try receiver.loadChatItems("c1").isEmpty)
        try receiver.syncApply(docID: "chat-c1", ops: [ops[0]])
        let items = try receiver.loadChatItems("c1")
        XCTAssertEqual(items.map(\.id), [itemID])
        XCTAssertEqual(items.first?.text, "hello")

        let appliedVV = try XCTUnwrap(receiver.syncVV(docID: "chat-c1"))
        XCTAssertEqual(appliedVV[source.deviceID], 2)
        try receiver.syncApply(docID: "chat-c1", ops: ops.reversed())
        XCTAssertEqual(try receiver.syncVV(docID: "chat-c1"), appliedVV)
        XCTAssertEqual(try receiver.loadChatItems("c1").count, 1)
        let (logged, _) = try receiver.syncOpsSince(docID: "chat-c1", vv: [:])
        XCTAssertEqual(logged.count, 2)
    }

    func testRemoteApplyRejectsOpsForAnotherDocument() throws {
        let docs = try makeDocs()
        try docs.upsertChat(id: "c1", title: "C")
        var payload = Payload()
        payload.id = "i1"
        payload.kind = "user"
        let op = Op(
            v: 1, doc: "chat-other", device: "d", seq: 1,
            hlc: HLC(ms: 1, counter: 0), type: "item.add", payload: payload
        )
        XCTAssertThrowsError(try docs.syncApply(docID: "chat-c1", ops: [op]))
        XCTAssertTrue(try docs.loadChatItems("c1").isEmpty)
    }

    // MARK: - Helpers

    private func makeDocs() throws -> LocalDocs {
        try LocalDocs(directory: try makeDirectory(), now: { 1_760_000_000_000 })
    }

    private func makeDirectory() throws -> URL {
        let url = FileManager.default.temporaryDirectory
            .appendingPathComponent("jijm-sync-\(UUID().uuidString)", isDirectory: true)
        try FileManager.default.createDirectory(at: url, withIntermediateDirectories: true)
        addTeardownBlock { try? FileManager.default.removeItem(at: url) }
        return url
    }

    private func object(_ data: Data) throws -> [String: Any] {
        try XCTUnwrap(JSONSerialization.jsonObject(with: data) as? [String: Any])
    }
}
