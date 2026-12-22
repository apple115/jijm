import Foundation
import XCTest
@testable import JijmMobile

/// Fake transport surface. Events are delivered either through `push` (the
/// real AsyncStream path) or by calling `model.handle` directly so assertions
/// are deterministic.
class FakeJijmClient: JijmClientProtocol, @unchecked Sendable {
    let events: AsyncStream<ClientEvent>
    private let continuation: AsyncStream<ClientEvent>.Continuation

    var state: ConnectionState = .unpaired
    /// What `connect()` settles on. Defaults to success; a test can make the
    /// first attempt fail to exercise the pairing result.
    var connectState: ConnectionState = .ready
    var pairing: JijmPairing?
    var openedChats: [String] = []
    var markedReadChats: [String] = []
    /// Every presentation change the app sent, in order: the wire's
    /// `chat.presentation`.
    var presentations: [(chatID: String, title: String?, archived: Bool?)] = []
    /// What the host answers to the next presentation change. A host that
    /// refuses makes the app put the row back.
    var nextPresentationError: JijmClientError?
    var openChatRequests: [(chatID: String, haveVersion: UInt64?, syncEpoch: String?)] = []
    var nextOpenChatError: JijmClientError?
    var ackedChats: [(chatID: String, version: UInt64)] = []
    var closedChats = 0
    var sent: [(chatID: String, text: String, itemID: String?, images: [ChatImageUpload])] = []
    var sentAttachments: [[ChatAttachmentUpload]] = []
    var approvals: [(chatID: String, permissionID: Int, allow: Bool)] = []
    var answeredQuestions: [(chatID: String, permissionID: Int, answers: [String: String])] = []
    var interrupted: [String] = []
    var interruptedChatIDs: [String] = []
    var restartedChatIDs: [String] = []
    var nextRestartError: JijmClientError?
    var btwSent: [(chatID: String, text: String)] = []
    var interruptedBtwChatIDs: [String] = []
    var closedBtwChatIDs: [String] = []
    var sentKeys: [(runID: String, keys: [String])] = []
    var watched: [String] = []
    var unwatched = 0
    var desiredChatID: String?
    var desiredRunID: String?
    var shellStatusPayload = ShellStatusPayload()
    var shellTextPayload = ShellTextPayload()
    var shellStatusRequests = 0
    var shellStarts = 0
    var shellRestarts = 0
    var shellWatches = 0
    var shellUnwatches = 0
    var desiredShellWatch = false
    var shellInputs: [(text: String, enter: Bool)] = []
    var shellKeyCalls: [[String]] = []
    var nextShellError: JijmClientError?
    var shellAttachRequests: [(cols: Int, rows: Int)] = []
    var shellAttachResult: TerminalAttachPayload?
    var nextShellAttachError: JijmClientError?
    var shellRawWrites: [Data] = []
    var shellResizes: [(cols: Int, rows: Int)] = []
    var shellDetaches = 0
    var terminalAttachRequests: [(runID: String, cols: Int, rows: Int)] = []
    var terminalAttachResult: TerminalAttachPayload?
    var nextTerminalAttachError: JijmClientError?
    var terminalRawWrites: [(runID: String, data: Data)] = []
    var terminalResizes: [(runID: String, cols: Int, rows: Int)] = []
    var terminalDetaches: [String] = []
    var chatTerminalLists: [String: [ChatTerminal]] = [:]
    var chatTerminalListRequests: [String] = []
    var chatTerminalCreateRequests: [String] = []
    var chatTerminalCloseRequests: [(chatID: String, address: String)] = []
    var chatTerminalCloseAllRequests: [String] = []
    var newChatID = "new-chat"
    var newChatRequests: [String?] = []
    var newChatIDs: [String?] = []
    var newChatError: JijmClientError?
    var nextError: JijmClientError?
    var chatSettingsPayload = ChatSettingsPayload()
    var settingsRequests: [String] = []
    var chatCommandsPayload = ChatCommandsPayload()
    var chatCommandsRequests: [(chatID: String, refresh: Bool)] = []
    var modelSets: [(chatID: String, value: String)] = []
    var effortSets: [(chatID: String, value: String)] = []
    var permissionSets: [(chatID: String, value: String)] = []
    var gitStatusResult = GitStatusPayload()
    var gitStatusRequests: [String] = []
    var gitDiffResult = GitFileDiffPayload()
    var gitDiffRequests: [(projectID: String, entry: GitEntryPayload)] = []
    var gitCommitResult = GitCommitResultPayload()
    var gitCommitRequests: [(projectID: String, repo: String?, hash: String)] = []
    var nextGitError: JijmClientError?
    var filesListResult = FilesListPayload()
    var filesListRequests: [(projectID: String, dir: String)] = []
    var filesListByDir: [String: Result<FilesListPayload, JijmClientError>] = [:]
    var filesReadResult = FilesReadPayload()
    var filesReadRequests: [(projectID: String, path: String)] = []
    var filesReadByPath: [String: Result<FilesReadPayload, JijmClientError>] = [:]
    var nextFilesError: JijmClientError?
    var filesSearchResult = FilesSearchPayload()
    var filesSearchRequests: [(projectID: String, query: String, limit: Int)] = []
    var nextFilesSearchError: JijmClientError?
    var chatFileResult = ChatFilePayload()
    var chatFileRequests: [(chatID: String, path: String)] = []
    var nextChatFileError: JijmClientError?
    var chatImageResult = ChatImagePayload()
    var chatImageRequests: [(chatID: String, itemID: String, index: Int)] = []
    var nextChatImageError: JijmClientError?
    var botBoardResult = BotBoardPayload()
    var botBoardRequests: [String] = []
    var botGoalsResult = BotGoalsPayload()
    var botGoalsRequests: [String] = []
    var botMemoryResult = BotMemoryPayload()
    var botMemoryRequests: [String] = []
    /// Defaults to echoing the request, like the host's trimmed answer.
    var botRenameResult: BotRenamePayload?
    var botCreation: ((String, String) throws -> BotCreatePayload)?

    func createBot(projectID: String, name: String, instructions: String, model: String) async throws -> BotCreatePayload {
        guard let botCreation else { throw JijmClientError.notConnected }
        return try botCreation(projectID, name)
    }
    var botRenameRequests: [(chatID: String, name: String)] = []
    var nextBotRenameError: JijmClientError?
    var nextBotError: JijmClientError?
    var connectionPath: ConnectionPath?
    var blobCheckResult: [String] = []
    var blobCheckRequests: [[String]] = []
    var blobPutRequests: [(id: String, data: Data)] = []
    var blobPutAttempts: [String] = []
    var blobPutDelay: TimeInterval = 0
    var blobGetResult = Data()
    var blobGetRequests: [String] = []
    var nextBlobError: JijmClientError?
    /// Peak simultaneous `blobPut` calls, so a burst test can prove uploads
    /// are serialized per host instead of racing the host's transfer cap.
    private let blobPutLock = NSLock()
    private(set) var blobPutMaxActive = 0
    private var blobPutActive = 0

    func noteBlobPutStarted() {
        blobPutLock.lock()
        defer { blobPutLock.unlock() }
        blobPutActive += 1
        blobPutMaxActive = max(blobPutMaxActive, blobPutActive)
    }

    func noteBlobPutFinished() {
        blobPutLock.lock()
        defer { blobPutLock.unlock() }
        blobPutActive -= 1
    }

    init() {
        (events, continuation) = AsyncStream.makeStream(of: ClientEvent.self)
    }

    func push(_ event: ClientEvent) {
        continuation.yield(event)
    }

    func currentState() async -> ConnectionState { state }
    func currentPairing() async -> JijmPairing? { pairing }
    func currentConnectionPath() async -> ConnectionPath? { connectionPath }

    func connect() async {
        state = connectState
        continuation.yield(.state(connectState))
    }

    func disconnect() async {
        state = .disconnected
        continuation.yield(.state(.disconnected))
    }

    func pair(with pairing: JijmPairing) async throws {
        self.pairing = pairing
    }

    func unpair() async {
        pairing = nil
        state = .unpaired
    }

    func openChat(_ chatID: String, haveVersion: UInt64?, syncEpoch: String?) async throws {
        openedChats.append(chatID)
        openChatRequests.append((chatID, haveVersion, syncEpoch))
        if let nextOpenChatError {
            self.nextOpenChatError = nil
            throw nextOpenChatError
        }
        desiredChatID = chatID
    }

    func ackChat(_ chatID: String, version: UInt64) async throws {
        ackedChats.append((chatID, version))
    }

    func closeChat() async throws {
        closedChats += 1
        desiredChatID = nil
    }

    func markChatRead(chatID: String) async throws {
        markedReadChats.append(chatID)
    }

    func updateChatPresentation(chatID: String, title: String?, archived: Bool?) async throws {
        if let nextPresentationError { throw nextPresentationError }
        presentations.append((chatID, title, archived))
    }

    func send(
        text: String,
        chatID: String,
        itemID: String?,
        images: [ChatImageUpload]
    ) async throws {
        try await send(
            text: text, chatID: chatID, itemID: itemID,
            images: images, attachments: []
        )
    }

    func send(
        text: String,
        chatID: String,
        itemID: String?,
        images: [ChatImageUpload],
        attachments: [ChatAttachmentUpload]
    ) async throws {
        if let nextError {
            self.nextError = nil
            throw nextError
        }
        sent.append((chatID: chatID, text: text, itemID: itemID, images: images))
        sentAttachments.append(attachments)
    }

    func newChat(projectID: String?, chatID: String?) async throws -> String {
        newChatRequests.append(projectID)
        newChatIDs.append(chatID)
        if let newChatError {
            self.newChatError = nil
            throw newChatError
        }
        return newChatID
    }

    func resolveApproval(chatID: String, permissionID: Int, allow: Bool) async throws {
        if let nextError {
            self.nextError = nil
            throw nextError
        }
        approvals.append((chatID: chatID, permissionID: permissionID, allow: allow))
    }

    func answerQuestion(
        chatID: String,
        permissionID: Int,
        answers: [String: String]
    ) async throws {
        if let nextError {
            self.nextError = nil
            throw nextError
        }
        answeredQuestions.append((chatID: chatID, permissionID: permissionID, answers: answers))
    }

    func interrupt(runID: String) async throws {
        interrupted.append(runID)
    }

    func interruptChat(chatID: String) async throws {
        if let nextError {
            self.nextError = nil
            throw nextError
        }
        interruptedChatIDs.append(chatID)
    }

    func restartChat(chatID: String) async throws {
        if let nextRestartError {
            self.nextRestartError = nil
            throw nextRestartError
        }
        restartedChatIDs.append(chatID)
    }

    func sendChatBtw(chatID: String, text: String) async throws {
        if let nextError {
            self.nextError = nil
            throw nextError
        }
        btwSent.append((chatID: chatID, text: text))
    }

    func interruptChatBtw(chatID: String) async throws {
        if let nextError {
            self.nextError = nil
            throw nextError
        }
        interruptedBtwChatIDs.append(chatID)
    }

    func closeChatBtw(chatID: String) async throws {
        if let nextError {
            self.nextError = nil
            throw nextError
        }
        closedBtwChatIDs.append(chatID)
    }

    func sendKeys(runID: String, keys: [String]) async throws {
        if let nextError {
            self.nextError = nil
            throw nextError
        }
        sentKeys.append((runID: runID, keys: keys))
    }

    func watchTerminal(runID: String) async throws -> String {
        watched.append(runID)
        desiredRunID = runID
        return "tty-\(runID)"
    }

    func unwatchTerminal() async throws {
        unwatched += 1
        desiredRunID = nil
    }

    func shellStatus() async throws -> ShellStatusPayload {
        if let nextShellError {
            self.nextShellError = nil
            throw nextShellError
        }
        shellStatusRequests += 1
        return shellStatusPayload
    }

    func shellStart() async throws -> ShellStatusPayload {
        if let nextShellError {
            self.nextShellError = nil
            throw nextShellError
        }
        shellStarts += 1
        return shellStatusPayload
    }

    func shellRestart() async throws -> ShellStatusPayload {
        if let nextShellError {
            self.nextShellError = nil
            throw nextShellError
        }
        shellRestarts += 1
        return shellStatusPayload
    }

    func shellWatch() async throws -> ShellTextPayload {
        if let nextShellError {
            self.nextShellError = nil
            throw nextShellError
        }
        shellWatches += 1
        desiredShellWatch = true
        return shellTextPayload
    }

    func shellUnwatch() async throws {
        shellUnwatches += 1
        desiredShellWatch = false
    }

    func shellInput(text: String, enter: Bool) async throws {
        if let nextShellError {
            self.nextShellError = nil
            throw nextShellError
        }
        shellInputs.append((text: text, enter: enter))
    }

    func shellKeys(keys: [String]) async throws {
        if let nextShellError {
            self.nextShellError = nil
            throw nextShellError
        }
        shellKeyCalls.append(keys)
    }

    func shellAttach(cols: Int, rows: Int) async throws -> TerminalAttachPayload {
        shellAttachRequests.append((cols: cols, rows: rows))
        if let nextShellAttachError {
            self.nextShellAttachError = nil
            throw nextShellAttachError
        }
        return shellAttachResult ?? TerminalAttachPayload(cols: cols, rows: rows)
    }

    func shellRaw(data: Data) async throws {
        if let nextShellError {
            self.nextShellError = nil
            throw nextShellError
        }
        shellRawWrites.append(data)
    }

    func shellResize(cols: Int, rows: Int) async throws {
        shellResizes.append((cols: cols, rows: rows))
    }

    func shellDetach() async throws {
        shellDetaches += 1
    }

    func terminalAttach(runID: String, cols: Int, rows: Int) async throws -> TerminalAttachPayload {
        terminalAttachRequests.append((runID: runID, cols: cols, rows: rows))
        if let nextTerminalAttachError {
            self.nextTerminalAttachError = nil
            throw nextTerminalAttachError
        }
        return terminalAttachResult ?? TerminalAttachPayload(cols: cols, rows: rows)
    }

    func terminalRaw(runID: String, data: Data) async throws {
        terminalRawWrites.append((runID: runID, data: data))
    }

    func terminalResize(runID: String, cols: Int, rows: Int) async throws {
        terminalResizes.append((runID: runID, cols: cols, rows: rows))
    }

    func terminalDetach(runID: String) async throws {
        terminalDetaches.append(runID)
    }

    func chatTerminalList(chatID: String) async throws -> [ChatTerminal] {
        chatTerminalListRequests.append(chatID)
        return chatTerminalLists[chatID] ?? []
    }

    func chatTerminalCreate(chatID: String, projectID: String?) async throws -> ChatTerminal {
        chatTerminalCreateRequests.append(chatID)
        let next = (chatTerminalLists[chatID]?.count ?? 0) + 1
        let created = ChatTerminal(address: "t\(next)", chatID: chatID, name: "Terminal \(next)")
        chatTerminalLists[chatID, default: []].append(created)
        return created
    }

    func chatTerminalClose(chatID: String, address: String) async throws {
        chatTerminalCloseRequests.append((chatID: chatID, address: address))
        chatTerminalLists[chatID]?.removeAll { $0.address == address }
    }

    func chatTerminalCloseAll(chatID: String) async throws {
        chatTerminalCloseAllRequests.append(chatID)
        chatTerminalLists.removeValue(forKey: chatID)
    }

    func chatSettings(chatID: String) async throws -> ChatSettingsPayload {
        settingsRequests.append(chatID)
        return chatSettingsPayload
    }

    func chatCommands(chatID: String, refresh: Bool) async throws -> ChatCommandsPayload {
        if let nextError {
            self.nextError = nil
            throw nextError
        }
        chatCommandsRequests.append((chatID, refresh))
        return chatCommandsPayload
    }

    func setChatModel(chatID: String, value: String) async throws -> ChatSettingsPayload {
        if let nextError {
            self.nextError = nil
            throw nextError
        }
        modelSets.append((chatID, value))
        return chatSettingsPayload
    }

    func setChatEffort(chatID: String, value: String) async throws -> ChatSettingsPayload {
        if let nextError {
            self.nextError = nil
            throw nextError
        }
        effortSets.append((chatID, value))
        return chatSettingsPayload
    }

    func setChatPermission(chatID: String, value: String) async throws -> ChatSettingsPayload {
        if let nextError {
            self.nextError = nil
            throw nextError
        }
        permissionSets.append((chatID, value))
        return chatSettingsPayload
    }

    func setChatEngine(chatID: String, value: String) async throws -> ChatSettingsPayload {
        if let nextError {
            self.nextError = nil
            throw nextError
        }
        return chatSettingsPayload
    }

    func gitStatus(projectID: String) async throws -> GitStatusPayload {
        if let nextGitError {
            self.nextGitError = nil
            throw nextGitError
        }
        gitStatusRequests.append(projectID)
        return gitStatusResult
    }

    func gitDiff(projectID: String, entry: GitEntryPayload) async throws -> GitFileDiffPayload {
        if let nextGitError {
            self.nextGitError = nil
            throw nextGitError
        }
        gitDiffRequests.append((projectID, entry))
        return gitDiffResult
    }

    func gitCommit(projectID: String, hash: String) async throws -> GitCommitResultPayload {
        if let nextGitError {
            self.nextGitError = nil
            throw nextGitError
        }
        gitCommitRequests.append((projectID, nil, hash))
        return gitCommitResult
    }

    func gitCommit(projectID: String, repo: String, hash: String) async throws -> GitCommitResultPayload {
        if let nextGitError {
            self.nextGitError = nil
            throw nextGitError
        }
        gitCommitRequests.append((projectID, repo, hash))
        return gitCommitResult
    }

    func filesList(projectID: String, dir: String) async throws -> FilesListPayload {
        if let nextFilesError {
            self.nextFilesError = nil
            throw nextFilesError
        }
        filesListRequests.append((projectID, dir))
        if let outcome = filesListByDir[dir] {
            return try outcome.get()
        }
        return filesListResult
    }

    func filesRead(projectID: String, path: String) async throws -> FilesReadPayload {
        if let nextFilesError {
            self.nextFilesError = nil
            throw nextFilesError
        }
        filesReadRequests.append((projectID, path))
        if let outcome = filesReadByPath[path] {
            return try outcome.get()
        }
        return filesReadResult
    }

    func filesSearch(projectID: String, query: String, limit: Int) async throws -> FilesSearchPayload {
        if let nextFilesSearchError {
            self.nextFilesSearchError = nil
            throw nextFilesSearchError
        }
        filesSearchRequests.append((projectID: projectID, query: query, limit: limit))
        return filesSearchResult
    }

    func chatFile(chatID: String, path: String) async throws -> ChatFilePayload {
        chatFileRequests.append((chatID: chatID, path: path))
        if let nextChatFileError {
            self.nextChatFileError = nil
            throw nextChatFileError
        }
        return chatFileResult
    }

    func chatImage(chatID: String, itemID: String, index: Int) async throws -> ChatImagePayload {
        if let nextChatImageError {
            self.nextChatImageError = nil
            throw nextChatImageError
        }
        chatImageRequests.append((chatID: chatID, itemID: itemID, index: index))
        return chatImageResult
    }

    func botBoard(projectID: String) async throws -> BotBoardPayload {
        if let nextBotError {
            self.nextBotError = nil
            throw nextBotError
        }
        botBoardRequests.append(projectID)
        return botBoardResult
    }

    func botGoals(projectID: String) async throws -> BotGoalsPayload {
        if let nextBotError {
            self.nextBotError = nil
            throw nextBotError
        }
        botGoalsRequests.append(projectID)
        return botGoalsResult
    }

    func botMemory(projectID: String) async throws -> BotMemoryPayload {
        if let nextBotError {
            self.nextBotError = nil
            throw nextBotError
        }
        botMemoryRequests.append(projectID)
        return botMemoryResult
    }

    func renameBot(chatID: String, name: String) async throws -> BotRenamePayload {
        botRenameRequests.append((chatID: chatID, name: name))
        if let nextBotRenameError {
            self.nextBotRenameError = nil
            throw nextBotRenameError
        }
        return botRenameResult ?? BotRenamePayload(chatID: chatID, name: name)
    }


    /// Mirrors `JijmClient.resubscribe`: after reconnect the client re-opens
    /// the desired chat and terminal.
    func replayDesiredSubscriptions() async {
        if let desiredChatID {
            openedChats.append(desiredChatID)
        }
        if let desiredRunID {
            watched.append(desiredRunID)
        }
        if desiredShellWatch {
            shellWatches += 1
        }
    }

    func ping() async throws -> Int { 1 }
}

/// Blob transfer is a separate capability, so the fake that every view test
/// injects opts in only where the blob tests need it.
extension FakeJijmClient: BlobClient {
    func blobCheck(ids: [String]) async throws -> [String] {
        blobCheckRequests.append(ids)
        if let nextBlobError {
            self.nextBlobError = nil
            throw nextBlobError
        }
        return blobCheckResult
    }

    func blobPut(id: String, data: Data) async throws {
        noteBlobPutStarted()
        defer { noteBlobPutFinished() }
        // Two hosts can upload the same bytes at once, so the fake records
        // both under its own lock; an unsynchronized append loses one of
        // them and makes the two-host test flaky.
        blobPutLock.lock()
        blobPutAttempts.append(id)
        blobPutLock.unlock()
        if blobPutDelay > 0 {
            try? await Task.sleep(
                nanoseconds: UInt64(blobPutDelay * 1_000_000_000)
            )
        }
        if let nextBlobError {
            self.nextBlobError = nil
            throw nextBlobError
        }
        blobPutLock.lock()
        blobPutRequests.append((id, data))
        blobPutLock.unlock()
    }

    func blobGet(id: String) async throws -> Data {
        blobGetRequests.append(id)
        if let nextBlobError {
            self.nextBlobError = nil
            throw nextBlobError
        }
        return blobGetResult
    }
}

@MainActor
final class AppModelTests: XCTestCase {
    private var calendar: Calendar!
    private var now: Date!
    private var fake: FakeJijmClient!
    private var model: AppModel!
    private var docs: LocalDocs!
    private var docsURL: URL!

    override func setUp() async throws {
        calendar = Calendar(identifier: .gregorian)
        calendar.timeZone = TimeZone(secondsFromGMT: 0)!
        now = calendar.date(from: DateComponents(
            year: 2026, month: 11, day: 7, hour: 14, minute: 0, second: 0
        ))!
        docsURL = FileManager.default.temporaryDirectory
            .appendingPathComponent("jijm-tests-\(UUID().uuidString)", isDirectory: true)
            .appendingPathComponent("docs", isDirectory: true)
        fake = FakeJijmClient()
        docs = try openDocs()
        model = AppModel(
            client: fake,
            now: { [unowned self] in self.now },
            calendar: calendar,
            docs: docs
        )
    }

    override func tearDown() async throws {
        try? FileManager.default.removeItem(at: docsURL.deletingLastPathComponent())
    }

    private func openDocs() throws -> LocalDocs {
        try LocalDocs(directory: docsURL, now: { [unowned self] in self.millis(self.now) })
    }

    /// A second store standing in for the paired host, under the test's own
    /// temporary directory so tearDown removes it.
    private func makeHostDocs() throws -> LocalDocs {
        let url = docsURL.deletingLastPathComponent()
            .appendingPathComponent("host-\(UUID().uuidString)", isDirectory: true)
        try FileManager.default.createDirectory(
            at: url, withIntermediateDirectories: true
        )
        return try LocalDocs(directory: url)
    }

    private func date(hoursAgo: Double) -> Date {
        now.addingTimeInterval(-hoursAgo * 3600)
    }

    private func millis(_ date: Date) -> Int64 {
        Int64((date.timeIntervalSince1970 * 1000).rounded())
    }

    private func timeString(_ date: Date) -> String {
        let formatter = DateFormatter()
        formatter.calendar = calendar
        formatter.timeZone = calendar.timeZone
        formatter.locale = Locale(identifier: "en_US_POSIX")
        formatter.dateFormat = "HH:mm"
        return formatter.string(from: date)
    }

    // MARK: - Chats

    func testChatsEventFillsListAndDerivesDayAndTime() {
        let recent = date(hoursAgo: 0.166) // 13:50
        let older = date(hoursAgo: 26)     // yesterday 12:00

        model.handle(.chats(ChatsEventPayload(version: 3, chats: [
            ChatSummaryPayload(
                id: "chat-a",
                title: "Refine the workspace",
                projectID: "p1",
                projectName: "jijm",
                updatedMS: millis(recent),
                preview: "正在检查布局",
                status: "running",
                needsApproval: true,
                runIDs: ["t7"]
            ),
            ChatSummaryPayload(
                id: "chat-b",
                title: "Docs pass",
                projectID: "p2",
                projectName: "design-system",
                updatedMS: millis(older),
                preview: "已更新文档",
                status: "done",
                needsApproval: false,
                runIDs: []
            )
        ])))

        // Newest first.
        XCTAssertEqual(model.chats.map(\.id), ["chat-a", "chat-b"])

        let first = model.chats[0]
        XCTAssertEqual(first.title, "Refine the workspace")
        XCTAssertEqual(first.project, "jijm")
        XCTAssertEqual(first.projectID, "p1")
        XCTAssertEqual(first.time, timeString(recent))
        XCTAssertEqual(first.day, .today)
        XCTAssertEqual(first.status, .running)
        XCTAssertTrue(first.needsApproval)
        XCTAssertEqual(first.runID, "t7")

        let second = model.chats[1]
        XCTAssertEqual(second.day, .yesterday)
        XCTAssertEqual(second.status, .done)
        XCTAssertEqual(second.project, "design-system")
    }

