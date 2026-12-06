import CryptoKit
import XCTest
@testable import JijmMobile

/// Shared Go/Swift crypto vectors. The Go side (`internal/remote/crypto_test.go`)
/// uses the same RFC vectors; wire compatibility depends on both matching.
final class JijmCryptoTests: XCTestCase {
    private func hex(_ data: Data) -> String {
        data.map { String(format: "%02x", $0) }.joined()
    }

    private func data(hex: String) -> Data {
        var out = Data()
        var index = hex.startIndex
        while index < hex.endIndex {
            let next = hex.index(index, offsetBy: 2)
            out.append(UInt8(hex[index..<next], radix: 16)!)
            index = next
        }
        return out
    }

    // MARK: - RFC 4231 HMAC-SHA256, test case 1

    func testHMACSHA256RFC4231Case1() {
        let key = Data(repeating: 0x0b, count: 20)
        let mac = JijmCrypto.hmacSHA256(key: key, data: Data("Hi There".utf8))
        XCTAssertEqual(
            hex(mac),
            "b0344c61d8db38535ca8afceaf0bf12b881dc200c9833da726e9376c2e32cff7"
        )
    }

    // MARK: - RFC 5869 HKDF-SHA256, test case 1

    func testHKDFSHA256RFC5869Case1() {
        let okm = JijmCrypto.hkdfSHA256(
            ikm: Data(repeating: 0x0b, count: 22),
            salt: data(hex: "000102030405060708090a0b0c"),
            info: data(hex: "f0f1f2f3f4f5f6f7f8f9"),
            outputByteCount: 42
        )
        XCTAssertEqual(
            hex(okm),
            "3cb25f25faacd57a90434f64d0362f2a2d2d0a90cf1a5a4c5db02d56ecc4c5bf34007208d5b887185865"
        )
    }

    // MARK: - RFC 8439 §2.8.2 AEAD_CHACHA20_POLY1305

    private let rfc8439Key = "808182838485868788898a8b8c8d8e8f909192939495969798999a9b9c9d9e9f"
    private let rfc8439Nonce = "070000004041424344454647"
    private let rfc8439AAD = "50515253c0c1c2c3c4c5c6c7"
    private let rfc8439Plaintext = "Ladies and Gentlemen of the class of '99: If I could offer you only one tip for the future, sunscreen would be it."
    private let rfc8439Ciphertext =
        "d31a8d34648e60db7b86afbc53ef7ec2a4aded51296e08fea9e2b5a736ee62d6" +
        "3dbea45e8ca9671282fafb69da92728b1a71de0a9e060b2905d6a5b67ecd3b36" +
        "92ddbd7f2d778b8c9803aee328091b58fab324e4fad675945585808b4831d7bc" +
        "3ff4def08e4b7a9de576d26586cec64b6116"
    private let rfc8439Tag = "1ae10b594f09e26a7e902ecbd0600691"

    func testChaChaPolyRFC8439VectorSeals() throws {
        let sealed = try JijmCrypto.chachaSeal(
            key: data(hex: rfc8439Key),
            nonce: data(hex: rfc8439Nonce),
            aad: data(hex: rfc8439AAD),
            plaintext: Data(rfc8439Plaintext.utf8)
        )
        XCTAssertEqual(hex(sealed), rfc8439Ciphertext + rfc8439Tag)
    }

    func testChaChaPolyRFC8439VectorOpens() throws {
        let opened = try JijmCrypto.chachaOpen(
            key: data(hex: rfc8439Key),
            nonce: data(hex: rfc8439Nonce),
            aad: data(hex: rfc8439AAD),
            ciphertext: data(hex: rfc8439Ciphertext + rfc8439Tag)
        )
        XCTAssertEqual(String(decoding: opened, as: UTF8.self), rfc8439Plaintext)
    }

    // MARK: - Frame nonce: direction byte + 11-byte big-endian counter

    func testFrameNonceLayout() {
        XCTAssertEqual(
            hex(JijmCrypto.frameNonce(direction: .clientToServer, counter: 0)),
            "000000000000000000000000"
        )
        XCTAssertEqual(
            hex(JijmCrypto.frameNonce(direction: .serverToClient, counter: 0)),
            "010000000000000000000000"
        )
        XCTAssertEqual(
            hex(JijmCrypto.frameNonce(direction: .clientToServer, counter: 1)),
            "000000000000000000000001"
        )
        XCTAssertEqual(
            hex(JijmCrypto.frameNonce(direction: .clientToServer, counter: 0x0102_0304_0506_0708)),
            "000000000102030405060708"
        )
    }

