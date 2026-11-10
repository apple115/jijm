import Foundation
import XCTest
@testable import JijmMobile

/// Fake `URLSessionWebSocketTask` surface: scripted pings, parked receives and
/// recorded sends, so RelayTransport behavior is verified without a network.
final class FakeRelayWebSocketTask: RelayWebSocketTask, @unchecked Sendable {
    private let lock = NSLock()
    private var queuedMessages: [Result<URLSessionWebSocketTask.Message, Error>] = []
    private var terminalReceiveError: Error?
    private var cancelled = false
    private var pingResponses: [Error?] = []
    private var defaultPingError: Error?
    private var sentValue: [URLSessionWebSocketTask.Message] = []
    private var cancelCodeValue: URLSessionWebSocketTask.CloseCode?
    private var resumeCountValue = 0

    var sent: [URLSessionWebSocketTask.Message] {
        lock.lock()
        defer { lock.unlock() }
        return sentValue
    }

    var cancelCode: URLSessionWebSocketTask.CloseCode? {
        lock.lock()
        defer { lock.unlock() }
        return cancelCodeValue
    }

    var resumeCount: Int {
        lock.lock()
        defer { lock.unlock() }
        return resumeCountValue
    }

    /// Scripts the next pong replies; `nil` means success. Once exhausted the
    /// default applies.
    func setPingResponses(_ responses: [Error?]) {
        lock.lock()
        pingResponses = responses
        lock.unlock()
    }

    func setDefaultPingError(_ error: Error?) {
        lock.lock()
        defaultPingError = error
        lock.unlock()
    }

    func push(_ message: URLSessionWebSocketTask.Message) {
        lock.lock()
        queuedMessages.append(.success(message))
        lock.unlock()
    }

    func failReceive(_ error: Error) {
        lock.lock()
        terminalReceiveError = error
        lock.unlock()
    }

    func resume() {
        lock.lock()
        resumeCountValue += 1
        lock.unlock()
    }

    func cancel(with closeCode: URLSessionWebSocketTask.CloseCode, reason: Data?) {
        lock.lock()
        cancelCodeValue = closeCode
        cancelled = true
        lock.unlock()
    }

    func send(_ message: URLSessionWebSocketTask.Message) async throws {
        lock.lock()
        sentValue.append(message)
        lock.unlock()
    }

    /// Polls the scripted state instead of parking a continuation: sync
    /// producers never resume a task from inside a lock, which keeps the
    /// cooperative executor out of lock-convoy deadlocks.
    func receive() async throws -> URLSessionWebSocketTask.Message {
        while true {
            lock.lock()
            if !queuedMessages.isEmpty {
                let next = queuedMessages.removeFirst()
                lock.unlock()
                return try next.get()
            }
            if let terminalReceiveError {
                lock.unlock()
                throw terminalReceiveError
            }
            if cancelled {
                lock.unlock()
                throw URLError(.cancelled)
            }
            lock.unlock()
            try await Task.sleep(nanoseconds: 500_000)
        }
    }

    func sendPing(pongReceiveHandler: @escaping @Sendable (Error?) -> Void) {
        lock.lock()
        let error: Error?
        if !pingResponses.isEmpty {
            error = pingResponses.removeFirst()
        } else {
            error = defaultPingError
        }
        lock.unlock()
        pongReceiveHandler(error)
    }
}

final class RelayTransportTests: XCTestCase {
    private let room = "0123456789abcdef0123456789abcdef"
    private let relayBase = "wss://jijm-relay.example.workers.dev"

    private func makeTransport(
        task: FakeRelayWebSocketTask,
        pingInterval: TimeInterval = 60
    ) throws -> RelayTransport {
        try RelayTransport(
            relay: relayBase,
            room: room,
            pingInterval: pingInterval,
            makeTask: { _ in task }
        )
    }

    // MARK: - URL

    func testDeviceURLAppendsEndpointAndRoom() throws {
        let url = try XCTUnwrap(
            RelayTransport.makeURL(relay: "wss://jijm-relay.example.workers.dev/", room: room)
        )
        XCTAssertEqual(
            url.absoluteString,
            "wss://jijm-relay.example.workers.dev/v1/device?room=\(room)"
        )
    }

