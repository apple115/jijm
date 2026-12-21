import CoreGraphics

struct ScreenCastCamera: Equatable {
    static let maximumZoom: CGFloat = 6

    private(set) var zoom: CGFloat = 1
    private var center = CGPoint(x: 0.5, y: 0.5)

    mutating func reset() { self = Self() }

    func image(aspect: CGFloat, in size: CGSize) -> CGRect {
        guard aspect > 0, size.width > 0, size.height > 0 else { return .zero }
        let width = min(size.width, size.height * aspect) * zoom
        let height = width / aspect
        return CGRect(
            x: origin(length: width, available: size.width, center: center.x),
            y: origin(length: height, available: size.height, center: center.y),
            width: width, height: height
        )
    }

    private func origin(length: CGFloat, available: CGFloat, center: CGFloat) -> CGFloat {
        if length <= available { return (available - length) / 2 }
        return min(0, max(available - length, available / 2 - center * length))
    }

    mutating func pinch(scale: CGFloat, from start: CGPoint, to end: CGPoint, aspect: CGFloat, in size: CGSize) {
        let before = image(aspect: aspect, in: size)
        guard !before.isEmpty else { return }
        let x = min(1, max(0, (start.x - before.minX) / before.width))
        let y = min(1, max(0, (start.y - before.minY) / before.height))
        zoom = min(Self.maximumZoom, max(1, zoom * scale))
        if zoom == 1 { reset(); return }
        let next = image(aspect: aspect, in: size)
        center = CGPoint(x: x + (size.width / 2 - end.x) / next.width,
                         y: y + (size.height / 2 - end.y) / next.height)
        clamp(aspect: aspect, in: size)
    }

    mutating func pan(_ delta: CGPoint, aspect: CGFloat, in size: CGSize) {
        let frame = image(aspect: aspect, in: size)
        guard zoom > 1, !frame.isEmpty else { return }
        center.x -= delta.x / frame.width
        center.y -= delta.y / frame.height
        clamp(aspect: aspect, in: size)
    }

    mutating func zoomTo(_ value: CGFloat, aspect: CGFloat, in size: CGSize) {
        guard aspect > 0, size.width > 0, size.height > 0 else { return }
        zoom = min(Self.maximumZoom, max(1, value))
        if zoom <= 1 {
            reset()
            return
        }
        clamp(aspect: aspect, in: size)
    }

    mutating func moveCenter(to point: CGPoint, aspect: CGFloat, in size: CGSize) {
        guard zoom > 1, aspect > 0, size.width > 0, size.height > 0 else { return }
        center = CGPoint(x: min(1, max(0, point.x)), y: min(1, max(0, point.y)))
        clamp(aspect: aspect, in: size)
    }

    func visibleRegion(aspect: CGFloat, in size: CGSize) -> ScreenCastRegion {
        let frame = image(aspect: aspect, in: size)
        let visible = frame.intersection(CGRect(origin: .zero, size: size))
        guard zoom > 1, !frame.isEmpty, !visible.isEmpty else { return .full }
        return ScreenCastRegion(
            x: (visible.minX - frame.minX) / frame.width,
            y: (visible.minY - frame.minY) / frame.height,
            width: visible.width / frame.width,
            height: visible.height / frame.height
        )
    }

    private mutating func clamp(aspect: CGFloat, in size: CGSize) {
        let frame = image(aspect: aspect, in: size)
        center = CGPoint(x: (size.width / 2 - frame.minX) / frame.width,
                         y: (size.height / 2 - frame.minY) / frame.height)
    }

    func viewport(aspect: CGFloat, in size: CGSize, displayScale: CGFloat) -> ScreenCastViewport {
        let frame = image(aspect: aspect, in: size)
        let visible = frame.intersection(CGRect(origin: .zero, size: size))
        guard !visible.isEmpty else {
            return ScreenCastViewport(region: .full, pixelsWide: 16, pixelsHigh: 16)
        }
        let x = (visible.minX - frame.minX) / frame.width
        let y = (visible.minY - frame.minY) / frame.height
        let w = visible.width / frame.width
        let h = visible.height / frame.height
        // Overscan and quantize to keep a small pan on the same stream.
        let left = max(0, floor((x - w * 0.12) * 16) / 16)
        let top = max(0, floor((y - h * 0.12) * 16) / 16)
        let right = min(1, ceil((x + w * 1.12) * 16) / 16)
        let bottom = min(1, ceil((y + h * 1.12) * 16) / 16)
        let region = ScreenCastRegion(x: left, y: top, width: right - left, height: bottom - top)
        func pixelBudget(_ points: CGFloat) -> Int {
            min(1920, max(16, Int(ceil(points * displayScale / 64)) * 64))
        }
        return ScreenCastViewport(region: region,
                                  pixelsWide: pixelBudget(frame.width * region.width),
                                  pixelsHigh: pixelBudget(frame.height * region.height))
    }
}
