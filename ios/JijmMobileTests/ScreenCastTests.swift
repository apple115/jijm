import AVFoundation
import CoreGraphics
import Foundation
import XCTest
@testable import JijmMobile

final class ScreenCastProtocolTests: XCTestCase {
    func testScreenCastCapabilitySeparatesPlaybackAndInput() throws {
        let viewer = Data(#"{"screen_cast":{"available":true,"can_control":false}}"#.utf8)
        let controlling = Data(#"{"screen_cast":{"available":true,"can_control":true,"virtual_display":true}}"#.utf8)
        let relay = Data(#"{"screen_cast":{"available":false,"can_control":false,"reason":"direct_connection_required"}}"#.utf8)
        let legacy = Data(#"{"server_version":"old"}"#.utf8)
        let decoder = JSONDecoder()
        XCTAssertEqual(try decoder.decode(HelloEventPayload.self, from: viewer).screenCast?.available, true)
        XCTAssertEqual(try decoder.decode(HelloEventPayload.self, from: viewer).screenCast?.canControl, false)
        XCTAssertEqual(try decoder.decode(HelloEventPayload.self, from: controlling).screenCast?.canControl, true)
        XCTAssertEqual(try decoder.decode(HelloEventPayload.self, from: controlling).screenCast?.virtualDisplay, true)
        XCTAssertEqual(
            try decoder.decode(HelloEventPayload.self, from: relay).screenCast?.reason,
            "direct_connection_required"
        )
        XCTAssertNil(try decoder.decode(HelloEventPayload.self, from: legacy).screenCast)
    }

    @MainActor
    func testScreenCastKeyframeReachesDisplayLayer() async throws {
        // 64-by-64 H.264 frame containing SPS, PPS and one IDR.
        let payload = try XCTUnwrap(Data(base64Encoded: "ABZnQsAK2hCbARAAAAMAEAAAAwAo8SJqAARozg/IAAAAH2WIhDoRigACGPHAAED2OAAIeUnJyddddddddddddeA="))
        let layer = AVSampleBufferDisplayLayer()
        let displayed = expectation(description: "decoded frame enqueued")
        let renderer = ComputerVideoRenderer(layer: layer, onDisplay: { displayed.fulfill() })
        defer { renderer.stop() }
        renderer.enqueue(
            ComputerFrameHeaderPayload(seq: 1, width: 64, height: 64, mediaType: "video/h264", keyframe: true),
            data: payload
        )
        await fulfillment(of: [displayed], timeout: 3)
    }

    func testHEVCParameterSetsParseAndVideoDetection() {
        // uint16 VPS | VPS | uint16 SPS | SPS | uint16 PPS | PPS | access unit
        let payload = Data([0, 1, 0x40, 0, 2, 0x42, 0x01, 0, 3, 0x44, 0x01, 0x02, 0x27, 0x01])
        let sets = HEVCParameterSets.parse(payload)
        XCTAssertEqual(sets?.vps, Data([0x40]))
        XCTAssertEqual(sets?.sps, Data([0x42, 0x01]))
        XCTAssertEqual(sets?.pps, Data([0x44, 0x01, 0x02]))
        XCTAssertEqual(sets?.accessUnit, Data([0x27, 0x01]))
        XCTAssertNil(HEVCParameterSets.parse(Data([0, 5, 0x40])))

        let hevcHeader = ComputerFrameHeaderPayload(
            seq: 1, width: 64, height: 64, mediaType: "video/hevc", keyframe: true)
        XCTAssertTrue(hevcHeader.isVideo)
    }

    func testStatsCollectorCountsGapsFreezesAndResetsWindow() {
        let collector = ScreenCastStatsCollector()
        let t0 = Date(timeIntervalSince1970: 1_700_000_000)
        collector.record(seq: 1, now: t0)
        collector.record(seq: 2, now: t0.addingTimeInterval(0.016))
        collector.record(seq: 4, now: t0.addingTimeInterval(0.032)) // one missing seq
        collector.record(seq: 5, now: t0.addingTimeInterval(0.5)) // >200ms arrival gap
        collector.recordKeyFrameRequest()

        let snap = collector.snapshot(now: t0.addingTimeInterval(2))
        XCTAssertEqual(snap.receivedFrames, 4)
        XCTAssertEqual(snap.seqGaps, 1)
        XCTAssertEqual(snap.freezes, 1)
        XCTAssertEqual(snap.keyframeRequests, 1)
        XCTAssertEqual(snap.windowMS, 2000)
        XCTAssertTrue(collector.hasReceivedAnyFrame)

        // Seq history carries over the snapshot boundary.
        collector.record(seq: 6, now: t0.addingTimeInterval(2.016))
        let next = collector.snapshot(now: t0.addingTimeInterval(4))
        XCTAssertEqual(next.receivedFrames, 1)
        XCTAssertEqual(next.seqGaps, 0)
        XCTAssertEqual(next.windowMS, 2000)
    }

    func testFrameHeaderDecodesH264AndDefaults() throws {
        let json = """
        {"seq":12,"width":1000,"height":625,"at_ms":1762500000000,
         "media_type":"video/h264","keyframe":true}
        """
        let header = try JSONDecoder().decode(
            ComputerFrameHeaderPayload.self,
            from: Data(json.utf8)
        )
        XCTAssertEqual(header.seq, 12)
        XCTAssertEqual(header.width, 1000)
        XCTAssertEqual(header.height, 625)
        XCTAssertEqual(header.atMS, 1762500000000)
        XCTAssertEqual(header.mediaType, "video/h264")
        XCTAssertTrue(header.keyframe)
        XCTAssertTrue(header.isVideo)

        let defaults = try JSONDecoder().decode(
            ComputerFrameHeaderPayload.self,
            from: Data("{}".utf8)
        )
        XCTAssertEqual(defaults.seq, 0)
        XCTAssertEqual(defaults.mediaType, "image/jpeg")
        XCTAssertTrue(defaults.keyframe)
        XCTAssertFalse(defaults.isVideo)
    }

    func testVirtualDisplayPresetSpecs() {
        let phonePortrait = CGSize(width: 393, height: 852)
        XCTAssertEqual(
            ScreenCastVirtualPreset.tall5x3.spec(for: phonePortrait, isPad: false),
            ScreenCastVirtualDisplay(width: 900, height: 1500, scale: 2)
        )
        XCTAssertEqual(
            ScreenCastVirtualPreset.tall6x3.spec(for: phonePortrait, isPad: false),
            ScreenCastVirtualDisplay(width: 840, height: 1680, scale: 2)
        )
        XCTAssertEqual(
            ScreenCastVirtualPreset.tall4x3.spec(for: phonePortrait, isPad: false),
            ScreenCastVirtualDisplay(width: 960, height: 1280, scale: 2)
        )

        let phoneLandscape = CGSize(width: 852, height: 393)
        let landscapeSpec = ScreenCastVirtualPreset.tall5x3.spec(for: phoneLandscape, isPad: false)
        XCTAssertGreaterThan(landscapeSpec.width, landscapeSpec.height)
        XCTAssertEqual(landscapeSpec.scale, 2)
    }
}

final class JijmBinaryFrameTests: XCTestCase {
    private let payload = Data([0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10])

    func testValidFrameParsesHeaderAndPayload() throws {
        let frame = makeFrame(
            event: "computer.frame",
            data: [
                "seq": 12,
                "width": 1000,
                "height": 625,
                "at_ms": 1762500000000,
                "media_type": "image/jpeg",
                "keyframe": false
            ],
            payload: payload
        )
        let parsed = try XCTUnwrap(JijmBinaryFrame.parse(frame))
        XCTAssertEqual(parsed.header.seq, 12)
        XCTAssertEqual(parsed.header.width, 1000)
        XCTAssertEqual(parsed.header.height, 625)
        XCTAssertEqual(parsed.header.atMS, 1762500000000)
        XCTAssertEqual(parsed.header.mediaType, "image/jpeg")
        XCTAssertFalse(parsed.header.keyframe)
        XCTAssertEqual(parsed.data, payload)
    }

    func testJSONFrameIsNotBinary() throws {
        let json = Data(#"{"event":"computer.frame","data":{}}"#.utf8)
        XCTAssertNil(try JijmBinaryFrame.parse(json))
    }

    func testHeaderLengthPastTheEndThrows() {
        var frame = Data([0x00, 0x00, 0x00, 0x10, 0x7B])
        frame.append(Data("{}".utf8))
        XCTAssertThrowsError(try JijmBinaryFrame.parse(frame))
    }

    func testTruncatedPrefixThrows() {
        XCTAssertThrowsError(try JijmBinaryFrame.parse(Data([0x00, 0x00, 0x00])))
        XCTAssertThrowsError(try JijmBinaryFrame.parse(Data()))
    }

    func testOtherBinaryEventIsIgnored() throws {
        let frame = makeFrame(event: "chat", data: [:], payload: payload)
        XCTAssertNil(try JijmBinaryFrame.parse(frame))
    }

    func testInvalidJSONHeaderThrows() {
        let header = Data("not json".utf8)
        var frame = Data([0x00])
        frame.append(contentsOf: bigEndian(UInt32(header.count)))
        frame.append(header)
        frame.append(payload)
        XCTAssertThrowsError(try JijmBinaryFrame.parse(frame))
    }

    func testFrameWithoutDataThrows() {
        let header = Data(#"{"event":"computer.frame"}"#.utf8)
        var frame = Data([0x00])
        frame.append(contentsOf: bigEndian(UInt32(header.count)))
        frame.append(header)
        XCTAssertThrowsError(try JijmBinaryFrame.parse(frame))
    }

    func testEmptyPayloadIsAllowed() throws {
        let frame = makeFrame(
            event: "computer.frame",
            data: ["seq": 1, "width": 2, "height": 2],
            payload: Data()
        )
        let parsed = try XCTUnwrap(JijmBinaryFrame.parse(frame))
        XCTAssertEqual(parsed.data, Data())
    }

    private func makeFrame(
        event: String,
        data: [String: Any],
        payload: Data
    ) -> Data {
        let envelope: [String: Any] = ["event": event, "data": data]
        let header = try! JSONSerialization.data(withJSONObject: envelope)
        var frame = Data([JijmBinaryFrame.marker])
        frame.append(contentsOf: bigEndian(UInt32(header.count)))
        frame.append(header)
        frame.append(payload)
        return frame
    }

    private func bigEndian(_ value: UInt32) -> [UInt8] {
        [
            UInt8((value >> 24) & 0xFF),
            UInt8((value >> 16) & 0xFF),
            UInt8((value >> 8) & 0xFF),
            UInt8(value & 0xFF)
        ]
    }
}
