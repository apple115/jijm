import Foundation

/// Errors thrown by the file-backed document store.
enum DocStoreError: Error, LocalizedError {
    case emptyDirectory
    case invalidChatID(String)
    case wrongDocument(expected: String, got: String)
    case decodeSnapshot(String, Error)
    case decodeSnapshotAndBackup(String, Error)
    case corruptOpLog(path: String, line: Int, underlying: Error)

    var errorDescription: String? {
        switch self {
        case .emptyDirectory:
            return "doc: empty store directory"
        case .invalidChatID(let id):
            return "doc: invalid chat id \(id)"
        case .wrongDocument(let expected, let got):
            return "doc: expected document \(expected), got \(got)"
        case .decodeSnapshot(let name, let error):
            return "doc: decode \(name) snapshot: \(error)"
        case .decodeSnapshotAndBackup(let name, let error):
            return "doc: decode \(name) snapshot and backup: \(error)"
        case .corruptOpLog(let path, let line, let error):
            return "doc: read \(path) line \(line): \(error)"
        }
    }
}

/// One document directory: a snapshot plus a JSONL op log per document.
/// Snapshot writes are atomic and keep the previous snapshot as `.bak`.
struct DocStore {
    let directory: String

    init(directory: String) throws {
        guard !directory.isEmpty else { throw DocStoreError.emptyDirectory }
        try FileManager.default.createDirectory(
            atPath: directory,
            withIntermediateDirectories: true,
            attributes: [.posixPermissions: 0o700]
        )
        self.directory = directory
    }

    // MARK: - Workspace

    func saveWorkspace(_ workspace: WorkspaceDoc) throws {
        let data = try makeEncoder().encode(workspace.snapshot())
        let path = workspaceSnapshotPath
        try backupFile(path)
        try writeFileAtomic(path, data)
    }

    func loadWorkspace() throws -> WorkspaceDoc {
        let path = workspaceSnapshotPath
        var workspace = WorkspaceDoc(workspaceId: "", createdAt: 0)
        if let data = try readFileOrBackup(path) {
            do {
                workspace = try makeDecoder().decode(WorkspaceDoc.self, from: data)
            } catch {
                workspace = WorkspaceDoc(workspaceId: "", createdAt: 0)
                if let backup = readBackup(path),
                   let decoded = try? makeDecoder().decode(WorkspaceDoc.self, from: backup) {
                    workspace = decoded
                }
            }
        }
        for op in try readWorkspaceOps() {
            try workspace.apply(op)
        }
        return workspace
    }

    func appendWorkspaceOp(_ op: Op) throws {
        guard op.doc == "workspace" else {
            throw DocStoreError.wrongDocument(expected: "workspace", got: op.doc)
        }
        try appendOp(workspaceOpsPath, op)
    }

    func readWorkspaceOps() throws -> [Op] {
        try readOps(workspaceOpsPath)
    }

    func compactWorkspace(_ workspace: WorkspaceDoc) throws {
        try saveWorkspace(workspace)
        try writeOps(workspaceOpsPath, workspace.pendingOps())
    }

    // MARK: - Chat

    func saveChat(_ chat: ChatDoc) throws {
        guard validChatID(chat.chatId) else { throw DocStoreError.invalidChatID(chat.chatId) }
        let data = try makeEncoder().encode(chat.snapshot())
        let path = chatSnapshotPath(chat.chatId)
        try backupFile(path)
        try writeFileAtomic(path, data)
    }

    func loadChat(_ id: String) throws -> ChatDoc {
        guard validChatID(id) else { throw DocStoreError.invalidChatID(id) }
        let path = chatSnapshotPath(id)
        var chat = ChatDoc(chatId: id)
        if let data = try readFileOrBackup(path) {
            do {
                chat = try makeDecoder().decode(ChatDoc.self, from: data)
            } catch {
                chat = ChatDoc(chatId: id)
                if let backup = readBackup(path),
                   let decoded = try? makeDecoder().decode(ChatDoc.self, from: backup) {
                    chat = decoded
                }
            }
        }
        for op in try readChatOps(id) {
            try chat.apply(op)
        }
        return chat
    }

    func appendChatOp(_ id: String, _ op: Op) throws {
        guard validChatID(id) else { throw DocStoreError.invalidChatID(id) }
        let expected = "chat-\(id)"
        guard op.doc == expected else {
            throw DocStoreError.wrongDocument(expected: expected, got: op.doc)
        }
        try appendOp(chatOpsPath(id), op)
    }

    func readChatOps(_ id: String) throws -> [Op] {
        guard validChatID(id) else { throw DocStoreError.invalidChatID(id) }
        return try readOps(chatOpsPath(id))
    }

    func compactChat(_ chat: ChatDoc) throws {
        try saveChat(chat)
        try writeOps(chatOpsPath(chat.chatId), chat.pendingOps())
    }

    // MARK: - Paths

    private var workspaceSnapshotPath: String {
        path("workspace.snapshot.json")
    }

    private var workspaceOpsPath: String {
        path("workspace.ops.jsonl")
    }

    private func chatSnapshotPath(_ id: String) -> String {
        path("chat-\(id).snapshot.json")
    }

    private func chatOpsPath(_ id: String) -> String {
        path("chat-\(id).ops.jsonl")
    }

