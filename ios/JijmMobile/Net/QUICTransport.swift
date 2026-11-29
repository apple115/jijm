import CryptoKit
import Foundation
import Network
import Security

/// Transport surface used by `JijmClient`. Tests inject a fake transport so
/// connection lifecycle behavior is verified without a network.
protocol JijmTransport: AnyObject, Sendable {
    var chunks: AsyncThrowingStream<Data, Error> { get }
    func connect(timeout: TimeInterval) async throws
    func sendLine(_ json: Data) async throws
    func sendFrame(_ frame: Data) async throws
    func close()
}

/// One `NWConnection` over `NWProtocolQUIC` is one bidirectional stream
/// (spec §9.1, proven by `wt/quic-spike`). The transport delivers raw byte
/// chunks; `JijmByteReader` turns them into handshake lines and encrypted
/// frames.
final class QUICTransport: @unchecked Sendable {
    enum TransportError: Error, Equatable {
        case invalidPort
        case connectTimeout
        case connectionRefused
        /// The local network path is gone (ENETDOWN, ENETUNREACH,
        /// EHOSTUNREACH); retrying on the same path cannot succeed.
        case connectionUnavailable
        case pinMismatch(expected: String, actual: String)
        case certificateMissing
        case connectionFailed(String)
        case closed
        case frameMalformed
        case frameTooLarge
    }

    let chunks: AsyncThrowingStream<Data, Error>

    private let chunkContinuation: AsyncThrowingStream<Data, Error>.Continuation
    private let connection: NWConnection
    private let queue = DispatchQueue(label: "dev.jijm.mobile.quic.transport")
    private let pin = PinRecorder()
    private let lock = NSLock()
    private var receiving = false

    init(host: String, port: UInt16, certFingerprint: String) throws {
        guard let endpointPort = NWEndpoint.Port(rawValue: port) else {
            throw TransportError.invalidPort
        }
        ConnectionLog.shared.debug("QUIC transport create host=\(host) port=\(Int(port))")

        let (stream, continuation) = AsyncThrowingStream<Data, Error>.makeStream(of: Data.self)
        chunks = stream
        chunkContinuation = continuation

        // Transport parameters accepted by quic-go in the spike:
        // ALPN jijm/1, 120s idle timeout, up to 8 bidirectional streams.
        let quic = NWProtocolQUIC.Options(alpn: [JijmProtocol.alpn])
        quic.idleTimeout = 120_000
        quic.initialMaxStreamsBidirectional = 8

        let expected = certFingerprint.lowercased()
        let recorder = pin
        let verifyQueue = DispatchQueue(label: "dev.jijm.mobile.quic.verify")
        sec_protocol_options_set_verify_block(quic.securityProtocolOptions, { _, trust, complete in
            let secTrust: SecTrust = sec_trust_copy_ref(trust).takeRetainedValue()
            guard let chain = SecTrustCopyCertificateChain(secTrust) as? [SecCertificate],
                  let leaf = chain.first else {
                recorder.recordMissingCertificate()
                complete(false)
                return
            }
            let der = SecCertificateCopyData(leaf) as Data
            let actual = SHA256.hash(data: der)
                .map { String(format: "%02x", $0) }
                .joined()
            recorder.record(peerFingerprint: actual, expected: expected)
            complete(actual == expected)
        }, verifyQueue)

        let parameters = NWParameters(quic: quic)
        connection = NWConnection(
            host: NWEndpoint.Host(host),
            port: endpointPort,
            using: parameters
        )
    }

    /// Waits for the QUIC + TLS handshake. Per the spike, a certificate pin
    /// mismatch surfaces as `.waiting` (error -9808) and never reaches
    /// `.failed`, so the timeout is the failure boundary.
    func connect(timeout: TimeInterval = 5) async throws {
        try await connectSocket(timeout: timeout)
        startReceiving()
    }

