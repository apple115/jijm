import XCTest
@testable import JijmMobile

final class ComposerPhotoCardTests: XCTestCase {
    private var calendar: Calendar {
        var calendar = Calendar(identifier: .gregorian)
        calendar.timeZone = TimeZone(secondsFromGMT: 0)!
        return calendar
    }

    func testDetentsLeaveRoomForTheHomeIndicator() {
        let geometry = ComposerPhotoCardGeometry(bottomInset: 34)

        XCTAssertEqual(geometry.compactHeight, 198)
        XCTAssertEqual(geometry.expandedHeight, 406)
        XCTAssertEqual(geometry.dockBottomPadding, 8)
        XCTAssertEqual(geometry.fadeHeight, 98)
    }

    func testDetentsWithoutAHomeIndicatorMatchTheDesign() {
        let geometry = ComposerPhotoCardGeometry(bottomInset: 0)

        XCTAssertEqual(geometry.compactHeight, 232)
        XCTAssertEqual(geometry.expandedHeight, 440)
        XCTAssertEqual(geometry.dockBottomPadding, 42)
    }

    func testSettlingChoosesTheNearestRestingState() {
        let geometry = ComposerPhotoCardGeometry(bottomInset: 34)

        XCTAssertEqual(geometry.settle(0), .closed)
        XCTAssertEqual(geometry.settle(59), .closed)
        XCTAssertEqual(geometry.settle(60), .compact)
        XCTAssertEqual(geometry.settle(301), .compact)
        XCTAssertEqual(geometry.settle(302), .expanded)
        XCTAssertEqual(geometry.settle(406), .expanded)
    }

    func testTheCardNeverGrowsPastItsExpandedHeight() {
        let geometry = ComposerPhotoCardGeometry(bottomInset: 34)

        XCTAssertEqual(geometry.clamped(-20), 0)
        XCTAssertEqual(geometry.clamped(200), 200)
        XCTAssertEqual(geometry.clamped(999), 406)
    }

    func testDockAppearsAtTheHalfwayPoint() {
        let geometry = ComposerPhotoCardGeometry(bottomInset: 34)

        XCTAssertFalse(geometry.showsDock(at: 301))
        XCTAssertTrue(geometry.showsDock(at: 302))
        XCTAssertTrue(geometry.showsDock(at: 406))
    }

    func testSearchMatchesKindAndDate() throws {
        let day = try XCTUnwrap(
            calendar.date(from: DateComponents(year: 2026, month: 12, day: 1, hour: 9))
        )
        let screenshot = ComposerPhotoItem(id: "a", kind: .screenshot, createdAt: day)
        let photo = ComposerPhotoItem(id: "b", kind: .photo, createdAt: day)

        XCTAssertTrue(screenshot.matches("", calendar: calendar))
        XCTAssertTrue(screenshot.matches("   ", calendar: calendar))
        XCTAssertTrue(screenshot.matches("截图", calendar: calendar))
        XCTAssertFalse(photo.matches("截图", calendar: calendar))
        XCTAssertTrue(photo.matches("照片", calendar: calendar))
        XCTAssertTrue(photo.matches("2026", calendar: calendar))
        XCTAssertTrue(photo.matches("12月1日", calendar: calendar))
        XCTAssertTrue(photo.matches("2026-12-01", calendar: calendar))
        XCTAssertFalse(photo.matches("相册", calendar: calendar))
    }
}
