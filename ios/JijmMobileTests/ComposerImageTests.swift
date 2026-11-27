import CoreGraphics
import Foundation
import ImageIO
import UIKit
import UniformTypeIdentifiers
import XCTest
@testable import JijmMobile

final class ComposerImageTests: XCTestCase {
    func testPrepareDownscalesLongEdgeAndPreservesAspectRatio() throws {
        let prepared = try ComposerImage.prepare(pngData(width: 2000, height: 800))

        XCTAssertEqual(prepared.width, 1568)
        XCTAssertEqual(prepared.height, 627)
        XCTAssertLessThanOrEqual(prepared.data.count, ComposerImage.maxTotalBytes)
        XCTAssertEqual(prepared.mediaType, "image/jpeg")
        assertJPEG(prepared.data, width: 1568, height: 627)
    }

    func testSmallPhotoKeepsItsSizeAndIsReencodedAsJPEG() throws {
        let prepared = try ComposerImage.prepare(pngData(width: 320, height: 200))

        XCTAssertEqual(prepared.width, 320)
        XCTAssertEqual(prepared.height, 200)
        XCTAssertEqual(prepared.mediaType, "image/jpeg")
        assertJPEG(prepared.data, width: 320, height: 200)
    }

    func testSequentialAttachmentsStayInsideTheSendBudget() throws {
        var remaining = ComposerImage.maxTotalBytes
        var total = 0

        for _ in 0..<ComposerImage.maxCount {
            let prepared = try ComposerImage.prepare(
                pngData(width: 1200, height: 900),
                maxBytes: remaining
            )
            XCTAssertGreaterThan(prepared.data.count, 0)
            XCTAssertLessThanOrEqual(prepared.data.count, remaining)
            remaining -= prepared.data.count
            total += prepared.data.count
        }

        XCTAssertLessThanOrEqual(total, ComposerImage.maxTotalBytes)
    }

    func testPrepareRejectsBytesThatAreNotAPicture() {
        XCTAssertThrowsError(try ComposerImage.prepare(Data("not a picture".utf8))) { error in
            XCTAssertEqual(error as? ComposerImage.Failure, .undecodable)
        }
    }

    func testPrepareReportsAnImpossibleBudget() {
        XCTAssertThrowsError(
            try ComposerImage.prepare(pngData(width: 320, height: 200), maxBytes: 0)
        ) { error in
            XCTAssertEqual(error as? ComposerImage.Failure, .tooLarge)
        }
    }

    func testDisplayNameIsStable() {
        XCTAssertEqual(ComposerImage.displayName(1), "图片 1.jpg")
        XCTAssertEqual(ComposerImage.displayName(4), "图片 4.jpg")
    }

    // MARK: - Paste routing

    func testPasteRoutePrefersImageBytesOverText() {
        let data = Data([0x89, 0x50, 0x4E, 0x47])
        XCTAssertEqual(
            ComposerPaste.route(imageData: [data], hasText: true),
            .images([data])
        )
    }

    func testPasteRouteKeepsTextWhenThereIsNoPicture() {
        XCTAssertEqual(ComposerPaste.route(imageData: [], hasText: true), .text)
        XCTAssertEqual(ComposerPaste.route(imageData: [], hasText: false), .none)
    }

    func testPasteImageDataReadsImageItemsAndIgnoresText() {
        let image = UIGraphicsImageRenderer(size: CGSize(width: 2, height: 2)).image {
            context in
            UIColor.systemBlue.setFill()
            context.fill(CGRect(x: 0, y: 0, width: 2, height: 2))
        }
        guard let png = image.pngData() else {
            return XCTFail("could not encode the test picture")
        }
        let payloads = ComposerPaste.imageData(from: [
            [
                UTType.utf8PlainText.identifier: "copied text",
                UTType.png.identifier: png
            ],
            [UTType.utf8PlainText.identifier: "no picture here"]
        ])
        XCTAssertEqual(payloads.count, 1)
        XCTAssertEqual(payloads.first, png)
    }

    func testPasteImageDataEncodesAUIKitImagePayload() {
        let image = UIGraphicsImageRenderer(size: CGSize(width: 2, height: 2)).image {
            context in
            UIColor.systemRed.setFill()
            context.fill(CGRect(x: 0, y: 0, width: 2, height: 2))
        }
        let payloads = ComposerPaste.imageData(from: [
            [UTType.tiff.identifier: image]
        ])
        XCTAssertEqual(payloads.count, 1)
        XCTAssertNotNil(CGImageSourceCreateWithData(payloads[0] as CFData, nil))
    }

    // MARK: - Helpers

    private func assertJPEG(_ data: Data, width: Int, height: Int) {
        XCTAssertEqual(Array(data.prefix(3)), [0xFF, 0xD8, 0xFF], "JPEG SOI marker")
        guard let source = CGImageSourceCreateWithData(data as CFData, nil),
              CGImageSourceGetType(source) as String? == UTType.jpeg.identifier,
              let properties = CGImageSourceCopyPropertiesAtIndex(source, 0, nil)
                as? [CFString: Any],
              let decodedWidth = (properties[kCGImagePropertyPixelWidth] as? NSNumber)?.intValue,
              let decodedHeight = (properties[kCGImagePropertyPixelHeight] as? NSNumber)?.intValue
        else {
            XCTFail("prepared bytes are not a JPEG ImageIO can read")
            return
        }
        XCTAssertEqual(decodedWidth, width)
        XCTAssertEqual(decodedHeight, height)
    }

    /// A smooth two-axis gradient: cheap to encode, but detailed enough that
    /// JPEG quality and dimension changes are observable through the size.
    private func pngData(width: Int, height: Int) -> Data {
        let bytesPerRow = width * 4
        var pixels = [UInt8](repeating: 0, count: bytesPerRow * height)
        let maxX = max(width - 1, 1)
        let maxY = max(height - 1, 1)
        for y in 0..<height {
            for x in 0..<width {
                let offset = y * bytesPerRow + x * 4
                pixels[offset] = UInt8((x * 255) / maxX)
                pixels[offset + 1] = UInt8((y * 255) / maxY)
                pixels[offset + 2] = 0x80
                pixels[offset + 3] = 0xFF
            }
        }
        guard let provider = CGDataProvider(data: Data(pixels) as CFData),
              let image = CGImage(
                  width: width,
                  height: height,
                  bitsPerComponent: 8,
                  bitsPerPixel: 32,
                  bytesPerRow: bytesPerRow,
                  space: CGColorSpaceCreateDeviceRGB(),
                  bitmapInfo: CGBitmapInfo(
                      rawValue: CGImageAlphaInfo.premultipliedLast.rawValue
                  ),
                  provider: provider,
                  decode: nil,
                  shouldInterpolate: false,
                  intent: .defaultIntent
              )
        else {
            fatalError("could not create a test picture")
        }

        let output = NSMutableData()
        guard let destination = CGImageDestinationCreateWithData(
            output,
            UTType.png.identifier as CFString,
            1,
            nil
        ) else {
            fatalError("could not create a PNG destination")
        }
        CGImageDestinationAddImage(destination, image, nil)
        guard CGImageDestinationFinalize(destination) else {
            fatalError("could not encode the test picture")
        }
        return output as Data
    }
}
