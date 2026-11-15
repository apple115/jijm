import PencilKit
import XCTest
@testable import JijmMobile

@MainActor
final class SketchStoreTests: XCTestCase {
    private var root: URL!

    override func setUp() {
        super.setUp()
        root = FileManager.default.temporaryDirectory
            .appendingPathComponent("SketchStoreTests-\(UUID().uuidString)", isDirectory: true)
    }

    override func tearDown() {
        if let root {
            try? FileManager.default.removeItem(at: root)
        }
        root = nil
        super.tearDown()
    }

    private func makeDrawing() -> PKDrawing {
        let start = PKStrokePoint(
            location: CGPoint(x: 40, y: 40),
            timeOffset: 0,
            size: CGSize(width: 3, height: 3),
            opacity: 1,
            force: 1,
            azimuth: 0,
            altitude: .pi / 2
        )
        let end = PKStrokePoint(
            location: CGPoint(x: 120, y: 120),
            timeOffset: 0.1,
            size: CGSize(width: 3, height: 3),
            opacity: 1,
            force: 1,
            azimuth: 0,
            altitude: .pi / 2
        )
        let path = PKStrokePath(
            controlPoints: [start, end],
            creationDate: Date(timeIntervalSince1970: 0)
        )
        let stroke = PKStroke(ink: PKInk(.pen, color: .black), path: path)
        return PKDrawing(strokes: [stroke])
    }

    private func pageDirectory(_ pageID: String) -> URL {
        root.appendingPathComponent(pageID, isDirectory: true)
    }

    // MARK: - Loading

    func testFreshStoreLoadsZeroPages() async {
        let store = SketchStore(root: root)
        await store.load()

        XCTAssertTrue(store.pages.isEmpty, "a fresh root has no pages")
        XCTAssertNil(store.currentPageID)
        XCTAssertEqual(store.saveState, .saved)
    }

    // MARK: - Creating

    func testCreatePageNamesPagesSequentially() async throws {
        var now = Date(timeIntervalSince1970: 1_700_000_000)
        let store = SketchStore(root: root, now: { now })
        await store.load()

        let createdFirst = await store.createPage()
        let first = try XCTUnwrap(createdFirst)
        XCTAssertEqual(first.name, "草图 1")

        now += 1
        let createdSecond = await store.createPage()
        let second = try XCTUnwrap(createdSecond)
        XCTAssertEqual(second.name, "草图 2")
        XCTAssertNotEqual(first.id, second.id)
        XCTAssertEqual(Set(store.pages.map(\.name)), ["草图 1", "草图 2"])
    }

    // MARK: - Persistence

    func testDrawingSurvivesStoreRelaunch() async throws {
        let store = SketchStore(root: root)
        await store.load()
        let created = await store.createPage()
        let page = try XCTUnwrap(created)

        let drawing = makeDrawing()
        store.updateDrawing(drawing, for: page.id)
        await store.flush()
        XCTAssertEqual(store.saveState, .saved)

        let reopened = SketchStore(root: root)
        await reopened.load()
        let loaded = try XCTUnwrap(reopened.currentPage)

        XCTAssertEqual(loaded.id, page.id, "the last opened page is restored")
        XCTAssertEqual(loaded.drawing.strokes.count, 1, "the ink round-trips through drawing.data")
        // PencilKit's binary encoding is not byte-stable; the geometry is.
        XCTAssertEqual(loaded.drawing.bounds.origin.x, drawing.bounds.origin.x, accuracy: 0.5)
        XCTAssertEqual(loaded.drawing.bounds.origin.y, drawing.bounds.origin.y, accuracy: 0.5)
        XCTAssertEqual(loaded.drawing.bounds.width, drawing.bounds.width, accuracy: 0.5)
        XCTAssertEqual(loaded.drawing.bounds.height, drawing.bounds.height, accuracy: 0.5)
    }

    func testLoadRestoresTheLastSelectedPage() async throws {
        var now = Date(timeIntervalSince1970: 1_700_000_000)
        let store = SketchStore(root: root, now: { now })
        await store.load()

        let createdFirst = await store.createPage()
        let first = try XCTUnwrap(createdFirst)
        now += 1
        _ = await store.createPage()

        let selected = await store.selectPage(first.id)
        XCTAssertTrue(selected)
        await store.flush()

        let reopened = SketchStore(root: root)
        await reopened.load()
        XCTAssertEqual(reopened.currentPageID, first.id)
    }

    // MARK: - Ordering

    func testPagesSortByUpdatedTimeDescending() async throws {
        var now = Date(timeIntervalSince1970: 1_700_000_000)
        let store = SketchStore(root: root, now: { now })
        await store.load()

        let createdFirst = await store.createPage()
        let first = try XCTUnwrap(createdFirst)
        now += 10
        let createdSecond = await store.createPage()
        let second = try XCTUnwrap(createdSecond)

        XCTAssertEqual(store.pages.first?.id, second.id, "the newest page leads")

        now += 10
        store.updateDrawing(makeDrawing(), for: first.id)
        await store.flush()

        XCTAssertEqual(
            store.pages.first?.id,
            first.id,
            "drawing on a page moves it to the top"
        )
    }

    // MARK: - Deleting

    func testDeletingCurrentPageRemovesDirectoryAndSelectsNewestRemaining() async throws {
        var now = Date(timeIntervalSince1970: 1_700_000_000)
        let store = SketchStore(root: root, now: { now })
        await store.load()

        let createdFirst = await store.createPage()
        let first = try XCTUnwrap(createdFirst)
        now += 10
        let createdSecond = await store.createPage()
        let second = try XCTUnwrap(createdSecond)
        await store.flush()

        let directory = pageDirectory(second.id)
        XCTAssertTrue(FileManager.default.fileExists(atPath: directory.path))
        XCTAssertEqual(store.currentPageID, second.id)

        let deleted = await store.deletePage(second.id)
        XCTAssertTrue(deleted)
        XCTAssertFalse(
            FileManager.default.fileExists(atPath: directory.path),
            "the page directory is removed, not just hidden"
        )
        XCTAssertEqual(store.currentPage?.id, first.id)
        XCTAssertNil(store.pages.first { $0.id == second.id })
    }

    func testDeletingTheLastPageCreatesAFreshFirstPage() async throws {
        let store = SketchStore(root: root)
        await store.load()
        let created = await store.createPage()
        let page = try XCTUnwrap(created)

        let deleted = await store.deletePage(page.id)
        XCTAssertTrue(deleted)

        XCTAssertEqual(store.pages.count, 1)
        XCTAssertEqual(store.currentPage?.name, "草图 1")
        XCTAssertNotEqual(store.currentPage?.id, page.id)
        XCTAssertFalse(FileManager.default.fileExists(atPath: pageDirectory(page.id).path))
    }

    // MARK: - Autosave

    func testUpdateMovesSaveStateSavingThenSavedOnFlush() async throws {
        let store = SketchStore(root: root)
        await store.load()
        let created = await store.createPage()
        let page = try XCTUnwrap(created)
        XCTAssertEqual(store.saveState, .saved)

        store.updateDrawing(makeDrawing(), for: page.id)
        XCTAssertEqual(store.saveState, .saving)

        await store.flush()
        XCTAssertEqual(store.saveState, .saved)
    }
}
