import Foundation

struct ChatFileLinkTarget: Identifiable, Equatable, Sendable {
    let id = UUID()
    let chatID: String
    let projectID: String?
    let path: String
    let line: Int?
    let anchor: String?
    let isDirectory: Bool
}

struct ChatImageLinkTarget: Identifiable, Equatable, Sendable {
    let id = UUID()
    let chatID: String
    let projectID: String?
    let path: String
    let name: String
}

enum ChatLinkTarget: Equatable, Sendable {
    case file(path: String, line: Int?, anchor: String?, isDirectory: Bool)
    case image(path: String, name: String)
    case headingAnchor(String)
    case external(URL)
    case ignored
}

enum ChatLinkDestination {
    static let imageExtensions: Set<String> = ["png", "jpg", "jpeg", "gif", "webp"]
    static let markdownExtensions: Set<String> = ["md", "markdown", "mdown", "mkd"]

    private static let externalSchemes: Set<String> = [
        "http", "https", "mailto", "tel", "sms", "jijm", "facetime", "maps"
    ]

    private static let anchorLinePattern = try! NSRegularExpression(
        pattern: #"^[Ll]?([1-9][0-9]*)(?:[Cc][0-9]+)?(?:-[Ll]?[1-9][0-9]*(?:[Cc][0-9]+)?)?$"#
    )

    private static let trailingLinePattern = try! NSRegularExpression(
        pattern: #"^(.*?):([1-9][0-9]*)(?::[1-9][0-9]*)?(?:-[1-9][0-9]*(?::[1-9][0-9]*)?)?$"#
    )

    static func isImagePath(_ path: String) -> Bool {
        let ext = (path as NSString).pathExtension.lowercased()
        return !ext.isEmpty && imageExtensions.contains(ext)
    }

    static func isMarkdownPath(_ path: String) -> Bool {
        let ext = (path as NSString).pathExtension.lowercased()
        return !ext.isEmpty && markdownExtensions.contains(ext)
    }

    static func parse(_ url: URL) -> ChatLinkTarget {
        var raw = url.absoluteString.trimmingCharacters(in: .whitespacesAndNewlines)
        if raw.hasPrefix("<"), raw.hasSuffix(">"), raw.count >= 2 {
            raw = String(raw.dropFirst().dropLast()).trimmingCharacters(in: .whitespacesAndNewlines)
        }
        guard !raw.isEmpty else { return .ignored }
        if containsControlChars(raw) { return .ignored }

        if raw.hasPrefix("#") {
            let decoded = raw.removingPercentEncoding ?? raw
            return decoded == "#" ? .ignored : .headingAnchor(decoded)
        }

        if raw.lowercased().hasPrefix("file://") {
            return parseFileScheme(raw: raw, url: url)
        }

        if raw.hasPrefix("//") {
            return .ignored
        }

        if let scheme = url.scheme?.lowercased() {
            if externalSchemes.contains(scheme) {
                return .external(url)
            }
            if raw.contains("://") {
                return .external(url)
            }
        }

        // Split off any `#fragment` before matching `path:line`, so
        // `URL(string: "main.go:12")!.scheme == "main.go"` doesn't mistake
        // filenames with line numbers for URL schemes.
        var body = raw
        var line: Int?
        var anchor: String?
        if let hashIndex = body.lastIndex(of: "#") {
            let fragRaw = String(body[body.index(after: hashIndex)...])
            guard let parsedFrag = parseFragment(fragRaw, percentDecode: true) else {
                return .ignored
            }
            line = parsedFrag.line
            anchor = parsedFrag.anchor
            body = String(body[..<hashIndex])
        }

        if let queryIndex = body.firstIndex(of: "?") {
            _ = queryIndex
            if url.scheme != nil && !matchesTrailingLine(body) {
                return .external(url)
            }
            return .ignored
        }

        let matchedLine = splitTrailingLine(body)
        if matchedLine.line != nil {
            if line == nil {
                line = matchedLine.line
            }
            body = matchedLine.path
        } else if let scheme = url.scheme, !scheme.isEmpty {
            // Non-file scheme without `://` that did not match `<file>:<line>`
            // (e.g. `javascript:...`, `data:...`, `about:blank`).
            return .external(url)
        }

        let decodedPath = body.removingPercentEncoding ?? body
        if containsControlChars(decodedPath) {
            return .ignored
        }
        guard !decodedPath.contains("://"), !decodedPath.hasPrefix("//") else {
            return .ignored
        }

        let isDirectory = decodedPath.hasSuffix("/")
        guard let clean = normalizePath(decodedPath), validateFilePath(clean) else {
            return .ignored
        }
        if isDirectory {
            line = nil
            anchor = nil
        }
        if !isDirectory && isImagePath(clean) {
            return .image(path: clean, name: (clean as NSString).lastPathComponent)
        }
        return .file(path: clean, line: line, anchor: anchor, isDirectory: isDirectory)
    }

