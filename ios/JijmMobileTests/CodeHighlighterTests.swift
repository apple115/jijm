import XCTest
import SwiftUI
@testable import JijmMobile

final class CodeHighlighterTests: XCTestCase {
    func testExtensionLanguages() {
        XCTAssertEqual(CodeHighlighter.language(forPath: "server/logic/handler.go"), "go")
        XCTAssertEqual(CodeHighlighter.language(forPath: "Views/ChatView.swift"), "swift")
        XCTAssertEqual(CodeHighlighter.language(forPath: "web/app.tsx"), "tsx")
        XCTAssertEqual(CodeHighlighter.language(forPath: "conf/Dockerfile"), "docker")
        XCTAssertEqual(CodeHighlighter.language(forPath: "conf/Makefile"), "make")
        XCTAssertNil(CodeHighlighter.language(forPath: "data.bin"))
        XCTAssertNil(CodeHighlighter.language(forPath: "noextension"))
    }

    func testGoTokenKinds() {
        let source = "package main\n\n// note\nfunc main() {\n\tprintln(\"hi\", 42)\n}\n"
        let tokens = CodeHighlighter.tokenize(source, language: "go")
        XCTAssertFalse(tokens.isEmpty)

        let packageKind = kind(of: "package", in: source, tokens: tokens)
        let funcKind = kind(of: "func", in: source, tokens: tokens)
        let commentKind = kind(of: "// note", in: source, tokens: tokens)
        let stringKind = kind(of: "\"hi\"", in: source, tokens: tokens)
        let numberKind = kind(of: "42", in: source, tokens: tokens)

        XCTAssertNotNil(packageKind)
        XCTAssertEqual(packageKind, funcKind)
        XCTAssertNotNil(commentKind)
        XCTAssertNotEqual(commentKind, packageKind)
        XCTAssertNotNil(stringKind)
        XCTAssertNotEqual(stringKind, packageKind)
        XCTAssertNotEqual(stringKind, commentKind)
        XCTAssertNotNil(numberKind)
        XCTAssertNotEqual(numberKind, packageKind)
        XCTAssertNotEqual(numberKind, stringKind)
    }

    func testAttributedLinePreservesCharactersAndColors() {
        let source = "package main\n\nfunc main() {}\n"
        let tokens = CodeHighlighter.tokenize(source, language: "go")
        let line = "func main() {}"
        let byteStart = "package main\n\n".utf8.count
        let attributed = CodeHighlighter.attributed(line, byteStart: byteStart, tokens: tokens)
        XCTAssertEqual(String(attributed.characters), line)
        XCTAssertTrue(attributed.runs.contains { $0.foregroundColor != nil })
        XCTAssertTrue(attributed.runs.contains { $0.foregroundColor == nil })
    }

    func testRawStringStraddlingLinesKeepsItsColor() {
        let source = "var s = `one\ntwo`\nvar x = 1\n"
        let tokens = CodeHighlighter.tokenize(source, language: "go")
        XCTAssertFalse(tokens.isEmpty)
        let line = "two`"
        let byteStart = "var s = `one\n".utf8.count
        let attributed = CodeHighlighter.attributed(line, byteStart: byteStart, tokens: tokens)
        XCTAssertEqual(String(attributed.characters), line)
        XCTAssertTrue(attributed.runs.contains { $0.foregroundColor != nil })
    }

    private func kind(of needle: String, in source: String, tokens: [CodeToken]) -> UInt8? {
        let sourceBytes = Array(source.utf8)
        let needleBytes = Array(needle.utf8)
        guard !needleBytes.isEmpty, needleBytes.count <= sourceBytes.count else { return nil }
        for start in 0...(sourceBytes.count - needleBytes.count) {
            guard Array(sourceBytes[start..<(start + needleBytes.count)]) == needleBytes else { continue }
            let end = start + needleBytes.count
            return tokens.first { $0.start <= start && $0.end >= end }?.kind
        }
        return nil
    }
}
