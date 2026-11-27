import Foundation
import Network

struct HostPreviewTarget: Sendable {
    let url: URL
    let host: String
    let port: UInt16

    init?(_ url: URL) {
        guard let host = url.host(percentEncoded: false)?.lowercased(),
              let scheme = url.scheme?.lowercased(), scheme == "http" || scheme == "https",
              let port = url.port.flatMap(UInt16.init(exactly:)), port >= 1024 else { return nil }
        switch host {
        case "localhost", "127.0.0.1", "::1":
            self.url = url
            self.host = host
        case "0.0.0.0":
            guard var components = URLComponents(url: url, resolvingAgainstBaseURL: false) else { return nil }
            components.host = "127.0.0.1"
            guard let localURL = components.url else { return nil }
            self.url = localURL
            self.host = "127.0.0.1"
        default:
            return nil
        }
        self.port = port
    }

    static func makeListener(host: String, port: NWEndpoint.Port) throws -> NWListener {
        let parameters = NWParameters.tcp
        parameters.requiredInterfaceType = .loopback
        if host == "localhost" {
            return try NWListener(using: parameters, on: port)
        }
        parameters.requiredLocalEndpoint = .hostPort(host: NWEndpoint.Host(host), port: port)
        return try NWListener(using: parameters)
    }

    static func isLoopbackPeer(_ endpoint: NWEndpoint) -> Bool {
        guard case .hostPort(let host, _) = endpoint else { return false }
        switch host {
        case .ipv4(let address): return address.isLoopback
        case .ipv6(let address): return address.isLoopback
        case .name: return false
        @unknown default: return false
        }
    }

    func hello(pairing: JijmPairing, nonce: String) throws -> Data {
        let version = JijmProtocol.version
        let proof = JijmCrypto.hmacSHA256(key: pairing.psk, parts: [
            "jijm-tunnel-hello/1", String(version), pairing.deviceID, nonce, host, String(port),
        ])
        let payload: [String: JSONValue] = [
            "t": .string("hello"),
            "v": .int(version),
            "device_id": .string(pairing.deviceID),
            "c_nonce": .string(nonce),
            "proof": .string(proof.base64URLEncodedString),
            "tunnel": .object(["host": .string(host), "port": .int(Int(port))]),
        ]
        return try JSONEncoder().encode(payload)
    }
}

enum HostPreviewError: LocalizedError {
    case hostOffline
    case directUnavailable
    case handshakeFailed
    case targetUnavailable
    case localPortUnavailable(UInt16)

    var errorDescription: String? {
        switch self {
        case .hostOffline: return "请先连接这个对话或终端的宿主机。"
        case .directUnavailable: return "预览需要直连宿主机。请检查局域网或 Tailscale 连接。"
        case .handshakeFailed: return "宿主机未能建立预览连接。请检查桌面 jijm 是否需要更新。"
        case .targetUnavailable: return "宿主机打不开这个端口。请确认网页服务仍在运行。"
        case .localPortUnavailable(let port): return "此设备无法监听端口 \(port)，请检查端口是否已被占用。"
        }
    }
}

private struct HostPreviewRoute: Sendable {
    let pairing: JijmPairing
    let address: String
    let port: UInt16
    var embedded = false

    static func open(
        _ target: HostPreviewTarget,
        client: (any JijmClientProtocol)?
    ) async throws -> (Self, HostPreviewStream) {
        guard let client, await client.currentState().isReady,
              let pairing = await client.currentPairing(),
              let port = UInt16(exactly: pairing.port) else { throw HostPreviewError.hostOffline }
        var candidates = JijmClient.candidateHosts(from: pairing.hosts, includeLoopback: false)
        let path = await client.currentConnectionPath()
        #if JIJM_EMBEDDED_TS
        if case .embeddedTailscale(let address, _) = path {
            let route = Self(pairing: pairing, address: address, port: port, embedded: true)
            do {
                return (route, try await route.open(target))
            } catch let error as HostPreviewError {
                throw error
            } catch {
                try Task.checkCancellation()
            }
        }
        #endif
        if case .direct(let address, _) = path {
            candidates.removeAll { $0 == address }
            candidates.insert(address, at: 0)
        }
        for address in candidates {
            try Task.checkCancellation()
            let route = Self(pairing: pairing, address: address, port: port)
            do {
                return (route, try await route.open(target))
            } catch let error as HostPreviewError {
                throw error
            } catch {
                try Task.checkCancellation()
            }
        }
        throw HostPreviewError.directUnavailable
    }

