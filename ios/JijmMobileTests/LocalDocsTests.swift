import Foundation
import XCTest
@testable import JijmMobile

final class LocalDocsTests: XCTestCase {
    // MARK: - Lifecycle

    func testFirstOpenCreatesWorkspaceDeviceAndHost() throws {
        let directory = try makeDirectory()
        defer { try? FileManager.default.removeItem(at: directory) }
        let now: Int64 = 1_760_000_000_000

        let docs = try LocalDocs(directory: directory, now: { now })
        let deviceID = docs.deviceID
        let workspaceID = docs.workspaceID
        XCTAssertTrue(isHexID(deviceID))
        XCTAssertTrue(isHexID(workspaceID))
        XCTAssertTrue(FileManager.default.fileExists(
            atPath: directory.appendingPathComponent("workspace.snapshot.json").path
        ))

        let snapshot = docs.workspaceSnapshot()
        XCTAssertEqual(snapshot.workspaceId, workspaceID)
        XCTAssertEqual(snapshot.createdAt, now)
        let host = snapshot.hosts[deviceID]
        XCTAssertEqual(host?.kind, "ios")
        XCTAssertEqual(host?.lastSeenMs, now)
        XCTAssertFalse(host?.name.isEmpty ?? true)

        let deviceFile = directory.appendingPathComponent("device")
        XCTAssertEqual(
            String(decoding: try Data(contentsOf: deviceFile), as: UTF8.self),
            deviceID
        )
        XCTAssertEqual(try permissions(directory), 0o700)
        XCTAssertEqual(try permissions(deviceFile), 0o600)
        try docs.close()

        let reopened = try LocalDocs(directory: directory, now: { now + 1 })
        defer { try? reopened.close() }
        XCTAssertEqual(reopened.deviceID, deviceID)
        XCTAssertEqual(reopened.workspaceID, workspaceID)
        XCTAssertEqual(reopened.workspaceSnapshot().createdAt, now)
        XCTAssertEqual(reopened.workspaceSnapshot().hosts[deviceID]?.lastSeenMs, now)
    }

    func testCorruptWorkspaceRefusesToOpenAndKeepsFiles() throws {
        let directory = try makeDirectory()
        defer { try? FileManager.default.removeItem(at: directory) }
        let snapshotURL = directory.appendingPathComponent("workspace.snapshot.json")
        let backupURL = URL(fileURLWithPath: snapshotURL.path + ".bak")
        for url in [snapshotURL, backupURL] {
            try Data("{bad}".utf8).write(to: url, options: .atomic)
        }

        XCTAssertThrowsError(try LocalDocs(directory: directory, now: { 1 }))
        for url in [snapshotURL, backupURL] {
            XCTAssertEqual(try Data(contentsOf: url), Data("{bad}".utf8))
        }
    }

    func testUnreadableChatDocumentStaysOnDisk() throws {
        let directory = try makeDirectory()
        defer { try? FileManager.default.removeItem(at: directory) }
        let seed = try LocalDocs(directory: directory, now: { 1 })
        try seed.upsertChat(id: "c1", title: "C", createdAt: 1, updatedAt: 1)
        try seed.appendChatItem("c1", kind: "user", text: "kept")
        try seed.close()

        let snapshotURL = directory.appendingPathComponent("chat-c1.snapshot.json")
        let backupURL = URL(fileURLWithPath: snapshotURL.path + ".bak")
        for url in [snapshotURL, backupURL] {
            try Data("{bad}".utf8).write(to: url, options: .atomic)
        }

        let docs = try LocalDocs(directory: directory, now: { 2 })
        XCTAssertNotNil(docs.loadWarning)
        XCTAssertThrowsError(try docs.loadChatItems("c1"))
        try docs.close()
        for url in [snapshotURL, backupURL] {
            XCTAssertEqual(try Data(contentsOf: url), Data("{bad}".utf8))
        }
    }

    // MARK: - Project and chat metadata

