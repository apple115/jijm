import Foundation
import XCTest
@testable import JijmMobile

final class ProjectionOutboxTests: XCTestCase {
    private var root: URL!

    override func setUp() async throws {
        root = FileManager.default.temporaryDirectory
            .appendingPathComponent("jijm-projection-\(UUID().uuidString)", isDirectory: true)
        try FileManager.default.createDirectory(at: root, withIntermediateDirectories: true)
    }

    override func tearDown() async throws {
        try? FileManager.default.removeItem(at: root)
    }

    private func makeDocs(_ directory: URL? = nil) throws -> LocalDocs {
        try LocalDocs(
            directory: directory ?? root.appendingPathComponent("docs", isDirectory: true),
            now: { 1_000 }
        )
    }

    private func payload(
        _ id: String,
        _ kind: String,
        _ text: String
    ) -> ChatItemPayload {
        ChatItemPayload(id: id, kind: kind, text: text)
    }

    func testSnapshotReplaceAndDeltaMergeKeepHostOrder() throws {
        let docs = try makeDocs()
        try docs.upsertChat(id: "c1", title: "C", hostID: "hhhhhhhhhhhhhhhh")
        try docs.replaceChatItems(
            chatID: "c1",
            items: [payload("i1", "user", "one"), payload("i2", "assistant", "two")],
            createdMs: 10
        )
        XCTAssertEqual(try docs.loadChatItems("c1").map(\.id), ["i1", "i2"])

        try docs.mergeChatItems(
            chatID: "c1",
            items: [payload("i2", "assistant", "two revised"), payload("i3", "user", "three")],
            removed: [],
            createdMs: 11
        )
        let merged = try docs.loadChatItems("c1")
        XCTAssertEqual(merged.map(\.id), ["i1", "i2", "i3"])
        XCTAssertEqual(merged.map(\.text), ["one", "two revised", "three"])

        try docs.mergeChatItems(
            chatID: "c1",
            items: [],
            removed: ["i2"],
            createdMs: 12
        )
        XCTAssertEqual(try docs.loadChatItems("c1").map(\.id), ["i1", "i3"])
        try docs.close()

        let reopened = try makeDocs()
        XCTAssertEqual(try reopened.loadChatItems("c1").map(\.id), ["i1", "i3"])
        try reopened.close()
    }

    func testOfflineUserMessageLivesInOutboxAcrossReopen() throws {
        let docs = try makeDocs()
        try docs.upsertChat(id: "c1", title: "C", hostID: "hhhhhhhhhhhhhhhh")
        let image = Data("picture-bytes".utf8)
        let blobID = try docs.blobs.put(image)
        let itemID = try docs.appendChatItem(
            "c1",
            kind: "user",
            author: docs.deviceID,
            text: "offline hello",
            blobs: [BlobRef(blobId: blobID, name: "shot.png", mediaType: "image/png")]
        )
        XCTAssertTrue(itemID.hasPrefix("outbox:"))

        let stored = try docs.loadChatItems("c1")
        XCTAssertEqual(stored.count, 1)
        XCTAssertEqual(stored[0].id, itemID)
        XCTAssertEqual(stored[0].text, "offline hello")
        XCTAssertEqual(stored[0].outboxState, OutboxState.queued)
        XCTAssertEqual(stored[0].blobs.first?.blobId, blobID)
        XCTAssertEqual(try docs.queuedMessages(chatIDs: ["c1"]).map(\.itemID), [itemID])
        XCTAssertTrue(docs.hasPendingLocal("c1") == true)
        XCTAssertTrue(docs.indexedPendingBlobIDs().contains(blobID))
        try docs.close()

        let reopened = try makeDocs()
        let restored = try reopened.loadChatItems("c1")
        XCTAssertEqual(restored.first?.id, itemID)
        XCTAssertEqual(restored.first?.text, "offline hello")
        XCTAssertEqual(reopened.queuedMessages().map(\.itemID), [itemID])
        try reopened.close()
    }

