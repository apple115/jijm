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

        let readyClient = PreviewFakeClient(
            state: .ready,
            handler: { host, port in
                XCTAssertEqual(host, "localhost")
                XCTAssertEqual(port, 5173)
                return PreviewOpenPayload(url: "http://100.85.189.110:5173", host: "100.85.189.110", port: 5173, tailscale: true)
            }
        )
        let session = try await HostPreviewResolver.open(target: target, client: readyClient)
        XCTAssertEqual(session.url.absoluteString, "http://100.85.189.110:5173/app?a=1#frag")
        XCTAssertEqual(session.externalURL.absoluteString, "http://100.85.189.110:5173/app?a=1#frag")
        XCTAssertEqual(session.displayHost, "100.85.189.110")
        XCTAssertEqual(session.port, 5173)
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
    func currentNetworkIsExpensive() async -> Bool { false }
    func connect() async {}
    func disconnect() async {}
    func pair(with pairing: JijmPairing) async throws {}
    func unpair() async {}
    func openChat(_ chatID: String, haveVersion: UInt64?, syncEpoch: String?) async throws {}
    func closeChat() async throws {}
    func send(text: String, chatID: String, itemID: String?, images: [ChatImageUpload]) async throws {}
    func newChat(projectID: String?) async throws -> String { "" }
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
    func computerWindows() async throws -> ComputerWindowsResultPayload { ComputerWindowsResultPayload() }
    func computerWatch(windowID: UInt32, profile: String) async throws -> ComputerStatePayload { ComputerStatePayload() }
    func computerUnwatch() async throws {}
    func computerClick(x: Double, y: Double, button: String, clicks: Int) async throws {}
    func computerScroll(x: Double, y: Double, dx: Double, dy: Double) async throws {}
    func computerType(text: String, enter: Bool) async throws {}
    func computerKeys(_ keys: [String]) async throws {}
    func ping() async throws -> Int { 0 }
    func openPreview(host: String, port: Int) async throws -> PreviewOpenPayload {
        try await handler(host, port)
    }
}
