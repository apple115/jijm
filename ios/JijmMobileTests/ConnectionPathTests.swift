import XCTest
@testable import JijmMobile

/// The Settings card names the network a direct dial won on, and the endpoint
/// it is actually using, instead of a generic 直连.
final class ConnectionPathTests: XCTestCase {
    func testLANAddressIsNamedOnTheLAN() {
        let path = ConnectionPath.direct(address: "192.168.1.20", port: 47800)

        XCTAssertEqual(path.directKind, .lan)
        XCTAssertEqual(path.displayLabel, "局域网直连")
        XCTAssertEqual(path.endpoint, "192.168.1.20:47800")
    }

    func testTailscaleCGNATAddressIsNamedTailscale() {
        let path = ConnectionPath.direct(address: "100.127.29.42", port: 47800)

        XCTAssertEqual(path.directKind, .tailscale)
        XCTAssertEqual(path.displayLabel, "Tailscale 直连")
    }

    func testTailscaleIPv6AddressIsNamedTailscale() {
        let path = ConnectionPath.direct(address: "fd7a:115c:a1e0::42", port: 47800)

        XCTAssertEqual(path.directKind, .tailscale)
        XCTAssertEqual(path.displayLabel, "Tailscale 直连")
    }

    func testLoopbackAddressIsNamedThisMachine() {
        let path = ConnectionPath.direct(address: "127.0.0.1", port: 47800)

        XCTAssertEqual(path.directKind, .local)
        XCTAssertEqual(path.displayLabel, "本机直连")
        XCTAssertEqual(path.endpoint, "127.0.0.1:47800")
    }

    func testPublicAddressIsNamedAsPublic() {
        let path = ConnectionPath.direct(address: "203.0.113.10", port: 47800)

        XCTAssertEqual(path.directKind, .internet)
        XCTAssertEqual(path.displayLabel, "公网直连")
    }

    func testRelayNamesItsHostAndHasNoDirectEndpoint() {
        let path = ConnectionPath.relay(host: "relay.example.com")

        XCTAssertNil(path.directKind)
        XCTAssertNil(path.endpoint)
        XCTAssertEqual(path.displayLabel, "中转：relay.example.com")
    }
}
