import Foundation
import XCTest
@testable import JijmMobile

/// One request the fake saw on the encrypted client-to-server channel.
struct CapturedRequest {
    let method: String
    let params: [String: Any]?
}

/// In-memory transport that completes the PSK welcome handshake like the Go
/// server. A gated transport parks inside `connect` so a test can hold an
/// attempt in flight and observe what the client does while it is stale.
final class FakeJijmTransport: JijmTransport, @unchecked Sendable {
    let chunks: AsyncThrowingStream<Data, Error>
    private let chunkContinuation: AsyncThrowingStream<Data, Error>.Continuation

    private let startedStream: AsyncStream<Void>
    private let startedContinuation: AsyncStream<Void>.Continuation

    private let lock = NSLock()
    private let gate = AsyncGate()
    private let pairing: JijmPairing
    private let gated: Bool
    private let helloHosts: [String]?
    private var connectCountValue = 0
    private var sendLineCountValue = 0
    private var closedValue = false
    private var codecValue: JijmFrameCodec?
    private var requestsValue: [CapturedRequest] = []
    private var resultsValue: [String: Any] = [:]

    init(pairing: JijmPairing, gated: Bool = false, helloHosts: [String]? = nil) {
        self.pairing = pairing
        self.gated = gated
        self.helloHosts = helloHosts
        let (chunks, chunkContinuation) = AsyncThrowingStream<Data, Error>.makeStream(of: Data.self)
        self.chunks = chunks
        self.chunkContinuation = chunkContinuation
        let (started, startedContinuation) = AsyncStream.makeStream(of: Void.self)
        self.startedStream = started
        self.startedContinuation = startedContinuation
    }

    var connectCount: Int {
        lock.lock()
        defer { lock.unlock() }
        return connectCountValue
    }

    var sendLineCount: Int {
        lock.lock()
        defer { lock.unlock() }
        return sendLineCountValue
    }

    var isClosed: Bool {
        lock.lock()
        defer { lock.unlock() }
        return closedValue
    }

    /// Requests decoded from the encrypted client-to-server channel.
    var capturedRequests: [CapturedRequest] {
        lock.lock()
        defer { lock.unlock() }
        return requestsValue
    }

    /// Sets the `result` object a method's response carries. Without one the
    /// fake answers `ok` with an empty object.
    func setResult(_ result: [String: Any], for method: String) {
        lock.lock()
        resultsValue[method] = result
        lock.unlock()
    }

    /// Waits until `connect` has been entered at least once.
    func waitUntilConnectStarted() async {
        for await _ in startedStream { return }
    }

    func release() {
        gate.open()
    }

    func connect(timeout: TimeInterval) async throws {
        lock.lock()
        connectCountValue += 1
        lock.unlock()
        startedContinuation.yield()

        if gated {
            // A test that never releases must not hang the suite: open the
            // gate by itself after half a second.
            let gate = self.gate
            let timeoutTask = Task {
                try? await Task.sleep(nanoseconds: 500_000_000)
                gate.open()
            }
            await gate.wait()
            timeoutTask.cancel()
        }
    }

    func sendLine(_ json: Data) async throws {
        lock.lock()
        sendLineCountValue += 1
        lock.unlock()

        guard let object = try? JSONSerialization.jsonObject(with: json) as? [String: Any],
              let cNonce = object["c_nonce"] as? String else {
            return
        }
        let sNonce = Data(repeating: 0x42, count: 32).base64URLEncodedString
        let proof = JijmCrypto.welcomeProof(
            psk: pairing.psk,
            version: JijmPairing.protocolVersion,
            deviceID: pairing.deviceID,
            cNonce: cNonce,
            sNonce: sNonce
        )
        let welcome: [String: Any] = [
            "t": "welcome",
            "v": JijmPairing.protocolVersion,
            "s_nonce": sNonce,
            "proof": proof.base64URLEncodedString
        ]
        guard var data = try? JSONSerialization.data(withJSONObject: welcome) else { return }
        data.append(0x0A)
        chunkContinuation.yield(data)

        let keys = JijmCrypto.sessionKeys(
            psk: pairing.psk,
            version: JijmPairing.protocolVersion,
            deviceID: pairing.deviceID,
            cNonce: cNonce,
            sNonce: sNonce
        )
        let codec = JijmFrameCodec(c2s: keys.c2s, s2c: keys.s2c)
        lock.lock()
        codecValue = codec
        lock.unlock()

        guard let helloHosts else { return }
        let event: [String: Any] = [
            "event": "hello",
            "data": [
                "server_version": "dev",
                "device_name": pairing.deviceName,
                "hosts": helloHosts
            ]
        ]
        guard let plaintext = try? JSONSerialization.data(withJSONObject: event) else { return }
        guard let frame = codec.seal(direction: .serverToClient, plaintext: plaintext) else { return }
        chunkContinuation.yield(frame)
    }