    func open(_ target: HostPreviewTarget) async throws -> HostPreviewStream {
        let transport: any JijmTransport
        #if JIJM_EMBEDDED_TS
        if embedded {
            transport = EmbeddedTailscaleTransport(host: address, port: port, fingerprint: pairing.certFingerprint)
        } else {
            transport = try QUICTransport(host: address, port: port, certFingerprint: pairing.certFingerprint)
        }
        #else
        transport = try QUICTransport(host: address, port: port, certFingerprint: pairing.certFingerprint)
        #endif
        return try await withTaskCancellationHandler {
            do {
                try Task.checkCancellation()
                let chunks: AsyncThrowingStream<Data, Error>
                if let native = transport as? QUICTransport {
                    try await native.connectSocket(timeout: 3)
                    chunks = AsyncThrowingStream(unfolding: { try await native.receiveBytes() })
                } else {
                    try await transport.connect(timeout: 3)
                    chunks = transport.chunks
                }
                let stream = HostPreviewStream(transport: transport, reader: JijmByteReader(chunks: chunks))
                let hello = try target.hello(pairing: pairing, nonce: JijmCrypto.randomBytes(32).base64URLEncodedString)
                try await transport.sendLine(hello)
                try await stream.readAck()
                return stream
            } catch {
                transport.close()
                throw error
            }
        } onCancel: {
            transport.close()
        }
    }
}

private struct HostPreviewStream: Sendable {
    let transport: any JijmTransport
    let reader: JijmByteReader

    func readAck() async throws {
        struct Ack: Decodable {
            let t: String
            let ok: Bool
        }
        let ack: Ack
        do {
            ack = try await withThrowingTaskGroup(of: Ack.self) { group in
                group.addTask {
                    let line = try await reader.readLine()
                    return try JSONDecoder().decode(Ack.self, from: line)
                }
                group.addTask {
                    try await Task.sleep(for: .seconds(12))
                    transport.close()
                    throw HostPreviewError.handshakeFailed
                }
                defer { group.cancelAll() }
                guard let ack = try await group.next() else { throw HostPreviewError.handshakeFailed }
                return ack
            }
        } catch {
            try Task.checkCancellation()
            throw HostPreviewError.handshakeFailed
        }
        guard ack.t == "tunnel" else { throw HostPreviewError.handshakeFailed }
        guard ack.ok else { throw HostPreviewError.targetUnavailable }
    }

    func bridge(_ browser: NWConnection) async {
        await withTaskCancellationHandler {
            await withTaskGroup(of: Void.self) { group in
                group.addTask {
                    do {
                        while let bytes = try await browser.receiveBytes() {
                            try await transport.sendFrame(bytes)
                        }
                    } catch {}
                }
                group.addTask {
                    do {
                        while let bytes = try await reader.readChunk() {
                            try await browser.sendBytes(bytes)
                        }
                    } catch {}
                }
                await group.next()
                browser.cancel()
                transport.close()
                group.cancelAll()
            }
        } onCancel: {
            browser.cancel()
            transport.close()
        }
    }
}

@MainActor
final class HostPreviewProxy {
    private let target: HostPreviewTarget
    private let route: HostPreviewRoute
    private var firstStream: HostPreviewStream?
    private var listener: NWListener?
    private var connections: [UUID: Task<Void, Never>] = [:]

    private init(target: HostPreviewTarget, route: HostPreviewRoute, firstStream: HostPreviewStream) {
        self.target = target
        self.route = route
        self.firstStream = firstStream
    }

    static func start(target: HostPreviewTarget, client: (any JijmClientProtocol)?) async throws -> HostPreviewProxy {
        let (route, stream) = try await HostPreviewRoute.open(target, client: client)
        let proxy = HostPreviewProxy(target: target, route: route, firstStream: stream)
        do {
            try Task.checkCancellation()
            try await proxy.listen()
            return proxy
        } catch {
            proxy.stop()
            throw error
        }
    }

    func stop() {
        listener?.cancel()
        listener = nil
        firstStream?.transport.close()
        firstStream = nil
        connections.values.forEach { $0.cancel() }
        connections.removeAll()
    }

    private func listen() async throws {
        let listener: NWListener
        do {
            listener = try HostPreviewTarget.makeListener(host: target.host, port: NWEndpoint.Port(integerLiteral: target.port))
        } catch {
            throw HostPreviewError.localPortUnavailable(target.port)
        }
        self.listener = listener
        let (states, events) = AsyncStream.makeStream(of: NWListener.State.self)
        listener.stateUpdateHandler = { events.yield($0) }
        listener.newConnectionHandler = { [weak self] connection in
            Task { @MainActor in
                guard let self else { connection.cancel(); return }
                self.accept(connection)
            }
        }
        listener.start(queue: .main)
        defer {
            listener.stateUpdateHandler = nil
            events.finish()
        }
        for await state in states {
            switch state {
            case .ready: return
            case .failed, .waiting: throw HostPreviewError.localPortUnavailable(target.port)
            case .cancelled: throw CancellationError()
            default: break
            }
        }
        throw CancellationError()
    }

    private func accept(_ connection: NWConnection) {
        guard listener != nil, connections.count < 16, HostPreviewTarget.isLoopbackPeer(connection.endpoint) else {
            connection.cancel()
            return
        }
        let id = UUID()
        let stream = firstStream
        firstStream = nil
        connections[id] = Task { [weak self, route, target] in
            defer {
                connection.cancel()
                self?.connections.removeValue(forKey: id)
            }
            do {
                let tunnel: HostPreviewStream
                if let stream { tunnel = stream } else { tunnel = try await route.open(target) }
                connection.start(queue: .main)
                await tunnel.bridge(connection)
            } catch {
                stream?.transport.close()
            }
        }
    }
}
