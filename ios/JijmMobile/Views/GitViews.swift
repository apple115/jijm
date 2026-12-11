import SwiftUI

// MARK: - Status entry marks

struct GitMark: Equatable {
    let text: String
    let foreground: Color
    let background: Color
}

/// The one-letter badge used by the file rows and the diff header. The three
/// designed states are M, A/? and D; anything else keeps git's own letter in
/// a neutral tone rather than pretending to be a modification.
func gitMark(for entry: GitEntryPayload) -> GitMark {
    if entry.x == "?" || entry.y == "?" {
        return GitMark(text: "?", foreground: Theme.ok, background: Theme.okSoft)
    }
    if entry.x == "D" || entry.y == "D" {
        return GitMark(text: "D", foreground: Theme.danger, background: Theme.dangerSoft)
    }
    if entry.x == "A" || entry.y == "A" {
        return GitMark(text: "A", foreground: Theme.ok, background: Theme.okSoft)
    }
    if entry.x == "M" || entry.y == "M" {
        return GitMark(text: "M", foreground: Theme.accent, background: Theme.accentSoft)
    }
    let status = entry.x == " " ? entry.y : entry.x
    let letter = status.trimmingCharacters(in: .whitespaces).uppercased()
    return GitMark(
        text: letter.isEmpty ? "M" : String(letter.prefix(1)),
        foreground: Theme.muted,
        background: Theme.raise
    )
}

struct GitBadge: View {
    let mark: GitMark

    var body: some View {
        Text(mark.text)
            .font(Theme.mono(10, weight: .semibold))
            .foregroundStyle(mark.foreground)
            .frame(width: 18, height: 18)
            .background(
                mark.background,
                in: RoundedRectangle(cornerRadius: 4, style: .continuous)
            )
            .accessibilityHidden(true)
    }
}

// MARK: - diff --stat parsing

struct GitLineCounts: Equatable {
    let additions: Int
    let deletions: Int
}

enum GitStatParser {
    /// Parses `git diff --stat` rows into per-file line counts. The number
    /// before the bar is the exact changed-line total; the +/- glyph ratio is
    /// all git gives us for the split, so a mixed row is scaled by that ratio.
    static func perFile(_ text: String) -> [String: GitLineCounts] {
        var result: [String: GitLineCounts] = [:]
        for line in text.split(separator: "\n", omittingEmptySubsequences: true) {
            guard let bar = line.firstIndex(of: "|") else { continue }
            let path = line[..<bar].trimmingCharacters(in: .whitespaces)
            guard !path.isEmpty else { continue }
            let rest = line[line.index(after: bar)...].trimmingCharacters(in: .whitespaces)
            if let counts = counts(fromStatRow: rest) {
                result[path] = counts
            }
        }
        return result
    }

    static func counts(
        for path: String,
        in stats: [String: GitLineCounts]
    ) -> GitLineCounts? {
        if let exact = stats[path] {
            return exact
        }
        if let match = stats.first(where: { statPath, _ in matches(statPath: statPath, path: path) }) {
            return match.value
        }
        return nil
    }

    /// Reads the exact totals from the "N files changed, X insertions(+),
    /// Y deletions(-)" summary git prints below the rows.
    static func totals(_ text: String) -> GitLineCounts? {
        for line in text.split(separator: "\n", omittingEmptySubsequences: true) {
            guard line.contains("changed") else { continue }
            let additions = number(before: "insertion", in: line)
            let deletions = number(before: "deletion", in: line)
            if additions != nil || deletions != nil {
                return GitLineCounts(
                    additions: additions ?? 0,
                    deletions: deletions ?? 0
                )
            }
        }
        return nil
    }

    private static func counts(fromStatRow row: String) -> GitLineCounts? {
        let plus = row.filter { $0 == "+" }.count
        let minus = row.filter { $0 == "-" }.count
        guard plus + minus > 0 else { return nil }
        let total = leadingNumber(row) ?? (plus + minus)
        if plus == 0 { return GitLineCounts(additions: 0, deletions: total) }
        if minus == 0 { return GitLineCounts(additions: total, deletions: 0) }
        let additions = Int(
            (Double(total) * Double(plus) / Double(plus + minus)).rounded()
        )
        return GitLineCounts(additions: additions, deletions: total - additions)
    }

    private static func leadingNumber(_ text: String) -> Int? {
        let digits = text.prefix { $0.isNumber }
        guard !digits.isEmpty else { return nil }
        return Int(digits)
    }

    private static func number(before word: String, in line: Substring) -> Int? {
        guard let range = line.range(of: word) else { return nil }
        let prefix = line[..<range.lowerBound]
        let digits = String(prefix.reversed().prefix { $0.isNumber }.reversed())
        return Int(digits)
    }

    private static func matches(statPath: String, path: String) -> Bool {
        if statPath == path { return true }
        if statPath.hasPrefix("...") {
            return path.hasSuffix(statPath.dropFirst(3))
        }
        return path.hasSuffix("/" + statPath) || statPath.hasSuffix("/" + path)
    }
}

// MARK: - Folded rows

/// Splits changed rows into the ones the list shows and the ones
/// .gitattributes marks as vendored, generated or binary. Marked rows fold
/// into one collapsed group, since reading their patches is rarely the point;
/// each is still a tap away in the group and its own diff sheet.
enum GitFileFold {
    static func isFolded(_ entry: GitEntryPayload) -> Bool {
        !(entry.fold ?? "").isEmpty
    }

    static func split(
        _ entries: [GitEntryPayload]
    ) -> (shown: [GitEntryPayload], folded: [GitEntryPayload]) {
        var shown: [GitEntryPayload] = []
        var folded: [GitEntryPayload] = []
        for entry in entries {
            if isFolded(entry) {
                folded.append(entry)
            } else {
                shown.append(entry)
            }
        }
        return (shown, folded)
    }

