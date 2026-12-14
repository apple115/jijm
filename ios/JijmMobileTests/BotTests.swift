import Foundation
import XCTest
@testable import JijmMobile

/// The project bot's wire payloads and the app model's read-only projection.
/// The wire shape is snake_case and additive, so every test both checks the
/// happy path and proves an omitted field decodes without throwing.
final class BotTests: XCTestCase {
    // MARK: - Wire decoding

    func testOwnershipWireRoundTrip() throws {
        let decoder = JSONDecoder()
        let encoder = JSONEncoder()
        let projects = try decoder.decode(ProjectsEventPayload.self, from: Data("""
        {"projects":[
          {"id":"home","path":"","bot_home":true,"bots":[{"id":"guide","name":"Guide"}]},
          {"id":"repo","owner_home_id":"home","owner_bot_id":"guide"},
          {"id":"old"}
        ]}
        """.utf8))
        let encoded = try XCTUnwrap(JSONSerialization.jsonObject(with: encoder.encode(projects)) as? [String: Any])
        let rows = try XCTUnwrap(encoded["projects"] as? [[String: Any]])
        XCTAssertEqual(rows[0]["bot_home"] as? Bool, true)
        XCTAssertEqual((rows[0]["bots"] as? [[String: String]])?.first?["id"], "guide")
        XCTAssertEqual(rows[1]["owner_home_id"] as? String, "home")
        XCTAssertEqual(rows[1]["owner_bot_id"] as? String, "guide")
        XCTAssertNil(rows[2]["owner_home_id"])

        let work = try decoder.decode(ChatSummaryPayload.self, from: Data("""
        {"id":"task","project_id":"repo","role":"work","bot_id":"guide","parent_chat":"main"}
        """.utf8))
        let chat = try XCTUnwrap(JSONSerialization.jsonObject(with: encoder.encode(work)) as? [String: String])
        XCTAssertEqual(chat["project_id"], "repo")
        XCTAssertEqual(chat["bot_id"], "guide")
        XCTAssertEqual(chat["parent_chat"], "main")
    }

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
    func testCreateBotBeforeProjectAndBeforeFirstSnapshot() async throws {
        let harness = BotHarness()
        defer { harness.cleanup() }
        harness.becomeReady()
        harness.fake.botCreation = { project, name in
            XCTAssertEqual(project, "")
            return BotCreatePayload(botID: "lead", projectID: "home", chatID: "main", name: name)
        }
        let result = await harness.model.createBot(name: "Lead")
        XCTAssertEqual(result?.chatID, "main")
        let bot = try XCTUnwrap(harness.model.botProjects.first)
        XCTAssertEqual(bot.botID, "lead")
        XCTAssertEqual(harness.model.chat(id: "main")?.role, "bot")
        await harness.model.openBotChat(bot)
        XCTAssertEqual(harness.fake.openedChats, ["main"])
        let db = try LocalDocs(directory: harness.docsURL)
        defer { try? db.close() }
        let restored = AppModel(client: harness.fake, docs: db)
        XCTAssertEqual(restored.botProjects.map(\.botChatID), ["main"])
        XCTAssertTrue(restored.projects.isEmpty)
        XCTAssertNil(restored.projectTerminalClient(for: "home"))
        harness.model.handle(.projects(ProjectsEventPayload(projects: [
            ProjectSummaryPayload(id: "home", hostID: "runner", botHome: true, bots: [ProjectBotPayload(id: "lead", name: "Lead")])
        ])))
        XCTAssertEqual(harness.model.botProjects.map(\.id), [bot.id])
        XCTAssertEqual(harness.model.botProjects.first?.hostID, "runner")
        XCTAssertEqual(harness.model.botProjects.first?.botChatID, "main")
    }

