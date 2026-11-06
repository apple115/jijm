import SwiftUI

struct ChatsView: View {
    @Environment(AppModel.self) private var model
    let onNewChat: (String) -> Void

    @State private var filter: ChatFilter = .all
    @State private var isSearching = false
    @State private var searchText = ""
    @FocusState private var searchFocused: Bool

    private var visibleChats: [ChatSummary] {
        model.visibleChats(searchText: searchText, filter: filter)
    }

    var body: some View {
        VStack(spacing: 0) {
            header

            if isSearching {
                searchBar
                    .transition(.opacity.combined(with: .move(edge: .top)))
            }

            filterBar

            ScrollView {
                VStack(spacing: 0) {
                    ForEach(DayGroup.allCases, id: \.self) { day in
                        let rows = visibleChats.filter { $0.day == day }
                        if !rows.isEmpty {
                            SectionHeader(
                                title: day.rawValue,
                                identifier: day == .today ? "chats.date.today" : "chats.date.yesterday"
                            )
                            chatCard(rows)
                        }
                    }

                    if visibleChats.isEmpty {
                        emptyState
                    }
                }
                .padding(.bottom, 10)
            }
        }
        .background(Theme.background.ignoresSafeArea())
        .toolbar(.hidden, for: .navigationBar)
    }

    // MARK: - Header