    /// A turn the Mac started has no exec row on this phone (exec rows exist
    /// only for messages the phone sent), so the stop control must also read
    /// the host-owned turn flag: an older host omits it and falls back to the
    /// chat status.
    /// A host that reclaimed an engine while the chat sat idle says so; one
    /// that predates the field sends no key at all, and the row must read as a
    /// warm engine rather than a sleeping one.
    func testChatsEventCarriesAHibernatedEngine() throws {
        let json = """
        {"version": 1, "chats": [
          {"id": "warm", "title": "Warm", "status": "idle"},
          {"id": "asleep", "title": "Asleep", "status": "idle", "hibernated": true}
        ]}
        """
        let event = try JSONDecoder().decode(ChatsEventPayload.self, from: Data(json.utf8))
        model.handle(.chats(event))

        XCTAssertEqual(model.chats.first { $0.id == "warm" }?.hibernated, false)
        XCTAssertEqual(model.chats.first { $0.id == "asleep" }?.hibernated, true)
    }

    func testChatTurnInterruptibleFollowsHostRunningStatus() {
        func summary(_ status: String, turnRunning: Bool?) -> ChatSummaryPayload {
            ChatSummaryPayload(
                id: "chat-a",
                title: "Loop",
                projectID: "p1",
                projectName: "jijm",
                status: status,
                turnRunning: turnRunning,
                needsApproval: false,
                runIDs: []
            )
        }

        // Older host: no turn_running, status says running.
        model.handle(.chats(ChatsEventPayload(version: 1, chats: [summary("running", turnRunning: nil)])))
        XCTAssertFalse(model.loadedChatTurnRunning("chat-a"))
        XCTAssertTrue(model.chatTurnInterruptible("chat-a"))

        // A worker keeps status running, but the chat turn itself is not.
        model.handle(.chats(ChatsEventPayload(version: 2, chats: [summary("running", turnRunning: false)])))
        XCTAssertFalse(model.chatTurnInterruptible("chat-a"))

        // The host reports its own running turn.
        model.handle(.chats(ChatsEventPayload(version: 3, chats: [summary("idle", turnRunning: true)])))
        XCTAssertTrue(model.chatTurnInterruptible("chat-a"))

        model.handle(.chats(ChatsEventPayload(version: 4, chats: [summary("idle", turnRunning: false)])))
        XCTAssertFalse(model.chatTurnInterruptible("chat-a"))
    }

    func testChatsEventMapsNeedsAnswer() {
        model.handle(.chats(ChatsEventPayload(version: 1, chats: [
            ChatSummaryPayload(
                id: "question",
                title: "Ask",
                status: "blocked",
                needsApproval: true,
                needsAnswer: true
            ),
            ChatSummaryPayload(
                id: "approval",
                title: "Approve",
                status: "blocked",
                needsApproval: true
            )
        ])))

        XCTAssertTrue(model.chats.first { $0.id == "question" }?.needsAnswer ?? false)
        XCTAssertFalse(model.chats.first { $0.id == "approval" }?.needsAnswer ?? true)
    }

    func testFiltersListBotFirstThenOnePerProject() {
        model.handle(.chats(ChatsEventPayload(chats: [
            ChatSummaryPayload(
                id: "bot-ds", title: "Bot", projectID: "design-system",
                projectName: "design-system", updatedMS: millis(now), preview: "",
                status: "idle", role: "bot", botID: "design-system"
            ),
            ChatSummaryPayload(
                id: "work-jijm", title: "Refine", projectID: "jijm",
                projectName: "jijm", updatedMS: millis(now) - 1_000, preview: "",
                status: "idle", role: "work", botID: "jijm"
            ),
            ChatSummaryPayload(
                id: "work-ds", title: "Docs", projectID: "design-system",
                projectName: "design-system", updatedMS: millis(now) - 2_000, preview: "",
                status: "idle", role: "work", botID: "design-system"
            )
        ])))

        XCTAssertEqual(model.filters.map(\.label), ["Bot", "jijm", "design-system"])
        XCTAssertEqual(model.filters.map(\.kind), [.bots, .projects, .projects])
        XCTAssertEqual(
            model.filters.map(\.id),
            ["bots", "project.jijm", "project.design-system"]
        )
        XCTAssertEqual(model.count(for: model.filters[0]), 1)
        XCTAssertEqual(model.count(for: model.filters[1]), 1)
        XCTAssertEqual(model.count(for: model.filters[2]), 1)
        XCTAssertEqual(model.visibleChats(searchText: "", filter: .bots), [])
    }

    func testBotFilterCountsProjectBotsAndListsNoChatRows() throws {
        model.handle(.chats(ChatsEventPayload(chats: [
            ChatSummaryPayload(
                id: "bot-jijm", title: "Bot", projectID: "p1",
                projectName: "jijm", updatedMS: millis(now), preview: "",
                status: "running", role: "bot", botID: "jijm"
            ),
            ChatSummaryPayload(
                id: "bot-ds", title: "Bot", projectID: "p2",
                projectName: "design-system", updatedMS: millis(now), preview: "",
                status: "idle", role: "bot", botID: "design-system"
            ),
            ChatSummaryPayload(
                id: "work", title: "Refine", projectID: "p1",
                projectName: "jijm", updatedMS: millis(now), preview: "",
                status: "idle", role: "work", botID: "jijm"
            )
        ])))

        XCTAssertEqual(model.count(for: .bots), 2)
        let jijm = try XCTUnwrap(model.filters.first { $0.kind == .projects })
        XCTAssertEqual(jijm.label, "jijm")
        XCTAssertEqual(model.count(for: jijm), 1)
        XCTAssertTrue(model.visibleChats(searchText: "", filter: .bots).isEmpty)
    }

    func testVisibleBotsMatchSearchAgainstBotAndProject() {
        model.handle(.chats(ChatsEventPayload(chats: [
            ChatSummaryPayload(
                id: "bot-jijm", title: "项目经理", projectID: "p1",
                projectName: "jijm", updatedMS: millis(now), preview: "",
                status: "running", role: "bot", botID: "jijm"
            ),
            ChatSummaryPayload(
                id: "bot-ds", title: "Bot", projectID: "p2",
                projectName: "design-system", updatedMS: millis(now), preview: "",
                status: "idle", role: "bot", botID: "design-system"
            )
        ])))

        XCTAssertEqual(model.visibleBots(searchText: "").map(\.projectID), ["p2", "p1"])
        XCTAssertEqual(model.visibleBots(searchText: "经理").map(\.projectID), ["p1"])
        XCTAssertEqual(model.visibleBots(searchText: "design").map(\.projectID), ["p2"])
        XCTAssertTrue(model.visibleBots(searchText: "没有").isEmpty)
    }

    func testChatFilterMatchesProjectIDOrName() {
        model.handle(.chats(ChatsEventPayload(chats: [
            ChatSummaryPayload(id: "a", title: "A", projectID: "p1", projectName: "jijm",
                               updatedMS: millis(now), preview: "", status: "idle"),
            ChatSummaryPayload(id: "b", title: "B", projectID: "p2", projectName: "design-system",
                               updatedMS: millis(now), preview: "", status: "idle")
        ])))
        let jijm = ChatFilter(id: "p1", label: "jijm", project: "p1")
        XCTAssertEqual(model.visibleChats(searchText: "", filter: jijm).map(\.id), ["a"])
    }

    /// The project bot's chat is the Bot tab's conversation, never an
    /// ordinary row: the list, its project filter, its counts and search all
    /// leave it out while work and user chats stay.
    func testVisibleChatsExcludesBotRole() {
        model.handle(.chats(ChatsEventPayload(chats: [
            ChatSummaryPayload(
                id: "bot-jijm", title: "项目经理", projectID: "p1",
                projectName: "jijm", updatedMS: millis(now), preview: "bot",
                status: "idle", role: "bot", botID: "jijm"
            ),
            ChatSummaryPayload(
                id: "work-jijm", title: "Refine", projectID: "p1",
                projectName: "jijm", updatedMS: millis(now) - 1_000,
                preview: "work", status: "running", role: "work", botID: "jijm"
            ),
            ChatSummaryPayload(
                id: "plain", title: "Plain", projectID: "p1",
                projectName: "jijm", updatedMS: millis(now) - 2_000,
                preview: "plain", status: "idle"
            )
        ])))
        let jijm = ChatFilter(id: "p1", label: "jijm", project: "p1")

        XCTAssertEqual(
            model.visibleChats(searchText: "", filter: jijm).map(\.id),
            ["work-jijm", "plain"]
        )
        XCTAssertTrue(
            model.visibleChats(searchText: "项目经理", filter: jijm).isEmpty,
            "a search must not surface the bot conversation"
        )
        XCTAssertEqual(model.count(for: jijm), 2)
        XCTAssertEqual(model.botProjects.map(\.botChatID), ["bot-jijm"])
    }

    /// A work chat names the bot that opened it; the tag reads that bot's
    /// name through the bot chat carrying the same bot id.
    func testWorkChatResolvesItsBotSource() {
        model.handle(.chats(ChatsEventPayload(chats: [
            ChatSummaryPayload(
                id: "bot-jijm", title: "项目经理", projectID: "p1",
                projectName: "jijm", updatedMS: millis(now), preview: "",
                status: "idle", role: "bot", botID: "jijm"
            ),
            ChatSummaryPayload(
                id: "work", title: "Refine", projectID: "p1",
                projectName: "jijm", updatedMS: millis(now) - 1_000,
                preview: "正在改测试夹具", status: "running",
                role: "work", botID: "jijm"
            ),
            ChatSummaryPayload(
                id: "plain", title: "Plain", projectID: "p1",
                projectName: "jijm", updatedMS: millis(now) - 2_000,
                preview: "自己开的", status: "idle"
            )
        ])))

        let work = model.chats.first { $0.id == "work" }
        XCTAssertEqual(work?.role, "work")
        XCTAssertEqual(work?.botID, "jijm")
        XCTAssertEqual(model.botSource(for: work!)?.botName, "项目经理")
        XCTAssertEqual(model.botSource(for: work!)?.botChatID, "bot-jijm")

        let plain = model.chats.first { $0.id == "plain" }
        XCTAssertNil(model.botSource(for: plain!))

        let bot = model.chats.first { $0.id == "bot-jijm" }
        XCTAssertNil(model.botSource(for: bot!), "a bot's own chat needs no source tag")
    }

    /// The source mark survives a relaunch: the local document keeps the
    /// work chat's role and bot id before any new host frame arrives.
    func testWorkChatBotSourceSurvivesRelaunch() async throws {
        let docs = try openDocs()
        let first = AppModel(
            client: FakeJijmClient(),
            now: { [unowned self] in self.now },
            calendar: calendar,
            docs: docs
        )
        first.handle(.chats(ChatsEventPayload(chats: [
            ChatSummaryPayload(
                id: "bot-jijm", title: "项目经理", projectID: "p1",
                projectName: "jijm", updatedMS: millis(now), preview: "",
                status: "idle", role: "bot", botID: "jijm"
            ),
            ChatSummaryPayload(
                id: "work", title: "Refine", projectID: "p1",
                projectName: "jijm", updatedMS: millis(now) - 1_000,
                preview: "正在改测试夹具", status: "running",
                role: "work", botID: "jijm"
            )
        ])))
        await first.flushPendingWrites()
        try docs.close()

        let restored = AppModel(
            client: FakeJijmClient(),
            now: { [unowned self] in self.now },
            calendar: calendar,
            docs: try openDocs()
        )
        let work = restored.chats.first { $0.id == "work" }
        XCTAssertEqual(work?.role, "work")
        XCTAssertEqual(work?.botID, "jijm")
        XCTAssertEqual(restored.botSource(for: work!)?.botName, "项目经理")
    }

    /// A chat with no messages still keeps the row's second line instead of
    /// collapsing it to a single line.
    func testChatRowPreviewKeepsItsLineWhenEmpty() {
        model.handle(.chats(ChatsEventPayload(chats: [
            ChatSummaryPayload(
                id: "empty", title: "New", updatedMS: millis(now),
                preview: "", status: "idle"
            ),
            ChatSummaryPayload(
                id: "full", title: "Full", updatedMS: millis(now),
                preview: "hello", status: "idle"
            )
        ])))

        XCTAssertEqual(model.chats.first { $0.id == "empty" }?.rowPreviewText, "还没有消息")
        XCTAssertEqual(model.chats.first { $0.id == "full" }?.rowPreviewText, "hello")
    }

    /// A relaunch restores the cached workspace before any chats event. The
    /// persisted role keeps the bot row out of the list, and the Bot tab can
    /// still resolve its conversation from the same cache.
    func testBotChatStaysOutOfListAfterRelaunchWithoutChatsEvent() {
        model.handle(.chats(ChatsEventPayload(chats: [
            ChatSummaryPayload(
                id: "bot-jijm", title: "项目经理", projectID: "p1",
                projectName: "jijm", updatedMS: millis(now), preview: "bot",
                status: "idle", role: "bot", botID: "jijm"
            ),
            ChatSummaryPayload(
                id: "work-jijm", title: "Refine", projectID: "p1",
                projectName: "jijm", updatedMS: millis(now) - 1_000,
                preview: "work", status: "running", role: "work", botID: "jijm"
            )
        ])))
        let jijm = ChatFilter(id: "p1", label: "jijm", project: "p1")
        XCTAssertEqual(
            model.visibleChats(searchText: "", filter: jijm).map(\.id),
            ["work-jijm"]
        )

        let relaunched = AppModel(
            client: FakeJijmClient(),
            now: { [unowned self] in self.now },
            calendar: calendar,
            docs: docs
        )

        XCTAssertEqual(relaunched.chats.map(\.id).sorted(), ["bot-jijm", "work-jijm"])
        XCTAssertEqual(
            relaunched.visibleChats(searchText: "", filter: jijm).map(\.id),
            ["work-jijm"],
            "role restored from the local document must not flash the bot row"
        )
        XCTAssertEqual(
            relaunched.botProjects.map(\.botChatID), ["bot-jijm"],
            "the Bot tab still opens the same cached conversation"
        )
        XCTAssertTrue(relaunched.isBotChat("bot-jijm"))
        XCTAssertFalse(relaunched.isBotChat("work-jijm"))
    }

    /// An older or restarted host can omit the additive role field. What the
    /// phone already learned stays in force instead of revealing the row.
    func testRoleLessChatsEventKeepsTheBotRowHidden() {
        model.handle(.chats(ChatsEventPayload(chats: [
            ChatSummaryPayload(
                id: "bot-jijm", title: "项目经理", projectID: "p1",
                projectName: "jijm", updatedMS: millis(now), preview: "bot",
                status: "idle", role: "bot", botID: "jijm"
            )
        ])))
        model.handle(.chats(ChatsEventPayload(chats: [
            ChatSummaryPayload(
                id: "bot-jijm", title: "项目经理", projectID: "p1",
                projectName: "jijm", updatedMS: millis(now), preview: "bot",
                status: "idle"
            )
        ])))

        let jijm = ChatFilter(id: "p1", label: "jijm", project: "p1")
        XCTAssertTrue(model.visibleChats(searchText: "", filter: jijm).isEmpty)
        XCTAssertEqual(model.count(for: jijm), 0)
        XCTAssertEqual(model.botProjects.map(\.botChatID), ["bot-jijm"])
    }

    // MARK: - Bot renaming

    private func botPairing(host: String, device: String, name: String) -> JijmPairing {
        JijmPairing(
            deviceID: device,
            deviceName: name,
            certFingerprint: String(repeating: "ab", count: 32),
            psk: Data(repeating: 0x11, count: 32),
            port: 47_800,
            hosts: ["192.168.1.20"],
            workspaceID: docs.workspaceID,
            hostID: host,
            kind: "macos"
        )
    }

    /// Two ready hosts, each with its own fake client, so a rename can prove it
    /// lands on the host that delivered the bot chat and nowhere else.
    private func makeBotRenamePool() async -> (
        pool: HostPool,
        studio: JijmPairing,
        vps: JijmPairing,
        studioClient: FakeHostClient,
        vpsClient: FakeHostClient
    ) {
        let vault = MemoryHostVault()
        let studio = botPairing(host: "1111111111111111", device: "device-1", name: "Studio")
        let vps = botPairing(host: "2222222222222222", device: "device-2", name: "VPS")
        try? vault.save(studio)
        try? vault.save(vps)
        try? vault.markUsed(id: studio.hostKey)
        let studioClient = FakeHostClient()
        let vpsClient = FakeHostClient()
        for (client, pairing) in [(studioClient, studio), (vpsClient, vps)] {
            client.pairing = pairing
            client.connectState = .ready
        }
        let pool = HostPool(
            vault: vault,
            docs: docs,
            makeClient: { pairing in
                pairing.hostKey == studio.hostKey ? studioClient : vpsClient
            }
        )
        await pool.connect()
        return (pool, studio, vps, studioClient, vpsClient)
    }

    /// Renaming a bot goes to the host that delivered its chat: the other
    /// host's client never sees a call, and the new name reaches both the row
    /// and the local document so a relaunch keeps it.
    func testRenameBotRoutesToBotsHostAndPersists() async throws {
        let fleet = await makeBotRenamePool()
        try docs.upsertChat(
            id: "bot-jijm", title: "Bot", projectID: "jijm",
            hostID: fleet.studio.hostKey, role: "bot"
        )
        try docs.upsertChat(
            id: "bot-design", title: "Bot", projectID: "design-system",
            hostID: fleet.vps.hostKey, role: "bot"
        )
        let poolModel = AppModel(pool: fleet.pool, docs: docs)
        poolModel.handle(.chats(ChatsEventPayload(chats: [
            ChatSummaryPayload(
                id: "bot-jijm", title: "Bot", projectID: "jijm",
                projectName: "jijm", role: "bot"
            )
        ])), from: fleet.studio.hostKey)
        poolModel.handle(.chats(ChatsEventPayload(chats: [
            ChatSummaryPayload(
                id: "bot-design", title: "Bot", projectID: "design-system",
                projectName: "design-system", role: "bot"
            )
        ])), from: fleet.vps.hostKey)

        let project = try XCTUnwrap(
            poolModel.botProjects.first { $0.botChatID == "bot-jijm" }
        )
        XCTAssertEqual(project.hostID, fleet.studio.hostKey)
        XCTAssertEqual(project.hostName, "Studio")

        await poolModel.renameBot(project, to: "  项目经理  ")

        XCTAssertEqual(fleet.studioClient.botRenameRequests.count, 1)
        XCTAssertEqual(fleet.studioClient.botRenameRequests.first?.chatID, "bot-jijm")
        XCTAssertEqual(
            fleet.studioClient.botRenameRequests.first?.name, "项目经理",
            "the app model trims the name before the request"
        )
        XCTAssertTrue(
            fleet.vpsClient.botRenameRequests.isEmpty,
            "the other host must never see the rename"
        )

        XCTAssertEqual(poolModel.chat(id: "bot-jijm")?.title, "项目经理")
        XCTAssertEqual(poolModel.chat(id: "bot-design")?.title, "Bot")
        XCTAssertEqual(
            docs.workspaceSnapshot().chats["bot-jijm"]?.title, "项目经理"
        )
        XCTAssertEqual(
            poolModel.botProjects.first { $0.botChatID == "bot-jijm" }?.botName,
            "项目经理"
        )
    }

    /// A rejected name leaves the row and the document as they were and says
    /// why through the notice instead of inventing a local rename.
    func testRenameBotFailureKeepsChatAndDocsAndSetsANotice() async throws {
        let fleet = await makeBotRenamePool()
        try docs.upsertChat(
            id: "bot-jijm", title: "Bot", projectID: "jijm",
            hostID: fleet.studio.hostKey, role: "bot"
        )
        let poolModel = AppModel(pool: fleet.pool, docs: docs)
        poolModel.handle(.chats(ChatsEventPayload(chats: [
            ChatSummaryPayload(
                id: "bot-jijm", title: "Bot", projectID: "jijm",
                projectName: "jijm", role: "bot"
            )
        ])), from: fleet.studio.hostKey)
        let project = try XCTUnwrap(poolModel.botProjects.first)
        fleet.studioClient.nextBotRenameError =
            JijmClientError(code: "bad_request", message: "名字不可用")

        await poolModel.renameBot(project, to: "新名字")

        XCTAssertEqual(poolModel.notice, "名字不可用")
        XCTAssertEqual(poolModel.chat(id: "bot-jijm")?.title, "Bot")
        XCTAssertEqual(docs.workspaceSnapshot().chats["bot-jijm"]?.title, "Bot")
        XCTAssertEqual(fleet.studioClient.botRenameRequests.count, 1)
    }

    /// Empty and over-long names are refused before the host is asked; exactly
    /// 60 characters still travels.
    func testRenameBotRejectsEmptyAndOverlongNamesWithoutACall() async throws {
        let fleet = await makeBotRenamePool()
        try docs.upsertChat(
            id: "bot-jijm", title: "Bot", projectID: "jijm",
            hostID: fleet.studio.hostKey, role: "bot"
        )
        let poolModel = AppModel(pool: fleet.pool, docs: docs)
        poolModel.handle(.chats(ChatsEventPayload(chats: [
            ChatSummaryPayload(
                id: "bot-jijm", title: "Bot", projectID: "jijm",
                projectName: "jijm", role: "bot"
            )
        ])), from: fleet.studio.hostKey)
        let project = try XCTUnwrap(poolModel.botProjects.first)

        await poolModel.renameBot(project, to: " \n\t ")
        XCTAssertEqual(poolModel.notice, "名称不能为空")

        await poolModel.renameBot(project, to: String(repeating: "名", count: 61))
        XCTAssertEqual(poolModel.notice, "名称最多 60 个字符")

        XCTAssertTrue(
            fleet.studioClient.botRenameRequests.isEmpty,
            "a refused name costs no network call"
        )

        await poolModel.renameBot(project, to: String(repeating: "名", count: 60))
        XCTAssertEqual(fleet.studioClient.botRenameRequests.count, 1)
    }

    // MARK: - Runs

    func testRunsEventFillsRunsAndElapsed() {
        model.handle(.projects(ProjectsEventPayload(projects: [
            ProjectSummaryPayload(id: "p1", name: "jijm")
        ])))
        let created = date(hoursAgo: 12.0 / 60.0) // 12 minutes ago

        model.handle(.runs(RunsEventPayload(version: 2, runs: [
            RunSummaryPayload(
                id: "t7",
                terminal: "t7",
                kind: "claude",
                projectID: "p1",
                chatID: "chat-a",
                host: "local",
                name: "ui-refine",
                state: "live",
                status: "working",
                statusMessage: "正在检查小窗口布局",
                createdMS: millis(created)
            ),
            RunSummaryPayload(
                id: "t9",
                projectID: "p1",
                name: "Ship preview.2",
                state: "live",
                status: "blocked",
                statusMessage: "等待审批"
            ),
            RunSummaryPayload(
                id: "t5",
                projectID: "p1",
                name: "Review the git split",
                state: "finished",
                status: "done",
                statusMessage: "完成"
            )
        ])))

        XCTAssertEqual(model.runs.map(\.id), ["t7", "t9", "t5"])
        let live = model.run(id: "t7")!
        XCTAssertEqual(live.status, .running)
        XCTAssertEqual(live.elapsed, "12m")
        XCTAssertEqual(live.project, "jijm")
        XCTAssertEqual(live.machine, "local")
        XCTAssertEqual(live.subtitle, "正在检查小窗口布局")
        XCTAssertEqual(model.run(id: "t9")!.status, .awaitingApproval)
        XCTAssertEqual(model.run(id: "t5")!.status, .completed)
    }

    // MARK: - Thread

    func testChatEventMapsUserAssistantToolRunPermissionAndNotice() {
        model.handle(.chat(ChatEventPayload(chatID: "chat-a", version: 4, items: [
            ChatItemPayload(id: "i1", kind: "user", text: "请检查布局"),
            ChatItemPayload(id: "i2", kind: "assistant", text: "我先看一遍现有布局。"),
            ChatItemPayload(id: "i3", kind: "tool", toolName: "Bash",
                            toolDetail: "$ go test ./...", toolSummary: "运行 go test",
                            toolDone: true, toolOK: true),
            ChatItemPayload(id: "i4", kind: "run", runID: "t7"),
            ChatItemPayload(id: "i5", kind: "permission", text: "git push origin master",
                            permissionID: 7, permissionState: "pending",
                            permissionNote: "推送到 origin/master"),
            ChatItemPayload(id: "i6", kind: "notice", text: "远程连接已恢复")
        ])))

        let messages = model.messages(for: "chat-a")
        XCTAssertEqual(messages.count, 6)

        XCTAssertEqual(messages[0].kind, .user("请检查布局"))
        XCTAssertEqual(messages[1].kind, .orchestrator("我先看一遍现有布局。"))
        XCTAssertEqual(
            messages[2].kind,
            .tool(summary: "运行 go test", detail: "$ go test ./...")
        )
        XCTAssertEqual(messages[2].toolState, .succeeded)
        XCTAssertEqual(messages[3].kind, .runCard(runID: "t7"))
        XCTAssertEqual(
            messages[4].kind,
            .approval(command: "git push origin master", hint: "推送到 origin/master")
        )
        XCTAssertEqual(messages[4].permissionID, 7)
        XCTAssertEqual(messages[4].permissionState, .pending)
        XCTAssertEqual(messages[5].kind, .system("远程连接已恢复"))

        XCTAssertEqual(model.currentChatID, "chat-a")
    }

    func testChatEventCarriesEveryToolStateIncludingNeutral() {
        model.handle(.chat(ChatEventPayload(chatID: "chat-a", version: 4, items: [
            ChatItemPayload(
                id: "t-ok", kind: "tool", toolSummary: "ok",
                toolDone: true, toolOK: true
            ),
            ChatItemPayload(
                id: "t-failed", kind: "tool", toolSummary: "failed",
                toolDone: true, toolOK: false
            ),
            ChatItemPayload(
                id: "t-running", kind: "tool", toolSummary: "running",
                toolDone: false
            ),
            ChatItemPayload(
                id: "t-unknown", kind: "tool", toolSummary: "unknown",
                toolDone: false, toolUnknown: true
            ),
            ChatItemPayload(id: "t-neutral", kind: "tool", toolSummary: "neutral")
        ])))

        XCTAssertEqual(
            model.messages(for: "chat-a").map(\.toolState),
            [.succeeded, .failed, .running, .unknown, nil]
        )
    }

