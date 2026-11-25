import XCTest
@testable import JijmMobile

final class PadShellStateTests: XCTestCase {
    func testToolPresentationAllocation() {
        XCTAssertEqual(PadTool.diff.presentation, .floating)
        XCTAssertEqual(PadTool.sketch.presentation, .sheet)
        XCTAssertEqual(PadTool.files.presentation, .page)
        XCTAssertEqual(PadTool.terminal.presentation, .page)
        XCTAssertEqual(PadTool.computer.presentation, .page)
    }

    func testToolSelectionTogglesAndRemembersPerChat() {
        var memory = PadToolMemory()

        memory.select(.diff, for: "a")
        memory.select(.terminal, for: "b")

        XCTAssertEqual(memory.tool(for: "a"), .diff)
        XCTAssertEqual(memory.tool(for: "b"), .terminal)

        memory.select(.diff, for: "a")

        XCTAssertNil(memory.tool(for: "a"))
        XCTAssertEqual(memory.tool(for: "b"), .terminal)
    }

    func testClosingAToolKeepsOtherChatsUntouched() {
        var memory = PadToolMemory()

        memory.select(.diff, for: "a")
        memory.select(.terminal, for: "b")
        memory.close(for: "a")

        XCTAssertNil(memory.tool(for: "a"))
        XCTAssertEqual(memory.tool(for: "b"), .terminal)
    }

    func testToolAvailabilityFollowsChatContext() {
        XCTAssertTrue(PadTool.diff.isAvailable(projectID: "p1", hasRun: false))
        XCTAssertFalse(PadTool.diff.isAvailable(projectID: nil, hasRun: true))
        XCTAssertFalse(PadTool.diff.isAvailable(projectID: "", hasRun: true))

        XCTAssertTrue(PadTool.files.isAvailable(projectID: "p1", hasRun: false))
        XCTAssertFalse(PadTool.files.isAvailable(projectID: nil, hasRun: false))

        XCTAssertTrue(PadTool.terminal.isAvailable(projectID: nil, hasRun: true))
        XCTAssertFalse(PadTool.terminal.isAvailable(projectID: "p1", hasRun: false))

        XCTAssertTrue(PadTool.sketch.isAvailable(projectID: nil, hasRun: false))
        XCTAssertTrue(PadTool.computer.isAvailable(projectID: nil, hasRun: false))
    }

    func testSidebarGroupsBotFirstAndUnassignedLast() {
        let sections = PadSidebarProjection.make(
            chats: fixtureChats(),
            botProjects: [bot()],
            projects: [project("p1", "jijm"), project("p2", "website")]
        )

        XCTAssertEqual(sections.map(\.title), ["jijm", "website", "未分组"])
        XCTAssertEqual(sections.map(\.host), ["local", "box", "local"])
        XCTAssertEqual(sections.map(\.hostID), ["h1", "h2", "h1"])

        let jijm = sections[0]
        XCTAssertEqual(jijm.bot?.project.botName, "jijm bot")
        XCTAssertEqual(jijm.bot?.chat?.needsApproval, true)
        XCTAssertEqual(jijm.chats.map(\.id), ["a1", "a2"])
        XCTAssertFalse(jijm.chats.contains { $0.id == "bot-a" })

        XCTAssertNil(sections[1].bot)
        XCTAssertEqual(sections[1].chats.map(\.id), ["b1"])
        XCTAssertEqual(sections[2].id, PadSidebarSection.unassignedID)
        XCTAssertEqual(sections[2].chats.map(\.id), ["u1"])
    }

