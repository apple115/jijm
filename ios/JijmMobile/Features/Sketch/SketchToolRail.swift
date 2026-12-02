import SwiftUI

/// The floating tool capsule (spec 6.2): pen, vector eraser, grid, undo, redo
/// and the finger-drawing fallback. It never hosts PencilKit's own picker, and
/// the selected tool reads as an accent-soft tile rather than a filled block.
struct SketchToolRail: View {
    enum Orientation {
        case vertical
        case horizontal
    }

    let orientation: Orientation
    let gridVisible: Bool
    let pencilSeen: Bool
    let fingerDrawingEnabled: Bool
    let controller: SketchCanvasController
    let onToggleGrid: () -> Void
    let onSetFingerDrawing: (Bool) -> Void
    let onHide: () -> Void

    @State private var showPenWidths = false

    var body: some View {
        Group {
            if orientation == .vertical {
                VStack(spacing: 2) { controls }
            } else {
                HStack(spacing: 2) { controls }
            }
        }
        .padding(4)
        .background(
            Theme.surface,
            in: RoundedRectangle(cornerRadius: 13, style: .continuous)
        )
        .overlay {
            RoundedRectangle(cornerRadius: 13, style: .continuous)
                .strokeBorder(Theme.line, lineWidth: 0.5)
        }
        .shadow(color: Theme.selectedShadow, radius: 8, y: 2)
        .accessibilityElement(children: .contain)
        .accessibilityIdentifier("sketch.toolRail")
    }

    @ViewBuilder
    private var controls: some View {
        penButton
        toolButton(.eraser)
        divider
        toolButton(.rectangle)
        toolButton(.ellipse)
        toolButton(.arrow)
        toolButton(.text)
        divider
        gridButton
        undoButton
        redoButton
        overflowButton
        divider
        hideButton
    }

    private var divider: some View {
        Rectangle()
            .fill(Theme.line)
            .frame(
                width: orientation == .vertical ? 28 : 0.5,
                height: orientation == .vertical ? 0.5 : 28
            )
            .padding(orientation == .vertical ? .vertical : .horizontal, 2)
            .accessibilityHidden(true)
    }

    // MARK: - Tools

    private var penButton: some View {
        Button {
            if controller.tool == .pen {
                showPenWidths = true
            } else {
                Haptics.selection()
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
        .popover(
            isPresented: $showPenWidths,
            arrowEdge: orientation == .vertical ? .leading : .bottom
        ) {
            SketchPenWidthPicker(controller: controller) {
                showPenWidths = false
            }
        }
    }

    private func toolButton(_ tool: SketchTool) -> some View {
        Button {
            guard controller.tool != tool else { return }
            Haptics.selection()
            controller.select(tool)
        } label: {
            toolIcon(tool)
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier(tool.accessibilityID)
        .accessibilityLabel(tool.title)
        .accessibilityHint(toolHint(tool))
        .accessibilityAddTraits(controller.tool == tool ? .isSelected : [])
    }

    private func toolHint(_ tool: SketchTool) -> String {
        switch tool {
        case .eraser: return "按笔画擦除，擦完回到上一个工具"
        case .rectangle, .ellipse, .arrow:
            return "在画布上拖出\(tool.title)；点已有\(tool.title)选中"
        case .text: return "点画布放一个文本框"
        case .pen: return ""
        }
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

    // MARK: - View controls

    private var gridButton: some View {
        Button(action: onToggleGrid) {
            Image(systemName: "square.grid.3x3")
                .font(.system(size: 16, weight: .regular))
                .foregroundStyle(gridVisible ? Theme.accent : Theme.muted)
                .frame(width: 44, height: 44)
                .background {
                    if gridVisible {
                        RoundedRectangle(cornerRadius: 9, style: .continuous)
                            .fill(Theme.accentSoft)
                    }
                }
                .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier("sketch.tool.grid")
        .accessibilityLabel(gridVisible ? "隐藏网格" : "显示网格")
        .accessibilityAddTraits(gridVisible ? .isSelected : [])
    }

    private var undoButton: some View {
        Button {
            Haptics.impact(.light, intensity: 0.4)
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
            Haptics.impact(.light, intensity: 0.4)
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

    private var overflowButton: some View {
        Menu {
            Toggle("用手指画", isOn: Binding(
                get: { fingerDrawingEnabled },
                set: { onSetFingerDrawing($0) }
            ))

            if pencilSeen {
                Text(
                    fingerDrawingEnabled
                        ? "手指可以画；双指平移缩放"
                        : "已检测到 Apple Pencil；手指用于平移缩放"
                )
            } else {
                Text("还没有检测到 Apple Pencil")
            }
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
    }

    private var hideButton: some View {
        Button(action: onHide) {
            Image(systemName: orientation == .vertical ? "chevron.left" : "chevron.down")
                .font(.system(size: 13, weight: .semibold))
                .foregroundStyle(Theme.muted)
                .frame(width: 44, height: 44)
                .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier("sketch.toolRail.hide")
        .accessibilityLabel("收起工具条")
    }
}

/// The three widths from spec 6.2, in the popover the pen opens on a second
/// tap. Shared by the full rail and the panel's compact row.
struct SketchPenWidthPicker: View {
    let controller: SketchCanvasController
    var onPick: () -> Void = {}

    var body: some View {
        HStack(spacing: 2) {
            ForEach(SketchPenWidth.allCases) { width in
                Button {
                    if controller.penWidth != width {
                        Haptics.selection()
                        controller.penWidth = width
                    }
                    onPick()
                } label: {
                    VStack(spacing: 6) {
                        Capsule()
                            .fill(
                                controller.penWidth == width
                                    ? Theme.accent
                                    : Theme.muted
                            )
                            .frame(width: 26, height: max(width.rawValue, 1.5))

                        Text(width.label)
                            .font(Theme.text(11))
                            .foregroundStyle(Theme.muted)
                    }
                    .frame(width: 56, height: 52)
                    .background {
                        if controller.penWidth == width {
                            RoundedRectangle(cornerRadius: 9, style: .continuous)
                                .fill(Theme.accentSoft)
                        }
                    }
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityIdentifier("sketch.tool.pen.width.\(width.label)")
                .accessibilityLabel("笔粗 \(width.label) 点")
                .accessibilityAddTraits(controller.penWidth == width ? .isSelected : [])
            }
        }
        .padding(8)
        .presentationCompactAdaptation(.popover)
    }
}

/// The rail's collapsed state (spec 6.2): a 44 pt handle where the capsule
/// was, carrying the active tool's icon. Tapping it restores the rail; the
/// state itself is remembered by the workspace.
struct SketchToolHandle: View {
    let tool: SketchTool
    let onShow: () -> Void

    var body: some View {
        Button(action: onShow) {
            Image(systemName: tool.systemImage)
                .font(.system(size: 17, weight: .regular))
                .foregroundStyle(Theme.muted)
                .frame(width: 44, height: 44)
                .background(
                    Theme.surface,
                    in: RoundedRectangle(cornerRadius: 13, style: .continuous)
                )
                .overlay {
                    RoundedRectangle(cornerRadius: 13, style: .continuous)
                        .strokeBorder(Theme.line, lineWidth: 0.5)
                }
                .shadow(color: Theme.selectedShadow, radius: 8, y: 2)
                .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier("sketch.toolRail.show")
        .accessibilityLabel("显示工具条")
        .accessibilityHint("恢复笔、橡皮、形状、文字、网格和撤销")
    }
}
