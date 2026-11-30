import Foundation
import XCTest
@testable import JijmMobile

/// One fake client per paired host, keyed by the stable host id.
private final class HostClients: @unchecked Sendable {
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

/// Model-level multi-host behaviour: creation routes by host, the last used
/// host is remembered, the settings projection keeps vault order, and chat
/// summaries name the host and its live state (spec 8.1, 11.1).
@MainActor
final class MultiHostTests: XCTestCase {
    private var directory: URL!

    override func setUp() async throws {
        directory = FileManager.default.temporaryDirectory
            .appendingPathComponent("jijm-multi-host-\(UUID().uuidString)", isDirectory: true)
    }

    override func tearDown() async throws {
        try? FileManager.default.removeItem(at: directory)
    }

    private func makeDocs() throws -> LocalDocs {
        try LocalDocs(directory: directory)
    }

    private func pairing(
        host: String,
        device: String,
        name: String,
        kind: String = "macos",
        workspace: String? = nil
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
        lastUsed: String
    ) -> (pool: HostPool, vault: MemoryHostVault, clients: HostClients) {
        let vault = MemoryHostVault()
        for pairing in pairings {
            try? vault.save(pairing)
        }
        try? vault.markUsed(id: lastUsed)
        let clients = HostClients()
        let pool = HostPool(
            vault: vault,
            docs: docs,
            makeClient: { pairing in
                let client = FakeHostClient()
                client.pairing = pairing
                client.connectState = .ready
                clients.set(pairing.hostKey, client)
                return client
            }
        )
        return (pool, vault, clients)
    }

    private let studioID = "1111111111111111"
    private let vpsID = "2222222222222222"
    private let linuxID = "3333333333333333"

    func testNewChatInAProjectIgnoresAnExplicitHostAndUsesTheProjectHost() async throws {
        let docs = try makeDocs()
        let studio = pairing(
            host: studioID, device: "device-1", name: "Studio",
            workspace: docs.workspaceID
        )
        let vps = pairing(
            host: vpsID, device: "device-2", name: "VPS", kind: "vps",
            workspace: docs.workspaceID
        )
        try docs.upsertProject(id: "project-1", name: "Project", hostID: studio.hostKey)
        let (pool, vault, clients) = makePool(
            [studio, vps], docs: docs, lastUsed: vps.hostKey
        )
        clients.client(studio.hostKey)?.newChatID = "chat-studio"
        clients.client(vps.hostKey)?.newChatID = "chat-vps"
        await pool.connect()

        let model = AppModel(pool: pool, docs: docs)
        model.handle(hostEvent: HostEvent(hostID: studio.hostKey, event: .state(.ready)))
        model.handle(hostEvent: HostEvent(hostID: vps.hostKey, event: .state(.ready)))

        let chatID = await model.newChat(projectID: "project-1", hostID: vps.hostKey)

        XCTAssertEqual(chatID, "chat-studio")
        XCTAssertEqual(clients.client(studio.hostKey)?.newChatRequests, ["project-1"])
        XCTAssertEqual(clients.client(vps.hostKey)?.newChatRequests, [])
        XCTAssertEqual(try vault.lastUsedID(), studio.hostKey)
        XCTAssertEqual(model.lastUsedHostID, studio.hostKey)
        XCTAssertEqual(model.pairing?.hostKey, studio.hostKey)

        let row = try XCTUnwrap(docs.workspaceSnapshot().chats["chat-studio"])
        XCTAssertEqual(row.hostId, studio.hostKey)
        XCTAssertEqual(row.projectId, "project-1")
        XCTAssertEqual(
            clients.client(studio.hostKey)?.openedChats,
            [],
            "creating a chat only creates it; the chat view opens it"
        )
        try docs.close()
    }

    func testNewChatInAProjectUsesTheProjectHostOverTheLastUsedHost() async throws {
        let docs = try makeDocs()
        let studio = pairing(
            host: studioID, device: "device-1", name: "Studio",
            workspace: docs.workspaceID
        )
        let vps = pairing(
            host: vpsID, device: "device-2", name: "VPS", kind: "vps",
            workspace: docs.workspaceID
        )
        try docs.upsertProject(id: "project-1", name: "Project", hostID: studio.hostKey)
        let (pool, _, clients) = makePool(
            [studio, vps], docs: docs, lastUsed: vps.hostKey
        )
        clients.client(studio.hostKey)?.newChatID = "chat-studio"
        clients.client(vps.hostKey)?.newChatID = "chat-vps"
        await pool.connect()

        let model = AppModel(pool: pool, docs: docs)
        model.handle(hostEvent: HostEvent(hostID: studio.hostKey, event: .state(.ready)))
        model.handle(hostEvent: HostEvent(hostID: vps.hostKey, event: .state(.ready)))

        let chatID = await model.newChat(projectID: "project-1", hostID: nil)

        XCTAssertEqual(chatID, "chat-studio")
        XCTAssertEqual(clients.client(studio.hostKey)?.newChatRequests, ["project-1"])
        XCTAssertEqual(clients.client(vps.hostKey)?.newChatRequests, [])
        try docs.close()
    }