    func testPermissionWithQuestionsMapsToQuestionCard() {
        model.handle(.chat(ChatEventPayload(chatID: "chat-a", version: 5, items: [
            ChatItemPayload(
                id: "q1",
                kind: "permission",
                permissionID: 9,
                permissionState: "answered",
                questions: [
                    ChatQuestionPayload(
                        header: "范围",
                        question: "先改哪一部分？",
                        multiSelect: false,
                        options: [
                            ChatQuestionOptionPayload(label: "布局", description: "先调整卡片"),
                            ChatQuestionOptionPayload(label: "文字")
                        ]
                    ),
                    ChatQuestionPayload(
                        header: "",
                        question: "需要包含哪些步骤？",
                        multiSelect: true,
                        options: [ChatQuestionOptionPayload(label: "测试")]
                    )
                ],
                questionAnswers: [
                    "先改哪一部分？": "布局",
                    "需要包含哪些步骤？": "测试, 文档"
                ]
            )
        ])))

        let message = model.messages(for: "chat-a").first
        XCTAssertEqual(message?.kind, .question)
        XCTAssertEqual(message?.permissionID, 9)
        XCTAssertEqual(message?.permissionState, .answered)
        XCTAssertNil(message?.permissionState?.decision)
        XCTAssertEqual(message?.questions.count, 2)
        XCTAssertEqual(message?.questions.first?.header, "范围")
        XCTAssertEqual(message?.questions.first?.multiSelect, false)
        XCTAssertEqual(message?.questions.first?.options.first?.description, "先调整卡片")
        XCTAssertEqual(message?.questionAnswers["先改哪一部分？"], "布局")
        XCTAssertEqual(message?.questionAnswers["需要包含哪些步骤？"], "测试, 文档")
    }

    func testChatDeltaReplacesAppendsRemovesAndTracksVersion() {
        model.handle(.chat(ChatEventPayload(chatID: "chat-a", version: 4, items: [
            ChatItemPayload(id: "i1", kind: "user", text: "one"),
            ChatItemPayload(id: "i2", kind: "assistant", text: "two")
        ])))

        model.handle(.chatDelta(ChatDeltaPayload(
            chatID: "chat-a",
            baseVersion: 4,
            version: 5,
            upsert: [
                ChatItemPayload(id: "i2", kind: "assistant", text: "two revised"),
                ChatItemPayload(id: "i3", kind: "user", text: "three")
            ],
            remove: ["i1"]
        )))

        let messages = model.messages(for: "chat-a")
        XCTAssertEqual(messages.map(\.id), ["i2", "i3"])
        XCTAssertEqual(messages[0].kind, .orchestrator("two revised"))
        XCTAssertEqual(messages[1].kind, .user("three"))
        XCTAssertEqual(model.chatVersions["chat-a"], 5)
        XCTAssertEqual(model.currentChatID, "chat-a")
    }

    func testChatDeltaResetReplacesThread() {
        model.handle(.chat(ChatEventPayload(chatID: "chat-a", version: 4, items: [
            ChatItemPayload(id: "i1", kind: "user", text: "old"),
            ChatItemPayload(id: "i2", kind: "assistant", text: "old reply")
        ])))

        model.handle(.chatDelta(ChatDeltaPayload(
            chatID: "chat-a",
            baseVersion: 4,
            version: 9,
            upsert: [
                ChatItemPayload(id: "i9", kind: "user", text: "new"),
                ChatItemPayload(id: "i10", kind: "assistant", text: "new reply")
            ],
            remove: ["i1", "i2"],
            reset: true
        )))

        XCTAssertEqual(model.messages(for: "chat-a").map(\.id), ["i9", "i10"])
        XCTAssertEqual(model.messages(for: "chat-a").map(\.kind), [
            .user("new"),
            .orchestrator("new reply")
        ])
        XCTAssertEqual(model.chatVersions["chat-a"], 9)
    }

    func testThreadPresentationCoalescesBurstsAndKeepsTheTail() {
        model.handle(.chat(ChatEventPayload(chatID: "chat-a", version: 1, items: [
            ChatItemPayload(id: "i1", kind: "assistant", text: "first")
        ])))
        // The authoritative copy is immediate; the observed copy waits for
        // the display tick.
        XCTAssertEqual(
            model.messages(for: "chat-a").map(\.kind),
            [.orchestrator("first")]
        )
        XCTAssertNil(model.threads["chat-a"])
        let before = model.threadRevision(for: "chat-a")

        model.handle(.chatDelta(ChatDeltaPayload(
            chatID: "chat-a",
            baseVersion: 1,
            version: 2,
            upsert: [
                ChatItemPayload(id: "i1", kind: "assistant", text: "first, second"),
                ChatItemPayload(id: "i2", kind: "assistant", text: "third")
            ],
            remove: []
        )))

        // The second delta merges into the first before either is published.
        XCTAssertEqual(model.messages(for: "chat-a").map(\.kind), [
            .orchestrator("first, second"),
            .orchestrator("third")
        ])
        model.flushThreadPresentation()
        XCTAssertEqual(model.threads["chat-a"]?.map(\.kind), [
            .orchestrator("first, second"),
            .orchestrator("third")
        ])
        XCTAssertGreaterThan(model.threadRevision(for: "chat-a"), before)
    }

    func testThreadRowsAreMemoizedUntilTheThreadChanges() {
        model.handle(.chat(ChatEventPayload(chatID: "chat-a", version: 1, items: [
            ChatItemPayload(id: "i1", kind: "user", text: "one"),
            ChatItemPayload(id: "i2", kind: "tool", toolSummary: "run",
                            toolDone: true, toolOK: true),
            ChatItemPayload(id: "i3", kind: "tool", toolSummary: "test",
                            toolDone: true, toolOK: true)
        ])))
        model.flushThreadPresentation()

        let first = model.threadRows(for: "chat-a")
        XCTAssertEqual(first.count, 2, "consecutive tools fold into one row")
        XCTAssertEqual(model.threadProjectionBuilds["chat-a"], 1)

        _ = model.threadRows(for: "chat-a")
        XCTAssertEqual(
            model.threadProjectionBuilds["chat-a"], 1,
            "a body pass with unchanged content must not rebuild the rows"
        )

        model.handle(.chatDelta(ChatDeltaPayload(
            chatID: "chat-a",
            baseVersion: 1,
            version: 2,
            upsert: [ChatItemPayload(id: "i4", kind: "assistant", text: "done")],
            remove: []
        )))
        let updated = model.threadRows(for: "chat-a")
        XCTAssertEqual(updated.count, 3)
        XCTAssertEqual(model.threadProjectionBuilds["chat-a"], 2)
    }

    func testChatVersionAndEpochSurviveRelaunchForDeltaOpen() async throws {
        let docs = try openDocs()
        try docs.upsertChat(
            id: "chat-a",
            title: "A",
            createdAt: millis(now),
            updatedAt: millis(now)
        )
        let cacheDirectory = FileManager.default.temporaryDirectory
            .appendingPathComponent("jijm-cache-\(UUID().uuidString)")
        let cacheURL = cacheDirectory.appendingPathComponent("cache.json")
        defer { try? FileManager.default.removeItem(at: cacheDirectory) }
        let cache = LocalCache(url: cacheURL, debounce: 0.01)

        let first = AppModel(
            client: FakeJijmClient(),
            now: { [unowned self] in self.now },
            calendar: calendar,
            docs: docs,
            cache: cache
        )
        first.handle(.hello(HelloEventPayload(syncEpoch: "epoch-a")))
        first.handle(.chat(ChatEventPayload(chatID: "chat-a", version: 4, items: [
            ChatItemPayload(id: "i1", kind: "assistant", text: "hello")
        ])))
        await first.flushPendingWrites()

        // A relaunch against the same desktop process asks for a delta.
        let client = FakeJijmClient()
        let restored = AppModel(
            client: client,
            now: { [unowned self] in self.now },
            calendar: calendar,
            docs: try openDocs(),
            cache: LocalCache(url: cacheURL, debounce: 0.01)
        )
        await restored.openChat("chat-a")

        let request = try XCTUnwrap(client.openChatRequests.first)
        XCTAssertEqual(request.haveVersion, 4)
        XCTAssertEqual(request.syncEpoch, "epoch-a")
    }

    func testChatProjectionAcksTheAppliedVersion() async throws {
        model.handle(.chat(ChatEventPayload(chatID: "chat-a", version: 4, items: [
            ChatItemPayload(id: "i1", kind: "assistant", text: "hello")
        ])))

        await waitForAck(fake, chatID: "chat-a", version: 4)
        XCTAssertEqual(fake.ackedChats.last?.chatID, "chat-a")
        XCTAssertEqual(fake.ackedChats.last?.version, 4)
    }

    func testChatDeltaAcksEachAppliedVersion() async throws {
        model.handle(.chat(ChatEventPayload(chatID: "chat-a", version: 4, items: [
            ChatItemPayload(id: "i1", kind: "assistant", text: "hello")
        ])))
        await waitForAck(fake, chatID: "chat-a", version: 4)

        model.handle(.chatDelta(ChatDeltaPayload(
            chatID: "chat-a",
            baseVersion: 4,
            version: 5,
            upsert: [ChatItemPayload(id: "i2", kind: "assistant", text: "done")],
            remove: []
        )))

        await waitForAck(fake, chatID: "chat-a", version: 5)
        XCTAssertEqual(model.chatVersions["chat-a"], 5)
        XCTAssertEqual(model.messages(for: "chat-a").map(\.id), ["i1", "i2"])
    }

    /// A delta built on a projection this app never applied must not merge:
    /// its removals and upserts would silently corrupt the thread. The app
    /// reports the version it actually holds so the host repairs it.
    func testChatDeltaWithUnknownBaseIsDroppedAndReported() async throws {
        model.handle(.chat(ChatEventPayload(chatID: "chat-a", version: 4, items: [
            ChatItemPayload(id: "i1", kind: "assistant", text: "hello")
        ])))
        await waitForAck(fake, chatID: "chat-a", version: 4)
        let acksBefore = fake.ackedChats.count

        model.handle(.chatDelta(ChatDeltaPayload(
            chatID: "chat-a",
            baseVersion: 3,
            version: 9,
            upsert: [ChatItemPayload(id: "i9", kind: "user", text: "missed state")],
            remove: ["i1"]
        )))

        await waitForAckCount(fake, above: acksBefore)
        XCTAssertEqual(fake.ackedChats.last?.chatID, "chat-a")
        XCTAssertEqual(fake.ackedChats.last?.version, 4, "the repair ack names the applied version")
        XCTAssertEqual(model.messages(for: "chat-a").map(\.id), ["i1"])
        XCTAssertEqual(model.chatVersions["chat-a"], 4)
    }

    private func waitForAck(
        _ client: FakeJijmClient,
        chatID: String,
        version: UInt64,
        timeout: TimeInterval = 2
    ) async {
        let deadline = Date().addingTimeInterval(timeout)
        while Date() < deadline {
            if client.ackedChats.contains(where: { $0.chatID == chatID && $0.version == version }) {
                return
            }
            try? await Task.sleep(nanoseconds: 10_000_000)
        }
        XCTFail("no ack for \(chatID) at version \(version): \(client.ackedChats)")
    }

    private func waitForAckCount(
        _ client: FakeJijmClient,
        above count: Int,
        timeout: TimeInterval = 2
    ) async {
        let deadline = Date().addingTimeInterval(timeout)
        while Date() < deadline {
            if client.ackedChats.count > count {
                return
            }
            try? await Task.sleep(nanoseconds: 10_000_000)
        }
        XCTFail("no new ack after \(count): \(client.ackedChats)")
    }

    // MARK: - Local docs

    func testDocsRestoreChatsProjectsAndThreadBeforeAnyEvent() throws {
        let docs = try openDocs()
        try docs.upsertProject(
            id: "p1", name: "jijm", path: "/jijm",
            hostID: docs.deviceID,
            createdAt: millis(date(hoursAgo: 30))
        )
        try docs.upsertChat(
            id: "chat-a", title: "A", projectID: "p1",
            createdAt: millis(date(hoursAgo: 30)),
            updatedAt: millis(date(hoursAgo: 0.166))
        )
        try docs.appendChatItem("chat-a", kind: "user", author: "host", text: "cached")
        try docs.appendChatItem("chat-a", kind: "assistant", text: "first line\nsecond line")
        try docs.close()

        let restored = AppModel(
            client: FakeJijmClient(),
            now: { [unowned self] in self.now },
            calendar: calendar,
            docs: try openDocs()
        )

        // Restored synchronously in init, before any event or connection.
        XCTAssertEqual(restored.chats.map(\.id), ["chat-a"])
        XCTAssertEqual(restored.chats.first?.title, "A")
        XCTAssertEqual(restored.chats.first?.project, "jijm")
        XCTAssertEqual(restored.chats.first?.projectID, "p1")
        XCTAssertEqual(restored.chats.first?.status, .idle)
        XCTAssertEqual(restored.chats.first?.preview, "first line")
        XCTAssertEqual(restored.chats.first?.time, timeString(date(hoursAgo: 0.166)))
        XCTAssertEqual(restored.chats.first?.day, .today)
        XCTAssertEqual(restored.chats.first?.updatedMS, millis(date(hoursAgo: 0.166)))
        XCTAssertEqual(restored.projects.map(\.id), ["p1"])
        XCTAssertEqual(restored.projects.first?.name, "jijm")
        XCTAssertEqual(restored.projects.first?.path, "/jijm")
        // The project carries no hostID, so it belongs to this phone's own
        // host row; the phone's hostname would be a wrong machine label.
        XCTAssertNil(restored.projects.first?.machine)
        XCTAssertEqual(
            restored.messages(for: "chat-a").map(\.kind),
            [.user("cached"), .orchestrator("first line\nsecond line")]
        )
        XCTAssertEqual(restored.filters.map(\.id), ["bots", "project.p1"])
    }

    func testChatEventWritesThroughAndRestoresFields() async throws {
        model.handle(.projects(ProjectsEventPayload(projects: [
            ProjectSummaryPayload(id: "p1", name: "jijm", machine: "local", path: "/jijm")
        ])))
        model.handle(.chats(ChatsEventPayload(chats: [
            ChatSummaryPayload(
                id: "chat-a", title: "A", projectID: "p1",
                updatedMS: millis(now), status: "idle"
            )
        ])))
        model.handle(.chat(ChatEventPayload(chatID: "chat-a", version: 4, items: [
            ChatItemPayload(
                id: "i1", kind: "tool", toolName: "Bash",
                toolDetail: "$ go test", toolSummary: "运行测试",
                toolDone: true, toolOK: true, toolUnknown: false
            ),
            ChatItemPayload(
                id: "i2", kind: "permission", permissionID: 7,
                permissionState: "allowed", permissionNote: "推送到 origin",
                questions: [
                    ChatQuestionPayload(
                        header: "范围", question: "先改哪？", multiSelect: false,
                        options: [
                            ChatQuestionOptionPayload(label: "布局", description: "先调整卡片")
                        ]
                    )
                ],
                questionAnswers: ["先改哪？": "布局"]
            ),
            ChatItemPayload(
                id: "i3", kind: "user", text: "看图", hasImages: true,
                images: [ChatImageRefPayload(index: 0, name: "shot.png", mediaType: "image/png")]
            )
        ])))

        // Document writes are coalesced off the main actor; wait for the
        // batch before reopening the store.
        await model.flushPendingWrites()
        let restored = AppModel(
            client: FakeJijmClient(),
            now: { [unowned self] in self.now },
            calendar: calendar,
            docs: try openDocs()
        )
        let messages = restored.messages(for: "chat-a")
        XCTAssertEqual(messages.map(\.id), ["i1", "i2", "i3"])
        XCTAssertEqual(messages[0].kind, .tool(summary: "运行测试", detail: "$ go test"))
        XCTAssertEqual(messages[0].toolState, .succeeded)
        XCTAssertEqual(messages[1].kind, .question)
        XCTAssertEqual(messages[1].permissionID, 7)
        XCTAssertEqual(messages[1].permissionState, .allowed)
        XCTAssertEqual(messages[1].questions.first?.header, "范围")
        XCTAssertEqual(messages[1].questions.first?.options.first?.description, "先调整卡片")
        XCTAssertEqual(messages[1].questionAnswers["先改哪？"], "布局")
        XCTAssertEqual(messages[2].kind, .user("看图"))
        XCTAssertEqual(
            messages[2].images,
            [ChatImageRefPayload(index: 0, name: "shot.png", mediaType: "image/png")]
        )
    }

    func testChatListWriteFailureSurfacesNotice() throws {
        let docs = try openDocs()
        try docs.close()
        let offline = AppModel(
            client: FakeJijmClient(),
            now: { [unowned self] in self.now },
            calendar: calendar,
            docs: docs
        )

        offline.handle(.chats(ChatsEventPayload(chats: [
            ChatSummaryPayload(
                id: "chat-a", title: "A", projectID: "p1",
                updatedMS: millis(now), status: "idle"
            )
        ])))

        XCTAssertEqual(offline.chats.map(\.id), ["chat-a"])
        XCTAssertEqual(offline.notice, "本地文档写入失败，离线内容可能丢失")
    }

    func testTruncatedChatSnapshotKeepsRestoredHistory() async throws {
        model.handle(.chats(ChatsEventPayload(chats: [
            ChatSummaryPayload(
                id: "chat-a", title: "A", projectID: "p1",
                updatedMS: millis(now), status: "idle"
            )
        ])))
        model.handle(.chat(ChatEventPayload(chatID: "chat-a", version: 3, items: [
            ChatItemPayload(id: "i1", kind: "user", text: "early"),
            ChatItemPayload(id: "i2", kind: "assistant", text: "reply")
        ])))

        // A relaunch restores the stored thread before any host event.
        await model.flushPendingWrites()
        let restored = AppModel(
            client: FakeJijmClient(),
            now: { [unowned self] in self.now },
            calendar: calendar,
            docs: try openDocs()
        )
        XCTAssertEqual(restored.messages(for: "chat-a").map(\.id), ["i1", "i2"])

        // The host's window no longer carries the older rows. A truncated
        // snapshot is a window, not the whole thread, so it merges.
        restored.handle(.chat(ChatEventPayload(chatID: "chat-a", version: 4, items: [
            ChatItemPayload(id: "i3", kind: "user", text: "new")
        ], truncated: true)))
        XCTAssertEqual(restored.messages(for: "chat-a").map(\.id), ["i1", "i2", "i3"])

        // An untruncated snapshot is the host's full view and still replaces.
        restored.handle(.chat(ChatEventPayload(chatID: "chat-a", version: 5, items: [
            ChatItemPayload(id: "i3", kind: "user", text: "new")
        ])))
        XCTAssertEqual(restored.messages(for: "chat-a").map(\.id), ["i3"])
    }

    func testTruncatedChatSnapshotDropsRetiredStreamRowsAndKeepsRestoredHistory() async throws {
        model.handle(.chats(ChatsEventPayload(chats: [
            ChatSummaryPayload(
                id: "chat-a", title: "A", projectID: "p1",
                updatedMS: millis(now), status: "idle"
            )
        ])))
        model.handle(.chat(ChatEventPayload(chatID: "chat-a", version: 3, items: [
            ChatItemPayload(id: "0000000000000001", kind: "assistant", text: "older"),
            ChatItemPayload(id: "as:m1:0", kind: "assistant", text: "finished stream"),
            ChatItemPayload(id: "as:m2:0", kind: "assistant", text: "still")
        ])))

        await model.flushPendingWrites()
        let restored = AppModel(
            client: FakeJijmClient(),
            now: { [unowned self] in self.now },
            calendar: calendar,
            docs: try openDocs()
        )
        XCTAssertEqual(
            restored.messages(for: "chat-a").map(\.id),
            ["0000000000000001", "as:m1:0", "as:m2:0"]
        )

        // A truncated snapshot cannot delete older document rows, so
        // 0000000000000001 stays; ephemeral stream rows (as:…) live only in
        // the live tail, so retired as:m1:0 drops while live as:m2:0 updates.
        restored.handle(.chat(ChatEventPayload(chatID: "chat-a", version: 4, items: [
            ChatItemPayload(id: "0000000000000002", kind: "assistant", text: "finished stream"),
            ChatItemPayload(id: "as:m2:0", kind: "assistant", text: "still streaming")
        ], truncated: true)))
        XCTAssertEqual(
            restored.messages(for: "chat-a").map(\.id),
            ["0000000000000001", "as:m2:0", "0000000000000002"]
        )
        XCTAssertEqual(
            restored.messages(for: "chat-a").first(where: { $0.id == "as:m2:0" })?.kind,
            .orchestrator("still streaming")
        )

        await restored.flushPendingWrites()
        let reopenedDocs = try openDocs()
        let persisted = try reopenedDocs.loadChatItems("chat-a")
        XCTAssertEqual(persisted.map(\.id), ["0000000000000001", "as:m2:0", "0000000000000002"])
    }

    func testRepairedStreamRowsDropCachedChatVersionOnRelaunch() async throws {
        try docs.upsertChat(
            id: "chat-a",
            title: "A",
            createdAt: millis(now),
            updatedAt: millis(now)
        )
        let cacheDirectory = FileManager.default.temporaryDirectory
            .appendingPathComponent("jijm-cache-\(UUID().uuidString)")
        let cacheURL = cacheDirectory.appendingPathComponent("cache.json")
        defer { try? FileManager.default.removeItem(at: cacheDirectory) }
        let cache = LocalCache(url: cacheURL, debounce: 0.01)

        let first = AppModel(
            client: FakeJijmClient(),
            now: { [unowned self] in self.now },
            calendar: calendar,
            docs: docs,
            cache: cache
        )
        first.handle(.hello(HelloEventPayload(syncEpoch: "epoch-a")))
        first.handle(.chat(ChatEventPayload(chatID: "chat-a", version: 4, items: [
            ChatItemPayload(id: "0000000000000001", kind: "assistant", text: "hello"),
            ChatItemPayload(id: "as:stale:0", kind: "assistant", text: "stale stream")
        ])))
        await first.flushPendingWrites()
        try docs.close()

        let store = try ProjectionStore(directory: docsURL)
        try store.setMeta(ProjectionStore.streamRowRepairKey, "0")
        store.close()

        let client = FakeJijmClient()
        let restored = AppModel(
            client: client,
            now: { [unowned self] in self.now },
            calendar: calendar,
            docs: try openDocs(),
            cache: LocalCache(url: cacheURL, debounce: 0.01)
        )
        XCTAssertEqual(restored.messages(for: "chat-a").map(\.id), ["0000000000000001"])

        await restored.openChat("chat-a")
        let request = try XCTUnwrap(client.openChatRequests.first)
        XCTAssertNil(request.haveVersion)
        XCTAssertEqual(request.syncEpoch, "epoch-a")
    }

    func testDeltaUpsertUpdatesStoredTextAndFields() async throws {
        model.handle(.chats(ChatsEventPayload(chats: [
            ChatSummaryPayload(
                id: "chat-a", title: "A", projectID: "p1",
                updatedMS: millis(now), status: "idle"
            )
        ])))
        model.handle(.chat(ChatEventPayload(chatID: "chat-a", version: 4, items: [
            ChatItemPayload(id: "i1", kind: "user", text: "one"),
            ChatItemPayload(
                id: "i2", kind: "tool", toolName: "Bash",
                toolDetail: "$ go test", toolDone: false
            )
        ])))
        model.handle(.chatDelta(ChatDeltaPayload(
            chatID: "chat-a",
            baseVersion: 4,
            version: 5,
            upsert: [
                ChatItemPayload(id: "i1", kind: "user", text: "one revised"),
                ChatItemPayload(
                    id: "i2", kind: "tool", toolName: "Bash",
                    toolDetail: "$ go test ./...", toolDone: true, toolOK: true
                )
            ],
            remove: []
        )))

        await model.flushPendingWrites()
        let restored = AppModel(
            client: FakeJijmClient(),
            now: { [unowned self] in self.now },
            calendar: calendar,
            docs: try openDocs()
        )
        XCTAssertEqual(restored.messages(for: "chat-a").map(\.kind), [
            .user("one revised"),
            .tool(summary: "Bash", detail: "$ go test ./...")
        ])

        let docs = try openDocs()
        let item = try XCTUnwrap(try docs.loadChatItems("chat-a").last)
        XCTAssertEqual(item.string("tool_detail"), "$ go test ./...")
        XCTAssertEqual(item.bool("tool_done"), true)
        XCTAssertEqual(item.bool("tool_ok"), true)
        try docs.close()
    }

    func testStoredToolStateRestoresEveryStateIncludingNeutral() throws {
        try docs.upsertChat(id: "chat-a", title: "A", createdAt: 1, updatedAt: 1)
        try docs.appendChatItem(
            "chat-a", id: "t-ok", kind: "tool",
            fields: ["tool_done": .bool(true), "tool_ok": .bool(true)]
        )
        try docs.appendChatItem(
            "chat-a", id: "t-failed", kind: "tool",
            fields: ["tool_done": .bool(true), "tool_ok": .bool(false)]
        )
        try docs.appendChatItem(
            "chat-a", id: "t-running", kind: "tool",
            fields: ["tool_done": .bool(false)]
        )
        try docs.appendChatItem(
            "chat-a", id: "t-unknown", kind: "tool",
            fields: ["tool_done": .bool(false), "tool_unknown": .bool(true)]
        )
        try docs.appendChatItem("chat-a", id: "t-neutral", kind: "tool")

        let restored = AppModel(
            client: FakeJijmClient(),
            now: { [unowned self] in self.now },
            calendar: calendar,
            docs: try openDocs()
        )

        XCTAssertEqual(
            restored.messages(for: "chat-a").map(\.toolState),
            [.succeeded, .failed, .running, .unknown, nil]
        )
    }

