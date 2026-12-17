import Darwin
import Foundation
import MetricKit
import os
import UIKit

/// Point-in-time process resource and wake/activity counters for the current
/// app run.
struct EnergyCountersSnapshot: Codable, Equatable, Sendable {
    let startedAt: Date
    let capturedAt: Date
    let uptimeSeconds: TimeInterval
    let processCPUTimeSeconds: Double
    let cpuDutyPercent: Double
    let residentMemoryMB: Double
    let thermalStateCode: String
    let thermalStateLabel: String
    let isLowPowerMode: Bool
    let powerTier: PowerTier
    let batteryLevelPercent: Int?

    let reconnectAttempts: Int
    let networkPings: Int
    let inboundEvents: Int
    let diskWriteCalls: Int
    let diskWriteBytes: Int
    let avatarTicks: Int
    let markdownApplies: Int
    let thermalTransitions: Int
    let backgroundTransitions: Int
}

/// Parsed summary of one daily `MXMetricPayload` delivered by MetricKit.
struct MetricKitReportSummary: Codable, Equatable, Identifiable, Sendable {
    let id: String
    let recordedAt: Date
    let timeSpanStart: Date?
    let timeSpanEnd: Date?
    let appVersion: String?
    let cumulativeCPUTimeSeconds: Double?
    let cumulativeGPUTimeSeconds: Double?
    let cumulativeForegroundTimeSeconds: Double?
    let cumulativeBackgroundTimeSeconds: Double?
    let cumulativeBackgroundAudioTimeSeconds: Double?
    let cumulativeLogicalWritesBytes: Double?
    let cellularDownBytes: Double?
    let cellularUpBytes: Double?
    let wifiDownBytes: Double?
    let wifiUpBytes: Double?
    let rawJSONFileName: String

    static func parse(jsonData: Data, recordedAt: Date, fileName: String) -> MetricKitReportSummary {
        let root = (try? JSONSerialization.jsonObject(with: jsonData)) as? [String: Any] ?? [:]

        let metaData = root["metaData"] as? [String: Any]
        let appVersion = (root["latestApplicationVersion"] as? String)
            ?? (root["applicationVersion"] as? String)
            ?? (metaData?["appBuildVersion"] as? String)

        let timeSpanStart = parseTimestamp(root["timeStampBegin"])
        let timeSpanEnd = parseTimestamp(root["timeStampEnd"])

        let cpuMetrics = root["cpuMetrics"] as? [String: Any]
        let gpuMetrics = root["gpuMetrics"] as? [String: Any]
        let appTimeMetrics = root["applicationTimeMetrics"] as? [String: Any]
        let diskMetrics = root["diskIOMetrics"] as? [String: Any]
        let networkMetrics = root["networkTransferMetrics"] as? [String: Any]

        return MetricKitReportSummary(
            id: fileName,
            recordedAt: recordedAt,
            timeSpanStart: timeSpanStart,
            timeSpanEnd: timeSpanEnd,
            appVersion: appVersion,
            cumulativeCPUTimeSeconds: parseDurationSeconds(cpuMetrics?["cumulativeCPUTime"]),
            cumulativeGPUTimeSeconds: parseDurationSeconds(gpuMetrics?["cumulativeGPUTime"]),
            cumulativeForegroundTimeSeconds: parseDurationSeconds(appTimeMetrics?["cumulativeForegroundTime"]),
            cumulativeBackgroundTimeSeconds: parseDurationSeconds(appTimeMetrics?["cumulativeBackgroundTime"]),
            cumulativeBackgroundAudioTimeSeconds: parseDurationSeconds(appTimeMetrics?["cumulativeBackgroundAudioTime"]),
            cumulativeLogicalWritesBytes: parseStorageBytes(diskMetrics?["cumulativeLogicalWrites"]),
            cellularDownBytes: parseStorageBytes(networkMetrics?["cumulativeCellularDownload"]),
            cellularUpBytes: parseStorageBytes(networkMetrics?["cumulativeCellularUpload"]),
            wifiDownBytes: parseStorageBytes(networkMetrics?["cumulativeWifiDownload"]),
            wifiUpBytes: parseStorageBytes(networkMetrics?["cumulativeWifiUpload"]),
            rawJSONFileName: fileName
        )
    }

