import PencilKit
import UIKit

@MainActor func makeSketchCanvas() -> any SketchCanvas {
    IosSketchCanvasView()
}

private struct PortableStroke: Codable {
    var id: String
    var author: String
    var tool: String
    var color: String
    var width: Double
    var created_ms: Int64
    var points: [[Float]]
    var bounds: PortableRect
}

private struct PortableRect: Codable {
    var x: Double
    var y: Double
    var w: Double
    var h: Double
}

// Separate proxy object prevents PKCanvasView internal recursion when delegate == self
// (iOS 18+ calls -[PKCanvasView _canvasViewWillBeginDrawing:] through self.delegate).
@MainActor
private final class CanvasDelegateProxy: NSObject, PKCanvasViewDelegate {
    weak var owner: IosSketchCanvasView?

    func canvasViewDrawingDidChange(_ canvasView: PKCanvasView) {
        owner?.handleDrawingDidChange()
    }
}

@MainActor
final class IosSketchCanvasView: PKCanvasView, SketchCanvas, UIPencilInteractionDelegate {
    private let delegateProxy = CanvasDelegateProxy()
    private var changeCallback: (@Sendable (Bool, Bool) -> Void)?
    private var strokesCallback: (@Sendable (String, String) -> Void)?
    private var pencilActionCallback: (@Sendable (String) -> Void)?

    private var activeTool: String = "pen"
    private var activeColorHex: String = "#C4342F"
    private var activeWidth: CGFloat = 3.0
    private var isReadOnlyMode: Bool = false

    // Tracks PKStroke fingerprint -> portable 16-hex stroke ID so eraser/undo diffs are exact.
    private var strokeIDByFingerprint: [String: String] = [:]
    private var knownStrokes: [String: PortableStroke] = [:]
    private var isApplyingRemote: Bool = false

    private let paperBgColor = UIColor(red: 0xFC / 255.0, green: 0xFB / 255.0, blue: 0xF8 / 255.0, alpha: 1.0)
    private let dotLayer = CALayer()
    private let hoverRing = CAShapeLayer()
    private var pencilInteraction: UIPencilInteraction?

    override init(frame: CGRect) {
        super.init(frame: frame)
        backgroundColor = paperBgColor
        isOpaque = true
        // Default to pencil-only on iPad so fingers pan/scroll/tap without accidental ink.
        drawingPolicy = UIDevice.current.userInterfaceIdiom == .pad ? .pencilOnly : .anyInput
        delegateProxy.owner = self
        delegate = delegateProxy
        setupDotGrid()
        setupPencilSupport()
        applyTool()
    }

    @available(*, unavailable)
    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    private func setupDotGrid() {
        let size: CGFloat = 24
        UIGraphicsBeginImageContextWithOptions(CGSize(width: size, height: size), false, 0)
        if let ctx = UIGraphicsGetCurrentContext() {
            ctx.setFillColor(UIColor(red: 0xE4 / 255.0, green: 0xE0 / 255.0, blue: 0xD8 / 255.0, alpha: 1.0).cgColor)
            ctx.fillEllipse(in: CGRect(x: size - 2, y: size - 2, width: 1.6, height: 1.6))
        }
        let tile = UIGraphicsGetImageFromCurrentImageContext()
        UIGraphicsEndImageContext()
        if let tile = tile {
            backgroundColor = UIColor(patternImage: tile)
            // Keep warm paper tint behind transparent pattern
            layer.backgroundColor = paperBgColor.cgColor
        }
    }

