import PencilKit
import UIKit

@MainActor func makeSketchCanvas() -> any SketchCanvas {
    IosSketchCanvasView()
}

@MainActor
final class IosSketchCanvasView: PKCanvasView, SketchCanvas, PKCanvasViewDelegate {
    private var changeCallback: (@Sendable (Bool, Bool) -> Void)?
    private var activeTool: String = "pen"
    private var activeWidth: CGFloat = 3.0

    override init(frame: CGRect) {
        super.init(frame: frame)
        backgroundColor = .white
        isOpaque = true
        drawingPolicy = .anyInput
        delegate = self
        applyTool()
    }

    @available(*, unavailable)
    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    private func applyTool() {
        if activeTool == "eraser" {
            tool = PKEraserTool(.vector)
        } else {
            let inkColor = UIColor(red: 0x23 / 255.0, green: 0x23 / 255.0, blue: 0x26 / 255.0, alpha: 1.0)
            tool = PKInkingTool(.pen, color: inkColor, width: max(1.0, activeWidth))
        }
    }

    func setTool(tool: String, width: Double) {
        activeTool = tool
        activeWidth = CGFloat(width)
        applyTool()
    }

    func undo() {
        undoManager?.undo()
        notifyChange()
    }

    func redo() {
        undoManager?.redo()
        notifyChange()
    }

    func clear() {
        drawing = PKDrawing()
        notifyChange()
    }

    func canUndoRedo() -> UndoState {
        UndoState(canUndo: undoManager?.canUndo ?? false, canRedo: undoManager?.canRedo ?? false)
    }

    func exportPNG() throws -> Data {
        let size = bounds.size.width > 1 && bounds.size.height > 1 ? bounds.size : CGSize(width: 1024, height: 768)
        let rect = CGRect(origin: .zero, size: size)
        let format = UIGraphicsImageRendererFormat.default()
        format.scale = 2.0
        format.opaque = true
        let renderer = UIGraphicsImageRenderer(bounds: rect, format: format)
        let image = renderer.image { ctx in
            UIColor.white.setFill()
            ctx.fill(rect)
            let drawingImage = drawing.image(from: rect, scale: 2.0)
            drawingImage.draw(in: rect)
        }
        guard let png = image.pngData() else {
            throw NSError(domain: "iossketch", code: 1, userInfo: [NSLocalizedDescriptionKey: "Failed to encode sketch PNG"])
        }
        return png
    }

    func saveDrawing() throws -> Data {
        drawing.dataRepresentation()
    }

    func loadDrawing(data: Data) throws {
        drawing = try PKDrawing(data: data)
        notifyChange()
    }

    func onChanged(f: @escaping @Sendable (Bool, Bool) -> Void) -> any Closer {
        changeCallback = f
        return NativeCloser { [weak self] in
            self?.changeCallback = nil
        }
    }

    func canvasViewDrawingDidChange(_ canvasView: PKCanvasView) {
        notifyChange()
    }

    private func notifyChange() {
        changeCallback?(undoManager?.canUndo ?? false, undoManager?.canRedo ?? false)
    }

    func close() throws {
        changeCallback = nil
        delegate = nil
    }
}
