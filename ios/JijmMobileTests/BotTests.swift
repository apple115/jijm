import Foundation
import XCTest
@testable import JijmMobile

/// The project bot's wire payloads and the app model's read-only projection.
/// The wire shape is snake_case and additive, so every test both checks the
/// happy path and proves an omitted field decodes without throwing.
final class BotTests: XCTestCase {
    // MARK: - Wire decoding

    func testBotBoardPayloadDecodesWireShape() throws {
        let json = """
        {
          "project_id": "jijm",
          "groups": [
            {"key": "running", "title": "进行中", "rows": [
              {"chat_id": "chat-a", "title": "Refine", "status": "进行中", "last_activity_ms": 1762596000000}
            ]},
            {"key": "waiting", "title": "等你", "rows": []},
            {"key": "done", "title": "完成", "rows": [
              {"chat_id": "chat-b", "title": "Docs", "status": "完成", "last_activity_ms": 1762509600000}
            ]},
            {"key": "anomaly", "title": "异常", "rows": [
              {"chat_id": "chat-c", "title": "Deploy", "status": "异常：worker 退出码 1",
               "last_activity_ms": 1762596000000}
            ]}
          ]
        }
        """.data(using: .utf8)!

        let board = try JSONDecoder().decode(BotBoardPayload.self, from: json)
        XCTAssertEqual(board.projectID, "jijm")
        XCTAssertEqual(board.groups.map(\.key), ["running", "waiting", "done", "anomaly"])
        XCTAssertEqual(board.groups.map(\.title), ["进行中", "等你", "完成", "异常"])
        XCTAssertEqual(board.rowCount, 3)

        let running = board.group("running")
        XCTAssertEqual(running.rows.count, 1)
        XCTAssertEqual(running.rows[0].chatID, "chat-a")
        XCTAssertEqual(running.rows[0].title, "Refine")
        XCTAssertEqual(running.rows[0].status, "进行中")
        XCTAssertEqual(running.rows[0].lastActivityMS, 1_762_596_000_000)
        XCTAssertTrue(board.group("waiting").rows.isEmpty)
        // A group the host omitted still answers an empty heading.
        XCTAssertEqual(board.group("nope").key, "nope")
        XCTAssertEqual(board.group("nope").rows.count, 0)
    }

    func testBotPayloadsTolerateOmittedFields() throws {
        let board = try JSONDecoder().decode(BotBoardPayload.self, from: Data("{}".utf8))
        XCTAssertEqual(board.projectID, "")
        XCTAssertTrue(board.groups.isEmpty)
        XCTAssertEqual(board.rowCount, 0)

        let row = try JSONDecoder().decode(BotBoardRowPayload.self, from: Data("{}".utf8))
        XCTAssertEqual(row.chatID, "")
        XCTAssertEqual(row.title, "")
        XCTAssertEqual(row.status, "")
        XCTAssertEqual(row.lastActivityMS, 0)

        let goals = try JSONDecoder().decode(BotGoalsPayload.self, from: Data("{}".utf8))
        XCTAssertTrue(goals.goals.isEmpty)
        XCTAssertFalse(goals.truncated)

        let goal = try JSONDecoder().decode(BotGoalPayload.self, from: Data("{}".utf8))
        XCTAssertEqual(goal.id, "")
        XCTAssertTrue(goal.plan.isEmpty)
        XCTAssertTrue(goal.progress.isEmpty)
        XCTAssertTrue(goal.chats.isEmpty)
        XCTAssertTrue(goal.runs.isEmpty)

        let memory = try JSONDecoder().decode(BotMemoryPayload.self, from: Data("{}".utf8))
        XCTAssertTrue(memory.entries.isEmpty)
        XCTAssertTrue(memory.goals.isEmpty)
        XCTAssertTrue(memory.pending.isEmpty)
        XCTAssertTrue(memory.tombstones.isEmpty)
        XCTAssertTrue(memory.isEmpty)

        // An entry that omits `active` is treated as active; the boolean is
        // additive and an older host never sends it.
        let entry = try JSONDecoder().decode(BotMemoryEntryPayload.self, from: Data("{}".utf8))
        XCTAssertTrue(entry.active)
        XCTAssertFalse(entry.core)
        XCTAssertFalse(entry.fact)
        XCTAssertTrue(entry.tags.isEmpty)
    }

