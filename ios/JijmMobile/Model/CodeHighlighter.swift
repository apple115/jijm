import SwiftUI
import LimnC

struct CodeToken {
    let start: Int
    let end: Int
    let kind: UInt8
}

enum CodeHighlighter {
    private static let extensionLanguages: [String: String] = [
        "go": "go",
        "swift": "swift",
        "m": "c",
        "mm": "cpp",
        "c": "c",
        "h": "c",
        "cc": "cpp",
        "cpp": "cpp",
        "cxx": "cpp",
        "hpp": "cpp",
        "hh": "cpp",
        "ts": "ts",
        "tsx": "tsx",
        "js": "js",
        "jsx": "jsx",
        "py": "py",
        "rb": "rb",
        "rs": "rs",
        "java": "java",
        "kt": "kt",
        "kts": "kt",
        "cs": "cs",
        "php": "php",
        "scala": "scala",
        "dart": "dart",
        "lua": "lua",
        "pl": "perl",
        "r": "r",
        "jl": "julia",
        "ex": "elixir",
        "exs": "elixir",
        "erl": "erlang",
        "hs": "haskell",
        "ml": "ocaml",
        "clj": "clojure",
        "sh": "bash",
        "bash": "bash",
        "zsh": "bash",
        "ps1": "powershell",
        "bat": "bat",
        "awk": "awk",
        "json": "json",
        "yaml": "yaml",
        "yml": "yaml",
        "toml": "toml",
        "ini": "ini",
        "hcl": "hcl",
        "tf": "hcl",
        "proto": "proto",
        "graphql": "graphql",
        "sql": "sql",
        "md": "md",
        "markdown": "md",
        "html": "html",
        "htm": "html",
        "css": "css",
        "scss": "scss",
        "xml": "xml",
        "tex": "tex",
        "vue": "vue",
        "svelte": "svelte",
        "astro": "astro",
        "mermaid": "mermaid",
        "diff": "diff",
        "patch": "diff",
        "zig": "zig",
        "sol": "solidity",
        "asm": "asm",
        "s": "asm"
    ]

    private static let namedFiles: [String: String] = [
        "dockerfile": "docker",
        "makefile": "make",
        "cmakelists.txt": "cmake",
        "nginx.conf": "nginx"
    ]

    static func language(forPath path: String) -> String? {
        let name = (path as NSString).lastPathComponent.lowercased()
        if let language = namedFiles[name] { return language }
        let ext = (name as NSString).pathExtension
        guard !ext.isEmpty else { return nil }
        if let language = extensionLanguages[ext] { return language }
        return nil
    }

    static func tokenize(_ text: String, language: String) -> [CodeToken] {
        guard !text.isEmpty, !language.isEmpty, hasLanguage(language) else { return [] }
        var bytes = Array(text.utf8)
        var name = Array(language.utf8)
        let tokens: limn_tokens = bytes.withUnsafeMutableBufferPointer { src in
            name.withUnsafeMutableBufferPointer { lang in
                limn_tokenize(
                    UnsafeRawPointer(src.baseAddress!).assumingMemoryBound(to: CChar.self),
                    src.count,
                    UnsafeRawPointer(lang.baseAddress!).assumingMemoryBound(to: CChar.self),
                    lang.count
                )
            }
        }
        defer { limn_tokens_free(tokens) }
        guard let pointer = tokens.ptr, tokens.len > 0 else { return [] }
        return (0..<tokens.len).map { index in
            let token = pointer[index]
            return CodeToken(start: Int(token.start), end: Int(token.end), kind: token.kind)
        }
    }

    private static func hasLanguage(_ language: String) -> Bool {
        var name = Array(language.utf8)
        return name.withUnsafeMutableBufferPointer { lang in
            limn_has_lang(
                UnsafeRawPointer(lang.baseAddress!).assumingMemoryBound(to: CChar.self),
                lang.count
            )
        }
    }

    static func attributed(_ line: String, byteStart: Int, tokens: [CodeToken]) -> AttributedString {
        guard !line.isEmpty, !tokens.isEmpty else { return AttributedString(line) }
        let bytes = Array(line.utf8)
        let lineEnd = byteStart + bytes.count
        var result = AttributedString()
        var cursor = 0
        var index = firstTokenEndingAfter(byteStart, tokens: tokens)
        while index < tokens.count, tokens[index].start < lineEnd {
            let token = tokens[index]
            index += 1
            let start = max(token.start, byteStart) - byteStart
            let end = min(token.end, lineEnd) - byteStart
            let from = max(start, cursor)
            guard end > from else { continue }
            if from > cursor {
                result.append(AttributedString(String(decoding: bytes[cursor..<from], as: UTF8.self)))
            }
            var segment = AttributedString(String(decoding: bytes[from..<end], as: UTF8.self))
            if let color = CodePalette.color(for: token.kind) {
                segment.foregroundColor = color
            }
            result.append(segment)
            cursor = end
        }
        if cursor < bytes.count {
            result.append(AttributedString(String(decoding: bytes[cursor...], as: UTF8.self)))
        }
        return result
    }

    private static func firstTokenEndingAfter(_ offset: Int, tokens: [CodeToken]) -> Int {
        var low = 0
        var high = tokens.count
        while low < high {
            let mid = (low + high) / 2
            if tokens[mid].start < offset {
                low = mid + 1
            } else {
                high = mid
            }
        }
        if low > 0, tokens[low - 1].end > offset {
            return low - 1
        }
        return low
    }
}

enum CodePalette {
    static func color(for kind: UInt8) -> Color? {
        switch Int(kind) {
        case Int(LIMN_TOK_KEYWORD.rawValue), Int(LIMN_TOK_SECTION.rawValue), Int(LIMN_TOK_DELETED.rawValue):
            return Theme.signal
        case Int(LIMN_TOK_STRING.rawValue), Int(LIMN_TOK_ESCAPE.rawValue), Int(LIMN_TOK_INSERTED.rawValue):
            return Theme.ok
        case Int(LIMN_TOK_NUMBER.rawValue), Int(LIMN_TOK_CONSTANT.rawValue):
            return Theme.warn
        case Int(LIMN_TOK_COMMENT.rawValue):
            return Theme.faint
        case Int(LIMN_TOK_TYPE.rawValue):
            return Theme.muted
        case Int(LIMN_TOK_ERROR.rawValue):
            return Theme.danger
        default:
            return nil
        }
    }
}
