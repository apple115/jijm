import SwiftUI
import UIKit
import UserNotifications

struct SettingsView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.scenePhase) private var scenePhase
    @AppStorage("jijm.appearance") private var appearance: AppearanceMode = .system
    @AppStorage(AppModel.notificationsKey) private var notificationsEnabled = false

    @State private var showConnection = false
    @State private var showUnpairConfirm = false
    @State private var notificationAuthorization: UNAuthorizationStatus = .notDetermined
    @State private var notificationRequestInFlight = false

    var body: some View {
        VStack(spacing: 0) {
            header

            ScrollView {
                VStack(alignment: .leading, spacing: 18) {
                    section("连接")
                    connectionCard

                    section("外观")
                    appearanceCard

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
        .toolbar(.hidden, for: .navigationBar)
        .task {
            await refreshNotificationAuthorization()
        }
        .onChange(of: scenePhase) { _, phase in
            guard phase == .active else { return }
            // The person may have changed permission in the system settings.
            Task { await refreshNotificationAuthorization() }
        }
        .sheet(isPresented: $showConnection) {
            ConnectionView()
                .jijmNoticeBanner()
        }
        .confirmationDialog(
            "取消与这台 Mac 的配对？",
            isPresented: $showUnpairConfirm,
            titleVisibility: .visible
        ) {
            Button("取消配对", role: .destructive) { model.unpair() }
            Button("保留", role: .cancel) {}
        } message: {
            Text("手机上的配对凭据会被删除，需要重新扫码。")
        }
    }

    private var header: some View {
        HStack {
            Text("设置")
                .font(Theme.text(15, weight: .semibold))
                .foregroundStyle(Theme.text)
                .accessibilityIdentifier("settings.title")
            Spacer()
        }
        .padding(.horizontal, 16)
        .frame(height: 44)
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
                HStack(spacing: 11) {
                    ZStack {
                        Circle()
                            .fill(model.connection.isReady ? Theme.okSoft : Theme.raise)
                            .frame(width: 32, height: 32)
                        Image(systemName: model.connection.isReady ? "wifi" : "desktopcomputer")
                            .font(.system(size: 15))
                            .foregroundStyle(model.connection.isReady ? Theme.ok : Theme.muted)
                    }

                    VStack(alignment: .leading, spacing: 2) {
                        Text("桌面 jijm")
                            .font(Theme.text(15, weight: .medium))
                            .foregroundStyle(Theme.text)

                        Text(connectionDetail)
                            .font(Theme.text(12))
                            .foregroundStyle(Theme.faint)
                            .lineLimit(1)
                            .accessibilityIdentifier("settings.connection.detail")
                            .accessibilityLabel(connectionDetail)
                    }

                    Spacer(minLength: 4)

                    Text(stateLabel)
                        .font(Theme.text(11))
                        .foregroundStyle(stateColor)
                        .padding(.horizontal, 7)
                        .padding(.vertical, 3)
                        .background(stateSoftColor, in: RoundedRectangle(cornerRadius: 5, style: .continuous))
                        .accessibilityIdentifier("settings.connection.state")
                        .accessibilityLabel(stateLabel)
                }
                .padding(.horizontal, 14)
                .frame(minHeight: 58)
                .accessibilityElement(children: .contain)
                .accessibilityIdentifier("settings.connection")

                if let pairing = model.pairing {
                    if let host = pairing.hosts.first {
                        Hairline().padding(.leading, 14)
                        infoRow(
                            "服务器",
                            "\(host):\(pairing.port)",
                            mono: true,
                            identifier: "settings.connection.server"
                        )
                    }
                    if let path = model.connectionPath {
                        Hairline().padding(.leading, 14)
                        infoRow(
                            "路径",
                            pathLabel(path),
                            identifier: "settings.connection.path"
                        )
                    }
                    Hairline().padding(.leading, 14)
                    infoRow("最近同步", lastSyncText, identifier: "settings.connection.sync")
                } else {
                    Hairline().padding(.leading, 14)
                    Text("在 Mac 的 jijm 设置 → 移动端里打开配对，然后扫码或用配对链接连接。")
                        .font(Theme.text(12))
                        .foregroundStyle(Theme.faint)
                        .fixedSize(horizontal: false, vertical: true)
                        .padding(.horizontal, 14)
                        .padding(.vertical, 11)
                        .accessibilityIdentifier("settings.connection.hint")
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

                Hairline().padding(.leading, 14)

                HStack(spacing: 8) {
                    if model.pairing == nil {
                        Button("粘贴配对链接") { showConnection = true }
                            .buttonStyle(SettingsButtonStyle(prominent: true))
                            .accessibilityIdentifier("settings.connect")
                            .accessibilityLabel("粘贴配对链接")
                    } else {
                        if !model.connection.isReady {
                            Button("重新连接") { model.connect() }
                                .buttonStyle(SettingsButtonStyle(prominent: true))
                                .accessibilityIdentifier("settings.reconnect")
                                .accessibilityLabel("重新连接")
                        }
                        Button("粘贴配对链接") { showConnection = true }
                            .buttonStyle(SettingsButtonStyle(prominent: false))
                            .accessibilityIdentifier("settings.pasteLink")
                            .accessibilityLabel("粘贴配对链接")
                        Button("取消配对") { showUnpairConfirm = true }
                            .buttonStyle(SettingsButtonStyle(prominent: false))
                            .accessibilityIdentifier("settings.unpair")
                            .accessibilityLabel("取消配对")
                    }
                    Spacer(minLength: 0)
                }
                .padding(.horizontal, 14)
                .padding(.vertical, 11)
            }
        }
    }

    private var stateLabel: String {
        switch model.connection {
        case .ready: return "已连接"
        case .connecting, .authenticating: return "连接中"
        case .reconnecting: return "重试中"
        case .failed: return "未连接"
        case .disconnected: return "未连接"
        case .unpaired: return "未配对"
        }
    }

    private var stateColor: Color {
        switch model.connection {
        case .ready: return Theme.ok
        case .connecting, .authenticating, .reconnecting: return Theme.accent
        case .failed: return Theme.danger
        case .disconnected, .unpaired: return Theme.muted
        }
    }

    private var stateSoftColor: Color {
        switch model.connection {
        case .ready: return Theme.okSoft
        case .connecting, .authenticating, .reconnecting: return Theme.accentSoft
        case .failed: return Theme.dangerSoft
        case .disconnected, .unpaired: return Theme.raise
        }
    }

    private func pathLabel(_ path: ConnectionPath) -> String {
        switch path {
        case .direct: return "直连"
        case .relay(let host): return "中转：\(host)"
        }
    }

    private var connectionDetail: String {
        guard let pairing = model.pairing else {
            return "未连接 Mac"
        }
        let host = pairing.hosts.first ?? "—"
        switch model.connection {
        case .ready:
            if let path = model.connectionPath {
                return pathLabel(path)
            }
            return "\(host):\(pairing.port)"
        case .reconnecting(let attempt):
            return "未连接 · 正在重试（第 \(attempt) 次）"
        case .failed(let message):
            return message
        case .connecting, .authenticating:
            return "正在连接 \(host):\(pairing.port)"
        case .disconnected:
            return "未连接"
        case .unpaired:
            return "未配对"
        }
    }

    private var lastSyncText: String {
        guard let lastSync = model.lastSync else { return "—" }
        let formatter = DateFormatter()
        formatter.locale = Locale(identifier: "en_US_POSIX")
        formatter.dateFormat = "HH:mm:ss"
        return formatter.string(from: lastSync)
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
