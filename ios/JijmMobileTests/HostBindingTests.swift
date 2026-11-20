import Foundation
import XCTest
@testable import JijmMobile

@MainActor
final class HostBindingTests: XCTestCase {
    private var root: URL!
    private var docs: LocalDocs!
    private var model: AppModel!

    private let deliveryHost = "9d7a82a372d11c27"
    private let dtoHost = "1111111111111111"

    override func setUp() async throws {
        root = FileManager.default.temporaryDirectory
            .appendingPathComponent("jijm-host-binding-\(UUID().uuidString)", isDirectory: true)
        docs = try LocalDocs(directory: root.appendingPathComponent("docs", isDirectory: true))
        model = AppModel(client: FakeJijmClient(), docs: docs)
    }

    override func tearDown() async throws {
        try? FileManager.default.removeItem(at: root)
    }

    private func addHost(_ id: String, kind: String) throws {
        var payload = Payload()
        payload.id = id
        payload.name = id
        payload.kind = kind
        payload.lastSeenMs = 1
        let op = Op(
            v: 1, doc: "workspace", device: id, seq: 1,
            hlc: HLC(ms: 1_000, counter: 0), type: "host.upsert", payload: payload
        )
        try docs.syncApply(docID: "workspace", ops: [op])
    }

    private func projectHost(_ id: String) throws -> String {
        try XCTUnwrap(docs.workspaceSnapshot().projects[id]).hostId
    }

    private func chatHost(_ id: String) throws -> String {
        try XCTUnwrap(docs.workspaceSnapshot().chats[id]).hostId
    }

