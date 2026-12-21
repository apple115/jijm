import CoreGraphics
import XCTest
@testable import JijmMobile

final class ScreenCastRegionTests: XCTestCase {
    private let stage = CGSize(width: 345, height: 575)
    private let aspect: CGFloat = 0.6

    func testRegionMapZoomAndVerticalDragUpdateViewport() {
        var camera = ScreenCastCamera()
        let full = camera.visibleRegion(aspect: aspect, in: stage)
        XCTAssertEqual(full, .full)

        camera.zoomTo(2, aspect: aspect, in: stage)
        let zoomed = camera.visibleRegion(aspect: aspect, in: stage)
        XCTAssertEqual(camera.zoom, 2)
        XCTAssertLessThan(zoomed.width, 0.6)
        XCTAssertLessThan(zoomed.height, 0.6)
        XCTAssertGreaterThan(zoomed.y, 0)
        XCTAssertGreaterThan(zoomed.height, 0.3)

        camera.moveCenter(to: CGPoint(x: 0.5, y: 0.05), aspect: aspect, in: stage)
        let top = camera.visibleRegion(aspect: aspect, in: stage)
        XCTAssertLessThan(top.y, zoomed.y)
        XCTAssertGreaterThanOrEqual(top.y, 0)
        XCTAssertEqual(top.width, zoomed.width, accuracy: 0.01)

        camera.moveCenter(to: CGPoint(x: 0.5, y: 0.95), aspect: aspect, in: stage)
        let bottom = camera.visibleRegion(aspect: aspect, in: stage)
        XCTAssertGreaterThan(bottom.y, top.y)
        XCTAssertLessThanOrEqual(bottom.y + bottom.height, 1.0001)

        let viewport = camera.viewport(aspect: aspect, in: stage, displayScale: 3)
        XCTAssertTrue(viewport.region.width > 0 && viewport.region.width <= 1)
        XCTAssertGreaterThanOrEqual(viewport.pixelsWide, 16)
        XCTAssertGreaterThanOrEqual(viewport.pixelsHigh, 16)

        camera.zoomTo(1, aspect: aspect, in: stage)
        XCTAssertEqual(camera.zoom, 1)
        XCTAssertEqual(camera.visibleRegion(aspect: aspect, in: stage), .full)
    }

    func testLandscapeAspectKeepsVisibleRegionInsideImage() {
        let landscape = CGSize(width: 700, height: 320)
        var camera = ScreenCastCamera()
        camera.zoomTo(3, aspect: 1.6, in: landscape)
        camera.moveCenter(to: CGPoint(x: -1, y: 2), aspect: 1.6, in: landscape)
        let region = camera.visibleRegion(aspect: 1.6, in: landscape)
        XCTAssertGreaterThanOrEqual(region.x, 0)
        XCTAssertGreaterThanOrEqual(region.y, 0)
        XCTAssertLessThanOrEqual(region.x + region.width, 1.0001)
        XCTAssertLessThanOrEqual(region.y + region.height, 1.0001)
    }
}
