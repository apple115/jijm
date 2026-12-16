import Foundation
import XCTest
@testable import JijmMobile

@MainActor
final class TerminalSessionTests: XCTestCase {
    private var directory: URL!

    override func setUp() async throws {
        directory = FileManager.default.temporaryDirectory
            .appendingPathComponent("jijm-terminal-tests-\(UUID().uuidString)", isDirectory: true)
    }

    override func tearDown() async throws {
        try? FileManager.default.removeItem(at: directory)
    }

    private func makeDocs() throws -> LocalDocs {
        try LocalDocs(directory: directory)
    }

    private func pairing(host: String, device: String, name: String, workspace: String) -> JijmPairing {
        JijmPairing(
            deviceID: device,
            deviceName: name,
            certFingerprint: String(repeating: "ab", count: 32),
            psk: Data(repeating: 0x11, count: 32),
            port: 47800,
            hosts: ["192.168.1.20"],
            workspaceID: workspace,
            hostID: host,
            kind: "macos"
        )
    }

    // MARK: - TerminalInputQueue

    func testInputQueuePreservesFIFOAndCoalescesBursts() async {
        var sentBatches: [Data] = []
        var firstSendGate: CheckedContinuation<Void, Never>?
        var sendCount = 0

        let queue = TerminalInputQueue { batch in
            sendCount += 1
            if sendCount == 1 {
                await withCheckedContinuation { continuation in
                    firstSendGate = continuation
                }
            }
            sentBatches.append(batch)
        }

        queue.enqueue(Data("0".utf8))
        await Task.yield()
        XCTAssertNotNil(firstSendGate)

        // Burst while the first write is suspended: must coalesce in exact FIFO order.
        queue.enqueue(Data([0x7f, 0x7f]))
        queue.enqueue(Data("hi".utf8))
        queue.enqueue(Data("\r".utf8))

        firstSendGate?.resume()
        firstSendGate = nil

        for _ in 0..<40 where sentBatches.count < 2 {
            try? await Task.sleep(nanoseconds: 5_000_000)
        }

        XCTAssertEqual(sentBatches.count, 2)
        XCTAssertEqual(sentBatches[0], Data("0".utf8))
        XCTAssertEqual(sentBatches[1], Data([0x7f, 0x7f]) + Data("hi\r".utf8))
    }

    func testInputQueueResetDropsPendingAndAllowsSubsequentSends() async {
        var sentBatches: [Data] = []
        var firstSendGate: CheckedContinuation<Void, Never>?
        var sendCount = 0

        let queue = TerminalInputQueue { batch in
            sendCount += 1
            if sendCount == 1 {
                await withCheckedContinuation { continuation in
                    firstSendGate = continuation
                }
            }
            sentBatches.append(batch)
        }

        queue.enqueue(Data("first".utf8))
        await Task.yield()
        XCTAssertNotNil(firstSendGate)

        queue.enqueue(Data("stale".utf8))
        queue.reset()

        firstSendGate?.resume()
        firstSendGate = nil
        await Task.yield()

        queue.enqueue(Data("fresh".utf8))
        for _ in 0..<40 where !sentBatches.contains(Data("fresh".utf8)) {
            try? await Task.sleep(nanoseconds: 5_000_000)
        }

        XCTAssertFalse(sentBatches.contains(Data("stale".utf8)))
        XCTAssertEqual(sentBatches.last, Data("fresh".utf8))
    }

    // MARK: - TerminalFontSizing

    func testFontSizingClampsAndQuantizes() {
        XCTAssertEqual(TerminalFontSizing.clamp(4.0), TerminalFontSizing.minSize)
        XCTAssertEqual(TerminalFontSizing.clamp(30.0), TerminalFontSizing.maxSize)
        XCTAssertEqual(TerminalFontSizing.clamp(10.26), 10.5)
        XCTAssertEqual(TerminalFontSizing.clamp(10.24), 10.0)
    }