    private static func parseTimestamp(_ raw: Any?) -> Date? {
        guard let text = raw as? String, !text.isEmpty else { return nil }
        let isoFraction = ISO8601DateFormatter()
        isoFraction.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        if let date = isoFraction.date(from: text) { return date }

        let isoPlain = ISO8601DateFormatter()
        isoPlain.formatOptions = [.withInternetDateTime]
        if let date = isoPlain.date(from: text) { return date }

        let formats = [
            "yyyy-MM-dd HH:mm:ss Z",
            "yyyy-MM-dd HH:mm:ss z",
            "yyyy-MM-dd'T'HH:mm:ssZ",
            "yyyy-MM-dd HH:mm:ss",
        ]
        for format in formats {
            let formatter = DateFormatter()
            formatter.locale = Locale(identifier: "en_US_POSIX")
            formatter.timeZone = TimeZone(secondsFromGMT: 0)
            formatter.dateFormat = format
            if let date = formatter.date(from: text) {
                return date
            }
        }
        return nil
    }

    private static func parseDurationSeconds(_ raw: Any?) -> Double? {
        if let number = raw as? NSNumber {
            return number.doubleValue
        }
        guard let text = raw as? String,
              let (value, unit) = splitValueAndUnit(text) else {
            return nil
        }
        switch unit.lowercased() {
        case "s", "sec", "secs", "second", "seconds":
            return value
        case "ms", "msec", "millisecond", "milliseconds":
            return value / 1_000.0
        case "us", "µs", "usec", "microsecond", "microseconds":
            return value / 1_000_000.0
        case "min", "mins", "minute", "minutes":
            return value * 60.0
        case "hr", "hrs", "h", "hour", "hours":
            return value * 3_600.0
        default:
            return nil
        }
    }

    private static func parseStorageBytes(_ raw: Any?) -> Double? {
        if let number = raw as? NSNumber {
            return number.doubleValue
        }
        guard let text = raw as? String,
              let (value, unit) = splitValueAndUnit(text) else {
            return nil
        }
        switch unit.lowercased() {
        case "b", "byte", "bytes":
            return value
        case "kb", "kilobyte", "kilobytes":
            return value * 1_000.0
        case "kib", "kibibyte", "kibibytes":
            return value * 1_024.0
        case "mb", "megabyte", "megabytes":
            return value * 1_000_000.0
        case "mib", "mebibyte", "mebibytes":
            return value * 1_048_576.0
        case "gb", "gigabyte", "gigabytes":
            return value * 1_000_000_000.0
        case "gib", "gibibyte", "gibibytes":
            return value * 1_073_741_824.0
        default:
            return nil
        }
    }

    private static func splitValueAndUnit(_ text: String) -> (Double, String)? {
        let trimmed = text.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return nil }
        let parts = trimmed.split(whereSeparator: \.isWhitespace)
        guard let first = parts.first,
              let value = Double(String(first).replacingOccurrences(of: ",", with: "")) else {
            return nil
        }
        let unit = parts.dropFirst().joined(separator: " ")
        return unit.isEmpty ? (value, "s") : (value, unit)
    }
}

struct EnergyExportBundle: Codable, Sendable {
    let exportedAt: Date
    let appVersion: String
    let session: EnergyCountersSnapshot
    let metricKitReports: [MetricKitReportSummary]
}

/// Persists raw Apple MetricKit JSON payloads under `Documents/metrics/` (up to
/// `maxReports`) so both the in-app diagnostics sheet and `devicectl` pulls
/// can inspect 24-hour energy summaries.
final class EnergyMetricsStore: @unchecked Sendable {
    let directory: URL
    let maxReports: Int

    private let queue = DispatchQueue(label: "dev.jijm.mobile.energy.store", qos: .utility)
    private let lock = NSLock()
    private var sequence = 0

