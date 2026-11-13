import PencilKit
import SwiftUI

/// The sketch tab of the right-hand panel (spec 16.1): a 44 pt page header,
/// the paper fitted to the panel, one compact tool row and the send-card
/// placeholder. Expanding hands the same page to the full-screen editor.
///
/// The panel reads `SketchStore`, so when it leaves the view tree (panel
/// closed or another tab selected) the canvas goes with it and PencilKit's
/// views are dismantled (spec 16.4).
struct SketchPanelView: View {
    let chat: ChatSummary?
    let store: SketchStore
    /// The page header's page name opens the pages sheet.
    var onOpenPages: () -> Void
    /// The header's expand control opens the full-screen editor.
    var onExpand: () -> Void

    @AppStorage("jijm.sketch.grid") private var gridVisible = true
    @AppStorage("jijm.sketch.fingerDrawing") private var fingerDrawingEnabled = false
    @AppStorage("jijm.sketch.pencilSeen") private var pencilSeen = false
    @State private var controller = SketchCanvasController()
    @State private var showPenWidths = false

    private var pageName: String { store.currentPage?.name ?? "草图" }

    var body: some View {
        VStack(spacing: 0) {
            header
            Hairline()
            canvasArea
            Hairline()
            toolRow
            sendCardBar
        }
        .background(Theme.background)
        .sketchToolSync(controller)
        .accessibilityElement(children: .contain)
        .accessibilityIdentifier("pad.rail.sketch")
        .task(id: store.notice) {
            guard let notice = store.notice else { return }
            let seconds = min(10, 4 + Double(notice.count) / 20)
            try? await Task.sleep(
                nanoseconds: UInt64(seconds * 1_000_000_000)
            )
            guard !Task.isCancelled else { return }
            store.dismissNotice()
        }
    }

    // MARK: - Header

