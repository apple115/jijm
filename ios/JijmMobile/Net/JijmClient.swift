import Foundation
import os

// MARK: - Diagnostics

struct ConnectionLogSnapshot: Sendable {
    let data: Data
    let recent: [String]
    let errors: [String]

    init(data: Data) {
        self.data = data
        let limit = 300
        var recent: [String] = []
        var errors: [String] = []
        for line in String(decoding: data, as: UTF8.self).split(whereSeparator: \.isNewline).reversed() {
            if recent.count < limit {
                recent.append(String(line))
            }
            if errors.count < limit, let bracket = line.firstIndex(of: "]") {
                let entry = line[line.index(after: bracket)...]
                if entry.hasPrefix(" ERROR ") || entry.hasPrefix(" INFO sync deferred ") {
                    errors.append(String(line))
                }
            }
            if recent.count == limit, errors.count == limit { break }
        }
        self.recent = recent
        self.errors = errors
    }
}

/// Connection diagnostics go to os_log and to `Documents/connection.log`, so
/// they can be pulled off a paired device with `devicectl device copy` (device
/// log collection otherwise requires root). File writes are buffered and flushed
/// in batches on a serial queue (immediately on errors or >=16 KiB) and capped
/// at 2 MB; a full file rotates to `connection.previous.log`.
final class ConnectionLog: @unchecked Sendable {
    static let shared = ConnectionLog(onDiskWrite: { bytes in
        EnergyMonitor.shared.recordDiskWrite(bytes: bytes)
    })

    private static let maxBytes = 2 * 1024 * 1024
    private static let immediateFlushBytes = 16 * 1024

    private let log = Logger(subsystem: "dev.jijm.mobile", category: "connection")
    private let queue = DispatchQueue(label: "dev.jijm.mobile.connection.log", qos: .utility)
    private let customFileURL: URL?
    private let flushInterval: TimeInterval
    private let onDiskWrite: (@Sendable (Int) -> Void)?
    private let formatter: DateFormatter = {
        let formatter = DateFormatter()
        formatter.locale = Locale(identifier: "en_US_POSIX")
        formatter.dateFormat = "yyyy-MM-dd HH:mm:ss.SSS"
        return formatter
    }()
    private var fileURL: URL?
    private var handle: FileHandle?
    private var currentFileSize: Int?
    private var pendingBuffer = Data()
    private var flushWorkItem: DispatchWorkItem?

    internal init(
        fileURL: URL? = nil,
        flushInterval: TimeInterval = 2.0,
        onDiskWrite: (@Sendable (Int) -> Void)? = nil
    ) {
        self.customFileURL = fileURL
        self.flushInterval = max(0, flushInterval)
        self.onDiskWrite = onDiskWrite
    }

    func trace(_ message: String) {
        log.debug("\(message, privacy: .public)")
    }

    func debug(_ message: String) {
        log.debug("\(message, privacy: .public)")
        append(level: "DEBUG", message, immediate: false)
    }

    func info(_ message: String) {
        log.info("\(message, privacy: .public)")
        append(level: "INFO", message, immediate: false)
    }

    func error(_ message: String) {
        log.error("\(message, privacy: .public)")
        append(level: "ERROR", message, immediate: true)
    }

    func flush() {
        queue.async { [self] in
            flushLocked()
        }
    }

    func flushAndWait() async {
        await withCheckedContinuation { continuation in
            queue.async { [self] in
                flushLocked()
                continuation.resume()
            }
        }
    }

    func snapshot() async throws -> ConnectionLogSnapshot {
        try await withCheckedThrowingContinuation { continuation in
            queue.async { [self] in
                flushLocked()
                continuation.resume(with: Result {
                    let current = try ensureFile()
                    let previous = previousFile(for: current)
                    var data = Data()
                    if FileManager.default.fileExists(atPath: previous.path) {
                        data = try Data(contentsOf: previous)
                    }
                    data.append(try Data(contentsOf: current))
                    return ConnectionLogSnapshot(data: data)
                })
            }
        }
    }

    static func errorCode(_ error: Error) -> String {
        guard let error = error as? JijmClientError else {
            return String(describing: type(of: error))
        }
        let code = error.code
        guard !code.isEmpty, code.utf8.count <= 64,
              code.utf8.allSatisfy({ (97...122).contains($0) || (48...57).contains($0) || $0 == 95 }) else {
            return "invalid_rpc_error_code"
        }
        return code
    }

    private func append(level: String, _ message: String, immediate: Bool) {
        let timestamp = Date()
        queue.async { [self] in
            let line = "[\(formatter.string(from: timestamp))] \(level) \(message)\n"
            guard let data = line.data(using: .utf8) else { return }
            pendingBuffer.append(data)
            if immediate || flushInterval <= 0 || pendingBuffer.count >= Self.immediateFlushBytes {
                flushLocked()
                return
            }
            guard flushWorkItem == nil else { return }
            let item = DispatchWorkItem { [weak self] in
                self?.flushLocked()
            }
            flushWorkItem = item
            queue.asyncAfter(deadline: .now() + flushInterval, execute: item)
        }
    }

    private func flushLocked() {
        flushWorkItem?.cancel()
        flushWorkItem = nil
        guard !pendingBuffer.isEmpty else { return }
        let payload = pendingBuffer
        pendingBuffer.removeAll(keepingCapacity: true)
        do {
            let url = try ensureFile()
            let existingSize: Int
            if let currentFileSize {
                existingSize = currentFileSize
            } else {
                existingSize = try fileSize(at: url)
                currentFileSize = existingSize
            }
            if existingSize + payload.count > Self.maxBytes {
                try rotate(url)
                currentFileSize = 0
            }
            let handle = try writer(for: url)
            try handle.write(contentsOf: payload)
            currentFileSize = (currentFileSize ?? 0) + payload.count
            onDiskWrite?(payload.count)
        } catch {
            log.error("connection log file write failed error=\(String(describing: error), privacy: .public)")
        }
    }

    private func ensureFile() throws -> URL {
        if let fileURL { return fileURL }
        let url: URL
        if let customFileURL {
            url = customFileURL
        } else {
            guard let documents = FileManager.default.urls(
                for: .documentDirectory,
                in: .userDomainMask
            ).first else {
                throw NSError(domain: "dev.jijm.mobile.connection.log", code: 1)
            }
            url = documents.appendingPathComponent("connection.log")
        }
        let fm = FileManager.default
        try fm.createDirectory(at: url.deletingLastPathComponent(), withIntermediateDirectories: true)
        if !fm.fileExists(atPath: url.path) {
            _ = fm.createFile(atPath: url.path, contents: nil)
        }
        fileURL = url
        return url
    }

    private func fileSize(at url: URL) throws -> Int {
        let attributes = try FileManager.default.attributesOfItem(atPath: url.path)
        return (attributes[.size] as? NSNumber)?.intValue ?? 0
    }

    private func writer(for url: URL) throws -> FileHandle {
        if let handle { return handle }
        let newHandle = try FileHandle(forWritingTo: url)
        try newHandle.seekToEnd()
        handle = newHandle
        return newHandle
    }

    private func rotate(_ url: URL) throws {
        try? handle?.close()
        handle = nil
        let previous = previousFile(for: url)
        try? FileManager.default.removeItem(at: previous)
        try FileManager.default.moveItem(at: url, to: previous)
        _ = FileManager.default.createFile(atPath: url.path, contents: nil)
    }

    private func previousFile(for url: URL) -> URL {
        url.deletingLastPathComponent().appendingPathComponent("connection.previous.log")
    }
}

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

/// The transport carrying the current connection. The UI shows this while
/// ready; a relay-only pairing has no direct address at all.
enum ConnectionPath: Equatable, Sendable {
    /// A direct QUIC dial to the address that won the race.
    case direct(address: String, port: UInt16)
    case embeddedTailscale(address: String, port: UInt16)
    case relay(host: String)

    /// Which network a direct dial reached over.
    enum DirectKind: Equatable, Sendable {
        case lan
        case tailscale
        case local
        case internet
    }

    var isRelay: Bool {
        if case .relay = self { return true }
        return false
    }

    /// The dialed endpoint for a direct connection; nil through the relay.
    var endpoint: String? {
        switch self {
        case .direct(let address, let port), .embeddedTailscale(let address, let port):
            return "\(address):\(port)"
        case .relay:
            return nil
        }
    }

    var directKind: DirectKind? {
        switch self {
        case .direct(let address, _): return Self.kind(of: address)
        case .embeddedTailscale: return .tailscale
        case .relay: return nil
        }
    }

    /// Classifies a direct address by the network it reaches. Tailscale uses
    /// 100.64.0.0/10 and fd7a:115c:a1e0::/48; loopback is the simulator's path
    /// to its own Mac; RFC 1918 and link-local addresses are the LAN; anything
    /// else is a public endpoint.
    static func kind(of address: String) -> DirectKind {
        let host = address.lowercased()
        if host == "::1" { return .local }
        if host.hasPrefix("fd7a:115c:a1e0:") { return .tailscale }
        let octets = host.split(separator: ".")
        if octets.count == 4,
           let first = Int(octets[0]),
           let second = Int(octets[1]) {
            if first == 127 { return .local }
            if first == 100, (64...127).contains(second) { return .tailscale }
            if first == 10 { return .lan }
            if first == 172, (16...31).contains(second) { return .lan }
            if first == 192, second == 168 { return .lan }
            if first == 169, second == 254 { return .lan }
            return .internet
        }
        return .internet
    }