    init(
        directory: URL = EnergyMetricsStore.defaultDirectory(),
        maxReports: Int = 14
    ) {
        self.directory = directory
        self.maxReports = max(1, maxReports)
    }

    static func defaultDirectory() -> URL {
        let documents = FileManager.default.urls(
            for: .documentDirectory,
            in: .userDomainMask
        ).first ?? FileManager.default.temporaryDirectory
        return documents.appendingPathComponent("metrics", isDirectory: true)
    }

    func savePayloadJSON(_ data: Data, recordedAt: Date = Date()) throws -> MetricKitReportSummary {
        let fileName = makeFileName(recordedAt: recordedAt)
        return try queue.sync {
            let fm = FileManager.default
            try fm.createDirectory(at: directory, withIntermediateDirectories: true)
            let fileURL = directory.appendingPathComponent(fileName, isDirectory: false)
            try data.write(to: fileURL, options: .atomic)
            pruneExcessFiles(fm: fm)
            return MetricKitReportSummary.parse(
                jsonData: data,
                recordedAt: recordedAt,
                fileName: fileName
            )
        }
    }

    func loadReports() -> [MetricKitReportSummary] {
        queue.sync {
            let fm = FileManager.default
            guard let urls = try? fm.contentsOfDirectory(
                at: directory,
                includingPropertiesForKeys: [.creationDateKey],
                options: [.skipsHiddenFiles]
            ) else {
                return []
            }
            let jsonFiles = urls
                .filter { $0.lastPathComponent.hasPrefix("metrickit-") && $0.pathExtension == "json" }
                .sorted { $0.lastPathComponent > $1.lastPathComponent }

            return jsonFiles.compactMap { url in
                guard let data = try? Data(contentsOf: url) else { return nil }
                let fileName = url.lastPathComponent
                let parsedDate = parseFileDate(from: fileName)
                    ?? (try? url.resourceValues(forKeys: [.creationDateKey]).creationDate)
                    ?? Date.distantPast
                return MetricKitReportSummary.parse(
                    jsonData: data,
                    recordedAt: parsedDate,
                    fileName: fileName
                )
            }
        }
    }

    private func pruneExcessFiles(fm: FileManager) {
        guard let urls = try? fm.contentsOfDirectory(
            at: directory,
            includingPropertiesForKeys: nil,
            options: [.skipsHiddenFiles]
        ) else {
            return
        }
        let sorted = urls
            .filter { $0.lastPathComponent.hasPrefix("metrickit-") && $0.pathExtension == "json" }
            .sorted { $0.lastPathComponent < $1.lastPathComponent }
        let excess = sorted.count - maxReports
        guard excess > 0 else { return }
        for url in sorted.prefix(excess) {
            try? fm.removeItem(at: url)
        }
    }

    private func makeFileName(recordedAt: Date) -> String {
        lock.lock()
        sequence = (sequence + 1) % 10_000
        let seq = sequence
        lock.unlock()

        let formatter = DateFormatter()
        formatter.locale = Locale(identifier: "en_US_POSIX")
        formatter.timeZone = TimeZone(secondsFromGMT: 0)
        formatter.dateFormat = "yyyyMMdd-HHmmss-SSS"
        let stamp = formatter.string(from: recordedAt)
        let shortID = String(UUID().uuidString.prefix(6)).lowercased()
        return String(format: "metrickit-%@-%04d-%@.json", stamp, seq, shortID)
    }

    private func parseFileDate(from fileName: String) -> Date? {
        guard fileName.hasPrefix("metrickit-") else { return nil }
        let body = String(fileName.dropFirst("metrickit-".count))
        let components = body.split(separator: "-")
        guard components.count >= 3 else { return nil }
        let stamp = "\(components[0])-\(components[1])-\(components[2])"
        let formatter = DateFormatter()
        formatter.locale = Locale(identifier: "en_US_POSIX")
        formatter.timeZone = TimeZone(secondsFromGMT: 0)
        formatter.dateFormat = "yyyyMMdd-HHmmss-SSS"
        return formatter.date(from: stamp)
    }
}

