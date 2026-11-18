import SwiftUI

struct ChatsView: View {
    @Environment(AppModel.self) private var model
    let onNewChat: (String) -> Void

    @State private var filter: ChatFilter = .all
    @State private var isSearching = false
    @State private var searchText = ""
    @State private var showConnection = false
    @State private var showHostPicker = false
    @State private var isCreatingChat = false
    /// The row whose destructive delete is waiting for confirmation.
    @State private var chatPendingDelete: ChatSummary?
    /// The retained remote-deleted row waiting for its local clear.
    @State private var chatPendingClear: ChatSummary?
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
                        if model.visibleChats(searchText: "", filter: .all).isEmpty {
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
                .jijmDismissKeyboardOnBlankTap()
            }
            .scrollDismissesKeyboard(.interactively)
        }
        .background(Theme.background.ignoresSafeArea())
        .toolbar(.hidden, for: .navigationBar)
        .sheet(isPresented: $showConnection) {
            ConnectionView()
                .jijmNoticeBanner()
        }
        .confirmationDialog(
            "选择 host",
            isPresented: $showHostPicker,
            titleVisibility: .visible
        ) {
            ForEach(model.newChatHostOptions) { host in
                Button(hostOptionLabel(host)) {
                    createChat(hostID: host.id)
                }
                .disabled(!host.isOnline)
                .accessibilityIdentifier("chats.hostPicker.\(host.id)")
            }
            Button("取消", role: .cancel) {}
        } message: {
            Text("对话会绑定到所选的 host，之后不能切换。")
        }
        .alert(
            "删除对话",
            isPresented: Binding(
                get: { chatPendingDelete != nil },
                set: { if !$0 { chatPendingDelete = nil } }
            ),
            presenting: chatPendingDelete
        ) { chat in
            Button("删除", role: .destructive) {
                chatPendingDelete = nil
                model.deleteChat(id: chat.id)
            }
            .accessibilityIdentifier("chats.delete.confirm")
            .accessibilityLabel("删除")
            Button("取消", role: .cancel) {
                chatPendingDelete = nil
            }
        } message: { _ in
            Text("删除后无法恢复，对话会从所有设备移除。")
        }
        .alert(
            "清除本地副本？",
            isPresented: Binding(
                get: { chatPendingClear != nil },
                set: { if !$0 { chatPendingClear = nil } }
            ),
            presenting: chatPendingClear
        ) { chat in
            Button("清除", role: .destructive) {
                chatPendingClear = nil
                model.clearRetainedChat(id: chat.id)
            }
            .accessibilityIdentifier("chats.clearLocal.confirm")
            .accessibilityLabel("清除本地副本")
            Button("取消", role: .cancel) {
                chatPendingClear = nil
            }
        } message: { _ in
            Text("这份对话只存在本机，清除后无法恢复。")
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
        // A paired phone with restored content can read and write locally;
        // retries add detail without replacing that promise.
        model.offlineBannerText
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
                createChatPressed()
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

    /// The chip strip scrolls on its own instead of compressing labels. The
    /// page itself stays vertical: only this row moves horizontally.
    private var filterBar: some View {
        ScrollView(.horizontal, showsIndicators: false) {
            HStack(spacing: 7) {
                ForEach(model.filters) { candidate in
                    filterChip(candidate)
                        .fixedSize(horizontal: true, vertical: false)
                }
            }
            // Padding lives inside the scroll content so the first chip is
            // never clipped at the leading edge.
            .padding(.horizontal, 16)
        }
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
                    HStack(spacing: 0) {
                        NavigationLink(value: AppRoute.chat(chat.id)) {
                            chatRow(chat)
                        }
                        .buttonStyle(.plain)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .accessibilityIdentifier("chats.row.\(chat.id)")

                        chatRowMenu(chat)
                    }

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
            StatusDot(kind: isWaitingForHost(chat) ? .idle : chat.status.dotKind)
                .padding(.top, 2)

            VStack(alignment: .leading, spacing: 3) {
                HStack(spacing: 7) {
                    Text(chat.title)
                        .font(Theme.text(15, weight: .semibold))
                        .tracking(-0.15)
                        .foregroundStyle(Theme.text)
                        .lineLimit(1)

                    if chat.deletedRemotely {
                        RemoteDeletedTag()
                    } else {
                        if chat.needsAnswer {
                            NeedsAnswerTag()
                        } else if chat.needsApproval {
                            ApprovalTag()
                        }

                        if isWaitingForHost(chat) {
                            WaitingHostTag()
                        } else if chat.status == .running {
                            RunningTag()
                        }
                    }

                    Spacer(minLength: 4)

                    Text(chat.time)
                        .font(Theme.text(12))
                        .foregroundStyle(Theme.faint)
                        .lineLimit(1)
                }

                HStack(spacing: 5) {
                    if !chat.hostName.isEmpty {
                        HostTag(name: chat.hostName, online: chat.hostOnline)
                    }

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

    /// The row's visible actions menu. Delete is destructive and asks for
    /// confirmation; keeping it here means a whole-row swipe is not required
    /// to find it.
    private func chatRowMenu(_ chat: ChatSummary) -> some View {
        Menu {
            if chat.deletedRemotely {
                Button(role: .destructive) {
                    chatPendingClear = chat
                } label: {
                    Label("清除本地副本", systemImage: "trash.slash")
                }
                .accessibilityIdentifier("chats.clearLocal.\(chat.id)")
                .accessibilityLabel("清除本地副本")
            } else {
                Button(role: .destructive) {
                    chatPendingDelete = chat
                } label: {
                    Label("删除对话", systemImage: "trash")
                }
                .accessibilityIdentifier("chats.delete.\(chat.id)")
                .accessibilityLabel("删除对话")
            }
        } label: {
            Image(systemName: "ellipsis")
                .font(.system(size: 15, weight: .medium))
                .foregroundStyle(Theme.faint)
                .frame(width: 44, height: 44)
                .contentShape(Rectangle())
        }
        .accessibilityIdentifier("chats.row.menu.\(chat.id)")
        .accessibilityLabel("对话操作")
        .padding(.trailing, 4)
    }

    /// A chat whose host is not connected has no live status to show: the
    /// row says it is waiting instead of guessing.
    private func isWaitingForHost(_ chat: ChatSummary) -> Bool {
        !chat.hostID.isEmpty && !chat.hostOnline
    }

    private func rowLabel(for chat: ChatSummary) -> String {
        var parts = [chat.title, chat.project]
        if !chat.hostName.isEmpty {
            parts.append("host \(chat.hostName)")
        }
        parts.append(chat.preview)
        parts.append(chat.time)
        if chat.deletedRemotely {
            parts.append("远端已删除")
            return parts.joined(separator: "，")
        }
        if isWaitingForHost(chat) {
            parts.append("等待 host")
            return parts.joined(separator: "，")
        }
        if chat.needsAnswer {
            parts.append("需要你回答")
        } else {
            switch chat.status {
            case .running: parts.append("运行中")
            case .done: parts.append("已完成")
            case .blocked: parts.append("待审批")
            case .idle: parts.append("空闲")
            }
        }
        if chat.needsApproval && !chat.needsAnswer && chat.status != .blocked {
            parts.append("待审批")
        }
        return parts.joined(separator: "，")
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
                createChatPressed()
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

    /// One host keeps the one-tap flow; more than one opens the picker with
    /// the last-used host first (spec 11.1).
    private func createChatPressed() {
        guard !isCreatingChat, model.connection.isReady else { return }
        if model.newChatHostOptions.isEmpty {
            createChat(hostID: nil)
        } else {
            showHostPicker = true
        }
    }

    private func createChat(hostID: String?) {
        guard !isCreatingChat, model.connection.isReady else { return }
        isCreatingChat = true
        Task {
            defer { isCreatingChat = false }
            if let chatID = await model.newChat(
                projectID: effectiveFilter.project,
                hostID: hostID
            ) {
                onNewChat(chatID)
            }
        }
    }

    private func hostOptionLabel(_ host: HostEntry) -> String {
        if !host.isOnline {
            return "\(host.name) · 离线"
        }
        let suffix = host.id == model.lastUsedHostID ? " · 上次使用" : ""
        return "\(host.name) · \(host.kindLabel)\(suffix)"
    }
}

/// A quiet row label for the chat's bound host. The icon carries the meaning;
/// the text only names the machine.
private struct HostTag: View {
    let name: String
    let online: Bool

    var body: some View {
        HStack(spacing: 3) {
            Image(systemName: "desktopcomputer")
                .font(.system(size: 9))
            Text(name)
                .font(Theme.text(11))
                .lineLimit(1)
        }
        .foregroundStyle(online ? Theme.faint : Theme.muted)
        .accessibilityElement(children: .combine)
        .accessibilityLabel("host \(name)\(online ? "" : "，离线")")
    }
}

/// “等待 host” replaces a live status badge while the bound host is offline.
private struct WaitingHostTag: View {
    var body: some View {
        HStack(spacing: 4) {
            Image(systemName: "clock")
                .font(.system(size: 9))
            Text("等待 host")
                .font(Theme.text(11, weight: .medium))
                .lineLimit(1)
        }
        .foregroundStyle(Theme.muted)
        .padding(.horizontal, 6)
        .padding(.vertical, 3)
        .background(Theme.raise, in: RoundedRectangle(cornerRadius: 5, style: .continuous))
        .accessibilityLabel("等待 host")
    }
}

/// A quiet marker for a chat kept read-only after another device deleted it.
/// Same family as the other row tags: small, neutral, no warning color block.
private struct RemoteDeletedTag: View {
    var body: some View {
        HStack(spacing: 4) {
            Image(systemName: "icloud.slash")
                .font(.system(size: 9))
            Text("远端已删除")
                .font(Theme.text(10.5, weight: .medium))
                .lineLimit(1)
        }
        .foregroundStyle(Theme.muted)
        .padding(.horizontal, 6)
        .padding(.vertical, 3)
        .background(Theme.raise, in: RoundedRectangle(cornerRadius: 5, style: .continuous))
        .accessibilityLabel("远端已删除")
    }
}
