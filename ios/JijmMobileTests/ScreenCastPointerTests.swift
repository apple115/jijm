import CoreGraphics
import XCTest
@testable import JijmMobile

final class ScreenCastPointerTests: XCTestCase {
    func testPointerTravelIsIsotropicAndZoomIndependent() {
        let trackpad = CGSize(width: 400, height: 130)
        let delta = CGPoint(x: 12, y: 12)
        let slow = ScreenCastPointerMotion.detachedDelta(
            delta: delta, trackpadBounds: trackpad, canvasWidth: 420,
            picture: CGSize(width: 420, height: 700), sensitivity: 1.35, speed: 0
        )
        let dxVisual = slow.x * 420
        let dyVisual = slow.y * 700
        XCTAssertEqual(dxVisual, dyVisual, accuracy: 0.01)
        XCTAssertGreaterThan(dxVisual, 12)

        let zoomed = ScreenCastPointerMotion.detachedDelta(
            delta: delta, trackpadBounds: trackpad, canvasWidth: 420,
            picture: CGSize(width: 840, height: 1400), sensitivity: 1.35, speed: 0
        )
        XCTAssertEqual(zoomed.x * 840, dxVisual, accuracy: 0.01)
        XCTAssertEqual(zoomed.y * 1400, dyVisual, accuracy: 0.01)
    }

    func testFastFingerMovementAcceleratesSmoothly() {
        let slow = ScreenCastPointerMotion.acceleration(forSpeed: 30)
        let medium = ScreenCastPointerMotion.acceleration(forSpeed: 450)
        let fast = ScreenCastPointerMotion.acceleration(forSpeed: 1200)
        XCTAssertEqual(slow, 1, accuracy: 0.001)
        XCTAssertGreaterThan(medium, 1.2)
        XCTAssertGreaterThan(fast, medium)
        XCTAssertLessThanOrEqual(fast, 3.61)
    }
}
