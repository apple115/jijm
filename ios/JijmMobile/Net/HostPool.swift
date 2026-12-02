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

/// Owns one `JijmClient` per vault entry. Chat-scoped calls go to the chat's
/// bound host; global calls go to the last-used host. One `SyncSession` per
/// host runs against the shared `LocalDocs`, serialized by its coordinator.
@MainActor
final class HostPool {
    typealias ClientFactory =
        @Sendable (JijmPairing) -> any JijmClientProtocol & SyncClient

    private final class HostConnection {
        let id: String
        var pairing: JijmPairing
        let client: any JijmClientProtocol & SyncClient
        var syncCoordinator: SyncCoordinator?
        var eventTask: Task<Void, Never>?

        init(
            id: String,
            pairing: JijmPairing,
            client: any JijmClientProtocol & SyncClient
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
    /// Hosts already told about a non-empty workspace that does not match
    /// their pairing; one notice per app run.
    private var mismatchNoticed: Set<String> = []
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
                if state.isReady { handleReady(hostID: id) }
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
        if state.isReady { handleReady(hostID: pairing.hostKey) }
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

    /// The explicit recovery path for a refused workspace mismatch: backs up
    /// and resets the local documents to a fresh workspace, then asks this
    /// host's coordinator to run a ready sync, which adopts the host's
    /// workspace. Returns the backup directory URL, if one was written.
    @discardableResult
    func resetLocalWorkspace(hostID id: String) async throws -> URL? {
        guard let docs else { return nil }
        let backup = try docs.resetForRepair()
        mismatchNoticed.remove(id)
        ConnectionLog.shared.info(
            "host pool reset local workspace host=\(id) backup=\(backup?.lastPathComponent ?? "none")"
        )
        connections[id]?.syncCoordinator?.connectionBecameReady()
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
    func client(forHost id: String) -> (any JijmClientProtocol & SyncClient)? {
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
    func client(forChat chatID: String) -> (any JijmClientProtocol & SyncClient)? {
        if let hostID = hostID(forChat: chatID) {
            return connections[hostID]?.client
        }
        return lastUsedClient()
    }

    private func targetHostID(forChat chatID: String) -> String? {
        hostID(forChat: chatID) ?? resolvedLastUsedID()
    }

    /// Whether the chat's host runs document sync for a non-empty workspace.
    func hasDocSync(forChat chatID: String) -> Bool {
        guard let id = targetHostID(forChat: chatID),
              let connection = connections[id],
              connection.syncCoordinator != nil,
              syncTargetAllowed(connection),
              let workspaceID = connection.pairing.workspaceID,
              !workspaceID.isEmpty else {
            return false
        }
        return true
    }

    /// Notifies the chat's host sync coordinator that local documents changed.
    func localDocsDidChange(docIDs: Set<String>?, forChat chatID: String) {
        guard let id = targetHostID(forChat: chatID),
              let connection = connections[id],
              let coordinator = connection.syncCoordinator,
              syncTargetAllowed(connection) else {
            return
        }
        coordinator.localDocsDidChange(docIDs: docIDs)
    }

    /// Global operations (shell, computer, git, runs, new chat) go to the
    /// last-used host.
    func lastUsedClient() -> (any JijmClientProtocol & SyncClient)? {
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
    func readyClient() -> (any JijmClientProtocol & SyncClient)? {
        guard let id = readyHostID() else { return nil }
        return connections[id]?.client
    }

    // MARK: - Internals

    private func addConnection(_ pairing: JijmPairing) {
        let id = pairing.hostKey
        guard connections[id] == nil else { return }
        let client = makeClient(pairing)
        let connection = HostConnection(id: id, pairing: pairing, client: client)
        if let docs {
            connection.syncCoordinator = SyncCoordinator(
                transport: client,
                docs: docs,
                currentPairing: { [client] in await client.currentPairing() },
                onNotice: { [weak self] notice in
                    Task { @MainActor [weak self] in
                        self?.onNotice?(notice)
                    }
                }
            )
        }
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
        mismatchNoticed.remove(id)
        try? vault.remove(id: id)
    }

    private func receive(_ event: ClientEvent, from id: String) {
        // A removed host's task may still hand over one buffered event.
        guard connections[id] != nil else { return }
        if case .state(let state) = event {
            updateState(id: id, state: state)
            if state.isReady {
                handleReady(hostID: id)
            }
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

    /// Runs the host's document sync session on every ready state, unless
    /// joining its workspace would merge two non-empty workspaces. An empty
    /// local store is left to `SyncSession`'s adoption path.
    private func handleReady(hostID id: String) {
        guard let connection = connections[id],
              let coordinator = connection.syncCoordinator,
              syncTargetAllowed(connection) else {
            return
        }
        coordinator.connectionBecameReady()
    }

    /// A workspace id mismatch is only a hard refusal when local content
    /// cannot safely join the host's workspace: more than one paired host
    /// (v1 never merges two workspaces), or content owned by another host.
    /// A single-host phone whose content belongs to that host lets
    /// `SyncSession` adopt the host workspace; `LocalDocs` journals any
    /// queued message and refuses with an exact reason when it cannot
    /// preserve one.
    private func syncTargetAllowed(_ connection: HostConnection) -> Bool {
        guard let docs else { return false }
        guard let target = connection.pairing.workspaceID, !target.isEmpty else {
            // Old link: SyncSession reports the re-pair notice itself.
            return true
        }
        if target == docs.workspaceID { return true }
        let snapshot = docs.workspaceSnapshot()
        let hasLocalContent = snapshot.chats.contains { !$0.value.deleted }
            || snapshot.projects.contains { !$0.value.deleted }
        guard hasLocalContent else { return true }

        let refusal: String?
        if pairings.count > 1 {
            refusal = "工作区不匹配：手机已配对多个 host，自动合并会混入其他 host 的内容；请移除其他 host（一个手机只加入一个工作区）"
        } else if !localContentBelongsToHost(
            connection.pairing.hostKey,
            snapshot: snapshot,
            deviceID: docs.deviceID
        ) {
            refusal = "工作区不匹配：本机还有属于其他 host 的对话或项目，已暂停同步；可在设置里对该 host 选择「用 host 的工作区重新开始」"
        } else {
            refusal = nil
        }
        if let refusal {
            if mismatchNoticed.insert(connection.id).inserted {
                onNotice?(SyncNotice(refusal))
                ConnectionLog.shared.error(
                    "host pool skipped sync host=\(connection.id) workspace mismatch reason=\(refusal)"
                )
            }
            return false
        }
        ConnectionLog.shared.info(
            "host pool adopting host workspace=\(target) local=\(docs.workspaceID) host=\(connection.id)"
        )
        return true
    }

    /// True when every live local chat and project belongs to this phone, is
    /// unbound, or belongs to the paired host. Content bound to another host
    /// must never be folded into this host's workspace.
    private func localContentBelongsToHost(
        _ hostKey: String,
        snapshot: WorkspaceDoc,
        deviceID: String
    ) -> Bool {
        func ownedByThisHost(_ hostID: String) -> Bool {
            hostID.isEmpty || hostID == hostKey || hostID == deviceID
        }
        return snapshot.chats.values.allSatisfy {
            $0.deleted || ownedByThisHost($0.hostId)
        } && snapshot.projects.values.allSatisfy {
            $0.deleted || ownedByThisHost($0.hostId)
        }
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
