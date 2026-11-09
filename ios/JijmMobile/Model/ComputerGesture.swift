import CoreGraphics
import Foundation

/// Maps between the mirror canvas's local points and the image's normalized
/// 0..1 coordinates through the same transform the view renders: an
/// aspect-fit rect, then `scaleEffect(zoom)`, then `offset`.
///
/// The gesture model owns one of these so the mapping is unit-testable
/// without a SwiftUI view.
struct ComputerCanvasMapping: Equatable {
    var canvasSize: CGSize = .zero
    var imageSize: CGSize = .zero
    var zoom: CGFloat = 1
    var offset: CGSize = .zero

    static let minZoom: CGFloat = 1
    static let maxZoom: CGFloat = 4
    /// The auto-fill zoom never exceeds this, so a small phone canvas does not
    /// magnify a wide window into an unreadable crop.
    static let autoFillMaxZoom: CGFloat = 2

    /// The letterboxed image rect at zoom 1, in canvas coordinates.
    var aspectRect: CGRect {
        guard canvasSize.width > 0, canvasSize.height > 0,
              imageSize.width > 0, imageSize.height > 0 else {
            return .zero
        }
        let scale = min(
            canvasSize.width / imageSize.width,
            canvasSize.height / imageSize.height
        )
        let size = CGSize(
            width: imageSize.width * scale,
            height: imageSize.height * scale
        )
        return CGRect(
            x: (canvasSize.width - size.width) / 2,
            y: (canvasSize.height - size.height) / 2,
            width: size.width,
            height: size.height
        )
    }

    /// Undoes offset, zoom and letterboxing. Returns nil for a point in the
    /// background or in blank area revealed by panning.
    func normalizedPoint(for viewPoint: CGPoint) -> CGPoint? {
        let rect = aspectRect
        guard rect.width > 0, rect.height > 0,
              zoom > 0 else {
            return nil
        }
        let center = CGPoint(
            x: canvasSize.width / 2,
            y: canvasSize.height / 2
        )
        let unscaled = CGPoint(
            x: center.x + (viewPoint.x - offset.width - center.x) / zoom,
            y: center.y + (viewPoint.y - offset.height - center.y) / zoom
        )
        // `CGRect.contains` excludes the max edges, and a finger can land
        // exactly on the picture's border. Allow half a point, then clamp.
        let tolerance: CGFloat = 0.5
        guard unscaled.x >= rect.minX - tolerance,
              unscaled.x <= rect.maxX + tolerance,
              unscaled.y >= rect.minY - tolerance,
              unscaled.y <= rect.maxY + tolerance else {
            return nil
        }
        let u = (unscaled.x - rect.minX) / rect.width
        let v = (unscaled.y - rect.minY) / rect.height
        return CGPoint(
            x: min(max(u, 0), 1),
            y: min(max(v, 0), 1)
        )
    }

    /// A landscape window on a portrait canvas otherwise letterboxes into a
    /// short strip with wide black bars. This is the zoom that covers the
    /// canvas height instead, capped so the picture stays legible.
    var fillHeightZoom: CGFloat {
        guard canvasSize.width > 0, canvasSize.height > 0,
              imageSize.width > imageSize.height,
              canvasSize.height > canvasSize.width,
              aspectRect.height > 0 else {
            return Self.minZoom
        }
        let cover = canvasSize.height / aspectRect.height
        return min(max(cover, Self.minZoom), Self.autoFillMaxZoom)
    }

    /// How far the scaled image may be panned before a blank edge appears.
    var maxOffset: CGSize {
        guard aspectRect.width > 0 else { return .zero }
        let overX = max(0, (aspectRect.width * zoom - canvasSize.width) / 2)
        let overY = max(0, (aspectRect.height * zoom - canvasSize.height) / 2)
        return CGSize(width: overX, height: overY)
    }

    func clampedOffset(_ value: CGSize) -> CGSize {
        let limit = maxOffset
        return CGSize(
            width: min(max(value.width, -limit.width), limit.width),
            height: min(max(value.height, -limit.height), limit.height)
        )
    }

