import Foundation
import XCTest
@testable import JijmMobile

/// The sync envelope and every payload must match `internal/localsync`'s JSON
/// exactly; these tests pin the Go field names instead of the Swift names.
final class SyncModelsTests: XCTestCase {
    // MARK: - Envelope

    func testHelloEncodesGoFieldNames() throws {
        let hello = SyncHello(
            schema: 1,
            workspaceId: "8f3a1c2d4e5f6071",
            deviceId: "0011223344556677",
            docs: ["workspace": ["0011223344556677": 4]]
        )
        let message = try SyncMessage.make(SyncMessageType.hello, hello)

        let root = try object(message)
        XCTAssertEqual(Set(root.keys), ["type", "payload"])
        XCTAssertEqual(root["type"] as? String, "sync.hello")

        let payload = try XCTUnwrap(root["payload"] as? [String: Any])
        XCTAssertEqual(Set(payload.keys), ["schema", "workspace_id", "device_id", "docs"])
        XCTAssertEqual(payload["workspace_id"] as? String, "8f3a1c2d4e5f6071")
        XCTAssertEqual(payload["device_id"] as? String, "0011223344556677")
        let docs = try XCTUnwrap(payload["docs"] as? [String: [String: NSNumber]])
        XCTAssertEqual(docs["workspace"]?["0011223344556677"]?.uint64Value, 4)
    }

    func testDecodesGoPlan() throws {
        let json = """
        {"type":"sync.plan","payload":{"docs":[
          {"doc":"workspace","vv":{"aa":2},"mode":"updates"},
          {"doc":"chat-c1","vv":{},"mode":"snapshot"}
        ]}}
        """
        let message = try SyncCoding.decoder().decode(
            SyncMessage.self, from: Data(json.utf8)
        )
        let plan = try message.decodePayload(SyncPlan.self)
        XCTAssertEqual(plan.docs.count, 2)
        XCTAssertEqual(plan.docs[0].doc, "workspace")
        XCTAssertEqual(plan.docs[0].vv, ["aa": 2])
        XCTAssertEqual(plan.docs[0].mode, SyncMode.updates)
        XCTAssertEqual(plan.docs[1].mode, SyncMode.snapshot)
        XCTAssertTrue(plan.docs[1].vv.isEmpty)
    }

    func testPullOmitsMaxBytesWhenAbsent() throws {
        let message = try SyncMessage.make(
            SyncMessageType.pull,
            SyncPull(doc: "workspace", vv: ["aa": 2], maxBytes: nil)
        )
        let payload = try payloadObject(message)
        XCTAssertEqual(Set(payload.keys), ["doc", "vv"])
        XCTAssertEqual(payload["doc"] as? String, "workspace")

        let withCap = try SyncMessage.make(
            SyncMessageType.pull,
            SyncPull(doc: "workspace", vv: [:], maxBytes: 4096)
        )
        XCTAssertEqual(try payloadObject(withCap)["max_bytes"] as? Int, 4096)
    }

    func testSnapshotCarriesRawJSONDataAndBoolFlag() throws {
        let snapshot = WorkspaceDoc(workspaceId: "8f3a1c2d4e5f6071", createdAt: 7)
        let data = try SyncCoding.encoder().encode(snapshot.snapshot())
        let message = try SyncMessage.make(
            SyncMessageType.snapshot,
            SyncSnapshot(
                doc: "workspace",
                vv: ["aa": 1],
                data: try JSONValue(jsonData: data),
                senderComplete: true
            )
        )
        let payload = try payloadObject(message)
        XCTAssertEqual(Set(payload.keys), ["doc", "vv", "data", "sender_complete"])
        let inner = try XCTUnwrap(payload["data"] as? [String: Any])
        XCTAssertEqual(inner["workspace_id"] as? String, "8f3a1c2d4e5f6071")
        XCTAssertEqual(payload["sender_complete"] as? Bool, true)

        // Go omits sender_complete when false; decoding must default it.
        let omitted = """
        {"type":"sync.snapshot","payload":{"doc":"workspace","vv":{},"data":{"schema":1}}}
        """
        let decoded = try SyncCoding.decoder().decode(
            SyncMessage.self, from: Data(omitted.utf8)
        )
        let decodedSnapshot = try decoded.decodePayload(SyncSnapshot.self)
        XCTAssertFalse(decodedSnapshot.senderComplete)
        XCTAssertEqual(try decodedSnapshot.data.jsonData(), Data("{\"schema\":1}".utf8))
    }

