import Foundation
import Security
import XCTest
@testable import JijmMobile

/// The pool's client is the shared fake; the projection is fed by events,
/// not by a document sync transport.
final class FakeHostClient: FakeJijmClient, @unchecked Sendable {}

private final class ClientBox: @unchecked Sendable {
    private let lock = NSLock()
    private var storage: [String: FakeHostClient] = [:]

    func set(_ id: String, _ client: FakeHostClient) {
        lock.lock()
        storage[id] = client
        lock.unlock()
    }

    func client(_ id: String) -> FakeHostClient? {
        lock.lock()
        defer { lock.unlock() }
        return storage[id]
    }
}

private final class NoticeBox: @unchecked Sendable {
    private let lock = NSLock()
    private var storage: [SyncNotice] = []

    var messages: [SyncNotice] {
        lock.lock()
        defer { lock.unlock() }
        return storage
    }

    func append(_ notice: SyncNotice) {
        lock.lock()
        storage.append(notice)
        lock.unlock()
    }
}

@MainActor
final class HostPoolTests: XCTestCase {
    private var directory: URL!

    override func setUp() async throws {
        directory = FileManager.default.temporaryDirectory
            .appendingPathComponent("jijm-host-pool-\(UUID().uuidString)", isDirectory: true)
    }

    override func tearDown() async throws {
        try? FileManager.default.removeItem(at: directory)
    }

    private func makeDocs() throws -> LocalDocs {
        try LocalDocs(directory: directory)
    }

    private func makeDocs(_ label: String) throws -> LocalDocs {
        let url = FileManager.default.temporaryDirectory
            .appendingPathComponent(
                "jijm-host-pool-\(label)-\(UUID().uuidString)",
                isDirectory: true
            )
        addTeardownBlock { try? FileManager.default.removeItem(at: url) }
        return try LocalDocs(directory: url)
    }

    /// Polls a main-actor condition until it holds or the timeout expires.
    /// The pool starts sync sessions fire-and-forget, so a ready state alone
    /// does not prove the session finished.
    private func waitUntil(
        _ description: String,
        timeout: TimeInterval = 5,
        _ condition: @escaping @MainActor () -> Bool
    ) async {
        let deadline = Date().addingTimeInterval(timeout)
        while Date() < deadline {
            if condition() { return }
            try? await Task.sleep(nanoseconds: 10_000_000)
        }
        XCTAssertTrue(condition(), description)
    }

    private func pairing(
        host: String,
        device: String,
        name: String = "Mac",
        workspace: String? = nil,
        kind: String? = "macos"
    ) -> JijmPairing {
        JijmPairing(
            deviceID: device,
            deviceName: name,
            certFingerprint: String(repeating: "ab", count: 32),
            psk: Data(repeating: 0x11, count: 32),
            port: 47800,
            hosts: ["192.168.1.20"],
            workspaceID: workspace,
            hostID: host,
            kind: kind
        )
    }

    private func makePool(
        _ pairings: [JijmPairing],
        docs: LocalDocs? = nil,
        lastUsed: String? = nil
    ) -> (pool: HostPool, vault: MemoryHostVault, clients: ClientBox, notices: NoticeBox) {
        let vault = MemoryHostVault()
        for pairing in pairings {
            try? vault.save(pairing)
        }
        if let lastUsed {
            try? vault.markUsed(id: lastUsed)
        } else if let last = pairings.last {
            try? vault.markUsed(id: last.hostKey)
        }
        let clients = ClientBox()
        let notices = NoticeBox()
        let pool = HostPool(
            vault: vault,
            docs: docs,
            makeClient: { pairing in
                let client = FakeHostClient()
                client.pairing = pairing
                client.connectState = .ready
                clients.set(pairing.hostKey, client)
                return client
            },
            onNotice: { notices.append($0) }
        )
        return (pool, vault, clients, notices)
    }

    private func makeFallbackPool(
        vault: any HostVault,
        clients: ClientBox,
        notices: NoticeBox
    ) -> HostPool {
        HostPool(
            vault: vault,
            docs: nil,
            makeClient: { pairing in
                let client = FakeHostClient()
                client.pairing = pairing
                client.connectState = .ready
                clients.set(pairing.hostKey, client)
                return client
            },
            onNotice: { notices.append($0) }
        )
    }

