import XCTest
@testable import JijmMobile

final class PadSessionStateTests: XCTestCase {
    private func chat(id: String, updatedMS: Int64) -> ChatSummary {
        ChatSummary(
            id: id,
            title: id,
            project: "jijm",
            time: "",
            preview: "",
            status: .idle,
            day: .today,
            needsApproval: false,
            updatedMS: updatedMS
        )
    }

    func testResolveCurrentChatPrefersLastThenMostRecentThenNil() {
        let chats = [
            chat(id: "recent", updatedMS: 300),
            chat(id: "last", updatedMS: 100),
        ]

        XCTAssertEqual(
            PadSessionState.resolveCurrentChat(chats: chats, lastChatID: "last"),
            "last",
            "the remembered chat wins while it still exists"
        )
        XCTAssertEqual(
            PadSessionState.resolveCurrentChat(chats: chats, lastChatID: "gone"),
            "recent",
            "a deleted chat falls back to the most recently updated one"
        )
        XCTAssertEqual(
            PadSessionState.resolveCurrentChat(chats: chats, lastChatID: nil),
            "recent",
            "a first launch with no memory picks the most recently updated chat"
        )
        XCTAssertNil(
            PadSessionState.resolveCurrentChat(chats: [], lastChatID: "last"),
            "an empty list resolves to no chat"
        )
    }

    func testPanelTabDefaultsToSketchAndRemembersOthers() {
        XCTAssertEqual(
            PadPanelState.defaultTab, .sketch,
            "the panel opens on the sketch tab on first launch"
        )
        XCTAssertEqual(PadPanelState.tab(from: "sketch"), .sketch)
        XCTAssertEqual(
            PadPanelState.tab(from: "diff"), .diff,
            "an explicit tab choice is remembered"
        )
        XCTAssertEqual(PadPanelState.tab(from: "terminal"), .terminal)
        XCTAssertEqual(PadPanelState.tab(from: "computer"), .computer)
        XCTAssertEqual(
            PadPanelState.tab(from: "chat"), .sketch,
            "the dropped chat tab falls back to the sketch panel"
        )
        XCTAssertEqual(PadPanelState.tab(from: ""), .sketch)
        XCTAssertEqual(
            PadPanelState.tab(from: "nonsense"), .sketch,
            "a damaged stored value never leaves the panel empty"
        )
    }
}
