import XCTest
@testable import JijmMobile

final class SlashCommandsTests: XCTestCase {
    private let commands = [
        ChatCommandPayload(name: "compact", description: "压缩上下文"),
        ChatCommandPayload(name: "review", description: "审查当前改动", argumentHint: "<path>"),
        ChatCommandPayload(name: "skill-x", description: "", aliases: ["sx"])
    ]

    func testQueryOnlyWhileTypingACommand() {
        XCTAssertNil(SlashCommands.query(in: ""))
        XCTAssertNil(SlashCommands.query(in: "hello /compact"))
        XCTAssertEqual(SlashCommands.query(in: "/"), "")
        XCTAssertEqual(SlashCommands.query(in: "/COM"), "com")
        XCTAssertNil(SlashCommands.query(in: "/compact now"))
        XCTAssertNil(SlashCommands.query(in: "/com\npact"))
    }

    func testMatchesNameDescriptionHintAndAlias() {
        XCTAssertEqual(SlashCommands.matches(commands, query: "").map(\.name), commands.map(\.name))
        XCTAssertEqual(SlashCommands.matches(commands, query: "com").map(\.name), ["compact"])
        XCTAssertEqual(SlashCommands.matches(commands, query: "改动").map(\.name), ["review"])
        XCTAssertEqual(SlashCommands.matches(commands, query: "<path>").map(\.name), ["review"])
        XCTAssertEqual(SlashCommands.matches(commands, query: "sx").map(\.name), ["skill-x"])
        XCTAssertEqual(SlashCommands.matches(commands, query: "missing"), [])
    }

    func testInsertionAddsTrailingSpaceAndStripsLeadingSlash() {
        XCTAssertEqual(SlashCommands.insertion(for: commands[0]), "/compact ")
        XCTAssertEqual(SlashCommands.insertion(for: ChatCommandPayload(name: "/review")), "/review ")
    }
}
