import Foundation

/// Host-side seeder for the Bot entry baseline.
///
/// It is compiled against the app's own document sources (DocCore, DocStore,
/// BlobStore, LocalDocs and the JSONValue definition from JijmProtocol), so the
/// files it writes are exactly what the phone app reads: no hand-written
/// snapshot JSON and no changes to LocalDocs to support seeding.
///
/// Usage: `bot-entry-seed <docs-directory> [item-count]`; it wipes that
/// directory, seeds the `bot-perf` conversation (1500 rows by default),
/// reopens it with a fresh LocalDocs and proves the projection before
/// exiting 0.
@main
struct BotEntrySeed {
    static let chatID = "bot-perf"
    static let projectID = "perf-project"

    static func main() throws {
        let itemCount = CommandLine.arguments.count >= 3
            ? (Int(CommandLine.arguments[2]) ?? 1500)
            : 1500
        guard CommandLine.arguments.count >= 2 else {
            FileHandle.standardError.write(Data("usage: bot-entry-seed <docs-directory>\n".utf8))
            exit(2)
        }
        let directory = URL(fileURLWithPath: CommandLine.arguments[1])
        let fileManager = FileManager.default
        try? fileManager.removeItem(at: directory)

        let docs = try LocalDocs(directory: directory)
        seed(docs, itemCount: itemCount)
        try docs.close()

        // Verify by reopening with a new LocalDocs: this is the same read path
        // the app uses on launch, so a bad snapshot fails here, not on the
        // simulator.
        let reopened = try LocalDocs(directory: directory)
        let items = try reopened.loadChatItems(chatID)
        let kinds = Dictionary(grouping: items, by: \.kind).mapValues { $0.count }
        let first = items.first?.id ?? "none"
        let last = items.last?.id ?? "none"
        try reopened.close()

        print("BOTPERF seed docs=\(directory.path) items=\(items.count)"
            + " user=\(kinds["user"] ?? 0) assistant=\(kinds["assistant"] ?? 0)"
            + " tool=\(kinds["tool"] ?? 0) run=\(kinds["run"] ?? 0)"
            + " system=\(kinds["system"] ?? 0)")
        for name in (try? fileManager.contentsOfDirectory(atPath: directory.path).sorted()) ?? [] {
            let path = directory.appendingPathComponent(name).path
            let attributes = try? fileManager.attributesOfItem(atPath: path)
            let size = (attributes?[.size] as? NSNumber)?.intValue ?? -1
            print("BOTPERF seed file name=\(name) bytes=\(size)")
        }
        let lastID = String(format: "item-%05d", itemCount - 1)
        print("BOTPERF seed verified items=\(items.count) first=\(first) last=\(last) expected_last=\(lastID)")

        guard items.count == itemCount, first == "item-00000", last == lastID else {
            FileHandle.standardError.write(Data("seed verification failed\n".utf8))
            exit(1)
        }
    }

    /// The same 1500-row mix the model benchmark seeds: every 20 rows hold
    /// 6 user, 8 assistant, 4 tool, 1 run card and 1 system row, so the counts
    /// are exact (450/600/300/75/75) and the order is deterministic.
    static func seed(_ docs: LocalDocs, itemCount: Int) {
        let base: Int64 = 1_760_000_000_000
        do {
            try docs.upsertProject(
                id: projectID,
                name: "Perf Project",
                path: "/tmp/perf-project",
                hostID: docs.deviceID,
                createdAt: base
            )
            try docs.upsertChat(
                id: chatID,
                title: "Perf Bot",
                projectID: projectID,
                role: "bot",
                createdAt: base,
                updatedAt: base
            )
            try docs.withBatchedWrites {
                for index in 0..<itemCount {
                    let id = String(format: "item-%05d", index)
                    let createdMs = base + Int64(index)
                    switch index % 20 {
                    case 0..<8:
                        try docs.appendChatItem(
                            chatID, id: id, kind: "assistant",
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
                            chatID, id: id, kind: "user",
                            author: "host-device", createdMs: createdMs,
                            text: "继续第 \(index) 项，先看测试结果。"
                        )
                    case 14..<18:
                        try docs.appendChatItem(
                            chatID, id: id, kind: "tool",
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
                            chatID, id: id, kind: "run",
                            author: "host-device", createdMs: createdMs,
                            text: "run \(index)",
                            fields: ["run_id": .string(String(format: "run-%05d", index))]
                        )
                    default:
                        try docs.appendChatItem(
                            chatID, id: id, kind: "system",
                            author: "host-device", createdMs: createdMs,
                            text: "会话已恢复 · 第 \(index) 段"
                        )
                    }
                }
            }
        } catch {
            FileHandle.standardError.write(Data("seed failed: \(error)\n".utf8))
            exit(1)
        }
    }
}