    /// A drag's view-space delta as a normalized image delta. The divisor
    /// includes zoom so a zoomed canvas still tracks the finger.
    func normalizedScroll(from translation: CGSize) -> (dx: Double, dy: Double) {
        let width = max(aspectRect.width * zoom, 1)
        let height = max(aspectRect.height * zoom, 1)
        return (
            Double(translation.width / width),
            Double(translation.height / height)
        )
    }
}

/// Turns the mirror canvas's raw touches into computer actions. SwiftUI views
/// feed timestamps and points in; timers (long press, 220 ms single-click
/// expiry) call `fireLongPress` and `expirePendingClick`. Keeping all rules
/// here makes every gesture decision unit-testable.
struct ComputerGestureModel: Equatable {
    enum Action: Equatable {
        case click(x: Double, y: Double, clicks: Int)
        case rightClick(x: Double, y: Double)
        case scroll(x: Double, y: Double, dx: Double, dy: Double)
    }

    static let singleClickDelay: TimeInterval = 0.22
    static let longPressDelay: TimeInterval = 0.55
    static let moveTolerance: CGFloat = 8
    static let doubleClickTolerance: CGFloat = 24
    static let scrollInterval: TimeInterval = 0.04

    var mapping = ComputerCanvasMapping()

    /// True until the user pinches: the canvas auto-fills the portrait screen
    /// with a landscape window, and re-arms on every new image size.
    private(set) var autoZoom = true

    private(set) var isDragging = false
    private(set) var hasPendingClick = false
    private(set) var isTwoFingerScrolling = false

    private var dragStart: CGPoint?
    private var dragStartTime: TimeInterval = 0
    private var lastTranslation: CGSize = .zero
    private var moved = false
    private var longPressFired = false
    private var pendingClickPoint: CGPoint?
    private var pendingClickTime: TimeInterval = 0

    private var pendingScroll = CGSize.zero
    private var lastScrollTime: TimeInterval = -.infinity

    private var pinchStartZoom: CGFloat = 1
    private var pinchStartOffset: CGSize = .zero
    private var pinchStartAnchor: CGPoint = .zero
    private var isPinching = false

    private var twoFingerPosition: CGPoint = .zero
    private var twoFingerLastTranslation: CGSize = .zero
    private var twoFingerPending = CGSize.zero
    private var twoFingerLastTime: TimeInterval = -.infinity

    init() {}

    init(mapping: ComputerCanvasMapping) {
        self.mapping = mapping
    }

    // MARK: Geometry

    mutating func updateCanvas(size: CGSize) {
        guard mapping.canvasSize != size else { return }
        mapping.canvasSize = size
        applyAutoZoom()
        mapping.offset = mapping.clampedOffset(mapping.offset)
    }

    /// A new window or a frame-size change resets the local view transform and
    /// re-arms auto-fill; the same window's frames keep the user's zoom.
    mutating func updateImageSize(_ size: CGSize) {
        guard size.width > 0, size.height > 0,
              mapping.imageSize != size else {
            return
        }
        mapping.imageSize = size
        autoZoom = true
        mapping.zoom = 1
        mapping.offset = .zero
        applyAutoZoom()
    }

    /// Applies the cover zoom once both sizes are known. A no-op for a
    /// landscape canvas or a portrait window, where aspect-fit already fills
    /// the useful space.
    private mutating func applyAutoZoom() {
        guard autoZoom,
              mapping.canvasSize.width > 0, mapping.canvasSize.height > 0,
              mapping.imageSize.width > 0, mapping.imageSize.height > 0 else {
            return
        }
        mapping.zoom = mapping.fillHeightZoom
        mapping.offset = mapping.clampedOffset(.zero)
    }

    // MARK: Single-finger drag

