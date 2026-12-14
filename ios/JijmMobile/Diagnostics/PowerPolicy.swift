import Foundation
import Observation

/// Unified runtime power profile derived from system low-power mode and
/// thermal state. Pure policy functions hang off this type so rendering,
/// animations, reconnect backoff, and keepalive intervals scale together and
/// can be verified deterministically in unit tests.
enum PowerTier: String, Codable, Equatable, Sendable, CaseIterable {
    case standard
    case conserving
    case critical

    init(isLowPowerMode: Bool, thermalState: ProcessInfo.ThermalState) {
        if thermalState == .critical {
            self = .critical
        } else if isLowPowerMode || thermalState == .serious {
            self = .conserving
        } else {
            self = .standard
        }
    }

    var label: String {
        switch self {
        case .standard: return "标准"
        case .conserving: return "节能"
        case .critical: return "过热保护"
        }
    }

    var allowsAvatarAnimation: Bool {
        self == .standard
    }

    var markdownThrottleInterval: TimeInterval {
        switch self {
        case .standard: return 1.0 / 20.0
        case .conserving: return 1.0 / 10.0
        case .critical: return 1.0 / 5.0
        }
    }

    var threadPublishInterval: TimeInterval {
        switch self {
        case .standard: return 1.0 / 30.0
        case .conserving: return 1.0 / 15.0
        case .critical: return 1.0 / 8.0
        }
    }

    func reconnectBackoffSeconds(attempt: Int, isExpensivePath: Bool) -> TimeInterval {
        let ladder: [TimeInterval]
        switch self {
        case .critical:
            ladder = [1, 2, 4, 8, 16, 30, 60, 120]
        case .conserving:
            ladder = [0.5, 1, 2, 4, 8, 16, 30, 60, 120]
        case .standard:
            ladder = isExpensivePath
                ? [0.5, 1, 2, 4, 8, 16, 30, 60, 120]
                : [0.5, 1, 2, 4, 8, 16, 30, 60]
        }
        let index = min(max(attempt, 1), ladder.count) - 1
        return ladder[index]
    }

    func relayPingInterval(isExpensivePath: Bool) -> TimeInterval {
        switch self {
        case .critical:
            return 60
        case .conserving:
            return 45
        case .standard:
            return isExpensivePath ? 45 : 25
        }
    }
}

enum ThermalStateLabel {
    static func code(for state: ProcessInfo.ThermalState) -> String {
        switch state {
        case .nominal: return "nominal"
        case .fair: return "fair"
        case .serious: return "serious"
        case .critical: return "critical"
        @unknown default: return "unknown"
        }
    }

    static func displayLabel(for state: ProcessInfo.ThermalState) -> String {
        switch state {
        case .nominal: return "正常"
        case .fair: return "温热"
        case .serious: return "严重发热"
        case .critical: return "临界过热"
        @unknown default: return "未知"
        }
    }
}

private final class LockedPowerSnapshot: @unchecked Sendable {
    private let lock = NSLock()
    private var tier: PowerTier

    init(_ tier: PowerTier) {
        self.tier = tier
    }

    func read() -> PowerTier {
        lock.lock()
        defer { lock.unlock() }
        return tier
    }

    func write(_ newValue: PowerTier) {
        lock.lock()
        tier = newValue
        lock.unlock()
    }
}

/// Observes system low-power mode and thermal state, publishing a coherent
/// `PowerTier` for both SwiftUI views (`tier`) and background transports
/// (`snapshotTier`).
@MainActor
@Observable
final class PowerMonitor {
    static let shared = PowerMonitor()

    private(set) var isLowPowerModeEnabled: Bool
    private(set) var thermalState: ProcessInfo.ThermalState
    private(set) var tier: PowerTier

    @ObservationIgnored private let lockedSnapshot: LockedPowerSnapshot
    @ObservationIgnored private var started = false
    @ObservationIgnored private var observers: [NSObjectProtocol] = []

    nonisolated var snapshotTier: PowerTier {
        lockedSnapshot.read()
    }

    private init() {
        let info = ProcessInfo.processInfo
        let lowPower = info.isLowPowerModeEnabled
        let thermal = info.thermalState
        let initialTier = PowerTier(isLowPowerMode: lowPower, thermalState: thermal)
        self.isLowPowerModeEnabled = lowPower
        self.thermalState = thermal
        self.tier = initialTier
        self.lockedSnapshot = LockedPowerSnapshot(initialTier)
    }

    func start() {
        guard !started else { return }
        started = true
        refresh(recordEscalation: false)

        let center = NotificationCenter.default
        let thermalToken = center.addObserver(
            forName: ProcessInfo.thermalStateDidChangeNotification,
            object: nil,
            queue: .main
        ) { [weak self] _ in
            Task { @MainActor in
                self?.refresh(recordEscalation: true)
            }
        }
        let powerToken = center.addObserver(
            forName: .NSProcessInfoPowerStateDidChange,
            object: nil,
            queue: .main
        ) { [weak self] _ in
            Task { @MainActor in
                self?.refresh(recordEscalation: false)
            }
        }
        observers = [thermalToken, powerToken]
    }

    private func refresh(recordEscalation: Bool) {
        let info = ProcessInfo.processInfo
        let previousThermal = thermalState
        let nextLowPower = info.isLowPowerModeEnabled
        let nextThermal = info.thermalState
        let nextTier = PowerTier(isLowPowerMode: nextLowPower, thermalState: nextThermal)

        isLowPowerModeEnabled = nextLowPower
        thermalState = nextThermal
        tier = nextTier
        lockedSnapshot.write(nextTier)

        if recordEscalation, nextThermal != previousThermal,
           Self.rank(nextThermal) > Self.rank(previousThermal) {
            EnergyMonitor.shared.recordThermalTransition()
        }
    }

    private static func rank(_ state: ProcessInfo.ThermalState) -> Int {
        switch state {
        case .nominal: return 0
        case .fair: return 1
        case .serious: return 2
        case .critical: return 3
        @unknown default: return 0
        }
    }
}
