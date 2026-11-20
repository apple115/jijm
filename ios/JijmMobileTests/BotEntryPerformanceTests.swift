import Foundation
import XCTest
@testable import JijmMobile

/// Baseline measurements for the phone Bot tab's entry path.
///
/// These are reported, not asserted tightly: the test proves the seeded thread
/// projects to the expected shape, then prints one `BOTPERF model` line per
/// measurement (best and median of several rounds). The numbers answer "how
/// expensive is each step of tapping Bot?" at the model level, without a
/// simulator: the document load, the row-to-message mapping, the first and
/// repeated `messages(for:)`, the bubble projection, the avatar slots, and the
/// body's current three-bubble-pass composition.
///
/// Nothing here changes production code; it only calls the same model methods
/// the view calls.
final class BotEntryPerformanceTests: XCTestCase {
    private static let chatID = "bot-perf"
    private static let projectID = "perf-project"
    private static let itemCount = 1500

    // MARK: - Seeding

    /// A 1500-row bot conversation with the mix the brief asks for:
    /// 30% user, 40% assistant, 20% tool, 5% run cards, 5% system rows.
    /// Every 20 consecutive rows hold 6 user, 8 assistant, 4 tool, 1 run and
    /// 1 system row, so the counts are exact and the order deterministic.
    private func seedBotThread(_ docs: LocalDocs) throws {
        let base: Int64 = 1_760_000_000_000
        try docs.upsertProject(
            id: Self.projectID,
            name: "Perf Project",
            path: "/tmp/perf-project",
            hostID: docs.deviceID,
            createdAt: base
        )
        try docs.upsertChat(
            id: Self.chatID,
            title: "Perf Bot",
            projectID: Self.projectID,
            role: "bot",
            createdAt: base,
            updatedAt: base
        )
        try docs.withBatchedWrites {
            for index in 0..<Self.itemCount {
                let id = String(format: "item-%05d", index)
                let createdMs = base + Int64(index)
                let slot = index % 20
                switch slot {
                case 0..<8:
                    // Assistant: multi-line Markdown-ish prose.
                    try docs.appendChatItem(
                        Self.chatID, id: id, kind: "assistant",
                        author: "host-device", createdMs: createdMs,
                        text: """
                        ## 第 \(index) 轮
                        - 已读取 `Perf Project` 的工作区
                        - 下一步：运行测试并汇总结果

                        ```bash
                        npm test -- --runInBand # pass \(index)
                        ```
                        """
                    )
                case 8..<14:
                    try docs.appendChatItem(
                        Self.chatID, id: id, kind: "user",
                        author: "host-device", createdMs: createdMs,
                        text: "继续第 \(index) 项，先看测试结果。"
                    )
                case 14..<18:
                    try docs.appendChatItem(
                        Self.chatID, id: id, kind: "tool",
                        author: "host-device", createdMs: createdMs,
                        text: "npm test -- --runInBand",
                        fields: [
                            "tool_name": .string("bash"),
                            "tool_summary": .string("bash · npm test #\(index)"),
                            "tool_detail": .string("npm test -- --runInBand"),
                            "tool_done": .bool(true),
                            "tool_ok": .bool(true),
                        ]
                    )
                case 18:
                    try docs.appendChatItem(
                        Self.chatID, id: id, kind: "run",
                        author: "host-device", createdMs: createdMs,
                        text: "run \(index)",
                        fields: ["run_id": .string(String(format: "run-%05d", index))]
                    )
                default:
                    try docs.appendChatItem(
                        Self.chatID, id: id, kind: "system",
                        author: "host-device", createdMs: createdMs,
                        text: "会话已恢复 · 第 \(index) 段"
                    )
                }
            }
        }
    }

    private func makeSeededEnvironment() throws -> (root: URL, directory: URL, docs: LocalDocs) {
        let root = FileManager.default.temporaryDirectory
            .appendingPathComponent("jijm-botperf-\(UUID().uuidString)", isDirectory: true)
        let directory = root.appendingPathComponent("docs", isDirectory: true)
        let docs = try LocalDocs(directory: directory)
        try seedBotThread(docs)
        return (root, directory, docs)
    }

    // MARK: - Shape