    func testBotGoalsPayloadKeepsPlanProgressAndLinks() throws {
        let json = """
        {
          "project_id": "jijm",
          "goals": [{
            "id": "g-1",
            "title": "上线项目 bot v1",
            "status": "active",
            "plan": [{"text": "看板", "done": true}, {"text": "Goals", "done": false}],
            "progress": [{"at_ms": 1762596000000, "conclusion": "看板已上线"}],
            "chats": ["chat-a"],
            "runs": ["t7"],
            "updated_ms": 1762596000000
          }],
          "truncated": true
        }
        """.data(using: .utf8)!

        let goals = try JSONDecoder().decode(BotGoalsPayload.self, from: json)
        XCTAssertEqual(goals.goals.count, 1)
        XCTAssertTrue(goals.truncated)
        let goal = goals.goals[0]
        XCTAssertEqual(goal.title, "上线项目 bot v1")
        XCTAssertEqual(goal.status, "active")
        XCTAssertEqual(goal.doneSteps, 1)
        XCTAssertEqual(goal.plan.map(\.text), ["看板", "Goals"])
        XCTAssertEqual(goal.progress.first?.conclusion, "看板已上线")
        XCTAssertEqual(goal.chats, ["chat-a"])
        XCTAssertEqual(goal.runs, ["t7"])
    }

    func testBotMemoryPayloadDecodesEveryList() throws {
        let json = """
        {
          "project_id": "jijm",
          "entries": [{
            "id": "m-1", "scope": "project", "kind": "instruction",
            "body": "汇报用中文", "tags": ["reporting"],
            "active": false, "core": true, "fact": false,
            "updated_ms": 1762596000000
          }],
          "pending": [{"id": "pending-1", "scope": "project", "kind": "note",
                       "body": "提交信息用中文", "created_ms": 1762596000000}],
          "tombstones": [{"id": "m-old", "body": "已被取代", "deleted_ms": 1762509600000}],
          "truncated": true
        }
        """.data(using: .utf8)!

        let memory = try JSONDecoder().decode(BotMemoryPayload.self, from: json)
        XCTAssertEqual(memory.entries.count, 1)
        XCTAssertEqual(memory.pending.count, 1)
        XCTAssertEqual(memory.tombstones.count, 1)
        XCTAssertTrue(memory.truncated)

        let entry = memory.entries[0]
        XCTAssertTrue(entry.core)
        XCTAssertFalse(entry.fact)
        XCTAssertFalse(entry.active)
        XCTAssertEqual(entry.tags, ["reporting"])

        XCTAssertEqual(memory.pending[0].id, "pending-1")
        XCTAssertEqual(memory.tombstones[0].body, "已被取代")
    }

