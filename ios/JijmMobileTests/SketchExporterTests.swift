import PencilKit
import UIKit
import XCTest
@testable import JijmMobile

final class SketchExporterTests: XCTestCase {
    /// The page-side scale used by the exporter: a 24 px white inset leaves a
    /// 1552 px square for the 720 pt page.
    private let exportScale = CGFloat(1600 - 2 * 24) / SketchPage.paperSide

    // MARK: - Composition

    func testExportIncludesInkShapeAndTextWithoutGrid() async throws {
        let page = fixturePage()
        let data = try await SketchExporter().export(page: page)
        let image = try XCTUnwrap(UIImage(data: data))
        let cg = try XCTUnwrap(image.cgImage)

        XCTAssertEqual(cg.width, 1600)
        XCTAssertEqual(cg.height, 1600)

        // The rectangle's top edge: hollow stroke, no fill.
        XCTAssertTrue(
            hasDarkPixel(in: cg, pageRect: CGRect(x: 120, y: 76, width: 40, height: 10)),
            "the rectangle stroke is exported"
        )
        XCTAssertFalse(
            hasDarkPixel(in: cg, pageRect: CGRect(x: 150, y: 140, width: 60, height: 40)),
            "the rectangle stays hollow"
        )

        // The text box.
        XCTAssertTrue(
            hasDarkPixel(in: cg, pageRect: CGRect(x: 92, y: 298, width: 180, height: 30)),
            "the text is exported"
        )

        // A PencilKit ink stroke.
        XCTAssertTrue(
            hasDarkPixel(in: cg, pageRect: CGRect(x: 420, y: 400, width: 30, height: 30)),
            "the ink is exported"
        )

        // Page (600, 600) is a grid intersection (24 pt grid); with no content
        // near it the export must be pure white — the grid is a view-only aid.
        XCTAssertFalse(
            hasDarkPixel(in: cg, pageRect: CGRect(x: 592, y: 592, width: 16, height: 16)),
            "the 24 pt grid must not appear in the export"
        )
    }

    func testExportFits600KiB() async throws {
        let page = denseFixturePage()

        // Calibrate against the real encoder so the fixture does not need to be
        // gigantic: force a budget below what both 1600 px encodings produced.
        let fullImage = try XCTUnwrap(
            SketchExporter.renderImage(
                drawing: page.drawing,
                overlays: page.overlayItems,
                side: 1600
            )
        )
        let fullPNG = try XCTUnwrap(fullImage.pngData())
        let fullJPEG = try XCTUnwrap(fullImage.jpegData(compressionQuality: 0.82))
        let forcedBudget = max(
            8 * 1024,
            min(fullPNG.count, fullJPEG.count) * 3 / 4
        )

        let exporter = SketchExporter(budgetBytes: forcedBudget)
        let result = try await exporter.exportResult(page: page)

        XCTAssertLessThanOrEqual(
            result.data.count,
            forcedBudget,
            "the returned bytes respect the injected budget"
        )
        XCTAssertEqual(
            result.side,
            1200,
            "the 1600 px attempts cannot fit the forced budget, so the pipeline falls back"
        )
        XCTAssertEqual(UIImage(data: result.data)?.cgImage?.width, 1200)
        XCTAssertEqual(UIImage(data: result.data)?.cgImage?.height, 1200)
        XCTAssertTrue(
            result.attempts.contains { $0.side == 1600 },
            "the failed 1600 px attempts are reported"
        )
        XCTAssertTrue(
            result.attempts.contains { $0.side == 1200 },
            "the fallback attempts are reported"
        )
    }

    // MARK: - Fixtures

