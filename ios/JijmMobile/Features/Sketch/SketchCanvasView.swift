import PencilKit
import SwiftUI
import UIKit

/// The drawing tools (spec 6.2): PencilKit's pen and vector eraser, the three
/// hollow shapes and a text box. Shape and text tools drive the overlay editor;
/// ink tools drive PencilKit.
enum SketchTool: String, CaseIterable, Identifiable {
    case pen
    case eraser
    case rectangle
    case ellipse
    case arrow
    case text

    var id: String { rawValue }

    var title: String {
        switch self {
        case .pen: return "笔"
        case .eraser: return "橡皮"
        case .rectangle: return "矩形"
        case .ellipse: return "椭圆"
        case .arrow: return "箭头"
        case .text: return "文字"
        }
    }

    var systemImage: String {
        switch self {
        case .pen: return "pencil.tip"
        case .eraser: return "eraser"
        case .rectangle: return "rectangle"
        case .ellipse: return "circle"
        case .arrow: return "arrow.up.right"
        case .text: return "textformat"
        }
    }

    var accessibilityID: String { "sketch.tool.\(rawValue)" }

    /// The overlay kind a shape tool creates; nil for ink tools.
    var overlayKind: SketchOverlayItem.Kind? {
        switch self {
        case .rectangle: return .rectangle
        case .ellipse: return .ellipse
        case .arrow: return .arrow
        case .text: return .text
        case .pen, .eraser: return nil
        }
    }

    var editsOverlays: Bool { overlayKind != nil }
}

/// The three pen widths from spec 6.2.
enum SketchPenWidth: CGFloat, CaseIterable, Identifiable {
    case thin = 1.5
    case regular = 3
    case bold = 6

    var id: CGFloat { rawValue }
    var label: String { String(format: "%.1f", rawValue) }
}

/// The paper's approved constants (spec 9). The paper stays white and the ink
/// stays graphite in both appearances, like a sheet on a dark desk.
enum SketchPaper {
    static let surface = UIColor.white
    static let grid = UIColor(hex: 0xF0F0EC)
    static let ink = UIColor(hex: 0x232326)
    static let shadowOpacity: Float = 0.06
}

/// Tool state shared by the rail and the canvas. Undo lives on PencilKit's own
/// manager so Task 3 can register shapes and text into the same stack.
///
/// The chosen tool and width persist in `UserDefaults` (spec 16.1): the panel
/// and the full-screen editor each own a controller, and both start from the
/// same stored choice.
@MainActor
@Observable
final class SketchCanvasController {
    static let toolKey = "jijm.sketch.tool"
    static let penWidthKey = "jijm.sketch.penWidth"

    // These stay plain stored properties. Persisting in `didSet` pinned the
    // main thread: `@State` re-evaluates this controller's initial value on
    // every parent body pass, `init` restores the stored tool, and a write to
    // `UserDefaults` (even of the same value) posts a change that invalidates
    // every `@AppStorage` reader — including the panel — forever. The surfaces
    // persist through `sketchToolSync` instead, which writes only on a real
    // controller change.
    var tool: SketchTool = .pen
    var penWidth: SketchPenWidth = .regular

    private(set) var canUndo = false
    private(set) var canRedo = false

    @ObservationIgnored weak var canvasView: PKCanvasView?
    @ObservationIgnored private var previousTool: SketchTool = .pen

    init() {
        let rawTool = UserDefaults.standard.string(forKey: Self.toolKey) ?? ""
        let tool = SketchTool(rawValue: rawTool) ?? .pen
        let rawWidth = UserDefaults.standard.double(forKey: Self.penWidthKey)
        self.tool = tool
        self.penWidth = SketchPenWidth(rawValue: CGFloat(rawWidth)) ?? .regular
        self.previousTool = tool == .eraser ? .pen : tool
    }

    func select(_ tool: SketchTool) {
        if tool == .eraser, self.tool != .eraser {
            previousTool = self.tool
        }
        self.tool = tool
    }

    /// A vector-eraser stroke finished; return to the tool that was in use
    /// before it (spec 6.2).
    func eraserFinished() {
        select(previousTool == .eraser ? .pen : previousTool)
    }

    func undo() {
        guard let manager = canvasView?.undoManager else { return }
        canvasView?.becomeFirstResponder()
        manager.undo()
        refreshUndoState()
    }