    func testProjectAndChatMetadataRoundTripAndDelete() throws {
        let directory = try makeDirectory()
        defer { try? FileManager.default.removeItem(at: directory) }
        let docs = try LocalDocs(directory: directory, now: { 1_000 })
        let deviceID = docs.deviceID

        try docs.upsertProject(id: "p1", name: "one", path: "/tmp/p", hostID: deviceID, createdAt: 1_000)
        try docs.upsertProject(id: "p2", name: "other", hostID: deviceID)
        try docs.upsertChat(
            id: "c1", title: "hello", projectID: "p1",
            model: "opus", effort: "high", mode: "auto",
            createdAt: 2_000, updatedAt: 3_000
        )
        try docs.setChatSession(id: "c1", sessionID: "session-1")
        try docs.close()

        let reopened = try LocalDocs(directory: directory, now: { 2_000 })
        let project = reopened.workspaceSnapshot().projects["p1"]
        XCTAssertEqual(project?.name, "one")
        XCTAssertEqual(project?.path, "/tmp/p")
        XCTAssertEqual(project?.createdAt, 1_000)
        XCTAssertEqual(project?.hostId, deviceID)
        let chat = reopened.workspaceSnapshot().chats["c1"]
        XCTAssertEqual(chat?.title, "hello")
        XCTAssertEqual(chat?.projectId, "p1")
        XCTAssertEqual(chat?.hostId, deviceID)
        XCTAssertEqual(chat?.model, "opus")
        XCTAssertEqual(chat?.effort, "high")
        XCTAssertEqual(chat?.mode, "auto")
        XCTAssertEqual(chat?.sessionId, "session-1")
        XCTAssertEqual(chat?.createdAt, 2_000)
        XCTAssertEqual(chat?.updatedAt, 3_000)

        // Field-only rename writes only the changed field.
        try reopened.upsertProject(id: "p1", name: "two")
        let store = try DocStore(directory: directory.path)
        let last = try XCTUnwrap(try store.readWorkspaceOps().last)
        XCTAssertEqual(last.type, "project.upsert")
        XCTAssertEqual(last.payload.id, "p1")
        XCTAssertEqual(last.payload.name, "two")
        XCTAssertNil(last.payload.path)
        XCTAssertNil(last.payload.hostId)
        XCTAssertNil(last.payload.createdAt)
        let renamed = reopened.workspaceSnapshot().projects["p1"]
        XCTAssertEqual(renamed?.name, "two")
        XCTAssertEqual(renamed?.path, "/tmp/p")
        try reopened.close()

        // A chat document is removed with its workspace tombstone.
        let withChat = try LocalDocs(directory: directory, now: { 3_000 })
        let itemID = try withChat.appendChatItem("c1", kind: "user", text: "hi")
        XCTAssertFalse(itemID.isEmpty)
        try withChat.close()
        let reopenedAgain = try LocalDocs(directory: directory, now: { 4_000 })
        XCTAssertEqual(try reopenedAgain.loadChatItems("c1").count, 1)
        try reopenedAgain.close()

        let snapshotURL = directory.appendingPathComponent("chat-c1.snapshot.json")
        let backupURL = directory.appendingPathComponent("chat-c1.snapshot.json.bak")
        let opsURL = directory.appendingPathComponent("chat-c1.ops.jsonl")
        XCTAssertTrue(FileManager.default.fileExists(atPath: snapshotURL.path))
        XCTAssertTrue(FileManager.default.fileExists(atPath: backupURL.path))
        XCTAssertTrue(FileManager.default.fileExists(atPath: opsURL.path))

        let deleting = try LocalDocs(directory: directory, now: { 5_000 })
        try deleting.deleteChat(id: "c1")
        XCTAssertTrue(deleting.workspaceSnapshot().chats["c1"]?.deleted ?? false)
        XCTAssertFalse(FileManager.default.fileExists(atPath: snapshotURL.path))
        XCTAssertFalse(FileManager.default.fileExists(atPath: backupURL.path))
        XCTAssertFalse(FileManager.default.fileExists(atPath: opsURL.path))

        // A tombstone never revives.
        try deleting.upsertChat(id: "c1", title: "revive")
        XCTAssertTrue(deleting.workspaceSnapshot().chats["c1"]?.deleted ?? false)
        XCTAssertEqual(deleting.workspaceSnapshot().chats["c1"]?.title, "hello")
        try deleting.deleteProject(id: "p2")
        XCTAssertTrue(deleting.workspaceSnapshot().projects["p2"]?.deleted ?? false)
        try deleting.close()

        let final = try LocalDocs(directory: directory, now: { 6_000 })
        defer { try? final.close() }
        XCTAssertTrue(final.workspaceSnapshot().chats["c1"]?.deleted ?? false)
        XCTAssertTrue(final.workspaceSnapshot().projects["p2"]?.deleted ?? false)
        XCTAssertEqual(try final.loadChatItems("c1").count, 0)
    }

    // MARK: - Chat items

