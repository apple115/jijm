import Foundation
import XCTest
@testable import JijmMobile

final class HostVaultTests: XCTestCase {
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

    func testRoundTripKeepsInsertionOrderAndUsesStableKeys() throws {
        let first = pairing(host: "0123456789abcdef", device: "device-1", name: "Studio")
        let second = pairing(host: "fedcba9876543210", device: "device-2", name: "VPS")
        let vault = MemoryHostVault()

        try vault.save(first)
        try vault.save(second)

        XCTAssertEqual(try vault.loadAll(), [first, second])
        XCTAssertEqual(try vault.loadAll().map(\.hostKey), ["0123456789abcdef", "fedcba9876543210"])
        XCTAssertNil(try vault.lastUsedID())

        try vault.markUsed(id: second.hostKey)
        XCTAssertEqual(try vault.lastUsedID(), second.hostKey)

        try vault.save(first)
        XCTAssertEqual(try vault.loadAll(), [first, second], "a re-save keeps its position")

        try vault.remove(id: first.hostKey)
        XCTAssertEqual(try vault.loadAll(), [second])
        XCTAssertEqual(try vault.lastUsedID(), second.hostKey)

        try vault.remove(id: second.hostKey)
        XCTAssertEqual(try vault.loadAll(), [])
        XCTAssertNil(try vault.lastUsedID())
    }

    func testOldLinkUsesDeviceIDAsStableKey() throws {
        let old = pairing(host: nil, device: "old-device")
        let vault = MemoryHostVault()

        try vault.save(old)

        XCTAssertEqual(try vault.loadAll().map(\.hostKey), ["old-device"])
        XCTAssertEqual(vault.ids(), ["old-device"])
    }

    func testLoadImportsLegacyPairingOnceAndMakesItLastUsed() throws {
        let legacyPairing = pairing(
            host: "0123456789abcdef",
            device: "device-1",
            name: "Legacy Mac",
            workspace: "fedcba9876543210",
            kind: "macos"
        )
        let legacy = MemoryPairingStore(initial: legacyPairing)
        let vault = MemoryHostVault(legacy: legacy)

        let loaded = try vault.loadAll()

        XCTAssertEqual(loaded, [legacyPairing])
        XCTAssertEqual(try vault.lastUsedID(), legacyPairing.hostKey)
        XCTAssertNil(try legacy.load(), "the legacy single item is deleted after the vault write")

        XCTAssertEqual(try vault.loadAll(), [legacyPairing], "a second load does not import again")
        XCTAssertEqual(vault.ids(), [legacyPairing.hostKey])
    }

    func testLegacyItemSurvivesWhenTheVaultWriteFails() throws {
        let legacyPairing = pairing(host: "0123456789abcdef", device: "device-1")
        let legacy = MemoryPairingStore(initial: legacyPairing)
        let vault = MemoryHostVault(legacy: legacy)
        vault.failNextSave = true

        XCTAssertThrowsError(try vault.loadAll())

        XCTAssertNotNil(try legacy.load(), "the legacy item is only deleted after a successful write")
        // A later load retries the import; an item left by the failed write
        // would make it skip the legacy store and leave the item behind.
        XCTAssertEqual(try vault.loadAll(), [legacyPairing])
        XCTAssertNil(try legacy.load())
    }

    func testNonEmptyVaultDoesNotImportTheLegacyItem() throws {
        let stored = pairing(host: "fedcba9876543210", device: "device-2")
        let legacyPairing = pairing(host: "0123456789abcdef", device: "device-1")
        let legacy = MemoryPairingStore(initial: legacyPairing)
        let vault = MemoryHostVault(legacy: legacy)
        try vault.save(stored)

        XCTAssertEqual(try vault.loadAll(), [stored])
        XCTAssertNotNil(try legacy.load())
    }
}

private extension MemoryHostVault {
    func ids() -> [String] {
        ((try? loadAll()) ?? []).map(\.hostKey)
    }
}
