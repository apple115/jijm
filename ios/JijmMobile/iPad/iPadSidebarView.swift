import SwiftUI

struct iPadSidebarView: View {
    @Environment(AppModel.self) private var model

    @Binding var selectedModule: iPadModule
    @Binding var selectedProjectID: String?
    @Binding var selectedTerminalTarget: iPadTerminalTarget

    let onSelectChat: (String) -> Void
    let onNewChat: (String?) -> Void
    let onOpenSettings: () -> Void
    let onDismiss: () -> Void

    @State private var query = ""

    private var activeProject: ProjectSummary? {
        if let selectedProjectID {
            return model.projects.first { $0.id == selectedProjectID }
        }
        return nil
    }

    private var scopedChats: [ChatSummary] {
        let active = model.chats.filter { $0.archivedAt == 0 }
        let projectChats = active.filter { chat in
            guard let selectedProjectID, !selectedProjectID.isEmpty else { return true }
            return chat.projectID == selectedProjectID
        }
        let terms = query
            .trimmingCharacters(in: .whitespacesAndNewlines)
            .lowercased()
            .split(whereSeparator: \.isWhitespace)
            .map(String.init)
        guard !terms.isEmpty else { return projectChats }
        return projectChats.filter { chat in
            let haystack = "\(chat.title) \(chat.preview) \(chat.project)".lowercased()
            return terms.allSatisfy { haystack.contains($0) }
        }
    }

    private var projectTerminals: [ProjectTerminal] {
        guard let pid = activeProject?.id else { return [] }
        return model.projectTerminals[pid] ?? []
    }

