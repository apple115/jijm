import Foundation

// MARK: - State and events

enum ConnectionState: Equatable, Sendable {
    case unpaired
    case connecting
    case authenticating
    case ready
    case reconnecting(attempt: Int)
    case disconnected
    case failed(String)

    var isReady: Bool {
        if case .ready = self { return true }
        return false
    }

    var isPaired: Bool {
        switch self {
        case .unpaired: return false
        default: return true
        }
    }
}

enum ClientEvent: Equatable, Sendable {
    case state(ConnectionState)
    case chats(ChatsEventPayload)
    case runs(RunsEventPayload)
    case projects(ProjectsEventPayload)
    case chat(ChatEventPayload)
    case chatDelta(ChatDeltaPayload)
    case terminal(TerminalEventPayload)
    case hello(HelloEventPayload)
    case notice(NoticeEventPayload)
    case chatSettings(ChatSettingsEventPayload)
    case unknown(String)
}

struct JijmClientError: Error, Equatable, Sendable {
    let code: String
    let message: String?

    init(code: String, message: String? = nil) {
        self.code = code
        self.message = message
    }

    static let notConnected = JijmClientError(code: "not_connected", message: "尚未连接")
    static let authenticationFailed = JijmClientError(code: "auth_failed", message: "配对校验失败")
    static let timeout = JijmClientError(code: "timeout", message: "请求超时")
    static let disconnected = JijmClientError(code: "disconnected", message: "连接已断开")
    static let malformed = JijmClientError(code: "malformed", message: "消息格式不正确")
}

/// The surface the app model talks to. Tests inject a fake implementation so
/// view-state mapping is verified without a network.
protocol JijmClientProtocol: Sendable {
    var events: AsyncStream<ClientEvent> { get }

    func currentState() async -> ConnectionState
    func currentPairing() async -> JijmPairing?

    func connect() async
    func disconnect() async
    func pair(with pairing: JijmPairing) async throws
    func unpair() async

    func openChat(_ chatID: String, haveVersion: UInt64?, syncEpoch: String?) async throws
    func closeChat() async throws
    func send(text: String, chatID: String) async throws
    func newChat(projectID: String?) async throws -> String
    func resolveApproval(chatID: String, permissionID: Int, allow: Bool) async throws
    func interrupt(runID: String) async throws
    func sendKeys(runID: String, keys: [String]) async throws
    func watchTerminal(runID: String) async throws -> String
    func unwatchTerminal() async throws

    func chatSettings(chatID: String) async throws -> ChatSettingsPayload
    func setChatModel(chatID: String, value: String) async throws -> ChatSettingsPayload
    func setChatEffort(chatID: String, value: String) async throws -> ChatSettingsPayload
    func setChatPermission(chatID: String, value: String) async throws -> ChatSettingsPayload
    func gitStatus(projectID: String) async throws -> GitStatusPayload
    func gitDiff(projectID: String, entry: GitEntryPayload) async throws -> GitFileDiffPayload

    func ping() async throws -> Int
}

extension JijmClientProtocol {
    /// Opening without a cached version is the first-open path: the desktop
    /// answers with the full thread.
    func openChat(_ chatID: String) async throws {
        try await openChat(chatID, haveVersion: nil, syncEpoch: nil)
    }
}

// MARK: - Client

