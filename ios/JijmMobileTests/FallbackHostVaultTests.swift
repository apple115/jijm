import Foundation
import Security
import XCTest
@testable import JijmMobile

/// Records every call and can throw one configured error. Shared with
/// `HostPoolTests` so the fallback selection is exercised end to end.
final class RecordingHostVault: HostVault, @unchecked Sendable {
    enum Call: Equatable {
        case loadAll
        case save(String)
        case remove(String)
        case lastUsedID
        case markUsed(String)
    }

    private let lock = NSLock()
    private var callsStorage: [Call] = []
    private var errorStorage: Error?

    init(error: Error? = nil) {
        errorStorage = error
    }

    var error: Error? {
        get {
            lock.lock()
            defer { lock.unlock() }
            return errorStorage
        }
        set {
            lock.lock()
            errorStorage = newValue
            lock.unlock()
        }
    }

    var calls: [Call] {
        lock.lock()
        defer { lock.unlock() }
        return callsStorage
    }

    private func record(_ call: Call) throws {
        lock.lock()
        callsStorage.append(call)
        let error = errorStorage
        lock.unlock()
        if let error { throw error }
    }

    func loadAll() throws -> [JijmPairing] {
        try record(.loadAll)
        return []
    }

    func save(_ pairing: JijmPairing) throws {
        try record(.save(pairing.hostKey))
    }

    func remove(id: String) throws {
        try record(.remove(id))
    }

    func lastUsedID() throws -> String? {
        try record(.lastUsedID)
        return nil
    }

    func markUsed(id: String) throws {
        try record(.markUsed(id))
    }
}

final class FallbackHostVaultTests: XCTestCase {
    private var directory: URL!

    override func setUpWithError() throws {
        directory = FileManager.default.temporaryDirectory
            .appendingPathComponent("jijm-fallback-vault-\(UUID().uuidString)", isDirectory: true)
    }

    override func tearDownWithError() throws {
        if let directory {
            try? FileManager.default.removeItem(at: directory)
        }
    }

    private func pairing(host: String = "0123456789abcdef", device: String = "device-1") -> JijmPairing {
        JijmPairing(
            deviceID: device,
            deviceName: "Studio",
            certFingerprint: String(repeating: "ab", count: 32),
            psk: Data(repeating: 0x11, count: 32),
            port: 47800,
            hosts: ["192.168.1.20"],
            hostID: host,
            kind: "macos"
        )
    }

    func testMissingEntitlementSwitchesToTheFileFallbackAndPersists() throws {
        let host = pairing()
        let primary = RecordingHostVault(
            error: KeychainError(status: errSecMissingEntitlement)
        )
        let fileVault = FileHostVault(directory: directory)
        let vault = FallbackHostVault(primary: primary, fallback: fileVault)

        XCTAssertFalse(vault.usesLocalFileFallback, "nothing switches before the first failure")

        try vault.save(host)
        try vault.markUsed(id: host.hostKey)

        XCTAssertTrue(vault.usesLocalFileFallback)
        XCTAssertEqual(try vault.loadAll(), [host])
        XCTAssertEqual(try vault.lastUsedID(), host.hostKey)
        // The same directory read by a fresh instance is a relaunch.
        XCTAssertEqual(try FileHostVault(directory: directory).loadAll(), [host])
    }

    func testAnotherKeychainErrorIsRethrownAndNeverTouchesTheFile() throws {
        let error = KeychainError(status: errSecInteractionNotAllowed)
        let primary = RecordingHostVault(error: error)
        let fileVault = FileHostVault(directory: directory)
        let vault = FallbackHostVault(primary: primary, fallback: fileVault)

        XCTAssertThrowsError(try vault.save(pairing())) { thrown in
            XCTAssertEqual(thrown as? KeychainError, error)
        }

        XCTAssertFalse(vault.usesLocalFileFallback)
        XCTAssertEqual(try fileVault.loadAll(), [])
        XCTAssertEqual(primary.calls, [.save(pairing().hostKey)])
    }

    func testWithoutAFallbackTheEntitlementErrorIsRethrown() throws {
        let error = KeychainError(status: errSecMissingEntitlement)
        let vault = FallbackHostVault(primary: RecordingHostVault(error: error))

        XCTAssertThrowsError(try vault.loadAll()) { thrown in
            XCTAssertEqual(thrown as? KeychainError, error)
        }
        XCTAssertFalse(vault.usesLocalFileFallback)
    }

    func testAfterTheSwitchEveryOperationGoesToTheFallback() throws {
        let host = pairing()
        let primary = RecordingHostVault(
            error: KeychainError(status: errSecMissingEntitlement)
        )
        let fileVault = FileHostVault(directory: directory)
        let vault = FallbackHostVault(primary: primary, fallback: fileVault)

        _ = try vault.loadAll()
        XCTAssertTrue(vault.usesLocalFileFallback)

        // If the wrapper went back to the primary, this would now succeed on
        // the primary and leave the file empty.
        primary.error = nil
        try vault.save(host)
        try vault.markUsed(id: host.hostKey)
        XCTAssertEqual(try vault.loadAll(), [host])
        try vault.remove(id: host.hostKey)
        XCTAssertEqual(try fileVault.loadAll(), [])
        XCTAssertEqual(primary.calls, [.loadAll], "the primary is never retried after switching")
    }
}
