import Darwin
import Foundation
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

    func testApplyingOriginRewritesIPv4FallbackPortAndIPv6PreservingQueryAndFragment() throws {
        let url = try XCTUnwrap(URL(string: "http://localhost:5173/document/example?key=x%2By#section"))
        let target = try XCTUnwrap(HostPreviewTarget(url))

        let v4 = try XCTUnwrap(target.applying(origin: "http://100.85.189.110:5173"))
        XCTAssertEqual(v4.absoluteString, "http://100.85.189.110:5173/document/example?key=x%2By#section")

        let fallbackPort = try XCTUnwrap(target.applying(origin: "http://100.85.189.110:49152"))
        XCTAssertEqual(fallbackPort.absoluteString, "http://100.85.189.110:49152/document/example?key=x%2By#section")

        let v6 = try XCTUnwrap(target.applying(origin: "http://[fd7a:115c:a1e0::1]:5173"))
        XCTAssertEqual(v6.absoluteString, "http://[fd7a:115c:a1e0::1]:5173/document/example?key=x%2By#section")
    }

    func testTailscalePreviewAddressesAreDetectedEvenWithoutTheHostFlag() {
        XCTAssertTrue(HostPreviewResolver.replyUsesTailscaleAddress(
            host: "100.93.225.64",
            tailscale: nil
        ))
        XCTAssertTrue(HostPreviewResolver.replyUsesTailscaleAddress(
            host: "fd7a:115c:a1e0::1",
            tailscale: false
        ))
        XCTAssertTrue(HostPreviewResolver.replyUsesTailscaleAddress(
            host: "192.168.1.20",
            tailscale: true
        ))
        XCTAssertFalse(HostPreviewResolver.replyUsesTailscaleAddress(
            host: "192.168.1.20",
            tailscale: nil
        ))
        XCTAssertFalse(HostPreviewResolver.replyUsesTailscaleAddress(
            host: "10.0.0.5",
            tailscale: false
        ))
    }

    func testResolverSuccessAndErrorMapping() async throws {
        let target = try XCTUnwrap(HostPreviewTarget(try XCTUnwrap(URL(string: "http://localhost:5173/app?a=1#frag"))))

        // The page is served from this device's loopback so it keeps a
        // trustworthy origin; the host address stays the external one.
        let previewPort: UInt16 = 40173
        let readyClient = PreviewFakeClient(
            state: .ready,
            handler: { host, port in
                XCTAssertEqual(host, "localhost")
                XCTAssertEqual(port, 5173)
                return PreviewOpenPayload(
                    url: "http://100.85.189.110:\(previewPort)",
                    host: "100.85.189.110",
                    port: Int(previewPort),
                    tailscale: true
                )
            }
        )
        let session = try await HostPreviewResolver.open(target: target, client: readyClient)
        XCTAssertEqual(session.url.host, "127.0.0.1")
        XCTAssertEqual(session.url.port, Int(previewPort))
        XCTAssertEqual(session.url.path, "/app")
        XCTAssertEqual(session.externalURL.absoluteString, "http://100.85.189.110:\(previewPort)/app?a=1#frag")
        XCTAssertEqual(session.displayHost, "100.85.189.110")
        XCTAssertEqual(session.port, Int(previewPort))
        XCTAssertTrue(session.isTailscale)
        session.stop()

        do {
            _ = try await HostPreviewResolver.open(target: target, client: PreviewFakeClient(state: .disconnected))
            XCTFail("expected hostOffline")
        } catch let error as HostPreviewError {
            XCTAssertEqual(error, .hostOffline)
        }

        let cases: [(JijmClientError, HostPreviewError)] = [
            (JijmClientError(code: "target_unavailable", message: "refused"), .targetUnavailable),
            (JijmClientError(code: "no_preview_address", message: "none"), .noPreviewAddress),
            (JijmClientError(code: "bad_request", message: "unknown method"), .hostOutdated),
        ]
        for (wireErr, expected) in cases {
            let client = PreviewFakeClient(state: .ready) { _, _ in throw wireErr }
            do {
                _ = try await HostPreviewResolver.open(target: target, client: client)
                XCTFail("expected \(expected)")
            } catch let error as HostPreviewError {
                XCTAssertEqual(error, expected)
            }
        }
    }

    /// The mirror keeps the app's own port when it is free here, so the
    /// authority the app expects travels unchanged.
    func testMirrorKeepsThePortWhenItIsFree() throws {
        let port = try LoopbackEcho.freePort()
        let mirror = try PreviewMirror(host: "127.0.0.1", port: port)
        defer { mirror.close() }
        XCTAssertEqual(mirror.port, port)
        XCTAssertEqual(mirror.origin.absoluteString, "http://127.0.0.1:\(port)")
    }

    /// The mirror carries bytes to the host app and back without parsing them.
    func testMirrorForwardsBytesToTheHost() async throws {
        let echo = try LoopbackEcho()
        defer { echo.stop() }

        let mirror = try PreviewMirror(host: "127.0.0.1", port: echo.port, listenPort: 0)
        defer { mirror.close() }
        XCTAssertNotEqual(mirror.port, echo.port)

        let reply = try await LoopbackEcho.roundTrip(to: mirror.port, payload: Data("ping over the mirror".utf8))
        XCTAssertEqual(String(decoding: reply, as: UTF8.self), "ping over the mirror")
    }
}