    /// The original bug: an unsigned simulator lost every host on relaunch
    /// because the Keychain load threw and HostPool never tried the file.
    func testFileFallbackKeepsTheHostAcrossPoolConstruction() async throws {
        let vaultDirectory = FileManager.default.temporaryDirectory
            .appendingPathComponent("jijm-host-vault-\(UUID().uuidString)", isDirectory: true)
        addTeardownBlock { try? FileManager.default.removeItem(at: vaultDirectory) }
        let host = pairing(host: "0123456789abcdef", device: "device-1")

        func makeVault() -> FallbackHostVault {
            FallbackHostVault(
                primary: RecordingHostVault(
                    error: KeychainError(status: errSecMissingEntitlement)
                ),
                fallback: FileHostVault(directory: vaultDirectory)
            )
        }

        let firstVault = makeVault()
        let first = makeFallbackPool(
            vault: firstVault, clients: ClientBox(), notices: NoticeBox()
        )
        try await first.pair(with: host)
        XCTAssertEqual(first.entries.map(\.id), [host.hostKey])
        XCTAssertTrue(firstVault.usesLocalFileFallback)

        // A fresh wrapper and FileHostVault read the same directory, exactly
        // like terminate + launch.
        let secondVault = makeVault()
        let second = makeFallbackPool(
            vault: secondVault, clients: ClientBox(), notices: NoticeBox()
        )
        XCTAssertEqual(second.entries.count, 1)
        XCTAssertEqual(second.entries.map(\.id), [host.hostKey])
        XCTAssertTrue(secondVault.usesLocalFileFallback)
    }

    func testFallbackPairingNoticeIsInformationalAndShownOnce() async throws {
        let vaultDirectory = FileManager.default.temporaryDirectory
            .appendingPathComponent("jijm-host-notice-\(UUID().uuidString)", isDirectory: true)
        addTeardownBlock { try? FileManager.default.removeItem(at: vaultDirectory) }
        let notices = NoticeBox()
        let pool = makeFallbackPool(
            vault: FallbackHostVault(
                primary: RecordingHostVault(
                    error: KeychainError(status: errSecMissingEntitlement)
                ),
                fallback: FileHostVault(directory: vaultDirectory)
            ),
            clients: ClientBox(),
            notices: notices
        )
        let host = pairing(host: "0123456789abcdef", device: "device-1")

        try await pool.pair(with: host)
        var renamed = host
        renamed.deviceName = "Studio renamed"
        try await pool.pair(with: renamed)

        let fallbackNotices = notices.messages.filter {
            $0.text == "配对已保存在本地（仅模拟器）"
        }
        XCTAssertEqual(fallbackNotices.count, 1)
        XCTAssertEqual(fallbackNotices.first?.isError, false)
        XCTAssertFalse(
            notices.messages.contains { $0.text.contains("仅在本次运行有效") },
            "the old misleading warning is gone when the file fallback took over"
        )
    }

    func testEmptyVaultIsTheOnlyUnpairedAggregate() throws {
        let (pool, _, _, _) = makePool([])

        XCTAssertEqual(pool.entries, [])
        XCTAssertEqual(pool.aggregateState, .unpaired)
        XCTAssertNil(pool.currentPairing())
    }

    func testTwoHostsBothConnectAndAggregateReady() async throws {
        let first = pairing(host: "0123456789abcdef", device: "device-1", name: "Studio")
        let second = pairing(host: "fedcba9876543210", device: "device-2", name: "VPS")
        let (pool, _, clients, _) = makePool([first, second], lastUsed: first.hostKey)

        XCTAssertEqual(pool.entries.map(\.id), [first.hostKey, second.hostKey])
        XCTAssertEqual(pool.aggregateState, .disconnected)
        XCTAssertEqual(pool.state(for: first.hostKey), .disconnected)

        await pool.connect()

        XCTAssertEqual(pool.entries.map(\.state), [.ready, .ready])
        XCTAssertEqual(pool.state(for: second.hostKey), .ready)
        XCTAssertEqual(pool.aggregateState, .ready)
        XCTAssertEqual(clients.client(first.hostKey)?.state, .ready)
        XCTAssertEqual(clients.client(second.hostKey)?.state, .ready)
        XCTAssertEqual(
            pool.entries.map(\.name),
            ["Studio", "VPS"],
            "entries carry the host name and kind from their pairing"
        )
        XCTAssertEqual(pool.entries.map(\.kind), ["macos", "macos"])
    }

