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
    case invalidRelay
    case invalidRoom
    case invalidWorkspaceID
    case invalidHostID
    case invalidKind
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
    /// Optional WSS base for a user-deployed Cloudflare relay. Relay and room
    /// are either both present or both absent; old links leave them absent.
    var relay: String?
    /// 16 random bytes as 32 lowercase hex characters, shared only through the
    /// pairing link and Keychain.
    var room: String?
    /// The workspace this host belongs to (spec 8.1). Old links omit it; sync
    /// stays off until the person re-pairs with a current link.
    var workspaceID: String?
    /// The host's stable id, written into workspace rows.
    var hostID: String?
    /// macos, linux or vps. Display only; nil on old links.
    var kind: String?

    init(
        version: Int = JijmPairing.protocolVersion,
        deviceID: String,
        deviceName: String,
        certFingerprint: String,
        psk: Data,
        port: Int,
        hosts: [String],
        relay: String? = nil,
        room: String? = nil,
        workspaceID: String? = nil,
        hostID: String? = nil,
        kind: String? = nil
    ) {
        self.version = version
        self.deviceID = deviceID
        self.deviceName = deviceName
        self.certFingerprint = certFingerprint
        self.psk = psk
        self.port = port
        self.hosts = hosts
        self.relay = relay
        self.room = room
        self.workspaceID = workspaceID
        self.hostID = hostID
        self.kind = kind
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
        var hosts = items.filter { $0.name == "host" }.compactMap(\.value)
        guard hosts.allSatisfy({ !$0.trimmingCharacters(in: .whitespaces).isEmpty }) else {
            throw PairingError.noHosts
        }

        // `host` already carries one or more connect addresses. The workspace
        // contract reuses the same parameter for the host id, so a value that
        // is a 16-character lowercase hex id is claimed as the id and the
        // remaining values stay addresses. Old links have neither workspace
        // nor kind and keep every host value as an address.
        let workspaceText = (first("workspace") ?? "")
            .trimmingCharacters(in: .whitespacesAndNewlines)
        let kindText = (first("kind") ?? "")
            .trimmingCharacters(in: .whitespacesAndNewlines)
        var hostID = first("host_id").flatMap { Self.validHostID($0) }
        let hasWorkspaceFields = !workspaceText.isEmpty || !kindText.isEmpty
        if hostID == nil, hasWorkspaceFields,
           let index = hosts.firstIndex(where: Self.isHostID) {
            hostID = hosts.remove(at: index)
        }
        if let hostID {
            hosts.removeAll { $0 == hostID }
        }
        let workspaceID = Self.validWorkspaceID(workspaceText)
        let kind = Self.validKind(kindText)

        let relayText = (first("relay") ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        let roomText = (first("room") ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        let relay: String?
        let room: String?
        if relayText.isEmpty && roomText.isEmpty {
            relay = nil
            room = nil
        } else {
            guard !relayText.isEmpty, !roomText.isEmpty,
                  let canonicalRelay = Self.canonicalRelay(relayText, allowHTTPS: true) else {
                throw PairingError.invalidRelay
            }
            guard Self.isValidRoom(roomText) else {
                throw PairingError.invalidRoom
            }
            relay = canonicalRelay
            room = roomText
        }
        guard !hosts.isEmpty || relay != nil else {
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
            hosts: hosts,
            relay: relay,
            room: room,
            workspaceID: workspaceID,
            hostID: hostID,
            kind: kind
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
        var queryItems = [
            URLQueryItem(name: "v", value: String(version)),
            URLQueryItem(name: "device_id", value: deviceID),
            URLQueryItem(name: "name", value: nameData.base64URLEncodedString),
            URLQueryItem(name: "port", value: String(port)),
            URLQueryItem(name: "fp", value: certFingerprint.lowercased()),
            URLQueryItem(name: "psk", value: psk.base64URLEncodedString)
        ]
        if let relay, let room {
            queryItems.append(URLQueryItem(name: "relay", value: relay))
            queryItems.append(URLQueryItem(name: "room", value: room))
        }
        if let workspaceID {
            queryItems.append(URLQueryItem(name: "workspace", value: workspaceID))
        }
        if let kind {
            queryItems.append(URLQueryItem(name: "kind", value: kind))
        }
        if let hostID {
            queryItems.append(URLQueryItem(name: "host", value: hostID))
        }
        queryItems += hosts.map { URLQueryItem(name: "host", value: $0) }
        components.queryItems = queryItems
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
        if let workspaceID, !Self.isWorkspaceID(workspaceID) {
            throw PairingError.invalidWorkspaceID
        }
        if let hostID, !Self.isHostID(hostID) {
            throw PairingError.invalidHostID
        }
        if let kind, !Self.isValidKind(kind) {
            throw PairingError.invalidKind
        }

        guard (relay == nil) == (room == nil) else {
            throw PairingError.invalidRelay
        }
        if relay == nil, room == nil {
            guard !hosts.isEmpty,
                  hosts.allSatisfy({ !$0.trimmingCharacters(in: .whitespaces).isEmpty }) else {
                throw PairingError.noHosts
            }
        } else {
            guard let relay, let canonical = Self.canonicalRelay(relay), canonical == relay else {
                throw PairingError.invalidRelay
            }
            guard let room, Self.isValidRoom(room) else {
                throw PairingError.invalidRoom
            }
            guard hosts.allSatisfy({ !$0.trimmingCharacters(in: .whitespaces).isEmpty }) else {
                throw PairingError.noHosts
            }
        }
    }

    private static func isValidFingerprint(_ fingerprint: String) -> Bool {
        guard fingerprint.count == 64 else { return false }
        return fingerprint.allSatisfy(\.isHexDigit)
    }

    static func isValidRoom(_ room: String) -> Bool {
        guard room.count == 32 else { return false }
        return room.allSatisfy { ("0"..."9").contains($0) || ("a"..."f").contains($0) }
    }

    /// Workspace and host ids are 16 lowercase hex characters (spec 7.8).
    static func isWorkspaceID(_ id: String) -> Bool {
        isLowerHex16(id)
    }

    static func isHostID(_ id: String) -> Bool {
        isLowerHex16(id)
    }

    static func isValidKind(_ kind: String) -> Bool {
        kind == "macos" || kind == "linux" || kind == "vps"
    }

    private static func isLowerHex16(_ value: String) -> Bool {
        guard value.count == 16 else { return false }
        return value.utf8.allSatisfy {
            ($0 >= 0x30 && $0 <= 0x39) || ($0 >= 0x61 && $0 <= 0x66)
        }
    }

    private static func validWorkspaceID(_ raw: String) -> String? {
        isWorkspaceID(raw) ? raw : nil
    }

    private static func validHostID(_ raw: String) -> String? {
        isHostID(raw) ? raw : nil
    }

    private static func validKind(_ raw: String) -> String? {
        isValidKind(raw) ? raw : nil
    }

    /// Canonicalizes a relay base: `wss` everywhere, `ws` only for loopback
    /// (the simulator's local fixture), no trailing slash. Both `hello` and
    /// pairing links may deliver the desktop's configured `https` URL, which
    /// becomes `wss`.
    static func canonicalRelay(_ raw: String, allowHTTPS: Bool = false) -> String? {
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty,
              var components = URLComponents(string: trimmed),
              var scheme = components.scheme?.lowercased() else {
            return nil
        }
        if allowHTTPS {
            switch scheme {
            case "https": scheme = "wss"
            case "http": scheme = "ws"
            default: break
            }
        }
        guard let host = components.host, !host.isEmpty,
              components.user == nil, components.password == nil,
              components.query == nil, components.fragment == nil else {
            return nil
        }
        switch scheme {
        case "wss":
            break
        case "ws":
            guard isLoopbackHost(host) else { return nil }
        default:
            return nil
        }
        components.scheme = scheme
        var path = components.percentEncodedPath
        while path.hasSuffix("/") {
            path.removeLast()
        }
        components.percentEncodedPath = path
        return components.string
    }

    static func relayHost(_ relay: String) -> String? {
        URLComponents(string: relay)?.host
    }

    private static func isLoopbackHost(_ host: String) -> Bool {
        let normalized = host.lowercased()
            .trimmingCharacters(in: CharacterSet(charactersIn: "[]"))
        switch normalized {
        case "127.0.0.1", "::1", "localhost": return true
        default: return false
        }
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
