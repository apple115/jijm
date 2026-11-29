import SwiftUI
import UIKit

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
                .presentationDetents([.large])
                .presentationDragIndicator(.visible)
                .jijmNoticeBanner()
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

/// One file, directory, Markdown document, or image opened either from the
/// workbench Files pane or from a clickable chat/Markdown link.
struct ChatFileSheet: View {
    struct Location: Hashable {
        let path: String
        let line: Int?
        let anchor: String?
        let isDirectory: Bool
    }

    private struct Entry: Identifiable, Hashable {
        let id = UUID()
        let location: Location
        let cachedPayload: ChatFilePayload?

        static func == (lhs: Self, rhs: Self) -> Bool { lhs.id == rhs.id }
        func hash(into hasher: inout Hasher) { hasher.combine(id) }
    }

    @Environment(\.dismiss) private var dismiss
    @State private var path: [Entry] = []
    private let root: Location
    private let chatID: String
    private let projectID: String?

    init(projectID: String, path: String) {
        root = Location(path: path, line: nil, anchor: nil, isDirectory: false)
        chatID = ""
        self.projectID = projectID
    }

    init(link: ChatFileLinkTarget) {
        root = Location(path: link.path, line: link.line, anchor: link.anchor, isDirectory: link.isDirectory)
        chatID = link.chatID
        projectID = link.projectID
    }

    var body: some View {
        NavigationStack(path: $path) {
            page(at: root)
                .navigationDestination(for: Entry.self) { entry in
                    page(at: entry.location, cachedPayload: entry.cachedPayload, canGoBack: true)
                }
        }
    }

    private func page(at location: Location, cachedPayload: ChatFilePayload? = nil, canGoBack: Bool = false) -> some View {
        ChatFilePage(chatID: chatID, projectID: projectID, location: location,
                     cachedPayload: cachedPayload, canGoBack: canGoBack,
                     goBack: { if !path.isEmpty { path.removeLast() } },
                     close: { dismiss() }) { next, payload in
            path.append(Entry(location: next, cachedPayload: payload))
        }
        .toolbar(.hidden, for: .navigationBar)
        .jijmInteractiveBack(isEnabled: canGoBack)
    }
}

private struct ChatFilePage: View {
    typealias Location = ChatFileSheet.Location

    private struct ImageSelection: Identifiable {
        let id = UUID()
        let data: Data
        let name: String
    }

    @Environment(AppModel.self) private var model

    private let chatID: String
    private let projectID: String?

    let current: ChatFileSheet.Location
    let canGoBack: Bool
    let goBack: () -> Void
    let close: () -> Void
    let open: (ChatFileSheet.Location, ChatFilePayload?) -> Void
    @State private var payload: ChatFilePayload?
    @State private var loading = false
    @State private var error: String?
    @State private var attempt = 0
    @State private var showSource: Bool
    @State private var zoomImage: ImageSelection?
    @State private var enlargedMermaid: MermaidDiagramBlock?
    @State private var previewRequest: HostPreviewRequest?

    init(chatID: String, projectID: String?, location: Location, cachedPayload: ChatFilePayload?,
         canGoBack: Bool, goBack: @escaping () -> Void, close: @escaping () -> Void,
         open: @escaping (Location, ChatFilePayload?) -> Void) {
        self.chatID = chatID
        self.projectID = projectID
        current = location
        self.canGoBack = canGoBack
        self.goBack = goBack
        self.close = close
        self.open = open
        _payload = State(initialValue: cachedPayload)
        _showSource = State(initialValue: location.line != nil)
    }

    private var displayPath: String {
        if let payloadPath = payload?.path, !payloadPath.isEmpty {
            return payloadPath
        }
        return current.path.isEmpty ? "项目根目录" : current.path
    }

    private var decodedImage: UIImage? {
        guard let data = payload?.imageData, !data.isEmpty else { return nil }
        return UIImage(data: data)
    }

    private var canToggleMarkdown: Bool {
        guard let payload,
              !payload.dir,
              !payload.binary,
              !payload.text.isEmpty else {
            return false
        }
        return ChatLinkDestination.isMarkdownPath(displayPath)
    }