    func redo() {
        guard let manager = canvasView?.undoManager else { return }
        canvasView?.becomeFirstResponder()
        manager.redo()
        refreshUndoState()
    }

    func refreshUndoState() {
        let manager = canvasView?.undoManager
        let undo = manager?.canUndo ?? false
        let redo = manager?.canRedo ?? false
        // @Observable notifies on every assignment, equal or not; a no-op
        // refresh must not invalidate the panel's body.
        if canUndo != undo { canUndo = undo }
        if canRedo != redo { canRedo = redo }
    }
}

/// Keeps one surface's controller and the stored tool choice in step. The
/// panel and the full-screen editor are never the same view, so each keeps its
/// own controller and both read and write the same `@AppStorage` values; when
/// one surface writes while the other is still mounted, the mounted one
/// follows through `onChange`.
private struct SketchToolSync: ViewModifier {
    let controller: SketchCanvasController

    @AppStorage(SketchCanvasController.toolKey)
    private var storedTool = SketchTool.pen.rawValue
    @AppStorage(SketchCanvasController.penWidthKey)
    private var storedPenWidth = Double(SketchPenWidth.regular.rawValue)

    func body(content: Content) -> some View {
        content
            .onChange(of: storedTool, initial: true) { _, raw in
                let tool = SketchTool(rawValue: raw) ?? .pen
                if controller.tool != tool {
                    controller.tool = tool
                }
            }
            .onChange(of: storedPenWidth, initial: true) { _, raw in
                let width = SketchPenWidth(rawValue: CGFloat(raw)) ?? .regular
                if controller.penWidth != width {
                    controller.penWidth = width
                }
            }
            .onChange(of: controller.tool) { _, tool in
                if storedTool != tool.rawValue {
                    storedTool = tool.rawValue
                }
            }
            .onChange(of: controller.penWidth) { _, width in
                if storedPenWidth != Double(width.rawValue) {
                    storedPenWidth = Double(width.rawValue)
                }
            }
    }
}

extension View {
    /// Mirrors a sketch surface's tool and width into the shared stored choice.
    func sketchToolSync(_ controller: SketchCanvasController) -> some View {
        modifier(SketchToolSync(controller: controller))
    }
}

/// The PencilKit canvas on a fixed 720 pt square page (spec 6.1).
///
/// Composition (spec 13): the canvas sits at paper size inside our own
/// `UIScrollView`, and that scroll view is the zoom/pan container
/// (`viewForZooming` returns the whole paper). PKCanvasView also subclasses
/// UIScrollView, but its own zoom only scales the ink inside a clipped
/// viewport: the paper, grid, border and empty hint would stay at viewport
/// size. A fixed paper needs all of them to scale together, so the outer
/// container owns the gesture and the canvas is a non-scrolling drawing
/// surface inside it.
struct SketchCanvasView: UIViewRepresentable {
    let page: SketchPage
    var gridVisible: Bool
    var tool: SketchTool
    var penWidth: SketchPenWidth
    var drawingPolicy: PKCanvasViewDrawingPolicy
    let controller: SketchCanvasController

    var onDrawingChanged: (PKDrawing) -> Void
    var onOverlaysChanged: ([SketchOverlayItem], String) -> Void
    var onZoomChanged: (CGFloat) -> Void
    var onPencilSeen: () -> Void

    func makeCoordinator() -> SketchCanvasCoordinator {
        SketchCanvasCoordinator(controller: controller)
    }

    func makeUIView(context: Context) -> SketchCanvasContainerView {
        context.coordinator.makeContainer()
    }

    func updateUIView(_ uiView: SketchCanvasContainerView, context: Context) {
        context.coordinator.update(
            page: page,
            gridVisible: gridVisible,
            tool: tool,
            penWidth: penWidth,
            drawingPolicy: drawingPolicy,
            onDrawingChanged: onDrawingChanged,
            onOverlaysChanged: onOverlaysChanged,
            onZoomChanged: onZoomChanged,
            onPencilSeen: onPencilSeen
        )
    }

    static func dismantleUIView(
        _ uiView: SketchCanvasContainerView,
        coordinator: SketchCanvasCoordinator
    ) {
        coordinator.tearDown()
    }
}