    func testChatItemsRoundTrip() throws {
        let directory = try makeDirectory()
        defer { try? FileManager.default.removeItem(at: directory) }
        let docs = try LocalDocs(directory: directory, now: { 10_000 })
        try docs.upsertChat(id: "c1", title: "items", createdAt: 1_000)

        let userID = try docs.appendChatItem("c1", kind: "user", text: "帮我修登录")
        let assistantID = try docs.appendChatItem(
            "c1", kind: "assistant", text: "我先起一个 worker。"
        )
        let toolID = try docs.appendChatItem(
            "c1", kind: "tool",
            fields: [
                "tool_name": .string("Bash"),
                "tool_detail": .string("go test ./..."),
                "tool_done": .bool(true),
                "tool_ok": .bool(true),
            ]
        )
        let noticeID = try docs.appendChatItem(
            "c1", kind: "notice", text: "命令失败",
            fields: ["is_err": .bool(true), "action": .string("retry")]
        )
        let imageID = try docs.appendChatItem(
            "c1", kind: "user",
            blobs: [BlobRef(blobId: "aabbccdd", name: "shot.png", mediaType: "image/png")]
        )
        let permissionID = try docs.appendChatItem(
            "c1", kind: "permission", text: "允许运行？",
            fields: [
                "permission_id": .int(7),
                "permission_state": .string("pending"),
            ]
        )
        try docs.setChatItemExec(
            "c1", itemID: assistantID, state: "running", hostID: docs.deviceID
        )
        try docs.setChatItemExec(
            "c1", itemID: assistantID, state: "done",
            hostID: docs.deviceID, attempt: 1
        )
        try docs.close()

        let reopened = try LocalDocs(directory: directory, now: { 20_000 })
        defer { try? reopened.close() }
        let items = try reopened.loadChatItems("c1")
        XCTAssertEqual(items.map(\.id), [
            userID, assistantID, toolID, noticeID, imageID, permissionID,
        ])
        XCTAssertEqual(items.map(\.kind), [
            "user", "assistant", "tool", "notice", "user", "permission",
        ])
        XCTAssertEqual(items[0].text, "帮我修登录")
        XCTAssertEqual(items[1].text, "我先起一个 worker。")
        XCTAssertEqual(items[1].exec?.state, "done")
        XCTAssertEqual(items[1].exec?.attempt, 1)
        XCTAssertEqual(items[1].exec?.hostId, reopened.deviceID)
        XCTAssertEqual(items[2].string("tool_name"), "Bash")
        XCTAssertEqual(items[2].string("tool_detail"), "go test ./...")
        XCTAssertEqual(items[2].bool("tool_done"), true)
        XCTAssertEqual(items[2].bool("tool_ok"), true)
        XCTAssertEqual(items[3].text, "命令失败")
        XCTAssertEqual(items[3].bool("is_err"), true)
        XCTAssertEqual(items[3].string("action"), "retry")
        XCTAssertEqual(items[4].blobs.count, 1)
        XCTAssertEqual(items[4].blobs.first?.blobId, "aabbccdd")
        XCTAssertEqual(items[4].blobs.first?.name, "shot.png")
        XCTAssertEqual(items[4].blobs.first?.mediaType, "image/png")
        XCTAssertEqual(items[5].int("permission_id"), 7)
        XCTAssertEqual(items[5].fields["permission_state"], .string("pending"))
        XCTAssertEqual(items[5].permissionState, "expired")
        XCTAssertEqual(items[5].text, "允许运行？")
        XCTAssertEqual(items[5].createdMs, 10_000)
    }

    func testTextSuffixAndNonPrefixRewrite() throws {
        let directory = try makeDirectory()
        defer { try? FileManager.default.removeItem(at: directory) }
        let docs = try LocalDocs(directory: directory, now: { 30_000 })
        let itemID = try docs.appendChatItem("c1", kind: "assistant", text: "hello")

        try docs.setChatItemText("c1", itemID: itemID, text: "hello world")
        var item = try XCTUnwrap(try docs.loadChatItems("c1").first)
        XCTAssertEqual(item.text, "hello world")
        XCTAssertEqual(item.textChunks.count, 2)
        XCTAssertEqual(item.textChunks.map(\.text), ["hello", " world"])
        XCTAssertEqual(item.textChunks[1].device, docs.deviceID)
        XCTAssertEqual(item.textChunks[1].seq, 2)
        XCTAssertNil(item.fields["text_override"])

        // A rewrite that is not a suffix appends nothing; it becomes the LWW
        // override so the old chunks are never duplicated.
        try docs.setChatItemText("c1", itemID: itemID, text: "goodbye")
        item = try XCTUnwrap(try docs.loadChatItems("c1").first)
        XCTAssertEqual(item.text, "goodbye")
        XCTAssertEqual(item.textChunks.count, 2)
        XCTAssertEqual(item.fields["text_override"], .string("goodbye"))

        try docs.setChatItemText("c1", itemID: itemID, text: "goodbye again")
        item = try XCTUnwrap(try docs.loadChatItems("c1").first)
        XCTAssertEqual(item.text, "goodbye again")
        XCTAssertEqual(item.textChunks.count, 2)
        XCTAssertEqual(item.fields["text_override"], .string("goodbye again"))
        try docs.close()

        let reopened = try LocalDocs(directory: directory, now: { 40_000 })
        defer { try? reopened.close() }
        let loaded = try XCTUnwrap(try reopened.loadChatItems("c1").first)
        XCTAssertEqual(loaded.text, "goodbye again")
        XCTAssertEqual(loaded.textChunks.count, 2)
    }

    func testChatItemExistsReportsStoredItems() throws {
        let directory = try makeDirectory()
        defer { try? FileManager.default.removeItem(at: directory) }
        let docs = try LocalDocs(directory: directory, now: { 10_000 })

        XCTAssertFalse(try docs.chatItemExists("c1", itemID: "missing"))
        let id = try docs.appendChatItem("c1", id: "i1", kind: "user", text: "hi")
        XCTAssertEqual(id, "i1")
        XCTAssertTrue(try docs.chatItemExists("c1", itemID: id))
        XCTAssertFalse(try docs.chatItemExists("c1", itemID: "other"))
        try docs.close()

        let reopened = try LocalDocs(directory: directory, now: { 20_000 })
        defer { try? reopened.close() }
        XCTAssertTrue(try reopened.chatItemExists("c1", itemID: "i1"))
    }

