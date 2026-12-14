import Foundation
import XCTest
@testable import JijmMobile

final class EnergyMetricsTests: XCTestCase {
    private let room = "0123456789abcdef0123456789abcdef"
    private let relayBase = "wss://jijm-relay.example.workers.dev"

    func testPowerTierAndDerivedPolicies() {
        XCTAssertEqual(PowerTier(isLowPowerMode: false, thermalState: .nominal), .standard)
        XCTAssertEqual(PowerTier(isLowPowerMode: false, thermalState: .fair), .standard)
        XCTAssertEqual(PowerTier(isLowPowerMode: true, thermalState: .nominal), .conserving)
        XCTAssertEqual(PowerTier(isLowPowerMode: false, thermalState: .serious), .conserving)
        XCTAssertEqual(PowerTier(isLowPowerMode: false, thermalState: .critical), .critical)
        XCTAssertEqual(PowerTier(isLowPowerMode: true, thermalState: .critical), .critical)

        XCTAssertTrue(PowerTier.standard.allowsAvatarAnimation)
        XCTAssertFalse(PowerTier.conserving.allowsAvatarAnimation)
        XCTAssertFalse(PowerTier.critical.allowsAvatarAnimation)

        XCTAssertEqual(PowerTier.standard.markdownThrottleInterval, 1.0 / 20.0, accuracy: 0.0001)
        XCTAssertEqual(PowerTier.conserving.markdownThrottleInterval, 1.0 / 10.0, accuracy: 0.0001)
        XCTAssertEqual(PowerTier.critical.markdownThrottleInterval, 1.0 / 5.0, accuracy: 0.0001)

        XCTAssertEqual(PowerTier.standard.threadPublishInterval, 1.0 / 30.0, accuracy: 0.0001)
        XCTAssertEqual(PowerTier.conserving.threadPublishInterval, 1.0 / 15.0, accuracy: 0.0001)
        XCTAssertEqual(PowerTier.critical.threadPublishInterval, 1.0 / 8.0, accuracy: 0.0001)

        XCTAssertEqual(JijmClient.backoffDelay(attempt: 1, isExpensivePath: false, powerTier: .standard), 0.5)
        XCTAssertEqual(JijmClient.backoffDelay(attempt: 1, isExpensivePath: true, powerTier: .standard), 0.5)
        XCTAssertEqual(JijmClient.backoffDelay(attempt: 1, isExpensivePath: false, powerTier: .conserving), 0.5)
        XCTAssertEqual(JijmClient.backoffDelay(attempt: 1, isExpensivePath: false, powerTier: .critical), 1.0)

        XCTAssertEqual(JijmClient.backoffDelay(attempt: 8, isExpensivePath: false, powerTier: .standard), 60.0)
        XCTAssertEqual(JijmClient.backoffDelay(attempt: 9, isExpensivePath: false, powerTier: .standard), 60.0)
        XCTAssertEqual(JijmClient.backoffDelay(attempt: 9, isExpensivePath: true, powerTier: .standard), 120.0)
        XCTAssertEqual(JijmClient.backoffDelay(attempt: 9, isExpensivePath: false, powerTier: .conserving), 120.0)
        XCTAssertEqual(JijmClient.backoffDelay(attempt: 8, isExpensivePath: false, powerTier: .critical), 120.0)

        XCTAssertEqual(PowerTier.standard.relayPingInterval(isExpensivePath: false), 25)
        XCTAssertEqual(PowerTier.standard.relayPingInterval(isExpensivePath: true), 45)
        XCTAssertEqual(PowerTier.conserving.relayPingInterval(isExpensivePath: false), 45)
        XCTAssertEqual(PowerTier.conserving.relayPingInterval(isExpensivePath: true), 45)
        XCTAssertEqual(PowerTier.critical.relayPingInterval(isExpensivePath: false), 60)
        XCTAssertEqual(PowerTier.critical.relayPingInterval(isExpensivePath: true), 60)
    }