/// The drawing surface. Its undo history belongs to the view instead of the
/// responder chain: inside the panel, reading `undoManager` from `UIResponder`
/// walked through nested SwiftUI hosting controllers and recursed until the
/// main thread was pinned (spec 16.4). An owned manager also gives each canvas
/// its own, page-scoped history.
final class SketchPKCanvasView: PKCanvasView {
    private let ownUndoManager = UndoManager()

    override var undoManager: UndoManager? { ownUndoManager }
}

/// The paper container: a fixed-square sheet with its own zoom and pan.
final class SketchCanvasContainerView: UIView {
    var onLayout: (() -> Void)?

    override func layoutSubviews() {
        super.layoutSubviews()
        onLayout?()
    }
}

@MainActor
final class SketchCanvasCoordinator: NSObject, PKCanvasViewDelegate, UIScrollViewDelegate {
    private let controller: SketchCanvasController
    private weak var container: SketchCanvasContainerView?
    private let scrollView = UIScrollView()
    private let paperView = UIView()
    private let gridView = SketchGridBackgroundView()
    private let canvasView = SketchPKCanvasView()
    private let overlayEditor = SketchOverlayEditorView()
    private let hintLabel = UILabel()
    private let borderView = SketchPaperBorderView()
    private let pencilObserver = PencilTouchObserver()

    private var currentPage: SketchPage?
    private var appliedPageID: String?
    private var lastContainerSize: CGSize = .zero
    private var appliedToolKey: String?
    private var appliedPolicy: PKCanvasViewDrawingPolicy?
    private var appliedGridVisible: Bool?
    private var isApplyingPage = false
    private var sawPencil = false
    private var reportedPencil = false

    private var onDrawingChanged: (PKDrawing) -> Void = { _ in }
    private var onOverlaysChanged: ([SketchOverlayItem], String) -> Void = { _, _ in }
    private var onZoomChanged: (CGFloat) -> Void = { _ in }
    private var onPencilSeen: () -> Void = {}

    private var undoObservers: [NSObjectProtocol] = []

    init(controller: SketchCanvasController) {
        self.controller = controller
    }