    /// Decrypts one request, records it, and answers `ok` so a caller awaiting
    /// the response does not sit until the request timeout.
    func sendFrame(_ frame: Data) async throws {
        lock.lock()
        let codec = codecValue
        lock.unlock()
        guard let codec,
              let plaintext = try? codec.open(direction: .clientToServer, frame: frame),
              let object = try? JSONSerialization.jsonObject(with: plaintext) as? [String: Any]
        else { return }

        let captured = CapturedRequest(
            method: object["method"] as? String ?? "",
            params: object["params"] as? [String: Any]
        )
        lock.lock()
        requestsValue.append(captured)
        lock.unlock()

        guard let id = object["id"] as? Int else { return }
        lock.lock()
        let result = resultsValue[captured.method] ?? [:]
        lock.unlock()
        let response: [String: Any] = ["id": id, "ok": true, "result": result]
        guard let data = try? JSONSerialization.data(withJSONObject: response),
              let sealed = codec.seal(direction: .serverToClient, plaintext: data)
        else { return }
        chunkContinuation.yield(sealed)
    }

    /// Seals one server push frame onto the stream, like the Go server.
    func emitEvent(_ event: String, data: [String: Any]) {
        lock.lock()
        let codec = codecValue
        lock.unlock()
        guard let codec,
              let plaintext = try? JSONSerialization.data(
                withJSONObject: ["event": event, "data": data]
              ),
              let sealed = codec.seal(direction: .serverToClient, plaintext: plaintext)
        else { return }
        chunkContinuation.yield(sealed)
    }

    func close() {
        lock.lock()
        let alreadyClosed = closedValue
        closedValue = true
        lock.unlock()
        chunkContinuation.finish()
        if !alreadyClosed {
            startedContinuation.finish()
        }
    }
}

/// Creates one fake transport per attempt so a test can count how many
/// connections the client opened.
final class TransportCounter: @unchecked Sendable {
    private let lock = NSLock()
    private let pairing: JijmPairing
    private let gated: Bool
    private let helloHosts: [String]?
    private var transportsValue: [FakeJijmTransport] = []

    init(pairing: JijmPairing, gated: Bool, helloHosts: [String]? = nil) {
        self.pairing = pairing
        self.gated = gated
        self.helloHosts = helloHosts
    }

    func make(host: String, port: UInt16, fingerprint: String) throws -> any JijmTransport {
        lock.lock()
        defer { lock.unlock() }
        let transport = FakeJijmTransport(pairing: pairing, gated: gated, helloHosts: helloHosts)
        transportsValue.append(transport)
        return transport
    }

    var count: Int {
        lock.lock()
        defer { lock.unlock() }
        return transportsValue.count
    }

    func firstTransport(timeout: TimeInterval = 1) async -> FakeJijmTransport? {
        let deadline = Date().addingTimeInterval(timeout)
        while Date() < deadline {
            lock.lock()
            let first = transportsValue.first
            lock.unlock()
            if let first { return first }
            try? await Task.sleep(nanoseconds: 5_000_000)
        }
        return nil
    }
}

