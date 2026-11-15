import UIKit

/// The vector editing layer above the ink (spec 6.2).
///
/// It lives inside the zooming paper, so items are stored in page points and
/// stay glued to the ink at every zoom. Only the selection chrome — outline,
/// handles, delete control — counter-scales by the zoom factor so it keeps a
/// constant size on screen and a 44 pt hit target.
///
/// Every committed change is registered into the PencilKit canvas's undo
/// manager (`undoManagerProvider`), so ink, shapes and text share exactly one
/// stack (spec 6.4).
@MainActor
final class SketchOverlayEditorView: UIView {
    private enum Interaction {
        case create(
            kind: SketchOverlayItem.Kind,
            anchor: CGPoint,
            oldItems: [SketchOverlayItem],
            id: String
        )
        case move(
            id: String,
            anchor: CGPoint,
            origin: CGRect,
            oldItems: [SketchOverlayItem],
            wasSelected: Bool,
            moved: Bool
        )
        case resize(
            id: String,
            corner: SketchOverlayItem.Corner,
            anchor: CGPoint,
            oldItems: [SketchOverlayItem],
            changed: Bool
        )

        var oldItems: [SketchOverlayItem] {
            switch self {
            case .create(_, _, let oldItems, _): return oldItems
            case .move(_, _, _, let oldItems, _, _): return oldItems
            case .resize(_, _, _, let oldItems, _): return oldItems
            }
        }

        var isChangeInProgress: Bool {
            switch self {
            case .create: return true
            case .move(_, _, _, _, _, let moved): return moved
            case .resize(_, _, _, _, let changed): return changed
            }
        }
    }

    private struct TextSession {
        let id: String
        let oldItems: [SketchOverlayItem]
        let isNew: Bool
    }

    // MARK: - State

    private(set) var items: [SketchOverlayItem] = []
    private(set) var selectedItemID: String?
    private(set) var isEditingText = false
    private(set) var isInteracting = false

    var isBusy: Bool { isInteracting || isEditingText }

    /// Page points are multiplied by this in the scroll view; chrome divides
    /// by it to stay screen-sized.
    var zoomScale: CGFloat = 1 {
        didSet {
            guard oldValue != zoomScale else { return }
            updateChrome()
            setNeedsDisplay()
        }
    }

    var tool: SketchTool = .pen {
        didSet {
            guard oldValue != tool else { return }
            if !tool.editsOverlays {
                finishTextEditing(commit: true)
                select(nil)
            }
            isUserInteractionEnabled = tool.editsOverlays
            updateChrome()
            setNeedsDisplay()
        }
    }

    var onItemsChanged: (([SketchOverlayItem]) -> Void)?
    var onSelectionChanged: ((SketchOverlayItem?) -> Void)?
    var undoManagerProvider: () -> UndoManager? = { nil }

    private var interaction: Interaction?
    private var draftItem: SketchOverlayItem?
    private var pendingTextTap: CGPoint?
    private var textSession: TextSession?

    private let deleteButton = UIButton(type: .system)
    private let textView = UITextView()
    private let selectionElement = UIView()

    private var selectedItem: SketchOverlayItem? {
        guard let selectedItemID else { return nil }
        return items.first { $0.id == selectedItemID }
    }

    // MARK: - Life cycle

    override init(frame: CGRect) {
        super.init(frame: frame)
        backgroundColor = .clear
        isOpaque = false
        contentMode = .redraw
        isUserInteractionEnabled = false
        isMultipleTouchEnabled = true
        clipsToBounds = false
        setUpChrome()
    }