    func testNewChatInAProjectWithoutAKnownHostUsesTheGivenHost() async throws {
        let docs = try makeDocs()
        let studio = pairing(
            host: studioID, device: "device-1", name: "Studio",
            workspace: docs.workspaceID
        )
        let vps = pairing(
            host: vpsID, device: "device-2", name: "VPS", kind: "vps",
            workspace: docs.workspaceID
        )
        let (pool, _, clients) = makePool(
            [studio, vps], docs: docs, lastUsed: studio.hostKey
        )
        clients.client(studio.hostKey)?.newChatID = "chat-studio"
        clients.client(vps.hostKey)?.newChatID = "chat-vps"
        await pool.connect()

        let model = AppModel(pool: pool, docs: docs)
        model.handle(hostEvent: HostEvent(hostID: studio.hostKey, event: .state(.ready)))
        model.handle(hostEvent: HostEvent(hostID: vps.hostKey, event: .state(.ready)))

        let chatID = await model.newChat(projectID: "project-404", hostID: vps.hostKey)

        XCTAssertEqual(chatID, "chat-vps")
        XCTAssertEqual(clients.client(vps.hostKey)?.newChatRequests, ["project-404"])
        XCTAssertEqual(clients.client(studio.hostKey)?.newChatRequests, [])
        try docs.close()
    }

    func testDefaultNewChatUsesTheLastUsedHost() async throws {
        let docs = try makeDocs()
        let studio = pairing(
            host: studioID, device: "device-1", name: "Studio",
            workspace: docs.workspaceID
        )
        let vps = pairing(
            host: vpsID, device: "device-2", name: "VPS", kind: "vps",
            workspace: docs.workspaceID
        )
        let (pool, _, clients) = makePool(
            [studio, vps], docs: docs, lastUsed: vps.hostKey
        )
        clients.client(studio.hostKey)?.newChatID = "chat-studio"
        clients.client(vps.hostKey)?.newChatID = "chat-vps"
        await pool.connect()

        let model = AppModel(pool: pool, docs: docs)
        model.handle(hostEvent: HostEvent(hostID: vps.hostKey, event: .state(.ready)))

        let chatID = await model.newChat(projectID: nil, hostID: nil)

        XCTAssertEqual(chatID, "chat-vps")
        XCTAssertEqual(clients.client(vps.hostKey)?.newChatRequests.count, 1)
        XCTAssertEqual(clients.client(studio.hostKey)?.newChatRequests, [])
        try docs.close()
    }

    func testNewChatAddsItsRowToTheProjectionBeforeTheHostListArrives() async throws {
        let docs = try makeDocs()
        let studio = pairing(
            host: studioID, device: "device-1", name: "Studio",
            workspace: docs.workspaceID
        )
        let (pool, _, clients) = makePool([studio], docs: docs, lastUsed: studio.hostKey)
        clients.client(studio.hostKey)?.newChatID = "chat-fresh"
        await pool.connect()

        let model = AppModel(pool: pool, docs: docs)
        model.handle(hostEvent: HostEvent(hostID: studio.hostKey, event: .state(.ready)))

        let chatID = await model.newChat(projectID: nil, hostID: nil)

        XCTAssertEqual(chatID, "chat-fresh")
        let row = try XCTUnwrap(
            model.chat(id: "chat-fresh"),
            "the chat view must resolve the row it was opened for before any host list arrives"
        )
        XCTAssertEqual(row.hostID, studio.hostKey)
        XCTAssertEqual(row.title, "未命名对话")
        try docs.close()
    }

    func testHostEntriesProjectNameKindAndStateInVaultOrder() async throws {
        let studio = pairing(host: studioID, device: "device-1", name: "Studio")
        let vps = pairing(host: vpsID, device: "device-2", name: "VPS", kind: "vps")
        let linux = pairing(host: linuxID, device: "device-3", name: "Build box", kind: "linux")
        let (pool, _, clients) = makePool(
            [studio, vps, linux], lastUsed: vps.hostKey
        )
        clients.client(vps.hostKey)?.connectState = .connecting
        clients.client(linux.hostKey)?.connectState = .failed("down")
        await pool.connect()

        let model = AppModel(pool: pool)
        await model.refresh()

        XCTAssertEqual(
            model.hostEntries.map(\.id),
            [studio.hostKey, vps.hostKey, linux.hostKey],
            "the settings list keeps vault order, not last-used order"
        )
        XCTAssertEqual(model.hostEntries.map(\.name), ["Studio", "VPS", "Build box"])
        XCTAssertEqual(model.hostEntries.map(\.kind), ["macos", "vps", "linux"])
        XCTAssertEqual(
            model.hostEntries.map(\.state),
            [.ready, .connecting, .failed("down")]
        )
        XCTAssertEqual(model.lastUsedHostID, vps.hostKey)
    }

