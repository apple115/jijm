import XCTest
@testable import JijmMobile

final class PairingTests: XCTestCase {
    private let fingerprint = String(repeating: "ab", count: 32)
    private let psk = Data((0..<32).map { UInt8($0) })

    private func makePairing() -> JijmPairing {
        JijmPairing(
            version: 1,
            deviceID: "6E03F35C-2A01-4D5B-A840-F3958C935A51",
            deviceName: "iPhone",
            certFingerprint: fingerprint,
            psk: psk,
            port: 47800,
            hosts: ["192.168.1.10", "127.0.0.1"]
        )
    }

    func testURIRoundTripWithTwoHostsAndPSK() throws {
        let pairing = makePairing()
        let uri = try pairing.uri()

        XCTAssertTrue(uri.hasPrefix("jijm://pair?"))
        XCTAssertTrue(uri.contains("v=1"))
        XCTAssertTrue(uri.contains("device_id=6E03F35C-2A01-4D5B-A840-F3958C935A51"))
        XCTAssertTrue(uri.contains("host=192.168.1.10"))
        XCTAssertTrue(uri.contains("host=127.0.0.1"))
        XCTAssertTrue(uri.contains("port=47800"))
        XCTAssertTrue(uri.contains("fp=\(fingerprint)"))
        // "iPhone" in unpadded base64url.
        XCTAssertTrue(uri.contains("name=aVBob25l"))
        // The PSK is base64url, never hex or the raw bytes.
        XCTAssertEqual(
            psk.base64URLEncodedString,
            "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8"
        )
        XCTAssertTrue(uri.contains("psk=AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8"))

        let parsed = try JijmPairing(string: uri)
        XCTAssertEqual(parsed, pairing)
    }

    func testParsesGoGeneratedURI() throws {
        // Shape produced by internal/remote.PairingURI: url.Values.Encode orders
        // keys alphabetically and repeats host.
        let uri = "jijm://pair?device_id=abc-123&fp=\(fingerprint)"
            + "&host=10.0.0.2&host=127.0.0.1&name=aVBob25l&port=47800"
            + "&psk=AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8&v=1"
        let parsed = try JijmPairing(string: uri)

        XCTAssertEqual(parsed.version, 1)
        XCTAssertEqual(parsed.deviceID, "abc-123")
        XCTAssertEqual(parsed.deviceName, "iPhone")
        XCTAssertEqual(parsed.certFingerprint, fingerprint)
        XCTAssertEqual(parsed.psk, psk)
        XCTAssertEqual(parsed.port, 47800)
        XCTAssertEqual(parsed.hosts, ["10.0.0.2", "127.0.0.1"])
    }

    func testURLAcceptsPairScheme() throws {
        let pairing = makePairing()
        let url = try XCTUnwrap(URL(string: pairing.uri()))
        XCTAssertEqual(try JijmPairing(url: url), pairing)
    }

    func testRejectsWrongScheme() {
        XCTAssertThrowsError(try JijmPairing(string: "https://pair?v=1")) { error in
            XCTAssertEqual(error as? PairingError, .notAJijmPairingURI)
        }
        XCTAssertThrowsError(try JijmPairing(string: "jijm://connect?v=1")) { error in
            XCTAssertEqual(error as? PairingError, .notAJijmPairingURI)
        }
    }

    func testRejectsUnsupportedVersion() {
        XCTAssertThrowsError(try JijmPairing(string: validURI(replacing: "v=1", with: "v=2"))) { error in
            XCTAssertEqual(error as? PairingError, .unsupportedVersion)
        }
    }

    func testRejectsBadPort() {
        for port in ["80", "1023", "65536", "abc"] {
            XCTAssertThrowsError(try JijmPairing(string: validURI(replacing: "port=47800", with: "port=\(port)"))) { error in
                XCTAssertEqual(error as? PairingError, .invalidPort, "port \(port)")
            }
        }
    }

    func testRejectsShortPSK() {
        // 16 bytes, base64url of 0x00..0x0f.
        let short = Data((0..<16).map { UInt8($0) }).base64URLEncodedString
        XCTAssertThrowsError(
            try JijmPairing(string: validURI(replacing: shortPSK, with: short))
        ) { error in
            XCTAssertEqual(error as? PairingError, .invalidPSK)
        }
    }

    func testRejectsMissingDeviceID() {
        XCTAssertThrowsError(try JijmPairing(string: validURI(replacing: "device_id=abc-123", with: "device_id="))) { error in
            XCTAssertEqual(error as? PairingError, .missingDeviceID)
        }
    }

    func testRejectsBadFingerprint() {
        for fp in ["abc", String(repeating: "zz", count: 32)] {
            XCTAssertThrowsError(
                try JijmPairing(string: validURI(replacing: fingerprint, with: fp))
            ) { error in
                XCTAssertEqual(error as? PairingError, .invalidFingerprint, "fingerprint \(fp)")
            }
        }
    }

