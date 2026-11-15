import Foundation
import XCTest
@testable import JijmMobile

final class DocCoreTests: XCTestCase {
    func testConformanceVectors() throws {
        let directory = try conformanceDirectory()
        let files = try FileManager.default
            .contentsOfDirectory(at: directory, includingPropertiesForKeys: nil)
            .filter { $0.pathExtension == "json" }
            .sorted { $0.lastPathComponent < $1.lastPathComponent }
        XCTAssertGreaterThanOrEqual(files.count, 6, "expected at least six shared vectors in \(directory.path)")

        let decoder = JSONDecoder()
        decoder.keyDecodingStrategy = .convertFromSnakeCase
        let encoder = JSONEncoder()
        encoder.keyEncodingStrategy = .convertToSnakeCase
        encoder.outputFormatting = [.sortedKeys]

        for file in files {
            let data = try Data(contentsOf: file)
            guard let root = try JSONSerialization.jsonObject(with: data) as? [String: Any] else {
                XCTFail("\(file.lastPathComponent): vector is not a JSON object")
                continue
            }
            let name = root["name"] as? String ?? file.lastPathComponent
            guard let doc = root["doc"] as? String,
                  let initial = root["initial"],
                  let expected = root["expected"] else {
                XCTFail("\(name): vector is missing doc, initial or expected")
                continue
            }

            let initialData = try JSONSerialization.data(withJSONObject: initial)
            let opsData = try JSONSerialization.data(withJSONObject: root["ops"] ?? [])
            let ops = try decoder.decode([Op].self, from: opsData)
            let got: Any

            switch doc {
            case "workspace":
                var workspace = try decoder.decode(WorkspaceDoc.self, from: initialData)
                for (index, op) in ops.enumerated() {
                    do {
                        try workspace.apply(op)
                    } catch {
                        XCTFail("\(name): op \(index) \(op.type): \(error)")
                        throw error
                    }
                }
                got = try JSONSerialization.jsonObject(with: encoder.encode(workspace.snapshot()))
            case "chat":
                var chat = try decoder.decode(ChatDoc.self, from: initialData)
                for (index, op) in ops.enumerated() {
                    do {
                        try chat.apply(op)
                    } catch {
                        XCTFail("\(name): op \(index) \(op.type): \(error)")
                        throw error
                    }
                }
                got = try JSONSerialization.jsonObject(with: encoder.encode(chat.snapshot()))
            default:
                XCTFail("\(name): unknown doc \(doc)")
                continue
            }

            guard let gotObject = got as? NSObject, let wantObject = expected as? NSObject else {
                XCTFail("\(name): snapshot is not a JSON object")
                continue
            }
            XCTAssertTrue(
                gotObject.isEqual(wantObject),
                "\(name): snapshot mismatch\n got: \(pretty(got))\nwant: \(pretty(expected))"
            )
        }
    }

    func testWorkspaceTombstone() throws {
        var workspace = WorkspaceDoc(workspaceId: "ws", createdAt: 1000)
        try workspace.apply(Op(
            v: 1, doc: "workspace", device: "a", seq: 1, hlc: HLC(ms: 100, counter: 0),
            type: "project.upsert",
            payload: Payload(id: "p1", hostId: "h1", name: "one", path: "/p", createdAt: 1000)
        ))
        try workspace.apply(Op(
            v: 1, doc: "workspace", device: "a", seq: 2, hlc: HLC(ms: 101, counter: 0),
            type: "project.delete",
            payload: Payload(id: "p1")
        ))
        try workspace.apply(Op(
            v: 1, doc: "workspace", device: "b", seq: 1, hlc: HLC(ms: 102, counter: 0),
            type: "project.upsert",
            payload: Payload(id: "p1", name: "late")
        ))

        XCTAssertEqual(workspace.projects["p1"]?.name, "one")
        XCTAssertTrue(workspace.projects["p1"]?.deleted == true)
        XCTAssertEqual(workspace.vv, ["a": UInt64(2), "b": UInt64(1)])
    }

