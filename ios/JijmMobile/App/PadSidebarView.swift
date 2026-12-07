import SwiftUI

struct PadSidebarView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    let selectedProjectTerminal: SelectedProjectTerminal?
    let onSelectChat: (String) -> Void
    let onNewChat: (String?, String?) -> Void
    let onSelectProjectTerminal: (String, String) -> Void
    let onOpenShell: () -> Void
    var onClosedProjectTerminal: ((String, String) -> Void)? = nil
    var onClose: (() -> Void)? = nil

    @State private var query = ""
    @State private var showSettings = false
    @State private var terminalPendingRename: ProjectTerminal?
    @State private var renameDraft = ""
    @State private var terminalPendingClose: ProjectTerminal?

    private var projectHostIDs: [String: String] {
        var map: [String: String] = [:]
        for project in model.projects where !project.id.isEmpty {
            let hostID = model.projectHostID(for: project.id)
            if !hostID.isEmpty {
                map[project.id] = hostID
            }
        }
        return map
    }

    private var sections: [PadSidebarSection] {
        PadSidebarProjection.make(
            chats: model.chats,
            botProjects: model.botProjects,
            projects: model.projects,
            projectTerminals: model.projectTerminals,
            projectHostIDs: projectHostIDs,
            query: query
        )
    }

    private var projectSections: [PadSidebarSection] {
        sections.filter { $0.id != PadSidebarSection.unassignedID }
    }

    private var refreshTaskKey: String {
        "\(projectSections.map(\.projectID).joined(separator: ","))|\(model.connection.isReady)"
    }

    private var unassigned: PadSidebarSection? {
        sections.first { $0.id == PadSidebarSection.unassignedID }
    }

    private var runs: [Run] {
        PadSidebarProjection.filteredRuns(model.runs, query: query)
    }

    private var currentChat: ChatSummary? {
        model.currentChatID.flatMap { model.chat(id: $0) }
    }

    private var listMembershipKey: [String] {
        model.chats.map { "\($0.id):\($0.archivedAt > 0)" }
            + model.projectTerminals.keys.sorted().flatMap { pid in
                (model.projectTerminals[pid] ?? []).map { "\(pid):\($0.address)" }
            }
            + model.runs.map(\.key)
    }

    var body: some View {
        VStack(spacing: 0) {
            topRow
            filterField
            ScrollView {
                LazyVStack(alignment: .leading, spacing: 2) {
                    if !projectSections.isEmpty {
                        groupHeading("项目", count: projectSections.count)
                    }

                    ForEach(projectSections) { section in
                        projectRow(section)
                        sectionRows(section)
                    }

                    if let unassigned {
                        groupHeading("未分组", count: unassigned.chats.count)
                        chatRows(unassigned.chats)
                    }

                    if !runs.isEmpty {
                        groupHeading("运行", count: runs.count)
                        ForEach(runs, id: \.key) { run in
                            runRow(run)
                        }
                    }

                    if sections.isEmpty && runs.isEmpty {
                        emptyList
                    }
                }
                .padding(.horizontal, 8)
                .padding(.bottom, 8)
                .animation(ListExitMotion.animation(reduceMotion: reduceMotion), value: listMembershipKey)
            }
            .refreshable {
                await model.refreshAllProjectTerminals(for: projectSections.map(\.projectID))
            }
            footer
        }
        .background(Theme.surface)
        .accessibilityElement(children: .contain)
        .accessibilityIdentifier("pad.sidebar")
        .sheet(isPresented: $showSettings) {
            SettingsView()
                .jijmNoticeBanner()
                .presentationDetents([.large])
        }
        .task(id: refreshTaskKey) {
            await model.refreshAllProjectTerminals(for: projectSections.map(\.projectID))
        }
        .alert(
            "重命名终端",
            isPresented: Binding(
                get: { terminalPendingRename != nil },
                set: { if !$0 { terminalPendingRename = nil } }
            ),
            presenting: terminalPendingRename
        ) { term in
            TextField("名称", text: $renameDraft)
            Button("取消", role: .cancel) {
                terminalPendingRename = nil
            }
            Button("保存") {
                let next = renameDraft
                terminalPendingRename = nil
                Task { await model.renameProjectTerminal(projectID: term.projectID, address: term.address, name: next) }
            }
        }
        .confirmationDialog(
            "关闭终端？",
            isPresented: Binding(
                get: { terminalPendingClose != nil },
                set: { if !$0 { terminalPendingClose = nil } }
            ),
            titleVisibility: .visible,
            presenting: terminalPendingClose
        ) { term in
            Button("关闭终端", role: .destructive) {
                terminalPendingClose = nil
                Task {
                    await model.closeProjectTerminal(projectID: term.projectID, address: term.address)
                    onClosedProjectTerminal?(term.projectID, term.address)
                }
            }
            Button("取消", role: .cancel) {
                terminalPendingClose = nil
            }
        } message: { _ in
            Text("这会终止正在运行的终端进程。")
        }
    }

    // MARK: - Chrome

    private var topRow: some View {
        HStack(spacing: 8) {
            Text("jijm")
                .font(Theme.text(11.5, weight: .semibold))
                .tracking(0.4)
                .foregroundStyle(Theme.faint)
                .accessibilityIdentifier("pad.topbar")

            hostBadge

            Spacer(minLength: 4)

            if let onClose {
                iconButton("xmark", label: "关闭对话列表", id: "pad.sidebar.close") {
                    onClose()
                }
            }

            iconButton("square.and.pencil", label: "新建对话", id: "pad.sidebar.new") {
                onNewChat(currentChat?.projectID, currentChat?.hostID)
            }
        }
        .padding(.leading, 16)
        .padding(.trailing, 8)
        .frame(height: 44)
    }

    private var hostBadge: some View {
        Button(action: hostAction) {
            HStack(spacing: 4) {
                if model.connection.isReady {
                    Circle()
                        .fill(Theme.ok)
                        .frame(width: 5, height: 5)
                } else {
                    Image(systemName: "exclamationmark.circle.fill")
                        .font(.system(size: 10))
                        .foregroundStyle(Theme.warn)
                }

                Text(hostLabel)
                    .font(Theme.mono(10.5))
                    .foregroundStyle(Theme.faint)
                    .lineLimit(1)
            }
            .frame(height: 44)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier("pad.sidebar.host")
        .accessibilityLabel("host 状态，\(connectionLabel)")
        .accessibilityHint(
            model.connection.isReady
                ? ""
                : (model.pairing == nil ? "打开设置" : "点按重连")
        )
    }

    private var filterField: some View {
        HStack(spacing: 6) {
            Image(systemName: "magnifyingglass")
                .font(.system(size: 11))
                .foregroundStyle(Theme.faint)

            TextField("过滤项目、会话、终端", text: $query)
                .font(Theme.text(12))
                .textFieldStyle(.plain)
                .autocorrectionDisabled()
                .textInputAutocapitalization(.never)
                .accessibilityIdentifier("pad.sidebar.filter")
                .accessibilityLabel("过滤对话")

            if !query.isEmpty {
                Button {
                    query = ""
                } label: {
                    Image(systemName: "xmark.circle.fill")
                        .font(.system(size: 12))
                        .foregroundStyle(Theme.faint)
                        .frame(width: 22, height: 22)
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityLabel("清除过滤")
            }
        }
        .padding(.horizontal, 9)
        .frame(height: 32)
        .background(Theme.field, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
        .overlay {
            RoundedRectangle(cornerRadius: 8, style: .continuous)
                .strokeBorder(Theme.lineStrong, lineWidth: 0.5)
        }
        .padding(.horizontal, 12)
        .padding(.bottom, 8)
    }

    private var footer: some View {
        HStack(spacing: 8) {
            HStack(spacing: 12) {
                Button {
                    showSettings = true
                } label: {
                    HStack(spacing: 5) {
                        Image(systemName: "gearshape")
                            .font(.system(size: 13.5))
                            .foregroundStyle(Theme.muted)

                        Text("设置")
                            .font(Theme.text(12))
                            .foregroundStyle(Theme.muted)
                    }
                    .frame(height: 44)
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityIdentifier("pad.sidebar.settings")
                .accessibilityLabel("设置")

                Button(action: onOpenShell) {
                    HStack(spacing: 5) {
                        Image(systemName: "terminal")
                            .font(.system(size: 13))
                            .foregroundStyle(Theme.muted)

                        Text("Shell")
                            .font(Theme.text(12))
                            .foregroundStyle(Theme.muted)
                    }
                    .frame(height: 44)
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityIdentifier("pad.sidebar.shell")
                .accessibilityLabel("个人 Shell")
            }

            Spacer(minLength: 4)

            Button(action: hostAction) {
                HStack(spacing: 5) {
                    Circle()
                        .fill(model.connection.isReady ? Theme.ok : Theme.idleDot)
                        .frame(width: 6, height: 6)

                    Text(connectionLabel)
                        .font(Theme.text(11))
                        .foregroundStyle(model.connection.isReady ? Theme.muted : Theme.warn)
                        .lineLimit(1)
                }
                .frame(height: 44)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityIdentifier("pad.sidebar.connection")
            .accessibilityLabel("连接状态，\(connectionLabel)")
        }
        .padding(.horizontal, 12)
        .frame(height: 44)
        .overlay(alignment: .top) {
            Hairline()
        }
    }

    // MARK: - Rows

    private func groupHeading(_ title: String, count: Int) -> some View {
        HStack(spacing: 6) {
            Text(title)
                .font(Theme.text(12, weight: .semibold))
                .foregroundStyle(Theme.muted)

            Text("\(count)")
                .font(Theme.mono(10.5))
                .foregroundStyle(Theme.faint)

            Spacer(minLength: 0)
        }
        .padding(.horizontal, 8)
        .frame(height: 28)
        .padding(.top, 10)
    }

    private func projectRow(_ section: PadSidebarSection) -> some View {
        HStack(spacing: 7) {
            Image(systemName: "folder")
                .font(.system(size: 13))
                .foregroundStyle(Theme.muted)
                .frame(width: 16)

            Text(section.title)
                .font(Theme.text(13, weight: .medium))
                .foregroundStyle(Theme.text)
                .lineLimit(1)
                .accessibilityIdentifier("pad.sidebar.project.\(projectKey(section))")

            Spacer(minLength: 4)

            Text(section.host)
                .font(Theme.mono(10.5))
                .foregroundStyle(Theme.faint)
                .lineLimit(1)

            newTerminalButton(section)

            Button {
                onNewChat(section.projectID, section.hostID)
            } label: {
                Image(systemName: "plus")
                    .font(.system(size: 12, weight: .medium))
                    .foregroundStyle(Theme.faint)
                    .frame(width: 28, height: 28)
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityIdentifier("pad.sidebar.new.\(projectKey(section))")
            .accessibilityLabel("在 \(section.title) 新建对话")
        }
        .padding(.leading, 8)
        .padding(.trailing, 2)
        .frame(height: 32)
    }

    @ViewBuilder
    private func newTerminalButton(_ section: PadSidebarSection) -> some View {
        if model.terminalPresets.isEmpty {
            Button {
                createAndSelectTerminal(projectID: section.projectID, preset: nil)
            } label: {
                Image(systemName: "terminal")
                    .font(.system(size: 11, weight: .medium))
                    .foregroundStyle(Theme.faint)
                    .frame(width: 28, height: 28)
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityIdentifier("pad.sidebar.newTerminal.\(projectKey(section))")
            .accessibilityLabel("在 \(section.title) 新建终端")
        } else {
            Menu {
                Button("普通终端（Shell）") {
                    createAndSelectTerminal(projectID: section.projectID, preset: nil)
                }
                ForEach(model.terminalPresets) { preset in
                    Button("一键启动 · \(preset.name)") {
                        createAndSelectTerminal(projectID: section.projectID, preset: preset)
                    }
                }
            } label: {
                Image(systemName: "terminal")
                    .font(.system(size: 11, weight: .medium))
                    .foregroundStyle(Theme.faint)
                    .frame(width: 28, height: 28)
                    .contentShape(Rectangle())
            }
            .accessibilityIdentifier("pad.sidebar.newTerminal.\(projectKey(section))")
            .accessibilityLabel("在 \(section.title) 新建终端")
        }
    }

    @ViewBuilder
    private func sectionRows(_ section: PadSidebarSection) -> some View {
        if let bot = section.bot {
            botRow(bot)
        }
        chatRows(section.chats)
        terminalRows(section.terminals, projectID: section.projectID)
    }

    private func botRow(_ bot: PadSidebarBotRow) -> some View {
        let active = selectedProjectTerminal == nil && model.currentChatID == bot.project.botChatID
        let waiting = bot.chat?.needsApproval == true || bot.chat?.needsAnswer == true

        return Button {
            onSelectChat(bot.project.botChatID)
        } label: {
            HStack(spacing: 8) {
                Image(systemName: "sparkles")
                    .font(.system(size: 12))
                    .foregroundStyle(active ? Theme.text : Theme.muted)
                    .frame(width: 16)

                Text(bot.project.botName)
                    .font(Theme.text(13))
                    .foregroundStyle(Theme.text)
                    .lineLimit(1)

                Spacer(minLength: 4)

                if waiting {
                    Text("等你")
                        .font(Theme.text(10, weight: .medium))
                        .foregroundStyle(Theme.signal)
                        .padding(.horizontal, 5)
                        .padding(.vertical, 1)
                        .background(Theme.signalSoft, in: RoundedRectangle(cornerRadius: 4))
                }
            }
            .padding(.leading, 26)
            .padding(.trailing, 10)
            .frame(height: 36)
            .background(
                active ? Theme.selectedRow : Color.clear,
                in: RoundedRectangle(cornerRadius: 7, style: .continuous)
            )
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier("pad.sidebar.bot.\(botKey(bot.project))")
        .accessibilityLabel(waiting ? "\(bot.project.botName)，等你" : bot.project.botName)
    }

    @ViewBuilder
    private func chatRows(_ chats: [ChatSummary]) -> some View {
        ForEach(chats) { chat in
            chatRow(chat)
                .transition(ListExitMotion.rowTransition(reduceMotion: reduceMotion))
        }
    }

    private func chatRow(_ chat: ChatSummary) -> some View {
        let active = selectedProjectTerminal == nil && model.currentChatID == chat.id

        return Button {
            onSelectChat(chat.id)
        } label: {
            HStack(spacing: 8) {
                Image(systemName: "bubble.left")
                    .font(.system(size: 12))
                    .foregroundStyle(active ? Theme.text : Theme.muted)
                    .frame(width: 16)

                Text(chat.title)
                    .font(Theme.text(13, weight: active ? .medium : .regular))
                    .foregroundStyle(Theme.text)
                    .lineLimit(1)

                Spacer(minLength: 4)

                if chat.needsApproval || chat.needsAnswer {
                    Circle()
                        .fill(Theme.signal)
                        .frame(width: 6, height: 6)
                } else if chat.status == .running {
                    ProgressView()
                        .controlSize(.mini)
                        .tint(Theme.muted)
                } else if model.isChatUnread(chat.id) {
                    Circle()
                        .fill(Theme.unread)
                        .frame(width: 6, height: 6)
                }
            }
            .padding(.leading, 26)
            .padding(.trailing, 10)
            .frame(height: 36)
            .background(
                active ? Theme.selectedRow : Color.clear,
                in: RoundedRectangle(cornerRadius: 7, style: .continuous)
            )
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier("pad.sidebar.chat.\(chat.id)")
        .accessibilityLabel(accessibilityLabel(for: chat))
    }

    @ViewBuilder
    private func terminalRows(_ terminals: [ProjectTerminal], projectID: String) -> some View {
        ForEach(terminals) { term in
            let active = selectedProjectTerminal == SelectedProjectTerminal(projectID: projectID, address: term.address)
            Button {
                onSelectProjectTerminal(projectID, term.address)
            } label: {
                HStack(spacing: 8) {
                    Image(systemName: "terminal")
                        .font(.system(size: 12))
                        .foregroundStyle(active ? Theme.text : Theme.muted)
                        .frame(width: 16)

                    Circle()
                        .fill(term.status == "exited" ? Theme.faint : Theme.ok)
                        .frame(width: 6, height: 6)

                    Text(term.name)
                        .font(Theme.text(13, weight: active ? .medium : .regular))
                        .foregroundStyle(Theme.text)
                        .lineLimit(1)

                    Spacer(minLength: 4)

                    if term.status == "exited" {
                        Text("已退出")
                            .font(Theme.mono(10))
                            .foregroundStyle(Theme.faint)
                    }
                }
                .padding(.leading, 26)
                .padding(.trailing, 10)
                .frame(height: 36)
                .background(
                    active ? Theme.selectedRow : Color.clear,
                    in: RoundedRectangle(cornerRadius: 7, style: .continuous)
                )
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityIdentifier("pad.sidebar.terminal.\(projectID).\(term.address)")
            .accessibilityLabel("项目终端 \(term.name)\(term.status == "exited" ? "，已退出" : "")")
            .contextMenu {
                Button("重命名") {
                    renameDraft = term.name
                    terminalPendingRename = term
                }
                Button("关闭终端", role: .destructive) {
                    terminalPendingClose = term
                }
            }
            .transition(ListExitMotion.rowTransition(reduceMotion: reduceMotion))
        }
    }

    private func runRow(_ run: Run) -> some View {
        Button {
            openRun(run)
        } label: {
            HStack(alignment: .top, spacing: 9) {
                Image(systemName: "terminal")
                    .font(.system(size: 13))
                    .foregroundStyle(run.status == .awaitingApproval ? Theme.warn : Theme.muted)
                    .frame(width: 16)
                    .padding(.top, 2)

                VStack(alignment: .leading, spacing: 1) {
                    HStack(spacing: 6) {
                        Text(run.name)
                            .font(Theme.text(12.5, weight: .medium))
                            .foregroundStyle(Theme.text)
                            .lineLimit(1)

                        Text(run.terminalID)
                            .font(Theme.mono(10))
                            .foregroundStyle(Theme.muted)
                            .padding(.horizontal, 5)
                            .padding(.vertical, 1)
                            .background(Theme.field, in: RoundedRectangle(cornerRadius: 4))
                            .overlay {
                                RoundedRectangle(cornerRadius: 4)
                                    .strokeBorder(Theme.line, lineWidth: 0.5)
                            }

                        Spacer(minLength: 0)
                    }

                    if !run.cwd.isEmpty {
                        Text(run.cwd)
                            .font(Theme.mono(10.5))
                            .foregroundStyle(Theme.faint)
                            .lineLimit(1)
                            .truncationMode(.middle)
                    }
                }
            }
            .padding(.horizontal, 8)
            .padding(.vertical, 6)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier("pad.sidebar.run.\(run.terminalID)")
        .accessibilityLabel("运行 \(run.name)，\(run.status.label)")
    }

    private var emptyList: some View {
        Text(query.isEmpty ? "还没有对话" : "没有匹配的对话")
            .font(Theme.text(12))
            .foregroundStyle(Theme.faint)
            .frame(maxWidth: .infinity, alignment: .leading)
            .padding(.horizontal, 10)
            .padding(.top, 18)
    }

    private func iconButton(
        _ symbol: String,
        label: String,
        id: String,
        action: @escaping () -> Void
    ) -> some View {
        Button(action: action) {
            Image(systemName: symbol)
                .font(.system(size: 15, weight: .regular))
                .foregroundStyle(Theme.muted)
                .frame(width: 36, height: 36)
                .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier(id)
        .accessibilityLabel(label)
    }

    // MARK: - Actions

    private var hostLabel: String {
        if model.hostEntries.count > 1 {
            return "\(model.hostEntries.count) 个 host"
        }
        return model.hostEntries.first?.name ?? "本地"
    }

    private var connectionLabel: String {
        switch model.connection {
        case .ready: return "已连接"
        case .reconnecting: return "重连中"
        case .connecting, .authenticating: return "连接中"
        case .unpaired: return "未配对"
        case .disconnected: return "未连接"
        case .failed: return "连接失败"
        }
    }

    private func hostAction() {
        if model.pairing == nil {
            showSettings = true
        } else {
            model.connect()
        }
    }

    private func openRun(_ run: Run) {
        guard let chat = model.chats.first(where: { $0.runID == run.id && $0.hostID == run.hostID }) else { return }
        onSelectChat(chat.id)
    }

    private func createAndSelectTerminal(projectID: String, preset: TerminalPreset?) {
        Task {
            if let created = await model.createProjectTerminal(projectID: projectID, preset: preset) {
                onSelectProjectTerminal(projectID, created.address)
            }
        }
    }

    private func projectKey(_ section: PadSidebarSection) -> String {
        section.hostID.isEmpty
            ? section.projectID
            : "\(section.hostID).\(section.projectID)"
    }

    private func botKey(_ project: BotProject) -> String {
        project.hostID.isEmpty
            ? project.projectID
            : "\(project.hostID).\(project.projectID)"
    }

    private func accessibilityLabel(for chat: ChatSummary) -> String {
        var parts = [chat.title]
        if chat.needsApproval || chat.needsAnswer {
            parts.append("等你")
        } else if chat.status == .running {
            parts.append("运行中")
        } else if model.isChatUnread(chat.id) {
            parts.append("未读")
        }
        return parts.joined(separator: "，")
    }
}
