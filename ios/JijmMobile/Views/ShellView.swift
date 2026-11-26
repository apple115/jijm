import SwiftUI

/// The personal shell in full screen. Mirrors the desktop's shell via live
/// VT/ANSI frames (`shell.attach`) for full color and TUI support, falling back
/// to the plain-text projection (`shell.watch`) when the host does not support
/// VT mirroring or the shell is not yet running.
struct ShellView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss

    @State private var command = ""
    @State private var followTail = true
    @State private var actionInFlight = false
    @State private var terminalController = VTerminalController()
    @State private var vtAttached = false
    @State private var vtUnsupported = false
    @FocusState private var inputFocused: Bool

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

    private var submitEnabled: Bool {
        canInput
            && !command.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
    }

    var body: some View {
        VStack(spacing: 0) {
            topBar
            divider
            ToolHostBar()
            statusBar
            divider
            output
            divider
            keyBar
            inputBar
        }
        .background(Theme.terminalBackground.ignoresSafeArea())
        .preferredColorScheme(.dark)
        .hostPreviewLinks { model.toolClient() }
        .onAppear {
            Task {
                await model.watchShell()
                await attachVTIfPossible()
            }
        }
        .onChange(of: model.effectiveToolHostID) { _, _ in
            Task {
                vtAttached = false
                await model.watchShell()
                await attachVTIfPossible()
            }
        }
        .onChange(of: canInput) { _, ready in
            Task {
                if ready {
                    await attachVTIfPossible()
                } else if vtAttached {
                    vtAttached = false
                    await model.detachShell()
                }
            }
        }
        .onDisappear {
            if vtAttached {
                vtAttached = false
                Task { await model.detachShell() }
            }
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

    // MARK: - Output

    @ViewBuilder
    private var output: some View {
        if vtAttached {
            VTerminalView(
                controller: terminalController,
                fontSize: 11.5,
                onRawInput: { data in
                    guard canInput else { return }
                    Task { await model.sendShellRaw(data) }
                },
                onResize: { cols, rows in
                    guard vtAttached else { return }
                    Task { await model.resizeShell(cols: cols, rows: rows) }
                }
            )
            .padding(.horizontal, 4)
            .padding(.top, 4)
            .background(Theme.terminalBackground)
            .accessibilityIdentifier("shell.output")
            .accessibilityLabel("个人 Shell 输出")
            .accessibilityValue(model.shellText.isEmpty ? " " : model.shellText)
        } else {
            plainTextOutput
        }
    }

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

    // MARK: - Keys

    private struct ShellKey: Identifiable {
        /// Accessibility id, e.g. shell.key.ctrl-c.
        let id: String
        /// Wire token from the server's named-key allowlist, e.g. ctrl+c.
        let key: String
        let label: String
        let accessibilityLabel: String
    }

    private static let keys: [ShellKey] = [
        ShellKey(id: "esc", key: "esc", label: "esc", accessibilityLabel: "Esc 键"),
        ShellKey(id: "tab", key: "tab", label: "tab", accessibilityLabel: "Tab 键"),
        ShellKey(id: "up", key: "up", label: "↑", accessibilityLabel: "上方向键"),
        ShellKey(id: "down", key: "down", label: "↓", accessibilityLabel: "下方向键"),
        ShellKey(id: "left", key: "left", label: "←", accessibilityLabel: "左方向键"),
        ShellKey(id: "right", key: "right", label: "→", accessibilityLabel: "右方向键"),
        ShellKey(id: "ctrl-c", key: "ctrl+c", label: "⌃C", accessibilityLabel: "Ctrl+C")
    ]

    private var keyBar: some View {
        ScrollView(.horizontal, showsIndicators: false) {
            HStack(spacing: 7) {
                ForEach(Self.keys) { key in
                    Button {
                        Task { await model.sendShellKeys([key.key]) }
                    } label: {
                        Text(key.label)
                            .font(Theme.mono(12, weight: .medium))
                            .foregroundStyle(Theme.terminalText)
                            .padding(.horizontal, 9)
                            .frame(minWidth: 42)
                            .frame(height: 34)
                            .background(
                                Theme.terminalHeaderLine,
                                in: RoundedRectangle(cornerRadius: 7, style: .continuous)
                            )
                            .overlay {
                                RoundedRectangle(cornerRadius: 7, style: .continuous)
                                    .strokeBorder(
                                        Theme.terminalDim.opacity(0.25),
                                        lineWidth: 0.5
                                    )
                            }
                            .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                    .disabled(!canInput)
                    .opacity(canInput ? 1 : 0.35)
                    .accessibilityIdentifier("shell.key.\(key.id)")
                    .accessibilityLabel(key.accessibilityLabel)
                }
            }
            .padding(.horizontal, 12)
            .padding(.vertical, 7)
        }
    }

    // MARK: - Input

    private var inputBar: some View {
        HStack(spacing: 8) {
            TextField("输入命令…", text: $command)
                .font(Theme.mono(13))
                .foregroundStyle(Theme.terminalText)
                .tint(Theme.terminalAccent)
                .textFieldStyle(.plain)
                .submitLabel(.send)
                .onSubmit(sendCommand)
                .disabled(!canInput)
                .padding(.horizontal, 12)
                .frame(height: 38)
                .background(
                    Theme.terminalHeaderLine,
                    in: RoundedRectangle(cornerRadius: 9, style: .continuous)
                )
                .overlay {
                    RoundedRectangle(cornerRadius: 9, style: .continuous)
                        .strokeBorder(Theme.terminalDim.opacity(0.25), lineWidth: 0.5)
                }
                .focused($inputFocused)
                .accessibilityIdentifier("shell.input.field")
                .accessibilityLabel("输入命令")

            Button(action: sendCommand) {
                Image(systemName: "arrow.up")
                    .font(.system(size: 15, weight: .semibold))
                    .foregroundStyle(.white)
                    .frame(width: 34, height: 34)
                    .background(
                        submitEnabled ? Theme.accent : Theme.terminalHeaderLine,
                        in: Circle()
                    )
            }
            .buttonStyle(.plain)
            .disabled(!submitEnabled)
            .accessibilityIdentifier("shell.input.send")
            .accessibilityLabel("发送")
        }
        .padding(.horizontal, 12)
        .padding(.top, 7)
        .padding(.bottom, 8)
        .background(Theme.terminalBackground)
    }

    private func attachVTIfPossible() async {
        guard canInput, !vtAttached, !vtUnsupported else { return }
        let size = terminalController.gridSize
        terminalController.reset()
        let result = await model.attachShell(cols: size.cols, rows: size.rows) { frame in
            if !frame.data.isEmpty {
                terminalController.feed(frame.data)
            }
        }
        if result != nil {
            vtAttached = true
            let settled = terminalController.gridSize
            if settled.cols != size.cols || settled.rows != size.rows {
                await model.resizeShell(cols: settled.cols, rows: settled.rows)
            }
        } else {
            vtUnsupported = true
        }
    }

    private func sendCommand() {
        let text = command
        guard !text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty else { return }
        guard canInput else { return }
        Task {
            if await model.sendShellInput(text, enter: true) {
                command = ""
            }
        }
    }
}
