import Foundation
import XCTest
@testable import JijmMobile

final class DocStoreTests: XCTestCase {
    func testSnapshotOpsAndCompaction() throws {
        try workspaceRoundTrip()
        try chatRoundTrip()
        try backup()
        try appendAfterPartialTail()
        try compactPreservesPending()
        try missingSnapshotRebuildsFromOps()
        try corruptSnapshotWithoutBackupIsRefused()
        try corruptSnapshotAndBackupAreRefused()
        try corruptChatSnapshotAndBackupIsRefused()
        try backupFallback()
        try unreadableFilesThrow()
    }

    private func workspaceRoundTrip() throws {
        let directory = try makeDirectory()
        defer { try? FileManager.default.removeItem(at: directory) }
        let store = try DocStore(directory: directory.path)

        var workspace = WorkspaceDoc(workspaceId: "ws", createdAt: 1000)
        let op1 = makeOp(
            doc: "workspace", device: "a", seq: 1, hlc: HLC(ms: 100, counter: 0),
            type: "project.upsert",
            payload: Payload(id: "p1", hostId: "h1", name: "one", path: "/tmp/p", createdAt: 1000)
        )
        try workspace.apply(op1)
        try store.saveWorkspace(workspace)
        try store.appendWorkspaceOp(op1)

        let op2 = makeOp(
            doc: "workspace", device: "a", seq: 2, hlc: HLC(ms: 101, counter: 0),
            type: "project.upsert",
            payload: Payload(id: "p1", name: "two")
        )
        try workspace.apply(op2)
        try store.appendWorkspaceOp(op2)

        var loaded = try store.loadWorkspace()
        XCTAssertEqual(loaded.projects["p1"]?.name, "two")
        XCTAssertEqual(loaded.vv["a"], UInt64(2))

        let opsURL = directory.appendingPathComponent("workspace.ops.jsonl")
        let opsData = try Data(contentsOf: opsURL)
        try Data(opsData.dropLast(5)).write(to: opsURL, options: .atomic)
        XCTAssertEqual(try store.readWorkspaceOps().count, 1)

        loaded = try store.loadWorkspace()
        XCTAssertEqual(loaded.projects["p1"]?.name, "one")

        let bad = try encodeOp(op1) + "\n{bad}\n" + encodeOp(op2) + "\n"
        try Data(bad.utf8).write(to: opsURL, options: .atomic)
        XCTAssertThrowsError(try store.readWorkspaceOps())
    }

    private func chatRoundTrip() throws {
        let directory = try makeDirectory()
        defer { try? FileManager.default.removeItem(at: directory) }
        let store = try DocStore(directory: directory.path)

        var chat = ChatDoc(chatId: "c1")
        let op1 = makeOp(
            doc: "chat-c1", device: "a", seq: 1, hlc: HLC(ms: 100, counter: 0),
            type: "item.add",
            payload: Payload(id: "i1", kind: "user", author: "a", createdMs: 1000)
        )
        try chat.apply(op1)
        try store.saveChat(chat)
        try store.appendChatOp("c1", op1)

        let op2 = makeOp(
            doc: "chat-c1", device: "a", seq: 2, hlc: HLC(ms: 101, counter: 0),
            type: "item.text",
            payload: Payload(id: "i1", hlc: HLC(ms: 101, counter: 0), device: "a", seq: 1, text: "hello")
        )
        try chat.apply(op2)
        try store.appendChatOp("c1", op2)

        let oldOps = try store.readChatOps("c1")
        XCTAssertEqual(oldOps.count, 2)

        var loaded = try store.loadChat("c1")
        XCTAssertEqual(loaded.items["i1"]?.materializedText(), "hello")
        XCTAssertEqual(loaded.vv["a"], UInt64(2))

        let opsURL = directory.appendingPathComponent("chat-c1.ops.jsonl")
        let opsData = try Data(contentsOf: opsURL)
        try Data(opsData.dropLast(5)).write(to: opsURL, options: .atomic)
        loaded = try store.loadChat("c1")
        XCTAssertEqual(loaded.items["i1"]?.materializedText(), "")

        try store.compactChat(chat)
        XCTAssertEqual(try store.readChatOps("c1").count, 0)
        loaded = try store.loadChat("c1")
        for op in oldOps {
            try loaded.apply(op)
        }
        XCTAssertEqual(loaded.items["i1"]?.materializedText(), "hello")
        XCTAssertEqual(loaded.vv["a"], UInt64(2))
    }