    /// host_id is an ordinary last-writer-wins field on projects and chats:
    /// a newer rebind wins, a stale old-host write loses, an unrelated update
    /// leaves the binding alone, and an equal HLC resolves by device.
    func testHostBindingLWW() throws {
        var workspace = WorkspaceDoc(workspaceId: "ws", createdAt: 1000)
        func apply(
            _ device: String, seq: UInt64, ms: Int64, counter: UInt32 = 0,
            type: String, payload: Payload
        ) throws {
            try workspace.apply(Op(
                v: 1, doc: "workspace", device: device, seq: seq,
                hlc: HLC(ms: ms, counter: counter), type: type, payload: payload
            ))
        }

        try apply("a", seq: 1, ms: 100, type: "project.upsert",
                  payload: Payload(id: "p1", hostId: "h1", name: "site", path: "/p", createdAt: 1000))
        try apply("a", seq: 2, ms: 101, type: "chat.upsert",
                  payload: Payload(id: "c1", hostId: "h1", createdAt: 2000, title: "chat", projectId: "p1"))

        // A delayed old-host write from another device loses to the creation.
        try apply("b", seq: 1, ms: 99, type: "project.upsert",
                  payload: Payload(id: "p1", hostId: "old"))
        try apply("b", seq: 2, ms: 100, type: "chat.upsert",
                  payload: Payload(id: "c1", hostId: "old"))
        XCTAssertEqual(workspace.projects["p1"]?.hostId, "h1")
        XCTAssertEqual(workspace.chats["c1"]?.hostId, "h1")

        // A rebind with a newer HLC wins on both rows.
        try apply("a", seq: 3, ms: 102, type: "project.upsert",
                  payload: Payload(id: "p1", hostId: "h2"))
        try apply("a", seq: 4, ms: 103, type: "chat.upsert",
                  payload: Payload(id: "c1", hostId: "h2"))
        XCTAssertEqual(workspace.projects["p1"]?.hostId, "h2")
        XCTAssertEqual(workspace.chats["c1"]?.hostId, "h2")

        // An unrelated update leaves the binding alone.
        try apply("a", seq: 5, ms: 104, type: "project.upsert",
                  payload: Payload(id: "p1", name: "renamed"))
        try apply("a", seq: 6, ms: 104, counter: 1, type: "chat.upsert",
                  payload: Payload(id: "c1", title: "renamed"))
        XCTAssertEqual(workspace.projects["p1"]?.hostId, "h2")
        XCTAssertEqual(workspace.chats["c1"]?.hostId, "h2")

        // Equal HLC: the greater device id wins, on projects and chats.
        try apply("a", seq: 7, ms: 105, type: "project.upsert",
                  payload: Payload(id: "p1", hostId: "h3"))
        try apply("b", seq: 3, ms: 105, type: "project.upsert",
                  payload: Payload(id: "p1", hostId: "h4"))
        XCTAssertEqual(workspace.projects["p1"]?.hostId, "h4")
        try apply("a", seq: 8, ms: 106, type: "chat.upsert",
                  payload: Payload(id: "c1", hostId: "h3"))
        try apply("b", seq: 4, ms: 106, type: "chat.upsert",
                  payload: Payload(id: "c1", hostId: "h4"))
        XCTAssertEqual(workspace.chats["c1"]?.hostId, "h4")

        // An explicit empty binding is a real write.
        try apply("a", seq: 9, ms: 107, type: "project.upsert",
                  payload: Payload(id: "p1", hostId: ""))
        XCTAssertEqual(workspace.projects["p1"]?.hostId, "")
    }

    func testChatTextOrder() throws {
        var chat = ChatDoc(chatId: "c1")
        try chat.apply(Op(
            v: 1, doc: "chat-c1", device: "a", seq: 1, hlc: HLC(ms: 100, counter: 0),
            type: "item.add",
            payload: Payload(id: "i1", kind: "user", author: "a", createdMs: 1000)
        ))
        try chat.apply(Op(
            v: 1, doc: "chat-c1", device: "a", seq: 2, hlc: HLC(ms: 102, counter: 0),
            type: "item.text",
            payload: Payload(id: "i1", hlc: HLC(ms: 102, counter: 0), device: "a", seq: 2, text: "world")
        ))
        try chat.apply(Op(
            v: 1, doc: "chat-c1", device: "a", seq: 3, hlc: HLC(ms: 101, counter: 0),
            type: "item.text",
            payload: Payload(id: "i1", hlc: HLC(ms: 101, counter: 0), device: "a", seq: 1, text: "hello ")
        ))
        try chat.apply(Op(
            v: 1, doc: "chat-c1", device: "a", seq: 4, hlc: HLC(ms: 103, counter: 0),
            type: "item.text",
            payload: Payload(id: "i1", hlc: HLC(ms: 102, counter: 0), device: "a", seq: 2, text: "world")
        ))

        XCTAssertEqual(chat.items["i1"]?.materializedText(), "hello world")
        XCTAssertEqual(chat.vv, ["a": UInt64(4)])
    }