    func testHostEntriesCarryEachHostsWinningPath() async throws {
        let studio = pairing(host: studioID, device: "device-1", name: "Studio")
        let vps = pairing(host: vpsID, device: "device-2", name: "VPS", kind: "vps")
        let (pool, _, clients) = makePool([studio, vps], lastUsed: studio.hostKey)
        clients.client(studio.hostKey)?.connectionPath =
            .direct(address: "192.168.1.20", port: 47800)
        clients.client(vps.hostKey)?.connectionPath =
            .relay(host: "relay.example.com")
        await pool.connect()

        let model = AppModel(pool: pool)
        model.handle(hostEvent: HostEvent(hostID: studio.hostKey, event: .state(.ready)))

        let deadline = Date().addingTimeInterval(1)
        while model.hostEntries.allSatisfy({ $0.path == nil }), Date() < deadline {
            try? await Task.sleep(nanoseconds: 5_000_000)
        }

        XCTAssertEqual(
            model.hostEntries.first { $0.id == studio.hostKey }?.path,
            .direct(address: "192.168.1.20", port: 47800),
            "each ready host keeps its own winning endpoint"
        )
        XCTAssertEqual(
            model.hostEntries.first { $0.id == vps.hostKey }?.path,
            .relay(host: "relay.example.com")
        )
        XCTAssertEqual(
            model.connectionPath,
            .direct(address: "192.168.1.20", port: 47800),
            "the card follows the last-used ready host"
        )
    }

    func testRemovingOneHostKeepsTheOthersConnected() async throws {
        let studio = pairing(host: studioID, device: "device-1", name: "Studio")
        let vps = pairing(host: vpsID, device: "device-2", name: "VPS", kind: "vps")
        let (pool, vault, clients) = makePool(
            [studio, vps], lastUsed: studio.hostKey
        )
        await pool.connect()

        let model = AppModel(pool: pool)
        model.handle(hostEvent: HostEvent(hostID: vps.hostKey, event: .state(.ready)))

        await model.removeHost(id: studio.hostKey)

        XCTAssertEqual(model.hostEntries.map(\.id), [vps.hostKey])
        XCTAssertEqual(model.pairings.map(\.hostKey), [vps.hostKey])
        XCTAssertEqual(pool.state(for: vps.hostKey), .ready)
        XCTAssertEqual(clients.client(vps.hostKey)?.state, .ready)
        XCTAssertEqual(clients.client(studio.hostKey)?.state, .disconnected)
        XCTAssertEqual(try vault.loadAll().map(\.hostKey), [vps.hostKey])
        XCTAssertEqual(model.lastUsedHostID, vps.hostKey)
        XCTAssertEqual(model.connection, .ready)
    }

    func testChatSummaryCarriesHostNameAndOfflineState() async throws {
        let docs = try makeDocs()
        let studio = pairing(
            host: studioID, device: "device-1", name: "Studio",
            workspace: docs.workspaceID
        )
        let vps = pairing(
            host: vpsID, device: "device-2", name: "VPS", kind: "vps",
            workspace: docs.workspaceID
        )
        try docs.upsertChat(id: "chat-studio", title: "Studio chat", hostID: studio.hostKey)
        try docs.upsertChat(id: "chat-vps", title: "VPS chat", hostID: vps.hostKey)
        let (pool, _, clients) = makePool(
            [studio, vps], docs: docs, lastUsed: studio.hostKey
        )
        clients.client(vps.hostKey)?.connectState = .disconnected
        await pool.connect()

        let model = AppModel(pool: pool, docs: docs)

        let offline = try XCTUnwrap(model.chat(id: "chat-vps"))
        XCTAssertEqual(offline.hostID, vps.hostKey)
        XCTAssertEqual(offline.hostName, "VPS")
        XCTAssertFalse(offline.hostOnline, "a host that is not connected is not live")

        let online = try XCTUnwrap(model.chat(id: "chat-studio"))
        XCTAssertEqual(online.hostID, studio.hostKey)
        XCTAssertEqual(online.hostName, "Studio")
        XCTAssertTrue(online.hostOnline)
        try docs.close()
    }

    func testNewChatHostOptionsAppearOnlyWithMoreThanOneHost() throws {
        let studio = pairing(host: studioID, device: "device-1", name: "Studio")
        let (singlePool, _, _) = makePool([studio], lastUsed: studio.hostKey)
        let single = AppModel(pool: singlePool)

        XCTAssertEqual(single.hostEntries.count, 1)
        XCTAssertTrue(
            single.newChatHostOptions.isEmpty,
            "one host keeps the one-tap new-chat flow"
        )

        let vps = pairing(host: vpsID, device: "device-2", name: "VPS", kind: "vps")
        let (pool, _, _) = makePool([studio, vps], lastUsed: vps.hostKey)
        let model = AppModel(pool: pool)

        XCTAssertEqual(
            model.newChatHostOptions.map(\.id),
            [vps.hostKey, studio.hostKey],
            "the picker offers every host, last used first"
        )
    }
}