private final class AsyncGate: @unchecked Sendable {
    private let lock = NSLock()
    private var continuation: CheckedContinuation<Void, Never>?
    private var opened = false

    func wait() async {
        await withCheckedContinuation { (continuation: CheckedContinuation<Void, Never>) in
            lock.lock()
            if opened {
                lock.unlock()
                continuation.resume()
            } else {
                self.continuation = continuation
                lock.unlock()
            }
        }
    }

    func open() {
        lock.lock()
        opened = true
        let continuation = self.continuation
        self.continuation = nil
        lock.unlock()
        continuation?.resume()
    }
}

final class JijmClientTests: XCTestCase {
    private func makePairing() -> JijmPairing {
        JijmPairing(
            deviceID: "device-1",
            deviceName: "iPhone",
            certFingerprint: String(repeating: "ab", count: 32),
            psk: Data(repeating: 0x11, count: 32),
            port: 47800,
            hosts: ["127.0.0.1"]
        )
    }

    private func makeClient(
        pairing: JijmPairing,
        counter: TransportCounter
    ) -> JijmClient {
        JijmClient(
            pairing: pairing,
            store: MemoryPairingStore(initial: pairing),
            makeTransport: counter.make
        )
    }

    // MARK: - Connection lifecycle

    func testConcurrentConnectOpensSingleTransport() async throws {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: true)
        let client = makeClient(pairing: pairing, counter: counter)

        let first = Task { await client.connect() }
        let startedTransport = await counter.firstTransport()
        let transport = try XCTUnwrap(startedTransport)
        await transport.waitUntilConnectStarted()

        let second = Task { await client.connect() }
        await second.value

        XCTAssertEqual(counter.count, 1, "a second connect must join the attempt in flight")

        transport.release()
        await first.value