/// QUIC client with PSK handshake, encrypted frames, request/response pairing
/// and an event stream (spec §9, §10.1, §12).
actor JijmClient: JijmClientProtocol {
    nonisolated let events: AsyncStream<ClientEvent>

    private let eventContinuation: AsyncStream<ClientEvent>.Continuation
    private let store: any PairingStore
    private let makeTransport: @Sendable (String, UInt16, String) throws -> any JijmTransport

    private var pairing: JijmPairing?
    private var stateValue: ConnectionState

    private var transport: (any JijmTransport)?
    private var reader: JijmByteReader?
    private var codec: JijmFrameCodec?

    private var receiveTask: Task<Void, Never>?
    private var retryTask: Task<Void, Never>?
    private var attempt = 0
    private var intentionalDisconnect = false

    /// Bumped whenever the pairing or connection intent is revoked. Each
    /// attempt captures the generation it started under and drops its
    /// candidate if the value moved while an await was suspended.
    private var generation: UInt64 = 0
    private var attemptInFlight = false

    private var nextRequestID = 1
    private var pending: [Int: CheckedContinuation<JSONValue, Error>] = [:]

    private(set) var openChatID: String?
    private(set) var watchedRunID: String?

    /// Last thread version per chat, learned from chat and chat.delta events.
    /// A reconnect replays chat.open with these so the desktop can diff.
    private(set) var chatVersions: [String: UInt64] = [:]
    /// Envelope key of the current desktop process, from hello.
    private(set) var syncEpoch: String?

    private static let requestTimeout: TimeInterval = 10
    private static let connectTimeout: TimeInterval = 5
    private static let backoff: [TimeInterval] = [0.5, 1, 2, 4, 8]

    init(
        pairing: JijmPairing? = nil,
        store: any PairingStore = KeychainPairingStore(),
        makeTransport: @escaping @Sendable (String, UInt16, String) throws -> any JijmTransport = { host, port, fingerprint in
            try QUICTransport(host: host, port: port, certFingerprint: fingerprint)
        }
    ) {
        let loaded: JijmPairing?
        if let pairing {
            loaded = pairing
        } else {
            loaded = try? store.load()
        }
        self.pairing = loaded
        self.store = store
        self.makeTransport = makeTransport
        self.stateValue = loaded == nil ? .unpaired : .disconnected

        let (stream, continuation) = AsyncStream.makeStream(
            of: ClientEvent.self,
            bufferingPolicy: .bufferingNewest(256)
        )
        self.events = stream
        self.eventContinuation = continuation
    }

    // MARK: State

    func currentState() async -> ConnectionState {
        stateValue
    }

    func currentPairing() async -> JijmPairing? {
        pairing
    }

    private func setState(_ new: ConnectionState) {
        guard stateValue != new else { return }
        stateValue = new
        eventContinuation.yield(.state(new))
    }

    // MARK: Lifecycle

    func connect() async {
        intentionalDisconnect = false
        retryTask?.cancel()
        retryTask = nil
        guard pairing != nil else {
            setState(.unpaired)
            return
        }
        guard stateValue != .ready else { return }
        await performAttempt()
    }

    func disconnect() async {
        generation &+= 1
        attemptInFlight = false
        intentionalDisconnect = true
        retryTask?.cancel()
        retryTask = nil
        closeTransport()
        failAllPending(JijmClientError.disconnected)
        setState(pairing == nil ? .unpaired : .disconnected)
    }

    func pair(with pairing: JijmPairing) async throws {
        try pairing.validate()
        await disconnect()
        generation &+= 1
        attemptInFlight = false
        do {
            try store.save(pairing)
        } catch let error as KeychainError where error.status == errSecMissingEntitlement {
            // Unsigned simulator builds have no keychain entitlement. Keep
            // the pairing for this run so a QR/link pairing still connects;
            // signed devices persist it normally.
            eventContinuation.yield(.notice(NoticeEventPayload(
                text: "Keychain 不可用，配对仅在本次运行有效",
                isError: true
            )))
        }
        self.pairing = pairing
        attempt = 0
        intentionalDisconnect = false
        setState(.disconnected)
    }

    func unpair() async {
        await disconnect()
        generation &+= 1
        attemptInFlight = false
        try? store.delete()
        pairing = nil
        openChatID = nil
        watchedRunID = nil
        chatVersions = [:]
        syncEpoch = nil
        setState(.unpaired)
    }

    // MARK: Connection

    /// Single-flight wrapper: a re-entrant connect joins the attempt already
    /// running instead of opening a second transport.
    private func performAttempt(generation expected: UInt64? = nil) async {
        let gen = expected ?? generation
        guard gen == generation, !intentionalDisconnect, !attemptInFlight else { return }
        attemptInFlight = true
        defer {
            if gen == generation {
                attemptInFlight = false
            }
        }
        await attemptConnection(generation: gen)
    }

    private func attemptConnection(generation gen: UInt64) async {
        guard gen == generation, !intentionalDisconnect else { return }
        guard let pairing else {
            setState(.unpaired)
            return
        }
        setState(.connecting)

        // Pairing hosts are tried in order; 127.0.0.1 is the simulator
        // fallback (spec §9.1).
        var candidates = pairing.hosts
        if !candidates.contains("127.0.0.1") {
            candidates.append("127.0.0.1")
        }

        var lastError: Error = JijmClientError(code: "connect_failed", message: "无法连接")

        for host in candidates {
            guard gen == generation, !intentionalDisconnect else { return }

            guard let port = UInt16(exactly: pairing.port) else {
                lastError = QUICTransport.TransportError.invalidPort
                continue
            }

            let candidate: any JijmTransport
            do {
                candidate = try makeTransport(host, port, pairing.certFingerprint)
            } catch {
                lastError = error
                continue
            }

            do {
                try await candidate.connect(timeout: Self.connectTimeout)
                // The pairing may have been revoked while connect was
                // suspended: drop the candidate without touching state.
                guard gen == generation, !intentionalDisconnect else {
                    candidate.close()
                    return
                }
                let reader = JijmByteReader(chunks: candidate.chunks)
                let newCodec = try await authenticate(
                    over: candidate,
                    reader: reader,
                    pairing: pairing,
                    generation: gen
                )
                guard gen == generation, !intentionalDisconnect else {
                    candidate.close()
                    return
                }
                commit(candidate: candidate, reader: reader, codec: newCodec)
                await resubscribe()
                return
            } catch {
                candidate.close()
                lastError = error
            }
        }

        guard gen == generation, !intentionalDisconnect else { return }
        scheduleRetry(after: lastError)
    }

    /// Publishes a fully authenticated candidate and replaces any previous
    /// connection (closing it and cancelling its receive loop).
    private func commit(
        candidate: any JijmTransport,
        reader: JijmByteReader,
        codec: JijmFrameCodec
    ) {
        if let old = transport {
            receiveTask?.cancel()
            receiveTask = nil
            old.close()
        }
        transport = candidate
        self.reader = reader
        self.codec = codec
        attempt = 0
        setState(.ready)
        startReceiveLoop()
    }

    private func authenticate(
        over transport: any JijmTransport,
        reader: JijmByteReader,
        pairing: JijmPairing,
        generation gen: UInt64
    ) async throws -> JijmFrameCodec {
        guard gen == generation, !intentionalDisconnect else {
            throw JijmClientError.disconnected
        }
        setState(.authenticating)

        let cNonce = JijmCrypto.randomBytes(32).base64URLEncodedString
        let proof = JijmCrypto.helloProof(
            psk: pairing.psk,
            version: JijmPairing.protocolVersion,
            deviceID: pairing.deviceID,
            cNonce: cNonce
        )
        let hello: [String: JSONValue] = [
            "t": .string("hello"),
            "v": .int(JijmPairing.protocolVersion),
            "device_id": .string(pairing.deviceID),
            "device_name": .string(pairing.deviceName),
            "c_nonce": .string(cNonce),
            "proof": .string(proof.base64URLEncodedString)
        ]
        let line = try JSONEncoder().encode(hello)
        try await transport.sendLine(line)
        guard gen == generation, !intentionalDisconnect else {
            throw JijmClientError.disconnected
        }

        let welcomeData = try await reader.readLine(maxBytes: JijmProtocol.maxHandshakeLine)
        guard gen == generation, !intentionalDisconnect else {
            throw JijmClientError.disconnected
        }
        let welcome: WelcomeMessage
        do {
            welcome = try JSONDecoder().decode(WelcomeMessage.self, from: welcomeData)
        } catch {
            throw JijmClientError.authenticationFailed
        }

        guard welcome.type == "welcome",
              welcome.version == JijmPairing.protocolVersion,
              let sNonce = welcome.serverNonce,
              let proofText = welcome.proof,
              let receivedProof = Data(base64URLEncoded: proofText) else {
            throw JijmClientError.authenticationFailed
        }

        let expected = JijmCrypto.welcomeProof(
            psk: pairing.psk,
            version: JijmPairing.protocolVersion,
            deviceID: pairing.deviceID,
            cNonce: cNonce,
            sNonce: sNonce
        )
        guard JijmCrypto.constantTimeEquals(expected, receivedProof) else {
            throw JijmClientError.authenticationFailed
        }

        let keys = JijmCrypto.sessionKeys(
            psk: pairing.psk,
            version: JijmPairing.protocolVersion,
            deviceID: pairing.deviceID,
            cNonce: cNonce,
            sNonce: sNonce
        )
        return JijmFrameCodec(c2s: keys.c2s, s2c: keys.s2c)
    }

    private func closeTransport() {
        receiveTask?.cancel()
        receiveTask = nil
        transport?.close()
        transport = nil
        reader = nil
        codec = nil
    }

    private func scheduleRetry(after error: Error) {
        if intentionalDisconnect {
            setState(.disconnected)
            return
        }
        attempt += 1
        let index = min(attempt, Self.backoff.count) - 1
        let base = Self.backoff[index]
        let jitter = Double.random(in: 0...(base * 0.25))
        setState(.reconnecting(attempt: attempt))

        retryTask?.cancel()
        let scheduledGeneration = generation
        retryTask = Task { [weak self] in
            try? await Task.sleep(nanoseconds: UInt64((base + jitter) * 1_000_000_000))
            guard !Task.isCancelled else { return }
            await self?.performAttempt(generation: scheduledGeneration)
        }
    }

    // MARK: Receive loop

    private func startReceiveLoop() {
        receiveTask?.cancel()
        receiveTask = Task { [weak self] in
            await self?.runReceiveLoop()
        }
    }

    private func runReceiveLoop() async {
        guard let reader, let codec else { return }
        do {
            while !Task.isCancelled {
                let frame = try await reader.readFrame()
                let plaintext = try codec.open(direction: .serverToClient, frame: frame)
                try handleInbound(plaintext)
            }
        } catch {
            guard !Task.isCancelled, !intentionalDisconnect else { return }
            closeTransport()
            failAllPending(JijmClientError.disconnected)
            scheduleRetry(after: error)
        }
    }

    private func handleInbound(_ plaintext: Data) throws {
        let envelope: InboundEnvelope
        do {
            envelope = try JSONDecoder().decode(InboundEnvelope.self, from: plaintext)
        } catch {
            throw JijmClientError.malformed
        }

        if let id = envelope.id, envelope.event == nil {
            guard let continuation = pending.removeValue(forKey: id) else { return }
            if envelope.ok == true {
                continuation.resume(returning: envelope.result ?? .null)
            } else {
                continuation.resume(throwing: JijmClientError(
                    code: envelope.error?.code ?? "error",
                    message: envelope.error?.message
                ))
            }
            return
        }

        guard let event = envelope.event, let data = envelope.data else { return }
        switch event {
        case "chats":
            emit(.chats(try data.decode(ChatsEventPayload.self)))
        case "runs":
            emit(.runs(try data.decode(RunsEventPayload.self)))
        case "projects":
            emit(.projects(try data.decode(ProjectsEventPayload.self)))
        case "chat":
            let payload = try data.decode(ChatEventPayload.self)
            if let version = payload.version {
                chatVersions[payload.chatID] = version
            }
            emit(.chat(payload))
        case "chat.delta":
            let payload = try data.decode(ChatDeltaPayload.self)
            chatVersions[payload.chatID] = payload.version
            emit(.chatDelta(payload))
        case "terminal":
            emit(.terminal(try data.decode(TerminalEventPayload.self)))
        case "hello":
            let payload = try data.decode(HelloEventPayload.self)
            syncEpoch = payload.syncEpoch
            applyPairingHosts(payload.hosts)
            emit(.hello(payload))
        case "notice":
            emit(.notice(try data.decode(NoticeEventPayload.self)))
        case "chat.settings":
            emit(.chatSettings(try data.decode(ChatSettingsEventPayload.self)))
        default:
            emit(.unknown(event))
        }
    }

    private func emit(_ event: ClientEvent) {
        eventContinuation.yield(event)
    }

    /// The desktop includes its current addresses in every hello. Persisting
    /// a changed list makes the next reconnect try Tailscale before the LAN.
    private func applyPairingHosts(_ hosts: [String]?) {
        guard var pairing, let hosts else { return }
        var updated = hosts
            .map { $0.trimmingCharacters(in: .whitespaces) }
            .filter { !$0.isEmpty }
        guard !updated.isEmpty else { return }
        if pairing.hosts.contains("127.0.0.1"), !updated.contains("127.0.0.1") {
            updated.append("127.0.0.1")
        }
        guard updated != pairing.hosts else { return }
        pairing.hosts = updated
        self.pairing = pairing
        // A keychain failure leaves the in-memory pairing refreshed for this
        // run, matching pair(with:)'s simulator fallback.
        try? store.save(pairing)
    }

    // MARK: Requests

    private func request(_ method: String, params: [String: JSONValue]? = nil) async throws -> JSONValue {
        guard stateValue == .ready, let transport, let codec else {
            throw JijmClientError.notConnected
        }
        let id = nextRequestID
        nextRequestID += 1
        let message = RequestMessage(id: id, method: method, params: params)
        let plaintext = try JSONEncoder().encode(message)
        guard let frame = codec.seal(direction: .clientToServer, plaintext: plaintext) else {
            throw JijmClientError(code: "frame_rejected", message: "消息过大")
        }

        scheduleTimeout(for: id)
        return try await withCheckedThrowingContinuation { continuation in
            pending[id] = continuation
            Task { [weak self] in
                do {
                    try await transport.sendFrame(frame)
                } catch {
                    await self?.failRequest(id, error: error)
                }
            }
        }
    }

    private func scheduleTimeout(for id: Int) {
        Task { [weak self] in
            try? await Task.sleep(
                nanoseconds: UInt64(Self.requestTimeout * 1_000_000_000)
            )
            await self?.timeoutRequest(id)
        }
    }

    private func timeoutRequest(_ id: Int) {
        pending.removeValue(forKey: id)?.resume(throwing: JijmClientError.timeout)
    }

    private func failRequest(_ id: Int, error: Error) {
        pending.removeValue(forKey: id)?.resume(throwing: error)
    }

    private func failAllPending(_ error: Error) {
        let all = pending
        pending.removeAll()
        for continuation in all.values {
            continuation.resume(throwing: error)
        }
    }

    private func resubscribe() async {
        if let openChatID {
            _ = try? await request(
                "chat.open",
                params: Self.chatOpenParams(
                    chatID: openChatID,
                    haveVersion: chatVersions[openChatID],
                    syncEpoch: syncEpoch
                )
            )
        }
        if let watchedRunID {
            _ = try? await request("terminal.watch", params: ["run_id": .string(watchedRunID)])
        }
    }

    // MARK: Methods

    func openChat(_ chatID: String, haveVersion: UInt64?, syncEpoch: String?) async throws {
        // Record the desired subscription even while offline; resubscribe
        // replays it once a connection is ready. The cached version travels
        // with the replay so a relaunch can still receive a delta.
        openChatID = chatID
        let version = haveVersion ?? chatVersions[chatID]
        if let version, version != 0 {
            chatVersions[chatID] = version
        }
        let epoch = syncEpoch ?? self.syncEpoch
        guard stateValue == .ready else { return }
        _ = try await request(
            "chat.open",
            params: Self.chatOpenParams(chatID: chatID, haveVersion: version, syncEpoch: epoch)
        )
    }

    private static func chatOpenParams(
        chatID: String,
        haveVersion: UInt64?,
        syncEpoch: String?
    ) -> [String: JSONValue] {
        var params: [String: JSONValue] = ["chat_id": .string(chatID)]
        if let haveVersion, haveVersion != 0, let version = Int(exactly: haveVersion) {
            params["have_version"] = .int(version)
        }
        if let syncEpoch, !syncEpoch.isEmpty {
            params["sync_epoch"] = .string(syncEpoch)
        }
        return params
    }

    func closeChat() async throws {
        openChatID = nil
        guard stateValue == .ready else { return }
        _ = try await request("chat.close")
    }

    func send(text: String, chatID: String) async throws {
        _ = try await request(
            "chat.send",
            params: ["chat_id": .string(chatID), "text": .string(text)]
        )
    }

    func newChat(projectID: String?) async throws -> String {
        var params: [String: JSONValue] = [:]
        if let projectID, !projectID.isEmpty {
            params["project_id"] = .string(projectID)
        }
        let result = try await request("chat.new", params: params.isEmpty ? nil : params)
        return try result.decode(ChatNewResult.self).chatID
    }

    func resolveApproval(chatID: String, permissionID: Int, allow: Bool) async throws {
        _ = try await request(
            "approval.resolve",
            params: [
                "chat_id": .string(chatID),
                "permission_id": .int(permissionID),
                "allow": .bool(allow)
            ]
        )
    }

    func interrupt(runID: String) async throws {
        _ = try await request("run.interrupt", params: ["run_id": .string(runID)])
    }

    /// Sends named shortcut keys (never raw bytes) for a live run's terminal.
    /// `request` rejects the call when the connection is not ready.
    func sendKeys(runID: String, keys: [String]) async throws {
        _ = try await request(
            "terminal.keys",
            params: [
                "run_id": .string(runID),
                "keys": .array(keys.map(JSONValue.string))
            ]
        )
    }

    func watchTerminal(runID: String) async throws -> String {
        watchedRunID = runID
        guard stateValue == .ready else { return "" }
        let result = try await request("terminal.watch", params: ["run_id": .string(runID)])
        return try result.decode(TerminalWatchResult.self).address
    }

    func unwatchTerminal() async throws {
        watchedRunID = nil
        guard stateValue == .ready else { return }
        _ = try await request("terminal.unwatch")
    }

    // MARK: Chat settings

    func chatSettings(chatID: String) async throws -> ChatSettingsPayload {
        let result = try await request(
            "chat.settings",
            params: ["chat_id": .string(chatID)]
        )
        return try result.decode(ChatSettingsPayload.self)
    }

    func setChatModel(chatID: String, value: String) async throws -> ChatSettingsPayload {
        try await setChatSetting(
            method: "chat.set_model",
            chatID: chatID,
            value: value
        )
    }

    func setChatEffort(chatID: String, value: String) async throws -> ChatSettingsPayload {
        try await setChatSetting(
            method: "chat.set_effort",
            chatID: chatID,
            value: value
        )
    }

    func setChatPermission(chatID: String, value: String) async throws -> ChatSettingsPayload {
        try await setChatSetting(
            method: "chat.set_permission",
            chatID: chatID,
            value: value
        )
    }

    /// Every setter answers with the chat's full settings projection, so the
    /// chips can show the acknowledged value rather than a guess.
    private func setChatSetting(
        method: String,
        chatID: String,
        value: String
    ) async throws -> ChatSettingsPayload {
        let result = try await request(
            method,
            params: ["chat_id": .string(chatID), "value": .string(value)]
        )
        return try result.decode(ChatSettingsPayload.self)
    }

    // MARK: Git

    func gitStatus(projectID: String) async throws -> GitStatusPayload {
        let result = try await request(
            "git.status",
            params: ["project_id": .string(projectID)]
        )
        return try result.decode(GitStatusPayload.self)
    }

    func gitDiff(projectID: String, entry: GitEntryPayload) async throws -> GitFileDiffPayload {
        var entryValue: [String: JSONValue] = [
            "x": .string(entry.x),
            "y": .string(entry.y),
            "path": .string(entry.path)
        ]
        if let orig = entry.orig, !orig.isEmpty {
            entryValue["orig"] = .string(orig)
        }
        let result = try await request(
            "git.diff",
            params: [
                "project_id": .string(projectID),
                "entry": .object(entryValue)
            ]
        )
        return try result.decode(GitFileDiffPayload.self)
    }

    func ping() async throws -> Int {
        let result = try await request("ping")
        let serverMS = try result.decode(PingResult.self).serverMS ?? 0
        return Int(serverMS)
    }
}