    @MainActor
    func testSeededBotThreadProjectsToExpectedShape() throws {
        let env = try makeSeededEnvironment()
        defer {
            try? env.docs.close()
            try? FileManager.default.removeItem(at: env.root)
        }

        let items = try env.docs.loadChatItems(Self.chatID)
        XCTAssertEqual(items.count, Self.itemCount)
        XCTAssertEqual(items.filter { $0.kind == "user" }.count, 450)
        XCTAssertEqual(items.filter { $0.kind == "assistant" }.count, 600)
        XCTAssertEqual(items.filter { $0.kind == "tool" }.count, 300)
        XCTAssertEqual(items.filter { $0.kind == "run" }.count, 75)
        XCTAssertEqual(items.filter { $0.kind == "system" }.count, 75)
        // Ordered by HLC, which the seed increases with the index.
        XCTAssertEqual(items.first?.id, "item-00000")
        XCTAssertEqual(items.last?.id, "item-01499")

        let model = AppModel(client: FakeJijmClient(), docs: env.docs)
        let messages = model.messages(for: Self.chatID)
        XCTAssertEqual(messages.count, Self.itemCount)

        let bubbles = BotConversation.bubbles(from: messages)
        // 450 user + 600 assistant + 75 system; tool and run cards stay out.
        XCTAssertEqual(bubbles.count, 1125)
        XCTAssertEqual(BotConversation.avatarSlots(for: bubbles).count, 1125)
        // The seeded workspace row is what makes the Bot tab pick this chat.
        XCTAssertEqual(model.botProjects.first?.botChatID, Self.chatID)
    }

    // MARK: - Timings

