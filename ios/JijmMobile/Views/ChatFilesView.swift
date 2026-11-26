import SwiftUI

/// Read-only project browser for the workbench's 文件 segment. The host answers
/// one directory per `files.list` and one file per `files.read`, so the pane
/// keeps just the current directory and the open file.
struct ChatFilesPane: View {
    @Environment(AppModel.self) private var model

    let projectID: String

    @State private var dir = ""
    @State private var listing: FilesListPayload?
    @State private var loading = false
    @State private var error: String?
    @State private var openFile: ChatFileTarget?

    private var loadKey: String { "\(projectID)\u{1F}\(dir)" }

    var body: some View {
        VStack(spacing: 0) {
            pathBar
            Hairline()

            ScrollView {
                VStack(alignment: .leading, spacing: 0) {
                    if loading && listing == nil {
                        skeletonRows
                    }

                    if let error {
                        errorLine(error)
                            .padding(16)
                    } else if let listing {
                        if listing.entries.isEmpty && !loading {
                            emptyRow
                        } else {
                            fileRows(listing.entries)
                        }
                    } else if !loading {
                        loadingRow
                    }

                    Text("只读浏览 · 文件来自 Mac 上的项目目录")
                        .font(Theme.text(10.5))
                        .foregroundStyle(Theme.faint)
                        .frame(maxWidth: .infinity)
                        .padding(.top, 2)
                        .padding(.bottom, 10)
                        .accessibilityIdentifier("files.note")
                }
                .padding(.top, 14)
            }
            .refreshable {
                await load()
            }
            .scrollBounceBehavior(.always, axes: .vertical)
        }
        // The container carries the list id; a plain ScrollView is not an
        // accessibility element, so its identifier would never surface.
        .accessibilityElement(children: .contain)
        .accessibilityIdentifier("files.list")
        .task(id: loadKey) {
            await load()
        }
        .onChange(of: model.projectHostReady(projectID)) { _, ready in
            if ready {
                Task { await load() }
            }
        }
        .sheet(item: $openFile) { target in
            ChatFileSheet(projectID: projectID, path: target.path)
                .jijmNoticeBanner()
                .presentationDetents([.large])
                .presentationDragIndicator(.visible)
        }
    }