    private func backup() throws {
        let directory = try makeDirectory()
        defer { try? FileManager.default.removeItem(at: directory) }
        let store = try DocStore(directory: directory.path)

        var workspace = WorkspaceDoc(workspaceId: "ws", createdAt: 1000)
        let op = makeOp(
            doc: "workspace", device: "a", seq: 1, hlc: HLC(ms: 100, counter: 0),
            type: "project.upsert",
            payload: Payload(id: "p1", hostId: "h1", name: "one", path: "/tmp/p", createdAt: 1000)
        )
        try workspace.apply(op)
        try store.saveWorkspace(workspace)

        var updated = workspace.snapshot()
        updated.projects["p1"]?.name = "two"
        try store.saveWorkspace(updated)

        let backupURL = directory.appendingPathComponent("workspace.snapshot.json.bak")
        let decoder = JSONDecoder()
        decoder.keyDecodingStrategy = .convertFromSnakeCase
        let old = try decoder.decode(WorkspaceDoc.self, from: Data(contentsOf: backupURL))
        XCTAssertEqual(old.projects["p1"]?.name, "one")
    }

    private func appendAfterPartialTail() throws {
        let directory = try makeDirectory()
        defer { try? FileManager.default.removeItem(at: directory) }
        let store = try DocStore(directory: directory.path)

        let op1 = makeOp(
            doc: "workspace", device: "a", seq: 1, hlc: HLC(ms: 100, counter: 0),
            type: "project.upsert",
            payload: Payload(id: "p1", hostId: "h1", name: "one", path: "/p", createdAt: 1000)
        )
        let op2 = makeOp(
            doc: "workspace", device: "a", seq: 2, hlc: HLC(ms: 101, counter: 0),
            type: "project.upsert", payload: Payload(id: "p1", name: "two")
        )
        try store.appendWorkspaceOp(op1)
        try store.appendWorkspaceOp(op2)

        let opsURL = directory.appendingPathComponent("workspace.ops.jsonl")
        let data = try Data(contentsOf: opsURL)
        try Data(data.dropLast(5)).write(to: opsURL, options: .atomic)
        XCTAssertEqual(try store.readWorkspaceOps().count, 1)

        let op3 = makeOp(
            doc: "workspace", device: "a", seq: 2, hlc: HLC(ms: 102, counter: 0),
            type: "project.upsert", payload: Payload(id: "p1", name: "three")
        )
        try store.appendWorkspaceOp(op3)
        let ops = try store.readWorkspaceOps()
        XCTAssertEqual(ops.count, 2)
        XCTAssertEqual(ops.last?.seq, UInt64(2))
        let loaded = try store.loadWorkspace()
        XCTAssertEqual(loaded.projects["p1"]?.name, "three")

        let bad = try encodeOp(op1) + "\n{bad}\n"
        try Data(bad.utf8).write(to: opsURL, options: .atomic)
        XCTAssertThrowsError(try store.readWorkspaceOps())
    }