    func testPhoneBotAvatarMotionStopsWhenIdleOfflineBackgroundOrConserving() {
        XCTAssertEqual(
            PhoneBotAvatarMotion.resolve(
                phase: .idle,
                greetingActive: false,
                reduceMotion: false,
                sceneActive: true,
                powerTier: .standard
            ),
            .still
        )
        XCTAssertEqual(
            PhoneBotAvatarMotion.resolve(
                phase: .offline,
                greetingActive: false,
                reduceMotion: false,
                sceneActive: true,
                powerTier: .standard
            ),
            .still
        )
        XCTAssertEqual(
            PhoneBotAvatarMotion.resolve(
                phase: .idle,
                greetingActive: true,
                reduceMotion: false,
                sceneActive: true,
                powerTier: .standard
            ),
            .periodic(0.18)
        )
        XCTAssertEqual(
            PhoneBotAvatarMotion.resolve(
                phase: .greet,
                greetingActive: false,
                reduceMotion: false,
                sceneActive: true,
                powerTier: .standard
            ),
            .periodic(0.18)
        )
        XCTAssertEqual(
            PhoneBotAvatarMotion.resolve(
                phase: .working,
                greetingActive: false,
                reduceMotion: false,
                sceneActive: true,
                powerTier: .standard
            ),
            .periodic(0.20)
        )
        XCTAssertEqual(
            PhoneBotAvatarMotion.resolve(
                phase: .typing,
                greetingActive: false,
                reduceMotion: false,
                sceneActive: true,
                powerTier: .standard
            ),
            .periodic(0.20)
        )
        XCTAssertEqual(
            PhoneBotAvatarMotion.resolve(
                phase: .attention,
                greetingActive: false,
                reduceMotion: false,
                sceneActive: true,
                powerTier: .standard
            ),
            .periodic(0.35)
        )
        XCTAssertEqual(
            PhoneBotAvatarMotion.resolve(
                phase: .working,
                greetingActive: false,
                reduceMotion: false,
                sceneActive: false,
                powerTier: .standard
            ),
            .still
        )
        XCTAssertEqual(
            PhoneBotAvatarMotion.resolve(
                phase: .working,
                greetingActive: false,
                reduceMotion: true,
                sceneActive: true,
                powerTier: .standard
            ),
            .still
        )
        XCTAssertEqual(
            PhoneBotAvatarMotion.resolve(
                phase: .working,
                greetingActive: false,
                reduceMotion: false,
                sceneActive: true,
                powerTier: .conserving
            ),
            .still
        )
        XCTAssertEqual(
            PhoneBotAvatarMotion.resolve(
                phase: .attention,
                greetingActive: false,
                reduceMotion: false,
                sceneActive: true,
                powerTier: .critical
            ),
            .still
        )
    }

    func testConnectionLogBatchesBurstWritesAndTraceSkipsDisk() async throws {
        let dir = FileManager.default.temporaryDirectory
            .appendingPathComponent("jijm-log-test-\(UUID().uuidString)", isDirectory: true)
        addTeardownBlock { try? FileManager.default.removeItem(at: dir) }

        let logURL = dir.appendingPathComponent("connection.log")
        let counter = WriteCounter()
        let log = ConnectionLog(
            fileURL: logURL,
            flushInterval: 0.05,
            onDiskWrite: { bytes in
                counter.record(bytes: bytes)
            }
        )

        for i in 0..<50 {
            log.trace("inbound event=chat.delta seq=\(i)")
        }
        await log.flushAndWait()
        XCTAssertEqual(counter.calls, 0, "trace() must never write to disk")
        XCTAssertEqual(counter.bytes, 0)
        XCTAssertFalse(FileManager.default.fileExists(atPath: logURL.path))

        for i in 0..<40 {
            log.info("burst line \(i)")
        }
        let snapshot = try await log.snapshot()

        XCTAssertEqual(snapshot.recent.count, 40)
        XCTAssertGreaterThanOrEqual(counter.calls, 1)
        XCTAssertLessThanOrEqual(counter.calls, 2, "burst logs must coalesce instead of writing once per line")
        XCTAssertGreaterThan(counter.bytes, 0)
    }