    func makeContainer() -> SketchCanvasContainerView {
        let container = SketchCanvasContainerView()
        container.backgroundColor = .clear
        container.accessibilityIdentifier = "pad.canvas"
        container.onLayout = { [weak self] in
            self?.containerDidLayout()
        }
        self.container = container

        scrollView.translatesAutoresizingMaskIntoConstraints = false
        scrollView.delegate = self
        scrollView.minimumZoomScale = SketchPage.minZoom
        scrollView.maximumZoomScale = SketchPage.maxZoom
        scrollView.bouncesZoom = false
        scrollView.bounces = false
        scrollView.showsHorizontalScrollIndicator = false
        scrollView.showsVerticalScrollIndicator = false
        scrollView.contentInsetAdjustmentBehavior = .never
        scrollView.backgroundColor = .clear
        scrollView.delaysContentTouches = false
        // Pencil strokes belong to the canvas; a finger pans. Without this the
        // scroll view can claim a Pencil drag as a pan on zoomed pages.
        scrollView.panGestureRecognizer.allowedTouchTypes = [
            NSNumber(value: UITouch.TouchType.direct.rawValue),
            NSNumber(value: UITouch.TouchType.indirectPointer.rawValue),
        ]
        container.addSubview(scrollView)
        NSLayoutConstraint.activate([
            scrollView.topAnchor.constraint(equalTo: container.topAnchor),
            scrollView.bottomAnchor.constraint(equalTo: container.bottomAnchor),
            scrollView.leadingAnchor.constraint(equalTo: container.leadingAnchor),
            scrollView.trailingAnchor.constraint(equalTo: container.trailingAnchor),
        ])

        paperView.frame = CGRect(
            x: 0,
            y: 0,
            width: SketchPage.paperSide,
            height: SketchPage.paperSide
        )
        paperView.backgroundColor = SketchPaper.surface
        paperView.layer.shadowColor = UIColor.black.cgColor
        paperView.layer.shadowOpacity = SketchPaper.shadowOpacity
        paperView.layer.shadowRadius = 10
        paperView.layer.shadowOffset = CGSize(width: 0, height: 2)
        paperView.layer.shadowPath = UIBezierPath(rect: paperView.bounds).cgPath
        paperView.accessibilityIdentifier = "pad.canvas.paper"
        scrollView.addSubview(paperView)
        scrollView.contentSize = paperView.bounds.size

        gridView.frame = paperView.bounds
        gridView.autoresizingMask = [.flexibleWidth, .flexibleHeight]
        paperView.addSubview(gridView)

        canvasView.frame = paperView.bounds
        canvasView.autoresizingMask = [.flexibleWidth, .flexibleHeight]
        canvasView.backgroundColor = .clear
        canvasView.isOpaque = false
        // The outer scroll view owns pan and zoom; the canvas is drawing-only.
        canvasView.isScrollEnabled = false
        canvasView.bounces = false
        canvasView.bouncesZoom = false
        canvasView.contentInsetAdjustmentBehavior = .never
        canvasView.delegate = self
        paperView.addSubview(canvasView)
        controller.canvasView = canvasView

        // Vector items sit above the ink and scale with the paper. The editor
        // registers its changes into the canvas's undo manager, so ink and
        // shapes share one history (spec 6.4).
        overlayEditor.frame = paperView.bounds
        overlayEditor.autoresizingMask = [.flexibleWidth, .flexibleHeight]
        overlayEditor.onItemsChanged = { [weak self] items in
            guard let self, let pageID = self.appliedPageID else { return }
            self.updateHint(animated: true)
            self.onOverlaysChanged(items, pageID)
        }
        overlayEditor.undoManagerProvider = { [weak self] in
            self?.canvasView.undoManager
        }
        paperView.addSubview(overlayEditor)

        hintLabel.text = "用笔画第一笔"
        hintLabel.font = .systemFont(ofSize: 13)
        hintLabel.textColor = SketchPaper.ink.withAlphaComponent(0.16)
        hintLabel.isUserInteractionEnabled = false
        hintLabel.isAccessibilityElement = false
        hintLabel.sizeToFit()
        hintLabel.center = CGPoint(
            x: paperView.bounds.midX,
            y: paperView.bounds.midY
        )
        paperView.addSubview(hintLabel)

        borderView.frame = paperView.bounds
        borderView.autoresizingMask = [.flexibleWidth, .flexibleHeight]
        paperView.addSubview(borderView)

        pencilObserver.cancelsTouchesInView = false
        pencilObserver.delaysTouchesBegan = false
        pencilObserver.delaysTouchesEnded = false
        pencilObserver.onPencil = { [weak self] in
            self?.sawPencil = true
        }
        canvasView.addGestureRecognizer(pencilObserver)

        // Only this canvas's history matters; observing every undo manager in
        // the app made unrelated text editing refresh the sketch tools.
        //
        // `NSUndoManagerCheckpoint` is deliberately absent: reading
        // `canUndo`/`canRedo` posts that notification itself, so observing it
        // and querying the manager from the observer re-fires forever and
        // pins the main thread (spec 16.4). Undo changes, redo changes and
        // closed groups are enough to keep the two buttons honest.
        if let manager = canvasView.undoManager {
            for name in [
                Notification.Name.NSUndoManagerDidUndoChange,
                .NSUndoManagerDidRedoChange,
                .NSUndoManagerDidCloseUndoGroup,
            ] {
                undoObservers.append(NotificationCenter.default.addObserver(
                    forName: name,
                    object: manager,
                    queue: .main
                ) { [weak self] _ in
                    Task { @MainActor in
                        self?.controller.refreshUndoState()
                    }
                })
            }
        }

        return container
    }

    func tearDown() {
        for observer in undoObservers {
            NotificationCenter.default.removeObserver(observer)
        }
        undoObservers = []
        overlayEditor.onItemsChanged = nil
        overlayEditor.undoManagerProvider = { nil }
        controller.canvasView = nil
    }

    func update(
        page: SketchPage,
        gridVisible: Bool,
        tool: SketchTool,
        penWidth: SketchPenWidth,
        drawingPolicy: PKCanvasViewDrawingPolicy,
        onDrawingChanged: @escaping (PKDrawing) -> Void,
        onOverlaysChanged: @escaping ([SketchOverlayItem], String) -> Void,
        onZoomChanged: @escaping (CGFloat) -> Void,
        onPencilSeen: @escaping () -> Void
    ) {
        currentPage = page
        self.onDrawingChanged = onDrawingChanged
        self.onOverlaysChanged = onOverlaysChanged
        self.onZoomChanged = onZoomChanged
        self.onPencilSeen = onPencilSeen

        if appliedPageID != page.id {
            applyPageIfPossible()
        }
        if !overlayEditor.isBusy, overlayEditor.items != page.overlayItems {
            // The page is the source of truth: a page load, a store refresh or
            // an undo applied outside the editor lands here.
            overlayEditor.setItems(page.overlayItems)
        }
        applyGrid(gridVisible)
        applyTool(tool, penWidth: penWidth)
        applyPolicy(drawingPolicy)
    }

