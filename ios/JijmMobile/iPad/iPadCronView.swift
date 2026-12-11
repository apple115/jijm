import SwiftUI

struct iPadCronView: View {
    @Environment(AppModel.self) private var model

    @Binding var projectID: String?

    @State private var tasks: [ScheduleTaskPayload] = []
    @State private var loading = false
    @State private var errorMessage: String?
    @State private var showNewSheet = false

    private var activeProject: ProjectSummary? {
        if let projectID, let found = model.projects.first(where: { $0.id == projectID }) {
            return found
        }
        return model.projects.first
    }

    var body: some View {
        Group {
            if let project = activeProject {
                cronList(project: project)
            } else {
                ContentUnavailableView(
                    "暂无项目",
                    systemImage: "clock.arrow.2.circlepath",
                    description: Text("请先在侧边栏选择或连接包含项目的 Mac 主机。")
                )
            }
        }
        .task(id: activeProject?.id) {
            await loadTasks()
        }
        .sheet(isPresented: $showNewSheet) {
            if let project = activeProject {
                iPadNewCronSheet(projectID: project.id) { updated in
                    tasks = updated
                }
                .presentationDetents([.medium, .large])
                .presentationDragIndicator(.visible)
            }
        }
    }

    @ViewBuilder
    private func cronList(project: ProjectSummary) -> some View {
        List {
            if model.projects.count > 1 {
                Section {
                    Picker("所属项目", selection: Binding(
                        get: { project.id },
                        set: { projectID = $0 }
                    )) {
                        ForEach(model.projects) { item in
                            Text(item.displayName)
                                .tag(item.id)
                        }
                    }
                }
            }

            if let errorMessage {
                Section {
                    Label(errorMessage, systemImage: "exclamationmark.triangle")
                        .foregroundStyle(Theme.danger)
                        .font(.subheadline)
                }
            }

            Section {
                if loading && tasks.isEmpty {
                    HStack(spacing: 10) {
                        ProgressView()
                        Text("正在加载定时任务…")
                            .foregroundStyle(.secondary)
                    }
                } else if tasks.isEmpty {
                    ContentUnavailableView(
                        "暂无定时任务",
                        systemImage: "clock.badge.questionmark",
                        description: Text("点击右上角 + 创建一条 Cron 定时任务。")
                    )
                    .listRowBackground(Color.clear)
                } else {
                    ForEach(tasks) { task in
                        taskRow(task, projectID: project.id)
                    }
                    .onDelete { offsets in
                        Task {
                            for index in offsets {
                                await deleteTask(tasks[index], projectID: project.id)
                            }
                        }
                    }
                }
            } header: {
                HStack {
                    Text("定时任务 (\(tasks.count))")
                    Spacer()
                    Button {
                        showNewSheet = true
                    } label: {
                        Label("新建", systemImage: "plus")
                            .font(.caption.weight(.semibold))
                    }
                }
            }
        }
        .listStyle(.insetGrouped)
        .scrollContentBackground(.hidden)
        .background(Theme.background)
        .refreshable {
            await loadTasks()
        }
    }

    private func taskRow(_ task: ScheduleTaskPayload, projectID: String) -> some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack(alignment: .center, spacing: 10) {
                VStack(alignment: .leading, spacing: 3) {
                    Text(task.title.isEmpty ? "未命名任务" : task.title)
                        .font(.headline)
                        .foregroundStyle(Theme.text)

                    HStack(spacing: 8) {
                        Text(task.expression)
                            .font(.caption.monospaced())
                            .padding(.horizontal, 8)
                            .padding(.vertical, 3)
                            .background(Theme.raise, in: RoundedRectangle(cornerRadius: 6, style: .continuous))
                            .foregroundStyle(Theme.muted)

                        if let next = task.next, !next.isEmpty {
                            Text("下次: \(next)")
                                .font(.caption)
                                .foregroundStyle(.secondary)
                                .lineLimit(1)
                        }
                    }
                }

                Spacer()

                Toggle("", isOn: Binding(
                    get: { task.enabled },
                    set: { newValue in
                        var updated = task
                        updated.enabled = newValue
                        Task { await saveTask(updated, projectID: projectID) }
                    }
                ))
                .labelsHidden()
            }

            if !task.message.isEmpty {
                Text(task.message)
                    .font(.subheadline)
                    .foregroundStyle(.secondary)
                    .lineLimit(2)
            }

            HStack(spacing: 12) {
                Button {
                    Task { await runTaskNow(task, projectID: projectID) }
                } label: {
                    Label("立即执行", systemImage: "play.fill")
                        .font(.caption.weight(.medium))
                }
                .buttonStyle(.bordered)
                .controlSize(.small)

                Spacer()

                Button(role: .destructive) {
                    Task { await deleteTask(task, projectID: projectID) }
                } label: {
                    Label("删除", systemImage: "trash")
                        .font(.caption)
                }
                .buttonStyle(.borderless)
                .controlSize(.small)
            }
        }
        .padding(.vertical, 4)
    }

    private func loadTasks() async {
        guard let project = activeProject else {
            tasks = []
            return
        }
        loading = true
        errorMessage = nil
        defer { loading = false }
        do {
            let reply = try await model.scheduleList(projectID: project.id)
            tasks = reply.tasks
        } catch {
            errorMessage = error.localizedDescription
        }
    }

    private func saveTask(_ task: ScheduleTaskPayload, projectID: String) async {
        errorMessage = nil
        do {
            let reply = try await model.scheduleSave(projectID: projectID, task: task)
            tasks = reply.tasks
        } catch {
            errorMessage = error.localizedDescription
        }
    }

    private func runTaskNow(_ task: ScheduleTaskPayload, projectID: String) async {
        errorMessage = nil
        do {
            let reply = try await model.scheduleRun(projectID: projectID, task: task)
            if !reply.tasks.isEmpty {
                tasks = reply.tasks
            }
        } catch {
            errorMessage = error.localizedDescription
        }
    }

    private func deleteTask(_ task: ScheduleTaskPayload, projectID: String) async {
        errorMessage = nil
        do {
            let reply = try await model.scheduleDelete(projectID: projectID, task: task)
            tasks = reply.tasks
        } catch {
            errorMessage = error.localizedDescription
        }
    }
}