    static func label(_ folded: [GitEntryPayload]) -> String {
        "\(folded.count) 个生成/依赖文件"
    }
}

// MARK: - Changes pane

struct GitWorkspacePicker: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss

    let projectID: String
    let title: String
    let onSelect: (String?) -> Void

    @State private var root = ""
    @State private var groups: [Repository] = []
    @State private var scanNote: String?
    @State private var legacyHost = false
    @State private var loading = true
    @State private var reload = 0

    private struct Repository: Identifiable {
        let path: String
        let worktrees: [GitWorktreePayload]
        let error: String?

        var id: String { path }
    }

    var body: some View {
        NavigationStack {
            List {
                Section(title) {
                    if legacyHost {
                        Button("项目默认工作区", systemImage: "arrow.triangle.branch") {
                            onSelect(nil)
                        }
                    }
                    if let scanNote {
                        Text(scanNote).foregroundStyle(Theme.muted)
                    }
                    if loading {
                        ProgressView("正在查找 Git 工作区…")
                    } else if groups.isEmpty && scanNote == nil && !legacyHost {
                        Text("未找到 Git 仓库").foregroundStyle(Theme.muted)
                    }
                }

                ForEach(groups) { repository in
                    Section(relativePath(repository.path, rootLabel: title)) {
                        ForEach(repository.worktrees) { worktree in
                            workspaceRow(worktree)
                        }
                        if let error = repository.error {
                            Text(error).foregroundStyle(Theme.muted)
                        } else if repository.worktrees.isEmpty {
                            Text("没有可用的工作区").foregroundStyle(Theme.muted)
                        }
                    }
                }
            }
            .navigationTitle("选择 Git 工作区")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button("取消") { dismiss() }
                }
                ToolbarItem(placement: .topBarTrailing) {
                    Button("重新查找", systemImage: "arrow.clockwise") { reload += 1 }
                        .labelStyle(.iconOnly)
                        .disabled(loading)
                }
            }
            .task(id: reload) { await loadRepositories() }
            .onChange(of: model.projectHostReady(projectID)) { _, ready in
                if ready { reload += 1 }
            }
        }
    }

    private func workspaceRow(_ worktree: GitWorktreePayload) -> some View {
        let unavailable = !contains(worktree.path) || worktree.bare == true || worktree.prunable == true
        return Button {
            onSelect(worktree.path)
        } label: {
            HStack(spacing: 10) {
                Image(systemName: "arrow.triangle.branch")
                    .foregroundStyle(Theme.muted)
                    .accessibilityHidden(true)
                VStack(alignment: .leading, spacing: 3) {
                    Text(worktree.title).font(.body.weight(.medium))
                    Text(relativePath(worktree.path, rootLabel: "项目根目录"))
                        .font(.footnote.monospaced())
                        .foregroundStyle(Theme.muted)
                }
                Spacer(minLength: 6)
                if unavailable || worktree.main == true {
                    Text(unavailable ? "不可用" : "主工作区")
                        .font(.caption)
                        .foregroundStyle(Theme.muted)
                }
            }
            .frame(minHeight: 44)
            .contentShape(Rectangle())
        }
        .disabled(unavailable)
    }

    private func contains(_ path: String) -> Bool {
        !root.isEmpty && (path == root || path.hasPrefix(root.hasSuffix("/") ? root : root + "/"))
    }

    private func relativePath(_ path: String, rootLabel: String) -> String {
        guard contains(path) else { return path }
        if path == root { return rootLabel }
        return String(path.dropFirst(root.hasSuffix("/") ? root.count : root.count + 1))
    }

    private func loadRepositories() async {
        loading = true
        groups = []
        scanNote = nil
        legacyHost = false
        defer { if !Task.isCancelled { loading = false } }

        do {
            let result = try await model.gitRepositories(projectID: projectID)
            try Task.checkCancellation()
            root = result.root
            scanNote = result.error ?? (result.limited == true ? "仓库查找结果可能不完整" : nil)
            var seen: Set<String> = []
            for path in result.paths where seen.insert(path).inserted {
                do {
                    let result = try await model.gitWorktrees(projectID: projectID, repo: path)
                    try Task.checkCancellation()
                    seen.formUnion(result.worktrees.map(\.path))
                    let repository = result.worktrees.first(where: { $0.main == true && contains($0.path) })?.path ?? path
                    groups.append(Repository(path: repository, worktrees: result.worktrees, error: result.error))
                } catch {
                    try Task.checkCancellation()
                    groups.append(Repository(path: path, worktrees: [], error: model.gitReadError(error)))
                }
            }
        } catch {
            guard !Task.isCancelled else { return }
            if let error = error as? JijmClientError,
               error.code == "unsupported" || error.message == "unknown method" {
                legacyHost = true
            } else {
                scanNote = model.gitReadError(error)
            }
        }
    }
}

struct GitChangesView: View {
    @Environment(AppModel.self) private var model

    let projectID: String
    var repo: String? = nil

    @State private var diffTarget: GitDiffTarget?
    @State private var commitTarget: GitCommitTarget?
    @State private var foldedFilesOpen = false
    @State private var showBranches = false
    @State private var showHistorySearch = false
    @State private var showStashes = false
    @Namespace private var diffTransitionNamespace

