import Foundation
import Observation
import PencilKit
import UIKit

/// Owns the local sketch notebook: the page list, the open page, autosave and
/// the page-level disk layout (spec 6.5). The model is observable so the top
/// bar can show the page name and save state without polling.
@MainActor
@Observable
final class SketchStore {
    /// The top bar's three save states (spec 6.5).
    enum SaveState: Equatable {
        case saved
        case saving
        case unsaved

        var label: String {
            switch self {
            case .saved: return "已保存"
            case .saving: return "保存中"
            case .unsaved: return "未保存"
            }
        }
    }

    /// The page cap from spec 6.5. Reached pages are never deleted silently.
    static let pageLimit = 200
    /// The capacity warning threshold from spec 6.5.
    static let storageWarningBytes: Int64 = 500 * 1024 * 1024

    /// `Application Support/Sketches`, where each page owns a directory.
    nonisolated static let defaultRoot: URL = {
        let base = FileManager.default.urls(
            for: .applicationSupportDirectory,
            in: .userDomainMask
        ).first ?? FileManager.default.temporaryDirectory
        return base.appendingPathComponent("Sketches", isDirectory: true)
    }()

    /// Pages ordered by update time, newest first (spec 6.5).
    private(set) var pages: [SketchPage] = []
    private(set) var currentPageID: String?
    private(set) var saveState: SaveState = .saved
    /// Total bytes occupied by the notebook, refreshed after loads and saves.
    private(set) var storageBytes: Int64 = 0
    private(set) var notice: String?
    private(set) var isLoaded = false

    /// The notebook root. Tests inject a temporary directory.
    let root: URL

    @ObservationIgnored private let disk: SketchDisk
    @ObservationIgnored private let now: () -> Date
    @ObservationIgnored private var autosaveTask: Task<Void, Never>?
    /// Pages whose in-memory state is newer than the disk copy.
    @ObservationIgnored private var dirtyPageIDs: Set<String> = []
    /// Pages whose last write failed; `saveState` stays 未保存 until one lands.
    @ObservationIgnored private var failedPageIDs: Set<String> = []
    /// Bumps on every in-memory change, so a write that raced a new stroke is
    /// not mistaken for a clean save.
    @ObservationIgnored private var pageRevisions: [String: Int] = [:]
    @ObservationIgnored private var warnedStorage = false
    @ObservationIgnored private var didLoad = false

    init(root: URL = SketchStore.defaultRoot, now: @escaping () -> Date = Date.init) {
        self.root = root
        self.disk = SketchDisk(root: root)
        self.now = now
    }

    var currentPage: SketchPage? {
        guard let currentPageID else { return nil }
        return pages.first { $0.id == currentPageID }
    }

    /// Launch rule (spec 6.5): last page, else the newest, else 草图 1.
    func prepare() async {
        await load()
        await ensurePage()
    }

    func load() async {
        guard !didLoad else { return }
        didLoad = true
        do {
            let result = try await disk.load()
            var loadedPages: [SketchPage] = []
            for meta in result.metas {
                let data = try? await disk.readDrawing(id: meta.id)
                let drawing = data.flatMap { try? PKDrawing(data: $0) } ?? PKDrawing()
                loadedPages.append(SketchPage(meta: meta, drawing: drawing))
            }
            pages = loadedPages.sorted(by: Self.pageOrder)
            let remembered = result.lastPageID.flatMap { id in
                pages.contains { $0.id == id } ? id : nil
            }
            currentPageID = remembered ?? pages.first?.id
            if let currentPageID {
                try? await disk.writeIndex(lastPageID: currentPageID)
            }
            storageBytes = await disk.sizeBytes()
            isLoaded = true
            warnIfStorageIsLarge()
        } catch {
            isLoaded = true
            notice = "无法读取草图存储：\(error.localizedDescription)"
        }
    }

    func ensurePage() async {
        guard pages.isEmpty else {
            if currentPageID == nil {
                currentPageID = pages.first?.id
            }
            return
        }
        _ = await createPage()
    }

    // MARK: - Page actions

