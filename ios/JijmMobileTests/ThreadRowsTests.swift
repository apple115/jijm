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

    func testLoneToolBecomesTurnProcessWindow() {
        let messages = [tool("t1", state: .succeeded)]

        let rows = ThreadRow.rows(from: messages)

        XCTAssertEqual(rows.count, 1)
        XCTAssertEqual(rows[0].id, "t1")
        guard case .turnProcess(let steps) = rows[0] else {
            return XCTFail("a tool turn must become a turnProcess window")
        }
        XCTAssertEqual(steps.map(\.id), ["t1"])
    }

    func testInterleavedNarrationAndToolsFoldIntoTurnProcessAndKeepFinalReply() {
        let messages = [
            ChatMessage(id: "u1", kind: .user("check")),
            ChatMessage(id: "a1", kind: .orchestrator("先看一下")),
            tool("t1", state: .succeeded, summary: "first"),
            ChatMessage(id: "a2", kind: .orchestrator("再查一下")),
            tool("t2", state: .succeeded, summary: "second"),
            ChatMessage(id: "a3", kind: .orchestrator("最终结论")),
        ]

        let rows = ThreadRow.rows(from: messages)

        XCTAssertEqual(rows.map(\.id), ["u1", "a1", "a3"])
        guard case .turnProcess(let steps) = rows[1] else {
            return XCTFail("interleaved narration and tools must fold into one turnProcess")
        }
        XCTAssertEqual(steps.map(\.id), ["a1", "t1", "a2", "t2"])
        guard case .message(let finalReply) = rows[2] else {
            return XCTFail("trailing orchestrator message must stay a plain message row")
        }
        XCTAssertEqual(finalReply.id, "a3")
    }

    func testPureTextTurnStaysPlainMessages() {
        let messages = [
            ChatMessage(id: "u1", kind: .user("hi")),
            ChatMessage(id: "a1", kind: .orchestrator("hello")),
        ]

        let rows = ThreadRow.rows(from: messages)

        XCTAssertEqual(rows.map(\.id), ["u1", "a1"])
        guard case .message = rows[1] else {
            return XCTFail("pure text reply must stay a plain message row")
        }
    }

    func testNonProcessMessageBreaksTheRun() {
        let messages = [
            tool("t1"),
            ChatMessage(id: "u1", kind: .user("break")),
            tool("t2"),
        ]

        let rows = ThreadRow.rows(from: messages)

        XCTAssertEqual(rows.map(\.id), ["t1", "u1", "t2"])
        XCTAssertEqual(rows.compactMap { row -> [String]? in
            if case .turnProcess(let steps) = row { return steps.map(\.id) }
            return nil
        }, [["t1"], ["t2"]])
    }

    func testTwoSeparatedRunsBecomeTwoTurnProcesses() {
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
        guard case .turnProcess(let second) = rows[2] else {
            return XCTFail("the second run must be a turnProcess")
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