    private var header: some View {
        HStack(spacing: 4) {
            Text("对话")
                .font(Theme.text(30, weight: .bold))
                .tracking(-0.6)
                .foregroundStyle(Theme.text)
                .accessibilityIdentifier("chats.title")

            Spacer(minLength: 8)

            Button {
                withAnimation(.easeInOut(duration: 0.16)) {
                    isSearching.toggle()
                    if !isSearching {
                        searchText = ""
                        searchFocused = false
                    }
                }
            } label: {
                Image(systemName: "magnifyingglass")
                    .font(.system(size: 20, weight: .regular))
                    .foregroundStyle(Theme.accent)
                    .frame(width: 40, height: 40)
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityIdentifier("chats.search")
            .accessibilityLabel("搜索对话")

            Button {
                let chat = model.startNewChat()
                onNewChat(chat.id)
            } label: {
                Image(systemName: "plus")
                    .font(.system(size: 20, weight: .regular))
                    .foregroundStyle(Theme.accent)
                    .frame(width: 40, height: 40)
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityIdentifier("chats.new")
            .accessibilityLabel("新建对话")
        }
        .padding(.leading, 16)
        .padding(.trailing, 12)
        .frame(height: 52)
    }

    private var searchBar: some View {
        HStack(spacing: 8) {
            Image(systemName: "magnifyingglass")
                .font(.system(size: 14))
                .foregroundStyle(Theme.faint)

            TextField("搜索对话", text: $searchText)
                .font(Theme.text(15))
                .foregroundStyle(Theme.text)
                .tint(Theme.accent)
                .textFieldStyle(.plain)
                .submitLabel(.search)
                .focused($searchFocused)
                .accessibilityIdentifier("chats.search.field")
                .accessibilityLabel("搜索对话")

            Button("取消") {
                isSearching = false
                searchText = ""
                searchFocused = false
            }
            .font(Theme.text(13))
            .foregroundStyle(Theme.accent)
            .accessibilityIdentifier("chats.search.cancel")
            .accessibilityLabel("取消搜索")
        }
        .padding(.leading, 12)
        .padding(.trailing, 6)
        .frame(height: 36)
        .background(Theme.surface, in: Capsule())
        .overlay {
            Capsule().strokeBorder(Theme.lineStrong, lineWidth: 0.5)
        }
        .padding(.horizontal, 16)
        .padding(.top, 2)
        .onAppear { searchFocused = true }
    }

    private var filterBar: some View {
        HStack(spacing: 7) {
            ForEach(ChatFilter.allCases) { candidate in
                filterChip(candidate)
            }
            Spacer(minLength: 0)
        }
        .padding(.horizontal, 16)
        .padding(.top, 7)
        .padding(.bottom, 10)
    }

    private func filterChip(_ candidate: ChatFilter) -> some View {
        let isOn = filter == candidate
        let count = model.count(for: candidate)

        return Button {
            withAnimation(.easeInOut(duration: 0.14)) {
                filter = candidate
            }
        } label: {
            HStack(spacing: 5) {
                Text(candidate.label)
                Text("\(count)")
                    .font(Theme.text(11))
                    .opacity(0.6)
            }
            .font(Theme.text(13))
            .foregroundStyle(isOn ? Theme.background : Theme.muted)
            .padding(.horizontal, 11)
            .frame(height: 30)
            .background {
                Capsule()
                    .fill(isOn ? Theme.text : Theme.surface)
            }
            .overlay {
                Capsule()
                    .strokeBorder(isOn ? Theme.text : Theme.lineStrong, lineWidth: 0.5)
            }
            .contentShape(Capsule())
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier(candidate.accessibilityID)
        .accessibilityLabel("\(candidate.label)，\(count) 个对话")
        .accessibilityAddTraits(isOn ? .isSelected : [])
    }

    // MARK: - Cards

    private func chatCard(_ chats: [ChatSummary]) -> some View {
        PanelCard {
            VStack(spacing: 0) {
                ForEach(Array(chats.enumerated()), id: \.element.id) { index, chat in
                    NavigationLink(value: AppRoute.chat(chat.id)) {
                        chatRow(chat)
                    }
                    .buttonStyle(.plain)
                    .accessibilityIdentifier("chats.row.\(chat.id)")

                    if index < chats.count - 1 {
                        Hairline()
                            .padding(.leading, 14)
                    }
                }
            }
        }
        .padding(.horizontal, 16)
    }

    private func chatRow(_ chat: ChatSummary) -> some View {
        HStack(alignment: .center, spacing: 11) {
            StatusDot(kind: chat.status.dotKind)
                .padding(.top, 2)

            VStack(alignment: .leading, spacing: 3) {
                HStack(spacing: 7) {
                    Text(chat.title)
                        .font(Theme.text(15, weight: .semibold))
                        .tracking(-0.15)
                        .foregroundStyle(Theme.text)
                        .lineLimit(1)

                    if chat.needsApproval {
                        ApprovalTag()
                    }

                    Spacer(minLength: 4)

                    Text(chat.time)
                        .font(Theme.text(12))
                        .foregroundStyle(Theme.faint)
                        .lineLimit(1)
                }

                HStack(spacing: 5) {
                    Text(chat.project)
                        .font(Theme.mono(11))
                        .foregroundStyle(Theme.faint)
                        .lineLimit(1)

                    Text(chat.preview)
                        .font(Theme.text(13))
                        .foregroundStyle(Theme.muted)
                        .lineLimit(1)
                }
            }
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 10)
        .frame(minHeight: 68)
        .contentShape(Rectangle())
        .accessibilityElement(children: .ignore)
        .accessibilityLabel(rowLabel(for: chat))
    }

    private func rowLabel(for chat: ChatSummary) -> String {
        let status: String
        switch chat.status {
        case .running: status = "运行中"
        case .done: status = "已完成"
        case .blocked: status = "待审批"
        case .idle: status = "空闲"
        }
        let approval = chat.needsApproval && chat.status != .blocked ? "，待审批" : ""
        return "\(chat.title)，\(chat.project)，\(chat.preview)，\(chat.time)，\(status)\(approval)"
    }

    private var emptyState: some View {
        VStack(spacing: 8) {
            Image(systemName: "magnifyingglass")
                .font(.system(size: 22))
                .foregroundStyle(Theme.faint)
            Text("没有匹配的对话")
                .font(Theme.text(13))
                .foregroundStyle(Theme.muted)
        }
        .frame(maxWidth: .infinity)
        .padding(.top, 56)
        .accessibilityElement(children: .combine)
        .accessibilityIdentifier("chats.empty")
    }
}
