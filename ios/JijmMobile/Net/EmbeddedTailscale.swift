import Foundation
import Observation

enum TailscaleMode: String, CaseIterable, Identifiable, Sendable {
    case system
    case embedded

    var id: String { rawValue }

    var label: String {
        switch self {
        case .system: return "系统 Tailscale"
        case .embedded: return "内置 Tailscale"
        }
    }
}

@MainActor
@Observable
final class EmbeddedTailscale {
    enum State: Equatable {
        case idle
        case starting
        case authorizing(URL)
        case ready
        case failed(String)
    }

    static let shared = EmbeddedTailscale()
    static var isSupported: Bool {
        #if JIJM_EMBEDDED_TS
        true
        #else
        false
        #endif
    }

    private(set) var mode: TailscaleMode
    private(set) var state: State = .idle
    private var backgroundedAt: ContinuousClock.Instant?
    private var startGeneration = 0
    private var pollTask: Task<Void, Never>?
    private static let modeKey = "jijm.tailscale.mode"
    private static let enabledKey = "jijm.embeddedTailscale.enabled"

    private init() {
        let defaults = UserDefaults.standard
        if let raw = defaults.string(forKey: Self.modeKey),
           let stored = TailscaleMode(rawValue: raw) {
            mode = stored
        } else if defaults.bool(forKey: Self.enabledKey) {
            mode = .embedded
        } else {
            mode = .system
        }
    }

    func setMode(_ newMode: TailscaleMode) {
        mode = newMode
        persistMode(newMode)
    }

    private func persistMode(_ newMode: TailscaleMode) {
        let defaults = UserDefaults.standard
        defaults.set(newMode.rawValue, forKey: Self.modeKey)
        defaults.set(newMode == .embedded, forKey: Self.enabledKey)
    }

    func didEnterBackground() {
        if state == .ready {
            backgroundedAt = .now
        }
    }

    func startIfEnabled(onReady: @escaping @MainActor () async -> Void) {
        let backgroundDuration = backgroundedAt?.duration(to: .now)
        backgroundedAt = nil
        guard mode == .embedded, Self.isSupported else { return }
        if state == .ready, let backgroundDuration, backgroundDuration >= .seconds(20) {
            start(rebuildingSockets: true, onReady: onReady)
        } else if state == .idle {
            start(onReady: onReady)
        }
    }

    func stop() async {
        startGeneration += 1
        pollTask?.cancel()
        pollTask = nil
        backgroundedAt = nil
        setMode(.system)
        state = .idle
        #if JIJM_EMBEDDED_TS
        await withCheckedContinuation { continuation in
            DispatchQueue.global(qos: .userInitiated).async {
                ConnectionLog.shared.info("embedded Tailscale stopping")
                jijm_ts_stop()
                continuation.resume()
            }
        }
        #endif
    }

    func start(rebuildingSockets: Bool = false, onReady: @escaping @MainActor () async -> Void) {
        setMode(.embedded)
        #if JIJM_EMBEDDED_TS
        switch state {
        case .starting, .authorizing: return
        case .ready where !rebuildingSockets: return
        case .idle, .failed, .ready: break
        }
        do {
            let fm = FileManager.default
            let support = try fm.url(for: .applicationSupportDirectory, in: .userDomainMask,
                                     appropriateFor: nil, create: true)
            var directory = support.appendingPathComponent("EmbeddedTailscale", isDirectory: true)
            try fm.createDirectory(at: directory, withIntermediateDirectories: true, attributes: [
                .protectionKey: FileProtectionType.completeUntilFirstUserAuthentication,
                .posixPermissions: 0o700
            ])
            var values = URLResourceValues()
            values.isExcludedFromBackup = true
            try directory.setResourceValues(values)
            startGeneration += 1
            let gen = startGeneration
            state = .starting

            pollTask?.cancel()
            pollTask = Task { [weak self] in
                while !Task.isCancelled {
                    if let link = BridgeStrings.read(jijm_ts_login_url),
                       let url = URL(string: link), url.scheme == "https" {
                        if let self, self.startGeneration == gen, self.mode == .embedded {
                            self.state = .authorizing(url)
                        }
                    }
                    try? await Task.sleep(for: .milliseconds(400))
                }
            }
            let statePath = directory.path
            Task {
                let rc = await withCheckedContinuation { continuation in
                    DispatchQueue.global(qos: .userInitiated).async {
                        if rebuildingSockets {
                            ConnectionLog.shared.info("embedded Tailscale rebuilding sockets after background")
                            jijm_ts_stop()
                        }
                        continuation.resume(returning: jijm_ts_swift_start(statePath, "jijm-ios"))
                    }
                }
                guard startGeneration == gen, mode == .embedded else { return }
                pollTask?.cancel()
                pollTask = nil
                guard rc == 0 else {
                    let error = BridgeStrings.errorMessage()
                    ConnectionLog.shared.error("embedded Tailscale node start failed")
                    state = .failed(error)
                    return
                }
                state = .ready
                ConnectionLog.shared.info("embedded Tailscale node ready")
                await onReady()
            }
        } catch {
            state = .failed(error.localizedDescription)
        }
        #endif
    }
}