    @discardableResult
    func createPage() async -> SketchPage? {
        guard pages.count < Self.pageLimit else {
            notice = "草图最多 \(Self.pageLimit) 页，请先删除一些页"
            return nil
        }
        await flush()
        let stamp = nowMS()
        let page = SketchPage(name: nextPageName(), createdMS: stamp, updatedMS: stamp)
        pages.insert(page, at: 0)
        currentPageID = page.id
        markDirty(page.id)
        await saveDirtyPages()
        try? await disk.writeIndex(lastPageID: page.id)
        return page
    }

    @discardableResult
    func selectPage(_ id: String) async -> Bool {
        guard pages.contains(where: { $0.id == id }) else { return false }
        guard id != currentPageID else { return true }
        // The old page is saved before the canvas swaps drawings (spec 6.5).
        await flush()
        currentPageID = id
        try? await disk.writeIndex(lastPageID: id)
        recomputeSaveState()
        return true
    }

    @discardableResult
    func renamePage(_ id: String, to rawName: String) async -> Bool {
        let name = rawName.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !name.isEmpty,
              let index = pages.firstIndex(where: { $0.id == id }) else { return false }
        guard pages[index].name != name else { return true }
        pages[index].name = name
        pages[index].updatedMS = nowMS()
        markDirty(id)
        pages.sort(by: Self.pageOrder)
        await saveDirtyPages()
        return true
    }

    @discardableResult
    func deletePage(_ id: String) async -> Bool {
        guard pages.contains(where: { $0.id == id }) else { return false }
        // Never save the page being deleted, but settle every other one first.
        await saveDirtyPages(excluding: [id])
        do {
            try await disk.delete(id: id)
        } catch {
            notice = "删除草图失败：\(error.localizedDescription)"
            return false
        }
        dirtyPageIDs.remove(id)
        failedPageIDs.remove(id)
        pageRevisions[id] = nil
        pages.removeAll { $0.id == id }
        if currentPageID == id {
            currentPageID = pages.first?.id
        }
        if pages.isEmpty {
            _ = await createPage()
        }
        try? await disk.writeIndex(lastPageID: currentPageID)
        recomputeSaveState()
        return true
    }

    // MARK: - Drawing

    func updateDrawing(_ drawing: PKDrawing, for pageID: String? = nil) {
        let id = pageID ?? currentPageID
        guard let id, let index = pages.firstIndex(where: { $0.id == id }) else { return }
        pages[index].drawing = drawing
        pages[index].updatedMS = nowMS()
        markDirty(id)
        pages.sort(by: Self.pageOrder)
        scheduleAutosave()
    }

    /// Shapes and text live in `page.json`; changing them is page activity and
    /// moves the page to the top of the sheet like a new stroke.
    func updateOverlays(_ items: [SketchOverlayItem], for pageID: String? = nil) {
        let id = pageID ?? currentPageID
        guard let id, let index = pages.firstIndex(where: { $0.id == id }) else {
            return
        }
        guard pages[index].overlayItems != items else { return }
        pages[index].overlayItems = items
        pages[index].updatedMS = nowMS()
        markDirty(id)
        pages.sort(by: Self.pageOrder)
        scheduleAutosave()
    }

    func updateZoom(_ scale: CGFloat, for pageID: String? = nil) {
        guard scale.isFinite else { return }
        let id = pageID ?? currentPageID
        guard let id, let index = pages.firstIndex(where: { $0.id == id }) else { return }
        let clamped = min(max(scale, SketchPage.minZoom), SketchPage.maxZoom)
        guard abs(pages[index].lastZoom - clamped) > 0.001 else { return }
        pages[index].lastZoom = clamped
        // Zoom is page state, not new activity: it must not reorder the list.
        markDirty(id)
        scheduleAutosave()
    }

    // MARK: - Saving

    /// Forces every pending write now: page switch, app background and send
    /// all funnel through here (spec 6.5).
    func flush() async {
        autosaveTask?.cancel()
        autosaveTask = nil
        await saveDirtyPages()
    }

    func dismissNotice() {
        notice = nil
    }

    func thumbnailURL(for pageID: String) -> URL {
        root
            .appendingPathComponent(pageID, isDirectory: true)
            .appendingPathComponent("thumb.jpg", isDirectory: false)
    }