    mutating func dragChanged(
        at point: CGPoint,
        translation: CGSize,
        time: TimeInterval
    ) -> [Action] {
        if !isDragging {
            beginDrag(at: point, time: time)
        }
        if isTwoFingerScrolling {
            // Keep the single-finger delta baseline current so the moment the
            // second finger lifts the canvas does not jump.
            lastTranslation = translation
            return []
        }
        guard isDragging else { return [] }
        // Once the long press fired (right click), moving the same finger must
        // not also scroll.
        guard !longPressFired else { return [] }

        let distance = hypot(translation.width, translation.height)
        if !moved, distance > Self.moveTolerance {
            moved = true
        }
        guard moved else { return [] }

        let delta = CGSize(
            width: translation.width - lastTranslation.width,
            height: translation.height - lastTranslation.height
        )
        lastTranslation = translation

        if mapping.zoom > 1 {
            // Zoomed in: one finger pans the local view, never the desktop.
            mapping.offset = mapping.clampedOffset(CGSize(
                width: mapping.offset.width + delta.width,
                height: mapping.offset.height + delta.height
            ))
            return []
        }

        pendingScroll.width += delta.width
        pendingScroll.height += delta.height
        guard time - lastScrollTime >= Self.scrollInterval else { return [] }
        return emitPendingScroll(time: time)
    }

    mutating func dragEnded(
        at point: CGPoint,
        translation: CGSize,
        time: TimeInterval
    ) -> [Action] {
        let wasDragging = isDragging
        let wasMoved = moved
        let fired = longPressFired
        let start = dragStart
        defer { resetDrag() }

        guard wasDragging else { return [] }
        if isTwoFingerScrolling { return [] }

        if wasMoved {
            if mapping.zoom == 1, pendingScroll != .zero {
                return emitPendingScroll(time: time)
            }
            return []
        }
        guard !fired else { return [] }
        guard start != nil else { return [] }
        guard let normalized = mapping.normalizedPoint(for: point) else { return [] }

        let click = (x: Double(normalized.x), y: Double(normalized.y))
        if let pending = pendingClickPoint {
            if time - pendingClickTime >= 0,
               time - pendingClickTime <= Self.singleClickDelay,
               hypot(point.x - pending.x, point.y - pending.y) <= Self.doubleClickTolerance {
                pendingClickPoint = nil
                hasPendingClick = false
                return [.click(x: click.x, y: click.y, clicks: 2)]
            }
            // A different tap: the older candidate is already decided. Send it
            // now (its expiry timer will find nothing) and arm the new one.
            pendingClickPoint = nil
            hasPendingClick = false
            let older = mapping.normalizedPoint(for: pending).map {
                Action.click(x: Double($0.x), y: Double($0.y), clicks: 1)
            }
            pendingClickPoint = point
            pendingClickTime = time
            hasPendingClick = true
            return older.map { [$0] } ?? []
        }

        pendingClickPoint = point
        pendingClickTime = time
        hasPendingClick = true
        return []
    }

    /// Called by the view 0.55 s after a press begins. Fires only while the
    /// finger is still down and has not moved.
    mutating func fireLongPress(at time: TimeInterval) -> [Action] {
        guard isDragging, !isTwoFingerScrolling, !moved, !longPressFired,
              let start = dragStart,
              time - dragStartTime >= Self.longPressDelay else {
            return []
        }
        longPressFired = true
        guard let normalized = mapping.normalizedPoint(for: start) else { return [] }
        return [.rightClick(x: Double(normalized.x), y: Double(normalized.y))]
    }

    /// Called by the view 220 ms after a completed single tap. A completed
    /// second tap already cleared the candidate.
    mutating func expirePendingClick(at time: TimeInterval) -> [Action] {
        guard hasPendingClick, let point = pendingClickPoint else { return [] }
        guard time - pendingClickTime >= Self.singleClickDelay else { return [] }
        pendingClickPoint = nil
        hasPendingClick = false
        guard let normalized = mapping.normalizedPoint(for: point) else { return [] }
        return [.click(x: Double(normalized.x), y: Double(normalized.y), clicks: 1)]
    }

    // MARK: Pinch

    mutating func beginPinch(anchor: CGPoint) {
        guard !isPinching else { return }
        autoZoom = false
        isPinching = true
        pinchStartZoom = mapping.zoom
        pinchStartOffset = mapping.offset
        pinchStartAnchor = anchor
    }