    // MARK: - Page

    private func containerDidLayout() {
        guard let container, container.bounds.width > 0, container.bounds.height > 0 else {
            return
        }
        if appliedPageID != currentPage?.id {
            applyPageIfPossible()
            return
        }
        guard appliedPageID != nil else { return }
        if container.bounds.size != lastContainerSize {
            // Rotation, a rail collapse or a safe-area change gives the paper
            // a new available space; fit it like a fresh page (spec 6.1).
            lastContainerSize = container.bounds.size
            fitToContainer()
        } else {
            centerContent()
        }
    }

    private func applyPageIfPossible() {
        guard let page = currentPage,
              let container,
              container.bounds.width > 0,
              container.bounds.height > 0,
              appliedPageID != page.id else { return }

        // A text box that was still open belongs to the page being left; commit
        // it before the identifiers swap.
        overlayEditor.finishTextEditing(commit: true)

        isApplyingPage = true
        appliedPageID = page.id
        canvasView.drawing = page.drawing
        // A new page starts a new undo history; you can never undo into the
        // previous page's ink or shapes.
        canvasView.undoManager?.removeAllActions()
        overlayEditor.select(nil)
        overlayEditor.setItems(page.overlayItems)
        updateHint(animated: false)

        let zoom = page.lastZoom > 0
            ? min(max(page.lastZoom, SketchPage.minZoom), SketchPage.maxZoom)
            : fitZoom()
        scrollView.setZoomScale(zoom, animated: false)
        overlayEditor.zoomScale = zoom
        centerContent()
        lastContainerSize = container.bounds.size

        isApplyingPage = false
        controller.refreshUndoState()
    }

    /// The default view: the paper fills the canvas with a 12 pt margin on
    /// every side, still bounded by the page's zoom range (spec 6.1).
    private func fitZoom() -> CGFloat {
        guard let container else { return SketchPage.minZoom }
        let available = min(container.bounds.width, container.bounds.height) - 24
        guard available > 0 else { return SketchPage.minZoom }
        return min(
            max(available / SketchPage.paperSide, SketchPage.minZoom),
            SketchPage.maxZoom
        )
    }

    /// Refits a page that is already on screen after its space changed.
    private func fitToContainer() {
        scrollView.setZoomScale(fitZoom(), animated: false)
        centerContent()
    }

    private func centerContent() {
        let horizontal = max(
            0,
            (scrollView.bounds.width - scrollView.contentSize.width) / 2
        )
        let vertical = max(
            0,
            (scrollView.bounds.height - scrollView.contentSize.height) / 2
        )
        scrollView.contentInset = UIEdgeInsets(
            top: vertical,
            left: horizontal,
            bottom: vertical,
            right: horizontal
        )
    }

    // MARK: - View state

    private func applyGrid(_ visible: Bool) {
        guard appliedGridVisible != visible else { return }
        appliedGridVisible = visible
        gridView.isHidden = !visible
    }

    private func applyTool(_ tool: SketchTool, penWidth: SketchPenWidth) {
        let key = "\(tool.rawValue):\(penWidth.rawValue)"
        guard appliedToolKey != key else { return }
        appliedToolKey = key
        switch tool {
        case .pen, .rectangle, .ellipse, .arrow, .text:
            canvasView.tool = PKInkingTool(
                .pen,
                color: SketchPaper.ink,
                width: penWidth.rawValue
            )
        case .eraser:
            canvasView.tool = PKEraserTool(.vector)
        }

        // Vector tools take the single finger (or Pencil) for draw/select;
        // pinching and a two-finger pan still reach the scroll view. Ink tools
        // leave every touch that PencilKit does not want to the scroll view.
        let overlayTool = tool.editsOverlays
        canvasView.isUserInteractionEnabled = !overlayTool
        overlayEditor.tool = tool
        overlayEditor.isUserInteractionEnabled = overlayTool
        scrollView.panGestureRecognizer.minimumNumberOfTouches = overlayTool ? 2 : 1
    }