    private func scheduleAutosave() {
        autosaveTask?.cancel()
        autosaveTask = Task { [weak self] in
            try? await Task.sleep(for: .seconds(1))
            guard !Task.isCancelled, let self else { return }
            self.autosaveTask = nil
            await self.saveDirtyPages()
        }
    }

    private func saveDirtyPages(excluding excluded: Set<String> = []) async {
        let ids = dirtyPageIDs.subtracting(excluded).sorted()
        guard !ids.isEmpty else {
            recomputeSaveState()
            return
        }
        for id in ids {
            guard let page = pages.first(where: { $0.id == id }) else {
                dirtyPageIDs.remove(id)
                failedPageIDs.remove(id)
                pageRevisions[id] = nil
                continue
            }
            let revision = pageRevisions[id] ?? 0
            let data = page.drawing.dataRepresentation()
            do {
                try await disk.write(meta: page.meta, drawing: data)
                // A stroke that landed while the write ran keeps the page
                // dirty for the next pass.
                if pageRevisions[id] == revision {
                    dirtyPageIDs.remove(id)
                    failedPageIDs.remove(id)
                }
            } catch {
                // Keep the in-memory drawing; the next change or flush retries.
                failedPageIDs.insert(id)
            }
        }
        recomputeSaveState()
        storageBytes = await disk.sizeBytes()
        warnIfStorageIsLarge()
    }

    private func markDirty(_ id: String) {
        pageRevisions[id, default: 0] += 1
        dirtyPageIDs.insert(id)
        if saveState != .unsaved {
            saveState = .saving
        }
    }

    private func recomputeSaveState() {
        if !failedPageIDs.isEmpty {
            saveState = .unsaved
        } else if !dirtyPageIDs.isEmpty {
            saveState = .saving
        } else {
            saveState = .saved
        }
    }

    private func warnIfStorageIsLarge() {
        if storageBytes <= Self.storageWarningBytes {
            warnedStorage = false
            return
        }
        guard !warnedStorage else { return }
        warnedStorage = true
        notice = "草图已占用超过 500 MB，建议删除一些页"
    }

    // MARK: - Naming

    /// `草图 N`, where N is the largest existing number + 1 (spec 6.5). A
    /// deleted number is not handed out again while a higher page remains.
    private func nextPageName() -> String {
        let numbers = pages.compactMap { page -> Int? in
            let name = page.name.trimmingCharacters(in: .whitespaces)
            guard name.hasPrefix("草图") else { return nil }
            let suffix = name.dropFirst(2).trimmingCharacters(in: .whitespaces)
            guard !suffix.isEmpty, let number = Int(String(suffix)), number > 0 else {
                return nil
            }
            return number
        }
        return "草图 \((numbers.max() ?? 0) + 1)"
    }

    private func nowMS() -> Int64 {
        Int64((now().timeIntervalSince1970 * 1000).rounded())
    }

    private static func pageOrder(_ left: SketchPage, _ right: SketchPage) -> Bool {
        if left.updatedMS != right.updatedMS {
            return left.updatedMS > right.updatedMS
        }
        return left.id < right.id
    }
}