/// Process-wide energy telemetry, MetricKit subscriber, and opt-in `-jijmEnergyTrace`
/// sampler (`subsystem="dev.jijm.mobile", category="energy"`).
final class EnergyMonitor: NSObject, MXMetricManagerSubscriber, @unchecked Sendable {
    static let shared = EnergyMonitor()
    static let traceEnabled = ProcessInfo.processInfo.arguments.contains("-jijmEnergyTrace")
    static let subsystem = "dev.jijm.mobile"
    static let category = "energy"

    private struct CountersState {
        var startedAt: Date
        var startUptime: TimeInterval
        var baselineCPUTimeSeconds: Double
        var reconnectAttempts = 0
        var networkPings = 0
        var inboundEvents = 0
        var diskWriteCalls = 0
        var diskWriteBytes = 0
        var avatarTicks = 0
        var markdownApplies = 0
        var thermalTransitions = 0
        var backgroundTransitions = 0
    }

    private let store: EnergyMetricsStore
    private let lock = NSLock()
    private let logger = Logger(subsystem: subsystem, category: category)
    private let traceQueue = DispatchQueue(label: "dev.jijm.mobile.energy.trace", qos: .utility)
    private let traceFileURL = (FileManager.default.urls(for: .documentDirectory, in: .userDomainMask).first
        ?? FileManager.default.temporaryDirectory).appendingPathComponent("energy-trace.log")
    private static let maxTraceFileBytes = 512 * 1024
    private var state: CountersState
    private var started = false
    private var traceTimer: DispatchSourceTimer?

    init(store: EnergyMetricsStore = EnergyMetricsStore()) {
        self.store = store
        self.state = CountersState(
            startedAt: Date(),
            startUptime: ProcessInfo.processInfo.systemUptime,
            baselineCPUTimeSeconds: Self.currentProcessCPUTime()
        )
        super.init()
    }

    func start() {
        let shouldStartTrace: Bool
        lock.lock()
        if started {
            lock.unlock()
            return
        }
        started = true
        shouldStartTrace = Self.traceEnabled
        lock.unlock()

        MXMetricManager.shared.add(self)
        if shouldStartTrace {
            startTraceTimer()
            emitTraceSample(reason: "launch")
        }
    }

    func recordReconnectAttempt() {
        lock.lock()
        state.reconnectAttempts += 1
        lock.unlock()
    }

    func recordNetworkPing() {
        lock.lock()
        state.networkPings += 1
        lock.unlock()
    }

    func recordInboundEvent() {
        lock.lock()
        state.inboundEvents += 1
        lock.unlock()
    }

    func recordDiskWrite(bytes: Int) {
        lock.lock()
        state.diskWriteCalls += 1
        state.diskWriteBytes += max(0, bytes)
        lock.unlock()
    }

    func recordAvatarTick() {
        lock.lock()
        state.avatarTicks += 1
        lock.unlock()
    }

    func recordMarkdownApply() {
        lock.lock()
        state.markdownApplies += 1
        lock.unlock()
    }

    func recordThermalTransition() {
        lock.lock()
        state.thermalTransitions += 1
        lock.unlock()
    }

    func recordBackgroundTransition() {
        lock.lock()
        state.backgroundTransitions += 1
        lock.unlock()
    }

