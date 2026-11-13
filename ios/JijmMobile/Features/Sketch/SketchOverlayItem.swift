import CoreGraphics
import Foundation
import UIKit

/// One vector item on the sketch page: a rectangle, ellipse, arrow or a text
/// box (spec 6.2). Coordinates are page points (0…720), so items scale with the
/// paper and with the ink.
struct SketchOverlayItem: Identifiable, Codable, Equatable, Sendable {
    enum Kind: String, Codable, CaseIterable, Sendable {
        case rectangle
        case ellipse
        case arrow
        case text
    }

    enum Corner: CaseIterable, Sendable {
        case topLeading
        case topTrailing
        case bottomLeading
        case bottomTrailing

        var unitPoint: CGPoint {
            switch self {
            case .topLeading: return CGPoint(x: 0, y: 0)
            case .topTrailing: return CGPoint(x: 1, y: 0)
            case .bottomLeading: return CGPoint(x: 0, y: 1)
            case .bottomTrailing: return CGPoint(x: 1, y: 1)
            }
        }

        var opposite: Corner {
            switch self {
            case .topLeading: return .bottomTrailing
            case .topTrailing: return .bottomLeading
            case .bottomLeading: return .topTrailing
            case .bottomTrailing: return .topLeading
            }
        }
    }

    /// The smallest frame a resize may produce, in page points (spec 6.2).
    static let minSide: CGFloat = 24
    /// Hollow shapes are stroked at 2 page points (spec 6.2).
    static let strokeWidth: CGFloat = 2
    /// Text is 16 page points, left aligned (spec 6.2).
    static let fontSize: CGFloat = 16
    /// How far outside a frame a tap still selects its item.
    static let hitTolerance: CGFloat = 12
    /// A drag shorter than this is a tap, not a new shape.
    static let minimumDrag: CGFloat = 6

    var id: String
    var kind: Kind
    var frame: CGRect
    var text: String
    /// Arrow endpoints as unit coordinates inside `frame`; unused otherwise.
    var arrowStart: CGPoint
    var arrowEnd: CGPoint

    init(
        id: String = UUID().uuidString.lowercased(),
        kind: Kind,
        frame: CGRect,
        text: String = "",
        arrowStart: CGPoint = CGPoint(x: 0, y: 0),
        arrowEnd: CGPoint = CGPoint(x: 1, y: 1)
    ) {
        self.id = id
        self.kind = kind
        self.frame = frame.standardized
        self.text = text
        self.arrowStart = arrowStart
        self.arrowEnd = arrowEnd
    }

    private enum CodingKeys: String, CodingKey {
        case id, kind, frame, text, arrowStart, arrowEnd
    }

