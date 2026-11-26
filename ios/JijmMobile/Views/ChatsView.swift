import SwiftUI

struct ChatsView: View {
    @Environment(AppModel.self) private var model
    let onNewChat: (String) -> Void
    let onOpenBot: (String) -> Void
    let onOpenSettings: () -> Void
    var onOpenScreenCast: (() -> Void)? = nil

    @State private var filter: ChatFilter = .bots
    @State private var searchText = ""
    @State private var showConnection = false
    @State private var showHostPicker = false
    @State private var isCreatingChat = false
    /// The row whose destructive delete is waiting for confirmation.
    @State private var chatPendingDelete: ChatSummary?
    /// The retained remote-deleted row waiting for its local clear.
    @State private var chatPendingClear: ChatSummary?
    /// Project ID whose terminal/preset launch sheet is currently presented.
    @State private var terminalLaunchProjectID: String?
    @FocusState private var searchFocused: Bool

    private var effectiveFilter: ChatFilter {
        model.filters.first { $0.id == filter.id } ?? .bots
    }

    private var visibleChats: [ChatSummary] {
        model.visibleChats(searchText: searchText, filter: effectiveFilter)
    }

    private var projectGroups: [ProjectGroup] {
        Self.group(visibleChats)
    }

    private var visibleBots: [BotProject] {
        model.visibleBots(searchText: searchText)
    }

    private var showsBots: Bool {
        effectiveFilter.kind == .bots && !visibleBots.isEmpty
    }

    private var showsChatRows: Bool {
        effectiveFilter.kind != .bots
    }