    private var state: GitProjectState? {
        model.gitStates[AppModel.gitStatusKey(projectID: projectID, repo: repo)]
    }

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 14) {
                if let repo {
                    Label(repo, systemImage: "folder")
                        .font(Theme.mono(11.5))
                        .foregroundStyle(Theme.muted)
                        .lineLimit(1)
                        .truncationMode(.head)
                        .accessibilityIdentifier("git.worktree.path")
                }
                if projectID.isEmpty {
                    errorLine("这条运行没有关联项目")
                } else if let state, state.status == nil, let error = state.error {
                    errorLine(error)
                }

                if let status = state?.status {
                    if let error = status.error, !error.isEmpty {
                        errorLine(error)
                    }

                    branchCard(status)

                    // git.status fills every section it can; an error in one
                    // command must not hide rows another one produced.
                    if status.entries.isEmpty {
                        if status.error == nil || status.error?.isEmpty == true {
                            emptyCard
                        }
                    } else {
                        filesCard(status)
                    }

                    if !status.log.isEmpty {
                        historyCard(status)
                    }
                } else if state?.loading == true || (projectID.isEmpty == false && state == nil) {
                    loadingRow
                }

                Text("只读视图 · 不会在手机上执行 git 命令")
                    .font(Theme.text(10.5))
                    .foregroundStyle(Theme.faint)
                    .frame(maxWidth: .infinity)
                    .padding(.top, 2)
                    .accessibilityIdentifier("git.note")
            }
            .padding(.horizontal, 16)
            .padding(.top, 14)
            .padding(.bottom, 10)
        }
        .refreshable {
            await model.loadGit(projectID: projectID, repo: repo)
        }
        .task {
            await model.loadGit(projectID: projectID, repo: repo)
        }
        .onChange(of: model.projectHostReady(projectID)) { _, ready in
            if ready {
                Task { await model.loadGit(projectID: projectID, repo: repo) }
            }
        }
        .sheet(item: $diffTarget) { target in
            GitDiffSheet(projectID: projectID, entry: target.entry, repo: repo)
                .jijmNoticeBanner()
                .presentationDetents([.large])
                .presentationDragIndicator(.visible)
                .navigationTransition(.zoom(sourceID: target.entry.path, in: diffTransitionNamespace))
        }
        .sheet(item: $commitTarget) { target in
            GitCommitSheet(projectID: projectID, commit: target.commit, repo: repo)
                .jijmNoticeBanner()
                .presentationDetents([.large])
                .presentationDragIndicator(.visible)
        }
        .sheet(isPresented: $showBranches) {
            GitBranchesSheet(projectID: projectID, repo: repo)
                .jijmNoticeBanner()
                .presentationDetents([.medium, .large])
                .presentationDragIndicator(.visible)
        }
        .sheet(isPresented: $showHistorySearch) {
            GitHistorySearchSheet(projectID: projectID, repo: repo)
                .jijmNoticeBanner()
                .presentationDetents([.large])
                .presentationDragIndicator(.visible)
        }
        .sheet(isPresented: $showStashes) {
            GitStashesSheet(projectID: projectID, repo: repo)
                .jijmNoticeBanner()
                .presentationDetents([.medium, .large])
                .presentationDragIndicator(.visible)
        }
    }

    private var loadingRow: some View {
        HStack {
            Spacer()
            ProgressView()
                .tint(Theme.muted)
            Spacer()
        }
        .padding(.top, 36)
        .accessibilityIdentifier("git.loading")
    }

    private func errorLine(_ text: String) -> some View {
        HStack(alignment: .top, spacing: 6) {
            Image(systemName: "exclamationmark.circle.fill")
                .font(.system(size: 12))
            Text(text)
                .font(Theme.text(11.5))
                .fixedSize(horizontal: false, vertical: true)
        }
        .foregroundStyle(Theme.danger)
        .frame(maxWidth: .infinity, alignment: .leading)
        .accessibilityElement(children: .combine)
        .accessibilityIdentifier("git.error")
    }

    private var emptyCard: some View {
        PanelCard {
            HStack(spacing: 7) {
                Image(systemName: "checkmark.circle")
                    .font(.system(size: 14))
                    .foregroundStyle(Theme.ok)
                Text("没有未提交的改动")
                    .font(Theme.text(12.5))
                    .foregroundStyle(Theme.muted)
                Spacer(minLength: 0)
            }
            .padding(.horizontal, 12)
            .frame(height: 50)
        }
        .accessibilityElement(children: .combine)
        .accessibilityIdentifier("git.empty")
        .accessibilityLabel("没有未提交的改动")
    }

    // MARK: Branch

    private func branchCard(_ status: GitStatusPayload) -> some View {
        PanelCard {
            HStack(spacing: 10) {
                Image(systemName: "arrow.triangle.branch")
                    .font(.system(size: 16))
                    .foregroundStyle(Theme.muted)
                    .frame(width: 32, height: 32)
                    .background(
                        Theme.raise,
                        in: RoundedRectangle(cornerRadius: 9, style: .continuous)
                    )

                VStack(alignment: .leading, spacing: 1) {
                    Text(branchName(status))
                        .font(Theme.mono(12.5, weight: .medium))
                        .foregroundStyle(Theme.text)
                        .lineLimit(1)
                        .accessibilityIdentifier("git.branch")

                    Text(branchSubtitle(status))
                        .font(Theme.text(11.5))
                        .foregroundStyle(Theme.faint)
                        .lineLimit(1)
                        .accessibilityIdentifier("git.branch.subtitle")
                }

                Spacer(minLength: 6)

                if let trailing = branchTrailing(status) {
                    Text(trailing)
                        .font(Theme.mono(11.5))
                        .foregroundStyle(Theme.faint)
                        .accessibilityIdentifier("git.branch.position")
                }

                Menu {
                    Button("分支", systemImage: "arrow.triangle.branch") {
                        showBranches = true
                    }
                    Button("搜索历史", systemImage: "magnifyingglass") {
                        showHistorySearch = true
                    }
                    Button("Stash", systemImage: "archivebox") {
                        showStashes = true
                    }
                } label: {
                    Image(systemName: "ellipsis")
                        .font(.system(size: 14, weight: .semibold))
                        .foregroundStyle(Theme.muted)
                        .frame(width: 32, height: 32)
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .disabled(!model.projectHostReady(projectID))
                .accessibilityIdentifier("git.browse")
                .accessibilityLabel("浏览分支、历史与 Stash")
            }
            .padding(.horizontal, 13)
            .frame(minHeight: 58)
        }
    }

    private func branchName(_ status: GitStatusPayload) -> String {
        if status.noCommits { return "无提交" }
        if status.detached { return status.branch.isEmpty ? "HEAD" : status.branch }
        return status.branch.isEmpty ? "—" : status.branch
    }

    private func branchSubtitle(_ status: GitStatusPayload) -> String {
        if status.noCommits { return "尚未提交任何内容" }
        var parts: [String] = []
        if status.detached {
            parts.append("游离 HEAD")
        }
        parts.append("工作树 · \(status.entries.count) 个文件")
        if status.upstreamGone {
            parts.append("上游已删除")
        }
        return parts.joined(separator: " · ")
    }

    private func branchTrailing(_ status: GitStatusPayload) -> String? {
        var parts: [String] = []
        if status.ahead > 0 { parts.append("↑\(status.ahead)") }
        if status.behind > 0 { parts.append("↓\(status.behind)") }
        return parts.isEmpty ? nil : parts.joined(separator: " ")
    }

    // MARK: Files

    private func filesCard(_ status: GitStatusPayload) -> some View {
        let stats = GitStatParser.perFile(status.stat.text)
        let totals = GitStatParser.totals(status.stat.text)
            ?? summedTotals(status.entries, stats: stats)
        let groups = GitFileFold.split(status.entries)
        return PanelCard {
            VStack(spacing: 0) {
                ForEach(Array(groups.shown.enumerated()), id: \.element.path) { index, entry in
                    if index > 0 {
                        Hairline()
                    }
                    fileRow(entry, stats: stats)
                }

                if !groups.folded.isEmpty {
                    if !groups.shown.isEmpty {
                        Hairline()
                    }
                    foldedFilesRow(groups.folded)
                    if foldedFilesOpen {
                        ForEach(Array(groups.folded.enumerated()), id: \.element.path) { _, entry in
                            Hairline()
                            fileRow(entry, stats: stats)
                        }
                    }
                }

                if let totals {
                    Hairline()
                    filesFooter(totals)
                }
            }
        }
    }

    private func foldedFilesRow(_ folded: [GitEntryPayload]) -> some View {
        let label = GitFileFold.label(folded)
        return Button {
            foldedFilesOpen.toggle()
        } label: {
            HStack(spacing: 8) {
                Image(systemName: "chevron.right")
                    .font(.system(size: 10, weight: .semibold))
                    .foregroundStyle(Theme.faint)
                    .rotationEffect(.degrees(foldedFilesOpen ? 90 : 0))

                Text(label)
                    .font(Theme.text(12))
                    .foregroundStyle(Theme.muted)

                Spacer(minLength: 0)
            }
            .padding(.horizontal, 12)
            .frame(height: 44)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier("git.folded")
        .accessibilityLabel(label)
        .accessibilityValue(foldedFilesOpen ? "已展开" : "已收起")
    }

    private func fileRow(_ entry: GitEntryPayload, stats: [String: GitLineCounts]) -> some View {
        let counts = GitStatParser.counts(for: entry.path, in: stats)
        return Button {
            diffTarget = GitDiffTarget(entry: entry)
        } label: {
            HStack(spacing: 9) {
                GitBadge(mark: gitMark(for: entry))

                Text(entry.path)
                    .font(Theme.mono(11))
                    .foregroundStyle(Theme.text)
                    .lineLimit(1)
                    .truncationMode(.middle)
                    .frame(maxWidth: .infinity, alignment: .leading)

                if let counts, counts.additions > 0 || counts.deletions > 0 {
                    HStack(spacing: 6) {
                        if counts.additions > 0 {
                            Text("+\(counts.additions)")
                                .foregroundStyle(Theme.ok)
                        }
                        if counts.deletions > 0 {
                            Text("-\(counts.deletions)")
                                .foregroundStyle(Theme.danger)
                        }
                    }
                    .font(Theme.mono(10.5))
                }
            }
            .padding(.horizontal, 12)
            .frame(height: 50)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .matchedTransitionSource(id: entry.path, in: diffTransitionNamespace) { config in
            config
                .background(Theme.surface)
                .clipShape(RoundedRectangle(cornerRadius: 10, style: .continuous))
        }
        .accessibilityIdentifier("git.row.\(entry.path)")
        .accessibilityLabel("\(entry.path)，查看差异")
    }

    private func filesFooter(_ totals: GitLineCounts) -> some View {
        HStack(spacing: 0) {
            Text("全部改动")
                .font(Theme.text(12))
                .foregroundStyle(Theme.muted)

            Spacer(minLength: 6)

            HStack(spacing: 6) {
                if totals.additions > 0 {
                    Text("+\(totals.additions)")
                        .foregroundStyle(Theme.ok)
                }
                if totals.deletions > 0 {
                    Text("-\(totals.deletions)")
                        .foregroundStyle(Theme.danger)
                }
            }
            .font(Theme.mono(11))
        }
        .padding(.horizontal, 12)
        .frame(height: 40)
        .background(Theme.background)
        .accessibilityElement(children: .combine)
        .accessibilityIdentifier("git.total")
    }

    private func summedTotals(
        _ entries: [GitEntryPayload],
        stats: [String: GitLineCounts]
    ) -> GitLineCounts? {
        let counts = entries.compactMap { GitStatParser.counts(for: $0.path, in: stats) }
        guard !counts.isEmpty else { return nil }
        return GitLineCounts(
            additions: counts.reduce(0) { $0 + $1.additions },
            deletions: counts.reduce(0) { $0 + $1.deletions }
        )
    }

    // MARK: History

    private func historyCard(_ status: GitStatusPayload) -> some View {
        let commits = Array(status.log.prefix(20))
        return VStack(alignment: .leading, spacing: 8) {
            HStack(spacing: 0) {
                Text("历史")
                    .font(Theme.text(12, weight: .semibold))
                    .foregroundStyle(Theme.faint)

                Spacer(minLength: 6)

                Text("\(status.branch.isEmpty ? "HEAD" : status.branch) · \(commits.count)")
                    .font(Theme.mono(10.5))
                    .foregroundStyle(Theme.faint)
            }
            .padding(.horizontal, 2)
            .accessibilityIdentifier("git.history.header")

            PanelCard {
                VStack(spacing: 0) {
                    ForEach(Array(commits.enumerated()), id: \.element.hash) { index, commit in
                        if index > 0 {
                            Hairline()
                        }
                        Button {
                            commitTarget = GitCommitTarget(commit: commit)
                        } label: {
                            HStack(alignment: .top, spacing: 11) {
                                Text(commit.short)
                                    .font(Theme.mono(10.5))
                                    .foregroundStyle(Theme.muted)
                                    .padding(.horizontal, 5)
                                    .padding(.vertical, 2)
                                    .background(
                                        Theme.raise,
                                        in: RoundedRectangle(cornerRadius: 4, style: .continuous)
                                    )

                                VStack(alignment: .leading, spacing: 3) {
                                    Text(commit.subject)
                                        .font(Theme.text(12.5))
                                        .foregroundStyle(Theme.text)
                                        .lineLimit(2)

                                    Text(gitRelativeTime(commit.timeMS))
                                        .font(Theme.mono(10.5))
                                        .foregroundStyle(Theme.faint)
                                }
                                .frame(maxWidth: .infinity, alignment: .leading)

                                Image(systemName: "chevron.right")
                                    .font(.system(size: 10, weight: .semibold))
                                    .foregroundStyle(Theme.faint)
                                    .padding(.top, 4)
                            }
                            .padding(.horizontal, 12)
                            .padding(.vertical, 10)
                            .frame(minHeight: 56, alignment: .top)
                            .contentShape(Rectangle())
                        }
                        .buttonStyle(.plain)
                        .accessibilityIdentifier("git.history.row.\(commit.hash)")
                        .accessibilityLabel("\(commit.subject)，查看提交详情")
                    }
                }
            }
        }
        .accessibilityIdentifier("git.history")
    }
}

private func gitRelativeTime(_ timeMS: Int64) -> String {
    guard timeMS > 0 else { return "" }
    let formatter = RelativeDateTimeFormatter()
    formatter.locale = Locale(identifier: "zh_CN")
    formatter.unitsStyle = .short
    return formatter.localizedString(
        for: Date(timeIntervalSince1970: Double(timeMS) / 1000),
        relativeTo: Date()
    )
}

private struct GitDiffTarget: Identifiable {
    let entry: GitEntryPayload

    var id: String { entry.path }
}

private struct GitCommitTarget: Identifiable {
    let commit: GitCommitSummaryPayload

    var id: String { commit.hash }
}

// MARK: - Diff sheet

struct GitDiffSheet: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss

    let projectID: String
    let entry: GitEntryPayload
    var repo: String? = nil

    private var key: String {
        AppModel.gitDiffKey(projectID: projectID, repo: repo, path: entry.path)
    }

    private var state: GitDiffState? {
        model.gitDiffs[key]
    }

    var body: some View {
        VStack(spacing: 0) {
            header
            Hairline()
            content
        }
        .background(Theme.background.ignoresSafeArea())
        .task {
            await model.loadGitDiff(projectID: projectID, repo: repo, entry: entry)
        }
        .accessibilityElement(children: .contain)
        .accessibilityIdentifier("git.diff.\(entry.path)")
    }

    private var header: some View {
        HStack(spacing: 8) {
            GitBadge(mark: gitMark(for: entry))

            Text(entry.path)
                .font(Theme.mono(12))
                .foregroundStyle(Theme.text)
                .lineLimit(1)
                .truncationMode(.middle)
                .frame(maxWidth: .infinity, alignment: .leading)

            Button {
                dismiss()
            } label: {
                Image(systemName: "xmark")
                    .font(.system(size: 13, weight: .semibold))
                    .foregroundStyle(Theme.muted)
                    .frame(width: 32, height: 32)
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityIdentifier("git.diff.close")
            .accessibilityLabel("关闭差异")
        }
        .padding(.leading, 16)
        .padding(.trailing, 8)
        .frame(height: 44)
        .background(Theme.surface)
    }

    @ViewBuilder
    private var content: some View {
        ScrollView {
            if let diff = state?.diff {
                diffContent(diff)
            } else if let error = state?.error {
                errorLine(error)
                    .padding(16)
            } else {
                ProgressView()
                    .tint(Theme.muted)
                    .padding(.top, 48)
            }
        }
    }

    @ViewBuilder
    private func diffContent(_ diff: GitFileDiffPayload) -> some View {
        let stagedText = diff.staged.text
        let workText = diff.work.text
        let both = !stagedText.isEmpty && !workText.isEmpty

        LazyVStack(alignment: .leading, spacing: 0) {
            if let error = diff.error, !error.isEmpty {
                errorLine(error)
                    .padding(.horizontal, 12)
                    .padding(.vertical, 8)
            }

            if !stagedText.isEmpty {
                if both {
                    sectionLabel("已暂存")
                }
                GitPatchText(text: stagedText)
                if diff.staged.truncated {
                    truncatedNote("已暂存内容已截断")
                }
                if let note = diff.staged.note, !note.isEmpty {
                    noteLine(note)
                }
            }

            if !workText.isEmpty {
                if both {
                    sectionLabel("工作树")
                }
                GitPatchText(text: workText)
                if diff.work.truncated {
                    truncatedNote("工作树内容已截断")
                }
                if let note = diff.work.note, !note.isEmpty {
                    noteLine(note)
                }
            }

            if stagedText.isEmpty, workText.isEmpty, diff.error == nil || diff.error?.isEmpty == true {
                Text("没有可显示的差异")
                    .font(Theme.text(12))
                    .foregroundStyle(Theme.faint)
                    .frame(maxWidth: .infinity)
                    .padding(.top, 40)
            }
        }
        .padding(.vertical, 2)
    }

    private func sectionLabel(_ text: String) -> some View {
        Text(text)
            .font(Theme.text(11.5, weight: .semibold))
            .foregroundStyle(Theme.faint)
            .padding(.horizontal, 10)
            .padding(.top, 10)
            .padding(.bottom, 4)
    }

    private func truncatedNote(_ text: String) -> some View {
        Text(text)
            .font(Theme.text(10.5))
            .foregroundStyle(Theme.faint)
            .padding(.horizontal, 10)
            .padding(.vertical, 6)
    }

    private func noteLine(_ text: String) -> some View {
        Text(text)
            .font(Theme.text(10.5))
            .foregroundStyle(Theme.faint)
            .padding(.horizontal, 10)
            .padding(.vertical, 6)
    }

    private func errorLine(_ text: String) -> some View {
        HStack(alignment: .top, spacing: 6) {
            Image(systemName: "exclamationmark.circle.fill")
                .font(.system(size: 12))
            Text(text)
                .font(Theme.text(11.5))
                .fixedSize(horizontal: false, vertical: true)
        }
        .foregroundStyle(Theme.danger)
        .frame(maxWidth: .infinity, alignment: .leading)
        .accessibilityElement(children: .combine)
        .accessibilityIdentifier("git.error")
    }
}

// MARK: - Commit sheet

struct GitCommitSheet: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss

    let projectID: String
    let commit: GitCommitSummaryPayload
    var repo: String? = nil

    private var key: String {
        AppModel.gitCommitKey(projectID: projectID, repo: repo, hash: commit.hash)
    }

    private var state: GitCommitState? {
        model.gitCommits[key]
    }

    var body: some View {
        VStack(spacing: 0) {
            header
            Hairline()
            content
        }
        .background(Theme.background.ignoresSafeArea())
        .task {
            await model.loadGitCommit(projectID: projectID, repo: repo, hash: commit.hash)
        }
        .accessibilityElement(children: .contain)
        .accessibilityIdentifier("git.commit.\(commit.hash)")
    }

    private var header: some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack(alignment: .top, spacing: 8) {
                Text(commit.short)
                    .font(Theme.mono(10.5))
                    .foregroundStyle(Theme.muted)
                    .padding(.horizontal, 5)
                    .padding(.vertical, 2)
                    .background(
                        Theme.raise,
                        in: RoundedRectangle(cornerRadius: 4, style: .continuous)
                    )

                Text(commit.subject)
                    .font(Theme.text(13.5, weight: .semibold))
                    .foregroundStyle(Theme.text)
                    .lineLimit(3)
                    .frame(maxWidth: .infinity, alignment: .leading)

                Button {
                    dismiss()
                } label: {
                    Image(systemName: "xmark")
                        .font(.system(size: 13, weight: .semibold))
                        .foregroundStyle(Theme.muted)
                        .frame(width: 32, height: 32)
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityIdentifier("git.commit.close")
                .accessibilityLabel("关闭提交详情")
            }

            VStack(alignment: .leading, spacing: 2) {
                if !metaText.isEmpty {
                    Text(metaText)
                        .font(Theme.text(10.5))
                        .foregroundStyle(Theme.muted)
                }
                Text(commit.hash)
                    .font(Theme.mono(9.5))
                    .foregroundStyle(Theme.faint)
                    .lineLimit(1)
                    .truncationMode(.middle)
            }
        }
        .padding(.leading, 16)
        .padding(.trailing, 8)
        .padding(.top, 12)
        .padding(.bottom, 10)
        .background(Theme.surface)
    }

    private var metaText: String {
        [commit.author, gitRelativeTime(commit.timeMS)]
            .filter { !$0.isEmpty }
            .joined(separator: " · ")
    }

    @ViewBuilder
    private var content: some View {
        ScrollView {
            if let result = state?.patch {
                LazyVStack(alignment: .leading, spacing: 0) {
                    if let error = result.error, !error.isEmpty {
                        errorLine(error)
                            .padding(.horizontal, 12)
                            .padding(.vertical, 8)
                    }

                    if !result.patch.text.isEmpty {
                        GitPatchText(text: result.patch.text)
                    } else if result.error == nil || result.error?.isEmpty == true {
                        Text("这个提交没有可显示的差异")
                            .font(Theme.text(12))
                            .foregroundStyle(Theme.faint)
                            .frame(maxWidth: .infinity)
                            .padding(.top, 40)
                    }

                    if result.patch.truncated {
                        noteText("提交内容已截断")
                    }
                    if let note = result.patch.note, !note.isEmpty {
                        noteText(note)
                    }
                }
                .padding(.vertical, 2)
            } else if let error = state?.error {
                errorLine(error)
                    .padding(16)
            } else {
                ProgressView()
                    .tint(Theme.muted)
                    .padding(.top, 48)
            }
        }
    }

    private func noteText(_ text: String) -> some View {
        Text(text)
            .font(Theme.text(10.5))
            .foregroundStyle(Theme.faint)
            .padding(.horizontal, 10)
            .padding(.vertical, 6)
    }

    private func errorLine(_ text: String) -> some View {
        HStack(alignment: .top, spacing: 6) {
            Image(systemName: "exclamationmark.circle.fill")
                .font(.system(size: 12))
            Text(text)
                .font(Theme.text(11.5))
                .fixedSize(horizontal: false, vertical: true)
        }
        .foregroundStyle(Theme.danger)
        .frame(maxWidth: .infinity, alignment: .leading)
        .accessibilityElement(children: .combine)
        .accessibilityIdentifier("git.error")
    }
}

