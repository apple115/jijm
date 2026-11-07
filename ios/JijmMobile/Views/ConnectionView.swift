import SwiftUI

/// Pairing guidance and link entry. The primary path is the system camera
/// scanning the QR code shown in jijm's desktop settings; pasting the link is
/// the fallback (spec §10.3).
struct ConnectionView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss

    @State private var link = ""
    @State private var isPairing = false
    @State private var errorText: String?
    @FocusState private var linkFocused: Bool

    var body: some View {
        VStack(spacing: 0) {
            header

            ScrollView {
                VStack(alignment: .leading, spacing: 18) {
                    instructionsCard
                    linkCard

                    if let errorText {
                        Text(errorText)
                            .font(Theme.text(12))
                            .foregroundStyle(Theme.danger)
                            .padding(.horizontal, 2)
                            .accessibilityIdentifier("connection.error")
                    }
                }
                .padding(.horizontal, 16)
                .padding(.top, 8)
                .padding(.bottom, 24)
            }
        }
        .background(Theme.background.ignoresSafeArea())
        .accessibilityIdentifier("connection.view")
    }

    private var header: some View {
        HStack {
            Text("连接到 Mac")
                .font(Theme.text(22, weight: .bold))
                .tracking(-0.4)
                .foregroundStyle(Theme.text)
                .accessibilityIdentifier("connection.title")

            Spacer()

            Button("关闭") {
                dismiss()
            }
            .font(Theme.text(15, weight: .medium))
            .foregroundStyle(Theme.accent)
            .accessibilityIdentifier("connection.close")
            .accessibilityLabel("关闭")
        }
        .padding(.horizontal, 16)
        .frame(height: 52)
    }

    private var instructionsCard: some View {
        PanelCard {
            VStack(alignment: .leading, spacing: 0) {
                step("1", "在 Mac 上打开 jijm 设置中的“移动端”")
                Hairline().padding(.leading, 14)
                step("2", "打开“允许移动端连接”，点“配对设备…”")
                Hairline().padding(.leading, 14)
                step("3", "用系统相机扫描二维码，或复制配对链接")
            }
        }
    }

    private func step(_ number: String, _ text: String) -> some View {
        HStack(alignment: .top, spacing: 10) {
            Text(number)
                .font(Theme.mono(11.5, weight: .semibold))
                .foregroundStyle(Theme.accent)
                .frame(width: 18, height: 18)
                .background(Theme.accentSoft, in: Circle())

            Text(text)
                .font(Theme.text(13.5))
                .foregroundStyle(Theme.text)
                .fixedSize(horizontal: false, vertical: true)
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 11)
        .frame(maxWidth: .infinity, alignment: .leading)
    }

    private var linkCard: some View {
        PanelCard {
            VStack(alignment: .leading, spacing: 10) {
                Text("配对链接")
                    .font(Theme.text(11.5, weight: .semibold))
                    .foregroundStyle(Theme.faint)

                TextField("jijm://pair?...", text: $link, axis: .vertical)
                    .font(Theme.mono(12))
                    .foregroundStyle(Theme.text)
                    .tint(Theme.accent)
                    .textFieldStyle(.plain)
                    .lineLimit(2...4)
                    .autocorrectionDisabled()
                    .textInputAutocapitalization(.never)
                    .focused($linkFocused)
                    .padding(.horizontal, 10)
                    .padding(.vertical, 9)
                    .background(Theme.raise, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
                    .overlay {
                        RoundedRectangle(cornerRadius: 8, style: .continuous)
                            .strokeBorder(Theme.lineStrong, lineWidth: 0.5)
                    }
                    .accessibilityIdentifier("connection.link.field")
                    .accessibilityLabel("配对链接")

                Button {
                    pair()
                } label: {
                    HStack(spacing: 7) {
                        if isPairing {
                            ProgressView()
                                .controlSize(.small)
                                .tint(.white)
                        }
                        Text(isPairing ? "正在配对…" : "配对")
                            .font(Theme.text(14, weight: .semibold))
                    }
                    .foregroundStyle(.white)
                    .frame(maxWidth: .infinity)
                    .frame(height: 42)
                    .background(Theme.accent.opacity(canPair ? 1 : 0.4), in: RoundedRectangle(cornerRadius: 10, style: .continuous))
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .disabled(!canPair)
                .accessibilityIdentifier("connection.pair")
                .accessibilityLabel("配对")

                Text("链接包含配对密钥，请勿分享。手机与 Mac 需在同一局域网，或都安装 Tailscale。")
                    .font(Theme.text(11.5))
                    .foregroundStyle(Theme.faint)
                    .fixedSize(horizontal: false, vertical: true)
                    .accessibilityIdentifier("connection.hint")
            }
            .padding(14)
        }
    }

    private var canPair: Bool {
        !isPairing && !link.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
    }

    private func pair() {
        let trimmed = link.trimmingCharacters(in: .whitespacesAndNewlines)
        guard let url = URL(string: trimmed) else {
            errorText = "配对链接无效"
            return
        }
        isPairing = true
        errorText = nil
        Task {
            let paired = await model.handlePairingURL(url)
            isPairing = false
            if paired {
                dismiss()
            } else {
                errorText = model.notice ?? "配对失败"
                model.dismissNotice()
            }
        }
    }
}
