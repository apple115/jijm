import Foundation
import Network
import XCTest
@testable import JijmMobile

/// Deterministic path feed for client tests: no `NWPathMonitor`, no real
/// interface changes.
final class FakeNetworkPathSource: NetworkPathSource, @unchecked Sendable {
    let signatures: AsyncStream<NetworkPathSignature>

    private let continuation: AsyncStream<NetworkPathSignature>.Continuation
    private let lock = NSLock()
    private var startedValue = false
    private var stoppedValue = false

    init() {
        (signatures, continuation) = AsyncStream.makeStream(
            of: NetworkPathSignature.self,
            bufferingPolicy: .unbounded
        )
    }

    var isStarted: Bool {
        lock.lock()
        defer { lock.unlock() }
        return startedValue
    }

    var isStopped: Bool {
        lock.lock()
        defer { lock.unlock() }
        return stoppedValue
    }

    func start() {
        lock.lock()
        startedValue = true
        lock.unlock()
    }

    func stop() {
        lock.lock()
        let alreadyStopped = stoppedValue
        stoppedValue = true
        lock.unlock()
        guard !alreadyStopped else { return }
        continuation.finish()
    }

    @discardableResult
    func emit(
        status: NetworkPathSignature.Status,
        interfaces: [NetworkPathSignature.Interface] = [.wifi],
        isExpensive: Bool = false
    ) -> NetworkPathSignature {
        let signature = NetworkPathSignature(
            status: status,
            interfaces: interfaces,
            isExpensive: isExpensive
        )
        continuation.yield(signature)
        return signature
    }
}

