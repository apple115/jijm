import SwiftUI

/// The title's quick switcher: waiting and new-reply chats first so the list
/// answers “what still wants me” before “what did I touch recently”.
struct ChatSwitcherGrouping {
    let unread: [ChatSummary]
    let recent: [ChatSummary]

    init(chats: [ChatSummary], isUnread: (String) -> Bool) {
        var unread: [(rank: Int, offset: Int, chat: ChatSummary)] = []
        var recent: [(rank: Int, offset: Int, chat: ChatSummary)] = []
        for (offset, chat) in chats.enumerated() {
            if chat.attentionLabel != nil {
                unread.append((0, offset, chat))
            } else if isUnread(chat.id) {
                unread.append((1, offset, chat))
            } else {
                recent.append((2, offset, chat))
            }
        }
        self.unread = Self.sorted(unread)
        self.recent = Self.sorted(recent)
    }

    private static func sorted(
        _ rows: [(rank: Int, offset: Int, chat: ChatSummary)]
    ) -> [ChatSummary] {
        rows.sorted { lhs, rhs in
            if lhs.rank != rhs.rank { return lhs.rank < rhs.rank }
            if lhs.chat.updatedMS != rhs.chat.updatedMS {
                return lhs.chat.updatedMS > rhs.chat.updatedMS
            }
            return lhs.offset < rhs.offset
        }
        .map(\.chat)
    }
}