    /// `files.path` always names where the browser is; the back control only
    /// exists below the root, so root-level chrome stays quiet.
    private var pathBar: some View {
        HStack(spacing: 8) {
            if !dir.isEmpty {
                Button {
                    goUp()
                } label: {
                    HStack(spacing: 2) {
                        Image(systemName: "chevron.left")
                            .font(.system(size: 11, weight: .semibold))
                        Text("上一级")
                            .font(Theme.text(12.5))
                    }
                    .foregroundStyle(Theme.accent)
                    .frame(minHeight: 40)
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityIdentifier("files.back")
                .accessibilityLabel("返回上一级")
            }

            Image(systemName: dir.isEmpty ? "folder" : "folder.fill")
                .font(.system(size: 12))
                .foregroundStyle(Theme.muted)

            Text(dir.isEmpty ? "项目根目录" : dir)
                .font(Theme.mono(12))
                .foregroundStyle(Theme.text)
                .lineLimit(1)
                .truncationMode(.head)
                .accessibilityIdentifier("files.path")
                .accessibilityLabel(dir.isEmpty ? "项目根目录" : dir)

            Spacer(minLength: 0)

            if loading {
                ProgressView()
                    .controlSize(.mini)
                    .tint(Theme.muted)
            }
        }
        .padding(.horizontal, 16)
        .frame(height: 40)
    }

    private func fileRows(_ entries: [FileEntryPayload]) -> some View {
        PanelCard {
            VStack(spacing: 0) {
                ForEach(Array(entries.enumerated()), id: \.element.path) { index, entry in
                    if index > 0 {
                        Hairline()
                    }
                    fileRow(entry)
                }
            }
        }
        .padding(.horizontal, 16)
        .padding(.bottom, 12)
    }

    private func fileRow(_ entry: FileEntryPayload) -> some View {
        Button {
            open(entry)
        } label: {
            HStack(spacing: 9) {
                Image(systemName: entry.dir ? "folder" : "doc.text")
                    .font(.system(size: 14))
                    .foregroundStyle(entry.dir ? Theme.accent : Theme.muted)
                    .frame(width: 20)

                Text(entry.name)
                    .font(Theme.mono(12))
                    .foregroundStyle(Theme.text)
                    .lineLimit(1)
                    .truncationMode(.middle)
                    .frame(maxWidth: .infinity, alignment: .leading)

                if entry.dir {
                    Image(systemName: "chevron.right")
                        .font(.system(size: 10, weight: .semibold))
                        .foregroundStyle(Theme.faint)
                } else {
                    Text(Self.sizeText(entry.size))
                        .font(Theme.mono(10.5))
                        .foregroundStyle(Theme.faint)
                }
            }
            .padding(.horizontal, 12)
            .frame(height: 50)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier("files.row.\(entry.name)")
        .accessibilityLabel(entry.dir ? "\(entry.name)，文件夹" : "\(entry.name)，\(Self.sizeText(entry.size))")
    }

    private var loadingRow: some View {
        HStack {
            Spacer()
            ProgressView()
                .tint(Theme.muted)
            Spacer()
        }
        .padding(.top, 36)
        .accessibilityIdentifier("files.loading")
    }

    private var skeletonRows: some View {
        let widths: [CGFloat] = [190, 148, 216, 168]
        return VStack(spacing: 0) {
            ForEach(Array(widths.enumerated()), id: \.offset) { _, width in
                HStack(spacing: 10) {
                    RoundedRectangle(cornerRadius: 4, style: .continuous)
                        .fill(Theme.field)
                        .frame(width: 16, height: 16)

                    RoundedRectangle(cornerRadius: 4, style: .continuous)
                        .fill(Theme.field)
                        .frame(width: width, height: 9)

                    Spacer(minLength: 0)

                    RoundedRectangle(cornerRadius: 3, style: .continuous)
                        .fill(Theme.field)
                        .frame(width: 34, height: 7)
                }
                .padding(.horizontal, 12)
                .frame(height: 50)
            }
        }
        .accessibilityElement(children: .ignore)
        .accessibilityIdentifier("files.loading")
        .accessibilityLabel("正在加载文件")
    }

    private var emptyRow: some View {
        HStack(spacing: 7) {
            Image(systemName: "folder")
                .font(.system(size: 14))
                .foregroundStyle(Theme.faint)
            Text("这个目录是空的")
                .font(Theme.text(12.5))
                .foregroundStyle(Theme.muted)
            Spacer(minLength: 0)
        }
        .padding(.horizontal, 16)
        .frame(minHeight: 50)
        .accessibilityElement(children: .combine)
        .accessibilityIdentifier("files.empty")
        .accessibilityLabel("这个目录是空的")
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
        .accessibilityIdentifier("files.error")
    }

    private func open(_ entry: FileEntryPayload) {
        if entry.dir {
            withAnimation(.easeOut(duration: 0.12)) {
                dir = entry.path
            }
        } else {
            openFile = ChatFileTarget(path: entry.path)
        }
    }

    private func goUp() {
        withAnimation(.easeOut(duration: 0.12)) {
            dir = Self.parent(of: dir)
        }
    }

    private func load() async {
        guard !projectID.isEmpty else {
            listing = nil
            loading = false
            error = "这条对话没有关联项目"
            return
        }
        let requested = dir
        loading = true
        error = nil
        do {
            let result = try await model.filesList(projectID: projectID, dir: requested)
            guard requested == dir else { return }
            listing = result
            loading = false
        } catch {
            guard requested == dir else { return }
            listing = nil
            loading = false
            self.error = Self.errorText(error)
        }
    }

    private static func parent(of dir: String) -> String {
        guard let slash = dir.lastIndex(of: "/") else { return "" }
        return String(dir[..<slash])
    }

    static func sizeText(_ size: Int64) -> String {
        if size < 1024 {
            return "\(size) B"
        }
        let units: [(threshold: Double, suffix: String)] = [
            (1024 * 1024 * 1024, "GB"),
            (1024 * 1024, "MB"),
            (1024, "KB")
        ]
        for unit in units where Double(size) >= unit.threshold {
            let value = Double(size) / unit.threshold
            return value >= 10
                ? String(format: "%.0f %@", value, unit.suffix)
                : String(format: "%.1f %@", value, unit.suffix)
        }
        return "\(size) B"
    }

    /// The host's own error text is the most honest sentence a failed read can
    /// show; a transport failure without a message falls back to a generic one.
    static func errorText(_ error: Error) -> String {
        if let error = error as? JijmClientError {
            switch error.code {
            case "not_connected", "disconnected":
                return "未连接 Mac"
            case "unknown_project":
                return "找不到这个项目"
            default:
                return error.message ?? "读取失败"
            }
        }
        return "读取失败"
    }
}

private struct ChatFileTarget: Identifiable {
    let path: String

    var id: String { path }
}

/// One file's text. The sheet loads on presentation; a binary or truncated
/// read still says what happened instead of showing an empty box.
private struct ChatFileSheet: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss

    let projectID: String
    let path: String

    @State private var file: FilesReadPayload?
    @State private var error: String?

    var body: some View {
        VStack(spacing: 0) {
            header
            Hairline()
            content
        }
        .background(Theme.background.ignoresSafeArea())
        .task {
            await load()
        }
        .accessibilityElement(children: .contain)
        .accessibilityIdentifier("file.view.\(path)")
    }

    private var header: some View {
        HStack(spacing: 8) {
            Image(systemName: "doc.text")
                .font(.system(size: 13))
                .foregroundStyle(Theme.muted)

            Text(path)
                .font(Theme.mono(12))
                .foregroundStyle(Theme.text)
                .lineLimit(1)
                .truncationMode(.middle)
                .frame(maxWidth: .infinity, alignment: .leading)
                .accessibilityIdentifier("file.path")
                .accessibilityLabel(path)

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
            .accessibilityIdentifier("file.close")
            .accessibilityLabel("关闭文件")
        }
        .padding(.leading, 16)
        .padding(.trailing, 8)
        .frame(height: 44)
        .background(Theme.surface)
    }

    @ViewBuilder
    private var content: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 10) {
                if let error {
                    errorLine(error)
                } else if let file {
                    if file.binary {
                        noteLine("二进制文件 · \(ChatFilesPane.sizeText(file.size))，无法在手机上显示", identifier: "file.note")
                    } else if file.truncated {
                        noteLine("文件较大，只显示开头部分 · \(ChatFilesPane.sizeText(file.size))", identifier: "file.note")
                    }

                    if file.text.isEmpty && !file.binary {
                        Text("空文件")
                            .font(Theme.text(12.5))
                            .foregroundStyle(Theme.muted)
                            .accessibilityIdentifier("file.empty")
                    } else if !file.text.isEmpty {
                        Text(file.text)
                            .font(Theme.mono(11.5))
                            .foregroundStyle(Theme.text)
                            .lineSpacing(2)
                            .fixedSize(horizontal: false, vertical: true)
                            .frame(maxWidth: .infinity, alignment: .leading)
                            .textSelection(.enabled)
                            .accessibilityIdentifier("file.text")
                    }
                } else {
                    HStack {
                        Spacer()
                        ProgressView()
                            .tint(Theme.muted)
                        Spacer()
                    }
                    .padding(.top, 36)
                    .accessibilityIdentifier("file.loading")
                }
            }
            .padding(16)
        }
    }

    private func noteLine(_ text: String, identifier: String) -> some View {
        HStack(alignment: .top, spacing: 6) {
            Image(systemName: "info.circle")
                .font(.system(size: 12))
            Text(text)
                .font(Theme.text(11.5))
                .fixedSize(horizontal: false, vertical: true)
        }
        .foregroundStyle(Theme.muted)
        .frame(maxWidth: .infinity, alignment: .leading)
        .accessibilityElement(children: .combine)
        .accessibilityIdentifier(identifier)
        .accessibilityLabel(text)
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
        .accessibilityIdentifier("file.error")
    }

    private func load() async {
        error = nil
        do {
            file = try await model.filesRead(projectID: projectID, path: path)
        } catch {
            file = nil
            self.error = ChatFilesPane.errorText(error)
        }
    }
}
