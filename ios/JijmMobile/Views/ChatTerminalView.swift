import SwiftUI

/// Multi-tab, chat-scoped interactive terminal for iPhone and iPad.
/// Terminals belong strictly to `chatID`, inherit the chat's host & working
/// directory, stay alive when the sheet is dismissed, and are automatically
/// destroyed when the chat is archived or deleted.
struct ChatTerminalView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss

    let chatID: String
    var embedded: Bool = false

    @State private var session = TerminalSessionHandle()
    @State private var activeAddress: String = ""
    @State private var isLoading: Bool = false
    @State private var isCreating: Bool = false

    private var resolvedChatID: String {
        model.resolvedChatID(for: chatID)
    }

    private var terminals: [ChatTerminal] {
        model.chatTerminals[resolvedChatID] ?? []
    }

    private var activeTerminal: ChatTerminal? {
        if let match = terminals.first(where: { $0.address == activeAddress }) {
            return match
        }
        return terminals.first
    }

    private var isHostConnected: Bool {
        model.chatHostReady(for: resolvedChatID)
    }

    private var sessionKey: String {
        "\(resolvedChatID)|\(activeTerminal?.address ?? "")"
    }

    var body: some View {
        VStack(spacing: 0) {
            tabBar
            Rectangle()
                .fill(Theme.terminalHeaderLine)
                .frame(height: 0.5)

            if let current = activeTerminal {
                TerminalSessionView(
                    handle: session,
                    sessionKey: sessionKey,
                    readyEpoch: model.chatHostReadyEpoch(for: resolvedChatID),
                    isConnected: isHostConnected,
                    canAttach: isHostConnected,
                    showVTView: !session.isUnsupported,
                    autoFocusKeyboard: true,
                    accessibilityPrefix: "chatTerminal",
                    vtAccessibilityID: "chatTerminal.vt",
                    draftFieldIdentifier: "chatTerminal.input",
                    draftSendIdentifier: "chatTerminal.send",
                    onAttach: { cols, rows, onFrame in
                        await model.attachChatTerminal(
                            chatID: resolvedChatID,
                            address: current.address,
                            cols: cols,
                            rows: rows,
                            onFrame: onFrame
                        )
                    },
                    onRawInput: { data in
                        await model.sendChatTerminalRaw(chatID: resolvedChatID, address: current.address, data: data)
                    },
                    onResize: { cols, rows in
                        await model.resizeChatTerminal(chatID: resolvedChatID, address: current.address, cols: cols, rows: rows)
                    },
                    onDetach: {
                        await model.detachChatTerminal(chatID: resolvedChatID, address: current.address)
                    },
                    onFallbackKey: { _ in },
                    onFallbackDraft: { text in
                        guard let data = (text + "\r").data(using: .utf8) else { return false }
                        await model.sendChatTerminalRaw(chatID: resolvedChatID, address: current.address, data: data)
                        return true
                    },
                    onStartFallback: {},
                    fallbackContent: {
                        fallbackUnavailableView
                    }
                )
            } else {
                emptyStateView
            }
        }
        .background(Theme.terminalBackground.ignoresSafeArea())
        .environment(\.colorScheme, .dark)
        .hostPreviewLinks { model.chatClient(resolvedChatID) }
        .task(id: resolvedChatID) {
            await loadOrCreateInitialTerminal()
        }
        .onChange(of: terminals) { _, list in
            if activeAddress.isEmpty || !list.contains(where: { $0.address == activeAddress }) {
                activeAddress = list.first?.address ?? ""
            }
        }
    }

    private var tabBar: some View {
        HStack(spacing: 6) {
            ScrollView(.horizontal, showsIndicators: false) {
                HStack(spacing: 6) {
                    ForEach(terminals) { term in
                        let isSelected = term.address == activeTerminal?.address
                        HStack(spacing: 5) {
                            Button {
                                activeAddress = term.address
                            } label: {
                                HStack(spacing: 5) {
                                    Circle()
                                        .fill(term.status == "exited" ? Theme.terminalDim : Theme.terminalGreen)
                                        .frame(width: 6, height: 6)
                                    Text(term.name.isEmpty ? term.address : term.name)
                                        .font(.system(size: 12, weight: isSelected ? .semibold : .regular))
                                        .foregroundStyle(isSelected ? Theme.terminalText : Theme.terminalHeaderText)
                                        .lineLimit(1)
                                }
                            }
                            .buttonStyle(.plain)

                            Button {
                                Task { await closeTerminal(term) }
                            } label: {
                                Image(systemName: "xmark")
                                    .font(.system(size: 9, weight: .semibold))
                                    .foregroundStyle(Theme.terminalHeaderText)
                                    .frame(width: 18, height: 18)
                                    .contentShape(Rectangle())
                            }
                            .buttonStyle(.plain)
                            .accessibilityIdentifier("chatTerminal.close.\(term.address)")
                        }
                        .padding(.leading, 10)
                        .padding(.trailing, 5)
                        .padding(.vertical, 5)
                        .background(
                            isSelected ? Theme.terminalHeaderLine : Color.clear,
                            in: RoundedRectangle(cornerRadius: 7, style: .continuous)
                        )
                    }
                }
            }

            if terminals.count < 8 {
                Button {
                    Task { await createNewTerminal() }
                } label: {
                    Image(systemName: "plus")
                        .font(.system(size: 13, weight: .medium))
                        .foregroundStyle(Theme.terminalText)
                        .frame(width: 28, height: 28)
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .disabled(isCreating || !isHostConnected)
                .accessibilityIdentifier("chatTerminal.new")
            }

            if !embedded {
                Button {
                    dismiss()
                } label: {
                    Image(systemName: "chevron.down")
                        .font(.system(size: 13, weight: .semibold))
                        .foregroundStyle(Theme.terminalHeaderText)
                        .frame(width: 28, height: 28)
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityIdentifier("chatTerminal.dismiss")
            }
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 8)
        .background(Theme.terminalBackground)
    }

    private var emptyStateView: some View {
        VStack(spacing: 12) {
            Spacer()
            if isLoading || isCreating {
                ProgressView()
                    .tint(Theme.terminalText)
                Text("正在启动终端…")
                    .font(.footnote)
                    .foregroundStyle(Theme.terminalHeaderText)
            } else if !isHostConnected {
                Text("主机未连接")
                    .font(.footnote)
                    .foregroundStyle(Theme.terminalHeaderText)
            } else {
                Text("当前对话没有打开的终端")
                    .font(.footnote)
                    .foregroundStyle(Theme.terminalHeaderText)
                Button("新建终端") {
                    Task { await createNewTerminal() }
                }
                .buttonStyle(.borderedProminent)
            }
            Spacer()
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
    }

    private var fallbackUnavailableView: some View {
        VStack(spacing: 8) {
            Spacer()
            Text("当前主机版本不支持 VT 终端流，请升级 jijm-host")
                .font(.footnote)
                .foregroundStyle(Theme.terminalHeaderText)
                .multilineTextAlignment(.center)
                .padding(.horizontal, 24)
            Spacer()
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
    }

    private func loadOrCreateInitialTerminal() async {
        isLoading = true
        await model.refreshChatTerminals(chatID: resolvedChatID)
        isLoading = false
        if let first = terminals.first {
            if activeAddress.isEmpty || !terminals.contains(where: { $0.address == activeAddress }) {
                activeAddress = first.address
            }
            return
        }
        if isHostConnected {
            await createNewTerminal()
        }
    }

    private func createNewTerminal() async {
        guard !isCreating else { return }
        isCreating = true
        defer { isCreating = false }
        if let created = await model.createChatTerminal(chatID: resolvedChatID) {
            activeAddress = created.address
        }
    }

    private func closeTerminal(_ term: ChatTerminal) async {
        let wasSelected = term.address == activeTerminal?.address
        await model.closeChatTerminal(chatID: resolvedChatID, address: term.address)
        if wasSelected {
            activeAddress = terminals.first?.address ?? ""
        }
        if terminals.isEmpty && !embedded {
            dismiss()
        }
    }
}