private struct iPadNewCronSheet: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss

    let projectID: String
    let onSaved: ([ScheduleTaskPayload]) -> Void

    @State private var naturalInput = ""
    @State private var title = ""
    @State private var expression = "0 9 * * *"
    @State private var message = ""
    @State private var parsing = false
    @State private var saving = false
    @State private var errorMessage: String?
    @State private var previewTimes: [String] = []
    @State private var previewError: String?
    @State private var previewing = false

    var body: some View {
        NavigationStack {
            Form {
                Section("自然语言生成（可选）") {
                    TextField("例如：每天早上 9 点检查 Git 状态并汇报", text: $naturalInput)
                    Button {
                        Task { await parseNaturalLanguage() }
                    } label: {
                        HStack {
                            Text("智能解析为 Cron")
                            Spacer()
                            if parsing {
                                ProgressView()
                            }
                        }
                    }
                    .disabled(naturalInput.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty || parsing)
                }

                Section("任务配置") {
                    TextField("任务标题", text: $title)
                    TextField("Cron 表达式（如 0 9 * * *）", text: $expression)
                        .font(.body.monospaced())
                        .textInputAutocapitalization(.never)
                        .autocorrectionDisabled()
                    TextField("触发时发送给编排器的指令", text: $message, axis: .vertical)
                        .lineLimit(3...6)
                }

                Section("下次运行") {
                    if previewing && previewTimes.isEmpty {
                        HStack(spacing: 8) {
                            ProgressView()
                            Text("正在计算…")
                                .foregroundStyle(.secondary)
                        }
                    } else if let previewError, !previewError.isEmpty {
                        Text(previewError)
                            .foregroundStyle(Theme.danger)
                            .font(.caption)
                    } else if previewTimes.isEmpty {
                        Text("填写 Cron 表达式后预览")
                            .foregroundStyle(.secondary)
                    } else {
                        ForEach(previewTimes, id: \.self) { raw in
                            Text(schedulePreviewText(raw))
                                .font(.body.monospaced())
                        }
                    }
                }

                if let errorMessage {
                    Section {
                        Text(errorMessage)
                            .foregroundStyle(Theme.danger)
                            .font(.caption)
                    }
                }
            }
            .navigationTitle("新建定时任务")
            .navigationBarTitleDisplayMode(.inline)
            .task(id: expression) {
                await previewExpression()
            }
            .toolbar {
                ToolbarItem(placement: .topBarLeading) {
                    Button("取消") { dismiss() }
                }
                ToolbarItem(placement: .topBarTrailing) {
                    Button("保存") {
                        Task { await save() }
                    }
                    .disabled(saving || expression.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty || message.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
                }
            }
        }
    }

    private func parseNaturalLanguage() async {
        parsing = true
        errorMessage = nil
        defer { parsing = false }
        do {
            let reply = try await model.scheduleParse(projectID: projectID, text: naturalInput)
            if let draft = reply.draft {
                if !draft.title.isEmpty { title = draft.title }
                if !draft.expression.isEmpty { expression = draft.expression }
                if !draft.message.isEmpty { message = draft.message }
            }
        } catch {
            errorMessage = error.localizedDescription
        }
    }

    private func previewExpression() async {
        let trimmed = expression.trimmingCharacters(in: .whitespacesAndNewlines)
        previewTimes = []
        previewError = nil
        guard !trimmed.isEmpty else { return }
        try? await Task.sleep(nanoseconds: 400_000_000)
        guard !Task.isCancelled else { return }
        previewing = true
        defer { previewing = false }
        do {
            let reply = try await model.schedulePreview(
                projectID: projectID,
                task: ScheduleTaskPayload(projectID: projectID, expression: trimmed)
            )
            guard !Task.isCancelled else { return }
            previewTimes = reply.times
        } catch {
            guard !Task.isCancelled else { return }
            previewError = error.localizedDescription
        }
    }

    private func schedulePreviewText(_ raw: String) -> String {
        let fractional = ISO8601DateFormatter()
        fractional.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        let date = fractional.date(from: raw) ?? ISO8601DateFormatter().date(from: raw)
        guard let date else { return raw }
        return date.formatted(date: .abbreviated, time: .shortened)
    }

    private func save() async {
        saving = true
        errorMessage = nil
        defer { saving = false }
        let task = ScheduleTaskPayload(
            projectID: projectID,
            title: title.trimmingCharacters(in: .whitespacesAndNewlines),
            message: message.trimmingCharacters(in: .whitespacesAndNewlines),
            expression: expression.trimmingCharacters(in: .whitespacesAndNewlines),
            enabled: true
        )
        do {
            let reply = try await model.scheduleSave(projectID: projectID, task: task)
            onSaved(reply.tasks)
            dismiss()
        } catch {
            errorMessage = error.localizedDescription
        }
    }
}
