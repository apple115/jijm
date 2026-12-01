import CoreGraphics
import Foundation

enum ComposerPhotoCardDetent: Equatable {
    case closed
    case compact
    case expanded
}

/// The photo card's resting heights. The design is drawn from the screen's
/// bottom edge, but the card lives inside the safe area, so the home
/// indicator's inset is taken out of both detents and given back to the
/// surface and to the floating dock.
struct ComposerPhotoCardGeometry: Equatable {
    let bottomInset: CGFloat

    static let compactDesignHeight: CGFloat = 232
    static let expandedDesignHeight: CGFloat = 440
    static let dockDesignBottom: CGFloat = 42
    static let fadeDesignHeight: CGFloat = 132
    /// Dragging below this closes the card instead of resting.
    static let closedThreshold: CGFloat = 60

    init(bottomInset: CGFloat) {
        self.bottomInset = max(0, bottomInset)
    }

    var compactHeight: CGFloat {
        max(120, Self.compactDesignHeight - bottomInset)
    }

    var expandedHeight: CGFloat {
        max(compactHeight + 120, Self.expandedDesignHeight - bottomInset)
    }

    var dockBottomPadding: CGFloat {
        max(8, Self.dockDesignBottom - bottomInset)
    }

    var fadeHeight: CGFloat {
        max(60, Self.fadeDesignHeight - bottomInset)
    }

    /// The dock belongs to the large card; it fades in as the card passes
    /// halfway between its two detents.
    var dockThreshold: CGFloat {
        (compactHeight + expandedHeight) / 2
    }

    func clamped(_ height: CGFloat) -> CGFloat {
        min(max(0, height), expandedHeight)
    }

    func settle(_ height: CGFloat) -> ComposerPhotoCardDetent {
        let clampedHeight = clamped(height)
        if clampedHeight < Self.closedThreshold {
            return .closed
        }
        return clampedHeight < dockThreshold ? .compact : .expanded
    }

    func showsDock(at height: CGFloat) -> Bool {
        clamped(height) >= dockThreshold
    }
}

/// One recent picture in the card. Search is local metadata only: the kind
/// of asset and the day it was taken. `matches` is what the search field
/// filters with.
struct ComposerPhotoItem: Identifiable, Equatable, Sendable {
    enum Kind: String, Sendable {
        case photo
        case screenshot
        case video
        case livePhoto

        var label: String {
            switch self {
            case .photo: return "照片"
            case .screenshot: return "截图"
            case .video: return "视频"
            case .livePhoto: return "实况照片"
            }
        }
    }

    let id: String
    let kind: Kind
    let createdAt: Date

    func matches(_ query: String, calendar: Calendar = .current) -> Bool {
        let trimmed = query.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return true }
        let parts = calendar.dateComponents([.year, .month, .day], from: createdAt)
        guard let year = parts.year, let month = parts.month, let day = parts.day else {
            return false
        }
        let candidates = [
            kind.label,
            "\(year)",
            "\(month)月",
            "\(month)月\(day)日",
            "\(year)年\(month)月\(day)日",
            String(format: "%04d-%02d-%02d", year, month, day),
        ]
        return candidates.contains { $0.localizedCaseInsensitiveContains(trimmed) }
    }
}