// MARK: - Diff parsing

struct GitDiffLine: Identifiable {
    enum Kind {
        case hunk
        case addition
        case deletion
        case header
        case context
    }

    let index: Int
    let text: String
    let kind: Kind

    var id: Int { index }
}

struct GitPatchText: View {
    let text: String

    var body: some View {
        ForEach(GitDiffParser.lines(text)) { line in
            Text(line.text.isEmpty ? " " : line.text)
                .font(Theme.mono(10.5))
                .foregroundStyle(foreground(line.kind))
                .fixedSize(horizontal: false, vertical: true)
                .frame(maxWidth: .infinity, alignment: .leading)
                .padding(.horizontal, 10)
                .padding(.vertical, 1)
                .background(background(line.kind))
        }
    }

    private func foreground(_ kind: GitDiffLine.Kind) -> Color {
        switch kind {
        case .hunk: return Theme.accent
        case .addition: return Theme.ok
        case .deletion: return Theme.danger
        case .header: return Theme.faint
        case .context: return Theme.text
        }
    }

    private func background(_ kind: GitDiffLine.Kind) -> Color {
        switch kind {
        case .hunk: return Theme.accentSoft
        case .addition: return Theme.okSoft
        case .deletion: return Theme.dangerSoft
        case .header, .context: return .clear
        }
    }
}

