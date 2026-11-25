import Network
import XCTest
@testable import JijmMobile

final class HostPreviewTests: XCTestCase {
    func testPreviewKeepsTheDocumentOriginAndFullURL() throws {
        let url = try XCTUnwrap(URL(string: "http://localhost:27319/document/example?key=x%2By#section"))
        let target = try XCTUnwrap(HostPreviewTarget(url))

        XCTAssertEqual(target.host, "localhost")
        XCTAssertEqual(target.port, 27319)
        XCTAssertEqual(target.url, url)
    }

    func testWildcardListenerAddressIsOpenedAsLoopback() throws {
        let url = try XCTUnwrap(URL(string: "http://0.0.0.0:5173/preview"))
        let target = try XCTUnwrap(HostPreviewTarget(url))

        XCTAssertEqual(target.host, "127.0.0.1")
        XCTAssertEqual(target.url.absoluteString, "http://127.0.0.1:5173/preview")
    }

    func testPreviewRejectsAddressesOutsideHostTunnelPolicy() throws {
        for address in ["http://localhost.example.com:5173", "http://192.168.1.1:5173", "http://localhost:80"] {
            XCTAssertNil(HostPreviewTarget(try XCTUnwrap(URL(string: address))), address)
        }
    }

    @MainActor
    func testLocalhostListenerAcceptsBothLoopbackFamilies() async throws {
        let listener = try HostPreviewTarget.makeListener(host: "localhost", port: .any)
        defer { listener.cancel() }
        let ready = expectation(description: "Listener is ready")
        let accepted = expectation(description: "IPv4 and IPv6 peers are accepted")
        accepted.expectedFulfillmentCount = 2
        listener.stateUpdateHandler = { state in
            if case .ready = state { ready.fulfill() }
        }
        listener.newConnectionHandler = { connection in
            defer { connection.cancel() }
            if HostPreviewTarget.isLoopbackPeer(connection.endpoint) { accepted.fulfill() }
        }
        listener.start(queue: .main)
        await fulfillment(of: [ready], timeout: 3)
        let port = try XCTUnwrap(listener.port)
        let peers: [NWEndpoint.Host] = ["127.0.0.1", "::1"]
        let connections = peers.map { NWConnection(host: $0, port: port, using: .tcp) }
        defer { connections.forEach { $0.cancel() } }
        connections.forEach { $0.start(queue: .main) }
        await fulfillment(of: [accepted], timeout: 3)
    }

    func testRawTunnelBytesBufferedAfterAckArePreserved() async throws {
        let reader = JijmByteReader(chunks: AsyncThrowingStream { continuation in
            continuation.yield(Data("{\"t\":\"tunnel\",\"ok\":true}\nHTTP/1.1 200 OK\r\n".utf8))
            continuation.finish()
        })

        _ = try await reader.readLine()
        let bytes = try await reader.readChunk()
        XCTAssertEqual(bytes, Data("HTTP/1.1 200 OK\r\n".utf8))
    }
}