private final class LoopbackEcho: @unchecked Sendable {
    /// A port nothing listens on right now.
    static func freePort() throws -> UInt16 {
        let fd = socket(AF_INET, SOCK_STREAM, 0)
        guard fd >= 0 else { throw NSError(domain: "LoopbackEcho", code: 5) }
        defer { Darwin.close(fd) }
        var addr = sockaddr_in()
        addr.sin_len = UInt8(MemoryLayout<sockaddr_in>.size)
        addr.sin_family = sa_family_t(AF_INET)
        addr.sin_port = 0
        addr.sin_addr.s_addr = inet_addr("127.0.0.1")
        guard bind(fd, withUnsafePointer(to: &addr) { UnsafeRawPointer($0).assumingMemoryBound(to: sockaddr.self) }, socklen_t(MemoryLayout<sockaddr_in>.size)) == 0 else {
            throw NSError(domain: "LoopbackEcho", code: 6)
        }
        var bound = sockaddr_in()
        var length = socklen_t(MemoryLayout<sockaddr_in>.size)
        _ = getsockname(fd, withUnsafeMutablePointer(to: &bound) { UnsafeMutableRawPointer($0).assumingMemoryBound(to: sockaddr.self) }, &length)
        return UInt16(bigEndian: bound.sin_port)
    }

    let port: UInt16
    private let fd: Int32
    private let done = DispatchSemaphore(value: 0)

    init() throws {
        fd = socket(AF_INET, SOCK_STREAM, 0)
        guard fd >= 0 else { throw NSError(domain: "LoopbackEcho", code: 1) }
        var addr = sockaddr_in()
        addr.sin_len = UInt8(MemoryLayout<sockaddr_in>.size)
        addr.sin_family = sa_family_t(AF_INET)
        addr.sin_port = 0
        addr.sin_addr.s_addr = inet_addr("127.0.0.1")
        guard bind(fd, withUnsafePointer(to: &addr) { UnsafeRawPointer($0).assumingMemoryBound(to: sockaddr.self) }, socklen_t(MemoryLayout<sockaddr_in>.size)) == 0,
              listen(fd, 8) == 0 else {
            Darwin.close(fd)
            throw NSError(domain: "LoopbackEcho", code: 2)
        }
        var bound = sockaddr_in()
        var length = socklen_t(MemoryLayout<sockaddr_in>.size)
        _ = getsockname(fd, withUnsafeMutablePointer(to: &bound) { UnsafeMutableRawPointer($0).assumingMemoryBound(to: sockaddr.self) }, &length)
        port = UInt16(bigEndian: bound.sin_port)

        Thread.detachNewThread { [self] in
            while true {
                let client = Darwin.accept(fd, nil, nil)
                if client < 0 { break }
                var buffer = [UInt8](repeating: 0, count: 64 << 10)
                let read = recv(client, &buffer, buffer.count, 0)
                if read > 0 { _ = send(client, buffer, read, 0) }
                Darwin.close(client)
            }
            done.signal()
        }
    }

    func stop() {
        _ = Darwin.shutdown(fd, SHUT_RDWR)
        Darwin.close(fd)
    }

