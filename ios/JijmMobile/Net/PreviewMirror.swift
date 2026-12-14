import Foundation
import Network

/// Serves a loopback app that runs on the paired host on this device's own
/// loopback, so the web view sees `http://127.0.0.1` — a trustworthy origin,
/// which an app like Artideck needs for `crypto.randomUUID` and friends.
///
/// The mirror keeps the app's port number when it is free here, so the
/// authority the app expects travels unchanged. Bytes go straight to the host
/// over its reachable address (Tailscale or LAN); the mirror never parses HTTP.
final class PreviewMirror: @unchecked Sendable {
    enum MirrorError: LocalizedError {
        case invalidPort(Int)
        case busy(port: UInt16)
        case unavailable(String)

        var errorDescription: String? {
            switch self {
            case .invalidPort(let port): return "本地预览端口 \(port) 无效"
            case .busy(let port): return "本机端口 \(port) 已被占用"
            case .unavailable(let reason): return "本地预览不可用：\(reason)"
            }
        }
    }

    private(set) var port: UInt16
    var origin: URL { URL(string: "http://127.0.0.1:\(port)")! }

    private let listener: NWListener
    private let targetHost: NWEndpoint.Host
    private let targetPort: NWEndpoint.Port
    private let queue = DispatchQueue(label: "dev.jijm.mobile.preview.mirror")
    private let lock = NSLock()
    private var pairs: [ObjectIdentifier: (inbound: NWConnection, outbound: NWConnection)] = [:]
    private var closed = false

    /// Listens on `127.0.0.1:listenPort`, defaulting to the app's own port.
    init(host: String, port: UInt16, listenPort: UInt16? = nil) throws {
        guard port >= 1024 else { throw MirrorError.invalidPort(Int(port)) }
        guard let endpointPort = NWEndpoint.Port(rawValue: port) else { throw MirrorError.invalidPort(Int(port)) }
        targetHost = NWEndpoint.Host(host)
        targetPort = endpointPort

        let listen = listenPort ?? port
        let parameters = NWParameters.tcp
        if listen != 0 {
            guard let listenEndpoint = NWEndpoint.Port(rawValue: listen) else { throw MirrorError.invalidPort(Int(listen)) }
            parameters.requiredLocalEndpoint = .hostPort(host: .ipv4(.loopback), port: listenEndpoint)
        }
        parameters.allowLocalEndpointReuse = false
        listener = try NWListener(using: parameters)
        self.port = listen
        listener.newConnectionHandler = { [weak self] connection in
            self?.accept(connection)
        }
        let ready = DispatchSemaphore(value: 0)
        var failure: String?
        listener.stateUpdateHandler = { state in
            switch state {
            case .ready:
                ready.signal()
            case .failed(let error):
                failure = error.localizedDescription
                ready.signal()
            case .cancelled:
                ready.signal()
            default:
                break
            }
        }
        listener.start(queue: queue)
        guard ready.wait(timeout: .now() + 3) == .success else {
            listener.cancel()
            throw MirrorError.unavailable("监听超时")
        }
        if let failure {
            listener.cancel()
            throw MirrorError.busy(port: listen)
        }
        if let bound = listener.port?.rawValue {
            self.port = bound
        }
    }

    /// Stops listening and drops every open pair.
    func close() {
        let dropped: [(inbound: NWConnection, outbound: NWConnection)]
        lock.lock()
        if closed {
            lock.unlock()
            return
        }
        closed = true
        dropped = Array(pairs.values)
        pairs.removeAll()
        lock.unlock()
        listener.cancel()
        for pair in dropped {
            pair.inbound.cancel()
            pair.outbound.cancel()
        }
    }

    private func accept(_ inbound: NWConnection) {
        let outbound = NWConnection(host: targetHost, port: targetPort, using: .tcp)
        let pair = (inbound: inbound, outbound: outbound)
        let key = ObjectIdentifier(inbound)
        lock.lock()
        if closed {
            lock.unlock()
            inbound.cancel()
            outbound.cancel()
            return
        }
        pairs[key] = pair
        lock.unlock()

        inbound.stateUpdateHandler = { [weak self] state in
            if case .failed = state { self?.drop(key) }
        }
        outbound.stateUpdateHandler = { [weak self] state in
            if case .failed = state { self?.drop(key) }
        }
        inbound.start(queue: queue)
        outbound.start(queue: queue)
        pump(from: inbound, to: outbound, key: key)
        pump(from: outbound, to: inbound, key: key)
    }

    private func drop(_ key: ObjectIdentifier) {
        lock.lock()
        let pair = pairs.removeValue(forKey: key)
        lock.unlock()
        pair?.inbound.cancel()
        pair?.outbound.cancel()
    }

    /// Moves one direction's bytes. Each send waits for its completion, so a slow
    /// side paces the other instead of buffering without bound.
    private func pump(from: NWConnection, to: NWConnection, key: ObjectIdentifier) {
        from.receive(minimumIncompleteLength: 1, maximumLength: 64 << 10) { [weak self] data, _, isComplete, error in
            guard let self else { return }
            if let data, !data.isEmpty {
                to.send(content: data, completion: .contentProcessed { sendError in
                    if sendError != nil {
                        self.drop(key)
                        return
                    }
                    self.pump(from: from, to: to, key: key)
                })
                return
            }
            if isComplete || error != nil {
                to.send(content: nil, contentContext: .finalMessage, isComplete: true, completion: .contentProcessed { _ in
                    self.drop(key)
                })
            }
        }
    }
}