    // MARK: - Local chat deletion

    /// Deleting while the host is away still writes the grow-only tombstone:
    /// the row, its cached thread and the open selection leave immediately,
    /// and a relaunch cannot bring the chat back.
    func testOfflineDeleteChatWritesTombstoneAndDropsProjection() async throws {
        let chatID = "chat-offline-delete"
        model.handle(.chats(ChatsEventPayload(chats: [
            ChatSummaryPayload(
                id: chatID, title: "Delete me", projectID: "p1",
                updatedMS: millis(now), status: "idle"
            )
        ])))
        XCTAssertFalse(model.connection.isReady)
        try docs.appendChatItem(
            chatID, id: "cached-row", kind: "assistant", text: "cached"
        )
        XCTAssertEqual(model.messages(for: chatID).map(\.id), ["cached-row"])
        await model.openChat(chatID)
        XCTAssertEqual(model.currentChatID, chatID)

        XCTAssertTrue(model.deleteChat(id: chatID))

        XCTAssertNil(model.chat(id: chatID))
        XCTAssertTrue(model.chats.isEmpty)
        XCTAssertNil(model.currentChatID)
        XCTAssertNil(model.threads[chatID])
        XCTAssertTrue(docs.workspaceSnapshot().chats[chatID]?.deleted == true)
        XCTAssertTrue(try docs.loadChatItems(chatID).isEmpty)

        let restored = AppModel(
            client: FakeJijmClient(),
            now: { [unowned self] in self.now },
            calendar: calendar,
            docs: try openDocs()
        )
        XCTAssertNil(restored.chat(id: chatID))
    }

    /// Deletion while connected keeps the same local tombstone and also drops
    /// the cached settings, pictures and selection. A host list or thread
    /// snapshot already in flight must not revive any of them.
    func testOnlineDeleteChatClearsCachesAndIgnoresLateHostSnapshots() async throws {
        let chatID = "chat-online-delete"
        model.handle(.state(.ready))
        model.handle(.chats(ChatsEventPayload(chats: [
            ChatSummaryPayload(
                id: chatID, title: "Delete me", projectID: "p1",
                updatedMS: millis(now), status: "idle"
            )
        ])))
        try docs.appendChatItem(
            chatID, id: "cached-row", kind: "assistant", text: "cached"
        )
        XCTAssertEqual(model.messages(for: chatID).map(\.id), ["cached-row"])
        await model.openChat(chatID)

        fake.chatImageResult = ChatImagePayload(
            mediaType: "image/png", width: 1, height: 1,
            data: Data([0x89, 0x50, 0x4E, 0x47])
        )
        await model.loadChatImage(chatID: chatID, itemID: "cached-row", index: 0)
        let imageKey = AppModel.chatImageKey(
            chatID: chatID, itemID: "cached-row", index: 0
        )
        XCTAssertNotNil(model.chatImages[imageKey])

        XCTAssertTrue(model.deleteChat(id: chatID))

        XCTAssertNil(model.chat(id: chatID))
        XCTAssertNil(model.currentChatID)
        XCTAssertNil(model.threads[chatID])
        XCTAssertNil(model.chatImages[imageKey])
        XCTAssertTrue(docs.workspaceSnapshot().chats[chatID]?.deleted == true)

        // The fixture's chats reply can still name the row before the
        // tombstone reaches the host; the projection must keep it deleted.
        model.handle(.chats(ChatsEventPayload(chats: [
            ChatSummaryPayload(
                id: chatID, title: "Delete me", projectID: "p1",
                updatedMS: millis(now), status: "idle"
            )
        ])))
        XCTAssertNil(model.chat(id: chatID))

        // Likewise, a thread snapshot that started before the delete.
        model.handle(.chat(ChatEventPayload(chatID: chatID, items: [
            ChatItemPayload(id: "late-row", kind: "assistant", text: "late")
        ])))
        XCTAssertNil(model.threads[chatID])
        XCTAssertNil(model.currentChatID)
    }

    func testOfflineSendAppendsLocalItemAndSurvivesRelaunch() async throws {
        model.handle(.chats(ChatsEventPayload(chats: [
            ChatSummaryPayload(
                id: "chat-a", title: "A", projectID: "p1",
                updatedMS: millis(now), status: "idle"
            )
        ])))
        XCTAssertFalse(model.connection.isReady)

        let accepted = await model.send("离线消息", chatID: "chat-a")

        XCTAssertTrue(accepted)
        XCTAssertTrue(fake.sent.isEmpty, "offline sends must not reach the client")
        XCTAssertNil(model.notice)
        let messages = model.messages(for: "chat-a")
        XCTAssertEqual(messages.map(\.kind), [.user("离线消息")])
        XCTAssertEqual(messages.first?.itemStatus, .pendingSync)

        let restored = AppModel(
            client: FakeJijmClient(),
            now: { [unowned self] in self.now },
            calendar: calendar,
            docs: try openDocs()
        )
        let stored = restored.messages(for: "chat-a")
        XCTAssertEqual(stored.map(\.kind), [.user("离线消息")])
        XCTAssertEqual(stored.first?.itemStatus, .pendingSync)
    }

    func testOfflineSendRefreshesTheChatListRow() async throws {
        model.handle(.chats(ChatsEventPayload(chats: [
            ChatSummaryPayload(
                id: "chat-a", title: "A", projectID: "p1",
                updatedMS: millis(date(hoursAgo: 2)), status: "idle"
            ),
            ChatSummaryPayload(
                id: "chat-b", title: "B", projectID: "p1",
                updatedMS: millis(date(hoursAgo: 1)), status: "idle"
            )
        ])))
        XCTAssertEqual(model.chats.map(\.id), ["chat-b", "chat-a"])

        let accepted = await model.send("离线消息", chatID: "chat-a")

        XCTAssertTrue(accepted)
        XCTAssertEqual(model.chats.map(\.id), ["chat-a", "chat-b"])
        let row = model.chat(id: "chat-a")
        XCTAssertEqual(row?.preview, "离线消息")
        XCTAssertEqual(row?.updatedMS, millis(now))
        XCTAssertEqual(row?.time, timeString(now))
        XCTAssertEqual(row?.day, .today)

        let restored = AppModel(
            client: FakeJijmClient(),
            now: { [unowned self] in self.now },
            calendar: calendar,
            docs: try openDocs()
        )
        XCTAssertEqual(restored.chats.map(\.id), ["chat-a", "chat-b"])
        XCTAssertEqual(restored.chat(id: "chat-a")?.preview, "离线消息")
    }

    func testOfflineSendWithImagesQueuesThemLocally() async throws {
        model.handle(.chats(ChatsEventPayload(chats: [
            ChatSummaryPayload(
                id: "chat-a", title: "A", projectID: "p1",
                updatedMS: millis(now), status: "idle"
            )
        ])))
        let upload = ChatImageUpload(
            name: "图片 1.jpg",
            mediaType: "image/jpeg",
            data: Data([0xFF, 0xD8, 0xFF, 0xE0])
        )

        let accepted = await model.send("看图", chatID: "chat-a", images: [upload])

        XCTAssertTrue(accepted)
        XCTAssertTrue(fake.sent.isEmpty)
        XCTAssertNil(model.notice)
        let queued = try XCTUnwrap(model.messages(for: "chat-a").first)
        XCTAssertEqual(queued.itemStatus, .pendingSync)
        XCTAssertEqual(queued.images.count, 1)

        let reopened = try openDocs()
        let stored = try XCTUnwrap(try reopened.loadChatItems("chat-a").first)
        XCTAssertEqual(stored.blobs.count, 1)
        let blobID = try XCTUnwrap(stored.blobs.first?.blobId)
        XCTAssertEqual(try reopened.blobs.get(blobID), upload.data)
        let restored = AppModel(
            client: FakeJijmClient(),
            now: { [unowned self] in self.now },
            calendar: calendar,
            docs: reopened
        )
        XCTAssertEqual(restored.messages(for: "chat-a").first?.images.count, 1)
    }

    func testOfflineSendWithoutLocalRowKeepsTheOldRefusal() async {
        let accepted = await model.send("你好", chatID: "chat-missing")

        XCTAssertFalse(accepted)
        XCTAssertTrue(fake.sent.isEmpty)
        XCTAssertEqual(model.notice, "未连接 Mac，无法发送")
    }

    // MARK: - Offline composer

    private func handleOneChat() {
        model.handle(.chats(ChatsEventPayload(chats: [
            ChatSummaryPayload(
                id: "chat-a", title: "A", projectID: "p1",
                updatedMS: millis(now), status: "idle"
            )
        ])))
    }

    func testCanSendOfflineWithLocalChatAllowsTextAndPictures() {
        handleOneChat()
        XCTAssertFalse(model.connection.isReady)

        XCTAssertTrue(model.canSend(chatID: "chat-a", hasText: true, hasImages: false))
        XCTAssertTrue(
            model.canSend(chatID: "chat-a", hasText: false, hasImages: true),
            "picture bytes queue in the local blob store"
        )
        XCTAssertTrue(model.canSend(chatID: "chat-a", hasText: true, hasImages: true))
        XCTAssertFalse(model.canSend(chatID: "chat-a", hasText: false, hasImages: false))
    }

    func testCanSendOfflineWithoutLocalChatIsRefused() {
        XCTAssertFalse(model.canSend(chatID: "chat-missing", hasText: true, hasImages: false))
    }

    func testCanSendConnectedAllowsTextAndImages() {
        model.handle(.state(.ready))

        XCTAssertTrue(model.canSend(chatID: "chat-missing", hasText: true, hasImages: false))
        XCTAssertTrue(model.canSend(chatID: "chat-missing", hasText: false, hasImages: true))
        XCTAssertFalse(model.canSend(chatID: "chat-missing", hasText: false, hasImages: false))
    }

    func testComposerPlaceholderFollowsConnectionAndLocalRow() {
        XCTAssertEqual(model.composerPlaceholder(chatID: "chat-a"), "未连接")

        handleOneChat()
        XCTAssertEqual(model.composerPlaceholder(chatID: "chat-a"), "离线 · 保存在本地")
        XCTAssertEqual(model.composerPlaceholder(chatID: "chat-missing"), "未连接")

        model.handle(.state(.ready))
        XCTAssertEqual(model.composerPlaceholder(chatID: "chat-missing"), "回复编排器…")
    }

    func testOfflineBannerTextKeepsTheLocalPromiseAcrossRetries() {
        model.handle(.state(.disconnected))
        XCTAssertEqual(model.offlineBannerText, "未连接 Mac")

        model.handle(.state(.reconnecting(attempt: 4)))
        XCTAssertEqual(model.offlineBannerText, "未连接 · 正在重试（第 4 次）")

        model.handle(.state(.unpaired))
        XCTAssertEqual(model.offlineBannerText, "未连接 · 显示上次同步的内容")

        handleOneChat()
        model.handle(.state(.disconnected))
        XCTAssertEqual(model.offlineBannerText, "离线 · 本地可用")

        model.handle(.state(.reconnecting(attempt: 4)))
        XCTAssertEqual(model.offlineBannerText, "离线 · 本地可用 · 正在重试")
    }

    // MARK: - Queued writes across snapshots

    func testFullChatSnapshotKeepsQueuedOfflineMessage() async throws {
        handleOneChat()
        let accepted = await model.send("离线消息", chatID: "chat-a")
        XCTAssertTrue(accepted)
        let localID = try XCTUnwrap(model.messages(for: "chat-a").first?.id)

        model.handle(.chat(ChatEventPayload(chatID: "chat-a", version: 7, items: [
            ChatItemPayload(id: "h1", kind: "user", text: "host message"),
            ChatItemPayload(id: "h2", kind: "assistant", text: "host reply")
        ])))

        let messages = model.messages(for: "chat-a")
        XCTAssertEqual(messages.map(\.id), ["h1", "h2", localID])
        XCTAssertEqual(messages.last?.kind, .user("离线消息"))
        XCTAssertEqual(messages.last?.itemStatus, .pendingSync)
    }

    func testFullChatSnapshotKeepsQueuedMessagesInHLCorder() async {
        handleOneChat()
        _ = await model.send("离线一", chatID: "chat-a")
        _ = await model.send("离线二", chatID: "chat-a")

        model.handle(.chat(ChatEventPayload(chatID: "chat-a", version: 7, items: [
            ChatItemPayload(id: "h1", kind: "assistant", text: "host reply")
        ])))

        XCTAssertEqual(model.messages(for: "chat-a").map(\.kind), [
            .orchestrator("host reply"),
            .user("离线一"),
            .user("离线二")
        ])
    }

    func testResetDeltaKeepsQueuedOfflineMessage() async {
        handleOneChat()
        _ = await model.send("离线消息", chatID: "chat-a")
        model.handle(.chat(ChatEventPayload(chatID: "chat-a", version: 4, items: [
            ChatItemPayload(id: "i1", kind: "user", text: "old")
        ])))

        model.handle(.chatDelta(ChatDeltaPayload(
            chatID: "chat-a",
            baseVersion: 4,
            version: 9,
            upsert: [
                ChatItemPayload(id: "i9", kind: "assistant", text: "new")
            ],
            remove: ["i1"],
            reset: true
        )))

        let messages = model.messages(for: "chat-a")
        XCTAssertEqual(messages.map(\.kind), [.orchestrator("new"), .user("离线消息")])
        XCTAssertEqual(messages.last?.itemStatus, .pendingSync)
    }

    func testFullChatSnapshotWithoutLocalWritesProjectsPayloadOnly() {
        model.handle(.chat(ChatEventPayload(chatID: "chat-a", version: 1, items: [
            ChatItemPayload(id: "i1", kind: "user", text: "one"),
            ChatItemPayload(id: "i2", kind: "assistant", text: "two")
        ])))

        model.handle(.chat(ChatEventPayload(chatID: "chat-a", version: 2, items: [
            ChatItemPayload(id: "i3", kind: "user", text: "three")
        ])))

        XCTAssertEqual(model.messages(for: "chat-a").map(\.id), ["i3"])
    }

    func testRestoreReportsUnknownMachineForPhoneHostedProject() throws {
        let docs = try openDocs()
        try docs.upsertProject(id: "p-phone", name: "Phone", hostID: docs.deviceID)
        try docs.upsertProject(id: "p-mac", name: "Mac", hostID: "hhhhhhhhhhhhhhhh")
        try docs.close()

        let restored = AppModel(
            client: FakeJijmClient(),
            now: { [unowned self] in self.now },
            calendar: calendar,
            docs: try openDocs()
        )

        XCTAssertNil(
            restored.projects.first { $0.id == "p-phone" }?.machine,
            "a project owned by this phone must not be labelled with its hostname"
        )
        XCTAssertEqual(
            restored.projects.first { $0.id == "p-mac" }?.machine,
            "hhhhhhhhhhhhhhhh"
        )
    }

    func testOpenChatAfterRestoreRequestsFullThread() async throws {
        let docs = try openDocs()
        try docs.upsertChat(
            id: "chat-a", title: "A",
            createdAt: millis(now), updatedAt: millis(now)
        )
        try docs.appendChatItem("chat-a", kind: "user", author: "host", text: "cached")
        try docs.close()

        let client = FakeJijmClient()
        let restored = AppModel(
            client: client,
            now: { [unowned self] in self.now },
            calendar: calendar,
            docs: try openDocs()
        )

        await restored.openChat("chat-a")

        XCTAssertEqual(client.openChatRequests.count, 1)
        let request = try XCTUnwrap(client.openChatRequests.first)
        XCTAssertEqual(request.chatID, "chat-a")
        XCTAssertNil(request.haveVersion)
        XCTAssertNil(request.syncEpoch)
    }

    func testExecStatesProjectToItemStatus() throws {
        let docs = try openDocs()
        try docs.upsertChat(
            id: "chat-a", title: "A",
            createdAt: millis(now), updatedAt: millis(now)
        )
        let host = "hhhhhhhhhhhhhhhh"
        let states: [(String, ItemSyncStatus?)] = [
            ("queued", .queued),
            ("waiting_attachment", .waitingAttachment),
            ("waiting_blob", .waitingAttachment),
            ("running", .running),
            ("done", .done),
            ("error", .failed),
            ("failed", .failed),
            ("interrupted", .interrupted),
            ("unknown", nil),
        ]
        for (index, entry) in states.enumerated() {
            let id = try docs.appendChatItem(
                "chat-a", id: String(format: "i%04d", index),
                kind: "user", author: host, text: entry.0
            )
            try docs.setChatItemExec(
                "chat-a", itemID: id, state: entry.0, hostID: host, attempt: 1
            )
        }
        try docs.appendChatItem(
            "chat-a", id: "ilocal", kind: "user",
            author: docs.deviceID, text: "local"
        )
        try docs.close()

        let restored = AppModel(
            client: FakeJijmClient(),
            now: { [unowned self] in self.now },
            calendar: calendar,
            docs: try openDocs()
        )
        XCTAssertEqual(
            restored.messages(for: "chat-a").map(\.itemStatus),
            states.map(\.1) + [.pendingSync]
        )
    }

    func testUnavailableLocalDocsStillAppliesLiveEvents() async throws {
        let parent = docsURL.deletingLastPathComponent()
        try FileManager.default.createDirectory(at: parent, withIntermediateDirectories: true)
        let notADirectory = parent.appendingPathComponent("not-a-directory")
        try Data("x".utf8).write(to: notADirectory)

        let client = FakeJijmClient()
        let offline = AppModel(
            client: client,
            now: { [unowned self] in self.now },
            calendar: calendar,
            docsDirectory: notADirectory
        )

        XCTAssertTrue(offline.localDocsUnavailable)
        XCTAssertEqual(offline.notice, "本地文档不可用，离线内容不会保存")

        offline.handle(.chat(ChatEventPayload(chatID: "chat-a", items: [
            ChatItemPayload(id: "i1", kind: "user", text: "live")
        ])))
        XCTAssertEqual(offline.messages(for: "chat-a").map(\.kind), [.user("live")])

        let accepted = await offline.send("离线", chatID: "chat-a")
        XCTAssertFalse(accepted, "without local docs there is nowhere to queue")
        XCTAssertEqual(offline.notice, "未连接 Mac，无法发送")
        XCTAssertTrue(client.sent.isEmpty)
    }

    func testOfflineSendQueuesImagesAndFlushesTheirBytes() async throws {
        let docs = try openDocs()
        try docs.upsertChat(
            id: "chat-a", title: "A",
            createdAt: millis(now), updatedAt: millis(now)
        )
        let client = FakeJijmClient()
        let model = AppModel(
            client: client,
            now: { [unowned self] in self.now },
            calendar: calendar,
            docs: docs
        )
        let data = Data("jpeg bytes".utf8)
        let accepted = await model.send("看这张图", chatID: "chat-a", images: [
            ChatImageUpload(name: "a.jpg", mediaType: "image/jpeg", data: data)
        ])
        XCTAssertTrue(accepted)
        let queued = try XCTUnwrap(model.messages(for: "chat-a").first)
        XCTAssertEqual(queued.itemStatus, .pendingSync)
        XCTAssertEqual(queued.images.count, 1, "the queued row shows its picture")

        model.handle(.state(.ready))
        await model.awaitPendingFlush()

        XCTAssertEqual(client.sent.count, 1)
        XCTAssertNil(client.sent.first?.itemID, "the host assigns the row id")
        XCTAssertEqual(client.sent.first?.text, "看这张图")
        XCTAssertEqual(client.sent.first?.images.first?.data, data)
        XCTAssertEqual(client.sent.first?.images.first?.name, "a.jpg")
    }

    func testQueuedImageWithoutBytesIsNotSent() async throws {
        let docs = try openDocs()
        try docs.upsertChat(
            id: "chat-a", title: "A",
            createdAt: millis(now), updatedAt: millis(now)
        )
        let client = FakeJijmClient()
        let model = AppModel(
            client: client,
            now: { [unowned self] in self.now },
            calendar: calendar,
            docs: docs
        )
        _ = await model.send("pic", chatID: "chat-a", images: [
            ChatImageUpload(name: "a.jpg", mediaType: "image/jpeg", data: Data("gone".utf8))
        ])
        let stored = try XCTUnwrap(try docs.loadChatItems("chat-a").first)
        let blobID = try XCTUnwrap(stored.blobs.first?.blobId)
        try FileManager.default.removeItem(
            at: docs.blobs.directory.appendingPathComponent(blobID)
        )

        model.handle(.state(.ready))
        await model.awaitPendingFlush()

        XCTAssertTrue(
            client.sent.isEmpty,
            "a picture that is gone must not become a silent text-only send"
        )
        XCTAssertEqual(model.messages(for: "chat-a").first?.itemStatus, .pendingSync)
    }

    func testFetchedImageStaysVisibleAfterRelaunchOffline() async throws {
        let online = FakeJijmClient()
        online.state = .ready
        online.chatImageResult = ChatImagePayload(
            mediaType: "image/jpeg", width: 1, height: 1, data: Data("jpeg".utf8)
        )
        let first = AppModel(
            client: online,
            now: { [unowned self] in self.now },
            calendar: calendar,
            docs: try openDocs()
        )
        first.handle(.state(.ready))
        let key = AppModel.chatImageKey(chatID: "chat-a", itemID: "i1", index: 0)
        await first.loadChatImage(chatID: "chat-a", itemID: "i1", index: 0)
        XCTAssertEqual(first.chatImages[key], Data("jpeg".utf8))

        let offline = FakeJijmClient()
        offline.state = .ready
        offline.nextChatImageError = .timeout
        let second = AppModel(
            client: offline,
            now: { [unowned self] in self.now },
            calendar: calendar,
            docs: try openDocs()
        )
        second.handle(.state(.ready))
        await second.loadChatImage(chatID: "chat-a", itemID: "i1", index: 0)
        XCTAssertEqual(
            second.chatImages[key], Data("jpeg".utf8),
            "a picture fetched before is still visible after a relaunch"
        )
    }

    func testChatEventStoresHostExecState() async throws {
        let docs = try openDocs()
        let model = AppModel(
            client: FakeJijmClient(),
            now: { [unowned self] in self.now },
            calendar: calendar,
            docs: docs
        )

        model.handle(.chat(ChatEventPayload(chatID: "chat-a", version: 1, items: [
            ChatItemPayload(
                id: "i1", kind: "user", text: "hi",
                execState: "running", execAttempt: 1
            )
        ])))
        await model.flushPendingWrites()
        var stored = try XCTUnwrap(try docs.loadChatItems("chat-a").first)
        XCTAssertEqual(stored.exec?.state, "running")
        XCTAssertEqual(stored.exec?.attempt, 1)
        XCTAssertEqual(model.messages(for: "chat-a").first?.itemStatus, .running)

        model.handle(.chatDelta(ChatDeltaPayload(
            chatID: "chat-a", baseVersion: 1, version: 2, upsert: [
                ChatItemPayload(
                    id: "i1", kind: "user", text: "hi",
                    execState: "done", execAttempt: 1
                )
            ]
        )))
        await model.flushPendingWrites()
        stored = try XCTUnwrap(try docs.loadChatItems("chat-a").first)
        XCTAssertEqual(stored.exec?.state, "done")
        XCTAssertEqual(model.messages(for: "chat-a").first?.itemStatus, .done)
    }

    func testQueuedLocalItemIsSentWithItsDocumentIDOnReconnect() async throws {
        let docs = try openDocs()
        try docs.upsertChat(
            id: "chat-a", title: "A",
            createdAt: millis(now), updatedAt: millis(now)
        )
        let itemID = try docs.appendChatItem(
            "chat-a", kind: "user", author: docs.deviceID, text: "offline ping"
        )
        let client = FakeJijmClient()
        let model = AppModel(
            client: client,
            now: { [unowned self] in self.now },
            calendar: calendar,
            docs: docs
        )

        model.handle(.state(.ready))
        await model.awaitPendingFlush()

        XCTAssertEqual(client.sent.count, 1)
        XCTAssertEqual(client.sent.first?.text, "offline ping")
        XCTAssertNil(client.sent.first?.itemID, "the host assigns the row id")
        XCTAssertEqual(model.messages(for: "chat-a").first?.itemStatus, .pendingSync)
    }

    func testQueuedFlushSkipsExecutedItemsAndKeepsThemAfterFailure() async throws {
        let docs = try openDocs()
        try docs.upsertChat(
            id: "chat-a", title: "A",
            createdAt: millis(now), updatedAt: millis(now)
        )
        let doneID = try docs.appendChatItem(
            "chat-a", kind: "user", author: docs.deviceID, text: "already done"
        )
        try docs.setChatItemExec(
            "chat-a", itemID: doneID, state: "done", hostID: "hhhhhhhhhhhhhhhh", attempt: 1
        )
        let queuedID = try docs.appendChatItem(
            "chat-a", kind: "user", author: docs.deviceID, text: "still queued"
        )
        let client = FakeJijmClient()
        client.nextError = .timeout
        let model = AppModel(
            client: client,
            now: { [unowned self] in self.now },
            calendar: calendar,
            docs: docs
        )

        model.handle(.state(.ready))
        await model.awaitPendingFlush()
        XCTAssertTrue(client.sent.isEmpty, "a failed send must not be reported as delivered")

        client.nextError = nil
        model.handle(.state(.ready))
        await model.awaitPendingFlush()

        XCTAssertEqual(client.sent.count, 1)
        XCTAssertEqual(client.sent.first?.text, "still queued")
        XCTAssertNil(client.sent.first?.itemID)
    }

