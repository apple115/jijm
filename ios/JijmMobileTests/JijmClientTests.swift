import Foundation
import XCTest
@testable import JijmMobile

/// One request the fake saw on the encrypted client-to-server channel.
struct CapturedRequest {
    let method: String
    let params: [String: Any]?
}

/// One scripted answer for a fake RPC. `result` mirrors a normal Go response;
/// `error` mirrors `respondError` and carries the wire code.
enum FakeRPCResponse {
    case result([String: Any])
    case error(code: String, message: String)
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
    private let decodeLock = NSLock()
    private let gate = AsyncGate()
    private let sendGate = AsyncGate()
    private let sendEntryStream: AsyncStream<Int>
    private let sendEntryContinuation: AsyncStream<Int>.Continuation
    private let pairing: JijmPairing
    private let gated: Bool
    private let helloHosts: [String]?
    private let helloRelay: String?
    private let helloRoom: String?
    private let helloEpoch: String?
    private let rendezvous: ConnectRendezvous?
    private let connectError: Error?
    private let connectDelay: TimeInterval
    private var connectCountValue = 0
    private var sendLineCountValue = 0
    private var closedValue = false
    private var codecValue: JijmFrameCodec?
    private var requestsValue: [CapturedRequest] = []
    private var resultsValue: [String: Any] = [:]
    private var respondersValue: [String: (CapturedRequest) -> FakeRPCResponse?] = [:]
    private var droppedMethodsValue: Set<String> = []
    private var gateSendsValue = false
    private var sendEntryCountValue = 0
    private var sendsInFlightValue = 0
    private var maxConcurrentSendsValue = 0
    private var sendErrorValue: Error?

