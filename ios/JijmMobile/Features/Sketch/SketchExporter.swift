import PencilKit
import UIKit

/// Renders a page's ink and vector items into the square chat image and walks
/// the PNG → JPEG → 1200 px ladder that keeps one picture under the protocol's
/// 600 KiB budget (spec 7.2, 10.3).
///
/// Composition is the page only: a white canvas with a 24 px white border, no
/// grid, no tool rail, no paper label. `budgetBytes` is injectable so tests can
/// force the fallback without a huge fixture.
struct SketchExporter {
    struct Result: Equatable {
        let data: Data
        let side: Int
        let format: Format
        let attempts: [Attempt]
    }

    /// One encoding attempt, in the order the pipeline tried it. Exposed so
    /// tests and diagnostics can prove the fallback ran.
    struct Attempt: Equatable {
        let side: Int
        let format: Format
        let bytes: Int
    }

    enum Format: String, Equatable {
        case png
        case jpeg
    }

    enum ExportError: Error, Equatable {
        case renderFailed
        case cannotFit(attempts: [Attempt])
    }

    static let exportSide = 1600
    static let retrySide = 1200
    static let borderPixels = 24
    /// PNG is tried only up to this size even when the overall budget is
    /// larger; past it JPEG is the better trade (spec 7.2).
    static let pngTryLimitBytes = 500 * 1024
    /// The protocol's single-image cap (`remote.MaxChatImageBytes`), mirrored
    /// by `ComposerImage.maxTotalBytes`.
    static let defaultBudgetBytes = ComposerImage.maxTotalBytes
    static let jpegQuality: CGFloat = 0.82
    /// Only the smallest rendered side drops quality further, and only when
    /// that is the only way to stay inside the budget (spec 7.2).
    static let jpegFallbackQualities: [CGFloat] = [0.72, 0.62, 0.52, 0.42, 0.32]

    let budgetBytes: Int

    init(budgetBytes: Int = SketchExporter.defaultBudgetBytes) {
        self.budgetBytes = max(1, budgetBytes)
    }

    // MARK: - Public

    /// The image bytes for one page: 1600 × 1600 PNG when it fits, otherwise
    /// the first JPEG / 1200 px result at or under `budgetBytes`.
    func export(page: SketchPage) async throws -> Data {
        try await exportResult(page: page).data
    }

    func exportResult(page: SketchPage) async throws -> Result {
        let drawing = page.drawing
        let overlays = page.overlayItems
        let budgetBytes = budgetBytes
        // Rendering and encoding stay off the main thread; only the immutable
        // drawing and item values cross over.
        return try await Task.detached(priority: .userInitiated) {
            try Self.renderAndEncode(
                drawing: drawing,
                overlays: overlays,
                budgetBytes: budgetBytes
            )
        }.value
    }

    // MARK: - Rendering

    /// The composed page: white background, 24 px white border, ink first,
    /// then shapes and text. Shared by the sender, thumbnails and tests.
    static func renderImage(
        drawing: PKDrawing,
        overlays: [SketchOverlayItem],
        side: Int,
        borderPixels: Int = SketchExporter.borderPixels
    ) -> UIImage? {
        guard side > 2 * borderPixels, side > 0 else { return nil }
        let paper = SketchPage.paperSide
        let content = CGFloat(side - 2 * borderPixels)
        let scale = content / paper

        guard let context = CGContext(
            data: nil,
            width: side,
            height: side,
            bitsPerComponent: 8,
            bytesPerRow: 0,
            space: CGColorSpaceCreateDeviceRGB(),
            bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue
        ) else {
            return nil
        }

        context.setFillColor(UIColor.white.cgColor)
        context.fill(CGRect(x: 0, y: 0, width: side, height: side))

        // UIKit orientation: origin top-left, y down, so page coordinates and
        // text drawing match the editor.
        context.translateBy(x: 0, y: CGFloat(side))
        context.scaleBy(x: 1, y: -1)
        context.translateBy(x: CGFloat(borderPixels), y: CGFloat(borderPixels))
        context.scaleBy(x: scale, y: scale)

        let ink = drawing.image(
            from: CGRect(x: 0, y: 0, width: paper, height: paper),
            scale: scale
        )

        // Draw both through the UIKit context: it is y-down like the page, so
        // the ink image is not mirrored. The exporter and the editor therefore
        // agree on every coordinate.
        UIGraphicsPushContext(context)
        ink.draw(in: CGRect(x: 0, y: 0, width: paper, height: paper))
        SketchOverlayRenderer.draw(overlays)
        UIGraphicsPopContext()

        guard let composed = context.makeImage() else { return nil }
        return UIImage(cgImage: composed, scale: 1, orientation: .up)
    }

    // MARK: - Encoding ladder

    private static func renderAndEncode(
        drawing: PKDrawing,
        overlays: [SketchOverlayItem],
        budgetBytes: Int
    ) throws -> Result {
        var attempts: [Attempt] = []

        for (index, side) in [exportSide, retrySide].enumerated() {
            guard let image = renderImage(
                drawing: drawing,
                overlays: overlays,
                side: side
            ) else {
                throw ExportError.renderFailed
            }
            guard let png = image.pngData() else {
                throw ExportError.renderFailed
            }
            attempts.append(Attempt(side: side, format: .png, bytes: png.count))
            if png.count <= min(pngTryLimitBytes, budgetBytes) {
                return Result(
                    data: png,
                    side: side,
                    format: .png,
                    attempts: attempts
                )
            }

            var qualities: [CGFloat] = [jpegQuality]
            if index == 1 {
                qualities += jpegFallbackQualities
            }
            for quality in qualities {
                guard let jpeg = image.jpegData(compressionQuality: quality) else {
                    throw ExportError.renderFailed
                }
                attempts.append(
                    Attempt(side: side, format: .jpeg, bytes: jpeg.count)
                )
                if jpeg.count <= budgetBytes {
                    return Result(
                        data: jpeg,
                        side: side,
                        format: .jpeg,
                        attempts: attempts
                    )
                }
            }
        }

        throw ExportError.cannotFit(attempts: attempts)
    }
}
