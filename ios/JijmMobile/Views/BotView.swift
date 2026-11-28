import SwiftUI

// MARK: - Presentation helpers

enum BotPresentation {
    static func groupTitle(_ group: BotBoardGroupPayload) -> String {
        if !group.title.isEmpty && group.title != group.key { return group.title }
        switch group.key {
        case "running": return "进行中"
        case "waiting": return "等你"
        case "done": return "完成"
        case "anomaly": return "异常"
        default: return group.key
        }
    }

    /// 等你 is the one group a person must act on, so it takes the accent; 异常
    /// keeps the failure ink. Everything else stays secondary.
    static func groupColor(_ key: String) -> Color {
        switch key {
        case "waiting": return Theme.accent
        case "anomaly": return Theme.danger
        default: return Theme.faint
        }
    }

    static func chatStatus(_ status: ChatStatus) -> String {
        switch status {
        case .running: return "进行中"
        case .blocked: return "等你处理"
        case .done: return "完成"
        case .idle: return "空闲"
        }
    }

    /// Relative last activity, in the same vocabulary as the sidebar's age. An
    /// unknown time stays empty rather than inventing "now".
    static func relative(_ ms: Int64, now: Date = Date()) -> String {
        guard ms > 0 else { return "" }
        let at = Date(timeIntervalSince1970: Double(ms) / 1000)
        let seconds = max(0, now.timeIntervalSince(at))
        switch seconds {
        case ..<60:
            return "刚刚"
        case ..<3600:
            return "\(Int(seconds / 60)) 分钟前"
        case ..<86_400:
            return "\(Int(seconds / 3600)) 小时前"
        case ..<(86_400 * 7):
            return "\(Int(seconds / 86_400)) 天前"
        default:
            let formatter = DateFormatter()
            formatter.locale = Locale(identifier: "en_US_POSIX")
            formatter.dateFormat = "M月d日"
            return formatter.string(from: at)
        }
    }

    static func goalStatus(_ status: String) -> String {
        switch status {
        case "active": return "进行中"
        case "paused": return "暂停"
        case "done": return "完成"
        case "dropped": return "放弃"
        default: return status
        }
    }

    static func goalStatusColor(_ status: String) -> Color {
        switch status {
        case "active": return Theme.accent
        case "dropped": return Theme.danger
        default: return Theme.muted
        }
    }

    static func kindLabel(_ kind: String) -> String {
        switch kind {
        case "instruction": return "指令"
        case "note": return "笔记"
        case "decision": return "决策"
        case "goal": return "目标"
        default: return kind
        }
    }

    static func scopeLabel(_ scope: String) -> String {
        switch scope {
        case "global": return "全局"
        case "project": return "项目"
        default: return scope
        }
    }
}

// MARK: - Shared subviews

/// One quiet pill used by the header's three actions.
struct BotActionPill: View {
    let icon: String
    let title: String
    let identifier: String
    let label: String
    let hint: String
    let action: () -> Void

    var body: some View {
        Button(action: action) {
            HStack(spacing: 4) {
                Image(systemName: icon)
                    .font(.system(size: 11, weight: .medium))
                Text(title)
                    .font(Theme.text(12))
                    .lineLimit(1)
            }
            .foregroundStyle(Theme.muted)
            .padding(.horizontal, 9)
            .frame(height: 28)
            .background(Theme.raise, in: Capsule())
            .overlay {
                Capsule().strokeBorder(Theme.line, lineWidth: 0.5)
            }
            .contentShape(Capsule())
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier(identifier)
        .accessibilityLabel(label)
        .accessibilityHint(hint)
    }
}

/// The project bots this host pool knows. It only appears when there is more
/// than one, so the common single-project phone stays one page.
struct BotProjectPicker: View {
    let projects: [BotProject]
    let selectedID: String?
    let showsHost: Bool
    let idPrefix: String
    let onSelect: (BotProject) -> Void

    var body: some View {
        ScrollView(.horizontal, showsIndicators: false) {
            HStack(spacing: 7) {
                ForEach(projects) { project in
                    Button {
                        onSelect(project)
                    } label: {
                        HStack(spacing: 5) {
                            Text(project.botName)
                                .font(Theme.text(12, weight: project.id == selectedID ? .semibold : .regular))
                                .foregroundStyle(project.id == selectedID ? Theme.accent : Theme.muted)
                                .lineLimit(1)
                            let host = hostLabel(project)
                            if !host.isEmpty {
                                Text(host)
                                    .font(Theme.text(10))
                                    .foregroundStyle(Theme.faint)
                                    .lineLimit(1)
                            }
                        }
                        .padding(.horizontal, 10)
                        .frame(height: 30)
                        .background(
                            project.id == selectedID ? Theme.accentSoft : Theme.surface,
                            in: Capsule()
                        )
                        .overlay {
                            Capsule().strokeBorder(
                                project.id == selectedID ? Theme.accent.opacity(0.3) : Theme.line,
                                lineWidth: 0.5
                            )
                        }
                        .contentShape(Capsule())
                    }
                    .buttonStyle(.plain)
                    .accessibilityIdentifier("\(idPrefix).project.pick.\(project.projectID)")
                    .accessibilityLabel(chipLabel(project))
                    .accessibilityAddTraits(project.id == selectedID ? .isSelected : [])
                }
            }
            .padding(.horizontal, 16)
            .padding(.vertical, 2)
        }
    }

