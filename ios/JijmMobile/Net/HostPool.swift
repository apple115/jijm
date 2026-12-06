import Foundation
import Security

/// One paired host as the UI needs it: stable key, display name, platform kind
/// and its own connection state (spec 8.1).
struct HostEntry: Identifiable, Equatable, Sendable {
    let id: String
    var name: String
    var kind: String
    var state: ConnectionState
    /// The transport this host's own client is using; nil until it reports a
    /// ready connection.
    var path: ConnectionPath? = nil
}

extension HostEntry {
    var isOnline: Bool { state.isReady }

    var isConnecting: Bool {
        switch state {
        case .connecting, .authenticating, .reconnecting:
            return true
        default:
            return false
        }
    }

    /// Display label for the pairing's platform kind (spec 8.1).
    var kindLabel: String {
        switch kind.lowercased() {
        case "macos": return "macOS"
        case "linux": return "Linux"
        case "vps": return "VPS"
        case "ios": return "iOS"
        case "", "unknown": return "未知"
        default: return kind
        }
    }

    var stateLabel: String {
        if isOnline { return "在线" }
        if isConnecting { return "连接中" }
        return "离线"
    }
}

/// A client event tagged with the host connection that delivered it.
struct HostEvent: Sendable {
    let hostID: String
    let event: ClientEvent
}

/// One user-visible connection/projection notice.
struct SyncNotice: Equatable, Sendable {
    var text: String
    var isError: Bool

    init(_ text: String, isError: Bool = true) {
        self.text = text
        self.isError = isError
    }
}

/// Owns one `JijmClient` per vault entry. Chat-scoped calls go to the chat's
/// bound host; global calls go to the last-used host. Events feed the shared
/// projection cache; the host stays the only document writer.
@MainActor
final class HostPool {
    typealias ClientFactory =
        @Sendable (JijmPairing) -> any JijmClientProtocol

    private final class HostConnection {
        let id: String
        var pairing: JijmPairing
        let client: any JijmClientProtocol
        var eventTask: Task<Void, Never>?

        init(
            id: String,
            pairing: JijmPairing,
            client: any JijmClientProtocol
        ) {
            self.id = id
            self.pairing = pairing
            self.client = client
        }
    }

    /// Ordered exactly like the vault: the pairing list people saw.
    private(set) var entries: [HostEntry] = []
    private(set) var pairings: [JijmPairing] = []
    let events: AsyncStream<HostEvent>

    private let continuation: AsyncStream<HostEvent>.Continuation
    private let vault: any HostVault
    private let docs: LocalDocs?
    private let makeClient: ClientFactory
    var onNotice: (@Sendable (SyncNotice) -> Void)?

    private var connections: [String: HostConnection] = [:]
    /// The simulator's file fallback is a non-error state, but its notice is
    /// still shown once per launch rather than on every re-pair.
    private var fallbackNoticeShown = false

    init(
        vault: any HostVault,
        docs: LocalDocs?,
        makeClient: @escaping ClientFactory,
        onNotice: (@Sendable (SyncNotice) -> Void)? = nil
    ) {
        self.vault = vault
        self.docs = docs
        self.makeClient = makeClient
        self.onNotice = onNotice
        (events, continuation) = AsyncStream.makeStream(
            of: HostEvent.self,
            bufferingPolicy: .bufferingNewest(512)
        )
        load()
    }

    /// Production factory: one real client per pairing, persisting hello
    /// address refreshes under that host's own vault key.
    convenience init(
        vault: any HostVault = HostVaultFactory.make(),
        docs: LocalDocs?,
        onNotice: (@Sendable (SyncNotice) -> Void)? = nil
    ) {
        self.init(
            vault: vault,
            docs: docs,
            makeClient: { pairing in
                JijmClient(
                    pairing: pairing,
                    store: HostVaultPairingStore(vault: vault, id: pairing.hostKey)
                )
            },
            onNotice: onNotice
        )
    }

    // MARK: - Loading

    /// Reads the vault, imports the legacy single pairing on first launch and
    /// creates one client per host. The clients connect later, when the app
    /// foregrounds.
    func load() {
        let loaded: [JijmPairing]
        do {
            loaded = try vault.loadAll()
            if vault.usesLocalFileFallback {
                ConnectionLog.shared.info(
                    "host vault using local file fallback (simulator)"
                )
            }
        } catch {
            ConnectionLog.shared.error(
                "host vault load failed error=\(String(describing: error))"
            )
            loaded = []
        }
        pairings = loaded
        for pairing in loaded {
            addConnection(pairing)
        }
        for pairing in loaded {
            let id = pairing.hostKey
            guard let client = connections[id]?.client else { continue }
            Task { [weak self] in
                let state = await client.currentState()
                self?.applyInitialState(id: id, state: state)
            }
        }
        ConnectionLog.shared.info(
            "host pool loaded hosts=\(loaded.count) last_used=\(resolvedLastUsedID() ?? "none")"
        )
    }

    // MARK: - Connection lifecycle