    /// A streamed delta or reset with no local write waiting must not start a
    /// flush: that pass used to enumerate every chat on the main actor.
    func testChatEventsWithoutQueuedRowsDoNotStartAFlushPass() async {
        model.handle(.state(.ready))
        await model.awaitPendingFlush()
        let passes = model.queuedFlushPasses
        let scanned = model.lastFlushScannedChatIDs

        model.handle(.chatDelta(ChatDeltaPayload(
            chatID: "chat-a",
            baseVersion: 1,
            version: 2,
            upsert: [ChatItemPayload(id: "i1", kind: "assistant", text: "one")],
            remove: []
        )))
        model.handle(.chatDelta(ChatDeltaPayload(
            chatID: "chat-a",
            baseVersion: 2,
            version: 3,
            upsert: [ChatItemPayload(id: "i2", kind: "assistant", text: "two")],
            remove: ["i1"],
            reset: true
        )))
        // Let any task the event path started reach the counter.
        try? await Task.sleep(nanoseconds: 50_000_000)

        XCTAssertEqual(model.queuedFlushPasses, passes)
        XCTAssertEqual(model.lastFlushScannedChatIDs, scanned)
    }

    /// An event that leaves a local row pending flushes that chat only; it
    /// must not walk every other chat's transcript.
    func testChatEventFlushesOnlyItsOwnPendingChat() async throws {
        model.handle(.state(.ready))
        await model.awaitPendingFlush()

        try docs.upsertChat(
            id: "chat-a", title: "A",
            createdAt: millis(now), updatedAt: millis(now)
        )
        try docs.upsertChat(
            id: "chat-b", title: "B",
            createdAt: millis(now), updatedAt: millis(now)
        )
        let queuedA = try docs.appendChatItem(
            "chat-a", kind: "user", author: docs.deviceID, text: "queued a"
        )
        let queuedB = try docs.appendChatItem(
            "chat-b", kind: "user", author: docs.deviceID, text: "queued b"
        )

        model.handle(.chatDelta(ChatDeltaPayload(
            chatID: "chat-a",
            baseVersion: 0,
            version: 1,
            upsert: [ChatItemPayload(id: "h1", kind: "assistant", text: "host reply")],
            remove: [],
            reset: true
        )))
        await model.awaitPendingFlush()

        XCTAssertEqual(model.messages(for: "chat-a").last?.itemStatus, .pendingSync)
        XCTAssertEqual(model.lastFlushScannedChatIDs, ["chat-a"])
        XCTAssertEqual(fake.sent.map(\.text), ["queued a"])
        XCTAssertFalse(fake.sent.contains { $0.text == "queued b" })
        XCTAssertNil(try docs.loadChatItems("chat-b").first?.exec)
    }

    /// The host answers `not_ready` until the document sync lands the queued
    /// row. That is a retryable refusal: the row must stay queued and a
    /// bounded backoff must try again without another chat event.
    func testQueuedFlushRetriesRetryableNotReadyWithoutLosingTheRow() async throws {
        let docs = try openDocs()
        try docs.upsertChat(
            id: "chat-a", title: "A",
            createdAt: millis(now), updatedAt: millis(now)
        )
        let itemID = try docs.appendChatItem(
            "chat-a", kind: "user", author: docs.deviceID,
            text: "没看懂这个 讲解一下"
        )
        let client = FakeJijmClient()
        client.nextError = JijmClientError(
            code: "not_ready", message: "host document lacks the item"
        )
        let model = AppModel(
            client: client,
            now: { [unowned self] in self.now },
            calendar: calendar,
            docs: docs
        )
        model.flushRetryBaseDelay = 0.05

        model.handle(.state(.ready))
        await model.awaitPendingFlush()

        XCTAssertTrue(client.sent.isEmpty)
        XCTAssertEqual(
            model.messages(for: "chat-a").first?.itemStatus, .pendingSync,
            "a retryable failure must not delete or clear the queued row"
        )

        await waitUntil("the backoff retry delivers the queued item") {
            client.sent.count == 1
        }
        XCTAssertNil(client.sent.first?.itemID)
        XCTAssertEqual(client.sent.first?.text, "没看懂这个 讲解一下")
        XCTAssertEqual(try docs.loadChatItems("chat-a").first { $0.id == itemID }?.exec, nil)
    }

    func testQueuedFlushRepeatedFailuresStayOnTheMessage() async throws {
        try docs.upsertChat(
            id: "chat-a", title: "A",
            createdAt: millis(now), updatedAt: millis(now)
        )
        let itemID = try docs.appendChatItem(
            "chat-a", kind: "user", author: docs.deviceID, text: "queued"
        )
        model.flushRetryBaseDelay = 60
        fake.nextError = .timeout
        model.handle(.state(.ready))
        await model.awaitPendingFlush()
        for _ in 0..<2 {
            fake.nextError = .timeout
            await model.flushQueuedMessages()
        }
        XCTAssertNil(model.notice)
        XCTAssertEqual(model.messages(for: "chat-a").first?.itemStatus, .pendingSync)

        for _ in 0..<2 {
            fake.nextError = JijmClientError(code: "unknown_chat")
            await model.flushQueuedMessages()
            XCTAssertNil(model.notice)
            XCTAssertEqual(
                model.userRowStatusText(.pendingSync, chatID: "chat-a", itemID: itemID),
                "未送达 · 找不到这个对话"
            )
            XCTAssertEqual(model.userRowStatusText(.pendingSync, chatID: "chat-a", itemID: "other"), "未同步")
        }

        fake.nextError = nil
        model.retryMessage(chatID: "chat-a", itemID: itemID)
        await model.flushQueuedMessages()
        XCTAssertEqual(fake.sent.map(\.text), ["queued"])
        XCTAssertEqual(model.userRowStatusText(.pendingSync, chatID: "chat-a", itemID: itemID), "未同步")
    }

    /// A chat event is the signal the host now holds the row; it must trigger
    /// an immediate flush instead of waiting for the backoff timer.
    func testChatEventFlushesQueuedRowsImmediately() async throws {
        let docs = try openDocs()
        try docs.upsertChat(
            id: "chat-a", title: "A",
            createdAt: millis(now), updatedAt: millis(now)
        )
        _ = try docs.appendChatItem(
            "chat-a", kind: "user", author: docs.deviceID,
            text: "没看懂这个 讲解一下"
        )
        let client = FakeJijmClient()
        client.nextError = JijmClientError(code: "not_ready")
        let model = AppModel(
            client: client,
            now: { [unowned self] in self.now },
            calendar: calendar,
            docs: docs
        )
        // Keep the backoff far away, so only the chat event can deliver.
        model.flushRetryBaseDelay = 60

        model.handle(.state(.ready))
        await model.awaitPendingFlush()
        XCTAssertTrue(client.sent.isEmpty)

        model.handle(.chat(ChatEventPayload(
            chatID: "chat-a",
            version: 1,
            items: [ChatItemPayload(id: "host-row", kind: "assistant", text: "ok")]
        )))

        await waitUntil("the chat event flushes the queued message") {
            client.sent.count == 1
        }
        XCTAssertEqual(client.sent.first?.text, "没看懂这个 讲解一下")
    }

    func testRetryMessageWritesNextAttemptAndLeavesTheStatus() throws {
        let docs = try openDocs()
        try docs.upsertChat(
            id: "chat-a", title: "A",
            createdAt: millis(now), updatedAt: millis(now)
        )
        let itemID = try docs.appendChatItem(
            "chat-a", kind: "user", author: docs.deviceID, text: "失败的消息"
        )
        try docs.setChatItemExec(
            "chat-a", itemID: itemID, state: "error",
            hostID: "hhhhhhhhhhhhhhhh", attempt: 2
        )
        let model = AppModel(
            client: FakeJijmClient(),
            now: { [unowned self] in self.now },
            calendar: calendar,
            docs: docs
        )
        XCTAssertEqual(model.messages(for: "chat-a").first?.itemStatus, .failed)

        model.retryMessage(chatID: "chat-a", itemID: itemID)
        model.flushThreadPresentation()

        XCTAssertEqual(
            model.messages(for: "chat-a").first?.itemStatus, .pendingSync,
            "a retry re-queues the row in the outbox"
        )
        let queued = try XCTUnwrap(docs.queuedMessages(chatIDs: ["chat-a"]).first)
        XCTAssertEqual(queued.attempt, 3)
        XCTAssertEqual(queued.text, "失败的消息")
        try docs.close()
    }

    // MARK: - Terminal

    func testTerminalEventFillsBufferAndCapsAt200KiB() {
        model.handle(.terminal(TerminalEventPayload(
            runID: "t7",
            text: "hello\nworld",
            complete: true
        )))
        XCTAssertEqual(model.terminalText(for: "t7"), "hello\nworld")
        XCTAssertEqual(model.run(id: "t7"), nil) // no run yet, text still buffered

        let huge = String(repeating: "x", count: 210_000)
        model.handle(.terminal(TerminalEventPayload(runID: "t7", text: huge)))
        XCTAssertEqual(model.terminalText(for: "t7")?.count, 200 * 1024)
    }

    // MARK: - Personal shell

    private func makeShell(
        state: String = "connected",
        text: String = "$ "
    ) -> ShellTextPayload {
        ShellTextPayload(
            state: state,
            status: state == "connected" ? "已连接" : "已断开，Shell 已退出",
            host: "local",
            cwd: "/tmp/jijm",
            running: state == "connected",
            text: text,
            atMS: 42
        )
    }

    func testShellEventFillsStatusAndText() {
        model.handle(.shell(makeShell(text: "$ ls\nran: ls\n$ ")))

        XCTAssertEqual(model.shellStatus?.state, "connected")
        XCTAssertEqual(model.shellStatus?.status, "已连接")
        XCTAssertEqual(model.shellStatus?.host, "local")
        XCTAssertEqual(model.shellStatus?.cwd, "/tmp/jijm")
        XCTAssertEqual(model.shellStatus?.running, true)
        XCTAssertEqual(model.shellText, "$ ls\nran: ls\n$ ")
    }

    func testShellTextSurvivesTransientDisconnectAndFollowsNewState() {
        model.handle(.shell(makeShell(text: "$ echo hi\nran: echo hi\n$ ")))

        model.handle(.state(.reconnecting(attempt: 2)))

        XCTAssertEqual(model.shellText, "$ echo hi\nran: echo hi\n$ ")
        XCTAssertEqual(model.shellStatus?.state, "connected")

        model.handle(.shell(makeShell(state: "exited", text: "$ ")))
        XCTAssertEqual(model.shellStatus?.state, "exited")
        XCTAssertEqual(model.shellStatus?.status, "已断开，Shell 已退出")
        XCTAssertFalse(model.shellStatus?.running == true)
    }

    func testShellTextKeepsTheTailAt64KiBLimit() {
        let oversized = String(repeating: "x", count: AppModel.shellTextLimit + 10) + "tail"

        model.handle(.shell(makeShell(text: oversized)))

        XCTAssertEqual(model.shellText.count, AppModel.shellTextLimit)
        XCTAssertTrue(model.shellText.hasSuffix("tail"))
    }

    func testWatchShellAppliesStatusAndTextThenUnwatch() async {
        model.handle(.state(.ready))
        fake.shellTextPayload = makeShell(text: "$ echo hi\nran: echo hi\n$ ")

        await model.watchShell()

        XCTAssertEqual(fake.shellWatches, 1)
        XCTAssertTrue(fake.desiredShellWatch)
        XCTAssertTrue(model.shellWatched)
        XCTAssertEqual(model.shellStatus?.status, "已连接")
        XCTAssertEqual(model.shellText, "$ echo hi\nran: echo hi\n$ ")

        await model.unwatchShell()

        XCTAssertEqual(fake.shellUnwatches, 1)
        XCTAssertFalse(fake.desiredShellWatch)
        XCTAssertFalse(model.shellWatched)
    }

    func testWatchShellEmptyAnswerDoesNotEraseCachedScreen() async {
        model.handle(.state(.ready))
        model.handle(.shell(makeShell(text: "$ old")))
        fake.shellTextPayload = ShellTextPayload()

        await model.watchShell()

        XCTAssertEqual(model.shellText, "$ old")
        XCTAssertEqual(model.shellStatus?.state, "connected")
    }

    func testWatchShellFailureSetsNotice() async {
        model.handle(.state(.ready))
        fake.nextShellError = JijmClientError(code: "not_ready", message: "desktop busy")

        await model.watchShell()

        XCTAssertEqual(model.notice, "Mac 正忙，请稍后再试")
        XCTAssertTrue(model.shellText.isEmpty)
    }

    func testWatchShellOfflineIsReplayedAfterReconnect() async {
        model.handle(.state(.disconnected))
        await model.watchShell()

        XCTAssertEqual(fake.shellWatches, 1, "the client records the desired subscription offline")
        XCTAssertTrue(fake.desiredShellWatch)
        XCTAssertTrue(model.shellWatched)

        model.handle(.state(.ready))
        await fake.replayDesiredSubscriptions()

        XCTAssertEqual(fake.shellWatches, 2)
    }

    func testRefreshShellStatusFillsTheEntryWithoutNotice() async {
        model.handle(.state(.ready))
        fake.shellStatusPayload = ShellStatusPayload(
            state: "connected",
            status: "已连接",
            host: "local",
            cwd: "/tmp/jijm",
            running: true
        )

        await model.refreshShellStatus()

        XCTAssertEqual(fake.shellStatusRequests, 1)
        XCTAssertEqual(model.shellStatus?.host, "local")
        XCTAssertNil(model.notice)

        // A quiet refresh failure keeps the last projection and stays silent.
        fake.nextShellError = JijmClientError(code: "not_ready", message: "busy")
        await model.refreshShellStatus()

        XCTAssertEqual(model.shellStatus?.host, "local")
        XCTAssertNil(model.notice)
    }

    func testStartAndRestartShellApplyReturnedStatus() async {
        model.handle(.state(.ready))
        fake.shellStatusPayload = ShellStatusPayload(
            state: "starting",
            status: "正在启动",
            host: "local",
            cwd: "/tmp/jijm",
            running: false
        )

        await model.startShell()

        XCTAssertEqual(fake.shellStarts, 1)
        XCTAssertEqual(model.shellStatus?.state, "starting")

        fake.shellStatusPayload = ShellStatusPayload(
            state: "connected",
            status: "已连接",
            host: "local",
            cwd: "/tmp/jijm",
            running: true
        )
        await model.restartShell()

        XCTAssertEqual(fake.shellRestarts, 1)
        XCTAssertEqual(model.shellStatus?.state, "connected")
    }

    func testStartShellOfflineKeepsNotice() async {
        await model.startShell()

        XCTAssertEqual(fake.shellStarts, 0)
        XCTAssertEqual(model.notice, "未连接 Mac，无法启动 Shell")
    }

    func testSendShellInputCallsClientAndIgnoresEmpty() async {
        model.handle(.state(.ready))

        let accepted = await model.sendShellInput("echo hi", enter: true)

        XCTAssertTrue(accepted)
        XCTAssertEqual(fake.shellInputs.count, 1)
        XCTAssertEqual(fake.shellInputs.first?.text, "echo hi")
        XCTAssertEqual(fake.shellInputs.first?.enter, true)

        let ignored = await model.sendShellInput("  \n ", enter: true)
        XCTAssertFalse(ignored)
        XCTAssertEqual(fake.shellInputs.count, 1)
        XCTAssertNil(model.notice)
    }

    func testSendShellInputOfflineKeepsNotice() async {
        let accepted = await model.sendShellInput("echo hi", enter: true)

        XCTAssertFalse(accepted)
        XCTAssertTrue(fake.shellInputs.isEmpty)
        XCTAssertEqual(model.notice, "未连接 Mac，无法发送命令")
    }

    func testSendShellKeysCallsClientAndOfflineKeepsNotice() async {
        model.handle(.state(.ready))
        await model.sendShellKeys(["ctrl+c"])

        XCTAssertEqual(fake.shellKeyCalls, [["ctrl+c"]])

        model.handle(.state(.disconnected))
        await model.sendShellKeys(["esc"])

        XCTAssertEqual(fake.shellKeyCalls, [["ctrl+c"]])
        XCTAssertEqual(model.notice, "未连接 Mac，无法发送按键")
    }

    // MARK: - Connection

    func testConnectionTransitionsUpdateConnection() {
        XCTAssertEqual(model.connection, .unpaired)

        model.handle(.state(.connecting))
        XCTAssertEqual(model.connection, .connecting)
        XCTAssertFalse(model.connection.isReady)

        model.handle(.state(.authenticating))
        XCTAssertEqual(model.connection, .authenticating)

        model.handle(.state(.ready))
        XCTAssertEqual(model.connection, .ready)
        XCTAssertTrue(model.connection.isReady)
        XCTAssertNotNil(model.lastSync)

        model.handle(.state(.reconnecting(attempt: 3)))
        XCTAssertEqual(model.connection, .reconnecting(attempt: 3))

        model.handle(.state(.failed("端口占用")))
        XCTAssertEqual(model.connection, .failed("端口占用"))
    }

    func testReadyStateProjectsTheCurrentPath() async {
        fake.connectionPath = .relay(host: "relay.example.workers.dev")
        model.handle(.state(.ready))

        let deadline = Date().addingTimeInterval(1)
        while model.connectionPath == nil, Date() < deadline {
            try? await Task.sleep(nanoseconds: 5_000_000)
        }
        XCTAssertEqual(model.connectionPath, .relay(host: "relay.example.workers.dev"))

        model.handle(.state(.disconnected))
        XCTAssertNil(model.connectionPath)
    }

    func testUnpairedModelHasNoSampleChats() {
        XCTAssertTrue(model.chats.isEmpty)
        XCTAssertTrue(model.runs.isEmpty)
        XCTAssertTrue(model.threads.isEmpty)
        XCTAssertEqual(model.connection, .unpaired)
    }

    // MARK: - Version

    func testHelloEventRecordsDesktopServerVersion() {
        model.handle(.hello(HelloEventPayload(serverVersion: "dev", syncEpoch: "epoch-1")))

        XCTAssertEqual(model.serverVersion, "dev")
    }

    func testHelloWithoutServerVersionLeavesItNil() {
        model.handle(.hello(HelloEventPayload(syncEpoch: "epoch-1")))

        XCTAssertNil(model.serverVersion)
    }

    func testChatRestartCapabilityTracksHelloAndDisconnect() {
        XCTAssertFalse(model.chatRestartSupported(chatID: "chat-a"))

        model.handle(.hello(HelloEventPayload(chatRestart: true)))
        XCTAssertTrue(model.chatRestartSupported(chatID: "chat-a"))

        model.handle(.hello(HelloEventPayload(chatRestart: false)))
        XCTAssertFalse(model.chatRestartSupported(chatID: "chat-a"))

        model.handle(.hello(HelloEventPayload(chatRestart: true)))
        model.handle(.state(.disconnected))
        XCTAssertFalse(model.chatRestartSupported(chatID: "chat-a"))
    }

    func testChatScreenCastHostFollowsTheHelloCapability() {
        // No capability yet: the chat menu leaves 投屏 out entirely.
        XCTAssertNil(model.screenCastHostID(forChat: "chat-a"))

        // Supported but unavailable (e.g. relay-only): the entry stays, so
        // the cast page can explain why; the single-host id is "".
        model.handle(.hello(HelloEventPayload(
            screenCast: ScreenCastCapability(
                available: false, canControl: false, virtualDisplay: nil, codecs: nil,
                reason: "direct_connection_required"
            )
        )))
        XCTAssertEqual(model.screenCastHostID(forChat: "chat-a"), "")

        model.handle(.hello(HelloEventPayload(
            screenCast: ScreenCastCapability(
                available: true, canControl: true, virtualDisplay: true,
                codecs: ["h264", "hevc"], reason: nil
            )
        )))
        XCTAssertEqual(model.screenCastHostID(forChat: "chat-a"), "")

        // A legacy hello without the capability removes the entry again.
        model.handle(.hello(HelloEventPayload(syncEpoch: "epoch-2")))
        XCTAssertNil(model.screenCastHostID(forChat: "chat-a"))
    }

    func testRestartChatCallsTheHostForTheChat() async {
        model.handle(.state(.ready))

        await model.restartChat(chatID: "chat-a")

        XCTAssertEqual(fake.restartedChatIDs, ["chat-a"])
    }

    func testRestartChatFailureRaisesNotice() async {
        model.handle(.state(.ready))
        fake.nextRestartError = JijmClientError(code: "unknown_chat", message: "找不到这个对话")

        await model.restartChat(chatID: "chat-a")

        XCTAssertEqual(model.notice, "找不到这个对话")
    }

    func testAppVersionTextMatchesBundleAndIncludesBuild() {
        let version = Bundle.main.object(forInfoDictionaryKey: "CFBundleShortVersionString") as? String
        let build = Bundle.main.object(forInfoDictionaryKey: "CFBundleVersion") as? String

        XCTAssertNotNil(version, "the app bundle must carry CFBundleShortVersionString")
        XCTAssertNotNil(build, "the app bundle must carry CFBundleVersion")
        XCTAssertEqual(model.appVersionText, "\(version ?? "—") (\(build ?? "—"))")
        XCTAssertFalse(model.appVersionText.isEmpty)
        XCTAssertTrue(model.appVersionText.contains(build ?? "\u{0}"))
    }

    // MARK: - Actions

    func testSendShowsTheLocalRowBeforeTheHostReply() async throws {
        model.handle(.state(.ready))
        let accepted = await model.send("  你好  ", chatID: "chat-a")

        XCTAssertTrue(accepted)
        let row = try XCTUnwrap(model.messages(for: "chat-a").first)
        XCTAssertEqual(row.kind, .user("你好"))
        XCTAssertEqual(row.itemStatus, .pendingSync)

        await model.awaitPendingFlush()

        XCTAssertEqual(fake.sent.count, 1)
        XCTAssertEqual(fake.sent.first?.chatID, "chat-a")
        XCTAssertEqual(fake.sent.first?.text, "你好")
        XCTAssertNil(fake.sent.first?.itemID, "the host assigns the row id")
    }

    func testSendFailsHonestlyWhenNotConnected() async {
        let accepted = await model.send("你好", chatID: "chat-a")
        XCTAssertFalse(accepted)
        XCTAssertTrue(fake.sent.isEmpty)
        XCTAssertNotNil(model.notice)
    }

    func testSendWithImagesForwardsPayload() async {
        model.handle(.state(.ready))
        let upload = ChatImageUpload(
            name: "图片 1.jpg",
            mediaType: "image/jpeg",
            data: Data([0xFF, 0xD8, 0xFF, 0xE0])
        )

        let accepted = await model.send("看图", chatID: "chat-a", images: [upload])

        XCTAssertTrue(accepted)
        XCTAssertEqual(model.messages(for: "chat-a").first?.itemStatus, .pendingSync)
        await model.awaitPendingFlush()
        XCTAssertEqual(fake.sent.count, 1)
        XCTAssertEqual(fake.sent.first?.chatID, "chat-a")
        XCTAssertEqual(fake.sent.first?.text, "看图")
        XCTAssertEqual(fake.sent.first?.images ?? [], [upload])
    }

    func testSendWithImagesUsesBlobRefsOnCapableHost() async throws {
        model.handle(.state(.ready))
        model.handle(.hello(HelloEventPayload(chatBlobImages: true)))
        let data = Data([0xFF, 0xD8, 0xFF, 0xE0])
        let id = try docs.blobs.put(data)
        fake.blobCheckResult = [id]
        let upload = ChatImageUpload(
            name: "图片 1.jpg",
            mediaType: "image/jpeg",
            data: data
        )

        let accepted = await model.send("看图", chatID: "chat-a", images: [upload])

        XCTAssertTrue(accepted)
        await model.awaitPendingFlush()
        XCTAssertEqual(fake.blobPutRequests.map(\.id), [id])
        XCTAssertEqual(fake.blobPutRequests.first?.data, data)
        let sent = try XCTUnwrap(fake.sent.first)
        XCTAssertEqual(sent.images.count, 1)
        XCTAssertEqual(sent.images.first?.blobID, id)
        XCTAssertNil(sent.images.first?.data)
    }

    func testSendWithFileUsesBlobRefOnCapableHost() async throws {
        model.handle(.state(.ready))
        model.handle(.hello(HelloEventPayload(chatAttachments: true)))
        let data = Data("%PDF-1.4 fake report".utf8)
        let id = try docs.blobs.put(data)
        fake.blobCheckResult = [id]
        let file = PendingFileAttachment(
            name: "report.pdf",
            mediaType: "application/pdf",
            data: data
        )

        let accepted = await model.send("看看这个", chatID: "chat-a", files: [file])

        XCTAssertTrue(accepted)
        await model.awaitPendingFlush()
        XCTAssertEqual(fake.blobPutRequests.map(\.id), [id])
        XCTAssertEqual(fake.blobPutRequests.first?.data, data)
        let sent = try XCTUnwrap(fake.sent.first)
        XCTAssertTrue(sent.images.isEmpty)
        let attachments = try XCTUnwrap(fake.sentAttachments.first)
        XCTAssertEqual(attachments.count, 1)
        XCTAssertEqual(attachments.first?.blobID, id)
        XCTAssertEqual(attachments.first?.name, "report.pdf")
        XCTAssertEqual(attachments.first?.mediaType, "application/pdf")
        XCTAssertEqual(attachments.first?.size, Int64(data.count))
    }