    func connectSocket(timeout: TimeInterval) async throws {
        try await withCheckedThrowingContinuation { (continuation: CheckedContinuation<Void, Error>) in
            let gate = ContinuationGate(continuation)
            connection.stateUpdateHandler = { [weak self] state in
                switch state {
                case .ready:
                    ConnectionLog.shared.debug("QUIC state ready")
                    self?.pin.markReady()
                    gate.finish(.success(()))
                case .failed(let error):
                    ConnectionLog.shared.error("QUIC state failed error=\(String(describing: error))")
                    let failure = TransportError.connectionFailed("\(error)")
                    gate.finish(.failure(failure))
                    self?.finishStream(throwing: failure)
                case .cancelled:
                    ConnectionLog.shared.debug("QUIC state cancelled")
                    gate.finish(.failure(TransportError.closed))
                    self?.finishStream(throwing: nil)
                case .setup:
                    ConnectionLog.shared.debug("QUIC state setup")
                case .preparing:
                    ConnectionLog.shared.debug("QUIC state preparing")
                case .waiting(let error):
                    // `.waiting` is often transient (local network
                    // permission), but a refused connection or a recorded
                    // pin mismatch will never resolve; do not spend the
                    // whole timeout on them. After `.ready`, a definitive
                    // path failure (ENETDOWN/ENETUNREACH/EHOSTUNREACH/ECONNREFUSED)
                    // also means this connection cannot recover.
                    if let failure = self?.definitiveFailure(for: error) {
                        ConnectionLog.shared.error("QUIC state waiting definitive error=\(String(describing: error)) failure=\(String(describing: failure))")
                        gate.finish(.failure(failure))
                        self?.finishStream(throwing: failure)
                        self?.connection.cancel()
                    } else {
                        ConnectionLog.shared.debug("QUIC state waiting error=\(String(describing: error))")
                    }
                @unknown default:
                    break
                }
            }
            connection.start(queue: queue)

            queue.asyncAfter(deadline: .now() + timeout) { [weak self] in
                guard let self, !self.pin.isReady, !gate.isFinished else { return }
                self.connection.cancel()
                if let mismatch = self.pin.mismatch {
                    ConnectionLog.shared.error("QUIC connect timeout: pin mismatch expected=\(mismatch.expected) actual=\(mismatch.actual)")
                    gate.finish(.failure(TransportError.pinMismatch(
                        expected: mismatch.expected,
                        actual: mismatch.actual
                    )))
                } else if self.pin.sawMissingCertificate {
                    ConnectionLog.shared.error("QUIC connect timeout: peer certificate missing")
                    gate.finish(.failure(TransportError.certificateMissing))
                } else {
                    ConnectionLog.shared.error("QUIC connect timeout after \(timeout)s")
                    gate.finish(.failure(TransportError.connectTimeout))
                }
            }
        }
    }

    func receiveBytes() async throws -> Data? {
        try await connection.receiveBytes()
    }

    func send(_ data: Data) async throws {
        try await withCheckedThrowingContinuation { (continuation: CheckedContinuation<Void, Error>) in
            connection.send(content: data, completion: .contentProcessed { error in
                if let error {
                    continuation.resume(throwing: TransportError.connectionFailed("\(error)"))
                } else {
                    continuation.resume()
                }
            })
        }
    }

    func sendLine(_ json: Data) async throws {
        var line = json
        line.append(0x0A)
        try await send(line)
    }

    /// Sends a frame produced by `JijmFrameCodec` (already length-prefixed).
    func sendFrame(_ frame: Data) async throws {
        try await send(frame)
    }

    /// A `.waiting` state that cannot recover. A recorded pin mismatch is
    /// definitive even when the reported error is transient-looking; so is
    /// POSIX ECONNREFUSED (61), where the host is up but nothing listens, and
    /// the unreachable-network codes, where the current path is dead.
    /// Everything else keeps the 5s timeout.
    private func definitiveFailure(for error: NWError) -> TransportError? {
        Self.definitiveFailure(for: error, pinMismatch: pin.mismatch)
    }

    /// Pure mapping split out for the transport tests.
    static func definitiveFailure(
        for error: NWError,
        pinMismatch: (expected: String, actual: String)?
    ) -> TransportError? {
        if let mismatch = pinMismatch {
            return .pinMismatch(expected: mismatch.expected, actual: mismatch.actual)
        }
        guard case .posix(let code) = error else { return nil }
        switch code {
        case .ECONNREFUSED:
            return .connectionRefused
        case .ENETDOWN, .ENETUNREACH, .EHOSTUNREACH:
            return .connectionUnavailable
        default:
            return nil
        }
    }

    func close() {
        ConnectionLog.shared.debug("QUIC transport close")
        connection.cancel()
        finishStream(throwing: nil)
    }

    private func finishStream(throwing error: Error?) {
        if let error {
            chunkContinuation.finish(throwing: error)
        } else {
            chunkContinuation.finish()
        }
    }

    private func startReceiving() {
        lock.lock()
        let alreadyReceiving = receiving
        receiving = true
        lock.unlock()
        guard !alreadyReceiving else { return }
        receiveNext()
    }

    private func receiveNext() {
        connection.receive(minimumIncompleteLength: 1, maximumLength: 1 << 20) { [weak self] data, _, isComplete, error in
            guard let self else { return }
            if let data, !data.isEmpty {
                self.chunkContinuation.yield(data)
            }
            if let error {
                ConnectionLog.shared.error("QUIC receive failed error=\(String(describing: error))")
                self.chunkContinuation.finish(throwing: TransportError.connectionFailed("\(error)"))
                return
            }
            if isComplete {
                ConnectionLog.shared.debug("QUIC receive complete: peer closed the stream")
                self.chunkContinuation.finish()
                return
            }
            self.receiveNext()
        }
    }
}

extension QUICTransport: JijmTransport {}

