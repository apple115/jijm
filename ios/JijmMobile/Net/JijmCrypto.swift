import CryptoKit
import Foundation
import Security

/// Directions are the first byte of every AEAD nonce. The Go server uses the
/// same values in `internal/remote/crypto.go`.
enum JijmChannelDirection: UInt8, Sendable {
    case clientToServer = 0
    case serverToClient = 1
}

enum JijmFrameError: Error, Equatable {
    case malformed
    case tooLarge
    case authenticationFailed
}

enum JijmCryptoError: Error, Equatable {
    /// A handshake key was malformed, low-order, or produced an all-zero
    /// shared secret.
    case invalidHandshakeKey
}

/// Cryptographic primitives shared with the Go side of the protocol.
///
/// Only standard constructions are used: HMAC-SHA256, HKDF-SHA256,
/// ChaChaPoly and Curve25519 key agreement from CryptoKit. Handshake proof
/// strings are the literal UTF-8 concatenation of their fields, matching
/// `internal/remote/crypto.go`.
enum JijmCrypto {
    static let keySize = 32
    /// Application handshake version. The pairing link stays at version 1;
    /// this is the hello/welcome exchange version that adds X25519.
    static let handshakeVersion = 2

    // MARK: - HMAC

    static func hmacSHA256(key: Data, data: Data) -> Data {
        let mac = HMAC<SHA256>.authenticationCode(for: data, using: SymmetricKey(data: key))
        return Data(mac)
    }

    static func hmacSHA256(key: Data, parts: [String]) -> Data {
        var joined = Data()
        for part in parts {
            joined.append(Data(part.utf8))
        }
        return hmacSHA256(key: key, data: joined)
    }

    // MARK: - HKDF

    static func hkdfSHA256(ikm: Data, salt: Data, info: Data, outputByteCount: Int) -> Data {
        let derived = HKDF<SHA256>.deriveKey(
            inputKeyMaterial: SymmetricKey(data: ikm),
            salt: salt,
            info: info,
            outputByteCount: outputByteCount
        )
        return derived.withUnsafeBytes { Data($0) }
    }

    // MARK: - X25519 handshake keys

    /// One connection's ephemeral key pair. The private half never leaves
    /// this process, so a later PSK leak cannot decrypt recorded traffic.
    struct EphemeralKey {
        let privateKey: Curve25519.KeyAgreement.PrivateKey

        var publicKeyText: String {
            privateKey.publicKey.rawRepresentation.base64URLEncodedString
        }
    }

    static func newEphemeralKey() -> EphemeralKey {
        EphemeralKey(privateKey: Curve25519.KeyAgreement.PrivateKey())
    }

    /// Decodes an unpadded base64url 32-byte X25519 public key. Anything else
    /// is rejected before any key agreement runs.
    static func ephemeralPublicKey(from text: String) throws -> Curve25519.KeyAgreement.PublicKey {
        guard let raw = Data(base64URLEncoded: text), raw.count == keySize else {
            throw JijmCryptoError.invalidHandshakeKey
        }
        do {
            return try Curve25519.KeyAgreement.PublicKey(rawRepresentation: raw)
        } catch {
            throw JijmCryptoError.invalidHandshakeKey
        }
    }

    /// X25519 between our ephemeral private key and the peer's wire key. A
    /// low-order peer point makes CryptoKit fail, and an all-zero result is
    /// rejected explicitly as the Go side does.
    static func sharedSecret(
        privateKey: Curve25519.KeyAgreement.PrivateKey,
        peerText: String
    ) throws -> Data {
        try sharedSecret(privateKey: privateKey, peer: ephemeralPublicKey(from: peerText))
    }

    static func sharedSecret(
        privateKey: Curve25519.KeyAgreement.PrivateKey,
        peer: Curve25519.KeyAgreement.PublicKey
    ) throws -> Data {
        let secret: SharedSecret
        do {
            secret = try privateKey.sharedSecretFromKeyAgreement(with: peer)
        } catch {
            throw JijmCryptoError.invalidHandshakeKey
        }
        let data = secret.withUnsafeBytes { Data($0) }
        guard data.count == keySize, data.contains(where: { $0 != 0 }) else {
            throw JijmCryptoError.invalidHandshakeKey
        }
        return data
    }

    // MARK: - Handshake