    private var isMarkdownPreview: Bool {
        canToggleMarkdown && !showSource
    }

    private var showsLineNumberedCode: Bool {
        guard let payload,
              !payload.dir,
              !payload.binary,
              !payload.text.isEmpty,
              !isMarkdownPreview else {
            return false
        }
        return true
    }

    private var loadKey: String {
        "\(current.path)\u{1F}\(current.isDirectory)\u{1F}\(attempt)"
    }

    var body: some View {
        VStack(spacing: 0) {
            if chatID.isEmpty {
                workbenchFileHeader
                content
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
                    .background(Theme.surface)
                    .overlay(alignment: .top) { Hairline() }
            } else {
                header
                Hairline()
                content
            }
        }
        .background(Theme.background.ignoresSafeArea())
        .task(id: loadKey) {
            if payload == nil || attempt > 0 { await load() }
        }
        .fullScreenCover(item: $zoomImage) { image in
            ChatImageViewer(
                data: image.data,
                name: image.name,
                position: 1,
                count: 1,
                onClose: { zoomImage = nil }
            )
        }
        .fullScreenCover(item: $enlargedMermaid) { diagram in
            MermaidDiagramFullScreenView(diagram: diagram) {
                enlargedMermaid = nil
            }
        }
        .sheet(item: $previewRequest) { request in
            HostPreviewView(target: request.target, client: request.client)
        }
        .accessibilityElement(children: .contain)
        .accessibilityIdentifier("file.view.\(current.path)")
    }

    private var headerIcon: String {
        if payload?.dir == true || current.isDirectory {
            return "folder.fill"
        }
        if decodedImage != nil {
            return "photo"
        }
        return "doc.text"
    }

    private var workbenchFileHeader: some View {
        let filename = (displayPath as NSString).lastPathComponent
        let directory = (displayPath as NSString).deletingLastPathComponent
        return HStack(spacing: 10) {
            Button {
                if canGoBack { goBack() } else { close() }
            } label: {
                Image(systemName: "chevron.left")
                    .frame(width: 44, height: 44)
                    .jijmGlass(in: Circle(), interactive: true)
                    .contentShape(Circle())
            }
            .buttonStyle(.plain)
            .accessibilityLabel(!canGoBack ? "返回文件列表" : "返回上一级")
            .accessibilityIdentifier(!canGoBack ? "file.close" : "file.back")

            VStack(spacing: 3) {
                Text(filename).font(.headline).lineLimit(1)
                if !directory.isEmpty {
                    Text(directory)
                        .font(.system(.caption2, design: .monospaced))
                        .foregroundStyle(Theme.muted)
                        .lineLimit(1)
                        .truncationMode(.head)
                }
            }
            .padding(.horizontal, 10)
            .frame(maxWidth: .infinity, minHeight: 44)
            .accessibilityElement(children: .combine)
            .accessibilityIdentifier("file.path")
            .accessibilityLabel(displayPath)

            if canToggleMarkdown {
                Button(showSource ? "预览" : "源码") { showSource.toggle() }
                    .font(.caption.weight(.semibold))
                    .frame(width: 44, height: 44)
                    .buttonStyle(.plain)
                    .jijmGlass(in: Circle(), interactive: true)
                    .contentShape(Circle())
                    .accessibilityIdentifier("file.modeToggle")
            } else {
                Color.clear.frame(width: 44, height: 44).accessibilityHidden(true)
            }
        }
        .foregroundStyle(Theme.text)
        .padding(.horizontal, 16)
        .padding(.top, 12)
    }