    func connect() async {
        guard !connections.isEmpty else { return }
        let clients = connections.map { ($0.key, $0.value.client) }
        await withTaskGroup(of: (String, ConnectionState).self) { group in
            for (id, client) in clients {
                group.addTask {
                    await client.connect()
                    return (id, await client.currentState())
                }
            }
            for await (id, state) in group {
                updateState(id: id, state: state)
            }
        }
    }

    func preferEmbeddedTailscale(preserveHealthyConnection: Bool) async {
        let clients = connections.values.compactMap { $0.client as? JijmClient }
        await withTaskGroup(of: Void.self) { group in
            for client in clients {
                group.addTask {
                    await client.preferEmbeddedTailscale(preserveHealthyConnection: preserveHealthyConnection)
                }
            }
        }
    }

    func leaveEmbeddedTailscale() async {
        let clients = connections.values.compactMap { $0.client as? JijmClient }
        await withTaskGroup(of: Void.self) { group in
            for client in clients {
                group.addTask {
                    await client.leaveEmbeddedTailscale()
                }
            }
        }
    }

    func disconnect() async {
        let clients = connections.map { ($0.key, $0.value.client) }
        await withTaskGroup(of: Void.self) { group in
            for (_, client) in clients {
                group.addTask { await client.disconnect() }
            }
        }
        for (id, client) in clients {
            updateState(id: id, state: await client.currentState())
        }
    }

    /// Adds or updates one host and connects it without touching the others.
    /// Returns whether this host's first connection is ready.
    @discardableResult
    func pair(with pairing: JijmPairing) async throws -> Bool {
        try pairing.validate()
        do {
            try vault.save(pairing)
            try vault.markUsed(id: pairing.hostKey)
            if vault.usesLocalFileFallback {
                notifyLocalFallbackOnce()
            }
        } catch let error as KeychainError where error.status == errSecMissingEntitlement {
            // No fallback was available. Keep the host for this run so
            // QR/link pairing still connects, and say so plainly.
            if vault.usesLocalFileFallback {
                notifyLocalFallbackOnce()
            } else {
                onNotice?(SyncNotice(
                    "Keychain 不可用，配对仅在本次运行有效",
                    isError: true
                ))
            }
        }

        if let connection = connections[pairing.hostKey] {
            connection.pairing = pairing
            try await connection.client.pair(with: pairing)
            if let index = pairings.firstIndex(where: { $0.hostKey == pairing.hostKey }) {
                pairings[index] = pairing
            }
            updateEntryMetadata(id: pairing.hostKey, pairing: pairing)
        } else {
            pairings.append(pairing)
            addConnection(pairing)
        }

        guard let client = connections[pairing.hostKey]?.client else { return false }
        await client.connect()
        let state = await client.currentState()
        updateState(id: pairing.hostKey, state: state)
        return state.isReady
    }

    /// Removes the current (last-used) host, or every host when `all` is true.
    /// Other hosts keep their live connections.
    func unpair(all: Bool = false) async {
        let targets: [String]
        if all {
            targets = entries.map(\.id)
        } else if let id = resolvedLastUsedID() {
            targets = [id]
        } else {
            targets = []
        }
        for id in targets {
            await removeConnection(id: id)
        }
    }

    /// Removes one host pairing. Every other host keeps its connection.
    func unpair(hostID id: String) async {
        await removeConnection(id: id)
    }

    /// Disconnects one host but keeps its pairing, so Settings can stop a
    /// connection without forgetting the machine.
    func disconnect(hostID id: String) async {
        guard let client = connections[id]?.client else { return }
        await client.disconnect()
        updateState(id: id, state: await client.currentState())
    }

    /// The explicit recovery path for a stale cache: backs up and clears the
    /// local projection, then reconnects this host so its live events refill
    /// the cache. Returns the backup directory URL, if one was written.
    @discardableResult
    func resetLocalWorkspace(hostID id: String) async throws -> URL? {
        guard let docs else { return nil }
        let backup = try docs.resetForRepair()
        ConnectionLog.shared.info(
            "host pool reset local projection host=\(id) backup=\(backup?.lastPathComponent ?? "none")"
        )
        if let client = connections[id]?.client {
            await client.disconnect()
            await client.connect()
            updateState(id: id, state: await client.currentState())
        }
        return backup
    }

    // MARK: - Lookup and routing

    var aggregateState: ConnectionState {
        if entries.isEmpty { return .unpaired }
        if entries.contains(where: { $0.state.isReady }) { return .ready }
        if entries.contains(where: { Self.isConnecting($0.state) }) { return .connecting }
        return .disconnected
    }

    func state(for id: String) -> ConnectionState {
        entries.first { $0.id == id }?.state ?? .unpaired
    }

    var lastUsedID: String? {
        resolvedLastUsedID()
    }

    /// The client of one paired host; nil when it is not in the vault.
    func client(forHost id: String) -> (any JijmClientProtocol)? {
        connections[id]?.client
    }

    /// Persists the last-used host without changing vault order (spec 8.1).
    func markUsed(hostID id: String) {
        guard connections[id] != nil else { return }
        try? vault.markUsed(id: id)
    }

