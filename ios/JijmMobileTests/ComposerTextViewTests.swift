import UIKit
import XCTest
@testable import JijmMobile

final class ComposerTextViewTests: XCTestCase {
    @MainActor
    func testComposerFieldGrowsToSixLinesThenScrolls() {
        let view = ComposerUITextView()
        view.frame = CGRect(x: 0, y: 0, width: 243, height: 44)
        view.font = UIFont.preferredFont(forTextStyle: .body)
        view.textContainerInset = UIEdgeInsets(
            top: ComposerUITextView.verticalInset,
            left: ComposerUITextView.horizontalInset,
            bottom: ComposerUITextView.verticalInset,
            right: ComposerUITextView.horizontalInset
        )
        view.textContainer.lineFragmentPadding = 0
        view.text = String(repeating: "中", count: 300)

        let lineHeight = view.font?.lineHeight ?? 0
        let sixLines = ceil(lineHeight * 6) + ComposerUITextView.verticalInset * 2

        XCTAssertEqual(view.fittingHeight(for: 243), sixLines, accuracy: 1)
    }

    func testComposerFieldCornerRadiusStopsAtTwentyTwo() {
        XCTAssertEqual(ComposerFieldShape.cornerRadius(for: 44), 22, accuracy: 0.001)
        XCTAssertEqual(ComposerFieldShape.cornerRadius(for: 138), 22, accuracy: 0.001)
        XCTAssertEqual(ComposerFieldShape.cornerRadius(for: 40), 20, accuracy: 0.001)
    }
}
