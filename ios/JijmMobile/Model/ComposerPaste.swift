import Foundation
import UIKit
import UniformTypeIdentifiers

/// Decides what a composer paste delivers.
///
/// A clipboard can carry a picture and text at once (for example a copied web
/// page selection). The composer treats pictures as attachments, so images
/// win; text only falls through when no decodable image bytes exist. Keeping
/// the rule outside `UIPasteboard` makes it unit-testable.
enum ComposerPaste {
    enum Route: Equatable {
        case images([Data])
        case text
        case none
    }

    static func route(imageData: [Data], hasText: Bool) -> Route {
        if !imageData.isEmpty { return .images(imageData) }
        return hasText ? .text : .none
    }

    /// Raw picture payloads from pasteboard items. PNG/JPEG/TIFF data is
    /// passed through untouched; an item that only carries a `UIImage` is
    /// encoded losslessly first. `ComposerImage.prepare` does the real
    /// decode, downscale and budget pass afterwards.
    static func imageData(from items: [[String: Any]]) -> [Data] {
        var result: [Data] = []
        for item in items {
            var picked: Data?
            for (type, value) in item {
                guard UTType(type)?.conforms(to: .image) == true else { continue }
                if let data = value as? Data {
                    picked = data
                    break
                }
                if let image = value as? UIImage {
                    picked = image.jpegData(compressionQuality: 1) ?? image.pngData()
                    break
                }
            }
            if let picked, !picked.isEmpty {
                result.append(picked)
            }
        }
        return result
    }
}