    /// User-facing transport name; direct connections name the network they
    /// won on instead of a generic 直连.
    var displayLabel: String {
        switch self {
        case .direct(let address, _):
            switch Self.kind(of: address) {
            case .lan: return "局域网直连"
            case .tailscale: return "Tailscale 直连"
            case .local: return "本机直连"
            case .internet: return "公网直连"
            }
        case .embeddedTailscale:
            return "内嵌 Tailscale"
        case .relay(let host):
            return "中转：\(host)"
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
    case shell(ShellTextPayload)
    case shellFrame(TerminalFramePayload)
    case terminalFrame(TerminalFramePayload)
    case hello(HelloEventPayload)
    case notice(NoticeEventPayload)
    case chatSettings(ChatSettingsEventPayload)
    case chatCommands(ChatCommandsEventPayload)
    case chatBtw(ChatBtwStatePayload)
    case chatAgentStatus(ChatAgentStatusPayload)
    /// Attachment ids the host is waiting for before it can run a queued
    /// item (spec 9). A client that holds none of them does nothing.
    case blobWanted([String])
    case unknown(String)
}

/// Payload of the additive `blob.wanted` push.
struct BlobWantedPayload: Decodable, Equatable, Sendable {
    let ids: [String]
}

/// Attachment transfer surface (spec 8.2/8.4). It is deliberately separate
/// from `JijmClientProtocol`: view tests inject a fake that only projects
/// events and chat calls, and those fakes must not grow three blob methods.
/// `AppModel` casts the client for a host when it needs them.
protocol BlobClient: Sendable {
    /// The requested ids this host does not hold, in request order.
    func blobCheck(ids: [String]) async throws -> [String]
    /// Uploads one complete blob in 512 KiB chunks.
    func blobPut(id: String, data: Data) async throws
    /// Downloads one complete blob and verifies its content address.
    func blobGet(id: String) async throws -> Data
}

/// The one upload path shared by `blob.wanted` and the outbox flush.
/// Callers own the in-flight deduplication and retry policy.
enum BlobUpload {
    /// Reads one locally stored attachment and uploads it. Returns the byte
    /// count for the caller's log line.
    @discardableResult
    static func upload(
        id: String,
        docs: LocalDocs,
        client: any BlobClient
    ) async throws -> Int {
        guard let data = try docs.blobs.get(id) else {
            throw JijmClientError(code: "unknown_blob", message: "本地已无此附件")
        }
        try await client.blobPut(id: id, data: data)
        return data.count
    }
}

struct BlobCheckResult: Decodable, Equatable, Sendable {
    let missing: [String]
}

struct BlobPutResult: Decodable, Equatable, Sendable {
    let received: Int
}

struct BlobGetResult: Decodable, Equatable, Sendable {
    let data: Data?
    let next: Int64?
    let eof: Bool?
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
    static let timeout = JijmClientError(code: "timeout", message: "Mac 响应超时")
    static let disconnected = JijmClientError(code: "disconnected", message: "连接已断开")
    static let malformed = JijmClientError(code: "malformed", message: "消息格式不正确")

    /// A failure the same request may clear without the user changing
    /// anything. The queued-send retry ladder and the notice bar's retry
    /// action both key off this.
    var isTransient: Bool {
        switch code {
        case "timeout", "not_ready", "busy", "not_connected", "disconnected",
             "connect_failed":
            return true
        default:
            return false
        }
    }

    /// Wording that means the same thing on every surface. Feature codes keep
    /// their own copy; these transport-shaped ones never read as jargon.
    var transportMessage: String? {
        switch code {
        case "timeout": return "Mac 响应超时"
        case "not_ready": return "Mac 正忙，请稍后再试"
        case "not_connected": return "未连接 Mac"
        case "disconnected": return "连接已断开"
        case "connect_failed": return message ?? "无法连接"
        default: return nil
        }
    }
}

/// The surface the app model talks to. Tests inject a fake implementation so
/// view-state mapping is verified without a network.
protocol JijmClientProtocol: Sendable {
    var events: AsyncStream<ClientEvent> { get }

    func currentState() async -> ConnectionState
    func currentPairing() async -> JijmPairing?
    /// The transport behind the current ready connection, or nil when not
    /// connected.
    func currentConnectionPath() async -> ConnectionPath?
    func watchScreen(
        windowID: UInt32,
        virtualDisplay: ScreenCastVirtualDisplay?,
        preferredCodec: String?,
        onFrame: @Sendable (ComputerFrameEvent) -> Void
    ) async throws
    func sendScreenInput(_ input: ScreenCastInput) async
    func screenCastWindows() async throws -> [ScreenCastWindow]
    func screenCastApps() async throws -> [ScreenCastApp]

    func connect() async
    func disconnect() async
    func pair(with pairing: JijmPairing) async throws
    func unpair() async

    func openChat(_ chatID: String, haveVersion: UInt64?, syncEpoch: String?) async throws
    /// Reports the projection version this app applied. The host uses it as
    /// the delta base instead of its own send watermark, and a version behind
    /// what the host sent makes it repair the thread with a full snapshot.
    func ackChat(_ chatID: String, version: UInt64) async throws
    func closeChat() async throws
    func markChatRead(chatID: String) async throws
    /// Changes the fields a list row shows on the host that owns them: the
    /// title and whether the chat is archived. A nil argument stays as it is.
    /// A host that predates the call answers `unsupported`, and the phone keeps
    /// its own copy the way it did before.
    func updateChatPresentation(chatID: String, title: String?, archived: Bool?) async throws
    /// `itemID` is the document item id of a queued phone write. The host
    /// stores its row under that id, so the phone's copy and the host's copy
    /// merge instead of duplicating the message; a nil id is a normal send.
    func send(
        text: String,
        chatID: String,
        itemID: String?,
        images: [ChatImageUpload]
    ) async throws
    func send(
        text: String,
        chatID: String,
        itemID: String?,
        images: [ChatImageUpload],
        attachments: [ChatAttachmentUpload]
    ) async throws
    func send(
        text: String,
        chatID: String,
        itemID: String?,
        clientMsgID: String?,
        images: [ChatImageUpload],
        attachments: [ChatAttachmentUpload]
    ) async throws
    /// Creates a chat. Supplying a client-chosen `chatID` (8 lowercase hex)
    /// makes the call idempotent: retrying after a lost response returns the
    /// same host chat instead of creating another empty one.
    func newChat(projectID: String?, chatID: String?) async throws -> String
    func resolveApproval(chatID: String, permissionID: Int, allow: Bool) async throws
    func answerQuestion(chatID: String, permissionID: Int, answers: [String: String]) async throws
    func interrupt(runID: String) async throws
    /// Stops the turn currently executing in a chat on its host. The host
    /// settles the running row and streams the new state back through the
    /// normal chat delta, so nothing is written locally.
    func interruptChat(chatID: String) async throws
    func restartChat(chatID: String) async throws
    func sendChatBtw(chatID: String, text: String) async throws
    func interruptChatBtw(chatID: String) async throws
    func closeChatBtw(chatID: String) async throws
    func sendKeys(runID: String, keys: [String]) async throws
    func watchTerminal(runID: String) async throws -> String
    func unwatchTerminal() async throws

    func shellStatus() async throws -> ShellStatusPayload
    func shellStart() async throws -> ShellStatusPayload
    func shellRestart() async throws -> ShellStatusPayload
    func shellWatch() async throws -> ShellTextPayload
    func shellUnwatch() async throws
    func shellInput(text: String, enter: Bool) async throws
    func shellKeys(keys: [String]) async throws
    func shellAttach(cols: Int, rows: Int) async throws -> TerminalAttachPayload
    func shellRaw(data: Data) async throws
    func shellResize(cols: Int, rows: Int) async throws
    func shellDetach() async throws
    func terminalAttach(runID: String, cols: Int, rows: Int) async throws -> TerminalAttachPayload
    func terminalRaw(runID: String, data: Data) async throws
    func terminalResize(runID: String, cols: Int, rows: Int) async throws
    func terminalDetach(runID: String) async throws

    func chatSettings(chatID: String) async throws -> ChatSettingsPayload
    /// The chat's slash commands. `refresh` asks the host to rediscover and
    /// may wait a few seconds for its sidecar; the answer is an ordinary
    /// snapshot either way, so a timeout arrives as a readable `error`.
    func chatCommands(chatID: String, refresh: Bool) async throws -> ChatCommandsPayload
    func setChatModel(chatID: String, value: String) async throws -> ChatSettingsPayload
    func setChatEffort(chatID: String, value: String) async throws -> ChatSettingsPayload
    func setChatPermission(chatID: String, value: String) async throws -> ChatSettingsPayload
    func setChatEngine(chatID: String, value: String) async throws -> ChatSettingsPayload
    func gitStatus(projectID: String) async throws -> GitStatusPayload
    func gitDiff(projectID: String, entry: GitEntryPayload) async throws -> GitFileDiffPayload
    func gitRepositories(projectID: String) async throws -> GitRepositoriesPayload
    func gitWorktrees(projectID: String, repo: String) async throws -> GitWorktreesPayload
    func gitStatus(projectID: String, repo: String) async throws -> GitStatusPayload
    func gitDiff(projectID: String, repo: String, entry: GitEntryPayload) async throws -> GitFileDiffPayload
    func gitCommit(projectID: String, hash: String) async throws -> GitCommitResultPayload
    func gitCommit(projectID: String, repo: String, hash: String) async throws -> GitCommitResultPayload
    func gitBranches(projectID: String, repo: String) async throws -> GitBranchesPayload
    func gitStashes(projectID: String, repo: String) async throws -> GitStashesPayload
    func gitLog(projectID: String, repo: String, text: String, author: String, limit: Int) async throws -> GitLogSearchPayload
    func filesList(projectID: String, dir: String) async throws -> FilesListPayload
    func filesRead(projectID: String, path: String) async throws -> FilesReadPayload
    func filesSearch(projectID: String, query: String, limit: Int) async throws -> FilesSearchPayload
    func chatFile(chatID: String, path: String) async throws -> ChatFilePayload
    func chatImage(chatID: String, itemID: String, index: Int) async throws -> ChatImagePayload

    /// The project bot's surface: the read-only projections plus renaming the
    /// bot's chat. A host that predates the bot (or has none for this project)
    /// answers `unsupported` or `unknown_project`, which the app shows as one
    /// honest state instead of an empty board.
    func botBoard(projectID: String) async throws -> BotBoardPayload
    func botGoals(projectID: String) async throws -> BotGoalsPayload
    func botMemory(projectID: String) async throws -> BotMemoryPayload
    func renameBot(chatID: String, name: String) async throws -> BotRenamePayload
    func createBot(projectID: String, name: String, instructions: String, model: String) async throws -> BotCreatePayload

    func chatTerminalList(chatID: String) async throws -> [ChatTerminal]
    func chatTerminalCreate(chatID: String, projectID: String?) async throws -> ChatTerminal
    func chatTerminalClose(chatID: String, address: String) async throws
    func chatTerminalCloseAll(chatID: String) async throws

    func scheduleList(projectID: String) async throws -> ScheduleResponsePayload
    func scheduleSave(projectID: String, task: ScheduleTaskPayload) async throws -> ScheduleResponsePayload
    func scheduleDelete(projectID: String, task: ScheduleTaskPayload) async throws -> ScheduleResponsePayload
    func scheduleRun(projectID: String, task: ScheduleTaskPayload) async throws -> ScheduleResponsePayload
    func scheduleParse(projectID: String, text: String) async throws -> ScheduleResponsePayload
    func schedulePreview(projectID: String, task: ScheduleTaskPayload) async throws -> ScheduleResponsePayload

    func ping() async throws -> Int
    func openPreview(host: String, port: Int) async throws -> PreviewOpenPayload
}

extension JijmClientProtocol {
    /// Older test doubles ignore generic file attachments.
    func send(
        text: String,
        chatID: String,
        itemID: String?,
        images: [ChatImageUpload],
        attachments: [ChatAttachmentUpload]
    ) async throws {
        try await send(text: text, chatID: chatID, itemID: itemID, images: images)
    }

    func send(
        text: String,
        chatID: String,
        itemID: String?,
        clientMsgID: String?,
        images: [ChatImageUpload],
        attachments: [ChatAttachmentUpload]
    ) async throws {
        try await send(text: text, chatID: chatID, itemID: itemID, images: images, attachments: attachments)
    }

    /// Test doubles and hosts that predate acknowledgement do nothing.
    func ackChat(_ chatID: String, version: UInt64) async throws {}

    func gitRepositories(projectID: String) async throws -> GitRepositoriesPayload {
        throw JijmClientError(code: "unsupported")
    }

    func gitWorktrees(projectID: String, repo: String) async throws -> GitWorktreesPayload {
        throw JijmClientError(code: "unsupported")
    }

    func gitStatus(projectID: String, repo: String) async throws -> GitStatusPayload {
        throw JijmClientError(code: "unsupported")
    }

    func gitDiff(projectID: String, repo: String, entry: GitEntryPayload) async throws -> GitFileDiffPayload {
        throw JijmClientError(code: "unsupported")
    }

    func gitCommit(projectID: String, hash: String) async throws -> GitCommitResultPayload {
        try await gitCommit(projectID: projectID, repo: "", hash: hash)
    }

    func gitCommit(projectID: String, repo: String, hash: String) async throws -> GitCommitResultPayload {
        throw JijmClientError(code: "unsupported")
    }

    func gitBranches(projectID: String, repo: String) async throws -> GitBranchesPayload {
        throw JijmClientError(code: "unsupported")
    }

    func gitStashes(projectID: String, repo: String) async throws -> GitStashesPayload {
        throw JijmClientError(code: "unsupported")
    }

    func gitLog(
        projectID: String,
        repo: String,
        text: String,
        author: String,
        limit: Int
    ) async throws -> GitLogSearchPayload {
        throw JijmClientError(code: "unsupported")
    }

    func screenCastWindows() async throws -> [ScreenCastWindow] { [] }
    func screenCastApps() async throws -> [ScreenCastApp] { [] }

    func sendScreenInput(_ input: ScreenCastInput) async {}

    func watchScreen(
        windowID: UInt32,
        virtualDisplay: ScreenCastVirtualDisplay?,
        preferredCodec: String?,
        onFrame: @Sendable (ComputerFrameEvent) -> Void
    ) async throws {
        throw JijmClientError(code: "unsupported", message: "这台主机不支持投屏")
    }

    func watchScreen(
        windowID: UInt32,
        onFrame: @Sendable (ComputerFrameEvent) -> Void
    ) async throws {
        try await watchScreen(windowID: windowID, virtualDisplay: nil, preferredCodec: nil, onFrame: onFrame)
    }

    /// Test doubles that never dial a transport answer nil.
    func currentConnectionPath() async -> ConnectionPath? { nil }

    func chatCommands(chatID: String, refresh: Bool) async throws -> ChatCommandsPayload {
        throw JijmClientError(code: "unsupported", message: "chat commands unavailable")
    }

    func restartChat(chatID: String) async throws {
        throw JijmClientError(code: "unsupported", message: "chat restart unavailable")
    }

    func chatTerminalList(chatID: String) async throws -> [ChatTerminal] {
        throw JijmClientError(code: "unsupported", message: "chat terminals unavailable")
    }
    func scheduleList(projectID: String) async throws -> ScheduleResponsePayload {
        throw JijmClientError(code: "unsupported", message: "schedules unavailable")
    }
    func scheduleSave(projectID: String, task: ScheduleTaskPayload) async throws -> ScheduleResponsePayload {
        throw JijmClientError(code: "unsupported", message: "schedules unavailable")
    }
    func schedulePreview(projectID: String, task: ScheduleTaskPayload) async throws -> ScheduleResponsePayload {
        throw JijmClientError(code: "unsupported", message: "schedules unavailable")
    }
    func scheduleDelete(projectID: String, task: ScheduleTaskPayload) async throws -> ScheduleResponsePayload {
        throw JijmClientError(code: "unsupported", message: "schedules unavailable")
    }
    func scheduleRun(projectID: String, task: ScheduleTaskPayload) async throws -> ScheduleResponsePayload {
        throw JijmClientError(code: "unsupported", message: "schedules unavailable")
    }
    func scheduleParse(projectID: String, text: String) async throws -> ScheduleResponsePayload {
        throw JijmClientError(code: "unsupported", message: "schedules unavailable")
    }
    func chatTerminalCreate(chatID: String, projectID: String?) async throws -> ChatTerminal {
        throw JijmClientError(code: "unsupported", message: "chat terminals unavailable")
    }
    func chatTerminalClose(chatID: String, address: String) async throws {
        throw JijmClientError(code: "unsupported", message: "chat terminals unavailable")
    }
    func chatTerminalCloseAll(chatID: String) async throws {
        throw JijmClientError(code: "unsupported", message: "chat terminals unavailable")
    }

    func shellAttach(cols: Int, rows: Int) async throws -> TerminalAttachPayload {
        throw JijmClientError(code: "unsupported", message: "shell stream unavailable")
    }
    func shellRaw(data: Data) async throws {
        throw JijmClientError(code: "unsupported", message: "shell stream unavailable")
    }
    func shellResize(cols: Int, rows: Int) async throws {
        throw JijmClientError(code: "unsupported", message: "shell stream unavailable")
    }
    func shellDetach() async throws {}

    func terminalAttach(runID: String, cols: Int, rows: Int) async throws -> TerminalAttachPayload {
        throw JijmClientError(code: "unsupported", message: "terminal stream unavailable")
    }
    func terminalRaw(runID: String, data: Data) async throws {
        throw JijmClientError(code: "unsupported", message: "terminal stream unavailable")
    }
    func terminalResize(runID: String, cols: Int, rows: Int) async throws {
        throw JijmClientError(code: "unsupported", message: "terminal stream unavailable")
    }
    func terminalDetach(runID: String) async throws {}

    /// Opening without a cached version is the first-open path: the desktop
    /// answers with the full thread.
    func openChat(_ chatID: String) async throws {
        try await openChat(chatID, haveVersion: nil, syncEpoch: nil)
    }

    func markChatRead(chatID: String) async throws {}

    /// A host without the call keeps the phone's own copy of the row rather
    /// than failing the change: this is what every host did before it existed.
    func updateChatPresentation(chatID: String, title: String?, archived: Bool?) async throws {
        throw JijmClientError(code: "unsupported")
    }

    /// Text-only sends keep the original call shape; the wire request carries
    /// no `images` key at all.
    func send(text: String, chatID: String) async throws {
        try await send(text: text, chatID: chatID, itemID: nil, images: [])
    }

    func send(
        text: String,
        chatID: String,
        itemID: String?,
        clientMsgID: String?,
        images: [ChatImageUpload]
    ) async throws {
        try await send(text: text, chatID: chatID, itemID: itemID, images: images)
    }

    /// A host that predates bot renaming, or a fake that only projects the
    /// read-only surface, rejects the rename instead of pretending it worked.
    func renameBot(chatID: String, name: String) async throws -> BotRenamePayload {
        throw JijmClientError(code: "unsupported", message: "此主机不支持重命名 bot")
    }

    func createBot(projectID: String, name: String = "", instructions: String = "", model: String = "") async throws -> BotCreatePayload {
        throw JijmClientError(code: "unsupported", message: "此主机不支持新建 bot")
    }

    func filesSearch(projectID: String, query: String, limit: Int) async throws -> FilesSearchPayload {
        throw JijmClientError(code: "unsupported", message: nil)
    }

    func chatFile(chatID: String, path: String) async throws -> ChatFilePayload {
        throw JijmClientError(code: "unsupported", message: nil)
    }

    func openPreview(host: String, port: Int) async throws -> PreviewOpenPayload {
        throw JijmClientError(code: "unsupported", message: "preview proxy unavailable")
    }
}

// MARK: - Client

/// A candidate that completed the QUIC handshake and the PSK hello exchange,
/// but has not committed yet. `JijmFrameCodec` is not Sendable, so the value
/// waits in a locked store between its racing child task and the actor.
private struct AuthenticatedCandidate {
    let host: String
    let path: ConnectionPath
    let transport: any JijmTransport
    let reader: JijmByteReader
    let codec: JijmFrameCodec
}

/// One transport to dial in a connection attempt. Direct candidates carry a
/// host and port; the relay candidate carries the Worker base and room.
private struct TransportCandidateSpec: Sendable {
    enum Kind: Sendable {
        case direct(host: String, port: UInt16)
        #if JIJM_EMBEDDED_TS
        case embeddedTailscale(host: String, port: UInt16)
        #endif
        case relay(relay: String, room: String)
    }

    let label: String
    let kind: Kind
}

/// Results racing through the attempt task group. The grace timer is a task
/// so a direct winner can cancel it before the relay ever dials.
private enum RaceEvent: Sendable {
    case candidate(CandidateResult)
    case relayDelayElapsed
}

/// Sendable outcome handed back through the task group.
private struct CandidateResult: Sendable {
    let host: String
    let errorDescription: String?
}

/// Holds authenticated candidates until the client actor accepts or closes
/// them. Every stored entry is taken exactly once by the parent drain loop.
private final class CandidateStore: @unchecked Sendable {
    private let lock = NSLock()
    private var entries: [String: AuthenticatedCandidate] = [:]

    func store(_ candidate: AuthenticatedCandidate, host: String) {
        lock.lock()
        entries[host] = candidate
        lock.unlock()
    }

    func take(host: String) -> AuthenticatedCandidate? {
        lock.lock()
        defer { lock.unlock() }
        return entries.removeValue(forKey: host)
    }
}

/// QUIC client with PSK handshake, encrypted frames, request/response pairing
/// and an event stream (spec §9, §10.1, §12).
actor JijmClient: JijmClientProtocol {
    nonisolated let events: AsyncStream<ClientEvent>

    private let eventContinuation: AsyncStream<ClientEvent>.Continuation
    private let store: any PairingStore
    private let makeTransport: @Sendable (String, UInt16, String) throws -> any JijmTransport
    private let makeRelayTransport: @Sendable (String, String) throws -> any JijmTransport
    private let pathSource: any NetworkPathSource

    private var pairing: JijmPairing?
    private var stateValue: ConnectionState
    private var connectionPathValue: ConnectionPath?

    private var transport: (any JijmTransport)?
    private var reader: JijmByteReader?
    private var codec: JijmFrameCodec?
    private var screenTransport: (any JijmTransport)?
    private var screenInput: AsyncStream<ScreenCastInput>.Continuation?

    private var receiveTask: Task<Void, Never>?
    private var retryTask: Task<Void, Never>?
    /// One writer per committed connection. Requests enqueue sealed frames on
    /// the actor; this task drains them one at a time so the transport sees
    /// exactly the order the codec sealed them in.
    private var sendTask: Task<Void, Never>?
    private var sendContinuation: AsyncStream<Data>.Continuation?
    /// Bumped on every commit and teardown. A writer or receive loop that
    /// belongs to an older connection ignores its failure, so a stale
    /// connection cannot schedule a second retry for the current one.
    private var connectionID: UInt64 = 0
    private var attempt = 0
    private var intentionalDisconnect = false
    /// Set by `connect()` and cleared by `disconnect()`/`pair()`. A path
    /// change only reconnects while the user still wants a connection.
    private var wantsConnection = false

    /// Last path the client acted on. Internal so tests can wait for the
    /// monitor callback to be processed deterministically.
    private(set) var lastPathSignature: NetworkPathSignature?
    private(set) var pathSatisfied = true
    /// A path change arrived while an attempt was in flight. The next
    /// `scheduleRetry` skips the backoff so the reconnection is immediate.
    private var wakeRequested = false
    /// An immediate retry was requested while an attempt was still unwinding.
    /// It must wait until `performAttempt` clears `attemptInFlight`, otherwise
    /// the retry task runs while the flag is still set and is silently skipped.
    private var immediateRetryPending = false
    /// Whether the in-flight race already included embedded Tailscale
    /// candidates. If the node becomes ready mid-attempt, a race without those
    /// candidates can be superseded instead of waiting out its timeouts.
    private var attemptIncludesEmbeddedTailscale = false

    /// Bumped whenever the pairing or connection intent is revoked. Each
    /// attempt captures the generation it started under and drops its
    /// candidate if the value moved while an await was suspended.
    private var generation: UInt64 = 0
    private var attemptInFlight = false
    private var attemptStartedAt: ContinuousClock.Instant?
    private var attemptTask: Task<Void, Never>?
    /// Coalesces overlapping scene-activation probes into one ping.
    private var healthCheckInFlight = false
    /// A busy host reads RPCs serially: a health ping queued behind
    /// in-flight work times out on a live transport. The probe is re-run
    /// after the queue drains instead of replacing the connection.
    private var healthCheckRecheckTask: Task<Void, Never>?

    private let requestLogClient = String(UUID().uuidString.prefix(8))
    private var nextRequestID = 1
    private var pending: [Int: CheckedContinuation<JSONValue, Error>] = [:]

    private(set) var openChatID: String?
    private(set) var watchedRunID: String?
    /// Whether this client asked to mirror the personal shell. A reconnect
    /// replays shell.watch, mirroring the terminal subscription.
    private(set) var shellWatched = false

    /// Last thread version per chat, learned from ack events. A reconnect
    /// replays chat.open with these so the desktop can diff.
    private(set) var chatVersions: [String: UInt64] = [:]
    /// Set when the host answered chat.ack with an unknown method. Older
    /// hosts keep their send-watermark resume rule; the next connection may
    /// be an upgraded host, so hello clears it.
    private var chatAckUnsupported = false
    /// Envelope key of the current desktop process, from hello.
    private(set) var syncEpoch: String?

    private static let requestTimeout: TimeInterval = 10
    /// Snapshot-sized reads (a chat thread, Git, files) legitimately take a
    /// slow host longer than a control RPC, so a slow answer is not a dead
    /// link. The transport still fails a request the moment the link drops.
    private static let readTimeout: TimeInterval = 20
    private static let foregroundPingTimeout: TimeInterval = 2
    private static let healthCheckRecheckDelay: TimeInterval = 2
    private static let connectTimeout: TimeInterval = 5
    /// The relay dials after the direct candidates had a head start, so a
    /// working LAN or Tailscale path always wins.
    static let relayGracePeriod: TimeInterval = 1.2

    static func backoffDelay(
        attempt: Int,
        isExpensivePath: Bool,
        powerTier: PowerTier
    ) -> TimeInterval {
        powerTier.reconnectBackoffSeconds(
            attempt: attempt,
            isExpensivePath: isExpensivePath
        )
    }

    init(
        pairing: JijmPairing? = nil,
        store: any PairingStore = KeychainPairingStore(),
        makeTransport: @escaping @Sendable (String, UInt16, String) throws -> any JijmTransport = { host, port, fingerprint in
            try QUICTransport(host: host, port: port, certFingerprint: fingerprint)
        },
        makeRelayTransport: @escaping @Sendable (String, String) throws -> any JijmTransport = { relay, room in
            try RelayTransport(relay: relay, room: room)
        },
        pathSource: any NetworkPathSource = NWPathMonitorSource()
    ) {
        let loaded: JijmPairing?
        if let pairing {
            loaded = pairing
        } else {
            do {
                loaded = try store.load()
            } catch {
                ConnectionLog.shared.error("keychain pairing load failed error=\(String(describing: error))")
                loaded = nil
            }
        }
        self.pairing = loaded
        self.store = store
        self.makeTransport = makeTransport
        self.makeRelayTransport = makeRelayTransport
        self.pathSource = pathSource
        self.stateValue = loaded == nil ? .unpaired : .disconnected

        let (stream, continuation) = AsyncStream.makeStream(
            of: ClientEvent.self,
            bufferingPolicy: .bufferingNewest(256)
        )
        self.events = stream
        self.eventContinuation = continuation

        // The observer is unstructured and not owned: `deinit` stops the
        // source, which finishes the stream and ends the loop. The weak self
        // keeps the client free to deallocate in the meantime.
        pathSource.start()
        let updates = pathSource.signatures
        Task { [weak self] in
            for await signature in updates {
                guard !Task.isCancelled else { return }
                await self?.handlePathUpdate(signature)
            }
        }
    }

    deinit {
        pathSource.stop()
    }

    // MARK: State

    func currentState() async -> ConnectionState {
        stateValue
    }

    func currentPairing() async -> JijmPairing? {
        pairing
    }

    func currentConnectionPath() async -> ConnectionPath? {
        connectionPathValue
    }

    private func setState(_ new: ConnectionState) {
        guard stateValue != new else { return }
        let oldState = String(describing: stateValue)
        let newState = String(describing: new)
        ConnectionLog.shared.info("state \(oldState) -> \(newState)")
        stateValue = new
        eventContinuation.yield(.state(new))
    }

    // MARK: Lifecycle

    func connect() async {
        let stateDescription = String(describing: stateValue)
        let hostCount = pairing?.hosts.count ?? 0
        ConnectionLog.shared.info("connect entry state=\(stateDescription) hosts=\(hostCount)")
        intentionalDisconnect = false
        retryTask?.cancel()
        retryTask = nil
        guard pairing != nil else {
            ConnectionLog.shared.info("connect early return: no pairing")
            setState(.unpaired)
            return
        }
        wantsConnection = true
        if stateValue == .ready {
            // A backgrounded app can come back with a dead QUIC connection
            // that the receive loop has not noticed yet. Probe it before
            // trusting the ready state.
            await verifyReadyConnection()
            return
        }
        // If a previous attempt has been in flight for >= 2s (e.g. suspended
        // in the background), cancel it so foreground recovery starts fresh
        // instead of waiting out stale sockets.
        if attemptInFlight,
           let started = attemptStartedAt,
           started.duration(to: .now) >= .seconds(2) {
            ConnectionLog.shared.info("connect superseding stale in-flight attempt")
            generation &+= 1
            attemptTask?.cancel()
            attemptTask = nil
            attemptInFlight = false
            attemptStartedAt = nil
        }
        // Foreground wake-up resets the backoff ladder so the first retry is
        // not delayed by attempts that failed before the app was suspended.
        attempt = 0
        immediateRetryPending = false
        await performAttempt()
    }

    func preferEmbeddedTailscale(preserveHealthyConnection: Bool) async {
        guard wantsConnection, pairing?.hosts.contains(where: { ConnectionPath.kind(of: $0) == .tailscale }) == true else {
            return
        }
        if case .embeddedTailscale = connectionPathValue { return }
        if preserveHealthyConnection {
            if stateValue == .ready {
                guard pending.isEmpty else {
                    // The host reads RPCs serially. A probe queued behind work in
                    // flight would mistake a busy host for a dead transport.
                    ConnectionLog.shared.info("tailscale ready: keeping active connection client=\(requestLogClient) connection=\(connectionID) pending=\(pending.count)")
                    return
                }
                // The node can finish rebuilding after foreground recovery has
                // already found a healthy route. Probe that route before replacing it.
                await verifyReadyConnection(reason: "tailscale_ready")
                return
            }
            // The node became ready while a race started before it was
            // available. Replace that attempt so tsnet candidates join now
            // instead of waiting out direct-address timeouts first.
            guard wantsConnection, !intentionalDisconnect, pathSatisfied,
                  attemptInFlight, !attemptIncludesEmbeddedTailscale else {
                ConnectionLog.shared.debug("tailscale ready: leaving current reconnect in progress client=\(requestLogClient)")
                return
            }
            ConnectionLog.shared.info("tailscale ready: restarting attempt with embedded candidates client=\(requestLogClient)")
            generation &+= 1
            attemptTask?.cancel()
            attemptTask = nil
            attemptInFlight = false
            attemptStartedAt = nil
            retryTask?.cancel()
            retryTask = nil
            wakeRequested = false
            immediateRetryPending = false
            attempt = 0
            await performAttempt()
            return
        }
        await disconnect()
        await connect()
    }

    func leaveEmbeddedTailscale() async {
        guard wantsConnection else { return }
        guard case .embeddedTailscale = connectionPathValue else { return }
        await disconnect()
        await connect()
    }

    /// Foreground health check for a `.ready` connection. A live ping keeps
    /// the connection; a failure on an idle queue closes the zombie and
    /// starts a fresh race with the retry counter reset. A failure with work
    /// in flight proves nothing on a serial host and re-probes instead.
    private func verifyReadyConnection(reason: String = "foreground") async {
        let currentConnection = connectionID
        let context = "health check reason=\(reason) client=\(requestLogClient) connection=\(currentConnection)"
        guard !healthCheckInFlight else {
            ConnectionLog.shared.debug("\(context) status=already_in_flight")
            return
        }
        let gen = generation
        healthCheckInFlight = true
        defer { healthCheckInFlight = false }

        let start = ContinuousClock.now
        EnergyMonitor.shared.recordNetworkPing()
        do {
            _ = try await request("ping", timeout: Self.foregroundPingTimeout)
            let elapsedMS = Int((ContinuousClock.now - start) / .milliseconds(1))
            ConnectionLog.shared.info("\(context) status=kept elapsed_ms=\(elapsedMS)")
            healthCheckRecheckTask?.cancel()
            healthCheckRecheckTask = nil
            return
        } catch {
            ConnectionLog.shared.error("\(context) status=failed code=\(ConnectionLog.errorCode(error))")
        }

        guard gen == generation, currentConnection == connectionID,
              stateValue == .ready, !intentionalDisconnect else { return }

        // The host reads one connection's RPCs serially, so the ping can sit
        // behind slow in-flight work and time out on a healthy transport.
        // Wait for the queue to drain and probe again before replacing it.
        if !pending.isEmpty {
            ConnectionLog.shared.info("\(context) status=deferred pending=\(pending.count)")
            scheduleHealthCheckRecheck(reason: reason)
            return
        }

        ConnectionLog.shared.info("\(context) status=replacing")
        retryTask?.cancel()
        retryTask = nil
        closeTransport()
        failAllPending(JijmClientError.disconnected)
        attempt = 0
        setState(.reconnecting(attempt: 0))
        await performAttempt()
    }

    private func scheduleHealthCheckRecheck(reason: String) {
        healthCheckRecheckTask?.cancel()
        let gen = generation
        let connection = connectionID
        healthCheckRecheckTask = Task { [weak self] in
            try? await Task.sleep(
                nanoseconds: UInt64(Self.healthCheckRecheckDelay * 1_000_000_000)
            )
            guard !Task.isCancelled, let self else { return }
            await self.recheckReadyConnection(
                generation: gen,
                connection: connection,
                reason: reason
            )
        }
    }

    private func recheckReadyConnection(
        generation gen: UInt64,
        connection: UInt64,
        reason: String
    ) async {
        guard gen == generation, connection == connectionID,
              stateValue == .ready, !intentionalDisconnect else { return }
        healthCheckRecheckTask = nil
        await verifyReadyConnection(reason: "\(reason) recheck")
    }

    // MARK: Network path

    /// Coalesced `NWPathMonitor` update. A dead path cancels the sleeping
    /// retry and keeps the client from re-arming the backoff until the path
    /// returns; a changed or restored path wakes the reconnect loop without
    /// waiting for the timer.
    private func handlePathUpdate(_ signature: NetworkPathSignature) async {
        guard signature != lastPathSignature else {
            ConnectionLog.shared.debug("path update ignored: duplicate status=\(signature.status.rawValue) interfaces=\(signature.interfaceDescription)")
            return
        }
        let previous = lastPathSignature
        lastPathSignature = signature
        pathSatisfied = signature.isSatisfied
        (transport as? RelayTransport)?.setExpensivePath(signature.isExpensive)
        let previousDescription = previous.map {
            "\($0.status.rawValue)[\($0.interfaceDescription)]"
        } ?? "none"
        ConnectionLog.shared.info("path change previous=\(previousDescription) status=\(signature.status.rawValue) interfaces=\(signature.interfaceDescription) expensive=\(signature.isExpensive)")

        guard signature.isSatisfied else {
            wakeRequested = false
            immediateRetryPending = false
            if retryTask != nil {
                retryTask?.cancel()
                retryTask = nil
                ConnectionLog.shared.info("path unsatisfied: cancelled sleeping retry")
            }
            if attemptInFlight {
                ConnectionLog.shared.info("path unsatisfied: in-flight attempt may finish")
            } else if wantsConnection, pairing != nil, !intentionalDisconnect, !stateValue.isReady {
                setState(.reconnecting(attempt: attempt))
                ConnectionLog.shared.info("path unsatisfied: retries suppressed")
            } else {
                ConnectionLog.shared.info("path unsatisfied: no retry scheduled")
            }
            return
        }

        // The first update only establishes the baseline; `connect()` owns
        // the initial attempt.
        guard previous != nil else {
            ConnectionLog.shared.info("path baseline recorded; waiting for connect")
            return
        }
        guard wantsConnection, !intentionalDisconnect, pairing != nil else {
            ConnectionLog.shared.info("path satisfied: no connection intent, recorded only")
            return
        }

        retryTask?.cancel()
        retryTask = nil
        attempt = 0
        if attemptInFlight {
            wakeRequested = true
            ConnectionLog.shared.info("path change during in-flight attempt: next retry will be immediate")
            return
        }
        wakeRequested = false
        if stateValue.isReady {
            ConnectionLog.shared.info("path change while ready: running health check")
            await verifyReadyConnection()
            return
        }
        setState(.reconnecting(attempt: 0))
        ConnectionLog.shared.info("path change: starting attempt immediately")
        await performAttempt()
    }

    func disconnect() async {
        generation &+= 1
        attemptTask?.cancel()
        attemptTask = nil
        attemptInFlight = false
        attemptStartedAt = nil
        intentionalDisconnect = true
        wantsConnection = false
        wakeRequested = false
        immediateRetryPending = false
        attemptIncludesEmbeddedTailscale = false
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
        shellWatched = false
        chatVersions = [:]
        syncEpoch = nil
        setState(.unpaired)
    }

    // MARK: Connection

    /// Single-flight wrapper: a re-entrant connect joins the attempt already
    /// running instead of opening a second transport.
    private func performAttempt(generation expected: UInt64? = nil) async {
        let gen = expected ?? generation
        guard gen == generation, !intentionalDisconnect, !attemptInFlight else {
            let currentGeneration = generation
            let intentional = intentionalDisconnect
            let inFlight = attemptInFlight
            ConnectionLog.shared.debug("performAttempt skipped generation=\(gen) current_generation=\(currentGeneration) intentional_disconnect=\(intentional) attempt_in_flight=\(inFlight)")
            return
        }
        attemptInFlight = true
        attemptStartedAt = .now
        let task = Task<Void, Never> { [weak self] in
            await self?.attemptConnection(generation: gen)
        }
        attemptTask = task
        defer {
            if gen == generation {
                attemptInFlight = false
                attemptStartedAt = nil
                attemptTask = nil
                if immediateRetryPending, wantsConnection, !intentionalDisconnect {
                    immediateRetryPending = false
                    retryTask?.cancel()
                    retryTask = Task { [weak self] in
                        await self?.runScheduledAttempt(generation: gen)
                    }
                }
            }
        }
        await task.value
    }

    /// The loopback address is the Mac when running in the simulator, but the
    /// phone itself on a device, so it only joins the race there.
    static var loopbackCandidateEnabled: Bool {
        #if targetEnvironment(simulator)
        return true
        #else
        return false
        #endif
    }

    /// Preserves pairing order, drops duplicate hosts, and appends the
    /// loopback fallback only when the platform can use it.
    static func candidateHosts(from hosts: [String], includeLoopback: Bool) -> [String] {
        var seen = Set<String>()
        var result: [String] = []
        for host in hosts {
            if host == "127.0.0.1", !includeLoopback { continue }
            if seen.insert(host).inserted {
                result.append(host)
            }
        }
        if includeLoopback, seen.insert("127.0.0.1").inserted {
            result.append("127.0.0.1")
        }
        return result
    }

    /// The relay credentials to dial, or nil when the pairing has none.
    static func relayTarget(from pairing: JijmPairing) -> (relay: String, room: String)? {
        guard let relay = pairing.relay, let room = pairing.room,
              let canonical = JijmPairing.canonicalRelay(relay),
              JijmPairing.isValidRoom(room) else {
            return nil
        }
        return (canonical, room)
    }

    private func attemptConnection(generation gen: UInt64) async {
        guard gen == generation, !intentionalDisconnect else { return }
        guard let pairing else {
            ConnectionLog.shared.info("attempt skipped: pairing cleared")
            setState(.unpaired)
            return
        }
        setState(.connecting)

        guard let port = UInt16(exactly: pairing.port) else {
            ConnectionLog.shared.error("attempt failed: invalid port \(pairing.port)")
            scheduleRetry(after: QUICTransport.TransportError.invalidPort)
            return
        }

        let relayTarget = Self.relayTarget(from: pairing)
        if pairing.relay != nil, relayTarget == nil {
            ConnectionLog.shared.error("attempt ignored unusable relay/room")
        }
        // A relay-only pairing must not invent a simulator loopback candidate:
        // the relay is the only intended path.
        let includeLoopback = Self.loopbackCandidateEnabled
            && !(pairing.hosts.isEmpty && relayTarget != nil)
        let hosts = Self.candidateHosts(
            from: pairing.hosts,
            includeLoopback: includeLoopback
        )
        let systemSpecs = hosts.map { host in
            TransportCandidateSpec(
                label: host,
                kind: .direct(host: host, port: port)
            )
        }
        var embeddedSpecs: [TransportCandidateSpec] = []
        #if JIJM_EMBEDDED_TS
        let embeddedReady = await MainActor.run {
            EmbeddedTailscale.shared.mode == .embedded && EmbeddedTailscale.shared.state == .ready
        }
        if embeddedReady {
            embeddedSpecs = hosts.filter { ConnectionPath.kind(of: $0) == .tailscale }.map { host in
                TransportCandidateSpec(label: "tsnet:\(host)", kind: .embeddedTailscale(host: host, port: port))
            }
        }
        guard gen == generation, !intentionalDisconnect else { return }
        attemptIncludesEmbeddedTailscale = !embeddedSpecs.isEmpty
        #endif
        let directSpecs = embeddedSpecs + systemSpecs
        let embeddedLabels = Set(embeddedSpecs.map(\.label))
        let relaySpec = relayTarget.map { target in
            TransportCandidateSpec(
                label: "relay:\(JijmPairing.relayHost(target.relay) ?? target.relay)",
                kind: .relay(relay: target.relay, room: target.room)
            )
        }
        let attemptNumber = attempt
        let labels = directSpecs.map(\.label) + (relaySpec.map { [$0.label] } ?? [])
        EnergyMonitor.shared.recordReconnectAttempt()
        ConnectionLog.shared.info("attempt cycle \(attemptNumber) candidates=\(labels.joined(separator: ","))")

        // Direct candidates connect and authenticate at the same time. The
        // relay candidate joins after a short grace period (immediately on a
        // metered path or when there is no direct candidate), and only if no
        // direct candidate has won yet.
        let raceStart = Date()
        let store = CandidateStore()
        var winnerHost: String?
        var lastErrorDescription: String?
        var delayedRelay = relaySpec

        await withTaskGroup(of: RaceEvent.self) { group in
            for spec in directSpecs {
                let isLocalOrLAN: Bool
                if case .direct(let host, _) = spec.kind {
                    let kind = ConnectionPath.kind(of: host)
                    isLocalOrLAN = kind == .lan || kind == .local
                } else {
                    isLocalOrLAN = false
                }
                let delayFallback = !embeddedSpecs.isEmpty && !embeddedLabels.contains(spec.label) && !isLocalOrLAN
                group.addTask { [self] in
                    if delayFallback {
                        do {
                            try await Task.sleep(for: .milliseconds(1200))
                        } catch {
                            return .candidate(CandidateResult(host: spec.label, errorDescription: nil))
                        }
                    }
                    return .candidate(await raceCandidate(
                        spec: spec,
                        pairing: pairing,
                        generation: gen,
                        store: store
                    ))
                }
            }

            if let relaySpec {
                if directSpecs.isEmpty || (embeddedSpecs.isEmpty && (lastPathSignature?.isExpensive ?? false)) {
                    group.addTask { [self] in
                        .candidate(await raceCandidate(
                            spec: relaySpec,
                            pairing: pairing,
                            generation: gen,
                            store: store
                        ))
                    }
                    delayedRelay = nil
                } else {
                    group.addTask {
                        try? await Task.sleep(
                            nanoseconds: UInt64(Self.relayGracePeriod * 1_000_000_000)
                        )
                        return .relayDelayElapsed
                    }
                }
            }

            while let event = await group.next() {
                switch event {
                case .relayDelayElapsed:
                    guard let spec = delayedRelay,
                          winnerHost == nil,
                          gen == generation,
                          !intentionalDisconnect else { continue }
                    delayedRelay = nil
                    ConnectionLog.shared.info("relay candidate joins after grace period")
                    group.addTask { [self] in
                        .candidate(await raceCandidate(
                            spec: spec,
                            pairing: pairing,
                            generation: gen,
                            store: store
                        ))
                    }
                case .candidate(let result):
                    if let errorDescription = result.errorDescription {
                        lastErrorDescription = errorDescription
                        continue
                    }
                    guard let candidate = store.take(host: result.host) else { continue }
                    if winnerHost == nil,
                       gen == generation,
                       !intentionalDisconnect,
                       !Task.isCancelled {
                        winnerHost = result.host
                        let elapsedMS = Int(Date().timeIntervalSince(raceStart) * 1000)
                        ConnectionLog.shared.info("race winner host=\(result.host) elapsed_ms=\(elapsedMS)")
                        commit(
                            candidate: candidate.transport,
                            reader: candidate.reader,
                            codec: candidate.codec,
                            host: candidate.host,
                            path: candidate.path
                        )
                        group.cancelAll()
                    } else {
                        ConnectionLog.shared.info("candidate closed host=\(result.host): race already decided or attempt superseded")
                        candidate.transport.close()
                    }
                }
            }
        }

        guard gen == generation, !intentionalDisconnect, !Task.isCancelled else { return }
        if winnerHost != nil {
            await resubscribe()
            return
        }

        let aggregate = JijmClientError(
            code: "connect_failed",
            message: lastErrorDescription.map { "无法连接：\($0)" } ?? "无法连接"
        )
        scheduleRetry(after: aggregate)
    }

    private func createTransport(
        for spec: TransportCandidateSpec,
        pairing: JijmPairing
    ) throws -> any JijmTransport {
        switch spec.kind {
        case .direct(let host, let port):
            return try makeTransport(host, port, pairing.certFingerprint)
        #if JIJM_EMBEDDED_TS
        case .embeddedTailscale(let host, let port):
            return EmbeddedTailscaleTransport(host: host, port: port, fingerprint: pairing.certFingerprint)
        #endif
        case .relay(let relay, let room):
            return try makeRelayTransport(relay, room)
        }
    }

    private func path(for spec: TransportCandidateSpec) -> ConnectionPath {
        switch spec.kind {
        case .direct(let host, let port):
            return .direct(address: host, port: port)
        #if JIJM_EMBEDDED_TS
        case .embeddedTailscale(let host, let port):
            return .embeddedTailscale(address: host, port: port)
        #endif
        case .relay(let relay, _):
            return .relay(host: JijmPairing.relayHost(relay) ?? relay)
        }
    }

    /// Runs one candidate's connect + authenticate and parks the result in
    /// `store`. Cancellation (a loser lost the race or the attempt was
    /// superseded) closes the transport immediately instead of waiting for
    /// the connect timeout.
    private func raceCandidate(
        spec: TransportCandidateSpec,
        pairing: JijmPairing,
        generation gen: UInt64,
        store: CandidateStore
    ) async -> CandidateResult {
        let host = spec.label
        let candidate: any JijmTransport
        do {
            candidate = try createTransport(for: spec, pairing: pairing)
        } catch {
            ConnectionLog.shared.error("candidate create failed host=\(host) error=\(String(describing: error))")
            return CandidateResult(host: host, errorDescription: "\(host): \(error)")
        }

        return await withTaskCancellationHandler {
            ConnectionLog.shared.info("candidate connect start host=\(host)")
            let connectStart = Date()
            do {
                try await candidate.connect(timeout: Self.connectTimeout)
            } catch {
                ConnectionLog.shared.error("candidate connect failed host=\(host) error=\(String(describing: error))")
                candidate.close()
                return CandidateResult(host: host, errorDescription: "\(host): \(error)")
            }
            let elapsedMS = Int(Date().timeIntervalSince(connectStart) * 1000)
            ConnectionLog.shared.info("candidate connect success host=\(host) elapsed_ms=\(elapsedMS)")

            // The pairing may have been revoked or another candidate may
            // have won while connect was suspended.
            guard await beginAuthenticating(generation: gen) else {
                ConnectionLog.shared.info("candidate closed host=\(host): generation changed or race already decided")
                candidate.close()
                return CandidateResult(host: host, errorDescription: "\(host): superseded")
            }

            let reader = JijmByteReader(chunks: candidate.chunks)
            ConnectionLog.shared.info("authenticate start host=\(host)")
            do {
                let codec = try await authenticate(
                    over: candidate,
                    reader: reader,
                    pairing: pairing,
                    generation: gen
                )
                ConnectionLog.shared.info("authenticate success host=\(host)")
                guard await isAttemptCurrent(generation: gen) else {
                    ConnectionLog.shared.info("candidate closed host=\(host): generation changed or race already decided after authenticate")
                    candidate.close()
                    return CandidateResult(host: host, errorDescription: "\(host): superseded")
                }
                store.store(
                    AuthenticatedCandidate(
                        host: host,
                        path: path(for: spec),
                        transport: candidate,
                        reader: reader,
                        codec: codec
                    ),
                    host: host
                )
                return CandidateResult(host: host, errorDescription: nil)
            } catch {
                ConnectionLog.shared.error("authenticate failed host=\(host) error=\(String(describing: error))")
                candidate.close()
                return CandidateResult(host: host, errorDescription: "\(host): \(error)")
            }
        } onCancel: {
            ConnectionLog.shared.debug("candidate cancelled host=\(host)")
            candidate.close()
        }
    }

    /// True while the attempt that owns this candidate is still current.
    private func isAttemptCurrent(generation gen: UInt64) -> Bool {
        gen == generation && !intentionalDisconnect
    }

    /// Publishes the authenticating state only before a winner commits, so a
    /// late loser cannot drag a ready connection back to `.authenticating`.
    private func beginAuthenticating(generation gen: UInt64) -> Bool {
        guard gen == generation, !intentionalDisconnect, !stateValue.isReady else {
            return false
        }
        setState(.authenticating)
        return true
    }

    /// Publishes a fully authenticated candidate and replaces any previous
    /// connection (closing it and cancelling its receive loop).
    private func commit(
        candidate: any JijmTransport,
        reader: JijmByteReader,
        codec: JijmFrameCodec,
        host: String,
        path: ConnectionPath
    ) {
        receiveTask?.cancel()
        receiveTask = nil
        stopSendLoop()
        transport?.close()
        screenTransport?.close()
        connectionID &+= 1
        transport = candidate
        (candidate as? RelayTransport)?.setExpensivePath(lastPathSignature?.isExpensive ?? false)
        self.reader = reader
        self.codec = codec
        connectionPathValue = path
        attempt = 0
        wakeRequested = false
        immediateRetryPending = false
        setState(.ready)
        ConnectionLog.shared.info("commit host=\(host) path=\(String(describing: path)) state -> ready")
        startReceiveLoop(connectionID: connectionID)
        startSendLoop(transport: candidate, connectionID: connectionID)
    }

    private func authenticate(
        over transport: any JijmTransport,
        reader: JijmByteReader,
        pairing: JijmPairing,
        generation gen: UInt64,
        screenWindowID: UInt32? = nil,
        screenVirtualDisplay: ScreenCastVirtualDisplay? = nil,
        screenCodec: String? = nil
    ) async throws -> JijmFrameCodec {
        guard gen == generation, !intentionalDisconnect else {
            throw JijmClientError.disconnected
        }

        let cNonce = JijmCrypto.randomBytes(32).base64URLEncodedString
        let ephemeral = JijmCrypto.newEphemeralKey()
        let clientEphemeral = ephemeral.publicKeyText
        let proof = JijmCrypto.helloProof(
            psk: pairing.psk,
            version: JijmCrypto.handshakeVersion,
            deviceID: pairing.deviceID,
            cNonce: cNonce,
            clientEphemeral: clientEphemeral
        )
        var hello: [String: JSONValue] = [
            "t": .string("hello"),
            "v": .int(JijmPairing.protocolVersion),
            "hv": .int(JijmCrypto.handshakeVersion),
            "device_id": .string(pairing.deviceID),
            "device_name": .string(pairing.deviceName),
            "c_nonce": .string(cNonce),
            "eph": .string(clientEphemeral),
            "proof": .string(proof.base64URLEncodedString)
        ]
        if screenWindowID != nil || screenVirtualDisplay != nil {
            var cast: [String: JSONValue] = ["window_id": .int(Int(screenWindowID ?? 0))]
            if let vd = screenVirtualDisplay {
                cast["virtual"] = .object([
                    "width": .int(vd.width),
                    "height": .int(vd.height),
                    "scale": .int(vd.scale)
                ])
            }
            if let screenCodec {
                cast["codec"] = .string(screenCodec)
            }
            hello["screen_cast"] = .object(cast)
        }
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
              welcome.version == JijmPairing.protocolVersion else {
            throw JijmClientError.authenticationFailed
        }
        // A v1 host answers with a missing handshake version or an explicit
        // refusal. Never fall back to the static-PSK-only exchange.
        if let refusal = welcome.error, !refusal.isEmpty {
            throw JijmClientError(code: "auth_failed", message: "主机握手版本不兼容")
        }
        guard welcome.handshakeVersion == JijmCrypto.handshakeVersion,
              let sNonce = welcome.serverNonce, !sNonce.isEmpty,
              let serverEphemeral = welcome.serverEphemeral, !serverEphemeral.isEmpty,
              let proofText = welcome.proof,
              let receivedProof = Data(base64URLEncoded: proofText) else {
            throw JijmClientError.authenticationFailed
        }

        let expected = JijmCrypto.welcomeProof(
            psk: pairing.psk,
            version: JijmCrypto.handshakeVersion,
            deviceID: pairing.deviceID,
            cNonce: cNonce,
            sNonce: sNonce,
            clientEphemeral: clientEphemeral,
            serverEphemeral: serverEphemeral
        )
        guard JijmCrypto.constantTimeEquals(expected, receivedProof) else {
            throw JijmClientError.authenticationFailed
        }

        let sharedSecret: Data
        do {
            sharedSecret = try JijmCrypto.sharedSecret(
                privateKey: ephemeral.privateKey,
                peerText: serverEphemeral
            )
        } catch {
            throw JijmClientError.authenticationFailed
        }
        let keys = JijmCrypto.sessionKeys(
            psk: pairing.psk,
            version: JijmCrypto.handshakeVersion,
            deviceID: pairing.deviceID,
            cNonce: cNonce,
            sNonce: sNonce,
            clientEphemeral: clientEphemeral,
            serverEphemeral: serverEphemeral,
            sharedSecret: sharedSecret
        )
        return JijmFrameCodec(c2s: keys.c2s, s2c: keys.s2c)
    }

    private func closeTransport() {
        healthCheckRecheckTask?.cancel()
        healthCheckRecheckTask = nil
        receiveTask?.cancel()
        receiveTask = nil
        stopSendLoop()
        connectionID &+= 1
        screenTransport?.close()
        transport?.close()
        transport = nil
        reader = nil
        codec = nil
        connectionPathValue = nil
    }

    private func stopSendLoop() {
        sendContinuation?.finish()
        sendContinuation = nil
        sendTask?.cancel()
        sendTask = nil
    }

    /// One writer per committed connection. The actor yields sealed frames in
    /// nonce order; this task sends them one at a time, so concurrent requests
    /// cannot reorder the wire writes and trip the server's frame codec.
    private func startSendLoop(transport: any JijmTransport, connectionID: UInt64) {
        let (frames, continuation) = AsyncStream<Data>.makeStream(
            of: Data.self,
            bufferingPolicy: .unbounded
        )
        sendContinuation = continuation
        sendTask = Task { [weak self] in
            for await frame in frames {
                guard !Task.isCancelled else { return }
                do {
                    try await transport.sendFrame(frame)
                } catch {
                    await self?.handleSendFailure(
                        error,
                        transport: transport,
                        connectionID: connectionID
                    )
                    return
                }
            }
        }
    }

    /// A failed write means the connection cannot carry frames any more.
    /// Tear it down and schedule the retry exactly once. A failure reported
    /// by a writer whose connection already ended is ignored, so the receive
    /// loop and the writer cannot both schedule a retry for the same drop.
    private func handleSendFailure(
        _ error: Error,
        transport failedTransport: any JijmTransport,
        connectionID failedConnectionID: UInt64
    ) {
        guard failedConnectionID == connectionID,
              let current = transport,
              (current as AnyObject) === (failedTransport as AnyObject) else {
            ConnectionLog.shared.debug("send loop failure ignored: stale connection")
            return
        }
        ConnectionLog.shared.error("send loop error=\(String(describing: error))")
        closeTransport()
        failAllPending(JijmClientError.disconnected)
        scheduleRetry(after: error)
    }

    private func scheduleRetry(after error: Error) {
        if intentionalDisconnect {
            ConnectionLog.shared.info("scheduleRetry skipped: intentional disconnect")
            setState(.disconnected)
            return
        }
        let errorDescription = String(describing: error)

        // A dead path cannot carry a connection; parking here avoids a
        // pointless 5s-cycle spin. `handlePathUpdate` restarts the loop.
        guard pathSatisfied else {
            attempt += 1
            immediateRetryPending = false
            ConnectionLog.shared.info("scheduleRetry suppressed: network path unsatisfied attempt=\(attempt) error=\(errorDescription)")
            setState(.reconnecting(attempt: attempt))
            return
        }

        // A path change landed while this attempt was running; the new path
        // deserves a fresh ladder without the old backoff delay. When this is
        // called from inside `attemptConnection`, wait for `performAttempt` to
        // clear `attemptInFlight` before starting the next attempt.
        if wakeRequested {
            wakeRequested = false
            attempt = 0
            ConnectionLog.shared.info("scheduleRetry immediate: network path changed during attempt error=\(errorDescription)")
            setState(.reconnecting(attempt: 0))
            retryTask?.cancel()
            retryTask = nil
            let scheduledGeneration = generation
            if attemptInFlight {
                immediateRetryPending = true
            } else {
                immediateRetryPending = false
                retryTask = Task { [weak self] in
                    await self?.runScheduledAttempt(generation: scheduledGeneration)
                }
            }
            return
        }

        attempt += 1
        immediateRetryPending = false
        let base = Self.backoffDelay(
            attempt: attempt,
            isExpensivePath: lastPathSignature?.isExpensive ?? false,
            powerTier: PowerMonitor.shared.snapshotTier
        )
        let jitter = Double.random(in: 0...(base * 0.25))
        let attemptNumber = attempt
        let delay = base + jitter
        ConnectionLog.shared.info("scheduleRetry attempt=\(attemptNumber) delay_s=\(delay) error=\(errorDescription)")
        setState(.reconnecting(attempt: attempt))

        retryTask?.cancel()
        let scheduledGeneration = generation
        retryTask = Task { [weak self] in
            try? await Task.sleep(nanoseconds: UInt64((base + jitter) * 1_000_000_000))
            guard !Task.isCancelled else { return }
            await self?.runScheduledAttempt(generation: scheduledGeneration)
        }
    }

    /// Once the timer fires, it is no longer cancellable from the outside:
    /// a foreground `connect()` must only cancel a sleeping retry, never
    /// abort the attempt that the timer just started.
    private func runScheduledAttempt(generation scheduledGeneration: UInt64) async {
        retryTask = nil
        await performAttempt(generation: scheduledGeneration)
    }

    // MARK: Receive loop

    private func startReceiveLoop(connectionID: UInt64) {
        receiveTask?.cancel()
        receiveTask = Task { [weak self] in
            await self?.runReceiveLoop(connectionID: connectionID)
        }
    }

    private func runReceiveLoop(connectionID: UInt64) async {
        guard connectionID == self.connectionID else {
            ConnectionLog.shared.debug("receive loop start skipped: stale connection")
            return
        }
        guard let reader, let codec else {
            ConnectionLog.shared.error("receive loop start skipped: reader or codec missing")
            return
        }
        ConnectionLog.shared.info("receive loop start")
        do {
            while !Task.isCancelled {
                let frame = try await reader.readFrame()
                let plaintext = try codec.open(direction: .serverToClient, frame: frame)
                try handleInbound(plaintext)
            }
            ConnectionLog.shared.info("receive loop exit task_cancelled=\(Task.isCancelled)")
        } catch {
            let errorDescription = String(describing: error)
            let intentional = intentionalDisconnect
            ConnectionLog.shared.error("receive loop error=\(errorDescription) task_cancelled=\(Task.isCancelled) intentional_disconnect=\(intentional)")
            guard !Task.isCancelled, !intentionalDisconnect else { return }
            guard connectionID == self.connectionID else {
                ConnectionLog.shared.debug("receive loop failure ignored: stale connection")
                return
            }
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
            ConnectionLog.shared.error("handleInbound envelope decode failed error=\(String(describing: error))")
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
        EnergyMonitor.shared.recordInboundEvent()
        ConnectionLog.shared.trace("inbound event=\(event)")
        do {
            switch event {
            case "chats":
                emit(.chats(try data.decode(ChatsEventPayload.self)))
            case "runs":
                emit(.runs(try data.decode(RunsEventPayload.self)))
            case "projects":
                emit(.projects(try data.decode(ProjectsEventPayload.self)))
            case "chat":
                // The resume cursor moves through ackChat, only after the
                // projection was applied. Receiving an event is not proof
                // that it reached the visible projection.
                emit(.chat(try data.decode(ChatEventPayload.self)))
            case "chat.delta":
                emit(.chatDelta(try data.decode(ChatDeltaPayload.self)))
            case "terminal":
                emit(.terminal(try data.decode(TerminalEventPayload.self)))
            case "shell":
                emit(.shell(try data.decode(ShellTextPayload.self)))
            case "shell.frame":
                emit(.shellFrame(try data.decode(TerminalFramePayload.self)))
            case "terminal.frame":
                emit(.terminalFrame(try data.decode(TerminalFramePayload.self)))
            case "hello":
                let payload = try data.decode(HelloEventPayload.self)
                syncEpoch = payload.syncEpoch
                chatAckUnsupported = false
                applyPairingUpdate(
                    hosts: payload.hosts,
                    relay: payload.relay,
                    room: payload.room
                )
                emit(.hello(payload))
            case "notice":
                emit(.notice(try data.decode(NoticeEventPayload.self)))
            case "chat.settings":
                emit(.chatSettings(try data.decode(ChatSettingsEventPayload.self)))
            case "chat.commands":
                emit(.chatCommands(try data.decode(ChatCommandsEventPayload.self)))
            case "chat.btw":
                emit(.chatBtw(try data.decode(ChatBtwStatePayload.self)))
            case "chat.agent_status":
                emit(.chatAgentStatus(try data.decode(ChatAgentStatusPayload.self)))
            case "blob.wanted":
                emit(.blobWanted(try data.decode(BlobWantedPayload.self).ids))
            default:
                emit(.unknown(event))
            }
        } catch {
            ConnectionLog.shared.error("handleInbound payload decode failed event=\(event) error=\(String(describing: error))")
        }
    }

    private func emit(_ event: ClientEvent) {
        eventContinuation.yield(event)
    }

    /// The desktop includes its current addresses and relay in every hello.
    /// Persisting a changed pairing makes the next reconnect try the new
    /// Tailscale address or Worker without re-pairing. Nothing is written
    /// when the values did not change.
    private func applyPairingUpdate(hosts: [String]?, relay: String?, room: String?) {
        guard var pairing else { return }
        var changed = false

        if let hosts {
            var updated = hosts
                .map { $0.trimmingCharacters(in: .whitespaces) }
                .filter { !$0.isEmpty }
            if !updated.isEmpty {
                if pairing.hosts.contains("127.0.0.1"), !updated.contains("127.0.0.1") {
                    updated.append("127.0.0.1")
                }
                if updated != pairing.hosts {
                    ConnectionLog.shared.info("applyPairingHosts old=\(pairing.hosts.joined(separator: ",")) new=\(updated.joined(separator: ","))")
                    pairing.hosts = updated
                    changed = true
                }
            }
        }

        // A desktop may publish its configured https Worker URL; the phone
        // dials the same origin over wss. An unusable pair is ignored, so a
        // bad hello cannot clear a working relay.
        if let relay, let room,
           let canonical = JijmPairing.canonicalRelay(relay, allowHTTPS: true),
           JijmPairing.isValidRoom(room),
           pairing.relay != canonical || pairing.room != room {
            ConnectionLog.shared.info("applyPairingRelay relay changed room_prefix=\(String(room.prefix(8)))")
            pairing.relay = canonical
            pairing.room = room
            changed = true
        }

        guard changed else { return }
        self.pairing = pairing
        // A keychain failure leaves the in-memory pairing refreshed for this
        // run, matching pair(with:)'s simulator fallback.
        do {
            try store.save(pairing)
        } catch {
            ConnectionLog.shared.error("applyPairingUpdate keychain save failed error=\(String(describing: error))")
        }
    }

    // MARK: Requests

    private func request(
        _ method: String,
        params: [String: JSONValue]? = nil,
        timeout: TimeInterval = JijmClient.requestTimeout,
        syncPhase: String? = nil
    ) async throws -> JSONValue {
        let id = nextRequestID
        nextRequestID += 1
        var context = "rpc method=\(method) client=\(requestLogClient) connection=\(connectionID) id=\(id)"
        if let syncPhase { context += " phase=\(syncPhase)" }
        let start = ContinuousClock.now
        do {
            let result = try await performRequest(
                RequestMessage(id: id, method: method, params: params, trace: requestLogClient),
                timeout: timeout
            )
            let elapsedMS = (ContinuousClock.now - start) / .milliseconds(1)
            if elapsedMS >= 1_000 {
                ConnectionLog.shared.info("\(context) status=ok elapsed_ms=\(Int(elapsedMS))")
            }
            return result
        } catch {
            let elapsedMS = Int((ContinuousClock.now - start) / .milliseconds(1))
            let code = ConnectionLog.errorCode(error)
            ConnectionLog.shared.error("\(context) status=failed code=\(code) elapsed_ms=\(elapsedMS)")
            throw error
        }
    }

    private func performRequest(_ message: RequestMessage, timeout: TimeInterval) async throws -> JSONValue {
        // Sealing and enqueueing happen together on the actor, so the writer
        // receives frames in nonce order even when requests overlap.
        guard stateValue == .ready,
              transport != nil,
              let codec,
              let sendContinuation else {
            throw JijmClientError.notConnected
        }
        let plaintext = try JSONEncoder().encode(message)
        guard let frame = codec.seal(direction: .clientToServer, plaintext: plaintext) else {
            throw JijmClientError(code: "frame_rejected", message: "消息过大")
        }

        scheduleTimeout(for: message.id, timeout: timeout)
        return try await withCheckedThrowingContinuation { continuation in
            pending[message.id] = continuation
            if case .terminated = sendContinuation.yield(frame) {
                failRequest(message.id, error: JijmClientError.disconnected)
            }
        }
    }

    private func scheduleTimeout(for id: Int, timeout: TimeInterval) {
        Task { [weak self] in
            try? await Task.sleep(
                nanoseconds: UInt64(timeout * 1_000_000_000)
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
            do {
                _ = try await request(
                    "chat.open",
                    params: Self.chatOpenParams(
                        chatID: openChatID,
                        haveVersion: chatVersions[openChatID],
                        syncEpoch: syncEpoch
                    )
                )
                ConnectionLog.shared.info("resubscribe chat.open ok chat=\(openChatID)")
            } catch {
                ConnectionLog.shared.error("resubscribe chat.open failed chat=\(openChatID) error=\(String(describing: error))")
            }
        }
        if let watchedRunID {
            do {
                _ = try await request("terminal.watch", params: ["run_id": .string(watchedRunID)])
                ConnectionLog.shared.info("resubscribe terminal.watch ok run=\(watchedRunID)")
            } catch {
                ConnectionLog.shared.error("resubscribe terminal.watch failed run=\(watchedRunID) error=\(String(describing: error))")
            }
        }
        if shellWatched {
            do {
                _ = try await request("shell.watch")
                ConnectionLog.shared.info("resubscribe shell.watch ok")
            } catch {
                ConnectionLog.shared.error("resubscribe shell.watch failed error=\(String(describing: error))")
            }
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
            params: Self.chatOpenParams(chatID: chatID, haveVersion: version, syncEpoch: epoch),
            timeout: Self.readTimeout
        )
    }

    /// Reports the projection version the app applied. A version at or above
    /// the newest event is the normal case; a version behind what the host
    /// pushed is a repair request for a dropped delta. The cursor advances
    /// even while offline, because the next chat.open replay must ask for the
    /// state the app actually holds. The call itself is best-effort.
    func ackChat(_ chatID: String, version: UInt64) async throws {
        guard !chatID.isEmpty else { return }
        chatVersions[chatID] = version
        guard stateValue == .ready, !chatAckUnsupported,
              let encoded = Int(exactly: version) else { return }
        do {
            _ = try await request(
                "chat.ack",
                params: [
                    "chat_id": .string(chatID),
                    "version": .int(encoded)
                ]
            )
        } catch let error as JijmClientError where error.code == "bad_request" {
            // A host that predates chat.ack keeps its old resume rules.
            chatAckUnsupported = true
        } catch {
            // Best-effort: the persisted cursor still drives the next open.
        }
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

    func markChatRead(chatID: String) async throws {
        guard stateValue == .ready else { return }
        _ = try await request("chat.mark_read", params: ["chat_id": .string(chatID)])
    }

    func updateChatPresentation(chatID: String, title: String?, archived: Bool?) async throws {
        guard stateValue == .ready else { throw JijmClientError.notConnected }
        var params: [String: JSONValue] = ["chat_id": .string(chatID)]
        if let title { params["title"] = .string(title) }
        if let archived { params["archived"] = .bool(archived) }
        guard params.count > 1 else { return }
        _ = try await request("chat.presentation", params: params)
    }

    func send(
        text: String,
        chatID: String,
        itemID: String?,
        images: [ChatImageUpload]
    ) async throws {
        try await send(text: text, chatID: chatID, itemID: itemID, clientMsgID: nil, images: images, attachments: [])
    }

    func send(
        text: String,
        chatID: String,
        itemID: String?,
        images: [ChatImageUpload],
        attachments: [ChatAttachmentUpload]
    ) async throws {
        try await send(text: text, chatID: chatID, itemID: itemID, clientMsgID: nil, images: images, attachments: attachments)
    }

    func send(
        text: String,
        chatID: String,
        itemID: String?,
        clientMsgID: String?,
        images: [ChatImageUpload],
        attachments: [ChatAttachmentUpload]
    ) async throws {
        var params: [String: JSONValue] = [
            "chat_id": .string(chatID),
            "text": .string(text)
        ]
        if let itemID, !itemID.isEmpty {
            params["item_id"] = .string(itemID)
        }
        if let clientMsgID, !clientMsgID.isEmpty {
            params["client_msg_id"] = .string(clientMsgID)
        }
        if !images.isEmpty {
            params["images"] = .array(images.map { image in
                var fields: [String: JSONValue] = [
                    "name": .string(image.name),
                    "media_type": .string(image.mediaType)
                ]
                if let blobID = image.blobID, !blobID.isEmpty {
                    fields["blob_id"] = .string(blobID)
                } else if let data = image.data {
                    // Data's Codable form is standard base64, matching the
                    // Go server's []byte decoding.
                    fields["data"] = .string(data.base64EncodedString())
                }
                return .object(fields)
            })
        }
        if !attachments.isEmpty {
            params["attachments"] = .array(attachments.map { attachment in
                var fields: [String: JSONValue] = [
                    "blob_id": .string(attachment.blobID),
                    "name": .string(attachment.name),
                ]
                if let mediaType = attachment.mediaType, !mediaType.isEmpty {
                    fields["media_type"] = .string(mediaType)
                }
                if let size = attachment.size {
                    fields["size"] = .int(Int(size))
                }
                return .object(fields)
            })
        }
        _ = try await request("chat.send", params: params)
    }

    func newChat(projectID: String?, chatID: String?) async throws -> String {
        var params: [String: JSONValue] = [:]
        if let projectID, !projectID.isEmpty {
            params["project_id"] = .string(projectID)
        }
        if let chatID, !chatID.isEmpty {
            params["chat_id"] = .string(chatID)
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

    /// Submits one structured question card, keyed by question text like the
    /// desktop. The server answers with the settled row through a chat delta.
    func answerQuestion(
        chatID: String,
        permissionID: Int,
        answers: [String: String]
    ) async throws {
        var encoded: [String: JSONValue] = [:]
        for (question, answer) in answers {
            encoded[question] = .string(answer)
        }
        _ = try await request(
            "chat.answer_question",
            params: [
                "chat_id": .string(chatID),
                "permission_id": .int(permissionID),
                "answers": .object(encoded)
            ]
        )
    }

    func interrupt(runID: String) async throws {
        _ = try await request("run.interrupt", params: ["run_id": .string(runID)])
    }

    /// Stops the chat's running turn on the host. The row's settled state
    /// arrives through the normal chat delta, so nothing is written locally.
    func interruptChat(chatID: String) async throws {
        _ = try await request("chat.interrupt", params: ["chat_id": .string(chatID)])
    }

    func restartChat(chatID: String) async throws {
        _ = try await request("chat.restart", params: ["chat_id": .string(chatID)])
    }

    func sendChatBtw(chatID: String, text: String) async throws {
        _ = try await request(
            "chat.btw.send",
            params: [
                "chat_id": .string(chatID),
                "text": .string(text)
            ]
        )
    }

    func interruptChatBtw(chatID: String) async throws {
        _ = try await request("chat.btw.interrupt", params: ["chat_id": .string(chatID)])
    }

    func closeChatBtw(chatID: String) async throws {
        _ = try await request("chat.btw.close", params: ["chat_id": .string(chatID)])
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

    // MARK: Personal shell

    func shellStatus() async throws -> ShellStatusPayload {
        let result = try await request("shell.status")
        return try result.decode(ShellStatusPayload.self)
    }

    func shellStart() async throws -> ShellStatusPayload {
        let result = try await request("shell.start")
        return try result.decode(ShellStatusPayload.self)
    }

    func shellRestart() async throws -> ShellStatusPayload {
        let result = try await request("shell.restart")
        return try result.decode(ShellStatusPayload.self)
    }

    /// Records the desired subscription even while offline; `resubscribe`
    /// replays it after reconnect. The desktop's answer already carries the
    /// current status and text, so no separate status call is needed.
    func shellWatch() async throws -> ShellTextPayload {
        shellWatched = true
        guard stateValue == .ready else { return ShellTextPayload() }
        let result = try await request("shell.watch")
        return try result.decode(ShellTextPayload.self)
    }

    func shellUnwatch() async throws {
        shellWatched = false
        guard stateValue == .ready else { return }
        _ = try await request("shell.unwatch")
    }

    func shellInput(text: String, enter: Bool) async throws {
        _ = try await request(
            "shell.input",
            params: [
                "text": .string(text),
                "enter": .bool(enter)
            ]
        )
    }

    func shellKeys(keys: [String]) async throws {
        _ = try await request(
            "shell.keys",
            params: ["keys": .array(keys.map(JSONValue.string))]
        )
    }

    func shellAttach(cols: Int, rows: Int) async throws -> TerminalAttachPayload {
        let result = try await request(
            "shell.attach",
            params: [
                "cols": .int(cols),
                "rows": .int(rows)
            ]
        )
        return try result.decode(TerminalAttachPayload.self)
    }

    func shellRaw(data: Data) async throws {
        guard !data.isEmpty else { return }
        let chunkSize = 4096
        var offset = 0
        while offset < data.count {
            let end = min(offset + chunkSize, data.count)
            let chunk = data.subdata(in: offset..<end)
            _ = try await request(
                "shell.raw",
                params: ["data": .string(chunk.base64EncodedString())]
            )
            offset = end
        }
    }

    func shellResize(cols: Int, rows: Int) async throws {
        guard cols > 0, rows > 0 else { return }
        _ = try await request(
            "shell.resize",
            params: [
                "cols": .int(cols),
                "rows": .int(rows)
            ]
        )
    }

    func shellDetach() async throws {
        guard stateValue == .ready else { return }
        _ = try await request("shell.detach")
    }

    func terminalAttach(runID: String, cols: Int, rows: Int) async throws -> TerminalAttachPayload {
        let result = try await request(
            "terminal.attach",
            params: [
                "run_id": .string(runID),
                "cols": .int(cols),
                "rows": .int(rows)
            ]
        )
        return try result.decode(TerminalAttachPayload.self)
    }

    func terminalRaw(runID: String, data: Data) async throws {
        guard !data.isEmpty else { return }
        let chunkSize = 4096
        var offset = 0
        while offset < data.count {
            let end = min(offset + chunkSize, data.count)
            let chunk = data.subdata(in: offset..<end)
            _ = try await request(
                "terminal.raw",
                params: [
                    "run_id": .string(runID),
                    "data": .string(chunk.base64EncodedString())
                ]
            )
            offset = end
        }
    }

    func terminalResize(runID: String, cols: Int, rows: Int) async throws {
        guard cols > 0, rows > 0 else { return }
        _ = try await request(
            "terminal.resize",
            params: [
                "run_id": .string(runID),
                "cols": .int(cols),
                "rows": .int(rows)
            ]
        )
    }

    func terminalDetach(runID: String) async throws {
        guard stateValue == .ready else { return }
        _ = try await request(
            "terminal.detach",
            params: ["run_id": .string(runID)]
        )
    }

    // MARK: Chat settings

    func chatSettings(chatID: String) async throws -> ChatSettingsPayload {
        let result = try await request(
            "chat.settings",
            params: ["chat_id": .string(chatID)]
        )
        return try result.decode(ChatSettingsPayload.self)
    }

    func chatCommands(chatID: String, refresh: Bool) async throws -> ChatCommandsPayload {
        var params: [String: JSONValue] = ["chat_id": .string(chatID)]
        if refresh {
            params["refresh"] = .bool(true)
        }
        let result = try await request(
            "chat.commands", params: params, timeout: Self.readTimeout
        )
        return try result.decode(ChatCommandsPayload.self)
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

    func setChatEngine(chatID: String, value: String) async throws -> ChatSettingsPayload {
        try await setChatSetting(
            method: "chat.set_engine",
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

    // MARK: Images

    /// Fetches one picture's bytes on demand. The client keeps no image cache;
    /// `AppModel` owns it so views can drop and re-request entries.
    func chatImage(chatID: String, itemID: String, index: Int) async throws -> ChatImagePayload {
        let result = try await request(
            "chat.image",
            params: [
                "chat_id": .string(chatID),
                "item_id": .string(itemID),
                "index": .int(index)
            ]
        )
        return try result.decode(ChatImagePayload.self)
    }

    // MARK: Blobs

    /// One blob.put chunk. The host caps a chunk at the same 512 KiB, which
    /// keeps the base64 request inside one encrypted frame.
    static let blobPutChunkBytes = 512 * 1024
    /// One blob.get page: 256 KiB raw keeps the base64 response inside one
    /// frame, matching the host's own page cap.
    static let blobGetPageBytes = 256 * 1024
    /// The host's durable attachment cap (spec 8.2/8.4).
    static let blobMaxBytes = 32 * 1024 * 1024
    private static let blobCheckBatch = 256

    func blobCheck(ids: [String]) async throws -> [String] {
        guard !ids.isEmpty else { return [] }
        var missing: [String] = []
        var index = 0
        while index < ids.count {
            let end = min(index + Self.blobCheckBatch, ids.count)
            let batch = Array(ids[index..<end])
            let result = try await request(
                "blob.check",
                params: ["ids": .array(batch.map(JSONValue.string))]
            )
            missing.append(contentsOf: try result.decode(BlobCheckResult.self).missing)
            index = end
        }
        return missing
    }

    /// Uploads one attachment. A fresh transfer id is minted per attempt so a
    /// restarted upload never inherits chunks the host kept under the old id.
    func blobPut(id: String, data: Data) async throws {
        guard !data.isEmpty else {
            throw JijmClientError(code: "bad_request", message: "附件为空")
        }
        guard data.count <= Self.blobMaxBytes else {
            throw JijmClientError(code: "bad_request", message: "附件超过 32 MiB")
        }
        var restarted = false
        while true {
            do {
                try await putBlobChunks(
                    id: id,
                    data: data,
                    transferID: Self.newBlobTransferID()
                )
                return
            } catch let error as JijmClientError
                where error.code == "storage_full" || error.code == "bad_request" {
                // The host refused the transfer (a full store or a
                // half-assembled upload); one fresh start clears it. A second
                // refusal is a real failure the caller logs and retries later.
                guard !restarted else { throw error }
                restarted = true
            }
        }
    }

    private func putBlobChunks(
        id: String,
        data: Data,
        transferID: String
    ) async throws {
        let bytes = [UInt8](data)
        let chunkCount = (bytes.count + Self.blobPutChunkBytes - 1)
            / Self.blobPutChunkBytes
        var seq = 0
        while seq < chunkCount {
            let start = seq * Self.blobPutChunkBytes
            let end = min(start + Self.blobPutChunkBytes, bytes.count)
            let reply = try await request(
                "blob.put",
                params: [
                    "id": .string(id),
                    "transfer_id": .string(transferID),
                    "seq": .int(seq),
                    "final": .bool(seq == chunkCount - 1),
                    "data": .string(Data(bytes[start..<end]).base64EncodedString()),
                ]
            )
            let received = try reply.decode(BlobPutResult.self).received
            guard received < chunkCount else {
                throw JijmClientError(
                    code: "malformed", message: "blob.put 应答越界"
                )
            }
            // `received` is the last sequence the host assembled. It can move
            // the upload ahead of what this loop just sent, which is how a
            // resumed transfer skips bytes the host already holds.
            seq = max(seq + 1, received + 1)
        }
    }

    /// Pages one attachment from offset zero and returns only bytes whose
    /// SHA-256 matches the id.
    func blobGet(id: String) async throws -> Data {
        var assembled = Data()
        var offset: Int64 = 0
        while true {
            let result = try await request(
                "blob.get",
                params: [
                    "id": .string(id),
                    "offset": .int(Int(offset)),
                    "max": .int(Self.blobGetPageBytes),
                ]
            )
            let page = try result.decode(BlobGetResult.self)
            if let data = page.data {
                assembled.append(data)
            }
            guard assembled.count <= Self.blobMaxBytes else {
                throw JijmClientError(code: "bad_request", message: "附件超过 32 MiB")
            }
            if page.eof == true { break }
            let next = page.next ?? offset
            guard next > offset else {
                throw JijmClientError(code: "malformed", message: "blob.get 未前进")
            }
            offset = next
        }
        guard BlobStore.id(for: assembled) == id else {
            throw JijmClientError(code: "blob_hash_mismatch", message: "附件校验失败")
        }
        return assembled
    }

    private static func newBlobTransferID() -> String {
        UUID().uuidString
            .replacingOccurrences(of: "-", with: "")
            .lowercased()
    }

    // MARK: Git

    func gitRepositories(projectID: String) async throws -> GitRepositoriesPayload {
        let result = try await request(
            "git.repos", params: ["project_id": .string(projectID)], timeout: Self.readTimeout
        )
        return try result.decode(GitRepositoriesPayload.self)
    }

    func gitWorktrees(projectID: String, repo: String) async throws -> GitWorktreesPayload {
        let result = try await request(
            "git.worktrees",
            params: gitTargetParams(projectID: projectID, repo: repo),
            timeout: Self.readTimeout
        )
        return try result.decode(GitWorktreesPayload.self)
    }

    func gitStatus(projectID: String) async throws -> GitStatusPayload {
        try await readGitStatus(projectID: projectID, repo: nil)
    }

    func gitStatus(projectID: String, repo: String) async throws -> GitStatusPayload {
        try await readGitStatus(projectID: projectID, repo: repo)
    }

    private func readGitStatus(projectID: String, repo: String?) async throws -> GitStatusPayload {
        let result = try await request(
            "git.status",
            params: gitTargetParams(projectID: projectID, repo: repo),
            timeout: Self.readTimeout
        )
        return try result.decode(GitStatusPayload.self)
    }

    func gitDiff(projectID: String, entry: GitEntryPayload) async throws -> GitFileDiffPayload {
        try await readGitDiff(projectID: projectID, repo: nil, entry: entry)
    }

    func gitDiff(projectID: String, repo: String, entry: GitEntryPayload) async throws -> GitFileDiffPayload {
        try await readGitDiff(projectID: projectID, repo: repo, entry: entry)
    }

    private func readGitDiff(projectID: String, repo: String?, entry: GitEntryPayload) async throws -> GitFileDiffPayload {
        var entryValue: [String: JSONValue] = [
            "x": .string(entry.x),
            "y": .string(entry.y),
            "path": .string(entry.path)
        ]
        if let orig = entry.orig, !orig.isEmpty {
            entryValue["orig"] = .string(orig)
        }
        var params = gitTargetParams(projectID: projectID, repo: repo)
        params["entry"] = .object(entryValue)
        let result = try await request(
            "git.diff", params: params, timeout: Self.readTimeout
        )
        return try result.decode(GitFileDiffPayload.self)
    }

    func gitCommit(projectID: String, hash: String) async throws -> GitCommitResultPayload {
        try await readGitCommit(projectID: projectID, repo: nil, hash: hash)
    }

    func gitCommit(projectID: String, repo: String, hash: String) async throws -> GitCommitResultPayload {
        try await readGitCommit(projectID: projectID, repo: repo, hash: hash)
    }

    private func readGitCommit(projectID: String, repo: String?, hash: String) async throws -> GitCommitResultPayload {
        var params = gitTargetParams(projectID: projectID, repo: repo)
        params["hash"] = .string(hash)
        let result = try await request(
            "git.commit", params: params, timeout: Self.readTimeout
        )
        return try result.decode(GitCommitResultPayload.self)
    }

    func gitBranches(projectID: String, repo: String) async throws -> GitBranchesPayload {
        let result = try await request(
            "git.branches",
            params: gitTargetParams(projectID: projectID, repo: repo.isEmpty ? nil : repo),
            timeout: Self.readTimeout
        )
        return try result.decode(GitBranchesPayload.self)
    }

    func gitStashes(projectID: String, repo: String) async throws -> GitStashesPayload {
        let result = try await request(
            "git.stashes",
            params: gitTargetParams(projectID: projectID, repo: repo.isEmpty ? nil : repo),
            timeout: Self.readTimeout
        )
        return try result.decode(GitStashesPayload.self)
    }

    func gitLog(
        projectID: String,
        repo: String,
        text: String,
        author: String,
        limit: Int
    ) async throws -> GitLogSearchPayload {
        var params = gitTargetParams(projectID: projectID, repo: repo.isEmpty ? nil : repo)
        if !text.isEmpty { params["text"] = .string(text) }
        if !author.isEmpty { params["author"] = .string(author) }
        params["limit"] = .int(limit)
        let result = try await request(
            "git.log", params: params, timeout: Self.readTimeout
        )
        return try result.decode(GitLogSearchPayload.self)
    }

    private func gitTargetParams(projectID: String, repo: String?) -> [String: JSONValue] {
        var params: [String: JSONValue] = ["project_id": .string(projectID)]
        if let repo { params["repo"] = .string(repo) }
        return params
    }

    // MARK: Project files

    /// `dir` is project-relative and empty for the project root, matching the
    /// host's files.list contract.
    func filesList(projectID: String, dir: String) async throws -> FilesListPayload {
        var params: [String: JSONValue] = ["project_id": .string(projectID)]
        if !dir.isEmpty {
            params["dir"] = .string(dir)
        }
        let result = try await request(
            "files.list", params: params, timeout: Self.readTimeout
        )
        return try result.decode(FilesListPayload.self)
    }

    func filesRead(projectID: String, path: String) async throws -> FilesReadPayload {
        let result = try await request(
            "files.read",
            params: [
                "project_id": .string(projectID),
                "path": .string(path)
            ],
            timeout: Self.readTimeout
        )
        return try result.decode(FilesReadPayload.self)
    }

    func filesSearch(projectID: String, query: String, limit: Int) async throws -> FilesSearchPayload {
        let result = try await request(
            "files.search",
            params: [
                "project_id": .string(projectID),
                "query": .string(query),
                "limit": .int(limit)
            ],
            timeout: Self.readTimeout
        )
        return try result.decode(FilesSearchPayload.self)
    }

    func chatFile(chatID: String, path: String) async throws -> ChatFilePayload {
        let result = try await request(
            "chat.file",
            params: [
                "chat_id": .string(chatID),
                "path": .string(path)
            ],
            timeout: Self.readTimeout
        )
        return try result.decode(ChatFilePayload.self)
    }

    // MARK: Project bot

    /// One project's deterministic board. The host derives it from live chat
    /// and run state, so a refresh never costs a model call.
    func botBoard(projectID: String) async throws -> BotBoardPayload {
        let result = try await request(
            "bot.board",
            params: ["project_id": .string(projectID)]
        )
        return try result.decode(BotBoardPayload.self)
    }

    /// One project's goals, read from goals.md by the host.
    func botGoals(projectID: String) async throws -> BotGoalsPayload {
        let result = try await request(
            "bot.goals",
            params: ["project_id": .string(projectID)]
        )
        return try result.decode(BotGoalsPayload.self)
    }

    /// One project's curated memory, pending candidates and tombstones.
    func botMemory(projectID: String) async throws -> BotMemoryPayload {
        let result = try await request(
            "bot.memory",
            params: ["project_id": .string(projectID)]
        )
        return try result.decode(BotMemoryPayload.self)
    }

    func chatTerminalList(chatID: String) async throws -> [ChatTerminal] {
        let result = try await request(
            "chat.terminal.list",
            params: ["chat_id": .string(chatID)]
        )
        return try result.decode(ChatTerminalListPayload.self).terminals
    }

    func chatTerminalCreate(chatID: String, projectID: String?) async throws -> ChatTerminal {
        var params: [String: JSONValue] = ["chat_id": .string(chatID)]
        if let projectID, !projectID.isEmpty { params["project_id"] = .string(projectID) }
        let result = try await request("chat.terminal.create", params: params)
        return try result.decode(ChatTerminal.self)
    }

    func chatTerminalClose(chatID: String, address: String) async throws {
        _ = try await request(
            "chat.terminal.close",
            params: [
                "chat_id": .string(chatID),
                "address": .string(address),
            ]
        )
    }

    func chatTerminalCloseAll(chatID: String) async throws {
        _ = try await request(
            "chat.terminal.close_all",
            params: ["chat_id": .string(chatID)]
        )
    }

    /// Renames the project bot's chat. The host trims the name and answers the
    /// effective value, so the app writes what the host stored instead of what
    /// it asked for.
    func renameBot(chatID: String, name: String) async throws -> BotRenamePayload {
        let result = try await request(
            "bot.rename",
            params: [
                "chat_id": .string(chatID),
                "name": .string(name)
            ]
        )
        return try result.decode(BotRenamePayload.self)
    }

    func createBot(projectID: String, name: String = "", instructions: String = "", model: String = "") async throws -> BotCreatePayload {
        let result = try await request(
            "bot.create",
            params: [
                "project_id": .string(projectID),
                "name": .string(name),
                "instructions": .string(instructions),
                "model": .string(model)
            ]
        )
        return try result.decode(BotCreatePayload.self)
    }

    private func makeScreenTransport(
        for path: ConnectionPath,
        pairing: JijmPairing
    ) throws -> (transport: any JijmTransport, timeout: TimeInterval) {
        switch path {
        case .direct(let address, let port):
            return (try makeTransport(address, port, pairing.certFingerprint), 5)
        case .embeddedTailscale(let address, let port):
            #if JIJM_EMBEDDED_TS
            return (EmbeddedTailscaleTransport(host: address, port: port, fingerprint: pairing.certFingerprint), 10)
            #else
            throw JijmClientError(code: "unavailable", message: "当前连接方式不支持投屏")
            #endif
        case .relay:
            guard let target = Self.relayTarget(from: pairing) else {
                throw JijmClientError(code: "unavailable", message: "投屏需要可用 Relay 配置")
            }
            return (try makeRelayTransport(target.relay, target.room), 10)
        }
    }

    func watchScreen(
        windowID: UInt32,
        virtualDisplay: ScreenCastVirtualDisplay? = nil,
        preferredCodec: String? = nil,
        onFrame: @Sendable (ComputerFrameEvent) -> Void
    ) async throws {
        guard let pairing, stateValue.isReady, let activePath = connectionPathValue else {
            throw JijmClientError(code: "unavailable", message: "投屏需要可用连接")
        }
        let connection = connectionID
        let (candidate, connectTimeout) = try makeScreenTransport(for: activePath, pairing: pairing)
        screenInput?.finish()
        screenTransport?.close()
        screenTransport = candidate
        defer {
            candidate.close()
            if screenTransport === candidate {
                screenInput?.finish()
                screenInput = nil
                screenTransport = nil
            }
        }
        try await withTaskCancellationHandler {
            try await candidate.connect(timeout: connectTimeout)
            let reader = JijmByteReader(chunks: candidate.chunks)
            let codec = try await authenticate(
                over: candidate,
                reader: reader,
                pairing: pairing,
                generation: generation,
                screenWindowID: virtualDisplay == nil ? windowID : 0,
                screenVirtualDisplay: virtualDisplay,
                screenCodec: preferredCodec
            )
            guard screenTransport === candidate, connection == connectionID else {
                throw JijmClientError.disconnected
            }
            let (events, input) = AsyncStream<ScreenCastInput>.makeStream(bufferingPolicy: .bufferingOldest(64))
            screenInput = input
            let writer = Task {
                do {
                    for await action in events {
                        let payload = try JSONEncoder().encode(action)
                        guard let frame = codec.seal(direction: .clientToServer, plaintext: payload) else {
                            throw JijmClientError.malformed
                        }
                        try await candidate.sendFrame(frame)
                    }
                } catch {
                    candidate.close()
                }
            }
            defer {
                input.finish()
                writer.cancel()
            }
            while !Task.isCancelled && connection == connectionID {
                let raw = try await reader.readFrame()
                let data = try codec.open(direction: .serverToClient, frame: raw)
                if let frame = try JijmBinaryFrame.parse(data) {
                    onFrame(frame)
                } else if let status = try? JSONDecoder().decode(InboundEnvelope.self, from: data),
                          status.event == "screen_cast.error",
                          let notice = try status.data?.decode(NoticeEventPayload.self) {
                    throw JijmClientError(code: "screen_cast", message: notice.text)
                }
            }
        } onCancel: {
            candidate.close()
        }
    }

    func screenCastWindows() async throws -> [ScreenCastWindow] {
        let result = try await request("screen_cast.windows", timeout: 18)
        return try result.decode([ScreenCastWindow].self)
    }

    func screenCastApps() async throws -> [ScreenCastApp] {
        let result = try await request("screen_cast.apps", timeout: 25)
        return try result.decode([ScreenCastApp].self)
    }

    func sendScreenInput(_ input: ScreenCastInput) async {
        guard let screenInput else { return }
        if case .dropped = screenInput.yield(input) {
            // Closing the session also releases any pressed button on Mac.
            screenTransport?.close()
        }
    }

    func ping() async throws -> Int {
        let result = try await request("ping")
        let serverMS = try result.decode(PingResult.self).serverMS ?? 0
        return Int(serverMS)
    }

    func openPreview(host: String, port: Int) async throws -> PreviewOpenPayload {
        let result = try await request(
            "preview.open",
            params: [
                "host": .string(host),
                "port": .int(port)
            ]
        )
        return try result.decode(PreviewOpenPayload.self)
    }

    func scheduleList(projectID: String) async throws -> ScheduleResponsePayload {
        let result = try await request(
            "schedule.list",
            params: ["project_id": .string(projectID)],
            timeout: Self.readTimeout
        )
        return try result.decode(ScheduleResponsePayload.self)
    }

    func scheduleSave(projectID: String, task: ScheduleTaskPayload) async throws -> ScheduleResponsePayload {
        let result = try await request(
            "schedule.save",
            params: [
                "project_id": .string(projectID),
                "task": try Self.encodeJSONValue(task)
            ],
            timeout: Self.readTimeout
        )
        return try result.decode(ScheduleResponsePayload.self)
    }

    func scheduleDelete(projectID: String, task: ScheduleTaskPayload) async throws -> ScheduleResponsePayload {
        let result = try await request(
            "schedule.delete",
            params: [
                "project_id": .string(projectID),
                "task": try Self.encodeJSONValue(task)
            ],
            timeout: Self.readTimeout
        )
        return try result.decode(ScheduleResponsePayload.self)
    }

    func scheduleRun(projectID: String, task: ScheduleTaskPayload) async throws -> ScheduleResponsePayload {
        let result = try await request(
            "schedule.run",
            params: [
                "project_id": .string(projectID),
                "task": try Self.encodeJSONValue(task)
            ],
            timeout: Self.readTimeout
        )
        return try result.decode(ScheduleResponsePayload.self)
    }

    func scheduleParse(projectID: String, text: String) async throws -> ScheduleResponsePayload {
        let result = try await request(
            "schedule.parse",
            params: [
                "project_id": .string(projectID),
                "text": .string(text)
            ],
            timeout: 45
        )
        return try result.decode(ScheduleResponsePayload.self)
    }

    func schedulePreview(projectID: String, task: ScheduleTaskPayload) async throws -> ScheduleResponsePayload {
        let result = try await request(
            "schedule.preview",
            params: [
                "project_id": .string(projectID),
                "task": try Self.encodeJSONValue(task)
            ],
            timeout: 15
        )
        return try result.decode(ScheduleResponsePayload.self)
    }

    private static func encodeJSONValue<T: Encodable>(_ value: T) throws -> JSONValue {
        let data = try JSONEncoder().encode(value)
        return try JSONDecoder().decode(JSONValue.self, from: data)
    }
}

/// The blob RPCs are a separate capability (spec 8.2/8.4); this nominal
/// conformance is what makes the `any BlobClient` casts in AppModel succeed
/// for the real transport.
extension JijmClient: BlobClient {}
