import XCTest
@testable import JijmMobile

final class ThreadRowsTests: XCTestCase {
    private func tool(
        _ id: String,
        state: ToolCallState? = nil,
        summary: String = "工具"
    ) -> ChatMessage {
        ChatMessage(
            id: id,
            kind: .tool(summary: summary, detail: "detail-\(id)"),
            toolState: state
        )
    }

    func testLoneToolStaysAPlainMessageRow() {
        let messages = [tool("t1", state: .succeeded)]

        let rows = ThreadRow.rows(from: messages)

        XCTAssertEqual(rows.count, 1)
        XCTAssertEqual(rows[0].id, "t1")
        guard case .message(let message) = rows[0] else {
            return XCTFail("a lone tool must stay a plain message row")
        }
        XCTAssertEqual(message.id, "t1")
    }

    func testTwoConsecutiveToolsFoldIntoOneGroupKeyedByFirstTool() {
        let first = tool("t1", state: .succeeded, summary: "first")
        let second = tool("t2", state: .succeeded, summary: "second")

        let rows = ThreadRow.rows(from: [first, second])

        XCTAssertEqual(rows.count, 1)
        XCTAssertEqual(rows[0].id, "t1")
        guard case .toolGroup(let tools) = rows[0] else {
            return XCTFail("two consecutive tools must fold into a group")
        }
        XCTAssertEqual(tools.map(\.id), ["t1", "t2"])
    }

    func testNonToolMessageBreaksTheRun() {
        let messages = [
            tool("t1"),
            ChatMessage(id: "u1", kind: .user("break")),
            tool("t2"),
        ]

        let rows = ThreadRow.rows(from: messages)

        XCTAssertEqual(rows.map(\.id), ["t1", "u1", "t2"])
        XCTAssertEqual(rows.compactMap { row -> [String]? in
            if case .toolGroup(let tools) = row { return tools.map(\.id) }
            return nil
        }, [])
    }

    func testTwoSeparatedRunsBecomeTwoGroups() {
        let messages = [
            tool("t1"),
            tool("t2"),
            ChatMessage(id: "u1", kind: .user("break")),
            tool("t3"),
            tool("t4"),
            tool("t5"),
        ]

        let rows = ThreadRow.rows(from: messages)

        XCTAssertEqual(rows.map(\.id), ["t1", "u1", "t3"])
        guard case .toolGroup(let second) = rows[2] else {
            return XCTFail("the second run must be a group")
        }
        XCTAssertEqual(second.map(\.id), ["t3", "t4", "t5"])
    }

    func testFailureOutranksRunningUnknownAndSuccess() {
        XCTAssertEqual(
            ThreadRow.status(of: [
                tool("t1", state: .succeeded),
                tool("t2", state: .unknown),
                tool("t3", state: .running),
                tool("t4", state: .failed),
            ]),
            .failed
        )
    }

    func testRunningOutranksUnknownAndSuccess() {
        XCTAssertEqual(
            ThreadRow.status(of: [
                tool("t1", state: .succeeded),
                tool("t2", state: .unknown),
                tool("t3", state: .running),
            ]),
            .running
        )
    }

    func testUnknownOutranksSuccess() {
        XCTAssertEqual(
            ThreadRow.status(of: [
                tool("t1", state: .succeeded),
                tool("t2", state: .unknown),
            ]),
            .unknown
        )
    }

    func testAllSuccessfulToolsReadAsSuccess() {
        XCTAssertEqual(
            ThreadRow.status(of: [
                tool("t1", state: .succeeded),
                tool("t2", state: .succeeded),
            ]),
            .succeeded
        )
    }

    func testMissingFlagsReadAsNeutralInsteadOfRunning() {
        XCTAssertEqual(ThreadRow.status(of: [tool("t1"), tool("t2")]), .neutral)
        XCTAssertEqual(
            ThreadRow.status(of: [tool("t1", state: .succeeded), tool("t2")]),
            .neutral
        )
    }
}
