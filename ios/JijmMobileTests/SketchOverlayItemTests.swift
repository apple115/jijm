import CoreGraphics
import PencilKit
import XCTest
@testable import JijmMobile

final class SketchOverlayItemTests: XCTestCase {
    func testInitNormalizesAReversedDrag() {
        let item = SketchOverlayItem(
            kind: .rectangle,
            frame: CGRect(x: 260, y: 240, width: -160, height: -120)
        )

        XCTAssertEqual(item.frame.origin, CGPoint(x: 100, y: 120))
        XCTAssertEqual(item.frame.size, CGSize(width: 160, height: 120))
    }

    func testHitTestFindsShapesAndTextInsideTheirFrame() {
        let rectangle = SketchOverlayItem(
            kind: .rectangle,
            frame: CGRect(x: 100, y: 100, width: 200, height: 120)
        )
        XCTAssertTrue(rectangle.hitTest(CGPoint(x: 200, y: 160)))
        XCTAssertTrue(
            rectangle.hitTest(CGPoint(x: 100, y: 100)),
            "the hollow stroke is selectable along its edge"
        )
        XCTAssertFalse(rectangle.hitTest(CGPoint(x: 500, y: 500)))

        let text = SketchOverlayItem(
            kind: .text,
            frame: CGRect(x: 100, y: 300, width: 240, height: 44),
            text: "hello"
        )
        XCTAssertTrue(text.hitTest(CGPoint(x: 150, y: 320)))
        XCTAssertFalse(text.hitTest(CGPoint(x: 150, y: 380)))
    }

    func testArrowHitTestFollowsTheShaftNotTheWholeFrame() {
        let arrow = SketchOverlayItem(
            kind: .arrow,
            frame: CGRect(x: 100, y: 100, width: 200, height: 200)
        )

        XCTAssertTrue(arrow.hitTest(CGPoint(x: 150, y: 150), tolerance: 8))
        XCTAssertFalse(
            arrow.hitTest(CGPoint(x: 280, y: 120), tolerance: 8),
            "an empty corner of the arrow's bounds is not the arrow"
        )
    }

    func testArrowPointsFollowTheirUnitCoordinates() {
        let arrow = SketchOverlayItem(
            kind: .arrow,
            frame: CGRect(x: 100, y: 100, width: 200, height: 100),
            arrowStart: CGPoint(x: 1, y: 0),
            arrowEnd: CGPoint(x: 0, y: 1)
        )

        let points = arrow.arrowPoints
        XCTAssertEqual(points.start, CGPoint(x: 300, y: 100))
        XCTAssertEqual(points.end, CGPoint(x: 100, y: 200))
    }

    func testMoveOffsetsTheFrameAndKeepsArrowEndpointsAttached() {
        let arrow = SketchOverlayItem(
            kind: .arrow,
            frame: CGRect(x: 100, y: 100, width: 200, height: 100),
            arrowStart: CGPoint(x: 0, y: 1),
            arrowEnd: CGPoint(x: 1, y: 0)
        )

        let moved = arrow.moved(by: CGSize(width: 20, height: -10))

        XCTAssertEqual(moved.frame, CGRect(x: 120, y: 90, width: 200, height: 100))
        XCTAssertEqual(moved.arrowPoints.start, CGPoint(x: 120, y: 190))
        XCTAssertEqual(moved.arrowPoints.end, CGPoint(x: 320, y: 90))
    }

    func testResizeKeepsTheMinimumSide() {
        let item = SketchOverlayItem(
            kind: .ellipse,
            frame: CGRect(x: 100, y: 100, width: 200, height: 160)
        )

        let resized = item.resized(to: CGRect(x: 100, y: 100, width: 2, height: 500))

        XCTAssertGreaterThanOrEqual(resized.frame.width, SketchOverlayItem.minSide)
        XCTAssertGreaterThanOrEqual(resized.frame.height, SketchOverlayItem.minSide)
        XCTAssertEqual(resized.frame.origin, CGPoint(x: 100, y: 100))
    }