    func testSetChatItemFieldsSkipsUnchangedValues() throws {
        let directory = try makeDirectory()
        defer { try? FileManager.default.removeItem(at: directory) }
        let docs = try LocalDocs(directory: directory, now: { 10_000 })
        let itemID = try docs.appendChatItem("c1", kind: "tool", fields: [
            "tool_name": .string("Bash"),
            "tool_done": .bool(false),
        ])
        let store = try DocStore(directory: directory.path)
        let before = try store.readChatOps("c1").count
        XCTAssertEqual(before, 3, "item.add plus two initial fields")

        try docs.setChatItemFields("c1", itemID: itemID, fields: [
            "tool_name": .string("Bash"),
            "tool_done": .bool(false),
            "tool_ok": .bool(true),
        ])
        XCTAssertEqual(try store.readChatOps("c1").count, before + 1, "only tool_ok changed")

        try docs.setChatItemFields("c1", itemID: itemID, fields: [
            "tool_name": .string("Bash"),
            "tool_done": .bool(false),
            "tool_ok": .bool(true),
        ])
        XCTAssertEqual(
            try store.readChatOps("c1").count, before + 1,
            "a repeated snapshot must not append duplicate field ops"
        )

        let item = try XCTUnwrap(try docs.loadChatItems("c1").first)
        XCTAssertEqual(item.string("tool_name"), "Bash")
        XCTAssertEqual(item.bool("tool_done"), false)
        XCTAssertEqual(item.bool("tool_ok"), true)
        try docs.close()
    }

    // MARK: - Clock

    func testClockRollbackStillWinsAgainstOlderStamp() throws {
        let directory = try makeDirectory()
        defer { try? FileManager.default.removeItem(at: directory) }

        let future = try LocalDocs(directory: directory, now: { 5_000_000 })
        try future.upsertProject(id: "p1", name: "future", hostID: future.deviceID)
        try future.close()

        // The wall clock moves backwards. The local HLC must still sit above
        // the stamp already persisted, or this update would lose LWW.
        let rolledBack = try LocalDocs(directory: directory, now: { 1_000_000 })
        try rolledBack.upsertProject(id: "p1", name: "rollback")
        XCTAssertEqual(rolledBack.workspaceSnapshot().projects["p1"]?.name, "rollback")
        try rolledBack.close()

        let reopened = try LocalDocs(directory: directory, now: { 1_000_001 })
        defer { try? reopened.close() }
        XCTAssertEqual(reopened.workspaceSnapshot().projects["p1"]?.name, "rollback")
    }

    // MARK: - Compaction

    func testCompactionKeepsPendingOutOfOrderOps() throws {
        let directory = try makeDirectory()
        defer { try? FileManager.default.removeItem(at: directory) }
        let remote = "bbbbbbbbbbbbbbbb"

        let first = try LocalDocs(directory: directory, now: { 100_000 }, compactOpLimit: 2)
        try first.close()

        let store = try DocStore(directory: directory.path)
        let late = Op(
            v: 1, doc: "workspace", device: remote, seq: 2,
            hlc: HLC(ms: 90_000, counter: 0), type: "project.upsert",
            payload: Payload(id: "p-late", name: "late")
        )
        try store.appendWorkspaceOp(late)

        let compacting = try LocalDocs(directory: directory, now: { 100_000 }, compactOpLimit: 2)
        try compacting.upsertProject(id: "p1", name: "one", hostID: compacting.deviceID)
        try compacting.close()

        // The snapshot holds the applied state; the op log keeps only the
        // buffered out-of-order op.
        let remaining = try store.readWorkspaceOps()
        XCTAssertEqual(remaining.count, 1)
        XCTAssertEqual(remaining.first?.device, remote)
        XCTAssertEqual(remaining.first?.seq, 2)
        let snapshotURL = directory.appendingPathComponent("workspace.snapshot.json")
        XCTAssertTrue(FileManager.default.fileExists(atPath: snapshotURL.path))
        let decoder = JSONDecoder()
        decoder.keyDecodingStrategy = .convertFromSnakeCase
        let snapshot = try decoder.decode(
            WorkspaceDoc.self, from: Data(contentsOf: snapshotURL)
        )
        XCTAssertEqual(snapshot.projects["p1"]?.name, "one")
        XCTAssertNil(snapshot.projects["p-late"])

        // The missing first op arrives later; the buffered op still applies.
        let early = Op(
            v: 1, doc: "workspace", device: remote, seq: 1,
            hlc: HLC(ms: 89_000, counter: 0), type: "project.upsert",
            payload: Payload(id: "p-late", name: "first")
        )
        try store.appendWorkspaceOp(early)

        let loaded = try LocalDocs(directory: directory, now: { 100_001 }, compactOpLimit: 2)
        defer { try? loaded.close() }
        XCTAssertEqual(loaded.workspaceSnapshot().projects["p-late"]?.name, "late")
        XCTAssertEqual(loaded.workspaceSnapshot().vv[remote], 2)
    }