    func testRejectsNoHosts() {
        XCTAssertThrowsError(
            try JijmPairing(string: validURI(replacing: "&host=10.0.0.2&host=127.0.0.1", with: ""))
        ) { error in
            XCTAssertEqual(error as? PairingError, .noHosts)
        }
    }

    func testBuildRejectsInvalidPairing() {
        var pairing = makePairing()
        pairing.psk = Data(repeating: 1, count: 31)
        XCTAssertThrowsError(try pairing.uri())
    }

    // MARK: - Relay

    private let room = "0123456789abcdef0123456789abcdef"
    private let relayBase = "wss://jijm-relay.example.workers.dev"

    private func makeRelayPairing(hosts: [String] = ["192.168.1.10"]) -> JijmPairing {
        var pairing = makePairing()
        pairing.hosts = hosts
        pairing.relay = relayBase
        pairing.room = room
        return pairing
    }

    func testRelayURIRoundTrip() throws {
        let pairing = makeRelayPairing()
        let uri = try pairing.uri()

        XCTAssertTrue(uri.contains("relay=wss%3A%2F%2Fjijm-relay.example.workers.dev")
            || uri.contains("relay=wss://jijm-relay.example.workers.dev"))
        XCTAssertTrue(uri.contains("room=\(room)"))

        let parsed = try JijmPairing(string: uri)
        XCTAssertEqual(parsed, pairing)
        XCTAssertEqual(parsed.relay, relayBase)
        XCTAssertEqual(parsed.room, room)
    }

    func testRelayOnlyURIRoundTripWithoutHosts() throws {
        let pairing = makeRelayPairing(hosts: [])
        let uri = try pairing.uri()

        XCTAssertFalse(uri.contains("host="))

        let parsed = try JijmPairing(string: uri)
        XCTAssertEqual(parsed, pairing)
        XCTAssertTrue(parsed.hosts.isEmpty)
        XCTAssertEqual(parsed.relay, relayBase)
        XCTAssertEqual(parsed.room, room)
    }

    func testLegacyLinkWithoutRelayStillParses() throws {
        let pairing = makePairing()
        XCTAssertNil(pairing.relay)
        XCTAssertNil(pairing.room)
        let parsed = try JijmPairing(string: try pairing.uri())
        XCTAssertEqual(parsed, pairing)
        XCTAssertNil(parsed.relay)
        XCTAssertNil(parsed.room)
    }

    func testRelayWithoutRoomIsRejected() throws {
        var pairing = makePairing()
        pairing.relay = relayBase
        XCTAssertThrowsError(try pairing.validate()) { error in
            XCTAssertEqual(error as? PairingError, .invalidRelay)
        }

        let encoded = relayBase.addingPercentEncoding(withAllowedCharacters: .alphanumerics) ?? relayBase
        XCTAssertThrowsError(
            try JijmPairing(string: try makePairing().uri() + "&relay=\(encoded)")
        ) { error in
            XCTAssertEqual(error as? PairingError, .invalidRelay)
        }
    }

    func testRoomWithoutRelayIsRejected() {
        var pairing = makePairing()
        pairing.room = room
        XCTAssertThrowsError(try pairing.validate()) { error in
            XCTAssertEqual(error as? PairingError, .invalidRelay)
        }
    }

    func testRelayMustUseWSSExceptForLoopback() {
        var pairing = makeRelayPairing()
        for relay in [
            "https://jijm-relay.example.workers.dev",
            "ws://jijm-relay.example.workers.dev",
            "wss://",
            "not-a-url"
        ] {
            pairing.relay = relay
            XCTAssertThrowsError(try pairing.validate(), "relay \(relay)") { error in
                XCTAssertEqual(error as? PairingError, .invalidRelay, "relay \(relay)")
            }
        }

        for relay in ["ws://127.0.0.1:8787", "ws://localhost:8787", "ws://[::1]:8787"] {
            pairing.relay = relay
            XCTAssertNoThrow(try pairing.validate(), "loopback relay \(relay)")
        }
    }

    func testRelayBaseIsCanonicalizedWithoutTrailingSlash() throws {
        let parsed = try JijmPairing(string: validURIWithRelay(
            relay: "wss://jijm-relay.example.workers.dev/",
            room: room
        ))
        XCTAssertEqual(parsed.relay, "wss://jijm-relay.example.workers.dev")
    }

    /// The desktop may render its stored https setting into a link; parsing
    /// canonicalizes it to wss instead of rejecting the link.
    func testPairingStringAcceptsHTTPSRelayAndCanonicalizesToWSS() throws {
        let parsed = try JijmPairing(string: validURIWithRelay(
            relay: "https://jijm-relay.example.workers.dev",
            room: room
        ))
        XCTAssertEqual(parsed.relay, "wss://jijm-relay.example.workers.dev")
    }

    func testRoomMustBeThirtyTwoLowercaseHexCharacters() {
        var pairing = makeRelayPairing()
        for bad in [
            String(repeating: "A", count: 32),
            String(repeating: "a", count: 31),
            String(repeating: "a", count: 33),
            String(repeating: "g", count: 32),
            ""
        ] {
            pairing.room = bad
            XCTAssertThrowsError(try pairing.validate(), "room \(bad)") { error in
                XCTAssertEqual(error as? PairingError, .invalidRoom, "room \(bad)")
            }
        }
    }

