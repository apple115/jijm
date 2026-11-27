import SwiftUI

/// The personal shell in full screen. Mirrors the desktop's shell via live
/// VT/ANSI frames (`shell.attach`) for full color and TUI support, falling back
/// to the plain-text projection (`shell.watch`) only when the host explicitly
/// does not support VT mirroring or the shell is not yet running.
struct ShellView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss

    @AppStorage(TerminalFontSizing.storageKey) private var fontSize: Double = TerminalFontSizing.defaultSize

    @State private var session = TerminalSessionHandle()
    @State private var followTail = true
    @State private var actionInFlight = false

    private let bottomID = "shell.bottom"

    private var status: ShellStatusPayload? { model.shellStatus }

    /// Both halves matter: the desktop reports `running` only in the
    /// connected phase, and the phone must still hold a live connection. The
    /// last projection is kept across a reconnect, so `running` alone would
    /// leave the field enabled while offline.
    private var canInput: Bool {
        status?.running == true && model.toolHostReady
    }

    private var shownStatus: String {
        guard let status, !status.status.isEmpty else { return "未启动" }
        return status.status
    }

    private var showsStart: Bool {
        switch status?.state {
        case nil, "none", "exited", "failed": return true
        default: return false
        }
    }

    private var showsRestart: Bool {
        switch status?.state {
        case "connected", "failed": return true
        default: return false
        }
    }

    private var hostText: String {
        guard let host = status?.host, !host.isEmpty else { return "—" }
        return host
    }

    private var cwdText: String {
        guard let cwd = status?.cwd, !cwd.isEmpty else { return "—" }
        return cwd
    }

    var body: some View {
        let currentHost = model.effectiveToolHostID

        VStack(spacing: 0) {
            topBar
            divider
            ToolHostBar()
            statusBar
            divider

            TerminalSessionView(
                handle: session,
                sessionKey: currentHost ?? "single",
                readyEpoch: model.toolHostReadyEpoch,
                isConnected: model.toolHostReady,
                canAttach: canInput,
                showVTView: canInput && !session.isUnsupported,
                showStatusStrip: !session.isUnsupported,
                showsFallbackDraftWhenUnattached: true,
                accessibilityPrefix: "shell",
                vtAccessibilityID: "shell.output",
                vtAccessibilityLabel: "个人 Shell 输出",
                vtAccessibilityValue: model.shellText.isEmpty ? " " : model.shellText,
                draftFieldIdentifier: "shell.input.field",
                draftSendIdentifier: "shell.input.send",
                onAttach: { cols, rows, onFrame in
                    await model.attachShell(cols: cols, rows: rows, onFrame: onFrame)
                },
                onRawInput: { data in
                    guard model.effectiveToolHostID == currentHost else { return }
                    await model.sendShellRaw(data)
                },
                onResize: { cols, rows in
                    guard model.effectiveToolHostID == currentHost else { return }
                    await model.resizeShell(cols: cols, rows: rows)
                },
                onDetach: {
                    // `selectToolHost` already detaches the previous host and
                    // updates `effectiveToolHostID`; scope this detach so a host
                    // switch never tears down the newly selected host's stream.
                    if model.effectiveToolHostID == currentHost {
                        await model.detachShell()
                    }
                },
                onFallbackKey: { key in
                    await model.sendShellKeys([key])
                },
                onFallbackDraft: { text in
                    await model.sendShellInput(text, enter: true)
                },
                onEpochWillReload: {
                    await model.watchShell()
                },
                fallbackContent: {
                    plainTextOutput
                }
            )
        }
        .background(Theme.terminalBackground.ignoresSafeArea())
        .preferredColorScheme(.dark)
        .hostPreviewLinks { model.toolClient() }
        .onAppear {
            Task { await model.watchShell() }
        }
        .onChange(of: model.effectiveToolHostID) { _, _ in
            Task { await model.watchShell() }
        }
        .onDisappear {
            Task { await model.unwatchShell() }
        }
    }

    private var divider: some View {
        Rectangle()
            .fill(Theme.terminalHeaderLine)
            .frame(height: 0.5)
    }

    // MARK: - Top bar

    private var topBar: some View {
        HStack(spacing: 10) {
            Button {
                dismiss()
            } label: {
                Image(systemName: "xmark")
                    .font(.system(size: 16, weight: .semibold))
                    .foregroundStyle(Theme.terminalText)
                    .frame(width: 40, height: 40)
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityIdentifier("shell.close")
            .accessibilityLabel("关闭 Shell")

            VStack(alignment: .leading, spacing: 2) {
                Text("个人 Shell")
                    .font(Theme.text(15, weight: .semibold))
                    .foregroundStyle(Theme.terminalText)
                    .accessibilityIdentifier("shell.title")

                HStack(spacing: 5) {
                    Text(hostText)
                        .font(Theme.mono(10.5))
                        .foregroundStyle(Theme.terminalHeaderText)
                        .lineLimit(1)
                        .truncationMode(.tail)
                        .accessibilityIdentifier("shell.host")

                    Text("·")
                        .font(Theme.mono(10.5))
                        .foregroundStyle(Theme.terminalFaint)

                    Text(cwdText)
                        .font(Theme.mono(10.5))
                        .foregroundStyle(Theme.terminalFaint)
                        .lineLimit(1)
                        .truncationMode(.middle)
                        .accessibilityIdentifier("shell.cwd")
                }
            }

            Spacer(minLength: 0)

            Menu {
                TerminalFontMenuSection(handle: session, fontSize: $fontSize)

                Divider()

                Button("重连终端") {
                    Task {
                        await model.watchShell()
                        await session.reload()
                    }
                }
                .disabled(!canInput)
            } label: {
                Image(systemName: "ellipsis.circle")
                    .font(.system(size: 17))
                    .foregroundStyle(Theme.terminalText)
                    .frame(width: 36, height: 36)
                    .contentShape(Rectangle())
            }
            .accessibilityIdentifier("shell.menu")
            .accessibilityLabel("Shell 菜单")
        }
        .padding(.horizontal, 12)
        .frame(height: 52)
    }

    // MARK: - Status

    private var statusBar: some View {
        HStack(spacing: 7) {
            Circle()
                .fill(stateColor)
                .frame(width: 7, height: 7)

            Text(shownStatus)
                .font(Theme.text(12.5, weight: .medium))
                .foregroundStyle(Theme.terminalText)
                .lineLimit(1)
                .accessibilityIdentifier("shell.status")
                .accessibilityLabel(shownStatus)

            Spacer(minLength: 6)

            if showsStart {
                shellAction(
                    "启动 Shell",
                    identifier: "shell.start",
                    accent: true
                ) {
                    await model.startShell()
                }
            }

            if showsRestart {
                shellAction(
                    "重启 Shell",
                    identifier: "shell.restart",
                    accent: false
                ) {
                    await model.restartShell()
                }
            }
        }
        .padding(.horizontal, 14)
        .frame(height: 44)
    }

    private var stateColor: Color {
        switch status?.state {
        case "connected": return Theme.terminalGreen
        case "starting", "reconnecting": return Theme.terminalYellow
        case "exited", "failed": return Theme.danger
        default: return Theme.terminalFaint
        }
    }

    private func shellAction(
        _ title: String,
        identifier: String,
        accent: Bool,
        action: @escaping () async -> Void
    ) -> some View {
        Button {
            guard !actionInFlight else { return }
            actionInFlight = true
            Task {
                await action()
                actionInFlight = false
            }
        } label: {
            Text(title)
                .font(Theme.text(11.5, weight: .medium))
                .foregroundStyle(accent ? Theme.terminalAccent : Theme.terminalText)
                .padding(.horizontal, 10)
                .frame(height: 25)
                .background(
                    accent ? Theme.accentSoft : Theme.terminalHeaderLine,
                    in: RoundedRectangle(cornerRadius: 7, style: .continuous)
                )
                .overlay {
                    RoundedRectangle(cornerRadius: 7, style: .continuous)
                        .strokeBorder(Theme.terminalHeaderLine, lineWidth: 0.5)
                }
                // Visual stays 25 pt; the touch target reaches 44 pt.
                .frame(minHeight: 44)
                .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .disabled(actionInFlight || !model.toolHostReady)
        .opacity(actionInFlight || !model.toolHostReady ? 0.55 : 1)
        .accessibilityIdentifier(identifier)
        .accessibilityLabel(title)
    }

    // MARK: - Plain-text fallback

    private var plainTextOutput: some View {
        ScrollViewReader { proxy in
            ScrollView {
                VStack(alignment: .leading, spacing: 0) {
                    Text(model.shellText.isEmpty ? " " : model.shellText)
                        .font(Theme.mono(12))
                        .lineSpacing(4.5)
                        .foregroundStyle(Theme.terminalText)
                        .textSelection(.enabled)
                        .fixedSize(horizontal: false, vertical: true)
                        .frame(maxWidth: .infinity, alignment: .topLeading)
                        .accessibilityIdentifier("shell.output")
                        .accessibilityLabel("个人 Shell 输出")
                        // The label stays human, the live screen text rides in
                        // the value so VoiceOver and the smoke test read it.
                        .accessibilityValue(model.shellText.isEmpty ? " " : model.shellText)

                    Color.clear
                        .frame(height: 1)
                        .id(bottomID)
                }
                .padding(.horizontal, 14)
                .padding(.vertical, 12)
            }
            .scrollDismissesKeyboard(.interactively)
            .jijmDismissKeyboardOnTap()
            .simultaneousGesture(
                DragGesture(minimumDistance: 8).onChanged { value in
                    if value.translation.height < -12 {
                        followTail = false
                    } else if value.translation.height > 12 {
                        followTail = true
                    }
                }
            )
            .onChange(of: model.shellText) { _, _ in
                guard followTail else { return }
                withAnimation(.easeOut(duration: 0.12)) {
                    proxy.scrollTo(bottomID, anchor: .bottom)
                }
            }
            .onAppear {
                proxy.scrollTo(bottomID, anchor: .bottom)
            }
        }
    }
}