    static func projectRelativePath(for path: String, projectRoot: String?) -> String? {
        let trimmed = path.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty, !containsControlChars(trimmed), !trimmed.hasPrefix("~") else {
            return nil
        }
        if trimmed.hasPrefix("/") {
            guard let rootRaw = projectRoot?.trimmingCharacters(in: .whitespacesAndNewlines),
                  rootRaw.hasPrefix("/"),
                  let cleanRoot = normalizePath(rootRaw),
                  let cleanPath = normalizePath(trimmed) else {
                return nil
            }
            if cleanPath == cleanRoot {
                return ""
            }
            let prefix = cleanRoot == "/" ? "/" : cleanRoot + "/"
            guard cleanPath.hasPrefix(prefix) else {
                return nil
            }
            return String(cleanPath.dropFirst(prefix.count))
        }
        guard let cleanRel = normalizePath(trimmed) else {
            return nil
        }
        if cleanRel == ".." || cleanRel.hasPrefix("../") {
            return nil
        }
        return cleanRel
    }

    static func resolveRelativePath(from currentPath: String, to targetPath: String) -> String {
        if targetPath.hasPrefix("/") || targetPath.hasPrefix("~/") {
            return normalizePath(targetPath) ?? targetPath
        }
        let dir: String
        if let slash = currentPath.lastIndex(of: "/") {
            dir = String(currentPath[..<slash])
        } else {
            dir = ""
        }
        let combined: String
        if dir.isEmpty {
            combined = targetPath
        } else if dir == "/" {
            combined = "/" + targetPath
        } else {
            combined = dir + "/" + targetPath
        }
        return normalizePath(combined) ?? combined
    }

    // MARK: - Helpers

    private static func parseFileScheme(raw: String, url: URL) -> ChatLinkTarget {
        guard let components = URLComponents(string: raw) ?? URLComponents(url: url, resolvingAgainstBaseURL: false) else {
            return .ignored
        }
        if components.user != nil || components.password != nil || components.percentEncodedQuery != nil || raw.contains("?") {
            return .ignored
        }
        if let host = components.host?.lowercased(), !host.isEmpty, host != "localhost" {
            return .ignored
        }
        var decodedPath = components.path
        if decodedPath.isEmpty || !decodedPath.hasPrefix("/") || containsControlChars(decodedPath) {
            return .ignored
        }

        var line: Int?
        var anchor: String?
        if let frag = components.fragment {
            guard let parsedFrag = parseFragment(frag, percentDecode: false) else {
                return .ignored
            }
            line = parsedFrag.line
            anchor = parsedFrag.anchor
        }

        let split = splitTrailingLine(decodedPath)
        if split.line != nil {
            if line == nil {
                line = split.line
            }
            decodedPath = split.path
        }

        let isDirectory = decodedPath.hasSuffix("/")
        guard let clean = normalizePath(decodedPath), validateFilePath(clean) else {
            return .ignored
        }
        if isDirectory {
            line = nil
            anchor = nil
        }
        if !isDirectory && isImagePath(clean) {
            return .image(path: clean, name: (clean as NSString).lastPathComponent)
        }
        return .file(path: clean, line: line, anchor: anchor, isDirectory: isDirectory)
    }