    func testChatSummaryPayloadKeepsRoleAdditive() throws {
        let withRole = try JSONDecoder().decode(
            ChatSummaryPayload.self,
            from: Data(#"{"id":"bot-jijm","role":"bot","bot_id":"jijm"}"#.utf8)
        )
        XCTAssertEqual(withRole.role, "bot")
        XCTAssertEqual(withRole.botID, "jijm")

        // An older host omits both fields; the row is still a valid chat.
        let withoutRole = try JSONDecoder().decode(
            ChatSummaryPayload.self,
            from: Data(#"{"id":"chat-a"}"#.utf8)
        )
        XCTAssertNil(withoutRole.role)
        XCTAssertNil(withoutRole.botID)
    }

    // MARK: - App model

    @MainActor
    func testBotProjectsComeFromBotChats() {
        let harness = BotHarness()
        defer { harness.cleanup() }
        harness.becomeReady()
        harness.pushChats()

        let projects = harness.model.botProjects
        XCTAssertEqual(projects.count, 2)
        XCTAssertEqual(projects.map(\.projectName), ["design-system", "jijm"])
        XCTAssertEqual(projects.map(\.botChatID), ["bot-design", "bot-jijm"])
        // The bot chat itself stays in the normal chat list.
        XCTAssertTrue(harness.model.chats.contains { $0.id == "bot-jijm" })
    }

    @MainActor
    func testRefreshBotBoardKeepsHostOrderAndRowFields() async {
        let harness = BotHarness()
        defer { harness.cleanup() }
        harness.becomeReady()
        harness.pushChats()
        harness.fake.botBoardResult = BotBoardPayload(
            projectID: "jijm",
            groups: [
                BotBoardGroupPayload(key: "running", title: "进行中", rows: [
                    BotBoardRowPayload(
                        chatID: "chat-run", title: "Refine", status: "进行中",
                        lastActivityMS: 1_762_596_000_000
                    )
                ]),
                BotBoardGroupPayload(key: "waiting", title: "等你", rows: [
                    BotBoardRowPayload(
                        chatID: "chat-wait", title: "Ship", status: "等你批准",
                        lastActivityMS: 1_762_595_000_000
                    )
                ]),
                BotBoardGroupPayload(key: "done", title: "完成", rows: []),
                BotBoardGroupPayload(key: "anomaly", title: "异常", rows: [
                    BotBoardRowPayload(
                        chatID: "chat-bad", title: "Deploy", status: "异常：worker 退出码 1",
                        lastActivityMS: 1_762_594_000_000
                    )
                ])
            ]
        )

        let project = try! XCTUnwrap(harness.model.botProjects.first { $0.projectID == "jijm" })
        await harness.model.refreshBotBoard(project)

        let state = harness.model.botBoardState(project)
        XCTAssertTrue(state.loaded)
        XCTAssertNil(state.error)
        XCTAssertEqual(harness.fake.botBoardRequests, ["jijm"])
        XCTAssertEqual(state.board?.groups.map(\.key), ["running", "waiting", "done", "anomaly"])
        XCTAssertEqual(state.board?.groups.map(\.title), ["进行中", "等你", "完成", "异常"])
        XCTAssertEqual(state.board?.groups[1].rows.first?.status, "等你批准")
        XCTAssertEqual(state.board?.groups[1].rows.first?.lastActivityMS, 1_762_595_000_000)
        XCTAssertEqual(state.board?.rowCount, 3)
    }

    @MainActor
    func testBotBoardSurvivesOfflineAndClearsOnUnpair() async {
        let harness = BotHarness()
        defer { harness.cleanup() }
        harness.becomeReady()
        harness.pushChats()
        harness.fake.botBoardResult = BotBoardPayload(projectID: "jijm", groups: [
            BotBoardGroupPayload(key: "running", title: "进行中", rows: [
                BotBoardRowPayload(chatID: "chat-run", title: "Refine", status: "进行中")
            ])
        ])
        let project = try! XCTUnwrap(harness.model.botProjects.first { $0.projectID == "jijm" })
        await harness.model.refreshBotBoard(project)
        XCTAssertTrue(harness.model.botBoardState(project).loaded)

        // Going offline keeps the last board and adds no error: the view shows
        // one offline note over the cached rows.
        harness.becomeDisconnected()
        await harness.model.refreshBotBoard(project)
        let offline = harness.model.botBoardState(project)
        XCTAssertTrue(offline.loaded)
        XCTAssertNil(offline.error)
        XCTAssertFalse(offline.loading)
        XCTAssertEqual(harness.fake.botBoardRequests, ["jijm"])
        XCTAssertFalse(harness.model.botHostOnline(project))

        // Unpairing drops every cached projection.
        harness.model.unpair(all: true)
        let cleared = await eventually { harness.model.botProjects.isEmpty }
        XCTAssertTrue(cleared)
        XCTAssertTrue(harness.model.botBoardState(project).board == nil)
    }

    @MainActor
    func testBotGoalsAndMemoryLoadAndReportErrors() async {
        let harness = BotHarness()
        defer { harness.cleanup() }
        harness.becomeReady()
        harness.pushChats()
        harness.fake.botGoalsResult = BotGoalsPayload(projectID: "jijm", goals: [
            BotGoalPayload(
                id: "g-1", title: "上线项目 bot v1", status: "active",
                plan: [BotGoalStepPayload(text: "看板", done: true)],
                progress: [BotGoalProgressPayload(atMS: 1, conclusion: "看板已上线")],
                chats: ["chat-a"], runs: ["t7"], updatedMS: 1
            )
        ])
        harness.fake.botMemoryResult = BotMemoryPayload(
            projectID: "jijm",
            entries: [
                BotMemoryEntryPayload(id: "m-1", scope: "project", kind: "instruction",
                                      body: "汇报用中文", core: true),
                BotMemoryEntryPayload(id: "m-2", scope: "project", kind: "decision",
                                      body: "看板状态不由模型书写", fact: true)
            ],
            goals: harness.fake.botGoalsResult.goals,
            pending: [BotMemoryPendingPayload(id: "pending-1", kind: "note", body: "提交信息用中文")],
            tombstones: [BotMemoryTombstonePayload(id: "m-old", body: "已被取代")]
        )

        let project = try! XCTUnwrap(harness.model.botProjects.first { $0.projectID == "jijm" })

        await harness.model.loadBotGoals(project)
        let goals = harness.model.botGoalsState(project)
        XCTAssertTrue(goals.loaded)
        XCTAssertNil(goals.error)
        XCTAssertEqual(goals.goals?.goals.first?.title, "上线项目 bot v1")
        XCTAssertEqual(goals.goals?.goals.first?.doneSteps, 1)

        await harness.model.loadBotMemory(project)
        let memory = harness.model.botMemoryState(project)
        XCTAssertTrue(memory.loaded)
        XCTAssertNil(memory.error)
        XCTAssertEqual(memory.memory?.entries.count, 2)
        XCTAssertEqual(
            BotMemorySheet.rows(memory.memory!, filter: .core).map(\.title),
            ["汇报用中文"]
        )
        XCTAssertEqual(
            BotMemorySheet.rows(memory.memory!, filter: .decision).map(\.title),
            ["看板状态不由模型书写"]
        )
        XCTAssertEqual(BotMemorySheet.rows(memory.memory!, filter: .pending).count, 1)
        XCTAssertEqual(BotMemorySheet.rows(memory.memory!, filter: .deleted).count, 1)
        XCTAssertEqual(BotMemorySheet.rows(memory.memory!, filter: .all).count, 5)

        harness.fake.nextBotError = JijmClientError(code: "unsupported", message: nil)
        await harness.model.loadBotGoals(project)
        XCTAssertEqual(harness.model.botGoalsState(project).error, "此操作不受支持")
        // The last successful goals stay cached under the error.
        XCTAssertEqual(harness.model.botGoalsState(project).goals?.goals.count, 1)

        harness.fake.nextBotError = JijmClientError(code: "unknown_project", message: nil)
        await harness.model.loadBotMemory(project)
        XCTAssertEqual(harness.model.botMemoryState(project).error, "这个项目还没有 bot")
    }

    @MainActor
    func testOpenBotChatOpensTheBotConversation() async {
        let harness = BotHarness()
        defer { harness.cleanup() }
        harness.becomeReady()
        harness.pushChats()
        let project = try! XCTUnwrap(harness.model.botProjects.first { $0.projectID == "jijm" })
        await harness.model.openBotChat(project)
        XCTAssertEqual(harness.model.currentChatID, "bot-jijm")
        XCTAssertEqual(harness.fake.openedChats, ["bot-jijm"])
    }

    // MARK: - Phone conversation

    func testBotConversationKeepsOnlyConversationRows() {
        let messages: [ChatMessage] = [
            ChatMessage(id: "date", kind: .date("今天")),
            ChatMessage(id: "user", kind: .user("看板怎么样？")),
            ChatMessage(id: "tool", kind: .tool(summary: "bash", detail: "ls")),
            ChatMessage(id: "bot", kind: .orchestrator("两个等你处理，一个异常。")),
            ChatMessage(id: "run", kind: .runCard(runID: "t7")),
            ChatMessage(id: "system", kind: .system("已停止")),
            ChatMessage(
                id: "approval-pending",
                kind: .approval(command: "rm -rf build", hint: ""),
                permissionState: .pending
            ),
            ChatMessage(
                id: "approval-done",
                kind: .approval(command: "ls", hint: ""),
                permissionState: .allowed
            ),
            ChatMessage(id: "question-pending", kind: .question, permissionState: .pending)
        ]

        let bubbles = BotConversation.bubbles(from: messages)

        // Tool calls, work rows and settled cards never reach the Bot page.
        XCTAssertEqual(bubbles.map(\.id), [
            "date", "user", "bot", "system",
            "approval-pending.pending", "question-pending.pending"
        ])
        guard case .user(let user) = bubbles[1] else {
            return XCTFail("the person message must stay a right-hand bubble")
        }
        XCTAssertEqual(user.id, "user")
        guard case .bot(let bot) = bubbles[2] else {
            return XCTFail("the bot message must stay a left-hand bubble")
        }
        XCTAssertEqual(bot.id, "bot")
        guard case .system(_, let notice) = bubbles[4] else {
            return XCTFail("a pending approval must become a centered notice")
        }
        XCTAssertTrue(notice.contains("审批"))
    }

    func testBotConversationHidesEveryWorkOnlyThread() {
        let bubbles = BotConversation.bubbles(from: [
            ChatMessage(id: "tool", kind: .tool(summary: "bash", detail: "ls")),
            ChatMessage(id: "run", kind: .runCard(runID: "t7"))
        ])
        XCTAssertTrue(bubbles.isEmpty)
    }

    func testBotConversationAvatarsStartEachRun() {
        let messages: [ChatMessage] = [
            ChatMessage(id: "u1", kind: .user("one")),
            ChatMessage(id: "u2", kind: .user("two")),
            ChatMessage(id: "b1", kind: .orchestrator("a")),
            ChatMessage(id: "b2", kind: .orchestrator("b")),
            ChatMessage(id: "s", kind: .system("note")),
            ChatMessage(id: "u3", kind: .user("three"))
        ]

        let bubbles = BotConversation.bubbles(from: messages)
        XCTAssertEqual(BotConversation.avatarSlots(for: bubbles), [
            .user, .userSpace, .bot, .botSpace, .none, .user
        ])
    }

    func testPhoneTabsPutBotFirstAndKeepChatsSelected() {
        XCTAssertEqual(RootTab.allCases, [.bot, .chats, .computer, .settings])
        XCTAssertEqual(
            RootTab.allCases.map(\.accessibilityID),
            ["tab.bot", "tab.chats", "tab.computer", "tab.settings"]
        )
        XCTAssertEqual(RootTab.defaultPhoneSelection, .chats)
    }

    @MainActor
    func testBotConversationSendsThroughTheChatChannel() async {
        let harness = BotHarness()
        defer { harness.cleanup() }
        harness.becomeReady()
        harness.pushChats()
        let project = try! XCTUnwrap(harness.model.botProjects.first { $0.projectID == "jijm" })

        await harness.model.openBotChat(project)
        let sent = await harness.model.send("看板怎么样？", chatID: project.botChatID)

        // The Bot page has no second network path: it reuses chat.open and
        // chat.send against the same bot chat the 对话 tab lists.
        XCTAssertTrue(sent)
        XCTAssertEqual(harness.fake.sent.count, 1)
        XCTAssertEqual(harness.fake.sent.first?.chatID, "bot-jijm")
        XCTAssertEqual(harness.fake.sent.first?.text, "看板怎么样？")
    }

    // MARK: - Bot naming

    @MainActor
    func testBotProjectsCarryBotNameHostNameAndFollowARename() async throws {
        let harness = BotHarness()
        defer { harness.cleanup() }
        let hostID = try XCTUnwrap(harness.fake.pairing?.hostKey)
        try harness.docs.upsertChat(
            id: "bot-jijm", title: "项目经理", projectID: "jijm",
            hostID: hostID, role: "bot"
        )
        harness.becomeReady()
        harness.pushChats(botJijmTitle: "项目经理")
        await harness.model.refresh()

        let project = try XCTUnwrap(
            harness.model.botProjects.first { $0.botChatID == "bot-jijm" }
        )
        XCTAssertEqual(project.botName, "项目经理", "the bot's name is its chat title")
        XCTAssertEqual(project.hostName, "Studio", "the row names the host that owns it")
        XCTAssertEqual(project.hostID, hostID)

        await harness.model.renameBot(project, to: "新名字")

        let renamed = try XCTUnwrap(
            harness.model.botProjects.first { $0.botChatID == "bot-jijm" }
        )
        XCTAssertEqual(renamed.botName, "新名字")
        XCTAssertEqual(harness.fake.botRenameRequests.count, 1)
        XCTAssertEqual(harness.fake.botRenameRequests.first?.chatID, "bot-jijm")
        XCTAssertEqual(harness.fake.botRenameRequests.first?.name, "新名字")
    }

    /// A bot chat without a title never shows a blank name: the project name
    /// stands in until someone renames it.
    @MainActor
    func testBlankBotTitleFallsBackToTheProjectName() {
        let harness = BotHarness()
        defer { harness.cleanup() }
        harness.becomeReady()
        harness.pushChats(botJijmTitle: "  ")

        let project = try! XCTUnwrap(
            harness.model.botProjects.first { $0.botChatID == "bot-jijm" }
        )
        XCTAssertEqual(project.botName, "jijm")
    }

    // MARK: - Helpers

    /// One ready app model with a paired host's chats: two project bots and
    /// two work chats.
    @MainActor
    private final class BotHarness {
        let docsURL: URL
        let docs: LocalDocs
        let fake = FakeJijmClient()
        let model: AppModel

        init() {
            docsURL = FileManager.default.temporaryDirectory
                .appendingPathComponent("jijm-bot-tests-\(UUID().uuidString)", isDirectory: true)
                .appendingPathComponent("docs", isDirectory: true)
            docs = try! LocalDocs(directory: docsURL)
            fake.pairing = JijmPairing(
                deviceID: "phone-1",
                deviceName: "Studio",
                certFingerprint: String(repeating: "ab", count: 32),
                psk: Data(repeating: 1, count: 32),
                port: 47_800,
                hosts: ["127.0.0.1"],
                hostID: "1111111111111111"
            )
            model = AppModel(client: fake, docs: docs)
        }

        func becomeReady() {
            fake.state = .ready
            model.handle(.state(.ready))
        }

        func becomeDisconnected() {
            fake.state = .disconnected
            model.handle(.state(.disconnected))
        }

        func pushChats(botJijmTitle: String = "Bot") {
            model.handle(.chats(ChatsEventPayload(chats: [
                ChatSummaryPayload(
                    id: "bot-jijm", title: botJijmTitle, projectID: "jijm", projectName: "jijm",
                    updatedMS: 1_762_596_000_000, preview: "", status: "idle",
                    role: "bot", botID: "jijm"
                ),
                ChatSummaryPayload(
                    id: "bot-design", title: "Bot", projectID: "design-system",
                    projectName: "design-system", updatedMS: 1_762_595_000_000,
                    preview: "", status: "idle", role: "bot", botID: "design-system"
                ),
                ChatSummaryPayload(
                    id: "chat-run", title: "Refine", projectID: "jijm", projectName: "jijm",
                    updatedMS: 1_762_594_000_000, preview: "", status: "running",
                    role: "work", botID: "jijm"
                )
            ])))
        }

        func cleanup() {
            try? FileManager.default.removeItem(at: docsURL.deletingLastPathComponent())
        }
    }
}

/// Polls one main-actor condition for a short while, for the unpair path which
/// starts its work in a task.
@MainActor
func eventually(
    timeout: TimeInterval = 2,
    _ condition: @MainActor () -> Bool
) async -> Bool {
    let deadline = Date().addingTimeInterval(timeout)
    while Date() < deadline {
        if condition() { return true }
        try? await Task.sleep(nanoseconds: 20_000_000)
    }
    return condition()
}