    func testSentOutboxIsReconciledByHostEcho() throws {
        let docs = try makeDocs()
        try docs.upsertChat(id: "c1", title: "C", hostID: "hhhhhhhhhhhhhhhh")
        let itemID = try docs.appendChatItem(
            "c1", kind: "user", author: docs.deviceID, text: "hello host"
        )
        let entry = try XCTUnwrap(docs.queuedMessages(chatIDs: ["c1"]).first)
        try docs.markOutboxSent(entry.id)
        XCTAssertFalse(docs.queuedMessages(chatIDs: ["c1"]).contains { $0.id == entry.id })

        let echoed = docs.reconcileOutboxEcho(chatID: "c1", items: [
            payload("host-row", "user", "hello host")
        ])
        XCTAssertEqual(echoed, [itemID])

        try docs.replaceChatItems(
            chatID: "c1",
            items: [payload("host-row", "user", "hello host")],
            createdMs: 20
        )
        let stored = try docs.loadChatItems("c1")
        XCTAssertEqual(stored.map(\.id), ["host-row"])
        XCTAssertNil(stored.first?.outboxState)
        XCTAssertTrue(try docs.loadChatItems("c1").allSatisfy { $0.outboxState == nil })
        try docs.close()
    }

    func testMarkingOutboxErrorSurfacesFailedStatus() throws {
        let docs = try makeDocs()
        try docs.upsertChat(id: "c1", title: "C", hostID: "hhhhhhhhhhhhhhhh")
        let itemID = try docs.appendChatItem(
            "c1", kind: "user", author: docs.deviceID, text: "nope"
        )
        let entry = try XCTUnwrap(docs.queuedMessages(chatIDs: ["c1"]).first)
        try docs.markOutboxError(entry.id, error: "主机拒绝了这条消息")

        let stored = try XCTUnwrap(try docs.loadChatItems("c1").first)
        XCTAssertEqual(stored.id, itemID)
        XCTAssertEqual(stored.exec?.state, "error")
        XCTAssertEqual(stored.exec?.error, "主机拒绝了这条消息")
        XCTAssertFalse(docs.hasPendingLocal("c1") == true)
        try docs.close()
    }

    func testDeleteChatDropsItemsAndOutbox() throws {
        let docs = try makeDocs()
        try docs.upsertChat(id: "c1", title: "C", hostID: "hhhhhhhhhhhhhhhh")
        try docs.replaceChatItems(
            chatID: "c1", items: [payload("i1", "assistant", "hi")], createdMs: 1
        )
        _ = try docs.appendChatItem(
            "c1", kind: "user", author: docs.deviceID, text: "queued"
        )
        try docs.deleteChat(id: "c1")
        XCTAssertTrue(try docs.loadChatItems("c1").isEmpty)
        XCTAssertTrue(docs.queuedMessages().isEmpty)
        XCTAssertTrue(docs.workspaceSnapshot().chats["c1"]?.deleted == true)
        try docs.close()
    }

    func testLegacySnapshotImportMaterializesTextAndRows() throws {
        let directory = root.appendingPathComponent("docs", isDirectory: true)
        try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: true)
        let workspace = """
        {"schema":1,"workspace_id":"1111111111111111","created_at":5,
         "projects":{"p1":{"name":"Legacy","host_id":"hhhhhhhhhhhhhhhh","path":"/tmp/p1","created_at":1,"deleted":false}},
         "chats":{"c1":{"title":"Legacy chat","project_id":"p1","host_id":"hhhhhhhhhhhhhhhh","model":"sonnet","effort":"high","mode":"","session_id":"s1","created_at":1,"updated_at":2,"auto_title":false,"deleted":false}},
         "hosts":{"hhhhhhhhhhhhhhhh":{"name":"Mac","kind":"macos","last_seen_ms":9}},
         "terminal_presets":{"tp1":{"name":"agy","command":"agy","created_at":3,"deleted":false}},
         "vv":{}}
        """
        try Data(workspace.utf8).write(
            to: directory.appendingPathComponent("workspace.snapshot.json")
        )
        let chat = """
        {"schema":1,"chat_id":"c1","vv":{},"items":{
         "i2":{"kind":"assistant","author":"hhhhhhhhhhhhhhhh","hlc":{"ms":20,"counter":0},"created_ms":20,
               "text":[{"device":"h","seq":1,"hlc":{"ms":20,"counter":0},"text":" world"}],
               "fields":{"tool_name":{"value":"run","stamp":{"hlc":{"ms":20,"counter":0},"device":"h"}}}},
         "i1":{"kind":"user","author":"hhhhhhhhhhhhhhhh","hlc":{"ms":10,"counter":0},"created_ms":10,
               "text":[{"device":"h","seq":1,"hlc":{"ms":10,"counter":0},"text":"hello"}]}
        }}
        """
        try Data(chat.utf8).write(
            to: directory.appendingPathComponent("chat-c1.snapshot.json")
        )