/// Serial, off-main disk access for the notebook. The store owns the pages in
/// memory; this actor only moves bytes and renders thumbnails.
actor SketchDisk {
    struct LoadResult: Sendable {
        let metas: [SketchPageMeta]
        let lastPageID: String?
    }

    private let root: URL
    private let fm = FileManager.default

    init(root: URL) {
        self.root = root
    }

    func load() throws -> LoadResult {
        try prepare()
        let lastPageID = loadIndex()
        let urls = (try? fm.contentsOfDirectory(
            at: root,
            includingPropertiesForKeys: [.isDirectoryKey],
            options: [.skipsHiddenFiles]
        )) ?? []
        var metas: [SketchPageMeta] = []
        for url in urls {
            let isDirectory = (try? url.resourceValues(forKeys: [.isDirectoryKey]))?.isDirectory
            guard isDirectory == true else { continue }
            let metaURL = url.appendingPathComponent("page.json")
            guard let data = try? Data(contentsOf: metaURL),
                  var meta = try? JSONDecoder().decode(SketchPageMeta.self, from: data) else {
                continue
            }
            // The directory is the identity; a stale copy inside page.json
            // must not point reads at another page.
            meta.id = url.lastPathComponent
            metas.append(meta)
        }
        return LoadResult(metas: metas, lastPageID: lastPageID)
    }

    func readDrawing(id: String) throws -> Data {
        try Data(contentsOf: pageDirectory(id).appendingPathComponent("drawing.data"))
    }

    func write(meta: SketchPageMeta, drawing: Data) throws {
        let directory = pageDirectory(meta.id)
        try fm.createDirectory(at: directory, withIntermediateDirectories: true)
        protect(directory)

        try drawing.write(
            to: directory.appendingPathComponent("drawing.data"),
            options: [.atomic, .completeFileProtectionUntilFirstUserAuthentication]
        )

        let encoder = JSONEncoder()
        encoder.outputFormatting = [.prettyPrinted, .sortedKeys]
        try encoder.encode(meta).write(
            to: directory.appendingPathComponent("page.json"),
            options: [.atomic, .completeFileProtectionUntilFirstUserAuthentication]
        )

        if let thumbnail = Self.thumbnailJPEG(
            drawing: drawing,
            overlays: meta.overlayItems
        ) {
            try thumbnail.write(
                to: directory.appendingPathComponent("thumb.jpg"),
                options: [.atomic, .completeFileProtectionUntilFirstUserAuthentication]
            )
        }
    }

    func delete(id: String) throws {
        let directory = pageDirectory(id)
        guard fm.fileExists(atPath: directory.path) else { return }
        try fm.removeItem(at: directory)
    }

    func writeIndex(lastPageID: String?) throws {
        try prepare()
        let data = try JSONEncoder().encode(SketchIndex(lastPageID: lastPageID))
        try data.write(
            to: root.appendingPathComponent("index.json"),
            options: [.atomic, .completeFileProtectionUntilFirstUserAuthentication]
        )
    }

    func sizeBytes() -> Int64 {
        guard let enumerator = fm.enumerator(
            at: root,
            includingPropertiesForKeys: [.isRegularFileKey, .fileSizeKey],
            options: [.skipsHiddenFiles]
        ) else { return 0 }
        var total: Int64 = 0
        for case let url as URL in enumerator {
            guard let values = try? url.resourceValues(
                forKeys: [.isRegularFileKey, .fileSizeKey]
            ), values.isRegularFile == true,
            let size = values.fileSize else { continue }
            total += Int64(size)
        }
        return total
    }

    // MARK: - Setup

    private func prepare() throws {
        try fm.createDirectory(at: root, withIntermediateDirectories: true)
        protect(root)
        // Drafts never sync and never ride an iCloud backup (spec 6.5, 10.6).
        var values = URLResourceValues()
        values.isExcludedFromBackup = true
        var url = root
        try? url.setResourceValues(values)
    }

    private func protect(_ url: URL) {
        try? fm.setAttributes(
            [.protectionKey: FileProtectionType.completeUntilFirstUserAuthentication],
            ofItemAtPath: url.path
        )
    }

    private func pageDirectory(_ id: String) -> URL {
        root.appendingPathComponent(id, isDirectory: true)
    }

    private func loadIndex() -> String? {
        let url = root.appendingPathComponent("index.json")
        guard let data = try? Data(contentsOf: url),
              let index = try? JSONDecoder().decode(SketchIndex.self, from: data) else {
            return nil
        }
        return index.lastPageID
    }

    /// White-backed square thumbnail: ink plus shapes and text, no grid or UI
    /// (spec 6.5). Same composition as the exported page, just smaller.
    private static func thumbnailJPEG(
        drawing data: Data,
        overlays: [SketchOverlayItem]
    ) -> Data? {
        guard let drawing = try? PKDrawing(data: data) else { return nil }
        return SketchExporter.renderImage(
            drawing: drawing,
            overlays: overlays,
            side: 360,
            borderPixels: 0
        )?.jpegData(compressionQuality: 0.82)
    }
}