    private func path(_ name: String) -> String {
        URL(fileURLWithPath: directory).appendingPathComponent(name).path
    }

    private func validChatID(_ id: String) -> Bool {
        !id.isEmpty && id != "." && id != ".." &&
            !id.contains("/") && !id.contains("\\") && !id.contains("..")
    }

    // MARK: - JSON

    private func makeEncoder() -> JSONEncoder {
        let encoder = JSONEncoder()
        encoder.keyEncodingStrategy = .convertToSnakeCase
        encoder.outputFormatting = [.prettyPrinted, .sortedKeys]
        return encoder
    }

    private func makeOpEncoder() -> JSONEncoder {
        let encoder = JSONEncoder()
        encoder.keyEncodingStrategy = .convertToSnakeCase
        encoder.outputFormatting = [.sortedKeys]
        return encoder
    }

    private func makeDecoder() -> JSONDecoder {
        let decoder = JSONDecoder()
        decoder.keyDecodingStrategy = .convertFromSnakeCase
        return decoder
    }

    // MARK: - Files

    private func readFileOrBackup(_ path: String) throws -> Data? {
        if FileManager.default.fileExists(atPath: path) {
            return try Data(contentsOf: URL(fileURLWithPath: path))
        }
        let backupPath = path + ".bak"
        if FileManager.default.fileExists(atPath: backupPath) {
            return try Data(contentsOf: URL(fileURLWithPath: backupPath))
        }
        return nil
    }

    private func readBackup(_ path: String) -> Data? {
        let backupPath = path + ".bak"
        guard FileManager.default.fileExists(atPath: backupPath) else { return nil }
        return try? Data(contentsOf: URL(fileURLWithPath: backupPath))
    }

    private func backupFile(_ path: String) throws {
        guard FileManager.default.fileExists(atPath: path) else { return }
        let data = try Data(contentsOf: URL(fileURLWithPath: path))
        try writeFileAtomic(path + ".bak", data)
    }

    private func writeFileAtomic(_ path: String, _ data: Data) throws {
        try data.write(to: URL(fileURLWithPath: path), options: .atomic)
        try? FileManager.default.setAttributes([.posixPermissions: 0o600], ofItemAtPath: path)
    }

    private func appendOp(_ path: String, _ op: Op) throws {
        try repairOpLog(path)
        var data = try makeOpEncoder().encode(op)
        data.append(0x0A)
        if !FileManager.default.fileExists(atPath: path) {
            FileManager.default.createFile(
                atPath: path, contents: nil, attributes: [.posixPermissions: 0o600]
            )
        }
        let handle = try FileHandle(forWritingTo: URL(fileURLWithPath: path))
        defer { try? handle.close() }
        _ = try handle.seekToEnd()
        try handle.write(contentsOf: data)
        try handle.synchronize()
    }

    private func readOps(_ path: String) throws -> [Op] {
        guard FileManager.default.fileExists(atPath: path) else { return [] }
        let data = try Data(contentsOf: URL(fileURLWithPath: path))
        guard !data.isEmpty else { return [] }
        let endsWithNewline = data.last == 0x0A
        let lines = String(decoding: data, as: UTF8.self)
            .split(separator: "\n", omittingEmptySubsequences: false)
        var last = -1
        for index in stride(from: lines.count - 1, through: 0, by: -1) {
            if !lines[index].allSatisfy({ $0.isWhitespace }) {
                last = index
                break
            }
        }
        var ops: [Op] = []
        for (index, line) in lines.enumerated() {
            if line.allSatisfy({ $0.isWhitespace }) { continue }
            do {
                ops.append(try makeDecoder().decode(Op.self, from: Data(line.utf8)))
            } catch let error {
                if index == last && !endsWithNewline {
                    // A crash can leave a partial final line; the snapshot plus
                    // the earlier ops are still a consistent state.
                    continue
                }
                throw DocStoreError.corruptOpLog(path: path, line: index + 1, underlying: error)
            }
        }
        return ops
    }

    private func repairOpLog(_ path: String) throws {
        guard FileManager.default.fileExists(atPath: path) else { return }
        let data = try Data(contentsOf: URL(fileURLWithPath: path))
        if data.isEmpty || data.last == 0x0A { return }
        let keep: Int
        if let lastNewline = data.lastIndex(of: 0x0A) {
            keep = data.prefix(through: lastNewline).count
        } else {
            keep = 0
        }
        let handle = try FileHandle(forWritingTo: URL(fileURLWithPath: path))
        defer { try? handle.close() }
        try handle.truncate(atOffset: UInt64(keep))
        try handle.synchronize()
    }

    private func writeOps(_ path: String, _ ops: [Op]) throws {
        if ops.isEmpty {
            try truncateFile(path)
            return
        }
        var data = Data()
        let encoder = makeOpEncoder()
        for op in ops {
            data.append(try encoder.encode(op))
            data.append(0x0A)
        }
        try writeFileAtomic(path, data)
    }

    private func truncateFile(_ path: String) throws {
        try Data().write(to: URL(fileURLWithPath: path), options: .atomic)
        try? FileManager.default.setAttributes([.posixPermissions: 0o600], ofItemAtPath: path)
    }
}
