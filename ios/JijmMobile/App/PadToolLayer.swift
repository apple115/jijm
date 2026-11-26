import SwiftUI

struct PadDiffFloat: View {
    let projectID: String
    let onClose: () -> Void

    var body: some View {
        VStack(spacing: 0) {
            HStack(spacing: 8) {
                Text("变更")
                    .font(Theme.text(13, weight: .semibold))
                    .foregroundStyle(Theme.text)

                Spacer(minLength: 4)

                Button(action: onClose) {
                    Image(systemName: "xmark")
                        .font(.system(size: 12, weight: .semibold))
                        .foregroundStyle(Theme.muted)
                        .frame(width: 32, height: 32)
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityIdentifier("pad.tool.float.close")
                .accessibilityLabel("关闭变更")
            }
            .padding(.leading, 12)
            .padding(.trailing, 4)
            .frame(height: 40)

            Hairline()

            GitChangesView(projectID: projectID)
                .id(projectID)
        }
        .background(Theme.background)
        .clipShape(RoundedRectangle(cornerRadius: 14, style: .continuous))
        .overlay {
            RoundedRectangle(cornerRadius: 14, style: .continuous)
                .strokeBorder(Theme.line, lineWidth: 0.5)
        }
        .shadow(color: Theme.panelShadow, radius: 14, x: 0, y: 4)
        .accessibilityElement(children: .contain)
        .accessibilityIdentifier("pad.tool.float")
    }
}

struct PadToolPage: View {
    @Environment(AppModel.self) private var model

    let tool: PadTool
    let chat: ChatSummary?
    let run: Run?
    let onSelectTool: (PadTool) -> Void
    let onBack: () -> Void

    private var pageTools: [PadTool] {
        [.terminal, .files, .computer].filter {
            ($0 != .computer || model.screenCastHostID != nil) &&
                $0.isAvailable(projectID: chat?.projectID, hasRun: run != nil)
        }
    }

    var body: some View {
        VStack(spacing: 0) {
            pageBar
            pageContent
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .background(Theme.background)
        .accessibilityElement(children: .contain)
        .accessibilityIdentifier("pad.tool.page")
    }

    private var pageBar: some View {
        HStack(spacing: 8) {
            Button(action: onBack) {
                HStack(spacing: 4) {
                    Image(systemName: "chevron.left")
                        .font(.system(size: 11, weight: .semibold))

                    Text("对话")
                        .font(Theme.text(12.5, weight: .medium))
                }
                .foregroundStyle(Theme.text)
                .padding(.horizontal, 10)
                .frame(height: 32)
                .background(Theme.surface, in: Capsule())
                .overlay {
                    Capsule()
                        .strokeBorder(Theme.line, lineWidth: 0.5)
                }
                .frame(height: 44)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityIdentifier("pad.tool.page.back")
            .accessibilityLabel("返回对话")

            ForEach(pageTools) { page in
                segment(page)
            }

            Spacer(minLength: 0)
        }
        .padding(.horizontal, 12)
        .frame(height: 44)
        .background(Theme.background)
        .overlay(alignment: .bottom) {
            Hairline()
        }
    }

    private func segment(_ page: PadTool) -> some View {
        let active = page == tool

        return Button {
            onSelectTool(page)
        } label: {
            HStack(spacing: 4) {
                Image(systemName: page.systemImage)
                    .font(.system(size: 12))

                Text(page.title)
                    .font(Theme.text(12.5, weight: active ? .medium : .regular))
            }
            .foregroundStyle(active ? Theme.text : Theme.muted)
            .padding(.horizontal, 10)
            .frame(height: 32)
            .background {
                if active {
                    Capsule().fill(Theme.accentSoft)
                }
            }
            .frame(height: 44)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier("pad.tool.page.\(page.rawValue)")
        .accessibilityLabel(page.title)
        .accessibilityValue(active ? "已打开" : "")
    }

    @ViewBuilder
    private var pageContent: some View {
        switch tool {
        case .terminal:
            if let run {
                RunTerminalPane(run: run)
                    .id(run.key)
                    .padding(.horizontal, 16)
                    .padding(.top, 12)
            } else {
                emptyPage(
                    icon: "terminal",
                    title: "没有正在进行的运行",
                    detail: "终端跟着当前对话最近的运行走。"
                )
            }

        case .files:
            if let projectID = chat?.projectID, !projectID.isEmpty {
                ChatFilesPane(projectID: projectID)
                    .id(projectID)
            } else {
                emptyPage(
                    icon: "folder",
                    title: "没有关联项目",
                    detail: "这条对话没有关联项目，没有可查看的文件。"
                )
            }

        case .computer:
            if let hostID = model.screenCastHostID {
                ScreenCastView(hostID: hostID)
                    .id(hostID)
            }

        case .diff, .sketch:
            emptyPage(
                icon: tool.systemImage,
                title: "换个方式打开",
                detail: "\(tool.title)不在整页工具里。"
            )
        }
    }

    private func emptyPage(icon: String, title: String, detail: String) -> some View {
        VStack(spacing: 10) {
            Image(systemName: icon)
                .font(.system(size: 22))
                .foregroundStyle(Theme.faint)

            Text(title)
                .font(Theme.text(13, weight: .semibold))
                .foregroundStyle(Theme.muted)

            Text(detail)
                .font(Theme.text(12))
                .foregroundStyle(Theme.faint)
                .multilineTextAlignment(.center)
                .fixedSize(horizontal: false, vertical: true)
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .padding(24)
    }
}

struct PadSketchSheet: View {
    let chat: ChatSummary?
    let store: SketchStore

    @State private var showPages = false
    @State private var showEditor = false

    var body: some View {
        SketchPanelView(
            chat: chat,
            store: store,
            onOpenPages: { showPages = true },
            onExpand: { showEditor = true }
        )
        .background(Theme.background)
        .sheet(isPresented: $showPages) {
            SketchPagesSheet(store: store)
                .presentationDetents([.large])
        }
        .fullScreenCover(isPresented: $showEditor) {
            SketchFullScreenView(chat: chat, store: store) {
                showEditor = false
            }
        }
    }
}