enum GitDiffParser {
    static func lines(_ text: String) -> [GitDiffLine] {
        var raw = text
            .split(separator: "\n", omittingEmptySubsequences: false)
            .map(String.init)
        if raw.last?.isEmpty == true {
            raw.removeLast()
        }
        return raw.enumerated().map { index, line in
            GitDiffLine(index: index, text: line, kind: kind(of: line))
        }
    }

    private static func kind(of line: String) -> GitDiffLine.Kind {
        if line.hasPrefix("@@") { return .hunk }
        if isHeader(line) { return .header }
        if line.hasPrefix("+") { return .addition }
        if line.hasPrefix("-") { return .deletion }
        return .context
    }

    private static func isHeader(_ line: String) -> Bool {
        let prefixes = [
            "diff --git",
            "index ",
            "--- ",
            "+++ ",
            "new file mode",
            "deleted file mode",
            "old mode",
            "new mode",
            "similarity index",
            "rename from",
            "rename to",
            "copy from",
            "copy to",
            "Binary files",
            "\\ No newline"
        ]
        return prefixes.contains { line.hasPrefix($0) }
    }
}

// MARK: - Read-only browsing

private struct GitBranchesSheet: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss

    let projectID: String
    var repo: String? = nil

    @State private var branches: [GitBranchPayload] = []
    @State private var error: String?
    @State private var loading = true

    var body: some View {
        NavigationStack {
            List {
                if let error {
                    Text(error)
                        .font(Theme.text(11.5))
                        .foregroundStyle(Theme.danger)
                } else if loading {
                    HStack {
                        Spacer()
                        ProgressView()
                        Spacer()
                    }
                } else if branches.isEmpty {
                    Text("没有本地分支")
                        .foregroundStyle(Theme.muted)
                } else {
                    ForEach(branches) { branch in
                        HStack(spacing: 10) {
                            Image(systemName: "arrow.triangle.branch")
                                .foregroundStyle(Theme.muted)
                                .accessibilityHidden(true)

                            VStack(alignment: .leading, spacing: 2) {
                                Text(branch.name)
                                    .font(Theme.mono(12.5, weight: branch.current ? .semibold : .regular))
                                    .foregroundStyle(Theme.text)

                                if let upstream = branch.upstream, !upstream.isEmpty {
                                    Text(upstream)
                                        .font(Theme.mono(10.5))
                                        .foregroundStyle(Theme.faint)
                                }
                            }

                            Spacer(minLength: 6)

                            if branch.current {
                                Image(systemName: "checkmark")
                                    .font(.body.weight(.semibold))
                                    .foregroundStyle(Theme.accent)
                            }
                        }
                        .frame(minHeight: 44)
                        .accessibilityElement(children: .combine)
                        .accessibilityIdentifier("git.branch.row.\(branch.name)")
                    }
                }

                Section {
                    EmptyView()
                } footer: {
                    Text("只读视图 · 不会在手机上执行 git 命令")
                }
            }
            .navigationTitle("分支")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .confirmationAction) {
                    Button("完成", systemImage: "checkmark") { dismiss() }
                        .tint(.primary)
                }
            }
            .task { await load() }
            .onChange(of: model.projectHostReady(projectID)) { _, ready in
                if ready {
                    Task { await load() }
                }
            }
        }
        .tint(Theme.accent)
        .accessibilityIdentifier("git.branches.sheet")
    }

    private func load() async {
        loading = true
        error = nil
        defer { loading = false }
        do {
            let result = try await model.gitBranches(projectID: projectID, repo: repo ?? "")
            branches = result.branches
            error = result.error
        } catch {
            guard !Task.isCancelled else { return }
            self.error = model.gitReadError(error)
        }
    }
}