extension NWConnection {
    func receiveBytes() async throws -> Data? {
        try await withCheckedThrowingContinuation { continuation in
            receive(minimumIncompleteLength: 1, maximumLength: 64 * 1024) { data, _, _, error in
                if let error {
                    continuation.resume(throwing: error)
                } else {
                    continuation.resume(returning: data)
                }
            }
        }
    }

    func sendBytes(_ data: Data) async throws {
        try await withCheckedThrowingContinuation { (continuation: CheckedContinuation<Void, Error>) in
            send(content: data, completion: .contentProcessed { error in
                if let error {
                    continuation.resume(throwing: error)
                } else {
                    continuation.resume()
                }
            })
        }
    }
}

// MARK: - Pinning state

/// Written from the TLS verify queue and read from the transport queue.
private final class PinRecorder: @unchecked Sendable {
    private let lock = NSLock()
    private var peer: String?
    private var mismatchValue: (expected: String, actual: String)?
    private var missingCertificateValue = false
    private var readyValue = false

    func record(peerFingerprint: String, expected: String) {
        lock.lock()
        defer { lock.unlock() }
        peer = peerFingerprint
        if peerFingerprint != expected {
            mismatchValue = (expected: expected, actual: peerFingerprint)
        }
    }

    func recordMissingCertificate() {
        lock.lock()
        defer { lock.unlock() }
        missingCertificateValue = true
    }

    func markReady() {
        lock.lock()
        defer { lock.unlock() }
        readyValue = true
    }

    var mismatch: (expected: String, actual: String)? {
        lock.lock()
        defer { lock.unlock() }
        return mismatchValue
    }

    var sawMissingCertificate: Bool {
        lock.lock()
        defer { lock.unlock() }
        return missingCertificateValue
    }

    var isReady: Bool {
        lock.lock()
        defer { lock.unlock() }
        return readyValue
    }
}

private final class ContinuationGate: @unchecked Sendable {
    private let lock = NSLock()
    private var continuation: CheckedContinuation<Void, Error>?

    init(_ continuation: CheckedContinuation<Void, Error>) {
        self.continuation = continuation
    }

    var isFinished: Bool {
        lock.lock()
        defer { lock.unlock() }
        return continuation == nil
    }

    func finish(_ result: Result<Void, Error>) {
        lock.lock()
        let continuation = self.continuation
        self.continuation = nil
        lock.unlock()
        continuation?.resume(with: result)
    }
}

// MARK: - Byte reader

/// Splits the transport's byte chunks into newline-delimited handshake lines
/// and length-prefixed encrypted frames. One consumer only (the client actor).
actor JijmByteReader {
    private var iterator: AsyncThrowingStream<Data, Error>.AsyncIterator
    private var buffer = Data()
    private var readingChunk = false

    init(chunks: AsyncThrowingStream<Data, Error>) {
        iterator = chunks.makeAsyncIterator()
    }

    func readLine(maxBytes: Int = JijmProtocol.maxHandshakeLine) async throws -> Data {
        while true {
            if let newline = buffer.firstIndex(of: 0x0A) {
                let line = buffer[buffer.startIndex..<newline]
                buffer.removeSubrange(buffer.startIndex...newline)
                guard line.count <= maxBytes else {
                    throw QUICTransport.TransportError.frameMalformed
                }
                return Data(line)
            }
            guard buffer.count <= maxBytes else {
                throw QUICTransport.TransportError.frameMalformed
            }
            guard try await nextChunk() else {
                throw QUICTransport.TransportError.closed
            }
        }
    }

    func readChunk() async throws -> Data? {
        if buffer.isEmpty {
            guard try await nextChunk() else { return nil }
        }
        defer { buffer = Data() }
        return buffer
    }

    func readFrame(maxBytes: Int = JijmFrameCodec.maxFrameSize) async throws -> Data {
        let header = try await readExactly(4)
        let size = header.littleEndianUInt32(at: 0)
        guard size <= UInt32(maxBytes) else {
            throw QUICTransport.TransportError.frameTooLarge
        }
        guard size >= UInt32(JijmFrameCodec.tagSize) else {
            throw QUICTransport.TransportError.frameMalformed
        }
        let body = try await readExactly(Int(size))
        var frame = header
        frame.append(body)
        return frame
    }

    private func readExactly(_ count: Int) async throws -> Data {
        while buffer.count < count {
            guard try await nextChunk() else {
                throw QUICTransport.TransportError.closed
            }
        }
        let result = Data(buffer.prefix(count))
        buffer.removeFirst(count)
        return result
    }

    private func nextChunk() async throws -> Bool {
        // `AsyncIterator.next()` is mutating and async; copy the iterator
        // across the suspension. Reads are sequential by construction (the
        // handshake line first, then the frame loop), so reject reentry.
        guard !readingChunk else { throw QUICTransport.TransportError.frameMalformed }
        readingChunk = true
        var current = iterator
        defer {
            iterator = current
            readingChunk = false
        }
        guard let chunk = try await current.next() else { return false }
        buffer.append(chunk)
        return true
    }
}
