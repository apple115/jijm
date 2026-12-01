import CoreGraphics
import Foundation
import ImageIO
import UniformTypeIdentifiers

/// Prepares one picked photo for `chat.send`.
///
/// The wire accepts at most four pictures and 600 KiB of decoded bytes per
/// message, so the phone decodes the pick, shrinks its long edge and
/// re-encodes it as JPEG before sending. Encoding upright pixels also
/// discards the source photo's EXIF metadata.
enum ComposerImage {
    static let maxCount = 4
    static let maxTotalBytes = 600 * 1024
    static let maxLongEdge = 1568

    static let initialQuality: CGFloat = 0.82
    static let qualityStep: CGFloat = 0.10
    static let minQuality: CGFloat = 0.30
    /// The dimension shrink loop stops here: a JPEG this small is far under
    /// any usable byte budget, so every path terminates.
    static let minLongEdge = 64

    static let mediaType = "image/jpeg"

    enum Failure: Error, Equatable, Sendable {
        /// The picked bytes are not a picture ImageIO can decode.
        case undecodable
        /// Even the smallest, lowest-quality JPEG does not fit the budget.
        case tooLarge
    }

    struct Prepared: Equatable, Sendable {
        let data: Data
        let width: Int
        let height: Int

        var mediaType: String { ComposerImage.mediaType }
    }

    /// One ready attachment held by the composer. `name` is assigned when the
    /// picture is added and never changes, so removing a neighbour cannot
    /// rename it.
    struct Attachment: Identifiable, Equatable, Sendable {
        let id: String
        let name: String
        let data: Data
        /// The photo-library asset this picture came from, when it has one.
        /// The photo card checks the tiles that are already attached and
        /// removes them by the same identity.
        var assetID: String? = nil
    }

    static func displayName(_ number: Int) -> String {
        "图片 \(number).jpg"
    }

    /// Decodes `source`, downscales its long edge to at most 1568 and returns
    /// JPEG bytes no larger than `maxBytes`. The caller passes the budget left
    /// by the attachments already picked, which keeps the whole send under
    /// `maxTotalBytes`.
    static func prepare(
        _ source: Data,
        maxBytes: Int = maxTotalBytes
    ) throws -> Prepared {
        guard !source.isEmpty,
              let imageSource = CGImageSourceCreateWithData(source as CFData, nil),
              CGImageSourceGetCount(imageSource) > 0 else {
            throw Failure.undecodable
        }
        guard maxBytes > 0 else { throw Failure.tooLarge }
        guard let properties = CGImageSourceCopyPropertiesAtIndex(imageSource, 0, nil)
                as? [CFString: Any],
              let width = (properties[kCGImagePropertyPixelWidth] as? NSNumber)?.intValue,
              let height = (properties[kCGImagePropertyPixelHeight] as? NSNumber)?.intValue,
              width > 0,
              height > 0 else {
            throw Failure.undecodable
        }

        var longEdge = min(maxLongEdge, max(width, height))
        while true {
            guard let image = thumbnail(of: imageSource, maxPixelSize: longEdge) else {
                throw Failure.undecodable
            }

            var quality = initialQuality
            while true {
                guard let data = encodeJPEG(image, quality: quality) else {
                    throw Failure.undecodable
                }
                if data.count <= maxBytes {
                    return Prepared(
                        data: data,
                        width: image.width,
                        height: image.height
                    )
                }
                guard quality > minQuality else { break }
                quality = max(minQuality, quality - qualityStep)
            }

            guard longEdge > minLongEdge else { break }
            longEdge = max(minLongEdge, longEdge * 3 / 4)
        }
        throw Failure.tooLarge
    }

    private static func thumbnail(
        of source: CGImageSource,
        maxPixelSize: Int
    ) -> CGImage? {
        let options: [CFString: Any] = [
            kCGImageSourceCreateThumbnailFromImageAlways: true,
            kCGImageSourceCreateThumbnailWithTransform: true,
            kCGImageSourceShouldCacheImmediately: true,
            kCGImageSourceThumbnailMaxPixelSize: maxPixelSize
        ]
        return CGImageSourceCreateThumbnailAtIndex(
            source,
            0,
            options as CFDictionary
        )
    }

    private static func encodeJPEG(_ image: CGImage, quality: CGFloat) -> Data? {
        let output = NSMutableData()
        guard let destination = CGImageDestinationCreateWithData(
            output,
            UTType.jpeg.identifier as CFString,
            1,
            nil
        ) else {
            return nil
        }
        CGImageDestinationAddImage(
            destination,
            image,
            [kCGImageDestinationLossyCompressionQuality: quality] as CFDictionary
        )
        guard CGImageDestinationFinalize(destination) else { return nil }
        return output as Data
    }
}