    private func validURIWithRelay(relay: String, room: String) throws -> String {
        let base = try makePairing().uri()
        let encoded = relay.addingPercentEncoding(withAllowedCharacters: .alphanumerics) ?? relay
        return base + "&relay=\(encoded)&room=\(room)"
    }

    // MARK: - Workspace identity (spec 8.1)

    func testParsesWorkspaceHostIdAndKind() throws {
        let workspaceID = "8f3a1c2d4e5f6071"
        let hostID = "0011223344556677"
        let uri = validURIString
            + "&kind=macos&host=\(hostID)&workspace=\(workspaceID)"
        let parsed = try JijmPairing(string: uri)

        XCTAssertEqual(parsed.workspaceID, workspaceID)
        XCTAssertEqual(parsed.hostID, hostID)
        XCTAssertEqual(parsed.kind, "macos")
        // The 16-hex host param is the host id, not a connect address.
        XCTAssertEqual(parsed.hosts, ["10.0.0.2", "127.0.0.1"])
    }

    func testOldPairingLinkLeavesWorkspaceFieldsAbsent() throws {
        let parsed = try JijmPairing(string: validURIString)
        XCTAssertNil(parsed.workspaceID)
        XCTAssertNil(parsed.hostID)
        XCTAssertNil(parsed.kind)
        XCTAssertEqual(parsed.hosts, ["10.0.0.2", "127.0.0.1"])
    }

    func testURIRoundTripsWorkspaceHostAndKind() throws {
        var pairing = makePairing()
        pairing.workspaceID = "8f3a1c2d4e5f6071"
        pairing.hostID = "0011223344556677"
        pairing.kind = "vps"

        let uri = try pairing.uri()
        XCTAssertTrue(uri.contains("workspace=8f3a1c2d4e5f6071"))
        XCTAssertTrue(uri.contains("host=0011223344556677"))
        XCTAssertTrue(uri.contains("kind=vps"))

        let parsed = try JijmPairing(string: uri)
        XCTAssertEqual(parsed, pairing)
        XCTAssertEqual(parsed.hosts, pairing.hosts)
    }

    func testPairingRecordPersistsWorkspaceIdentity() throws {
        var pairing = makePairing()
        pairing.workspaceID = "8f3a1c2d4e5f6071"
        pairing.hostID = "0011223344556677"
        pairing.kind = "linux"

        let store = MemoryPairingStore()
        try store.save(pairing)
        XCTAssertEqual(try store.load(), pairing)

        // An old record without the new keys still decodes.
        let legacy = """
        {"version":1,"deviceID":"abc","deviceName":"iPhone","certFingerprint":"\(fingerprint)","psk":"\(psk.base64EncodedString())","port":47800,"hosts":["10.0.0.2"]}
        """
        let decoded = try JSONDecoder().decode(
            JijmPairing.self, from: Data(legacy.utf8)
        )
        XCTAssertNil(decoded.workspaceID)
    }

    // MARK: - Keychain store (in-memory injection)

    func testMemoryStoreRoundTrip() throws {
        let store = MemoryPairingStore()
        XCTAssertNil(try store.load())

        for pairing in [makePairing(), makeRelayPairing(hosts: [])] {
            try store.save(pairing)
            XCTAssertEqual(try store.load(), pairing)

            try store.delete()
            XCTAssertNil(try store.load())
        }
    }

    func testKeychainStoreRoundTrip() throws {
        // Use a unique service so the test never touches the app's real
        // pairing entry. Unsigned simulator test hosts cannot use the
        // keychain (errSecMissingEntitlement, -34018), so skip in that case;
        // the injectable memory store above covers the pairing logic.
        let store = KeychainPairingStore(
            service: "dev.jijm.mobile.pairing.tests.\(UUID().uuidString)",
            account: "default"
        )
        defer { try? store.delete() }
        let initial: JijmPairing?
        do {
            initial = try store.load()
        } catch let error as KeychainError where error.status == -34018 {
            throw XCTSkip("Keychain requires a signed test host")
        }
        XCTAssertNil(initial)

        for pairing in [makePairing(), makeRelayPairing(hosts: [])] {
            try store.save(pairing)
            XCTAssertEqual(try store.load(), pairing)
        }

        try store.delete()
        XCTAssertNil(try store.load())
    }

    // MARK: - Helpers

    private var shortPSK: String {
        "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8"
    }

    private var validURIString: String {
        "jijm://pair?device_id=abc-123&fp=\(fingerprint)"
            + "&host=10.0.0.2&host=127.0.0.1&name=aVBob25l&port=47800"
            + "&psk=\(shortPSK)&v=1"
    }

    private func validURI(replacing needle: String, with replacement: String) -> String {
        validURIString.replacingOccurrences(of: needle, with: replacement)
    }
}
