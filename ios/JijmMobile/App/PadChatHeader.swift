import SwiftUI

struct PadChatHeader: View {
    @Environment(AppModel.self) private var model

    let mode: PadLayoutMode
    let sidebarOpen: Bool
    let selectedTool: PadTool?
    let onToggleSidebar: () -> Void
    let onSelectTool: (PadTool) -> Void
    let onOpenBot: () -> Void

    private var currentChat: ChatSummary? {
        guard let chatID = model.currentChatID else { return nil }
        return model.chat(id: chatID)
    }

    private var currentRun: Run? {
        guard let chat = currentChat, let runID = chat.runID else { return nil }
        return model.run(id: runID, chatID: chat.id)
    }

    private var isBotChat: Bool {
        guard let currentChat else { return false }
        return model.botProjects.contains { $0.botChatID == currentChat.id }
    }

    private var availableTools: [PadTool] {
        guard currentChat != nil else { return [] }
        return PadTool.allCases.filter {
            ($0 != .computer || model.screenCastHostID != nil) && $0.isAvailable(
                projectID: currentChat?.projectID,
                hasRun: currentRun != nil
            )
        }
    }

    var body: some View {
        HStack(spacing: 8) {
            if mode != .wide {
                Button {
                    onToggleSidebar()
                } label: {
                    Image(systemName: "sidebar.left")
                        .font(.system(size: 17, weight: .regular))
                        .foregroundStyle(sidebarOpen ? Theme.accent : Theme.muted)
                        .frame(width: 44, height: 44)
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityIdentifier("pad.chat.sidebar")
                .accessibilityLabel(sidebarOpen ? "关闭对话列表" : "打开对话列表")
            }

            VStack(alignment: .leading, spacing: 1) {
                Text(currentChat?.title ?? "对话")
                    .font(Theme.text(15, weight: .medium))
                    .foregroundStyle(currentChat == nil ? Theme.faint : Theme.text)
                    .lineLimit(1)
                    .accessibilityIdentifier("pad.chat.title")

                if let run = currentRun {
                    HStack(spacing: 5) {
                        if run.status == .running {
                            ProgressView()
                                .controlSize(.mini)
                                .tint(Theme.muted)
                        }

                        Text(run.status.label)
                            .font(Theme.text(10.5))
                            .foregroundStyle(
                                run.status == .awaitingApproval ? Theme.signal : Theme.faint
                            )

                        Text(run.name)
                            .font(Theme.text(10.5))
                            .foregroundStyle(Theme.faint)
                            .lineLimit(1)
                    }
                }
            }
            .layoutPriority(1)

            Spacer(minLength: 8)

            if model.hostEntries.count > 1,
               let host = currentChat?.hostName,
               !host.isEmpty {
                Text(host)
                    .font(Theme.mono(10.5))
                    .foregroundStyle(Theme.faint)
                    .lineLimit(1)
            }

            HStack(spacing: 0) {
                ForEach(availableTools) { tool in
                    toolButton(tool)
                }

                if isBotChat {
                    botButton
                }
            }
        }
        .padding(.leading, mode == .wide ? 24 : 4)
        .padding(.trailing, 14)
        .frame(height: 44)
        .background(Theme.background)
        .overlay(alignment: .bottom) {
            Hairline()
        }
    }

    private func toolButton(_ tool: PadTool) -> some View {
        let active = selectedTool == tool

        return Button {
            onSelectTool(tool)
        } label: {
            Image(systemName: tool.systemImage)
                .font(.system(size: 15, weight: .regular))
                .foregroundStyle(active ? Theme.text : Theme.muted)
                .frame(width: 32, height: 32)
                .background {
                    if active {
                        RoundedRectangle(cornerRadius: 8, style: .continuous)
                            .fill(Theme.accentSoft)
                    }
                }
                .frame(width: 44, height: 44)
                .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier(tool.accessibilityID)
        .accessibilityLabel(tool.title)
        .accessibilityValue(active ? "已打开" : "")
    }

    private var botButton: some View {
        Button(action: onOpenBot) {
            Image(systemName: "sparkles")
                .font(.system(size: 15, weight: .regular))
                .foregroundStyle(Theme.muted)
                .frame(width: 32, height: 32)
                .frame(width: 44, height: 44)
                .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier("pad.bot.open")
        .accessibilityLabel("打开 Bot 看板")
    }
}