    func testMetricKitJSONParsingAndRetention() throws {
        let jsonObject: [String: Any] = [
            "timeStampBegin": "2026-12-13 00:00:00 +0000",
            "timeStampEnd": "2026-12-14 00:00:00 +0000",
            "applicationVersion": "0.1.107",
            "cpuMetrics": [
                "cumulativeCPUTime": "12.5 sec",
            ],
            "gpuMetrics": [
                "cumulativeGPUTime": "450 ms",
            ],
            "applicationTimeMetrics": [
                "cumulativeForegroundTime": "2.5 min",
                "cumulativeBackgroundTime": "30 sec",
                "cumulativeBackgroundAudioTime": "10 sec",
            ],
            "diskIOMetrics": [
                "cumulativeLogicalWrites": "4.5 MB",
            ],
            "networkTransferMetrics": [
                "cumulativeCellularDownload": "500 kB",
                "cumulativeCellularUpload": "250 kB",
                "cumulativeWifiDownload": "10 MiB",
                "cumulativeWifiUpload": "512 KiB",
            ],
        ]
        let payloadData = try JSONSerialization.data(withJSONObject: jsonObject)
        let parsed = MetricKitReportSummary.parse(
            jsonData: payloadData,
            recordedAt: Date(timeIntervalSince1970: 1_700_000_000),
            fileName: "metrickit-sample.json"
        )

        XCTAssertEqual(parsed.appVersion, "0.1.107")
        XCTAssertNotNil(parsed.timeSpanStart)
        XCTAssertNotNil(parsed.timeSpanEnd)
        XCTAssertEqual(parsed.cumulativeCPUTimeSeconds ?? -1, 12.5, accuracy: 0.001)
        XCTAssertEqual(parsed.cumulativeGPUTimeSeconds ?? -1, 0.45, accuracy: 0.001)
        XCTAssertEqual(parsed.cumulativeForegroundTimeSeconds ?? -1, 150.0, accuracy: 0.001)
        XCTAssertEqual(parsed.cumulativeBackgroundTimeSeconds ?? -1, 30.0, accuracy: 0.001)
        XCTAssertEqual(parsed.cumulativeBackgroundAudioTimeSeconds ?? -1, 10.0, accuracy: 0.001)
        XCTAssertEqual(parsed.cumulativeLogicalWritesBytes ?? -1, 4_500_000, accuracy: 1)
        XCTAssertEqual(parsed.cellularDownBytes ?? -1, 500_000, accuracy: 1)
        XCTAssertEqual(parsed.cellularUpBytes ?? -1, 250_000, accuracy: 1)
        XCTAssertEqual(parsed.wifiDownBytes ?? -1, 10 * 1_048_576, accuracy: 1)
        XCTAssertEqual(parsed.wifiUpBytes ?? -1, 512 * 1_024, accuracy: 1)

        let dir = FileManager.default.temporaryDirectory
            .appendingPathComponent("jijm-metrickit-test-\(UUID().uuidString)", isDirectory: true)
        addTeardownBlock { try? FileManager.default.removeItem(at: dir) }

        let store = EnergyMetricsStore(directory: dir, maxReports: 14)
        let baseDate = Date(timeIntervalSince1970: 1_700_000_000)
        var savedNames: [String] = []
        for idx in 0..<18 {
            let summary = try store.savePayloadJSON(
                payloadData,
                recordedAt: baseDate.addingTimeInterval(Double(idx) * 60)
            )
            savedNames.append(summary.rawJSONFileName)
        }

        let loaded = store.loadReports()
        XCTAssertEqual(loaded.count, 14)
        XCTAssertEqual(loaded.map(\.rawJSONFileName), Array(savedNames.suffix(14).reversed()))
    }