    init(
        pairing: JijmPairing,
        gated: Bool = false,
        helloHosts: [String]? = nil,
        helloRelay: String? = nil,
        helloRoom: String? = nil,
        helloEpoch: String? = nil,
        rendezvous: ConnectRendezvous? = nil,
        connectError: Error? = nil,
        connectDelay: TimeInterval = 0
    ) {
        self.pairing = pairing
        self.gated = gated
        self.helloHosts = helloHosts
        self.helloRelay = helloRelay
        self.helloRoom = helloRoom
        self.helloEpoch = helloEpoch
        self.rendezvous = rendezvous
        self.connectError = connectError
        self.connectDelay = connectDelay
        let (chunks, chunkContinuation) = AsyncThrowingStream<Data, Error>.makeStream(of: Data.self)
        self.chunks = chunks
        self.chunkContinuation = chunkContinuation
        let (started, startedContinuation) = AsyncStream.makeStream(of: Void.self)
        self.startedStream = started
        self.startedContinuation = startedContinuation
        let (sendEntries, sendEntryContinuation) = AsyncStream.makeStream(of: Int.self)
        self.sendEntryStream = sendEntries
        self.sendEntryContinuation = sendEntryContinuation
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

    /// Answers each request for `method` from the closure, letting a test
    /// vary a response by sequence or byte range. Returning nil falls back to
    /// `setResult` and the default empty object.
    func setResponder(
        for method: String,
        _ responder: @escaping (CapturedRequest) -> FakeRPCResponse?
    ) {
        lock.lock()
        respondersValue[method] = responder
        lock.unlock()
    }

    /// Drops requests for `method`, simulating a server that is gone while
    /// the transport has not reported an error yet. The request times out.
    func dropRequests(method: String) {
        lock.lock()
        droppedMethodsValue.insert(method)
        lock.unlock()
    }

    /// Waits until `connect` has been entered at least once.
    func waitUntilConnectStarted() async {
        for await _ in startedStream { return }
    }

    func release() {
        gate.open()
    }

    /// Parks the first `sendFrame` inside the transport until `releaseSends()`.
    /// Later sends run normally; a test uses this to see whether the client
    /// enters the transport again while the first write is still in flight.
    func beginGatingSends() {
        lock.lock()
        gateSendsValue = true
        lock.unlock()
    }

    func releaseSends() {
        sendGate.open()
    }

    /// Makes every subsequent `sendFrame` throw, simulating a transport that
    /// went away between the receive loop's last read and the next write.
    func failSends(with error: Error) {
        lock.lock()
        sendErrorValue = error
        lock.unlock()
    }

    /// Largest number of `sendFrame` calls observed in flight at once.
    var maxConcurrentSends: Int {
        lock.lock()
        defer { lock.unlock() }
        return maxConcurrentSendsValue
    }

    /// Waits for the next `sendFrame` entry numbered above `count`. Returns
    /// nil when the timeout wins, which is the expected result while a
    /// serialized writer's first frame is still parked inside the transport.
    func waitForSendEntry(after count: Int, timeout: TimeInterval) async -> Int? {
        let stream = sendEntryStream
        return await withTaskGroup(of: Int?.self) { group in
            group.addTask {
                for await entry in stream where entry > count {
                    return entry
                }
                return nil
            }
            group.addTask {
                try? await Task.sleep(nanoseconds: UInt64(timeout * 1_000_000_000))
                return nil
            }
            let result = await group.next() ?? nil
            group.cancelAll()
            return result
        }
    }

    func connect(timeout: TimeInterval) async throws {
        lock.lock()
        connectCountValue += 1
        lock.unlock()
        startedContinuation.yield()

        if connectDelay > 0 {
            try await Task.sleep(nanoseconds: UInt64(connectDelay * 1_000_000_000))
        }
        if let connectError {
            throw connectError
        }
        if let rendezvous {
            // Blocks until enough candidates arrived; a serial implementation
            // only ever reaches one arrival, which the test detects.
            await rendezvous.arriveAndWait()
        } else if gated {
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

        guard helloHosts != nil || helloRelay != nil || helloRoom != nil || helloEpoch != nil else { return }
        var hello: [String: Any] = [
            "server_version": "dev",
            "device_name": pairing.deviceName
        ]
        if let helloHosts {
            hello["hosts"] = helloHosts
        }
        if let helloRelay {
            hello["relay"] = helloRelay
        }
        if let helloRoom {
            hello["room"] = helloRoom
        }
        if let helloEpoch {
            hello["sync_epoch"] = helloEpoch
        }
        let event: [String: Any] = ["event": "hello", "data": hello]
        guard let plaintext = try? JSONSerialization.data(withJSONObject: event) else { return }
        guard let frame = codec.seal(direction: .serverToClient, plaintext: plaintext) else { return }
        chunkContinuation.yield(frame)
    }

    /// Decrypts one request, records it, and answers `ok` so a caller awaiting
    /// the response does not sit until the request timeout.
    func sendFrame(_ frame: Data) async throws {
        lock.lock()
        sendEntryCountValue += 1
        let entry = sendEntryCountValue
        sendsInFlightValue += 1
        maxConcurrentSendsValue = max(maxConcurrentSendsValue, sendsInFlightValue)
        let gated = gateSendsValue
        lock.unlock()
        sendEntryContinuation.yield(entry)

        defer {
            lock.lock()
            sendsInFlightValue -= 1
            lock.unlock()
        }
        // Only the first write parks, so the single-slot send gate cannot
        // leak a second waiter when a broken client enters concurrently.
        if gated, entry == 1 {
            await sendGate.wait()
        }

        lock.lock()
        let sendError = sendErrorValue
        lock.unlock()
        if let sendError {
            throw sendError
        }

        // Codec state is per-connection; the decode lock mirrors the server's
        // one-frame-at-a-time reader when a broken client writes concurrently.
        decodeLock.lock()
        defer { decodeLock.unlock() }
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
        let shouldDrop = droppedMethodsValue.contains(captured.method)
        lock.unlock()
        if shouldDrop { return }

        guard let id = object["id"] as? Int else { return }
        lock.lock()
        let result = resultsValue[captured.method] ?? [:]
        let responder = respondersValue[captured.method]
        lock.unlock()
        let response: [String: Any]
        switch responder?(captured) {
        case .result(let scripted):
            response = ["id": id, "ok": true, "result": scripted]
        case .error(let code, let message):
            response = [
                "id": id,
                "ok": false,
                "error": ["code": code, "message": message],
            ]
        case nil:
            response = ["id": id, "ok": true, "result": result]
        }
        guard let data = try? JSONSerialization.data(withJSONObject: response),
              let sealed = codec.seal(direction: .serverToClient, plaintext: data)
        else { return }
        chunkContinuation.yield(sealed)
    }

    /// Seals one binary `computer.frame` (0x00 + big-endian header length +
    /// JSON envelope + payload), like the Go server's pushBinary.
    func emitBinary(header: [String: Any], payload: Data) {
        lock.lock()
        let codec = codecValue
        lock.unlock()
        guard let codec else { return }
        let envelope: [String: Any] = ["event": "computer.frame", "data": header]
        guard let json = try? JSONSerialization.data(withJSONObject: envelope) else { return }
        var frame = Data([JijmBinaryFrame.marker])
        var length = UInt32(json.count).bigEndian
        withUnsafeBytes(of: &length) { frame.append(contentsOf: $0) }
        frame.append(json)
        frame.append(payload)
        guard let sealed = codec.seal(direction: .serverToClient, plaintext: frame) else { return }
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
    private let helloRelay: String?
    private let helloRoom: String?
    private let helloEpoch: String?
    private let rendezvous: ConnectRendezvous?
    private let relayFails: Bool
    private let connectDelay: TimeInterval
    private var failConnectsValue = false
    private var transportsValue: [FakeJijmTransport] = []
    private var hostsValue: [String] = []
    private var relayTransportsValue: [FakeJijmTransport] = []
    private var relayHostsValue: [String] = []
    private var roomsValue: [String] = []

    init(
        pairing: JijmPairing,
        gated: Bool,
        helloHosts: [String]? = nil,
        helloRelay: String? = nil,
        helloRoom: String? = nil,
        helloEpoch: String? = nil,
        rendezvous: ConnectRendezvous? = nil,
        relayFails: Bool = false,
        connectDelay: TimeInterval = 0
    ) {
        self.pairing = pairing
        self.gated = gated
        self.helloHosts = helloHosts
        self.helloRelay = helloRelay
        self.helloRoom = helloRoom
        self.helloEpoch = helloEpoch
        self.rendezvous = rendezvous
        self.relayFails = relayFails
        self.connectDelay = connectDelay
    }

    /// Makes every transport created from now on fail its connect, so a
    /// foreground attempt can be observed without a live server.
    func failFutureConnects() {
        lock.lock()
        failConnectsValue = true
        lock.unlock()
    }

    /// Lets transports created from now on connect normally again.
    func allowFutureConnects() {
        lock.lock()
        failConnectsValue = false
        lock.unlock()
    }

    func make(host: String, port: UInt16, fingerprint: String) throws -> any JijmTransport {
        lock.lock()
        defer { lock.unlock() }
        let transport = FakeJijmTransport(
            pairing: pairing,
            gated: gated,
            helloHosts: helloHosts,
            helloRelay: helloRelay,
            helloRoom: helloRoom,
            helloEpoch: helloEpoch,
            rendezvous: rendezvous,
            connectError: failConnectsValue
                ? JijmClientError(code: "connect_refused", message: "测试连接被拒绝")
                : nil,
            connectDelay: connectDelay
        )
        transportsValue.append(transport)
        hostsValue.append(host)
        return transport
    }

    func makeRelay(relay: String, room: String) throws -> any JijmTransport {
        lock.lock()
        defer { lock.unlock() }
        let transport = FakeJijmTransport(
            pairing: pairing,
            gated: false,
            helloHosts: helloHosts,
            helloRelay: helloRelay,
            helloRoom: helloRoom,
            helloEpoch: helloEpoch,
            connectError: relayFails
                ? JijmClientError(code: "relay_refused", message: "测试中继被拒绝")
                : nil
        )
        relayTransportsValue.append(transport)
        relayHostsValue.append(relay)
        roomsValue.append(room)
        return transport
    }

    var count: Int {
        lock.lock()
        defer { lock.unlock() }
        return transportsValue.count
    }

    var transports: [FakeJijmTransport] {
        lock.lock()
        defer { lock.unlock() }
        return transportsValue
    }

    var hosts: [String] {
        lock.lock()
        defer { lock.unlock() }
        return hostsValue
    }

    var relayCount: Int {
        lock.lock()
        defer { lock.unlock() }
        return relayTransportsValue.count
    }

    var relayHosts: [String] {
        lock.lock()
        defer { lock.unlock() }
        return relayHostsValue
    }

    var rooms: [String] {
        lock.lock()
        defer { lock.unlock() }
        return roomsValue
    }

    var relayTransports: [FakeJijmTransport] {
        lock.lock()
        defer { lock.unlock() }
        return relayTransportsValue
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

/// Connect gate that opens only after a fixed number of transports entered
/// `connect`. It proves candidates start concurrently: a serial host loop can
/// never reach more than one arrival.
final class ConnectRendezvous: @unchecked Sendable {
    private let lock = NSLock()
    private let expected: Int
    private let gate = AsyncGate()
    private var arrivalsValue = 0
    private var arrivalHandler: (@Sendable (Int) -> Void)?

    init(expected: Int) {
        self.expected = expected
    }

    func setArrivalHandler(_ handler: @escaping @Sendable (Int) -> Void) {
        lock.lock()
        arrivalHandler = handler
        lock.unlock()
    }

    var arrivals: Int {
        lock.lock()
        defer { lock.unlock() }
        return arrivalsValue
    }

    func arriveAndWait() async {
        lock.lock()
        arrivalsValue += 1
        let count = arrivalsValue
        let handler = arrivalHandler
        if count >= expected {
            gate.open()
        }
        lock.unlock()
        handler?(count)
        await gate.wait()
    }

    /// Unblocks every waiter, including a serial implementation's single one.
    func release() {
        gate.open()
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
    private let relayBase = "wss://jijm-relay.example.workers.dev"
    private let relayRoom = "0123456789abcdef0123456789abcdef"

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

    private func makeRelayPairing(hosts: [String]) -> JijmPairing {
        var pairing = makePairing()
        pairing.hosts = hosts
        pairing.relay = relayBase
        pairing.room = relayRoom
        return pairing
    }

    private func makeClient(
        pairing: JijmPairing,
        counter: TransportCounter,
        store: (any PairingStore)? = nil,
        pathSource: (any NetworkPathSource)? = nil
    ) -> JijmClient {
        JijmClient(
            pairing: pairing,
            store: store ?? MemoryPairingStore(initial: pairing),
            makeTransport: counter.make,
            makeRelayTransport: counter.makeRelay,
            pathSource: pathSource ?? FakeNetworkPathSource()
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

    func testCandidatesConnectConcurrently() async throws {
        var pairing = makePairing()
        pairing.hosts = ["100.93.225.64", "192.168.1.103"]
        let rendezvous = ConnectRendezvous(expected: 2)
        let counter = TransportCounter(
            pairing: pairing,
            gated: false,
            rendezvous: rendezvous
        )
        let client = makeClient(pairing: pairing, counter: counter)

        let bothStarted = expectation(description: "both hosts start connecting in one cycle")
        rendezvous.setArrivalHandler { count in
            if count == 2 {
                bothStarted.fulfill()
            }
        }

        let attempt = Task { await client.connect() }
        await fulfillment(of: [bothStarted], timeout: 2)
        rendezvous.release()
        await attempt.value

        let attemptedHosts = Set(counter.hosts)
        XCTAssertTrue(
            attemptedHosts.isSuperset(of: ["100.93.225.64", "192.168.1.103"]),
            "both pairing hosts must start in the same cycle, saw \(counter.hosts)"
        )
        #if targetEnvironment(simulator)
        XCTAssertEqual(
            attemptedHosts,
            Set(["100.93.225.64", "192.168.1.103", "127.0.0.1"]),
            "the simulator also races the loopback fallback"
        )
        #endif

        let state = await client.currentState()
        XCTAssertEqual(state, .ready)

        // The winner stays open; every losing candidate is closed.
        var open = counter.transports.filter { !$0.isClosed }.count
        let deadline = Date().addingTimeInterval(2)
        while open != 1, Date() < deadline {
            try await Task.sleep(nanoseconds: 10_000_000)
            open = counter.transports.filter { !$0.isClosed }.count
        }
        XCTAssertEqual(open, 1, "losing candidates must be closed after the race")
        await client.disconnect()
    }

    // MARK: - Relay candidates

    func testRelayOnlyPairingConnectsWithoutWaitingForDirectCandidates() async throws {
        let pairing = makeRelayPairing(hosts: [])
        let counter = TransportCounter(pairing: pairing, gated: false)
        let client = makeClient(pairing: pairing, counter: counter)

        let start = Date()
        await client.connect()
        let elapsed = Date().timeIntervalSince(start)

        let state = await client.currentState()
        XCTAssertEqual(state, .ready)
        XCTAssertLessThan(elapsed, 1, "a relay-only pairing must not wait for the direct grace period")
        XCTAssertEqual(counter.hosts, [], "a relay-only pairing must not invent a direct candidate")
        XCTAssertEqual(counter.relayCount, 1)
        XCTAssertEqual(counter.relayHosts, [relayBase])
        XCTAssertEqual(counter.rooms, [relayRoom])
        let path = await client.currentConnectionPath()
        XCTAssertEqual(path, .relay(host: "jijm-relay.example.workers.dev"))
        await client.disconnect()
    }

    func testRelayJoinsAfterDirectCandidatesFail() async throws {
        let pairing = makeRelayPairing(hosts: ["192.168.1.50"])
        let counter = TransportCounter(pairing: pairing, gated: false)
        counter.failFutureConnects()
        let client = makeClient(pairing: pairing, counter: counter)

        let start = Date()
        await client.connect()
        let elapsed = Date().timeIntervalSince(start)

        let state = await client.currentState()
        XCTAssertEqual(state, .ready)
        XCTAssertGreaterThanOrEqual(elapsed, 1.05, "the relay candidate joins after the 1.2s grace period")
        XCTAssertEqual(counter.relayCount, 1)
        let path = await client.currentConnectionPath()
        XCTAssertEqual(path, .relay(host: "jijm-relay.example.workers.dev"))
        await client.disconnect()
    }

    func testDirectWinnerSkipsRelayCandidate() async throws {
        let pairing = makeRelayPairing(hosts: ["192.168.1.50"])
        let counter = TransportCounter(pairing: pairing, gated: false)
        let client = makeClient(pairing: pairing, counter: counter)

        await client.connect()
        let state = await client.currentState()
        XCTAssertEqual(state, .ready)
        XCTAssertEqual(counter.relayCount, 0, "a direct winner must not start the relay")

        try await Task.sleep(nanoseconds: 1_400_000_000)
        XCTAssertEqual(counter.relayCount, 0, "the cancelled grace timer must never start the relay")
        let path = await client.currentConnectionPath()
        guard let path, case .direct(let address, let port) = path else {
            return XCTFail("expected a direct path, got \(String(describing: path))")
        }
        XCTAssertTrue(
            ["192.168.1.50", "127.0.0.1"].contains(address),
            "the path names the direct candidate that won"
        )
        XCTAssertEqual(port, 47800)
        await client.disconnect()
    }

    func testExpensivePathJoinsRelayImmediately() async throws {
        let pairing = makeRelayPairing(hosts: ["192.168.1.50"])
        let counter = TransportCounter(pairing: pairing, gated: false, connectDelay: 2)
        let path = FakeNetworkPathSource()
        let client = makeClient(pairing: pairing, counter: counter, pathSource: path)
        let expensive = path.emit(status: .satisfied, interfaces: [.cellular], isExpensive: true)
        let baselineArrived = await waitForPath(expensive, client: client)
        XCTAssertTrue(baselineArrived)

        let start = Date()
        await client.connect()
        let elapsed = Date().timeIntervalSince(start)

        let state = await client.currentState()
        XCTAssertEqual(state, .ready)
        XCTAssertLessThan(elapsed, 1, "an expensive path must join the relay without the direct grace period")
        XCTAssertEqual(counter.relayCount, 1)
        let currentPath = await client.currentConnectionPath()
        XCTAssertEqual(currentPath, .relay(host: "jijm-relay.example.workers.dev"))
        await client.disconnect()
    }

    func testRelayFailureLeavesDirectCandidateRacing() async throws {
        let pairing = makeRelayPairing(hosts: ["192.168.1.50"])
        let counter = TransportCounter(
            pairing: pairing,
            gated: false,
            relayFails: true,
            connectDelay: 1.6
        )
        let client = makeClient(pairing: pairing, counter: counter)

        let start = Date()
        await client.connect()
        let elapsed = Date().timeIntervalSince(start)

        let state = await client.currentState()
        XCTAssertEqual(state, .ready, "a failed relay must not cancel the direct candidates")
        XCTAssertGreaterThanOrEqual(elapsed, 1.5)
        XCTAssertEqual(counter.relayCount, 1, "the relay joined and failed while the direct candidate was connecting")
        let path = await client.currentConnectionPath()
        guard let path, case .direct(let address, let port) = path else {
            return XCTFail("expected a direct path, got \(String(describing: path))")
        }
        XCTAssertTrue(
            ["192.168.1.50", "127.0.0.1"].contains(address),
            "the path names the direct candidate that won"
        )
        XCTAssertEqual(port, 47800)
        await client.disconnect()
    }

    private func waitForPath(
        _ signature: NetworkPathSignature,
        client: JijmClient,
        timeout: TimeInterval = 2
    ) async -> Bool {
        let deadline = Date().addingTimeInterval(timeout)
        while Date() < deadline {
            if await client.lastPathSignature == signature { return true }
            try? await Task.sleep(nanoseconds: 10_000_000)
        }
        return false
    }

    func testLoopbackCandidateIsSimulatorOnly() {
        let hosts = ["100.93.225.64", "127.0.0.1", "192.168.1.103", "100.93.225.64"]

        XCTAssertEqual(
            JijmClient.candidateHosts(from: hosts, includeLoopback: true),
            ["100.93.225.64", "127.0.0.1", "192.168.1.103"],
            "simulator candidates keep the paired loopback and drop duplicates"
        )
        XCTAssertEqual(
            JijmClient.candidateHosts(from: hosts, includeLoopback: false),
            ["100.93.225.64", "192.168.1.103"],
            "a physical phone must never race its own loopback address"
        )
        XCTAssertEqual(
            JijmClient.candidateHosts(from: ["192.168.1.103"], includeLoopback: true),
            ["192.168.1.103", "127.0.0.1"],
            "the simulator adds loopback when the pairing omitted it"
        )

        #if targetEnvironment(simulator)
        XCTAssertTrue(JijmClient.loopbackCandidateEnabled)
        #else
        XCTAssertFalse(JijmClient.loopbackCandidateEnabled)
        #endif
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

    // MARK: - Foreground wake

    func testForegroundHealthCheckReplacesDeadReadyConnection() async throws {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: false)
        let client = makeClient(pairing: pairing, counter: counter)

        await client.connect()
        let readyState = await client.currentState()
        XCTAssertEqual(readyState, .ready)

        // The QUIC stream stays open locally but the desktop never answers.
        let startedTransport = await counter.firstTransport()
        let transport = try XCTUnwrap(startedTransport)
        transport.dropRequests(method: "ping")
        counter.failFutureConnects()

        let start = Date()
        await client.connect()
        let elapsed = Date().timeIntervalSince(start)

        XCTAssertGreaterThanOrEqual(
            elapsed,
            1.5,
            "the health check must wait for the short ping timeout"
        )
        XCTAssertLessThan(
            elapsed,
            9,
            "the foreground ping must not use the 10s request timeout"
        )
        XCTAssertGreaterThan(
            counter.count,
            1,
            "a failed health check must start a new attempt immediately"
        )
        let state = await client.currentState()
        if case .ready = state {
            XCTFail("a failed health check must move state away from ready")
        }
        await client.disconnect()
    }

    func testForegroundHealthCheckKeepsLiveReadyConnection() async throws {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: false)
        let client = makeClient(pairing: pairing, counter: counter)

        await client.connect()
        let transportCount = counter.count

        await client.connect()

        XCTAssertEqual(
            counter.count,
            transportCount,
            "a successful ping must keep the existing connection"
        )
        let state = await client.currentState()
        XCTAssertEqual(state, .ready)
        await client.disconnect()
    }

    /// The host serves one connection's RPCs serially, so a foreground ping
    /// queued behind slow in-flight work times out while the transport is
    /// still alive. That must not replace the connection.
    func testForegroundHealthCheckLeavesInFlightRequestOnDirectConnection() async throws {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: false)
        let client = makeClient(pairing: pairing, counter: counter)
        await client.connect()
        let transport = try XCTUnwrap(counter.transports.first { !$0.isClosed })
        let transportCount = counter.count

        transport.dropRequests(method: "run.interrupt")
        transport.dropRequests(method: "ping")
        let inFlight = Task { try await client.interrupt(runID: "run-1") }
        let deadline = Date().addingTimeInterval(1)
        while Date() < deadline,
              !transport.capturedRequests.contains(where: { $0.method == "run.interrupt" }) {
            try await Task.sleep(nanoseconds: 10_000_000)
        }
        XCTAssertTrue(
            transport.capturedRequests.contains { $0.method == "run.interrupt" },
            "the slow request must be in flight before the health check"
        )

        await client.connect()

        XCTAssertEqual(
            counter.count,
            transportCount,
            "a busy host must not cost the live connection"
        )
        XCTAssertFalse(transport.isClosed)
        let state = await client.currentState()
        XCTAssertEqual(state, .ready)
        await client.disconnect()
        _ = try? await inFlight.value
    }

    func testTailscaleRecoveryKeepsHealthyDirectConnection() async throws {
        var pairing = makePairing()
        pairing.hosts = ["100.64.0.1"]
        let counter = TransportCounter(pairing: pairing, gated: false)
        let client = makeClient(pairing: pairing, counter: counter)
        await client.connect()
        let transport = try XCTUnwrap(counter.transports.first { !$0.isClosed })
        let transportCount = counter.count

        await client.preferEmbeddedTailscale(preserveHealthyConnection: true)

        XCTAssertEqual(counter.count, transportCount)
        XCTAssertFalse(transport.isClosed)
        XCTAssertEqual(transport.capturedRequests.map(\.method), ["ping"])
        let state = await client.currentState()
        XCTAssertEqual(state, .ready)
        await client.disconnect()
    }

    func testTailscaleRecoveryLeavesInFlightRequestOnDirectConnection() async throws {
        var pairing = makePairing()
        pairing.hosts = ["100.64.0.1"]
        let counter = TransportCounter(pairing: pairing, gated: false)
        let client = makeClient(pairing: pairing, counter: counter)
        await client.connect()
        let transport = try XCTUnwrap(counter.transports.first { !$0.isClosed })
        let transportCount = counter.count
        transport.beginGatingSends()
        let inFlight = Task { try await client.interrupt(runID: "run-1") }
        let sendEntry = await transport.waitForSendEntry(after: 0, timeout: 1)
        XCTAssertEqual(sendEntry, 1)
        await client.preferEmbeddedTailscale(preserveHealthyConnection: true)
        transport.releaseSends()
        try await inFlight.value

        XCTAssertEqual(counter.count, transportCount)
        XCTAssertEqual(transport.capturedRequests.map(\.method), ["run.interrupt"])
        await client.disconnect()
    }

    func testForegroundWakeSkipsRemainingRetryBackoffAndResetsAttempt() async throws {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: false)
        counter.failFutureConnects()
        let client = makeClient(pairing: pairing, counter: counter)

        await client.connect()
        let retrying = await client.currentState()
        XCTAssertEqual(
            retrying,
            .reconnecting(attempt: 1),
            "the first failed cycle schedules a sleeping retry"
        )
        let countBeforeWake = counter.count

        let start = Date()
        await client.connect()
        let elapsed = Date().timeIntervalSince(start)

        XCTAssertLessThan(
            elapsed,
            0.45,
            "foreground wake must skip the sleeping retry backoff"
        )
        XCTAssertGreaterThan(
            counter.count,
            countBeforeWake,
            "foreground wake must start an attempt immediately"
        )
        let state = await client.currentState()
        XCTAssertEqual(
            state,
            .reconnecting(attempt: 1),
            "foreground wake resets the attempt counter before retrying"
        )
        await client.disconnect()
    }

    func testForegroundConnectJoinsInFlightRetryInsteadOfCancellingIt() async throws {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: true)
        counter.failFutureConnects()
        let client = makeClient(pairing: pairing, counter: counter)

        await client.connect()
        let retrying = await client.currentState()
        XCTAssertEqual(retrying, .reconnecting(attempt: 1))
        let failedCount = counter.count

        // Let the scheduled retry connect, but keep its handshake gated so
        // the attempt is still in flight when the foreground wake arrives.
        counter.allowFutureConnects()
        let retryStarted = await waitUntil(timeout: 2) { counter.count > failedCount }
        XCTAssertTrue(retryStarted, "the scheduled retry should have started")

        await client.connect()

        let becameReady = await waitUntil(timeout: 2) {
            await client.currentState() == .ready
        }
        XCTAssertTrue(
            becameReady,
            "foreground wake must join the in-flight retry, not cancel it"
        )
        await client.disconnect()
    }

    private func waitUntil(
        timeout: TimeInterval,
        _ condition: @escaping () async -> Bool
    ) async -> Bool {
        let deadline = Date().addingTimeInterval(timeout)
        while Date() < deadline {
            if await condition() { return true }
            try? await Task.sleep(nanoseconds: 10_000_000)
        }
        return await condition()
    }

    // MARK: - Send ordering

    /// The server's frame codec requires client nonces in seal order and
    /// closes the connection on the first mismatch. Sealing happens on the
    /// actor, but the old per-frame `Task` let two writes reach the transport
    /// out of order. Park the first write inside the transport and prove a
    /// second one never enters until it returns.
    func testOverlappingRequestsReachTransportInSealOrder() async throws {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: false)
        let client = makeClient(pairing: pairing, counter: counter)

        await client.connect()
        let startedTransport = await counter.firstTransport()
        let transport = try XCTUnwrap(startedTransport)
        transport.beginGatingSends()

        let ping = Task { try await client.ping() }
        let firstEntry = await transport.waitForSendEntry(after: 0, timeout: 1)
        XCTAssertEqual(firstEntry, 1, "the ping frame should reach the transport")

        // Overlaps with the ping write, which is parked inside the transport.
        let interrupt = Task {
            try await client.interrupt(runID: "run-1")
        }
        let concurrentEntry = await transport.waitForSendEntry(after: 1, timeout: 0.5)
        let maxConcurrent = transport.maxConcurrentSends

        transport.releaseSends()

        XCTAssertNil(concurrentEntry, "sendFrame must not be entered concurrently")
        XCTAssertEqual(maxConcurrent, 1, "only one writer may own the transport")

        guard concurrentEntry == nil, maxConcurrent == 1 else {
            // The assertions above already failed on a concurrent writer;
            // unblock its parked requests instead of waiting for timeouts.
            await client.disconnect()
            _ = try? await ping.value
            _ = try? await interrupt.value
            return
        }

        _ = try await ping.value
        _ = try await interrupt.value

        XCTAssertEqual(
            transport.capturedRequests.map(\.method),
            ["ping", "run.interrupt"],
            "both frames must decode in seal order"
        )
        await client.disconnect()
    }

    /// A failed write breaks the nonce sequence, so the connection cannot be
    /// reused. The pending request fails immediately, the transport is
    /// closed, and the reconnect ladder starts.
    func testSendFailureClosesTransportFailsPendingAndRetries() async throws {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: false)
        let client = makeClient(pairing: pairing, counter: counter)

        await client.connect()
        let startedTransport = await counter.firstTransport()
        let transport = try XCTUnwrap(startedTransport)
        counter.failFutureConnects()
        transport.failSends(with: JijmClientError(code: "send_failed", message: "测试写入失败"))

        let start = Date()
        do {
            _ = try await client.ping()
            XCTFail("a failed write must fail the pending request")
        } catch let error as JijmClientError {
            XCTAssertEqual(
                error.code,
                JijmClientError.disconnected.code,
                "the connection drop, not the 10s request timeout, must fail the request"
            )
        }
        XCTAssertLessThan(
            Date().timeIntervalSince(start),
            1,
            "a write failure must fail the request immediately"
        )
        XCTAssertTrue(transport.isClosed, "a failed write must close the transport")

        let retried = await waitUntil(timeout: 2) { counter.count >= 2 }
        XCTAssertTrue(retried, "a failed write must schedule a reconnect")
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

    // MARK: - Personal shell

    private func shellStatusJSON(
        state: String = "connected",
        running: Bool = true
    ) -> [String: Any] {
        [
            "state": state,
            "status": running ? "已连接" : "已断开，Shell 已退出",
            "host": "local",
            "cwd": "/tmp/jijm",
            "running": running
        ]
    }

    private func shellTextJSON(text: String = "$ ", atMS: Int64 = 42) -> [String: Any] {
        var json = shellStatusJSON()
        json["text"] = text
        json["at_ms"] = atMS
        return json
    }

    func testShellPayloadsDecodeWithResilientDefaults() throws {
        let status = try JSONDecoder().decode(
            ShellStatusPayload.self,
            from: Data(#"{"state":"connected"}"#.utf8)
        )
        XCTAssertEqual(status.state, "connected")
        XCTAssertEqual(status.status, "")
        XCTAssertEqual(status.host, "")
        XCTAssertEqual(status.cwd, "")
        XCTAssertFalse(status.running)

        let text = try JSONDecoder().decode(
            ShellTextPayload.self,
            from: Data(#"{"text":"$ "}"#.utf8)
        )
        XCTAssertEqual(text.text, "$ ")
        XCTAssertEqual(text.atMS, 0)
        XCTAssertEqual(text.statusPayload, ShellStatusPayload())
    }

    func testShellStatusStartRestartRequestsAndResponses() async throws {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: false)
        let client = makeClient(pairing: pairing, counter: counter)

        await client.connect()
        let startedTransport = await counter.firstTransport()
        let transport = try XCTUnwrap(startedTransport)
        transport.setResult(shellStatusJSON(), for: "shell.status")
        transport.setResult(
            shellStatusJSON(state: "starting", running: false),
            for: "shell.start"
        )
        transport.setResult(
            shellStatusJSON(state: "reconnecting", running: false),
            for: "shell.restart"
        )

        let status = try await client.shellStatus()
        let started = try await client.shellStart()
        let restarted = try await client.shellRestart()

        for method in ["shell.status", "shell.start", "shell.restart"] {
            let request = try XCTUnwrap(
                transport.capturedRequests.first { $0.method == method }
            )
            XCTAssertNil(request.params, "\(method) takes no params")
        }

        XCTAssertEqual(status.state, "connected")
        XCTAssertEqual(status.status, "已连接")
        XCTAssertEqual(status.host, "local")
        XCTAssertEqual(status.cwd, "/tmp/jijm")
        XCTAssertTrue(status.running)
        XCTAssertEqual(started.state, "starting")
        XCTAssertFalse(started.running)
        XCTAssertEqual(restarted.state, "reconnecting")
        await client.disconnect()
    }

    func testShellWatchDecodesTextAndUnwatchClearsTheSubscription() async throws {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: false)
        let client = makeClient(pairing: pairing, counter: counter)

        await client.connect()
        let startedTransport = await counter.firstTransport()
        let transport = try XCTUnwrap(startedTransport)
        transport.setResult(
            shellTextJSON(text: "$ ls\nran: ls\n$ "),
            for: "shell.watch"
        )

        let watched = try await client.shellWatch()

        let request = try XCTUnwrap(
            transport.capturedRequests.first { $0.method == "shell.watch" }
        )
        XCTAssertNil(request.params)
        XCTAssertEqual(watched.state, "connected")
        XCTAssertEqual(watched.status, "已连接")
        XCTAssertEqual(watched.host, "local")
        XCTAssertEqual(watched.cwd, "/tmp/jijm")
        XCTAssertTrue(watched.running)
        XCTAssertEqual(watched.text, "$ ls\nran: ls\n$ ")
        XCTAssertEqual(watched.atMS, 42)
        let watchedFlag = await client.shellWatched
        XCTAssertTrue(watchedFlag)

        try await client.shellUnwatch()

        let clearedFlag = await client.shellWatched
        XCTAssertFalse(clearedFlag)
        let unwatch = try XCTUnwrap(
            transport.capturedRequests.first { $0.method == "shell.unwatch" }
        )
        XCTAssertNil(unwatch.params)
        await client.disconnect()
    }

    func testOfflineShellWatchIsReplayedAfterConnect() async throws {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: false)
        let client = makeClient(pairing: pairing, counter: counter)

        let offline = try await client.shellWatch()
        XCTAssertEqual(offline, ShellTextPayload())
        let watchedFlag = await client.shellWatched
        XCTAssertTrue(watchedFlag)
        XCTAssertEqual(counter.count, 0, "an offline watch must not open a connection")

        await client.connect()

        let startedTransport = await counter.firstTransport()
        let transport = try XCTUnwrap(startedTransport)
        XCTAssertNotNil(
            transport.capturedRequests.first { $0.method == "shell.watch" },
            "resubscribe must replay shell.watch after connect"
        )

        try await client.shellUnwatch()
        await client.disconnect()
    }

    func testShellWatchIsReplayedAfterReconnect() async throws {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: false)
        let client = makeClient(pairing: pairing, counter: counter)

        await client.connect()
        let startedTransport = await counter.firstTransport()
        let firstTransport = try XCTUnwrap(startedTransport)
        firstTransport.setResult(shellTextJSON(), for: "shell.watch")
        _ = try await client.shellWatch()
        XCTAssertNotNil(
            firstTransport.capturedRequests.first { $0.method == "shell.watch" }
        )

        // Dropping the stream makes the receive loop retry; the reconnect
        // must re-arm shell.watch on the new transport.
        firstTransport.close()

        let deadline = Date().addingTimeInterval(4)
        var replayed = false
        while Date() < deadline {
            let transports = counter.transports
            if transports.count > 1,
               transports[1].capturedRequests.contains(where: { $0.method == "shell.watch" }) {
                replayed = true
                break
            }
            try await Task.sleep(nanoseconds: 20_000_000)
        }
        XCTAssertTrue(replayed, "reconnect must re-arm shell.watch")
        await client.disconnect()
    }

    func testShellEventEmitsTypedPayload() async throws {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: false)
        let client = makeClient(pairing: pairing, counter: counter)

        let expectation = expectation(description: "shell event")
        let capture = ShellTextCapture()
        let listener = Task {
            for await event in client.events {
                if case .shell(let payload) = event {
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
            "shell",
            data: shellTextJSON(text: "$ pwd\n/tmp/jijm\n$ ", atMS: 77)
        )

        await fulfillment(of: [expectation], timeout: 3)
        listener.cancel()

        XCTAssertEqual(capture.value?.state, "connected")
        XCTAssertEqual(capture.value?.status, "已连接")
        XCTAssertEqual(capture.value?.text, "$ pwd\n/tmp/jijm\n$ ")
        XCTAssertEqual(capture.value?.atMS, 77)
        await client.disconnect()
    }

    // MARK: - Computer events

    func testComputerStateEventEmitsTypedPayload() async throws {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: false)
        let client = makeClient(pairing: pairing, counter: counter)

        let expectation = expectation(description: "computer state")
        let capture = ComputerStateCapture()
        let listener = Task {
            for await event in client.events {
                if case .computerState(let payload) = event {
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
            "computer.state",
            data: [
                "watching": true,
                "mirrored": true,
                "window": [
                    "id": 7,
                    "pid": 123,
                    "owner": "Finder",
                    "name": "Documents",
                    "x": 0,
                    "y": 25,
                    "w": 800,
                    "h": 600,
                    "on_screen": true
                ],
                "permissions": [
                    "screen_capture": true,
                    "accessibility": false,
                    "post_event": true
                ],
                "status": "正在镜像 Finder · Documents"
            ]
        )

        await fulfillment(of: [expectation], timeout: 3)
        listener.cancel()

        XCTAssertTrue(capture.value?.watching == true)
        XCTAssertTrue(capture.value?.mirrored == true)
        XCTAssertEqual(capture.value?.window?.id, 7)
        XCTAssertEqual(capture.value?.window?.displayName, "Finder · Documents")
        XCTAssertTrue(capture.value?.permissions.screenCapture == true)
        XCTAssertFalse(capture.value?.permissions.accessibility ?? true)
        XCTAssertEqual(capture.value?.status, "正在镜像 Finder · Documents")
        await client.disconnect()
    }

    func testComputerFrameBinaryEventCarriesRawPayload() async throws {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: false)
        let client = makeClient(pairing: pairing, counter: counter)

        let payload = Data([0x00, 0x00, 0x00, 0x04, 0x67, 0x42, 0x00, 0x1E])
        let expectation = expectation(description: "computer frame")
        let capture = ComputerFrameCapture()
        let listener = Task {
            for await event in client.events {
                if case .computerFrame(let frame) = event {
                    capture.store(frame)
                    expectation.fulfill()
                    return
                }
            }
        }

        await client.connect()
        let startedTransport = await counter.firstTransport()
        let transport = try XCTUnwrap(startedTransport)
        transport.emitBinary(
            header: [
                "seq": 12,
                "width": 1000,
                "height": 625,
                "at_ms": 1762500000000,
                "media_type": "video/h264",
                "keyframe": true
            ],
            payload: payload
        )

        await fulfillment(of: [expectation], timeout: 3)
        listener.cancel()

        XCTAssertEqual(capture.value?.header.seq, 12)
        XCTAssertEqual(capture.value?.header.width, 1000)
        XCTAssertEqual(capture.value?.header.height, 625)
        XCTAssertEqual(capture.value?.header.mediaType, "video/h264")
        XCTAssertTrue(capture.value?.header.keyframe == true)
        XCTAssertEqual(capture.value?.data, payload)
        await client.disconnect()
    }

    func testComputerMethodRequestShapes() async throws {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: false)
        let client = makeClient(pairing: pairing, counter: counter)

        await client.connect()
        let startedTransport = await counter.firstTransport()
        let transport = try XCTUnwrap(startedTransport)

        transport.setResult(
            [
                "windows": [
                    ["id": 3, "owner": "Safari", "name": "Start Page"]
                ],
                "permissions": [
                    "screen_capture": true,
                    "accessibility": true,
                    "post_event": true
                ],
                "status": "正在镜像 Safari · Start Page"
            ],
            for: "computer.windows"
        )
        let windows = try await client.computerWindows()
        XCTAssertEqual(windows.windows.first?.id, 3)
        XCTAssertEqual(windows.status, "正在镜像 Safari · Start Page")

        transport.setResult(
            [
                "watching": true,
                "mirrored": true,
                "window": ["id": 3, "owner": "Safari", "name": "Start Page"],
                "status": "正在镜像 Safari · Start Page"
            ],
            for: "computer.watch"
        )
        let state = try await client.computerWatch(windowID: 3, profile: "saver")
        XCTAssertTrue(state.watching)
        XCTAssertEqual(state.window?.id, 3)

        try await client.computerUnwatch()
        try await client.computerClick(x: 0.25, y: 0.75, button: "right", clicks: 2)
        try await client.computerScroll(x: 0.5, y: 0.4, dx: -0.1, dy: 0.2)
        try await client.computerType(text: "hi", enter: false)
        try await client.computerKeys(["cmd+c", "enter"])

        let watch = try XCTUnwrap(
            transport.capturedRequests.first { $0.method == "computer.watch" }
        )
        XCTAssertEqual(watch.params?["window_id"] as? Int, 3)
        XCTAssertEqual(watch.params?["profile"] as? String, "saver")

        let click = try XCTUnwrap(
            transport.capturedRequests.first { $0.method == "computer.click" }
        )
        XCTAssertEqual(click.params?["x"] as? Double, 0.25)
        XCTAssertEqual(click.params?["y"] as? Double, 0.75)
        XCTAssertEqual(click.params?["button"] as? String, "right")
        XCTAssertEqual(click.params?["clicks"] as? Int, 2)

        let scroll = try XCTUnwrap(
            transport.capturedRequests.first { $0.method == "computer.scroll" }
        )
        XCTAssertEqual(scroll.params?["dx"] as? Double, -0.1)
        XCTAssertEqual(scroll.params?["dy"] as? Double, 0.2)

        let type = try XCTUnwrap(
            transport.capturedRequests.first { $0.method == "computer.type" }
        )
        XCTAssertEqual(type.params?["text"] as? String, "hi")
        XCTAssertEqual(type.params?["enter"] as? Bool, false)

        let keys = try XCTUnwrap(
            transport.capturedRequests.first { $0.method == "computer.keys" }
        )
        XCTAssertEqual(keys.params?["keys"] as? [String], ["cmd+c", "enter"])
        await client.disconnect()
    }

    func testShellInputAndKeysRequestShapes() async throws {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: false)
        let client = makeClient(pairing: pairing, counter: counter)

        await client.connect()
        try await client.shellInput(text: "echo hi", enter: true)
        try await client.shellKeys(keys: ["esc", "ctrl+c"])

        let startedTransport = await counter.firstTransport()
        let transport = try XCTUnwrap(startedTransport)

        let input = try XCTUnwrap(
            transport.capturedRequests.first { $0.method == "shell.input" }
        )
        XCTAssertEqual(input.params?["text"] as? String, "echo hi")
        XCTAssertEqual(input.params?["enter"] as? Bool, true)

        let keys = try XCTUnwrap(
            transport.capturedRequests.first { $0.method == "shell.keys" }
        )
        XCTAssertEqual(keys.params?["keys"] as? [String], ["esc", "ctrl+c"])
        await client.disconnect()
    }

