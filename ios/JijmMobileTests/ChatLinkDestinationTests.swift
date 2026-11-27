import XCTest
@testable import JijmMobile

final class ChatLinkDestinationTests: XCTestCase {
    func testParsesRelativeAbsoluteFileAndLineVariants() {
        XCTAssertEqual(
            ChatLinkDestination.parse(URL(string: "src/main.go")!),
            .file(path: "src/main.go", line: nil, anchor: nil, isDirectory: false)
        )
        XCTAssertEqual(
            ChatLinkDestination.parse(URL(string: "/tmp/a%20b.go")!),
            .file(path: "/tmp/a b.go", line: nil, anchor: nil, isDirectory: false)
        )
        // Swift Foundation parses `main.go:12` with `scheme == "main.go"`; the parser
        // must still treat it as a relative file reference with a line number.
        XCTAssertEqual(
            ChatLinkDestination.parse(URL(string: "main.go:12")!),
            .file(path: "main.go", line: 12, anchor: nil, isDirectory: false)
        )
        XCTAssertEqual(
            ChatLinkDestination.parse(URL(string: "src/main.go:12:5")!),
            .file(path: "src/main.go", line: 12, anchor: nil, isDirectory: false)
        )
        XCTAssertEqual(
            ChatLinkDestination.parse(URL(string: "a.go:10-20")!),
            .file(path: "a.go", line: 10, anchor: nil, isDirectory: false)
        )
        XCTAssertEqual(
            ChatLinkDestination.parse(URL(string: "a.go:10:2-20:8")!),
            .file(path: "a.go", line: 10, anchor: nil, isDirectory: false)
        )
        XCTAssertEqual(
            ChatLinkDestination.parse(URL(string: "a.go#L12")!),
            .file(path: "a.go", line: 12, anchor: nil, isDirectory: false)
        )
        XCTAssertEqual(
            ChatLinkDestination.parse(URL(string: "a.go#L12-L20")!),
            .file(path: "a.go", line: 12, anchor: nil, isDirectory: false)
        )
        XCTAssertEqual(
            ChatLinkDestination.parse(URL(string: "a.go#L12C5")!),
            .file(path: "a.go", line: 12, anchor: nil, isDirectory: false)
        )
        XCTAssertEqual(
            ChatLinkDestination.parse(URL(string: "doc.md#api-spec")!),
            .file(path: "doc.md", line: nil, anchor: "#api-spec", isDirectory: false)
        )
    }

    func testParsesFileURLsAndHomeTilde() {
        XCTAssertEqual(
            ChatLinkDestination.parse(URL(string: "file:///Users/a/b.md")!),
            .file(path: "/Users/a/b.md", line: nil, anchor: nil, isDirectory: false)
        )
        XCTAssertEqual(
            ChatLinkDestination.parse(URL(string: "file://localhost/a/b%20c.md#heading")!),
            .file(path: "/a/b c.md", line: nil, anchor: "#heading", isDirectory: false)
        )
        XCTAssertEqual(
            ChatLinkDestination.parse(URL(string: "file:///a/main.go#L14")!),
            .file(path: "/a/main.go", line: 14, anchor: nil, isDirectory: false)
        )
        XCTAssertEqual(
            ChatLinkDestination.parse(URL(string: "~/notes/todo.md")!),
            .file(path: "~/notes/todo.md", line: nil, anchor: nil, isDirectory: false)
        )
        XCTAssertEqual(
            ChatLinkDestination.parse(URL(string: "file://other/a.md")!),
            .ignored
        )
    }

    func testParsesDirectoriesImagesAnchorsExternalAndInvalid() {
        XCTAssertEqual(
            ChatLinkDestination.parse(URL(string: "docs/")!),
            .file(path: "docs", line: nil, anchor: nil, isDirectory: true)
        )
        XCTAssertEqual(
            ChatLinkDestination.parse(URL(string: "docs/#L9")!),
            .file(path: "docs", line: nil, anchor: nil, isDirectory: true)
        )
        XCTAssertEqual(
            ChatLinkDestination.parse(URL(string: "assets/shot.png")!),
            .image(path: "assets/shot.png", name: "shot.png")
        )
        XCTAssertEqual(
            ChatLinkDestination.parse(URL(string: "file:///tmp/photo.WEBP")!),
            .image(path: "/tmp/photo.WEBP", name: "photo.WEBP")
        )
        XCTAssertEqual(
            ChatLinkDestination.parse(URL(string: "#section")!),
            .headingAnchor("#section")
        )
        let web = URL(string: "https://example.com/a.md")!
        XCTAssertEqual(ChatLinkDestination.parse(web), .external(web))
        let mail = URL(string: "mailto:a@b.com")!
        XCTAssertEqual(ChatLinkDestination.parse(mail), .external(mail))

        for bad in ["~", "~other/a.md", "a.go#", "./", "../", "a/../"] {
            if let url = URL(string: bad) {
                XCTAssertEqual(ChatLinkDestination.parse(url), .ignored, "expected ignored for \(bad)")
            }
        }
    }

    func testProjectRelativePathAndResolveRelativePath() {
        XCTAssertEqual(
            ChatLinkDestination.projectRelativePath(for: "/srv/proj/src/a.go", projectRoot: "/srv/proj"),
            "src/a.go"
        )
        XCTAssertEqual(
            ChatLinkDestination.projectRelativePath(for: "/srv/proj", projectRoot: "/srv/proj"),
            ""
        )
        XCTAssertNil(
            ChatLinkDestination.projectRelativePath(for: "/etc/passwd", projectRoot: "/srv/proj")
        )
        XCTAssertNil(
            ChatLinkDestination.projectRelativePath(for: "/srv/proj2/a.go", projectRoot: "/srv/proj")
        )
        XCTAssertNil(
            ChatLinkDestination.projectRelativePath(for: "~/notes.md", projectRoot: "/srv/proj")
        )
        XCTAssertNil(
            ChatLinkDestination.projectRelativePath(for: "../outside.md", projectRoot: "/srv/proj")
        )
        XCTAssertEqual(
            ChatLinkDestination.projectRelativePath(for: "docs/spec.md", projectRoot: "/srv/proj"),
            "docs/spec.md"
        )

        XCTAssertEqual(
            ChatLinkDestination.resolveRelativePath(from: "docs/sub/guide.md", to: "../api.md"),
            "docs/api.md"
        )
        XCTAssertEqual(
            ChatLinkDestination.resolveRelativePath(from: "/Users/u/docs/a.md", to: "b.md"),
            "/Users/u/docs/b.md"
        )
        XCTAssertEqual(
            ChatLinkDestination.resolveRelativePath(from: "docs/a.md", to: "~/abs.md"),
            "~/abs.md"
        )
    }
}
