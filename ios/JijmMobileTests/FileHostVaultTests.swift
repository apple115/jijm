import Foundation
import XCTest
@testable import JijmMobile

/// The simulator's file fallback must behave exactly like the Keychain vault:
/// insertion order, a stable host key, in-place re-save, last-used and removal.
final class FileHostVaultTests: XCTestCase {
    private var directory: URL!

    override func setUpWithError() throws {
        directory = FileManager.default.temporaryDirectory
            .appendingPathComponent("jijm-file-vault-\(UUID().uuidString)", isDirectory: true)
    }

    override func tearDownWithError() throws {
        if let directory {
            try? FileManager.default.removeItem(at: directory)
        }
    }

    private func pairing(
        host: String?,
        device: String,
        name: String = "Mac",
        workspace: String? = nil,
        kind: String? = nil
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

    func testMissingFileIsAnEmptyVault() throws {
        let vault = FileHostVault(directory: directory)

        XCTAssertEqual(try vault.loadAll(), [])
        XCTAssertNil(try vault.lastUsedID())
        XCTAssertFalse(FileManager.default.fileExists(
            atPath: directory.appendingPathComponent(FileHostVault.fileName).path
        ))
    }

    func testSaveLoadKeepsInsertionOrderAndStableKeys() throws {
        let first = pairing(host: "0123456789abcdef", device: "device-1", name: "Studio")
        let second = pairing(host: "fedcba9876543210", device: "device-2", name: "VPS")
        let vault = FileHostVault(directory: directory)

        try vault.save(first)
        try vault.save(second)

        XCTAssertEqual(try vault.loadAll(), [first, second])
        XCTAssertEqual(
            try vault.loadAll().map(\.hostKey),
            ["0123456789abcdef", "fedcba9876543210"]
        )
        XCTAssertNil(try vault.lastUsedID())
    }

    func testOldLinkUsesDeviceIDAsStableKey() throws {
        let old = pairing(host: nil, device: "old-device")
        let vault = FileHostVault(directory: directory)

        try vault.save(old)

        XCTAssertEqual(try vault.loadAll().map(\.hostKey), ["old-device"])
    }

    func testResaveKeepsItsPositionAndUpdatesTheContent() throws {
        let first = pairing(host: "0123456789abcdef", device: "device-1", name: "Studio")
        let second = pairing(host: "fedcba9876543210", device: "device-2", name: "VPS")
        let vault = FileHostVault(directory: directory)
        try vault.save(first)
        try vault.save(second)

        var renamed = first
        renamed.deviceName = "Studio (renamed)"
        try vault.save(renamed)

        XCTAssertEqual(try vault.loadAll(), [renamed, second])
        XCTAssertEqual(try vault.loadAll().map(\.hostKey), [first.hostKey, second.hostKey])
    }

    func testLastUsedCanBeMarkedAndIsClearedOnlyWithItsHost() throws {
        let first = pairing(host: "0123456789abcdef", device: "device-1")
        let second = pairing(host: "fedcba9876543210", device: "device-2")
        let vault = FileHostVault(directory: directory)
        try vault.save(first)
        try vault.save(second)

        try vault.markUsed(id: "")
        XCTAssertNil(try vault.lastUsedID(), "an empty id is ignored")

        try vault.markUsed(id: second.hostKey)
        XCTAssertEqual(try vault.lastUsedID(), second.hostKey)

        try vault.remove(id: first.hostKey)
        XCTAssertEqual(try vault.loadAll(), [second])
        XCTAssertEqual(try vault.lastUsedID(), second.hostKey)

        try vault.remove(id: second.hostKey)
        XCTAssertEqual(try vault.loadAll(), [])
        XCTAssertNil(try vault.lastUsedID())
    }

    func testRemoveIsIdempotent() throws {
        let host = pairing(host: "0123456789abcdef", device: "device-1")
        let vault = FileHostVault(directory: directory)
        try vault.save(host)

        try vault.remove(id: host.hostKey)
        try vault.remove(id: host.hostKey)

        XCTAssertEqual(try vault.loadAll(), [])
    }

    func testFileIsCreatedWith0600Permissions() throws {
        let host = pairing(host: "0123456789abcdef", device: "device-1")
        let vault = FileHostVault(directory: directory)
        try vault.save(host)

        let attributes = try FileManager.default.attributesOfItem(atPath: vault.fileURL.path)
        let permissions = try XCTUnwrap(attributes[.posixPermissions] as? NSNumber)
        XCTAssertEqual(permissions.intValue & 0o777, 0o600)
    }

    func testASecondInstanceReadsTheSameFileAcrossLaunches() throws {
        let host = pairing(
            host: "0123456789abcdef",
            device: "device-1",
            workspace: "fedcba9876543210",
            kind: "macos"
        )

        do {
            let firstLaunch = FileHostVault(directory: directory)
            try firstLaunch.save(host)
            try firstLaunch.markUsed(id: host.hostKey)
        }

        let secondLaunch = FileHostVault(fileURL: directory.appendingPathComponent(FileHostVault.fileName))
        XCTAssertEqual(try secondLaunch.loadAll(), [host])
        XCTAssertEqual(try secondLaunch.lastUsedID(), host.hostKey)
    }

    func testCorruptFileIsBackedUpAndRebuilt() throws {
        try FileManager.default.createDirectory(
            at: directory, withIntermediateDirectories: true
        )
        let fileURL = directory.appendingPathComponent(FileHostVault.fileName)
        let corrupt = Data("{not json".utf8)
        try corrupt.write(to: fileURL)

        let vault = FileHostVault(directory: directory)
        XCTAssertEqual(try vault.loadAll(), [])
        XCTAssertEqual(
            try Data(contentsOf: directory.appendingPathComponent("hosts.json.bak")),
            corrupt,
            "the unreadable bytes are kept for diagnosis"
        )

        let host = pairing(host: "0123456789abcdef", device: "device-1")
        try vault.save(host)
        XCTAssertEqual(try FileHostVault(directory: directory).loadAll(), [host])
    }
}