    /// The host's display name, when more than one host is connected. An
    /// unknown host name hides the label rather than showing a raw id.
    private func hostLabel(_ project: BotProject) -> String {
        guard showsHost else { return "" }
        return project.hostName.trimmingCharacters(in: .whitespacesAndNewlines)
    }

    /// VoiceOver reads the bot's name first, then the project, then the host
    /// when it is shown, so two same-named bots stay apart.
    private func chipLabel(_ project: BotProject) -> String {
        let label = "\(project.botName)，项目 \(project.projectName)"
        let host = hostLabel(project)
        return host.isEmpty ? label : "\(label)，\(host)"
    }
}

/// The bot's identity row: its chat title, the project and the deterministic
/// status, plus the three read-only actions.
struct BotHeader: View {
    let project: BotProject
    let chatTitle: String
    let status: String
    let idPrefix: String
    let onOpenChat: () -> Void
    let onGoals: () -> Void
    let onMemory: () -> Void
    let onRename: (String) -> Void

    @State private var showRename = false
    @State private var renameText = ""

    var body: some View {
        HStack(alignment: .top, spacing: 10) {
            Image(systemName: "sparkles")
                .font(.system(size: 15, weight: .medium))
                .foregroundStyle(Theme.accent)
                .frame(width: 22, height: 22)

            VStack(alignment: .leading, spacing: 3) {
                HStack(spacing: 0) {
                    Text(chatTitle)
                        .font(Theme.text(16, weight: .semibold))
                        .foregroundStyle(Theme.text)
                        .lineLimit(1)
                        .accessibilityIdentifier("\(idPrefix).title")

                    // One quiet pencil beside the title. Its 44pt target sits
                    // inside the row the action pills already set the height
                    // of, so the header keeps its size.
                    Button {
                        renameText = chatTitle
                        showRename = true
                    } label: {
                        Image(systemName: "pencil")
                            .font(.system(size: 11, weight: .medium))
                            .foregroundStyle(Theme.faint)
                            .frame(width: 44, height: 44)
                            .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                    .accessibilityIdentifier("\(idPrefix).rename")
                    .accessibilityLabel("重命名 Bot")
                    .accessibilityHint("修改这个项目 bot 的名字")
                }
                .fixedSize(horizontal: false, vertical: true)

                HStack(spacing: 5) {
                    Text(project.projectName)
                        .font(Theme.text(12))
                        .foregroundStyle(Theme.muted)
                        .lineLimit(1)
                        .accessibilityIdentifier("\(idPrefix).project")

                    Text("·")
                        .font(Theme.text(12))
                        .foregroundStyle(Theme.faint)

                    Text(status)
                        .font(Theme.text(12))
                        .foregroundStyle(status == "进行中" ? Theme.accent : Theme.muted)
                        .lineLimit(1)
                        .accessibilityIdentifier("\(idPrefix).status")
                }
            }
            .frame(maxWidth: .infinity, alignment: .leading)

            VStack(alignment: .trailing, spacing: 6) {
                BotActionPill(
                    icon: "bubble.left",
                    title: "会话",
                    identifier: "\(idPrefix).chat.open",
                    label: "打开 bot 会话",
                    hint: "打开这个项目的 bot 对话",
                    action: onOpenChat
                )
                HStack(spacing: 6) {
                    BotActionPill(
                        icon: "target",
                        title: "目标",
                        identifier: "\(idPrefix).goals",
                        label: "查看目标",
                        hint: "只读查看项目目标、计划和进度",
                        action: onGoals
                    )
                    BotActionPill(
                        icon: "books.vertical",
                        title: "记忆",
                        identifier: "\(idPrefix).memory",
                        label: "查看记忆",
                        hint: "只读查看项目记忆、待确认和已删除",
                        action: onMemory
                    )
                }
            }
            .fixedSize()
        }
        .padding(.horizontal, 16)
        .padding(.top, 8)
        .padding(.bottom, 10)
        .alert("重命名 Bot", isPresented: $showRename) {
            TextField("名称", text: $renameText)
            Button("保存") {
                submitRename()
            }
            .disabled(trimmedRename.isEmpty)
            .accessibilityIdentifier("\(idPrefix).rename.confirm")
            .accessibilityLabel("保存")
            Button("取消", role: .cancel) {}
        }
    }

    private var trimmedRename: String {
        renameText.trimmingCharacters(in: .whitespacesAndNewlines)
    }

    /// Alert buttons may ignore `.disabled`, so an empty name is stopped here
    /// as well as in the button's own state.
    private func submitRename() {
        let name = trimmedRename
        guard !name.isEmpty else { return }
        onRename(name)
    }
}

struct BotBoardSection: Identifiable, Equatable {
    let key: String
    let title: String
    let rows: [BotBoardRowPayload]
    let hiddenCount: Int