        XCTAssertEqual(counter.count, 1)
        let state = await client.currentState()
        XCTAssertEqual(state, .ready)
        await client.disconnect()
    }

    func testUnpairDuringInFlightConnectEndsUnpaired() async throws {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: true)
        let client = makeClient(pairing: pairing, counter: counter)

        let attempt = Task { await client.connect() }
        let startedTransport = await counter.firstTransport()
        let transport = try XCTUnwrap(startedTransport)
        await transport.waitUntilConnectStarted()

        await client.unpair()
        transport.release()
        await attempt.value

        let state = await client.currentState()
        XCTAssertEqual(state, .unpaired)
        XCTAssertEqual(transport.sendLineCount, 0, "a revoked attempt must not authenticate")
        XCTAssertTrue(transport.isClosed, "a revoked attempt must close its candidate")
        let storedPairing = await client.currentPairing()
        XCTAssertNil(storedPairing)
        await client.disconnect()
    }

    func testConnectAfterUnpairOpensNewTransport() async throws {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: false)
        let client = makeClient(pairing: pairing, counter: counter)

        await client.unpair()
        try await client.pair(with: pairing)
        await client.connect()

        let state = await client.currentState()
        XCTAssertEqual(state, .ready)
        XCTAssertEqual(counter.count, 1)
        await client.disconnect()
    }

    // MARK: - Shortcut keys

    func testSendKeysSendsTerminalKeysRequest() async throws {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: false)
        let client = makeClient(pairing: pairing, counter: counter)

        await client.connect()
        try await client.sendKeys(runID: "t7", keys: ["esc", "ctrl+c"])

        let startedTransport = await counter.firstTransport()
        let transport = try XCTUnwrap(startedTransport)
        let captured = transport.capturedRequests.first { $0.method == "terminal.keys" }
        let request = try XCTUnwrap(captured)
        XCTAssertEqual(request.params?["run_id"] as? String, "t7")
        XCTAssertEqual(request.params?["keys"] as? [String], ["esc", "ctrl+c"])
        await client.disconnect()
    }

    func testSendKeysWhileNotReadyThrowsNotConnected() async {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: false)
        let client = makeClient(pairing: pairing, counter: counter)

        do {
            try await client.sendKeys(runID: "t7", keys: ["esc"])
            XCTFail("sendKeys must not silently succeed while offline")
        } catch let error as JijmClientError {
            XCTAssertEqual(error, .notConnected)
        } catch {
            XCTFail("unexpected error: \(error)")
        }
    }

    // MARK: - Offline subscriptions

    func testOfflineSubscriptionsAreRecordedAndCleared() async throws {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: false)
        let client = makeClient(pairing: pairing, counter: counter)

        // No connect: the client is paired but not ready.
        try await client.openChat("chat-b")
        let openChatID = await client.openChatID
        XCTAssertEqual(openChatID, "chat-b")

        let address = try await client.watchTerminal(runID: "t7")
        XCTAssertEqual(address, "")
        let watchedRunID = await client.watchedRunID
        XCTAssertEqual(watchedRunID, "t7")

        try await client.closeChat()
        let closedChatID = await client.openChatID
        XCTAssertNil(closedChatID)

        try await client.unwatchTerminal()
        let clearedRunID = await client.watchedRunID
        XCTAssertNil(clearedRunID)

        XCTAssertEqual(counter.count, 0, "offline subscription changes must not open a connection")
    }

    // MARK: - Host refresh

    func testHelloPayloadDecodesHostsAndSyncEpoch() throws {
        let json = Data(#"{"server_version":"dev","device_name":"iPhone","hosts":["100.93.225.64","192.168.1.103","127.0.0.1"],"sync_epoch":"0a1b2c3d4e5f6071"}"#.utf8)
        let payload = try JSONDecoder().decode(HelloEventPayload.self, from: json)
        XCTAssertEqual(payload.serverVersion, "dev")
        XCTAssertEqual(payload.deviceName, "iPhone")
        XCTAssertEqual(payload.hosts, ["100.93.225.64", "192.168.1.103", "127.0.0.1"])
        XCTAssertEqual(payload.syncEpoch, "0a1b2c3d4e5f6071")

        let withoutHosts = Data(#"{"server_version":"dev"}"#.utf8)
        let bare = try JSONDecoder().decode(HelloEventPayload.self, from: withoutHosts)
        XCTAssertNil(bare.hosts)
        XCTAssertNil(bare.syncEpoch)
    }

    func testChatDeltaPayloadDecodesWireShape() throws {
        let json = Data(#"{"chat_id":"chat-a","base_version":4,"version":5,"upsert":[{"id":"i2","kind":"assistant","text":"two"}],"remove":["i1"],"reset":true}"#.utf8)
        let payload = try JSONDecoder().decode(ChatDeltaPayload.self, from: json)
        XCTAssertEqual(payload.chatID, "chat-a")
        XCTAssertEqual(payload.baseVersion, 4)
        XCTAssertEqual(payload.version, 5)
        XCTAssertEqual(payload.upsert.map(\.id), ["i2"])
        XCTAssertEqual(payload.upsert.first?.text, "two")
        XCTAssertEqual(payload.remove, ["i1"])
        XCTAssertTrue(payload.reset)

        // The Go server omits remove and reset when they are empty/false.
        let minimalJSON = Data(#"{"chat_id":"chat-b","base_version":1,"version":2,"upsert":[]}"#.utf8)
        let minimal = try JSONDecoder().decode(ChatDeltaPayload.self, from: minimalJSON)
        XCTAssertEqual(minimal.upsert, [])
        XCTAssertEqual(minimal.remove, [])
        XCTAssertFalse(minimal.reset)
    }

    func testHelloEventRefreshesStoredPairingHosts() async throws {
        var pairing = makePairing()
        pairing.hosts = ["192.168.1.103", "127.0.0.1"]
        let store = MemoryPairingStore(initial: pairing)
        let counter = TransportCounter(
            pairing: pairing,
            gated: false,
            helloHosts: ["100.93.225.64", "fd7a:115c:a1e0::1", "192.168.1.103"]
        )
        let client = JijmClient(pairing: pairing, store: store, makeTransport: counter.make)

        await client.connect()

        let expected = ["100.93.225.64", "fd7a:115c:a1e0::1", "192.168.1.103", "127.0.0.1"]
        var stored = try store.load()
        let deadline = Date().addingTimeInterval(2)
        while stored?.hosts != expected, Date() < deadline {
            try await Task.sleep(nanoseconds: 5_000_000)
            stored = try store.load()
        }
        XCTAssertEqual(
            stored?.hosts,
            expected,
            "the refreshed list keeps the loopback fallback and puts Tailscale first"
        )

        let current = await client.currentPairing()
        XCTAssertEqual(current?.hosts, expected)
        XCTAssertEqual(current?.port, pairing.port)
        XCTAssertEqual(current?.deviceID, pairing.deviceID)
        XCTAssertEqual(current?.certFingerprint, pairing.certFingerprint)
        XCTAssertEqual(current?.psk, pairing.psk)
        await client.disconnect()
    }

    // MARK: - Chat settings wire shape

    private func settingsJSON() -> [String: Any] {
        [
            "model": "sonnet",
            "model_name": "Sonnet 4.5",
            "models_loaded": true,
            "models": [
                ["value": "", "name": "默认"],
                ["value": "sonnet", "name": "Sonnet 4.5"]
            ],
            "effort": "high",
            "effort_name": "高",
            "efforts": [
                ["value": "", "name": "继承"],
                ["value": "high", "name": "高"]
            ],
            "mode": "default",
            "mode_name": "询问",
            "modes": [
                ["value": "default", "name": "询问",
                 "description": "需要额外工具时在聊天里请求授权"]
            ],
            "model_pending": true,
            "model_error": "模型列表加载失败",
            "effort_pending": false,
            "effort_error": "",
            "mode_pending": false,
            "mode_error": ""
        ]
    }

    func testChatSettingsRequestAndResponseShape() async throws {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: false)
        let client = makeClient(pairing: pairing, counter: counter)

        await client.connect()
        let startedTransport = await counter.firstTransport()
        let transport = try XCTUnwrap(startedTransport)
        transport.setResult(settingsJSON(), for: "chat.settings")

        let settings = try await client.chatSettings(chatID: "chat-a")

        let request = try XCTUnwrap(
            transport.capturedRequests.first { $0.method == "chat.settings" }
        )
        XCTAssertEqual(request.params?["chat_id"] as? String, "chat-a")

        XCTAssertEqual(settings.model, "sonnet")
        XCTAssertEqual(settings.modelName, "Sonnet 4.5")
        XCTAssertTrue(settings.modelsLoaded)
        XCTAssertEqual(settings.models.map(\.value), ["", "sonnet"])
        XCTAssertEqual(settings.models.last?.name, "Sonnet 4.5")
        XCTAssertEqual(settings.effort, "high")
        XCTAssertEqual(settings.effortName, "高")
        XCTAssertEqual(settings.efforts.last?.value, "high")
        XCTAssertEqual(settings.mode, "default")
        XCTAssertEqual(settings.modeName, "询问")
        XCTAssertEqual(
            settings.modes.first?.description,
            "需要额外工具时在聊天里请求授权"
        )
        XCTAssertTrue(settings.modelPending)
        XCTAssertEqual(settings.modelError, "模型列表加载失败")
        XCTAssertFalse(settings.effortPending)
        XCTAssertEqual(settings.effortError, "")
        XCTAssertFalse(settings.modePending)
        XCTAssertEqual(settings.modeError, "")
        await client.disconnect()
    }

    func testSetChatSettingsSendMethodValueAndDecodeResponse() async throws {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: false)
        let client = makeClient(pairing: pairing, counter: counter)

        await client.connect()
        let startedTransport = await counter.firstTransport()
        let transport = try XCTUnwrap(startedTransport)
        let expected: [(String, String)] = [
            ("chat.set_model", "opus"),
            ("chat.set_effort", "max"),
            ("chat.set_permission", "plan")
        ]
        for (method, value) in expected {
            transport.setResult(settingsJSON(), for: method)
        }

        let model = try await client.setChatModel(chatID: "chat-a", value: "opus")
        let effort = try await client.setChatEffort(chatID: "chat-a", value: "max")
        let permission = try await client.setChatPermission(chatID: "chat-a", value: "plan")

        for (method, value) in expected {
            let request = try XCTUnwrap(
                transport.capturedRequests.first { $0.method == method }
            )
            XCTAssertEqual(request.params?["chat_id"] as? String, "chat-a")
            XCTAssertEqual(request.params?["value"] as? String, value)
        }
        XCTAssertEqual(model.model, "sonnet")
        XCTAssertEqual(effort.modelName, "Sonnet 4.5")
        XCTAssertEqual(permission.mode, "default")
        await client.disconnect()
    }

    func testChatSettingsEventEmitsTypedPayload() async throws {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: false)
        let client = makeClient(pairing: pairing, counter: counter)

        let expectation = expectation(description: "chat.settings event")
        let capture = ChatSettingsCapture()
        let listener = Task {
            for await event in client.events {
                if case .chatSettings(let payload) = event {
                    capture.store(payload)
                    expectation.fulfill()
                    return
                }
            }
        }

        await client.connect()
        let startedTransport = await counter.firstTransport()
        let transport = try XCTUnwrap(startedTransport)
        transport.emitEvent(
            "chat.settings",
            data: ["chat_id": "chat-a", "settings": settingsJSON()]
        )

        await fulfillment(of: [expectation], timeout: 3)
        listener.cancel()

        XCTAssertEqual(capture.value?.chatID, "chat-a")
        XCTAssertEqual(capture.value?.settings.model, "sonnet")
        XCTAssertEqual(capture.value?.settings.modeName, "询问")
        await client.disconnect()
    }

    // MARK: - Git wire shape

    private func gitStatusJSON() -> [String: Any] {
        [
            "project_id": "p1",
            "branch": "feat/mobile-delta",
            "upstream": "origin/feat/mobile-delta",
            "upstream_gone": true,
            "detached": false,
            "no_commits": false,
            "ahead": 2,
            "behind": 1,
            "changed": 2,
            "untracked": 1,
            "truncated": true,
            "entries": [
                ["x": " ", "y": "M", "path": "internal/remote/server.go"],
                ["x": "?", "y": "?", "path": "new-file.swift"]
            ],
            "stat": [
                "text": " internal/remote/server.go | 4 ++--\n",
                "truncated": false,
                "note": "只统计已跟踪文件"
            ],
            "log": [
                ["hash": "abcdef123456", "short": "abcdef1",
                 "subject": "feat: one", "author": "apple115", "time_ms": 123456]
            ],
            "error": "warning text"
        ]
    }

    func testGitStatusRequestAndResponseShape() async throws {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: false)
        let client = makeClient(pairing: pairing, counter: counter)

        await client.connect()
        let startedTransport = await counter.firstTransport()
        let transport = try XCTUnwrap(startedTransport)
        transport.setResult(gitStatusJSON(), for: "git.status")

        let status = try await client.gitStatus(projectID: "p1")

        let request = try XCTUnwrap(
            transport.capturedRequests.first { $0.method == "git.status" }
        )
        XCTAssertEqual(request.params?["project_id"] as? String, "p1")

        XCTAssertEqual(status.projectID, "p1")
        XCTAssertEqual(status.branch, "feat/mobile-delta")
        XCTAssertEqual(status.upstream, "origin/feat/mobile-delta")
        XCTAssertTrue(status.upstreamGone)
        XCTAssertFalse(status.detached)
        XCTAssertFalse(status.noCommits)
        XCTAssertEqual(status.ahead, 2)
        XCTAssertEqual(status.behind, 1)
        XCTAssertEqual(status.changed, 2)
        XCTAssertEqual(status.untracked, 1)
        XCTAssertTrue(status.truncated)
        XCTAssertEqual(status.entries.count, 2)
        XCTAssertEqual(status.entries[0].y, "M")
        XCTAssertEqual(status.entries[1].x, "?")
        XCTAssertEqual(status.stat.note, "只统计已跟踪文件")
        XCTAssertFalse(status.stat.truncated)
        XCTAssertEqual(status.log.first?.short, "abcdef1")
        XCTAssertEqual(status.log.first?.timeMS, 123456)
        XCTAssertEqual(status.error, "warning text")
        await client.disconnect()
    }

    func testGitDiffRequestSendsEntryObject() async throws {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: false)
        let client = makeClient(pairing: pairing, counter: counter)

        await client.connect()
        let startedTransport = await counter.firstTransport()
        let transport = try XCTUnwrap(startedTransport)
        transport.setResult([
            "path": "internal/remote/server.go",
            "untracked": false,
            "staged": ["text": "@@ -1 +1 @@\n-old\n+new\n", "truncated": false],
            "work": ["text": "@@ -2 +2 @@\n-a\n+b\n", "truncated": true,
                     "note": "已截断"],
            "error": "diff failed"
        ], for: "git.diff")

        let entry = GitEntryPayload(
            x: " ",
            y: "M",
            path: "internal/remote/server.go",
            orig: "internal/remote/old.go"
        )
        let diff = try await client.gitDiff(projectID: "p1", entry: entry)

        let request = try XCTUnwrap(
            transport.capturedRequests.first { $0.method == "git.diff" }
        )
        XCTAssertEqual(request.params?["project_id"] as? String, "p1")
        let sent = try XCTUnwrap(request.params?["entry"] as? [String: Any])
        XCTAssertEqual(sent["x"] as? String, " ")
        XCTAssertEqual(sent["y"] as? String, "M")
        XCTAssertEqual(sent["path"] as? String, "internal/remote/server.go")
        XCTAssertEqual(sent["orig"] as? String, "internal/remote/old.go")

        XCTAssertEqual(diff.path, "internal/remote/server.go")
        XCTAssertFalse(diff.untracked)
        XCTAssertTrue(diff.staged.text.contains("+new"))
        XCTAssertTrue(diff.work.truncated)
        XCTAssertEqual(diff.work.note, "已截断")
        XCTAssertEqual(diff.error, "diff failed")

        // A missing orig is omitted, matching the Go struct's omitempty.
        _ = try await client.gitDiff(
            projectID: "p1",
            entry: GitEntryPayload(x: "?", y: "?", path: "new.swift")
        )
        let plain = try XCTUnwrap(
            transport.capturedRequests.last { $0.method == "git.diff" }
        )
        let plainEntry = try XCTUnwrap(plain.params?["entry"] as? [String: Any])
        XCTAssertNil(plainEntry["orig"])
        await client.disconnect()
    }

    func testGitStatusAndDiffWhileNotReadyThrowNotConnected() async {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: false)
        let client = makeClient(pairing: pairing, counter: counter)

        do {
            _ = try await client.gitStatus(projectID: "p1")
            XCTFail("git.status must not silently succeed while offline")
        } catch let error as JijmClientError {
            XCTAssertEqual(error, .notConnected)
        } catch {
            XCTFail("unexpected error: \(error)")
        }

        do {
            _ = try await client.gitDiff(
                projectID: "p1",
                entry: GitEntryPayload(path: "a.swift")
            )
            XCTFail("git.diff must not silently succeed while offline")
        } catch let error as JijmClientError {
            XCTAssertEqual(error, .notConnected)
        } catch {
            XCTFail("unexpected error: \(error)")
        }
    }
}

private final class ChatSettingsCapture: @unchecked Sendable {
    private let lock = NSLock()
    private var stored: ChatSettingsEventPayload?

    var value: ChatSettingsEventPayload? {
        lock.lock()
        defer { lock.unlock() }
        return stored
    }

    func store(_ payload: ChatSettingsEventPayload) {
        lock.lock()
        stored = payload
        lock.unlock()
    }
}
