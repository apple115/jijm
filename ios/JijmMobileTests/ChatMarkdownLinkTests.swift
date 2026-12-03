import MarkdownView
import SwiftUI
import UIKit
import XCTest
@testable import JijmMobile

@MainActor
final class ChatMarkdownLinkTests: XCTestCase {
    func testTappingALinkOpensItThroughTheEnvironment() throws {
        let url = URL(string: "https://example.com/docs")!
        var opened: [URL] = []
        let host = UIHostingController(
            rootView: ChatMarkdownTextView(
                markdown: "See [docs](https://example.com/docs).",
                theme: .default
            )
            .environment(\.openURL, OpenURLAction { url in
                opened.append(url)
                return .handled
            })
        )
        let window = UIWindow(frame: CGRect(x: 0, y: 0, width: 390, height: 844))
        window.rootViewController = host
        window.makeKeyAndVisible()
        defer { window.isHidden = true }

        host.view.layoutIfNeeded()
        guard let textView = findMarkdownTextView(in: host.view) else {
            return XCTFail("markdown text view is missing")
        }
        guard let handler = textView.linkHandler else {
            return XCTFail("markdown text view has no link handler")
        }
        handler(.url(url), NSRange(location: 0, length: 0), .zero)
        XCTAssertEqual(opened, [url])
    }

    private func findMarkdownTextView(in view: UIView) -> MarkdownTextView? {
        if let textView = view as? MarkdownTextView {
            return textView
        }
        for subview in view.subviews {
            if let found = findMarkdownTextView(in: subview) {
                return found
            }
        }
        return nil
    }
}
