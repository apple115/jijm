import XCTest
@testable import JijmMobile

final class ProjectTerminalsTests: XCTestCase {
    func testWorkspaceDocTerminalPresetOpsAndDecode() throws {
        var doc = WorkspaceDoc(workspaceId: "ws-1", createdAt: 1000)
        let upsert = Op(
            v: 1,
            doc: "workspace",
            device: "mac-1",
            seq: 1,
            hlc: HLC(ms: 1001, counter: 0),
            type: "terminal_preset.upsert",
            payload: Payload(
                id: "p-agy",
                name: "agy",
                createdAt: 1001,
                command: "agy",
                hostCommands: ["linux-dev": "/usr/local/bin/agy"]
            )
        )
        try doc.apply(upsert)

        let stored = try XCTUnwrap(doc.terminalPresets?["p-agy"])
        XCTAssertEqual(stored.name, "agy")
        XCTAssertEqual(stored.command, "agy")
        XCTAssertEqual(stored.hostCommands?["linux-dev"], "/usr/local/bin/agy")
        XCTAssertFalse(stored.deleted)

        let preset = TerminalPreset(
            id: "p-agy",
            name: stored.name,
            command: stored.command,
            hostCommands: stored.hostCommands ?? [:],
            createdAt: stored.createdAt
        )
        XCTAssertEqual(preset.resolveCommand(hostID: ""), "agy")
        XCTAssertEqual(preset.resolveCommand(hostID: "linux-dev"), "/usr/local/bin/agy")

        let del = Op(
            v: 1,
            doc: "workspace",
            device: "mac-1",
            seq: 2,
            hlc: HLC(ms: 1002, counter: 0),
            type: "terminal_preset.delete",
            payload: Payload(id: "p-agy")
        )
        try doc.apply(del)
        XCTAssertEqual(doc.terminalPresets?["p-agy"]?.deleted, true)
    }

    func testProjectTerminalDecodesWireShape() throws {
        let json = """
        {"address":"t9","project_id":"proj-1","name":"agy","preset_id":"p-agy","status":"running","cwd":"/repo"}
        """.data(using: .utf8)!
        let decoded = try JSONDecoder().decode(ProjectTerminal.self, from: json)
        XCTAssertEqual(decoded.address, "t9")
        XCTAssertEqual(decoded.projectID, "proj-1")
        XCTAssertEqual(decoded.name, "agy")
        XCTAssertEqual(decoded.presetID, "p-agy")
        XCTAssertEqual(decoded.status, "running")
        XCTAssertEqual(decoded.cwd, "/repo")
    }
}
