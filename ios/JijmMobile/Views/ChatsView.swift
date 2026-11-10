import SwiftUI

struct ChatsView: View {
    @Environment(AppModel.self) private var model
    let onNewChat: (String) -> Void

    @State private var filter: ChatFilter = .all
    @State private var isSearching = false
    @State private var searchText = ""
    @State private var showConnection = false
    @State private var isCreatingChat = false
    @FocusState private var searchFocused: Bool

    private var effectiveFilter: ChatFilter {
        model.filters.first { $0.id == filter.id } ?? .all
    }

    private var visibleChats: [ChatSummary] {
        model.visibleChats(searchText: searchText, filter: effectiveFilter)
    }

    private var showsOfflineBanner: Bool {
        !model.connection.isReady && !model.chats.isEmpty
    }

    var body: some View {
        VStack(spacing: 0) {
            header

            if showsOfflineBanner {
                offlineBanner
            }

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
                                identifier: dayIdentifier(day)
                            )
                            chatCard(rows)
                        }
                    }

                    if visibleChats.isEmpty {
                        if model.chats.isEmpty {
                            if model.connection.isReady {
                                noChatsState
                            } else {
                                disconnectedState
                            }
                        } else {
                            emptyState
                        }
                    }
                }
                .padding(.bottom, 10)
            }
        }
        .background(Theme.background.ignoresSafeArea())
        .toolbar(.hidden, for: .navigationBar)
        .sheet(isPresented: $showConnection) {
            ConnectionView()
                .jijmNoticeBanner()
        }
    }

    private func dayIdentifier(_ day: DayGroup) -> String {
        switch day {
        case .today: return "chats.date.today"
        case .yesterday: return "chats.date.yesterday"
        case .earlier: return "chats.date.earlier"
        }
    }

    /// The banner is the retry affordance: tapping it kicks the connection
    /// loop instead of sending people back through the full pairing sheet.
    private var offlineBanner: some View {
        Button {
            model.connect()
        } label: {
            HStack(spacing: 6) {
                Image(systemName: "wifi.slash")
                    .font(.system(size: 11))
                Text(offlineText)
                    .font(Theme.text(11.5))
                    .lineLimit(1)
                Spacer(minLength: 0)
                Text("重试")
                    .font(Theme.text(11, weight: .medium))
                    .foregroundStyle(Theme.accent)
            }
            .foregroundStyle(Theme.faint)
            .padding(.horizontal, 16)
            .frame(height: 26)
            .background(Theme.contextBackground)
            .overlay(alignment: .bottom) { Hairline() }
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier("chats.offline")
        .accessibilityLabel(offlineText)
        .accessibilityHint("点按重新连接")
    }

    private var offlineText: String {
        switch model.connection {
        case .reconnecting(let attempt):
            return "未连接 · 正在重试（第 \(attempt) 次）"
        default:
            if model.pairing == nil {
                return "未连接 · 显示上次同步的内容"
            }
            // A paired phone with a restored list can read and write locally.
            return model.chats.isEmpty ? "未连接 Mac" : "离线 · 本地可用"
        }
    }

    // MARK: - Header

    private var header: some View {
        HStack(spacing: 4) {
            Text("对话")
                .font(Theme.text(15, weight: .semibold))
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
                    .frame(width: 44, height: 44)
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityIdentifier("chats.search")
            .accessibilityLabel("搜索对话")

            Button {
                createChat()
            } label: {
                Group {
                    if isCreatingChat {
                        ProgressView()
                            .controlSize(.small)
                            .tint(Theme.accent)
                    } else {
                        Image(systemName: "plus")
                            .font(.system(size: 20, weight: .regular))
                            .foregroundStyle(model.connection.isReady ? Theme.accent : Theme.faint)
                    }
                }
                .frame(width: 44, height: 44)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .disabled(!model.connection.isReady || isCreatingChat)
            .accessibilityIdentifier("chats.new")
            .accessibilityLabel(isCreatingChat ? "正在新建对话" : "新建对话")
        }
        .padding(.leading, 16)
        .padding(.trailing, 12)
        .frame(height: 44)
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
            ForEach(model.filters) { candidate in
                filterChip(candidate)
            }
            Spacer(minLength: 0)
        }
        .padding(.horizontal, 16)
        .padding(.top, 7)
        .padding(.bottom, 10)
    }

    private func filterChip(_ candidate: ChatFilter) -> some View {
        let isOn = effectiveFilter.id == candidate.id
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
            .frame(minWidth: 44, minHeight: 44)
            .contentShape(Rectangle())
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

                    if chat.needsAnswer {
                        NeedsAnswerTag()
                    } else if chat.needsApproval {
                        ApprovalTag()
                    }

                    if chat.status == .running {
                        RunningTag()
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
        if chat.needsAnswer {
            status = "需要你回答"
        } else {
            switch chat.status {
            case .running: status = "运行中"
            case .done: status = "已完成"
            case .blocked: status = "待审批"
            case .idle: status = "空闲"
            }
        }
        let approval = chat.needsApproval && !chat.needsAnswer && chat.status != .blocked ? "，待审批" : ""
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

    private var disconnectedState: some View {
        let paired = model.pairing != nil
        return VStack(spacing: 10) {
            Image(systemName: paired ? "wifi.slash" : "desktopcomputer")
                .font(.system(size: 24, weight: .light))
                .foregroundStyle(Theme.faint)

            Text(paired ? "未连接 Mac" : "尚未连接 Mac")
                .font(Theme.text(15, weight: .medium))
                .foregroundStyle(Theme.text)

            Text(
                paired
                    ? "已保存与这台 Mac 的配对，重新连接后即可同步对话。"
                    : "在 Mac 的 jijm 设置里打开移动端连接，然后扫码或粘贴配对链接。"
            )
            .font(Theme.text(12.5))
            .foregroundStyle(Theme.faint)
            .multilineTextAlignment(.center)
            .fixedSize(horizontal: false, vertical: true)
            .padding(.horizontal, 32)

            Button {
                if paired {
                    model.connect()
                } else {
                    showConnection = true
                }
            } label: {
                Text(paired ? "重试连接" : "连接到 Mac")
                    .font(Theme.text(14, weight: .semibold))
                    .foregroundStyle(.white)
                    .padding(.horizontal, 18)
                    .frame(minHeight: 44)
                    .background(Theme.accent, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .padding(.top, 4)
            .accessibilityIdentifier("chats.connect")
            .accessibilityLabel(paired ? "重试连接" : "连接到 Mac")

            if paired {
                Button("重新配对") {
                    showConnection = true
                }
                .font(Theme.text(12.5, weight: .medium))
                .foregroundStyle(Theme.accent)
                .frame(minWidth: 44, minHeight: 44)
                .contentShape(Rectangle())
                .accessibilityIdentifier("chats.repair")
                .accessibilityLabel("重新配对")
            }
        }
        .frame(maxWidth: .infinity)
        .padding(.top, 48)
        .accessibilityIdentifier("chats.disconnected")
    }

    /// Reached only when the connection is live and the desktop really has no
    /// chats; this is a normal empty list, not a disconnected Mac.
    private var noChatsState: some View {
        VStack(spacing: 10) {
            Image(systemName: "bubble.left.and.bubble.right")
                .font(.system(size: 24, weight: .light))
                .foregroundStyle(Theme.faint)

            Text("还没有对话")
                .font(Theme.text(15, weight: .medium))
                .foregroundStyle(Theme.text)

            Text("新建一个对话，让编排器开始处理任务。")
                .font(Theme.text(12.5))
                .foregroundStyle(Theme.faint)
                .multilineTextAlignment(.center)
                .fixedSize(horizontal: false, vertical: true)
                .padding(.horizontal, 32)

            Button {
                createChat()
            } label: {
                HStack(spacing: 7) {
                    if isCreatingChat {
                        ProgressView()
                            .controlSize(.small)
                            .tint(.white)
                    }
                    Text(isCreatingChat ? "正在新建…" : "新建对话")
                        .font(Theme.text(14, weight: .semibold))
                }
                .foregroundStyle(.white)
                .padding(.horizontal, 18)
                .frame(minHeight: 44)
                .background(Theme.accent, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .disabled(isCreatingChat)
            .padding(.top, 4)
            .accessibilityIdentifier("chats.create")
            .accessibilityLabel(isCreatingChat ? "正在新建对话" : "新建对话")
        }
        .frame(maxWidth: .infinity)
        .padding(.top, 48)
        .accessibilityIdentifier("chats.none")
    }

    private func createChat() {
        guard !isCreatingChat, model.connection.isReady else { return }
        isCreatingChat = true
        Task {
            defer { isCreatingChat = false }
            if let chatID = await model.startNewChat(projectID: effectiveFilter.project) {
                onNewChat(chatID)
            }
        }
    }
}
