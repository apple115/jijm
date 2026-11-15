import CoreGraphics
import Foundation
import PencilKit

/// One page of the local sketch notebook (spec 6.1, 6.5).
///
/// The drawing stays in memory while the page is open; `SketchStore` writes it
/// to `drawing.data` beside a `page.json` metadata record. The last six fields
/// are slots reserved for Tasks 3 and 4 (shapes, text, sending, OCR), so the
/// on-disk format already carries them and those tasks do not need a
/// migration.
struct SketchPage: Identifiable {
    /// A square paper: 720 × 720 pt logical, exported at 1600 × 1600 px
    /// (spec 6.1, 12).
    static let paperSide: CGFloat = 720
    static let gridStep: CGFloat = 24
    static let minZoom: CGFloat = 0.5
    static let maxZoom: CGFloat = 3.0

    let id: String
    var name: String
    var createdMS: Int64
    var updatedMS: Int64
    var drawing: PKDrawing
    /// The zoom scale to restore on open; 0 means "fit the window".
    var lastZoom: CGFloat

    /// Shapes and text boxes, in page points (spec 6.2, 10.2).
    var overlayItems: [SketchOverlayItem]

    // Reserved for Task 4.
    var lastChatID: String?
    var lastMessageID: String?
    var sentAtMS: Int64?
    var ocrText: String?

    init(
        id: String = UUID().uuidString.lowercased(),
        name: String,
        createdMS: Int64,
        updatedMS: Int64,
        drawing: PKDrawing = PKDrawing(),
        lastZoom: CGFloat = 0,
        lastChatID: String? = nil,
        lastMessageID: String? = nil,
        sentAtMS: Int64? = nil,
        ocrText: String? = nil,
        overlayItems: [SketchOverlayItem] = []
    ) {
        self.id = id
        self.name = name
        self.createdMS = createdMS
        self.updatedMS = updatedMS
        self.drawing = drawing
        self.lastZoom = lastZoom
        self.lastChatID = lastChatID
        self.lastMessageID = lastMessageID
        self.sentAtMS = sentAtMS
        self.ocrText = ocrText
        self.overlayItems = overlayItems
    }

    init(meta: SketchPageMeta, drawing: PKDrawing) {
        self.init(
            id: meta.id,
            name: meta.name,
            createdMS: meta.createdMS,
            updatedMS: meta.updatedMS,
            drawing: drawing,
            lastZoom: CGFloat(meta.lastZoom),
            lastChatID: meta.lastChatID,
            lastMessageID: meta.lastMessageID,
            sentAtMS: meta.sentAtMS,
            ocrText: meta.ocrText,
            overlayItems: meta.overlayItems
        )
    }

    var meta: SketchPageMeta {
        SketchPageMeta(
            id: id,
            name: name,
            createdMS: createdMS,
            updatedMS: updatedMS,
            lastZoom: Double(lastZoom),
            lastChatID: lastChatID,
            lastMessageID: lastMessageID,
            sentAtMS: sentAtMS,
            ocrText: ocrText,
            overlayItems: overlayItems
        )
    }

    /// True until the first stroke; the empty-page hint uses it (spec 6.1).
    var hasInk: Bool {
        !drawing.strokes.isEmpty
    }

    /// The user-visible page state (spec 4, 6.5). Task 2 has no send pipeline
    /// yet, so every page is a draft; Task 4 refines queued/sent.
    var stateLabel: String {
        sentAtMS == nil ? "草稿" : "已发送"
    }

    /// The page sheet's secondary line: time today, date before that.
    func timeText(now: Date = Date(), calendar: Calendar = .current) -> String {
        let date = Date(timeIntervalSince1970: Double(updatedMS) / 1000)
        let formatter = DateFormatter()
        formatter.calendar = calendar
        formatter.locale = Locale(identifier: "zh_Hans_CN")
        if calendar.isDate(date, inSameDayAs: now) {
            formatter.dateFormat = "HH:mm"
            return "今天 \(formatter.string(from: date))"
        }
        if calendar.component(.year, from: date) == calendar.component(.year, from: now) {
            formatter.dateFormat = "M月d日"
            return formatter.string(from: date)
        }
        formatter.dateFormat = "yyyy年M月d日"
        return formatter.string(from: date)
    }
}