    private func compactPreservesPending() throws {
        let directory = try makeDirectory()
        defer { try? FileManager.default.removeItem(at: directory) }
        let store = try DocStore(directory: directory.path)

        var workspace = WorkspaceDoc(workspaceId: "ws", createdAt: 1000)
        let late = makeOp(
            doc: "workspace", device: "a", seq: 2, hlc: HLC(ms: 101, counter: 0),
            type: "project.upsert", payload: Payload(id: "p1", name: "late")
        )
        try workspace.apply(late)
        try store.compactWorkspace(workspace)

        var loaded = try store.loadWorkspace()
        let first = makeOp(
            doc: "workspace", device: "a", seq: 1, hlc: HLC(ms: 100, counter: 0),
            type: "project.upsert",
            payload: Payload(id: "p1", hostId: "h1", name: "first")
        )
        try loaded.apply(first)
        XCTAssertEqual(loaded.projects["p1"]?.name, "late")
        XCTAssertEqual(loaded.vv["a"], UInt64(2))

        let chatDirectory = try makeDirectory()
        defer { try? FileManager.default.removeItem(at: chatDirectory) }
        let chatStore = try DocStore(directory: chatDirectory.path)
        var chat = ChatDoc(chatId: "c1")
        let lateText = makeOp(
            doc: "chat-c1", device: "a", seq: 2, hlc: HLC(ms: 101, counter: 0),
            type: "item.text",
            payload: Payload(id: "i1", hlc: HLC(ms: 101, counter: 0), device: "a", seq: 1, text: "later")
        )
        try chat.apply(lateText)
        try chatStore.compactChat(chat)

        var loadedChat = try chatStore.loadChat("c1")
        let add = makeOp(
            doc: "chat-c1", device: "a", seq: 1, hlc: HLC(ms: 100, counter: 0),
            type: "item.add", payload: Payload(id: "i1", kind: "user", author: "a", createdMs: 1000)
        )
        try loadedChat.apply(add)
        XCTAssertEqual(loadedChat.items["i1"]?.materializedText(), "later")
        XCTAssertEqual(loadedChat.vv["a"], UInt64(2))
    }

    private func missingSnapshotRebuildsFromOps() throws {
        let directory = try makeDirectory()
        defer { try? FileManager.default.removeItem(at: directory) }
        let store = try DocStore(directory: directory.path)
        let op = makeOp(
            doc: "workspace", device: "a", seq: 1, hlc: HLC(ms: 100, counter: 0),
            type: "project.upsert",
            payload: Payload(id: "p1", hostId: "h1", name: "one", path: "/p", createdAt: 1000)
        )
        try store.appendWorkspaceOp(op)

        let loaded = try store.loadWorkspace()
        XCTAssertEqual(loaded.projects["p1"]?.name, "one")
    }

    private func corruptSnapshotWithoutBackupIsRefused() throws {
        let directory = try makeDirectory()
        defer { try? FileManager.default.removeItem(at: directory) }
        let store = try DocStore(directory: directory.path)
        var workspace = WorkspaceDoc(workspaceId: "ws", createdAt: 1000)
        let op = makeOp(
            doc: "workspace", device: "a", seq: 1, hlc: HLC(ms: 100, counter: 0),
            type: "project.upsert",
            payload: Payload(id: "p1", hostId: "h1", name: "one", path: "/p", createdAt: 1000)
        )
        try workspace.apply(op)
        try store.saveWorkspace(workspace)
        try store.appendWorkspaceOp(op)

        let snapshotURL = directory.appendingPathComponent("workspace.snapshot.json")
        try Data("{bad}".utf8).write(to: snapshotURL, options: .atomic)
        XCTAssertThrowsError(try store.loadWorkspace()) { error in
            guard case DocStoreError.corruptSnapshot(let path) = error else {
                return XCTFail("load with corrupt snapshot = \(error), want corruptSnapshot")
            }
            XCTAssertEqual(path, snapshotURL.path)
        }
        XCTAssertEqual(try Data(contentsOf: snapshotURL), Data("{bad}".utf8))
    }

    private func corruptSnapshotAndBackupAreRefused() throws {
        let directory = try makeDirectory()
        defer { try? FileManager.default.removeItem(at: directory) }
        let store = try DocStore(directory: directory.path)
        let workspace = WorkspaceDoc(workspaceId: "ws", createdAt: 1000)
        try store.saveWorkspace(workspace)
        try store.saveWorkspace(workspace)

        let snapshotURL = directory.appendingPathComponent("workspace.snapshot.json")
        let backupURL = URL(fileURLWithPath: snapshotURL.path + ".bak")
        for url in [snapshotURL, backupURL] {
            try Data("{bad}".utf8).write(to: url, options: .atomic)
        }
        XCTAssertThrowsError(try store.loadWorkspace()) { error in
            guard case DocStoreError.corruptSnapshot = error else {
                return XCTFail("load with both snapshots corrupt = \(error)")
            }
        }
        for url in [snapshotURL, backupURL] {
            XCTAssertEqual(try Data(contentsOf: url), Data("{bad}".utf8))
        }
    }