    private var noListContent: Bool {
        switch effectiveFilter.kind {
        case .projects: return visibleChats.isEmpty
        case .bots: return visibleBots.isEmpty
        }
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

            searchBar

            filterBar

            ScrollView {
                VStack(spacing: 0) {
                    if showsBots {
                        botSectionHeader
                        botRows(visibleBots)
                    }

                    if showsChatRows {
                        ForEach(projectGroups) { group in
                            projectHeader(group)
                            chatRows(group.chats)
                            projectTerminalRows(group)
                        }
                    }

                    if noListContent {
                        emptyContent
                    }
                }
                .padding(.bottom, 10)
                .jijmDismissKeyboardOnBlankTap()
            }
            .scrollDismissesKeyboard(.interactively)
        }
        .background(Theme.background.ignoresSafeArea())
        .toolbar(.hidden, for: .navigationBar)
        .fullScreenCover(isPresented: $showConnection) {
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
        .confirmationDialog(
            "新建项目终端",
            isPresented: Binding(
                get: { terminalLaunchProjectID != nil },
                set: { if !$0 { terminalLaunchProjectID = nil } }
            ),
            titleVisibility: .visible
        ) {
            if let pid = terminalLaunchProjectID {
                Button("普通终端（Shell）") {
                    terminalLaunchProjectID = nil
                    Task { _ = await model.createProjectTerminal(projectID: pid, preset: nil) }
                }
                ForEach(model.terminalPresets) { preset in
                    Button("一键启动 · \(preset.name)") {
                        terminalLaunchProjectID = nil
                        Task { _ = await model.createProjectTerminal(projectID: pid, preset: preset) }
                    }
                }
            }
            Button("取消", role: .cancel) {
                terminalLaunchProjectID = nil
            }
        }
        .task(id: projectGroups.map(\.id)) {
            for group in projectGroups where group.id != "local" {
                await model.refreshProjectTerminals(projectID: group.id)
            }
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

    private struct ProjectGroup: Identifiable {
        let id: String
        let title: String
        let chats: [ChatSummary]
    }

    private static func group(_ chats: [ChatSummary]) -> [ProjectGroup] {
        var order: [String] = []
        var rows: [String: [ChatSummary]] = [:]
        for chat in chats {
            let key = chat.projectID.isEmpty ? chat.project : chat.projectID
            if rows[key] == nil { order.append(key) }
            rows[key, default: []].append(chat)
        }
        return order.map { key in
            let members = rows[key] ?? []
            let title = members.first?.project ?? key
            return ProjectGroup(
                id: key.isEmpty ? "local" : key,
                title: title.isEmpty ? "项目" : title,
                chats: members
            )
        }
    }

    private var botSectionHeader: some View {
        HStack(spacing: 8) {
            Text("BOT")
                .font(Theme.text(10, weight: .semibold))
                .foregroundStyle(Theme.faint)

            Spacer(minLength: 4)

            Text("\(visibleBots.count)")
                .font(Theme.mono(10))
                .foregroundStyle(Theme.faint)
        }
        .padding(.horizontal, 20)
        .frame(height: 34)
        .accessibilityElement(children: .combine)
        .accessibilityIdentifier("chats.section.bots")
    }

    private func botRows(_ bots: [BotProject]) -> some View {
        VStack(spacing: 0) {
            ForEach(bots) { project in
                Button {
                    onOpenBot(project.id)
                } label: {
                    botRow(project)
                }
                .buttonStyle(.plain)
                .frame(maxWidth: .infinity, alignment: .leading)
                .padding(.horizontal, 12)
                .frame(minHeight: 68)
                .padding(.horizontal, 16)
                .accessibilityIdentifier("chats.bot.\(project.botChatID)")
            }
        }
    }

    private func botRow(_ project: BotProject) -> some View {
        HStack(alignment: .center, spacing: 8) {
            Image(systemName: "sparkles")
                .font(.system(size: 15))
                .foregroundStyle(Theme.muted)
                .frame(width: 18)

            VStack(alignment: .leading, spacing: 3) {
                Text(project.botName)
                    .font(Theme.text(13, weight: .medium))
                    .foregroundStyle(Theme.text)
                    .lineLimit(1)

                Text(botSubtitle(project))
                    .font(Theme.text(11))
                    .foregroundStyle(Theme.faint)
                    .lineLimit(1)
            }

            Spacer(minLength: 6)

            if botRunning(project) {
                Circle()
                    .fill(Theme.signal)
                    .frame(width: 5, height: 5)
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .contentShape(Rectangle())
        .accessibilityElement(children: .ignore)
        .accessibilityLabel("\(project.botName)，\(botSubtitle(project))")
    }

    private func botSubtitle(_ project: BotProject) -> String {
        var parts = [project.projectName]
        if model.botShowsHostLabel, !project.hostName.isEmpty {
            parts.append(project.hostName)
        }
        parts.append(botStatus(project))
        return parts.joined(separator: " · ")
    }

    private func botStatus(_ project: BotProject) -> String {
        guard model.botHostOnline(project) else { return "离线" }
        guard let chat = model.chat(id: project.botChatID) else { return "空闲" }
        return BotPresentation.chatStatus(chat.status)
    }

    private func botRunning(_ project: BotProject) -> Bool {
        guard model.botHostOnline(project) else { return false }
        return model.chat(id: project.botChatID)?.status == .running
    }

    private func projectHeader(_ group: ProjectGroup) -> some View {
        HStack(spacing: 8) {
            Text("项目 · \(group.title)")
                .font(Theme.text(10, weight: .semibold))
                .foregroundStyle(Theme.faint)
                .lineLimit(1)

            Spacer(minLength: 4)

            Text("\(group.chats.count)")
                .font(Theme.mono(10))
                .foregroundStyle(Theme.faint)

            if group.id != "local" {
                Button {
                    if model.terminalPresets.isEmpty {
                        Task { _ = await model.createProjectTerminal(projectID: group.id, preset: nil) }
                    } else {
                        terminalLaunchProjectID = group.id
                    }
                } label: {
                    Image(systemName: "terminal")
                        .font(.system(size: 11, weight: .medium))
                        .foregroundStyle(Theme.faint)
                        .frame(width: 24, height: 24)
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityLabel("新建项目终端")
                .accessibilityIdentifier("chats.project.\(group.id).newTerminal")
            }
        }
        .padding(.horizontal, 20)
        .frame(height: 34)
        .accessibilityIdentifier("chats.project.\(group.id)")
    }

    @ViewBuilder
    private func projectTerminalRows(_ group: ProjectGroup) -> some View {
        let terms = model.projectTerminals[group.id] ?? []
        if !terms.isEmpty {
            VStack(spacing: 0) {
                ForEach(terms) { term in
                    NavigationLink(value: AppRoute.projectTerminal(projectID: group.id, address: term.address)) {
                        HStack(spacing: 10) {
                            Image(systemName: "terminal")
                                .font(.system(size: 12))
                                .foregroundStyle(Theme.faint)
                                .frame(width: 16)

                            Circle()
                                .fill(term.status == "exited" ? Theme.faint : Theme.ok)
                                .frame(width: 6, height: 6)

                            Text(term.name)
                                .font(Theme.text(13.5, weight: .medium))
                                .foregroundStyle(Theme.text)
                                .lineLimit(1)

                            Spacer(minLength: 8)

                            Text(term.status == "exited" ? "已退出" : "终端")
                                .font(Theme.mono(10.5))
                                .foregroundStyle(Theme.faint)
                        }
                        .padding(.horizontal, 20)
                        .frame(height: 44)
                        .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                    .accessibilityIdentifier("chats.projectTerminal.\(group.id).\(term.address)")
                    Hairline()
                        .padding(.leading, 46)
                }
            }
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
        HStack(spacing: 2) {
            Text("对话")
                .font(Theme.text(20, weight: .semibold))
                .foregroundStyle(Theme.text)
                .accessibilityIdentifier("chats.title")

            Spacer(minLength: 8)

            if model.screenCastHostID != nil, let onOpenScreenCast {
                Button(action: onOpenScreenCast) {
                    Image(systemName: "display")
                        .font(.system(size: 17))
                        .foregroundStyle(Theme.muted)
                        .frame(width: 44, height: 44)
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityIdentifier("chats.screenCast")
                .accessibilityLabel("投屏")
            }

            Button {
                onOpenSettings()
            } label: {
                Image(systemName: "gearshape")
                    .font(.system(size: 17, weight: .regular))
                    .foregroundStyle(Theme.muted)
                    .frame(width: 44, height: 44)
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityIdentifier("chats.settings")
            .accessibilityLabel("设置")

            Button {
                searchFocused = true
            } label: {
                Image(systemName: "magnifyingglass")
                    .font(.system(size: 17, weight: .regular))
                    .foregroundStyle(Theme.muted)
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
                            .tint(Theme.text)
                    } else {
                        Image(systemName: "plus")
                            .font(.system(size: 16, weight: .regular))
                            .foregroundStyle(model.connection.isReady ? Theme.text : Theme.faint)
                    }
                }
                .frame(width: 30, height: 30)
                .background(Theme.raise, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
                .frame(width: 44, height: 44)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .disabled(!model.connection.isReady || isCreatingChat)
            .accessibilityIdentifier("chats.new")
            .accessibilityLabel(isCreatingChat ? "正在新建对话" : "新建对话")
        }
        .padding(.leading, 20)
        .padding(.trailing, 8)
        .frame(height: 52)
    }

    private var searchBar: some View {
        HStack(spacing: 8) {
            Image(systemName: "magnifyingglass")
                .font(.system(size: 13))
                .foregroundStyle(Theme.faint)

            TextField("搜索项目、Bot、会话", text: $searchText)
                .font(Theme.text(12))
                .foregroundStyle(Theme.text)
                .tint(Theme.text)
                .textFieldStyle(.plain)
                .submitLabel(.search)
                .focused($searchFocused)
                .accessibilityIdentifier("chats.search.field")
                .accessibilityLabel("搜索项目、Bot、会话")

            if !searchText.isEmpty {
                Button {
                    searchText = ""
                } label: {
                    Image(systemName: "xmark.circle.fill")
                        .font(.system(size: 13))
                        .foregroundStyle(Theme.faint)
                        .frame(width: 28, height: 28)
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityIdentifier("chats.search.clear")
                .accessibilityLabel("清除搜索")
            }
        }
        .padding(.leading, 12)
        .padding(.trailing, searchText.isEmpty ? 12 : 4)
        .frame(height: 36)
        .background(Theme.surface, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
        .overlay {
            RoundedRectangle(cornerRadius: 10, style: .continuous)
                .strokeBorder(Theme.line, lineWidth: 1)
        }
        .padding(.horizontal, 16)
        .frame(height: 52)
    }

    private var filterBar: some View {
        GeometryReader { proxy in
            let available = max(proxy.size.width - 32, 1)
            let segmentWidth = max((available - 6) / CGFloat(max(model.filters.count, 1)), 88)

            ScrollView(.horizontal, showsIndicators: false) {
                HStack(spacing: 0) {
                    ForEach(model.filters) { candidate in
                        filterSegment(candidate)
                            .frame(width: segmentWidth, height: 26)
                    }
                }
                .padding(3)
                .background(Theme.raise, in: RoundedRectangle(cornerRadius: 9, style: .continuous))
                .padding(.horizontal, 16)
            }
        }
        .frame(height: 44)
    }

    private func filterSegment(_ candidate: ChatFilter) -> some View {
        let isOn = effectiveFilter.id == candidate.id
        let count = model.count(for: candidate)

        return Button {
            withAnimation(.easeOut(duration: 0.16)) {
                filter = candidate
            }
        } label: {
            HStack(spacing: 4) {
                Text(candidate.label)
                    .lineLimit(1)

                Text("\(count)")
                    .font(Theme.mono(10))
                    .opacity(0.7)
            }
            .font(Theme.text(12, weight: isOn ? .semibold : .regular))
            .foregroundStyle(isOn ? Theme.text : Theme.muted)
            .frame(maxWidth: .infinity, maxHeight: .infinity)
            .background {
                if isOn {
                    RoundedRectangle(cornerRadius: 7, style: .continuous)
                        .fill(Theme.field)
                }
            }
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier(candidate.accessibilityID)
        .accessibilityLabel("\(candidate.label)，\(count) 个对话")
        .accessibilityAddTraits(isOn ? .isSelected : [])
    }

    // MARK: - Cards

    private func chatRows(_ chats: [ChatSummary]) -> some View {
        VStack(spacing: 0) {
            ForEach(chats) { chat in
                HStack(spacing: 2) {
                    NavigationLink(value: AppRoute.chat(chat.id)) {
                        chatRow(chat)
                    }
                    .buttonStyle(.plain)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .accessibilityIdentifier("chats.row.\(chat.id)")

                    chatRowMenu(chat)
                }
                .padding(.horizontal, 12)
                .frame(minHeight: 68)
                .background(
                    needsAttention(chat) ? Theme.selectedRow : Color.clear,
                    in: RoundedRectangle(cornerRadius: 10, style: .continuous)
                )
                .padding(.horizontal, 16)
            }
        }
    }

    private func chatRow(_ chat: ChatSummary) -> some View {
        HStack(alignment: .center, spacing: 8) {
            VStack(alignment: .leading, spacing: 3) {
                HStack(spacing: 6) {
                    Text(chat.title)
                        .font(Theme.text(13, weight: .medium))
                        .foregroundStyle(Theme.text)
                        .lineLimit(1)

                    if chat.deletedRemotely {
                        RemoteDeletedTag()
                    }
                }

                Text(chat.preview)
                    .font(Theme.text(11))
                    .foregroundStyle(Theme.faint)
                    .lineLimit(1)
            }

            Spacer(minLength: 6)

            HStack(spacing: 5) {
                if needsAttention(chat), !isWaitingForHost(chat) {
                    Circle()
                        .fill(Theme.signal)
                        .frame(width: 5, height: 5)
                } else if isWaitingForHost(chat) {
                    Image(systemName: "clock")
                        .font(.system(size: 9))
                        .foregroundStyle(Theme.faint)
                }

                Text(relativeTime(chat))
                    .font(Theme.mono(11))
                    .foregroundStyle(Theme.faint)
                    .lineLimit(1)
            }
            .fixedSize(horizontal: true, vertical: false)
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .contentShape(Rectangle())
        .accessibilityElement(children: .ignore)
        .accessibilityLabel(rowLabel(for: chat))
    }

    private func needsAttention(_ chat: ChatSummary) -> Bool {
        guard !chat.deletedRemotely else { return false }
        return chat.needsAnswer || chat.needsApproval || chat.status == .running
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
                .font(.system(size: 14, weight: .medium))
                .foregroundStyle(Theme.faint)
                .frame(width: 32, height: 44)
                .contentShape(Rectangle())
        }
        .accessibilityIdentifier("chats.row.menu.\(chat.id)")
        .accessibilityLabel("对话操作")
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

    @ViewBuilder
    private var emptyContent: some View {
        if model.visibleChats(searchText: "", filter: .allChats).isEmpty && model.botProjects.isEmpty {
            if model.connection.isReady {
                noChatsState
            } else {
                disconnectedState
            }
        } else if !searchText.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
            emptyListState(
                icon: "magnifyingglass",
                title: "没有匹配的对话",
                detail: "换个词，或清除搜索看全部。",
                actionTitle: "清除搜索",
                action: {
                    searchText = ""
                    searchFocused = false
                }
            )
            .accessibilityIdentifier("chats.empty.search")
        } else if !model.connection.isReady {
            disconnectedState
        } else if effectiveFilter.kind == .bots {
            emptyListState(
                icon: "sparkles",
                title: "还没有 Bot",
                detail: "在 Mac 的 Bot 页面创建后，会同步到这里。"
            )
            .accessibilityIdentifier("chats.empty.bots")
        } else if let project = effectiveFilter.project, !project.isEmpty {
            emptyListState(
                icon: "bubble.left",
                title: "这个项目还没有对话",
                detail: "新建的对话会继承当前项目和机器。",
                actionTitle: isCreatingChat ? "正在新建…" : "新建对话",
                action: createChatPressed
            )
            .accessibilityIdentifier("chats.empty.project")
        } else {
            emptyState
        }
    }

    private var emptyState: some View {
        emptyListState(
            icon: "magnifyingglass",
            title: "没有匹配的对话",
            detail: "换个筛选，或新建一个对话。"
        )
        .accessibilityIdentifier("chats.empty")
    }

    private func emptyListState(
        icon: String,
        title: String,
        detail: String,
        actionTitle: String? = nil,
        action: (() -> Void)? = nil
    ) -> some View {
        VStack(spacing: 8) {
            Image(systemName: icon)
                .font(.system(size: 22, weight: .light))
                .foregroundStyle(Theme.faint)

            Text(title)
                .font(Theme.text(13, weight: .medium))
                .foregroundStyle(Theme.text)

            Text(detail)
                .font(Theme.text(12))
                .foregroundStyle(Theme.faint)
                .multilineTextAlignment(.center)
                .fixedSize(horizontal: false, vertical: true)
                .padding(.horizontal, 32)

            if let actionTitle, let action {
                Button(action: action) {
                    Text(actionTitle)
                        .font(Theme.text(13, weight: .semibold))
                        .foregroundStyle(Theme.text)
                        .padding(.horizontal, 14)
                        .frame(minHeight: 38)
                        .background(Theme.raise, in: RoundedRectangle(cornerRadius: 9, style: .continuous))
                        .overlay {
                            RoundedRectangle(cornerRadius: 9, style: .continuous)
                                .strokeBorder(Theme.line, lineWidth: 1)
                        }
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .disabled(isCreatingChat)
                .padding(.top, 2)
            }
        }
        .frame(maxWidth: .infinity)
        .padding(.top, 56)
        .accessibilityElement(children: .contain)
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
                    .foregroundStyle(Theme.onPrimary)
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
                            .tint(Theme.onPrimary)
                    }
                    Text(isCreatingChat ? "正在新建…" : "新建对话")
                        .font(Theme.text(14, weight: .semibold))
                }
                .foregroundStyle(Theme.onPrimary)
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

    /// A project's chats belong to the project's host. Only a projectless
    /// chat asks: one host keeps the one-tap flow; more than one opens the
    /// picker with the last-used host first (spec 11.1).
    private func createChatPressed() {
        guard !isCreatingChat, model.connection.isReady else { return }
        let projectID = effectiveFilter.project ?? ""
        if !projectID.isEmpty || model.newChatHostOptions.isEmpty {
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