    // MARK: - Encrypted frames

    func testFrameRoundTrip() throws {
        let sender = JijmFrameCodec(c2s: Data(repeating: 0x11, count: 32),
                                    s2c: Data(repeating: 0x22, count: 32))
        let receiver = JijmFrameCodec(c2s: Data(repeating: 0x11, count: 32),
                                      s2c: Data(repeating: 0x22, count: 32))

        let payload = Data("{\"event\":\"notice\"}".utf8)
        let frame = try XCTUnwrap(sender.seal(direction: .clientToServer, plaintext: payload))

        // [u32 LE ciphertext length][ciphertext + tag]
        XCTAssertEqual(frame.count, 4 + payload.count + 16)
        let declared = frame.prefix(4).withUnsafeBytes { UInt32(littleEndian: $0.loadUnaligned(as: UInt32.self)) }
        XCTAssertEqual(Int(declared), payload.count + 16)

        let opened = try receiver.open(direction: .clientToServer, frame: frame)
        XCTAssertEqual(opened, payload)
    }

    func testFrameRejectsTampering() throws {
        let sender = JijmFrameCodec(c2s: Data(repeating: 0x33, count: 32),
                                    s2c: Data(repeating: 0x44, count: 32))
        let receiver = JijmFrameCodec(c2s: Data(repeating: 0x33, count: 32),
                                      s2c: Data(repeating: 0x44, count: 32))
        var frame = try XCTUnwrap(sender.seal(direction: .clientToServer, plaintext: Data("hello".utf8)))
        frame[frame.count - 1] ^= 0xff

        XCTAssertThrowsError(try receiver.open(direction: .clientToServer, frame: frame))
    }

    func testFrameRejectsWrongDirection() throws {
        let sender = JijmFrameCodec(c2s: Data(repeating: 0x55, count: 32),
                                    s2c: Data(repeating: 0x66, count: 32))
        let receiver = JijmFrameCodec(c2s: Data(repeating: 0x55, count: 32),
                                      s2c: Data(repeating: 0x66, count: 32))
        let frame = try XCTUnwrap(sender.seal(direction: .clientToServer, plaintext: Data("hello".utf8)))

        XCTAssertThrowsError(try receiver.open(direction: .serverToClient, frame: frame))
    }

    func testFrameRejectsReplayAndOutOfOrder() throws {
        let sender = JijmFrameCodec(c2s: Data(repeating: 0x77, count: 32),
                                    s2c: Data(repeating: 0x88, count: 32))
        let receiver = JijmFrameCodec(c2s: Data(repeating: 0x77, count: 32),
                                      s2c: Data(repeating: 0x88, count: 32))
        let first = try XCTUnwrap(sender.seal(direction: .clientToServer, plaintext: Data("one".utf8)))
        let second = try XCTUnwrap(sender.seal(direction: .clientToServer, plaintext: Data("two".utf8)))

        XCTAssertEqual(try receiver.open(direction: .clientToServer, frame: first), Data("one".utf8))
        // Replaying the first frame must fail: the counter has advanced.
        XCTAssertThrowsError(try receiver.open(direction: .clientToServer, frame: first))
        // The receiver's counter is unchanged by the failed open, so the next
        // in-order frame still opens.
        XCTAssertEqual(try receiver.open(direction: .clientToServer, frame: second), Data("two".utf8))
    }

    func testFrameRejectsOversizedLength() {
        let receiver = JijmFrameCodec(c2s: Data(repeating: 0x99, count: 32),
                                      s2c: Data(repeating: 0xaa, count: 32))
        var frame = Data()
        var tooLarge = UInt32(JijmFrameCodec.maxFrameSize + 1).littleEndian
        withUnsafeBytes(of: &tooLarge) { frame.append(contentsOf: $0) }
        frame.append(Data(repeating: 0, count: 32))

        XCTAssertThrowsError(try receiver.open(direction: .clientToServer, frame: frame)) { error in
            XCTAssertEqual(error as? JijmFrameError, .tooLarge)
        }
    }