    func testFitSizeFloorsToHalfPointAndClamps() {
        XCTAssertEqual(
            TerminalFontSizing.fitSize(serverCols: 80, currentCols: 60, currentFontSize: 12.0),
            9.0
        )
        // Fractional value 11.5 * 55 / 80 = 7.90625 -> floored to 0.5 step = 7.5
        XCTAssertEqual(
            TerminalFontSizing.fitSize(serverCols: 80, currentCols: 55, currentFontSize: 11.5),
            7.5
        )
        XCTAssertEqual(
            TerminalFontSizing.fitSize(serverCols: 160, currentCols: 50, currentFontSize: 11.5),
            TerminalFontSizing.minSize
        )
    }

    // MARK: - VTerminalController

    func testWaitForInitialGridSizeResumesOnNoteGridSize() async {
        let controller = VTerminalController()
        let waiter = Task { @MainActor in
            await controller.waitForInitialGridSize(timeoutNanoseconds: 2_000_000_000)
        }
        await Task.yield()
        controller.noteGridSize(cols: 62, rows: 34)
        let resolved = await waiter.value
        XCTAssertEqual(resolved.cols, 62)
        XCTAssertEqual(resolved.rows, 34)
        XCTAssertTrue(controller.hasLaidOutSize)

        // Subsequent calls return immediately once laid out.
        let immediate = await controller.waitForInitialGridSize(timeoutNanoseconds: 10_000_000)
        XCTAssertEqual(immediate.cols, 62)
        XCTAssertEqual(immediate.rows, 34)
    }

    func testServerSizeMismatchTracksAndClearsOnReset() {
        let controller = VTerminalController()
        controller.noteGridSize(cols: 60, rows: 30)
        XCTAssertFalse(controller.hasServerSizeMismatch)

        controller.noteServerGridSize(cols: 60, rows: 30)
        XCTAssertFalse(controller.hasServerSizeMismatch)

        // The keyboard only changes the local row count. A row-only
        // difference must not show the layout-changing banner, or showing it
        // shrinks the terminal to the other row count and loops forever.
        controller.noteServerGridSize(cols: 60, rows: 24)
        XCTAssertFalse(controller.hasServerSizeMismatch)

        controller.noteServerGridSize(cols: 120, rows: 30)
        XCTAssertTrue(controller.hasServerSizeMismatch)

        controller.reset()
        XCTAssertNil(controller.serverGridSize)
        XCTAssertFalse(controller.hasServerSizeMismatch)
    }

    // MARK: - AppModel attach outcomes, multi-host isolation, and ready epochs

    func testAttachChatTerminalDistinguishesUnsupportedFromTransientFailures() async throws {
        let docs = try makeDocs()
        let client = FakeJijmClient()
        let model = AppModel(client: client, docs: docs)

        // Offline -> failed (never unsupported)
        let offline = await model.attachChatTerminal(chatID: "c1", address: "t1", cols: 60, rows: 30) { _ in }
        XCTAssertEqual(offline, .failed("主机未连接"))

        model.handle(.state(.ready))
        XCTAssertEqual(model.chatHostReadyEpoch(for: "c1"), 1)

        // Timeout -> transient .failed
        client.nextTerminalAttachError = .timeout
        let timedOut = await model.attachChatTerminal(chatID: "c1", address: "t1", cols: 60, rows: 30) { _ in }
        XCTAssertEqual(timedOut, .failed("Mac 响应超时"))

        // Explicit unsupported -> .unsupported
        client.nextTerminalAttachError = JijmClientError(code: "unsupported", message: "no vt")
        let unsupported = await model.attachChatTerminal(chatID: "c1", address: "t1", cols: 60, rows: 30) { _ in }
        XCTAssertEqual(unsupported, .unsupported)

        // Success -> .attached
        client.terminalAttachResult = TerminalAttachPayload(cols: 60, rows: 30)
        let attached = await model.attachChatTerminal(chatID: "c1", address: "t1", cols: 60, rows: 30) { _ in }
        XCTAssertEqual(attached, .attached(TerminalAttachPayload(cols: 60, rows: 30)))
    }