    var id: String { key }
    var totalCount: Int { rows.count + hiddenCount }
    var showsToggle: Bool { key == "done" && totalCount > BotBoardSectionPlan.doneLimit }
}

enum BotBoardSectionPlan {
    static let order = ["running", "anomaly", "waiting", "done"]
    static let doneLimit = 5

    static func sections(_ board: BotBoardPayload, showAllDone: Bool) -> [BotBoardSection] {
        order.compactMap { key in
            let group = board.group(key)
            let sorted = group.rows.enumerated().sorted { left, right in
                if left.element.lastActivityMS != right.element.lastActivityMS {
                    return left.element.lastActivityMS > right.element.lastActivityMS
                }
                return left.offset < right.offset
            }.map(\.element)
            guard !sorted.isEmpty else { return nil }
            let hidden = key == "done" && !showAllDone ? max(0, sorted.count - doneLimit) : 0
            return BotBoardSection(
                key: key,
                title: BotPresentation.groupTitle(group),
                rows: hidden > 0 ? Array(sorted.prefix(doneLimit)) : sorted,
                hiddenCount: hidden
            )
        }
    }
}

struct BotBoardSections: View {
    let board: BotBoardPayload
    let idPrefix: String
    let now: Date
    let onOpen: (String) -> Void

    @State private var showAllDone = false

    private var sections: [BotBoardSection] {
        BotBoardSectionPlan.sections(board, showAllDone: showAllDone)
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            Color.clear
                .frame(width: 1, height: 1)
                .accessibilityElement()
                .accessibilityIdentifier("\(idPrefix).board")

            ForEach(sections) { section in
                group(section)
            }
        }
    }

    private func group(_ section: BotBoardSection) -> some View {
        VStack(alignment: .leading, spacing: 6) {
            HStack(spacing: 6) {
                Text(section.title)
                    .font(Theme.text(12, weight: .semibold))
                    .foregroundStyle(BotPresentation.groupColor(section.key))
                Text("\(section.totalCount)")
                    .font(Theme.mono(10))
                    .foregroundStyle(Theme.faint)
                Spacer(minLength: 0)
            }
            .padding(.horizontal, 16)
            .accessibilityElement(children: .combine)
            .accessibilityIdentifier("\(idPrefix).group.\(section.key)")
            .accessibilityLabel("\(section.title)，\(section.totalCount) 个")

            VStack(spacing: 0) {
                ForEach(Array(section.rows.enumerated()), id: \.element.id) { index, row in
                    BotBoardRowView(
                        row: row,
                        idPrefix: idPrefix,
                        now: now,
                        onOpen: onOpen
                    )
                    if index < section.rows.count - 1 || section.showsToggle {
                        Hairline().padding(.leading, 12)
                    }
                }
                if section.showsToggle {
                    doneToggle(total: section.totalCount)
                }
            }
            .background(Theme.surface, in: RoundedRectangle(cornerRadius: 13, style: .continuous))
            .overlay {
                RoundedRectangle(cornerRadius: 13, style: .continuous)
                    .strokeBorder(Theme.line, lineWidth: 0.5)
            }
            .padding(.horizontal, 16)
        }
    }

    private func doneToggle(total: Int) -> some View {
        Button {
            showAllDone.toggle()
        } label: {
            HStack(spacing: 6) {
                Text(showAllDone ? "收起" : "展开全部 \(total) 条")
                    .font(Theme.text(12))
                    .foregroundStyle(Theme.muted)
                Spacer(minLength: 0)
                Image(systemName: showAllDone ? "chevron.up" : "chevron.down")
                    .font(.system(size: 10, weight: .semibold))
                    .foregroundStyle(Theme.faint)
            }
            .padding(.horizontal, 12)
            .frame(height: 38)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier("\(idPrefix).board.done.toggle")
        .accessibilityLabel(showAllDone ? "收起" : "展开全部 \(total) 条")
    }
}

struct BotBoardRowView: View {
    let row: BotBoardRowPayload
    let idPrefix: String
    let now: Date
    let onOpen: (String) -> Void

    private var title: String { row.title.isEmpty ? row.chatID : row.title }

    private var label: String {
        row.status.isEmpty ? title : "\(title)，\(row.status)"
    }

    var body: some View {
        Button {
            onOpen(row.chatID)
        } label: {
            HStack(alignment: .top, spacing: 10) {
                Text(title)
                    .font(Theme.text(13))
                    .foregroundStyle(Theme.text)
                    .lineLimit(2)
                    .multilineTextAlignment(.leading)
                    .frame(maxWidth: .infinity, alignment: .leading)

                Text(BotPresentation.relative(row.lastActivityMS, now: now))
                    .font(Theme.mono(10))
                    .foregroundStyle(Theme.faint)
                    .lineLimit(1)
                    .padding(.top, 2)
                    .frame(minWidth: 44, alignment: .trailing)
            }
            .padding(.horizontal, 12)
            .padding(.vertical, 10)
            .frame(minHeight: 40)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier("\(idPrefix).row.\(row.chatID)")
        .accessibilityLabel(label)
        .accessibilityHint("打开这个对话")
    }
}

/// The loading, error, offline and empty states the three bot screens share.
struct BotStateView: View {
    enum Kind {
        case loading
        case empty(title: String, detail: String)
        case offline
        case error(String)
        case unsupported
    }