    func testFrameSealBounds() {
        let codec = JijmFrameCodec(c2s: Data(repeating: 0x01, count: 32),
                                   s2c: Data(repeating: 0x02, count: 32))
        let maxPlaintext = JijmFrameCodec.maxFrameSize - 16
        XCTAssertNotNil(codec.seal(direction: .clientToServer,
                                   plaintext: Data(repeating: 0x41, count: maxPlaintext)))
        XCTAssertNil(codec.seal(direction: .clientToServer,
                                plaintext: Data(repeating: 0x41, count: maxPlaintext + 1)))
    }

    // MARK: - Handshake v2 (X25519) vectors

    /// The Go fixture at `internal/remote/testdata/handshake_v2_vectors.json`,
    /// copied into this test bundle by `ios/project.yml`. Both implementations
    /// derive from the same numbers, so a one-sided tweak cannot pass.
    private struct HandshakeVectors: Decodable {
        let handshakeVersion: Int
        let pskHex: String
        let deviceID: String
        let cNonce: String
        let sNonce: String
        let clientEphPrivateHex: String
        let clientEphPublic: String
        let serverEphPrivateHex: String
        let serverEphPublic: String
        let sharedSecretHex: String
        let helloProofHex: String
        let welcomeProofHex: String
        let keyC2SHex: String
        let keyS2CHex: String

        enum CodingKeys: String, CodingKey {
            case handshakeVersion = "handshake_version"
            case pskHex = "psk_hex"
            case deviceID = "device_id"
            case cNonce = "c_nonce"
            case sNonce = "s_nonce"
            case clientEphPrivateHex = "client_eph_private_hex"
            case clientEphPublic = "client_eph_public"
            case serverEphPrivateHex = "server_eph_private_hex"
            case serverEphPublic = "server_eph_public"
            case sharedSecretHex = "shared_secret_hex"
            case helloProofHex = "hello_proof_hex"
            case welcomeProofHex = "welcome_proof_hex"
            case keyC2SHex = "key_c2s_hex"
            case keyS2CHex = "key_s2c_hex"
        }
    }

    private func handshakeVectors() throws -> HandshakeVectors {
        let bundle = Bundle(for: JijmCryptoTests.self)
        let url = try XCTUnwrap(
            bundle.url(forResource: "handshake_v2_vectors", withExtension: "json"),
            "handshake_v2_vectors.json missing from the test bundle"
        )
        return try JSONDecoder().decode(HandshakeVectors.self, from: Data(contentsOf: url))
    }

    func testHandshakeV2VectorsMatchGo() throws {
        let v = try handshakeVectors()
        XCTAssertEqual(v.handshakeVersion, JijmCrypto.handshakeVersion)

        let psk = data(hex: v.pskHex)
        let clientKey = try Curve25519.KeyAgreement.PrivateKey(
            rawRepresentation: data(hex: v.clientEphPrivateHex)
        )
        let serverKey = try Curve25519.KeyAgreement.PrivateKey(
            rawRepresentation: data(hex: v.serverEphPrivateHex)
        )
        XCTAssertEqual(Data(clientKey.publicKey.rawRepresentation).base64URLEncodedString,
                       v.clientEphPublic)
        XCTAssertEqual(Data(serverKey.publicKey.rawRepresentation).base64URLEncodedString,
                       v.serverEphPublic)

        let shared = try JijmCrypto.sharedSecret(
            privateKey: clientKey,
            peerText: v.serverEphPublic
        )
        XCTAssertEqual(hex(shared), v.sharedSecretHex)
        XCTAssertEqual(
            try JijmCrypto.sharedSecret(privateKey: serverKey, peerText: v.clientEphPublic),
            shared
        )

        let hello = JijmCrypto.helloProof(
            psk: psk,
            version: v.handshakeVersion,
            deviceID: v.deviceID,
            cNonce: v.cNonce,
            clientEphemeral: v.clientEphPublic
        )
        XCTAssertEqual(hex(hello), v.helloProofHex)

        let welcome = JijmCrypto.welcomeProof(
            psk: psk,
            version: v.handshakeVersion,
            deviceID: v.deviceID,
            cNonce: v.cNonce,
            sNonce: v.sNonce,
            clientEphemeral: v.clientEphPublic,
            serverEphemeral: v.serverEphPublic
        )
        XCTAssertEqual(hex(welcome), v.welcomeProofHex)

        let keys = JijmCrypto.sessionKeys(
            psk: psk,
            version: v.handshakeVersion,
            deviceID: v.deviceID,
            cNonce: v.cNonce,
            sNonce: v.sNonce,
            clientEphemeral: v.clientEphPublic,
            serverEphemeral: v.serverEphPublic,
            sharedSecret: shared
        )
        XCTAssertEqual(hex(keys.c2s), v.keyC2SHex)
        XCTAssertEqual(hex(keys.s2c), v.keyS2CHex)
        XCTAssertNotEqual(keys.c2s, keys.s2c)
    }