final class NetworkPathTests: XCTestCase {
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
        counter: TransportCounter,
        path: FakeNetworkPathSource
    ) -> JijmClient {
        JijmClient(
            pairing: pairing,
            store: MemoryPairingStore(initial: pairing),
            makeTransport: counter.make,
            pathSource: path
        )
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

    private func waitForPath(
        _ signature: NetworkPathSignature,
        client: JijmClient
    ) async -> Bool {
        await waitUntil(timeout: 2) {
            await client.lastPathSignature == signature
        }
    }

    // MARK: - Unsatisfied path

    func testUnsatisfiedPathSuppressesRetries() async throws {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: false)
        counter.failFutureConnects()
        let path = FakeNetworkPathSource()
        let client = makeClient(pairing: pairing, counter: counter, path: path)

        await client.connect()
        let scheduled = await waitUntil(timeout: 2) {
            await client.currentState() == .reconnecting(attempt: 1)
        }
        XCTAssertTrue(scheduled, "the first failed cycle should sleep in backoff")

        let down = path.emit(status: .unsatisfied, interfaces: [])
        let processed = await waitForPath(down, client: client)
        XCTAssertTrue(processed, "the client should consume the path update")

        let countBefore = counter.count
        let stateAfterPath = await client.currentState()
        XCTAssertEqual(
            stateAfterPath,
            .reconnecting(attempt: 1),
            "an unsatisfied path keeps the reconnecting state"
        )

        // The first backoff is 0.5s plus up to 0.125s jitter.
        try await Task.sleep(nanoseconds: 750_000_000)

        XCTAssertEqual(
            counter.count,
            countBefore,
            "no retry may start while the path is unsatisfied"
        )
        let finalState = await client.currentState()
        XCTAssertEqual(finalState, .reconnecting(attempt: 1))
        await client.disconnect()
    }

    func testSatisfiedPathAfterUnsatisfiedRetriesImmediatelyAndResetsAttempt() async throws {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: false)
        counter.failFutureConnects()
        let path = FakeNetworkPathSource()
        let client = makeClient(pairing: pairing, counter: counter, path: path)

        await client.connect()
        let scheduled = await waitUntil(timeout: 2) {
            await client.currentState() == .reconnecting(attempt: 1)
        }
        XCTAssertTrue(scheduled)

        let down = path.emit(status: .unsatisfied, interfaces: [])
        _ = await waitForPath(down, client: client)

        let countBefore = counter.count
        let start = Date()
        let up = path.emit(status: .satisfied, interfaces: [.wifi])
        let retried = await waitUntil(timeout: 1) { counter.count > countBefore }
        let elapsed = Date().timeIntervalSince(start)
        XCTAssertTrue(retried, "a restored path must start an attempt immediately")
        XCTAssertLessThan(elapsed, 0.45, "the restored path must skip the sleeping backoff")

        _ = await waitForPath(up, client: client)
        let reset = await waitUntil(timeout: 1) {
            await client.currentState() == .reconnecting(attempt: 1)
        }
        XCTAssertTrue(
            reset,
            "the attempt counter resets to 0, so the next failure is attempt 1 again"
        )
        await client.disconnect()
    }


    func testFailureAfterPathChangeDuringAttemptRetriesImmediately() async throws {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: false, connectDelay: 0.4)
        let path = FakeNetworkPathSource()
        let client = makeClient(pairing: pairing, counter: counter, path: path)

        let baseline = path.emit(status: .satisfied, interfaces: [.wifi])
        let baselineArrived = await waitForPath(baseline, client: client)
        XCTAssertTrue(baselineArrived)

        // The first attempt will fail after its delay. The path changes while
        // it is still in flight, asking the next retry to skip the backoff.
        counter.failFutureConnects()
        let connecting = Task { await client.connect() }
        let firstStarted = await waitUntil(timeout: 1) { counter.count > 0 }
        XCTAssertTrue(firstStarted)

        let changed = path.emit(status: .satisfied, interfaces: [.wifi, .cellular])
        let changedArrived = await waitForPath(changed, client: client)
        XCTAssertTrue(changedArrived)
        // The next attempt can win once the first one has failed.
        counter.allowFutureConnects()
        await connecting.value

        let becameReady = await waitUntil(timeout: 3) {
            await client.currentState() == .ready
        }
        XCTAssertTrue(
            becameReady,
            "a failure after a path change must start the requested retry after the attempt unwinds"
        )
        XCTAssertGreaterThanOrEqual(counter.count, 2)
        await client.disconnect()
    }

    // MARK: - Path changes while ready

    func testPathChangeWhileReadyKeepsConnectionWhenPingSucceeds() async throws {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: false)
        let path = FakeNetworkPathSource()
        let client = makeClient(pairing: pairing, counter: counter, path: path)

        await client.connect()
        let readyState = await client.currentState()
        XCTAssertEqual(readyState, .ready)
        let countBefore = counter.count

        let baseline = path.emit(status: .satisfied, interfaces: [.wifi])
        _ = await waitForPath(baseline, client: client)

        let changed = path.emit(status: .satisfied, interfaces: [.wifi, .cellular])
        _ = await waitForPath(changed, client: client)
        // The fake answers ping immediately; let the health check land.
        try await Task.sleep(nanoseconds: 150_000_000)

        let state = await client.currentState()
        XCTAssertEqual(state, .ready, "a successful ping must keep the connection")
        XCTAssertEqual(counter.count, countBefore, "no new transport for a live connection")
        let maybeTransport = await counter.firstTransport()
        let transport = try XCTUnwrap(maybeTransport)
        let pings = transport.capturedRequests.filter { $0.method == "ping" }.count
        XCTAssertEqual(pings, 1, "the path change runs one health check")
        await client.disconnect()
    }

    func testPathChangeWhileReadyReconnectsWhenPingFails() async throws {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: false)
        let path = FakeNetworkPathSource()
        let client = makeClient(pairing: pairing, counter: counter, path: path)

        await client.connect()
        let readyState = await client.currentState()
        XCTAssertEqual(readyState, .ready)
        let countBefore = counter.count

        let baseline = path.emit(status: .satisfied, interfaces: [.wifi])
        _ = await waitForPath(baseline, client: client)

        // The desktop is gone but the QUIC stream has not noticed.
        let maybeTransport = await counter.firstTransport()
        let transport = try XCTUnwrap(maybeTransport)
        transport.dropRequests(method: "ping")
        counter.failFutureConnects()

        let start = Date()
        let changed = path.emit(status: .satisfied, interfaces: [.wifi, .cellular])
        let reconnected = await waitUntil(timeout: 5) { counter.count > countBefore }
        let elapsed = Date().timeIntervalSince(start)
        _ = await waitForPath(changed, client: client)

        XCTAssertTrue(reconnected, "a dropped ping must reconnect immediately")
        XCTAssertGreaterThanOrEqual(
            elapsed,
            1.5,
            "the health check uses the short 2s ping timeout"
        )
        XCTAssertLessThan(elapsed, 4.5, "the health check must not use the 10s request timeout")
        let state = await client.currentState()
        if case .ready = state {
            XCTFail("a failed health check must leave the ready state")
        }
        await client.disconnect()
    }

    func testPathChangeWhileRetrySleepingSkipsBackoff() async throws {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: false)
        counter.failFutureConnects()
        let path = FakeNetworkPathSource()
        let client = makeClient(pairing: pairing, counter: counter, path: path)

        await client.connect()
        let scheduled = await waitUntil(timeout: 2) {
            await client.currentState() == .reconnecting(attempt: 1)
        }
        XCTAssertTrue(scheduled)

        let baseline = path.emit(status: .satisfied, interfaces: [.wifi])
        _ = await waitForPath(baseline, client: client)

        let countBefore = counter.count
        let start = Date()
        let changed = path.emit(status: .satisfied, interfaces: [.wifi, .wiredEthernet])
        let retried = await waitUntil(timeout: 1) { counter.count > countBefore }
        let elapsed = Date().timeIntervalSince(start)
        _ = await waitForPath(changed, client: client)

        XCTAssertTrue(retried, "a changed path must wake the sleeping retry")
        XCTAssertLessThan(elapsed, 0.45, "the path change must skip the backoff delay")
        await client.disconnect()
    }

    func testDuplicatePathEventsDoNotDuplicateAttempts() async throws {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: false)
        let path = FakeNetworkPathSource()
        let client = makeClient(pairing: pairing, counter: counter, path: path)

        await client.connect()
        let readyState = await client.currentState()
        XCTAssertEqual(readyState, .ready)
        let countBefore = counter.count

        let baseline = path.emit(status: .satisfied, interfaces: [.wifi])
        _ = await waitForPath(baseline, client: client)

        // Same signature twice: Wi-Fi plus cellular, neither expensive.
        _ = path.emit(status: .satisfied, interfaces: [.wifi, .cellular])
        let duplicate = path.emit(status: .satisfied, interfaces: [.cellular, .wifi])
        _ = await waitForPath(duplicate, client: client)
        try await Task.sleep(nanoseconds: 200_000_000)

        XCTAssertEqual(
            counter.count,
            countBefore,
            "duplicate path events must not open a second transport"
        )
        let maybeTransport = await counter.firstTransport()
        let transport = try XCTUnwrap(maybeTransport)
        let pings = transport.capturedRequests.filter { $0.method == "ping" }.count
        XCTAssertEqual(
            pings,
            1,
            "a coalesced duplicate must not run a second health check"
        )
        let state = await client.currentState()
        XCTAssertEqual(state, .ready)
        await client.disconnect()
    }

    // MARK: - Monitor lifecycle

    func testClientStartsPathMonitorAndStopsOnDeinit() async throws {
        let pairing = makePairing()
        let counter = TransportCounter(pairing: pairing, gated: false)
        let path = FakeNetworkPathSource()
        var client: JijmClient? = makeClient(pairing: pairing, counter: counter, path: path)

        XCTAssertTrue(path.isStarted, "monitoring starts with the client")
        XCTAssertNotNil(client)

        client = nil
        let stopped = await waitUntil(timeout: 1) { path.isStopped }
        XCTAssertTrue(stopped, "deinit stops the path monitor")
    }

    // MARK: - Transport failure classification

    func testDeadPathPosixErrorsAreDefinitiveFailures() {
        for code: POSIXErrorCode in [.ENETDOWN, .ENETUNREACH, .EHOSTUNREACH] {
            XCTAssertEqual(
                QUICTransport.definitiveFailure(for: .posix(code), pinMismatch: nil),
                .connectionUnavailable,
                "\(code) means the current path cannot carry the connection"
            )
        }

        XCTAssertEqual(
            QUICTransport.definitiveFailure(for: .posix(.ECONNREFUSED), pinMismatch: nil),
            .connectionRefused,
            "a refused connection stays fail-fast"
        )
        XCTAssertNil(
            QUICTransport.definitiveFailure(for: .posix(.ETIMEDOUT), pinMismatch: nil),
            "other waiting errors keep the 5s timeout"
        )

        let mismatch = QUICTransport.definitiveFailure(
            for: .posix(.ENETDOWN),
            pinMismatch: (expected: "aa", actual: "bb")
        )
        XCTAssertEqual(
            mismatch,
            .pinMismatch(expected: "aa", actual: "bb"),
            "a recorded pin mismatch wins over the network error"
        )
    }
}