    let kind: Kind
    let idPrefix: String
    var retry: (() -> Void)?

    var body: some View {
        VStack(spacing: 8) {
            switch kind {
            case .loading:
                ProgressView()
                    .controlSize(.small)
                    .tint(Theme.accent)
                Text("正在读取…")
                    .font(Theme.text(12))
                    .foregroundStyle(Theme.faint)
                    .accessibilityIdentifier("\(idPrefix).loading")

            case .empty(let title, let detail):
                Image(systemName: "sparkles")
                    .font(.system(size: 20))
                    .foregroundStyle(Theme.faint)
                Text(title)
                    .font(Theme.text(13, weight: .semibold))
                    .foregroundStyle(Theme.muted)
                    .accessibilityIdentifier("\(idPrefix).empty")
                Text(detail)
                    .font(Theme.text(12))
                    .foregroundStyle(Theme.faint)
                    .multilineTextAlignment(.center)
                    .fixedSize(horizontal: false, vertical: true)

            case .offline:
                Image(systemName: "wifi.slash")
                    .font(.system(size: 18))
                    .foregroundStyle(Theme.faint)
                Text("离线 · 显示上次读取的看板")
                    .font(Theme.text(12))
                    .foregroundStyle(Theme.muted)
                    .accessibilityIdentifier("\(idPrefix).offline")
                Text("重新连接后会自动刷新。")
                    .font(Theme.text(11.5))
                    .foregroundStyle(Theme.faint)

            case .error(let message):
                Image(systemName: "exclamationmark.circle")
                    .font(.system(size: 18))
                    .foregroundStyle(Theme.danger)
                Text(message)
                    .font(Theme.text(12))
                    .foregroundStyle(Theme.danger)
                    .multilineTextAlignment(.center)
                    .fixedSize(horizontal: false, vertical: true)
                    .accessibilityIdentifier("\(idPrefix).error")
                if let retry {
                    retryButton(retry)
                }

            case .unsupported:
                Image(systemName: "sparkles")
                    .font(.system(size: 20))
                    .foregroundStyle(Theme.faint)
                Text("这台 Mac 还不支持项目 bot")
                    .font(Theme.text(13, weight: .semibold))
                    .foregroundStyle(Theme.muted)
                Text("升级桌面端后这里会显示看板。")
                    .font(Theme.text(12))
                    .foregroundStyle(Theme.faint)
            }
        }
        .frame(maxWidth: .infinity)
        .padding(.vertical, 22)
        .padding(.horizontal, 24)
        .accessibilityElement(children: .contain)
    }

    private func retryButton(_ action: @escaping () -> Void) -> some View {
        Button(action: action) {
            Text("重试")
                .font(Theme.text(12, weight: .semibold))
                .foregroundStyle(Theme.accent)
                .padding(.horizontal, 16)
                .frame(height: 32)
                .background(Theme.accentSoft, in: Capsule())
                .overlay {
                    Capsule().strokeBorder(Theme.accent.opacity(0.25), lineWidth: 0.5)
                }
                .contentShape(Capsule())
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier("\(idPrefix).retry")
        .accessibilityLabel("重试")
    }
}

// MARK: - Goals sheet

/// The project's goals, read-only: status, plan with done markers, progress
/// conclusions and how many chats or runs are linked.
struct BotGoalsSheet: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss

    let project: BotProject
    let idPrefix: String

    /// The sheet is presented from either surface, so its own close control is
    /// the only way out besides the system swipe.
    var onClose: (() -> Void)?

    private var state: BotGoalsState { model.botGoalsState(project) }

    var body: some View {
        NavigationStack {
            content
                .background(Theme.background)
                .navigationTitle("目标")
                .navigationBarTitleDisplayMode(.inline)
                .toolbar {
                    ToolbarItem(placement: .topBarTrailing) {
                        Button {
                            onClose?()
                            dismiss()
                        } label: {
                            Image(systemName: "xmark")
                                .font(.system(size: 13, weight: .semibold))
                                .foregroundStyle(Theme.muted)
                                .frame(width: 44, height: 44)
                                .contentShape(Rectangle())
                        }
                        .buttonStyle(.plain)
                        .accessibilityIdentifier("\(idPrefix).goals.close")
                        .accessibilityLabel("关闭")
                    }
                .jijmPlainBackground()
                }
            .refreshable { await model.loadBotGoals(project) }
            .task { await model.loadBotGoals(project) }
        }
        .tint(Theme.accent)
    }

