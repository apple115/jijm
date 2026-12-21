import SwiftUI

/// The phone's one list. Chat holds every project's conversations newest
/// first, Activity holds what a person still owes attention to — waiting
/// prompts, new replies and running work — and Bot lists the project bots.
/// Project is a label on a row here, not a switch that hides the rest of the
/// work.
struct ChatsView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    let onOpenChat: (String) -> Void
    let onOpenBot: (String) -> Void
    let onOpenSettings: () -> Void
    var onOpenScreenCast: (() -> Void)? = nil
    var onOpenProjectGit: ((ChatFilter) -> Void)? = nil

    private enum Tab: Hashable {
        case chat, activity, bots
    }

    @State private var tab: Tab = .chat
    @State private var searchText = ""
    @State private var searchOpen = false
    @State private var showArchived = false
    @State private var showHomeActions = false
    @State private var showBotAvatars = false
    @State private var chatPendingDelete: ChatSummary?
    @State private var newChatPickerShown = false
    @State private var isCreatingChat = false
    @FocusState private var searchFocused: Bool

    var body: some View {
        VStack(spacing: 0) {
            header
            if showsOfflineBanner {
                offlineBanner
            }
            if searchActive {
                searchBar
            }
            ScrollView {
                LazyVStack(spacing: 0) {
                    switch tab {
                    case .chat:
                        chatList
                    case .activity:
                        activityList
                    case .bots:
                        botList
                    }
                }
                .padding(.bottom, 12)
                .animation(
                    ListExitMotion.animation(reduceMotion: reduceMotion),
                    value: listMembershipKey
                )
            }
            .scrollDismissesKeyboard(.interactively)
            // The dock floats over the list, so the last row keeps clear of it.
            .contentMargins(.bottom, 92, for: .scrollContent)
        }
        .overlay(alignment: .bottom) {
            // The undo bar sits in the same floating stack as the dock, so an
            // archive made from a chat is undone from the list it came back
            // to without covering a row.
            VStack(spacing: 8) {
                if let undo = model.undoText {
                    UndoBar(text: undo) {
                        model.runUndo()
                    } onDismiss: {
                        model.dismissUndo()
                    }
                    .transition(.move(edge: .bottom).combined(with: .opacity))
                }
                bottomBar
            }
            .animation(.easeOut(duration: 0.18), value: model.undoText)
        }
        .ignoresSafeArea(.container, edges: .bottom)
        .background(Theme.background.ignoresSafeArea())
        .toolbar(.hidden, for: .navigationBar)
        .overlay {
            homeActions
        }
        .sheet(isPresented: $showBotAvatars) {
            BotAvatarGallery()
        }
        .confirmationDialog("新建对话", isPresented: $newChatPickerShown, titleVisibility: .visible) {
            newChatChoices
        } message: {
            Text("对话会跟着项目走，之后不能换项目。")
        }
        .onChange(of: searchOpen) { _, open in
            guard open else {
                searchFocused = false
                return
            }
            // The field only exists once the bar is drawn, so focus follows
            // the next run loop instead of the tap.
            Task { @MainActor in
                try? await Task.sleep(for: .milliseconds(30))
                guard searchOpen else { return }
                searchFocused = true
            }
        }
        .onDisappear {
            showHomeActions = false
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
                _ = withAnimation(ListExitMotion.animation(reduceMotion: reduceMotion)) {
                    model.deleteChat(id: chat.id)
                }
            }
            .accessibilityIdentifier("chats.delete.confirm")
            Button("取消", role: .cancel) { chatPendingDelete = nil }
        } message: { _ in
            Text("删除后无法恢复，对话会从所有设备移除。")
        }
    }

    // MARK: - Lists

    @ViewBuilder
    private var chatList: some View {
        ForEach(visibleChats) { chat in
            chatButton(chat)
        }
        if visibleChats.isEmpty {
            emptyChatState
        }
    }

    @ViewBuilder
    private var activityList: some View {
        let activity = activityRows
        if activity.isEmpty {
            emptyActivityState
        } else {
            ForEach(ChatActivityGroup.allCases, id: \.self) { group in
                let rows = activity.rows(in: group)
                if group != .running || !rows.isEmpty {
                    activitySection(group, rows: rows)
                }
            }
        }
    }

    @ViewBuilder
    private func activitySection(_ group: ChatActivityGroup, rows: [ChatActivityRow]) -> some View {
        HStack(spacing: 5) {
            Text(group.title)
                .font(Theme.text(12, weight: .semibold))
                .foregroundStyle(Theme.muted)
            Text("\(rows.count)")
                .font(Theme.mono(11))
                .foregroundStyle(Theme.faint)
            Spacer(minLength: 8)
            if group == .updates {
                if rows.isEmpty {
                    Text("全部已看")
                        .font(Theme.text(11.5))
                        .foregroundStyle(Theme.faint)
                } else {
                    Button {
                        Task { await model.markAllActivitySeen() }
                    } label: {
                        Text("全部已看")
                            .font(Theme.text(12, weight: .medium))
                            .foregroundStyle(Theme.muted)
                            .padding(.horizontal, 8)
                            .frame(minHeight: 32)
                            .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                    .accessibilityIdentifier("chats.activity.seenAll")
                }
            }
        }
        .padding(.horizontal, 20)
        .padding(.top, 14)
        .padding(.bottom, 4)
        .accessibilityElement(children: .contain)
        .accessibilityIdentifier("chats.activity.group." + group.key)

        if let hint = group.emptyHint, rows.isEmpty {
            Text(hint)
                .font(Theme.text(12.5))
                .foregroundStyle(Theme.faint)
                .padding(.horizontal, 20)
                .padding(.vertical, 8)
        } else {
            ForEach(rows) { row in
                activityRow(row)
            }
        }
    }

    private func activityRow(_ row: ChatActivityRow) -> some View {
        let chat = row.chat
        let mark = row.mark
        return Button {
            openActivityRow(row)
        } label: {
            VStack(alignment: .leading, spacing: 4) {
                HStack(alignment: .center, spacing: 6) {
                    Text(chat.title)
                        .font(.callout.weight(.medium))
                        .foregroundStyle(Theme.text)
                        .lineLimit(1)
                    Spacer(minLength: 6)
                    Text(relativeTime(chat))
                        .font(Theme.mono(11))
                        .foregroundStyle(Theme.faint)
                        .lineLimit(1)
                        .fixedSize(horizontal: true, vertical: false)
                    if mark.isRing {
                        Circle()
                            .strokeBorder(mark.color, lineWidth: 1.2)
                            .frame(width: 7, height: 7)
                            .accessibilityHidden(true)
                    } else {
                        Circle()
                            .fill(mark.color)
                            .frame(width: 7, height: 7)
                            .accessibilityHidden(true)
                    }
                }
                Text(row.preview)
                    .font(.footnote)
                    .foregroundStyle(Theme.muted)
                    .lineLimit(2)
                    .multilineTextAlignment(.leading)
            }
            .padding(.horizontal, 20)
            .padding(.vertical, 10)
            .frame(maxWidth: .infinity, minHeight: 60, alignment: .leading)
            .contentShape(Rectangle())
        }
        .buttonStyle(ChatRowPressStyle(reduceMotion: reduceMotion))
        .contextMenu { chatContextMenu(chat) }
        .accessibilityElement(children: .ignore)
        .accessibilityIdentifier("chats.activity.row.\(chat.id)")
        .accessibilityLabel(activityRowLabel(row))
    }

    private func openActivityRow(_ row: ChatActivityRow) {
        let chat = row.chat
        if model.isChatUnread(chat.id) {
            Task { await model.markChatRead(chat.id) }
        }
        if let bot = model.botProjects.first(where: { $0.botChatID == chat.id }) {
            onOpenBot(bot.id)
        } else {
            onOpenChat(chat.id)
        }
    }

    private func activityRowLabel(_ row: ChatActivityRow) -> String {
        let chat = row.chat
        var parts = [chat.title]
        if !chat.project.isEmpty { parts.append(chat.project) }
        if let attention = chat.attentionLabel {
            parts.append(attention)
        } else if row.group == .running {
            parts.append("运行中")
        } else if row.group == .updates {
            parts.append("新回复")
        } else {
            parts.append("需要你处理")
        }
        parts.append(row.preview)
        parts.append(relativeTime(chat))
        if isWaitingForHost(chat) { parts.append("等待 host") }
        if isAsleepRow(chat) { parts.append("引擎已休眠，发送后自动恢复") }
        return parts.joined(separator: "，")
    }

    @ViewBuilder
    private var botList: some View {
        ForEach(visibleBots) { project in
            Button {
                onOpenBot(project.id)
            } label: {
                botRow(project)
            }
            .buttonStyle(.plain)
            .accessibilityIdentifier("chats.bot.\(project.botChatID)")
            .padding(.horizontal, 12)
        }
        if visibleBots.isEmpty {
            emptyBotState
        }
    }

    private func chatButton(_ chat: ChatSummary) -> some View {
        Button {
            onOpenChat(chat.id)
        } label: {
            chatRow(chat)
                .padding(.horizontal, 16)
        }
        .buttonStyle(ChatRowPressStyle(reduceMotion: reduceMotion))
        .contextMenu { chatContextMenu(chat) }
        .accessibilityIdentifier("chats.row.\(chat.id)")
    }

    @ViewBuilder
    private func chatContextMenu(_ chat: ChatSummary) -> some View {
        if chat.replyAttention != nil {
            Button {
                model.resolveReply(chat)
            } label: {
                Label("标为已处理", systemImage: "checkmark.circle")
            }
            Divider()
        }
        let muted = model.mutedChatIDs.contains(chat.id)
        Button {
            model.toggleChatMuted(chat.id)
        } label: {
            Label(muted ? "取消静音" : "静音", systemImage: muted ? "bell" : "bell.slash")
        }
        Button {
            withAnimation(ListExitMotion.animation(reduceMotion: reduceMotion)) {
                if chat.archivedAt == 0 {
                    // The archive offers its undo on the list itself, the
                    // way the desktop sidebar does.
                    model.archiveChat(id: chat.id)
                } else {
                    model.setChatArchived(id: chat.id, archived: false)
                }
            }
        } label: {
            Label(archiveRowLabel(chat), systemImage: "archivebox")
        }
        Divider()
        Button(role: .destructive) {
            chatPendingDelete = chat
        } label: {
            Label("删除对话", systemImage: "trash")
        }
    }

    private func archiveRowLabel(_ chat: ChatSummary) -> String {
        if chat.archivedAt > 0 { return "恢复对话" }
        if let status = model.chatArchiveStatus(id: chat.id) {
            return "归档对话（\(status)）"
        }
        return "归档对话"
    }

    private func chatRow(_ chat: ChatSummary) -> some View {
        let status = rowStatus(for: chat)
        let asleep = isAsleepRow(chat)
        let attention = chat.attentionLabel
        // Only a state worth a glance draws a mark: running, blocked, the
        // states that wait on the person, and a new reply. A new reply is a
        // hollow tertiary ring instead of a solid blue dot. It trails the
        // time at the row's right edge, so an idle or sleeping row gives its
        // title the full width; the sleeping row's lighter ink below says the
        // rest.
        let showsMark = status.color != Theme.idleDot
        return HStack(alignment: .center, spacing: 11) {
            VStack(alignment: .leading, spacing: 4) {
                Text(chat.title)
                    .font(.callout.weight(.medium))
                    .foregroundStyle(asleep ? Theme.text.opacity(0.62) : Theme.text)
                    .lineLimit(1)

                HStack(spacing: 0) {
                    if !chat.project.isEmpty {
                        Text(chat.project)
                            .font(.footnote.weight(.medium))
                            .foregroundStyle(asleep ? Theme.muted.opacity(0.7) : Theme.muted)
                        Text(" · ")
                            .font(.footnote)
                            .foregroundStyle(Theme.faint)
                    }
                    if let attention {
                        Text(attention)
                            .font(.footnote.weight(.semibold))
                            .foregroundStyle(attentionTint(attention))
                        Text(" ")
                            .font(.footnote)
                    }
                    Text(chat.rowPreviewText)
                        .font(.footnote)
                        .foregroundStyle(asleep ? Theme.muted.opacity(0.7) : Theme.muted)
                }
                .lineLimit(1)
            }

            Spacer(minLength: 6)

            HStack(spacing: 5) {
                if isWaitingForHost(chat) {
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

            if showsMark {
                if status.ring {
                    Circle()
                        .strokeBorder(status.color, lineWidth: 1.2)
                        .frame(width: 7, height: 7)
                } else {
                    Circle()
                        .fill(status.color)
                        .frame(width: attention != nil ? 8 : 7, height: attention != nil ? 8 : 7)
                }
            }
        }
        .frame(maxWidth: .infinity, minHeight: 62, alignment: .leading)
        .contentShape(Rectangle())
        .animation(reduceMotion ? nil : .easeOut(duration: 0.18), value: asleep)
        .accessibilityElement(children: .ignore)
        .accessibilityLabel(rowLabel(for: chat))
    }

    private func botRow(_ project: BotProject) -> some View {
        let chat = model.chat(id: project.botChatID)
        let phase = botPhase(project, chat: chat)
        let newReply = phase == .idle && chat?.unread == true
        let summary = chat?.preview ?? ""
        return HStack(spacing: 13) {
            PhoneBotAvatar(
                variant: .matching(project.botChatID),
                phase: phase,
                size: 46,
                glyphSize: 33
            )

            VStack(alignment: .leading, spacing: 4) {
                HStack(spacing: 6) {
                    Text(project.botName)
                        .font(.callout.weight(.semibold))
                        .foregroundStyle(Theme.text)
                        .lineLimit(1)
                    if newReply {
                        NewReplyTag()
                    } else {
                        MutedTag(phase: phase)
                    }
                    Spacer(minLength: 0)
                }

                let detail = [project.projectName, summary]
                    .filter { !$0.isEmpty }
                    .joined(separator: " · ")
                if !detail.isEmpty {
                    Text(detail)
                        .font(.footnote)
                        .foregroundStyle(Theme.muted)
                        .lineLimit(1)
                }
            }

            if let chat, chat.updatedMS > 0 {
                Text(relativeTime(chat))
                    .font(Theme.mono(11))
                    .foregroundStyle(Theme.faint)
                    .fixedSize()
            }
        }
        .frame(maxWidth: .infinity, minHeight: 70, alignment: .leading)
        .contentShape(Rectangle())
        .accessibilityElement(children: .ignore)
        .accessibilityLabel(
            [project.botName, newReply ? "新回复" : phase.label, project.projectName, summary]
                .filter { !$0.isEmpty }
                .joined(separator: "，")
        )
    }

    // MARK: - Header

    private var title: String {
        switch tab {
        case .chat: return "Chat"
        case .activity: return "Activity"
        case .bots: return "Bot"
        }
    }

    private var header: some View {
        HStack(spacing: 2) {
            Text(title)
                .font(Theme.text(27, weight: .bold))
                .foregroundStyle(Theme.text)
                .lineLimit(1)
                .accessibilityAddTraits(.isHeader)
                .accessibilityIdentifier("chats.title")

            if !model.connection.isReady, model.pairing != nil || !model.chats.isEmpty {
                Button {
                    model.connect()
                } label: {
                    Image(systemName: "exclamationmark.circle.fill")
                        .font(.system(size: 15, weight: .medium))
                        .foregroundStyle(Theme.warn)
                        .frame(width: 36, height: 36)
                        .contentShape(Circle())
                }
                .buttonStyle(.plain)
                .accessibilityIdentifier("chats.offline.indicator")
                .accessibilityLabel(model.offlineBannerText)
                .accessibilityHint("点按重新连接")
            }

            Spacer(minLength: 4)

            HStack(spacing: 0) {
            Button {
                withAnimation(reduceMotion ? nil : .easeOut(duration: 0.16)) {
                    searchOpen.toggle()
                    if !searchOpen { searchText = "" }
                }
            } label: {
                Image(systemName: "magnifyingglass")
                    .frame(width: 42, height: 44)
                    .contentShape(Rectangle())
            }
            .accessibilityLabel("搜索")
            .accessibilityIdentifier("chats.search")

            Button { setHomeActions(true) } label: {
                Image(systemName: "ellipsis")
                    .frame(width: 42, height: 44)
                    .contentShape(Rectangle())
            }
            .accessibilityLabel("更多")
            .accessibilityIdentifier("chats.more")

            Button {
                if tab == .bots {
                    createBot()
                } else if projectFilters.count == 1, let only = projectFilters.first {
                    createChat(projectID: only.project)
                } else {
                    newChatPickerShown = true
                }
            } label: {
                Group {
                    if isCreatingChat {
                        ProgressView().controlSize(.small)
                    } else {
                        Image(systemName: "plus")
                    }
                }
                .frame(width: 42, height: 44)
                .contentShape(Rectangle())
            }
            .disabled(isCreatingChat)
            .accessibilityIdentifier("chats.new")
            .accessibilityLabel(tab == .bots ? "新建 Bot" : "新建对话")
            }
            .jijmFloatingSurface(in: Capsule())
            .jijmGlassGroup()
        }
        .padding(.leading, 20)
        .padding(.trailing, 12)
        .padding(.top, 4)
        .padding(.bottom, 2)
    }

    private var searchActive: Bool {
        searchOpen || !searchText.isEmpty
    }

    private var searchBar: some View {
        HStack(spacing: 8) {
            Image(systemName: "magnifyingglass")
                .font(.system(size: 13))
                .foregroundStyle(Theme.faint)

            TextField(tab == .bots ? "搜索 Bot" : "搜索会话或项目", text: $searchText)
                .font(Theme.text(13))
                .foregroundStyle(Theme.text)
                .tint(Theme.text)
                .textFieldStyle(.plain)
                .submitLabel(.search)
                .focused($searchFocused)
                .accessibilityIdentifier("chats.search.field")

            Button {
                withAnimation(reduceMotion ? nil : .easeOut(duration: 0.16)) {
                    searchText = ""
                    searchOpen = false
                }
            } label: {
                Image(systemName: "xmark.circle.fill")
                    .font(.system(size: 14))
                    .foregroundStyle(Theme.faint)
                    .frame(width: 30, height: 30)
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityLabel("清除搜索")
        }
        .padding(.leading, 12)
        .padding(.trailing, 6)
        .frame(height: 40)
        .background(Theme.raise, in: RoundedRectangle(cornerRadius: 12, style: .continuous))
        .padding(.horizontal, 16)
        .padding(.bottom, 8)
    }

    // MARK: - Bottom bar

    private var bottomBar: some View {
        HStack(spacing: 10) {
            Button {
                select(.bots)
            } label: {
                HStack(spacing: 7) {
                    BotDockGlyph(active: tab == .bots)
                    Text("Bot")
                        .font(Theme.text(16, weight: tab == .bots ? .semibold : .regular))
                }
                .foregroundStyle(tab == .bots ? Theme.onPrimary : Theme.text)
                .frame(height: 44)
                .frame(maxWidth: .infinity)
                .background {
                    if tab == .bots {
                        Capsule().fill(Theme.text)
                    }
                }
                .contentShape(Capsule())
            }
            .frame(width: 96)
            .jijmFloatingSurface(in: Capsule(), interactive: true)
            .accessibilityIdentifier("chats.tab.bot")
            .accessibilityLabel("Bot")
            .accessibilityAddTraits(tab == .bots ? .isSelected : [])

            HStack(spacing: 0) {
                dockSegment(.chat, label: "Chat", count: nil)
                dockSegment(.activity, label: "Activity", count: model.phoneActivity.needsCount)
            }
            .padding(4)
            .jijmFloatingSurface(in: Capsule())
        }
        .jijmGlassGroup()
        .padding(.horizontal, 16)
        .padding(.top, 6)
        .padding(.bottom, 20)
        .buttonStyle(.plain)
    }

    private func dockSegment(_ target: Tab, label: String, count: Int?) -> some View {
        let isOn = tab == target
        return Button {
            select(target)
        } label: {
            HStack(spacing: 5) {
                Text(label)
                    .font(Theme.text(16, weight: isOn ? .semibold : .regular))
                    .lineLimit(1)
                    .minimumScaleFactor(0.85)
                if let count, count > 0 {
                    Text("\(count)")
                        .font(Theme.mono(12, weight: .medium))
                        .foregroundStyle(Theme.onPrimary)
                        .padding(.horizontal, 5)
                        .frame(minWidth: 19, minHeight: 19)
                        .background(Theme.warn, in: Capsule())
                }
            }
            .foregroundStyle(isOn ? Theme.onPrimary : Theme.muted)
            .frame(maxWidth: .infinity, minHeight: 44)
            .background {
                if isOn {
                    Capsule().fill(Theme.text)
                }
            }
            .contentShape(Capsule())
        }
        .frame(maxWidth: .infinity)
        .accessibilityIdentifier("chats.tab." + (target == .chat ? "chat" : "activity"))
        .accessibilityLabel(count.flatMap { $0 > 0 ? "\(label)，\($0) 个待你处理" : nil } ?? label)
        .accessibilityAddTraits(isOn ? .isSelected : [])
    }

    private func select(_ next: Tab) {
        guard tab != next else { return }
        Haptics.selection()
        withAnimation(reduceMotion ? nil : .easeOut(duration: 0.18)) {
            tab = next
        }
        searchOpen = false
        searchFocused = false
    }

    // MARK: - More menu

    private var homeActions: some View {
        PhoneActionsMenu(title: "更多", isPresented: showHomeActions, onDismiss: { setHomeActions(false) }) {
            if tab == .bots {
                PhoneMenuAction(title: "头像预览", icon: "square.grid.3x3") {
                    setHomeActions(false)
                    showBotAvatars = true
                }
                .accessibilityIdentifier("chats.bot.avatars")
                Divider()
            }
            if let hostID = model.screenCastMenuHostID, let onOpenScreenCast {
                PhoneMenuAction(
                    title: "投屏",
                    icon: "display",
                    detail: model.screenCastUnavailableDetail(hostID: hostID)
                ) {
                    setHomeActions(false)
                    onOpenScreenCast()
                }
                .accessibilityIdentifier("chats.screenCast")
                Divider()
            }
            if let onOpenProjectGit, let only = projectFilters.first, projectFilters.count == 1 {
                Divider()
                PhoneMenuAction(title: "Git · \(only.label)", icon: "arrow.triangle.branch") {
                    setHomeActions(false)
                    onOpenProjectGit(only)
                }
                .accessibilityIdentifier("chats.git")
            }
            Divider()
            PhoneMenuAction(
                title: showArchived ? "隐藏已归档" : "显示已归档",
                icon: "archivebox"
            ) {
                setHomeActions(false)
                withAnimation(reduceMotion ? nil : .easeOut(duration: 0.18)) {
                    showArchived.toggle()
                }
            }
            .accessibilityIdentifier("chats.archivedToggle")
            Divider()
            PhoneMenuAction(title: "设置", icon: "gearshape") {
                setHomeActions(false)
                onOpenSettings()
            }
            .accessibilityIdentifier("chats.settings")
        }
    }

    private func setHomeActions(_ shown: Bool) {
        withAnimation(PhoneActionsMenuMotion.animation(reduceMotion: reduceMotion)) {
            showHomeActions = shown
        }
    }

    // MARK: - New-chat choices

    @ViewBuilder
    private var newChatChoices: some View {
        ForEach(projectFilters) { project in
            Button(project.label) { createChat(projectID: project.project) }
                .accessibilityIdentifier("chats.newChat." + project.id)
        }
        Button("不关联项目") { createChat(projectID: nil) }
            .accessibilityIdentifier("chats.newChat.loose")
        Button("取消", role: .cancel) {}
    }

    // MARK: - Data

    private var projectIDs: [String] {
        var seen: Set<String> = []
        var result: [String] = []
        for project in model.projects where !project.id.isEmpty && project.id != "local" {
            if seen.insert(project.id).inserted { result.append(project.id) }
        }
        return result
    }

    private var projectFilters: [ChatFilter] {
        model.filters.filter { $0.kind == .projects }
    }

    private var visibleChats: [ChatSummary] {
        model.visibleChats(searchText: searchText, filter: .allChats)
            .filter { showArchived || $0.archivedAt == 0 }
    }

    /// The Activity inbox reads the model's live groups; search keeps any
    /// row whose chat or Activity preview matches, like the chat list does.
    private var activityRows: PhoneActivity {
        let all = model.phoneActivity
        let needle = searchText.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !needle.isEmpty else { return all }
        func keep(_ rows: [ChatActivityRow]) -> [ChatActivityRow] {
            rows.filter {
                matchesSearch($0.chat) || $0.preview.localizedCaseInsensitiveContains(needle)
            }
        }
        return PhoneActivity(
            needsYou: keep(all.needsYou),
            updates: keep(all.updates),
            running: keep(all.running)
        )
    }

    private func matchesSearch(_ chat: ChatSummary) -> Bool {
        let needle = searchText.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !needle.isEmpty else { return true }
        return chat.title.localizedCaseInsensitiveContains(needle)
            || chat.project.localizedCaseInsensitiveContains(needle)
            || chat.preview.localizedCaseInsensitiveContains(needle)
    }

    private var visibleBots: [BotProject] {
        model.visibleBots(searchText: searchText)
    }

    private var listMembershipKey: [String] {
        switch tab {
        case .chat:
            return visibleChats.map { "\($0.id):\($0.unread):\($0.attentionLabel ?? ""):\($0.status.rawValue)" }
        case .activity:
            let activity = activityRows
            return activity.needsYou.map { "needs:\($0.id):\($0.preview)" }
                + activity.updates.map { "updates:\($0.id):\($0.preview)" }
                + activity.running.map { "running:\($0.id):\($0.preview)" }
        case .bots:
            return visibleBots.map(\.botChatID)
        }
    }

    private var showsOfflineBanner: Bool {
        !model.connection.isReady && !model.chats.isEmpty
    }

    // MARK: - Row state

    private struct RowStatus {
        let title: String?
        let color: Color
        var ring = false
    }

    private func rowStatus(for chat: ChatSummary) -> RowStatus {
        if let attention = chat.attentionLabel {
            return RowStatus(title: attention, color: attentionTint(attention))
        }
        if isRunning(chat) {
            return RowStatus(title: "运行中", color: Theme.ok)
        }
        if model.isChatUnread(chat.id) {
            // A new reply is a quiet hollow ring, not the old solid blue dot.
            return RowStatus(title: "新回复", color: Theme.faint, ring: true)
        }
        return RowStatus(title: nil, color: Theme.idleDot)
    }

    private func isRunning(_ chat: ChatSummary) -> Bool {
        chat.status == .running || chat.turnRunning == true || model.loadedChatTurnRunning(chat.id)
    }

    private func attentionTint(_ label: String) -> Color {
        label == "待回复" ? Theme.danger : Theme.warn
    }

    /// A row whose engine the host reclaimed reads quieter: no trailing
    /// mark (see chatRow) and lighter ink. Only a resting row does — anything
    /// waiting on a person, running, blocked or a new reply keeps full
    /// strength.
    private func isAsleepRow(_ chat: ChatSummary) -> Bool {
        guard chat.hibernated, !isWaitingForHost(chat), chat.activityRank == 4, !isRunning(chat) else { return false }
        return !model.isChatUnread(chat.id) && chat.attentionLabel == nil
    }

    private func isWaitingForHost(_ chat: ChatSummary) -> Bool {
        !chat.hostID.isEmpty && !chat.hostOnline
    }

    private func rowLabel(for chat: ChatSummary) -> String {
        var parts = [chat.title]
        if !chat.project.isEmpty { parts.append(chat.project) }
        if !chat.hostName.isEmpty { parts.append("host \(chat.hostName)") }
        if isWaitingForHost(chat) { parts.append("等待 host") }
        if let status = rowStatus(for: chat).title { parts.append(status) }
        parts.append(chat.rowPreviewText)
        parts.append(relativeTime(chat))
        if isAsleepRow(chat) { parts.append("引擎已休眠，发送后自动恢复") }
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

    private func botPhase(_ bot: BotProject, chat: ChatSummary?) -> PhoneBotPhase {
        PhoneBotPhase.resolved(
            online: model.connection.isReady,
            chat: chat,
            running: chat?.status == .running
        )
    }

    // MARK: - Empty states

    private var emptyChatState: some View {
        VStack(spacing: 10) {
            Image(systemName: "bubble.left.and.bubble.right")
                .font(.system(size: 24, weight: .light))
                .foregroundStyle(Theme.faint)
            Text(searchText.isEmpty ? "还没有对话" : "没有匹配的对话")
                .font(Theme.text(15, weight: .medium))
                .foregroundStyle(Theme.text)
            Text(searchText.isEmpty ? "新建一个对话，让编排器开始处理任务。" : "换个词，或清除搜索看全部。")
                .font(Theme.text(12.5))
                .foregroundStyle(Theme.faint)
                .multilineTextAlignment(.center)
                .fixedSize(horizontal: false, vertical: true)
                .padding(.horizontal, 32)
            Button {
                if searchText.isEmpty {
                    newChatPickerShown = true
                } else {
                    searchText = ""
                }
            } label: {
                Text(searchText.isEmpty ? "新建对话" : "清除搜索")
                    .font(Theme.text(14, weight: .semibold))
                    .foregroundStyle(Theme.onPrimary)
                    .padding(.horizontal, 18)
                    .frame(minHeight: 44)
                    .background(Theme.text, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .padding(.top, 4)
        }
        .frame(maxWidth: .infinity)
        .padding(.top, 48)
        .accessibilityIdentifier("chats.none")
    }

    private var emptyActivityState: some View {
        let searching = !searchText.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
        return VStack(spacing: 10) {
            Image(systemName: searching ? "magnifyingglass" : "checkmark.circle")
                .font(.system(size: 24, weight: .light))
                .foregroundStyle(searching ? Theme.faint : Theme.ok)
            Text(searching ? "没有匹配的动态" : "都处理好了")
                .font(Theme.text(15, weight: .medium))
                .foregroundStyle(Theme.text)
            Text(searching ? "换个词，或清除搜索看全部。" : "待你处理、新回复和正在运行的对话会出现在这里。")
                .font(Theme.text(12.5))
                .foregroundStyle(Theme.faint)
                .multilineTextAlignment(.center)
                .fixedSize(horizontal: false, vertical: true)
                .padding(.horizontal, 32)
            Button {
                if searching {
                    searchText = ""
                } else {
                    select(.chat)
                }
            } label: {
                Text(searching ? "清除搜索" : "返回 Chat")
                    .font(Theme.text(14, weight: .semibold))
                    .foregroundStyle(Theme.onPrimary)
                    .padding(.horizontal, 18)
                    .frame(minHeight: 44)
                    .background(Theme.text, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .padding(.top, 4)
        }
        .frame(maxWidth: .infinity)
        .padding(.top, 48)
        .accessibilityIdentifier("chats.activity.empty")
    }

    private var emptyBotState: some View {
        VStack(spacing: 10) {
            Image(systemName: "brain")
                .font(.system(size: 24, weight: .light))
                .foregroundStyle(Theme.faint)
            Text("还没有 Bot")
                .font(Theme.text(15, weight: .medium))
                .foregroundStyle(Theme.text)
            Text("创建后就能开始对话，随时可以在桌面端分配项目。")
                .font(Theme.text(12.5))
                .foregroundStyle(Theme.faint)
                .multilineTextAlignment(.center)
                .fixedSize(horizontal: false, vertical: true)
                .padding(.horizontal, 32)
            Button {
                createBot()
            } label: {
                Text("新建 Bot")
                    .font(Theme.text(14, weight: .semibold))
                    .foregroundStyle(Theme.onPrimary)
                    .padding(.horizontal, 18)
                    .frame(minHeight: 44)
                    .background(Theme.text, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .disabled(!model.connection.isReady || isCreatingChat)
            .padding(.top, 4)
        }
        .frame(maxWidth: .infinity)
        .padding(.top, 48)
        .accessibilityIdentifier("chats.empty.bots")
    }

    private var offlineBanner: some View {
        Button {
            model.connect()
        } label: {
            HStack(spacing: 6) {
                Image(systemName: "wifi.slash")
                    .font(.system(size: 11))
                Text(model.offlineBannerText)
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
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier("chats.offline")
        .accessibilityLabel(model.offlineBannerText)
        .accessibilityHint("点按重新连接")
    }

    // MARK: - Actions

    private func createChat(projectID: String?) {
        guard !isCreatingChat else { return }
        isCreatingChat = true
        Task {
            defer { isCreatingChat = false }
            if let chatID = await model.newChat(projectID: projectID) {
                onOpenChat(chatID)
            }
        }
    }

    private func createBot() {
        guard !isCreatingChat, model.connection.isReady else { return }
        isCreatingChat = true
        Task {
            defer { isCreatingChat = false }
            if let created = await model.createBot() {
                if let bot = model.botProjects.first(where: { $0.botChatID == created.chatID }) {
                    onOpenBot(bot.id)
                } else {
                    onOpenChat(created.chatID)
                }
            }
        }
    }
}

/// The dock's Bot glyph: the same pixel robot the rows use, tinted to read on
/// the selected capsule.
private struct BotDockGlyph: View {
    let active: Bool

    var body: some View {
        Canvas { context, size in
            let unit = size.width / 16
            func px(_ x: Int, _ y: Int, _ w: Int, _ h: Int, _ color: Color) {
                context.fill(
                    Path(CGRect(
                        x: CGFloat(x) * unit, y: CGFloat(y) * unit,
                        width: CGFloat(w) * unit, height: CGFloat(h) * unit
                    )),
                    with: .color(color)
                )
            }
            let ink: Color = active ? Theme.onPrimary : Theme.text
            px(4, 0, 2, 2, ink)
            px(10, 0, 2, 2, ink)
            px(2, 2, 12, 9, ink)
            px(1, 4, 1, 4, ink)
            px(14, 4, 1, 4, ink)
            px(4, 12, 8, 3, ink)
            let face: Color = active ? Theme.text : Theme.background
            px(3, 4, 10, 5, face)
            let eye: Color = active ? Theme.onPrimary : Theme.ok
            px(5, 5, 2, 2, eye)
            px(9, 5, 2, 2, eye)
        }
        .frame(width: 21, height: 21)
        .accessibilityHidden(true)
    }
}

private struct MutedTag: View {
    let phase: PhoneBotPhase

    var body: some View {
        Text(phase.label)
            .font(.caption2.weight(.semibold))
            .foregroundStyle(phase.tint)
            .padding(.horizontal, 6)
            .padding(.vertical, 2)
            .background(phase.surface, in: Capsule())
            .fixedSize()
    }
}

/// A bot idle with a new reply draws the same hollow ring the desktop bot row
/// uses instead of claiming it is simply idle.
private struct NewReplyTag: View {
    var body: some View {
        HStack(spacing: 3) {
            Circle()
                .strokeBorder(Theme.faint, lineWidth: 1.2)
                .frame(width: 5, height: 5)
            Text("新回复")
                .font(.caption2.weight(.semibold))
                .foregroundStyle(Theme.muted)
        }
        .fixedSize()
    }
}

private struct ChatRowPressStyle: ButtonStyle {
    let reduceMotion: Bool

    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .background(
                configuration.isPressed ? Theme.raise : Color.clear,
                in: RoundedRectangle(cornerRadius: 12, style: .continuous)
            )
            .scaleEffect(configuration.isPressed && !reduceMotion ? 0.985 : 1)
            .animation(reduceMotion ? nil : .easeOut(duration: 0.12), value: configuration.isPressed)
    }
}
