import SwiftUI

/// Pairing guidance and link entry. The primary path is the system camera
/// scanning the QR code shown in jijm's desktop settings; pasting the link is
/// the fallback (spec §10.3).
///
/// The view itself owns no pairing result: it watches the model's pairing,
/// connection and notice state, so a link delivered by the system camera and a
/// pasted link show the same progress, success and failure.
struct ConnectionView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss

    @State private var link = ""
    @State private var isPairingRequested = false
    @State private var succeeded = false
    /// A sheet opened while already connected stays open (the person may be
    /// re-pairing); only a connection that comes up now closes it.
    @State private var connectedAtAppear = false
    /// The host count when the sheet opened, so adding a host can close the
    /// sheet with “已添加 host” while a re-pair of the same host does not.
    @State private var hostCountAtAppear = 0
    @State private var errorText: String?
    @State private var dismissTask: Task<Void, Never>?
    @FocusState private var linkFocused: Bool

    private var isPairing: Bool {
        isPairingRequested || model.pairingInFlight
    }

    private var isConnected: Bool {
        model.pairing != nil && model.connection.isReady
    }

    private var isConnecting: Bool {
        guard model.pairing != nil else { return false }
        switch model.connection {
        case .connecting, .authenticating: return true
        default: return false
        }
    }

    var body: some View {
        VStack(spacing: 0) {
            header

            ScrollView {
                VStack(alignment: .leading, spacing: 18) {
                    instructionsCard
                    linkCard
                }
                .padding(.horizontal, 16)
                .padding(.top, 8)
                .padding(.bottom, 24)
                .jijmDismissKeyboardOnBlankTap()
            }
            .scrollDismissesKeyboard(.interactively)
        }
        .background(Theme.background.ignoresSafeArea())
        .accessibilityIdentifier("connection.view")
        .onAppear {
            hostCountAtAppear = model.hostEntries.count
            connectedAtAppear = isConnected
            evaluateState()
        }
        .onChange(of: model.connection) { _, _ in evaluateState() }
        .onChange(of: model.pairing) { _, _ in evaluateState() }
        .onChange(of: model.pairingInFlight) { _, _ in evaluateState() }
        .onChange(of: model.notice) { _, notice in
            guard let notice, !isConnected else { return }
            // Only pairing notices belong to this sheet; other operations'
            // notices must keep reaching the app-level bar.
            guard notice.contains("配对") || notice.contains("Keychain") else { return }
            errorText = notice
            model.dismissNotice()
        }
        .onDisappear {
            dismissTask?.cancel()
            dismissTask = nil
        }
    }

    private var header: some View {
        HStack {
            Text(hostCountAtAppear > 0 ? "添加 host" : "连接到 Mac")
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

                statusRow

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
                    .frame(height: 44)
                    .background(Theme.accent.opacity(canPair ? 1 : 0.4), in: RoundedRectangle(cornerRadius: 10, style: .continuous))
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .disabled(!canPair)
                .accessibilityIdentifier("connection.pair")
                .accessibilityLabel("配对")

                Text("链接包含配对密钥，请勿分享。手机与 Mac 需在同一局域网、都安装 Tailscale，或配对链接包含中转地址。")
                    .font(Theme.text(11.5))
                    .foregroundStyle(Theme.faint)
                    .fixedSize(horizontal: false, vertical: true)
                    .accessibilityIdentifier("connection.hint")
            }
            .padding(14)
        }
    }

    /// Success, progress and failure all render directly above the field, so
    /// a scanned link behaves like a pasted one and no error is hidden behind
    /// the sheet.
    @ViewBuilder
    private var statusRow: some View {
        if succeeded {
            HStack(spacing: 6) {
                Image(systemName: "checkmark.circle.fill")
                    .font(.system(size: 12))
                Text(succeededText)
                    .font(Theme.text(12, weight: .medium))
                Spacer(minLength: 4)
                if let pathLabel = connectionPathLabel {
                    Text(pathLabel)
                        .font(Theme.text(11))
                        .foregroundStyle(Theme.faint)
                        .accessibilityIdentifier("connection.path")
                        .accessibilityLabel(pathLabel)
                }
            }
            .foregroundStyle(Theme.ok)
            .accessibilityElement(children: .combine)
            .accessibilityIdentifier("connection.connected")
            .accessibilityLabel(succeededText)
        } else if isPairing || isConnecting {
            HStack(spacing: 6) {
                ProgressView()
                    .controlSize(.mini)
                Text(isPairing ? "正在配对…" : "正在连接…")
                    .font(Theme.text(12))
            }
            .foregroundStyle(Theme.muted)
            .accessibilityElement(children: .combine)
            .accessibilityIdentifier("connection.progress")
            .accessibilityLabel(isPairing ? "正在配对" : "正在连接")
        } else if let errorText {
            HStack(alignment: .top, spacing: 6) {
                Image(systemName: "exclamationmark.circle")
                    .font(.system(size: 11))
                    .padding(.top, 1)
                Text(errorText)
                    .font(Theme.text(12))
                    .fixedSize(horizontal: false, vertical: true)
            }
            .foregroundStyle(Theme.danger)
            .accessibilityElement(children: .combine)
            .accessibilityIdentifier("connection.error")
            .accessibilityLabel(errorText)
        }
    }

    private var succeededText: String {
        model.hostEntries.count > hostCountAtAppear ? "已添加 host" : "已连接"
    }

    private var connectionPathLabel: String? {
        guard let path = model.connectionPath else { return nil }
        switch path {
        case .direct: return "直连"
        case .relay(let host): return "中转：\(host)"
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
        errorText = nil
        isPairingRequested = true
        Task {
            _ = await model.handlePairingURL(url)
            isPairingRequested = false
            evaluateState()
        }
    }

    /// Reflects the shared model state. A scan and a pasted link both land
    /// here: connected shows 已连接 and closes the sheet; a saved pairing that
    /// cannot reach the Mac explains itself inline.
    private func evaluateState() {
        if isConnected {
            errorText = nil
            guard !succeeded else { return }
            // A sheet opened while already connected is an add-host flow:
            // only a newly stored host counts as this sheet's success.
            guard !connectedAtAppear
                || model.hostEntries.count > hostCountAtAppear else {
                return
            }
            succeeded = true
            dismissTask?.cancel()
            dismissTask = Task {
                try? await Task.sleep(nanoseconds: 700_000_000)
                guard !Task.isCancelled else { return }
                dismiss()
            }
            return
        }
        guard model.pairing != nil, !isPairing else { return }
        switch model.connection {
        case .reconnecting, .disconnected:
            errorText = "配对已保存，但未能连接 Mac，稍后会自动重试。"
        case .failed(let message):
            errorText = "配对已保存，但未能连接 Mac：\(message)"
        default:
            break
        }
    }
}
