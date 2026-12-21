import XCTest
@testable import JijmMobile

final class PhoneActivityTests: XCTestCase {
    private func chat(
        _ id: String,
        updatedMS: Int64,
        preview: String = "",
        status: ChatStatus = .idle,
        needsApproval: Bool = false,
        needsAnswer: Bool = false,
        replyAttention: ChatReplyAttention? = nil,
        archivedAt: Int64 = 0
    ) -> ChatSummary {
        ChatSummary(
            id: id,
            title: id,
            project: "jijm",
            time: "",
            preview: preview,
            status: status,
            day: .today,
            needsApproval: needsApproval,
            needsAnswer: needsAnswer,
            replyAttention: replyAttention,
            updatedMS: updatedMS,
            archivedAt: archivedAt
        )
    }

    /// Pending prompts beat running, running beats an unread update, and a
    /// quiet or archived chat stays out of the inbox.
    func testGroupsFollowDesktopPrecedenceAndRecency() {
        let chats = [
            chat("quiet", updatedMS: 90, preview: "没有事"),
            chat("archived", updatedMS: 100, preview: "已归档", archivedAt: 5),
            chat("unread-new", updatedMS: 70, preview: "新回复"),
            chat("review", updatedMS: 60, replyAttention: ChatReplyAttention(kind: "review", itemID: "r1")),
            chat("running", updatedMS: 50, status: .running),
            chat("blocked", updatedMS: 40, status: .blocked),
            chat("approval", updatedMS: 30, needsApproval: true),
            chat("answer", updatedMS: 20, needsApproval: true, needsAnswer: true),
            chat("unread-old", updatedMS: 10),
            chat("local-running", updatedMS: 5),
        ]
        let unread: Set<String> = [
            "unread-new", "unread-old", "archived", "answer", "running", "local-running",
        ]
        let running: Set<String> = ["running", "local-running", "answer"]
        let activity = PhoneActivityBuilder.build(
            chats: chats,
            isUnread: { unread.contains($0) },
            isRunning: { running.contains($0.id) },
            promptPreview: { $0.id == "answer" ? "  Which \n target?  " : nil }
        )

        XCTAssertEqual(activity.needsYou.map(\.id), ["review", "blocked", "approval", "answer"])
        XCTAssertEqual(activity.updates.map(\.id), ["unread-new", "unread-old"])
        XCTAssertEqual(activity.running.map(\.id), ["running", "local-running"])
        XCTAssertEqual(activity.needsCount, 4)

        XCTAssertEqual(activity.needsYou.map(\.mark), [.warning, .warning, .warning, .danger])
        XCTAssertEqual(activity.updates.map(\.mark), [.update, .update])
        XCTAssertEqual(activity.running.map(\.mark), [.running, .running])
        XCTAssertTrue(activity.updates.allSatisfy { $0.mark.isRing })
        XCTAssertEqual(activity.needsYou.first?.preview, "需要你处理")
        XCTAssertEqual(activity.needsYou.last?.preview, "Which target?")
        XCTAssertEqual(activity.running.first?.preview, "正在处理…")
        XCTAssertEqual(activity.updates.last?.preview, "有新回复")
    }

    func testPreviewFallsBackAndTruncates() {
        let empty = chat("empty", updatedMS: 1, preview: " \n\t ")
        XCTAssertEqual(
            PhoneActivityBuilder.preview(for: empty, group: .needsYou),
            "需要你处理"
        )
        XCTAssertEqual(
            PhoneActivityBuilder.preview(for: empty, group: .updates),
            "有新回复"
        )
        XCTAssertEqual(
            PhoneActivityBuilder.preview(for: empty, group: .running),
            "正在处理…"
        )

        let long = String(repeating: "字", count: 200)
        XCTAssertEqual(PhoneActivityBuilder.normalized(long)?.count, 120)
        XCTAssertNil(PhoneActivityBuilder.normalized("  \n "))
    }
}