    func testImageOnlySendIsAllowed() async {
        model.handle(.state(.ready))
        let upload = ChatImageUpload(
            name: "图片 1.jpg",
            mediaType: "image/jpeg",
            data: Data([0xFF, 0xD8, 0xFF, 0xE0])
        )

        let accepted = await model.send("   \n", chatID: "chat-a", images: [upload])

        XCTAssertTrue(accepted)
        XCTAssertEqual(model.messages(for: "chat-a").first?.itemStatus, .pendingSync)
        await model.awaitPendingFlush()
        XCTAssertEqual(fake.sent.count, 1)
        XCTAssertEqual(fake.sent.first?.text, "")
        XCTAssertEqual(fake.sent.first?.images ?? [], [upload])
    }

    func testEmptyTextAndImagesIsRejected() async {
        model.handle(.state(.ready))

        let accepted = await model.send(" \n ", chatID: "chat-a")

        XCTAssertFalse(accepted)
        XCTAssertTrue(fake.sent.isEmpty, "a send with neither text nor images must not reach the client")
        XCTAssertNil(model.notice, "an empty draft is ignored quietly")
    }

    func testResolveApprovalCallsClient() async {
        model.handle(.state(.ready))
        await model.resolveApproval(chatID: "chat-a", permissionID: 7, allow: true)

        XCTAssertEqual(fake.approvals.count, 1)
        XCTAssertEqual(fake.approvals.first?.permissionID, 7)
        XCTAssertEqual(fake.approvals.first?.allow, true)
    }

    func testAnswerQuestionCallsClientWithExactAnswers() async {
        model.handle(.state(.ready))
        let answers = [
            "先改哪一部分？": "布局",
            "需要包含哪些步骤？": "测试, 文档"
        ]

        await model.answerQuestion(chatID: "chat-a", permissionID: 9, answers: answers)

        XCTAssertEqual(fake.answeredQuestions.count, 1)
        XCTAssertEqual(fake.answeredQuestions.first?.chatID, "chat-a")
        XCTAssertEqual(fake.answeredQuestions.first?.permissionID, 9)
        XCTAssertEqual(fake.answeredQuestions.first?.answers, answers)
        XCTAssertNil(model.notice)
    }

    func testAnswerQuestionFailureSetsNotice() async {
        model.handle(.state(.ready))
        fake.nextError = JijmClientError(code: "stale", message: "提问已失效")

        await model.answerQuestion(
            chatID: "chat-a",
            permissionID: 9,
            answers: ["先改哪一部分？": "布局"]
        )

        XCTAssertEqual(model.notice, "审批已失效")
    }

    func testAnswerQuestionOfflineSetsNotice() async {
        await model.answerQuestion(
            chatID: "chat-a",
            permissionID: 9,
            answers: ["先改哪一部分？": "布局"]
        )

        XCTAssertTrue(fake.answeredQuestions.isEmpty)
        XCTAssertEqual(model.notice, "未连接 Mac，无法回答")
    }

    func testStartNewChatReturnsTheIDWithoutOpeningIt() async {
        model.handle(.state(.ready))
        let id = await model.startNewChat(projectID: "p1")

        XCTAssertEqual(id, "new-chat")
        XCTAssertTrue(fake.openedChats.isEmpty, "the chat view opens the chat when it appears")
        XCTAssertNil(model.currentChatID)
    }

    func testInterruptCallsClient() async {
        model.handle(.state(.ready))
        await model.interrupt(runID: "t7")
        XCTAssertEqual(fake.interrupted, ["t7"])
    }

    func testInterruptChatCallsClientExactlyOnce() async {
        model.handle(.state(.ready))

        await model.interruptChat(chatID: "chat-a")

        XCTAssertEqual(fake.interruptedChatIDs, ["chat-a"])
        XCTAssertNil(model.notice)
    }

    func testInterruptChatOfflineSetsNotice() async {
        await model.interruptChat(chatID: "chat-a")

        XCTAssertTrue(fake.interruptedChatIDs.isEmpty)
        XCTAssertEqual(model.notice, "未连接 Mac，无法中断运行")
    }

    func testUserRowStatusTextFollowsTheChatsHostHealth() async {
        // A single injected client projects the aggregate connection, so the
        // row labels move with it exactly like the panels' host status.
        XCTAssertEqual(model.chatHostHealth("chat-a"), .offline(lastError: nil))
        XCTAssertEqual(model.userRowStatusText(.pendingSync, chatID: "chat-a"), "等待 host")
        XCTAssertNil(model.userRowStatusText(.running, chatID: "chat-a"))
        XCTAssertNil(model.userRowStatusText(.done, chatID: "chat-a"))

        model.handle(.state(.reconnecting(attempt: 1)))
        XCTAssertEqual(model.chatHostHealth("chat-a"), .connecting(lastError: nil))
        XCTAssertEqual(model.userRowStatusText(.pendingSync, chatID: "chat-a"), "连接中")
        XCTAssertNil(model.userRowStatusText(.queued, chatID: "chat-a"))

        model.handle(.state(.ready))
        XCTAssertEqual(model.chatHostHealth("chat-a"), .online)
        XCTAssertEqual(model.userRowStatusText(.pendingSync, chatID: "chat-a"), "未同步")
        XCTAssertEqual(model.userRowStatusText(.failed, chatID: "chat-a"), "需要重试")
    }

    func testWatchTerminalCallsClient() async {
        model.handle(.state(.ready))
        await model.watchTerminal(runID: "t7")
        XCTAssertEqual(fake.watched, ["t7"])
        await model.unwatchTerminal()
        XCTAssertEqual(fake.unwatched, 1)
    }

    func testSendKeysFailsHonestlyWhenNotConnected() async {
        await model.sendKeys(runID: "t7", keys: ["esc"])

        XCTAssertTrue(fake.sentKeys.isEmpty)
        XCTAssertEqual(model.notice, "未连接 Mac，无法发送按键")
    }

    func testPairingURLParsesAndPairs() async throws {
        let psk = Data(repeating: 0x11, count: 32)
        let pairing = JijmPairing(
            deviceID: "device-1",
            deviceName: "iPhone",
            certFingerprint: String(repeating: "ab", count: 32),
            psk: psk,
            port: 47800,
            hosts: ["127.0.0.1"]
        )
        let url = try XCTUnwrap(URL(string: try pairing.uri()))

        let paired = await model.handlePairingURL(url)
        XCTAssertTrue(paired)
        XCTAssertEqual(fake.pairing, pairing)
        XCTAssertEqual(model.pairing, pairing)
        XCTAssertEqual(model.connection, .ready)
    }

    func testInvalidPairingURLReportsNotice() async {
        let url = URL(string: "https://example.com")!
        let paired = await model.handlePairingURL(url)
        XCTAssertFalse(paired)
        XCTAssertNotNil(model.notice)
    }

    func testPairReturnsFalseWhenTheFirstConnectionDoesNotComeUp() async {
        let pairing = JijmPairing(
            deviceID: "device-2",
            deviceName: "iPhone",
            certFingerprint: String(repeating: "cd", count: 32),
            psk: Data(repeating: 0x22, count: 32),
            port: 47800,
            hosts: ["127.0.0.1"]
        )
        fake.connectState = .reconnecting(attempt: 1)

        let paired = await model.pair(with: pairing)

        XCTAssertFalse(paired, "saving the link is not the same as connecting")
        XCTAssertEqual(fake.pairing, pairing)
        XCTAssertEqual(model.pairing, pairing)
        XCTAssertEqual(model.connection, .reconnecting(attempt: 1))
        XCTAssertFalse(model.pairingInFlight)
    }

    func testPairResetsInFlightAfterSuccess() async {
        let pairing = JijmPairing(
            deviceID: "device-3",
            deviceName: "iPhone",
            certFingerprint: String(repeating: "ef", count: 32),
            psk: Data(repeating: 0x33, count: 32),
            port: 47800,
            hosts: ["127.0.0.1"]
        )

        let paired = await model.pair(with: pairing)

        XCTAssertTrue(paired)
        XCTAssertTrue(model.connection.isReady)
        XCTAssertFalse(model.pairingInFlight)
    }

    // MARK: - Offline subscriptions

    func testOpenChatOfflineIsReplayedAfterReconnect() async {
        model.handle(.state(.disconnected))
        await model.openChat("chat-b")

        XCTAssertEqual(model.currentChatID, "chat-b")
        XCTAssertEqual(fake.openedChats, ["chat-b"])
        XCTAssertEqual(fake.desiredChatID, "chat-b")

        model.handle(.state(.ready))
        await fake.replayDesiredSubscriptions()

        XCTAssertEqual(fake.openedChats, ["chat-b", "chat-b"])

        model.handle(.chat(ChatEventPayload(chatID: "chat-b", version: 2, items: [
            ChatItemPayload(id: "i1", kind: "user", text: "B 聊天的消息")
        ])))
        XCTAssertEqual(model.currentChatID, "chat-b")
        XCTAssertEqual(model.messages(for: "chat-b").map(\.kind), [.user("B 聊天的消息")])
    }

    func testWatchTerminalOfflineIsReplayedAfterReconnect() async {
        model.handle(.state(.connecting))
        await model.watchTerminal(runID: "t7")

        XCTAssertEqual(fake.watched, ["t7"])
        XCTAssertEqual(fake.desiredRunID, "t7")

        model.handle(.state(.ready))
        await fake.replayDesiredSubscriptions()

        XCTAssertEqual(fake.watched, ["t7", "t7"])
    }

    func testCloseChatOfflineKeepsChatClosed() async {
        model.handle(.state(.disconnected))
        await model.openChat("chat-b")
        await model.closeChat()

        XCTAssertEqual(fake.closedChats, 1)
        XCTAssertNil(fake.desiredChatID)

        await fake.replayDesiredSubscriptions()
        XCTAssertEqual(fake.openedChats, ["chat-b"], "a closed chat must not be replayed")
    }

    func testUnwatchTerminalOfflineClearsSubscription() async {
        model.handle(.state(.ready))
        await model.watchTerminal(runID: "t7")

        model.handle(.state(.disconnected))
        await model.unwatchTerminal()

        XCTAssertEqual(fake.unwatched, 1)
        XCTAssertNil(fake.desiredRunID)
    }

    func testEventStreamPathUpdatesModel() async {
        model.handle(.state(.connecting))
        fake.push(.state(.ready))

        // Let the model's event consumer run.
        for _ in 0..<50 where model.connection != .ready {
            try? await Task.sleep(nanoseconds: 20_000_000)
        }
        XCTAssertEqual(model.connection, .ready)
    }

    // MARK: - Chat settings

    private func makeSettings(model: String = "sonnet") -> ChatSettingsPayload {
        ChatSettingsPayload(
            model: model,
            modelName: model == "opus" ? "Opus 5.5" : "Sonnet 4.5",
            modelsLoaded: true,
            models: [
                ChatSettingsChoicePayload(value: "", name: "默认"),
                ChatSettingsChoicePayload(value: "sonnet", name: "Sonnet 4.5"),
                ChatSettingsChoicePayload(value: "opus", name: "Opus 5.5")
            ],
            effort: "high",
            effortName: "高",
            efforts: [
                ChatSettingsChoicePayload(value: "", name: "继承"),
                ChatSettingsChoicePayload(value: "high", name: "高")
            ],
            mode: "default",
            modeName: "询问",
            modes: [
                ChatSettingsModePayload(
                    value: "default",
                    name: "询问",
                    description: "需要额外工具时在聊天里请求授权"
                )
            ]
        )
    }

    func testChatSettingsEventAppliesByChatID() {
        let settings = makeSettings()

        model.handle(.chatSettings(ChatSettingsEventPayload(
            chatID: "chat-a",
            settings: settings
        )))

        XCTAssertEqual(model.chatSettings["chat-a"], settings)
        XCTAssertNil(model.chatSettings["chat-b"])
    }

    func testOpenChatFetchesSettingsOnce() async {
        model.handle(.state(.ready))
        let settings = makeSettings()
        fake.chatSettingsPayload = settings

        await model.openChat("chat-a")

        XCTAssertEqual(fake.settingsRequests, ["chat-a"])
        XCTAssertEqual(model.chatSettings["chat-a"], settings)
    }

    /// A timed-out open leaves a retryable notice; retrying runs the same
    /// open again and the notice clears with the success.
    func testOpenChatTimeoutOffersRetry() async {
        model.handle(.state(.ready))
        fake.nextOpenChatError = .timeout

        await model.openChat("chat-a", markRead: false)

        XCTAssertEqual(model.notice, "Mac 响应超时")
        XCTAssertTrue(model.noticeHasRetry)
        XCTAssertEqual(fake.openChatRequests.count, 1)

        await model.retryNotice()

        XCTAssertNil(model.notice)
        XCTAssertFalse(model.noticeHasRetry)
        XCTAssertEqual(fake.openChatRequests.count, 2)
        XCTAssertEqual(fake.desiredChatID, "chat-a")
    }

    func testSetChatSettingsApplyReturnedSettings() async {
        model.handle(.state(.ready))
        let settings = makeSettings(model: "opus")
        fake.chatSettingsPayload = settings

        await model.setChatModel(chatID: "chat-a", value: "opus")
        XCTAssertEqual(fake.modelSets.map(\.value), ["opus"])
        XCTAssertEqual(fake.modelSets.first?.chatID, "chat-a")
        XCTAssertEqual(model.chatSettings["chat-a"]?.model, "opus")

        await model.setChatEffort(chatID: "chat-a", value: "high")
        XCTAssertEqual(fake.effortSets.map(\.value), ["high"])
        XCTAssertEqual(model.chatSettings["chat-a"]?.effort, "high")

        await model.setChatPermission(chatID: "chat-a", value: "default")
        XCTAssertEqual(fake.permissionSets.map(\.value), ["default"])
        XCTAssertEqual(model.chatSettings["chat-a"]?.mode, "default")
    }

    func testSetChatSettingErrorSetsNotice() async {
        model.handle(.state(.ready))
        fake.nextError = JijmClientError(code: "unknown_chat", message: "no such chat")

        await model.setChatEffort(chatID: "chat-a", value: "high")

        XCTAssertEqual(model.notice, "找不到这个对话")
        XCTAssertFalse(model.noticeHasRetry, "a refusal that would repeat must not offer retry")
        XCTAssertTrue(fake.effortSets.isEmpty)
        XCTAssertNil(model.chatSettings["chat-a"])
    }

    func testSetChatSettingOfflineSetsNotice() async {
        await model.setChatModel(chatID: "chat-a", value: "opus")

        XCTAssertEqual(model.notice, "未连接 Mac，无法切换模型")
        XCTAssertTrue(fake.modelSets.isEmpty)
    }

    // MARK: - Slash commands

    private func makeCommands(loaded: Bool = true, revision: UInt64 = 1) -> ChatCommandsPayload {
        ChatCommandsPayload(
            commands: [
                ChatCommandPayload(name: "compact", description: "压缩上下文"),
                ChatCommandPayload(name: "review", description: "审查当前改动")
            ],
            loaded: loaded,
            error: "",
            revision: revision
        )
    }

    func testChatCommandsEventAppliesByChatID() {
        let state = makeCommands()

        model.handle(.chatCommands(ChatCommandsEventPayload(chatID: "chat-a", state: state)))

        XCTAssertEqual(model.chatCommands["chat-a"], state)
        XCTAssertNil(model.chatCommands["chat-b"])
    }

    func testChatCommandsKeepTheNewerProjection() {
        model.handle(.chatCommands(ChatCommandsEventPayload(chatID: "chat-a", state: makeCommands(revision: 2))))
        model.handle(.chatCommands(ChatCommandsEventPayload(chatID: "chat-a", state: makeCommands(loaded: false, revision: 1))))

        XCTAssertEqual(model.chatCommands["chat-a"]?.loaded, true)
        XCTAssertEqual(model.chatCommands["chat-a"]?.revision, 2)
    }

    func testPrepareChatCommandsLoadsOnlyOnce() async {
        model.handle(.state(.ready))
        fake.chatCommandsPayload = makeCommands()

        await model.prepareChatCommands(chatID: "chat-a")
        await model.prepareChatCommands(chatID: "chat-a")

        XCTAssertEqual(fake.chatCommandsRequests.map(\.chatID), ["chat-a"])
        XCTAssertEqual(fake.chatCommandsRequests.map(\.refresh), [true])
        XCTAssertEqual(model.chatCommands["chat-a"], fake.chatCommandsPayload)
    }

    func testPrepareChatCommandsSkipsAnAlreadyLoadedPush() async {
        model.handle(.state(.ready))
        let state = makeCommands()
        model.handle(.chatCommands(ChatCommandsEventPayload(chatID: "chat-a", state: state)))

        await model.prepareChatCommands(chatID: "chat-a")

        XCTAssertTrue(fake.chatCommandsRequests.isEmpty)
    }

    func testRetryChatCommandsReportsUnsupported() async {
        model.handle(.state(.ready))
        fake.nextError = JijmClientError(code: "unsupported", message: nil)

        await model.retryChatCommands(chatID: "chat-a")

        XCTAssertTrue(model.chatCommandsUnsupported.contains("chat-a"))
        XCTAssertEqual(model.chatCommands["chat-a"]?.error, "此宿主机版本较旧，暂不支持命令列表")
    }

    func testDisconnectClearsChatCommands() async {
        model.handle(.state(.ready))
        model.handle(.chatCommands(ChatCommandsEventPayload(chatID: "chat-a", state: makeCommands())))
        model.handle(.state(.disconnected))

        XCTAssertTrue(model.chatCommands.isEmpty)
        XCTAssertTrue(model.chatCommandsUnsupported.isEmpty)
    }

    // MARK: - Git

    func testLoadGitAppliesProjectState() async {
        model.handle(.state(.ready))
        fake.gitStatusResult = GitStatusPayload(
            projectID: "p1",
            branch: "feat/mobile-delta",
            upstream: "origin/feat/mobile-delta",
            ahead: 2,
            changed: 1,
            entries: [
                GitEntryPayload(x: " ", y: "M", path: "internal/remote/server.go")
            ],
            stat: GitTextPayload(text: " internal/remote/server.go | 4 ++--\n"),
            log: [
                GitCommitSummaryPayload(
                    hash: "abc",
                    short: "abc",
                    subject: "feat: one",
                    author: "apple115",
                    timeMS: millis(now)
                )
            ]
        )

        await model.loadGit(projectID: "p1")

        XCTAssertEqual(fake.gitStatusRequests, ["p1"])
        let state = model.gitStates["p1"]
        XCTAssertEqual(state?.loading, false)
        XCTAssertNil(state?.error)
        XCTAssertEqual(state?.status?.branch, "feat/mobile-delta")
        XCTAssertEqual(state?.status?.entries.first?.path, "internal/remote/server.go")
    }

    func testLoadGitErrorKeepsHonestState() async {
        model.handle(.state(.ready))
        fake.nextGitError = JijmClientError(code: "not_ready", message: "desktop busy")

        await model.loadGit(projectID: "p1")

        let state = model.gitStates["p1"]
        XCTAssertEqual(state?.loading, false)
        XCTAssertEqual(state?.error, "Mac 正忙，请稍后再试")
        XCTAssertNil(state?.status)
    }

    func testLoadGitDiffAppliesEntryAndError() async {
        model.handle(.state(.ready))
        let entry = GitEntryPayload(x: " ", y: "M", path: "a.swift")
        fake.gitDiffResult = GitFileDiffPayload(
            path: "a.swift",
            staged: GitTextPayload(text: "@@ -1 +1 @@\n-a\n+b\n"),
            work: GitTextPayload(text: "@@ -2 +2 @@\n-c\n+d\n")
        )

        await model.loadGitDiff(projectID: "p1", entry: entry)

        let key = AppModel.gitDiffKey(projectID: "p1", path: "a.swift")
        XCTAssertEqual(fake.gitDiffRequests.count, 1)
        XCTAssertEqual(fake.gitDiffRequests.first?.projectID, "p1")
        XCTAssertEqual(model.gitDiffs[key]?.diff?.path, "a.swift")
        XCTAssertEqual(model.gitDiffs[key]?.loading, false)
        XCTAssertNil(model.gitDiffs[key]?.error)

        fake.nextGitError = JijmClientError(code: "not_ready", message: "busy")
        await model.loadGitDiff(
            projectID: "p1",
            entry: GitEntryPayload(path: "b.swift")
        )
        let failedKey = AppModel.gitDiffKey(projectID: "p1", path: "b.swift")
        XCTAssertEqual(model.gitDiffs[failedKey]?.error, "Mac 正忙，请稍后再试")
    }

    func testLoadGitCommitAppliesPatchAndError() async {
        model.handle(.state(.ready))
        fake.gitCommitResult = GitCommitResultPayload(
            projectID: "p1",
            hash: "abc123",
            patch: GitTextPayload(text: "@@ -1 +1 @@\n-a\n+b\n")
        )

        await model.loadGitCommit(projectID: "p1", hash: "abc123")

        let key = AppModel.gitCommitKey(projectID: "p1", hash: "abc123")
        XCTAssertEqual(fake.gitCommitRequests.count, 1)
        XCTAssertEqual(fake.gitCommitRequests.first?.projectID, "p1")
        XCTAssertEqual(fake.gitCommitRequests.first?.hash, "abc123")
        XCTAssertNil(fake.gitCommitRequests.first?.repo)
        XCTAssertEqual(model.gitCommits[key]?.patch?.hash, "abc123")
        XCTAssertTrue(model.gitCommits[key]?.patch?.patch.text.contains("+b") == true)
        XCTAssertEqual(model.gitCommits[key]?.loading, false)
        XCTAssertNil(model.gitCommits[key]?.error)

        fake.nextGitError = JijmClientError(code: "not_ready", message: "busy")
        await model.loadGitCommit(projectID: "p1", hash: "def456")
        let failedKey = AppModel.gitCommitKey(projectID: "p1", hash: "def456")
        XCTAssertEqual(model.gitCommits[failedKey]?.error, "Mac 正忙，请稍后再试")
    }

    func testSettingsAndGitClearWhenConnectionLeavesReady() async {
        model.handle(.state(.ready))
        model.handle(.chatSettings(ChatSettingsEventPayload(
            chatID: "chat-a",
            settings: makeSettings()
        )))
        fake.gitStatusResult = GitStatusPayload(projectID: "p1", branch: "main")

        await model.loadGit(projectID: "p1")
        XCTAssertNotNil(model.gitStates["p1"])
        fake.gitCommitResult = GitCommitResultPayload(projectID: "p1", hash: "abc")
        await model.loadGitCommit(projectID: "p1", hash: "abc")
        XCTAssertNotNil(model.gitCommits[AppModel.gitCommitKey(projectID: "p1", hash: "abc")])

        model.handle(.state(.reconnecting(attempt: 1)))

        XCTAssertTrue(model.chatSettings.isEmpty)
        XCTAssertTrue(model.gitStates.isEmpty)
        XCTAssertTrue(model.gitDiffs.isEmpty)
        XCTAssertTrue(model.gitCommits.isEmpty)
    }

    // MARK: - Workbench

    func testWorkbenchSegmentDefaultsToTerminalAndRemembersPerChat() {
        XCTAssertEqual(model.workbenchSegment(for: "chat-a"), .terminal)

        model.rememberWorkbenchSegment(.files, chatID: "chat-a")

        XCTAssertEqual(model.workbenchSegment(for: "chat-a"), .files)
        XCTAssertEqual(model.workbenchSegment(for: "chat-b"), .terminal)
    }

    func testFilesListAndReadDelegateToTheClient() async throws {
        model.handle(.state(.ready))
        fake.filesListResult = FilesListPayload(
            path: "",
            entries: [
                FileEntryPayload(name: "src", path: "src", dir: true),
                FileEntryPayload(name: "README.md", path: "README.md", size: 12)
            ]
        )

        let listing = try await model.filesList(projectID: "p1", dir: "")

        XCTAssertEqual(fake.filesListRequests.map(\.projectID), ["p1"])
        XCTAssertEqual(fake.filesListRequests.map(\.dir), [""])
        XCTAssertEqual(listing.entries.first?.name, "src")

        fake.filesReadResult = FilesReadPayload(
            path: "src/main.go",
            size: 13,
            text: "package main\n"
        )

        let file = try await model.filesRead(projectID: "p1", path: "src/main.go")

        XCTAssertEqual(fake.filesReadRequests.map(\.path), ["src/main.go"])
        XCTAssertEqual(file.text, "package main\n")
    }

    func testFilesListOfflineThrowsNotConnected() async {
        do {
            _ = try await model.filesList(projectID: "p1", dir: "")
            XCTFail("files.list must not silently succeed while offline")
        } catch let error as JijmClientError {
            XCTAssertEqual(error, .notConnected)
        } catch {
            XCTFail("unexpected error: \(error)")
        }
        XCTAssertTrue(fake.filesListRequests.isEmpty)
    }

    // MARK: - Images

    func testChatImagesMapFromPayloadAndDefaultToEmpty() {
        let ref = ChatImageRefPayload(index: 1, name: "shot.png", mediaType: "image/png")

        model.handle(.chat(ChatEventPayload(chatID: "chat-a", items: [
            ChatItemPayload(
                id: "i1",
                kind: "user",
                text: "看看这张图",
                hasImages: true,
                images: [ref]
            ),
            ChatItemPayload(id: "i2", kind: "assistant", text: "收到")
        ])))

        let messages = model.messages(for: "chat-a")
        XCTAssertEqual(messages[0].images, [ref])
        XCTAssertEqual(messages[1].images, [])
        XCTAssertEqual(messages[0].kind, .user("看看这张图"))
    }

    func testChatImageKeyIsStableAndScoped() {
        let key = AppModel.chatImageKey(chatID: "chat-a", itemID: "i1", index: 0)

        XCTAssertEqual(key, AppModel.chatImageKey(chatID: "chat-a", itemID: "i1", index: 0))
        XCTAssertNotEqual(key, AppModel.chatImageKey(chatID: "chat-b", itemID: "i1", index: 0))
        XCTAssertNotEqual(key, AppModel.chatImageKey(chatID: "chat-a", itemID: "i2", index: 0))
        XCTAssertNotEqual(key, AppModel.chatImageKey(chatID: "chat-a", itemID: "i1", index: 1))
    }