    func testShellMethodsWhileNotReadyThrowNotConnected() async {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: false)
        let client = makeClient(pairing: pairing, counter: counter)

        let calls: [(String, () async throws -> Void)] = [
            ("shell.status", { _ = try await client.shellStatus() }),
            ("shell.start", { _ = try await client.shellStart() }),
            ("shell.restart", { _ = try await client.shellRestart() }),
            ("shell.input", { try await client.shellInput(text: "echo hi", enter: true) }),
            ("shell.keys", { try await client.shellKeys(keys: ["esc"]) })
        ]
        for (name, call) in calls {
            do {
                try await call()
                XCTFail("\(name) must not silently succeed while offline")
            } catch let error as JijmClientError {
                XCTAssertEqual(error, .notConnected, name)
            } catch {
                XCTFail("\(name) unexpected error: \(error)")
            }
        }
        XCTAssertEqual(counter.count, 0)
    }

    // MARK: - Chat send

    func testSendRequestCarriesTextAndImagesAsBase64() async throws {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: false)
        let client = makeClient(pairing: pairing, counter: counter)

        await client.connect()
        let bytes = Data([0xFF, 0xD8, 0xFF, 0xE0, 0x00])
        try await client.send(
            text: "看图",
            chatID: "chat-a",
            itemID: nil,
            images: [
                ChatImageUpload(
                    name: "图片 1.jpg",
                    mediaType: "image/jpeg",
                    data: bytes
                )
            ]
        )

        let startedTransport = await counter.firstTransport()
        let transport = try XCTUnwrap(startedTransport)
        let captured = transport.capturedRequests.first { $0.method == "chat.send" }
        let request = try XCTUnwrap(captured)
        XCTAssertEqual(request.params?["chat_id"] as? String, "chat-a")
        XCTAssertEqual(request.params?["text"] as? String, "看图")

        let images = try XCTUnwrap(request.params?["images"] as? [[String: Any]])
        XCTAssertEqual(images.count, 1)
        XCTAssertEqual(images.first?["name"] as? String, "图片 1.jpg")
        XCTAssertEqual(images.first?["media_type"] as? String, "image/jpeg")
        XCTAssertEqual(images.first?["data"] as? String, bytes.base64EncodedString())
        await client.disconnect()
    }

    func testTextOnlySendOmitsImagesKey() async throws {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: false)
        let client = makeClient(pairing: pairing, counter: counter)

        await client.connect()
        try await client.send(text: "你好", chatID: "chat-a")

        let startedTransport = await counter.firstTransport()
        let transport = try XCTUnwrap(startedTransport)
        let captured = transport.capturedRequests.first { $0.method == "chat.send" }
        let request = try XCTUnwrap(captured)
        XCTAssertEqual(request.params?["chat_id"] as? String, "chat-a")
        XCTAssertEqual(request.params?["text"] as? String, "你好")
        XCTAssertNil(
            request.params?["images"],
            "a text-only send must keep the original wire shape"
        )
        XCTAssertNil(request.params?["item_id"])
        await client.disconnect()
    }

    func testQueuedSendCarriesTheDocumentItemID() async throws {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: false)
        let client = makeClient(pairing: pairing, counter: counter)

        await client.connect()
        try await client.send(
            text: "离线时写的",
            chatID: "chat-a",
            itemID: "0123456789abcdef",
            images: []
        )

        let startedTransport = await counter.firstTransport()
        let transport = try XCTUnwrap(startedTransport)
        let captured = transport.capturedRequests.first { $0.method == "chat.send" }
        let request = try XCTUnwrap(captured)
        XCTAssertEqual(request.params?["item_id"] as? String, "0123456789abcdef")
        XCTAssertEqual(request.params?["text"] as? String, "离线时写的")
        await client.disconnect()
    }

    // MARK: - Chat summaries

    func testChatSummaryDecodesNeedsAnswerAndStaysCompatible() throws {
        let json = #"""
        {
          "version": 3,
          "chats": [
            {"id": "q", "title": "Question", "needs_approval": true, "needs_answer": true},
            {"id": "p", "title": "Approval", "needs_approval": true}
          ]
        }
        """#

        let payload = try JSONDecoder().decode(
            ChatsEventPayload.self,
            from: Data(json.utf8)
        )
        XCTAssertEqual(payload.chats[0].needsApproval, true)
        XCTAssertEqual(payload.chats[0].needsAnswer, true)
        // Older servers omit the key entirely; that must stay decodable and
        // must not be mistaken for a question.
        XCTAssertEqual(payload.chats[1].needsApproval, true)
        XCTAssertNil(payload.chats[1].needsAnswer)
    }

    // MARK: - Chat questions

    func testChatItemDecodesQuestionsAndQuestionAnswers() throws {
        let json = #"""
        {
          "id": "q1",
          "kind": "permission",
          "permission_id": 9,
          "permission_state": "answered",
          "questions": [
            {
              "header": "范围",
              "question": "先改哪一部分？",
              "multi_select": false,
              "options": [
                {"label": "布局", "description": "先调整卡片"},
                {"label": "文字"}
              ]
            },
            {
              "header": "",
              "question": "需要包含哪些步骤？",
              "multi_select": true,
              "options": [{"label": "测试", "description": "跑单元测试"}]
            }
          ],
          "question_answers": {
            "先改哪一部分？": "布局",
            "需要包含哪些步骤？": "测试, 文档"
          }
        }
        """#

        let item = try JSONDecoder().decode(
            ChatItemPayload.self,
            from: Data(json.utf8)
        )

        XCTAssertEqual(item.permissionID, 9)
        XCTAssertEqual(item.permissionState, "answered")
        let questions = try XCTUnwrap(item.questions)
        XCTAssertEqual(questions.count, 2)
        XCTAssertEqual(questions[0].header, "范围")
        XCTAssertEqual(questions[0].question, "先改哪一部分？")
        XCTAssertFalse(questions[0].multiSelect)
        XCTAssertEqual(questions[0].options.count, 2)
        XCTAssertEqual(questions[0].options[0].label, "布局")
        XCTAssertEqual(questions[0].options[0].description, "先调整卡片")
        XCTAssertNil(questions[0].options[1].description)
        XCTAssertEqual(questions[1].header, "")
        XCTAssertTrue(questions[1].multiSelect)
        XCTAssertEqual(
            item.questionAnswers,
            ["先改哪一部分？": "布局", "需要包含哪些步骤？": "测试, 文档"]
        )
    }

    func testChatItemWithoutQuestionsKeepsPlainPermissionShape() throws {
        let json = #"{"id":"p1","kind":"permission","permission_id":7,"text":"git push"}"#

        let item = try JSONDecoder().decode(
            ChatItemPayload.self,
            from: Data(json.utf8)
        )

        XCTAssertNil(item.questions)
        XCTAssertNil(item.questionAnswers)
    }

    func testAnswerQuestionRequestCarriesAnswers() async throws {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: false)
        let client = makeClient(pairing: pairing, counter: counter)
        let answers = [
            "先改哪一部分？": "布局",
            "需要包含哪些步骤？": "测试, 文档"
        ]

        await client.connect()
        try await client.answerQuestion(
            chatID: "chat-a",
            permissionID: 9,
            answers: answers
        )

        let startedTransport = await counter.firstTransport()
        let transport = try XCTUnwrap(startedTransport)
        let captured = transport.capturedRequests.first { $0.method == "chat.answer_question" }
        let request = try XCTUnwrap(captured)
        XCTAssertEqual(request.params?["chat_id"] as? String, "chat-a")
        XCTAssertEqual(request.params?["permission_id"] as? Int, 9)
        let sent = try XCTUnwrap(request.params?["answers"] as? [String: Any])
        XCTAssertEqual(sent["先改哪一部分？"] as? String, "布局")
        XCTAssertEqual(sent["需要包含哪些步骤？"] as? String, "测试, 文档")
        await client.disconnect()
    }

    func testAnswerQuestionWhileNotReadyThrowsNotConnected() async {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: false)
        let client = makeClient(pairing: pairing, counter: counter)

        do {
            try await client.answerQuestion(
                chatID: "chat-a",
                permissionID: 9,
                answers: ["先改哪一部分？": "布局"]
            )
            XCTFail("answerQuestion must not silently succeed while offline")
        } catch let error as JijmClientError {
            XCTAssertEqual(error, .notConnected)
        } catch {
            XCTFail("unexpected error: \(error)")
        }
    }

    func testInterruptChatRequestCarriesChatID() async throws {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: false)
        let client = makeClient(pairing: pairing, counter: counter)

        await client.connect()
        try await client.interruptChat(chatID: "chat-a")

        let startedTransport = await counter.firstTransport()
        let transport = try XCTUnwrap(startedTransport)
        let captured = transport.capturedRequests.first { $0.method == "chat.interrupt" }
        let request = try XCTUnwrap(captured)
        XCTAssertEqual(request.params?["chat_id"] as? String, "chat-a")
        await client.disconnect()
    }

    func testInterruptChatWhileNotReadyThrowsNotConnected() async {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: false)
        let client = makeClient(pairing: pairing, counter: counter)

        do {
            try await client.interruptChat(chatID: "chat-a")
            XCTFail("interruptChat must not silently succeed while offline")
        } catch let error as JijmClientError {
            XCTAssertEqual(error, .notConnected)
        } catch {
            XCTFail("unexpected error: \(error)")
        }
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
        XCTAssertNil(bare.relay)
        XCTAssertNil(bare.room)

        let withRelay = Data(#"{"relay":"wss://relay.example.workers.dev","room":"0123456789abcdef0123456789abcdef"}"#.utf8)
        let relayPayload = try JSONDecoder().decode(HelloEventPayload.self, from: withRelay)
        XCTAssertEqual(relayPayload.relay, "wss://relay.example.workers.dev")
        XCTAssertEqual(relayPayload.room, "0123456789abcdef0123456789abcdef")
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

    func testChatItemPayloadDecodesImageRefsAndStaysCompatible() throws {
        let json = Data(#"{"id":"i1","kind":"user","text":"看图","has_images":true,"images":[{"index":0,"name":"shot.png","media_type":"image/png"},{"index":1,"name":"raw.jpg"}]}"#.utf8)
        let item = try JSONDecoder().decode(ChatItemPayload.self, from: json)
        XCTAssertEqual(item.hasImages, true)
        XCTAssertEqual(item.images, [
            ChatImageRefPayload(index: 0, name: "shot.png", mediaType: "image/png"),
            ChatImageRefPayload(index: 1, name: "raw.jpg", mediaType: nil)
        ])

        // Threads pushed before images existed must still decode.
        let plain = Data(#"{"id":"i2","kind":"assistant","text":"hi"}"#.utf8)
        let withoutImages = try JSONDecoder().decode(ChatItemPayload.self, from: plain)
        XCTAssertNil(withoutImages.images)
        XCTAssertNil(withoutImages.hasImages)
    }

    func testChatImagePayloadDecodesBase64Data() throws {
        let bytes = Data([0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A])
        let base64 = bytes.base64EncodedString()
        let json = Data(#"{"media_type":"image/png","width":12,"height":8,"data":"\#(base64)"}"#.utf8)

        let payload = try JSONDecoder().decode(ChatImagePayload.self, from: json)
        XCTAssertEqual(payload.mediaType, "image/png")
        XCTAssertEqual(payload.width, 12)
        XCTAssertEqual(payload.height, 8)
        XCTAssertEqual(payload.data, bytes)

        let bare = try JSONDecoder().decode(ChatImagePayload.self, from: Data(#"{}"#.utf8))
        XCTAssertNil(bare.mediaType)
        XCTAssertNil(bare.width)
        XCTAssertNil(bare.height)
        XCTAssertNil(bare.data)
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
        let client = JijmClient(
            pairing: pairing,
            store: store,
            makeTransport: counter.make,
            pathSource: FakeNetworkPathSource()
        )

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

    func testHelloEventDoesNotRewriteUnchangedRelay() async throws {
        var pairing = makePairing()
        pairing.relay = relayBase
        pairing.room = relayRoom
        let store = CountingPairingStore(initial: pairing)
        let counter = TransportCounter(
            pairing: pairing,
            gated: false,
            helloRelay: relayBase,
            helloRoom: relayRoom,
            helloEpoch: "epoch-unchanged"
        )
        let client = JijmClient(
            pairing: pairing,
            store: store,
            makeTransport: counter.make,
            makeRelayTransport: counter.makeRelay,
            pathSource: FakeNetworkPathSource()
        )

        await client.connect()
        let sawHello = await waitForEpoch("epoch-unchanged", client: client)
        XCTAssertTrue(sawHello)
        XCTAssertEqual(store.saveCount, 0, "an unchanged relay pairing must not be written again")

        let current = await client.currentPairing()
        XCTAssertEqual(current?.relay, relayBase)
        XCTAssertEqual(current?.room, relayRoom)
        await client.disconnect()
    }

    func testHelloEventUpdatesChangedRelayAndRoom() async throws {
        var pairing = makePairing()
        pairing.relay = "wss://old-relay.example.workers.dev"
        pairing.room = relayRoom
        let newRoom = "fedcba9876543210fedcba9876543210"
        let store = CountingPairingStore(initial: pairing)
        let counter = TransportCounter(
            pairing: pairing,
            gated: false,
            helloRelay: relayBase,
            helloRoom: newRoom,
            helloEpoch: "epoch-changed"
        )
        let client = JijmClient(
            pairing: pairing,
            store: store,
            makeTransport: counter.make,
            makeRelayTransport: counter.makeRelay,
            pathSource: FakeNetworkPathSource()
        )

        await client.connect()
        let sawHello = await waitForEpoch("epoch-changed", client: client)
        XCTAssertTrue(sawHello)
        XCTAssertEqual(store.saveCount, 1, "a changed relay must be persisted exactly once")
        let stored = try store.load()
        XCTAssertEqual(stored?.relay, relayBase)
        XCTAssertEqual(stored?.room, newRoom)

        let current = await client.currentPairing()
        XCTAssertEqual(current?.relay, relayBase)
        XCTAssertEqual(current?.room, newRoom)
        await client.disconnect()
    }

    func testHelloWithoutRelayKeepsStoredRelay() async throws {
        var pairing = makePairing()
        pairing.relay = relayBase
        pairing.room = relayRoom
        let store = CountingPairingStore(initial: pairing)
        let counter = TransportCounter(
            pairing: pairing,
            gated: false,
            helloEpoch: "epoch-legacy"
        )
        let client = JijmClient(
            pairing: pairing,
            store: store,
            makeTransport: counter.make,
            makeRelayTransport: counter.makeRelay,
            pathSource: FakeNetworkPathSource()
        )

        await client.connect()
        let sawHello = await waitForEpoch("epoch-legacy", client: client)
        XCTAssertTrue(sawHello)
        XCTAssertEqual(store.saveCount, 0, "a legacy hello must not clear the stored relay")
        let current = await client.currentPairing()
        XCTAssertEqual(current?.relay, relayBase)
        XCTAssertEqual(current?.room, relayRoom)
        await client.disconnect()
    }

    private func waitForEpoch(
        _ epoch: String,
        client: JijmClient,
        timeout: TimeInterval = 2
    ) async -> Bool {
        let deadline = Date().addingTimeInterval(timeout)
        while Date() < deadline {
            if await client.syncEpoch == epoch { return true }
            try? await Task.sleep(nanoseconds: 10_000_000)
        }
        return false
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
                ["x": " ", "y": "M", "path": "internal/remote/server.go", "fold": "vendored"],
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
        XCTAssertEqual(status.entries[0].fold, "vendored")
        XCTAssertNil(status.entries[1].fold)
        XCTAssertEqual(status.entries[1].x, "?")
        XCTAssertEqual(status.stat.note, "只统计已跟踪文件")
        XCTAssertFalse(status.stat.truncated)
        XCTAssertEqual(status.log.first?.short, "abcdef1")
        XCTAssertEqual(status.log.first?.timeMS, 123456)
        XCTAssertEqual(status.error, "warning text")
        await client.disconnect()
    }

    func testGitWorktreeDiscoveryAndSelectedPathAreSentToHost() async throws {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: false)
        let client = makeClient(pairing: pairing, counter: counter)
        await client.connect()
        let startedTransport = await counter.firstTransport()
        let transport = try XCTUnwrap(startedTransport)
        let repo = "/work/project/nested"
        let checkout = "/work/project/checkouts/feature"
        transport.setResult(["root": "/work/project", "paths": [repo]], for: "git.repos")
        transport.setResult(["worktrees": [["path": checkout, "branch": "feature"]]], for: "git.worktrees")
        transport.setResult(gitStatusJSON(), for: "git.status")
        transport.setResult(["path": "src/app.go"], for: "git.diff")

        let repositories = try await client.gitRepositories(projectID: "p1")
        let worktrees = try await client.gitWorktrees(projectID: "p1", repo: repo)
        let selected = try XCTUnwrap(worktrees.worktrees.first)
        _ = try await client.gitStatus(projectID: "p1", repo: selected.path)
        _ = try await client.gitDiff(projectID: "p1", repo: selected.path, entry: .init(x: " ", y: "M", path: "src/app.go"))

        XCTAssertEqual(repositories.paths, [repo])
        XCTAssertEqual(selected.title, "feature")
        for (method, path) in [("git.worktrees", repo), ("git.status", checkout), ("git.diff", checkout)] {
            let request = try XCTUnwrap(transport.capturedRequests.first { $0.method == method })
            XCTAssertEqual(request.params?["project_id"] as? String, "p1")
            XCTAssertEqual(request.params?["repo"] as? String, path)
        }
        XCTAssertNotEqual(AppModel.gitDiffKey(projectID: "p1", repo: repo, path: "src/app.go"),
                          AppModel.gitDiffKey(projectID: "p1", repo: checkout, path: "src/app.go"))
        await client.disconnect()
    }

    func testGitFileFoldSplitsMarkedRows() {
        let shown = GitEntryPayload(x: " ", y: "M", path: "src/app.go")
        let vendored = GitEntryPayload(x: " ", y: "M", path: "vendor/lib.js", fold: "vendored")
        let generated = GitEntryPayload(x: "?", y: "?", path: "gen/api.swift", fold: "generated")

        let split = GitFileFold.split([shown, vendored, generated])

        XCTAssertEqual(split.shown.map(\.path), ["src/app.go"])
        XCTAssertEqual(split.folded.map(\.path), ["vendor/lib.js", "gen/api.swift"])
        XCTAssertTrue(GitFileFold.isFolded(vendored))
        XCTAssertFalse(GitFileFold.isFolded(shown))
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

    func testFilesListRequestAndResponseShape() async throws {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: false)
        let client = makeClient(pairing: pairing, counter: counter)

        await client.connect()
        let startedTransport = await counter.firstTransport()
        let transport = try XCTUnwrap(startedTransport)
        transport.setResult([
            "path": "",
            "entries": [
                ["name": "src", "path": "src", "dir": true, "size": 0],
                ["name": "README.md", "path": "README.md", "dir": false, "size": 42]
            ]
        ], for: "files.list")

        let listing = try await client.filesList(projectID: "p1", dir: "")

        let request = try XCTUnwrap(
            transport.capturedRequests.first { $0.method == "files.list" }
        )
        XCTAssertEqual(request.params?["project_id"] as? String, "p1")
        // The root request omits dir entirely.
        XCTAssertNil(request.params?["dir"])

        XCTAssertEqual(listing.path, "")
        XCTAssertEqual(listing.entries.count, 2)
        XCTAssertEqual(listing.entries[0].name, "src")
        XCTAssertTrue(listing.entries[0].dir)
        XCTAssertEqual(listing.entries[1].path, "README.md")
        XCTAssertFalse(listing.entries[1].dir)
        XCTAssertEqual(listing.entries[1].size, 42)

        _ = try await client.filesList(projectID: "p1", dir: "src")
        let nested = try XCTUnwrap(
            transport.capturedRequests.last { $0.method == "files.list" }
        )
        XCTAssertEqual(nested.params?["dir"] as? String, "src")

        // A minimal payload still decodes to empty defaults.
        let bare = try JSONDecoder().decode(FilesListPayload.self, from: Data("{}".utf8))
        XCTAssertEqual(bare, FilesListPayload())
        await client.disconnect()
    }

    func testFilesReadRequestAndResponseShape() async throws {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: false)
        let client = makeClient(pairing: pairing, counter: counter)

        await client.connect()
        let startedTransport = await counter.firstTransport()
        let transport = try XCTUnwrap(startedTransport)
        transport.setResult([
            "path": "src/main.go",
            "size": 1234,
            "binary": true,
            "truncated": true,
            "text": ""
        ], for: "files.read")

        let file = try await client.filesRead(projectID: "p1", path: "src/main.go")

        let request = try XCTUnwrap(
            transport.capturedRequests.first { $0.method == "files.read" }
        )
        XCTAssertEqual(request.params?["project_id"] as? String, "p1")
        XCTAssertEqual(request.params?["path"] as? String, "src/main.go")

        XCTAssertEqual(file.path, "src/main.go")
        XCTAssertEqual(file.size, 1234)
        XCTAssertTrue(file.binary)
        XCTAssertTrue(file.truncated)
        XCTAssertEqual(file.text, "")

        // A minimal payload still decodes to empty defaults.
        let bare = try JSONDecoder().decode(FilesReadPayload.self, from: Data("{}".utf8))
        XCTAssertEqual(bare, FilesReadPayload())
        await client.disconnect()
    }

    func testFilesWhileNotReadyThrowNotConnected() async {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: false)
        let client = makeClient(pairing: pairing, counter: counter)

        do {
            _ = try await client.filesList(projectID: "p1", dir: "")
            XCTFail("files.list must not silently succeed while offline")
        } catch let error as JijmClientError {
            XCTAssertEqual(error, .notConnected)
        } catch {
            XCTFail("unexpected error: \(error)")
        }

        do {
            _ = try await client.filesRead(projectID: "p1", path: "README.md")
            XCTFail("files.read must not silently succeed while offline")
        } catch let error as JijmClientError {
            XCTAssertEqual(error, .notConnected)
        } catch {
            XCTFail("unexpected error: \(error)")
        }
    }

    func testChatImageRequestAndResponseShape() async throws {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: false)
        let client = makeClient(pairing: pairing, counter: counter)

        await client.connect()
        let startedTransport = await counter.firstTransport()
        let transport = try XCTUnwrap(startedTransport)
        let bytes = Data([0x89, 0x50, 0x4E, 0x47])
        transport.setResult([
            "media_type": "image/png",
            "width": 12,
            "height": 8,
            "data": bytes.base64EncodedString()
        ], for: "chat.image")

        let image = try await client.chatImage(chatID: "chat-a", itemID: "i1", index: 2)

        let request = try XCTUnwrap(
            transport.capturedRequests.first { $0.method == "chat.image" }
        )
        XCTAssertEqual(request.params?["chat_id"] as? String, "chat-a")
        XCTAssertEqual(request.params?["item_id"] as? String, "i1")
        XCTAssertEqual(request.params?["index"] as? Int, 2)

        XCTAssertEqual(image.mediaType, "image/png")
        XCTAssertEqual(image.width, 12)
        XCTAssertEqual(image.height, 8)
        XCTAssertEqual(image.data, bytes)
        await client.disconnect()
    }

    func testChatImageWhileNotReadyThrowsNotConnected() async {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: false)
        let client = makeClient(pairing: pairing, counter: counter)

        do {
            _ = try await client.chatImage(chatID: "chat-a", itemID: "i1", index: 0)
            XCTFail("chat.image must not silently succeed while offline")
        } catch let error as JijmClientError {
            XCTAssertEqual(error, .notConnected)
        } catch {
            XCTFail("unexpected error: \(error)")
        }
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

    // MARK: - Blob RPC (spec 8.2/8.4)

    /// AppModel and SyncSession reach the blob RPCs through `as? any
    /// BlobClient`. That cast needs a nominal conformance; wire tests that
    /// call `blobPut` on the concrete actor cannot catch its absence.
    func testJijmClientConformsToBlobClient() {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: false)
        let client = makeClient(pairing: pairing, counter: counter)
        XCTAssertNotNil(
            client as? any BlobClient,
            "the real transport must satisfy the blob cast, or no upload runs"
        )
    }

    func testBlobCheckSendsIDsAndReturnsMissing() async throws {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: false)
        let client = makeClient(pairing: pairing, counter: counter)
        await client.connect()
        let startedTransport = await counter.firstTransport()
        let transport = try XCTUnwrap(startedTransport)
        transport.setResult(["missing": ["bbbb"]], for: "blob.check")

        let missing = try await client.blobCheck(ids: ["aaaa", "bbbb"])

        XCTAssertEqual(missing, ["bbbb"])
        let request = try XCTUnwrap(
            transport.capturedRequests.first { $0.method == "blob.check" }
        )
        XCTAssertEqual(request.params?["ids"] as? [String], ["aaaa", "bbbb"])
        await client.disconnect()
    }

    func testBlobPutChunksWithSequenceAndFinalFlag() async throws {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: false)
        let client = makeClient(pairing: pairing, counter: counter)
        await client.connect()
        let startedTransport = await counter.firstTransport()
        let transport = try XCTUnwrap(startedTransport)
        transport.setResponder(for: "blob.put") { request in
            let seq = (request.params?["seq"] as? NSNumber)?.intValue ?? -1
            return .result(["received": seq])
        }

        let data = Data(repeating: 0x2a, count: 2 * 512 * 1024 + 10)
        let id = BlobStore.id(for: data)
        try await client.blobPut(id: id, data: data)

        let requests = transport.capturedRequests.filter { $0.method == "blob.put" }
        XCTAssertEqual(requests.count, 3, "512 KiB chunks plus a short tail")
        let transferIDs = Set(requests.compactMap { $0.params?["transfer_id"] as? String })
        XCTAssertEqual(transferIDs.count, 1, "one upload uses one transfer id")
        XCTAssertFalse(try XCTUnwrap(transferIDs.first).isEmpty)

        var rebuilt = Data()
        for (index, request) in requests.enumerated() {
            XCTAssertEqual(request.params?["id"] as? String, id)
            XCTAssertEqual((request.params?["seq"] as? NSNumber)?.intValue, index)
            XCTAssertEqual(request.params?["final"] as? Bool, index == requests.count - 1)
            let base64 = try XCTUnwrap(request.params?["data"] as? String)
            let chunk = try XCTUnwrap(Data(base64Encoded: base64))
            XCTAssertLessThanOrEqual(chunk.count, 512 * 1024)
            rebuilt.append(chunk)
        }
        XCTAssertEqual(rebuilt, data)
        await client.disconnect()
    }

    func testBlobPutResumesFromReceivedReply() async throws {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: false)
        let client = makeClient(pairing: pairing, counter: counter)
        await client.connect()
        let startedTransport = await counter.firstTransport()
        let transport = try XCTUnwrap(startedTransport)
        var calls = 0
        transport.setResponder(for: "blob.put") { request in
            calls += 1
            let seq = (request.params?["seq"] as? NSNumber)?.intValue ?? -1
            // The server already holds chunk 1 on this connection; the next
            // chunk to send is 2.
            if calls == 1 { return .result(["received": 1]) }
            return .result(["received": seq])
        }

        let data = Data(repeating: 0x17, count: 2 * 512 * 1024 + 10)
        try await client.blobPut(id: BlobStore.id(for: data), data: data)

        let requests = transport.capturedRequests.filter { $0.method == "blob.put" }
        XCTAssertEqual(
            requests.map { ($0.params?["seq"] as? NSNumber)?.intValue },
            [0, 2],
            "the reply's received value moves the upload past chunk 1"
        )
        XCTAssertEqual(requests.map { $0.params?["final"] as? Bool }, [false, true])
        await client.disconnect()
    }

    func testBlobPutRestartsFromZeroAfterStorageFull() async throws {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: false)
        let client = makeClient(pairing: pairing, counter: counter)
        await client.connect()
        let startedTransport = await counter.firstTransport()
        let transport = try XCTUnwrap(startedTransport)
        var calls = 0
        transport.setResponder(for: "blob.put") { request in
            calls += 1
            if calls == 1 {
                return .error(code: "storage_full", message: "disk full")
            }
            let seq = (request.params?["seq"] as? NSNumber)?.intValue ?? -1
            return .result(["received": seq])
        }

        let data = Data(repeating: 0x5c, count: 512 * 1024 + 10)
        try await client.blobPut(id: BlobStore.id(for: data), data: data)

        let requests = transport.capturedRequests.filter { $0.method == "blob.put" }
        XCTAssertEqual(
            requests.map { ($0.params?["seq"] as? NSNumber)?.intValue },
            [0, 0, 1],
            "a refused transfer restarts at sequence zero"
        )
        XCTAssertEqual(requests.map { $0.params?["final"] as? Bool }, [false, false, true])
        let transferIDs = requests.compactMap { $0.params?["transfer_id"] as? String }
        XCTAssertNotEqual(
            transferIDs[0], transferIDs[1],
            "the restarted upload is a new transfer"
        )
        await client.disconnect()
    }

    func testBlobPutRejectsEmptyBlob() async throws {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: false)
        let client = makeClient(pairing: pairing, counter: counter)
        await client.connect()
        let startedTransport = await counter.firstTransport()
        let transport = try XCTUnwrap(startedTransport)

        do {
            try await client.blobPut(id: BlobStore.id(for: Data()), data: Data())
            XCTFail("an empty attachment must not be uploaded")
        } catch let error as JijmClientError {
            XCTAssertEqual(error.code, "bad_request")
        }
        XCTAssertTrue(
            transport.capturedRequests.allSatisfy { $0.method != "blob.put" },
            "nothing reaches the wire for an empty blob"
        )
        await client.disconnect()
    }

    func testBlobGetFollowsPagesToEOF() async throws {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: false)
        let client = makeClient(pairing: pairing, counter: counter)
        await client.connect()
        let startedTransport = await counter.firstTransport()
        let transport = try XCTUnwrap(startedTransport)
        let data = Data((0..<(300 * 1024)).map { UInt8($0 % 251) })
        let id = BlobStore.id(for: data)
        transport.setResponder(for: "blob.get") { request in
            let offset = (request.params?["offset"] as? NSNumber)?.intValue ?? 0
            let max = (request.params?["max"] as? NSNumber)?.intValue ?? 0
            let end = min(offset + max, data.count)
            return .result([
                "data": data.subdata(in: offset..<end).base64EncodedString(),
                "next": end,
                "eof": end >= data.count,
            ])
        }

        let fetched = try await client.blobGet(id: id)

        XCTAssertEqual(fetched, data)
        let requests = transport.capturedRequests.filter { $0.method == "blob.get" }
        XCTAssertEqual(
            requests.map { ($0.params?["offset"] as? NSNumber)?.intValue },
            [0, 256 * 1024]
        )
        XCTAssertEqual(
            requests.map { ($0.params?["max"] as? NSNumber)?.intValue },
            [256 * 1024, 256 * 1024]
        )
        await client.disconnect()
    }

    func testBlobGetRejectsHashMismatch() async throws {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: false)
        let client = makeClient(pairing: pairing, counter: counter)
        await client.connect()
        let startedTransport = await counter.firstTransport()
        let transport = try XCTUnwrap(startedTransport)
        let expected = BlobStore.id(for: Data("expected".utf8))
        transport.setResponder(for: "blob.get") { _ in
            .result([
                "data": Data("tampered".utf8).base64EncodedString(),
                "next": 8,
                "eof": true,
            ])
        }

        do {
            _ = try await client.blobGet(id: expected)
            XCTFail("bytes that do not hash to the id must never be stored")
        } catch let error as JijmClientError {
            XCTAssertEqual(error.code, "blob_hash_mismatch")
        }
        await client.disconnect()
    }

    func testBlobWantedEventDecodesIDs() async throws {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: false)
        let client = makeClient(pairing: pairing, counter: counter)
        let expectation = expectation(description: "blob.wanted")
        let capture = BlobWantedCapture()
        let listener = Task {
            for await event in client.events {
                if case .blobWanted(let ids) = event {
                    capture.store(ids)
                    expectation.fulfill()
                    return
                }
            }
        }

        await client.connect()
        let startedTransport = await counter.firstTransport()
        let transport = try XCTUnwrap(startedTransport)
        transport.emitEvent("blob.wanted", data: ["ids": ["aaaa", "bbbb"]])

        await fulfillment(of: [expectation], timeout: 3)
        listener.cancel()
        XCTAssertEqual(capture.ids, ["aaaa", "bbbb"])
        await client.disconnect()
    }

    // MARK: - Document sync paging

    /// A large logical reply travels as several `sync` results with
    /// `more: true`; the client follows the empty-message continuations and
    /// returns one array whose payloads are byte-identical to the host's.
    func testSyncReassemblesRepliesDeliveredInPages() async throws {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: false)
        let client = makeClient(pairing: pairing, counter: counter)
        await client.connect()
        let startedTransport = await counter.firstTransport()
        let transport = try XCTUnwrap(startedTransport)

        let letters = ["A", "B", "C"]
        let payloads = (0..<3).map { index in
            String(repeating: letters[index], count: 1_046_000)
        }
        let pages: [[[String: Any]]] = payloads.map {
            [["type": SyncMessageType.snapshot, "payload": ["text": $0]]]
        }
        let pageIndex = LockedPageIndex()
        transport.setResponder(for: "sync") { _ in
            let index = pageIndex.next()
            guard index < pages.count else { return nil }
            return .result([
                "messages": pages[index],
                "more": index < pages.count - 1,
            ])
        }

        let reply = try await client.sync(messages: [
            try SyncMessage.make(
                SyncMessageType.hello,
                SyncHello(schema: 1, workspaceId: "w", deviceId: "d", docs: [:])
            )
        ])

        XCTAssertEqual(reply.count, 3)
        XCTAssertEqual(
            reply.map(\.payload),
            payloads.map { .object(["text": .string($0)]) },
            "each page's payload must survive the round trip byte-identically"
        )
        XCTAssertEqual(pageIndex.value, 3, "more:true was followed twice")

        let requests = transport.capturedRequests.filter { $0.method == "sync" }
        XCTAssertEqual(requests.count, 3)
        for request in requests.dropFirst() {
            let sent = try XCTUnwrap(
                request.params?["messages"] as? [[String: Any]]
            )
            XCTAssertTrue(
                sent.isEmpty,
                "a reply-page continuation carries no messages"
            )
        }
        await client.disconnect()
    }

    /// The whole batch cannot ride one request: each message over the page
    /// budget travels in its own request, in order and never split.
    func testSyncSplitsLargeOutboundBatchesIntoRequests() async throws {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: false)
        let client = makeClient(pairing: pairing, counter: counter)
        await client.connect()
        let startedTransport = await counter.firstTransport()
        let transport = try XCTUnwrap(startedTransport)
        transport.setResponder(for: "sync") { _ in
            .result(["messages": [], "more": false])
        }

        let body = String(repeating: "x", count: 600 * 1024)
        let messages = (0..<4).map { _ in
            SyncMessage(type: SyncMessageType.push, payload: .object([
                "doc": .string("chat-c"),
                "padding": .string(body),
            ]))
        }
        let reply = try await client.sync(messages: messages)

        XCTAssertTrue(reply.isEmpty)
        let requests = transport.capturedRequests.filter { $0.method == "sync" }
        XCTAssertEqual(
            requests.count, 4,
            "a batch over the request budget must be split"
        )
        for request in requests {
            let sent = try XCTUnwrap(
                request.params?["messages"] as? [[String: Any]]
            )
            XCTAssertEqual(sent.count, 1, "an oversized message travels alone")
            XCTAssertEqual(sent[0]["type"] as? String, SyncMessageType.push)
        }
        await client.disconnect()
    }

    /// A small hello keeps its one logical reply: one request, one plan.
    func testSyncSmallBatchStaysOneRequest() async throws {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: false)
        let client = makeClient(pairing: pairing, counter: counter)
        await client.connect()
        let startedTransport = await counter.firstTransport()
        let transport = try XCTUnwrap(startedTransport)
        transport.setResponder(for: "sync") { _ in
            .result(["messages": [
                ["type": SyncMessageType.plan, "payload": ["docs": []]],
            ]])
        }

        let reply = try await client.sync(messages: [
            try SyncMessage.make(
                SyncMessageType.hello,
                SyncHello(schema: 1, workspaceId: "w", deviceId: "d", docs: [:])
            )
        ])

        XCTAssertEqual(reply.map(\.type), [SyncMessageType.plan])
        let requests = transport.capturedRequests.filter { $0.method == "sync" }
        XCTAssertEqual(requests.count, 1)
        let sent = try XCTUnwrap(requests[0].params?["messages"] as? [[String: Any]])
        XCTAssertEqual(sent.count, 1)
        await client.disconnect()
    }

    // MARK: - Project bot

    /// The rename crosses the wire as `bot.rename` with the bot chat id and the
    /// name the app model already trimmed; the reply names the stored value.
    func testRenameBotSendsChatIDAndNameAndDecodesTheResult() async throws {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: false)
        let client = makeClient(pairing: pairing, counter: counter)
        await client.connect()
        let startedTransport = await counter.firstTransport()
        let transport = try XCTUnwrap(startedTransport)
        transport.setResult(
            ["chat_id": "bot-jijm", "name": "Jijm Bot"],
            for: "bot.rename"
        )

        let result = try await client.renameBot(chatID: "bot-jijm", name: "Jijm Bot")

        let request = try XCTUnwrap(
            transport.capturedRequests.first { $0.method == "bot.rename" }
        )
        XCTAssertEqual(request.params?["chat_id"] as? String, "bot-jijm")
        XCTAssertEqual(request.params?["name"] as? String, "Jijm Bot")
        XCTAssertEqual(result, BotRenamePayload(chatID: "bot-jijm", name: "Jijm Bot"))
        await client.disconnect()
    }

    /// A client that only projects the read-only bot surface keeps compiling
    /// and rejects the rename instead of pretending it worked.
    func testRenameBotDefaultImplementationThrowsUnsupported() async {
        do {
            _ = try await NoRenameClient().renameBot(chatID: "bot-jijm", name: "Jijm Bot")
            XCTFail("a client without bot.rename must reject the rename")
        } catch {
            let error = error as? JijmClientError
            XCTAssertEqual(error?.code, "unsupported")
            XCTAssertEqual(error?.message, "此主机不支持重命名 bot")
        }
    }
}

/// A client that implements only the protocol's required surface. It proves the
/// rename default keeps older fakes compiling and answers `unsupported`.
private final class NoRenameClient: JijmClientProtocol, @unchecked Sendable {
    let events: AsyncStream<ClientEvent>

    init() {
        (events, _) = AsyncStream.makeStream(of: ClientEvent.self)
    }

    func currentState() async -> ConnectionState { .ready }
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
    func setChatModel(chatID: String, value: String) async throws -> ChatSettingsPayload {
        ChatSettingsPayload()
    }
    func setChatEffort(chatID: String, value: String) async throws -> ChatSettingsPayload {
        ChatSettingsPayload()
    }
    func setChatPermission(chatID: String, value: String) async throws -> ChatSettingsPayload {
        ChatSettingsPayload()
    }
    func setChatEngine(chatID: String, value: String) async throws -> ChatSettingsPayload {
        ChatSettingsPayload()
    }
    func gitStatus(projectID: String) async throws -> GitStatusPayload { GitStatusPayload() }
    func gitDiff(projectID: String, entry: GitEntryPayload) async throws -> GitFileDiffPayload {
        GitFileDiffPayload()
    }
    func filesList(projectID: String, dir: String) async throws -> FilesListPayload {
        FilesListPayload()
    }
    func filesRead(projectID: String, path: String) async throws -> FilesReadPayload {
        FilesReadPayload()
    }
    func chatImage(chatID: String, itemID: String, index: Int) async throws -> ChatImagePayload {
        ChatImagePayload()
    }
    func botBoard(projectID: String) async throws -> BotBoardPayload { BotBoardPayload() }
    func botGoals(projectID: String) async throws -> BotGoalsPayload { BotGoalsPayload() }
    func botMemory(projectID: String) async throws -> BotMemoryPayload { BotMemoryPayload() }
    func computerWindows() async throws -> ComputerWindowsResultPayload {
        ComputerWindowsResultPayload()
    }
    func computerWatch(windowID: UInt32, profile: String) async throws -> ComputerStatePayload {
        ComputerStatePayload()
    }
    func computerUnwatch() async throws {}
    func computerClick(x: Double, y: Double, button: String, clicks: Int) async throws {}
    func computerScroll(x: Double, y: Double, dx: Double, dy: Double) async throws {}
    func computerType(text: String, enter: Bool) async throws {}
    func computerKeys(_ keys: [String]) async throws {}
    func ping() async throws -> Int { 0 }
}

/// Advances once per scripted sync reply page.
private final class LockedPageIndex: @unchecked Sendable {
    private let lock = NSLock()
    private var index = 0

    var value: Int {
        lock.lock()
        defer { lock.unlock() }
        return index
    }

    func next() -> Int {
        lock.lock()
        defer { lock.unlock() }
        let current = index
        index += 1
        return current
    }
}

private final class BlobWantedCapture: @unchecked Sendable {
    private let lock = NSLock()
    private var value: [String]?

    var ids: [String]? {
        lock.lock()
        defer { lock.unlock() }
        return value
    }

    func store(_ ids: [String]) {
        lock.lock()
        value = ids
        lock.unlock()
    }
}

private final class ShellTextCapture: @unchecked Sendable {
    private let lock = NSLock()
    private var stored: ShellTextPayload?

    var value: ShellTextPayload? {
        lock.lock()
        defer { lock.unlock() }
        return stored
    }

    func store(_ payload: ShellTextPayload) {
        lock.lock()
        stored = payload
        lock.unlock()
    }
}

private final class ComputerStateCapture: @unchecked Sendable {
    private let lock = NSLock()
    private var stored: ComputerStatePayload?

    var value: ComputerStatePayload? {
        lock.lock()
        defer { lock.unlock() }
        return stored
    }

    func store(_ payload: ComputerStatePayload) {
        lock.lock()
        stored = payload
        lock.unlock()
    }
}

private final class ComputerFrameCapture: @unchecked Sendable {
    private let lock = NSLock()
    private var stored: ComputerFrameEvent?

    var value: ComputerFrameEvent? {
        lock.lock()
        defer { lock.unlock() }
        return stored
    }

    func store(_ frame: ComputerFrameEvent) {
        lock.lock()
        stored = frame
        lock.unlock()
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

/// Pairing store that counts writes, used to prove hello refreshes only when
/// the relay/room values actually changed.
final class CountingPairingStore: PairingStore, @unchecked Sendable {
    private let lock = NSLock()
    private let inner: MemoryPairingStore
    private var savesValue = 0

    init(initial: JijmPairing?) {
        inner = MemoryPairingStore(initial: initial)
    }

    var saveCount: Int {
        lock.lock()
        defer { lock.unlock() }
        return savesValue
    }

    func load() throws -> JijmPairing? {
        try inner.load()
    }

    func save(_ pairing: JijmPairing) throws {
        lock.lock()
        savesValue += 1
        lock.unlock()
        try inner.save(pairing)
    }

    func delete() throws {
        try inner.delete()
    }
}
