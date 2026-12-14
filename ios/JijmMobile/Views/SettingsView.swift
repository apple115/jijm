import Speech
import SwiftUI
import UIKit
import UniformTypeIdentifiers
import UserNotifications

struct SettingsView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.openURL) private var openURL
    @Environment(\.scenePhase) private var scenePhase
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    var onBack: (() -> Void)? = nil
    @AppStorage("jijm.appearance") private var appearance: AppearanceMode = .system
    @AppStorage(DictationLanguage.storageKey) private var dictationLanguage =
        DictationLanguage.keyboard.rawValue
    @AppStorage(AppModel.notificationsKey) private var notificationsEnabled = false

    @State private var showConnection = false
    @State private var showConnectionLog = false
    @State private var showEnergyDiagnostics = false
    @State private var hostToRemove: HostEntry?
    @State private var hostToReset: HostEntry?
    @State private var notificationAuthorization: UNAuthorizationStatus = .notDetermined
    @State private var notificationRequestInFlight = false

    var body: some View {
        VStack(spacing: 0) {
            header

            ScrollView {
                VStack(alignment: .leading, spacing: 18) {
                    section("连接")
                    connectionCard

                    section("Tailscale")
                    tailscaleCard

                    section("外观")
                    appearanceCard

                    section("语音输入")
                    dictationCard

                    section("通知")
                    notificationCard

                    section("关于")
                    aboutCard
                }
                .padding(.horizontal, 16)
                .padding(.top, 8)
                .padding(.bottom, 24)
            }
        }
        .background(Theme.background.ignoresSafeArea())
        .jijmInteractiveBack(isEnabled: onBack != nil)
        .toolbar(.hidden, for: .navigationBar)
        .task {
            await refreshNotificationAuthorization()
        }
        .onChange(of: scenePhase) { _, phase in
            guard phase == .active else { return }
            // The person may have changed permission in the system settings.
            Task { await refreshNotificationAuthorization() }
        }
        .onChange(of: EmbeddedTailscale.shared.state) { _, state in
            if case .authorizing(let url) = state, scenePhase == .active {
                openURL(url)
            }
        }
        .fullScreenCover(isPresented: $showConnection) {
            ConnectionView()
                .jijmNoticeBanner()
        }
        .sheet(isPresented: $showConnectionLog) {
            ConnectionLogView()
        }
        .sheet(isPresented: $showEnergyDiagnostics) {
            EnergyDiagnosticsView(appVersion: model.appVersionText)
        }
        .confirmationDialog(
            "移除这台 host？",
            isPresented: Binding(
                get: { hostToRemove != nil },
                set: { if !$0 { hostToRemove = nil } }
            ),
            titleVisibility: .visible,
            presenting: hostToRemove
        ) { host in
            Button("移除 host", role: .destructive) {
                hostToRemove = nil
                Haptics.warning()
                Task { await model.removeHost(id: host.id) }
            }
            Button("保留", role: .cancel) { hostToRemove = nil }
        } message: { host in
            Text("将删除与 \(host.name) 的配对凭据；手机上的对话仍可离线阅读，重新连接需要再次配对。")
        }
        .alert(
            "用 \(hostToReset?.name ?? "") 的工作区重新开始？",
            isPresented: Binding(
                get: { hostToReset != nil },
                set: { if !$0 { hostToReset = nil } }
            ),
            presenting: hostToReset
        ) { host in
            Button("重新开始", role: .destructive) {
                hostToReset = nil
                Haptics.warning()
                Task { await model.resetLocalWorkspace(forHost: host.id) }
            }
            .accessibilityIdentifier("settings.host.reset.confirm")
            Button("取消", role: .cancel) { hostToReset = nil }
        } message: { _ in
            Text("将删除本机上的对话与项目，再从这台 host 重新同步；本机未同步的内容也会移除。对话与项目记录会先备份，但不再在 app 里显示。其他 host 上的数据不受影响。")
        }
    }

    private var header: some View {
        HStack(spacing: 4) {
            if let onBack {
                Button(action: onBack) {
                    Image(systemName: "chevron.left")
                        .font(.system(size: 17, weight: .medium))
                        .foregroundStyle(Theme.muted)
                        .frame(width: 44, height: 44)
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityIdentifier("settings.back")
                .accessibilityLabel("返回")
            }

            Text("设置")
                .font(Theme.text(15, weight: .semibold))
                .foregroundStyle(Theme.text)
                .accessibilityIdentifier("settings.title")

            Spacer()
        }
        .padding(.leading, onBack == nil ? 16 : 4)
        .padding(.trailing, 16)
        .frame(height: onBack == nil ? 44 : 52)
    }

    private func section(_ title: String) -> some View {
        Text(title)
            .font(Theme.text(11.5, weight: .semibold))
            .tracking(0.3)
            .foregroundStyle(Theme.faint)
            .padding(.leading, 2)
            .accessibilityIdentifier("settings.section.\(title)")
    }

    // MARK: - Connection

    private var connectionCard: some View {
        PanelCard {
            VStack(spacing: 0) {
                if model.hostEntries.isEmpty {
                    unpairedRow
                    Hairline().padding(.leading, 14)
                    emptyHostsRow
                } else {
                    ForEach(Array(model.hostEntries.enumerated()), id: \.element.id) { index, host in
                        VStack(spacing: 0) {
                            if index > 0 {
                                Hairline().padding(.leading, 14)
                            }
                            hostRow(host)
                        }
                        .transition(ListExitMotion.rowTransition(reduceMotion: reduceMotion))
                    }
                }

                if model.pairingInFlight {
                    Hairline().padding(.leading, 14)
                    pairingRow
                }

                if let pairing = model.pairing {
                    if let server = serverEndpoint(pairing) {
                        Hairline().padding(.leading, 14)
                        infoRow(
                            "服务器",
                            server,
                            mono: true,
                            identifier: "settings.connection.server"
                        )
                    }
                    if let path = model.connectionPath {
                        Hairline().padding(.leading, 14)
                        infoRow(
                            "路径",
                            path.displayLabel,
                            identifier: "settings.connection.path"
                        )
                    }
                    Hairline().padding(.leading, 14)
                    infoRow("最近同步", lastSyncText, identifier: "settings.connection.sync")
                }

                if let serverVersion = model.serverVersion {
                    Hairline().padding(.leading, 14)
                    infoRow(
                        "电脑版本",
                        serverVersion,
                        mono: true,
                        identifier: "settings.connection.desktopVersion"
                    )
                }

                Hairline()
                actionsRow
                Hairline().padding(.leading, 14)
                Button {
                    showConnectionLog = true
                } label: {
                    HStack {
                        Text("连接日志")
                            .font(Theme.text(14))
                            .foregroundStyle(Theme.text)
                        Spacer()
                        Image(systemName: "chevron.right")
                            .font(.system(size: 12, weight: .semibold))
                            .foregroundStyle(Theme.faint)
                    }
                    .padding(.horizontal, 14)
                    .frame(minHeight: 44)
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityIdentifier("settings.connection.log")

                Hairline().padding(.leading, 14)
                Button {
                    showEnergyDiagnostics = true
                } label: {
                    HStack {
                        Text("能耗与诊断")
                            .font(Theme.text(14))
                            .foregroundStyle(Theme.text)
                        Spacer()
                        Image(systemName: "chevron.right")
                            .font(.system(size: 12, weight: .semibold))
                            .foregroundStyle(Theme.faint)
                    }
                    .padding(.horizontal, 14)
                    .frame(minHeight: 44)
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityIdentifier("settings.energy.diagnostics")
            }
            .animation(ListExitMotion.animation(reduceMotion: reduceMotion), value: model.hostEntries.map(\.id))
        }
    }

    private var unpairedRow: some View {
        HStack(spacing: 11) {
            ZStack {
                Circle()
                    .fill(Theme.raise)
                    .frame(width: 32, height: 32)
                Image(systemName: "desktopcomputer")
                    .font(.system(size: 15))
                    .foregroundStyle(Theme.muted)
            }

            VStack(alignment: .leading, spacing: 2) {
                Text("远端 host")
                    .font(Theme.text(15, weight: .medium))
                    .foregroundStyle(Theme.text)

                Text("未连接 host")
                    .font(Theme.text(12))
                    .foregroundStyle(Theme.faint)
                    .lineLimit(1)
                    .accessibilityIdentifier("settings.connection.detail")
                    .accessibilityLabel("未连接 host")
            }

            Spacer(minLength: 4)

            Text("未配对")
                .font(Theme.text(11))
                .foregroundStyle(Theme.muted)
                .padding(.horizontal, 7)
                .padding(.vertical, 3)
                .background(Theme.raise, in: RoundedRectangle(cornerRadius: 5, style: .continuous))
                .accessibilityIdentifier("settings.connection.state")
                .accessibilityLabel("未配对")
        }
        .padding(.horizontal, 14)
        .frame(minHeight: 58)
        .accessibilityElement(children: .contain)
        .accessibilityIdentifier("settings.connection")
    }

    private func hostRow(_ host: HostEntry) -> some View {
        HStack(spacing: 11) {
            ZStack {
                Circle()
                    .fill(host.isOnline ? Theme.okSoft : Theme.raise)
                    .frame(width: 32, height: 32)
                Image(systemName: hostIcon(host.kind))
                    .font(.system(size: 15))
                    .foregroundStyle(host.isOnline ? Theme.ok : Theme.muted)
            }

            VStack(alignment: .leading, spacing: 2) {
                HStack(spacing: 6) {
                    Text(host.name)
                        .font(Theme.text(15, weight: .medium))
                        .foregroundStyle(Theme.text)
                        .lineLimit(1)
                        .accessibilityIdentifier("settings.host.\(host.id).name")

                    if model.hostEntries.count > 1, host.id == model.lastUsedHostID {
                        Text("上次使用")
                            .font(Theme.text(10.5, weight: .medium))
                            .foregroundStyle(Theme.faint)
                            .padding(.horizontal, 5)
                            .padding(.vertical, 2)
                            .background(
                                Theme.raise,
                                in: RoundedRectangle(cornerRadius: 4, style: .continuous)
                            )
                    }
                }

                Text(hostDetail(host))
                    .font(Theme.text(12))
                    .foregroundStyle(Theme.faint)
                    .lineLimit(1)
                    .accessibilityIdentifier("settings.host.\(host.id).detail")
            }

            Spacer(minLength: 4)

            Text(host.stateLabel)
                .font(Theme.text(11))
                .foregroundStyle(hostStateColor(host))
                .padding(.horizontal, 7)
                .padding(.vertical, 3)
                .background(
                    hostStateSoftColor(host),
                    in: RoundedRectangle(cornerRadius: 5, style: .continuous)
                )
                .accessibilityIdentifier("settings.host.\(host.id).state")
                .accessibilityLabel(host.stateLabel)

            hostMenu(host)
        }
        .padding(.horizontal, 14)
        .frame(minHeight: 58)
        .accessibilityElement(children: .contain)
        .accessibilityIdentifier("settings.host.\(host.id)")
    }

    private func hostMenu(_ host: HostEntry) -> some View {
        Menu {
            if host.isOnline || host.isConnecting {
                Button {
                    Task { await model.disconnectHost(id: host.id) }
                } label: {
                    Label("断开连接", systemImage: "bolt.slash")
                }
            }
            if model.hostEntries.count == 1 {
                Button(role: .destructive) {
                    hostToReset = host
                } label: {
                    Label("用 host 的工作区重新开始…", systemImage: "arrow.triangle.2.circlepath")
                }
                .accessibilityIdentifier("settings.host.\(host.id).reset")
            }
            Button(role: .destructive) {
                hostToRemove = host
            } label: {
                Label("移除 host", systemImage: "trash")
            }
        } label: {
            Image(systemName: "ellipsis")
                .font(.system(size: 14, weight: .medium))
                .foregroundStyle(Theme.faint)
                .frame(width: 32, height: 44)
                .contentShape(Rectangle())
        }
        .menuStyle(.button)
        .buttonStyle(.plain)
        .accessibilityIdentifier("settings.host.\(host.id).menu")
        .accessibilityLabel("host 操作")
    }

    private var emptyHostsRow: some View {
        Text("还没有 host。在 Mac 的 jijm 设置 → 移动端打开配对，然后扫码或粘贴配对链接。")
            .font(Theme.text(12))
            .foregroundStyle(Theme.faint)
            .fixedSize(horizontal: false, vertical: true)
            .padding(.horizontal, 14)
            .padding(.vertical, 11)
            .accessibilityIdentifier("settings.host.empty")
    }

    private var pairingRow: some View {
        HStack(spacing: 8) {
            ProgressView()
                .controlSize(.mini)
            Text("正在配对…")
                .font(Theme.text(12))
                .foregroundStyle(Theme.muted)
        }
        .padding(.horizontal, 14)
        .frame(minHeight: 40)
        .accessibilityElement(children: .combine)
        .accessibilityIdentifier("settings.pairing.progress")
        .accessibilityLabel("正在配对")
    }

    private var actionsRow: some View {
        HStack(spacing: 8) {
            Button("添加 host") { showConnection = true }
                .buttonStyle(SettingsButtonStyle(prominent: true))
                .disabled(model.pairingInFlight)
                .accessibilityIdentifier("settings.host.add")
                .accessibilityLabel("添加 host")

            if model.hostEntries.contains(where: { !$0.isOnline }) {
                Button("重新连接") { model.connect() }
                    .buttonStyle(SettingsButtonStyle(prominent: false))
                    .accessibilityIdentifier("settings.reconnect")
                    .accessibilityLabel("重新连接")
            }
            Spacer(minLength: 0)
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 11)
    }

    /// The endpoint actually carrying the connection; before one is known we
    /// fall back to the first address the pairing will dial. A ready relay has
    /// no direct endpoint, so the row disappears instead of naming an address
    /// that is not in use.
    private func serverEndpoint(_ pairing: JijmPairing) -> String? {
        if let endpoint = model.connectionPath?.endpoint { return endpoint }
        if model.connection.isReady { return nil }
        return pairing.hosts.first.map { "\($0):\(pairing.port)" }
    }

    /// The host row's second line: platform plus the network its own client
    /// won on, once it is online.
    private func hostDetail(_ host: HostEntry) -> String {
        guard host.isOnline, let path = host.path else { return host.kindLabel }
        return "\(host.kindLabel) · \(path.displayLabel)"
    }

    private func hostIcon(_ kind: String) -> String {
        switch kind.lowercased() {
        case "linux", "vps": return "server.rack"
        case "ios": return "iphone"
        default: return "desktopcomputer"
        }
    }

    private func hostStateColor(_ host: HostEntry) -> Color {
        if host.isOnline { return Theme.ok }
        if host.isConnecting { return Theme.accent }
        return Theme.muted
    }

    private func hostStateSoftColor(_ host: HostEntry) -> Color {
        if host.isOnline { return Theme.okSoft }
        if host.isConnecting { return Theme.accentSoft }
        return Theme.raise
    }

    private var lastSyncText: String {
        guard let lastSync = model.lastSync else { return "—" }
        let formatter = DateFormatter()
        formatter.locale = Locale(identifier: "en_US_POSIX")
        formatter.dateFormat = "HH:mm:ss"
        return formatter.string(from: lastSync)
    }

    // MARK: - Tailscale

    private var tailscaleModeBinding: Binding<TailscaleMode> {
        Binding(
            get: { EmbeddedTailscale.shared.mode },
            set: { newMode in
                guard newMode != EmbeddedTailscale.shared.mode else { return }
                model.setTailscaleMode(newMode)
            }
        )
    }

    private var tailscaleCard: some View {
        let embedded = EmbeddedTailscale.shared
        return PanelCard {
            VStack(alignment: .leading, spacing: 0) {
                VStack(alignment: .leading, spacing: 11) {
                    HStack(spacing: 11) {
                        ZStack {
                            Circle()
                                .fill(tailscaleIconBackground(embedded))
                                .frame(width: 32, height: 32)
                            Image(systemName: "network")
                                .font(.system(size: 15))
                                .foregroundStyle(tailscaleIconColor(embedded))
                        }

                        VStack(alignment: .leading, spacing: 2) {
                            Text("Tailscale")
                                .font(Theme.text(15, weight: .medium))
                                .foregroundStyle(Theme.text)
                            Text("跨网连接方式")
                                .font(Theme.text(12))
                                .foregroundStyle(Theme.faint)
                        }

                        Spacer(minLength: 8)

                        Picker("Tailscale", selection: tailscaleModeBinding) {
                            ForEach(TailscaleMode.allCases) { mode in
                                Text(mode.label).tag(mode)
                            }
                        }
                        .pickerStyle(.menu)
                        .labelsHidden()
                        .tint(Theme.text)
                        .accessibilityIdentifier("settings.tailscale.mode")
                    }

                    Text(tailscaleModeDescription(embedded))
                        .font(Theme.text(11.5))
                        .foregroundStyle(Theme.faint)
                        .fixedSize(horizontal: false, vertical: true)
                        .accessibilityIdentifier("settings.tailscale.description")
                }
                .padding(14)

                if embedded.mode == .embedded, EmbeddedTailscale.isSupported {
                    Hairline().padding(.leading, 14)
                    embeddedTailscaleStatusRow(embedded.state)
                }
            }
        }
    }

    private func tailscaleIconBackground(_ embedded: EmbeddedTailscale) -> Color {
        guard embedded.mode == .embedded, EmbeddedTailscale.isSupported else {
            return Theme.raise
        }
        switch embedded.state {
        case .ready: return Theme.okSoft
        case .starting, .authorizing: return Theme.accentSoft
        case .failed: return Theme.dangerSoft
        case .idle: return Theme.raise
        }
    }

    private func tailscaleIconColor(_ embedded: EmbeddedTailscale) -> Color {
        guard embedded.mode == .embedded, EmbeddedTailscale.isSupported else {
            return Theme.muted
        }
        switch embedded.state {
        case .ready: return Theme.ok
        case .starting, .authorizing: return Theme.accent
        case .failed: return Theme.danger
        case .idle: return Theme.muted
        }
    }

    private func tailscaleModeDescription(_ embedded: EmbeddedTailscale) -> String {
        switch embedded.mode {
        case .system:
            return "通过系统 Tailscale 应用的 VPN 隧道连接宿主机"
        case .embedded:
            if !EmbeddedTailscale.isSupported {
                return "当前构建未包含内置 Tailscale（需真机构建后可用）"
            }
            return "使用应用内置节点直连，不占用系统 VPN 槽位，可与其他代理共存"
        }
    }

    @ViewBuilder
    private func embeddedTailscaleStatusRow(_ state: EmbeddedTailscale.State) -> some View {
        switch state {
        case .idle:
            HStack(spacing: 10) {
                Text("内置节点未启动")
                    .font(Theme.text(13))
                    .foregroundStyle(Theme.muted)
                Spacer(minLength: 8)
                Button("连接", action: model.connectEmbeddedTailscale)
                    .buttonStyle(SettingsButtonStyle(prominent: true))
                    .accessibilityIdentifier("settings.tailscale.connect")
            }
            .padding(.horizontal, 14)
            .padding(.vertical, 10)

        case .starting:
            HStack(spacing: 8) {
                ProgressView()
                    .controlSize(.mini)
                    .tint(Theme.muted)
                Text("正在启动内置节点…")
                    .font(Theme.text(13))
                    .foregroundStyle(Theme.muted)
                Spacer(minLength: 0)
            }
            .padding(.horizontal, 14)
            .frame(minHeight: 44)
            .accessibilityIdentifier("settings.tailscale.status")

        case .authorizing(let url):
            HStack(spacing: 10) {
                Text("等待浏览器完成授权")
                    .font(Theme.text(13))
                    .foregroundStyle(Theme.muted)
                Spacer(minLength: 8)
                Button("打开授权") { openURL(url) }
                    .buttonStyle(SettingsButtonStyle(prominent: true))
                    .accessibilityIdentifier("settings.tailscale.authorize")
            }
            .padding(.horizontal, 14)
            .padding(.vertical, 10)

        case .ready:
            HStack(spacing: 8) {
                Circle()
                    .fill(Theme.ok)
                    .frame(width: 7, height: 7)
                Text("内置节点已在线")
                    .font(Theme.text(13))
                    .foregroundStyle(Theme.text)
                Spacer(minLength: 8)
                Text("已连接")
                    .font(Theme.text(11))
                    .foregroundStyle(Theme.ok)
                    .padding(.horizontal, 7)
                    .padding(.vertical, 3)
                    .background(
                        Theme.okSoft,
                        in: RoundedRectangle(cornerRadius: 5, style: .continuous)
                    )
            }
            .padding(.horizontal, 14)
            .frame(minHeight: 44)
            .accessibilityIdentifier("settings.tailscale.status")

        case .failed(let error):
            HStack(alignment: .center, spacing: 10) {
                VStack(alignment: .leading, spacing: 2) {
                    Text("内置节点连接失败")
                        .font(Theme.text(13, weight: .medium))
                        .foregroundStyle(Theme.danger)
                    Text(error)
                        .font(Theme.text(11.5))
                        .foregroundStyle(Theme.faint)
                        .fixedSize(horizontal: false, vertical: true)
                        .accessibilityIdentifier("settings.tailscale.error")
                }
                Spacer(minLength: 8)
                Button("重试", action: model.connectEmbeddedTailscale)
                    .buttonStyle(SettingsButtonStyle(prominent: false))
                    .accessibilityIdentifier("settings.tailscale.connect")
            }
            .padding(.horizontal, 14)
            .padding(.vertical, 10)
        }
    }

    // MARK: - Appearance, notifications, about

    private var appearanceCard: some View {
        PanelCard {
            VStack(alignment: .leading, spacing: 11) {
                HStack(spacing: 11) {
                    ZStack {
                        Circle()
                            .fill(Theme.raise)
                            .frame(width: 32, height: 32)
                        Image(systemName: "circle.lefthalf.filled")
                            .font(.system(size: 15))
                            .foregroundStyle(Theme.muted)
                    }

                    VStack(alignment: .leading, spacing: 2) {
                        Text("外观")
                            .font(Theme.text(15, weight: .medium))
                            .foregroundStyle(Theme.text)
                        Text("立即应用到整个应用")
                            .font(Theme.text(12))
                            .foregroundStyle(Theme.faint)
                    }

                    Spacer(minLength: 8)

                    Picker("外观", selection: $appearance) {
                        ForEach(AppearanceMode.allCases) { mode in
                            Text(mode.label).tag(mode)
                        }
                    }
                    .pickerStyle(.menu)
                    .labelsHidden()
                    .tint(Theme.text)
                    .accessibilityIdentifier("settings.appearance")
                }

                Text("当前：\(appearance.label)")
                    .font(Theme.text(11.5))
                    .foregroundStyle(Theme.faint)
                    .accessibilityIdentifier("settings.appearance.current")
                    .accessibilityLabel("当前外观，\(appearance.label)")
            }
            .padding(14)
        }
    }

    private var dictationCard: some View {
        PanelCard {
            VStack(alignment: .leading, spacing: 11) {
                HStack(spacing: 11) {
                    ZStack {
                        Circle()
                            .fill(Theme.raise)
                            .frame(width: 32, height: 32)
                        Image(systemName: "mic")
                            .font(.system(size: 15))
                            .foregroundStyle(Theme.muted)
                    }

                    VStack(alignment: .leading, spacing: 2) {
                        Text("语音输入")
                            .font(Theme.text(15, weight: .medium))
                            .foregroundStyle(Theme.text)
                        Text("听写语言")
                            .font(Theme.text(12))
                            .foregroundStyle(Theme.faint)
                    }

                    Spacer(minLength: 8)

                    Picker("听写语言", selection: $dictationLanguage) {
                        ForEach(dictationChoices) { choice in
                            Text(choice.label).tag(choice.rawValue)
                        }
                    }
                    .pickerStyle(.menu)
                    .labelsHidden()
                    .tint(Theme.text)
                    .accessibilityIdentifier("settings.dictationLanguage")
                }

                Text(dictationDetail)
                    .font(Theme.text(11.5))
                    .foregroundStyle(Theme.faint)
                    .accessibilityIdentifier("settings.dictationLanguage.current")
            }
            .padding(14)
        }
    }

    private var dictationChoices: [DictationLanguage] {
        let supported = Set(
            SFSpeechRecognizer.supportedLocales().map { $0.identifier.lowercased() }
        )
        return DictationLanguage.allCases.filter {
            $0 == .keyboard || supported.contains($0.rawValue.lowercased())
        }
    }

    private var dictationDetail: String {
        if dictationLanguage == DictationLanguage.keyboard.rawValue {
            return "跟随当前键盘，切换键盘即可切换听写语言"
        }
        return "听写时始终使用所选语言"
    }

    /// Local notifications are real, but best effort: a backgrounded app is
    /// suspended after a while, so a card that arrives later cannot alert.
    /// The copy says that plainly instead of promising push delivery.
    private var notificationCard: some View {
        PanelCard {
            VStack(alignment: .leading, spacing: 10) {
                HStack(spacing: 11) {
                    ZStack {
                        Circle()
                            .fill(Theme.raise)
                            .frame(width: 32, height: 32)
                        Image(systemName: notificationsEnabled ? "bell" : "bell.slash")
                            .font(.system(size: 15))
                            .foregroundStyle(notificationsEnabled ? Theme.accent : Theme.faint)
                    }

                    VStack(alignment: .leading, spacing: 2) {
                        Text("通知")
                            .font(Theme.text(15, weight: .medium))
                            .foregroundStyle(Theme.text)
                        Text(notificationDetail)
                            .font(Theme.text(12))
                            .foregroundStyle(notificationAuthorization == .denied ? Theme.warn : Theme.faint)
                            // The container identifier is not exposed through
                            // the contain-group, so the smoke reads the honest
                            // copy from this row instead.
                            .accessibilityIdentifier("settings.notifications.detail")
                            .fixedSize(horizontal: false, vertical: true)
                    }

                    Spacer(minLength: 8)

                    if notificationRequestInFlight {
                        ProgressView()
                            .controlSize(.mini)
                            .tint(Theme.muted)
                    }

                    Toggle("", isOn: $notificationsEnabled)
                        .labelsHidden()
                        .tint(Theme.accent)
                        .disabled(notificationRequestInFlight)
                        .onChange(of: notificationsEnabled) { _, enabled in
                            guard enabled else { return }
                            Task { await enableNotifications() }
                        }
                        .accessibilityIdentifier("settings.notifications.toggle")
                        .accessibilityLabel("通知")
                }

                if notificationAuthorization == .denied {
                    Hairline()
                    Button {
                        openNotificationSettings()
                    } label: {
                        HStack(spacing: 4) {
                            Text("打开系统设置")
                                .font(Theme.text(13, weight: .medium))
                            Image(systemName: "arrow.up.right")
                                .font(.system(size: 10, weight: .semibold))
                        }
                        .foregroundStyle(Theme.accent)
                        .frame(minHeight: 44)
                        .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                    .accessibilityIdentifier("settings.notifications.settings")
                    .accessibilityLabel("打开系统设置")
                }
            }
            .padding(.horizontal, 14)
            .padding(.vertical, 10)
            .accessibilityElement(children: .contain)
            .accessibilityIdentifier("settings.notifications")
            .accessibilityLabel("通知，\(notificationDetail)")
            .accessibilityValue(notificationsEnabled ? "已开启" : "已关闭")
        }
    }

    private var notificationDetail: String {
        if notificationAuthorization == .denied {
            return "系统通知未授权，提醒不会送达"
        }
        if notificationRequestInFlight {
            return "正在请求系统通知权限…"
        }
        guard notificationsEnabled else {
            return "开启后在应用后台提醒待审批与待回答问题"
        }
        switch notificationAuthorization {
        case .authorized, .provisional, .ephemeral:
            return "应用在后台时提醒；被系统挂起后无法送达"
        case .notDetermined:
            return "已开启，等待系统授权"
        default:
            return "提醒可能不会送达"
        }
    }

    private func refreshNotificationAuthorization() async {
        await AttentionNotifications.shared.refreshAuthorization()
        notificationAuthorization = AttentionNotifications.shared.authorization
    }

    private func enableNotifications() async {
        notificationRequestInFlight = true
        defer { notificationRequestInFlight = false }
        let granted = await AttentionNotifications.shared.requestAuthorization()
        notificationAuthorization = AttentionNotifications.shared.authorization
        if !granted {
            // Never leave the switch on while the system refuses delivery.
            notificationsEnabled = false
        }
    }

    private func openNotificationSettings() {
        guard let url = URL(string: UIApplication.openSettingsURLString) else { return }
        UIApplication.shared.open(url)
    }

    private var aboutCard: some View {
        PanelCard {
            VStack(spacing: 0) {
                infoRow("版本", model.appVersionText, identifier: "settings.version")
                Hairline()
                    .padding(.leading, 14)
                infoRow("关于", "jijm 随身伴侣", identifier: "settings.about")
            }
        }
    }

    private func infoRow(
        _ key: String,
        _ value: String,
        mono: Bool = false,
        identifier: String
    ) -> some View {
        HStack(spacing: 12) {
            Text(key)
                .font(Theme.text(14))
                .foregroundStyle(Theme.muted)

            Spacer(minLength: 8)

            Text(value)
                .font(mono ? Theme.mono(13) : Theme.text(13))
                .foregroundStyle(Theme.faint)
                .multilineTextAlignment(.trailing)
                .accessibilityIdentifier(identifier)
                .accessibilityLabel("\(key)，\(value)")
        }
        .padding(.horizontal, 14)
        .frame(minHeight: 44)
    }
}

private struct ConnectionLogView: View {
    @Environment(\.dismiss) private var dismiss
    @State private var snapshot: ConnectionLogSnapshot?
    @State private var errorsOnly = false
    @State private var loading = false
    @State private var exporting = false
    @State private var errorMessage: String?

    private var lines: [String] {
        (errorsOnly ? snapshot?.errors : snapshot?.recent) ?? []
    }

    var body: some View {
        NavigationStack {
            VStack(spacing: 0) {
                Picker("日志类型", selection: $errorsOnly) {
                    Text("全部").tag(false)
                    Text("错误").tag(true)
                }
                .pickerStyle(.segmented)
                .padding(.horizontal, 16)
                .padding(.vertical, 8)

                if loading, snapshot == nil {
                    ProgressView("正在读取日志")
                        .frame(maxWidth: .infinity, maxHeight: .infinity)
                } else if lines.isEmpty {
                    ContentUnavailableView(
                        errorMessage ?? (errorsOnly ? "没有错误记录" : "没有连接日志"),
                        systemImage: "doc.text"
                    )
                } else {
                    ScrollView {
                        LazyVStack(alignment: .leading, spacing: 8) {
                            ForEach(lines.indices, id: \.self) { index in
                                Text(verbatim: lines[index])
                                    .font(.system(.caption, design: .monospaced))
                                    .textSelection(.enabled)
                                    .frame(maxWidth: .infinity, alignment: .leading)
                            }
                        }
                        .padding(16)
                    }
                }
            }
            .navigationTitle("连接日志")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button("关闭") { dismiss() }
                }
                ToolbarItemGroup(placement: .primaryAction) {
                    Button("刷新", systemImage: "arrow.clockwise") {
                        Task { await reload() }
                    }
                    .disabled(loading)
                    Button("导出日志", systemImage: "square.and.arrow.up") { exporting = true }
                        .disabled(snapshot?.data.isEmpty != false || loading)
                }
            }
            .task { await reload() }
            .fileExporter(
                isPresented: $exporting,
                document: snapshot.map { LogDocument(data: $0.data) },
                contentType: .plainText,
                defaultFilename: "jijm-connection-log"
            ) { result in
                if case .failure = result {
                    errorMessage = "导出日志失败"
                }
            }
            .alert("连接日志", isPresented: Binding(
                get: { errorMessage != nil },
                set: { if !$0 { errorMessage = nil } }
            )) {
                Button("好", role: .cancel) {}
            } message: {
                Text(errorMessage ?? "")
            }
        }
    }

    private func reload() async {
        guard !loading else { return }
        loading = true
        defer { loading = false }
        do {
            snapshot = try await ConnectionLog.shared.snapshot()
        } catch {
            errorMessage = "读取日志失败"
        }
    }

    private struct LogDocument: FileDocument {
        static var readableContentTypes: [UTType] { [.plainText] }
        let data: Data

        init(data: Data) { self.data = data }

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
}

private struct SettingsButtonStyle: ButtonStyle {
    let prominent: Bool

    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .font(Theme.text(13, weight: .medium))
            .foregroundStyle(prominent ? Theme.accent : Theme.muted)
            .padding(.horizontal, 12)
            .frame(height: 32)
            .background(prominent ? Theme.accentSoft : Theme.raise, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
            .opacity(configuration.isPressed ? 0.65 : 1)
    }
}