    private static func parseFragment(
        _ rawFrag: String,
        percentDecode: Bool
    ) -> (line: Int?, anchor: String?)? {
        guard !rawFrag.isEmpty, !containsControlChars(rawFrag) else {
            return nil
        }
        let ns = rawFrag as NSString
        if let match = anchorLinePattern.firstMatch(in: rawFrag, range: NSRange(location: 0, length: ns.length)),
           let digitsRange = Range(match.range(at: 1), in: rawFrag),
           let line = Int(rawFrag[digitsRange]), line > 0 {
            return (line, nil)
        }
        let decoded = percentDecode ? (rawFrag.removingPercentEncoding ?? rawFrag) : rawFrag
        guard !decoded.isEmpty, !containsControlChars(decoded) else {
            return nil
        }
        return (nil, "#" + decoded)
    }

    private static func matchesTrailingLine(_ text: String) -> Bool {
        splitTrailingLine(text).line != nil
    }

    private static func splitTrailingLine(_ text: String) -> (path: String, line: Int?) {
        let ns = text as NSString
        guard let match = trailingLinePattern.firstMatch(in: text, range: NSRange(location: 0, length: ns.length)),
              let pathRange = Range(match.range(at: 1), in: text),
              let lineRange = Range(match.range(at: 2), in: text),
              let line = Int(text[lineRange]), line > 0 else {
            return (text, nil)
        }
        let prefix = String(text[pathRange])
        guard !prefix.isEmpty else { return (text, nil) }
        return (prefix, line)
    }

    private static func normalizePath(_ raw: String) -> String? {
        guard !raw.isEmpty else { return nil }
        if raw.hasPrefix("~/") {
            let suffix = String(raw.dropFirst(2))
            guard let cleanSuffix = normalizeRelative(suffix, allowLeadingParent: false),
                  cleanSuffix != "." else {
                return nil
            }
            return "~/" + cleanSuffix
        }
        if raw.hasPrefix("~") {
            return nil
        }
        if raw.hasPrefix("/") {
            var stack: [Substring] = []
            for part in raw.split(separator: "/") {
                if part.isEmpty || part == "." { continue }
                if part == ".." {
                    if !stack.isEmpty { stack.removeLast() }
                    continue
                }
                stack.append(part)
            }
            return "/" + stack.joined(separator: "/")
        }
        guard let cleanRel = normalizeRelative(raw, allowLeadingParent: true),
              cleanRel != ".", cleanRel != ".." else {
            return nil
        }
        return cleanRel
    }

    private static func normalizeRelative(_ raw: String, allowLeadingParent: Bool) -> String? {
        var stack: [Substring] = []
        for part in raw.split(separator: "/") {
            if part.isEmpty || part == "." { continue }
            if part == ".." {
                if let last = stack.last, last != ".." {
                    stack.removeLast()
                } else if allowLeadingParent {
                    stack.append("..")
                } else {
                    return nil
                }
                continue
            }
            stack.append(part)
        }
        return stack.isEmpty ? nil : stack.joined(separator: "/")
    }

    private static func validateFilePath(_ path: String) -> Bool {
        guard !path.isEmpty, path != ".", path != "..", path.count <= 4096 else {
            return false
        }
        guard !containsControlChars(path), !path.contains("://"), !path.hasPrefix("//") else {
            return false
        }
        if path.hasPrefix("~") {
            return path.hasPrefix("~/") && path.count > 2
        }
        return true
    }

    private static func containsControlChars(_ s: String) -> Bool {
        s.unicodeScalars.contains { scalar in
            scalar == "\0" || scalar == "\r" || scalar == "\n" || scalar == "\t"
        }
    }
}