private struct GitStashesSheet: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss

    let projectID: String
    var repo: String? = nil

    @State private var stashes: [GitStashPayload] = []
    @State private var error: String?
    @State private var loading = true

    var body: some View {
        NavigationStack {
            List {
                if let error {
                    Text(error)
                        .font(Theme.text(11.5))
                        .foregroundStyle(Theme.danger)
                } else if loading {
                    HStack {
                        Spacer()
                        ProgressView()
                        Spacer()
                    }
                } else if stashes.isEmpty {
                    Text("没有 Stash")
                        .foregroundStyle(Theme.muted)
                } else {
                    ForEach(stashes) { stash in
                        HStack(alignment: .top, spacing: 11) {
                            Text(stash.ref)
                                .font(Theme.mono(10.5))
                                .foregroundStyle(Theme.muted)
                                .padding(.horizontal, 5)
                                .padding(.vertical, 2)
                                .background(
                                    Theme.raise,
                                    in: RoundedRectangle(cornerRadius: 4, style: .continuous)
                                )

                            VStack(alignment: .leading, spacing: 3) {
                                Text(stash.message.isEmpty ? "无描述" : stash.message)
                                    .font(Theme.text(12.5))
                                    .foregroundStyle(Theme.text)
                                    .lineLimit(2)

                                Text(gitRelativeTime(stash.timeMS))
                                    .font(Theme.mono(10.5))
                                    .foregroundStyle(Theme.faint)
                            }
                            .frame(maxWidth: .infinity, alignment: .leading)
                        }
                        .padding(.vertical, 4)
                        .frame(minHeight: 52, alignment: .top)
                        .accessibilityElement(children: .combine)
                        .accessibilityIdentifier("git.stash.row.\(stash.ref)")
                    }
                }

                Section {
                    EmptyView()
                } footer: {
                    Text("只读视图 · 不会在手机上执行 git 命令")
                }
            }
            .navigationTitle("Stash")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .confirmationAction) {
                    Button("完成", systemImage: "checkmark") { dismiss() }
                        .tint(.primary)
                }
            }
            .task { await load() }
            .onChange(of: model.projectHostReady(projectID)) { _, ready in
                if ready {
                    Task { await load() }
                }
            }
        }
        .tint(Theme.accent)
        .accessibilityIdentifier("git.stashes.sheet")
    }

    private func load() async {
        loading = true
        error = nil
        defer { loading = false }
        do {
            let result = try await model.gitStashes(projectID: projectID, repo: repo ?? "")
            stashes = result.stashes
        } catch {
            guard !Task.isCancelled else { return }
            self.error = model.gitReadError(error)
        }
    }
}

