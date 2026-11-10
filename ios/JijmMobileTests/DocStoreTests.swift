import Foundation
import XCTest
@testable import JijmMobile

final class DocStoreTests: XCTestCase {
    func testSnapshotOpsAndCompaction() throws {
        try workspaceRoundTrip()
        try chatRoundTrip()
        try backup()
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
