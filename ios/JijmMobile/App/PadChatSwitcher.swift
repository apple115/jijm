import SwiftUI

/// The iPad's chat switcher. It reuses the live chat projection and the
/// existing attention tags; selecting a chat only asks `PadRootView` to open
/// it, so the business state stays in `AppModel`.
struct PadChatSwitcher: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss

    let onSelect: (String) -> Void
    let onNewChat: () -> Void
    /// The sheet band omits the Bot shortcut: there the panel is a
    /// full-screen cover and presenting it from the dismissing switcher is a
    /// sibling-presentation race. The top bar entry is always there instead.
    let showsBotShortcut: Bool
    let onOpenBot: () -> Void

    @State private var query = ""

    private var chats: [ChatSummary] {
        model.visibleChats(searchText: query, filter: .allChats)
    }

    /// Host labels are noise on a single-host setup (spec 5.5).
    private var showsHosts: Bool {
        model.hostEntries.count > 1
    }

    var body: some View {
        VStack(spacing: 0) {
            header
            searchField
                .padding(.horizontal, 12)
                .padding(.bottom, 8)
            Hairline()
            // A shortcut to the Bot pane, not a chat row: bot conversations
            // stay out of the list, and a search hides the shortcut so its
            // results start right under the field.
            if showsBotShortcut && query.isEmpty {
                botRow
                Hairline()
            }
            list
            Hairline()
            newChatRow
        }
        .frame(width: 360, height: 480)
        .background(Theme.background)
        .accessibilityElement(children: .contain)
        .accessibilityIdentifier("pad.switcher")
    }

    private var header: some View {
        HStack(spacing: 8) {
            Text("对话")
                .font(Theme.text(13, weight: .semibold))
                .foregroundStyle(Theme.text)

            Spacer(minLength: 8)

            Button {
                dismiss()
            } label: {
                Image(systemName: "xmark")
                    .font(.system(size: 12, weight: .semibold))
                    .foregroundStyle(Theme.muted)
                    .frame(width: 44, height: 44)
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityIdentifier("pad.switcher.close")
            .accessibilityLabel("关闭对话切换")
        }
        .padding(.leading, 14)
        .padding(.trailing, 4)
        .frame(height: 44)
    }

    private var searchField: some View {
        HStack(spacing: 7) {
            Image(systemName: "magnifyingglass")
                .font(.system(size: 12))
                .foregroundStyle(Theme.faint)

            TextField("搜索对话", text: $query)
                .font(Theme.text(13))
                .textFieldStyle(.plain)
                .foregroundStyle(Theme.text)
                .autocorrectionDisabled()
                .textInputAutocapitalization(.never)
                .accessibilityIdentifier("pad.switcher.search")

            if !query.isEmpty {
                Button {
                    query = ""
                } label: {
                    Image(systemName: "xmark.circle.fill")
                        .font(.system(size: 13))
                        .foregroundStyle(Theme.faint)
                        .frame(width: 28, height: 28)
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityIdentifier("pad.switcher.search.clear")
                .accessibilityLabel("清除搜索")
            }
        }
        .padding(.leading, 10)
        .padding(.trailing, 4)
        .frame(height: 36)
        .background(Theme.raise, in: RoundedRectangle(cornerRadius: 9, style: .continuous))
        .overlay {
            RoundedRectangle(cornerRadius: 9, style: .continuous)
                .strokeBorder(Theme.line, lineWidth: 0.5)
        }
    }

    private var list: some View {
        ScrollView {
            LazyVStack(spacing: 0) {
                if chats.isEmpty {
                    emptyState
                } else {
                    ForEach(Array(chats.enumerated()), id: \.element.id) { index, chat in
                        if index > 0 {
                            Hairline().padding(.leading, 12)
                        }
                        row(chat)
                    }
                }
            }
        }
        .scrollIndicators(.hidden)
    }

    private var emptyState: some View {
        VStack(spacing: 8) {
            Image(systemName: query.isEmpty ? "bubble.left" : "magnifyingglass")
                .font(.system(size: 20))
                .foregroundStyle(Theme.faint)

            Text(query.isEmpty ? "还没有对话" : "没有匹配的对话")
                .font(Theme.text(13))
                .foregroundStyle(Theme.muted)

            if query.isEmpty {
                Button(action: onNewChat) {
                    Text("新建对话")
                        .font(Theme.text(13, weight: .semibold))
                        .foregroundStyle(Theme.accent)
                        .padding(.horizontal, 16)
                        .frame(height: 44)
                        .background(Theme.accentSoft, in: Capsule())
                        .overlay {
                            Capsule()
                                .strokeBorder(Theme.accent.opacity(0.25), lineWidth: 0.5)
                        }
                        .contentShape(Capsule())
                }
                .buttonStyle(.plain)
                .accessibilityIdentifier("pad.switcher.empty.new")
            }
        }
        .frame(maxWidth: .infinity)
        .padding(.top, 48)
        .padding(.horizontal, 16)
        .padding(.bottom, 24)
    }

    private func row(_ chat: ChatSummary) -> some View {
        Button {
            onSelect(chat.id)
        } label: {
            HStack(alignment: .top, spacing: 9) {
                StatusDot(kind: dotKind(for: chat))
                    .padding(.top, 3)

                VStack(alignment: .leading, spacing: 3) {
                    HStack(spacing: 6) {
                        Text(chat.title)
                            .font(Theme.text(13, weight: .semibold))
                            .foregroundStyle(Theme.text)
                            .lineLimit(1)

                        attentionTag(chat)

                        Spacer(minLength: 4)

                        Text(chat.time)
                            .font(Theme.text(11))
                            .foregroundStyle(Theme.faint)
                            .lineLimit(1)
                    }

                    HStack(spacing: 6) {
                        if showsHosts, !chat.hostName.isEmpty {
                            hostLabel(chat)
                        }
                        if !chat.project.isEmpty {
                            Text(chat.project)
                                .font(Theme.mono(11))
                                .foregroundStyle(Theme.faint)
                                .lineLimit(1)
                        }
                        Spacer(minLength: 0)
                    }

                    if !chat.preview.isEmpty {
                        Text(chat.preview)
                            .font(Theme.text(12))
                            .foregroundStyle(Theme.muted)
                            .lineLimit(1)
                    }
                }
            }
            .padding(.horizontal, 12)
            .padding(.vertical, 9)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(
                chat.id == model.currentChatID
                    ? Theme.accentSoft.opacity(0.6)
                    : Color.clear
            )
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier("pad.switcher.row.\(chat.id)")
        .accessibilityLabel(rowLabel(chat))
    }

    @ViewBuilder
    private func attentionTag(_ chat: ChatSummary) -> some View {
        if chat.needsAnswer {
            NeedsAnswerTag()
        } else if chat.needsApproval {
            ApprovalTag()
        } else if chat.status == .running && (chat.hostID.isEmpty || chat.hostOnline) {
            RunningTag()
        }
    }

    private func dotKind(for chat: ChatSummary) -> StatusDot.Kind {
        if !chat.hostID.isEmpty && !chat.hostOnline { return .idle }
        return chat.status.dotKind
    }

    private func hostLabel(_ chat: ChatSummary) -> some View {
        HStack(spacing: 3) {
            Image(systemName: "desktopcomputer")
                .font(.system(size: 9))
            Text(chat.hostName)
                .font(Theme.text(11))
                .lineLimit(1)
            if !chat.hostOnline {
                Text("离线")
                    .font(Theme.text(10.5))
            }
        }
        .foregroundStyle(chat.hostOnline ? Theme.faint : Theme.muted)
        .accessibilityElement(children: .combine)
    }

    private func rowLabel(_ chat: ChatSummary) -> String {
        var parts = [chat.title, chat.project]
        if showsHosts, !chat.hostName.isEmpty {
            parts.append("host \(chat.hostName)\(chat.hostOnline ? "" : "，离线")")
        }
        if !chat.preview.isEmpty {
            parts.append(chat.preview)
        }
        parts.append(chat.time)
        if chat.needsAnswer {
            parts.append("需要你回答")
        } else if chat.needsApproval {
            parts.append("待审批")
        } else if chat.status == .running {
            parts.append("运行中")
        }
        return parts.joined(separator: "，")
    }

    /// The Bot shortcut. It opens the panel's Bot surface; it is deliberately
    /// not a chat row, so bot conversations never join the list.
    private var botRow: some View {
        Button(action: onOpenBot) {
            HStack(spacing: 7) {
                Image(systemName: "sparkles")
                    .font(.system(size: 12, weight: .medium))
                Text("Bot")
                    .font(Theme.text(13, weight: .semibold))
                Spacer(minLength: 8)
                Text("看板")
                    .font(Theme.text(11))
                    .foregroundStyle(Theme.faint)
            }
            .foregroundStyle(Theme.accent)
            .padding(.horizontal, 14)
            .frame(height: 44)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier("pad.switcher.bot")
        .accessibilityLabel("打开 Bot 看板")
    }

    private var newChatRow: some View {
        Button(action: onNewChat) {
            HStack(spacing: 7) {
                Image(systemName: "plus")
                    .font(.system(size: 12, weight: .semibold))
                Text("新建对话")
                    .font(Theme.text(13, weight: .semibold))
                Spacer(minLength: 0)
            }
            .foregroundStyle(Theme.accent)
            .padding(.horizontal, 14)
            .frame(height: 44)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier("pad.switcher.new")
        .accessibilityLabel("新建对话")
    }
}