    private func applyPolicy(_ policy: PKCanvasViewDrawingPolicy) {
        guard appliedPolicy != policy else { return }
        appliedPolicy = policy
        canvasView.drawingPolicy = policy
    }

    private func updateHint(animated: Bool) {
        let empty = canvasView.drawing.strokes.isEmpty
            && overlayEditor.items.isEmpty
            && !overlayEditor.isBusy
        let alpha: CGFloat = empty ? 1 : 0
        guard animated else {
            hintLabel.alpha = alpha
            return
        }
        UIView.animate(withDuration: 0.16) {
            self.hintLabel.alpha = alpha
        }
    }

    // MARK: - PKCanvasViewDelegate

    func canvasViewDrawingDidChange(_ canvasView: PKCanvasView) {
        guard !isApplyingPage else { return }
        updateHint(animated: true)
        controller.refreshUndoState()
        onDrawingChanged(canvasView.drawing)
    }

    func canvasViewDidEndUsingTool(_ canvasView: PKCanvasView) {
        if controller.tool == .eraser {
            controller.eraserFinished()
        }
        if sawPencil, !reportedPencil {
            reportedPencil = true
            onPencilSeen()
        }
        controller.refreshUndoState()
    }

    // MARK: - UIScrollViewDelegate

    func viewForZooming(in scrollView: UIScrollView) -> UIView? {
        paperView
    }

    func scrollViewDidZoom(_ scrollView: UIScrollView) {
        centerContent()
        overlayEditor.zoomScale = scrollView.zoomScale
        guard !isApplyingPage else { return }
        onZoomChanged(scrollView.zoomScale)
    }
}

/// The 24 pt reference grid (spec 6.1). It lives under the ink, scales with the
/// page, never intercepts touches and is never exported.
final class SketchGridBackgroundView: UIView {
    override init(frame: CGRect) {
        super.init(frame: frame)
        backgroundColor = .clear
        isOpaque = false
        isUserInteractionEnabled = false
        contentMode = .redraw
    }

    @available(*, unavailable)
    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    override func draw(_ rect: CGRect) {
        guard let context = UIGraphicsGetCurrentContext() else { return }
        context.setStrokeColor(SketchPaper.grid.cgColor)
        context.setLineWidth(0.5)
        var x: CGFloat = 0
        while x <= bounds.width {
            context.move(to: CGPoint(x: x, y: 0))
            context.addLine(to: CGPoint(x: x, y: bounds.height))
            x += SketchPage.gridStep
        }
        var y: CGFloat = 0
        while y <= bounds.height {
            context.move(to: CGPoint(x: 0, y: y))
            context.addLine(to: CGPoint(x: bounds.width, y: y))
            y += SketchPage.gridStep
        }
        context.strokePath()
    }
}

/// A 0.5 pt border that follows the theme token in both appearances.
final class SketchPaperBorderView: UIView {
    override init(frame: CGRect) {
        super.init(frame: frame)
        backgroundColor = .clear
        isUserInteractionEnabled = false
        layer.borderWidth = 0.5
        updateBorderColor()
        registerForTraitChanges([UITraitUserInterfaceStyle.self]) {
            (view: SketchPaperBorderView, _) in
            view.updateBorderColor()
        }
    }

    @available(*, unavailable)
    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    private func updateBorderColor() {
        layer.borderColor = UIColor(Theme.line)
            .resolvedColor(with: traitCollection)
            .cgColor
    }
}

/// Sees the first Pencil touch without consuming it, so the app can switch to
/// the pencil-only policy only after a Pencil has actually been present.
final class PencilTouchObserver: UIGestureRecognizer {
    var onPencil: (() -> Void)?
    private var reported = false

    init() {
        super.init(target: nil, action: nil)
    }

    override func touchesBegan(_ touches: Set<UITouch>, with event: UIEvent) {
        guard !reported, touches.contains(where: { $0.type == .pencil }) else {
            return
        }
        reported = true
        onPencil?()
    }

    override func touchesEnded(_ touches: Set<UITouch>, with event: UIEvent) {
        state = .failed
    }

    override func touchesCancelled(_ touches: Set<UITouch>, with event: UIEvent) {
        state = .failed
    }

    override func canPrevent(_ preventedGestureRecognizer: UIGestureRecognizer) -> Bool {
        false
    }

    override func canBePrevented(by preventingGestureRecognizer: UIGestureRecognizer) -> Bool {
        false
    }
}