    @ViewBuilder
    private var content: some View {
        if let error = state.error, !state.loaded {
            ScrollView {
                BotStateView(kind: .error(error), idPrefix: idPrefix) {
                    Task { await model.loadBotGoals(project) }
                }
            }
        } else if !state.loaded {
            ScrollView {
                BotStateView(kind: .loading, idPrefix: idPrefix)
            }
        } else if let goals = state.goals, goals.goals.isEmpty {
            ScrollView {
                BotStateView(
                    kind: .empty(title: "还没有目标", detail: "bot 拆出目标后会出现在这里。"),
                    idPrefix: idPrefix
                )
            }
        } else if let goals = state.goals {
            ScrollView {
                VStack(spacing: 10) {
                    ForEach(goals.goals) { goal in
                        BotGoalCard(goal: goal, idPrefix: idPrefix)
                    }
                    if goals.truncated {
                        Text("只显示了一部分目标")
                            .font(Theme.text(11))
                            .foregroundStyle(Theme.faint)
                    }
                    if let error = state.error {
                        Text(error)
                            .font(Theme.text(11.5))
                            .foregroundStyle(Theme.danger)
                            .multilineTextAlignment(.center)
                            .accessibilityIdentifier("\(idPrefix).goals.error")
                    }
                }
                .padding(16)
            }
        }
    }
}

/// One goal card: title, status, plan and progress.
struct BotGoalCard: View {
    let goal: BotGoalPayload
    let idPrefix: String

    var body: some View {
        VStack(alignment: .leading, spacing: 7) {
            HStack(spacing: 8) {
                Text(goal.title.isEmpty ? goal.id : goal.title)
                    .font(Theme.text(13, weight: .semibold))
                    .foregroundStyle(Theme.text)
                    .lineLimit(2)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .accessibilityIdentifier("\(idPrefix).goal.\(goal.id)")

                if !goal.plan.isEmpty {
                    Text("\(goal.doneSteps)/\(goal.plan.count)")
                        .font(Theme.mono(10))
                        .foregroundStyle(Theme.faint)
                }

                Text(BotPresentation.goalStatus(goal.status))
                    .font(Theme.text(11.5))
                    .foregroundStyle(BotPresentation.goalStatusColor(goal.status))
                    .lineLimit(1)
            }

            ForEach(goal.plan) { step in
                HStack(alignment: .top, spacing: 6) {
                    Image(systemName: step.done ? "checkmark" : "circle")
                        .font(.system(size: step.done ? 9 : 8, weight: .medium))
                        .foregroundStyle(step.done ? Theme.muted : Theme.faint)
                        .frame(width: 12, height: 14)
                    Text(step.text)
                        .font(Theme.text(12))
                        .foregroundStyle(step.done ? Theme.faint : Theme.muted)
                        .strikethrough(step.done, color: Theme.faint)
                        .fixedSize(horizontal: false, vertical: true)
                }
            }

            if let last = goal.progress.last {
                HStack(alignment: .top, spacing: 6) {
                    Text("进度")
                        .font(Theme.text(11))
                        .foregroundStyle(Theme.faint)
                    Text(last.conclusion)
                        .font(Theme.text(11.5))
                        .foregroundStyle(Theme.muted)
                        .fixedSize(horizontal: false, vertical: true)
                        .accessibilityIdentifier("\(idPrefix).goal.\(goal.id).progress")
                }
            }
            if goal.progress.count > 1 {
                Text("共 \(goal.progress.count) 条进度")
                    .font(Theme.mono(10))
                    .foregroundStyle(Theme.faint)
            }

            if !goal.chats.isEmpty || !goal.runs.isEmpty {
                HStack(spacing: 8) {
                    if !goal.chats.isEmpty {
                        Label("\(goal.chats.count) 个对话", systemImage: "bubble.left")
                            .font(Theme.text(11))
                            .foregroundStyle(Theme.faint)
                    }
                    if !goal.runs.isEmpty {
                        Label("\(goal.runs.count) 次运行", systemImage: "terminal")
                            .font(Theme.text(11))
                            .foregroundStyle(Theme.faint)
                    }
                }
            }
        }
        .padding(12)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(Theme.surface, in: RoundedRectangle(cornerRadius: 13, style: .continuous))
        .overlay {
            RoundedRectangle(cornerRadius: 13, style: .continuous)
                .strokeBorder(Theme.line, lineWidth: 0.5)
        }
    }
}

// MARK: - Memory sheet

/// The read-only filters over the returned memory, pending candidates and
/// deletion records.
enum BotMemoryFilter: String, CaseIterable, Identifiable {
    case all
    case core
    case fact
    case decision
    case goal
    case pending
    case deleted

    var id: String { rawValue }

    var title: String {
        switch self {
        case .all: return "全部"
        case .core: return "核心"
        case .fact: return "事实"
        case .decision: return "决策"
        case .goal: return "目标"
        case .pending: return "待确认"
        case .deleted: return "已删除"
        }
    }
}

/// One row of the memory list, whichever list it came from.
enum BotMemoryRow: Identifiable {
    case entry(BotMemoryEntryPayload)
    case goal(BotGoalPayload)
    case pending(BotMemoryPendingPayload)
    case tombstone(BotMemoryTombstonePayload)