    func testCornerHandleHitTarget() {
        let item = SketchOverlayItem(
            kind: .rectangle,
            frame: CGRect(x: 100, y: 100, width: 200, height: 120)
        )

        XCTAssertEqual(
            item.handleHit(CGPoint(x: 300, y: 100), tolerance: 22),
            .topTrailing
        )
        XCTAssertEqual(
            item.handleHit(CGPoint(x: 100, y: 220), tolerance: 22),
            .bottomLeading
        )
        XCTAssertNil(item.handleHit(CGPoint(x: 200, y: 160), tolerance: 22))
    }

    func testCodableRoundTripKeepsEverything() throws {
        let item = SketchOverlayItem(
            kind: .arrow,
            frame: CGRect(x: 20, y: 30, width: 240, height: 180),
            text: "",
            arrowStart: CGPoint(x: 0.2, y: 0.9),
            arrowEnd: CGPoint(x: 0.8, y: 0.1)
        )

        let data = try JSONEncoder().encode([item])
        let decoded = try JSONDecoder().decode([SketchOverlayItem].self, from: data)

        XCTAssertEqual(decoded, [item])
    }

    func testCodableDefaultsMissingArrowFields() throws {
        let data = Data(
            #"[{"id":"a","kind":"rectangle","frame":[[10,20],[100,60]]}]"#.utf8
        )
        let decoded = try JSONDecoder().decode([SketchOverlayItem].self, from: data)

        XCTAssertEqual(decoded.first?.text, "")
        XCTAssertEqual(decoded.first?.arrowStart, CGPoint(x: 0, y: 0))
        XCTAssertEqual(decoded.first?.arrowEnd, CGPoint(x: 1, y: 1))
    }

    func testLegacyPageJSONKeepsAnEmptyOverlayList() throws {
        // A Task 2 page: `overlayItems` existed as an untyped placeholder.
        let legacy = Data(
            """
            {
              "version": 1,
              "id": "legacy-page",
              "name": "草图 1",
              "createdMS": 0,
              "updatedMS": 0,
              "paperSide": 720,
              "lastZoom": 1,
              "overlayItems": []
            }
            """.utf8
        )
        let meta = try JSONDecoder().decode(SketchPageMeta.self, from: legacy)

        XCTAssertEqual(meta.id, "legacy-page")
        XCTAssertEqual(meta.overlayItems, [])
        XCTAssertEqual(meta.version, 1)
    }

    func testUnreadableOverlayListFallsBackToAnEmptyPage() throws {
        let damaged = Data(
            """
            {
              "id": "damaged-page",
              "name": "草图 2",
              "overlayItems": ["not an overlay item"]
            }
            """.utf8
        )
        let meta = try JSONDecoder().decode(SketchPageMeta.self, from: damaged)

        XCTAssertEqual(meta.overlayItems, [])
    }

    @MainActor
    func testOverlayItemsSurviveStoreRelaunch() async throws {
        let root = FileManager.default.temporaryDirectory
            .appendingPathComponent("SketchOverlayTests-\(UUID().uuidString)", isDirectory: true)
        defer { try? FileManager.default.removeItem(at: root) }

        let store = SketchStore(root: root)
        await store.load()
        let created = await store.createPage()
        let page = try XCTUnwrap(created)

        let overlays = [
            SketchOverlayItem(
                kind: .rectangle,
                frame: CGRect(x: 40, y: 60, width: 220, height: 120)
            ),
            SketchOverlayItem(
                kind: .text,
                frame: CGRect(x: 40, y: 240, width: 300, height: 44),
                text: "列表不要卡片"
            ),
            SketchOverlayItem(
                kind: .arrow,
                frame: CGRect(x: 300, y: 400, width: 200, height: 120),
                arrowStart: CGPoint(x: 0.1, y: 0.2),
                arrowEnd: CGPoint(x: 0.9, y: 0.8)
            )
        ]
        store.updateOverlays(overlays, for: page.id)
        await store.flush()
        XCTAssertEqual(store.saveState, .saved)

        let reopened = SketchStore(root: root)
        await reopened.load()
        let loaded = try XCTUnwrap(reopened.currentPage)

        XCTAssertEqual(loaded.id, page.id)
        XCTAssertEqual(loaded.overlayItems, overlays)
    }
}
