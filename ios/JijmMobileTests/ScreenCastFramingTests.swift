import CoreGraphics
import XCTest
@testable import JijmMobile

final class ScreenCastFramingTests: XCTestCase {
    func testSmallConsecutivePinchUpdatesAccumulate() {
        var camera = ScreenCastCamera()
        let viewport = CGSize(width: 400, height: 700)
        let center = CGPoint(x: 200, y: 350)
        for _ in 0..<5 {
            camera.pinch(scale: 1.02, from: center, to: center, aspect: 2, in: viewport)
        }
        XCTAssertGreaterThan(camera.zoom, 1.1)
    }

    func testPinchKeepsOffCenterSourcePointUnderFingers() {
        var camera = ScreenCastCamera()
        let viewport = CGSize(width: 400, height: 700)
        let anchor = CGPoint(x: 280, y: 360)
        camera.pinch(scale: 2, from: anchor, to: CGPoint(x: 260, y: 360), aspect: 2, in: viewport)
        let image = camera.image(aspect: 2, in: viewport)
        XCTAssertEqual(image.minX + image.width * 0.7, 260, accuracy: 0.01)
        XCTAssertEqual(image.width, 800, accuracy: 0.01)
    }

    func testRequestedRegionIncludesVisiblePixelsAndReturnsToFullSource() {
        var camera = ScreenCastCamera()
        let viewport = CGSize(width: 400, height: 700)
        camera.pinch(scale: 2, from: CGPoint(x: 200, y: 350), to: CGPoint(x: 200, y: 350), aspect: 2, in: viewport)
        let cropped = camera.viewport(aspect: 2, in: viewport, displayScale: 2)
        XCTAssertLessThan(cropped.region.width, 1)
        XCTAssertLessThanOrEqual(cropped.region.x, 0.25)
        XCTAssertGreaterThanOrEqual(cropped.region.x + cropped.region.width, 0.75)
        XCTAssertEqual(cropped.region.height, 1)
        camera.reset()
        XCTAssertEqual(camera.viewport(aspect: 2, in: viewport, displayScale: 2).region, .full)
    }

    func testZoomCanReachDetailedViewWithoutExceedingHostContract() {
        var camera = ScreenCastCamera()
        let viewport = CGSize(width: 400, height: 700)
        let center = CGPoint(x: 200, y: 350)
        camera.pinch(scale: 20, from: center, to: center, aspect: 2, in: viewport)

        XCTAssertEqual(camera.zoom, ScreenCastCamera.maximumZoom)
        XCTAssertTrue(camera.viewport(aspect: 2, in: viewport, displayScale: 2).region.isValidForHost)
    }
}

private extension ScreenCastRegion {
    var isValidForHost: Bool {
        x >= 0 && y >= 0 && width >= 0.15 && height >= 0.15 &&
            x + width <= 1 && y + height <= 1
    }
}