    func testLoadChatImageCachesBytesAndSkipsRefetch() async {
        model.handle(.state(.ready))
        let bytes = Data([0x89, 0x50, 0x4E, 0x47])
        fake.chatImageResult = ChatImagePayload(
            mediaType: "image/png",
            width: 2,
            height: 2,
            data: bytes
        )

        await model.loadChatImage(chatID: "chat-a", itemID: "i1", index: 0)

        let key = AppModel.chatImageKey(chatID: "chat-a", itemID: "i1", index: 0)
        XCTAssertEqual(model.chatImages[key], bytes)
        XCTAssertTrue(model.chatImagesLoading.isEmpty)
        XCTAssertEqual(fake.chatImageRequests.count, 1)
        XCTAssertEqual(fake.chatImageRequests.first?.chatID, "chat-a")
        XCTAssertEqual(fake.chatImageRequests.first?.itemID, "i1")
        XCTAssertEqual(fake.chatImageRequests.first?.index, 0)

        await model.loadChatImage(chatID: "chat-a", itemID: "i1", index: 0)
        XCTAssertEqual(fake.chatImageRequests.count, 1, "a cached picture must not be fetched again")
    }

    func testLoadChatImageWaitsForReadyThenFetches() async {
        fake.chatImageResult = ChatImagePayload(data: Data([1]))

        // Not connected: no doomed request, no in-flight marker.
        await model.loadChatImage(chatID: "chat-a", itemID: "i1", index: 0)
        XCTAssertTrue(fake.chatImageRequests.isEmpty)
        XCTAssertTrue(model.chatImagesLoading.isEmpty)

        model.handle(.state(.ready))
        await model.loadChatImage(chatID: "chat-a", itemID: "i1", index: 0)

        let key = AppModel.chatImageKey(chatID: "chat-a", itemID: "i1", index: 0)
        XCTAssertEqual(fake.chatImageRequests.count, 1)
        XCTAssertEqual(model.chatImages[key], Data([1]))
    }

    func testLoadChatImageFailureStaysQuietAndLeavesPlaceholder() async {
        model.handle(.state(.ready))
        fake.nextChatImageError = JijmClientError(code: "not_found", message: "missing")

        await model.loadChatImage(chatID: "chat-a", itemID: "i1", index: 0)

        let key = AppModel.chatImageKey(chatID: "chat-a", itemID: "i1", index: 0)
        XCTAssertNil(model.chatImages[key])
        XCTAssertTrue(model.chatImagesLoading.isEmpty)
        XCTAssertNil(model.notice, "a failed thumbnail must not raise an alert")
    }

    func testChatImageCacheDropsOldestAtLimit() async {
        model.handle(.state(.ready))
        fake.chatImageResult = ChatImagePayload(data: Data([1]))

        let total = AppModel.chatImageLimit + 1
        for index in 0..<total {
            await model.loadChatImage(chatID: "chat-a", itemID: "i1", index: index)
        }

        XCTAssertEqual(model.chatImages.count, AppModel.chatImageLimit)
        XCTAssertNil(model.chatImages[AppModel.chatImageKey(chatID: "chat-a", itemID: "i1", index: 0)])
        XCTAssertNotNil(
            model.chatImages[AppModel.chatImageKey(chatID: "chat-a", itemID: "i1", index: total - 1)]
        )
    }

    // MARK: - Blob wanted (spec 8.2/8.4)

    func testBlobWantedUploadsHeldIDsAndIgnoresMissing() async throws {
        let data = Data("attachment-bytes".utf8)
        let held = try docs.blobs.put(data)
        let missing = String(repeating: "f", count: 64)
        fake.blobPutDelay = 0.05

        model.handle(.blobWanted([held, missing]), from: "host-1")

        let uploaded = await waitForBlobUploads(1)
        XCTAssertTrue(uploaded, "the held blob must be uploaded")
        XCTAssertEqual(fake.blobPutRequests.map(\.id), [held])
        XCTAssertEqual(fake.blobPutRequests.first?.data, data)
    }

    func testDuplicateBlobWantedEventsDoNotDoubleUpload() async throws {
        let data = Data("attachment-bytes".utf8)
        let held = try docs.blobs.put(data)
        fake.blobPutDelay = 0.2

        model.handle(.blobWanted([held]), from: "host-1")
        model.handle(.blobWanted([held]), from: "host-1")

        let uploaded = await waitForBlobUploads(1)
        XCTAssertTrue(uploaded)
        try await Task.sleep(nanoseconds: 300_000_000)
        XCTAssertEqual(fake.blobPutRequests.count, 1)
    }

    func testSameBlobWantedByTwoHostsUploadsForEachHost() async throws {
        let data = Data("shared-attachment".utf8)
        let held = try docs.blobs.put(data)
        fake.blobPutDelay = 0.1

        // The same content hash can be wanted by two hosts at once. Dropping
        // the second one would leave that host waiting until its item fails.
        model.handle(.blobWanted([held]), from: "host-1")
        model.handle(.blobWanted([held]), from: "host-2")

        let uploaded = await waitForBlobUploads(2)
        XCTAssertTrue(uploaded, "each host must receive its own copy")
        XCTAssertEqual(fake.blobPutRequests.map(\.id), [held, held])
    }

    func testBlobWantedBurstUploadsSeriallyPerHost() async throws {
        var held: [String] = []
        for index in 0..<5 {
            held.append(try docs.blobs.put(Data("burst-\(index)".utf8)))
        }
        fake.blobPutDelay = 0.15

        model.handle(.blobWanted(held), from: "host-1")

        let uploaded = await waitForBlobUploads(held.count)
        XCTAssertTrue(uploaded)
        let idle = await waitForBlobUploadsIdle()
        XCTAssertTrue(idle)
        XCTAssertEqual(
            fake.blobPutMaxActive, 1,
            "one host's burst must not exceed the host's transfer cap"
        )
    }

    func testBlobWantedFailureAllowsALaterRetry() async throws {
        let data = Data("attachment-bytes".utf8)
        let held = try docs.blobs.put(data)
        fake.nextBlobError = .notConnected

        model.handle(.blobWanted([held]), from: "host-1")
        let attempted = await waitForBlobAttempts(1)
        XCTAssertTrue(attempted)

        // A failed upload clears its in-flight id; the next event (the
        // reconnect or sync path) retries. Wait for the clear so a busy main
        // actor under the full suite cannot decide the result.
        let cleared = await waitForBlobUploadsIdle()
        XCTAssertTrue(cleared, "a failed transfer must release its id")

        model.handle(.blobWanted([held]), from: "host-1")
        let uploaded = await waitForBlobUploads(1)
        XCTAssertTrue(uploaded)
        XCTAssertEqual(fake.blobPutRequests.map(\.id), [held])
    }

    /// Polls a main-actor condition until it holds or the timeout expires.
    /// Used for work delivered through the main queue, where XCTest
    /// expectations alone do not guarantee the model observed it.
    private func waitUntil(
        _ description: String,
        timeout: TimeInterval = 2,
        _ condition: @escaping @MainActor () -> Bool
    ) async {
        let deadline = Date().addingTimeInterval(timeout)
        while Date() < deadline {
            if condition() { return }
            try? await Task.sleep(nanoseconds: 10_000_000)
        }
        XCTAssertTrue(condition(), description)
    }

    private func waitForBlobUploads(
        _ count: Int,
        timeout: TimeInterval = 2
    ) async -> Bool {
        let deadline = Date().addingTimeInterval(timeout)
        while Date() < deadline {
            if fake.blobPutRequests.count >= count { return true }
            try? await Task.sleep(nanoseconds: 10_000_000)
        }
        return false
    }

    private func waitForBlobUploadsIdle(
        timeout: TimeInterval = 2
    ) async -> Bool {
        let deadline = Date().addingTimeInterval(timeout)
        while Date() < deadline {
            if model.blobUploadsInFlightCount == 0 { return true }
            try? await Task.sleep(nanoseconds: 10_000_000)
        }
        return model.blobUploadsInFlightCount == 0
    }

    private func waitForBlobAttempts(
        _ count: Int,
        timeout: TimeInterval = 2
    ) async -> Bool {
        let deadline = Date().addingTimeInterval(timeout)
        while Date() < deadline {
            if fake.blobPutAttempts.count >= count { return true }
            try? await Task.sleep(nanoseconds: 10_000_000)
        }
        return false
    }

    /// With a warm index, connection-ready queued flush and live reset events
    /// must not materialize chats that have no pending local writes.
    func testWarmIndexSkipsUnrelatedChatsOnFlushAndResetAndPersistsRecentOpens() async throws {
        let dir = FileManager.default.temporaryDirectory
            .appendingPathComponent("jijm-appmodel-idx-\(UUID().uuidString)", isDirectory: true)
        try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        addTeardownBlock { try? FileManager.default.removeItem(at: dir) }

        let cacheURL = dir.appendingPathComponent("cache.json")
        let cache = LocalCache(url: cacheURL, debounce: 0)

        let seed = try LocalDocs(directory: dir, now: { [unowned self] in self.millis(self.now) })
        try seed.upsertChat(id: "idle-1", title: "Idle 1", createdAt: 1, updatedAt: 10)
        try seed.upsertChat(id: "idle-2", title: "Idle 2", createdAt: 2, updatedAt: 20)
        try seed.upsertChat(id: "queued-1", title: "Queued 1", createdAt: 3, updatedAt: 30)
        _ = try seed.appendChatItem("idle-1", kind: "assistant", author: "aaaaaaaaaaaaaaaa", text: "hi")
        _ = try seed.appendChatItem("idle-2", kind: "assistant", author: "aaaaaaaaaaaaaaaa", text: "yo")
        _ = try seed.appendChatItem("queued-1", kind: "user", author: seed.deviceID, text: "offline msg")
        try seed.close()

        let lazyDocs = try LocalDocs(
            directory: dir,
            now: { [unowned self] in self.millis(self.now) },
            loadChatsOnOpen: false
        )
        defer { try? lazyDocs.close() }
        let client = FakeJijmClient()
        let testModel = AppModel(
            client: client,
            now: { [unowned self] in self.now },
            calendar: calendar,
            docs: lazyDocs,
            cache: cache
        )

        XCTAssertEqual(lazyDocs.loadedChatCount, 0)
        XCTAssertEqual(lazyDocs.diskChatReadCount, 0)

        // Connection ready triggers unscoped flushQueuedMessages(chatIDs: nil)
        testModel.handle(.state(.ready))
        await testModel.awaitPendingFlush()

        XCTAssertEqual(testModel.lastFlushScannedChatIDs, ["queued-1"])
        XCTAssertEqual(client.sent.map(\.text), ["offline msg"])
        XCTAssertTrue(client.sent.allSatisfy { $0.itemID == nil })
        XCTAssertEqual(lazyDocs.loadedChatIDs, [], "a flush reads the outbox, not chat transcripts")

        // applyChat for idle-1 with no pending_local must NOT load idle-1 on main thread
        testModel.handle(.chat(ChatEventPayload(
            chatID: "idle-1",
            version: 1,
            items: [ChatItemPayload(id: "r1", kind: "assistant", text: "live")]
        )))
        XCTAssertFalse(
            lazyDocs.loadedChatIDs.contains("idle-1"),
            "queuedLocalMessages must short-circuit via index without loading idle-1"
        )

        // Opening a chat records it in recentChatIDs and persists to LocalCache
        await testModel.openChat("idle-2")
        cache.flush()
        let saved = try XCTUnwrap(cache.load())
        XCTAssertEqual(saved.recentChatIDs.first, "idle-2")
    }

    /// When a chat is queued offline, `pendingSendChatIDs` is flushed to disk
    /// immediately and pruned once the host executes the item.
    func testOfflineSendRegistersAndPrunesPendingSendChatIDs() async throws {
        let dir = FileManager.default.temporaryDirectory
            .appendingPathComponent("jijm-appmodel-pending-\(UUID().uuidString)", isDirectory: true)
        try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        addTeardownBlock { try? FileManager.default.removeItem(at: dir) }

        let cacheURL = dir.appendingPathComponent("cache.json")
        let cache = LocalCache(url: cacheURL, debounce: 60) // huge debounce proves synchronous flush!

        let lazyDocs = try LocalDocs(
            directory: dir,
            now: { [unowned self] in self.millis(self.now) },
            loadChatsOnOpen: false
        )
        defer { try? lazyDocs.close() }
        try lazyDocs.upsertChat(id: "c1", title: "C1", createdAt: 1, updatedAt: 1)

        let client = FakeJijmClient()
        let testModel = AppModel(
            client: client,
            now: { [unowned self] in self.now },
            calendar: calendar,
            docs: lazyDocs,
            cache: cache
        )

        let queued = await testModel.send("offline note", chatID: "c1")
        XCTAssertTrue(queued)
        // Must already be on disk despite 60s debounce!
        XCTAssertEqual(cache.load()?.pendingSendChatIDs, ["c1"])

        // Simulate host executing the item, then run flushQueuedMessages
        let storedItem = try XCTUnwrap(try lazyDocs.loadChatItems("c1").first)
        try lazyDocs.setChatItemExec("c1", itemID: storedItem.id, state: "done")

        testModel.handle(.state(.ready))
        await testModel.awaitPendingFlush()
        cache.flush()

        XCTAssertNil(
            cache.load()?.pendingSendChatIDs,
            "once no exec==nil items remain, chat must be pruned from pendingSendChatIDs"
        )
    }

    /// Non-blocking view reads never trigger synchronous disk I/O; `prewarmThread`
    /// decodes, maps and folds `ThreadRow`s off the main actor and publishes a
    /// ready memoized projection.
    func testAsyncThreadLoadNeverBlocksNonBlockingReadsAndPublishesMemoizedRows() async throws {
        let dir = FileManager.default.temporaryDirectory
            .appendingPathComponent("jijm-appmodel-async-\(UUID().uuidString)", isDirectory: true)
        try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        addTeardownBlock { try? FileManager.default.removeItem(at: dir) }

        let seed = try LocalDocs(directory: dir, now: { [unowned self] in self.millis(self.now) })
        try seed.upsertChat(id: "big-chat", title: "Big", createdAt: 1, updatedAt: 10)
        _ = try seed.appendChatItem("big-chat", kind: "user", text: "question")
        _ = try seed.appendChatItem("big-chat", kind: "tool", text: "", fields: ["tool_name": .string("read")])
        _ = try seed.appendChatItem("big-chat", kind: "tool", text: "", fields: ["tool_name": .string("grep")])
        _ = try seed.appendChatItem("big-chat", kind: "assistant", text: "answer")
        try seed.close()

        let lazyDocs = try LocalDocs(
            directory: dir,
            now: { [unowned self] in self.millis(self.now) },
            loadChatsOnOpen: false
        )
        defer { try? lazyDocs.close() }
        let testModel = AppModel(
            client: FakeJijmClient(),
            now: { [unowned self] in self.now },
            calendar: calendar,
            docs: lazyDocs
        )

        // Non-blocking reads must NOT touch disk
        XCTAssertTrue(testModel.loadedMessages(for: "big-chat").isEmpty)
        XCTAssertTrue(testModel.loadedThreadRows(for: "big-chat").isEmpty)
        XCTAssertFalse(testModel.loadedChatTurnRunning("big-chat"))
        XCTAssertEqual(lazyDocs.loadedChatCount, 0)
        XCTAssertEqual(lazyDocs.diskChatReadCount, 0)

        testModel.prewarmThread("big-chat")
        XCTAssertTrue(testModel.isThreadPrewarming("big-chat"))

        let deadline = Date().addingTimeInterval(2)
        while Date() < deadline && !testModel.isThreadLoaded("big-chat") {
            try? await Task.sleep(nanoseconds: 10_000_000)
        }
        XCTAssertTrue(testModel.isThreadLoaded("big-chat"))
        XCTAssertFalse(testModel.isThreadPrewarming("big-chat"))

        let buildsBeforeRead = testModel.threadProjectionBuilds["big-chat"] ?? 0
        let rows = testModel.loadedThreadRows(for: "big-chat")
        XCTAssertEqual(rows.count, 3, "user + folded 2-tool group + assistant")
        XCTAssertEqual(
            testModel.threadProjectionBuilds["big-chat"],
            buildsBeforeRead,
            "off-actor projection must be reused directly on main actor without rebuilding"
        )
    }

    func testParseBtwCommandVariants() {
        XCTAssertEqual(AppModel.parseBtwCommand("hello").matched, false)
        XCTAssertEqual(AppModel.parseBtwCommand("/btws foo").matched, false)

        let bare = AppModel.parseBtwCommand("/btw")
        XCTAssertTrue(bare.matched)
        XCTAssertEqual(bare.question, "")

        let spaced = AppModel.parseBtwCommand("  /btw   why did it fail?  ")
        XCTAssertTrue(spaced.matched)
        XCTAssertEqual(spaced.question, "why did it fail?")

        let multiline = AppModel.parseBtwCommand("/btw\ncheck line 42")
        XCTAssertTrue(multiline.matched)
        XCTAssertEqual(multiline.question, "check line 42")
    }

    func testSendBtwRoutesToBtwAndSupportsInterruptAndClose() async {
        model.handle(.state(.ready))
        model.handle(.chats(ChatsEventPayload(chats: [
            ChatSummaryPayload(id: "c1", title: "Chat", updatedMS: 1)
        ])))

        let sent = await model.send("/btw what changed?", chatID: "c1")
        XCTAssertTrue(sent)
        XCTAssertEqual(fake.btwSent.count, 1)
        XCTAssertEqual(fake.btwSent.first?.chatID, "c1")
        XCTAssertEqual(fake.btwSent.first?.text, "what changed?")
        XCTAssertTrue(fake.sent.isEmpty)

        model.handle(.chatBtw(ChatBtwStatePayload(
            chatID: "c1",
            version: 1,
            open: true,
            working: true,
            turns: [ChatBtwTurnPayload(id: "t1", question: "what changed?", working: true)]
        )))
        XCTAssertEqual(model.chatBtw(for: "c1")?.open, true)
        XCTAssertEqual(model.chatBtw(for: "c1")?.working, true)

        await model.interruptChatBtw(chatID: "c1")
        XCTAssertEqual(fake.interruptedBtwChatIDs, ["c1"])

        await model.closeChatBtw(chatID: "c1")
        XCTAssertEqual(fake.closedBtwChatIDs, ["c1"])
        XCTAssertNil(model.chatBtw(for: "c1"))
    }

    func testMultiHostShellStatesStayIsolated() async throws {
        let fleet = await makeBotRenamePool()
        let poolModel = AppModel(pool: fleet.pool, docs: docs)

        await poolModel.selectToolHost(fleet.studio.hostKey)
        poolModel.handle(.shell(ShellTextPayload(
            state: "connected", status: "运行中", host: "Studio", text: "studio-out"
        )), from: fleet.studio.hostKey)
        poolModel.handle(.shell(ShellTextPayload(
            state: "connected", status: "运行中", host: "VPS", text: "vps-out"
        )), from: fleet.vps.hostKey)

        XCTAssertEqual(poolModel.shellText, "studio-out")
        XCTAssertEqual(poolModel.shellStatus?.host, "Studio")

        await poolModel.selectToolHost(fleet.vps.hostKey)
        XCTAssertEqual(poolModel.shellText, "vps-out")
        XCTAssertEqual(poolModel.shellStatus?.host, "VPS")

        await poolModel.selectToolHost(fleet.studio.hostKey)
        XCTAssertEqual(poolModel.shellText, "studio-out")
    }

    func testChatFileDirectRPCAndFallbackAndFailedImageRetryState() async throws {
        model.handle(.state(.ready))
        model.handle(.projects(ProjectsEventPayload(projects: [
            ProjectSummaryPayload(id: "p1", name: "Work", path: "/srv/proj")
        ])))

        // 1. Direct chat.file RPC
        fake.chatFileResult = ChatFilePayload(path: "/etc/hosts", size: 20, text: "127.0.0.1 localhost\n")
        let direct = try await model.chatFile(chatID: "chat-a", projectID: "p1", path: "/etc/hosts")
        XCTAssertEqual(fake.chatFileRequests.count, 1)
        XCTAssertEqual(fake.chatFileRequests[0].chatID, "chat-a")
        XCTAssertEqual(fake.chatFileRequests[0].path, "/etc/hosts")
        XCTAssertEqual(direct.text, "127.0.0.1 localhost\n")

        // 2. Fallback when older host returns `unsupported` -> filesRead / filesList / filesSearch
        fake.nextChatFileError = JijmClientError(code: "unsupported")
        fake.filesReadByPath["README.md"] = .success(FilesReadPayload(
            path: "README.md",
            size: 12,
            text: "# Fallback\n"
        ))
        let readFallback = try await model.chatFile(chatID: "chat-a", projectID: "p1", path: "/srv/proj/README.md")
        XCTAssertEqual(readFallback.text, "# Fallback\n")

        fake.nextChatFileError = JijmClientError(code: "unsupported")
        fake.filesListByDir["docs"] = .success(FilesListPayload(
            path: "docs",
            entries: [FileEntryPayload(name: "api.md", path: "docs/api.md", size: 88)]
        ))
        let dirFallback = try await model.chatFile(chatID: "chat-a", projectID: "p1", path: "docs", isDirectory: true)
        XCTAssertTrue(dirFallback.dir)
        XCTAssertEqual(dirFallback.entries.first?.path, "docs/api.md")

        // Suffix fallback with single match
        fake.nextChatFileError = JijmClientError(code: "unsupported")
        fake.filesReadByPath["api.md"] = .failure(JijmClientError(code: "not_found", message: "文件不存在"))
        fake.filesListByDir["api.md"] = .failure(JijmClientError(code: "not_dir", message: "not a directory"))
        fake.filesSearchResult = FilesSearchPayload(paths: ["docs/api.md", "other_api.md"])
        fake.filesReadByPath["docs/api.md"] = .success(FilesReadPayload(path: "docs/api.md", size: 10, text: "# API\n"))
        let searchFallback = try await model.chatFile(chatID: "chat-a", projectID: "p1", path: "api.md")
        XCTAssertEqual(searchFallback.path, "docs/api.md")
        XCTAssertEqual(searchFallback.text, "# API\n")
        XCTAssertTrue(searchFallback.notice.contains("docs/api.md"))

        // Suffix fallback with multiple matches returns candidates
        fake.nextChatFileError = JijmClientError(code: "unsupported")
        fake.filesReadByPath["dup.go"] = .failure(JijmClientError(code: "not_found", message: "文件不存在"))
        fake.filesListByDir["dup.go"] = .failure(JijmClientError(code: "not_dir", message: "not a directory"))
        fake.filesSearchResult = FilesSearchPayload(paths: ["a/dup.go", "b/dup.go"])
        let multiFallback = try await model.chatFile(chatID: "chat-a", projectID: "p1", path: "dup.go")
        XCTAssertEqual(multiFallback.candidates, ["a/dup.go", "b/dup.go"])

        // Out-of-project path refused when falling back on legacy host
        fake.nextChatFileError = JijmClientError(code: "unsupported")
        do {
            _ = try await model.chatFile(chatID: "chat-a", projectID: "p1", path: "~/secret.txt")
            XCTFail("outside-project fallback must fail cleanly")
        } catch let error as JijmClientError {
            XCTAssertEqual(error.code, "unsupported")
        }

        // 3. FilesReadPayload image_media_type + base64 image_data decoding
        let jsonData = """
        {"path":"shot.png","size":42,"binary":true,"image_media_type":"image/png","image_data":"AQIDBA=="}
        """.data(using: .utf8)!
        let decodedRead = try JSONDecoder().decode(FilesReadPayload.self, from: jsonData)
        XCTAssertEqual(decodedRead.imageMediaType, "image/png")
        XCTAssertEqual(decodedRead.imageData, Data([1, 2, 3, 4]))
        XCTAssertTrue(decodedRead.binary)

        // 4. chatImagesFailed records failure and clears on retry success
        let imgKey = AppModel.chatImageKey(chatID: "chat-a", itemID: "item-1", index: 0)
        fake.nextChatImageError = JijmClientError.timeout
        await model.loadChatImage(chatID: "chat-a", itemID: "item-1", index: 0)
        XCTAssertTrue(model.chatImagesFailed.contains(imgKey))

        fake.chatImageResult = ChatImagePayload(mediaType: "image/png", width: 2, height: 2, data: Data([9, 8, 7]))
        await model.loadChatImage(chatID: "chat-a", itemID: "item-1", index: 0)
        XCTAssertFalse(model.chatImagesFailed.contains(imgKey))
        XCTAssertEqual(model.chatImages[imgKey], Data([9, 8, 7]))
    }

