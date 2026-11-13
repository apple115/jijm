import PencilKit
import SwiftUI

/// The canvas workspace that fills the left band of `PadRootView`: the paper,
/// the floating tool capsule, the disabled send-card skeleton and the store's
/// notices. Sending is Task 4's; the card stays a non-interactive placeholder.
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

                sendCard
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

    private var sendCard: some View {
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
