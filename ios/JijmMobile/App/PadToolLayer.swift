import SwiftUI

struct PadDiffFloat: View {
    let projectID: String
    let onClose: () -> Void

    var body: some View {
        VStack(spacing: 0) {
            HStack(spacing: 8) {
                Text("变更")
                    .font(Theme.text(13, weight: .semibold))
                    .foregroundStyle(Theme.text)

                Spacer(minLength: 4)

                Button(action: onClose) {
                    Image(systemName: "xmark")
                        .font(.system(size: 12, weight: .semibold))
                        .foregroundStyle(Theme.muted)
                        .frame(width: 32, height: 32)
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityIdentifier("pad.tool.float.close")
                .accessibilityLabel("关闭变更")
            }
            .padding(.leading, 12)
            .padding(.trailing, 4)
            .frame(height: 40)

            Hairline()

            GitChangesView(projectID: projectID)
                .id(projectID)
        }
        .background(Theme.background)
        .clipShape(RoundedRectangle(cornerRadius: 14, style: .continuous))
        .overlay {
            RoundedRectangle(cornerRadius: 14, style: .continuous)
                .strokeBorder(Theme.line, lineWidth: 0.5)
        }
        .shadow(color: Theme.panelShadow, radius: 14, x: 0, y: 4)
        .accessibilityElement(children: .contain)
        .accessibilityIdentifier("pad.tool.float")
    }
}

struct PadToolPage: View {
    @Environment(AppModel.self) private var model
    @State private var screenCastTarget: String?

    let tool: PadTool
    let chat: ChatSummary?
    let run: Run?
    let onSelectTool: (PadTool) -> Void
    let onBack: () -> Void

    private var pageTools: [PadTool] {
        [.terminal, .files, .computer].filter {
            ($0 != .computer || model.screenCastHostID != nil) &&
                $0.isAvailable(projectID: chat?.projectID, hasRun: run != nil)
        }
    }