    func currentPairing() -> JijmPairing? {
        if let id = resolvedLastUsedID(), let pairing = connections[id]?.pairing {
            return pairing
        }
        return pairings.first
    }

    /// The chat's bound host from its workspace row. Nil for an unbound chat
    /// or a phone placeholder row (this device's id).
    func hostID(forChat chatID: String) -> String? {
        guard let docs,
              let row = docs.workspaceSnapshot().chats[chatID],
              !row.hostId.isEmpty,
              row.hostId != docs.deviceID else {
            return nil
        }
        return row.hostId
    }

    /// Chat-scoped operations go to the bound host; an unbound chat uses the
    /// last-used host. A chat bound to a host that is not paired has no
    /// client rather than silently executing somewhere else.
    func client(forChat chatID: String) -> (any JijmClientProtocol)? {
        if let hostID = hostID(forChat: chatID) {
            return connections[hostID]?.client
        }
        return lastUsedClient()
    }

    /// Global operations (shell, computer, git, runs, new chat) go to the
    /// last-used host.
    func lastUsedClient() -> (any JijmClientProtocol)? {
        guard let id = resolvedLastUsedID() else { return nil }
        return connections[id]?.client
    }

    /// A ready host id, preferring last-used. Nil while every host is down.
    func readyHostID() -> String? {
        if let id = resolvedLastUsedID(), state(for: id).isReady {
            return id
        }
        return entries.first(where: { $0.state.isReady })?.id
    }

    /// A ready client, preferring last-used. Used for the connection-path
    /// label; nil while every host is down.
    func readyClient() -> (any JijmClientProtocol)? {
        guard let id = readyHostID() else { return nil }
        return connections[id]?.client
    }

    // MARK: - Internals

    private func addConnection(_ pairing: JijmPairing) {
        let id = pairing.hostKey
        guard connections[id] == nil else { return }
        let client = makeClient(pairing)
        let connection = HostConnection(id: id, pairing: pairing, client: client)
        connections[id] = connection
        entries.append(HostEntry(
            id: id,
            name: entryName(pairing),
            kind: entryKind(pairing),
            state: .disconnected
        ))

        let stream = client.events
        connection.eventTask = Task { [weak self] in
            for await event in stream {
                guard let self else { return }
                self.receive(event, from: id)
            }
        }
    }

    private func removeConnection(id: String) async {
        guard let connection = connections.removeValue(forKey: id) else { return }
        connection.eventTask?.cancel()
        await connection.client.disconnect()
        entries.removeAll { $0.id == id }
        pairings.removeAll { $0.hostKey == id }
        try? vault.remove(id: id)
    }

    private func receive(_ event: ClientEvent, from id: String) {
        // A removed host's task may still hand over one buffered event.
        guard connections[id] != nil else { return }
        if case .state(let state) = event {
            updateState(id: id, state: state)
        }
        continuation.yield(HostEvent(hostID: id, event: event))
    }

    private func updateState(id: String, state: ConnectionState) {
        guard let index = entries.firstIndex(where: { $0.id == id }) else { return }
        entries[index].state = state
    }

    /// A load-time probe only fills the initial placeholder. A client that
    /// already reported a newer state must not be dragged back by a late
    /// answer.
    private func applyInitialState(id: String, state: ConnectionState) {
        guard let index = entries.firstIndex(where: { $0.id == id }),
              entries[index].state == .disconnected else {
            return
        }
        entries[index].state = state
    }

    /// The simulator keeps its pairing on disk; say so once, as information
    /// rather than the old "this launch only" error.
    private func notifyLocalFallbackOnce() {
        guard !fallbackNoticeShown else { return }
        fallbackNoticeShown = true
        onNotice?(SyncNotice(
            "配对已保存在本地（仅模拟器）",
            isError: false
        ))
    }

    private func updateEntryMetadata(id: String, pairing: JijmPairing) {
        guard let index = entries.firstIndex(where: { $0.id == id }) else { return }
        entries[index].name = entryName(pairing)
        entries[index].kind = entryKind(pairing)
    }

    private func resolvedLastUsedID() -> String? {
        if let id = (try? vault.lastUsedID()) ?? nil, connections[id] != nil {
            return id
        }
        return entries.first?.id
    }

    private func entryName(_ pairing: JijmPairing) -> String {
        if let name = docs?.workspaceSnapshot().hosts[pairing.hostKey]?.name,
           !name.isEmpty {
            return name
        }
        if !pairing.deviceName.isEmpty { return pairing.deviceName }
        return pairing.hostKey
    }

    private func entryKind(_ pairing: JijmPairing) -> String {
        if let kind = docs?.workspaceSnapshot().hosts[pairing.hostKey]?.kind,
           !kind.isEmpty {
            return kind
        }
        return pairing.kind ?? "unknown"
    }

    private static func isConnecting(_ state: ConnectionState) -> Bool {
        switch state {
        case .connecting, .authenticating, .reconnecting:
            return true
        default:
            return false
        }
    }
}