    var id: String {
        switch self {
        case .entry(let entry): return "entry-\(entry.id)"
        case .goal(let goal): return "goal-\(goal.id)"
        case .pending(let pending): return "pending-\(pending.id)"
        case .tombstone(let tombstone): return "tombstone-\(tombstone.id)"
        }
    }

    var title: String {
        switch self {
        case .entry(let entry): return entry.body
        case .goal(let goal): return goal.title.isEmpty ? goal.id : goal.title
        case .pending(let pending): return pending.body
        case .tombstone(let tombstone): return tombstone.body.isEmpty ? tombstone.id : tombstone.body
        }
    }

    var subtitle: String {
        switch self {
        case .entry(let entry):
            var parts = [BotPresentation.scopeLabel(entry.scope), BotPresentation.kindLabel(entry.kind)]
            if entry.core { parts.append("核心") }
            if entry.fact { parts.append("事实") }
            if !entry.active { parts.append("已失效") }
            return parts.joined(separator: " · ")
        case .goal(let goal):
            return "目标 · \(BotPresentation.goalStatus(goal.status))"
        case .pending(let pending):
            return "待确认 · \(BotPresentation.kindLabel(pending.kind))"
        case .tombstone:
            return "已删除"
        }
    }

    var statusColor: Color {
        switch self {
        case .entry(let entry):
            return entry.active ? Theme.muted : Theme.faint
        case .goal(let goal):
            return BotPresentation.goalStatusColor(goal.status)
        case .pending:
            return Theme.accent
        case .tombstone:
            return Theme.danger
        }
    }
}

struct BotMemorySheet: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss

    let project: BotProject
    let idPrefix: String
    var onClose: (() -> Void)?

    @State private var filter: BotMemoryFilter = .all

    private var state: BotMemoryState { model.botMemoryState(project) }

    var body: some View {
        NavigationStack {
            VStack(spacing: 0) {
                // The close control lives in the sheet's own header rather than
                // in a toolbar item: iOS 26.5 rebuilds the toolbar when the
                // list filter changes and drops its accessibility identifier,
                // which would take away the smoke test's and VoiceOver's only
                // way out of the sheet. An in-content button keeps one stable
                // `bot.memory.close` for the sheet's whole lifetime.
                header
                Hairline()
                filterBar
                Hairline()
                content
            }
            .background(Theme.background)
            .refreshable { await model.loadBotMemory(project) }
            .task { await model.loadBotMemory(project) }
        }
        .tint(Theme.accent)
    }