    func testHandshakeV2ProofsBindTranscript() throws {
        let v = try handshakeVectors()
        let psk = data(hex: v.pskHex)
        let hello = JijmCrypto.helloProof(
            psk: psk, version: v.handshakeVersion, deviceID: v.deviceID,
            cNonce: v.cNonce, clientEphemeral: v.clientEphPublic
        )
        XCTAssertNotEqual(hello, JijmCrypto.helloProof(
            psk: psk, version: v.handshakeVersion + 1, deviceID: v.deviceID,
            cNonce: v.cNonce, clientEphemeral: v.clientEphPublic
        ))
        XCTAssertNotEqual(hello, JijmCrypto.helloProof(
            psk: psk, version: v.handshakeVersion, deviceID: v.deviceID + "x",
            cNonce: v.cNonce, clientEphemeral: v.clientEphPublic
        ))
        XCTAssertNotEqual(hello, JijmCrypto.helloProof(
            psk: psk, version: v.handshakeVersion, deviceID: v.deviceID,
            cNonce: v.cNonce, clientEphemeral: v.serverEphPublic
        ))

        let welcome = JijmCrypto.welcomeProof(
            psk: psk, version: v.handshakeVersion, deviceID: v.deviceID,
            cNonce: v.cNonce, sNonce: v.sNonce,
            clientEphemeral: v.clientEphPublic, serverEphemeral: v.serverEphPublic
        )
        XCTAssertNotEqual(welcome, JijmCrypto.welcomeProof(
            psk: psk, version: v.handshakeVersion, deviceID: v.deviceID,
            cNonce: v.cNonce, sNonce: v.sNonce + "x",
            clientEphemeral: v.clientEphPublic, serverEphemeral: v.serverEphPublic
        ))
        XCTAssertNotEqual(welcome, JijmCrypto.welcomeProof(
            psk: psk, version: v.handshakeVersion, deviceID: v.deviceID,
            cNonce: v.cNonce, sNonce: v.sNonce,
            clientEphemeral: v.serverEphPublic, serverEphemeral: v.serverEphPublic
        ))
        XCTAssertNotEqual(welcome, JijmCrypto.welcomeProof(
            psk: psk, version: v.handshakeVersion, deviceID: v.deviceID,
            cNonce: v.cNonce, sNonce: v.sNonce,
            clientEphemeral: v.clientEphPublic, serverEphemeral: v.clientEphPublic
        ))
    }

    func testHandshakeV2RoundTrip() throws {
        let client = JijmCrypto.newEphemeralKey()
        let server = JijmCrypto.newEphemeralKey()
        let clientSecret = try JijmCrypto.sharedSecret(
            privateKey: client.privateKey, peerText: server.publicKeyText
        )
        let serverSecret = try JijmCrypto.sharedSecret(
            privateKey: server.privateKey, peerText: client.publicKeyText
        )
        XCTAssertEqual(clientSecret, serverSecret)
        XCTAssertEqual(clientSecret.count, 32)
        XCTAssertFalse(clientSecret.allSatisfy { $0 == 0 })
    }

    func testHandshakeV2RejectsMalformedKeys() throws {
        for text in ["", "AAAA", String(repeating: "A", count: 44), "not base64!!"] {
            XCTAssertThrowsError(try JijmCrypto.ephemeralPublicKey(from: text), text)
        }
        let key = JijmCrypto.newEphemeralKey()
        let zero = Data(repeating: 0, count: 32).base64URLEncodedString
        XCTAssertThrowsError(
            try JijmCrypto.sharedSecret(privateKey: key.privateKey, peerText: zero)
        )
        var one = Data(repeating: 0, count: 32)
        one[0] = 1
        XCTAssertThrowsError(
            try JijmCrypto.sharedSecret(
                privateKey: key.privateKey,
                peerText: one.base64URLEncodedString
            )
        )
    }
}