        let docs = try makeDocs(directory)
        XCTAssertEqual(docs.workspaceID, "1111111111111111")
        let snapshot = docs.workspaceSnapshot()
        XCTAssertEqual(snapshot.chats["c1"]?.title, "Legacy chat")
        XCTAssertEqual(snapshot.projects["p1"]?.name, "Legacy")
        XCTAssertEqual(snapshot.hosts["hhhhhhhhhhhhhhhh"]?.name, "Mac")
        XCTAssertEqual(snapshot.terminalPresets?["tp1"]?.command, "agy")

        let items = try docs.loadChatItems("c1")
        XCTAssertEqual(items.map(\.id), ["i1", "i2"])
        XCTAssertEqual(items.map(\.text), ["hello", " world"])
        XCTAssertEqual(items[1].string("tool_name"), "run")
        try docs.close()

        let reopened = try makeDocs(directory)
        XCTAssertEqual(try reopened.loadChatItems("c1").map(\.text), ["hello", " world"])
        try reopened.close()
    }

    func testMergeChatItemsDropsStaleStreamRowsAndMigrationRepairsCache() throws {
        let directory = root.appendingPathComponent("docs", isDirectory: true)
        let docs = try makeDocs(directory)
        try docs.upsertChat(id: "c1", title: "C", hostID: "hhhhhhhhhhhhhhhh")
        try docs.replaceChatItems(
            chatID: "c1",
            items: [
                payload("0000000000000001", "assistant", "older"),
                payload("as:m1:0", "assistant", "finished"),
                payload("as:m2:0", "assistant", "live")
            ],
            createdMs: 10
        )

        try docs.mergeChatItems(
            chatID: "c1",
            items: [
                payload("0000000000000002", "assistant", "final"),
                payload("as:m2:0", "assistant", "live updated")
            ],
            removed: [],
            dropStaleStreamRows: true,
            createdMs: 11
        )
        XCTAssertEqual(
            try docs.loadChatItems("c1").map(\.id),
            ["0000000000000001", "as:m2:0", "0000000000000002"]
        )
        try docs.close()

        let store = try ProjectionStore(directory: directory)
        try store.saveChatItems(
            chatID: "c1",
            items: [
                CachedChatItem(
                    id: "0000000000000001",
                    kind: "assistant",
                    author: "host",
                    createdMs: 1,
                    text: "kept",
                    fields: [:],
                    blobs: [],
                    exec: nil
                ),
                CachedChatItem(
                    id: "as:old:0",
                    kind: "assistant",
                    author: "host",
                    createdMs: 2,
                    text: "stale",
                    fields: [:],
                    blobs: [],
                    exec: nil
                )
            ]
        )
        try store.setMeta(ProjectionStore.streamRowRepairKey, "0")
        store.close()

        let repaired = try makeDocs(directory)
        XCTAssertEqual(repaired.repairedStreamRowChatIDs, ["c1"])
        XCTAssertEqual(try repaired.loadChatItems("c1").map(\.id), ["0000000000000001"])
        try repaired.close()

        let reopenedAgain = try makeDocs(directory)
        XCTAssertTrue(reopenedAgain.repairedStreamRowChatIDs.isEmpty)
        try reopenedAgain.close()
    }
}