    func testAttachShellDistinguishesUnsupportedFromTransientFailures() async throws {
        let docs = try makeDocs()
        let client = FakeJijmClient()
        let model = AppModel(client: client, docs: docs)

        let offline = await model.attachShell(cols: 60, rows: 30) { _ in }
        XCTAssertEqual(offline, .failed("主机未连接"))

        model.handle(.state(.ready))
        XCTAssertEqual(model.toolHostReadyEpoch, 1)

        client.nextShellAttachError = .notConnected
        let transient = await model.attachShell(cols: 60, rows: 30) { _ in }
        XCTAssertEqual(transient, .failed("未连接 Mac"))

        client.nextShellAttachError = JijmClientError(code: "unsupported", message: "old host")
        let unsupported = await model.attachShell(cols: 60, rows: 30) { _ in }
        XCTAssertEqual(unsupported, .unsupported)

        client.shellAttachResult = TerminalAttachPayload(cols: 60, rows: 30)
        let attached = await model.attachShell(cols: 60, rows: 30) { _ in }
        XCTAssertEqual(attached, .attached(TerminalAttachPayload(cols: 60, rows: 30)))
    }

    func testMultiHostTerminalFrameRoutingIsolatesMatchingRunIDsAndTracksEpochs() async throws {
        let docs = try makeDocs()
        let hostA = pairing(host: "1111111111111111", device: "dev-a", name: "Mac A", workspace: docs.workspaceID)
        let hostB = pairing(host: "2222222222222222", device: "dev-b", name: "Mac B", workspace: docs.workspaceID)
        try docs.upsertProject(id: "proj-a", name: "Proj A", hostID: hostA.hostKey)
        try docs.upsertProject(id: "proj-b", name: "Proj B", hostID: hostB.hostKey)

        let vault = MemoryHostVault()
        try vault.save(hostA)
        try vault.save(hostB)
        try vault.markUsed(id: hostA.hostKey)

        let pool = HostPool(
            vault: vault,
            docs: docs,
            makeClient: { pairing in
                let c = FakeHostClient()
                c.pairing = pairing
                c.connectState = .ready
                return c
            }
        )
        await pool.connect()

        let model = AppModel(pool: pool, docs: docs)
        model.handle(hostEvent: HostEvent(hostID: hostA.hostKey, event: .state(.ready)))
        model.handle(hostEvent: HostEvent(hostID: hostB.hostKey, event: .state(.ready)))
        model.handle(hostEvent: HostEvent(hostID: hostA.hostKey, event: .chats(ChatsEventPayload(chats: [
            ChatSummaryPayload(id: "chat-a", title: "A", projectID: "proj-a")
        ]))))
        model.handle(hostEvent: HostEvent(hostID: hostB.hostKey, event: .chats(ChatsEventPayload(chats: [
            ChatSummaryPayload(id: "chat-b", title: "B", projectID: "proj-b")
        ]))))

        XCTAssertGreaterThanOrEqual(model.chatHostReadyEpoch(for: "chat-a"), 1)
        XCTAssertGreaterThanOrEqual(model.chatHostReadyEpoch(for: "chat-b"), 1)

        var framesA: [Data] = []
        var framesB: [Data] = []

        // Both chats share the same hc terminal address "t1" ("term:t1") on different hosts.
        let resA = await model.attachChatTerminal(chatID: "chat-a", address: "t1", cols: 60, rows: 30) { frame in
            framesA.append(frame.data)
        }
        let resB = await model.attachChatTerminal(chatID: "chat-b", address: "t1", cols: 70, rows: 35) { frame in
            framesB.append(frame.data)
        }
        XCTAssertEqual(resA, .attached(TerminalAttachPayload(cols: 60, rows: 30)))
        XCTAssertEqual(resB, .attached(TerminalAttachPayload(cols: 70, rows: 35)))

        model.handle(
            hostEvent: HostEvent(
                hostID: hostA.hostKey,
                event: .terminalFrame(TerminalFramePayload(runID: "term:t1", data: Data("from-a".utf8)))
            )
        )
        model.handle(
            hostEvent: HostEvent(
                hostID: hostB.hostKey,
                event: .terminalFrame(TerminalFramePayload(runID: "term:t1", data: Data("from-b".utf8)))
            )
        )

        XCTAssertEqual(framesA, [Data("from-a".utf8)])
        XCTAssertEqual(framesB, [Data("from-b".utf8)])

        // Epoch bumps again on reconnect for hostA only.
        let epochABefore = model.chatHostReadyEpoch(for: "chat-a")
        let epochBBefore = model.chatHostReadyEpoch(for: "chat-b")
        model.handle(hostEvent: HostEvent(hostID: hostA.hostKey, event: .state(.disconnected)))
        model.handle(hostEvent: HostEvent(hostID: hostA.hostKey, event: .state(.ready)))
        XCTAssertEqual(model.chatHostReadyEpoch(for: "chat-a"), epochABefore + 1)
        XCTAssertEqual(model.chatHostReadyEpoch(for: "chat-b"), epochBBefore)

        // Detaching chat-a stops only hostA's frames and preserves hostB's handler.
        await model.detachChatTerminal(chatID: "chat-a", address: "t1")
        model.handle(
            hostEvent: HostEvent(
                hostID: hostA.hostKey,
                event: .terminalFrame(TerminalFramePayload(runID: "term:t1", data: Data("ignored".utf8)))
            )
        )
        model.handle(
            hostEvent: HostEvent(
                hostID: hostB.hostKey,
                event: .terminalFrame(TerminalFramePayload(runID: "term:t1", data: Data("still-b".utf8)))
            )
        )
        XCTAssertEqual(framesA, [Data("from-a".utf8)])
        XCTAssertEqual(framesB, [Data("from-b".utf8), Data("still-b".utf8)])
    }