    func testSummaryPayloadsDecodeHostIDKey() throws {
        let chat = try JSONDecoder().decode(
            ChatSummaryPayload.self,
            from: Data(#"{"id":"c1","hostID":"9d7a82a372d11c27"}"#.utf8)
        )
        XCTAssertEqual(chat.hostID, deliveryHost)

        let oldChat = try JSONDecoder().decode(
            ChatSummaryPayload.self,
            from: Data(#"{"id":"c1"}"#.utf8)
        )
        XCTAssertNil(oldChat.hostID)

        let project = try JSONDecoder().decode(
            ProjectSummaryPayload.self,
            from: Data(#"{"id":"p1","hostID":"9d7a82a372d11c27"}"#.utf8)
        )
        XCTAssertEqual(project.hostID, deliveryHost)

        let oldProject = try JSONDecoder().decode(
            ProjectSummaryPayload.self,
            from: Data(#"{"id":"p1"}"#.utf8)
        )
        XCTAssertNil(oldProject.hostID)
    }

    func testProjectsEventPrefersDTOResultHost() throws {
        model.handle(.projects(ProjectsEventPayload(projects: [
            ProjectSummaryPayload(id: "p1", name: "jijm", hostID: dtoHost)
        ])), from: deliveryHost)

        XCTAssertEqual(try projectHost("p1"), dtoHost)
    }

    func testProjectsEventUsesDeliveryHostWithoutDTOHost() throws {
        model.handle(hostEvent: HostEvent(
            hostID: deliveryHost,
            event: .projects(ProjectsEventPayload(projects: [
                ProjectSummaryPayload(id: "p1", name: "jijm")
            ]))
        ))

        XCTAssertEqual(try projectHost("p1"), deliveryHost)
    }

    func testProjectsEventWithoutAnyHostNeverStoresDeviceID() throws {
        model.handle(.projects(ProjectsEventPayload(projects: [
            ProjectSummaryPayload(id: "p1", name: "jijm")
        ])))

        let host = try projectHost("p1")
        XCTAssertTrue(host.isEmpty)
        XCTAssertNotEqual(host, docs.deviceID)
    }

    func testChatsEventNewRowsPreferDTOThenDeliveryAndNeverDeviceID() throws {
        model.handle(.chats(ChatsEventPayload(chats: [
            ChatSummaryPayload(id: "c-dto", title: "DTO", hostID: dtoHost),
            ChatSummaryPayload(id: "c-delivery", title: "Delivery"),
            ChatSummaryPayload(id: "c-none", title: "None")
        ])), from: deliveryHost)

        XCTAssertEqual(try chatHost("c-dto"), dtoHost)
        XCTAssertEqual(try chatHost("c-delivery"), deliveryHost)

        model.handle(.chats(ChatsEventPayload(chats: [
            ChatSummaryPayload(id: "c-orphan", title: "Orphan")
        ])))

        let orphanHost = try chatHost("c-orphan")
        XCTAssertTrue(orphanHost.isEmpty)
        XCTAssertNotEqual(orphanHost, docs.deviceID)
    }

    func testProjectsCorrectionReplacesOnlyClientDeviceBindings() throws {
        let otherIOS = "aaaaaaaaaaaaaaaa"
        let macHost = "eeeeeeeeeeeeeeee"
        let linuxHost = "9999999999999999"
        try addHost(otherIOS, kind: "ios")
        try addHost(macHost, kind: "macos")
        try addHost(linuxHost, kind: "linux")

        try docs.upsertProject(id: "p-device", name: "Device", path: "/device", hostID: docs.deviceID)
        try docs.upsertProject(id: "p-ios", name: "IOS", path: "/ios", hostID: otherIOS)
        try docs.upsertProject(id: "p-mac", name: "Mac", path: "/mac", hostID: macHost)
        try docs.upsertProject(id: "p-linux", name: "Linux", path: "/linux", hostID: linuxHost)
        try docs.upsertProject(id: "p-unknown", name: "Unknown", path: "/unknown", hostID: "cccccccccccccccc")
        try docs.upsertProject(id: "p-nil", name: "Nil", path: "/nil", hostID: docs.deviceID)

        model.handle(.projects(ProjectsEventPayload(projects: [
            ProjectSummaryPayload(id: "p-device", hostID: dtoHost),
            ProjectSummaryPayload(id: "p-ios", hostID: dtoHost),
            ProjectSummaryPayload(id: "p-mac", hostID: dtoHost),
            ProjectSummaryPayload(id: "p-linux", hostID: dtoHost),
            ProjectSummaryPayload(id: "p-unknown", hostID: dtoHost),
            ProjectSummaryPayload(id: "p-nil")
        ])), from: deliveryHost)

        XCTAssertEqual(try projectHost("p-device"), dtoHost)
        XCTAssertEqual(try projectHost("p-ios"), dtoHost)
        XCTAssertEqual(try projectHost("p-mac"), macHost)
        XCTAssertEqual(try projectHost("p-linux"), linuxHost)
        XCTAssertEqual(try projectHost("p-unknown"), "cccccccccccccccc")
        XCTAssertEqual(try projectHost("p-nil"), docs.deviceID)

        let repaired = try XCTUnwrap(docs.workspaceSnapshot().projects["p-device"])
        XCTAssertEqual(repaired.name, "Device")
        XCTAssertEqual(repaired.path, "/device")
    }

    func testChatsCorrectionReplacesOnlyClientDeviceBindings() throws {
        let otherIOS = "aaaaaaaaaaaaaaaa"
        let macHost = "eeeeeeeeeeeeeeee"
        let linuxHost = "9999999999999999"
        try addHost(otherIOS, kind: "ios")
        try addHost(macHost, kind: "macos")
        try addHost(linuxHost, kind: "linux")

        try docs.upsertChat(
            id: "c-device", title: "Device", hostID: docs.deviceID,
            createdAt: 10, updatedAt: 20
        )
        try docs.upsertChat(
            id: "c-ios", title: "IOS", hostID: otherIOS,
            createdAt: 10, updatedAt: 20
        )
        try docs.upsertChat(
            id: "c-mac", title: "Mac", hostID: macHost,
            createdAt: 10, updatedAt: 20
        )
        try docs.upsertChat(
            id: "c-linux", title: "Linux", hostID: linuxHost,
            createdAt: 10, updatedAt: 20
        )
        try docs.upsertChat(
            id: "c-unknown", title: "Unknown", hostID: "cccccccccccccccc",
            createdAt: 10, updatedAt: 20
        )
        try docs.upsertChat(
            id: "c-nil", title: "Nil", hostID: docs.deviceID,
            createdAt: 10, updatedAt: 20
        )

        model.handle(.chats(ChatsEventPayload(chats: [
            ChatSummaryPayload(id: "c-device", hostID: dtoHost),
            ChatSummaryPayload(id: "c-ios", hostID: dtoHost),
            ChatSummaryPayload(id: "c-mac", hostID: dtoHost),
            ChatSummaryPayload(id: "c-linux", hostID: dtoHost),
            ChatSummaryPayload(id: "c-unknown", hostID: dtoHost),
            ChatSummaryPayload(id: "c-nil")
        ])), from: deliveryHost)

        XCTAssertEqual(try chatHost("c-device"), dtoHost)
        XCTAssertEqual(try chatHost("c-ios"), dtoHost)
        XCTAssertEqual(try chatHost("c-mac"), macHost)
        XCTAssertEqual(try chatHost("c-linux"), linuxHost)
        XCTAssertEqual(try chatHost("c-unknown"), "cccccccccccccccc")
        XCTAssertEqual(try chatHost("c-nil"), docs.deviceID)

        let repaired = try XCTUnwrap(docs.workspaceSnapshot().chats["c-device"])
        XCTAssertEqual(repaired.title, "Device")
        XCTAssertEqual(repaired.createdAt, 10)
        XCTAssertEqual(repaired.updatedAt, 20)
    }

    func testTwoPhonesCorrectRowsBoundToEachDeviceID() throws {
        let other = try LocalDocs(
            directory: root.appendingPathComponent("other-phone", isDirectory: true)
        )
        try addHost(other.deviceID, kind: "ios")

        try docs.upsertProject(id: "p-own", name: "Own", hostID: docs.deviceID)
        try docs.upsertProject(id: "p-other", name: "Other", hostID: other.deviceID)
        try docs.upsertChat(
            id: "c-own", title: "Own", hostID: docs.deviceID,
            createdAt: 10, updatedAt: 20
        )
        try docs.upsertChat(
            id: "c-other", title: "Other", hostID: other.deviceID,
            createdAt: 10, updatedAt: 20
        )

        model.handle(.projects(ProjectsEventPayload(projects: [
            ProjectSummaryPayload(id: "p-own", hostID: deliveryHost),
            ProjectSummaryPayload(id: "p-other", hostID: deliveryHost)
        ])), from: dtoHost)
        model.handle(.chats(ChatsEventPayload(chats: [
            ChatSummaryPayload(id: "c-own", hostID: deliveryHost),
            ChatSummaryPayload(id: "c-other", hostID: deliveryHost)
        ])), from: dtoHost)

        XCTAssertEqual(try projectHost("p-own"), deliveryHost)
        XCTAssertEqual(try projectHost("p-other"), deliveryHost)
        XCTAssertEqual(try chatHost("c-own"), deliveryHost)
        XCTAssertEqual(try chatHost("c-other"), deliveryHost)
    }

    func testCorrectionLeavesRowsWithoutDTOHostAlone() throws {
        try docs.upsertProject(id: "p1", name: "One", hostID: docs.deviceID)
        try docs.upsertChat(
            id: "c1", title: "One", hostID: docs.deviceID,
            createdAt: 10, updatedAt: 20
        )

        model.handle(.projects(ProjectsEventPayload(projects: [
            ProjectSummaryPayload(id: "p1")
        ])), from: deliveryHost)
        model.handle(.chats(ChatsEventPayload(chats: [
            ChatSummaryPayload(id: "c1")
        ])), from: deliveryHost)

        XCTAssertEqual(try projectHost("p1"), docs.deviceID)
        XCTAssertEqual(try chatHost("c1"), docs.deviceID)
    }
}
