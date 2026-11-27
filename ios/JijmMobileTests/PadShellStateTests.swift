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

    func testSidebarIncludesProjectTerminalsAndFiltersByTerminalName() {
        let t1 = ProjectTerminal(address: "t1", projectID: "p1", name: "agy")
        let t2 = ProjectTerminal(address: "t2", projectID: "p1", name: "server")
        let t3 = ProjectTerminal(address: "t3", projectID: "p3", name: "worker-shell")

        let sections = PadSidebarProjection.make(
            chats: fixtureChats(),
            botProjects: [bot()],
            projects: [
                project("p1", "jijm"),
                project("p2", "website"),
                ProjectSummary(id: "p3", name: "infra", machine: "linux"),
            ],
            projectTerminals: [
                "p1": [t1, t2],
                "p3": [t3],
            ],
            projectHostIDs: [
                "p1": "h1",
                "p2": "h2",
                "p3": "h3",
            ]
        )

        XCTAssertEqual(sections.map(\.title), ["infra", "jijm", "website", "未分组"])
        let infra = sections[0]
        XCTAssertEqual(infra.projectID, "p3")
        XCTAssertEqual(infra.host, "linux")
        XCTAssertTrue(infra.chats.isEmpty)
        XCTAssertEqual(infra.terminals.map(\.address), ["t3"])

        let jijm = sections[1]
        XCTAssertEqual(jijm.terminals.map(\.address), ["t1", "t2"])

        // Query matching a terminal name keeps only that terminal inside the section.
        let byTerm = PadSidebarProjection.make(
            chats: fixtureChats(),
            botProjects: [bot()],
            projects: [
                project("p1", "jijm"),
                ProjectSummary(id: "p3", name: "infra", machine: "linux"),
            ],
            projectTerminals: [
                "p1": [t1, t2],
                "p3": [t3],
            ],
            projectHostIDs: ["p1": "h1", "p3": "h3"],
            query: "agy"
        )
        XCTAssertEqual(byTerm.map(\.projectID), ["p1"])
        XCTAssertEqual(byTerm[0].terminals.map(\.address), ["t1"])
        XCTAssertTrue(byTerm[0].chats.isEmpty)

        // Query matching the project title preserves all terminals of that project.
        let byTitle = PadSidebarProjection.make(
            chats: fixtureChats(),
            botProjects: [bot()],
            projects: [project("p1", "jijm")],
            projectTerminals: ["p1": [t1, t2]],
            projectHostIDs: ["p1": "h1"],
            query: "jijm"
        )
        XCTAssertEqual(byTitle.map(\.projectID), ["p1"])
        XCTAssertEqual(byTitle[0].terminals.map(\.address), ["t1", "t2"])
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