    var body: some View {
        VStack(spacing: 0) {
            if tool != .computer || (screenCastTarget ?? model.screenCastHostID) == nil {
                pageBar
            }
            pageContent
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .background(Theme.background)
        .accessibilityElement(children: .contain)
        .accessibilityIdentifier("pad.tool.page")
        .onChange(of: tool, initial: true) { _, selected in
            screenCastTarget = selected == .computer ? model.screenCastHostID : nil
        }
        .onChange(of: model.screenCastHostID) { _, host in
            if tool == .computer && screenCastTarget == nil { screenCastTarget = host }
        }
    }

    private var pageBar: some View {
        HStack(spacing: 8) {
            Button(action: onBack) {
                HStack(spacing: 4) {
                    Image(systemName: "chevron.left")
                        .font(.system(size: 11, weight: .semibold))

                    Text("对话")
                        .font(Theme.text(12.5, weight: .medium))
                }
                .foregroundStyle(Theme.text)
                .padding(.horizontal, 10)
                .frame(height: 32)
                .background(Theme.surface, in: Capsule())
                .overlay {
                    Capsule()
                        .strokeBorder(Theme.line, lineWidth: 0.5)
                }
                .frame(height: 44)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityIdentifier("pad.tool.page.back")
            .accessibilityLabel("返回对话")

            ForEach(pageTools) { page in
                segment(page)
            }

            Spacer(minLength: 0)
        }
        .padding(.horizontal, 12)
        .frame(height: 44)
        .background(Theme.background)
        .overlay(alignment: .bottom) {
            Hairline()
        }
    }

    private func segment(_ page: PadTool) -> some View {
        let active = page == tool

        return Button {
            onSelectTool(page)
        } label: {
            HStack(spacing: 4) {
                Image(systemName: page.systemImage)
                    .font(.system(size: 12))

                Text(page.title)
                    .font(Theme.text(12.5, weight: active ? .medium : .regular))
            }
            .foregroundStyle(active ? Theme.text : Theme.muted)
            .padding(.horizontal, 10)
            .frame(height: 32)
            .background {
                if active {
                    Capsule().fill(Theme.accentSoft)
                }
            }
            .frame(height: 44)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier("pad.tool.page.\(page.rawValue)")
        .accessibilityLabel(page.title)
        .accessibilityValue(active ? "已打开" : "")
    }

    @ViewBuilder
    private var pageContent: some View {
        switch tool {
        case .terminal:
            if let run {
                PadRunTerminalPageView(run: run)
                    .id(run.key)
            } else {
                emptyPage(
                    icon: "terminal",
                    title: "没有正在进行的运行",
                    detail: "终端跟着当前对话最近的运行走。"
                )
            }

        case .files:
            if let projectID = chat?.projectID, !projectID.isEmpty {
                ChatFilesPane(projectID: projectID)
                    .id(projectID)
            } else {
                emptyPage(
                    icon: "folder",
                    title: "没有关联项目",
                    detail: "这条对话没有关联项目，没有可查看的文件。"
                )
            }

        case .computer:
            if let hostID = screenCastTarget ?? model.screenCastHostID {
                ScreenCastView(hostID: hostID, onClose: onBack)
                    .id(hostID)
            } else {
                emptyPage(icon: "display", title: "投屏不可用", detail: "连接支持投屏的 Mac 后再试。")
            }

        case .diff, .sketch:
            emptyPage(
                icon: tool.systemImage,
                title: "换个方式打开",
                detail: "\(tool.title)不在整页工具里。"
            )
        }
    }

    private func emptyPage(icon: String, title: String, detail: String) -> some View {
        VStack(spacing: 10) {
            Image(systemName: icon)
                .font(.system(size: 22))
                .foregroundStyle(Theme.faint)

            Text(title)
                .font(Theme.text(13, weight: .semibold))
                .foregroundStyle(Theme.muted)

            Text(detail)
                .font(Theme.text(12))
                .foregroundStyle(Theme.faint)
                .multilineTextAlignment(.center)
                .fixedSize(horizontal: false, vertical: true)
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .padding(24)
    }
}

/// Live worker run terminal embedded in the iPad full-page tool layer. Watches
/// the run's plain-text fallback projection and mirrors live VT/ANSI streams
/// directly inline without requiring a separate modal presentation.
private struct PadRunTerminalPageView: View {
    @Environment(AppModel.self) private var model

    let run: Run

    @AppStorage(TerminalFontSizing.storageKey) private var fontSize: Double = TerminalFontSizing.defaultSize
    @State private var session = TerminalSessionHandle()
    @State private var showInterruptConfirm = false

    private var liveRun: Run {
        model.runs.first(where: { $0.id == run.id && $0.hostID == run.hostID }) ?? run
    }

    private var isLive: Bool {
        liveRun.status == .running || liveRun.status == .awaitingApproval
    }

    private var canInterrupt: Bool {
        isLive && model.runHostReady(runID: liveRun.id, hostID: liveRun.hostID)
    }

    var body: some View {
        VStack(spacing: 0) {
            statusHeader

            Rectangle()
                .fill(Theme.terminalHeaderLine)
                .frame(height: 0.5)

            RunTerminalLiveSurface(run: liveRun, session: session)
        }
        .background(Theme.terminalBackground)
        .environment(\.colorScheme, .dark)
        .task(id: liveRun.key) {
            await model.watchTerminal(runID: liveRun.id, hostID: liveRun.hostID)
        }
        .onDisappear {
            Task { await model.unwatchTerminal() }
        }
        .confirmationDialog(
            "中断这次运行？",
            isPresented: $showInterruptConfirm,
            titleVisibility: .visible
        ) {
            Button("中断运行", role: .destructive) {
                Task { await model.interrupt(runID: liveRun.id, hostID: liveRun.hostID) }
            }
            Button("取消", role: .cancel) {}
        } message: {
            Text("运行中的 worker 会被要求停止。")
        }
    }

    private var statusHeader: some View {
        HStack(spacing: 8) {
            HStack(spacing: 5) {
                Circle()
                    .fill(statusColor)
                    .frame(width: 7, height: 7)

                Text(liveRun.status.label)
                    .font(Theme.text(12, weight: .semibold))
                    .foregroundStyle(statusColor)
                    .accessibilityIdentifier("run.status")
            }
            .padding(.horizontal, 8)
            .frame(height: 24)
            .background(statusColor.opacity(0.16), in: Capsule())

            Text(liveRun.name)
                .font(Theme.text(13.5, weight: .semibold))
                .foregroundStyle(Theme.terminalText)
                .lineLimit(1)

            Text(liveRun.terminalID)
                .font(Theme.mono(10.5))
                .foregroundStyle(Theme.terminalHeaderText)
                .padding(.horizontal, 6)
                .padding(.vertical, 2)
                .background(Theme.terminalHeaderLine, in: RoundedRectangle(cornerRadius: 4, style: .continuous))

            if !liveRun.elapsed.isEmpty {
                Text(liveRun.elapsed)
                    .font(Theme.mono(10.5))
                    .foregroundStyle(Theme.terminalHeaderText)
                    .accessibilityIdentifier("run.elapsed")
            }

            Spacer(minLength: 8)

            if isLive {
                Button {
                    showInterruptConfirm = true
                } label: {
                    HStack(spacing: 4) {
                        Image(systemName: "stop.circle")
                            .font(.system(size: 12))
                        Text("中断")
                            .font(Theme.text(11.5, weight: .medium))
                    }
                    .foregroundStyle(canInterrupt ? Theme.danger : Theme.terminalDim)
                    .padding(.horizontal, 9)
                    .frame(height: 26)
                    .background(Theme.terminalHeaderLine, in: RoundedRectangle(cornerRadius: 7, style: .continuous))
                    .frame(minHeight: 38)
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .disabled(!canInterrupt)
                .accessibilityIdentifier("run.interrupt")
                .accessibilityLabel("中断运行")
            }

            Menu {
                TerminalFontMenuSection(handle: session, fontSize: $fontSize)

                if isLive {
                    Divider()
                    Button("重连终端") {
                        Task { await session.reload() }
                    }
                    .disabled(!model.runHostReady(runID: liveRun.id, hostID: liveRun.hostID))
                }
            } label: {
                Image(systemName: "ellipsis.circle")
                    .font(.system(size: 16))
                    .foregroundStyle(Theme.terminalText)
                    .frame(width: 34, height: 38)
                    .contentShape(Rectangle())
            }
            .accessibilityIdentifier("run.terminal.menu")
            .accessibilityLabel("终端菜单")
        }
        .padding(.horizontal, 14)
        .frame(height: 44)
        .background(Theme.terminalBackground)
    }

    private var statusColor: Color {
        switch liveRun.status {
        case .running: return Theme.terminalAccent
        case .awaitingApproval: return Theme.terminalYellow
        case .completed: return Theme.terminalGreen
        case .unknown: return Theme.terminalDim
        }
    }
}

struct PadSketchSheet: View {
    let chat: ChatSummary?
    let store: SketchStore

    @State private var showPages = false
    @State private var showEditor = false

    var body: some View {
        SketchPanelView(
            chat: chat,
            store: store,
            onOpenPages: { showPages = true },
            onExpand: { showEditor = true }
        )
        .background(Theme.background)
        .sheet(isPresented: $showPages) {
            SketchPagesSheet(store: store)
                .presentationDetents([.large])
        }
        .fullScreenCover(isPresented: $showEditor) {
            SketchFullScreenView(chat: chat, store: store) {
                showEditor = false
            }
        }
    }
}
