import SwiftUI

/// Live viewer and interactive controller for a project-scoped terminal
/// (e.g. running `agy` on a local or remote host). Attaches to the host's
/// mirrored VT/ANSI byte stream via SwiftTerm for full color and TUI support,
/// falling back to plain-text polling only when the host explicitly reports
/// VT mirroring is unsupported.
struct ProjectTerminalView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss

    let projectID: String
    let address: String
    var embedded: Bool = false
    var showSidebarButton: Bool = false
    var sidebarOpen: Bool = false
    var onToggleSidebar: (() -> Void)? = nil
    var onCloseTerminal: (() -> Void)? = nil

    @AppStorage(TerminalFontSizing.storageKey) private var fontSize: Double = TerminalFontSizing.defaultSize

    @State private var session = TerminalSessionHandle()
    @State private var fallbackPollTask: Task<Void, Never>?
    @State private var outputText: String = ""
    @State private var isFallbackLoading: Bool = false

    @State private var showRenameAlert: Bool = false
    @State private var renameDraft: String = ""
    @State private var showCloseConfirm: Bool = false

    private let bottomID = "project.terminal.bottom"

    private var sessionKey: String { "\(projectID)|\(address)" }

    private var terminal: ProjectTerminal? {
        model.projectTerminal(projectID: projectID, address: address)
    }

    private var title: String {
        terminal?.name ?? address
    }

    private var projectName: String {
        if let name = model.projects.first(where: { $0.id == projectID })?.name, !name.isEmpty {
            return name
        }
        if let bot = model.botProjects.first(where: { $0.projectID == projectID }), !bot.projectName.isEmpty {
            return bot.projectName
        }
        return ""
    }

    private var isHostConnected: Bool {
        model.projectHostReady(projectID)
    }

    var body: some View {
        let base = VStack(spacing: 0) {
            if embedded {
                embeddedHeader
                Rectangle()
                    .fill(Theme.terminalHeaderLine)
                    .frame(height: 0.5)
            }

            TerminalSessionView(
                handle: session,
                sessionKey: sessionKey,
                readyEpoch: model.projectHostReadyEpoch(for: projectID),
                isConnected: isHostConnected,
                canAttach: isHostConnected,
                showVTView: !session.isUnsupported,
                accessibilityPrefix: "projectTerminal",
                vtAccessibilityID: "projectTerminal.vt",
                draftFieldIdentifier: "projectTerminal.input",
                draftSendIdentifier: "projectTerminal.send",
                onAttach: { cols, rows, onFrame in
                    await model.attachProjectTerminal(
                        projectID: projectID,
                        address: address,
                        cols: cols,
                        rows: rows,
                        onFrame: onFrame
                    )
                },
                onRawInput: { data in
                    await model.sendProjectTerminalRaw(projectID: projectID, address: address, data: data)
                },
                onResize: { cols, rows in
                    await model.resizeProjectTerminal(projectID: projectID, address: address, cols: cols, rows: rows)
                },
                onDetach: {
                    await model.detachProjectTerminal(projectID: projectID, address: address)
                },
                onFallbackKey: { key in
                    await model.sendProjectTerminal(projectID: projectID, address: address, keys: [key])
                    try? await Task.sleep(nanoseconds: 250_000_000)
                    await refreshFallbackOutput()
                },
                onFallbackDraft: { text in
                    await model.sendProjectTerminal(projectID: projectID, address: address, text: text)
                    try? await Task.sleep(nanoseconds: 300_000_000)
                    await refreshFallbackOutput()
                    return true
                },
                onStartFallback: {
                    startFallbackPolling()
                },
                fallbackContent: {
                    plainTextOutputArea
                }
            )
        }
        .background(Theme.terminalBackground.ignoresSafeArea())
        .hostPreviewLinks { model.projectTerminalClient(for: projectID) }
        .alert("重命名终端", isPresented: $showRenameAlert) {
            TextField("名称", text: $renameDraft)
            Button("取消", role: .cancel) {}
            Button("保存") {
                let next = renameDraft
                Task { await model.renameProjectTerminal(projectID: projectID, address: address, name: next) }
            }
        }
        .confirmationDialog("关闭终端？", isPresented: $showCloseConfirm, titleVisibility: .visible) {
            Button("关闭终端", role: .destructive) {
                Task {
                    await model.closeProjectTerminal(projectID: projectID, address: address)
                    if embedded {
                        onCloseTerminal?()
                    } else {
                        dismiss()
                    }
                }
            }
            Button("取消", role: .cancel) {}
        } message: {
            Text("这会终止正在运行的终端进程。")
        }
        .onChange(of: sessionKey) { _, _ in
            stopFallbackPolling()
            outputText = ""
            isFallbackLoading = false
        }
        .onDisappear {
            stopFallbackPolling()
        }

        if embedded {
            base
                .environment(\.colorScheme, .dark)
        } else {
            base
                .preferredColorScheme(.dark)
                .navigationTitle(title)
                .navigationBarTitleDisplayMode(.inline)
                .toolbarBackground(Theme.terminalBackground, for: .navigationBar)
                .toolbarBackground(.visible, for: .navigationBar)
                .toolbarColorScheme(.dark, for: .navigationBar)
                .toolbar {
                    ToolbarItemGroup(placement: .topBarTrailing) {
                        Button {
                            reloadSession()
                        } label: {
                            Image(systemName: "arrow.clockwise")
                        }
                        .accessibilityIdentifier("projectTerminal.refresh")
                        .accessibilityLabel("重新连接终端")

                        terminalMenu {
                            Image(systemName: "ellipsis.circle")
                        }
                    }
                }
        }
    }

    private var embeddedHeader: some View {
        HStack(spacing: 8) {
            if showSidebarButton, let onToggleSidebar {
                Button(action: onToggleSidebar) {
                    Image(systemName: "sidebar.left")
                        .font(.system(size: 16, weight: .regular))
                        .foregroundStyle(sidebarOpen ? Theme.terminalAccent : Theme.terminalText)
                        .frame(width: 40, height: 44)
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityIdentifier("pad.terminal.sidebar")
                .accessibilityLabel(sidebarOpen ? "关闭列表" : "打开列表")
            }

            Image(systemName: "terminal")
                .font(.system(size: 13))
                .foregroundStyle(terminal?.status == "exited" ? Theme.terminalDim : Theme.terminalGreen)

            VStack(alignment: .leading, spacing: 1) {
                Text(title)
                    .font(Theme.text(14, weight: .semibold))
                    .foregroundStyle(Theme.terminalText)
                    .lineLimit(1)
                    .accessibilityIdentifier("projectTerminal.title")

                if !projectName.isEmpty {
                    Text(projectName)
                        .font(Theme.text(10.5))
                        .foregroundStyle(Theme.terminalHeaderText)
                        .lineLimit(1)
                }
            }

            Text("\(session.controller.gridSize.cols)×\(session.controller.gridSize.rows)")
                .font(Theme.mono(10.5))
                .foregroundStyle(Theme.terminalHeaderText)
                .padding(.horizontal, 6)
                .padding(.vertical, 2)
                .background(Theme.terminalHeaderLine, in: RoundedRectangle(cornerRadius: 4, style: .continuous))

            Spacer(minLength: 8)

            Button {
                reloadSession()
            } label: {
                Image(systemName: "arrow.clockwise")
                    .font(.system(size: 15))
                    .foregroundStyle(Theme.terminalText)
                    .frame(width: 36, height: 44)
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityIdentifier("projectTerminal.refresh")
            .accessibilityLabel("重新连接终端")

            terminalMenu {
                Image(systemName: "ellipsis.circle")
                    .font(.system(size: 16))
                    .foregroundStyle(Theme.terminalText)
                    .frame(width: 36, height: 44)
                    .contentShape(Rectangle())
            }

            if let onCloseTerminal {
                Button(action: onCloseTerminal) {
                    Image(systemName: "xmark")
                        .font(.system(size: 14, weight: .semibold))
                        .foregroundStyle(Theme.terminalHeaderText)
                        .frame(width: 36, height: 44)
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityIdentifier("pad.terminal.close")
                .accessibilityLabel("关闭终端视图")
            }
        }
        .padding(.leading, showSidebarButton ? 4 : 14)
        .padding(.trailing, 8)
        .frame(height: 44)
        .background(Theme.terminalBackground)
    }

    private func terminalMenu<Label: View>(@ViewBuilder label: () -> Label) -> some View {
        Menu {
            TerminalFontMenuSection(handle: session, fontSize: $fontSize)

            Divider()

            Button("重命名") {
                renameDraft = title
                showRenameAlert = true
            }
            Button("关闭终端", role: .destructive) {
                showCloseConfirm = true
            }
        } label: {
            label()
        }
        .accessibilityIdentifier("projectTerminal.menu")
    }

    private var plainTextOutputArea: some View {
        ScrollViewReader { proxy in
            ScrollView {
                VStack(alignment: .leading, spacing: 0) {
                    if isFallbackLoading && outputText.isEmpty {
                        ProgressView()
                            .tint(Theme.terminalText)
                            .frame(maxWidth: .infinity, alignment: .center)
                            .padding(.top, 40)
                    } else if outputText.isEmpty {
                        Text("（暂无输出）")
                            .font(Theme.mono(12))
                            .foregroundStyle(Theme.terminalDim)
                            .padding(14)
                    } else {
                        Text(outputText)
                            .font(Theme.mono(12))
                            .foregroundStyle(Theme.terminalText)
                            .textSelection(.enabled)
                            .frame(maxWidth: .infinity, alignment: .leading)
                            .padding(12)
                    }
                    Color.clear
                        .frame(height: 1)
                        .id(bottomID)
                }
            }
            .background(Theme.terminalBackground)
            .onChange(of: outputText) { _, _ in
                proxy.scrollTo(bottomID, anchor: .bottom)
            }
        }
    }

    private func reloadSession() {
        stopFallbackPolling()
        Task { @MainActor in
            await session.reload()
        }
    }

    private func startFallbackPolling() {
        stopFallbackPolling()
        isFallbackLoading = outputText.isEmpty
        fallbackPollTask = Task { @MainActor in
            await refreshFallbackOutput()
            while !Task.isCancelled {
                try? await Task.sleep(nanoseconds: 2_000_000_000)
                guard !Task.isCancelled else { break }
                await refreshFallbackOutput()
            }
        }
    }

    private func stopFallbackPolling() {
        fallbackPollTask?.cancel()
        fallbackPollTask = nil
    }

    private func refreshFallbackOutput() async {
        if let payload = await model.readProjectTerminal(projectID: projectID, address: address, lines: 150) {
            outputText = payload.text
        }
        isFallbackLoading = false
    }
}
