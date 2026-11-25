import SwiftUI

/// Live viewer and interactive controller for a project-scoped terminal
/// (e.g. running `agy` on a local or remote host). Attaches to the host's
/// mirrored VT/ANSI byte stream via SwiftTerm for full color and TUI support,
/// falling back to plain-text polling on hosts that do not support mirroring.
struct ProjectTerminalView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss

    let projectID: String
    let address: String

    @State private var terminalController = VTerminalController()
    @State private var isAttached: Bool = false
    @State private var usePlainTextFallback: Bool = false
    @State private var exitMessage: String?

    @State private var outputText: String = ""
    @State private var isLoading: Bool = true
    @State private var draftText: String = ""
    @State private var isSending: Bool = false
    @State private var showRenameAlert: Bool = false
    @State private var renameDraft: String = ""
    @State private var showCloseConfirm: Bool = false

    private let bottomID = "project.terminal.bottom"

    private var terminal: ProjectTerminal? {
        model.projectTerminal(projectID: projectID, address: address)
    }

    private var title: String {
        terminal?.name ?? address
    }

    var body: some View {
        VStack(spacing: 0) {
            terminalOutputArea
            if let exitMessage, !exitMessage.isEmpty {
                exitBanner(exitMessage)
            }
            divider
            quickKeysBar
            inputComposerBar
        }
        .background(Theme.terminalBackground.ignoresSafeArea(edges: .horizontal))
        .preferredColorScheme(.dark)
        .navigationTitle(title)
        .navigationBarTitleDisplayMode(.inline)
        .hostPreviewLinks { model.projectTerminalClient(for: projectID) }
        .toolbar {
            ToolbarItemGroup(placement: .topBarTrailing) {
                Button {
                    Task { await reloadTerminal() }
                } label: {
                    Image(systemName: "arrow.clockwise")
                }
                .accessibilityIdentifier("projectTerminal.refresh")

                Menu {
                    Button("重命名") {
                        renameDraft = title
                        showRenameAlert = true
                    }
                    Button("关闭终端", role: .destructive) {
                        showCloseConfirm = true
                    }
                } label: {
                    Image(systemName: "ellipsis.circle")
                }
                .accessibilityIdentifier("projectTerminal.menu")
            }
        }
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
                    dismiss()
                }
            }
            Button("取消", role: .cancel) {}
        } message: {
            Text("这会终止正在运行的终端进程。")
        }
        .task {
            await startSession()
        }
        .onDisappear {
            if isAttached {
                isAttached = false
                Task { await model.detachProjectTerminal(projectID: projectID, address: address) }
            }
        }
    }

    private var divider: some View {
        Rectangle()
            .fill(Theme.terminalHeaderLine)
            .frame(height: 0.5)
    }

    private func exitBanner(_ message: String) -> some View {
        HStack(spacing: 6) {
            Image(systemName: "info.circle")
                .font(.system(size: 12))
                .foregroundStyle(Theme.terminalYellow)
            Text(message)
                .font(Theme.mono(11.5))
                .foregroundStyle(Theme.terminalText)
                .lineLimit(2)
            Spacer(minLength: 0)
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 6)
        .background(Theme.terminalHeaderLine)
    }

    @ViewBuilder
    private var terminalOutputArea: some View {
        if usePlainTextFallback {
            plainTextOutputArea
        } else {
            ZStack {
                VTerminalView(
                    controller: terminalController,
                    fontSize: 11.5,
                    onRawInput: { data in
                        Task { await model.sendProjectTerminalRaw(projectID: projectID, address: address, data: data) }
                    },
                    onResize: { cols, rows in
                        guard isAttached else { return }
                        Task { await model.resizeProjectTerminal(projectID: projectID, address: address, cols: cols, rows: rows) }
                    }
                )
                .padding(.horizontal, 4)
                .padding(.top, 4)
                .background(Theme.terminalBackground)
                .accessibilityIdentifier("projectTerminal.vt")

                if isLoading {
                    ProgressView()
                        .tint(Theme.terminalText)
                }
            }
        }
    }

    private var plainTextOutputArea: some View {
        ScrollViewReader { proxy in
            ScrollView {
                VStack(alignment: .leading, spacing: 0) {
                    if isLoading && outputText.isEmpty {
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

    private var quickKeysBar: some View {
        ScrollView(.horizontal, showsIndicators: false) {
            HStack(spacing: 8) {
                quickKeyChip("Enter", keys: ["enter"])
                quickKeyChip("Esc", keys: ["esc"])
                quickKeyChip("Tab", keys: ["tab"])
                quickKeyChip("Ctrl+C", keys: ["ctrl+c"])
                quickKeyChip("↑", keys: ["up"])
                quickKeyChip("↓", keys: ["down"])
                quickKeyChip("←", keys: ["left"])
                quickKeyChip("→", keys: ["right"])
            }
            .padding(.horizontal, 12)
            .padding(.vertical, 8)
        }
        .background(Theme.terminalBackground)
    }

    private func quickKeyChip(_ label: String, keys: [String]) -> some View {
        Button {
            Task {
                await model.sendProjectTerminal(projectID: projectID, address: address, keys: keys)
                if usePlainTextFallback {
                    try? await Task.sleep(nanoseconds: 250_000_000)
                    await refreshOutput()
                }
            }
        } label: {
            Text(label)
                .font(Theme.mono(11.5, weight: .medium))
                .foregroundStyle(Theme.terminalText)
                .padding(.horizontal, 10)
                .padding(.vertical, 6)
                .background(Theme.terminalHeaderLine)
                .clipShape(RoundedRectangle(cornerRadius: 6, style: .continuous))
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier("projectTerminal.key.\(label)")
    }

    private var inputComposerBar: some View {
        HStack(spacing: 8) {
            TextField("输入命令或回复…", text: $draftText)
                .font(Theme.mono(13))
                .foregroundStyle(Theme.terminalText)
                .tint(Theme.terminalAccent)
                .textInputAutocapitalization(.never)
                .autocorrectionDisabled()
                .submitLabel(.send)
                .onSubmit { sendDraft() }
                .padding(.horizontal, 10)
                .padding(.vertical, 8)
                .background(Theme.terminalHeaderLine)
                .clipShape(RoundedRectangle(cornerRadius: 8, style: .continuous))
                .accessibilityIdentifier("projectTerminal.input")

            Button {
                sendDraft()
            } label: {
                Image(systemName: "arrow.up.circle.fill")
                    .font(.system(size: 26))
                    .foregroundStyle(draftText.isEmpty || isSending ? Theme.terminalFaint : Theme.terminalAccent)
            }
            .disabled(draftText.isEmpty || isSending)
            .accessibilityIdentifier("projectTerminal.send")
        }
        .padding(.horizontal, 12)
        .padding(.bottom, 10)
        .padding(.top, 4)
        .background(Theme.terminalBackground)
    }

    private func startSession() async {
        // Give VTerminalView one layout pass so gridSize reflects the phone screen.
        try? await Task.sleep(nanoseconds: 50_000_000)
        guard !Task.isCancelled else { return }

        let size = terminalController.gridSize
        let attached = await model.attachProjectTerminal(
            projectID: projectID,
            address: address,
            cols: size.cols,
            rows: size.rows
        ) { frame in
            if !frame.data.isEmpty {
                terminalController.feed(frame.data)
            }
            isLoading = false
            if frame.closed {
                if !frame.error.isEmpty {
                    exitMessage = frame.error
                } else if let code = frame.exitCode {
                    exitMessage = "终端已退出（代码 \(code)）"
                } else {
                    exitMessage = "终端已关闭"
                }
            }
        }

        if attached != nil {
            isAttached = true
            usePlainTextFallback = false
            isLoading = false
            // If SwiftTerm finished laying out at a different grid size while
            // the attach RPC was in flight, sync the real viewport size now.
            let settled = terminalController.gridSize
            if settled.cols != size.cols || settled.rows != size.rows {
                await model.resizeProjectTerminal(
                    projectID: projectID,
                    address: address,
                    cols: settled.cols,
                    rows: settled.rows
                )
            }
            return
        }

        // Host does not support VT mirroring: fall back to plain-text polling.
        usePlainTextFallback = true
        await refreshOutput()
        while !Task.isCancelled {
            try? await Task.sleep(nanoseconds: 2_000_000_000)
            guard !Task.isCancelled else { break }
            await refreshOutput()
        }
    }

    private func reloadTerminal() async {
        if usePlainTextFallback {
            await refreshOutput()
            return
        }
        exitMessage = nil
        isLoading = true
        terminalController.reset()
        if isAttached {
            isAttached = false
            await model.detachProjectTerminal(projectID: projectID, address: address)
        }
        await startSession()
    }

    private func sendDraft() {
        let text = draftText
        guard !text.isEmpty, !isSending else { return }
        draftText = ""
        isSending = true
        Task {
            await model.sendProjectTerminal(projectID: projectID, address: address, text: text)
            if usePlainTextFallback {
                try? await Task.sleep(nanoseconds: 300_000_000)
                await refreshOutput()
            }
            isSending = false
        }
    }

    private func refreshOutput() async {
        if let payload = await model.readProjectTerminal(projectID: projectID, address: address, lines: 150) {
            outputText = payload.text
        }
        isLoading = false
    }
}