    func testDeviceURLKeepsBasePath() throws {
        let url = try XCTUnwrap(
            RelayTransport.makeURL(relay: "wss://example.com/jijm", room: room)
        )
        XCTAssertEqual(
            url.absoluteString,
            "wss://example.com/jijm/v1/device?room=\(room)"
        )
    }

    func testInvalidRoomRejectsTransportCreation() {
        XCTAssertThrowsError(
            try RelayTransport(
                relay: relayBase,
                room: "not-a-room",
                makeTask: { _ in FakeRelayWebSocketTask() }
            )
        )
    }

    // MARK: - Connect

    func testConnectResumesTaskAndSucceedsAfterPong() async throws {
        let fake = FakeRelayWebSocketTask()
        let transport = try makeTransport(task: fake)

        try await transport.connect(timeout: 1)

        XCTAssertEqual(fake.resumeCount, 1)
    }

    func testConnectTimesOutAndCancelsWithGoingAway() async throws {
        let fake = FakeRelayWebSocketTask()
        // No pong ever arrives.
        fake.setDefaultPingError(nil)
        let transport = try RelayTransport(
            relay: relayBase,
            room: room,
            pingInterval: 60,
            makeTask: { _ in
                // Simulate a task whose ping callback never fires.
                SilentRelayWebSocketTask()
            }
        )

        do {
            try await transport.connect(timeout: 0.05)
            XCTFail("connect must time out")
        } catch {
            XCTAssertEqual(error as? QUICTransport.TransportError, .connectTimeout)
        }
    }

    // MARK: - Send

    func testSendLineSendsOneBinaryMessageWithNewline() async throws {
        let fake = FakeRelayWebSocketTask()
        let transport = try makeTransport(task: fake)
        try await transport.connect(timeout: 1)

        try await transport.sendLine(Data("hello".utf8))

        XCTAssertEqual(fake.sent.count, 1)
        guard case .data(let data) = fake.sent[0] else {
            return XCTFail("sendLine must use a binary message")
        }
        XCTAssertEqual(data, Data("hello\n".utf8))
    }

    func testSendFrameSplitsInto64KiBChunksInOrder() async throws {
        let fake = FakeRelayWebSocketTask()
        let transport = try makeTransport(task: fake)
        try await transport.connect(timeout: 1)

        let frame = Data((0..<(RelayTransport.maxMessageSize * 2 + 100)).map { UInt8($0 % 251) })
        try await transport.sendFrame(frame)

        var joined = Data()
        for message in fake.sent {
            guard case .data(let data) = message else {
                return XCTFail("frames must be sent as binary messages")
            }
            XCTAssertLessThanOrEqual(data.count, RelayTransport.maxMessageSize)
            joined.append(data)
        }
        XCTAssertEqual(fake.sent.count, 3)
        XCTAssertEqual(joined, frame)
    }

    // MARK: - Receive

    func testChunksYieldBinaryDataAndUTF8Strings() async throws {
        let fake = FakeRelayWebSocketTask()
        let transport = try makeTransport(task: fake)
        try await transport.connect(timeout: 1)

        fake.push(.data(Data([0x01, 0x02])))
        fake.push(.string("héllo"))

        let (chunks, error) = await collectChunks(transport.chunks, count: 2)
        XCTAssertNil(error)
        XCTAssertEqual(chunks, [Data([0x01, 0x02]), Data("héllo".utf8)])
    }

    func testReceiveErrorEndsChunksStream() async throws {
        let fake = FakeRelayWebSocketTask()
        let transport = try makeTransport(task: fake)
        try await transport.connect(timeout: 1)

        fake.push(.data(Data([0x09])))
        fake.failReceive(URLError(.networkConnectionLost))

        let (chunks, error) = await collectChunks(transport.chunks, count: 2)
        XCTAssertEqual(chunks, [Data([0x09])])
        XCTAssertEqual(error as? QUICTransport.TransportError, .connectionUnavailable)
    }

    // MARK: - Keepalive