    @MainActor
    func testStandaloneBotOpensWithoutAnyRealProject() async throws {
        let harness = BotHarness()
        defer { harness.cleanup() }
        harness.becomeReady()
        harness.model.handle(.projects(try JSONDecoder().decode(ProjectsEventPayload.self, from: Data("""
        {"projects":[{"id":"home","bot_home":true,"path":"","bots":[{"id":"guide","name":"Guide"}]}]}
        """.utf8))))

        let listed = try XCTUnwrap(harness.model.botProjects.first)
        XCTAssertEqual(listed.botName, "Guide")
        XCTAssertTrue(harness.model.projects.isEmpty)
        XCTAssertNil(harness.model.projectTerminalClient(for: "home"))
        XCTAssertEqual(harness.model.filters, [.bots])

        harness.model.handle(.chats(try JSONDecoder().decode(ChatsEventPayload.self, from: Data("""
        {"chats":[{"id":"main","title":"Guide","role":"bot","project_id":"home","bot_id":"guide"}]}
        """.utf8))))
        let bot = try XCTUnwrap(harness.model.botProjects.first)
        XCTAssertEqual(harness.model.botProjects.count, 1)
        XCTAssertEqual(bot.id, listed.id)
        XCTAssertEqual(bot.projectID, "home")
        XCTAssertEqual(bot.botChatID, "main")
        XCTAssertTrue(harness.model.visibleChats(searchText: "", filter: .allChats).isEmpty)
        await harness.model.openBotChat(bot)
        XCTAssertEqual(harness.fake.openedChats, ["main"])
    }

    @MainActor
    func testAssignedProjectsAndWorkChatSurviveCachedProjection() throws {
        let harness = BotHarness()
        defer { harness.cleanup() }
        harness.model.handle(.projects(try JSONDecoder().decode(ProjectsEventPayload.self, from: Data("""
        {"projects":[
          {"id":"home","bot_home":true,"path":"","bots":[{"id":"guide","name":"Guide"}]},
          {"id":"other-home","bot_home":true,"path":"","bots":[{"id":"guide","name":"Other"}]},
          {"id":"one","name":"Alpha","path":"/alpha","owner_home_id":"home","owner_bot_id":"guide"},
          {"id":"two","name":"Beta","path":"/beta","owner_home_id":"home","owner_bot_id":"guide"},
          {"id":"three","name":"Gamma","path":"/gamma","owner_home_id":"other-home","owner_bot_id":"guide"}
        ]}
        """.utf8))))
        harness.model.handle(.chats(try JSONDecoder().decode(ChatsEventPayload.self, from: Data("""
        {"chats":[
          {"id":"main","title":"Guide","role":"bot","project_id":"home","bot_id":"guide"},
          {"id":"other-main","title":"Other","role":"bot","project_id":"other-home","bot_id":"guide","updated_ms":2},
          {"id":"work","title":"Investigate","role":"work","project_id":"two","bot_id":"guide","parent_chat":"main"}
        ]}
        """.utf8))))
        // An older chat frame may omit additive metadata already in the cache.
        harness.model.handle(.chats(ChatsEventPayload(chats: [
            ChatSummaryPayload(id: "work", title: "Investigate", projectID: "two", role: "work"),
            ChatSummaryPayload(id: "main", title: "Guide", projectID: "home", role: "bot"),
            ChatSummaryPayload(id: "other-main", title: "Other", projectID: "other-home", role: "bot")
        ])))
        let reopened = try LocalDocs(directory: harness.docsURL)
        defer { try? reopened.close() }
        for model in [harness.model, AppModel(client: harness.fake, docs: reopened)] {
            XCTAssertEqual(Set(model.projects.map(\.id)), ["one", "two", "three"])
            let bot = try XCTUnwrap(model.visibleBots(searchText: "Beta").first)
            XCTAssertEqual(bot.botChatID, "main")
            let work = try XCTUnwrap(model.chat(id: "work"))
            XCTAssertEqual(work.projectID, "two")
            XCTAssertEqual(work.botID, "guide")
            XCTAssertEqual(model.botSource(for: work)?.botChatID, "main")
            XCTAssertEqual(model.visibleChats(searchText: "", filter: .allChats).map(\.id), ["work"])
        }
    }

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

    // MARK: - Board layout

    func testBoardSectionsOrderAnomalyBeforeDoneAndHideEmptyGroups() {
        let board = BotBoardPayload(projectID: "jijm", groups: [
            BotBoardGroupPayload(key: "running", title: "进行中", rows: [
                BotBoardRowPayload(chatID: "run-1", title: "Refine", status: "进行中", lastActivityMS: 400)
            ]),
            BotBoardGroupPayload(key: "waiting", title: "等你", rows: []),
            BotBoardGroupPayload(key: "done", title: "完成", rows: [
                BotBoardRowPayload(chatID: "done-1", title: "Ship", status: "完成", lastActivityMS: 200)
            ]),
            BotBoardGroupPayload(key: "anomaly", title: "异常", rows: [
                BotBoardRowPayload(chatID: "bad-1", title: "Deploy", status: "异常：worker 退出码 1", lastActivityMS: 300),
                BotBoardRowPayload(chatID: "bad-2", title: "Sync", status: "异常：快照解析失败", lastActivityMS: 100)
            ])
        ])

        let sections = BotBoardSectionPlan.sections(board, showAllDone: false)
        XCTAssertEqual(sections.map(\.key), ["running", "anomaly", "done"])
        XCTAssertEqual(sections.map(\.title), ["进行中", "异常", "完成"])
        XCTAssertEqual(sections.map(\.totalCount), [1, 2, 1])
        XCTAssertFalse(sections.contains { $0.showsToggle })
    }

