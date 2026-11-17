import XCTest
@testable import JijmMobile

final class MermaidMarkdownTests: XCTestCase {
    func testClosedFenceSplitsTextBeforeAndAfter() {
        let markdown = """
        Before the diagram.

        ```mermaid
        flowchart TD
          A --> B
        ```

        After the diagram.
        """

        let segments = MermaidMarkdownSplitter.split(markdown)

        XCTAssertEqual(segments.count, 3)
        guard case .markdown(let before) = segments[0] else {
            return XCTFail("first segment must be Markdown")
        }
        XCTAssertEqual(before, "Before the diagram.\n")
        guard case .diagram(let diagram) = segments[1] else {
            return XCTFail("middle segment must be a diagram")
        }
        XCTAssertEqual(diagram.code, "flowchart TD\n  A --> B")
        XCTAssertEqual(diagram.source, "```mermaid\nflowchart TD\n  A --> B\n```")
        guard case .markdown(let after) = segments[2] else {
            return XCTFail("last segment must be Markdown")
        }
        XCTAssertEqual(after, "\nAfter the diagram.")
    }

    func testUnclosedFenceStaysMarkdown() {
        let markdown = """
        ```mermaid
        flowchart TD
          A --> B
        """

        XCTAssertEqual(
            MermaidMarkdownSplitter.split(markdown),
            [.markdown(markdown)]
        )
    }

    func testNonMermaidFenceStaysMarkdown() {
        let markdown = """
        ```go
        func split(diff string) []Hunk {
            return parseHunks(diff)
        }
        ```
        """

        XCTAssertEqual(
            MermaidMarkdownSplitter.split(markdown),
            [.markdown(markdown)]
        )
    }

    func testIndentedFenceStaysMarkdown() {
        let markdown = """
          ```mermaid
          flowchart TD
            A --> B
          ```
        """

        XCTAssertEqual(
            MermaidMarkdownSplitter.split(markdown),
            [.markdown(markdown)]
        )
    }

    func testOpeningFenceIsCaseInsensitiveAndAllowsTrailingSpaces() {
        let fence = "```MerMaid" + String(repeating: " ", count: 3)
        let markdown = """
        \(fence)
        sequenceDiagram
          A->>B: hi
        ```
        """

        let segments = MermaidMarkdownSplitter.split(markdown)

        XCTAssertEqual(segments.count, 1)
        guard case .diagram(let diagram) = segments[0] else {
            return XCTFail("the fence must become a diagram")
        }
        XCTAssertEqual(diagram.code, "sequenceDiagram\n  A->>B: hi")
    }

    func testExtraInfoOnOpeningLineStaysMarkdown() {
        let markdown = """
        ```mermaid title="flow"
        flowchart TD
          A --> B
        ```
        """

        XCTAssertEqual(
            MermaidMarkdownSplitter.split(markdown),
            [.markdown(markdown)]
        )
    }

    func testMultipleClosedFencesBecomeSeparateDiagrams() {
        let markdown = """
        ```mermaid
        flowchart TD
          A --> B
        ```
        between
        ```mermaid
        flowchart LR
          B --> C
        ```
        """

        let segments = MermaidMarkdownSplitter.split(markdown)

        XCTAssertEqual(segments.count, 3)
        guard case .diagram(let first) = segments[0] else {
            return XCTFail("first fence must be a diagram")
        }
        XCTAssertEqual(first.code, "flowchart TD\n  A --> B")
        guard case .markdown(let between) = segments[1] else {
            return XCTFail("middle segment must be Markdown")
        }
        XCTAssertEqual(between, "between")
        guard case .diagram(let second) = segments[2] else {
            return XCTFail("second fence must be a diagram")
        }
        XCTAssertEqual(second.code, "flowchart LR\n  B --> C")
    }
}
