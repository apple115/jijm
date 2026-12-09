import SwiftUI

struct iPadFilesDrawer: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss

    @Binding var projectID: String?

    private var activeProject: ProjectSummary? {
        if let projectID, let found = model.projects.first(where: { $0.id == projectID }) {
            return found
        }
        return model.projects.first
    }

    var body: some View {
        NavigationStack {
            Group {
                if let project = activeProject {
                    ChatFilesPane(projectID: project.id)
                } else {
                    ContentUnavailableView(
                        "暂无可用项目",
                        systemImage: "folder.badge.questionmark",
                        description: Text("连接 Mac 主机并选择项目后即可在此浏览文件。")
                    )
                }
            }
            .navigationTitle(activeProject?.displayName ?? "文件")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .topBarLeading) {
                    if model.projects.count > 1 {
                        Menu {
                            ForEach(model.projects) { project in
                                Button {
                                    projectID = project.id
                                } label: {
                                    if project.id == activeProject?.id {
                                        Label(project.displayName, systemImage: "checkmark")
                                    } else {
                                        Text(project.displayName)
                                    }
                                }
                            }
                        } label: {
                            Label("切换项目", systemImage: "folder")
                        }
                    }
                }
                ToolbarItem(placement: .topBarTrailing) {
                    Button("完成") {
                        dismiss()
                    }
                }
            }
        }
    }
}
