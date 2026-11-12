import Foundation

/// Wire models for the M3 document sync protocol (spec §8.2). Field names and
/// payload shapes mirror `internal/localsync` exactly; the Go host uses the
/// same Go types on the other end of the transport method.
enum SyncMessageType {
    static let hello = "sync.hello"
    static let plan = "sync.plan"
    static let pull = "sync.pull"
    static let snapshot = "sync.snapshot"
    static let push = "sync.push"
    static let chunk = "sync.chunk"
    static let ack = "sync.ack"
    static let ops = "sync.ops"
}

enum SyncMode {
    static let snapshot = "snapshot"
    static let updates = "updates"
}

/// One protocol frame. `payload` is the JSON object selected by `type`.
struct SyncMessage: Codable, Equatable, Sendable {
    var type: String
    var payload: JSONValue

    init(type: String, payload: JSONValue) {
        self.type = type
        self.payload = payload
    }

    static func make<T: Encodable>(_ type: String, _ payload: T) throws -> SyncMessage {
        let data = try SyncCoding.encoder().encode(payload)
        return SyncMessage(type: type, payload: try JSONValue(jsonData: data))
    }

    func decodePayload<T: Decodable>(_ type: T.Type) throws -> T {
        try SyncCoding.decoder().decode(type, from: payload.jsonData())
    }

    var jsonValue: JSONValue {
        .object(["type": .string(type), "payload": payload])
    }
}

/// Hello announces the sender's schema, workspace, device and every document
/// it holds with its version vector.
struct SyncHello: Codable, Equatable {
    var schema: Int
    var workspaceId: String
    var deviceId: String
    var docs: [String: VV]
}

struct SyncPlan: Codable, Equatable {
    var docs: [SyncPlanDoc]
}

struct SyncPlanDoc: Codable, Equatable {
    var doc: String
    var vv: VV
    var mode: String
}

struct SyncPull: Codable, Equatable {
    var doc: String
    var vv: VV
    var maxBytes: Int?
}

/// A complete materialized document at `vv`. `data` is the snapshot JSON
/// itself, not a base64 envelope, so it is kept as a raw JSON value.
struct SyncSnapshot: Codable, Equatable {
    var doc: String
    var vv: VV
    var data: JSONValue
    var senderComplete: Bool

    init(doc: String, vv: VV, data: JSONValue, senderComplete: Bool = false) {
        self.doc = doc
        self.vv = vv
        self.data = data
        self.senderComplete = senderComplete
    }

    init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        doc = try container.decode(String.self, forKey: .doc)
        vv = try container.decodeIfPresent(VV.self, forKey: .vv) ?? [:]
        data = try container.decode(JSONValue.self, forKey: .data)
        senderComplete = try container.decodeIfPresent(
            Bool.self, forKey: .senderComplete
        ) ?? false
    }

    enum CodingKeys: String, CodingKey {
        case doc, vv, data
        case senderComplete = "senderComplete"
    }
}

struct SyncPush: Codable {
    var doc: String
    var ops: [Op]
}

struct SyncChunk: Codable, Equatable {
    var transferId: String
    var seq: UInt64
    var final: Bool
    var data: Data
}

struct SyncAck: Codable, Equatable {
    var doc: String
    var vv: VV
}

struct SyncOps: Codable {
    var doc: String
    var ops: [Op]
}

/// The `sync` method's result envelope.
struct SyncResult: Decodable {
    var messages: [SyncMessage]
}

/// The transport surface SyncSession needs. JijmClient implements it through
/// the normal request path with method "sync".
protocol SyncClient: Sendable {
    func sync(messages: [SyncMessage]) async throws -> [SyncMessage]
}

/// One user-visible sync notice. Non-fatal transport errors stay in the log;
/// only identity and workspace problems reach the banner.
struct SyncNotice: Equatable, Sendable {
    var text: String
    var isError: Bool

    init(_ text: String, isError: Bool = true) {
        self.text = text
        self.isError = isError
    }
}

enum SyncProtocolError: Error, Equatable {
    case missingPlan
    case missingDocument(String)
    case chunkOrder(String)
    case malformed(String)
}

/// JSON coding shared by every sync payload. The Go side uses snake_case, and
/// the existing document types (Op/Payload) rely on the same strategy.
enum SyncCoding {
    static func encoder() -> JSONEncoder {
        let encoder = JSONEncoder()
        encoder.keyEncodingStrategy = .convertToSnakeCase
        encoder.outputFormatting = [.sortedKeys]
        return encoder
    }

    static func decoder() -> JSONDecoder {
        let decoder = JSONDecoder()
        decoder.keyDecodingStrategy = .convertFromSnakeCase
        return decoder
    }
}

extension JSONValue {
    init(jsonData: Data) throws {
        self = try JSONDecoder().decode(JSONValue.self, from: jsonData)
    }

    func jsonData() throws -> Data {
        try JSONEncoder().encode(self)
    }
}

/// Reassembles `sync.chunk` frames into the message they encode. Mirrors the
/// Go Reassembler: chunks must start at seq zero and arrive in order; a bad
/// chunk drops the transfer and the session restarts from the version vector.
struct SyncChunkReassembler {
    private var transfers: [String: (next: UInt64, data: Data)] = [:]

    mutating func add(_ chunk: SyncChunk) throws -> Data? {
        guard !chunk.transferId.isEmpty else {
            throw SyncProtocolError.malformed("chunk missing transfer id")
        }
        if var transfer = transfers[chunk.transferId] {
            guard chunk.seq == transfer.next else {
                transfers.removeValue(forKey: chunk.transferId)
                throw SyncProtocolError.chunkOrder(
                    "got seq \(chunk.seq), want \(transfer.next)"
                )
            }
            transfer.data.append(chunk.data)
            transfer.next += 1
            if !chunk.final {
                transfers[chunk.transferId] = transfer
                return nil
            }
            transfers.removeValue(forKey: chunk.transferId)
            return transfer.data
        }
        guard chunk.seq == 0 else {
            throw SyncProtocolError.chunkOrder(
                "first chunk has seq \(chunk.seq)"
            )
        }
        if chunk.final { return chunk.data }
        transfers[chunk.transferId] = (next: 1, data: chunk.data)
        return nil
    }
}
