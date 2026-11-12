import XCTest
@testable import JijmMobile

final class BlobStoreTests: XCTestCase {
    private var directory: URL!

    override func setUpWithError() throws {
        directory = FileManager.default.temporaryDirectory
            .appendingPathComponent("jijm-blobs-\(UUID().uuidString)", isDirectory: true)
    }

    override func tearDownWithError() throws {
        try? FileManager.default.removeItem(at: directory)
    }

    func testPutGetDedupes() throws {
        let store = BlobStore(directory: directory)
        let data = Data("picture bytes".utf8)
        let first = try store.put(data)
        let second = try store.put(data)
        XCTAssertEqual(first, second)
        XCTAssertEqual(try store.get(first), data)
        let files = try FileManager.default.contentsOfDirectory(atPath: directory.path)
        XCTAssertEqual(files.count, 1, "content-addressed bytes are stored once")
    }

    func testSurvivesReopening() throws {
        let store = BlobStore(directory: directory)
        let id = try store.put(Data("durable".utf8))
        let reopened = BlobStore(directory: directory)
        XCTAssertEqual(try reopened.get(id), Data("durable".utf8))
    }

    func testRejectsPathsOutsideItsDirectory() throws {
        let store = BlobStore(directory: directory)
        for id in ["../../etc/passwd", String(repeating: "A", count: 64), "short"] {
            XCTAssertThrowsError(try store.get(id))
            XCTAssertThrowsError(try store.has(id))
        }
    }

    func testTrimEvictsLeastRecentlyUsedButKeepsPinned() throws {
        let store = BlobStore(directory: directory, limitBytes: 10)
        let old = try store.put(Data("1234".utf8))
        let keep = try store.put(Data("5678".utf8))
        let new = try store.put(Data("90ab".utf8))
        XCTAssertEqual(try store.totalBytes(), 12)

        // Make the eviction order explicit instead of depending on write
        // timing: `old` is the least recently used, `new` the newest.
        let oldPath = directory.appendingPathComponent(old)
        let keepPath = directory.appendingPathComponent(keep)
        let newPath = directory.appendingPathComponent(new)
        let distant = Date(timeIntervalSince1970: 1000)
        try FileManager.default.setAttributes(
            [.modificationDate: distant], ofItemAtPath: oldPath.path
        )
        try FileManager.default.setAttributes(
            [.modificationDate: distant.addingTimeInterval(10)], ofItemAtPath: keepPath.path
        )
        try FileManager.default.setAttributes(
            [.modificationDate: Date()], ofItemAtPath: newPath.path
        )

        try store.trim(keeping: [keep])
        XCTAssertNil(try store.get(old))
        XCTAssertNotNil(try store.get(keep), "a queued attachment is pinned")
        XCTAssertNotNil(try store.get(new))
        XCTAssertLessThanOrEqual(try store.totalBytes(), 10)
    }

    func testUnlimitedStoreNeverEvicts() throws {
        let store = BlobStore(directory: directory, limitBytes: 0)
        let id = try store.put(Data(repeating: 0x41, count: 64))
        try store.trim()
        XCTAssertNotNil(try store.get(id))
    }
}