    private var filteredRuns: [Run] {
        guard let pid = activeProject?.id else { return model.runs }
        let scoped = model.runs.filter { $0.projectID == pid }
        return scoped.isEmpty ? model.runs : scoped
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            headerBar

            projectDropdown
                .padding(.horizontal, 14)
                .padding(.bottom, 10)

            moduleList

            searchField
                .padding(.horizontal, 14)
                .padding(.top, 8)
                .padding(.bottom, 6)

            List {
                if !scopedChats.isEmpty {
                    Section("对话") {
                        ForEach(scopedChats) { chat in
                            chatRow(chat)
                        }
                    }
                }

                if !projectTerminals.isEmpty {
                    Section("终端") {
                        ForEach(projectTerminals, id: \.address) { terminal in
                            let pid = activeProject?.id ?? ""
                            let target = iPadTerminalTarget.project(projectID: pid, address: terminal.address)
                            let active = selectedModule == .terminal && selectedTerminalTarget == target
                            Button {
                                selectedTerminalTarget = target
                                selectedModule = .terminal
                                onDismiss()
                            } label: {
                                HStack(spacing: 8) {
                                    Image(systemName: "terminal")
                                        .font(.system(size: 13))
                                        .foregroundStyle(active ? Theme.text : Theme.muted)
                                    Text(terminal.name.isEmpty ? terminal.address : terminal.name)
                                        .font(.system(size: 14))
                                        .foregroundStyle(Theme.text)
                                        .lineLimit(1)
                                    Spacer()
                                }
                            }
                            .listRowBackground(active ? Theme.selectedRow : Color.clear)
                        }
                    }
                }

                if !filteredRuns.isEmpty {
                    Section("运行") {
                        ForEach(filteredRuns, id: \.key) { run in
                            runRow(run)
                        }
                    }
                }
            }
            .listStyle(.sidebar)
            .scrollContentBackground(.hidden)

            footerBar
        }
        .background(Theme.surface.ignoresSafeArea())
    }

    private var headerBar: some View {
        HStack(spacing: 8) {
            Text("jijm")
                .font(.system(size: 17, weight: .semibold))
                .foregroundStyle(Theme.text)

            Spacer()

            Button {
                onNewChat(selectedProjectID)
                onDismiss()
            } label: {
                Image(systemName: "square.and.pencil")
                    .font(.system(size: 15, weight: .medium))
                    .foregroundStyle(Theme.muted)
                    .frame(width: 32, height: 32)
            }
            .buttonStyle(.plain)
            .help("新建对话")

            Button(action: onDismiss) {
                Image(systemName: "sidebar.left")
                    .font(.system(size: 15, weight: .medium))
                    .foregroundStyle(Theme.muted)
                    .frame(width: 32, height: 32)
            }
            .buttonStyle(.plain)
            .help("收起侧边栏")
        }
        .padding(.horizontal, 16)
        .padding(.top, 14)
        .padding(.bottom, 10)
    }

    private var projectDropdown: some View {
        Menu {
            Button {
                selectedProjectID = nil
            } label: {
                if selectedProjectID == nil {
                    Label("全部项目", systemImage: "checkmark")
                } else {
                    Text("全部项目")
                }
            }

            if !model.projects.isEmpty {
                Divider()
                ForEach(model.projects) { project in
                    Button {
                        selectedProjectID = project.id
                    } label: {
                        if selectedProjectID == project.id {
                            Label(project.displayName, systemImage: "checkmark")
                        } else {
                            Text(project.displayName)
                        }
                    }
                }
            }
        } label: {
            HStack(spacing: 8) {
                Image(systemName: "folder")
                    .font(.system(size: 13))
                    .foregroundStyle(Theme.muted)
                Text(activeProject?.displayName ?? "全部项目")
                    .font(.system(size: 14, weight: .medium))
                    .foregroundStyle(Theme.text)
                    .lineLimit(1)
                Spacer()
                Image(systemName: "chevron.up.chevron.down")
                    .font(.system(size: 11, weight: .medium))
                    .foregroundStyle(Theme.faint)
            }
            .padding(.horizontal, 10)
            .padding(.vertical, 8)
            .background(Theme.raise, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
        }
        .buttonStyle(.plain)
    }

    private var moduleList: some View {
        VStack(spacing: 2) {
            ForEach(iPadModule.allCases) { module in
                let active = selectedModule == module
                Button {
                    selectedModule = module
                    onDismiss()
                } label: {
                    HStack(spacing: 10) {
                        Image(systemName: module.systemImage)
                            .font(.system(size: 14, weight: .medium))
                            .frame(width: 20)
                        Text(module.title)
                            .font(.system(size: 14, weight: active ? .semibold : .regular))
                        Spacer()
                    }
                    .foregroundStyle(active ? Theme.text : Theme.muted)
                    .padding(.horizontal, 10)
                    .padding(.vertical, 8)
                    .background(
                        RoundedRectangle(cornerRadius: 8, style: .continuous)
                            .fill(active ? Theme.selectedRow : Color.clear)
                    )
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .hoverEffect(.highlight)
            }
        }
        .padding(.horizontal, 10)
    }

    private var searchField: some View {
        HStack(spacing: 6) {
            Image(systemName: "magnifyingglass")
                .font(.system(size: 12))
                .foregroundStyle(Theme.faint)
            TextField("搜索对话", text: $query)
                .font(.system(size: 13))
                .foregroundStyle(Theme.text)
                .textInputAutocapitalization(.never)
                .autocorrectionDisabled()
            if !query.isEmpty {
                Button {
                    query = ""
                } label: {
                    Image(systemName: "xmark.circle.fill")
                        .font(.system(size: 13))
                        .foregroundStyle(Theme.faint)
                }
                .buttonStyle(.plain)
            }
        }
        .padding(.horizontal, 10)
        .padding(.vertical, 7)
        .background(Theme.raise, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
    }

    private func chatRow(_ chat: ChatSummary) -> some View {
        let active = selectedModule == .chat && model.currentChatID == chat.id
        let isRunning = chat.status == .running
        // A chat whose engine the host reclaimed reads quieter, the same way
        // the phone's list shows it; anything running or unread stays loud.
        let asleep = chat.hibernated && !isRunning && !chat.unread && chat.activityRank == 4
        return Button {
            if !chat.projectID.isEmpty {
                selectedProjectID = chat.projectID
            }
            selectedModule = .chat
            onSelectChat(chat.id)
            onDismiss()
        } label: {
            HStack(spacing: 8) {
                Image(systemName: isRunning ? "bubble.left.and.text.bubble.right" : "bubble.left")
                    .font(.system(size: 13))
                    .foregroundStyle(active ? Theme.text : (asleep ? Theme.faint : Theme.muted))
                Text(chat.title.isEmpty ? "新对话" : chat.title)
                    .font(.system(size: 14, weight: active ? .medium : .regular))
                    .foregroundStyle(asleep ? Theme.text.opacity(0.62) : Theme.text)
                    .lineLimit(1)
                Spacer()
                if isRunning {
                    ProgressView()
                        .controlSize(.mini)
                } else if chat.unread {
                    Circle()
                        .fill(Theme.unread)
                        .frame(width: 6, height: 6)
                }
            }
        }
        .listRowBackground(active ? Theme.selectedRow : Color.clear)
    }

    private func runRow(_ run: Run) -> some View {
        let target = iPadTerminalTarget.run(runID: run.id, chatID: "")
        let active = selectedModule == .terminal && selectedTerminalTarget == target
        return Button {
            selectedTerminalTarget = target
            selectedModule = .terminal
            onDismiss()
        } label: {
            HStack(spacing: 8) {
                Circle()
                    .fill(runStatusColor(run.status))
                    .frame(width: 7, height: 7)
                Text(run.name.isEmpty ? run.id : run.name)
                    .font(.system(size: 14))
                    .foregroundStyle(Theme.text)
                    .lineLimit(1)
                Spacer()
            }
        }
        .listRowBackground(active ? Theme.selectedRow : Color.clear)
    }

    private func runStatusColor(_ status: RunStatus) -> Color {
        switch status {
        case .running: return Theme.ok
        case .awaitingApproval: return Theme.warn
        case .completed, .unknown: return Theme.faint
        }
    }

    private var footerBar: some View {
        HStack(spacing: 10) {
            HStack(spacing: 6) {
                Circle()
                    .fill(model.connection.isReady ? Theme.ok : Theme.warn)
                    .frame(width: 7, height: 7)
                Text(model.connection.isReady ? "已连接" : "未连接")
                    .font(.system(size: 12))
                    .foregroundStyle(Theme.muted)
            }

            Spacer()

            Button {
                onDismiss()
                onOpenSettings()
            } label: {
                Image(systemName: "gearshape")
                    .font(.system(size: 15))
                    .foregroundStyle(Theme.muted)
                    .frame(width: 32, height: 32)
            }
            .buttonStyle(.plain)
        }
        .padding(.horizontal, 16)
        .padding(.vertical, 10)
    }
}