    static func roundTrip(to port: UInt16, payload: Data) async throws -> Data {
        var addr = sockaddr_in()
        addr.sin_len = UInt8(MemoryLayout<sockaddr_in>.size)
        addr.sin_family = sa_family_t(AF_INET)
        addr.sin_port = port.bigEndian
        addr.sin_addr.s_addr = inet_addr("127.0.0.1")
        let fd = socket(AF_INET, SOCK_STREAM, 0)
        guard fd >= 0, connect(fd, withUnsafePointer(to: &addr) { UnsafeRawPointer($0).assumingMemoryBound(to: sockaddr.self) }, socklen_t(MemoryLayout<sockaddr_in>.size)) == 0 else {
            throw NSError(domain: "LoopbackEcho", code: 3)
        }
        defer { Darwin.close(fd) }
        _ = payload.withUnsafeBytes { send(fd, $0.baseAddress, payload.count, 0) }
        var response = [UInt8](repeating: 0, count: payload.count)
        let read = recv(fd, &response, response.count, 0)
        guard read > 0 else { throw NSError(domain: "LoopbackEcho", code: 4) }
        return Data(response[0..<read])
    }
}

private final class PreviewFakeClient: JijmClientProtocol, @unchecked Sendable {
    let events: AsyncStream<ClientEvent>
    let state: ConnectionState
    let handler: @Sendable (String, Int) async throws -> PreviewOpenPayload

    init(
        state: ConnectionState,
        handler: @escaping @Sendable (String, Int) async throws -> PreviewOpenPayload = { _, _ in
            throw JijmClientError(code: "unsupported", message: nil)
        }
    ) {
        self.state = state
        self.handler = handler
        let (stream, continuation) = AsyncStream.makeStream(of: ClientEvent.self)
        continuation.finish()
        self.events = stream
    }

    func currentState() async -> ConnectionState { state }
    func currentPairing() async -> JijmPairing? { nil }
    func connect() async {}
    func disconnect() async {}
    func pair(with pairing: JijmPairing) async throws {}
    func unpair() async {}
    func openChat(_ chatID: String, haveVersion: UInt64?, syncEpoch: String?) async throws {}
    func closeChat() async throws {}
    func send(text: String, chatID: String, itemID: String?, images: [ChatImageUpload]) async throws {}
    func newChat(projectID: String?, chatID: String?) async throws -> String { "" }
    func resolveApproval(chatID: String, permissionID: Int, allow: Bool) async throws {}
    func answerQuestion(chatID: String, permissionID: Int, answers: [String: String]) async throws {}
    func interrupt(runID: String) async throws {}
    func interruptChat(chatID: String) async throws {}
    func sendChatBtw(chatID: String, text: String) async throws {}
    func interruptChatBtw(chatID: String) async throws {}
    func closeChatBtw(chatID: String) async throws {}
    func sendKeys(runID: String, keys: [String]) async throws {}
    func watchTerminal(runID: String) async throws -> String { "" }
    func unwatchTerminal() async throws {}
    func shellStatus() async throws -> ShellStatusPayload { ShellStatusPayload() }
    func shellStart() async throws -> ShellStatusPayload { ShellStatusPayload() }
    func shellRestart() async throws -> ShellStatusPayload { ShellStatusPayload() }
    func shellWatch() async throws -> ShellTextPayload { ShellTextPayload() }
    func shellUnwatch() async throws {}
    func shellInput(text: String, enter: Bool) async throws {}
    func shellKeys(keys: [String]) async throws {}
    func chatSettings(chatID: String) async throws -> ChatSettingsPayload { ChatSettingsPayload() }
    func setChatModel(chatID: String, value: String) async throws -> ChatSettingsPayload { ChatSettingsPayload() }
    func setChatEffort(chatID: String, value: String) async throws -> ChatSettingsPayload { ChatSettingsPayload() }
    func setChatPermission(chatID: String, value: String) async throws -> ChatSettingsPayload { ChatSettingsPayload() }
    func setChatEngine(chatID: String, value: String) async throws -> ChatSettingsPayload { ChatSettingsPayload() }
    func gitStatus(projectID: String) async throws -> GitStatusPayload { GitStatusPayload() }
    func gitDiff(projectID: String, entry: GitEntryPayload) async throws -> GitFileDiffPayload { GitFileDiffPayload() }
    func filesList(projectID: String, dir: String) async throws -> FilesListPayload { FilesListPayload() }
    func filesRead(projectID: String, path: String) async throws -> FilesReadPayload { FilesReadPayload() }
    func chatImage(chatID: String, itemID: String, index: Int) async throws -> ChatImagePayload { ChatImagePayload() }
    func botBoard(projectID: String) async throws -> BotBoardPayload { BotBoardPayload() }
    func botGoals(projectID: String) async throws -> BotGoalsPayload { BotGoalsPayload() }
    func botMemory(projectID: String) async throws -> BotMemoryPayload { BotMemoryPayload() }
    func ping() async throws -> Int { 0 }
    func openPreview(host: String, port: Int) async throws -> PreviewOpenPayload {
        try await handler(host, port)
    }
}