    func testPhoneActivityGroupsNeedsUpdatesAndRunning() async throws {
        model.handle(.chats(ChatsEventPayload(chats: [
            ChatSummaryPayload(id: "answer", projectID: "a", updatedMS: 10, needsApproval: true, needsAnswer: true, unread: true),
            ChatSummaryPayload(id: "running", projectID: "a", updatedMS: 50, status: "running"),
            ChatSummaryPayload(id: "bot", projectID: "a", updatedMS: 60, unread: true, role: "bot"),
            ChatSummaryPayload(id: "work", projectID: "b", updatedMS: 40, unread: true, role: "work"),
            ChatSummaryPayload(id: "approve", projectID: "b", updatedMS: 20, needsApproval: true),
            ChatSummaryPayload(id: "archived", projectID: "b", updatedMS: 30, unread: true)
        ])))
        model.setChatArchived(id: "archived", archived: true)
        let activity = model.phoneActivity
        XCTAssertEqual(activity.needsYou.map(\.id), ["approve", "answer"])
        XCTAssertEqual(activity.updates.map(\.id), ["bot", "work"])
        XCTAssertEqual(activity.running.map(\.id), ["running"])
        XCTAssertEqual(activity.needsCount, 2)
        XCTAssertEqual(activity.needsYou.map(\.mark), [.warning, .danger])
        XCTAssertEqual(activity.updates.map(\.mark), [.update, .update])

        await model.markChatRead("answer")
        XCTAssertEqual(model.phoneActivity.needsYou.map(\.id), ["approve", "answer"])
        await model.markChatRead("work")
        XCTAssertEqual(model.phoneActivity.updates.map(\.id), ["bot"])

        await model.markAllActivitySeen()
        XCTAssertTrue(model.phoneActivity.updates.isEmpty)
        XCTAssertEqual(model.phoneActivity.needsYou.map(\.id), ["approve", "answer"])
        XCTAssertEqual(model.phoneActivity.running.map(\.id), ["running"])
        XCTAssertTrue(fake.markedReadChats.contains("bot"))
        XCTAssertTrue(fake.markedReadChats.contains("work"))

        model.handle(.chats(ChatsEventPayload(chats: [ChatSummaryPayload(id: "answer"), ChatSummaryPayload(id: "approve")])))
        XCTAssertTrue(model.phoneActivity.isEmpty)
    }

    func testArchiveBlockerAndUndo() async throws {
        model.handle(.chats(ChatsEventPayload(chats: [
            ChatSummaryPayload(id: "idle", title: "发布检查", projectID: "a", updatedMS: 30),
            ChatSummaryPayload(id: "running", title: "登录回归", projectID: "a", updatedMS: 40, status: "running"),
            ChatSummaryPayload(id: "bot", title: "Bot", projectID: "a", updatedMS: 50, role: "bot"),
            ChatSummaryPayload(id: "asking", title: "接口重构", projectID: "a", updatedMS: 20, needsApproval: true, needsAnswer: true)
        ])))
        XCTAssertNil(model.chatArchiveBlocker(id: "running"))
        XCTAssertEqual(model.chatArchiveStatus(id: "running"), "运行中")
        XCTAssertEqual(model.chatArchiveBlocker(id: "bot"), "Bot 对话不能归档")
        XCTAssertNil(model.chatArchiveBlocker(id: "asking"))
        XCTAssertEqual(model.chatArchiveStatus(id: "asking"), "等待回答")
        XCTAssertNil(model.chatArchiveBlocker(id: "idle"))
        XCTAssertNil(model.chatArchiveStatus(id: "idle"))

        // A busy chat keeps its status beside 归档 but still archives; the
        // undo puts it back like any other row.
        XCTAssertTrue(model.archiveChat(id: "running"))
        XCTAssertGreaterThan(model.chat(id: "running")?.archivedAt ?? 0, 0)
        XCTAssertEqual(model.undoText, "已归档「登录回归」")
        XCTAssertFalse(visibleRowIDs().contains("running"))
        model.runUndo()
        XCTAssertEqual(model.chat(id: "running")?.archivedAt, 0)
        XCTAssertNil(model.undoText)

        // Archiving names the chat it hid, and the undo puts the row back.
        XCTAssertTrue(model.archiveChat(id: "idle"))
        XCTAssertGreaterThan(model.chat(id: "idle")?.archivedAt ?? 0, 0)
        XCTAssertEqual(model.undoText, "已归档「发布检查」")
        XCTAssertFalse(visibleRowIDs().contains("idle"))

        model.runUndo()
        XCTAssertEqual(model.chat(id: "idle")?.archivedAt, 0)
        XCTAssertNil(model.undoText)
        XCTAssertTrue(visibleRowIDs().contains("idle"))
    }

    /// The ids the chat list shows: every row that is not archived.
    private func visibleRowIDs() -> [String] {
        model.chats.filter { $0.archivedAt == 0 }.map(\.id)
    }

    /// The host owns the archive state: its stamp arrives with the archived row
    /// itself, so the phone's archive page is the same list the desktop's is,
    /// and a row the person archived on the Mac is there to restore on the
    /// phone without ever having been archived here.
    func testHostArchiveStampTravelsWithTheArchivedRow() async throws {
        model.handle(.chats(ChatsEventPayload(chats: [
            ChatSummaryPayload(id: "active", title: "进行中", projectID: "a", updatedMS: 20, archivedAt: 0),
            ChatSummaryPayload(id: "hidden", title: "已归档", projectID: "a", updatedMS: 30, archivedAt: 1_700_000_000_000)
        ])))
        XCTAssertEqual(model.chat(id: "hidden")?.archivedAt, 1_700_000_000_000)
        XCTAssertFalse(visibleRowIDs().contains("hidden"))
        XCTAssertEqual(docs.workspaceSnapshot().chats["hidden"]?.archivedAt, 1_700_000_000_000)

        // Restoring on the Mac clears the stamp, and the phone follows it back
        // into the list instead of keeping a private archive forever.
        model.handle(.chats(ChatsEventPayload(chats: [
            ChatSummaryPayload(id: "active", title: "进行中", projectID: "a", updatedMS: 20, archivedAt: 0),
            ChatSummaryPayload(id: "hidden", title: "已归档", projectID: "a", updatedMS: 30, archivedAt: 0)
        ])))
        XCTAssertEqual(model.chat(id: "hidden")?.archivedAt, 0)
        XCTAssertTrue(visibleRowIDs().contains("hidden"))
        XCTAssertEqual(docs.workspaceSnapshot().chats["hidden"]?.archivedAt ?? 0, 0)
    }

    /// A host that predates the field still hides its archived chats, and the
    /// rows this phone archived stay its own.
    func testArchiveWithoutTheHostFieldKeepsThePhonesOwnRow() async throws {
        model.handle(.chats(ChatsEventPayload(chats: [
            ChatSummaryPayload(id: "mine", title: "我的", projectID: "a", updatedMS: 10),
            ChatSummaryPayload(id: "other", title: "别的", projectID: "a", updatedMS: 20)
        ])))
        XCTAssertTrue(model.archiveChat(id: "mine"))
        try? await Task.sleep(nanoseconds: 50_000_000)

        model.handle(.chats(ChatsEventPayload(chats: [
            ChatSummaryPayload(id: "other", title: "别的", projectID: "a", updatedMS: 20)
        ])))
        XCTAssertGreaterThan(model.chat(id: "mine")?.archivedAt ?? 0, 0)
        XCTAssertFalse(visibleRowIDs().contains("mine"))
    }

    func testArchiveOnThePhoneReachesTheHost() async throws {
        model.handle(.chats(ChatsEventPayload(chats: [
            ChatSummaryPayload(id: "idle", title: "发布检查", projectID: "a", updatedMS: 30, archivedAt: 0)
        ])))
        XCTAssertTrue(model.archiveChat(id: "idle"))
        try? await Task.sleep(nanoseconds: 50_000_000)

        XCTAssertEqual(fake.presentations.count, 1)
        XCTAssertEqual(fake.presentations.first?.chatID, "idle")
        XCTAssertEqual(fake.presentations.first?.archived, true)
        XCTAssertNil(fake.presentations.first?.title)
        // The local copy is what the list shows until the host's own frame
        // arrives, so the row leaves the list immediately and the undo works.
        XCTAssertGreaterThan(model.chat(id: "idle")?.archivedAt ?? 0, 0)
        XCTAssertGreaterThan(docs.workspaceSnapshot().chats["idle"]?.archivedAt ?? 0, 0)
    }

    /// A host that refuses — its own turn started meanwhile, a worker run went
    /// live — puts the row back and says so, instead of leaving the phone on a
    /// state the desktop does not have.
    func testRefusedArchivePutsTheRowBack() async throws {
        model.handle(.chats(ChatsEventPayload(chats: [
            ChatSummaryPayload(id: "idle", title: "发布检查", projectID: "a", updatedMS: 30, archivedAt: 0)
        ])))
        fake.nextPresentationError = JijmClientError(code: "chat_refused", message: "the chat is running")
        XCTAssertTrue(model.archiveChat(id: "idle"))
        try? await Task.sleep(nanoseconds: 50_000_000)

        XCTAssertEqual(model.chat(id: "idle")?.archivedAt, 0)
        XCTAssertEqual(model.notice, "电脑没有归档这条对话")
        XCTAssertNil(model.undoText)
        XCTAssertTrue(visibleRowIDs().contains("idle"))
        XCTAssertEqual(docs.workspaceSnapshot().chats["idle"]?.archivedAt ?? 0, 0)
    }

    /// Offline the host never hears the change, so the row goes back instead of
    /// hiding a chat the Mac still shows.
    func testOfflineArchivePutsTheRowBack() async throws {
        model.handle(.chats(ChatsEventPayload(chats: [
            ChatSummaryPayload(id: "idle", title: "发布检查", projectID: "a", updatedMS: 30, archivedAt: 0)
        ])))
        fake.nextPresentationError = .notConnected
        XCTAssertTrue(model.archiveChat(id: "idle"))
        try? await Task.sleep(nanoseconds: 50_000_000)

        XCTAssertEqual(model.chat(id: "idle")?.archivedAt, 0)
        XCTAssertEqual(model.notice, "还没连上电脑，无法同步这次修改")
        XCTAssertTrue(visibleRowIDs().contains("idle"))
    }

    func testRenameOnThePhoneReachesTheHostAndRevertsWhenRefused() async throws {
        model.handle(.chats(ChatsEventPayload(chats: [
            ChatSummaryPayload(id: "c1", title: "旧名", projectID: "a", updatedMS: 10, archivedAt: 0)
        ])))
        model.renameChat(id: "c1", title: " 发布检查 ")
        try? await Task.sleep(nanoseconds: 50_000_000)

        XCTAssertEqual(model.chat(id: "c1")?.title, "发布检查")
        XCTAssertEqual(fake.presentations.count, 1)
        XCTAssertEqual(fake.presentations.first?.title, "发布检查")
        XCTAssertNil(fake.presentations.first?.archived)

        fake.nextPresentationError = JijmClientError(code: "chat_refused")
        model.renameChat(id: "c1", title: "另一个名字")
        try? await Task.sleep(nanoseconds: 50_000_000)
        XCTAssertEqual(model.chat(id: "c1")?.title, "发布检查")
        XCTAssertEqual(model.notice, "电脑没有改名")
    }

    func testPhoneActivityTracksReplyAttentionUntilHandled() async throws {
        let suite = UUID().uuidString
        let defaults = try XCTUnwrap(UserDefaults(suiteName: suite))
        defer { defaults.removePersistentDomain(forName: suite) }
        let phone = AppModel(client: fake, docs: docs, defaults: defaults)
        func push(_ item: String, kind: String) throws {
            let json = #"{"chats":[{"id":"review","unread":false,"reply_attention":{"item_id":"\#(item)","kind":"\#(kind)","summary":"完成"}}]}"#
            phone.handle(.chats(try JSONDecoder().decode(ChatsEventPayload.self, from: Data(json.utf8))))
        }
        try push("first", kind: "review")
        XCTAssertEqual(phone.phoneActivity.needsYou.first?.chat.attentionLabel, "待验收")
        XCTAssertEqual(phone.phoneActivity.needsYou.first?.mark, .warning)
        phone.resolveReply(try XCTUnwrap(phone.chat(id: "review")))
        try push("first", kind: "review")
        XCTAssertTrue(phone.phoneActivity.isEmpty)
        try push("second", kind: "blocked")
        XCTAssertEqual(phone.phoneActivity.needsYou.first?.chat.attentionLabel, "待处理")
        let sent = await phone.send("已处理", chatID: "review")
        XCTAssertTrue(sent)
        XCTAssertTrue(phone.phoneActivity.isEmpty)
    }

    func testHostUnreadStateDrivesUnreadDotAndClearsAcrossDevices() async throws {
        let unreadModel = AppModel(
            client: fake,
            now: { [unowned self] in self.now },
            calendar: calendar,
            docs: docs
        )

        func sendChats(_ items: [(id: String, status: String, unread: Bool)]) {
            let payload = items.map { item in
                ChatSummaryPayload(
                    id: item.id,
                    title: item.id,
                    projectID: "p1",
                    projectName: "jijm",
                    updatedMS: millis(now),
                    preview: "",
                    status: item.status,
                    unread: item.unread
                )
            }
            unreadModel.handle(.chats(ChatsEventPayload(version: 1, chats: payload)))
        }

        // Host unread bit drives the blue dot directly even without an earlier
        // running frame (covers turns that finished while the phone was offline).
        sendChats([
            ("c-read", "done", false),
            ("c-unread-a", "done", true),
            ("c-unread-b", "idle", true),
        ])
        XCTAssertFalse(unreadModel.isChatUnread("c-read"))
        XCTAssertTrue(unreadModel.isChatUnread("c-unread-a"))
        XCTAssertTrue(unreadModel.isChatUnread("c-unread-b"))

        // Explicit open clears locally and notifies the host.
        await unreadModel.openChat("c-unread-a")
        XCTAssertFalse(unreadModel.isChatUnread("c-unread-a"))
        XCTAssertTrue(unreadModel.isChatUnread("c-unread-b"))
        XCTAssertEqual(fake.markedReadChats, ["c-unread-a"])

        // When another GUI reads c-unread-b on the host, the host pushes
        // unread: false and the phone clears its blue dot too.
        sendChats([
            ("c-read", "done", false),
            ("c-unread-a", "done", false),
            ("c-unread-b", "idle", false),
        ])
        XCTAssertFalse(unreadModel.isChatUnread("c-unread-b"))
    }

    func testPassiveOpenAndForegroundReturnDoNotClearUnread() async throws {
        let unreadModel = AppModel(
            client: fake,
            now: { [unowned self] in self.now },
            calendar: calendar,
            docs: docs
        )

        func sendChat(status: String, unread: Bool) {
            unreadModel.handle(.chats(ChatsEventPayload(version: 1, chats: [
                ChatSummaryPayload(
                    id: "chat-a",
                    title: "A",
                    projectID: "p1",
                    projectName: "jijm",
                    updatedMS: millis(now),
                    status: status,
                    unread: unread
                )
            ])))
        }

        // Passive iPad startup open leaves the blue dot intact.
        sendChat(status: "done", unread: true)
        await unreadModel.openChat("chat-a", markRead: false)
        XCTAssertTrue(unreadModel.isChatUnread("chat-a"))
        XCTAssertTrue(fake.markedReadChats.isEmpty)

        // Returning from background without explicit interaction does not clear unread.
        unreadModel.setAppActive(false)
        unreadModel.setAppActive(true)
        XCTAssertTrue(unreadModel.isChatUnread("chat-a"))
        XCTAssertTrue(fake.markedReadChats.isEmpty)

        // Explicit interaction clears once and sends chat.mark_read to the host.
        await unreadModel.markChatRead("chat-a")
        XCTAssertFalse(unreadModel.isChatUnread("chat-a"))
        XCTAssertEqual(fake.markedReadChats, ["chat-a"])

        // Repeated interaction on an already-read chat sends no extra RPC.
        await unreadModel.markChatRead("chat-a")
        XCTAssertEqual(fake.markedReadChats, ["chat-a"])
    }

    func testArchiveAndDeleteClearUnread() {
        let unreadModel = AppModel(
            client: fake,
            now: { [unowned self] in self.now },
            calendar: calendar,
            docs: docs
        )

        unreadModel.handle(.chats(ChatsEventPayload(version: 1, chats: [
            ChatSummaryPayload(id: "c-arch", title: "Arch", projectID: "p1", projectName: "jijm", updatedMS: millis(now), status: "done", unread: true),
            ChatSummaryPayload(id: "c-del", title: "Del", projectID: "p1", projectName: "jijm", updatedMS: millis(now), status: "done", unread: true),
        ])))
        XCTAssertTrue(unreadModel.isChatUnread("c-arch"))
        XCTAssertTrue(unreadModel.isChatUnread("c-del"))

        unreadModel.setChatArchived(id: "c-arch", archived: true)
        XCTAssertFalse(unreadModel.isChatUnread("c-arch"))
        XCTAssertTrue(unreadModel.isChatUnread("c-del"))

        XCTAssertTrue(unreadModel.deleteChat(id: "c-del"))
        XCTAssertFalse(unreadModel.isChatUnread("c-del"))
    }

    func testOpenChatOfflineDoesNotPopNotice() async {
        handleOneChat()
        fake.nextOpenChatError = JijmClientError(code: "not_connected", message: "尚未连接")
        await model.openChat("chat-a")
        XCTAssertNil(model.notice)
    }

    func testNewChatOfflineCreatesLocalPendingChatAndSyncsOnReconnect() async {
        XCTAssertFalse(model.connection.isReady)

        let localID = await model.newChat(projectID: "proj-1")
        XCTAssertNotNil(localID)
        XCTAssertTrue(localID?.hasPrefix(AppModel.localPendingChatPrefix) == true)
        XCTAssertNil(model.notice)

        guard let localID else { return }
        XCTAssertTrue(model.chats.contains(where: { $0.id == localID }))
        XCTAssertTrue(model.canSend(chatID: localID, hasText: true, hasImages: false))

        await model.openChat(localID)
        XCTAssertNil(model.notice)

        let sent = await model.send("hello offline new chat", chatID: localID)
        XCTAssertTrue(sent)
        XCTAssertNil(model.notice)
        XCTAssertEqual(fake.sent.count, 0)

        fake.newChatID = "host-chat-99"
        model.handle(.state(.ready))
        await model.awaitPendingFlush()

        XCTAssertEqual(fake.newChatRequests, ["proj-1"])
        XCTAssertEqual(fake.sent.map(\.chatID), ["host-chat-99"])
        XCTAssertEqual(fake.sent.map(\.text), ["hello offline new chat"])
        XCTAssertEqual(model.migratedChatIDs[localID], "host-chat-99")
        XCTAssertEqual(model.currentChatID, "host-chat-99")
        XCTAssertFalse(model.chats.contains(where: { $0.id == localID }))
        XCTAssertTrue(model.chats.contains(where: { $0.id == "host-chat-99" }))
        // The promotion asks for the same client-chosen chat id that the
        // local pending row carried, so a retry after a lost response is
        // idempotent on the host.
        XCTAssertEqual(fake.newChatIDs.count, 1)
        let promotedClientID = fake.newChatIDs.first ?? ""
        XCTAssertEqual(promotedClientID, String(localID.dropFirst(AppModel.localPendingChatPrefix.count)))
        XCTAssertEqual(promotedClientID?.count, 8)
    }

    func testHostChatAdoptsMatchingLocalPendingChat() async {
        model.handle(.state(.ready))
        fake.newChatError = .timeout

        let localID = await model.newChat(projectID: "proj-1")
        XCTAssertTrue(localID?.hasPrefix(AppModel.localPendingChatPrefix) == true)
        guard let localID else { return }
        let requested = fake.newChatIDs.first ?? ""
        XCTAssertEqual(requested, String(localID.dropFirst(AppModel.localPendingChatPrefix.count)))
        await model.openChat(localID)
        XCTAssertEqual(model.currentChatID, localID)

        // The host created the chat with the client id even though the
        // response was lost. Its chats frame arrives before any retry send.
        model.handle(.chats(ChatsEventPayload(chats: [
            ChatSummaryPayload(
                id: requested ?? "", title: "chat 430", projectID: "proj-1",
                updatedMS: millis(now), status: "idle"
            ),
        ])))

        XCTAssertEqual(model.migratedChatIDs[localID], requested)
        XCTAssertEqual(model.currentChatID, requested)
        XCTAssertFalse(model.chats.contains(where: { $0.id == localID }))
        XCTAssertEqual(model.chats.filter { $0.id == requested }.count, 1)
    }

    func testNewChatRetryAfterLostResponseReusesClientChatID() async {
        model.handle(.state(.ready))
        fake.newChatError = .timeout

        let localID = await model.newChat(projectID: "proj-1")
        XCTAssertTrue(localID?.hasPrefix(AppModel.localPendingChatPrefix) == true)
        guard let localID else { return }
        XCTAssertEqual(fake.newChatIDs.count, 1)
        let requested = fake.newChatIDs[0]
        XCTAssertEqual(requested?.count, 8)
        XCTAssertEqual(requested, String(localID.dropFirst(AppModel.localPendingChatPrefix.count)))

        let sent = await model.send("hello", chatID: localID)
        XCTAssertTrue(sent)

        // The host kept the chat created by the failed call. It answers with
        // the same id when the promotion retries after reconnect.
        fake.newChatID = requested ?? ""
        model.handle(.state(.ready))
        await model.awaitPendingFlush()

        XCTAssertEqual(fake.newChatIDs.count, 2)
        XCTAssertEqual(fake.newChatIDs[0], fake.newChatIDs[1])
        XCTAssertEqual(model.migratedChatIDs[localID], requested)
        XCTAssertEqual(fake.sent.map(\.chatID), [requested ?? ""])
        XCTAssertFalse(model.chats.contains(where: { $0.id == localID }))
        XCTAssertEqual(model.chats.filter { $0.id == requested }.count, 1)
    }

    func testCanSendAndSendInAlreadyOpenedChatWhenOffline() async {
        model.handle(.state(.ready))
        model.handle(.chats(ChatsEventPayload(chats: [
            ChatSummaryPayload(
                id: "open-chat-1",
                title: "Open",
                projectID: "proj-1",
                projectName: "jijm",
                updatedMS: 1000,
                status: "idle"
            ),
        ])))
        await model.openChat("open-chat-1")
        model.handle(.state(.disconnected))

        XCTAssertTrue(model.canSend(chatID: "open-chat-1", hasText: true, hasImages: false))
        XCTAssertEqual(model.composerPlaceholder(chatID: "open-chat-1"), "离线 · 保存在本地")

        let sent = await model.send("queued while offline", chatID: "open-chat-1")
        XCTAssertTrue(sent)
        XCTAssertNil(model.notice)
    }
}

/// The chat view only follows an incoming thread while the reader is already
/// near the bottom or has just sent; otherwise it offers the new-message pill.
final class ThreadScrollTests: XCTestCase {
    func testFollowsWhenNearTheBottom() {
        XCTAssertTrue(ThreadScroll.shouldFollow(distanceFromBottom: 0, justSent: false, userPaused: false))
        XCTAssertTrue(ThreadScroll.shouldFollow(distanceFromBottom: 79, justSent: false, userPaused: false))
    }

    func testDoesNotFollowWhileReadingHistory() {
        XCTAssertFalse(ThreadScroll.shouldFollow(distanceFromBottom: 80, justSent: false, userPaused: false))
        XCTAssertFalse(ThreadScroll.shouldFollow(distanceFromBottom: 1200, justSent: false, userPaused: false))
    }

    func testDoesNotFollowWhileTheReaderDrags() {
        XCTAssertFalse(ThreadScroll.shouldFollow(distanceFromBottom: 0, justSent: false, userPaused: true))
        XCTAssertFalse(ThreadScroll.shouldFollow(distanceFromBottom: 60, justSent: false, userPaused: true))
    }

    func testAlwaysFollowsAfterSending() {
        XCTAssertTrue(ThreadScroll.shouldFollow(distanceFromBottom: 1200, justSent: true, userPaused: true))
    }
}

final class ChatPreviewTextTests: XCTestCase {
    func testMatchesHostPlainTextDigest() {
        let cases: [(String, String)] = [
            ("已查清楚，**这次的问题与 `kickplayer` 无关**，原因是缓存未刷新。",
             "已查清楚，这次的问题与 kickplayer 无关，原因是缓存未刷新。"),
            ("**bold** and _italic_ and ~~gone~~", "bold and italic and gone"),
            ("snake_case_name stays", "snake_case_name stays"),
            ("2 * 3 * 4", "2 * 3 * 4"),
            ("use `**not bold**` now", "use **not bold** now"),
            ("run `` `code` `` today", "run `code` today"),
            ("see [the docs](https://example.com/a_(b)) now", "see the docs now"),
            ("see [the docs][ref] now", "see the docs now"),
            ("![截图](shot.png) caption", "截图 caption"),
            ("open <https://example.com> now", "open https://example.com now"),
            ("<b>hi</b> there", "hi there"),
            ("\\*literal\\*", "*literal*"),
            ("## 结论 ##\n详细内容", "结论"),
            ("> **重点**", "重点"),
            ("- **one** item", "one item"),
            ("- [x] done", "done"),
            ("12. first item", "first item"),
            ("---\n**next**", "next"),
            ("```go\nfmt.Println(\"*raw*\")\n```", "fmt.Println(\"*raw*\")"),
            ("| Name | Value |\n|---|---|", "Name Value"),
            ("[ref]: https://example.com\nbody", "body"),
            ("\r\n\r\n  **first**  \r\nsecond", "first"),
            ("", ""),
        ]
        for (input, want) in cases {
            XCTAssertEqual(ChatPreviewText.normalize(input), want, "input: \(input)")
        }
    }

    func testCapsAt120Characters() {
        let long = String(repeating: "字", count: 130)
        XCTAssertEqual(ChatPreviewText.normalize(long).count, 120)
    }
}

final class JijmDeepLinkTests: XCTestCase {
    func testChatDeepLink() {
        XCTAssertEqual(JijmDeepLink.chatID(from: URL(string: "jijm://chat/bbbb0001")!), "bbbb0001")
        XCTAssertEqual(JijmDeepLink.chatID(from: URL(string: "jijm://chat/bbbb0001/")!), "bbbb0001")
        XCTAssertNil(JijmDeepLink.chatID(from: URL(string: "jijm://pair?x=1")!))
        XCTAssertNil(JijmDeepLink.chatID(from: URL(string: "https://chat/bbbb0001")!))
        XCTAssertNil(JijmDeepLink.chatID(from: URL(string: "jijm://chat/")!))
    }
}