    func testCompactionTriggersOnByteLimit() throws {
        let directory = try makeDirectory()
        defer { try? FileManager.default.removeItem(at: directory) }
        let docs = try LocalDocs(
            directory: directory, now: { 1_000 },
            compactOpLimit: 4_096, compactByteLimit: 1
        )
        try docs.upsertProject(id: "p1", name: "one", hostID: docs.deviceID)
        let store = try DocStore(directory: directory.path)
        XCTAssertEqual(try store.readWorkspaceOps().count, 0)
        try docs.close()

        let reopened = try LocalDocs(directory: directory, now: { 2_000 })
        defer { try? reopened.close() }
        XCTAssertEqual(reopened.workspaceSnapshot().projects["p1"]?.name, "one")
    }

    // MARK: - Concurrency

    /// Sync reads the workspace id while an adoption reset may rewrite it.
    /// The read must serialize with the reset instead of observing the
    /// previous workspace while the new one is being installed.
    func testWorkspaceIDReadSerializesWithReset() throws {
        let directory = try makeDirectory()
        defer { try? FileManager.default.removeItem(at: directory) }
        let gate = ResetNowGate()
        let resetEntered = DispatchSemaphore(value: 0)
        let releaseReset = DispatchSemaphore(value: 0)
        let docs = try LocalDocs(directory: directory, now: {
            // The reset's fresh document is created while it holds the store
            // lock; parking here keeps the lock held deterministically.
            if gate.take() {
                resetEntered.signal()
                releaseReset.wait()
            }
            return 1_760_000_000_000
        })
        defer { try? docs.close() }

        let newID = "0123456789abcdef"
        XCTAssertNotEqual(docs.workspaceID, newID)

        gate.arm()
        let resetFinished = expectation(description: "workspace reset finished")
        DispatchQueue.global().async {
            try? docs.resetWorkspace(workspaceId: newID)
            resetFinished.fulfill()
        }
        XCTAssertEqual(resetEntered.wait(timeout: .now() + 2), .success)

        let observed = LockedStringBox()
        let readFinished = DispatchSemaphore(value: 0)
        DispatchQueue.global().async {
            observed.set(docs.workspaceID)
            readFinished.signal()
        }
        let returnedWhileLocked =
            readFinished.wait(timeout: .now() + 0.5) == .success
        releaseReset.signal()
        if !returnedWhileLocked {
            XCTAssertEqual(readFinished.wait(timeout: .now() + 2), .success)
        }
        wait(for: [resetFinished], timeout: 2)
        XCTAssertFalse(
            returnedWhileLocked,
            "a workspace id read must wait for the reset lock"
        )
        XCTAssertEqual(observed.get(), newID)
    }

    /// The explicit repair reset backs up the sync documents, drops a pending
    /// adoption journal and starts a fresh workspace with a local host row.
    func testResetForRepairBacksUpAndStartsFreshWorkspace() throws {
        let directory = try makeDirectory()
        defer { try? FileManager.default.removeItem(at: directory) }
        let seed = try LocalDocs(directory: directory, now: { 1_760_000_000_000 })
        try seed.upsertChat(id: "c1", title: "Old", createdAt: 1, updatedAt: 1)
        try seed.appendChatItem("c1", kind: "user", text: "kept in backup")
        try seed.close()

        let docs = try LocalDocs(directory: directory, now: { 1_760_000_000_000 })
        let deviceID = docs.deviceID
        let oldWorkspaceID = docs.workspaceID
        let pendingURL = directory.appendingPathComponent("adoption-pending.json")
        try Data("{}".utf8).write(to: pendingURL)

        let backup = try XCTUnwrap(try docs.resetForRepair())
        defer { try? FileManager.default.removeItem(at: backup) }
        XCTAssertTrue(backup.lastPathComponent.hasPrefix("jijm-repair-backup-"))
        XCTAssertTrue(FileManager.default.fileExists(atPath: backup.path))

        let snapshotData = try Data(
            contentsOf: backup.appendingPathComponent("workspace.snapshot.json")
        )
        let snapshot = try XCTUnwrap(
            try JSONSerialization.jsonObject(with: snapshotData) as? [String: Any]
        )
        XCTAssertEqual(
            snapshot["workspace_id"] as? String, oldWorkspaceID,
            "the backup holds the workspace that was replaced"
        )
        for name in [
            "workspace.ops.jsonl",
            "chat-c1.snapshot.json",
            "chat-c1.ops.jsonl",
            "adoption-pending.json",
        ] {
            XCTAssertTrue(
                FileManager.default.fileExists(atPath: backup.appendingPathComponent(name).path),
                "backup must include \(name)"
            )
        }

        let newWorkspaceID = docs.workspaceID
        XCTAssertNotEqual(newWorkspaceID, oldWorkspaceID)
        XCTAssertTrue(isHexID(newWorkspaceID))
        XCTAssertEqual(docs.deviceID, deviceID, "the device file must stay")
        XCTAssertTrue(docs.workspaceSnapshot().chats.isEmpty)
        XCTAssertNotNil(
            docs.workspaceSnapshot().hosts[deviceID],
            "a repair reset reseeds the phone's own host row"
        )
        XCTAssertFalse(FileManager.default.fileExists(atPath: pendingURL.path))
        XCTAssertFalse(FileManager.default.fileExists(
            atPath: directory.appendingPathComponent("chat-c1.snapshot.json").path
        ))
        XCTAssertFalse(FileManager.default.fileExists(
            atPath: directory.appendingPathComponent("chat-c1.ops.jsonl").path
        ))
        try docs.close()

        let reopened = try LocalDocs(directory: directory, now: { 1_760_000_000_001 })
        defer { try? reopened.close() }
        XCTAssertEqual(reopened.workspaceID, newWorkspaceID)
        XCTAssertNotNil(reopened.workspaceSnapshot().hosts[deviceID])
        XCTAssertTrue(reopened.workspaceSnapshot().chats.isEmpty)
    }