    func testRunTerminalAttachOutcomesAndMultiHostIsolation() async throws {
        let docs = try makeDocs()
        let singleClient = FakeJijmClient()
        let singleModel = AppModel(client: singleClient, docs: docs)

        // Offline -> failed (never unsupported)
        let offline = await singleModel.attachRunTerminal(runID: "run-1", hostID: nil, cols: 60, rows: 30) { _ in }
        XCTAssertEqual(offline, .failed("主机未连接"))

        singleModel.handle(.state(.ready))
        XCTAssertEqual(singleModel.runHostReadyEpoch(runID: "run-1", hostID: nil), 1)

        // Timeout -> transient .failed
        singleClient.nextTerminalAttachError = .timeout
        let transient = await singleModel.attachRunTerminal(runID: "run-1", hostID: nil, cols: 60, rows: 30) { _ in }
        XCTAssertEqual(transient, .failed("Mac 响应超时"))

        // Explicit unsupported -> .unsupported
        singleClient.nextTerminalAttachError = JijmClientError(code: "unsupported", message: "no run vt")
        let unsupported = await singleModel.attachRunTerminal(runID: "run-1", hostID: nil, cols: 60, rows: 30) { _ in }
        XCTAssertEqual(unsupported, .unsupported)

        // Multi-host run terminal isolation with identical runID "run-1"
        let hostA = pairing(host: "aaaa111111111111", device: "dev-a", name: "Mac A", workspace: docs.workspaceID)
        let hostB = pairing(host: "bbbb222222222222", device: "dev-b", name: "Mac B", workspace: docs.workspaceID)
        let vault = MemoryHostVault()
        try vault.save(hostA)
        try vault.save(hostB)

        let pool = HostPool(
            vault: vault,
            docs: docs,
            makeClient: { pairing in
                let c = FakeHostClient()
                c.pairing = pairing
                c.connectState = .ready
                return c
            }
        )
        await pool.connect()

        let model = AppModel(pool: pool, docs: docs)
        model.handle(hostEvent: HostEvent(hostID: hostA.hostKey, event: .state(.ready)))
        model.handle(hostEvent: HostEvent(hostID: hostB.hostKey, event: .state(.ready)))

        var framesA: [Data] = []
        var framesB: [Data] = []
        let resA = await model.attachRunTerminal(runID: "run-1", hostID: hostA.hostKey, cols: 80, rows: 24) { frame in
            framesA.append(frame.data)
        }
        let resB = await model.attachRunTerminal(runID: "run-1", hostID: hostB.hostKey, cols: 90, rows: 28) { frame in
            framesB.append(frame.data)
        }
        XCTAssertEqual(resA, .attached(TerminalAttachPayload(cols: 80, rows: 24)))
        XCTAssertEqual(resB, .attached(TerminalAttachPayload(cols: 90, rows: 28)))

        await model.sendRunTerminalRaw(runID: "run-1", hostID: hostA.hostKey, data: Data("a".utf8))
        await model.resizeRunTerminal(runID: "run-1", hostID: hostB.hostKey, cols: 100, rows: 32)
        let clientA = try XCTUnwrap(pool.client(forHost: hostA.hostKey) as? FakeHostClient)
        let clientB = try XCTUnwrap(pool.client(forHost: hostB.hostKey) as? FakeHostClient)
        XCTAssertEqual(clientA.terminalRawWrites.map(\.data), [Data("a".utf8)])
        XCTAssertTrue(clientB.terminalRawWrites.isEmpty)
        XCTAssertEqual(clientB.terminalResizes.last?.cols, 100)
        XCTAssertTrue(clientA.terminalResizes.isEmpty)

        model.handle(
            hostEvent: HostEvent(
                hostID: hostA.hostKey,
                event: .terminalFrame(TerminalFramePayload(runID: "run-1", data: Data("run-a".utf8)))
            )
        )
        model.handle(
            hostEvent: HostEvent(
                hostID: hostB.hostKey,
                event: .terminalFrame(TerminalFramePayload(runID: "run-1", data: Data("run-b".utf8)))
            )
        )
        XCTAssertEqual(framesA, [Data("run-a".utf8)])
        XCTAssertEqual(framesB, [Data("run-b".utf8)])

        let epochABefore = model.runHostReadyEpoch(runID: "run-1", hostID: hostA.hostKey)
        let epochBBefore = model.runHostReadyEpoch(runID: "run-1", hostID: hostB.hostKey)
        model.handle(hostEvent: HostEvent(hostID: hostA.hostKey, event: .state(.disconnected)))
        model.handle(hostEvent: HostEvent(hostID: hostA.hostKey, event: .state(.ready)))
        XCTAssertEqual(model.runHostReadyEpoch(runID: "run-1", hostID: hostA.hostKey), epochABefore + 1)
        XCTAssertEqual(model.runHostReadyEpoch(runID: "run-1", hostID: hostB.hostKey), epochBBefore)

        await model.detachRunTerminal(runID: "run-1", hostID: hostA.hostKey)
        model.handle(
            hostEvent: HostEvent(
                hostID: hostA.hostKey,
                event: .terminalFrame(TerminalFramePayload(runID: "run-1", data: Data("ignored".utf8)))
            )
        )
        model.handle(
            hostEvent: HostEvent(
                hostID: hostB.hostKey,
                event: .terminalFrame(TerminalFramePayload(runID: "run-1", data: Data("still-b".utf8)))
            )
        )
        XCTAssertEqual(framesA, [Data("run-a".utf8)])
        XCTAssertEqual(framesB, [Data("run-b".utf8), Data("still-b".utf8)])
    }

    func testChatTerminalsListCreateCloseAndScopeIsolation() async throws {
        let docs = try makeDocs()
        let client = FakeJijmClient()
        let term1 = ChatTerminal(address: "t1", chatID: "c1", name: "Terminal 1")
        client.chatTerminalLists = ["c1": [term1]]

        let model = AppModel(client: client, docs: docs)
        model.handle(.state(.ready))

        await model.refreshChatTerminals(chatID: "c1")
        XCTAssertEqual(client.chatTerminalListRequests, ["c1"])
        XCTAssertEqual(model.chatTerminals["c1"], [term1])

        let created = await model.createChatTerminal(chatID: "c1")
        XCTAssertEqual(created?.name, "Terminal 2")
        XCTAssertEqual(model.chatTerminals["c1"]?.count, 2)

        await model.closeChatTerminal(chatID: "c1", address: "t1")
        XCTAssertEqual(client.chatTerminalCloseRequests.count, 1)
        XCTAssertEqual(model.chatTerminals["c1"]?.map(\.address), ["t2"])

        await model.closeAllChatTerminals(chatID: "c1")
        XCTAssertEqual(client.chatTerminalCloseAllRequests, ["c1"])
        XCTAssertNil(model.chatTerminals["c1"])
    }
}