    @available(*, unavailable)
    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    private func setUpChrome() {
        deleteButton.tintColor = UIColor(Theme.danger)
        deleteButton.backgroundColor = SketchPaper.surface
        deleteButton.layer.cornerRadius = 22
        deleteButton.layer.borderWidth = 0.5
        deleteButton.layer.shadowColor = UIColor.black.cgColor
        deleteButton.layer.shadowOpacity = 0.10
        deleteButton.layer.shadowRadius = 4
        deleteButton.layer.shadowOffset = CGSize(width: 0, height: 1)
        deleteButton.setImage(
            UIImage(
                systemName: "trash",
                withConfiguration: UIImage.SymbolConfiguration(
                    pointSize: 15,
                    weight: .regular
                )
            ),
            for: .normal
        )
        deleteButton.accessibilityIdentifier = "sketch.overlay.delete"
        deleteButton.accessibilityLabel = "删除所选"
        deleteButton.isHidden = true
        deleteButton.addTarget(self, action: #selector(deleteSelected), for: .touchUpInside)
        addSubview(deleteButton)

        textView.isHidden = true
        textView.isEditable = true
        textView.isSelectable = true
        textView.backgroundColor = .clear
        textView.font = .systemFont(ofSize: SketchOverlayItem.fontSize)
        textView.textColor = SketchOverlayRenderer.inkColor
        textView.tintColor = UIColor(Theme.accent)
        textView.textContainerInset = .zero
        textView.textContainer.lineFragmentPadding = 0
        textView.autocorrectionType = .default
        textView.accessibilityIdentifier = "sketch.overlay.textEditor"
        textView.accessibilityLabel = "文本框"
        textView.delegate = self
        textView.layer.borderWidth = 1
        textView.layer.cornerRadius = 3
        addSubview(textView)

        selectionElement.isUserInteractionEnabled = false
        selectionElement.isAccessibilityElement = true
        selectionElement.accessibilityIdentifier = "sketch.overlay.selected"
        selectionElement.isHidden = true
        addSubview(selectionElement)

        applyChromeColors()
        registerForTraitChanges([UITraitUserInterfaceStyle.self]) {
            (view: SketchOverlayEditorView, _) in
            view.applyChromeColors()
            view.setNeedsDisplay()
        }
    }

    private func applyChromeColors() {
        let line = UIColor(Theme.line).resolvedColor(with: traitCollection)
        deleteButton.layer.borderColor = line.cgColor
        textView.layer.borderColor = UIColor(Theme.accent)
            .resolvedColor(with: traitCollection)
            .cgColor
    }

    // MARK: - External updates

    /// Replaces the item list (page load, undo from outside, store refresh).
    /// A live drag or an open text box owns the list and ignores this.
    func setItems(_ newItems: [SketchOverlayItem], selecting id: String? = nil) {
        guard !isBusy else { return }
        items = newItems
        if let id, newItems.contains(where: { $0.id == id }) {
            selectedItemID = id
        }
        if let selectedItemID, !newItems.contains(where: { $0.id == selectedItemID }) {
            self.selectedItemID = nil
        }
        updateChrome()
        setNeedsDisplay()
    }

    func select(_ id: String?) {
        guard selectedItemID != id else {
            updateChrome()
            return
        }
        selectedItemID = id
        updateChrome()
        setNeedsDisplay()
        onSelectionChanged?(selectedItem)
    }

    /// Ends a text session. A new empty box disappears; a new box with text
    /// registers one undo entry for the whole create-and-type action, so one
    /// undo removes the text rather than one character (spec 6.4).
    func finishTextEditing(commit: Bool) {
        guard let session = textSession else {
            if isEditingText {
                isEditingText = false
                textView.isHidden = true
            }
            return
        }
        textSession = nil
        isEditingText = false
        let typed = (textView.text ?? "")
            .trimmingCharacters(in: .whitespacesAndNewlines)
        textView.isHidden = true

        // Resigning first responder dismisses the keyboard, which can run a
        // SwiftUI layout pass *synchronously*. That pass may hand the editor
        // the page as it was before this commit (`page.overlayItems` without
        // the text box); because the session is already closed, `setItems`
        // would accept it and wipe the item out from under `guard index`
        // below. Mutate and publish first, then resign, so the page the
        // editor is compared against already carries the committed text.
        defer { textView.resignFirstResponder() }

        guard commit else {
            items = session.oldItems
            selectedItemID = nil
            updateChrome()
            setNeedsDisplay()
            return
        }

        if typed.isEmpty {
            items = session.oldItems
            if session.isNew {
                selectedItemID = nil
            }
            updateChrome()
            setNeedsDisplay()
            return
        }

        guard let index = items.firstIndex(where: { $0.id == session.id }) else {
            updateChrome()
            setNeedsDisplay()
            return
        }
        if !session.isNew, items[index].text == typed {
            updateChrome()
            setNeedsDisplay()
            return
        }
        items[index].text = typed
        selectedItemID = session.id
        notifyItemsChanged()
        registerUndo(restoring: session.oldItems, actionName: "文字")
        updateChrome()
        setNeedsDisplay()
    }

    // MARK: - Touch editing

    override func touchesBegan(_ touches: Set<UITouch>, with event: UIEvent?) {
        guard tool.editsOverlays, let touch = touches.first else { return }
        if (event?.allTouches?.count ?? 1) > 1 {
            cancelInteraction()
            return
        }
        finishTextEditing(commit: true)
        cancelInteraction()
        pendingTextTap = nil

        let point = touch.location(in: self)

        if let selected = selectedItem,
           let corner = selected.handleHit(
               point,
               tolerance: 22 / activeZoom
           ) {
            interaction = .resize(
                id: selected.id,
                corner: corner,
                anchor: selected.cornerPoint(for: corner.opposite),
                oldItems: items,
                changed: false
            )
            isInteracting = true
            return
        }

        if let hit = topmostItem(at: point) {
            let wasSelected = selectedItemID == hit.id
            select(hit.id)
            interaction = .move(
                id: hit.id,
                anchor: point,
                origin: hit.frame,
                oldItems: items,
                wasSelected: wasSelected,
                moved: false
            )
            isInteracting = true
            return
        }

        if let kind = tool.overlayKind, kind != .text {
            interaction = .create(
                kind: kind,
                anchor: point,
                oldItems: items,
                id: UUID().uuidString.lowercased()
            )
            isInteracting = true
            return
        }

        if tool == .text {
            pendingTextTap = point
        }
        select(nil)
    }

    override func touchesMoved(_ touches: Set<UITouch>, with event: UIEvent?) {
        guard let touch = touches.first else { return }
        let point = touch.location(in: self)

        if let start = pendingTextTap {
            if hypot(point.x - start.x, point.y - start.y) > 8 / activeZoom {
                pendingTextTap = nil
            }
            return
        }

        guard let interaction else { return }
        switch interaction {
        case .create(let kind, let anchor, _, let id):
            if let item = SketchOverlayItem.dragged(
                kind: kind,
                from: anchor,
                to: point,
                id: id
            ) {
                draftItem = item
                setNeedsDisplay()
            }

        case .move(let id, let anchor, let origin, let oldItems, let wasSelected, let moved):
            let dx = point.x - anchor.x
            let dy = point.y - anchor.y
            guard moved || hypot(dx, dy) > 3 / activeZoom else { return }
            guard let index = items.firstIndex(where: { $0.id == id }) else { return }
            var frame = origin.offsetBy(dx: dx, dy: dy)
            frame.origin.x = min(
                max(frame.origin.x, 0),
                SketchPage.paperSide - frame.width
            )
            frame.origin.y = min(
                max(frame.origin.y, 0),
                SketchPage.paperSide - frame.height
            )
            items[index].frame = frame
            self.interaction = .move(
                id: id,
                anchor: anchor,
                origin: origin,
                oldItems: oldItems,
                wasSelected: wasSelected,
                moved: true
            )
            notifyItemsChanged()
            updateChrome()
            setNeedsDisplay()

        case .resize(let id, let corner, let anchor, let oldItems, _):
            guard let index = items.firstIndex(where: { $0.id == id }) else { return }
            var frame = SketchOverlayItem.resizeFrame(anchor: anchor, to: point)
            frame.origin.x = max(0, frame.origin.x)
            frame.origin.y = max(0, frame.origin.y)
            if frame.maxX > SketchPage.paperSide {
                frame.size.width = SketchPage.paperSide - frame.minX
            }
            if frame.maxY > SketchPage.paperSide {
                frame.size.height = SketchPage.paperSide - frame.minY
            }
            items[index] = items[index].resized(to: frame)
            self.interaction = .resize(
                id: id,
                corner: corner,
                anchor: anchor,
                oldItems: oldItems,
                changed: true
            )
            notifyItemsChanged()
            updateChrome()
            setNeedsDisplay()
        }
    }

    override func touchesEnded(_ touches: Set<UITouch>, with event: UIEvent?) {
        if let interaction {
            self.interaction = nil
            isInteracting = false
            finish(interaction)
        } else if let point = pendingTextTap, tool == .text {
            pendingTextTap = nil
            insertTextBox(at: point)
        } else {
            pendingTextTap = nil
        }
        updateChrome()
        setNeedsDisplay()
    }

    override func touchesCancelled(_ touches: Set<UITouch>, with event: UIEvent?) {
        pendingTextTap = nil
        cancelInteraction()
        updateChrome()
        setNeedsDisplay()
    }

    private func finish(_ interaction: Interaction) {
        switch interaction {
        case .create(_, _, let oldItems, _):
            guard let item = draftItem else {
                select(nil)
                return
            }
            draftItem = nil
            items.append(item)
            selectedItemID = item.id
            notifyItemsChanged()
            registerUndo(restoring: oldItems, actionName: item.kindLabel)

        case .move(let id, _, _, let oldItems, let wasSelected, let moved):
            if moved {
                registerUndo(restoring: oldItems, actionName: "移动")
            } else if tool == .text, wasSelected,
                      let item = items.first(where: { $0.id == id }),
                      item.kind == .text {
                // The first tap selected it; this second tap edits it.
                beginTextEditing(id: id, oldItems: oldItems, isNew: false)
            }

        case .resize(_, _, _, let oldItems, let changed):
            if changed {
                registerUndo(restoring: oldItems, actionName: "缩放")
            }
        }
    }

    private func cancelInteraction() {
        guard let interaction else { return }
        self.interaction = nil
        draftItem = nil
        isInteracting = false
        let shouldNotify = interaction.isChangeInProgress
        items = interaction.oldItems
        if shouldNotify {
            notifyItemsChanged()
        }
        updateChrome()
        setNeedsDisplay()
    }

    private func topmostItem(at point: CGPoint) -> SketchOverlayItem? {
        let tolerance = 14 / activeZoom
        return items.reversed().first { $0.hitTest(point, tolerance: tolerance) }
    }

    private var activeZoom: CGFloat {
        max(zoomScale, 0.2)
    }

    // MARK: - Text boxes

    private func insertTextBox(at point: CGPoint) {
        let width = max(
            SketchOverlayItem.minSide,
            min(240, SketchPage.paperSide - point.x)
        )
        let height: CGFloat = 44
        var origin = point
        origin.x = min(max(origin.x, 0), SketchPage.paperSide - width)
        origin.y = min(max(origin.y, 0), SketchPage.paperSide - height)
        let item = SketchOverlayItem(
            kind: .text,
            frame: CGRect(origin: origin, size: CGSize(width: width, height: height))
        )
        let oldItems = items
        items.append(item)
        selectedItemID = item.id
        updateChrome()
        beginTextEditing(id: item.id, oldItems: oldItems, isNew: true)
    }

    private func beginTextEditing(
        id: String,
        oldItems: [SketchOverlayItem],
        isNew: Bool
    ) {
        finishTextEditing(commit: true)
        guard let item = items.first(where: { $0.id == id }) else { return }
        selectedItemID = id
        textSession = TextSession(id: id, oldItems: oldItems, isNew: isNew)
        isEditingText = true
        textView.frame = item.frame
        textView.text = item.text
        textView.isHidden = false
        textView.becomeFirstResponder()
        updateChrome()
        setNeedsDisplay()
    }

    // MARK: - Delete

    @objc private func deleteSelected() {
        finishTextEditing(commit: true)
        guard let id = selectedItemID,
              let index = items.firstIndex(where: { $0.id == id }) else { return }
        let oldItems = items
        let label = items[index].kindLabel
        items.remove(at: index)
        selectedItemID = nil
        notifyItemsChanged()
        registerUndo(restoring: oldItems, actionName: "删除\(label)")
        updateChrome()
        setNeedsDisplay()
    }

    // MARK: - Undo (one stack with PencilKit)

    private func registerUndo(
        restoring restored: [SketchOverlayItem],
        actionName: String
    ) {
        guard let manager = undoManagerProvider() else { return }
        manager.registerUndo(withTarget: self) { target in
            target.applyUndo(restored)
        }
        manager.setActionName(actionName)
    }

    private func applyUndo(_ restored: [SketchOverlayItem]) {
        let previous = items
        items = restored
        if let selectedItemID, !items.contains(where: { $0.id == selectedItemID }) {
            self.selectedItemID = nil
        }
        updateChrome()
        setNeedsDisplay()
        notifyItemsChanged()
        undoManagerProvider()?.registerUndo(withTarget: self) { target in
            target.applyUndo(previous)
        }
    }

    private func notifyItemsChanged() {
        onItemsChanged?(items)
    }

    // MARK: - Drawing

    override func draw(_ rect: CGRect) {
        guard let context = UIGraphicsGetCurrentContext() else { return }
        SketchOverlayRenderer.draw(items)
        if let draftItem {
            SketchOverlayRenderer.draw(draftItem)
        }
        guard let selected = selectedItem, !isEditingText else { return }

        let scale = 1 / activeZoom
        let accent = UIColor(Theme.accent).resolvedColor(with: traitCollection)
        context.saveGState()
        context.setStrokeColor(accent.cgColor)
        context.setLineWidth(1.5 * scale)
        context.setLineDash(phase: 0, lengths: [5 * scale, 3 * scale])
        context.stroke(selected.frame.insetBy(dx: -2 * scale, dy: -2 * scale))
        context.setLineDash(phase: 0, lengths: [])

        let handle = 8 * scale
        for corner in SketchOverlayItem.Corner.allCases {
            let point = selected.cornerPoint(for: corner)
            let rect = CGRect(
                x: point.x - handle / 2,
                y: point.y - handle / 2,
                width: handle,
                height: handle
            )
            context.setFillColor(SketchPaper.surface.cgColor)
            context.fill(rect)
            context.setStrokeColor(accent.cgColor)
            context.setLineWidth(1.5 * scale)
            context.stroke(rect)
        }
        context.restoreGState()
    }

    // MARK: - Chrome layout

    private func updateChrome() {
        guard let selected = selectedItem else {
            deleteButton.isHidden = true
            selectionElement.isHidden = true
            return
        }
        selectionElement.isHidden = isEditingText
        selectionElement.frame = selected.frame
        selectionElement.accessibilityLabel = "已选中\(selected.kindLabel)"
        selectionElement.accessibilityValue = selected.text
        selectionElement.accessibilityHint = selected.kind == .text
            ? "拖动移动；拖角缩放；再点一次编辑"
            : "拖动移动；拖角缩放；点删除按钮移除"

        deleteButton.isHidden = isEditingText
        let scale = 1 / activeZoom
        deleteButton.bounds = CGRect(x: 0, y: 0, width: 44, height: 44)
        deleteButton.transform = CGAffineTransform(scaleX: scale, y: scale)
        let half = 22 * scale
        let margin = 4 * scale
        var center = CGPoint(
            x: selected.frame.maxX + half + margin,
            y: selected.frame.minY - half - margin
        )
        center.x = min(
            max(center.x, half + margin),
            SketchPage.paperSide - half - margin
        )
        center.y = min(
            max(center.y, half + margin),
            SketchPage.paperSide - half - margin
        )
        deleteButton.center = center
        deleteButton.accessibilityLabel = "删除\(selected.kindLabel)"
    }
}

extension SketchOverlayEditorView: UITextViewDelegate {
    func textViewDidEndEditing(_ textView: UITextView) {
        finishTextEditing(commit: true)
    }
}