    /// `magnification` is cumulative since the gesture began, so every update
    /// re-derives from the captured start instead of compounding deltas.
    mutating func updatePinch(magnification: CGFloat) {
        guard isPinching else { return }
        let zoom = min(
            max(pinchStartZoom * magnification, ComputerCanvasMapping.minZoom),
            ComputerCanvasMapping.maxZoom
        )
        if zoom <= ComputerCanvasMapping.minZoom {
            mapping.zoom = ComputerCanvasMapping.minZoom
            mapping.offset = .zero
            return
        }

        let center = CGPoint(
            x: mapping.canvasSize.width / 2,
            y: mapping.canvasSize.height / 2
        )
        // The image point under the gesture's anchor at pinch start.
        let world = CGPoint(
            x: center.x + (pinchStartAnchor.x - pinchStartOffset.width - center.x) / pinchStartZoom,
            y: center.y + (pinchStartAnchor.y - pinchStartOffset.height - center.y) / pinchStartZoom
        )
        let offset = CGSize(
            width: pinchStartAnchor.x - center.x - (world.x - center.x) * zoom,
            height: pinchStartAnchor.y - center.y - (world.y - center.y) * zoom
        )
        mapping.zoom = zoom
        mapping.offset = mapping.clampedOffset(offset)
    }

    mutating func endPinch() {
        isPinching = false
        if mapping.zoom <= ComputerCanvasMapping.minZoom {
            mapping.zoom = ComputerCanvasMapping.minZoom
            mapping.offset = .zero
        }
    }

    // MARK: Two-finger drag

    mutating func beginTwoFinger(at center: CGPoint, time: TimeInterval) {
        isTwoFingerScrolling = true
        twoFingerPosition = center
        twoFingerLastTranslation = .zero
        twoFingerPending = .zero
        twoFingerLastTime = time - Self.scrollInterval
        // The single-finger recognizer may also be running; its moves are
        // ignored until it ends, and dragChanged keeps its delta baseline
        // fresh so there is no jump afterwards.
    }

    mutating func updateTwoFinger(
        translation: CGSize,
        time: TimeInterval
    ) -> [Action] {
        guard isTwoFingerScrolling else { return [] }
        let delta = CGSize(
            width: translation.width - twoFingerLastTranslation.width,
            height: translation.height - twoFingerLastTranslation.height
        )
        twoFingerLastTranslation = translation
        twoFingerPending.width += delta.width
        twoFingerPending.height += delta.height
        guard time - twoFingerLastTime >= Self.scrollInterval else { return [] }
        twoFingerLastTime = time
        return emitTwoFingerScroll()
    }

    mutating func endTwoFinger(time: TimeInterval) -> [Action] {
        guard isTwoFingerScrolling else { return [] }
        defer {
            isTwoFingerScrolling = false
            twoFingerLastTranslation = .zero
            twoFingerPending = .zero
        }
        guard twoFingerPending != .zero else { return [] }
        twoFingerLastTime = time
        return emitTwoFingerScroll()
    }

    // MARK: Helpers

    private mutating func beginDrag(at point: CGPoint, time: TimeInterval) {
        isDragging = true
        dragStart = point
        dragStartTime = time
        lastTranslation = .zero
        moved = false
        longPressFired = false
        pendingScroll = .zero
        lastScrollTime = -.infinity
    }

    private mutating func resetDrag() {
        isDragging = false
        dragStart = nil
        lastTranslation = .zero
        moved = false
        longPressFired = false
        pendingScroll = .zero
    }

    private mutating func emitPendingScroll(time: TimeInterval) -> [Action] {
        let delta = pendingScroll
        pendingScroll = .zero
        lastScrollTime = time
        return scrollActions(at: dragStart, delta: delta)
    }

    private mutating func emitTwoFingerScroll() -> [Action] {
        let delta = twoFingerPending
        twoFingerPending = .zero
        return scrollActions(at: twoFingerPosition, delta: delta)
    }

    private func scrollActions(at position: CGPoint?, delta: CGSize) -> [Action] {
        guard let position,
              let normalized = mapping.normalizedPoint(for: position) else {
            return []
        }
        let scroll = mapping.normalizedScroll(from: delta)
        guard abs(scroll.dx) > 0.0001 || abs(scroll.dy) > 0.0001 else {
            return []
        }
        return [.scroll(
            x: Double(normalized.x),
            y: Double(normalized.y),
            dx: scroll.dx,
            dy: scroll.dy
        )]
    }
}
