import XCTest
@testable import JijmMobile

final class ChatSwitcherTests: XCTestCase {
    private func makeChat(
        id: String,
        updatedMS: Int64,
        needsAnswer: Bool = false,
        needsApproval: Bool = false
    ) -> ChatSummary {
        ChatSummary(
            id: id,
            title: id,
            project: "jijm",
            time: "",
            preview: "preview",
            status: .done,
            day: .today,
            needsApproval: needsApproval,
            needsAnswer: needsAnswer,
            projectID: "project-1",
            updatedMS: updatedMS
        )
    }

    func testUnreadAndWaitingChatsComeBeforeRecentChats() {
        let chats = [
            makeChat(id: "recent-new", updatedMS: 500),
            makeChat(id: "unread-old", updatedMS: 100),
            makeChat(id: "waiting", updatedMS: 150, needsAnswer: true),
            makeChat(id: "unread-new", updatedMS: 400),
            makeChat(id: "recent-old", updatedMS: 200),
        ]

        let grouping = ChatSwitcherGrouping(chats: chats) {
            $0 == "unread-new" || $0 == "unread-old"
        }

        XCTAssertEqual(grouping.unread.map(\.id), ["waiting", "unread-new", "unread-old"])
        XCTAssertEqual(grouping.recent.map(\.id), ["recent-new", "recent-old"])
    }

    func testRecentChatsStayNewestFirstWhenNothingIsUnread() {
        let chats = [
            makeChat(id: "old", updatedMS: 100),
            makeChat(id: "new", updatedMS: 300),
            makeChat(id: "middle", updatedMS: 200),
        ]

        let grouping = ChatSwitcherGrouping(chats: chats) { _ in false }

        XCTAssertTrue(grouping.unread.isEmpty)
        XCTAssertEqual(grouping.recent.map(\.id), ["new", "middle", "old"])
    }

    func testApprovalAndAnswerLabelsBothCountAsUnreadPriority() {
        let chats = [
            makeChat(id: "recent", updatedMS: 300),
            makeChat(id: "approval", updatedMS: 100, needsApproval: true),
            makeChat(id: "answer", updatedMS: 100, needsAnswer: true),
        ]

        let grouping = ChatSwitcherGrouping(chats: chats) { _ in false }

        XCTAssertEqual(grouping.unread.map(\.id), ["approval", "answer"])
        XCTAssertEqual(grouping.recent.map(\.id), ["recent"])
    }
}