struct ChatSwitcherSheet: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss

    let currentID: String
    let projectName: String
    let chats: [ChatSummary]
    let onSelect: (String) -> Void

    private var grouping: ChatSwitcherGrouping {
        ChatSwitcherGrouping(chats: chats) { model.isChatUnread($0) }
    }

    var body: some View {
        NavigationStack {
            ScrollView {
                LazyVStack(alignment: .leading, spacing: 0) {
                    if !grouping.unread.isEmpty {
                        sectionHeader("新回复", count: grouping.unread.count, tint: Theme.muted)
                        ForEach(grouping.unread) { chat in
                            row(chat)
                        }
                    }
                    if !grouping.recent.isEmpty {
                        sectionHeader("最近", count: nil, tint: Theme.muted)
                            .padding(.top, grouping.unread.isEmpty ? 0 : 10)
                        ForEach(grouping.recent) { chat in
                            row(chat)
                        }
                    }
                }
                .padding(.bottom, 16)
            }
            .background(Theme.background.ignoresSafeArea())
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .principal) {
                    VStack(spacing: 1) {
                        Text("切换对话")
                            .font(Theme.text(15, weight: .semibold))
                            .foregroundStyle(Theme.text)
                        if !projectName.isEmpty {
                            Text(projectName)
                                .font(Theme.text(11))
                                .foregroundStyle(Theme.muted)
                                .lineLimit(1)
                        }
                    }
                }
                ToolbarItem(placement: .topBarTrailing) {
                    Button("完成") { dismiss() }
                        .tint(Theme.text)
                        .accessibilityIdentifier("chat.switcher.dismiss")
                }
            }
        }
        .tint(Theme.accent)
        .presentationDetents([.medium, .large])
        .presentationDragIndicator(.visible)
        .accessibilityIdentifier("chat.switcher")
    }

    private func sectionHeader(_ title: String, count: Int?, tint: Color) -> some View {
        HStack(spacing: 6) {
            Text(title)
                .font(Theme.text(12, weight: .semibold))
                .foregroundStyle(tint)
            if let count {
                Text("\(count)")
                    .font(Theme.mono(11, weight: .semibold))
                    .foregroundStyle(tint)
                    .padding(.horizontal, 5)
                    .frame(minWidth: 18, minHeight: 18)
                    .background(tint.opacity(0.14), in: Capsule())
            }
            Spacer(minLength: 0)
        }
        .padding(.horizontal, 16)
        .padding(.top, 14)
        .padding(.bottom, 6)
        .accessibilityAddTraits(.isHeader)
    }

    private func row(_ chat: ChatSummary) -> some View {
        let unread = model.isChatUnread(chat.id)
        let attention = chat.attentionLabel
        let current = chat.id == currentID
        let waitingHost = !chat.hostID.isEmpty && !chat.hostOnline
        let running = chat.status == .running || chat.turnRunning == true || model.loadedChatTurnRunning(chat.id)
        let markColor: Color = {
            if let attention {
                return attention == "待回复" ? Theme.danger : Theme.warn
            }
            if running { return Theme.ok }
            if unread { return Theme.faint }
            return Theme.idleDot
        }()
        let markRing = attention == nil && !running && unread
        let statusText: String? = {
            if let attention { return attention }
            if running { return "运行中" }
            if unread { return "新回复" }
            if waitingHost { return "等待 host" }
            return nil
        }()
        let statusTint: Color = {
            if let attention {
                return attention == "待回复" ? Theme.danger : Theme.warn
            }
            if running { return Theme.ok }
            if unread { return Theme.faint }
            return Theme.muted
        }()
        let title = chat.title.isEmpty ? "未命名对话" : chat.title
        let time = relativeTime(chat)

        // Same quiet-default rule as the chat list: only running, waiting
        // and a new reply draw a mark, trailing the time; an idle chat gives
        // its title the full width.
        return Button {
            onSelect(chat.id)
        } label: {
            HStack(alignment: .center, spacing: 11) {
                VStack(alignment: .leading, spacing: 4) {
                    Text(title)
                        .font(.callout.weight(unread || attention != nil ? .semibold : .medium))
                        .foregroundStyle(Theme.text)
                        .lineLimit(2)
                        .multilineTextAlignment(.leading)

                    HStack(spacing: 0) {
                        if let statusText {
                            Text(statusText)
                                .font(.footnote.weight(.semibold))
                                .foregroundStyle(statusTint)
                                .fixedSize(horizontal: true, vertical: false)
                            Text(" · ")
                                .font(.footnote)
                                .foregroundStyle(Theme.faint)
                        }
                        Text(chat.rowPreviewText)
                            .font(.footnote)
                            .foregroundStyle(Theme.muted)
                            .lineLimit(1)
                    }
                }

                Spacer(minLength: 8)

                VStack(alignment: .trailing, spacing: 5) {
                    if current {
                        HStack(spacing: 3) {
                            Image(systemName: "checkmark")
                            Text("当前")
                        }
                        .font(Theme.text(10, weight: .semibold))
                        .foregroundStyle(Theme.text)
                        .padding(.horizontal, 6)
                        .padding(.vertical, 2)
                        .background(Theme.raise, in: Capsule())
                    }
                    Text(time)
                        .font(Theme.mono(11))
                        .foregroundStyle(Theme.faint)
                        .lineLimit(1)
                }
                .fixedSize(horizontal: true, vertical: false)

                if markColor != Theme.idleDot {
                    if markRing {
                        Circle()
                            .strokeBorder(markColor, lineWidth: 1.2)
                            .frame(width: 7, height: 7)
                    } else {
                        Circle()
                            .fill(markColor)
                            .frame(width: 8, height: 8)
                    }
                }
            }
            .padding(.horizontal, 16)
            .frame(maxWidth: .infinity, minHeight: 64, alignment: .leading)
            .contentShape(Rectangle())
            .background {
                if current {
                    RoundedRectangle(cornerRadius: 12, style: .continuous)
                        .fill(Theme.selectedRow.opacity(0.75))
                        .padding(.horizontal, 8)
                }
            }
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier("chat.switcher.row.\(chat.id)")
        .accessibilityLabel(rowLabel(
            title: title,
            chat: chat,
            status: statusText,
            time: time,
            current: current
        ))
        .accessibilityAddTraits(current ? .isSelected : [])
    }

    private func rowLabel(
        title: String,
        chat: ChatSummary,
        status: String?,
        time: String,
        current: Bool
    ) -> String {
        var parts = [title]
        if current { parts.append("当前对话") }
        if let status { parts.append(status) }
        parts.append(chat.rowPreviewText)
        parts.append(time)
        return parts.joined(separator: "，")
    }

    private func relativeTime(_ chat: ChatSummary) -> String {
        guard chat.updatedMS > 0 else { return chat.time }
        let seconds = Date().timeIntervalSince1970 - Double(chat.updatedMS) / 1000
        if seconds < 45 { return "now" }
        if seconds < 3600 { return "\(max(1, Int(seconds / 60)))m" }
        if seconds < 86_400 { return "\(Int(seconds / 3600))h" }
        if seconds < 604_800 { return "\(Int(seconds / 86_400))d" }
        return chat.time
    }
}