    private var header: some View {
        HStack(spacing: 8) {
            Text("记忆")
                .font(Theme.text(15, weight: .semibold))
                .foregroundStyle(Theme.text)
                .accessibilityAddTraits(.isHeader)

            Spacer(minLength: 8)

            Button {
                onClose?()
                dismiss()
            } label: {
                Image(systemName: "xmark")
                    .font(.system(size: 13, weight: .semibold))
                    .foregroundStyle(Theme.muted)
                    .frame(width: 44, height: 44)
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityIdentifier("\(idPrefix).memory.close")
            .accessibilityLabel("关闭")
            .accessibilityHint("关闭记忆")
        }
        .padding(.leading, 16)
        .padding(.trailing, 4)
        .frame(height: 44)
    }

    /// All seven chips have to fit one phone row, because each one is a tap
    /// target the smoke test drives and a chip scrolled off screen cannot be
    /// tapped. The paddings are sized for a 375 pt phone.
    private var filterBar: some View {
        ScrollView(.horizontal, showsIndicators: false) {
            HStack(spacing: 6) {
                ForEach(BotMemoryFilter.allCases) { candidate in
                    Button {
                        filter = candidate
                    } label: {
                        Text(candidate.title)
                            .font(Theme.text(11.5, weight: filter == candidate ? .semibold : .regular))
                            .foregroundStyle(filter == candidate ? Theme.accent : Theme.muted)
                            .padding(.horizontal, 9)
                            .frame(height: 28)
                            .background(
                                filter == candidate ? Theme.accentSoft : Theme.surface,
                                in: Capsule()
                            )
                            .overlay {
                                Capsule().strokeBorder(
                                    filter == candidate ? Theme.accent.opacity(0.3) : Theme.line,
                                    lineWidth: 0.5
                                )
                            }
                            .contentShape(Capsule())
                    }
                    .buttonStyle(.plain)
                    .accessibilityIdentifier("\(idPrefix).memory.filter.\(candidate.rawValue)")
                    .accessibilityLabel(candidate.title)
                    .accessibilityAddTraits(filter == candidate ? .isSelected : [])
                }
            }
            .padding(.horizontal, 16)
            .padding(.vertical, 8)
        }
    }

    @ViewBuilder
    private var content: some View {
        if let error = state.error, !state.loaded {
            ScrollView {
                BotStateView(kind: .error(error), idPrefix: idPrefix) {
                    Task { await model.loadBotMemory(project) }
                }
            }
        } else if !state.loaded {
            ScrollView {
                BotStateView(kind: .loading, idPrefix: idPrefix)
            }
        } else if let memory = state.memory {
            let rows = Self.rows(memory, filter: filter)
            if rows.isEmpty {
                ScrollView {
                    BotStateView(
                        kind: .empty(title: "这一类还没有记录", detail: "换个筛选看看其他记忆。"),
                        idPrefix: idPrefix
                    )
                }
            } else {
                List {
                    ForEach(rows) { row in
                        NavigationLink {
                            BotMemoryDetail(row: row, idPrefix: idPrefix)
                        } label: {
                            VStack(alignment: .leading, spacing: 3) {
                                Text(row.title)
                                    .font(Theme.text(13))
                                    .foregroundStyle(Theme.text)
                                    .lineLimit(3)
                                Text(row.subtitle)
                                    .font(Theme.text(11))
                                    .foregroundStyle(row.statusColor)
                                    .lineLimit(1)
                            }
                            .padding(.vertical, 2)
                        }
                        .listRowBackground(Theme.surface)
                        .accessibilityIdentifier("\(idPrefix).memory.row.\(row.id)")
                    }
                    if memory.truncated {
                        Text("只显示了一部分记忆")
                            .font(Theme.text(11))
                            .foregroundStyle(Theme.faint)
                            .listRowBackground(Theme.background)
                    }
                }
                .listStyle(.plain)
                .scrollContentBackground(.hidden)
            }
        }
    }

    /// One filter's rows. 目标/待确认/已删除 read their own host lists; 全部
    /// interleaves every kind, so the unfiltered page is the whole memory.
    static func rows(_ memory: BotMemoryPayload, filter: BotMemoryFilter) -> [BotMemoryRow] {
        switch filter {
        case .all:
            return memory.entries.map(BotMemoryRow.entry)
                + memory.goals.map(BotMemoryRow.goal)
                + memory.pending.map(BotMemoryRow.pending)
                + memory.tombstones.map(BotMemoryRow.tombstone)
        case .core:
            return memory.entries.filter(\.core).map(BotMemoryRow.entry)
        case .fact:
            return memory.entries.filter(\.fact).map(BotMemoryRow.entry)
        case .decision:
            return memory.entries.filter { $0.kind == "decision" }.map(BotMemoryRow.entry)
        case .goal:
            return memory.goals.map(BotMemoryRow.goal)
        case .pending:
            return memory.pending.map(BotMemoryRow.pending)
        case .deleted:
            return memory.tombstones.map(BotMemoryRow.tombstone)
        }
    }
}

/// One memory record's full text and metadata. Read-only: no edit path.
struct BotMemoryDetail: View {
    let row: BotMemoryRow
    let idPrefix: String

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 12) {
                Text(row.subtitle)
                    .font(Theme.text(11))
                    .foregroundStyle(row.statusColor)
                    .accessibilityIdentifier("\(idPrefix).memory.detail.kind")

                Text(detailText)
                    .font(Theme.text(13))
                    .foregroundStyle(Theme.text)
                    .textSelection(.enabled)
                    .fixedSize(horizontal: false, vertical: true)
                    .accessibilityIdentifier("\(idPrefix).memory.detail.body")

                if let meta = metaLine {
                    Text(meta)
                        .font(Theme.mono(10))
                        .foregroundStyle(Theme.faint)
                        .textSelection(.enabled)
                }
            }
            .frame(maxWidth: .infinity, alignment: .leading)
            .padding(16)
        }
        .background(Theme.background)
        .navigationTitle("记忆详情")
        .navigationBarTitleDisplayMode(.inline)
    }

    /// The record's own text. It is named detailText so it does not shadow the
    /// View's body.
    private var detailText: String {
        switch row {
        case .entry(let entry):
            return entry.tags.isEmpty ? entry.body : entry.body + "\n\n标签：" + entry.tags.joined(separator: "、")
        case .goal(let goal):
            var lines = [goal.title]
            for step in goal.plan {
                lines.append((step.done ? "✓ " : "○ ") + step.text)
            }
            for progress in goal.progress {
                lines.append("· " + progress.conclusion)
            }
            return lines.joined(separator: "\n")
        case .pending(let pending):
            return pending.body
        case .tombstone(let tombstone):
            return tombstone.body
        }
    }

    private var metaLine: String? {
        switch row {
        case .entry(let entry):
            let at = BotPresentation.relative(entry.updatedMS)
            return [entry.id, at].filter { !$0.isEmpty }.joined(separator: " · ")
        case .goal(let goal):
            return goal.id
        case .pending(let pending):
            return [pending.id, BotPresentation.relative(pending.createdMS)]
                .filter { !$0.isEmpty }.joined(separator: " · ")
        case .tombstone(let tombstone):
            return [tombstone.id, BotPresentation.relative(tombstone.deletedMS)]
                .filter { !$0.isEmpty }.joined(separator: " · ")
        }
    }
}

// MARK: - Expanded page

