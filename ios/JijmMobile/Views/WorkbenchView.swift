import SwiftUI

/// One chat's read-only workbench. The terminal is the worker run, changes are
/// the project's Git working tree and files browse the project on the Mac; all
/// three read the facts the desktop already projects, nothing is written from
/// the phone. The page is reached with the chat's 工作区 button, so Back always
/// returns to the conversation.
struct WorkbenchView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    let chatID: String

    @State private var segment: WorkbenchSegment = .terminal
    @State private var slideDirection: Int = 1
    @Namespace private var selection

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
        ZStack {
            switch segment {
            case .terminal:
                Group {
                    if let run {
                        RunTerminalPane(run: run)
                    } else {
                        emptyTerminal
                    }
                }
                .id(WorkbenchSegment.terminal)
                .transition(paneTransition)
            case .changes:
                GitChangesView(projectID: projectID)
                    .id(WorkbenchSegment.changes)
                    .transition(paneTransition)
            case .files:
                ChatFilesPane(projectID: projectID, floatingPath: true)
                    .id(WorkbenchSegment.files)
                    .transition(paneTransition)
            }
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .modifier(WorkbenchBar(edge: .bottom, bar: segmentControl))
        .background(Theme.background.ignoresSafeArea())
        .navigationBarTitleDisplayMode(.inline)
        .navigationBarBackButtonHidden(true)
        .toolbar {
            ToolbarItem(placement: .topBarLeading) {
                Button {
                    dismiss()
                } label: {
                    HStack(spacing: 4) {
                        Image(systemName: "chevron.backward")
                            .font(.system(size: 15, weight: .semibold))
                        Text("对话")
                            .font(Theme.text(15, weight: .medium))
                    }
                    .foregroundStyle(Theme.text)
                }
                .accessibilityIdentifier("workbench.back")
                .accessibilityLabel("返回对话")
            }

            ToolbarItem(placement: .principal) {
                Text("工作区")
                    .font(Theme.text(15, weight: .semibold))
                    .foregroundStyle(Theme.text)
                    .lineLimit(1)
                    .accessibilityIdentifier("workbench.title")
            }
        }
        .toolbarBackground(.hidden, for: .navigationBar)
        .toolbar(.hidden, for: .tabBar)
        .jijmInteractiveBack()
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

    private var paneTransition: AnyTransition {
        guard !reduceMotion else { return .identity }
        let insertEdge: Edge = slideDirection >= 0 ? .trailing : .leading
        let removeEdge: Edge = slideDirection >= 0 ? .leading : .trailing
        return .asymmetric(
            insertion: .move(edge: insertEdge).combined(with: .opacity),
            removal: .move(edge: removeEdge).combined(with: .opacity)
        )
    }

    private func selectSegment(_ item: WorkbenchSegment) {
        guard item != segment else { return }
        Haptics.selection()
        let cases = WorkbenchSegment.allCases
        let oldIndex = cases.firstIndex(of: segment) ?? 0
        let newIndex = cases.firstIndex(of: item) ?? 0
        slideDirection = newIndex >= oldIndex ? 1 : -1
        withAnimation(reduceMotion ? nil : .snappy(duration: 0.32)) {
            segment = item
        }
        model.rememberWorkbenchSegment(item, chatID: chatID)
    }

    private var segmentControl: some View {
        HStack(spacing: 0) {
            ForEach(WorkbenchSegment.allCases) { item in
                let selected = segment == item
                Button {
                    selectSegment(item)
                } label: {
                    Label(item.title, systemImage: item.symbol)
                        .font(Theme.text(15, weight: selected ? .semibold : .medium))
                        .foregroundStyle(selected ? Theme.onPrimary : Theme.text)
                        .frame(maxWidth: .infinity, minHeight: 44)
                        .background {
                            if selected {
                                Capsule().fill(Theme.text)
                                    .matchedGeometryEffect(id: "selection", in: selection)
                            }
                        }
                        .contentShape(Capsule())
                }
                .buttonStyle(.plain)
                .accessibilityIdentifier(item.accessibilityID)
                .accessibilityAddTraits(selected ? .isSelected : [])
            }
        }
        .padding(4)
        .jijmFloatingSurface(in: Capsule())
        .padding(.horizontal, 16)
        .padding(.vertical, 4)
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
                    .contentShape(Capsule())
                }
                .buttonStyle(.plain)
                .jijmFloatingSurface(in: Capsule(), interactive: canInterrupt(run))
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
                    .foregroundStyle(Theme.onPrimary)
                    .frame(maxWidth: .infinity)
                    .frame(height: 44)
                    .background(Theme.accent, in: Capsule())
                    .contentShape(Capsule())
                }
                .buttonStyle(.plain)
                .accessibilityIdentifier("run.openTerminal")
                .accessibilityLabel("打开全屏终端")
            }
        }
        .padding(.horizontal, 16)
        .padding(.top, 14)
        .padding(.bottom, 22)
        .fullScreenCover(isPresented: $showFullTerminal) {
            FullScreenTerminal(run: run)
        }
        .confirmationDialog(
            "中断这次运行？",
            isPresented: $showInterruptConfirm,
            titleVisibility: .visible
        ) {
            Button("中断运行", role: .destructive) {
                Haptics.warning()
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

// MARK: - Live run terminal surface & full screen

/// Reusable live VT terminal surface for a worker `Run`. Attaches to
/// `terminal.attach` while the run is live (`running` / `awaitingApproval`),
/// retaining rendered VT frames after completion or falling back to plain-text
/// `TerminalOutputText` for completed runs and hosts without VT mirroring.
struct RunTerminalLiveSurface: View {
    @Environment(AppModel.self) private var model

    let run: Run
    let session: TerminalSessionHandle

    @State private var followTail = true
    private let bottomID = "terminal.run.fallback.bottom"

    private var liveRun: Run {
        model.runs.first(where: { $0.id == run.id && $0.hostID == run.hostID }) ?? run
    }

    private var isLive: Bool {
        liveRun.status == .running || liveRun.status == .awaitingApproval
    }

    private var isConnected: Bool {
        model.runHostReady(runID: liveRun.id, hostID: liveRun.hostID)
    }

    var body: some View {
        TerminalSessionView(
            handle: session,
            sessionKey: liveRun.key,
            readyEpoch: model.runHostReadyEpoch(runID: liveRun.id, hostID: liveRun.hostID),
            isConnected: isConnected,
            canAttach: isLive && isConnected,
            showVTView: (isLive || session.hasVTContent) && !session.isUnsupported,
            showStatusStrip: isLive || session.hasVTContent,
            showLoadingOverlay: isLive,
            showInputControls: isLive,
            supportsFallbackDraft: false,
            accessibilityPrefix: "run.terminal",
            vtAccessibilityID: "run.terminal.vt",
            draftFieldIdentifier: "run.terminal.input",
            draftSendIdentifier: "run.terminal.send",
            onAttach: { cols, rows, onFrame in
                await model.attachRunTerminal(
                    runID: liveRun.id,
                    hostID: liveRun.hostID,
                    cols: cols,
                    rows: rows,
                    onFrame: onFrame
                )
            },
            onRawInput: { data in
                await model.sendRunTerminalRaw(runID: liveRun.id, hostID: liveRun.hostID, data: data)
            },
            onResize: { cols, rows in
                await model.resizeRunTerminal(runID: liveRun.id, hostID: liveRun.hostID, cols: cols, rows: rows)
            },
            onDetach: {
                await model.detachRunTerminal(runID: liveRun.id, hostID: liveRun.hostID)
            },
            onFallbackKey: { key in
                await model.sendKeys(runID: liveRun.id, hostID: liveRun.hostID, keys: [key])
            },
            fallbackContent: {
                plainTextOutput
            }
        )
        .background(Theme.terminalBackground)
        .environment(\.colorScheme, .light)
        .hostPreviewLinks { model.runClient(runID: liveRun.id, hostID: liveRun.hostID) }
    }

    private var plainTextOutput: some View {
        ScrollViewReader { proxy in
            ScrollView {
                VStack(spacing: 0) {
                    TerminalOutputText(run: liveRun, large: true)
                        .frame(maxWidth: .infinity, alignment: .topLeading)
                    Color.clear
                        .frame(height: 1)
                        .id(bottomID)
                }
            }
            .background(Theme.terminalBackground)
            .simultaneousGesture(
                DragGesture(minimumDistance: 8).onChanged { value in
                    if value.translation.height < -12 {
                        followTail = false
                    } else if value.translation.height > 12 {
                        followTail = true
                    }
                }
            )
            .onChange(of: liveRun.terminalText) { _, _ in
                guard followTail else { return }
                proxy.scrollTo(bottomID, anchor: .bottom)
            }
            .onAppear {
                proxy.scrollTo(bottomID, anchor: .bottom)
            }
        }
    }
}

private struct FullScreenTerminal: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss

    let run: Run

    @AppStorage(TerminalFontSizing.storageKey) private var fontSize: Double = TerminalFontSizing.defaultSize
    @State private var session = TerminalSessionHandle()

    private var liveRun: Run {
        model.runs.first(where: { $0.id == run.id && $0.hostID == run.hostID }) ?? run
    }

    private var isLive: Bool {
        liveRun.status == .running || liveRun.status == .awaitingApproval
    }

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
                    Text(isLive ? "全屏终端 · 实时交互" : "全屏终端 · 输出回放")
                        .font(Theme.mono(10.5))
                        .foregroundStyle(Theme.terminalHeaderText)
                        .accessibilityIdentifier("run.terminal.fullscreen")
                    Text(liveRun.name)
                        .font(Theme.text(15, weight: .semibold))
                        .foregroundStyle(Theme.terminalText)
                        .lineLimit(1)
                }

                Spacer(minLength: 4)

                Text(liveRun.terminalID)
                    .font(Theme.mono(10.5))
                    .foregroundStyle(Theme.terminalHeaderText)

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
                        .font(.system(size: 17))
                        .foregroundStyle(Theme.terminalText)
                        .frame(width: 36, height: 36)
                        .contentShape(Rectangle())
                }
                .accessibilityIdentifier("run.terminal.menu")
                .accessibilityLabel("终端菜单")
            }
            .padding(.horizontal, 12)
            .frame(height: 52)
            .background(Theme.terminalBackground)

            Rectangle()
                .fill(Theme.terminalHeaderLine)
                .frame(height: 0.5)

            RunTerminalLiveSurface(run: liveRun, session: session)
        }
        .background(Theme.terminalBackground.ignoresSafeArea())
        .preferredColorScheme(.light)
    }
}

private extension WorkbenchSegment {
    var symbol: String {
        switch self {
        case .terminal: return "terminal"
        case .changes: return "plus.forwardslash.minus"
        case .files: return "folder"
        }
    }
}

struct WorkbenchBar<Bar: View>: ViewModifier {
    let edge: VerticalEdge
    let bar: Bar

    func body(content: Content) -> some View {
        if #available(iOS 26.0, *) {
            content
                .scrollEdgeEffectStyle(.soft, for: edge == .top ? .top : .bottom)
                .safeAreaBar(edge: edge, spacing: 0) { bar }
        } else {
            content.safeAreaInset(edge: edge, spacing: 0) { bar }
        }
    }
}