    // MARK: - Retained remote deletions

    /// A chat deleted by another device keeps its local document and gains a
    /// sidecar record; reopening the store must not prune either.
    func testRemoteDeleteRetainsReadableLocalCopy() throws {
        let directory = try makeDirectory()
        defer { try? FileManager.default.removeItem(at: directory) }
        let docs = try LocalDocs(directory: directory, now: { 1_760_000_000_000 })
        try docs.upsertProject(id: "p1", name: "jijm", hostID: docs.deviceID, createdAt: 1)
        try docs.upsertChat(
            id: "c1", title: "Remote deleted", projectID: "p1",
            createdAt: 10, updatedAt: 20
        )
        try docs.appendChatItem("c1", kind: "user", text: "still here")

        try docs.syncApply(docID: "workspace", ops: [remoteDeleteOp(chatID: "c1")])

        XCTAssertEqual(try docs.loadChatItems("c1").map(\.text), ["still here"])
        let retained = try XCTUnwrap(docs.retainedChats().first)
        XCTAssertEqual(retained.id, "c1")
        XCTAssertEqual(retained.title, "Remote deleted")
        XCTAssertEqual(retained.projectName, "jijm")
        XCTAssertEqual(retained.createdMs, 10)
        XCTAssertEqual(retained.updatedMs, 20)
        XCTAssertEqual(retained.deletedAt, 2_000)
        XCTAssertEqual(retained.deletedBy, "ffffffffffffffff")
        XCTAssertTrue(docs.isRetained(id: "c1"))
        XCTAssertTrue(FileManager.default.fileExists(
            atPath: directory.appendingPathComponent("retained-deletions.json").path
        ))
        try docs.close()

        let reopened = try LocalDocs(directory: directory, now: { 1_760_000_000_001 })
        XCTAssertTrue(reopened.isRetained(id: "c1"))
        XCTAssertEqual(reopened.retainedChats().count, 1)
        XCTAssertEqual(try reopened.loadChatItems("c1").first?.text, "still here")
        try reopened.close()
    }

    /// A damaged sidecar must not cost the readable copy: reopening rebuilds
    /// the records from remote tombstones and rewrites a valid sidecar.
    func testCorruptRetainedSidecarRecoversReadableCopies() throws {
        let directory = try makeDirectory()
        defer { try? FileManager.default.removeItem(at: directory) }
        let seed = try LocalDocs(directory: directory, now: { 1_760_000_000_000 })
        try seed.upsertChat(id: "c1", title: "C", createdAt: 1, updatedAt: 2)
        try seed.appendChatItem("c1", kind: "user", text: "kept")
        try seed.syncApply(docID: "workspace", ops: [remoteDeleteOp(chatID: "c1")])
        XCTAssertTrue(seed.isRetained(id: "c1"))
        try seed.close()

        let sidecar = directory.appendingPathComponent("retained-deletions.json")
        XCTAssertTrue(FileManager.default.fileExists(atPath: sidecar.path))
        try Data("not a sidecar".utf8).write(to: sidecar, options: .atomic)

        let docs = try LocalDocs(directory: directory, now: { 1_760_000_000_001 })
        defer { try? docs.close() }

        XCTAssertTrue(docs.isRetained(id: "c1"))
        let retained = try XCTUnwrap(docs.retainedChats().first)
        XCTAssertEqual(retained.id, "c1")
        XCTAssertEqual(retained.deletedBy, "ffffffffffffffff")
        XCTAssertEqual(retained.deletedAt, 2_000)
        XCTAssertEqual(try docs.loadChatItems("c1").first?.text, "kept")
        for name in [
            "chat-c1.snapshot.json",
            "chat-c1.ops.jsonl",
        ] {
            XCTAssertTrue(
                FileManager.default.fileExists(
                    atPath: directory.appendingPathComponent(name).path
                ),
                name
            )
        }

        let data = try Data(contentsOf: sidecar)
        let object = try XCTUnwrap(
            try JSONSerialization.jsonObject(with: data) as? [String: Any]
        )
        XCTAssertEqual(object["version"] as? Int, 1)
        let chats = try XCTUnwrap(object["chats"] as? [[String: Any]])
        XCTAssertEqual(chats.count, 1)
        XCTAssertEqual(chats.first?["id"] as? String, "c1")
    }