/// The iPad rail's expanded Bot surface: one page with the project's board,
/// its Goals and its Memory. A board row pushes the existing chat onto this
/// page's own stack.
struct BotView: View {
    @Environment(AppModel.self) private var model

    @State private var selectedID: String?
    @State private var path: [BotChatRoute] = []
    @State private var showGoals = false
    @State private var showMemory = false

    private var projects: [BotProject] { model.botProjects }

    private var selected: BotProject? {
        if let selectedID, let match = projects.first(where: { $0.id == selectedID }) {
            return match
        }
        return projects.first
    }

    var body: some View {
        NavigationStack(path: $path) {
            VStack(spacing: 0) {
                pageHeader
                Hairline()
                content
            }
            .background(Theme.background)
            .navigationBarHidden(true)
            .navigationDestination(for: BotChatRoute.self) { route in
                ChatView(chatID: route.chatID)
                    .toolbar(.visible, for: .navigationBar)
            }
        }
        .tint(Theme.accent)
        .task(id: selected?.id) { await refresh() }
        .onChange(of: model.hostEntries) { _, _ in
            Task { await refresh() }
        }
        .sheet(isPresented: $showGoals) {
            if let selected {
                BotGoalsSheet(project: selected, idPrefix: "bot")
            }
        }
        .sheet(isPresented: $showMemory) {
            if let selected {
                BotMemorySheet(project: selected, idPrefix: "bot")
            }
        }
    }

    private var pageHeader: some View {
        HStack(spacing: 4) {
            Text("Bot")
                .font(Theme.text(15, weight: .semibold))
                .foregroundStyle(Theme.text)

            Spacer(minLength: 8)

            Button {
                Task { await refresh() }
            } label: {
                Image(systemName: "arrow.clockwise")
                    .font(.system(size: 17, weight: .regular))
                    .foregroundStyle(Theme.accent)
                    .frame(width: 44, height: 44)
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityIdentifier("bot.refresh")
            .accessibilityLabel("刷新看板")
        }
        .padding(.leading, 16)
        .padding(.trailing, 12)
        .frame(height: 44)
    }

    @ViewBuilder
    private var content: some View {
        if projects.isEmpty {
            ScrollView {
                BotStateView(
                    kind: model.connection.isReady
                        ? .empty(title: "还没有项目 bot", detail: "桌面端为项目创建 bot 后，这里会显示看板和会话。")
                        : .offline,
                    idPrefix: "bot"
                )
            }
            .refreshable { await refresh() }
        } else if let selected {
            ScrollView {
                VStack(alignment: .leading, spacing: 0) {
                    if projects.count > 1 {
                        BotProjectPicker(
                            projects: projects,
                            selectedID: selected.id,
                            showsHost: model.botShowsHostLabel,
                            idPrefix: "bot"
                        ) { project in
                            selectedID = project.id
                        }
                        .padding(.bottom, 2)
                    }

                    BotHeader(
                        project: selected,
                        chatTitle: botChatTitle(selected),
                        status: botChatStatus(selected),
                        idPrefix: "bot",
                        onOpenChat: { path.append(BotChatRoute(chatID: selected.botChatID)) },
                        onGoals: { showGoals = true },
                        onMemory: { showMemory = true },
                        onRename: { name in
                            Task { await model.renameBot(selected, to: name) }
                        }
                    )

                    Hairline()

                    board(selected)
                }
            }
            .refreshable { await refresh() }
        }
    }

    @ViewBuilder
    private func board(_ project: BotProject) -> some View {
        let state = model.botBoardState(project)
        if !model.botHostOnline(project) {
            BotStateView(kind: .offline, idPrefix: "bot")
        }
        if let error = state.error {
            BotStateView(kind: .error(error), idPrefix: "bot") {
                Task { await refresh() }
            }
        } else if !state.loaded {
            BotStateView(kind: .loading, idPrefix: "bot")
        } else if let board = state.board {
            if board.rowCount == 0 {
                BotStateView(
                    kind: .empty(title: "看板还是空的", detail: "bot 派活后，进行中、等你、完成和异常都会出现在这里。"),
                    idPrefix: "bot"
                )
            } else {
                BotBoardSections(
                    board: board,
                    idPrefix: "bot",
                    now: Date()
                ) { chatID in
                    path.append(BotChatRoute(chatID: chatID))
                }
                .padding(.top, 14)
                .padding(.bottom, 24)
            }
        }
    }

    private func botChatTitle(_ project: BotProject) -> String {
        let title = model.chat(id: project.botChatID)?.title ?? ""
        return title.isEmpty ? "Bot" : title
    }

    private func botChatStatus(_ project: BotProject) -> String {
        guard let chat = model.chat(id: project.botChatID) else { return "空闲" }
        return BotPresentation.chatStatus(chat.status)
    }

    private func refresh() async {
        guard let selected else { return }
        await model.refreshBotBoard(selected)
    }
}

/// A board row's push target. It is a distinct type so a chat opened from the
/// Bot tab cannot collide with the chats tab's route.
struct BotChatRoute: Hashable {
    let chatID: String
}