    /// HMAC-SHA256(psk, "jijm/2 hello" || hv || device_id || c_nonce ||
    /// client_eph)
    static func helloProof(
        psk: Data,
        version: Int,
        deviceID: String,
        cNonce: String,
        clientEphemeral: String
    ) -> Data {
        hmacSHA256(key: psk, parts: ["jijm/2 hello", String(version), deviceID, cNonce, clientEphemeral])
    }

    /// HMAC-SHA256(psk, "jijm/2 welcome" || hv || device_id || c_nonce ||
    /// s_nonce || client_eph || server_eph)
    static func welcomeProof(
        psk: Data,
        version: Int,
        deviceID: String,
        cNonce: String,
        sNonce: String,
        clientEphemeral: String,
        serverEphemeral: String
    ) -> Data {
        hmacSHA256(
            key: psk,
            parts: [
                "jijm/2 welcome", String(version), deviceID, cNonce, sNonce,
                clientEphemeral, serverEphemeral
            ]
        )
    }

    /// salt   = SHA-256("jijm/1 key" || hv || device_id || c_nonce ||
    ///                  s_nonce || client_eph || server_eph || shared_secret)
    /// keyC2S = HKDF-SHA256(psk, salt, "jijm/1 c2s", 32)
    /// keyS2C = HKDF-SHA256(psk, salt, "jijm/1 s2c", 32)
    static func sessionKeys(
        psk: Data,
        version: Int,
        deviceID: String,
        cNonce: String,
        sNonce: String,
        clientEphemeral: String,
        serverEphemeral: String,
        sharedSecret: Data
    ) -> (c2s: Data, s2c: Data) {
        var saltInput = Data()
        for part in [
            "jijm/1 key", String(version), deviceID, cNonce, sNonce,
            clientEphemeral, serverEphemeral
        ] {
            saltInput.append(Data(part.utf8))
        }
        saltInput.append(sharedSecret)
        let salt = Data(SHA256.hash(data: saltInput))
        let c2s = hkdfSHA256(ikm: psk, salt: salt, info: Data("jijm/1 c2s".utf8), outputByteCount: keySize)
        let s2c = hkdfSHA256(ikm: psk, salt: salt, info: Data("jijm/1 s2c".utf8), outputByteCount: keySize)
        return (c2s, s2c)
    }

    // MARK: - ChaChaPoly

    /// Seals with an explicit 12-byte nonce. Returns ciphertext || tag.
    static func chachaSeal(key: Data, nonce: Data, aad: Data, plaintext: Data) throws -> Data {
        let box = try ChaChaPoly.seal(
            plaintext,
            using: SymmetricKey(data: key),
            nonce: try nonceBox(nonce),
            authenticating: aad
        )
        return Data(box.ciphertext) + Data(box.tag)
    }

    /// Opens ciphertext || tag with an explicit 12-byte nonce.
    static func chachaOpen(key: Data, nonce: Data, aad: Data, ciphertext: Data) throws -> Data {
        guard ciphertext.count >= 16 else { throw JijmFrameError.malformed }
        let body = Data(ciphertext.prefix(ciphertext.count - 16))
        let tag = Data(ciphertext.suffix(16))
        do {
            let box = try ChaChaPoly.SealedBox(
                nonce: try nonceBox(nonce),
                ciphertext: body,
                tag: tag
            )
            return try ChaChaPoly.open(
                box,
                using: SymmetricKey(data: key),
                authenticating: aad
            )
        } catch {
            throw JijmFrameError.authenticationFailed
        }
    }

    private static func nonceBox(_ nonce: Data) throws -> ChaChaPoly.Nonce {
        do {
            return try ChaChaPoly.Nonce(data: nonce)
        } catch {
            throw JijmFrameError.malformed
        }
    }

    /// 12-byte frame nonce: direction byte followed by an 11-byte big-endian
    /// counter. The server keeps the top three counter bytes zero.
    static func frameNonce(direction: JijmChannelDirection, counter: UInt64) -> Data {
        var nonce = Data(repeating: 0, count: 12)
        nonce[0] = direction.rawValue
        withUnsafeBytes(of: counter.bigEndian) { raw in
            nonce.replaceSubrange(4..<12, with: raw)
        }
        return nonce
    }

    /// Constant-time comparison for handshake proofs.
    static func constantTimeEquals(_ lhs: Data, _ rhs: Data) -> Bool {
        guard lhs.count == rhs.count else { return false }
        var difference: UInt8 = 0
        for index in lhs.indices {
            difference |= lhs[index] ^ rhs[index]
        }
        return difference == 0
    }

