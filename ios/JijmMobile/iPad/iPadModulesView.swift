import SwiftUI

struct iPadBotView: View {
    @Environment(AppModel.self) private var model

    @Binding var projectID: String?
    let onOpenChat: (String) -> Void

    private var activeProjectID: String? {
        if let projectID, model.botProjects.contains(where: { $0.id == projectID }) {
            return projectID
        }
        return model.botProjects.first?.id ?? projectID ?? model.projects.first?.id
    }

    var body: some View {
        if let targetID = activeProjectID {
            PhoneBotView(
                projectID: targetID,
                onBack: {},
                onOpenChat: onOpenChat
            )
            .id(targetID)
        } else {
            ContentUnavailableView(
                "暂无 Bot",
                systemImage: "cpu",
                description: Text("连接 Mac 主机并创建项目 Bot 后，即可在此查看任务看板、目标与记忆。")
            )
        }
    }
}

struct iPadGitView: View {
    @Environment(AppModel.self) private var model

    @Binding var projectID: String?
    @State private var selectedRepo: String?

    private var activeProject: ProjectSummary? {
        if let projectID, let found = model.projects.first(where: { $0.id == projectID }) {
            return found
        }
        return model.projects.first
    }

    var body: some View {
        Group {
            if let project = activeProject {
                GitChangesView(projectID: project.id, repo: selectedRepo)
                    .id("\(project.id)|\(selectedRepo ?? "")")
            } else {
                ContentUnavailableView(
                    "暂无 Git 仓库",
                    systemImage: "arrow.triangle.branch",
                    description: Text("请先在侧边栏选择一个项目。")
                )
            }
        }
        .onChange(of: activeProject?.id) { _, _ in
            selectedRepo = nil
        }
    }
}

struct iPadTerminalView: View {
    @Environment(AppModel.self) private var model

    @Binding var target: iPadTerminalTarget
    @Binding var projectID: String?

    var body: some View {
        VStack(spacing: 0) {
            terminalPickerBar
            terminalBody
        }
    }

    private var terminalPickerBar: some View {
        HStack(spacing: 10) {
            Picker("终端", selection: $target) {
                Label("本机 Shell", systemImage: "terminal")
                    .tag(iPadTerminalTarget.shell)

                ForEach(model.projects) { project in
                    let terminals = model.projectTerminals[project.id] ?? []
                    ForEach(terminals, id: \.address) { terminal in
                        Label(
                            "\(project.displayName) · \(terminal.name.isEmpty ? terminal.address : terminal.name)",
                            systemImage: "apple.terminal"
                        )
                        .tag(iPadTerminalTarget.project(projectID: project.id, address: terminal.address))
                    }
                }
            }
            .pickerStyle(.menu)
            .tint(Theme.text)

            Spacer()

            if let pid = projectID ?? model.projects.first?.id {
                Button {
                    Task {
                        if let created = await model.createProjectTerminal(projectID: pid, preset: nil) {
                            target = .project(projectID: pid, address: created.address)
                        }
                    }
                } label: {
                    Image(systemName: "plus")
                        .font(.system(size: 14, weight: .medium))
                        .foregroundStyle(Theme.text)
                }
                .buttonStyle(.plain)
            }
        }
        .padding(.horizontal, 16)
        .padding(.vertical, 8)
    }

    @ViewBuilder
    private var terminalBody: some View {
        switch target {
        case .shell:
            ShellView()
        case .project(let pid, let address):
            ProjectTerminalView(
                projectID: pid,
                address: address,
                embedded: true
            )
            .id("\(pid)|\(address)")
        case .run(let runID, _):
            if let run = model.runs.first(where: { $0.id == runID }) {
                ScrollView {
                    Text(run.terminalText.isEmpty ? "暂无终端输出" : run.terminalText)
                        .font(.system(.caption, design: .monospaced))
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .padding(16)
                        .textSelection(.enabled)
                }
            } else {
                ShellView()
            }
        }
    }
}

struct iPadScreenCastView: View {
    @Environment(AppModel.self) private var model

    @State private var selectedHostID: String?

    private var activeHostID: String? {
        if let selectedHostID, model.hostEntries.contains(where: { $0.id == selectedHostID }) {
            return selectedHostID
        }
        return model.screenCastMenuHostID ?? model.hostEntries.first?.id
    }

    var body: some View {
        Group {
            if let hostID = activeHostID {
                ScreenCastView(hostID: hostID)
                    .id(hostID)
            } else {
                ContentUnavailableView(
                    "暂无可投屏主机",
                    systemImage: "display.trianglebadge.exclamationmark",
                    description: Text("连接 Mac 主机后，即可像 iOS 端一样在此直接投屏与控制。")
                )
            }
        }
    }
}