    private func fixturePage() -> SketchPage {
        let start = PKStrokePoint(
            location: CGPoint(x: 400, y: 400),
            timeOffset: 0,
            size: CGSize(width: 6, height: 6),
            opacity: 1,
            force: 1,
            azimuth: 0,
            altitude: .pi / 2
        )
        let end = PKStrokePoint(
            location: CGPoint(x: 480, y: 480),
            timeOffset: 0.1,
            size: CGSize(width: 6, height: 6),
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

        return SketchPage(
            name: "export fixture",
            createdMS: 0,
            updatedMS: 0,
            drawing: PKDrawing(strokes: [stroke]),
            overlayItems: [
                SketchOverlayItem(
                    kind: .rectangle,
                    frame: CGRect(x: 100, y: 80, width: 180, height: 140)
                ),
                SketchOverlayItem(
                    kind: .text,
                    frame: CGRect(x: 80, y: 295, width: 300, height: 60),
                    text: "列表不要卡片"
                )
            ]
        )
    }

    private func denseFixturePage() -> SketchPage {
        var strokes: [PKStroke] = []
        var seed: UInt64 = 0x5EED_1234
        func nextRandom(_ bound: CGFloat) -> CGFloat {
            seed = seed &* 6_364_136_223_846_793_005 &+ 1_442_695_040_888_963_407
            let value = Double(seed >> 11) / Double(UInt64(1) << 53)
            return CGFloat(value) * bound
        }

        for index in 0..<420 {
            let x = nextRandom(700)
            let y = nextRandom(700)
            let width = 1.5 + nextRandom(3)
            let start = PKStrokePoint(
                location: CGPoint(x: x, y: y),
                timeOffset: 0,
                size: CGSize(width: width, height: width),
                opacity: 1,
                force: 1,
                azimuth: 0,
                altitude: .pi / 2
            )
            let end = PKStrokePoint(
                location: CGPoint(x: x + 40 + nextRandom(120), y: y + 20 + nextRandom(100)),
                timeOffset: 0.1,
                size: CGSize(width: width, height: width),
                opacity: 1,
                force: 1,
                azimuth: 0,
                altitude: .pi / 2
            )
            let path = PKStrokePath(
                controlPoints: [start, end],
                creationDate: Date(timeIntervalSince1970: 0)
            )
            strokes.append(PKStroke(ink: PKInk(.pen, color: .black), path: path))
        }

        return SketchPage(
            name: "dense fixture",
            createdMS: 0,
            updatedMS: 0,
            drawing: PKDrawing(strokes: strokes),
            overlayItems: [
                SketchOverlayItem(
                    kind: .ellipse,
                    frame: CGRect(x: 40, y: 40, width: 400, height: 300)
                ),
                SketchOverlayItem(
                    kind: .text,
                    frame: CGRect(x: 60, y: 380, width: 500, height: 80),
                    text: "dense export fixture with hand-written text"
                )
            ]
        )
    }

    // MARK: - Pixel sampling

    /// Converts a page-coordinate rect to its export-pixel rect, including the
    /// 24 px white border.
    private func pixelRect(_ pageRect: CGRect) -> CGRect {
        CGRect(
            x: 24 + pageRect.origin.x * exportScale,
            y: 24 + pageRect.origin.y * exportScale,
            width: pageRect.width * exportScale,
            height: pageRect.height * exportScale
        )
    }

    private func hasDarkPixel(in image: CGImage, pageRect: CGRect) -> Bool {
        let rect = pixelRect(pageRect).integral
        let x0 = max(0, Int(rect.minX))
        let y0 = max(0, Int(rect.minY))
        let x1 = min(image.width, Int(rect.maxX))
        let y1 = min(image.height, Int(rect.maxY))
        guard x1 > x0, y1 > y0 else { return false }
        for y in y0..<y1 {
            for x in x0..<x1 {
                let color = pixel(in: image, x: x, y: y)
                if color.red < 180 || color.green < 180 || color.blue < 180 {
                    return true
                }
            }
        }
        return false
    }

    private func pixel(
        in image: CGImage,
        x: Int,
        y: Int
    ) -> (red: UInt8, green: UInt8, blue: UInt8, alpha: UInt8) {
        guard let onePixel = image.cropping(
            to: CGRect(x: x, y: y, width: 1, height: 1)
        ) else {
            return (255, 255, 255, 255)
        }
        var bytes = [UInt8](repeating: 0, count: 4)
        bytes.withUnsafeMutableBytes { buffer in
            guard let context = CGContext(
                data: buffer.baseAddress,
                width: 1,
                height: 1,
                bitsPerComponent: 8,
                bytesPerRow: 4,
                space: CGColorSpaceCreateDeviceRGB(),
                bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue
            ) else { return }
            context.draw(onePixel, in: CGRect(x: 0, y: 0, width: 1, height: 1))
        }
        return (bytes[0], bytes[1], bytes[2], bytes[3])
    }
}