    func testSidebarQueryFiltersRowsAndDropsEmptySections() {
        let chats = fixtureChats()
        let bots = [bot()]

        let titleMatch = PadSidebarProjection.make(
            chats: chats,
            botProjects: bots,
            projects: [],
            query: "jijm"
        )
        XCTAssertEqual(titleMatch.map(\.title), ["jijm"])
        XCTAssertEqual(titleMatch[0].chats.map(\.id), ["a1", "a2"])
        XCTAssertEqual(titleMatch[0].bot?.project.botName, "jijm bot")

        let rowMatch = PadSidebarProjection.make(
            chats: chats,
            botProjects: bots,
            projects: [],
            query: "review"
        )
        XCTAssertEqual(rowMatch.map(\.title), ["jijm"])
        XCTAssertEqual(rowMatch[0].chats.map(\.id), ["a2"])
        XCTAssertNil(rowMatch[0].bot)

        let botMatch = PadSidebarProjection.make(
            chats: chats,
            botProjects: bots,
            projects: [],
            query: "bot"
        )
        XCTAssertEqual(botMatch.map(\.title), ["jijm"])
        XCTAssertTrue(botMatch[0].chats.isEmpty)
        XCTAssertEqual(botMatch[0].bot?.project.botName, "jijm bot")

        XCTAssertTrue(
            PadSidebarProjection.make(
                chats: chats,
                botProjects: bots,
                projects: [],
                query: "nothing here"
            ).isEmpty
        )
    }

    func testSidebarKeepsBotOnlyProjectAndMissingBotChat() {
        let docs = BotProject(
            hostID: "h3",
            projectID: "p3",
            projectName: "docs",
            botChatID: "missing-bot-chat",
            botName: "docs bot",
            hostName: "gpu"
        )

        let sections = PadSidebarProjection.make(
            chats: [],
            botProjects: [docs],
            projects: []
        )

        XCTAssertEqual(sections.map(\.title), ["docs"])
        XCTAssertEqual(sections[0].host, "gpu")
        XCTAssertEqual(sections[0].bot?.project.botName, "docs bot")
        XCTAssertNil(sections[0].bot?.chat)
        XCTAssertTrue(sections[0].chats.isEmpty)
    }

    func testRunFilterMatchesNameAndDirectory() {
        let runs = [
            run("t7", "refine workspace", "/Users/apple115/Develop/jijm"),
            run("t8", "site polish", "/srv/site", project: "website"),
        ]

        XCTAssertEqual(
            PadSidebarProjection.filteredRuns(runs, query: "site").map(\.id),
            ["t8"]
        )
        XCTAssertEqual(
            PadSidebarProjection.filteredRuns(runs, query: "jijm").map(\.id),
            ["t7"]
        )
        XCTAssertEqual(PadSidebarProjection.filteredRuns(runs, query: "").count, 2)
        XCTAssertTrue(PadSidebarProjection.filteredRuns(runs, query: "zzz").isEmpty)
    }

    private func fixtureChats() -> [ChatSummary] {
        [
            chat("bot-a", "jijm bot", project: "jijm", projectID: "p1",
                 host: "h1", hostName: "local", updatedMS: 10,
                 needsApproval: true),
            chat("a1", "Refine the workspace", project: "jijm", projectID: "p1",
                 host: "h1", hostName: "local", updatedMS: 30),
            chat("a2", "Review diff", project: "jijm", projectID: "p1",
                 host: "h1", hostName: "local", updatedMS: 20),
            chat("b1", "Auth tests", project: "website", projectID: "p2",
                 host: "h2", hostName: "box", updatedMS: 25),
            chat("u1", "Scratch", project: "", projectID: "",
                 host: "h1", hostName: "local", updatedMS: 5),
        ]
    }

    private func chat(
        _ id: String,
        _ title: String,
        project: String,
        projectID: String,
        host: String,
        hostName: String,
        updatedMS: Int64,
        needsApproval: Bool = false
    ) -> ChatSummary {
        ChatSummary(
            id: id,
            title: title,
            project: project,
            time: "",
            preview: "",
            status: .idle,
            day: .today,
            needsApproval: needsApproval,
            projectID: projectID,
            updatedMS: updatedMS,
            hostID: host,
            hostName: hostName
        )
    }

    private func bot() -> BotProject {
        BotProject(
            hostID: "h1",
            projectID: "p1",
            projectName: "jijm",
            botChatID: "bot-a",
            botName: "jijm bot",
            hostName: "local"
        )
    }

    private func project(_ id: String, _ name: String) -> ProjectSummary {
        ProjectSummary(id: id, name: name)
    }

    private func run(
        _ id: String,
        _ name: String,
        _ cwd: String,
        project: String = "jijm"
    ) -> Run {
        Run(
            id: id,
            name: name,
            project: project,
            branch: "main",
            machine: "local",
            cwd: cwd,
            status: .running,
            subtitle: "",
            elapsed: "",
            output: [],
            changedFiles: []
        )
    }
}