    func testEnergyMonitorCountersAndReset() async throws {
        let dir = FileManager.default.temporaryDirectory
            .appendingPathComponent("jijm-monitor-test-\(UUID().uuidString)", isDirectory: true)
        addTeardownBlock { try? FileManager.default.removeItem(at: dir) }

        let monitor = EnergyMonitor(store: EnergyMetricsStore(directory: dir))
        monitor.recordReconnectAttempt()
        monitor.recordNetworkPing()
        monitor.recordInboundEvent()
        monitor.recordDiskWrite(bytes: 512)
        monitor.recordAvatarTick()
        monitor.recordMarkdownApply()
        monitor.recordThermalTransition()
        monitor.recordBackgroundTransition()

        let snap = monitor.snapshot(batteryLevelPercent: 85)
        XCTAssertEqual(snap.reconnectAttempts, 1)
        XCTAssertEqual(snap.networkPings, 1)
        XCTAssertEqual(snap.inboundEvents, 1)
        XCTAssertEqual(snap.diskWriteCalls, 1)
        XCTAssertEqual(snap.diskWriteBytes, 512)
        XCTAssertEqual(snap.avatarTicks, 1)
        XCTAssertEqual(snap.markdownApplies, 1)
        XCTAssertEqual(snap.thermalTransitions, 1)
        XCTAssertEqual(snap.backgroundTransitions, 1)
        XCTAssertEqual(snap.batteryLevelPercent, 85)
        XCTAssertGreaterThanOrEqual(snap.processCPUTimeSeconds, 0)
        XCTAssertGreaterThan(snap.residentMemoryMB, 0)

        let exported = try await monitor.exportJSON(appVersion: "0.1.107 (111)", batteryLevelPercent: 85)
        let decoded = try JSONDecoder.iso8601Decoder.decode(EnergyExportBundle.self, from: exported)
        XCTAssertEqual(decoded.appVersion, "0.1.107 (111)")
        XCTAssertEqual(decoded.session.diskWriteBytes, 512)

        monitor.resetSession()
        let afterReset = monitor.snapshot()
        XCTAssertEqual(afterReset.reconnectAttempts, 0)
        XCTAssertEqual(afterReset.networkPings, 0)
        XCTAssertEqual(afterReset.inboundEvents, 0)
        XCTAssertEqual(afterReset.diskWriteCalls, 0)
        XCTAssertEqual(afterReset.diskWriteBytes, 0)
        XCTAssertEqual(afterReset.avatarTicks, 0)
        XCTAssertEqual(afterReset.markdownApplies, 0)
        XCTAssertEqual(afterReset.thermalTransitions, 0)
        XCTAssertEqual(afterReset.backgroundTransitions, 0)
    }

    func testRelayTransportDefaultAndAdaptivePingInterval() async throws {
        XCTAssertEqual(RelayTransport.defaultPingInterval, 25)

        let fake = PingCountingWebSocketTask()
        let transport = try RelayTransport(
            relay: relayBase,
            room: room,
            pingIntervalProvider: { 0.03 },
            makeTask: { _ in fake }
        )
        try await transport.connect(timeout: 1)

        try await Task.sleep(nanoseconds: 140_000_000)
        XCTAssertGreaterThanOrEqual(fake.pingCount, 2)
        transport.close()
    }
}

private final class WriteCounter: @unchecked Sendable {
    private let lock = NSLock()
    private var callsValue = 0
    private var bytesValue = 0

    var calls: Int {
        lock.lock()
        defer { lock.unlock() }
        return callsValue
    }

    var bytes: Int {
        lock.lock()
        defer { lock.unlock() }
        return bytesValue
    }

    func record(bytes: Int) {
        lock.lock()
        callsValue += 1
        bytesValue += bytes
        lock.unlock()
    }
}

private final class PingCountingWebSocketTask: RelayWebSocketTask, @unchecked Sendable {
    private let lock = NSLock()
    private var cancelled = false
    private var pings = 0

    var pingCount: Int {
        lock.lock()
        defer { lock.unlock() }
        return pings
    }

    func resume() {}

    func cancel(with closeCode: URLSessionWebSocketTask.CloseCode, reason: Data?) {
        lock.lock()
        cancelled = true
        lock.unlock()
    }

    func send(_ message: URLSessionWebSocketTask.Message) async throws {}

    func receive() async throws -> URLSessionWebSocketTask.Message {
        while true {
            lock.lock()
            let isCancelled = cancelled
            lock.unlock()
            if isCancelled {
                throw URLError(.cancelled)
            }
            try await Task.sleep(nanoseconds: 5_000_000)
        }
    }

    func sendPing(pongReceiveHandler: @escaping @Sendable (Error?) -> Void) {
        lock.lock()
        pings += 1
        lock.unlock()
        pongReceiveHandler(nil)
    }
}

private extension JSONDecoder {
    static var iso8601Decoder: JSONDecoder {
        let decoder = JSONDecoder()
        decoder.dateDecodingStrategy = .iso8601
        return decoder
    }
}
