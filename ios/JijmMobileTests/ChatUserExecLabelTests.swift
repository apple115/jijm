import XCTest
@testable import JijmMobile

/// The row label rule under a person's own bubble: undelivered work names
/// itself, a retryable result asks for the retry, and live progress stays on
/// the composer's stop pill instead of duplicating itself under the message.
final class ChatUserExecLabelTests: XCTestCase {
    func testOnlyUndeliveredAndRetryableRowsRaiseALine() {
        XCTAssertEqual(ChatUserExecLabel.text(for: .pendingSync, health: .online), "未同步")
        XCTAssertEqual(ChatUserExecLabel.text(for: .failed, health: .online), "需要重试")
        XCTAssertEqual(ChatUserExecLabel.text(for: .interrupted, health: .online), "需要重试")

        for status in [ItemSyncStatus.queued, .waitingAttachment, .running, .done] {
            XCTAssertNil(
                ChatUserExecLabel.text(for: status, health: .online),
                "\(status) must not draw a row while the stop pill owns progress"
            )
        }
    }

    func testAnUndeliveredRowNamesTheHostState() {
        XCTAssertEqual(
            ChatUserExecLabel.text(for: .pendingSync, health: .offline(lastError: nil)),
            "等待 host"
        )
        XCTAssertEqual(
            ChatUserExecLabel.text(for: .pendingSync, health: .connecting(lastError: nil)),
            "连接中"
        )
    }

    func testARecordedFailureKeepsItsRetryWhileTheHostIsAway() {
        for health in [
            ChatHostHealth.offline(lastError: "reset"),
            .connecting(lastError: nil),
            .online
        ] {
            XCTAssertEqual(ChatUserExecLabel.text(for: .failed, health: health), "需要重试")
            XCTAssertEqual(ChatUserExecLabel.text(for: .interrupted, health: health), "需要重试")
        }
    }

    func testNoStatusDrawsNothing() {
        XCTAssertNil(ChatUserExecLabel.text(for: nil, health: .online))
        XCTAssertNil(ChatUserExecLabel.text(for: nil, health: .offline(lastError: "x")))
    }

    func testHealthMapsEveryConnectionState() {
        XCTAssertEqual(ChatHostHealth.from(.ready), .online)
        XCTAssertEqual(ChatHostHealth.from(.connecting), .connecting(lastError: nil))
        XCTAssertEqual(ChatHostHealth.from(.authenticating), .connecting(lastError: nil))
        XCTAssertEqual(ChatHostHealth.from(.reconnecting(attempt: 2)), .connecting(lastError: nil))
        XCTAssertEqual(ChatHostHealth.from(.disconnected), .offline(lastError: nil))
        XCTAssertEqual(ChatHostHealth.from(.unpaired), .offline(lastError: nil))
        XCTAssertEqual(
            ChatHostHealth.from(.failed("handshake timed out")),
            .offline(lastError: "handshake timed out")
        )
        XCTAssertEqual(ChatHostHealth.from(.failed("")), .offline(lastError: nil))
    }

    func testTipsNameTheLastError() {
        XCTAssertNil(ChatUserExecLabel.tip(for: .running, health: .online))
        XCTAssertNil(ChatUserExecLabel.tip(for: .done, health: .offline(lastError: "x")))

        let waiting = ChatUserExecLabel.tip(
            for: .pendingSync,
            health: .offline(lastError: "connection reset")
        )
        XCTAssertEqual(waiting?.contains("离线"), true)
        XCTAssertEqual(waiting?.contains("connection reset"), true)

        let connecting = ChatUserExecLabel.tip(
            for: .queued,
            health: .connecting(lastError: "dial timeout")
        )
        XCTAssertEqual(connecting?.contains("连接"), true)
        XCTAssertEqual(connecting?.contains("dial timeout"), true)
    }
}