    /// The explicit clear drops the sidecar and the local document, and writes
    /// no new sync op: the tombstone is already in the CRDT.
    func testClearRetainedChatRemovesSidecarAndDocuments() throws {
        let directory = try makeDirectory()
        defer { try? FileManager.default.removeItem(at: directory) }
        let docs = try LocalDocs(directory: directory, now: { 1_760_000_000_000 })
        try docs.upsertChat(id: "c1", title: "C", createdAt: 1, updatedAt: 2)
        try docs.appendChatItem("c1", kind: "user", text: "kept")
        try docs.syncApply(docID: "workspace", ops: [remoteDeleteOp(chatID: "c1")])
        let vvBefore = try docs.syncVV(docID: "workspace")

        try docs.clearRetainedChat(id: "c1")

        XCTAssertTrue(docs.retainedChats().isEmpty)
        XCTAssertFalse(docs.isRetained(id: "c1"))
        XCTAssertFalse(FileManager.default.fileExists(
            atPath: directory.appendingPathComponent("retained-deletions.json").path
        ))
        for name in [
            "chat-c1.snapshot.json",
            "chat-c1.snapshot.json.bak",
            "chat-c1.ops.jsonl",
        ] {
            XCTAssertFalse(
                FileManager.default.fileExists(
                    atPath: directory.appendingPathComponent(name).path
                ),
                name
            )
        }
        XCTAssertTrue(try docs.loadChatItems("c1").isEmpty)
        XCTAssertEqual(try docs.syncVV(docID: "workspace"), vvBefore)
        try docs.close()
    }

    /// This phone's own delete stays the existing immediate removal; it never
    /// creates a retained copy.
    func testLocalDeleteDoesNotRetain() throws {
        let directory = try makeDirectory()
        defer { try? FileManager.default.removeItem(at: directory) }
        let docs = try LocalDocs(directory: directory, now: { 1_760_000_000_000 })
        try docs.upsertChat(id: "c1", title: "Mine", createdAt: 1, updatedAt: 2)
        try docs.appendChatItem("c1", kind: "user", text: "mine")

        try docs.deleteChat(id: "c1")

        XCTAssertTrue(docs.retainedChats().isEmpty)
        XCTAssertFalse(docs.isRetained(id: "c1"))
        try docs.close()
    }

    /// Adoption resets the workspace but a retained read-only copy must not
    /// block it and must survive it.
    func testAdoptionPreservesRetainedChat() throws {
        let directory = try makeDirectory()
        defer { try? FileManager.default.removeItem(at: directory) }
        let docs = try LocalDocs(directory: directory, now: { 1_760_000_000_000 })
        try docs.upsertChat(id: "c1", title: "C", createdAt: 1, updatedAt: 2)
        try docs.appendChatItem("c1", kind: "user", text: "kept")
        try docs.syncApply(docID: "workspace", ops: [remoteDeleteOp(chatID: "c1")])

        let target = "1111111111111111"
        let hostWorkspace = WorkspaceDoc(workspaceId: target, createdAt: 1)
        let preserved = try docs.beginWorkspaceAdoption(
            targetWorkspaceID: target,
            hostWorkspace: hostWorkspace
        )

        XCTAssertEqual(preserved, 0, "a retained copy is not an authored item")
        XCTAssertEqual(docs.workspaceID, target)
        XCTAssertTrue(docs.isRetained(id: "c1"))
        XCTAssertEqual(try docs.loadChatItems("c1").first?.text, "kept")
        XCTAssertTrue(FileManager.default.fileExists(
            atPath: directory.appendingPathComponent("retained-deletions.json").path
        ))
        try docs.close()
    }

    /// The explicit repair reset is allowed to drop retained copies, but its
    /// backup must include the sidecar.
    func testResetForRepairBacksUpAndClearsRetainedChats() throws {
        let directory = try makeDirectory()
        defer { try? FileManager.default.removeItem(at: directory) }
        let docs = try LocalDocs(directory: directory, now: { 1_760_000_000_000 })
        try docs.upsertChat(id: "c1", title: "C", createdAt: 1, updatedAt: 2)
        try docs.appendChatItem("c1", kind: "user", text: "kept")
        try docs.syncApply(docID: "workspace", ops: [remoteDeleteOp(chatID: "c1")])

        let backup = try XCTUnwrap(try docs.resetForRepair())
        defer { try? FileManager.default.removeItem(at: backup) }

        XCTAssertTrue(FileManager.default.fileExists(
            atPath: backup.appendingPathComponent("retained-deletions.json").path
        ))
        XCTAssertTrue(docs.retainedChats().isEmpty)
        XCTAssertFalse(docs.isRetained(id: "c1"))
        XCTAssertFalse(FileManager.default.fileExists(
            atPath: directory.appendingPathComponent("retained-deletions.json").path
        ))
        XCTAssertFalse(FileManager.default.fileExists(
            atPath: directory.appendingPathComponent("chat-c1.ops.jsonl").path
        ))
        try docs.close()
    }

