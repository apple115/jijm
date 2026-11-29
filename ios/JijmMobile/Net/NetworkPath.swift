import Foundation
import Network

/// A coalescing-friendly snapshot of the device's network path. Two updates
/// that describe the same status, interface set and cost are the same path,
/// so the client can ignore duplicate `NWPathMonitor` callbacks.
struct NetworkPathSignature: Equatable, Sendable {
    enum Status: String, Equatable, Sendable {
        case satisfied
        case unsatisfied
        case requiresConnection
    }

    enum Interface: String, Equatable, Sendable {
        case wifi
        case cellular
        case wiredEthernet
        case loopback
        case other
    }

    let status: Status
    /// Sorted and de-duplicated so equality does not depend on callback order.
    let interfaces: [Interface]
    let isExpensive: Bool
    /// Sorted interface names (e.g. `en0`, `utun3`) and gateway endpoints so
    /// VPN toggles or switching between two Wi-Fi networks are not treated as
    /// identical paths.
    let interfaceNames: [String]
    let gatewayEndpoints: [String]

    init(
        status: Status,
        interfaces: [Interface],
        isExpensive: Bool,
        interfaceNames: [String] = [],
        gatewayEndpoints: [String] = []
    ) {
        self.status = status
        var seen = Set<Interface>()
        self.interfaces = interfaces
            .filter { seen.insert($0).inserted }
            .sorted { $0.rawValue < $1.rawValue }
        self.isExpensive = isExpensive
        self.interfaceNames = Array(Set(interfaceNames)).sorted()
        self.gatewayEndpoints = Array(Set(gatewayEndpoints)).sorted()
    }

    var isSatisfied: Bool {
        status == .satisfied
    }

    var interfaceDescription: String {
        interfaces.isEmpty ? "none" : interfaces.map(\.rawValue).joined(separator: ",")
    }
}

/// The path updates `JijmClient` listens to. Tests inject a fake so path
/// transitions are deterministic without a real network.
protocol NetworkPathSource: AnyObject, Sendable {
    var signatures: AsyncStream<NetworkPathSignature> { get }
    func start()
    func stop()
}

/// `NWPathMonitor` behind the protocol. One monitor per client, started when
/// the client is created and cancelled on deinit.
final class NWPathMonitorSource: NetworkPathSource, @unchecked Sendable {
    let signatures: AsyncStream<NetworkPathSignature>

    private let continuation: AsyncStream<NetworkPathSignature>.Continuation
    private let monitor = NWPathMonitor()
    private let queue = DispatchQueue(label: "dev.jijm.mobile.network.path")
    private let lock = NSLock()
    private var started = false
    private var stopped = false

    init() {
        (signatures, continuation) = AsyncStream.makeStream(
            of: NetworkPathSignature.self,
            bufferingPolicy: .bufferingNewest(8)
        )
        monitor.pathUpdateHandler = { [continuation] path in
            continuation.yield(NetworkPathSignature(path: path))
        }
    }

    func start() {
        lock.lock()
        defer { lock.unlock() }
        guard !started, !stopped else { return }
        started = true
        ConnectionLog.shared.info("network path monitor start")
        monitor.start(queue: queue)
    }

    func stop() {
        lock.lock()
        let needsCancel = started
        let alreadyStopped = stopped
        stopped = true
        lock.unlock()
        guard !alreadyStopped else { return }
        if needsCancel {
            ConnectionLog.shared.info("network path monitor stop")
            monitor.cancel()
        }
        continuation.finish()
    }
}

private extension NetworkPathSignature {
    init(path: NWPath) {
        let status: Status
        switch path.status {
        case .satisfied:
            status = .satisfied
        case .unsatisfied:
            status = .unsatisfied
        case .requiresConnection:
            status = .requiresConnection
        @unknown default:
            status = .unsatisfied
        }

        let interfaces = path.availableInterfaces.map { interface -> Interface in
            switch interface.type {
            case .wifi:
                return .wifi
            case .cellular:
                return .cellular
            case .wiredEthernet:
                return .wiredEthernet
            case .loopback:
                return .loopback
            default:
                return .other
            }
        }
        let interfaceNames = path.availableInterfaces.map(\.name)
        let gatewayEndpoints = path.gateways.map { "\($0)" }
        self.init(
            status: status,
            interfaces: interfaces,
            isExpensive: path.isExpensive,
            interfaceNames: interfaceNames,
            gatewayEndpoints: gatewayEndpoints
        )
    }
}