    @MainActor
    func testBotEntryCosts() throws {
        let env = try makeSeededEnvironment()
        defer {
            try? env.docs.close()
            try? FileManager.default.removeItem(at: env.root)
        }
        let directory = env.directory
        let docs = env.docs
        let chatID = Self.chatID

        // 1. Cold document: a new LocalDocs opens the directory from disk.
        // `close()` saves snapshots, so it runs outside every timed span.
        var coldDocs: [Double] = []
        var coldOpen: [Double] = []
        var coldLoad: [Double] = []
        for _ in 0..<7 {
            let start = ProcessInfo.processInfo.systemUptime
            let opened = try LocalDocs(directory: directory)
            _ = try opened.loadChatItems(chatID)
            coldDocs.append((ProcessInfo.processInfo.systemUptime - start) * 1000)
            try? opened.close()
        }
        for _ in 0..<7 {
            let start = ProcessInfo.processInfo.systemUptime
            let opened = try LocalDocs(directory: directory)
            coldOpen.append((ProcessInfo.processInfo.systemUptime - start) * 1000)
            try? opened.close()
        }
        for _ in 0..<7 {
            let opened = try LocalDocs(directory: directory)
            let start = ProcessInfo.processInfo.systemUptime
            _ = try opened.loadChatItems(chatID)
            coldLoad.append((ProcessInfo.processInfo.systemUptime - start) * 1000)
            try? opened.close()
        }
        printTiming(
            "cold_open_plus_loadChatItems", Timing(samples: coldDocs),
            extra: ["items": "\(Self.itemCount)", "includes": "LocalDocs.init"]
        )
        printTiming("cold_open_only", Timing(samples: coldOpen), extra: ["includes": "workspace+chat snapshots"])
        printTiming("cold_loadChatItems", Timing(samples: coldLoad), extra: ["items": "\(Self.itemCount)"])

        // 2. Warm: one open document, repeated loads.
        _ = try docs.loadChatItems(chatID)
        let warmLoad = try measureRounds(21) {
            _ = try docs.loadChatItems(chatID)
        }
        printTiming("warm_loadChatItems", warmLoad, extra: ["items": "\(Self.itemCount)"])

        // 3. First messages(for:) on a fresh AppModel, then repeats. The
        // document is already open (as it is in the app: AppModel restores its
        // chat list from docs at launch), so this is the mapping cost.
        var firstMessages: [Double] = []
        var modelInits: [Double] = []
        for _ in 0..<7 {
            let initStart = ProcessInfo.processInfo.systemUptime
            let model = AppModel(client: FakeJijmClient(), docs: docs)
            modelInits.append((ProcessInfo.processInfo.systemUptime - initStart) * 1000)
            let start = ProcessInfo.processInfo.systemUptime
            let messages = model.messages(for: chatID)
            firstMessages.append((ProcessInfo.processInfo.systemUptime - start) * 1000)
            XCTAssertEqual(messages.count, Self.itemCount)
        }
        printTiming("appmodel_init", Timing(samples: modelInits), extra: ["includes": "restoreFromDocs previews"])
        printTiming("first_messages", Timing(samples: firstMessages), extra: ["items": "\(Self.itemCount)"])

        let model = AppModel(client: FakeJijmClient(), docs: docs)
        let messages = model.messages(for: chatID)
        XCTAssertEqual(messages.count, Self.itemCount)
        // One repeated lookup is below the clock's resolution, so time a batch
        // and report the per-call cost.
        let repeatBatch = 200
        let repeatMessages = try measureRounds(21) {
            for _ in 0..<repeatBatch { _ = model.messages(for: chatID) }
        }
        // One lookup is ~0.2us here, far below the clock's ~1us resolution in
        // the best round, so report microseconds per call from the batch total.
        print(String(
            format: "BOTPERF model repeat_messages_us_per_call best_us=%.3f median_us=%.3f rounds=%d calls_per_round=%d items=%d",
            repeatMessages.best / Double(repeatBatch) * 1000,
            repeatMessages.median / Double(repeatBatch) * 1000,
            repeatMessages.rounds,
            repeatBatch,
            Self.itemCount
        ))

        // 4. The projections the view runs on every body pass.
        let bubblesOnce = try measureRounds(21) {
            _ = BotConversation.bubbles(from: messages)
        }
        printTiming("bubbles_once", bubblesOnce, extra: ["messages": "\(messages.count)", "bubbles": "1125"])

        let bubbles = BotConversation.bubbles(from: messages)
        XCTAssertEqual(bubbles.count, 1125)
        let slotsOnce = try measureRounds(21) {
            _ = BotConversation.avatarSlots(for: bubbles)
        }
        printTiming("avatarSlots_once", slotsOnce, extra: ["bubbles": "\(bubbles.count)"])

        // 5. The thread body as it is written today: `bubbles` for the slots,
        // `bubbles` again for the ForEach, `avatarSlots`, `Array(enumerated)`,
        // and the third `bubbles` read from `.onChange(of: bubbles.count)`.
        let threePass = try measureRounds(21) {
            let first = BotConversation.bubbles(from: messages)
            _ = BotConversation.avatarSlots(for: first)
            let second = BotConversation.bubbles(from: messages)
            _ = Array(second.enumerated())
            _ = BotConversation.bubbles(from: messages).count
        }
        printTiming(
            "body_three_pass", threePass,
            extra: [
                "bubbles_passes": "3",
                "avatarSlots_passes": "1",
                "enumerated_array": "1",
                "messages": "\(messages.count)",
            ]
        )
    }

    // MARK: - Helpers

    private struct Timing {
        var samples: [Double]

        var best: Double { samples.min() ?? 0 }
        var median: Double {
            let sorted = samples.sorted()
            guard !sorted.isEmpty else { return 0 }
            let middle = sorted.count / 2
            if sorted.count % 2 == 0 {
                return (sorted[middle - 1] + sorted[middle]) / 2
            }
            return sorted[middle]
        }
        var rounds: Int { samples.count }
    }

    private func measureRounds(_ rounds: Int, _ body: () throws -> Void) rethrows -> Timing {
        var samples: [Double] = []
        samples.reserveCapacity(rounds)
        for _ in 0..<rounds {
            let start = ProcessInfo.processInfo.systemUptime
            try body()
            samples.append((ProcessInfo.processInfo.systemUptime - start) * 1000)
        }
        return Timing(samples: samples)
    }

    /// One parseable line per measurement: best and median milliseconds.
    private func printTiming(_ name: String, _ timing: Timing, extra: [String: String] = [:]) {
        var line = String(
            format: "BOTPERF model %@ best_ms=%.3f median_ms=%.3f rounds=%d",
            name, timing.best, timing.median, timing.rounds
        )
        for key in extra.keys.sorted() {
            line += " \(key)=\(extra[key] ?? "")"
        }
        print(line)
    }
}