    private func corruptChatSnapshotAndBackupIsRefused() throws {
        let directory = try makeDirectory()
        defer { try? FileManager.default.removeItem(at: directory) }
        let store = try DocStore(directory: directory.path)
        let chat = ChatDoc(chatId: "c1")
        try store.saveChat(chat)
        try store.saveChat(chat)

        let snapshotURL = directory.appendingPathComponent("chat-c1.snapshot.json")
        for url in [snapshotURL, URL(fileURLWithPath: snapshotURL.path + ".bak")] {
            try Data("{bad}".utf8).write(to: url, options: .atomic)
        }
        XCTAssertThrowsError(try store.loadChat("c1")) { error in
            guard case DocStoreError.corruptSnapshot = error else {
                return XCTFail("load with both chat snapshots corrupt = \(error)")
            }
        }
    }

    private func backupFallback() throws {
        let directory = try makeDirectory()
        defer { try? FileManager.default.removeItem(at: directory) }
        let store = try DocStore(directory: directory.path)
        var workspace = WorkspaceDoc(workspaceId: "ws", createdAt: 1000)
        let op = makeOp(
            doc: "workspace", device: "a", seq: 1, hlc: HLC(ms: 100, counter: 0),
            type: "project.upsert",
            payload: Payload(id: "p1", hostId: "h1", name: "one", path: "/p", createdAt: 1000)
        )
        try workspace.apply(op)
        try store.saveWorkspace(workspace)
        var updated = workspace.snapshot()
        updated.projects["p1"]?.name = "two"
        try store.saveWorkspace(updated)

        let snapshotURL = directory.appendingPathComponent("workspace.snapshot.json")
        try Data("{bad}".utf8).write(to: snapshotURL, options: .atomic)
        let loaded = try store.loadWorkspace()
        XCTAssertEqual(loaded.projects["p1"]?.name, "one")

        let corruptURL = URL(fileURLWithPath: snapshotURL.path + ".corrupt")
        XCTAssertEqual(try Data(contentsOf: corruptURL), Data("{bad}".utf8))
        try store.saveWorkspace(loaded)
        let decoder = JSONDecoder()
        decoder.keyDecodingStrategy = .convertFromSnakeCase
        let backupURL = URL(fileURLWithPath: snapshotURL.path + ".bak")
        let fromBackup = try decoder.decode(
            WorkspaceDoc.self, from: Data(contentsOf: backupURL)
        )
        XCTAssertEqual(
            fromBackup.projects["p1"]?.name, "one",
            "the next save must keep the good backup, not copy the corrupt primary over it"
        )
    }

    private func unreadableFilesThrow() throws {
        let directory = try makeDirectory()
        defer { try? FileManager.default.removeItem(at: directory) }
        let store = try DocStore(directory: directory.path)

        let snapshotURL = directory.appendingPathComponent("workspace.snapshot.json")
        try FileManager.default.createDirectory(at: snapshotURL, withIntermediateDirectories: false)
        XCTAssertThrowsError(try store.loadWorkspace())
        try FileManager.default.removeItem(at: snapshotURL)

        let opsURL = directory.appendingPathComponent("workspace.ops.jsonl")
        try FileManager.default.createDirectory(at: opsURL, withIntermediateDirectories: false)
        XCTAssertThrowsError(try store.readWorkspaceOps())
    }

    private func makeDirectory() throws -> URL {
        let url = FileManager.default.temporaryDirectory
            .appendingPathComponent("jijm-docstore-\(UUID().uuidString)", isDirectory: true)
        try FileManager.default.createDirectory(at: url, withIntermediateDirectories: true)
        return url
    }

    private func makeOp(
        doc: String, device: String, seq: UInt64, hlc: HLC, type: String, payload: Payload
    ) -> Op {
        Op(v: 1, doc: doc, device: device, seq: seq, hlc: hlc, type: type, payload: payload)
    }

    private func encodeOp(_ op: Op) throws -> String {
        let encoder = JSONEncoder()
        encoder.keyEncodingStrategy = .convertToSnakeCase
        encoder.outputFormatting = [.sortedKeys]
        return String(decoding: try encoder.encode(op), as: UTF8.self)
    }
}
