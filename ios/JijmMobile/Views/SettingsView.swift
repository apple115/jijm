import SwiftUI

struct SettingsView: View {
    @AppStorage("jijm.appearance") private var appearance: AppearanceMode = .system
    @AppStorage("jijm.notificationsEnabled") private var notificationsEnabled = true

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
    }

    private var header: some View {
        HStack {
            Text("设置")
                .font(Theme.text(30, weight: .bold))
                .tracking(-0.6)
                .foregroundStyle(Theme.text)
                .accessibilityIdentifier("settings.title")
            Spacer()
        }
        .padding(.horizontal, 16)
        .frame(height: 52)
    }

    private func section(_ title: String) -> some View {
        Text(title)
            .font(Theme.text(11.5, weight: .semibold))
            .tracking(0.3)
            .foregroundStyle(Theme.faint)
            .padding(.leading, 2)
            .accessibilityIdentifier("settings.section.\(title)")
    }

    private var connectionCard: some View {
        PanelCard {
            HStack(spacing: 11) {
                ZStack {
                    Circle()
                        .fill(Theme.accentSoft)
                        .frame(width: 32, height: 32)
                    Image(systemName: "desktopcomputer")
                        .font(.system(size: 15))
                        .foregroundStyle(Theme.accent)
                }

                VStack(alignment: .leading, spacing: 2) {
                    Text("本机")
                        .font(Theme.text(15, weight: .medium))
                        .foregroundStyle(Theme.text)

                    Text("示例数据 · 未连接服务端")
                        .font(Theme.text(12))
                        .foregroundStyle(Theme.faint)
                }

                Spacer(minLength: 4)

                Text("示例")
                    .font(Theme.text(11))
                    .foregroundStyle(Theme.muted)
                    .padding(.horizontal, 7)
                    .padding(.vertical, 3)
                    .background(Theme.raise, in: RoundedRectangle(cornerRadius: 5, style: .continuous))
            }
            .padding(.horizontal, 14)
            .frame(minHeight: 58)
            .accessibilityElement(children: .ignore)
            .accessibilityIdentifier("settings.connection")
            .accessibilityLabel("连接，本机，示例数据，未连接服务端")
        }
    }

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

    private var notificationCard: some View {
        PanelCard {
            Toggle(isOn: $notificationsEnabled) {
                HStack(spacing: 11) {
                    ZStack {
                        Circle()
                            .fill(Theme.raise)
                            .frame(width: 32, height: 32)
                        Image(systemName: "bell")
                            .font(.system(size: 15))
                            .foregroundStyle(Theme.muted)
                    }

                    VStack(alignment: .leading, spacing: 2) {
                        Text("通知")
                            .font(Theme.text(15, weight: .medium))
                            .foregroundStyle(Theme.text)
                        Text("偏好保存在本机；示例数据不会发送通知。")
                            .font(Theme.text(12))
                            .foregroundStyle(Theme.faint)
                    }
                }
                .frame(maxWidth: .infinity, alignment: .leading)
                .contentShape(Rectangle())
                .onTapGesture {
                    notificationsEnabled.toggle()
                }
            }
            .tint(Theme.accent)
            .padding(.horizontal, 14)
            .frame(minHeight: 58)
            .accessibilityIdentifier("settings.notifications")
            .accessibilityLabel("通知")
        }
    }

    private var aboutCard: some View {
        PanelCard {
            VStack(spacing: 0) {
                infoRow("版本", "0.1.0 (1)", identifier: "settings.version")
                Hairline()
                    .padding(.leading, 14)
                infoRow("关于", "jijm 随身伴侣 · 示例数据", identifier: "settings.about")
            }
        }
    }

    private func infoRow(_ key: String, _ value: String, identifier: String) -> some View {
        HStack(spacing: 12) {
            Text(key)
                .font(Theme.text(14))
                .foregroundStyle(Theme.muted)

            Spacer(minLength: 8)

            Text(value)
                .font(Theme.text(13))
                .foregroundStyle(Theme.faint)
                .multilineTextAlignment(.trailing)
                .accessibilityIdentifier(identifier)
                .accessibilityLabel("\(key)，\(value)")
        }
        .padding(.horizontal, 14)
        .frame(minHeight: 44)
    }
}