    /// Tolerant by design: a page written by an older task (or a future one)
    /// keeps loading with the defaults for fields it does not know.
    init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        id = try container.decode(String.self, forKey: .id)
        kind = try container.decode(Kind.self, forKey: .kind)
        frame = try container.decode(CGRect.self, forKey: .frame).standardized
        text = try container.decodeIfPresent(String.self, forKey: .text) ?? ""
        arrowStart = try container.decodeIfPresent(CGPoint.self, forKey: .arrowStart)
            ?? CGPoint(x: 0, y: 0)
        arrowEnd = try container.decodeIfPresent(CGPoint.self, forKey: .arrowEnd)
            ?? CGPoint(x: 1, y: 1)
    }

    var kindLabel: String {
        switch kind {
        case .rectangle: return "矩形"
        case .ellipse: return "椭圆"
        case .arrow: return "箭头"
        case .text: return "文字"
        }
    }

    /// The item built by dragging `start` to `end` with a shape tool, or nil
    /// when the gesture was really a tap.
    static func dragged(
        kind: Kind,
        from start: CGPoint,
        to end: CGPoint,
        id: String = UUID().uuidString.lowercased()
    ) -> SketchOverlayItem? {
        guard max(abs(end.x - start.x), abs(end.y - start.y)) >= minimumDrag else {
            return nil
        }
        let frame = CGRect(
            x: min(start.x, end.x),
            y: min(start.y, end.y),
            width: abs(end.x - start.x),
            height: abs(end.y - start.y)
        )
        let item = SketchOverlayItem(id: id, kind: kind, frame: frame)
        return SketchOverlayItem(
            id: id,
            kind: kind,
            frame: frame,
            arrowStart: item.unitPoint(for: start),
            arrowEnd: item.unitPoint(for: end)
        )
    }

    // MARK: - Geometry

    func point(forUnit unit: CGPoint) -> CGPoint {
        CGPoint(
            x: frame.minX + unit.x * frame.width,
            y: frame.minY + unit.y * frame.height
        )
    }

    func unitPoint(for point: CGPoint) -> CGPoint {
        CGPoint(
            x: frame.width > 0 ? (point.x - frame.minX) / frame.width : 0,
            y: frame.height > 0 ? (point.y - frame.minY) / frame.height : 0
        )
    }

    func cornerPoint(for corner: Corner) -> CGPoint {
        point(forUnit: corner.unitPoint)
    }

    var arrowPoints: (start: CGPoint, end: CGPoint) {
        (point(forUnit: arrowStart), point(forUnit: arrowEnd))
    }

    /// Shapes and text select anywhere inside their frame (a hollow rectangle
    /// is easy to miss otherwise); an arrow selects along its shaft so an empty
    /// corner of its bounds does not steal a tap.
    func hitTest(
        _ point: CGPoint,
        tolerance: CGFloat = SketchOverlayItem.hitTolerance
    ) -> Bool {
        switch kind {
        case .rectangle, .ellipse, .text:
            return frame.insetBy(dx: -tolerance, dy: -tolerance).contains(point)
        case .arrow:
            let (start, end) = arrowPoints
            return Self.distance(from: point, toSegment: start, end: end)
                <= max(tolerance, Self.strokeWidth)
        }
    }

    func handleHit(_ point: CGPoint, tolerance: CGFloat) -> Corner? {
        var closest: (corner: Corner, distance: CGFloat)?
        for corner in Corner.allCases {
            let target = cornerPoint(for: corner)
            let distance = max(
                abs(point.x - target.x),
                abs(point.y - target.y)
            )
            guard distance <= tolerance else { continue }
            if closest == nil || distance < closest!.distance {
                closest = (corner, distance)
            }
        }
        return closest?.corner
    }

    func moved(by offset: CGSize) -> SketchOverlayItem {
        var copy = self
        copy.frame = frame.offsetBy(dx: offset.width, dy: offset.height).standardized
        return copy
    }

    func resized(to newFrame: CGRect) -> SketchOverlayItem {
        var copy = self
        copy.frame = Self.constrained(newFrame)
        return copy
    }

    /// A drag-driven resize: the corner opposite the handle stays put and the
    /// frame never shrinks below `minSide` on either axis.
    static func resizeFrame(
        anchor: CGPoint,
        to point: CGPoint,
        minimum: CGFloat = SketchOverlayItem.minSide
    ) -> CGRect {
        var minX = min(anchor.x, point.x)
        var maxX = max(anchor.x, point.x)
        var minY = min(anchor.y, point.y)
        var maxY = max(anchor.y, point.y)
        if maxX - minX < minimum {
            if point.x < anchor.x {
                minX = anchor.x - minimum
            } else {
                maxX = anchor.x + minimum
            }
        }
        if maxY - minY < minimum {
            if point.y < anchor.y {
                minY = anchor.y - minimum
            } else {
                maxY = anchor.y + minimum
            }
        }
        return CGRect(x: minX, y: minY, width: maxX - minX, height: maxY - minY)
    }

    static func constrained(_ rect: CGRect) -> CGRect {
        let standardized = rect.standardized
        return CGRect(
            x: standardized.minX,
            y: standardized.minY,
            width: max(standardized.width, minSide),
            height: max(standardized.height, minSide)
        )
    }

    private static func distance(
        from point: CGPoint,
        toSegment start: CGPoint,
        end: CGPoint
    ) -> CGFloat {
        let dx = end.x - start.x
        let dy = end.y - start.y
        let lengthSquared = dx * dx + dy * dy
        guard lengthSquared > 0 else {
            return hypot(point.x - start.x, point.y - start.y)
        }
        let projection = (
            (point.x - start.x) * dx + (point.y - start.y) * dy
        ) / lengthSquared
        let t = min(max(projection, 0), 1)
        return hypot(
            point.x - (start.x + t * dx),
            point.y - (start.y + t * dy)
        )
    }
}

/// Draws overlay items into the current UIKit graphics context. The editor and
/// the exporter share it, so what is on paper is what leaves the app.
enum SketchOverlayRenderer {
    static let inkColor = UIColor(hex: 0x232326)

    static func draw(_ items: [SketchOverlayItem]) {
        for item in items {
            draw(item)
        }
    }

    static func draw(_ item: SketchOverlayItem) {
        switch item.kind {
        case .rectangle, .ellipse, .arrow:
            drawShape(item)
        case .text:
            drawText(item)
        }
    }

    static func attributes() -> [NSAttributedString.Key: Any] {
        let paragraph = NSMutableParagraphStyle()
        paragraph.alignment = .left
        paragraph.lineBreakMode = .byWordWrapping
        return [
            .font: UIFont.systemFont(ofSize: SketchOverlayItem.fontSize),
            .foregroundColor: inkColor,
            .paragraphStyle: paragraph,
        ]
    }

    private static func drawShape(_ item: SketchOverlayItem) {
        guard let context = UIGraphicsGetCurrentContext() else { return }
        context.saveGState()
        context.setStrokeColor(inkColor.cgColor)
        context.setLineWidth(SketchOverlayItem.strokeWidth)
        context.setLineCap(.round)
        context.setLineJoin(.round)
        switch item.kind {
        case .rectangle:
            context.stroke(item.frame)
        case .ellipse:
            context.strokeEllipse(in: item.frame)
        case .arrow:
            drawArrow(item, in: context)
        case .text:
            break
        }
        context.restoreGState()
    }

    private static func drawArrow(_ item: SketchOverlayItem, in context: CGContext) {
        let (start, end) = item.arrowPoints
        context.move(to: start)
        context.addLine(to: end)
        context.strokePath()

        let dx = end.x - start.x
        let dy = end.y - start.y
        let length = hypot(dx, dy)
        guard length > 0.5 else { return }
        let direction = atan2(dy, dx)
        let head = min(18, max(8, length * 0.28))
        let spread: CGFloat = .pi / 7
        for angle in [direction + .pi - spread, direction + .pi + spread] {
            context.move(to: end)
            context.addLine(to: CGPoint(
                x: end.x + cos(angle) * head,
                y: end.y + sin(angle) * head
            ))
        }
        context.strokePath()
    }

    private static func drawText(_ item: SketchOverlayItem) {
        guard !item.text.isEmpty else { return }
        item.text.draw(in: item.frame, withAttributes: attributes())
    }
}