    func testBoardSectionsKeepTheFullOrderWithEveryGroupFilled() {
        let board = BotBoardPayload(projectID: "jijm", groups: [
            BotBoardGroupPayload(key: "done", title: "完成", rows: [
                BotBoardRowPayload(chatID: "done-1", title: "Ship", status: "完成", lastActivityMS: 100)
            ]),
            BotBoardGroupPayload(key: "waiting", title: "等你", rows: [
                BotBoardRowPayload(chatID: "wait-1", title: "Approve", status: "等你批准", lastActivityMS: 200)
            ]),
            BotBoardGroupPayload(key: "anomaly", title: "异常", rows: [
                BotBoardRowPayload(chatID: "bad-1", title: "Deploy", status: "异常：worker 退出码 1", lastActivityMS: 300)
            ]),
            BotBoardGroupPayload(key: "running", title: "进行中", rows: [
                BotBoardRowPayload(chatID: "run-1", title: "Refine", status: "进行中", lastActivityMS: 400)
            ])
        ])

        let sections = BotBoardSectionPlan.sections(board, showAllDone: false)
        XCTAssertEqual(sections.map(\.key), ["running", "anomaly", "waiting", "done"])
    }

    func testBoardDoneGroupCapsAtFiveUntilExpanded() {
        let rows = (0..<26).map { index in
            BotBoardRowPayload(
                chatID: "done-\(index)",
                title: "完成 \(index)",
                status: "完成",
                lastActivityMS: Int64(1000 - index)
            )
        }
        let board = BotBoardPayload(projectID: "jijm", groups: [
            BotBoardGroupPayload(key: "done", title: "完成", rows: Array(rows.reversed()))
        ])

        let collapsed = BotBoardSectionPlan.sections(board, showAllDone: false)
        XCTAssertEqual(collapsed.count, 1)
        XCTAssertEqual(collapsed[0].totalCount, 26)
        XCTAssertEqual(collapsed[0].rows.count, 5)
        XCTAssertEqual(collapsed[0].hiddenCount, 21)
        XCTAssertEqual(collapsed[0].rows.map(\.chatID), ["done-0", "done-1", "done-2", "done-3", "done-4"])
        XCTAssertTrue(collapsed[0].showsToggle)

        let expanded = BotBoardSectionPlan.sections(board, showAllDone: true)
        XCTAssertEqual(expanded[0].rows.count, 26)
        XCTAssertEqual(expanded[0].hiddenCount, 0)
        XCTAssertEqual(expanded[0].totalCount, 26)
        XCTAssertTrue(expanded[0].showsToggle)
    }

