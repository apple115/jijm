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
    let chatID: String?

    var body: some View {
        switch target {
        case .chat:
            if let chatID, !chatID.isEmpty {
                ChatTerminalView(chatID: chatID, embedded: true)
                    .id(chatID)
            } else {
                ContentUnavailableView(
                    "请先选择一个对话",
                    systemImage: "terminal",
                    description: Text("终端属于当前对话，归档或删除对话时自动关闭。")
                )
            }
        case .run(let runID, _):
            if let run = model.runs.first(where: { $0.id == runID }) {
                ScrollView {
                    Text(run.terminalText.isEmpty ? "暂无终端输出" : run.terminalText)
                        .font(.system(.caption, design: .monospaced))
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .padding(16)
                        .textSelection(.enabled)
                }
            } else if let chatID, !chatID.isEmpty {
                ChatTerminalView(chatID: chatID, embedded: true)
                    .id(chatID)
            } else {
                ContentUnavailableView("暂无终端", systemImage: "terminal")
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