/// The `page.json` record. Versioned so Tasks 3–4 can add fields without
/// re-reading older pages into a broken shape; unknown future fields are
/// ignored, missing ones get their slot defaults.
struct SketchPageMeta: Codable, Sendable, Equatable {
    /// Version 2 replaces the Task 2 `JSONValue` placeholder with typed
    /// overlay items; version 1 files still decode (their list was empty).
    static let currentVersion = 2

    var version: Int
    var id: String
    var name: String
    var createdMS: Int64
    var updatedMS: Int64
    var paperSide: Double
    var lastZoom: Double
    var lastChatID: String?
    var lastMessageID: String?
    var sentAtMS: Int64?
    var ocrText: String?
    var overlayItems: [SketchOverlayItem]

    init(
        version: Int = SketchPageMeta.currentVersion,
        id: String,
        name: String,
        createdMS: Int64,
        updatedMS: Int64,
        lastZoom: Double,
        lastChatID: String? = nil,
        lastMessageID: String? = nil,
        sentAtMS: Int64? = nil,
        ocrText: String? = nil,
        overlayItems: [SketchOverlayItem] = []
    ) {
        self.version = version
        self.id = id
        self.name = name
        self.createdMS = createdMS
        self.updatedMS = updatedMS
        self.paperSide = Double(SketchPage.paperSide)
        self.lastZoom = lastZoom
        self.lastChatID = lastChatID
        self.lastMessageID = lastMessageID
        self.sentAtMS = sentAtMS
        self.ocrText = ocrText
        self.overlayItems = overlayItems
    }

    private enum CodingKeys: String, CodingKey {
        case version, id, name, createdMS, updatedMS, paperSide, lastZoom
        case lastChatID, lastMessageID, sentAtMS, ocrText, overlayItems
    }

    init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        version = try container.decodeIfPresent(Int.self, forKey: .version)
            ?? Self.currentVersion
        id = try container.decode(String.self, forKey: .id)
        name = try container.decode(String.self, forKey: .name)
        createdMS = try container.decodeIfPresent(Int64.self, forKey: .createdMS) ?? 0
        updatedMS = try container.decodeIfPresent(Int64.self, forKey: .updatedMS) ?? createdMS
        paperSide = try container.decodeIfPresent(Double.self, forKey: .paperSide)
            ?? Double(SketchPage.paperSide)
        lastZoom = try container.decodeIfPresent(Double.self, forKey: .lastZoom) ?? 0
        lastChatID = try container.decodeIfPresent(String.self, forKey: .lastChatID)
        lastMessageID = try container.decodeIfPresent(String.self, forKey: .lastMessageID)
        sentAtMS = try container.decodeIfPresent(Int64.self, forKey: .sentAtMS)
        ocrText = try container.decodeIfPresent(String.self, forKey: .ocrText)
        // Task 2 wrote `overlayItems` as an untyped JSON array (always empty).
        // An unreadable or absent list becomes an empty page, never a failed
        // page load.
        do {
            overlayItems = try container.decodeIfPresent(
                [SketchOverlayItem].self,
                forKey: .overlayItems
            ) ?? []
        } catch {
            overlayItems = []
        }
    }
}

/// `index.json` remembers which page was open so a relaunch lands there
/// (spec 6.5). A missing or damaged index simply falls back to the newest page.
struct SketchIndex: Codable, Sendable {
    static let currentVersion = 1

    var version: Int
    var lastPageID: String?

    init(lastPageID: String?) {
        self.version = Self.currentVersion
        self.lastPageID = lastPageID
    }
}
