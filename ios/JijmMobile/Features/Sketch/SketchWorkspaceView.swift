import PencilKit
import SwiftUI

/// The full-screen sketch editor behind the panel's expand control: the big
/// paper, the full floating tool capsule, the disabled send-card skeleton and
/// the store's notices. Sending is Task 4's; the card stays a non-interactive
/// placeholder.
struct SketchWorkspaceView: View {
    let chat: ChatSummary?
    let store: SketchStore

    @AppStorage("jijm.sketch.grid") private var gridVisible = true
    @AppStorage("jijm.sketch.fingerDrawing") private var fingerDrawingEnabled = false
    @AppStorage("jijm.sketch.pencilSeen") private var pencilSeen = false
    @AppStorage("jijm.sketch.toolRailHidden") private var toolRailHidden = false
    @State private var controller = SketchCanvasController()

    var body: some View {
        GeometryReader { geometry in
            let narrow = geometry.size.width < 700

            ZStack(alignment: .bottomTrailing) {
                Theme.background

                canvas

                SketchSendCard(chat: chat)
                    .padding(.trailing, 24)
                    .padding(.bottom, narrow ? 84 : 24)
            }
            .overlay(alignment: .leading) {
                if !narrow {
                    toolStrip(orientation: .vertical)
                        .padding(.leading, 16)
                }
            }
            .overlay(alignment: .bottom) {
                if narrow {
                    toolStrip(orientation: .horizontal)
                        .padding(.bottom, 16)
                }
            }
            .overlay(alignment: .top) {
                notice
            }
        }
        .sketchToolSync(controller)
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

    private var canvas: some View {
        Group {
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
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .background(Theme.background)
        // The paper may use the home-indicator strip; the rail and send card
        // stay inside the safe area (spec 6.1, 6.2).
        .ignoresSafeArea(edges: .bottom)
    }

    /// The capsule, or its collapsed 44 pt handle in the same place. The
    /// canvas never reflows, so the paper does not shift on toggle (spec 6.2).
    @ViewBuilder
    private func toolStrip(orientation: SketchToolRail.Orientation) -> some View {
        if toolRailHidden {
            SketchToolHandle(tool: controller.tool) {
                toolRailHidden = false
            }
        } else {
            rail(orientation: orientation)
        }
    }

    private func rail(orientation: SketchToolRail.Orientation) -> some View {
        SketchToolRail(
            orientation: orientation,
            gridVisible: gridVisible,
            pencilSeen: pencilSeen,
            fingerDrawingEnabled: fingerDrawingEnabled,
            controller: controller,
            onToggleGrid: { gridVisible.toggle() },
            onSetFingerDrawing: { fingerDrawingEnabled = $0 },
            onHide: { toolRailHidden = true }
        )
    }

    /// Pencil only after a Pencil has actually been seen; the simulator and
    /// finger-only use keep the any-input fallback (spec 6.3).
    private var drawingPolicy: PKCanvasViewDrawingPolicy {
        pencilSeen && !fingerDrawingEnabled ? .pencilOnly : .anyInput
    }

    @ViewBuilder
    private var notice: some View {
        if let notice = store.notice {
            NoticeBar(text: notice) {
                store.dismissNotice()
            }
            .padding(.horizontal, 16)
            .padding(.top, 10)
        }
    }
}

/// The full-screen sketch editor the panel expands into (spec 16.1): a 44 pt
/// header with the page name, save state and close, then the big paper, the
/// full hideable tool rail and the send card.
struct SketchFullScreenView: View {
    let chat: ChatSummary?
    let store: SketchStore
    let onClose: () -> Void

    private var pageName: String { store.currentPage?.name ?? "草图" }

    var body: some View {
        VStack(spacing: 0) {
            header
            Hairline()
            SketchWorkspaceView(chat: chat, store: store)
        }
        .background(Theme.background.ignoresSafeArea())
        .accessibilityElement(children: .contain)
        .accessibilityIdentifier("pad.sketch.full")
    }

    private var header: some View {
        HStack(spacing: 6) {
            Text(pageName)
                .font(Theme.text(15, weight: .semibold))
                .foregroundStyle(Theme.text)
                .lineLimit(1)
                .accessibilityIdentifier("pad.page.title")

            Text(store.saveState.label)
                .font(Theme.text(11))
                .foregroundStyle(Theme.faint)
                .lineLimit(1)
                .accessibilityIdentifier("pad.page.saveState")

            Spacer(minLength: 8)

            Button(action: onClose) {
                Image(systemName: "xmark")
                    .font(.system(size: 13, weight: .semibold))
                    .foregroundStyle(Theme.muted)
                    .frame(width: 44, height: 44)
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityIdentifier("pad.sketch.close")
            .accessibilityLabel("关闭草图")
        }
        .padding(.leading, 16)
        .padding(.trailing, 4)
        .frame(height: 44)
    }
}