    private var header: some View {
        HStack(spacing: 6) {
            Button(action: onOpenPages) {
                HStack(spacing: 4) {
                    Text(pageName)
                        .font(Theme.text(13, weight: .semibold))
                        .foregroundStyle(Theme.text)
                        .lineLimit(1)

                    Image(systemName: "chevron.down")
                        .font(.system(size: 8, weight: .semibold))
                        .foregroundStyle(Theme.faint)
                }
                .frame(minHeight: 44)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityIdentifier("pad.page.title")
            .accessibilityLabel("\(pageName)，\(store.saveState.label)")
            .accessibilityHint("打开草图页")

            Text(store.saveState.label)
                .font(Theme.text(11))
                .foregroundStyle(Theme.faint)
                .lineLimit(1)
                .accessibilityIdentifier("pad.page.saveState")

            Spacer(minLength: 4)

            Button(action: onExpand) {
                Image(systemName: "arrow.up.left.and.arrow.down.right")
                    .font(.system(size: 12, weight: .medium))
                    .foregroundStyle(Theme.muted)
                    .frame(width: 44, height: 44)
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityIdentifier("pad.sketch.expand")
            .accessibilityLabel("展开草图")
        }
        .padding(.leading, 12)
        .padding(.trailing, 2)
        .frame(height: 44)
    }

    // MARK: - Canvas

    @ViewBuilder
    private var canvasArea: some View {
        ZStack(alignment: .top) {
            Theme.background

            if let page = store.currentPage {
                SketchCanvasView(
                    page: page,
                    gridVisible: gridVisible,
                    tool: controller.tool,
                    penWidth: controller.penWidth,
                    drawingPolicy: drawingPolicy,
                    controller: controller,
                    onDrawingChanged: { drawing in
                        guard let pageID = store.currentPageID else { return }
                        store.updateDrawing(drawing, for: pageID)
                    },
                    onOverlaysChanged: { items, pageID in
                        store.updateOverlays(items, for: pageID)
                    },
                    onZoomChanged: { scale in
                        guard let pageID = store.currentPageID else { return }
                        store.updateZoom(scale, for: pageID)
                    },
                    onPencilSeen: { pencilSeen = true }
                )
            }

            notice
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
    }

    @ViewBuilder
    private var notice: some View {
        if let notice = store.notice {
            NoticeBar(text: notice) {
                store.dismissNotice()
            }
            .padding(.horizontal, 10)
            .padding(.top, 8)
        }
    }

    /// Pencil only after a Pencil has actually been seen; the simulator and
    /// finger-only use keep the any-input fallback (spec 6.3).
    private var drawingPolicy: PKCanvasViewDrawingPolicy {
        pencilSeen && !fingerDrawingEnabled ? .pencilOnly : .anyInput
    }

    // MARK: - Compact tools

    private var toolRow: some View {
        HStack(spacing: 2) {
            penButton
            toolButton(.eraser)
            divider
            undoButton
            redoButton
            overflowButton
        }
        .frame(maxWidth: .infinity)
        .frame(height: 44)
        .background(Theme.background)
    }

    private var divider: some View {
        Rectangle()
            .fill(Theme.line)
            .frame(width: 0.5, height: 24)
            .padding(.horizontal, 2)
            .accessibilityHidden(true)
    }

    private var penButton: some View {
        Button {
            if controller.tool == .pen {
                showPenWidths = true
            } else {
                controller.select(.pen)
            }
        } label: {
            toolIcon(.pen)
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier(SketchTool.pen.accessibilityID)
        .accessibilityLabel("笔")
        .accessibilityHint("再点一次选择粗细")
        .accessibilityAddTraits(controller.tool == .pen ? .isSelected : [])
        .popover(isPresented: $showPenWidths, arrowEdge: .bottom) {
            SketchPenWidthPicker(controller: controller) {
                showPenWidths = false
            }
        }
    }

    private func toolButton(_ tool: SketchTool) -> some View {
        Button {
            controller.select(tool)
        } label: {
            toolIcon(tool)
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier(tool.accessibilityID)
        .accessibilityLabel(tool.title)
        .accessibilityHint(tool == .eraser ? "按笔画擦除，擦完回到上一个工具" : "")
        .accessibilityAddTraits(controller.tool == tool ? .isSelected : [])
    }

    private func toolIcon(_ tool: SketchTool) -> some View {
        Image(systemName: tool.systemImage)
            .font(.system(size: 17, weight: .regular))
            .foregroundStyle(controller.tool == tool ? Theme.accent : Theme.muted)
            .frame(width: 44, height: 44)
            .background {
                if controller.tool == tool {
                    RoundedRectangle(cornerRadius: 9, style: .continuous)
                        .fill(Theme.accentSoft)
                }
            }
            .contentShape(Rectangle())
    }

    private var undoButton: some View {
        Button {
            controller.undo()
        } label: {
            Image(systemName: "arrow.uturn.backward")
                .font(.system(size: 16, weight: .regular))
                .foregroundStyle(Theme.muted)
                .frame(width: 44, height: 44)
                .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .disabled(!controller.canUndo)
        .opacity(controller.canUndo ? 1 : 0.3)
        .accessibilityIdentifier("sketch.tool.undo")
        .accessibilityLabel("撤销")
    }

    private var redoButton: some View {
        Button {
            controller.redo()
        } label: {
            Image(systemName: "arrow.uturn.forward")
                .font(.system(size: 16, weight: .regular))
                .foregroundStyle(Theme.muted)
                .frame(width: 44, height: 44)
                .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .disabled(!controller.canRedo)
        .opacity(controller.canRedo ? 1 : 0.3)
        .accessibilityIdentifier("sketch.tool.redo")
        .accessibilityLabel("重做")
    }

    /// Shapes, text, grid and the finger-drawing fallback live one level down,
    /// so the row itself stays inside the panel's width (spec 16.1).
    private var overflowButton: some View {
        Menu {
            ForEach([SketchTool.rectangle, .ellipse, .arrow, .text]) { tool in
                Button {
                    controller.select(tool)
                } label: {
                    Label(tool.title, systemImage: tool.systemImage)
                }
                .accessibilityIdentifier(tool.accessibilityID)
            }

            Divider()

            Toggle("网格", isOn: $gridVisible)
                .accessibilityIdentifier("sketch.tool.grid")

            Toggle("用手指画", isOn: $fingerDrawingEnabled)
                .accessibilityIdentifier("sketch.tool.fingerDrawing")
        } label: {
            Image(systemName: "ellipsis")
                .font(.system(size: 16, weight: .semibold))
                .foregroundStyle(Theme.muted)
                .frame(width: 44, height: 44)
                .contentShape(Rectangle())
        }
        .menuOrder(.fixed)
        .accessibilityIdentifier("sketch.tool.overflow")
        .accessibilityLabel("更多")
        .accessibilityHint("矩形、椭圆、箭头、文字、网格和手指画")
    }

    // MARK: - Send card

    private var sendCardBar: some View {
        HStack(spacing: 0) {
            Spacer(minLength: 0)
            SketchSendCard(chat: chat)
        }
        .padding(.horizontal, 12)
        .padding(.top, 2)
        .padding(.bottom, 8)
        .background(Theme.background)
    }
}

/// The disabled send-card skeleton (Task 4 fills it in). The panel and the
/// full-screen editor show the same card so sending will land in one place.
struct SketchSendCard: View {
    let chat: ChatSummary?

    var body: some View {
        HStack(spacing: 6) {
            Image(systemName: "paperplane")
                .font(.system(size: 12))

            Text(chat == nil ? "先选一个对话" : "发送")
                .font(Theme.text(12, weight: .medium))
        }
        .foregroundStyle(Theme.faint)
        .padding(.horizontal, 12)
        .frame(height: 36)
        .background(
            Theme.surface,
            in: RoundedRectangle(cornerRadius: 13, style: .continuous)
        )
        .overlay {
            RoundedRectangle(cornerRadius: 13, style: .continuous)
                .strokeBorder(Theme.line, lineWidth: 0.5)
        }
        .allowsHitTesting(false)
        .accessibilityElement(children: .combine)
        .accessibilityIdentifier("pad.canvas.sendCard")
        .accessibilityLabel(
            chat == nil ? "发送，先选一个对话，占位" : "发送，占位"
        )
    }
}
