import SwiftUI

/// One chat's read-only workbench. The terminal is the worker run, changes are
/// the project's Git working tree and files browse the project on the Mac; all
/// three read the facts the desktop already projects, nothing is written from
/// the phone. The page is reached with the chat's 工作区 button, so Back always
/// returns to the conversation.
struct WorkbenchView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss

    let chatID: String

    @State private var segment: WorkbenchSegment = .terminal

    private var chat: ChatSummary? { model.chat(id: chatID) }

    private var run: Run? {
        guard let runID = chat?.runID else { return nil }
        return model.run(id: runID, chatID: chat?.id ?? "")
    }

    /// The chat's project is authoritative; a run carries its own project id
    /// when the chat projection is missing it.
    private var projectID: String {
        if let id = chat?.projectID, !id.isEmpty {
            return id
        }
        return run?.projectID ?? ""
    }

    var body: some View {
        VStack(spacing: 0) {
            segmentControl
                .padding(.horizontal, 16)
                .padding(.top, 14)

            switch segment {
            case .terminal:
                if let run {
                    RunTerminalPane(run: run)
                } else {
                    emptyTerminal
                }
            case .changes:
                GitChangesView(projectID: projectID)
            case .files:
                ChatFilesPane(projectID: projectID)
            }
        }
        .background(Theme.background.ignoresSafeArea())
        .navigationBarTitleDisplayMode(.inline)
        .navigationBarBackButtonHidden(true)
        .toolbar {
            ToolbarItem(placement: .topBarLeading) {
                Button {
                    dismiss()
                } label: {
                    HStack(spacing: 1) {
                        Image(systemName: "chevron.left")
                            .font(.system(size: 18, weight: .semibold))
                        Text("对话")
                            .font(Theme.text(16))
                    }
                    .foregroundStyle(Theme.accent)
                    .frame(minWidth: 64, alignment: .leading)
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityIdentifier("workbench.back")
                .accessibilityLabel("返回对话")
            }
            .jijmPlainBackground()

            ToolbarItem(placement: .principal) {
                Text("工作区")
                    .font(Theme.text(15, weight: .semibold))
                    .foregroundStyle(Theme.text)
                    .lineLimit(1)
                    .accessibilityIdentifier("workbench.title")
            }
        }
        .toolbarBackground(Theme.background, for: .navigationBar)
        .toolbarBackground(.visible, for: .navigationBar)
        .toolbar(.hidden, for: .tabBar)
        .leadingEdgeBackGesture {
            dismiss()
        }
        .onAppear {
            segment = model.workbenchSegment(for: chatID)
        }
        .task(id: run?.key) {
            guard let runID = run?.id else { return }
            await model.watchTerminal(runID: runID, hostID: run?.hostID)
        }
        .onDisappear {
            Task { await model.unwatchTerminal() }
        }
    }

    private var segmentControl: some View {
        HStack(spacing: 2) {
            ForEach(WorkbenchSegment.allCases) { item in
                Button {
                    withAnimation(.easeOut(duration: 0.12)) {
                        segment = item
                    }
                    model.rememberWorkbenchSegment(item, chatID: chatID)
                } label: {
                    Text(item.title)
                        .font(Theme.text(13, weight: segment == item ? .semibold : .regular))
                        .foregroundStyle(segment == item ? Theme.text : Theme.muted)
                        .frame(maxWidth: .infinity)
                        .frame(height: 30)
                        .background(
                            segment == item ? Theme.surface : Color.clear,
                            in: RoundedRectangle(cornerRadius: 7, style: .continuous)
                        )
                        .shadow(
                            color: segment == item ? Theme.selectedShadow : .clear,
                            radius: 2,
                            y: 1
                        )
                        // Visual stays 30 pt; the row gives every segment a
                        // full 44 pt touch target.
                        .frame(minHeight: 44)
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityIdentifier(item.accessibilityID)
                .accessibilityAddTraits(segment == item ? .isSelected : [])
            }
        }
        .padding(2)
        .frame(height: 34)
        .background(Theme.raise, in: RoundedRectangle(cornerRadius: 9, style: .continuous))
    }

    private var emptyTerminal: some View {
        VStack(spacing: 8) {
            Image(systemName: "terminal")
                .font(.system(size: 24, weight: .light))
                .foregroundStyle(Theme.faint)

            Text("还没有运行")
                .font(Theme.text(15, weight: .medium))
                .foregroundStyle(Theme.text)
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .accessibilityElement(children: .contain)
        .accessibilityIdentifier("workbench.empty")
    }
}

// MARK: - Terminal pane

/// The run's terminal projection: status, metadata, the tail and the two
/// terminal actions. Extracted from the old run page so the workbench can host
/// it beside the changes and files panes.
struct RunTerminalPane: View {
    @Environment(AppModel.self) private var model

    let run: Run

    @State private var showFullTerminal = false
    @State private var showInterruptConfirm = false
    @State private var followTerminal = true

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            statusRow(run)
            metaCard(run)
            TerminalCard(run: run, followTail: $followTerminal)

            Spacer(minLength: 12)

            HStack(spacing: 10) {
                Button {
                    showInterruptConfirm = true
                } label: {
                    HStack(spacing: 7) {
                        Image(systemName: "stop.circle")
                            .font(.system(size: 15))
                        Text("中断运行")
                            .font(Theme.text(14, weight: .medium))
                    }
                    .foregroundStyle(canInterrupt(run) ? Theme.danger : Theme.faint)
                    .frame(maxWidth: .infinity)
                    .frame(height: 44)
                    .background(Theme.surface, in: RoundedRectangle(cornerRadius: 11, style: .continuous))
                    .overlay {
                        RoundedRectangle(cornerRadius: 11, style: .continuous)
                            .strokeBorder(Theme.lineStrong, lineWidth: 0.5)
                    }
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .disabled(!canInterrupt(run))
                .accessibilityIdentifier("run.interrupt")
                .accessibilityLabel("中断运行")

                Button {
                    showFullTerminal = true
                } label: {
                    HStack(spacing: 7) {
                        Image(systemName: "terminal")
                            .font(.system(size: 16))
                        Text("全屏终端")
                            .font(Theme.text(14, weight: .semibold))
                    }
                    .foregroundStyle(.white)
                    .frame(maxWidth: .infinity)
                    .frame(height: 44)
                    .background(Theme.accent, in: RoundedRectangle(cornerRadius: 11, style: .continuous))
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityIdentifier("run.openTerminal")
                .accessibilityLabel("打开全屏终端")
            }
        }
        .padding(.horizontal, 16)
        .padding(.top, 14)
        .padding(.bottom, 14)
        .fullScreenCover(isPresented: $showFullTerminal) {
            FullScreenTerminal(run: run)
        }
        .confirmationDialog(
            "中断这次运行？",
            isPresented: $showInterruptConfirm,
            titleVisibility: .visible
        ) {
            Button("中断运行", role: .destructive) {
                Task { await model.interrupt(runID: run.id, hostID: run.hostID) }
            }
            Button("取消", role: .cancel) {}
        } message: {
            Text("运行中的 worker 会被要求停止。")
        }
    }

    private func canInterrupt(_ run: Run) -> Bool {
        (run.status == .running || run.status == .awaitingApproval) && model.isHostReady(run.hostID)
    }

    // MARK: - Status & metadata

    private func statusRow(_ run: Run) -> some View {
        HStack(spacing: 8) {
            HStack(spacing: 6) {
                ZStack {
                    Circle()
                        .fill(statusColor(run).opacity(0.18))
                        .frame(width: 13, height: 13)
                    Circle()
                        .fill(statusColor(run))
                        .frame(width: 7, height: 7)
                }

                Text(run.status.label)
                    .font(Theme.text(12.5, weight: .semibold))
                    .accessibilityIdentifier("run.status")
                    .accessibilityLabel(run.status.label)
            }
            .foregroundStyle(statusColor(run))
            .padding(.horizontal, 9)
            .frame(height: 26)
            .background(statusSoftColor(run), in: Capsule())

            Text(run.subtitle)
                .font(Theme.text(12.5))
                .foregroundStyle(Theme.faint)
                .lineLimit(1)
                .accessibilityIdentifier("run.subtitle")
                .accessibilityLabel(run.subtitle)

            Spacer(minLength: 4)

            Text(run.elapsed)
                .font(Theme.mono(11.5))
                .foregroundStyle(Theme.faint)
                .accessibilityIdentifier("run.elapsed")
                .accessibilityLabel(run.elapsed)
        }
    }

    private func statusColor(_ run: Run) -> Color {
        switch run.status {
        case .running: return Theme.accent
        case .awaitingApproval: return Theme.warn
        case .completed: return Theme.ok
        case .unknown: return Theme.muted
        }
    }

    private func statusSoftColor(_ run: Run) -> Color {
        switch run.status {
        case .running: return Theme.accentSoft
        case .awaitingApproval: return Theme.warnSoft
        case .completed: return Theme.okSoft
        case .unknown: return Theme.raise
        }
    }

    private func metaCard(_ run: Run) -> some View {
        PanelCard {
            VStack(spacing: 0) {
                HStack(spacing: 0) {
                    metaCell("机器", run.machine.isEmpty ? "—" : run.machine, identifier: "run.meta.machine")
                    Rectangle()
                        .fill(Theme.line)
                        .frame(width: 0.5, height: 54)
                    metaCell("终端", run.terminalID, mono: true, identifier: "run.meta.terminal")
                }

                Hairline()

                HStack(spacing: 0) {
                    metaCell("分支", run.branch.isEmpty ? "—" : run.branch, mono: true, identifier: "run.meta.branch")
                    Rectangle()
                        .fill(Theme.line)
                        .frame(width: 0.5, height: 54)
                    metaCell("项目", run.project.isEmpty ? "—" : run.project, identifier: "run.meta.project")
                }
            }
        }
    }

    private func metaCell(_ key: String, _ value: String, mono: Bool = false, identifier: String) -> some View {
        VStack(alignment: .leading, spacing: 2) {
            Text(key)
                .font(Theme.text(11))
                .foregroundStyle(Theme.faint)

            Text(value)
                .font(mono ? Theme.mono(12.5) : Theme.text(14, weight: .medium))
                .foregroundStyle(Theme.text)
                .lineLimit(1)
                .accessibilityIdentifier(identifier)
                .accessibilityLabel("\(key)，\(value)")
        }
        .padding(.horizontal, 13)
        .padding(.vertical, 10)
        .frame(maxWidth: .infinity, minHeight: 54, maxHeight: 54, alignment: .leading)
    }
}

// MARK: - Full-screen terminal

private struct FullScreenTerminal: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss

    let run: Run

    @State private var followTail = true
    private let bottomID = "terminal.fullscreen.bottom"

    /// Shortcut keys are meaningful only while the worker is live: a finished
    /// or unknown run has no terminal to type into.
    private var canSendKeys: Bool {
        (run.status == .running || run.status == .awaitingApproval) && model.isHostReady(run.hostID)
    }

    private struct ShortcutKey: Identifiable {
        let id: String
        let label: String
        let accessibilityID: String
        let accessibilityLabel: String
    }

    private static let shortcutKeys: [ShortcutKey] = [
        ShortcutKey(id: "esc", label: "esc",
                    accessibilityID: "run.terminal.key.esc", accessibilityLabel: "Esc 键"),
        ShortcutKey(id: "tab", label: "tab",
                    accessibilityID: "run.terminal.key.tab", accessibilityLabel: "Tab 键"),
        ShortcutKey(id: "up", label: "↑",
                    accessibilityID: "run.terminal.key.up", accessibilityLabel: "上方向键"),
        ShortcutKey(id: "down", label: "↓",
                    accessibilityID: "run.terminal.key.down", accessibilityLabel: "下方向键"),
        ShortcutKey(id: "left", label: "←",
                    accessibilityID: "run.terminal.key.left", accessibilityLabel: "左方向键"),
        ShortcutKey(id: "right", label: "→",
                    accessibilityID: "run.terminal.key.right", accessibilityLabel: "右方向键"),
        ShortcutKey(id: "ctrl+c", label: "⌃C",
                    accessibilityID: "run.terminal.key.ctrlC", accessibilityLabel: "Ctrl+C"),
        ShortcutKey(id: "ctrl+d", label: "⌃D",
                    accessibilityID: "run.terminal.key.ctrlD", accessibilityLabel: "Ctrl+D"),
        ShortcutKey(id: "enter", label: "⏎",
                    accessibilityID: "run.terminal.key.enter", accessibilityLabel: "回车")
    ]

    var body: some View {
        VStack(spacing: 0) {
            HStack(spacing: 10) {
                Button {
                    dismiss()
                } label: {
                    Image(systemName: "xmark")
                        .font(.system(size: 17, weight: .semibold))
                        .foregroundStyle(Theme.terminalText)
                        .frame(width: 40, height: 40)
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityIdentifier("run.terminal.close")
                .accessibilityLabel("关闭终端")

                VStack(alignment: .leading, spacing: 1) {
                    Text("全屏终端 · 快捷键输入")
                        .font(Theme.mono(10.5))
                        .foregroundStyle(Theme.terminalHeaderText)
                        .accessibilityIdentifier("run.terminal.fullscreen")
                    Text(run.name)
                        .font(Theme.text(15, weight: .semibold))
                        .foregroundStyle(Theme.terminalText)
                }

                Spacer(minLength: 0)

                Text(run.terminalID)
                    .font(Theme.mono(10.5))
                    .foregroundStyle(Theme.terminalHeaderText)
            }
            .padding(.horizontal, 12)
            .frame(height: 52)
            .background(Theme.terminalBackground)

            Rectangle()
                .fill(Theme.terminalHeaderLine)
                .frame(height: 0.5)

            ScrollViewReader { proxy in
                ScrollView {
                    VStack(spacing: 0) {
                        TerminalOutputText(run: run, large: true)
                            .frame(maxWidth: .infinity, alignment: .topLeading)
                        Color.clear
                            .frame(height: 1)
                            .id(bottomID)
                    }
                }
                .simultaneousGesture(
                    DragGesture(minimumDistance: 8).onChanged { value in
                        if value.translation.height < -12 {
                            followTail = false
                        } else if value.translation.height > 12 {
                            followTail = true
                        }
                    }
                )
                .onChange(of: run.terminalText) { _, _ in
                    guard followTail else { return }
                    proxy.scrollTo(bottomID, anchor: .bottom)
                }
                .onAppear {
                    proxy.scrollTo(bottomID, anchor: .bottom)
                }
            }

            Rectangle()
                .fill(Theme.terminalHeaderLine)
                .frame(height: 0.5)

            keyBar
        }
        .background(Theme.terminalBackground.ignoresSafeArea())
        .preferredColorScheme(.dark)
    }

    /// One tap sends exactly one named key, matching the desktop allowlist.
    private var keyBar: some View {
        ScrollView(.horizontal, showsIndicators: false) {
            HStack(spacing: 8) {
                ForEach(Self.shortcutKeys) { key in
                    Button {
                        Task { await model.sendKeys(runID: run.id, hostID: run.hostID, keys: [key.id]) }
                    } label: {
                        Text(key.label)
                            .font(Theme.mono(12, weight: .medium))
                            .foregroundStyle(Theme.terminalText)
                            .padding(.horizontal, 9)
                            .frame(minWidth: 44)
                            .frame(height: 38)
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
                    .disabled(!canSendKeys)
                    .opacity(canSendKeys ? 1 : 0.35)
                    .accessibilityIdentifier(key.accessibilityID)
                    .accessibilityLabel(key.accessibilityLabel)
                }
            }
            .padding(.horizontal, 12)
            .padding(.vertical, 8)
        }
        .background(Theme.terminalBackground)
    }
}
