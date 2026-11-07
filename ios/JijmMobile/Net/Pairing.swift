import Foundation
import Security

enum PairingError: Error, Equatable {
    case notAJijmPairingURI
    case unsupportedVersion
    case missingDeviceID
    case invalidPSK
    case invalidPort
    case invalidFingerprint
    case noHosts
    case encodingFailed
}

/// The content of a `jijm://pair?...` link (spec §9.1).
struct JijmPairing: Codable, Equatable, Sendable {
    static let protocolVersion = 1
    static let pskSize = 32
    static let defaultPort = 47800
    static let minPort = 1024
    static let maxPort = 65535

    var version: Int
    var deviceID: String
    var deviceName: String
    var certFingerprint: String
    var psk: Data
    var port: Int
    var hosts: [String]

    init(
        version: Int = JijmPairing.protocolVersion,
        deviceID: String,
        deviceName: String,
        certFingerprint: String,
        psk: Data,
        port: Int,
        hosts: [String]
    ) {
        self.version = version
        self.deviceID = deviceID
        self.deviceName = deviceName
        self.certFingerprint = certFingerprint
        self.psk = psk
        self.port = port
        self.hosts = hosts
    }

    init(string raw: String) throws {
        guard let components = URLComponents(string: raw),
              components.scheme?.lowercased() == "jijm",
              components.host?.lowercased() == "pair" else {
            throw PairingError.notAJijmPairingURI
        }
        let items = components.queryItems ?? []
        func first(_ name: String) -> String? {
            items.first { $0.name == name }?.value
        }

        guard let versionText = first("v"), let version = Int(versionText),
              version == Self.protocolVersion else {
            throw PairingError.unsupportedVersion
        }
        guard let deviceID = first("device_id"), !deviceID.isEmpty else {
            throw PairingError.missingDeviceID
        }
        guard let portText = first("port"), let port = Int(portText),
              (Self.minPort...Self.maxPort).contains(port) else {
            throw PairingError.invalidPort
        }
        guard let pskText = first("psk"),
              let psk = Data(base64URLEncoded: pskText),
              psk.count == Self.pskSize else {
            throw PairingError.invalidPSK
        }
        guard let fingerprint = first("fp"),
              Self.isValidFingerprint(fingerprint) else {
            throw PairingError.invalidFingerprint
        }
        let hosts = items.filter { $0.name == "host" }.compactMap(\.value)
        guard !hosts.isEmpty, hosts.allSatisfy({ !$0.trimmingCharacters(in: .whitespaces).isEmpty }) else {
            throw PairingError.noHosts
        }

        let nameData = first("name").flatMap { Data(base64URLEncoded: $0) }
        let name = nameData.map { String(decoding: $0, as: UTF8.self) } ?? ""

        self.init(
            version: version,
            deviceID: deviceID,
            deviceName: name,
            certFingerprint: fingerprint.lowercased(),
            psk: psk,
            port: port,
            hosts: hosts
        )
    }

    init(url: URL) throws {
        try self.init(string: url.absoluteString)
    }

    /// Renders the pairing link. The PSK is part of the link and must be
    /// treated as a secret: never log it.
    func uri() throws -> String {
        try validate()
        guard let nameData = deviceName.data(using: .utf8) else {
            throw PairingError.encodingFailed
        }
        var components = URLComponents()
        components.scheme = "jijm"
        components.host = "pair"
        components.queryItems = [
            URLQueryItem(name: "v", value: String(version)),
            URLQueryItem(name: "device_id", value: deviceID),
            URLQueryItem(name: "name", value: nameData.base64URLEncodedString),
            URLQueryItem(name: "port", value: String(port)),
            URLQueryItem(name: "fp", value: certFingerprint.lowercased()),
            URLQueryItem(name: "psk", value: psk.base64URLEncodedString)
        ] + hosts.map { URLQueryItem(name: "host", value: $0) }
        guard let uri = components.string else {
            throw PairingError.encodingFailed
        }
        return uri
    }

    func validate() throws {
        guard version == Self.protocolVersion else { throw PairingError.unsupportedVersion }
        guard !deviceID.isEmpty else { throw PairingError.missingDeviceID }
        guard (Self.minPort...Self.maxPort).contains(port) else { throw PairingError.invalidPort }
        guard psk.count == Self.pskSize else { throw PairingError.invalidPSK }
        guard Self.isValidFingerprint(certFingerprint) else { throw PairingError.invalidFingerprint }
        guard !hosts.isEmpty,
              hosts.allSatisfy({ !$0.trimmingCharacters(in: .whitespaces).isEmpty }) else {
            throw PairingError.noHosts
        }
    }

    private static func isValidFingerprint(_ fingerprint: String) -> Bool {
        guard fingerprint.count == 64 else { return false }
        return fingerprint.allSatisfy(\.isHexDigit)
    }
}

// MARK: - Storage

/// Pairing persistence. The app stores the pairing in the Keychain; tests
/// inject an in-memory implementation.
protocol PairingStore: Sendable {
    func load() throws -> JijmPairing?
    func save(_ pairing: JijmPairing) throws
    func delete() throws
}

struct KeychainError: Error, Equatable {
    let status: OSStatus
}

struct KeychainPairingStore: PairingStore {
    static let defaultService = "dev.jijm.mobile.pairing"
    static let defaultAccount = "default"

    let service: String
    let account: String

    init(service: String = KeychainPairingStore.defaultService,
         account: String = KeychainPairingStore.defaultAccount) {
        self.service = service
        self.account = account
    }

    private var baseQuery: [String: Any] {
        [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service,
            kSecAttrAccount as String: account
        ]
    }

    func load() throws -> JijmPairing? {
        var query = baseQuery
        query[kSecReturnData as String] = true
        query[kSecMatchLimit as String] = kSecMatchLimitOne

        var item: CFTypeRef?
        let status = SecItemCopyMatching(query as CFDictionary, &item)
        if status == errSecItemNotFound { return nil }
        guard status == errSecSuccess else { throw KeychainError(status: status) }
        guard let data = item as? Data else { return nil }
        return try JSONDecoder().decode(JijmPairing.self, from: data)
    }

    func save(_ pairing: JijmPairing) throws {
        let data = try JSONEncoder().encode(pairing)
        var query = baseQuery
        let attributes: [String: Any] = [
            kSecValueData as String: data,
            kSecAttrAccessible as String: kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly
        ]

        let updateStatus = SecItemUpdate(query as CFDictionary, attributes as CFDictionary)
        if updateStatus == errSecSuccess { return }
        guard updateStatus == errSecItemNotFound else { throw KeychainError(status: updateStatus) }

        query.merge(attributes) { _, new in new }
        let addStatus = SecItemAdd(query as CFDictionary, nil)
        guard addStatus == errSecSuccess else { throw KeychainError(status: addStatus) }
    }

    func delete() throws {
        let status = SecItemDelete(baseQuery as CFDictionary)
        guard status == errSecSuccess || status == errSecItemNotFound else {
            throw KeychainError(status: status)
        }
    }
}

/// In-memory store for unit tests and previews.
final class MemoryPairingStore: PairingStore, @unchecked Sendable {
    private let lock = NSLock()
    private var pairing: JijmPairing?

    init(initial: JijmPairing? = nil) {
        pairing = initial
    }

    func load() throws -> JijmPairing? {
        lock.lock()
        defer { lock.unlock() }
        return pairing
    }

    func save(_ pairing: JijmPairing) throws {
        lock.lock()
        defer { lock.unlock() }
        self.pairing = pairing
    }

    func delete() throws {
        lock.lock()
        defer { lock.unlock() }
        pairing = nil
    }
}
