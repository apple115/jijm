import XCTest
@testable import JijmMobile

final class iPadStateTests: XCTestCase {
    private func makeChat(
        id: String,
        title: String,
        projectID: String = "",
        archivedAt: Int64 = 0
    ) -> ChatSummary {
        ChatSummary(
            id: id,
            title: title,
            project: "",
            time: "",
            preview: "",
            status: .idle,
            day: .today,
            needsApproval: false,
            runID: nil,
            projectID: projectID,
            archivedAt: archivedAt
        )
    }

    func testAllSixSidebarModulesExist() {
        XCTAssertEqual(
            iPadModule.allCases,
            [.chat, .bot, .git, .cron, .terminal, .screencast]
        )
    }

    func testResolveChatIDPrefersCurrentThenLastThenFirstActive() {
        let chats = [
            makeChat(id: "c1", title: "One"),
            makeChat(id: "c2", title: "Two"),
            makeChat(id: "archived", title: "Old", archivedAt: 100)
        ]

        XCTAssertEqual(
            iPadSessionResolver.resolveChatID(chats: chats, currentChatID: "c2", lastChatID: "c1"),
            "c2"
        )
        XCTAssertEqual(
            iPadSessionResolver.resolveChatID(chats: chats, currentChatID: "gone", lastChatID: "c1"),
            "c1"
        )
        XCTAssertEqual(
            iPadSessionResolver.resolveChatID(chats: chats, currentChatID: "archived", lastChatID: "gone"),
            "c1"
        )
        XCTAssertNil(
            iPadSessionResolver.resolveChatID(chats: [], currentChatID: "c1", lastChatID: "c2")
        )
    }

    func testSidebarProjectionGroupsAndFiltersProjects() {
        let projects = [
            ProjectSummary(id: "p1", name: "jijm", machine: "Mac", path: "/repo/jijm"),
            ProjectSummary(id: "p2", name: "docs", machine: "Mac", path: "/repo/docs")
        ]
        let chats = [
            makeChat(id: "c1", title: "iPad UI", projectID: "p1"),
            makeChat(id: "c2", title: "Notes", projectID: "p2"),
            makeChat(id: "c3", title: "Scratch")
        ]

        let all = iPadSidebarProjection.build(
            projects: projects,
            chats: chats,
            botProjects: [],
            projectTerminals: [:],
            runs: [],
            query: ""
        )
        XCTAssertEqual(all.groups.count, 2)
        XCTAssertEqual(all.groups[0].chats.map(\.id), ["c1"])
        XCTAssertEqual(all.unassignedChats.map(\.id), ["c3"])

        let filtered = iPadSidebarProjection.build(
            projects: projects,
            chats: chats,
            botProjects: [],
            projectTerminals: [:],
            runs: [],
            query: "ipad"
        )
        XCTAssertEqual(filtered.groups.map(\.id), ["p1"])
        XCTAssertTrue(filtered.unassignedChats.isEmpty)
    }
}