    /// A snapshot can turn a live row into a tombstone without an observable
    /// op; that path also retains the local document.
    func testWorkspaceSnapshotImportRetainsLiveToDeletedChat() throws {
        let sourceDirectory = try makeDirectory()
        let receiverDirectory = try makeDirectory()
        defer {
            try? FileManager.default.removeItem(at: sourceDirectory)
            try? FileManager.default.removeItem(at: receiverDirectory)
        }
        let source = try LocalDocs(directory: sourceDirectory, now: { 1_760_000_000_000 })
        try source.upsertChat(id: "c1", title: "Snapshot chat", createdAt: 5, updatedAt: 6)
        try source.appendChatItem("c1", kind: "user", text: "snapshot kept")

        let receiver = try LocalDocs(
            directory: receiverDirectory, now: { 1_760_000_000_000 }
        )
        try receiver.resetWorkspace(workspaceId: source.workspaceID)
        let (workspaceData, _) = try source.syncSnapshot(docID: "workspace")
        try receiver.syncImportSnapshot(docID: "workspace", data: workspaceData)
        let (chatData, _) = try source.syncSnapshot(docID: "chat-c1")
        try receiver.syncImportSnapshot(docID: "chat-c1", data: chatData)
        XCTAssertTrue(try receiver.loadChatItems("c1").map(\.text) == ["snapshot kept"])

        try source.deleteChat(id: "c1")
        let (deletedData, _) = try source.syncSnapshot(docID: "workspace")
        try receiver.syncImportSnapshot(docID: "workspace", data: deletedData)

        let retained = try XCTUnwrap(receiver.retainedChats().first)
        XCTAssertEqual(retained.id, "c1")
        XCTAssertEqual(retained.deletedBy, "", "a snapshot has no deleting device")
        XCTAssertEqual(try receiver.loadChatItems("c1").first?.text, "snapshot kept")
        try source.close()
        try receiver.close()
    }

    private func remoteDeleteOp(
        chatID: String, device: String = "ffffffffffffffff"
    ) -> Op {
        var payload = Payload()
        payload.id = chatID
        return Op(
            v: 1, doc: "workspace", device: device, seq: 1,
            hlc: HLC(ms: 2_000, counter: 0), type: "chat.delete", payload: payload
        )
    }

    // MARK: - Helpers

    private func makeDirectory() throws -> URL {
        let url = FileManager.default.temporaryDirectory
            .appendingPathComponent("jijm-localdocs-\(UUID().uuidString)", isDirectory: true)
        try FileManager.default.createDirectory(at: url, withIntermediateDirectories: true)
        return url
    }

    private func permissions(_ url: URL) throws -> Int {
        let attributes = try FileManager.default.attributesOfItem(atPath: url.path)
        return (attributes[.posixPermissions] as? NSNumber)?.intValue ?? -1
    }

    private func isHexID(_ value: String) -> Bool {
        value.count == 16 && value.utf8.allSatisfy {
            ($0 >= 0x30 && $0 <= 0x39) || ($0 >= 0x61 && $0 <= 0x66)
        }
    }

    /// A batched write is visible to document reads before it reaches disk,
    /// and the whole batch survives a reopen as one ordered log.
    func testBatchedWritesStayVisibleAndPersistInOrder() throws {
        let directory = try makeDirectory()
        defer { try? FileManager.default.removeItem(at: directory) }
        let docs = try LocalDocs(directory: directory, now: { 1_760_000_000_000 })
        try docs.upsertChat(id: "c1", title: "C", createdAt: 1, updatedAt: 1)
        let before = try docs.syncOpsSince(docID: "chat-c1", vv: [:]).ops.count

        try docs.withBatchedWrites {
            try docs.appendChatItem("c1", kind: "user", text: "one")
            try docs.appendChatItem("c1", kind: "assistant", text: "two")
            XCTAssertEqual(
                try docs.loadChatItems("c1").map(\.text), ["one", "two"],
                "the applied document is visible inside the batch"
            )
            XCTAssertEqual(
                try docs.syncOpsSince(docID: "chat-c1", vv: [:]).ops.count,
                before + 4,
                "reads merge the buffered ops with the log"
            )
        }

        XCTAssertEqual(try docs.loadChatItems("c1").map(\.text), ["one", "two"])
        XCTAssertEqual(
            try docs.syncOpsSince(docID: "chat-c1", vv: [:]).ops.count,
            before + 4
        )
        try docs.close()

        let reopened = try LocalDocs(directory: directory, now: { 1_760_000_000_001 })
        XCTAssertEqual(try reopened.loadChatItems("c1").map(\.text), ["one", "two"])
        try reopened.close()
    }
}

/// One-shot flag: the injected clock parks the first reset inside the store
/// lock, then behaves normally.
private final class ResetNowGate: @unchecked Sendable {
    private let lock = NSLock()
    private var armed = false

    func arm() {
        lock.lock()
        armed = true
        lock.unlock()
    }

    func take() -> Bool {
        lock.lock()
        defer { lock.unlock() }
        let value = armed
        armed = false
        return value
    }
}

private final class LockedStringBox: @unchecked Sendable {
    private let lock = NSLock()
    private var value: String?

    func set(_ new: String) {
        lock.lock()
        value = new
        lock.unlock()
    }

    func get() -> String? {
        lock.lock()
        defer { lock.unlock() }
        return value
    }
}