    private var header: some View {
        HStack(spacing: 8) {
            if canGoBack {
                Button {
                    goBack()
                } label: {
                    Image(systemName: "chevron.left")
                        .font(.system(size: 13, weight: .semibold))
                        .foregroundStyle(Theme.muted)
                        .frame(width: 28, height: 32)
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityIdentifier("file.back")
                .accessibilityLabel("返回上一级")
            }

            Image(systemName: headerIcon)
                .font(.system(size: 13))
                .foregroundStyle((payload?.dir == true || current.isDirectory) ? Theme.accent : Theme.muted)

            VStack(alignment: .leading, spacing: 2) {
                Text((displayPath as NSString).lastPathComponent)
                    .font(.headline)
                    .foregroundStyle(Theme.text)
                    .lineLimit(1)
                let directory = (displayPath as NSString).deletingLastPathComponent
                if !directory.isEmpty {
                    Text(directory)
                        .font(.system(.caption2, design: .monospaced))
                        .foregroundStyle(Theme.muted)
                        .lineLimit(1)
                        .truncationMode(.head)
                }
            }
                .frame(maxWidth: .infinity, alignment: .leading)
                .accessibilityIdentifier("file.path")
                .accessibilityLabel(displayPath)

            if canToggleMarkdown {
                Button {
                    showSource.toggle()
                } label: {
                    Text(showSource ? "预览" : "源码")
                        .font(Theme.text(11.5, weight: .medium))
                        .foregroundStyle(Theme.accent)
                        .padding(.horizontal, 8)
                        .padding(.vertical, 4)
                        .background(Theme.raise, in: Capsule())
                }
                .buttonStyle(.plain)
                .accessibilityIdentifier("file.modeToggle")
                .accessibilityLabel(showSource ? "切换为 Markdown 预览" : "切换为源码")
            }

            Button {
                close()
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
        .padding(.leading, !canGoBack ? 16 : 8)
        .padding(.trailing, 8)
        .frame(height: 44)
        .background(Theme.surface)
    }

    @ViewBuilder
    private var content: some View {
        if let payload, showsLineNumberedCode {
            VStack(alignment: .leading, spacing: 0) {
                if !payload.notice.isEmpty || payload.truncated {
                    VStack(alignment: .leading, spacing: 6) {
                        if !payload.notice.isEmpty {
                            noteLine(payload.notice, identifier: "file.notice")
                        }
                        if payload.truncated {
                            noteLine("文件较大，只显示开头部分 · \(ChatFilesPane.sizeText(payload.size))", identifier: "file.note")
                        }
                    }
                    .padding(.horizontal, 16)
                    .padding(.vertical, 10)
                    Hairline()
                }
                lineNumberedCodeView(text: payload.text, targetLine: current.line)
            }
        } else {
            ScrollView {
                VStack(alignment: .leading, spacing: 10) {
                    if loading && payload == nil {
                        loadingView
                    } else if let error {
                        VStack(alignment: .leading, spacing: 10) {
                            errorLine(error)
                            Button("重试") {
                                attempt += 1
                            }
                            .font(Theme.text(12.5, weight: .medium))
                            .foregroundStyle(Theme.accent)
                            .padding(.horizontal, 12)
                            .padding(.vertical, 6)
                            .background(Theme.raise, in: Capsule())
                            .buttonStyle(.plain)
                            .accessibilityIdentifier("file.retry")
                        }
                    } else if let payload {
                        if !payload.notice.isEmpty {
                            noteLine(payload.notice, identifier: "file.notice")
                        }
                        if !payload.candidates.isEmpty {
                            candidateList(payload.candidates)
                        } else if payload.dir {
                            directoryView(payload)
                        } else if let uiImage = decodedImage, let imgData = payload.imageData {
                            imagePreview(uiImage: uiImage, data: imgData)
                        } else {
                            textOrBinaryView(payload)
                        }
                    } else {
                        loadingView
                    }
                }
                .padding(16)
            }
        }
    }

    private var loadingView: some View {
        HStack {
            Spacer()
            ProgressView()
                .tint(Theme.muted)
            Spacer()
        }
        .padding(.top, 36)
        .accessibilityIdentifier("file.loading")
    }

    private func candidateList(_ candidates: [String]) -> some View {
        PanelCard {
            VStack(spacing: 0) {
                ForEach(Array(candidates.enumerated()), id: \.element) { index, candidate in
                    if index > 0 {
                        Hairline()
                    }
                    Button {
                        navigate(to: Location(
                            path: candidate,
                            line: current.line,
                            anchor: current.anchor,
                            isDirectory: false
                        ))
                    } label: {
                        HStack(spacing: 9) {
                            Image(systemName: "doc.text")
                                .font(.system(size: 13))
                                .foregroundStyle(Theme.muted)
                            Text(candidate)
                                .font(Theme.mono(12))
                                .foregroundStyle(Theme.text)
                                .lineLimit(2)
                                .frame(maxWidth: .infinity, alignment: .leading)
                            Image(systemName: "chevron.right")
                                .font(.system(size: 10, weight: .semibold))
                                .foregroundStyle(Theme.faint)
                        }
                        .padding(.horizontal, 12)
                        .frame(minHeight: 46)
                        .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                    .accessibilityIdentifier("file.candidate.\(candidate)")
                }
            }
        }
    }

    @ViewBuilder
    private func directoryView(_ payload: ChatFilePayload) -> some View {
        if payload.truncated {
            noteLine("目录项较多，只显示前 \(payload.entries.count) 项", identifier: "file.note")
        }
        if payload.entries.isEmpty {
            HStack(spacing: 7) {
                Image(systemName: "folder")
                    .font(.system(size: 14))
                    .foregroundStyle(Theme.faint)
                Text("这个目录是空的")
                    .font(Theme.text(12.5))
                    .foregroundStyle(Theme.muted)
                Spacer(minLength: 0)
            }
            .padding(.vertical, 12)
            .accessibilityIdentifier("file.empty")
        } else {
            PanelCard {
                VStack(spacing: 0) {
                    ForEach(Array(payload.entries.enumerated()), id: \.element.path) { index, entry in
                        if index > 0 {
                            Hairline()
                        }
                        Button {
                            navigate(to: Location(
                                path: entry.path,
                                line: nil,
                                anchor: nil,
                                isDirectory: entry.dir
                            ))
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
                                    Text(ChatFilesPane.sizeText(entry.size))
                                        .font(Theme.mono(10.5))
                                        .foregroundStyle(Theme.faint)
                                }
                            }
                            .padding(.horizontal, 12)
                            .frame(height: 48)
                            .contentShape(Rectangle())
                        }
                        .buttonStyle(.plain)
                        .accessibilityIdentifier("file.dir.entry.\(entry.path)")
                    }
                }
            }
        }
    }

    private func imagePreview(uiImage: UIImage, data: Data) -> some View {
        VStack(alignment: .leading, spacing: 8) {
            Button {
                zoomImage = ImageSelection(
                    data: data,
                    name: (displayPath as NSString).lastPathComponent
                )
            } label: {
                Image(uiImage: uiImage)
                    .resizable()
                    .scaledToFit()
                    .frame(maxWidth: .infinity, maxHeight: 460)
                    .clipShape(RoundedRectangle(cornerRadius: 10, style: .continuous))
                    .overlay {
                        RoundedRectangle(cornerRadius: 10, style: .continuous)
                            .strokeBorder(Theme.line, lineWidth: 0.5)
                    }
            }
            .buttonStyle(.plain)
            .accessibilityIdentifier("file.image")
            .accessibilityLabel("预览图片 \(displayPath)")

            Text("点击图片可全屏缩放 · \(ChatFilesPane.sizeText(payload?.size ?? Int64(data.count)))")
                .font(Theme.text(11))
                .foregroundStyle(Theme.faint)
        }
    }

    @ViewBuilder
    private func textOrBinaryView(_ payload: ChatFilePayload) -> some View {
        if payload.binary {
            noteLine("二进制文件 · \(ChatFilesPane.sizeText(payload.size))，无法在手机上显示", identifier: "file.note")
        } else if payload.truncated {
            noteLine("文件较大，只显示开头部分 · \(ChatFilesPane.sizeText(payload.size))", identifier: "file.note")
        }

        if payload.text.isEmpty && !payload.binary {
            Text("空文件")
                .font(Theme.text(12.5))
                .foregroundStyle(Theme.muted)
                .accessibilityIdentifier("file.empty")
        } else if !payload.text.isEmpty {
            if isMarkdownPreview {
                if let anchor = current.anchor, !anchor.isEmpty {
                    noteLine("目标段落：\(anchor)", identifier: "file.anchor")
                }
                MermaidMarkdownText(
                    markdown: payload.text,
                    accessibilityIdentifier: "file.markdown",
                    onOpenDiagram: { enlargedMermaid = $0 }
                )
                .environment(\.openURL, OpenURLAction { url in
                    handleMarkdownLink(url)
                })
            } else {
                Text(payload.text)
                    .font(Theme.mono(11.5))
                    .foregroundStyle(Theme.text)
                    .lineSpacing(2)
                    .fixedSize(horizontal: false, vertical: true)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .textSelection(.enabled)
                    .accessibilityIdentifier("file.text")
            }
        }
    }

    private func lineNumberedCodeView(text: String, targetLine: Int?) -> some View {
        let lines = text.split(separator: "\n", omittingEmptySubsequences: false).map(String.init)
        let clampedLine = targetLine.map { min(max($0, 1), max(lines.count, 1)) }
        let digits = max(2, String(lines.count).count)
        let gutterWidth = CGFloat(digits) * 7.5 + 14

        return ScrollView(.horizontal) {
            ScrollViewReader { proxy in
                ScrollView(.vertical) {
                    LazyVStack(alignment: .leading, spacing: 0) {
                        ForEach(Array(lines.enumerated()), id: \.offset) { idx, lineText in
                            let lineNumber = idx + 1
                            let isHighlighted = lineNumber == clampedLine
                            HStack(alignment: .top, spacing: 8) {
                                Text("\(lineNumber)")
                                    .font(Theme.mono(10.5))
                                    .monospacedDigit()
                                    .foregroundStyle(isHighlighted ? Theme.accent : Theme.faint)
                                    .frame(width: gutterWidth, alignment: .trailing)

                                Text(lineText.isEmpty ? " " : lineText)
                                    .font(.system(.footnote, design: .monospaced))
                                    .foregroundStyle(Theme.text)
                                    .fixedSize(horizontal: true, vertical: true)
                                    .frame(maxWidth: .infinity, alignment: .leading)
                                    .textSelection(.enabled)
                            }
                            .padding(.horizontal, 12)
                            .padding(.vertical, 2)
                            .background(isHighlighted ? Theme.accentSoft : Color.clear)
                            .id(lineNumber)
                        }
                    }
                    .padding(.vertical, 10)
                    .accessibilityIdentifier("file.text")
                }
                .defaultScrollAnchor(.topLeading, for: .alignment)
                .task(id: "\(text.count)|\(clampedLine ?? 0)") {
                    guard let clampedLine else { return }
                    try? await Task.sleep(for: .milliseconds(40))
                    if !Task.isCancelled {
                        proxy.scrollTo(clampedLine, anchor: UnitPoint(x: 0, y: 0.5))
                    }
                }
            }
        }
    }

    private func handleMarkdownLink(_ url: URL) -> OpenURLAction.Result {
        if let target = HostPreviewTarget(url) {
            previewRequest = HostPreviewRequest(target: target, client: previewClient())
            return .handled
        }
        switch ChatLinkDestination.parse(url) {
        case .file(let path, let line, let anchor, let isDir):
            let resolved = ChatLinkDestination.resolveRelativePath(from: displayPath, to: path)
            navigate(to: Location(path: resolved, line: line, anchor: anchor, isDirectory: isDir))
            return .handled
        case .image(let path, _):
            let resolved = ChatLinkDestination.resolveRelativePath(from: displayPath, to: path)
            navigate(to: Location(path: resolved, line: nil, anchor: nil, isDirectory: false))
            return .handled
        case .headingAnchor, .ignored:
            return .handled
        case .external:
            return .systemAction
        }
    }

    private func previewClient() -> (any JijmClientProtocol)? {
        if !chatID.isEmpty, let c = model.chatClient(chatID) {
            return c
        }
        if let projectID, !projectID.isEmpty, let c = model.projectClient(for: projectID) {
            return c
        }
        return nil
    }

    private func navigate(to next: Location) {
        let sameFile = next.path == current.path && next.isDirectory == current.isDirectory
        open(next, sameFile ? payload : nil)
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
        loading = true
        defer { loading = false }
        do {
            payload = try await model.chatFile(
                chatID: chatID,
                projectID: projectID,
                path: current.path,
                isDirectory: current.isDirectory
            )
        } catch {
            if !Task.isCancelled {
                payload = nil
                self.error = ChatFilesPane.errorText(error)
            }
        }
    }
}
