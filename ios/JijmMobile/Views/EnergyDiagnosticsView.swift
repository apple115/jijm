import SwiftUI
import UniformTypeIdentifiers

struct EnergyDiagnosticsView: View {
    let appVersion: String

    @Environment(\.dismiss) private var dismiss
    @State private var snapshot: EnergyCountersSnapshot?
    @State private var reports: [MetricKitReportSummary] = []
    @State private var loading = false
    @State private var exporting = false
    @State private var exportDocument: EnergyJSONDocument?
    @State private var errorMessage: String?

    var body: some View {
        NavigationStack {
            ScrollView {
                VStack(alignment: .leading, spacing: 18) {
                    section("当前会话")
                    sessionCard

                    section("系统 24h 报告（MetricKit）")
                    metricKitSection
                }
                .padding(.horizontal, 16)
                .padding(.top, 12)
                .padding(.bottom, 24)
            }
            .background(Theme.background.ignoresSafeArea())
            .navigationTitle("能耗与诊断")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .principal) {
                    Text("能耗与诊断")
                        .font(Theme.text(15, weight: .semibold))
                        .foregroundStyle(Theme.text)
                        .accessibilityIdentifier("energy.title")
                }
                ToolbarItem(placement: .cancellationAction) {
                    Button("关闭") { dismiss() }
                }
                ToolbarItemGroup(placement: .primaryAction) {
                    Button("刷新", systemImage: "arrow.clockwise") {
                        Task { await reload() }
                    }
                    .disabled(loading)
                    .accessibilityIdentifier("energy.refresh")

                    Button("重置计数", systemImage: "arrow.counterclockwise") {
                        EnergyMonitor.shared.resetSession()
                        Task { await reload() }
                    }
                    .disabled(loading)
                    .accessibilityIdentifier("energy.reset")

                    Button("导出", systemImage: "square.and.arrow.up") {
                        Task { await prepareExport() }
                    }
                    .disabled(loading)
                    .accessibilityIdentifier("energy.export")
                }
            }
            .task {
                await reload()
            }
            .fileExporter(
                isPresented: $exporting,
                document: exportDocument,
                contentType: .json,
                defaultFilename: "jijm-energy-report"
            ) { result in
                if case .failure = result {
                    errorMessage = "导出能耗报告失败"
                }
            }
            .alert("能耗与诊断", isPresented: Binding(
                get: { errorMessage != nil },
                set: { if !$0 { errorMessage = nil } }
            )) {
                Button("好", role: .cancel) {}
            } message: {
                Text(errorMessage ?? "")
            }
        }
    }

    private func section(_ title: String) -> some View {
        Text(title)
            .font(Theme.text(11.5, weight: .semibold))
            .tracking(0.3)
            .foregroundStyle(Theme.faint)
            .padding(.leading, 2)
    }

    @ViewBuilder
    private var sessionCard: some View {
        if let snapshot {
            PanelCard {
                VStack(spacing: 0) {
                    metricRow("运行档位", snapshot.powerTier.label, identifier: "energy.tier")
                    Hairline().padding(.leading, 14)
                    metricRow("热状态", snapshot.thermalStateLabel, identifier: "energy.thermal")
                    Hairline().padding(.leading, 14)
                    metricRow("低电量模式", snapshot.isLowPowerMode ? "开启" : "关闭")
                    if let battery = snapshot.batteryLevelPercent {
                        Hairline().padding(.leading, 14)
                        metricRow("当前电量", "\(battery)%", mono: true)
                    }
                    Hairline().padding(.leading, 14)
                    metricRow("会话时长", formatDuration(snapshot.uptimeSeconds), mono: true)
                    Hairline().padding(.leading, 14)
                    metricRow(
                        "进程 CPU",
                        String(format: "%.2fs · %.1f%%", snapshot.processCPUTimeSeconds, snapshot.cpuDutyPercent),
                        mono: true,
                        identifier: "energy.cpu"
                    )
                    Hairline().padding(.leading, 14)
                    metricRow(
                        "常驻内存",
                        String(format: "%.1f MB", snapshot.residentMemoryMB),
                        mono: true
                    )
                    Hairline().padding(.leading, 14)
                    metricRow("重连次数", "\(snapshot.reconnectAttempts)", mono: true)
                    Hairline().padding(.leading, 14)
                    metricRow("保活 / 探测 Ping", "\(snapshot.networkPings)", mono: true)
                    Hairline().padding(.leading, 14)
                    metricRow("收包事件", "\(snapshot.inboundEvents)", mono: true)
                    Hairline().padding(.leading, 14)
                    metricRow(
                        "写盘次数与流量",
                        "\(snapshot.diskWriteCalls) 次 · \(formatBytes(Double(snapshot.diskWriteBytes)))",
                        mono: true,
                        identifier: "energy.disk"
                    )
                    Hairline().padding(.leading, 14)
                    metricRow("头像动画帧数", "\(snapshot.avatarTicks)", mono: true, identifier: "energy.avatarTicks")
                    Hairline().padding(.leading, 14)
                    metricRow("Markdown 渲染次数", "\(snapshot.markdownApplies)", mono: true)
                }
            }
        } else {
            PanelCard {
                HStack(spacing: 10) {
                    ProgressView()
                        .controlSize(.mini)
                    Text("正在读取会话指标…")
                        .font(Theme.text(13))
                        .foregroundStyle(Theme.muted)
                    Spacer()
                }
                .padding(14)
            }
        }
    }

    @ViewBuilder
    private var metricKitSection: some View {
        if reports.isEmpty {
            PanelCard {
                VStack(alignment: .leading, spacing: 6) {
                    Text("暂无系统 24 小时报告")
                        .font(Theme.text(14, weight: .medium))
                        .foregroundStyle(Theme.text)
                    Text("Apple MetricKit 会在真机使用约 24 小时后自动投递能耗报告并保存在本地；在 Xcode 真机调试中也可通过 Debug → Simulate MetricKit Payloads 立即触发测试。")
                        .font(Theme.text(12))
                        .foregroundStyle(Theme.faint)
                        .fixedSize(horizontal: false, vertical: true)
                }
                .frame(maxWidth: .infinity, alignment: .leading)
                .padding(14)
                .accessibilityIdentifier("energy.metrickit.empty")
            }
        } else {
            VStack(spacing: 12) {
                ForEach(reports) { report in
                    reportCard(report)
                }
            }
        }
    }

    private func reportCard(_ report: MetricKitReportSummary) -> some View {
        PanelCard {
            VStack(spacing: 0) {
                metricRow("记录时间", formatDate(report.recordedAt), mono: true)
                if let version = report.appVersion, !version.isEmpty {
                    Hairline().padding(.leading, 14)
                    metricRow("版本", version, mono: true)
                }
                if let start = report.timeSpanStart, let end = report.timeSpanEnd {
                    Hairline().padding(.leading, 14)
                    metricRow("统计区间", "\(formatShortTime(start)) – \(formatShortTime(end))", mono: true)
                }
                if let cpu = report.cumulativeCPUTimeSeconds {
                    Hairline().padding(.leading, 14)
                    metricRow("累计 CPU", formatDuration(cpu), mono: true)
                }
                if let gpu = report.cumulativeGPUTimeSeconds {
                    Hairline().padding(.leading, 14)
                    metricRow("累计 GPU", formatDuration(gpu), mono: true)
                }
                if let fg = report.cumulativeForegroundTimeSeconds {
                    Hairline().padding(.leading, 14)
                    metricRow("前台时长", formatDuration(fg), mono: true)
                }
                if let bg = report.cumulativeBackgroundTimeSeconds {
                    Hairline().padding(.leading, 14)
                    metricRow("后台时长", formatDuration(bg), mono: true)
                }
                if let audio = report.cumulativeBackgroundAudioTimeSeconds, audio > 0 {
                    Hairline().padding(.leading, 14)
                    metricRow("后台音频时长", formatDuration(audio), mono: true)
                }
                if let writes = report.cumulativeLogicalWritesBytes {
                    Hairline().padding(.leading, 14)
                    metricRow("逻辑写盘", formatBytes(writes), mono: true)
                }
                let cellTotal = (report.cellularDownBytes ?? 0) + (report.cellularUpBytes ?? 0)
                if report.cellularDownBytes != nil || report.cellularUpBytes != nil {
                    Hairline().padding(.leading, 14)
                    metricRow("蜂窝流量", formatBytes(cellTotal), mono: true)
                }
                let wifiTotal = (report.wifiDownBytes ?? 0) + (report.wifiUpBytes ?? 0)
                if report.wifiDownBytes != nil || report.wifiUpBytes != nil {
                    Hairline().padding(.leading, 14)
                    metricRow("Wi-Fi 流量", formatBytes(wifiTotal), mono: true)
                }
            }
        }
    }

    private func metricRow(
        _ key: String,
        _ value: String,
        mono: Bool = false,
        identifier: String? = nil
    ) -> some View {
        HStack(spacing: 12) {
            Text(key)
                .font(Theme.text(13.5))
                .foregroundStyle(Theme.muted)

            Spacer(minLength: 8)

            Text(value)
                .font(mono ? Theme.mono(12.5) : Theme.text(13))
                .foregroundStyle(Theme.text)
                .multilineTextAlignment(.trailing)
                .ifLet(identifier) { view, id in
                    view.accessibilityIdentifier(id)
                }
        }
        .padding(.horizontal, 14)
        .frame(minHeight: 42)
    }

    private func reload() async {
        guard !loading else { return }
        loading = true
        defer { loading = false }
        let battery = EnergyMonitor.readBatteryLevelPercent()
        snapshot = EnergyMonitor.shared.snapshot(batteryLevelPercent: battery)
        reports = await EnergyMonitor.shared.reports()
    }

    private func prepareExport() async {
        do {
            let battery = EnergyMonitor.readBatteryLevelPercent()
            let data = try await EnergyMonitor.shared.exportJSON(
                appVersion: appVersion,
                batteryLevelPercent: battery
            )
            exportDocument = EnergyJSONDocument(data: data)
            exporting = true
        } catch {
            errorMessage = "生成能耗报告失败"
        }
    }

    private func formatDuration(_ seconds: TimeInterval) -> String {
        if seconds < 60 {
            return String(format: "%.1fs", seconds)
        }
        let total = Int(seconds.rounded())
        let hours = total / 3600
        let minutes = (total % 3600) / 60
        let secs = total % 60
        if hours > 0 {
            return "\(hours)h \(minutes)m"
        }
        return "\(minutes)m \(secs)s"
    }

    private func formatBytes(_ bytes: Double) -> String {
        if bytes < 1_024 {
            return String(format: "%.0f B", bytes)
        }
        if bytes < 1_048_576 {
            return String(format: "%.1f KB", bytes / 1_024.0)
        }
        if bytes < 1_073_741_824 {
            return String(format: "%.1f MB", bytes / 1_048_576.0)
        }
        return String(format: "%.2f GB", bytes / 1_073_741_824.0)
    }

    private func formatDate(_ date: Date) -> String {
        let formatter = DateFormatter()
        formatter.locale = Locale(identifier: "en_US_POSIX")
        formatter.dateFormat = "yyyy-MM-dd HH:mm"
        return formatter.string(from: date)
    }

    private func formatShortTime(_ date: Date) -> String {
        let formatter = DateFormatter()
        formatter.locale = Locale(identifier: "en_US_POSIX")
        formatter.dateFormat = "MM-dd HH:mm"
        return formatter.string(from: date)
    }
}

private extension View {
    @ViewBuilder
    func ifLet<T, Content: View>(_ value: T?, transform: (Self, T) -> Content) -> some View {
        if let value {
            transform(self, value)
        } else {
            self
        }
    }
}

private struct EnergyJSONDocument: FileDocument {
    static var readableContentTypes: [UTType] { [.json] }
    let data: Data

    init(data: Data) {
        self.data = data
    }

    init(configuration: ReadConfiguration) throws {
        guard let data = configuration.file.regularFileContents else {
            throw CocoaError(.fileReadCorruptFile)
        }
        self.data = data
    }

    func fileWrapper(configuration: WriteConfiguration) throws -> FileWrapper {
        FileWrapper(regularFileWithContents: data)
    }
}