    func snapshot(batteryLevelPercent: Int? = nil) -> EnergyCountersSnapshot {
        let now = Date()
        let currentUptime = ProcessInfo.processInfo.systemUptime
        let totalCPU = Self.currentProcessCPUTime()
        let rssMB = Self.currentResidentMemoryMB()
        let info = ProcessInfo.processInfo
        let thermal = info.thermalState
        let lowPower = info.isLowPowerModeEnabled
        let tier = PowerTier(isLowPowerMode: lowPower, thermalState: thermal)

        lock.lock()
        let current = state
        lock.unlock()

        let elapsed = max(0, currentUptime - current.startUptime)
        let cpuDelta = max(0, totalCPU - current.baselineCPUTimeSeconds)
        let duty = elapsed > 0.001 ? (cpuDelta / elapsed) * 100.0 : 0

        return EnergyCountersSnapshot(
            startedAt: current.startedAt,
            capturedAt: now,
            uptimeSeconds: elapsed,
            processCPUTimeSeconds: cpuDelta,
            cpuDutyPercent: duty,
            residentMemoryMB: rssMB,
            thermalStateCode: ThermalStateLabel.code(for: thermal),
            thermalStateLabel: ThermalStateLabel.displayLabel(for: thermal),
            isLowPowerMode: lowPower,
            powerTier: tier,
            batteryLevelPercent: batteryLevelPercent,
            reconnectAttempts: current.reconnectAttempts,
            networkPings: current.networkPings,
            inboundEvents: current.inboundEvents,
            diskWriteCalls: current.diskWriteCalls,
            diskWriteBytes: current.diskWriteBytes,
            avatarTicks: current.avatarTicks,
            markdownApplies: current.markdownApplies,
            thermalTransitions: current.thermalTransitions,
            backgroundTransitions: current.backgroundTransitions
        )
    }

    func resetSession() {
        let now = Date()
        let uptime = ProcessInfo.processInfo.systemUptime
        let cpu = Self.currentProcessCPUTime()
        lock.lock()
        state = CountersState(
            startedAt: now,
            startUptime: uptime,
            baselineCPUTimeSeconds: cpu
        )
        lock.unlock()
    }

    func reports() async -> [MetricKitReportSummary] {
        await withCheckedContinuation { continuation in
            DispatchQueue.global(qos: .utility).async { [store] in
                continuation.resume(returning: store.loadReports())
            }
        }
    }

    func exportJSON(appVersion: String, batteryLevelPercent: Int? = nil) async throws -> Data {
        let current = snapshot(batteryLevelPercent: batteryLevelPercent)
        let savedReports = await reports()
        let bundle = EnergyExportBundle(
            exportedAt: Date(),
            appVersion: appVersion,
            session: current,
            metricKitReports: savedReports
        )
        let encoder = JSONEncoder()
        encoder.outputFormatting = [.prettyPrinted, .sortedKeys]
        encoder.dateEncodingStrategy = .iso8601
        return try encoder.encode(bundle)
    }

    func emitTraceSample(reason: String = "periodic") {
        guard Self.traceEnabled else { return }
        let snap = snapshot()
        let line = String(
            format: "ENERGY sample reason=%@ uptime_s=%.2f cpu_s=%.4f cpu_pct=%.2f rss_mb=%.2f tier=%@ thermal=%@ low_power=%@ reconnects=%d pings=%d inbound=%d disk_calls=%d disk_bytes=%d avatar_ticks=%d md_applies=%d thermal_tx=%d bg_tx=%d",
            reason,
            snap.uptimeSeconds,
            snap.processCPUTimeSeconds,
            snap.cpuDutyPercent,
            snap.residentMemoryMB,
            snap.powerTier.rawValue,
            snap.thermalStateCode,
            snap.isLowPowerMode ? "true" : "false",
            snap.reconnectAttempts,
            snap.networkPings,
            snap.inboundEvents,
            snap.diskWriteCalls,
            snap.diskWriteBytes,
            snap.avatarTicks,
            snap.markdownApplies,
            snap.thermalTransitions,
            snap.backgroundTransitions
        )
        logger.notice("\(line, privacy: .public)")
        let traceLine = line
        traceQueue.async { [traceFileURL] in
            Self.appendTraceLine(traceLine, to: traceFileURL)
        }
    }