    func testChunkDataIsBase64LikeGoBytes() throws {
        let chunk = SyncChunk(
            transferId: "t1", seq: 0, final: true, data: Data("hello".utf8)
        )
        let payload = try payloadObject(try SyncMessage.make(SyncMessageType.chunk, chunk))
        XCTAssertEqual(Set(payload.keys), ["transfer_id", "seq", "final", "data"])
        XCTAssertEqual(payload["data"] as? String, "aGVsbG8=")
        XCTAssertEqual(payload["seq"] as? Int, 0)

        let decoded = try SyncCoding.decoder().decode(
            SyncMessage.self,
            from: Data(#"{"type":"sync.chunk","payload":{"transfer_id":"t1","seq":1,"final":false,"data":"aGVsbG8="}}"#.utf8)
        )
        XCTAssertEqual(
            try decoded.decodePayload(SyncChunk.self).data, Data("hello".utf8)
        )
    }

    func testOpsEncodeNestedGoPayloadNames() throws {
        var payload = Payload()
        payload.id = "item-1"
        payload.createdMs = 1_762_764_000_123
        payload.hostId = "host-1"
        payload.lastSeenMs = 1_762_764_000_999
        let op = Op(
            v: 1,
            doc: "chat-c1",
            device: "0011223344556677",
            seq: 3,
            hlc: HLC(ms: 10, counter: 2),
            type: "item.add",
            payload: payload
        )
        let message = try SyncMessage.make(
            SyncMessageType.push,
            SyncPush(doc: "chat-c1", ops: [op])
        )

        let payloadObject = try payloadObject(message)
        XCTAssertEqual(Set(payloadObject.keys), ["doc", "ops"])
        let ops = try XCTUnwrap(payloadObject["ops"] as? [[String: Any]])
        XCTAssertEqual(Set(ops[0].keys), ["v", "doc", "device", "seq", "hlc", "type", "payload"])
        let hlc = try XCTUnwrap(ops[0]["hlc"] as? [String: Any])
        XCTAssertEqual(Set(hlc.keys), ["ms", "counter"])
        let opPayload = try XCTUnwrap(ops[0]["payload"] as? [String: Any])
        XCTAssertEqual(opPayload["created_ms"] as? Int64, 1_762_764_000_123)
        XCTAssertEqual(opPayload["host_id"] as? String, "host-1")
        XCTAssertEqual(opPayload["last_seen_ms"] as? Int64, 1_762_764_000_999)

        // A Go-shaped op decodes through the same payload struct.
        let json = """
        {"type":"sync.push","payload":{"doc":"chat-c1","ops":[{
          "v":1,"doc":"chat-c1","device":"d1","seq":2,
          "hlc":{"ms":5,"counter":0},"type":"item.text",
          "payload":{"id":"i1","device":"d1","seq":1,"text":"hi"}
        }]}}
        """
        let decoded = try SyncCoding.decoder().decode(SyncMessage.self, from: Data(json.utf8))
        let push = try decoded.decodePayload(SyncPush.self)
        XCTAssertEqual(push.ops.count, 1)
        XCTAssertEqual(push.ops[0].payload.text, "hi")
        XCTAssertEqual(push.ops[0].payload.seq, 1)
    }

    func testAckAndOpsDecode() throws {
        let ackJSON = #"{"type":"sync.ack","payload":{"doc":"workspace","vv":{"aa":4}}}"#
        let ack = try SyncCoding.decoder().decode(
            SyncMessage.self, from: Data(ackJSON.utf8)
        ).decodePayload(SyncAck.self)
        XCTAssertEqual(ack.doc, "workspace")
        XCTAssertEqual(ack.vv, ["aa": 4])

        let opsMessage = try SyncMessage.make(
            SyncMessageType.ops,
            SyncOps(doc: "chat-c1", ops: [])
        )
        XCTAssertEqual(try payloadObject(opsMessage).keys.sorted(), ["doc", "ops"])
    }

    // MARK: - Chunk reassembly

    func testReassemblerRejectsOutOfOrderAndDuplicateChunks() throws {
        var reassembler = SyncChunkReassembler()
        XCTAssertNil(try reassembler.add(SyncChunk(
            transferId: "t", seq: 0, final: false, data: Data("ab".utf8)
        )))
        XCTAssertThrowsError(try reassembler.add(SyncChunk(
            transferId: "t", seq: 0, final: false, data: Data("ab".utf8)
        )))
        // The failed transfer is dropped; a restart begins at seq zero.
        XCTAssertNil(try reassembler.add(SyncChunk(
            transferId: "t", seq: 0, final: false, data: Data("ab".utf8)
        )))
        let payload = try reassembler.add(SyncChunk(
            transferId: "t", seq: 1, final: true, data: Data("cd".utf8)
        ))
        XCTAssertEqual(payload, Data("abcd".utf8))
    }

    func testReassemblerRejectsFirstChunkNotAtZero() {
        var reassembler = SyncChunkReassembler()
        XCTAssertThrowsError(try reassembler.add(SyncChunk(
            transferId: "t", seq: 3, final: true, data: Data()
        )))
    }

    // MARK: - Helpers

    private func object(_ message: SyncMessage) throws -> [String: Any] {
        let data = try SyncCoding.encoder().encode(message)
        return try XCTUnwrap(
            JSONSerialization.jsonObject(with: data) as? [String: Any]
        )
    }

    private func payloadObject(_ message: SyncMessage) throws -> [String: Any] {
        let root = try object(message)
        return try XCTUnwrap(root["payload"] as? [String: Any])
    }
}