    func testChatOperationsRouteToTheChatHostAndGlobalCallsToLastUsed() async throws {
        let docs = try makeDocs()
        let first = pairing(
            host: "0123456789abcdef", device: "device-1", name: "Studio",
            workspace: docs.workspaceID
        )
        let second = pairing(
            host: "fedcba9876543210", device: "device-2", name: "VPS",
            workspace: docs.workspaceID
        )
        try docs.upsertChat(id: "chat-b", title: "B", hostID: second.hostKey)
        let (pool, _, clients, _) = makePool([first, second], docs: docs, lastUsed: first.hostKey)
        await pool.connect()

        XCTAssertEqual(pool.hostID(forChat: "chat-b"), second.hostKey)
        XCTAssertTrue(
            (pool.client(forChat: "chat-b") as AnyObject?) === clients.client(second.hostKey)
        )
        XCTAssertTrue(
            (pool.client(forChat: "unknown-chat") as AnyObject?) === clients.client(first.hostKey),
            "an unbound chat falls back to the last-used host"
        )
        XCTAssertTrue(
            (pool.lastUsedClient() as AnyObject?) === clients.client(first.hostKey)
        )
        try docs.close()
    }

    func testAppModelSendsToTheChatHostAndGlobalCallsToLastUsed() async throws {
        let docs = try makeDocs()
        let first = pairing(
            host: "0123456789abcdef", device: "device-1",
            workspace: docs.workspaceID
        )
        let second = pairing(
            host: "fedcba9876543210", device: "device-2",
            workspace: docs.workspaceID
        )
        try docs.upsertChat(id: "chat-b", title: "B", hostID: second.hostKey)
        let (pool, _, clients, _) = makePool([first, second], docs: docs, lastUsed: first.hostKey)
        await pool.connect()

        let model = AppModel(pool: pool, docs: docs)
        model.handle(hostEvent: HostEvent(hostID: first.hostKey, event: .state(.ready)))
        XCTAssertTrue(model.connection.isReady)

        let sent = await model.send("hello", chatID: "chat-b")

        XCTAssertTrue(sent)
        XCTAssertEqual(model.messages(for: "chat-b").first?.itemStatus, .pendingSync)
        await model.awaitPendingFlush()

        XCTAssertEqual(clients.client(second.hostKey)?.sent.map(\.text), ["hello"])
        XCTAssertEqual(clients.client(first.hostKey)?.sent.count, 0)

        await model.refreshShellStatus()

        XCTAssertEqual(clients.client(first.hostKey)?.shellStatusRequests, 1)
        XCTAssertEqual(clients.client(second.hostKey)?.shellStatusRequests, 0)
        try docs.close()
    }

    func testPairingASecondLinkKeepsTheFirstHostConnected() async throws {
        let first = pairing(host: "0123456789abcdef", device: "device-1")
        let (pool, vault, clients, _) = makePool([first], lastUsed: first.hostKey)
        await pool.connect()
        XCTAssertEqual(pool.aggregateState, .ready)

        let second = pairing(host: "fedcba9876543210", device: "device-2", name: "VPS")
        let connected = try await pool.pair(with: second)

        XCTAssertTrue(connected)
        XCTAssertEqual(pool.entries.map(\.id), [first.hostKey, second.hostKey])
        XCTAssertEqual(pool.state(for: first.hostKey), .ready)
        XCTAssertEqual(clients.client(first.hostKey)?.state, .ready)
        XCTAssertEqual(pool.state(for: second.hostKey), .ready)
        XCTAssertEqual(pool.currentPairing(), second)
        XCTAssertEqual(try vault.loadAll(), [first, second])
        XCTAssertEqual(try vault.lastUsedID(), second.hostKey)
    }

    func testRemovingTheLastUsedHostLeavesTheOtherConnected() async throws {
        let first = pairing(host: "0123456789abcdef", device: "device-1")
        let second = pairing(host: "fedcba9876543210", device: "device-2")
        let (pool, vault, clients, _) = makePool([first, second], lastUsed: second.hostKey)
        await pool.connect()

        await pool.unpair()

        XCTAssertEqual(pool.entries.map(\.id), [first.hostKey])
        XCTAssertEqual(pool.aggregateState, .ready)
        XCTAssertEqual(pool.state(for: first.hostKey), .ready)
        XCTAssertEqual(clients.client(first.hostKey)?.state, .ready)
        XCTAssertEqual(clients.client(second.hostKey)?.state, .disconnected)
        XCTAssertEqual(try vault.loadAll(), [first])

        await pool.unpair(all: true)

        XCTAssertEqual(pool.entries, [])
        XCTAssertEqual(pool.aggregateState, .unpaired)
        XCTAssertEqual(try vault.loadAll(), [])
    }

}