    private func setupPencilSupport() {
        let interaction = UIPencilInteraction()
        interaction.delegate = self
        addInteraction(interaction)
        pencilInteraction = interaction

        hoverRing.fillColor = UIColor.clear.cgColor
        hoverRing.lineWidth = 1.5
        hoverRing.isHidden = true
        layer.addSublayer(hoverRing)

        let hover = UIHoverGestureRecognizer(target: self, action: #selector(handleHover(_:)))
        addGestureRecognizer(hover)
    }

    @objc private func handleHover(_ gr: UIHoverGestureRecognizer) {
        if isReadOnlyMode || gr.state == .ended || gr.state == .cancelled || gr.state == .failed {
            hoverRing.isHidden = true
            return
        }
        let pt = gr.location(in: self)
        let r = max(3.5, activeWidth * (activeTool == "highlighter" ? 1.8 : 0.9))
        hoverRing.path = UIBezierPath(ovalIn: CGRect(x: pt.x - r, y: pt.y - r, width: r * 2, height: r * 2)).cgPath
        hoverRing.strokeColor = (activeTool == "eraser" ? UIColor.darkGray : uiColor(from: activeColorHex)).withAlphaComponent(0.7).cgColor
        hoverRing.isHidden = false
    }

    // Pencil 2 double-tap toggles pen <-> eraser cleanly.
    func pencilInteractionDidTap(_ interaction: UIPencilInteraction) {
        togglePenEraser(source: "double_tap")
    }

    @available(iOS 17.5, *)
    func pencilInteraction(_ interaction: UIPencilInteraction, didReceiveTap tap: UIPencilInteraction.Tap) {
        togglePenEraser(source: "double_tap")
    }

    @available(iOS 17.5, *)
    func pencilInteraction(_ interaction: UIPencilInteraction, didReceiveSqueeze squeeze: UIPencilInteraction.Squeeze) {
        if squeeze.phase == .ended {
            togglePenEraser(source: "squeeze")
        }
    }

    private func togglePenEraser(source: String) {
        if activeTool == "eraser" {
            activeTool = "pen"
        } else {
            activeTool = "eraser"
        }
        applyTool()
        pencilActionCallback?("\(source):\(activeTool)")
    }

    private func applyTool() {
        let color = uiColor(from: activeColorHex)
        let w = max(1.0, activeWidth)
        switch activeTool {
        case "eraser":
            tool = PKEraserTool(.vector)
        case "highlighter":
            tool = PKInkingTool(.marker, color: color.withAlphaComponent(0.38), width: w * 2.8)
        case "pencil":
            tool = PKInkingTool(.pencil, color: color, width: w)
        default:
            tool = PKInkingTool(.pen, color: color, width: w)
        }
    }

    func setTool(tool: String, width: Double) {
        activeTool = tool
        activeWidth = CGFloat(width)
        applyTool()
    }

    func setToolStyle(tool: String, colorHex: String, width: Double) {
        activeTool = tool
        if colorHex.hasPrefix("#") && colorHex.count == 7 {
            activeColorHex = colorHex
        }
        activeWidth = CGFloat(width)
        applyTool()
    }

    func setPencilOnly(only: Bool) {
        drawingPolicy = only ? .pencilOnly : .anyInput
    }

    func setReadOnly(readOnly: Bool) {
        isReadOnlyMode = readOnly
        isUserInteractionEnabled = !readOnly
        if readOnly {
            hoverRing.isHidden = true
        }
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
        syncDiffAndNotify()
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
            paperBgColor.setFill()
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
        isApplyingRemote = true
        defer { isApplyingRemote = false }
        drawing = try PKDrawing(data: data)
        rebuildStrokeIndex()
        notifyChange()
    }

    func exportStrokesJSON() throws -> Data {
        let arr = drawing.strokes.compactMap { convertStroke($0, existingID: strokeIDByFingerprint[fingerprint($0)]) }
        return try JSONEncoder().encode(arr)
    }

    func loadRemoteStrokesJSON(data: Data) throws {
        let remote = try JSONDecoder().decode([PortableStroke].self, from: data)
        var remoteByID: [String: PortableStroke] = [:]
        for st in remote {
            remoteByID[st.id] = st
        }
        // Incremental update: keep existing matching PKStrokes intact to avoid flicker.
        var kept: [PKStroke] = []
        var presentIDs = Set<String>()
        for pk in drawing.strokes {
            let fp = fingerprint(pk)
            if let id = strokeIDByFingerprint[fp], remoteByID[id] != nil {
                kept.append(pk)
                presentIDs.insert(id)
            }
        }
        for st in remote where !presentIDs.contains(st.id) {
            if let pk = makePKStroke(from: st) {
                kept.append(pk)
                strokeIDByFingerprint[fingerprint(pk)] = st.id
                knownStrokes[st.id] = st
            }
        }
        isApplyingRemote = true
        defer { isApplyingRemote = false }
        drawing = PKDrawing(strokes: kept)
        notifyChange()
    }

    func onChanged(f: @escaping @Sendable (Bool, Bool) -> Void) -> any Closer {
        changeCallback = f
        return NativeCloser { [weak self] in
            self?.changeCallback = nil
        }
    }

    func onStrokesChanged(f: @escaping @Sendable (String, String) -> Void) -> any Closer {
        strokesCallback = f
        return NativeCloser { [weak self] in
            self?.strokesCallback = nil
        }
    }

    func onPencilAction(f: @escaping @Sendable (String) -> Void) -> any Closer {
        pencilActionCallback = f
        return NativeCloser { [weak self] in
            self?.pencilActionCallback = nil
        }
    }

    fileprivate func handleDrawingDidChange() {
        if isApplyingRemote {
            return
        }
        syncDiffAndNotify()
    }

    private func syncDiffAndNotify() {
        var added: [PortableStroke] = []
        var currentIDs = Set<String>()
        var nextMap: [String: String] = [:]
        var nextKnown: [String: PortableStroke] = [:]

        for pk in drawing.strokes {
            let fp = fingerprint(pk)
            if let existingID = strokeIDByFingerprint[fp], let existing = knownStrokes[existingID] {
                nextMap[fp] = existingID
                nextKnown[existingID] = existing
                currentIDs.insert(existingID)
                continue
            }
            if let st = convertStroke(pk, existingID: nil) {
                nextMap[fp] = st.id
                nextKnown[st.id] = st
                currentIDs.insert(st.id)
                added.append(st)
            }
        }

        let deleted = knownStrokes.keys.filter { !currentIDs.contains($0) }
        strokeIDByFingerprint = nextMap
        knownStrokes = nextKnown

        if !added.isEmpty || !deleted.isEmpty, let cb = strokesCallback {
            let addedStr = (try? String(data: JSONEncoder().encode(added), encoding: .utf8)) ?? "[]"
            let deletedStr = (try? String(data: JSONEncoder().encode(Array(deleted)), encoding: .utf8)) ?? "[]"
            cb(addedStr, deletedStr)
        }
        notifyChange()
    }

    private func rebuildStrokeIndex() {
        strokeIDByFingerprint.removeAll()
        knownStrokes.removeAll()
        for pk in drawing.strokes {
            let fp = fingerprint(pk)
            if let st = convertStroke(pk, existingID: nil) {
                strokeIDByFingerprint[fp] = st.id
                knownStrokes[st.id] = st
            }
        }
    }

    private func notifyChange() {
        changeCallback?(undoManager?.canUndo ?? false, undoManager?.canRedo ?? false)
    }

    private func fingerprint(_ s: PKStroke) -> String {
        let b = s.renderBounds
        let n = s.path.count
        let first = n > 0 ? s.path[0].location : .zero
        let last = n > 0 ? s.path[n - 1].location : .zero
        return String(format: "%d:%.1f:%.1f:%.1f:%.1f:%.1f:%.1f:%.1f:%.1f", n, b.origin.x, b.origin.y, b.size.width, b.size.height, first.x, first.y, last.x, last.y)
    }

    private func convertStroke(_ s: PKStroke, existingID: String?) -> PortableStroke? {
        let sampled = s.path.interpolatedPoints(by: .distance(1.5))
        var pts: [[Float]] = []
        pts.reserveCapacity(64)
        var minX = Double.greatestFiniteMagnitude
        var minY = Double.greatestFiniteMagnitude
        var maxX = -Double.greatestFiniteMagnitude
        var maxY = -Double.greatestFiniteMagnitude
        for pt in sampled.prefix(4096) {
            let x = Double(pt.location.x)
            let y = Double(pt.location.y)
            let f = Float(max(0.1, min(1.0, pt.force > 0 ? pt.force : 0.7)))
            pts.append([Float(x), Float(y), f])
            if x < minX { minX = x }
            if y < minY { minY = y }
            if x > maxX { maxX = x }
            if y > maxY { maxY = y }
        }
        guard !pts.isEmpty else { return nil }
        let id = existingID ?? randomHex16()
        let toolName = s.ink.inkType == .marker ? "highlighter" : "pen"
        let rawW = s.path.count > 0 ? Double(s.path[0].size.width) : Double(activeWidth)
        let width: Double = rawW <= 2.2 ? 1.5 : (rawW >= 5.0 ? 6.0 : 3.0)
        return PortableStroke(
            id: id,
            author: "human",
            tool: toolName,
            color: hexString(from: s.ink.color),
            width: width,
            created_ms: Int64(Date().timeIntervalSince1970 * 1000),
            points: pts,
            bounds: PortableRect(x: minX, y: minY, w: max(0, maxX - minX), h: max(0, maxY - minY))
        )
    }

    private func makePKStroke(from st: PortableStroke) -> PKStroke? {
        guard !st.points.isEmpty else { return nil }
        let inkType: PKInk.InkType = st.tool == "highlighter" ? .marker : .pen
        var color = uiColor(from: st.color)
        if st.tool == "highlighter" {
            color = color.withAlphaComponent(0.38)
        }
        let ink = PKInk(inkType, color: color)
        let w = CGFloat(st.tool == "highlighter" ? st.width * 2.8 : st.width)
        var controlPoints: [PKStrokePoint] = []
        controlPoints.reserveCapacity(st.points.count)
        let t0 = Date(timeIntervalSince1970: Double(st.created_ms) / 1000.0)
        for (i, p) in st.points.enumerated() where p.count >= 2 {
            let loc = CGPoint(x: CGFloat(p[0]), y: CGFloat(p[1]))
            let force = p.count >= 3 ? CGFloat(max(0.1, min(1.0, p[2]))) : 0.7
            let size = CGSize(width: w * (0.7 + 0.45 * force), height: w * (0.7 + 0.45 * force))
            controlPoints.append(PKStrokePoint(location: loc, timeOffset: Double(i) * 0.008, size: size, opacity: 1.0, force: force, azimuth: 0, altitude: .pi / 2))
        }
        guard !controlPoints.isEmpty else { return nil }
        let path = PKStrokePath(controlPoints: controlPoints, creationDate: t0)
        return PKStroke(ink: ink, path: path)
    }

    private func randomHex16() -> String {
        var bytes = [UInt8](repeating: 0, count: 8)
        _ = SecRandomCopyBytes(kSecRandomDefault, bytes.count, &bytes)
        return bytes.map { String(format: "%02x", $0) }.joined()
    }

    private func uiColor(from hex: String) -> UIColor {
        let s = hex.trimmingCharacters(in: CharacterSet.alphanumerics.inverted)
        guard s.count == 6, let val = UInt64(s, radix: 16) else {
            return UIColor(red: 0xC4 / 255.0, green: 0x34 / 255.0, blue: 0x2F / 255.0, alpha: 1.0)
        }
        return UIColor(
            red: CGFloat((val >> 16) & 0xFF) / 255.0,
            green: CGFloat((val >> 8) & 0xFF) / 255.0,
            blue: CGFloat(val & 0xFF) / 255.0,
            alpha: 1.0
        )
    }

    private func hexString(from color: UIColor) -> String {
        var r: CGFloat = 0, g: CGFloat = 0, b: CGFloat = 0, a: CGFloat = 0
        color.getRed(&r, green: &g, blue: &b, alpha: &a)
        return String(format: "#%02X%02X%02X", Int(round(r * 255)), Int(round(g * 255)), Int(round(b * 255)))
    }

    func close() throws {
        changeCallback = nil
        strokesCallback = nil
        pencilActionCallback = nil
        hoverRing.removeFromSuperlayer()
        if let inter = pencilInteraction {
            removeInteraction(inter)
        }
        pencilInteraction = nil
        delegateProxy.owner = nil
        delegate = nil
    }
}