#if JIJM_EMBEDDED_TS
private enum BridgeStrings {
    static func read(_ get: (UnsafeMutablePointer<UnsafeMutablePointer<CChar>?>?) -> Int32) -> String? {
        var result: UnsafeMutablePointer<CChar>?
        guard get(&result) == 0, let result else { return nil }
        defer { jijm_ts_free(result) }
        return String(cString: result)
    }

    static func errorMessage() -> String {
        read(jijm_ts_errmsg) ?? "Tailscale 连接失败"
    }
}

final class EmbeddedTailscaleTransport: JijmTransport, @unchecked Sendable {
    private let host: String
    private let port: UInt16
    private let fingerprint: String
    private let lock = NSLock()
    private let writeQueue = DispatchQueue(label: "dev.jijm.mobile.tsnet.write", qos: .userInitiated)
    private var id: Int32?
    private var pendingConnect: CheckedContinuation<Void, Error>?
    private var closed = false

    init(host: String, port: UInt16, fingerprint: String) {
        self.host = host
        self.port = port
        self.fingerprint = fingerprint
    }

    deinit { close() }

    var chunks: AsyncThrowingStream<Data, Error> {
        AsyncThrowingStream(unfolding: { [weak self] in try await self?.receive() })
    }

    func connect(timeout: TimeInterval) async throws {
        try Task.checkCancellation()
        try await withCheckedThrowingContinuation { (continuation: CheckedContinuation<Void, Error>) in
            let accepted = lock.withLock {
                guard !closed, pendingConnect == nil, id == nil else { return false }
                pendingConnect = continuation
                return true
            }
            guard accepted else {
                continuation.resume(throwing: QUICTransport.TransportError.closed)
                return
            }
            DispatchQueue.global(qos: .userInitiated).async {
                guard self.lock.withLock({ self.pendingConnect != nil }) else { return }
                let id = jijm_ts_swift_connect(self.host, Int32(self.port), self.fingerprint,
                                               JijmProtocol.alpn, Int32(timeout * 1000))
                let pending = self.lock.withLock {
                    defer { self.pendingConnect = nil }
                    if self.pendingConnect != nil, id > 0 {
                        self.id = id
                    }
                    return self.pendingConnect
                }
                if let pending {
                    if id > 0 {
                        pending.resume()
                    } else {
                        pending.resume(throwing: QUICTransport.TransportError.connectionFailed(BridgeStrings.errorMessage()))
                    }
                } else if id > 0 {
                    jijm_ts_close_conn(id)
                }
            }
        }
    }

    private func receive() async throws -> Data? {
        guard let id = lock.withLock({ self.id }) else { throw QUICTransport.TransportError.closed }
        return try await withCheckedThrowingContinuation { continuation in
            DispatchQueue.global(qos: .userInitiated).async {
                var data = Data(count: 64 * 1024)
                let count = data.withUnsafeMutableBytes { buffer in
                    jijm_ts_read(id, buffer.baseAddress, Int32(buffer.count))
                }
                if count < 0 {
                    continuation.resume(throwing: QUICTransport.TransportError.connectionFailed(BridgeStrings.errorMessage()))
                } else if count == 0 {
                    continuation.resume(returning: nil)
                } else {
                    data.count = Int(count)
                    continuation.resume(returning: data)
                }
            }
        }
    }

    func sendLine(_ json: Data) async throws {
        var line = json
        line.append(0x0A)
        try await sendFrame(line)
    }

    func sendFrame(_ frame: Data) async throws {
        guard let id = lock.withLock({ self.id }) else { throw QUICTransport.TransportError.closed }
        try await withCheckedThrowingContinuation { (continuation: CheckedContinuation<Void, Error>) in
            writeQueue.async {
                let written = frame.withUnsafeBytes { buffer in
                    jijm_ts_swift_write(id, buffer.baseAddress, Int32(buffer.count))
                }
                if written == frame.count {
                    continuation.resume()
                } else {
                    continuation.resume(throwing: QUICTransport.TransportError.connectionFailed(BridgeStrings.errorMessage()))
                }
            }
        }
    }

    func close() {
        let (connection, pending) = lock.withLock {
            closed = true
            defer {
                id = nil
                pendingConnect = nil
            }
            return (id, pendingConnect)
        }
        pending?.resume(throwing: QUICTransport.TransportError.closed)
        if let connection {
            DispatchQueue.global(qos: .userInitiated).async { jijm_ts_close_conn(connection) }
        }
    }
}

final class EmbeddedTailscalePreviewBridge: @unchecked Sendable {
    let localPort: Int
    private let lock = NSLock()
    private var id: Int32?

    init(host: String, port: Int) throws {
        var outPort: Int32 = 0
        let handle = jijm_ts_swift_preview_start(host, Int32(port), &outPort)
        guard handle > 0, outPort > 0 else {
            throw HostPreviewError.requestFailed(BridgeStrings.errorMessage())
        }
        self.id = handle
        self.localPort = Int(outPort)
    }

    deinit { close() }

    func close() {
        let handle = lock.withLock {
            let current = id
            id = nil
            return current
        }
        if let handle {
            DispatchQueue.global(qos: .userInitiated).async {
                jijm_ts_preview_stop(handle)
            }
        }
    }
}
#endif
