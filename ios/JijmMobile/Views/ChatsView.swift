import AudioToolbox
import SwiftUI
import UIKit

struct ChatsView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    let onOpenChat: (String) -> Void
    let onOpenBot: (String) -> Void
    let onOpenSettings: () -> Void
    var onOpenScreenCast: (() -> Void)? = nil
    var onOpenShell: (() -> Void)? = nil
    var onOpenProjectTerminal: ((String, String) -> Void)? = nil
    var onOpenProjectGit: ((ChatFilter) -> Void)? = nil
    var projectHistory: ChatFilter? = nil
    var onOpenProjectHistory: ((ChatFilter) -> Void)? = nil

    @State private var filter: ChatFilter = .bots
    @State private var pageID = ""
    @State private var showingProjectBots = false
    @State private var searchText = ""
    private var showingHistory: Bool { projectHistory != nil }
    @State private var historyFilter = HistoryFilter.all
    @State private var displayedHistoryFilter = HistoryFilter.all
    @State private var historyReveal = 1.0
    @State private var chatPendingRename: ChatSummary?
    @State private var renameDraft = ""
    @State private var previewedChatID: String?
    @State private var previewExpanded = false
    @State private var previewMenuVisible = false
    @State private var showHomeActions = false
    @State private var projectMenu: ChatFilter?
    @State private var showBotAvatars = false
    @AccessibilityFocusState private var previewFocused: Bool
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Namespace private var filterPillNamespace
    @State private var filterPillPhase: CGFloat = 0

    private static let filterSwitchDuration: Double = 0.42

    private var filterSwitchAnimation: Animation? {
        reduceMotion ? nil : .timingCurve(0.32, 0.72, 0, 1, duration: Self.filterSwitchDuration)
    }

    private func selectFilter(_ next: ChatFilter) {
        if next.kind == .bots {
            let nextShow = !showingProjectBots
            Haptics.selection()
            if reduceMotion {
                showingProjectBots = nextShow
            } else {
                withAnimation(filterSwitchAnimation) {
                    showingProjectBots = nextShow
                    filterPillPhase += 1
                }
            }
            return
        }
        guard showingProjectBots || next.id != effectiveFilter.id else { return }
        Haptics.selection()
        if reduceMotion {
            showingProjectBots = false
            filter = next
            pageID = next.id
        } else {
            withAnimation(filterSwitchAnimation) {
                showingProjectBots = false
                filter = next
                pageID = next.id
                filterPillPhase += 1
            }
        }
    }

    private enum HistoryFilter: String, CaseIterable, Identifiable {
        case all = "全部"
        case active = "动态"
        case archived = "已归档"

        var id: Self { self }
    }

    private enum ProjectMenuAction: String {
        case git, history, newChat, newTerminal
    }
    @State private var expandedProjects: Set<String> = []
    @State private var showConnection = false
    @State private var showHostPicker = false
    @State private var isCreatingChat = false
    /// The row whose destructive delete is waiting for confirmation.
    @State private var chatPendingDelete: ChatSummary?
    /// Project ID whose terminal/preset launch sheet is currently presented.
    @State private var terminalLaunchProjectID: String?
    @FocusState private var searchFocused: Bool

    private var allProjectIDs: [String] {
        var seen: Set<String> = []
        var result: [String] = []
        func add(_ id: String) {
            guard !id.isEmpty, id != "local", seen.insert(id).inserted else { return }
            result.append(id)
        }
        for project in model.projects { add(project.id) }
        for bot in model.botProjects { add(bot.projectID) }
        for chat in model.chats { add(chat.projectID) }
        for projectID in model.projectTerminals.keys.sorted() { add(projectID) }
        return result
    }

    private var displayedFilters: [ChatFilter] {
        var result = model.filters
        var seenProjects = Set(result.compactMap(\.project))
        for project in model.projects where !project.id.isEmpty && project.id != "local" {
            if seenProjects.insert(project.id).inserted {
                let label = (project.name?.isEmpty == false ? project.name : nil) ?? project.id
                result.append(ChatFilter(id: "project.\(project.id)", label: label, project: project.id))
            }
        }
        for bot in model.botProjects where !bot.projectID.isEmpty && bot.projectID != "local" {
            if seenProjects.insert(bot.projectID).inserted {
                let label = bot.projectName.isEmpty ? bot.projectID : bot.projectName
                result.append(ChatFilter(id: "project.\(bot.projectID)", label: label, project: bot.projectID))
            }
        }
        for projectID in model.projectTerminals.keys.sorted() where !projectID.isEmpty && projectID != "local" {
            if seenProjects.insert(projectID).inserted {
                result.append(ChatFilter(id: "project.\(projectID)", label: projectTitle(for: projectID), project: projectID))
            }
        }
        return result
    }

    private var projectFilters: [ChatFilter] {
        displayedFilters.filter { $0.kind == .projects }
    }

    private var pagerFilters: [ChatFilter] {
        projectFilters
    }

    private var activeProjectFilter: ChatFilter? {
        if let projectHistory { return projectHistory }
        if filter.kind == .projects,
           let match = projectFilters.first(where: { $0.id == filter.id }) {
            return match
        }
        return projectFilters.first
    }

    private var effectiveFilter: ChatFilter {
        if let projectHistory { return projectHistory }
        if showingProjectBots { return .bots }
        return activeProjectFilter ?? .bots
    }

    private func visibleChats(for filter: ChatFilter) -> [ChatSummary] {
        model.visibleChats(searchText: searchText, filter: filter).filter { chat in
            guard showingHistory else { return chat.archivedAt == 0 }
            switch displayedHistoryFilter {
            case .all: return true
            case .active: return chat.archivedAt == 0 && isActiveRow(chat)
            case .archived: return chat.archivedAt > 0
            }
        }
    }

    private func projectGroups(for filter: ChatFilter) -> [ProjectGroup] {
        var built = Self.group(visibleChats(for: filter))
        guard filter.kind == .projects else { return built }

        var existingIDs = Set(built.map(\.id))
        let candidateIDs: [String] = {
            if let filteredProject = filter.project, !filteredProject.isEmpty {
                return [filteredProject]
            }
            return allProjectIDs
        }()

        let needle = searchText.trimmingCharacters(in: .whitespacesAndNewlines)
        for projectID in candidateIDs where !projectID.isEmpty && projectID != "local" && !existingIDs.contains(projectID) {
            let title = projectTitle(for: projectID)
            let terms = model.projectTerminals[projectID] ?? []
            let include: Bool
            if needle.isEmpty {
                include = true
            } else if title.localizedCaseInsensitiveContains(needle) {
                include = true
            } else {
                include = terms.contains {
                    $0.name.localizedCaseInsensitiveContains(needle)
                        || $0.address.localizedCaseInsensitiveContains(needle)
                }
            }
            if include {
                existingIDs.insert(projectID)
                built.append(ProjectGroup(id: projectID, title: title, chats: []))
            }
        }
        return built
    }

    private var visibleBots: [BotProject] {
        model.visibleBots(searchText: searchText)
    }

    private var activeProjectBots: [BotProject] {
        guard let projectID = activeProjectFilter?.project, !projectID.isEmpty else {
            return visibleBots
        }
        return visibleBots.filter { $0.projectID == projectID }
    }

    private func showsBots(_ filter: ChatFilter) -> Bool {
        filter.kind == .bots && !activeProjectBots.isEmpty
    }

    private func noListContent(for filter: ChatFilter) -> Bool {
        switch filter.kind {
        case .projects: return projectGroups(for: filter).isEmpty
        case .bots: return activeProjectBots.isEmpty
        }
    }

    private func pageHasNoContent(_ filter: ChatFilter) -> Bool {
        if filter.kind == .bots { return activeProjectBots.isEmpty }
        return projectGroups(for: filter).allSatisfy { group in
            group.chats.isEmpty && visibleTerminals(for: group).isEmpty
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

            Group {
                if showingHistory {
                    searchBar
                    Picker("历史类型", selection: $historyFilter) {
                        ForEach(HistoryFilter.allCases) { Text($0.rawValue).tag($0) }
                    }
                    .pickerStyle(.segmented)
                    .padding(.horizontal, 16)
                    historyList
                } else if showingProjectBots || pagerFilters.isEmpty {
                    pageList(.bots)
                } else {
                    pager
                }
            }
            .safeAreaInset(edge: .bottom, spacing: 0) {
                VStack(spacing: 8) {
                    if let undo = model.undoText {
                        UndoBar(text: undo, onUndo: model.runUndo, onDismiss: model.dismissUndo)
                    }
                    if !showingHistory { filterBar }
                }
            }
        }
        .onChange(of: pageID) { _, id in
            guard let next = pagerFilters.first(where: { $0.id == id }) else { return }
            selectFilter(next)
        }
        .onChange(of: activeProjectFilter?.id, initial: true) { _, nextID in
            guard let nextID, pageID != nextID else { return }
            pageID = nextID
        }
        .ignoresSafeArea(.container, edges: showingHistory ? [] : .bottom)
        .background(Theme.background.ignoresSafeArea())
        .accessibilityHidden(showHomeActions || projectMenu != nil || previewedChatID.flatMap { model.chat(id: $0) } != nil)
        .overlayPreferenceValue(ChatRowBounds.self) { rows in
            ZStack {
                if !showHomeActions, let id = previewedChatID, let chat = model.chat(id: id) {
                    GeometryReader { geometry in
                        sessionPreview(chat, size: geometry.size, source: rows[id].map { geometry[$0] })
                    }
                    .transition(.opacity)
                }
                homeActions
            }
        }
        .overlayPreferenceValue(ProjectPillBounds.self) { pills in
            if let projectMenu, let projectID = projectMenu.project {
                GeometryReader { geometry in
                    projectActions(projectMenu, projectID: projectID, source: pills[projectMenu.id].map { geometry[$0] }, size: geometry.size)
                }
                .transition(.opacity)
            }
        }
        .task(id: historyFilter) {
            await applyHistoryFilter(historyFilter)
        }
        .onDisappear {
            previewedChatID = nil
            showHomeActions = false
            projectMenu = nil
        }
        .toolbar(.hidden, for: .navigationBar)
        .jijmInteractiveBack(isEnabled: showingHistory && previewedChatID == nil)
        .sheet(isPresented: $showBotAvatars) {
            BotAvatarGallery()
        }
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
                    createChat(filter: activeProjectFilter ?? effectiveFilter, hostID: host.id)
                }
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
                    createAndOpenTerminal(projectID: pid, preset: nil)
                }
                ForEach(model.terminalPresets) { preset in
                    Button("一键启动 · \(preset.name)") {
                        terminalLaunchProjectID = nil
                        createAndOpenTerminal(projectID: pid, preset: preset)
                    }
                }
            }
            Button("取消", role: .cancel) {
                terminalLaunchProjectID = nil
            }
        }
        .task(id: "\(allProjectIDs.joined(separator: ","))|\(model.connection.isReady)") {
            await model.refreshAllProjectTerminals(for: allProjectIDs)
        }
        .alert("重命名对话", isPresented: Binding(
            get: { chatPendingRename != nil },
            set: { if !$0 { chatPendingRename = nil } }
        ), presenting: chatPendingRename) { chat in
            TextField("对话标题", text: $renameDraft)
            Button("保存") { model.renameChat(id: chat.id, title: renameDraft) }
            Button("取消", role: .cancel) {}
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
                let deleted = withAnimation(ListExitMotion.animation(reduceMotion: reduceMotion)) {
                    model.deleteChat(id: chat.id)
                }
                if deleted {
                    Haptics.warning()
                } else {
                    Haptics.error()
                }
            }
            .accessibilityIdentifier("chats.delete.confirm")
            .accessibilityLabel("删除")
            Button("取消", role: .cancel) {
                chatPendingDelete = nil
            }
        } message: { _ in
            Text("删除后无法恢复，对话会从所有设备移除。")
        }
    }

    private var pager: some View {
        ChatsPager(filters: pagerFilters, selectionID: $pageID) { page in
            pageList(page)
                .accessibilityHidden(page.id != effectiveFilter.id)
        }
    }

    private var listMembershipKey: [String] {
        model.chats.map { "\($0.id):\($0.archivedAt > 0)" }
            + model.projectTerminals.keys.sorted().flatMap { pid in
                (model.projectTerminals[pid] ?? []).map { "\(pid):\($0.address)" }
            }
    }

    private func pageList(_ filter: ChatFilter) -> some View {
        ScrollView {
            VStack(spacing: 0) {
                if showsBots(filter) {
                    botSectionHeader
                    botRows(activeProjectBots)
                }

                if filter.kind != .bots {
                    ForEach(projectGroups(for: filter)) { group in
                        projectSessionRows(group)
                        projectTerminalRows(group)
                    }
                }

                if pageHasNoContent(filter) {
                    emptyContent(for: filter)
                }
            }
            .padding(.bottom, 10)
            .animation(ListExitMotion.animation(reduceMotion: reduceMotion), value: listMembershipKey)
        }
        .refreshable {
            await model.refreshAllProjectTerminals(for: allProjectIDs)
        }
    }

    private var historyList: some View {
        ScrollView {
            VStack(spacing: 0) {
                ForEach(projectGroups(for: effectiveFilter)) { group in
                    ForEach(historyBuckets(group.chats), id: \.title) { bucket in
                        sectionTitle(bucket.title, count: bucket.chats.count)
                        chatRows(bucket.chats)
                    }
                }

                if noListContent(for: effectiveFilter) {
                    emptyContent(for: effectiveFilter)
                }
            }
            .padding(.bottom, 10)
            .animation(ListExitMotion.animation(reduceMotion: reduceMotion), value: listMembershipKey)
            .jijmDismissKeyboardOnBlankTap()
        }
        .mask {
            if !reduceMotion {
                HistoryContentReveal(progress: historyReveal)
            } else {
                Rectangle()
            }
        }
        .scrollDismissesKeyboard(.interactively)
        .refreshable {
            await model.refreshAllProjectTerminals(for: allProjectIDs)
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
            let key = chat.projectKey
            if rows[key] == nil { order.append(key) }
            rows[key, default: []].append(chat)
        }
        return order.map { key in
            let members = rows[key] ?? []
            let title = members.first?.project ?? key
            return ProjectGroup(
                id: key,
                title: title.isEmpty ? "其他" : title,
                chats: members
            )
        }
    }

    private var botSectionHeader: some View {
        HStack(spacing: 8) {
            Text(ChatFilter.bots.label)
                .font(Theme.text(10, weight: .semibold))
                .foregroundStyle(Theme.faint)

            Spacer(minLength: 4)

            Text("\(activeProjectBots.count)")
                .font(Theme.mono(10))
                .foregroundStyle(Theme.faint)
        }
        .padding(.horizontal, 20)
        .frame(height: 34)
        .accessibilityElement(children: .combine)
        .accessibilityIdentifier("chats.section.bots")
    }

    private func botRows(_ bots: [BotProject]) -> some View {
        VStack(spacing: 6) {
            ForEach(bots) { project in
                Button {
                    onOpenBot(project.id)
                } label: {
                    botRow(project)
                }
                .buttonStyle(.plain)
                .accessibilityIdentifier("chats.bot.\(project.botChatID)")
            }
        }
        .padding(.horizontal, 16)
    }

    private func botRow(_ project: BotProject) -> some View {
        let chat = model.chat(id: project.botChatID)
        let phase = botPhase(project, chat: chat)
        let projectLabel = [
            activeProjectFilter?.project == nil ? project.projectName : "",
            model.botShowsHostLabel ? project.hostName : "",
        ].filter { !$0.isEmpty }.joined(separator: " · ")
        let summary = chat?.preview ?? ""
        return HStack(spacing: 12) {
            PhoneBotAvatar(variant: .matching(project.botChatID), phase: phase, size: 46, glyphSize: 32)

            VStack(alignment: .leading, spacing: 3) {
                HStack(spacing: 6) {
                    Text(project.botName)
                        .font(.callout.weight(.semibold))
                        .foregroundStyle(Theme.text)
                        .lineLimit(1)
                    Text(phase.label)
                        .font(.caption2.weight(.semibold))
                        .foregroundStyle(phase.tint)
                        .padding(.horizontal, 6)
                        .padding(.vertical, 2)
                        .background(phase.surface, in: Capsule())
                        .fixedSize()
                    Spacer(minLength: 0)
                    if let chat, chat.updatedMS > 0 {
                        Text(relativeTime(chat))
                            .font(.system(.caption2, design: .monospaced))
                            .foregroundStyle(Theme.faint)
                            .fixedSize()
                    }
                }

                if !projectLabel.isEmpty {
                    Text(projectLabel)
                        .font(.caption)
                        .foregroundStyle(Theme.muted)
                        .lineLimit(1)
                }

                if !summary.isEmpty {
                    Text(summary)
                        .font(.footnote)
                        .foregroundStyle(Theme.faint)
                        .lineLimit(1)
                }
            }

            Image(systemName: "chevron.right")
                .font(.system(size: 10, weight: .semibold))
                .foregroundStyle(Theme.faint)
                .accessibilityHidden(true)
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .padding(.horizontal, 12)
        .padding(.vertical, 9)
        .background(Theme.field, in: RoundedRectangle(cornerRadius: 14))
        .overlay { RoundedRectangle(cornerRadius: 14).strokeBorder(Theme.line, lineWidth: 1).allowsHitTesting(false) }
        .contentShape(RoundedRectangle(cornerRadius: 14))
        .accessibilityElement(children: .ignore)
        .accessibilityLabel([project.botName, phase.label, projectLabel, summary].filter { !$0.isEmpty }.joined(separator: "，"))
    }

    private func botPhase(_ bot: BotProject, chat: ChatSummary?) -> PhoneBotPhase {
        PhoneBotPhase.resolved(online: model.botHostOnline(bot), chat: chat,
                               running: model.loadedChatTurnRunning(bot.botChatID))
    }

    @ViewBuilder
    private func projectTerminalRows(_ group: ProjectGroup) -> some View {
        let terms = visibleTerminals(for: group)
        if !terms.isEmpty {
            VStack(spacing: 0) {
                ForEach(terms) { term in
                    VStack(spacing: 0) {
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
                    .transition(ListExitMotion.rowTransition(reduceMotion: reduceMotion))
                }
            }
        }
    }

    private func visibleTerminals(for group: ProjectGroup) -> [ProjectTerminal] {
        let terms = model.projectTerminals[group.id] ?? []
        let needle = searchText.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !needle.isEmpty else { return terms }
        if group.title.localizedCaseInsensitiveContains(needle) {
            return terms
        }
        return terms.filter {
            $0.name.localizedCaseInsensitiveContains(needle)
                || $0.address.localizedCaseInsensitiveContains(needle)
        }
    }

    private func projectTitle(for projectID: String) -> String {
        if let name = model.projects.first(where: { $0.id == projectID })?.name, !name.isEmpty {
            return name
        }
        if let bot = model.botProjects.first(where: { $0.projectID == projectID }), !bot.projectName.isEmpty {
            return bot.projectName
        }
        if let chat = model.chats.first(where: { $0.projectID == projectID }), !chat.project.isEmpty {
            return chat.project
        }
        return projectID
    }

    private func createAndOpenTerminal(projectID: String, preset: TerminalPreset?) {
        Task {
            if let created = await model.createProjectTerminal(projectID: projectID, preset: preset) {
                onOpenProjectTerminal?(projectID, created.address)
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
        HStack(spacing: 8) {
            if showingHistory {
                Button {
                    dismiss()
                } label: {
                    Image(systemName: "chevron.left")
                        .frame(width: 44, height: 44)
                        .jijmFloatingSurface(in: Circle(), interactive: true)
                }
                .buttonStyle(.plain)
                .accessibilityLabel("返回首页")

                Text(effectiveFilter.project?.isEmpty == false
                    ? "\(effectiveFilter.label) · 项目历史"
                    : "\(effectiveFilter.label) · 历史")
                    .font(.title2.weight(.semibold))
                    .foregroundStyle(Theme.text)
                    .lineLimit(1)
                    .accessibilityIdentifier("chats.title")
            } else {
                headerBotAvatars
            }

            Spacer(minLength: 8)

            if !showingHistory, !model.connection.isReady, model.pairing != nil || !model.chats.isEmpty {
                Button {
                    model.connect()
                } label: {
                    Image(systemName: "exclamationmark.circle.fill")
                        .font(.system(size: 16, weight: .medium))
                        .foregroundStyle(Theme.warn)
                        .frame(width: 36, height: 36)
                        .contentShape(Circle())
                }
                .buttonStyle(.plain)
                .accessibilityIdentifier("chats.offline.indicator")
                .accessibilityLabel(model.offlineBannerText)
                .accessibilityHint("点按重新连接")
            }

            if !showingHistory {
                HStack(spacing: 0) {
                    if let projectID = effectiveFilter.project,
                       let onOpenProjectHistory,
                       model.count(for: effectiveFilter) > 0 {
                        Button {
                            onOpenProjectHistory(effectiveFilter)
                        } label: {
                            Image(systemName: "clock.arrow.circlepath").frame(width: 44, height: 44)
                                .contentShape(Rectangle())
                        }
                        .accessibilityLabel(effectiveFilter.project?.isEmpty == false ? "项目历史与搜索" : "历史与搜索")
                        .accessibilityIdentifier("chats.history.\(projectID)")
                    }

                    Button { setHomeActions(true) } label: {
                        Image(systemName: "ellipsis").frame(width: 44, height: 44)
                            .contentShape(Rectangle())
                    }
                    .accessibilityLabel("更多")
                    .accessibilityIdentifier("chats.more")

                    Button {
                        if showingProjectBots || pagerFilters.isEmpty {
                            createBotPressed(projectID: activeProjectFilter?.project)
                        } else {
                            createChatPressed(filter: activeProjectFilter ?? effectiveFilter)
                        }
                    } label: {
                        Group {
                            if isCreatingChat {
                                ProgressView().controlSize(.small)
                            } else {
                                Image(systemName: "plus")
                            }
                        }
                        .frame(width: 44, height: 44)
                        .contentShape(Rectangle())
                    }
                    .disabled((showingProjectBots || pagerFilters.isEmpty)
                        ? (!model.connection.isReady || isCreatingChat)
                        : isCreatingChat)
                    .accessibilityIdentifier("chats.new")
                    .accessibilityLabel(isCreatingChat
                        ? (showingProjectBots ? "正在新建 Bot" : "正在新建对话")
                        : (showingProjectBots ? "新建 Bot" : "新建对话"))
                }
                .buttonStyle(.plain)
                .foregroundStyle(Theme.text)
                .jijmFloatingSurface(in: Capsule())
            }
        }
        .padding(.horizontal, 16)
        .padding(.vertical, 4)
    }

    private var headerBotAvatars: some View {
        let bots = activeProjectBots.prefix(3)
        return HStack(spacing: -10) {
            ForEach(bots) { bot in
                let phase = botPhase(bot, chat: model.chat(id: bot.botChatID))
                PhoneBotAvatar(variant: .matching(bot.botChatID), phase: phase, size: 34, glyphSize: 26)
            }
        }
        .frame(minWidth: 44, minHeight: 44, alignment: .leading)
        .accessibilityRepresentation {
            Text("对话")
                .accessibilityAddTraits(.isHeader)
                .accessibilityIdentifier("chats.title")
        }
    }

    private func setHomeActions(_ shown: Bool) {
        withAnimation(PhoneActionsMenuMotion.animation(reduceMotion: reduceMotion)) {
            showHomeActions = shown
        }
    }

    private var homeActions: some View {
        PhoneActionsMenu(title: "更多", isPresented: showHomeActions, onDismiss: { setHomeActions(false) }) {
            if effectiveFilter.kind == .bots {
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
            if let onOpenShell, model.pairing != nil || !model.hostEntries.isEmpty {
                PhoneMenuAction(title: "个人 Shell", icon: "terminal") {
                    setHomeActions(false)
                    onOpenShell()
                }
                .accessibilityIdentifier("chats.shell")
                Divider()
            }
            PhoneMenuAction(title: "设置", icon: "gearshape") {
                setHomeActions(false)
                onOpenSettings()
            }
            .accessibilityIdentifier("chats.settings")
        }
    }

    private func setProjectMenu(_ project: ChatFilter?) {
        withAnimation(reduceMotion ? nil : .easeOut(duration: 0.16)) {
            projectMenu = project
        }
    }

    private func openProjectMenu(_ project: ChatFilter) {
        guard projectMenu == nil, previewedChatID == nil, !showHomeActions else { return }
        ChatHoldFeedback.play()
        setProjectMenu(project)
    }

    private func projectActions(_ project: ChatFilter, projectID: String, source: CGRect?, size: CGSize) -> some View {
        let width = min(264, max(0, size.width - 32))
        let leading = min(max(16, source?.minX ?? 16), size.width - width - 16)
        let menuGap: CGFloat = 28
        let spaceBelowPillTop = source.map { size.height - $0.minY } ?? 54
        let bottom = max(54, spaceBelowPillTop) + menuGap

        return ZStack(alignment: .bottomLeading) {
            Color.black.opacity(0.32)
                .ignoresSafeArea()
                .onTapGesture { setProjectMenu(nil) }
                .accessibilityHidden(true)

            VStack(spacing: 0) {
                if onOpenProjectGit != nil {
                    projectMenuRow(.git, title: "Git", icon: "arrow.triangle.branch", project: project, projectID: projectID)
                    Divider()
                }
                if onOpenProjectHistory != nil {
                    projectMenuRow(.history, title: "项目历史与搜索", icon: "clock.arrow.circlepath", project: project, projectID: projectID)
                    Divider()
                }
                projectMenuRow(.newChat, title: "新建对话", icon: "plus", project: project, projectID: projectID)
                Divider()
                projectMenuRow(.newTerminal, title: "新建项目终端", icon: "terminal", project: project, projectID: projectID)
            }
            .padding(.vertical, 4)
            .frame(width: width)
            .jijmFloatingSurface(in: RoundedRectangle(cornerRadius: 22))
            .padding(.leading, leading)
            .padding(.bottom, bottom)
            .accessibilityElement(children: .contain)
            .accessibilityLabel(Text(project.label + "项目操作"))
            .accessibilityAction(.escape) { setProjectMenu(nil) }
        }
    }

    private func projectMenuRow(_ action: ProjectMenuAction, title: String, icon: String, project: ChatFilter, projectID: String) -> some View {
        PhoneMenuAction(title: title, icon: icon) {
            performProjectAction(action, for: project)
        }
        .accessibilityIdentifier("chats.project.\(projectID).\(action.rawValue)")
    }

    private func performProjectAction(_ action: ProjectMenuAction, for project: ChatFilter) {
        guard projectMenu?.id == project.id, let projectID = project.project else { return }
        setProjectMenu(nil)
        switch action {
        case .git:
            onOpenProjectGit?(project)
        case .history:
            onOpenProjectHistory?(project)
        case .newChat:
            filter = project
            createChatPressed(filter: project)
        case .newTerminal:
            if model.terminalPresets.isEmpty {
                createAndOpenTerminal(projectID: projectID, preset: nil)
            } else {
                terminalLaunchProjectID = projectID
            }
        }
    }

    private func applyHistoryFilter(_ selection: HistoryFilter) async {
        if reduceMotion {
            displayedHistoryFilter = selection
            historyReveal = 1
            return
        }
        if displayedHistoryFilter != selection {
            withAnimation(.easeIn(duration: 0.13)) { historyReveal = 0 }
            do { try await Task.sleep(for: .milliseconds(135)) }
            catch { return }
            guard !Task.isCancelled else { return }
            displayedHistoryFilter = selection
        }
        withAnimation(.easeOut(duration: 0.18)) { historyReveal = 1 }
    }

    private func historyBuckets(_ chats: [ChatSummary]) -> [(title: String, chats: [ChatSummary])] {
        let calendar = Calendar.current
        let today = calendar.startOfDay(for: Date())
        let week = calendar.date(byAdding: .day, value: -6, to: today) ?? today
        let sorted = chats.sorted { $0.updatedMS > $1.updatedMS }
        let groups = Dictionary(grouping: sorted) { chat in
            let date = Date(timeIntervalSince1970: Double(chat.updatedMS) / 1000)
            if date >= today { return "今天" }
            return date >= week ? "近 7 天" : "更早"
        }
        return ["今天", "近 7 天", "更早"].compactMap { title in
            groups[title].map { (title, $0) }
        }
    }

    private func projectSessionRows(_ group: ProjectGroup) -> some View {
        let ordered = group.chats.sorted { $0.updatedMS > $1.updatedMS }
        let active = ordered.filter { isActiveRow($0) }
            .sorted { lhs, rhs in
                let left = chatSortRank(lhs)
                let right = chatSortRank(rhs)
                return left == right ? lhs.updatedMS > rhs.updatedMS : left < right
            }
        let recent = ordered.filter { !isActiveRow($0) }
        let operations = model.recentOperations.filter { $0.projectID == group.id }
        let collapsed = active.count > 4 && !expandedProjects.contains(group.id)
        let visibleActive = collapsed ? Array(active.prefix(3)) : active
        return VStack(spacing: 0) {
            ForEach(operations) { recentOperationRow($0) }
            chatRows(visibleActive + recent.prefix(12))
            if active.count > 4 {
                Button(collapsed ? "再显示 \(active.count - 3) 个对话" : "收起") {
                    if collapsed {
                        expandedProjects.insert(group.id)
                    } else {
                        expandedProjects.remove(group.id)
                    }
                }
                .font(.footnote.weight(.medium))
                .foregroundStyle(Theme.accent)
                .frame(minHeight: 44)
            }
        }
    }

    private func sectionTitle(_ title: String, count: Int) -> some View {
        HStack {
            Text(title).font(.footnote.weight(.semibold))
            Spacer()
            Text("\(count)").font(.footnote.monospacedDigit())
        }
        .foregroundStyle(Theme.muted)
        .padding(.horizontal, 20)
        .frame(minHeight: 30)
        .accessibilityAddTraits(.isHeader)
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
        HStack(spacing: 8) {
            dockCapsule {
                filterSegment(.bots).fixedSize(horizontal: true, vertical: false)
            }

            if displayedFilters.contains(where: { $0.kind == .projects }) {
                dockCapsule {
                    ScrollViewReader { proxy in
                        ScrollView(.horizontal) {
                            HStack(spacing: 2) {
                                ForEach(displayedFilters.filter { $0.kind == .projects }) { candidate in
                                    projectFilterSegment(candidate)
                                        .fixedSize(horizontal: true, vertical: false)
                                        .id(candidate.id)
                                }
                            }
                            .padding(.vertical, 4)
                        }
                        .scrollIndicators(.hidden)
                        .onChange(of: effectiveFilter, initial: true) { _, selection in
                            guard selection.kind == .projects else { return }
                            withAnimation(filterSwitchAnimation) {
                                proxy.scrollTo(selection.id, anchor: .center)
                            }
                        }
                    }
                    .padding(.horizontal, 4)
                    .clipShape(Capsule())
                }
            }
        }
        .frame(height: 52)
        .padding(.horizontal, 16)
        .padding(.top, 4)
        .padding(.bottom, 20)
        .jijmGlassGroup()
    }

    @ViewBuilder
    private func dockCapsule<Content: View>(@ViewBuilder content: () -> Content) -> some View {
        if effectiveFilter.kind == .bots {
            content().jijmThreadChromeSurface(in: Capsule(), fillOpacity: 0.64, shadowOpacity: 0.095)
        } else {
            content().jijmFloatingSurface(in: Capsule())
        }
    }

    @ViewBuilder
    private func projectFilterSegment(_ candidate: ChatFilter) -> some View {
        if candidate.project != nil {
            filterSegment(candidate)
                .simultaneousGesture(LongPressGesture(minimumDuration: 0.46).onEnded { _ in openProjectMenu(candidate) })
                .accessibilityAction(named: Text("项目操作")) { openProjectMenu(candidate) }
                .anchorPreference(key: ProjectPillBounds.self, value: .bounds) { [candidate.id: $0] }
        } else {
            filterSegment(candidate)
        }
    }

    private func filterSegment(_ candidate: ChatFilter) -> some View {
        let isBot = candidate.kind == .bots
        let isOn = isBot ? (showingProjectBots || pagerFilters.isEmpty) : (!showingProjectBots && effectiveFilter.id == candidate.id)
        let showingMenu = projectMenu?.id == candidate.id
        let count = isBot ? activeProjectBots.count : model.count(for: candidate)

        return Button {
            guard projectMenu == nil else { return }
            selectFilter(candidate)
        } label: {
            HStack(spacing: 4) {
                Text(candidate.label)
                    .lineLimit(1)

                Text("\(count)")
                    .font(Theme.mono(11))
                    .opacity(0.7)

                if !isOn, let projectID = candidate.project {
                    if model.chats.contains(where: { $0.projectID == projectID && $0.archivedAt == 0 && $0.activityRank < 3 }) {
                        Circle().fill(Theme.signal).frame(width: 5, height: 5)
                            .accessibilityLabel("需要处理")
                    } else if model.chats.contains(where: { $0.projectID == projectID && $0.archivedAt == 0 && model.isChatUnread($0.id) }) {
                        Circle().fill(Theme.unread).frame(width: 5, height: 5)
                            .accessibilityLabel("未读")
                    }
                }
            }
            .font(.subheadline.weight(isOn ? .semibold : .regular))
            .foregroundStyle(isOn && isBot ? Theme.onPrimary : isOn ? Theme.text : Theme.muted)
            .padding(.horizontal, 12)
            .frame(minHeight: 44)
            .background {
                if isOn {
                    Capsule()
                        .fill(isBot ? Theme.accent : Theme.selectedRow)
                        .matchedGeometryEffect(id: "chats.filter.pill", in: filterPillNamespace)
                        .modifier(FilterPillSquishModifier(phase: reduceMotion ? 0 : filterPillPhase))
                } else if showingMenu {
                    Capsule().fill(Theme.selectedRow)
                }
            }
            .contentShape(.interaction, Capsule())
            .scaleEffect(showingMenu && !reduceMotion ? 1.06 : 1)
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier(candidate.accessibilityID)
        .accessibilityLabel(isBot ? "Bot，\(count) 个" : "\(candidate.label)，\(count) 个对话")
        .accessibilityAddTraits(isOn ? .isSelected : [])
    }

    // MARK: - Cards

    private func chatRows(_ chats: [ChatSummary]) -> some View {
        VStack(spacing: 0) {
            ForEach(chats) { chat in
                Button {
                    // A press that already opened the preview can end
                    // over the same row; it must not also open the chat.
                    guard previewedChatID == nil else { return }
                    onOpenChat(chat.id)
                } label: {
                    chatRow(chat)
                        .padding(.horizontal, 12)
                        .frame(minHeight: 56)
                        .contentShape(Rectangle())
                }
                .buttonStyle(ChatRowPressStyle(reduceMotion: reduceMotion))
                .simultaneousGesture(
                    LongPressGesture(minimumDuration: 0.46, maximumDistance: 10)
                        .onEnded { success in
                            if success { openPreview(chat) }
                        }
                )
                .accessibilityIdentifier("chats.row.\(chat.id)")
                .accessibilityAction(named: Text("预览与操作")) { openPreview(chat) }
                .background(
                    chat.needsAnswer && !isWaitingForHost(chat) ? Theme.warnSoft : Color.clear,
                    in: RoundedRectangle(cornerRadius: 10, style: .continuous)
                )
                .anchorPreference(key: ChatRowBounds.self, value: .bounds) { [chat.id: $0] }
                .padding(.horizontal, 16)
                .transition(ListExitMotion.rowTransition(reduceMotion: reduceMotion))
            }
        }
    }

    private func chatRow(_ chat: ChatSummary) -> some View {
        let status = rowStatus(for: chat)
        let asleep = isAsleepRow(chat)
        return HStack(alignment: .center, spacing: 10) {
            // A sleeping row keeps its state colour but loses the fill: the
            // ring says “asleep” without relying on colour alone, and the
            // colour still says which state it fell asleep in.
            Circle()
                .fill(status.color.opacity(asleep ? 0 : 1))
                .overlay(Circle().strokeBorder(status.color.opacity(0.55), lineWidth: 1))
                .frame(width: 7, height: 7)
                .accessibilityHidden(true)

            VStack(alignment: .leading, spacing: 3) {
                HStack(spacing: 6) {
                    Text(chat.title)
                        .font(.callout.weight(.medium))
                        .foregroundStyle(asleep ? Theme.text.opacity(0.62) : Theme.text)
                        .lineLimit(1)

                    if let bot = model.botSource(for: chat) {
                        BotSourceTag(name: bot.botName, variant: .matching(bot.botChatID))
                    }
                }

                Text(chat.rowPreviewText)
                    .font(.footnote)
                    .foregroundStyle(asleep ? Theme.muted.opacity(0.7) : Theme.muted)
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
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .contentShape(Rectangle())
        .animation(reduceMotion ? nil : .easeOut(duration: 0.18), value: asleep)
        .accessibilityElement(children: .ignore)
        .accessibilityLabel(rowLabel(for: chat))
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

    private func recentOperationRow(_ operation: RecentOperation) -> some View {
        HStack(spacing: 9) {
            Image(systemName: "checkmark.circle")
                .font(.system(size: 13, weight: .medium))
                .foregroundStyle(Theme.ok)
                .frame(width: 28, height: 28)
                .background(Theme.okSoft, in: RoundedRectangle(cornerRadius: 8))
                .accessibilityHidden(true)

            VStack(alignment: .leading, spacing: 3) {
                Text(operation.text)
                    .font(.callout.weight(.medium))
                    .foregroundStyle(Theme.text)
                    .lineLimit(1)
                if !operation.detail.isEmpty {
                    Text(operation.detail)
                        .font(.footnote)
                        .foregroundStyle(Theme.muted)
                        .lineLimit(1)
                }
            }

            Spacer(minLength: 6)

            Text(relativeTime(operation.date))
                .font(Theme.mono(11))
                .foregroundStyle(Theme.faint)
                .lineLimit(1)
        }
        .padding(.horizontal, 12)
        .frame(minHeight: 56)
        .padding(.horizontal, 16)
        .contentShape(Rectangle())
        .accessibilityElement(children: .ignore)
        .accessibilityLabel(
            [operation.text, operation.detail, relativeTime(operation.date)]
                .filter { !$0.isEmpty }
                .joined(separator: "，")
        )
        .accessibilityIdentifier("chats.operation.\(operation.id)")
    }

    private func relativeTime(_ date: Date) -> String {
        let seconds = Date().timeIntervalSince(date)
        if seconds < 45 { return "now" }
        if seconds < 3600 { return "\(max(1, Int(seconds / 60)))m" }
        if seconds < 86_400 { return "\(Int(seconds / 3600))h" }
        return "\(Int(seconds / 86_400))d"
    }

    private struct RowStatus {
        let title: String?
        let color: Color
    }

    private func isActiveRow(_ chat: ChatSummary) -> Bool {
        chatSortRank(chat) < 5
    }

    private func chatSortRank(_ chat: ChatSummary) -> Int {
        if chat.activityRank < 4 {
            return chat.activityRank
        }
        if model.isChatUnread(chat.id) {
            return 4
        }
        return 5
    }

    /// A row whose engine the host reclaimed reads quieter: a hollow dot and
    /// lighter ink. Only a resting row does — anything waiting on a person,
    /// running, blocked or unread keeps full strength, exactly as it does in
    /// the desktop sidebar.
    private func isAsleepRow(_ chat: ChatSummary) -> Bool {
        guard chat.hibernated, !isWaitingForHost(chat), chat.activityRank == 4 else { return false }
        return !model.isChatUnread(chat.id)
    }

    private func rowStatus(for chat: ChatSummary) -> RowStatus {
        if isWaitingForHost(chat) {
            if model.isChatUnread(chat.id) {
                return RowStatus(title: "未读", color: Theme.unread)
            }
            return RowStatus(title: nil, color: Theme.idleDot)
        }
        switch chat.activityRank {
        case 0: return RowStatus(title: "等你回答", color: Theme.danger)
        case 1: return RowStatus(title: "待审批", color: Theme.warn)
        case 2: return RowStatus(title: "运行受阻", color: Theme.warn)
        case 3: return RowStatus(title: "运行中", color: Theme.ok)
        default:
            if model.isChatUnread(chat.id) {
                return RowStatus(title: "未读", color: Theme.unread)
            }
            return RowStatus(title: nil, color: Theme.idleDot)
        }
    }

    private func openPreview(_ chat: ChatSummary) {
        guard previewedChatID == nil else { return }
        ChatHoldFeedback.play()
        KeyboardDismiss.resign()
        previewExpanded = reduceMotion
        previewMenuVisible = reduceMotion
        updatePreview(chat.id)
    }

    private func updatePreview(_ id: String?) {
        withAnimation(reduceMotion ? nil : .easeOut(duration: 0.16)) {
            previewedChatID = id
        }
    }

    private func sessionPreview(_ chat: ChatSummary, size: CGSize, source: CGRect?) -> some View {
        let width = min(470, max(1, size.width - 36))
        let top = min(max(12, source?.minY ?? 95), max(12, size.height - 390))
        let startY = (source?.minY ?? top) - top
        let scaleX = min(1.04, (source?.width ?? width) / width)
        let scaleY = min(0.85, max(0.48, (source?.height ?? 56) / 105))
        return ZStack {
            Rectangle().fill(.ultraThinMaterial)
                .overlay { Color.black.opacity(0.12) }
                .ignoresSafeArea()
                .opacity(previewExpanded ? 1 : 0)
                .onTapGesture { updatePreview(nil) }
                .accessibilityHidden(true)

            ScrollView {
                VStack(alignment: .leading, spacing: 12) {
                    VStack(alignment: .leading, spacing: 10) {
                        HStack(spacing: 9) {
                            let status = rowStatus(for: chat)
                            Circle()
                                .fill(status.color)
                                .frame(width: 7, height: 7)
                                .accessibilityHidden(true)
                            VStack(alignment: .leading, spacing: 3) {
                                Text(chat.title).font(.headline).foregroundStyle(Theme.text)
                                    .accessibilityFocused($previewFocused)
                                Text([status.title, relativeTime(chat), chat.hostName.isEmpty ? nil : chat.hostName]
                                    .compactMap { $0 }.joined(separator: " · "))
                                    .font(.footnote)
                                    .foregroundStyle(status.title != nil ? status.color : Theme.muted)
                            }
                            Spacer(minLength: 4)
                        }
                        if !chat.preview.isEmpty {
                            Text(chat.preview)
                                .font(.body)
                                .foregroundStyle(Theme.text)
                                .frame(maxWidth: .infinity, alignment: .leading)
                        }
                    }
                    .padding(14)
                    .background(Theme.field, in: RoundedRectangle(cornerRadius: 16))
                    .overlay { RoundedRectangle(cornerRadius: 16).strokeBorder(Theme.line, lineWidth: 1) }
                    .shadow(color: .black.opacity(0.10), radius: 14, y: 6)
                    .scaleEffect(x: previewExpanded ? 1 : scaleX,
                                 y: previewExpanded ? 1 : scaleY, anchor: .top)
                    .offset(y: previewExpanded ? 0 : startY)

                    VStack(spacing: 0) {
                        previewAction("进入对话", icon: "arrow.right") {
                            onOpenChat(chat.id)
                        }
                        Divider()
                        previewActions(chat)
                    }
                    .frame(maxWidth: 254, alignment: .leading)
                    .background(Theme.field, in: RoundedRectangle(cornerRadius: 14))
                    .overlay { RoundedRectangle(cornerRadius: 14).strokeBorder(Theme.line, lineWidth: 1) }
                    .shadow(color: .black.opacity(0.12), radius: 12, y: 6)
                    .mask(alignment: .top) {
                        Rectangle().scaleEffect(y: previewMenuVisible ? 1 : 0, anchor: .top)
                    }
                    .opacity(previewMenuVisible ? 1 : 0)
                    .offset(y: previewMenuVisible ? 0 : -5)
                    .allowsHitTesting(previewMenuVisible)
                    .accessibilityHidden(!previewMenuVisible)
                }
                .frame(width: width)
                .padding(.top, top)
                .padding(.bottom, 24)
                .frame(width: size.width)
                .frame(minHeight: size.height, alignment: .top)
                .background {
                    // The scroll view covers the scrim, including the gaps
                    // before, beside and below its preview content.
                    Color.clear
                        .contentShape(Rectangle())
                        .onTapGesture { updatePreview(nil) }
                        .accessibilityHidden(true)
                }
            }
            .scrollBounceBehavior(.basedOnSize)
        }
        .accessibilityElement(children: .contain)
        .accessibilityIdentifier("chats.preview")
        .accessibilityAction(.escape) { updatePreview(nil) }
        .task(id: chat.id) {
            if !reduceMotion {
                do {
                    try await Task.sleep(for: .milliseconds(20))
                    withAnimation(.spring(response: 0.27, dampingFraction: 0.76)) {
                        previewExpanded = true
                    }
                    try await Task.sleep(for: .milliseconds(105))
                    withAnimation(.easeOut(duration: 0.20)) { previewMenuVisible = true }
                } catch { return }
            }
            previewFocused = true
        }
    }

    private func previewActionLabel(_ title: String, icon: String, destructive: Bool = false) -> some View {
        HStack(spacing: 14) {
            Text(title)
            Spacer(minLength: 4)
            Image(systemName: icon)
                .foregroundStyle(destructive ? Theme.danger : Theme.muted)
                .accessibilityHidden(true)
        }
        .font(.callout)
        .foregroundStyle(destructive ? Theme.danger : Theme.text)
        .padding(.horizontal, 14)
        .frame(minHeight: 44)
        .contentShape(Rectangle())
    }

    private func previewAction(
        _ title: String, icon: String, destructive: Bool = false, action: @escaping () -> Void
    ) -> some View {
        Button(role: destructive ? .destructive : nil) {
            updatePreview(nil)
            action()
        } label: {
            previewActionLabel(title, icon: icon, destructive: destructive)
        }
        .buttonStyle(.plain)
    }

    @ViewBuilder
    private func previewActions(_ chat: ChatSummary) -> some View {
        previewAction("重命名", icon: "pencil") {
            renameDraft = chat.title
            chatPendingRename = chat
        }
        Divider()
        let muted = model.mutedChatIDs.contains(chat.id)
        previewAction(muted ? "取消静音" : "静音", icon: muted ? "bell" : "bell.slash") {
            model.toggleChatMuted(chat.id)
        }
        Divider()
        previewAction(chat.archivedAt > 0 ? "恢复到首页" : "归档会话", icon: "archivebox") {
            withAnimation(ListExitMotion.animation(reduceMotion: reduceMotion)) {
                if chat.archivedAt == 0 {
                    _ = model.archiveChat(id: chat.id)
                } else {
                    _ = model.setChatArchived(id: chat.id, archived: false)
                }
            }
        }
        Divider()
        previewAction("删除对话", icon: "trash", destructive: true) {
            chatPendingDelete = chat
        }
        .accessibilityIdentifier("chats.delete.\(chat.id)")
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
        parts.append(chat.rowPreviewText)
        parts.append(chat.time)
        if let bot = model.botSource(for: chat) {
            parts.append("由 \(bot.botName) 开启")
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
        if model.isChatUnread(chat.id), chat.activityRank == 4 {
            parts.append("未读")
        }
        if isAsleepRow(chat) {
            parts.append("引擎已休眠，发送后自动恢复")
        }
        return parts.joined(separator: "，")
    }

    @ViewBuilder
    private func emptyContent(for filter: ChatFilter) -> some View {
        if model.visibleChats(searchText: "", filter: .allChats).isEmpty && model.botProjects.isEmpty {
            if model.connection.isReady {
                noChatsState(filter)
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
        } else if !model.connection.isReady, model.pairing == nil {
            disconnectedState
        } else if filter.kind == .bots {
            emptyListState(
                icon: "sparkles",
                title: "还没有 Bot",
                detail: "在 Mac 的 Bot 页面创建后，会同步到这里。"
            )
            .accessibilityIdentifier("chats.empty.bots")
        } else if let project = filter.project, !project.isEmpty {
            emptyListState(
                icon: "bubble.left",
                title: "这个项目还没有对话",
                detail: "新建的对话会继承当前项目和机器。",
                actionTitle: isCreatingChat ? "正在新建…" : "新建对话",
                action: { createChatPressed(filter: filter) }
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
    private func noChatsState(_ filter: ChatFilter) -> some View {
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
                createChatPressed(filter: filter)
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
    private func createBotPressed(projectID: String?) {
        guard !isCreatingChat, model.connection.isReady, let projectID, !projectID.isEmpty else { return }
        isCreatingChat = true
        Task {
            defer { isCreatingChat = false }
            if let created = await model.createBot(projectID: projectID) {
                if let bot = model.botProjects.first(where: { $0.botChatID == created.chatID }) {
                    onOpenBot(bot.id)
                } else {
                    onOpenChat(created.chatID)
                }
            }
        }
    }

    private func createChatPressed(filter: ChatFilter) {
        guard !isCreatingChat else { return }
        let projectID = filter.project ?? ""
        if !projectID.isEmpty || model.newChatHostOptions.isEmpty {
            createChat(filter: filter, hostID: nil)
        } else {
            showHostPicker = true
        }
    }

    private func createChat(filter: ChatFilter, hostID: String?) {
        guard !isCreatingChat else { return }
        isCreatingChat = true
        Task {
            defer { isCreatingChat = false }
            if let chatID = await model.newChat(
                projectID: filter.project,
                hostID: hostID
            ) {
                onOpenChat(chatID)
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

/// The source mark of a work chat the bot opened: the owning bot's face and
/// name, small and neutral so it never competes with the status dot.
private struct BotSourceTag: View {
    let name: String
    let variant: BotAvatarVariant

    private var displayName: String {
        name.count > 8 ? String(name.prefix(8)) + "…" : name
    }

    var body: some View {
        HStack(spacing: 4) {
            BotSourceFace(variant: variant)
                .frame(width: 12, height: 12)
            Text(displayName)
                .font(Theme.text(10.5, weight: .medium))
                .lineLimit(1)
                .fixedSize()
        }
        .foregroundStyle(Theme.muted)
        .padding(.horizontal, 5)
        .frame(height: 18)
        .background(Theme.raise, in: RoundedRectangle(cornerRadius: 5, style: .continuous))
        .fixedSize()
        .accessibilityHidden(true)
    }
}

/// A 12×12 face for the row tag: the bot avatar's head and eye style reduced
/// to the few pixels that survive at tag size.
private struct BotSourceFace: View {
    let variant: BotAvatarVariant

    var body: some View {
        Canvas { context, size in
            let cell = size.width / 12
            let headWidth = variant.headIndex == 2 ? 8 : variant.headIndex == 3 ? 12 : 10
            let baseX = (12 - headWidth) / 2

            func px(_ x: Int, _ y: Int, _ w: Int, _ h: Int, _ color: Color) {
                let rect = CGRect(
                    x: CGFloat(x) * cell, y: CGFloat(y) * cell,
                    width: CGFloat(w) * cell, height: CGFloat(h) * cell
                )
                context.fill(Path(rect), with: .color(color))
            }

            px(5, 0, 2, 1, Theme.signal)
            px(5, 1, 2, 1, Theme.muted)
            px(baseX, 2, headWidth, 6, Theme.text)
            px(baseX + 1, 3, headWidth - 2, 4, Theme.surface)
            if variant.headIndex != 3 && variant.headIndex != 8 {
                px(baseX - 1, 4, 1, 2, Theme.muted)
                px(baseX + headWidth, 4, 1, 2, Theme.muted)
            }
            switch variant.eyeIndex {
            case 2:
                px(5, 4, 2, 2, Theme.text)
            case 3, 4:
                px(3, 4, 6, 2, Theme.text)
            case 7:
                px(3, 4, 1, 2, Theme.text)
                px(8, 4, 1, 2, Theme.text)
            case 8:
                px(3, 4, 2, 1, Theme.text)
                px(7, 4, 2, 1, Theme.text)
            default:
                px(3, 4, 2, 2, Theme.text)
                px(7, 4, 2, 2, Theme.text)
            }
            px(5, 6, 2, 1, Theme.muted)
            px(3, 8, 6, 3, Theme.text)
            px(4, 9, 4, 1, Theme.surface)
            px(3, 11, 2, 1, Theme.text)
            px(7, 11, 2, 1, Theme.text)
        }
        .accessibilityHidden(true)
    }
}

private struct ChatRowBounds: PreferenceKey {
    static let defaultValue: [String: Anchor<CGRect>] = [:]

    static func reduce(value: inout [String: Anchor<CGRect>], nextValue: () -> [String: Anchor<CGRect>]) {
        value.merge(nextValue(), uniquingKeysWith: { _, later in later })
    }
}

private struct ProjectPillBounds: PreferenceKey {
    static let defaultValue: [String: Anchor<CGRect>] = [:]

    static func reduce(value: inout [String: Anchor<CGRect>], nextValue: () -> [String: Anchor<CGRect>]) {
        value.merge(nextValue(), uniquingKeysWith: { _, later in later })
    }
}

private struct ChatRowPressStyle: ButtonStyle {
    var reduceMotion: Bool

    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .scaleEffect(configuration.isPressed && !reduceMotion ? 0.98 : 1)
            .animation(reduceMotion ? nil : .easeOut(duration: 0.12), value: configuration.isPressed)
            .onChange(of: configuration.isPressed) { _, pressed in
                if pressed { ChatHoldFeedback.prepare() }
            }
    }
}

private struct HistoryContentReveal: View, Animatable {
    var progress: Double

    var animatableData: Double {
        get { progress }
        set { progress = newValue }
    }

    var body: some View {
        GeometryReader { geometry in
            LinearGradient(stops: [.init(color: .clear, location: 0.42),
                                   .init(color: .black, location: 0.57)],
                           startPoint: .top, endPoint: .bottom)
                .frame(height: geometry.size.height * 2.5)
                .offset(y: -geometry.size.height * 1.5 * progress)
        }
    }
}

private struct ChatsPager<Page: View>: View {
    let filters: [ChatFilter]
    @Binding var selectionID: String
    let page: (ChatFilter) -> Page

    private struct ScrollMetrics: Equatable {
        var width: CGFloat
        var pageIndex: Int
    }

    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @State private var scrollPosition = ScrollPosition(idType: String.self)
    @State private var scrollPhase: ScrollPhase = .idle
    @State private var pageWidth: CGFloat = 0
    @State private var visibleIndex: Int = 0
    @State private var programmaticTargetID: String?

    init(
        filters: [ChatFilter],
        selectionID: Binding<String>,
        @ViewBuilder page: @escaping (ChatFilter) -> Page
    ) {
        self.filters = filters
        _selectionID = selectionID
        self.page = page
    }

    var body: some View {
        ScrollView(.horizontal) {
            LazyHStack(spacing: 0) {
                ForEach(filters) { filter in
                    page(filter)
                        .id(filter.id)
                        .containerRelativeFrame(.horizontal)
                }
            }
            .scrollTargetLayout()
        }
        .scrollIndicators(.hidden)
        .scrollTargetBehavior(.paging)
        .scrollPosition($scrollPosition)
        .onScrollPhaseChange { _, newPhase in
            scrollPhase = newPhase
            switch newPhase {
            case .tracking, .interacting:
                programmaticTargetID = nil
            case .idle:
                if let targetID = programmaticTargetID {
                    programmaticTargetID = nil
                    if let targetIndex = filters.firstIndex(where: { $0.id == targetID }),
                       targetIndex != visibleIndex {
                        scrollTo(id: targetID, animated: false)
                    }
                } else if filters.indices.contains(visibleIndex) {
                    let settledID = filters[visibleIndex].id
                    if selectionID != settledID {
                        selectionID = settledID
                    }
                }
            case .decelerating, .animating:
                break
            }
        }
        .onScrollGeometryChange(for: ScrollMetrics.self) { geometry in
            let width = geometry.containerSize.width
            let offsetX = geometry.contentOffset.x + geometry.contentInsets.leading
            let index: Int
            if width > 0, !filters.isEmpty {
                let raw = Int((offsetX / width).rounded())
                index = min(max(raw, 0), filters.count - 1)
            } else {
                index = 0
            }
            return ScrollMetrics(width: width, pageIndex: index)
        } action: { _, new in
            let widthChanged = abs(new.width - pageWidth) > 0.5
            pageWidth = new.width
            visibleIndex = new.pageIndex

            if widthChanged, new.width > 0 {
                if let targetIndex = filters.firstIndex(where: { $0.id == selectionID }),
                   targetIndex != new.pageIndex {
                    scrollTo(id: selectionID, animated: false)
                }
                return
            }

            if let targetID = programmaticTargetID {
                if let targetIndex = filters.firstIndex(where: { $0.id == targetID }),
                   targetIndex == new.pageIndex,
                   scrollPhase == .idle {
                    programmaticTargetID = nil
                }
                return
            }

            guard scrollPhase != .animating,
                  filters.indices.contains(new.pageIndex) else { return }
            let id = filters[new.pageIndex].id
            if id != selectionID {
                if scrollPhase != .idle {
                    Haptics.selection()
                }
                selectionID = id
            }
        }
        .onChange(of: selectionID) { _, id in
            guard let targetIndex = filters.firstIndex(where: { $0.id == id }) else { return }
            guard targetIndex != visibleIndex || programmaticTargetID != nil else { return }
            scrollTo(id: id, animated: true)
        }
        .onChange(of: filters.map(\.id), initial: true) { _, _ in
            guard let targetIndex = filters.firstIndex(where: { $0.id == selectionID }),
                  targetIndex != visibleIndex else { return }
            scrollTo(id: selectionID, animated: false)
        }
        .task(id: programmaticTargetID) {
            guard let targetID = programmaticTargetID else { return }
            let delayMS = reduceMotion ? 120 : 520
            try? await Task.sleep(for: .milliseconds(delayMS))
            guard !Task.isCancelled, programmaticTargetID == targetID else { return }
            if scrollPhase == .idle {
                if let targetIndex = filters.firstIndex(where: { $0.id == targetID }),
                   targetIndex != visibleIndex {
                    scrollTo(id: targetID, animated: false)
                }
                programmaticTargetID = nil
            }
        }
    }

    private func scrollTo(id: String, animated: Bool) {
        guard let index = filters.firstIndex(where: { $0.id == id }) else { return }
        programmaticTargetID = id
        let move = {
            if pageWidth > 0 {
                scrollPosition.scrollTo(x: CGFloat(index) * pageWidth)
            } else {
                scrollPosition.scrollTo(id: id, anchor: .center)
            }
        }
        if animated, !reduceMotion {
            withAnimation(.timingCurve(0.32, 0.72, 0, 1, duration: 0.42)) {
                move()
            }
        } else {
            move()
        }
    }
}

@MainActor
private enum ChatHoldFeedback {
    private static let impact = UIImpactFeedbackGenerator(style: .medium)
    private static let sound: SystemSoundID? = {
        guard let url = Bundle.main.url(forResource: "ChatHold", withExtension: "wav") else { return nil }
        var id: SystemSoundID = 0
        return AudioServicesCreateSystemSoundID(url as CFURL, &id) == kAudioServicesNoError ? id : nil
    }()

    static func prepare() {
        impact.prepare()
    }

    static func play() {
        impact.impactOccurred(intensity: 1)
        if let sound { AudioServicesPlaySystemSound(sound) }
    }
}

private struct FilterPillSquishModifier: Animatable, ViewModifier {
    var phase: CGFloat

    var animatableData: CGFloat {
        get { phase }
        set { phase = newValue }
    }

    func body(content: Content) -> some View {
        let progress = phase - floor(phase)
        let scaleY = 1 - 0.15 * sin(.pi * progress)
        return content.scaleEffect(x: 1, y: scaleY, anchor: .center)
    }
}