    func testFieldNumberCanonicalization() throws {
        var chat = ChatDoc(chatId: "c1")
        try chat.apply(Op(
            v: 1, doc: "chat-c1", device: "a", seq: 1, hlc: HLC(ms: 100, counter: 0),
            type: "item.add",
            payload: Payload(id: "i1", kind: "tool", author: "a", createdMs: 1000)
        ))
        try chat.apply(Op(
            v: 1, doc: "chat-c1", device: "a", seq: 2, hlc: HLC(ms: 101, counter: 0),
            type: "item.field",
            payload: Payload(id: "i1", field: "n", value: .double(1.0))
        ))
        let encoder = JSONEncoder()
        encoder.keyEncodingStrategy = .convertToSnakeCase
        encoder.outputFormatting = [.sortedKeys]
        let text = String(decoding: try encoder.encode(chat.snapshot()), as: UTF8.self)
        XCTAssertTrue(text.contains("\"value\":1"), text)
        XCTAssertFalse(text.contains("\"value\":1.0"), text)
    }

    /// Chats created after auto titles shipped carry auto_title. The flag
    /// must apply from an op and survive a snapshot encode/decode: this
    /// device re-encodes the workspace when it pushes a snapshot, and an
    /// unknown field would otherwise be dropped for every other replica.
    func testAutoTitleSurvivesSnapshotRoundTrip() throws {
        var workspace = WorkspaceDoc(workspaceId: "ws", createdAt: 1000)
        try workspace.apply(Op(
            v: 1, doc: "workspace", device: "a", seq: 1, hlc: HLC(ms: 100, counter: 0),
            type: "chat.upsert",
            payload: Payload(id: "c1", title: "chat 1", autoTitle: true)
        ))
        XCTAssertEqual(workspace.chats["c1"]?.autoTitle, true)

        // An unrelated upsert leaves the immutable flag alone.
        try workspace.apply(Op(
            v: 1, doc: "workspace", device: "a", seq: 2, hlc: HLC(ms: 101, counter: 0),
            type: "chat.upsert",
            payload: Payload(id: "c1", title: "renamed")
        ))
        XCTAssertEqual(workspace.chats["c1"]?.autoTitle, true)

        let encoder = JSONEncoder()
        encoder.keyEncodingStrategy = .convertToSnakeCase
        let decoder = JSONDecoder()
        decoder.keyDecodingStrategy = .convertFromSnakeCase
        let data = try encoder.encode(workspace.snapshot())
        XCTAssertTrue(String(decoding: data, as: UTF8.self).contains("\"auto_title\":true"))
        let decoded = try decoder.decode(WorkspaceDoc.self, from: data)
        XCTAssertEqual(decoded.chats["c1"]?.autoTitle, true)
    }

    /// A workspace snapshot written before auto_title existed has no such
    /// key. Upgrading the app must still load it (local-first storage would
    /// otherwise refuse the file as corrupt), and the missing field means
    /// the chat stays ineligible.
    func testSnapshotWithoutAutoTitleStillLoads() throws {
        let json = """
        {"schema":1,"workspace_id":"ws","created_at":1000,
         "projects":{},"hosts":{},
         "chats":{"c1":{"title":"chat 1","project_id":"","host_id":"","model":"",
                        "effort":"","mode":"","session_id":"s1","created_at":2000,
                        "updated_at":3000,"deleted":false}},
         "vv":{}}
        """
        let decoder = JSONDecoder()
        decoder.keyDecodingStrategy = .convertFromSnakeCase
        let workspace = try decoder.decode(WorkspaceDoc.self, from: Data(json.utf8))
        XCTAssertEqual(workspace.chats["c1"]?.sessionId, "s1")
        XCTAssertEqual(workspace.chats["c1"]?.autoTitle, false)
    }

    private func conformanceDirectory() throws -> URL {
        let bundle = Bundle(for: DocCoreTests.self)
        if let url = bundle.url(forResource: "conformance", withExtension: nil) {
            var isDirectory: ObjCBool = false
            if FileManager.default.fileExists(atPath: url.path, isDirectory: &isDirectory), isDirectory.boolValue {
                return url
            }
        }
        if let root = bundle.resourceURL {
            let direct = root.appendingPathComponent("conformance")
            if FileManager.default.fileExists(atPath: direct.path) {
                return direct
            }
            let files = try FileManager.default.contentsOfDirectory(at: root, includingPropertiesForKeys: nil)
            if files.contains(where: { $0.pathExtension == "json" && $0.lastPathComponent.hasPrefix("0") }) {
                return root
            }
        }
        throw NSError(
            domain: "DocCoreTests", code: 1,
            userInfo: [NSLocalizedDescriptionKey: "conformance vectors not found in the test bundle"]
        )
    }

    private func pretty(_ value: Any) -> String {
        guard JSONSerialization.isValidJSONObject(value),
              let data = try? JSONSerialization.data(withJSONObject: value, options: [.sortedKeys, .prettyPrinted]),
              let text = String(data: data, encoding: .utf8) else {
            return String(describing: value)
        }
        return text
    }
}
