import Foundation

/// The small slice of `URLSessionWebSocketTask` that RelayTransport needs.
/// Tests script sends, receives and pongs through this protocol; production
/// uses the system task below.
protocol RelayWebSocketTask: AnyObject, Sendable {
    func resume()
    func cancel(with closeCode: URLSessionWebSocketTask.CloseCode, reason: Data?)
    func send(_ message: URLSessionWebSocketTask.Message) async throws
    func receive() async throws -> URLSessionWebSocketTask.Message
    func sendPing(pongReceiveHandler: @escaping @Sendable (Error?) -> Void)
}

final class URLSessionRelayWebSocketTask: RelayWebSocketTask, @unchecked Sendable {
    private let task: URLSessionWebSocketTask

    init(task: URLSessionWebSocketTask) {
        self.task = task
    }

    func resume() {
        task.resume()
    }

    func cancel(with closeCode: URLSessionWebSocketTask.CloseCode, reason: Data?) {
        task.cancel(with: closeCode, reason: reason)
    }

    func send(_ message: URLSessionWebSocketTask.Message) async throws {
        try await task.send(message)
    }

    func receive() async throws -> URLSessionWebSocketTask.Message {
        try await task.receive()
    }

    func sendPing(pongReceiveHandler: @escaping @Sendable (Error?) -> Void) {
        task.sendPing(pongReceiveHandler: pongReceiveHandler)
    }
}

/// One WebSocket connection to a Cloudflare relay's device endpoint. Frames
/// stay encrypted by `JijmFrameCodec`; this transport only moves bytes, like
/// `QUICTransport`. TLS uses the system trust chain — no certificate pin, the
/// pairing fingerprint only applies to direct QUIC candidates.
final class RelayTransport: @unchecked Sendable {
    static let maxMessageSize = 64 * 1024
    static let defaultPingInterval: TimeInterval = 25
    static let pingTimeout: TimeInterval = 5

    let chunks: AsyncThrowingStream<Data, Error>

    private let continuation: AsyncThrowingStream<Data, Error>.Continuation
    private let task: any RelayWebSocketTask
    private let fixedPingInterval: TimeInterval?
    private let pingIntervalProvider: (@Sendable () -> TimeInterval)?
    private let lock = NSLock()
    private var expensivePath = false
    private var closed = false
    private var started = false
    private var pingTask: Task<Void, Never>?
    private var receiveTask: Task<Void, Never>?

    init(
        relay: String,
        room: String,
        pingInterval: TimeInterval? = nil,
        pingIntervalProvider: (@Sendable () -> TimeInterval)? = nil,
        makeTask: @escaping @Sendable (URL) -> any RelayWebSocketTask = { url in
            URLSessionRelayWebSocketTask(task: URLSession.shared.webSocketTask(with: url))
        }
    ) throws {
        guard let url = Self.makeURL(relay: relay, room: room) else {
            throw QUICTransport.TransportError.connectionFailed("无效的中继地址")
        }
        let (stream, streamContinuation) = AsyncThrowingStream<Data, Error>.makeStream(
            of: Data.self
        )
        self.chunks = stream
        self.continuation = streamContinuation
        self.task = makeTask(url)
        self.fixedPingInterval = pingInterval
        self.pingIntervalProvider = pingIntervalProvider
    }

    func setExpensivePath(_ expensive: Bool) {
        lock.lock()
        expensivePath = expensive
        lock.unlock()
    }

    private func currentPingInterval() -> TimeInterval {
        if let pingIntervalProvider {
            return pingIntervalProvider()
        }
        if let fixedPingInterval {
            return fixedPingInterval
        }
        lock.lock()
        let expensive = expensivePath
        lock.unlock()
        return PowerMonitor.shared.snapshotTier.relayPingInterval(isExpensivePath: expensive)
    }

    /// `wss://<relay>/v1/device?room=<room>`, preserving any base path the
    /// user deployed the Worker under.
    static func makeURL(relay: String, room: String) -> URL? {
        guard JijmPairing.isValidRoom(room),
              let canonical = JijmPairing.canonicalRelay(relay),
              var components = URLComponents(string: canonical) else {
            return nil
        }
        components.percentEncodedPath += "/v1/device"
        components.queryItems = [URLQueryItem(name: "room", value: room)]
        return components.url
    }

    /// Resumes the task and resolves the WebSocket upgrade with a ping: the
    /// pong only arrives after the TLS and HTTP upgrade handshakes completed.
    func connect(timeout: TimeInterval = 5) async throws {
        guard beginConnect() else {
            throw QUICTransport.TransportError.closed
        }
        task.resume()
        do {
            try await Self.waitForHandshake(task: task, timeout: timeout)
        } catch {
            shutdownIfOpen(error: error)
            throw error
        }
        guard !isClosed else {
            throw QUICTransport.TransportError.closed
        }
        startReceiving()
        startKeepalive()
    }

    func sendLine(_ json: Data) async throws {
        var line = json
        line.append(0x0A)
        try await send(line)
    }

    /// Frames never exceed one WebSocket message; larger payloads are split
    /// into ordered ≤64 KiB binary messages.
    func sendFrame(_ frame: Data) async throws {
        var offset = frame.startIndex
        while offset < frame.endIndex {
            let count = min(Self.maxMessageSize, frame.distance(from: offset, to: frame.endIndex))
            let end = frame.index(offset, offsetBy: count)
            try await send(Data(frame[offset..<end]))
            offset = end
        }
    }

    func close() {
        shutdownIfOpen(error: nil)
    }

    // MARK: - Receive