    /// The `-jijmEnergyTrace` samples are also kept in Documents so a connected
    /// device can be measured with `devicectl device copy from` when system
    /// log collection needs root. Only explicit trace launches write this file.
    private static func appendTraceLine(_ line: String, to url: URL) {
        guard let data = (line + "\n").data(using: .utf8) else { return }
        let fm = FileManager.default
        do {
            if let size = (try? fm.attributesOfItem(atPath: url.path)[.size]) as? NSNumber,
               size.intValue + data.count > maxTraceFileBytes {
                let previous = url.deletingLastPathComponent()
                    .appendingPathComponent("energy-trace.previous.log")
                try? fm.removeItem(at: previous)
                try? fm.moveItem(at: url, to: previous)
            }
            if !fm.fileExists(atPath: url.path) {
                fm.createFile(atPath: url.path, contents: nil)
            }
            let handle = try FileHandle(forWritingTo: url)
            defer { try? handle.close() }
            try handle.seekToEnd()
            try handle.write(contentsOf: data)
        } catch {
            // Tracing must never disturb the app; the os_log line still exists.
        }
    }

    // MARK: - MXMetricManagerSubscriber

    func didReceive(_ payloads: [MXMetricPayload]) {
        for payload in payloads {
            let data = payload.jsonRepresentation()
            do {
                let summary = try store.savePayloadJSON(data)
                let cpuText = summary.cumulativeCPUTimeSeconds.map { String(format: "%.1fs", $0) } ?? "n/a"
                let writesText = summary.cumulativeLogicalWritesBytes.map { String(format: "%.0fB", $0) } ?? "n/a"
                logger.notice("ENERGY metrickit saved=\(summary.rawJSONFileName, privacy: .public) cpu=\(cpuText, privacy: .public) writes=\(writesText, privacy: .public)")
                ConnectionLog.shared.info("metrickit payload saved file=\(summary.rawJSONFileName) cpu=\(cpuText) writes=\(writesText)")
            } catch {
                logger.error("ENERGY metrickit save failed error=\(String(describing: error), privacy: .public)")
                ConnectionLog.shared.error("metrickit payload save failed error=\(String(describing: error))")
            }
        }
    }

    // MARK: - Process Metrics

    @MainActor
    static func readBatteryLevelPercent() -> Int? {
        let device = UIDevice.current
        let wasEnabled = device.isBatteryMonitoringEnabled
        if !wasEnabled {
            device.isBatteryMonitoringEnabled = true
        }
        defer {
            if !wasEnabled {
                device.isBatteryMonitoringEnabled = false
            }
        }
        let level = device.batteryLevel
        guard level >= 0 else { return nil }
        return Int((level * 100).rounded())
    }

    private func startTraceTimer() {
        let timer = DispatchSource.makeTimerSource(queue: traceQueue)
        timer.schedule(deadline: .now() + .seconds(5), repeating: .seconds(5))
        timer.setEventHandler { [weak self] in
            self?.emitTraceSample(reason: "periodic")
        }
        lock.lock()
        traceTimer?.cancel()
        traceTimer = timer
        lock.unlock()
        timer.resume()
    }

    private static func currentProcessCPUTime() -> Double {
        var usage = rusage()
        guard getrusage(RUSAGE_SELF, &usage) == 0 else { return 0 }
        let user = Double(usage.ru_utime.tv_sec) + Double(usage.ru_utime.tv_usec) / 1_000_000.0
        let sys = Double(usage.ru_stime.tv_sec) + Double(usage.ru_stime.tv_usec) / 1_000_000.0
        return user + sys
    }

    private static func currentResidentMemoryMB() -> Double {
        var info = mach_task_basic_info()
        var count = mach_msg_type_number_t(
            MemoryLayout<mach_task_basic_info>.size / MemoryLayout<natural_t>.size
        )
        let status = withUnsafeMutablePointer(to: &info) { pointer in
            pointer.withMemoryRebound(to: integer_t.self, capacity: Int(count)) { intPointer in
                task_info(
                    mach_task_self_,
                    task_flavor_t(MACH_TASK_BASIC_INFO),
                    intPointer,
                    &count
                )
            }
        }
        guard status == KERN_SUCCESS else { return 0 }
        return Double(info.resident_size) / (1024.0 * 1024.0)
    }
}