private struct GitHistorySearchSheet: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss

    let projectID: String
    var repo: String? = nil

    @State private var query = ""
    @State private var commits: [GitCommitSummaryPayload] = []
    @State private var error: String?
    @State private var loading = true
    @State private var target: GitCommitTarget?

    var body: some View {
        NavigationStack {
            List {
                if let error {
                    Text(error)
                        .font(Theme.text(11.5))
                        .foregroundStyle(Theme.danger)
                } else if loading && commits.isEmpty {
                    HStack {
                        Spacer()
                        ProgressView()
                        Spacer()
                    }
                } else if commits.isEmpty {
                    Text("没有匹配的提交")
                        .foregroundStyle(Theme.muted)
                } else {
                    ForEach(commits, id: \.hash) { commit in
                        Button {
                            target = GitCommitTarget(commit: commit)
                        } label: {
                            row(commit)
                        }
                        .buttonStyle(.plain)
                        .accessibilityIdentifier("git.history.search.row.\(commit.hash)")
                        .accessibilityLabel("\(commit.subject)，查看提交详情")
                    }
                }

                Section {
                    EmptyView()
                } footer: {
                    if let repo, !repo.isEmpty {
                        Text(repo)
                            .font(Theme.mono(10.5))
                            .foregroundStyle(Theme.faint)
                            .lineLimit(1)
                            .truncationMode(.head)
                    }
                    Text("只读视图 · 不会在手机上执行 git 命令")
                }
            }
            .navigationTitle("搜索历史")
            .navigationBarTitleDisplayMode(.inline)
            .searchable(
                text: $query,
                placement: .navigationBarDrawer(displayMode: .always),
                prompt: "提交信息或作者"
            )
            .toolbar {
                ToolbarItem(placement: .confirmationAction) {
                    Button("完成", systemImage: "checkmark") { dismiss() }
                        .tint(.primary)
                }
            }
            .task(id: query) {
                if !query.isEmpty {
                    try? await Task.sleep(nanoseconds: 300_000_000)
                }
                guard !Task.isCancelled else { return }
                await load()
            }
            .sheet(item: $target) { commit in
                GitCommitSheet(projectID: projectID, commit: commit.commit, repo: repo)
                    .jijmNoticeBanner()
                    .presentationDetents([.large])
                    .presentationDragIndicator(.visible)
            }
        }
        .tint(Theme.accent)
        .accessibilityIdentifier("git.history.search.sheet")
    }

    private func row(_ commit: GitCommitSummaryPayload) -> some View {
        HStack(alignment: .top, spacing: 11) {
            Text(commit.short)
                .font(Theme.mono(10.5))
                .foregroundStyle(Theme.muted)
                .padding(.horizontal, 5)
                .padding(.vertical, 2)
                .background(
                    Theme.raise,
                    in: RoundedRectangle(cornerRadius: 4, style: .continuous)
                )

            VStack(alignment: .leading, spacing: 3) {
                Text(commit.subject)
                    .font(Theme.text(12.5))
                    .foregroundStyle(Theme.text)
                    .lineLimit(2)

                Text([commit.author, gitRelativeTime(commit.timeMS)]
                    .filter { !$0.isEmpty }
                    .joined(separator: " · "))
                    .font(Theme.mono(10.5))
                    .foregroundStyle(Theme.faint)
            }
            .frame(maxWidth: .infinity, alignment: .leading)

            Image(systemName: "chevron.right")
                .font(.system(size: 10, weight: .semibold))
                .foregroundStyle(Theme.faint)
                .padding(.top, 4)
        }
        .padding(.vertical, 4)
        .frame(minHeight: 52, alignment: .top)
        .contentShape(Rectangle())
    }

    private func load() async {
        loading = true
        defer { loading = false }
        do {
            let result = try await model.gitLog(
                projectID: projectID,
                repo: repo ?? "",
                text: query
            )
            commits = result.commits
            error = nil
        } catch {
            guard !Task.isCancelled else { return }
            self.error = model.gitReadError(error)
        }
    }
}