    private func startReceiving() {
        receiveTask = Task { [weak self] in
            guard let self else { return }
            while true {
                let message: URLSessionWebSocketTask.Message
                do {
                    message = try await self.task.receive()
                } catch {
                    self.shutdownIfOpen(error: Self.map(error))
                    return
                }
                switch message {
                case .data(let data):
                    _ = self.continuation.yield(data)
                case .string(let text):
                    _ = self.continuation.yield(Data(text.utf8))
                @unknown default:
                    break
                }
            }
        }
    }

    // MARK: - Keepalive

    private func startKeepalive() {
        guard currentPingInterval() > 0 else { return }
        pingTask = Task { [weak self] in
            var consecutiveFailures = 0
            while !Task.isCancelled {
                guard let self, !self.isClosed else { return }
                let intervalSeconds = self.currentPingInterval()
                guard intervalSeconds > 0 else { return }
                let interval = UInt64(intervalSeconds * 1_000_000_000)
                do {
                    try await Task.sleep(nanoseconds: interval)
                } catch {
                    return
                }
                guard !self.isClosed else { return }
                EnergyMonitor.shared.recordNetworkPing()
                do {
                    try await self.sendPing()
                    consecutiveFailures = 0
                } catch {
                    consecutiveFailures += 1
                    if consecutiveFailures >= 2 {
                        self.shutdownIfOpen(error: Self.map(error))
                        return
                    }
                }
            }
        }
    }

    private func sendPing() async throws {
        let gate = RelayGate()
        let timeoutTask = Task {
            do {
                try await Task.sleep(
                    nanoseconds: UInt64(Self.pingTimeout * 1_000_000_000)
                )
            } catch {
                return
            }
            gate.finish(.failure(QUICTransport.TransportError.connectionFailed("ping timeout")))
        }
        gate.setTimeoutTask(timeoutTask)
        try await withCheckedThrowingContinuation { (continuation: CheckedContinuation<Void, Error>) in
            gate.install(continuation)
            task.sendPing { error in
                if let error {
                    gate.finish(.failure(Self.map(error)))
                } else {
                    gate.finish(.success(()))
                }
            }
        }
    }

    // MARK: - Send

    private func send(_ data: Data) async throws {
        guard !isClosed else {
            throw QUICTransport.TransportError.closed
        }
        do {
            try await task.send(.data(data))
        } catch {
            throw Self.map(error)
        }
    }

    // MARK: - Shutdown

    private var isClosed: Bool {
        lock.lock()
        defer { lock.unlock() }
        return closed
    }

    private func beginConnect() -> Bool {
        lock.lock()
        defer { lock.unlock() }
        guard !closed, !started else { return false }
        started = true
        return true
    }

    private func shutdownIfOpen(error: Error?) {
        lock.lock()
        let alreadyClosed = closed
        closed = true
        lock.unlock()
        guard !alreadyClosed else { return }
        commonShutdown(error: error)
    }

    private func commonShutdown(error: Error?) {
        pingTask?.cancel()
        pingTask = nil
        receiveTask?.cancel()
        receiveTask = nil
        task.cancel(with: .goingAway, reason: nil)
        if let error {
            continuation.finish(throwing: error)
        } else {
            continuation.finish()
        }
    }

    // MARK: - Errors

    static func map(_ error: Error) -> QUICTransport.TransportError {
        if let transportError = error as? QUICTransport.TransportError {
            return transportError
        }
        guard let urlError = error as? URLError else {
            return .connectionFailed("\(error)")
        }
        switch urlError.code {
        case .notConnectedToInternet, .networkConnectionLost, .dataNotAllowed,
             .internationalRoamingOff, .callIsActive:
            return .connectionUnavailable
        case .cancelled:
            return .closed
        case .timedOut:
            return .connectTimeout
        default:
            return .connectionFailed(urlError.localizedDescription)
        }
    }

    private static func waitForHandshake(
        task: any RelayWebSocketTask,
        timeout: TimeInterval
    ) async throws {
        let gate = RelayGate()
        let timeoutTask = Task {
            do {
                try await Task.sleep(nanoseconds: UInt64(timeout * 1_000_000_000))
            } catch {
                return
            }
            gate.finish(.failure(QUICTransport.TransportError.connectTimeout))
        }
        gate.setTimeoutTask(timeoutTask)
        try await withTaskCancellationHandler {
            try await withCheckedThrowingContinuation { (continuation: CheckedContinuation<Void, Error>) in
                gate.install(continuation)
                task.sendPing { error in
                    if let error {
                        gate.finish(.failure(Self.map(error)))
                    } else {
                        gate.finish(.success(()))
                    }
                }
            }
        } onCancel: {
            gate.finish(.failure(QUICTransport.TransportError.closed))
        }
    }
}

extension RelayTransport: JijmTransport {}

/// One-shot continuation with an optional timeout task. Whichever side
/// finishes first wins; the other is ignored.
private final class RelayGate: @unchecked Sendable {
    private let lock = NSLock()
    private var continuation: CheckedContinuation<Void, Error>?
    private var timeoutTask: Task<Void, Never>?
    private var result: Result<Void, Error>?

    func setTimeoutTask(_ task: Task<Void, Never>) {
        lock.lock()
        timeoutTask = task
        lock.unlock()
    }

    func install(_ continuation: CheckedContinuation<Void, Error>) {
        lock.lock()
        if let result {
            lock.unlock()
            continuation.resume(with: result)
            return
        }
        self.continuation = continuation
        lock.unlock()
    }

    func finish(_ result: Result<Void, Error>) {
        lock.lock()
        guard self.result == nil else {
            lock.unlock()
            return
        }
        self.result = result
        let continuation = self.continuation
        self.continuation = nil
        let timeoutTask = self.timeoutTask
        self.timeoutTask = nil
        lock.unlock()
        timeoutTask?.cancel()
        continuation?.resume(with: result)
    }
}
