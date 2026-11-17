import XCTest
@testable import JijmMobile

/// The row label rule from the desktop's `chatUserExecLabel`: while the bound
/// host is away, only a recorded result may claim anything about execution.
final class ChatUserExecLabelTests: XCTestCase {
    func testOfflinePendingRowsWaitForTheHost() {
        for status in [ItemSyncStatus.pendingSync, .queued, .waitingAttachment, .running] {
            XCTAssertEqual(
                ChatUserExecLabel.text(for: status, health: .offline(lastError: nil)),
                "等待 host",
                "\(status) must read as waiting for an offline host"
            )
        }
    }

    func testConnectingPendingRowsSayConnecting() {
        for status in [ItemSyncStatus.pendingSync, .queued, .waitingAttachment, .running] {
            XCTAssertEqual(
                ChatUserExecLabel.text(for: status, health: .connecting(lastError: nil)),
                "连接中",
                "\(status) must read as connecting, not offline"
            )
        }
    }

    func testOfflineKeepsRecordedResults() {
        XCTAssertEqual(
            ChatUserExecLabel.text(for: .done, health: .offline(lastError: nil)),
            "完成"
        )
        XCTAssertEqual(
            ChatUserExecLabel.text(for: .failed, health: .offline(lastError: "boom")),
            "失败"
        )
        XCTAssertEqual(
            ChatUserExecLabel.text(for: .interrupted, health: .offline(lastError: nil)),
            "已中断"
        )
    }

    func testOnlineKeepsEveryExistingLabel() {
        let expected: [(ItemSyncStatus, String)] = [
            (.pendingSync, "待同步"),
            (.queued, "排队中"),
            (.waitingAttachment, "等待附件"),
            (.running, "运行中"),
            (.done, "完成"),
            (.failed, "失败"),
            (.interrupted, "已中断")
        ]
        for (status, label) in expected {
            XCTAssertEqual(
                ChatUserExecLabel.text(for: status, health: .online),
                label,
                "an online host keeps \(status)'s own label"
            )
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