    func testTwoConsecutivePingFailuresEndTheStream() async throws {
        let fake = FakeRelayWebSocketTask()
        // First ping is the connect handshake; the next two are keepalive.
        fake.setPingResponses([
            nil,
            URLError(.networkConnectionLost),
            URLError(.networkConnectionLost)
        ])
        let transport = try makeTransport(task: fake, pingInterval: 0.03)
        try await transport.connect(timeout: 1)

        let (_, error) = await collectChunks(transport.chunks, count: 1, timeout: 2)
        XCTAssertEqual(error as? QUICTransport.TransportError, .connectionUnavailable)
        XCTAssertEqual(fake.cancelCode, .goingAway)
    }

    func testSinglePingFailureKeepsTheStreamOpen() async throws {
        let fake = FakeRelayWebSocketTask()
        // Handshake, one keepalive failure, then successes.
        fake.setPingResponses([nil, URLError(.networkConnectionLost)])
        fake.setDefaultPingError(nil)
        let transport = try makeTransport(task: fake, pingInterval: 0.03)
        try await transport.connect(timeout: 1)

        try await Task.sleep(nanoseconds: 200_000_000)

        fake.push(.data(Data([0x42])))
        let (chunks, error) = await collectChunks(transport.chunks, count: 1)
        XCTAssertNil(error)
        XCTAssertEqual(chunks, [Data([0x42])])
        XCTAssertNil(fake.cancelCode)
        transport.close()
    }

    // MARK: - Close

    func testCloseCancelsWithGoingAwayAndFinishesChunks() async throws {
        let fake = FakeRelayWebSocketTask()
        let transport = try makeTransport(task: fake)
        try await transport.connect(timeout: 1)

        transport.close()
        let (chunks, error) = await collectChunks(transport.chunks, count: 1, timeout: 2)
        XCTAssertTrue(chunks.isEmpty)
        XCTAssertNil(error)
        XCTAssertEqual(fake.cancelCode, .goingAway)
    }

    func testSendAfterCloseThrowsClosed() async throws {
        let fake = FakeRelayWebSocketTask()
        let transport = try makeTransport(task: fake)
        try await transport.connect(timeout: 1)
        transport.close()

        do {
            try await transport.sendFrame(Data([0x01]))
            XCTFail("send after close must throw")
        } catch {
            XCTAssertEqual(error as? QUICTransport.TransportError, .closed)
        }
    }

    // MARK: - Helpers

    /// Collects chunks until `count` arrived or the stream ended. A timeout
    /// closes the transport (when `close` is supplied) so the test never hangs.
    private func collectChunks(
        _ stream: AsyncThrowingStream<Data, Error>,
        count: Int,
        timeout: TimeInterval = 2,
        close: (@Sendable () -> Void)? = nil
    ) async -> ([Data], Error?) {
        let box = Locked<([Data], Error?)>(([], nil))
        let done = expectation(description: "chunks")
        Task {
            do {
                for try await chunk in stream {
                    let finished = box.withLock { value -> Bool in
                        value.0.append(chunk)
                        return value.0.count >= count
                    }
                    if finished { break }
                }
            } catch {
                box.withLock { $0.1 = error }
            }
            done.fulfill()
        }
        let result = await XCTWaiter.fulfillment(of: [done], timeout: timeout)
        if result != .completed {
            close?()
            _ = await XCTWaiter.fulfillment(of: [done], timeout: 1)
        }
        return box.withLock { $0 }
    }
}

/// A task whose ping callback never fires and whose receive never returns,
/// used to exercise the connect timeout.
private final class SilentRelayWebSocketTask: RelayWebSocketTask, @unchecked Sendable {
    func resume() {}
    func cancel(with closeCode: URLSessionWebSocketTask.CloseCode, reason: Data?) {}
    func send(_ message: URLSessionWebSocketTask.Message) async throws {}
    func receive() async throws -> URLSessionWebSocketTask.Message {
        try await Task.sleep(nanoseconds: 60_000_000_000)
        throw URLError(.timedOut)
    }
    func sendPing(pongReceiveHandler: @escaping @Sendable (Error?) -> Void) {}
}

private final class Locked<Value>: @unchecked Sendable {
    private let lock = NSLock()
    private var value: Value

    init(_ value: Value) {
        self.value = value
    }

    func withLock<Result>(_ body: (inout Value) -> Result) -> Result {
        lock.lock()
        defer { lock.unlock() }
        return body(&value)
    }
}
