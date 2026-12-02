import SwiftUI
import VisionKit

struct ConnectionView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss

    @State private var link = ""
    @State private var isPairingRequested = false
    @State private var succeeded = false
    @State private var connectedAtAppear = false
    @State private var hostCountAtAppear = 0
    @State private var errorText: String?
    @State private var showLinkEntry = false
    @State private var showScanner = false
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

    private var canScan: Bool {
        DataScannerViewController.isSupported && DataScannerViewController.isAvailable
    }

    var body: some View {
        VStack(spacing: 0) {
            header

            ScrollView {
                VStack(alignment: .leading, spacing: 14) {
                    Text("连接你的 Mac")
                        .font(Theme.text(24, weight: .semibold))
                        .foregroundStyle(Theme.text)
                        .accessibilityIdentifier("connection.title")

                    Text("在桌面 jijm 打开「设置 → 移动端」，用相机扫描二维码；也可以直接选一台已配对的主机。")
                        .font(Theme.text(13))
                        .foregroundStyle(Theme.muted)
                        .fixedSize(horizontal: false, vertical: true)

                    scanCard

                    if !model.hostEntries.isEmpty {
                        savedHosts
                    }

                    statusRow

                    Button {
                        scan()
                    } label: {
                        Text("扫描二维码")
                            .font(Theme.text(14, weight: .medium))
                            .foregroundStyle(Theme.onPrimary)
                            .frame(maxWidth: .infinity)
                            .frame(height: 48)
                            .background(
                                Theme.accent,
                                in: RoundedRectangle(cornerRadius: 12, style: .continuous)
                            )
                            .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                    .accessibilityIdentifier("connection.scan")
                    .accessibilityLabel("扫描二维码")

                    Button {
                        withAnimation(.easeOut(duration: 0.14)) {
                            showLinkEntry.toggle()
                            if showLinkEntry {
                                linkFocused = true
                            }
                        }
                    } label: {
                        Text(showLinkEntry ? "收起手动输入" : "手动输入地址")
                            .font(Theme.text(12))
                            .foregroundStyle(Theme.muted)
                            .frame(minHeight: 32)
                            .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                    .accessibilityIdentifier("connection.manual")
                    .accessibilityLabel(showLinkEntry ? "收起手动输入" : "手动输入地址")

                    if showLinkEntry {
                        linkCard
                    }
                }
                .padding(.horizontal, 24)
                .padding(.top, 16)
                .padding(.bottom, 24)
                .jijmDismissKeyboardOnBlankTap()
            }
            .scrollDismissesKeyboard(.interactively)
        }
        .background(Theme.background.ignoresSafeArea())
        .accessibilityIdentifier("connection.view")
        .fullScreenCover(isPresented: $showScanner) {
            QRScannerView(
                onCode: { code in
                    showScanner = false
                    handleScannedCode(code)
                },
                onClose: { showScanner = false }
            )
        }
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
        HStack(spacing: 8) {
            Button {
                dismiss()
            } label: {
                Image(systemName: "chevron.left")
                    .font(.system(size: 18, weight: .medium))
                    .foregroundStyle(Theme.muted)
                    .frame(width: 44, height: 44)
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityIdentifier("connection.close")
            .accessibilityLabel("关闭")

            Text("配对桌面 jijm")
                .font(Theme.text(15, weight: .semibold))
                .foregroundStyle(Theme.text)

            Spacer(minLength: 0)
        }
        .padding(.horizontal, 16)
        .frame(height: 52)
    }

    private var scanCard: some View {
        HStack {
            Spacer(minLength: 0)

            ZStack {
                RoundedRectangle(cornerRadius: 14, style: .continuous)
                    .fill(Theme.field)

                RoundedRectangle(cornerRadius: 14, style: .continuous)
                    .strokeBorder(Theme.line, lineWidth: 1)

                Image(systemName: "qrcode")
                    .font(.system(size: 112, weight: .ultraLight))
                    .foregroundStyle(Theme.text)
            }
            .frame(width: 200, height: 200)
            .accessibilityElement(children: .ignore)
            .accessibilityLabel("配对二维码")
            .accessibilityIdentifier("connection.qr")

            Spacer(minLength: 0)
        }
        .frame(height: 232)
    }

    private var savedHosts: some View {
        VStack(alignment: .leading, spacing: 10) {
            Text("已配对的主机")
                .font(Theme.text(10, weight: .semibold))
                .foregroundStyle(Theme.faint)

            ForEach(model.hostEntries) { host in
                Button {
                    model.connect()
                } label: {
                    HStack(spacing: 10) {
                        VStack(alignment: .leading, spacing: 3) {
                            HStack(spacing: 6) {
                                Circle()
                                    .fill(hostDot(host))
                                    .frame(width: 6, height: 6)

                                Text(host.name)
                                    .font(Theme.text(13, weight: .medium))
                                    .foregroundStyle(Theme.text)
                                    .lineLimit(1)
                            }

                            Text(hostDetail(host))
                                .font(Theme.mono(11))
                                .foregroundStyle(Theme.faint)
                                .lineLimit(1)
                        }

                        Spacer(minLength: 8)

                        Image(systemName: "chevron.right")
                            .font(.system(size: 13, weight: .medium))
                            .foregroundStyle(Theme.faint)
                    }
                    .padding(.horizontal, 14)
                    .frame(height: 64)
                    .background(
                        Theme.surface,
                        in: RoundedRectangle(cornerRadius: 10, style: .continuous)
                    )
                    .overlay {
                        RoundedRectangle(cornerRadius: 10, style: .continuous)
                            .strokeBorder(Theme.line, lineWidth: 1)
                    }
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityIdentifier("connection.host.\(host.id)")
                .accessibilityLabel("\(host.name)，\(host.stateLabel)")
            }
        }
        .padding(.top, 4)
    }

    private func hostDot(_ host: HostEntry) -> Color {
        if host.isOnline { return Theme.ok }
        if host.isConnecting { return Theme.warn }
        return Theme.faint
    }

    private func hostDetail(_ host: HostEntry) -> String {
        if let path = host.path?.displayLabel, !path.isEmpty {
            return "\(host.kindLabel) · \(path)"
        }
        return "\(host.kindLabel) · \(host.stateLabel)"
    }

    private var linkCard: some View {
        VStack(alignment: .leading, spacing: 10) {
            Text("配对链接")
                .font(Theme.text(10, weight: .semibold))
                .foregroundStyle(Theme.faint)

            TextField("jijm://pair?...", text: $link, axis: .vertical)
                .font(Theme.mono(12))
                .foregroundStyle(Theme.text)
                .tint(Theme.text)
                .textFieldStyle(.plain)
                .lineLimit(2...4)
                .autocorrectionDisabled()
                .textInputAutocapitalization(.never)
                .focused($linkFocused)
                .padding(.horizontal, 12)
                .padding(.vertical, 10)
                .background(
                    Theme.surface,
                    in: RoundedRectangle(cornerRadius: 10, style: .continuous)
                )
                .overlay {
                    RoundedRectangle(cornerRadius: 10, style: .continuous)
                        .strokeBorder(Theme.line, lineWidth: 1)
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
                            .tint(Theme.onPrimary)
                    }
                    Text(isPairing ? "正在配对…" : "配对")
                        .font(Theme.text(14, weight: .medium))
                }
                .foregroundStyle(Theme.onPrimary)
                .frame(maxWidth: .infinity)
                .frame(height: 48)
                .background(
                    Theme.accent.opacity(canPair ? 1 : 0.32),
                    in: RoundedRectangle(cornerRadius: 12, style: .continuous)
                )
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .disabled(!canPair)
            .accessibilityIdentifier("connection.pair")
            .accessibilityLabel("配对")

            Text("链接包含配对密钥，请勿分享。手机与 Mac 需在同一局域网、都安装 Tailscale，或配对链接包含中转地址。")
                .font(Theme.text(11))
                .foregroundStyle(Theme.faint)
                .fixedSize(horizontal: false, vertical: true)
                .accessibilityIdentifier("connection.hint")
        }
        .padding(.top, 6)
    }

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
        model.connectionPath?.displayLabel
    }

    private var canPair: Bool {
        !isPairing && !link.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
    }

    private func scan() {
        guard canScan else {
            errorText = "此设备不支持扫描，请手动输入地址。"
            withAnimation(.easeOut(duration: 0.14)) {
                showLinkEntry = true
            }
            return
        }
        errorText = nil
        showScanner = true
    }

    private func handleScannedCode(_ code: String) {
        guard let url = URL(string: code) else {
            errorText = "二维码内容不是有效的配对链接"
            Haptics.error()
            return
        }
        link = code
        pair(url: url)
    }

    private func pair() {
        let trimmed = link.trimmingCharacters(in: .whitespacesAndNewlines)
        guard let url = URL(string: trimmed) else {
            errorText = "配对链接无效"
            Haptics.error()
            return
        }
        pair(url: url)
    }

    private func pair(url: URL) {
        errorText = nil
        isPairingRequested = true
        Task {
            let connected = await model.handlePairingURL(url)
            isPairingRequested = false
            if !connected { Haptics.error() }
            evaluateState()
        }
    }

    private func evaluateState() {
        if isConnected {
            errorText = nil
            guard !succeeded else { return }
            guard !connectedAtAppear
                || model.hostEntries.count > hostCountAtAppear else {
                return
            }
            succeeded = true
            Haptics.success()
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