    func testBoardRelativeUsesMonthDayFromSevenDays() {
        var calendar = Calendar(identifier: .gregorian)
        calendar.timeZone = .current
        let now = try! XCTUnwrap(calendar.date(from: DateComponents(year: 2026, month: 11, day: 28, hour: 12)))
        func at(days: Int = 0, hours: Int = 0, minutes: Int = 0) -> Int64 {
            let date = calendar.date(
                byAdding: DateComponents(day: -days, hour: -hours, minute: -minutes),
                to: now
            )!
            return Int64(date.timeIntervalSince1970 * 1000)
        }

        XCTAssertEqual(BotPresentation.relative(at(minutes: 2), now: now), "2 分钟前")
        XCTAssertEqual(BotPresentation.relative(at(hours: 14), now: now), "14 小时前")
        XCTAssertEqual(BotPresentation.relative(at(days: 1), now: now), "1 天前")
        XCTAssertEqual(BotPresentation.relative(at(days: 5), now: now), "5 天前")
        XCTAssertEqual(BotPresentation.relative(at(days: 6), now: now), "6 天前")
        XCTAssertEqual(BotPresentation.relative(at(days: 7), now: now), "11月21日")
        XCTAssertEqual(BotPresentation.relative(at(days: 30), now: now), "10月29日")
        XCTAssertEqual(BotPresentation.relative(0, now: now), "")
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

    func testPhoneRoutesCarryBotPagesAndSettings() {
        XCTAssertEqual(AppRoute.bot("host\u{1F}project"), .bot("host\u{1F}project"))
        XCTAssertNotEqual(AppRoute.bot("a"), AppRoute.bot("b"))
        XCTAssertNotEqual(AppRoute.settings, AppRoute.chat("a"))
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
        XCTAssertEqual(harness.model.messages(for: project.botChatID).first?.itemStatus, .pendingSync)

        await harness.model.awaitPendingFlush()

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

    // MARK: - Bot thread projection

    /// The combined row type cannot drift: every row carries the bubble it
    /// draws and the slot the bubble projection assigned it.
    @MainActor
    func testBotConversationRowsKeepBubblesAndAvatarSlotsTogether() throws {
        let env = try makeRestoredBotThread([
            "assistant", "assistant", "user", "system", "tool", "assistant", "user"
        ])
        defer { env.cleanup() }

        let messages = env.model.messages(for: Self.threadChatID)
        let bubbles = BotConversation.bubbles(from: messages)
        let slots = BotConversation.avatarSlots(for: bubbles)
        let rows = BotConversation.rows(from: messages)

        XCTAssertEqual(rows.count, bubbles.count)
        XCTAssertEqual(rows.map(\.id), bubbles.map(\.id))
        XCTAssertEqual(rows.map(\.bubble), bubbles)
        XCTAssertEqual(rows.map(\.avatar), slots)
        // Assistant, assistant, user, system, assistant, user: the tool row
        // stays out and the second assistant keeps an empty slot.
        XCTAssertEqual(rows.map(\.avatar), [.bot, .botSpace, .user, .none, .bot, .user])
    }

    /// The window math: the newest page is always rendered, the hidden count is
    /// what the quiet top button names, and a reveal adds exactly one page.
    func testBotThreadWindowKeepsTheNewestPageAndCountsHiddenRows() {
        func rows(_ count: Int) -> [BotRow] {
            (0..<count).map { index in
                BotRow(
                    bubble: .system(id: "s-\(index)", text: "第 \(index) 行"),
                    avatar: .none
                )
            }
        }

        let empty = BotThreadWindow(rows: [])
        XCTAssertEqual(empty.visibleCount, 0)
        XCTAssertEqual(empty.visible.count, 0)
        XCTAssertEqual(empty.hiddenCount, 0)
        XCTAssertFalse(empty.canShowEarlier)

        // A short thread renders whole and hides nothing.
        let short = BotThreadWindow(rows: rows(59))
        XCTAssertEqual(short.visibleCount, 59)
        XCTAssertEqual(short.hiddenCount, 0)
        XCTAssertFalse(short.canShowEarlier)
        XCTAssertEqual(short.visible.first?.id, "s-0")
        XCTAssertEqual(short.visible.last?.id, "s-58")

        // Exactly one page still hides nothing; one row more hides exactly one.
        XCTAssertEqual(BotThreadWindow(rows: rows(60)).hiddenCount, 0)
        let overOne = BotThreadWindow(rows: rows(61))
        XCTAssertEqual(overOne.visibleCount, 60)
        XCTAssertEqual(overOne.hiddenCount, 1)
        XCTAssertTrue(overOne.canShowEarlier)
        XCTAssertEqual(overOne.visible.first?.id, "s-1")
        XCTAssertEqual(overOne.visible.last?.id, "s-60")

        // Each reveal adds a page and shrinks the hidden count by one page.
        let long = BotThreadWindow(rows: rows(150))
        XCTAssertEqual(long.visibleCount, 60)
        XCTAssertEqual(long.hiddenCount, 90)
        let once = long.revealedMore
        XCTAssertEqual(once.earlierCount, 60)
        XCTAssertEqual(once.visibleCount, 120)
        XCTAssertEqual(once.hiddenCount, 30)
        XCTAssertEqual(once.visible.first?.id, "s-30")
        let twice = once.revealedMore
        XCTAssertEqual(twice.visibleCount, 150)
        XCTAssertEqual(twice.hiddenCount, 0)
        XCTAssertEqual(twice.visible.first?.id, "s-0")
        XCTAssertEqual(twice.visible.last?.id, "s-149")

        // Revealing past the top cannot show more than the thread holds.
        let beyond = twice.revealedMore
        XCTAssertEqual(beyond.visibleCount, 150)
        XCTAssertEqual(beyond.hiddenCount, 0)
        XCTAssertFalse(beyond.canShowEarlier)
    }

    /// The Bot rows are memoized per authoritative revision: repeated body
    /// reads build once, and a published append rebuilds once.
    @MainActor
    func testBotThreadRowsBuildOnceAndRebuildAfterAPublishedAppend() throws {
        let env = try makeRestoredBotThread(["assistant", "user", "assistant"])
        defer { env.cleanup() }
        let chatID = Self.threadChatID

        // Hydrate synchronously so the first projection the test reads is the
        // document load it controls, not a race with the launch prewarm.
        _ = env.model.messages(for: chatID)
        let first = env.model.botThreadRows(for: chatID)
        XCTAssertEqual(first.count, 3)
        XCTAssertEqual(env.model.botThreadRowBuilds[chatID], 1)

        for _ in 0..<5 {
            _ = env.model.botThreadRows(for: chatID)
        }
        XCTAssertEqual(env.model.botThreadRowBuilds[chatID], 1, "repeated body reads reuse the memo")

        env.model.handle(.chat(ChatEventPayload(chatID: chatID, items: [
            ChatItemPayload(id: "item-0", kind: "assistant", text: "第 0 行"),
            ChatItemPayload(id: "item-1", kind: "user", text: "第 1 行"),
            ChatItemPayload(id: "item-2", kind: "assistant", text: "第 2 行"),
            ChatItemPayload(id: "item-3", kind: "assistant", text: "第 3 行")
        ])))

        let rebuilt = env.model.botThreadRows(for: chatID)
        XCTAssertEqual(rebuilt.count, 4)
        XCTAssertEqual(rebuilt.last?.id, "item-3")
        XCTAssertEqual(env.model.botThreadRowBuilds[chatID], 2)
        _ = env.model.botThreadRows(for: chatID)
        XCTAssertEqual(env.model.botThreadRowBuilds[chatID], 2)
    }

    /// The launch prewarm is the only loader: rows read empty first, then the
    /// seeded document publishes without any tap or synchronous `messages`.
    @MainActor
    func testPrewarmPublishesTheRestoredBotThreadWithoutATap() async throws {
        let env = try makeRestoredBotThread(["assistant", "user", "assistant", "tool"])
        defer { env.cleanup() }
        let chatID = Self.threadChatID

        // No suspension yet, so the detached read cannot have completed.
        XCTAssertTrue(env.model.isThreadPrewarming(chatID))
        XCTAssertTrue(env.model.botThreadRows(for: chatID).isEmpty)

        let published = await eventually {
            !env.model.botThreadRows(for: chatID).isEmpty
        }
        XCTAssertTrue(published)
        XCTAssertFalse(env.model.isThreadPrewarming(chatID))

        let rows = env.model.botThreadRows(for: chatID)
        // The tool row never reaches the Bot view; the rest keep document order.
        XCTAssertEqual(rows.map(\.id), ["item-0", "item-1", "item-2"])
        XCTAssertEqual(rows.map(\.avatar), [.bot, .user, .bot])
    }

    // MARK: - Helpers

    /// Bumped when a test needs a chat id other than the harness default.
    private static let threadChatID = "bot-thread"

    /// One restored bot conversation: a bot chat in the workspace plus rows in
    /// its chat document, written with the app's own document model. Creating
    /// the model from it is what a relaunch does, launch prewarm included.
    @MainActor
    private func makeRestoredBotThread(
        _ kinds: [String]
    ) throws -> RestoredBotThread {
        let root = FileManager.default.temporaryDirectory
            .appendingPathComponent("jijm-bot-thread-\(UUID().uuidString)", isDirectory: true)
        let docs = try LocalDocs(directory: root.appendingPathComponent("docs", isDirectory: true))
        try docs.upsertProject(id: "jijm", name: "jijm", path: "/tmp/jijm", hostID: docs.deviceID, createdAt: 1)
        try docs.upsertChat(
            id: Self.threadChatID, title: "Bot", projectID: "jijm",
            role: "bot", createdAt: 1, updatedAt: 1
        )
        for (index, kind) in kinds.enumerated() {
            try docs.appendChatItem(
                Self.threadChatID, id: "item-\(index)", kind: kind,
                author: "host-device", createdMs: 1_760_000_000_000 + Int64(index),
                text: "第 \(index) 行"
            )
        }
        return RestoredBotThread(
            root: root, docs: docs, model: AppModel(client: FakeJijmClient(), docs: docs)
        )
    }

    private struct RestoredBotThread {
        let root: URL
        let docs: LocalDocs
        let model: AppModel

        func cleanup() {
            try? docs.close()
            try? FileManager.default.removeItem(at: root)
        }
    }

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