    // MARK: - Random

    static func randomBytes(_ count: Int) -> Data {
        var data = Data(count: count)
        let status = data.withUnsafeMutableBytes { buffer -> Int32 in
            guard let base = buffer.baseAddress else { return errSecParam }
            return SecRandomCopyBytes(kSecRandomDefault, count, base)
        }
        guard status == errSecSuccess else {
            return Data((0..<count).map { _ in UInt8.random(in: .min ... .max) })
        }
        return data
    }
}

/// Length-prefixed encrypted frame codec. Frames are
/// `[u32 LE ciphertext length][ciphertext || tag]`; each direction has its own
/// key and counters, matching `remote.FrameCodec`.
final class JijmFrameCodec {
    static let maxFrameSize = 1 << 20
    static let tagSize = 16

    private let keys: [Data]
    private var sendCounts = [UInt64](repeating: 0, count: 2)
    private var receiveCounts = [UInt64](repeating: 0, count: 2)

    init(c2s: Data, s2c: Data) {
        keys = [c2s, s2c]
    }

    /// Returns nil when the direction is invalid, the ciphertext cap is
    /// exceeded, or the counter is exhausted.
    func seal(direction: JijmChannelDirection, plaintext: Data) -> Data? {
        guard plaintext.count <= Self.maxFrameSize - Self.tagSize else { return nil }
        let slot = Int(direction.rawValue)
        let counter = sendCounts[slot]
        guard counter != UInt64.max else { return nil }

        let nonce = JijmCrypto.frameNonce(direction: direction, counter: counter)
        let aad = Data([direction.rawValue])
        guard let sealed = try? JijmCrypto.chachaSeal(
            key: keys[slot],
            nonce: nonce,
            aad: aad,
            plaintext: plaintext
        ) else {
            return nil
        }
        sendCounts[slot] = counter + 1

        var frame = Data(capacity: 4 + sealed.count)
        var length = UInt32(sealed.count).littleEndian
        withUnsafeBytes(of: &length) { frame.append(contentsOf: $0) }
        frame.append(sealed)
        return frame
    }

    /// Opens one frame received for the given direction. Frames must arrive in
    /// seal order. A failed open does not advance the receive counter.
    func open(direction: JijmChannelDirection, frame rawFrame: Data) throws -> Data {
        let frame = Data(rawFrame)
        guard frame.count >= 4 + Self.tagSize else { throw JijmFrameError.malformed }
        let size = Int(frame.littleEndianUInt32(at: 0))
        guard size <= Self.maxFrameSize else { throw JijmFrameError.tooLarge }
        guard size == frame.count - 4, size >= Self.tagSize else { throw JijmFrameError.malformed }

        let slot = Int(direction.rawValue)
        let counter = receiveCounts[slot]
        guard counter != UInt64.max else { throw JijmFrameError.malformed }

        let plaintext = try JijmCrypto.chachaOpen(
            key: keys[slot],
            nonce: JijmCrypto.frameNonce(direction: direction, counter: counter),
            aad: Data([direction.rawValue]),
            ciphertext: Data(frame.dropFirst(4))
        )
        receiveCounts[slot] = counter + 1
        return plaintext
    }
}

extension Data {
    /// Little-endian u32 at a byte offset. Callers guarantee four bytes exist.
    func littleEndianUInt32(at offset: Int) -> UInt32 {
        let start = index(startIndex, offsetBy: offset)
        var value: UInt32 = 0
        for byteOffset in 0..<4 {
            value |= UInt32(self[index(start, offsetBy: byteOffset)]) << (8 * UInt32(byteOffset))
        }
        return value
    }

    /// Unpadded base64url, matching Go's `base64.RawURLEncoding`.
    var base64URLEncodedString: String {
        base64EncodedString()
            .replacingOccurrences(of: "+", with: "-")
            .replacingOccurrences(of: "/", with: "_")
            .replacingOccurrences(of: "=", with: "")
    }

    /// Decodes unpadded base64url. Returns nil for invalid input.
    init?(base64URLEncoded string: String) {
        var base64 = string
            .replacingOccurrences(of: "-", with: "+")
            .replacingOccurrences(of: "_", with: "/")
        let remainder = base64.count % 4
        if remainder > 0 {
            base64 += String(repeating: "=", count: 4 - remainder)
        }
        guard let data = Data(base64Encoded: base64) else { return nil }
        self = data
    }
}
