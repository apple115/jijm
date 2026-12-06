import AVFoundation
import CoreGraphics
import Foundation
import XCTest
@testable import JijmMobile

final class ComputerProtocolTests: XCTestCase {
    func testScreenCastCapabilitySeparatesPlaybackAndInput() throws {
        let viewer = Data(#"{"screen_cast":{"available":true,"can_control":false}}"#.utf8)
        let controlling = Data(#"{"screen_cast":{"available":true,"can_control":true}}"#.utf8)
        let relay = Data(#"{"screen_cast":{"available":false,"can_control":false,"reason":"direct_connection_required"}}"#.utf8)
        let legacy = Data(#"{"server_version":"old"}"#.utf8)
        let decoder = JSONDecoder()
        XCTAssertEqual(try decoder.decode(HelloEventPayload.self, from: viewer).screenCast?.available, true)
        XCTAssertEqual(try decoder.decode(HelloEventPayload.self, from: viewer).screenCast?.canControl, false)
        XCTAssertEqual(try decoder.decode(HelloEventPayload.self, from: controlling).screenCast?.canControl, true)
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
        let renderer = ComputerVideoRenderer(layer: layer) { displayed.fulfill() }
        defer { renderer.stop() }
        renderer.enqueue(
            ComputerFrameHeaderPayload(seq: 1, width: 64, height: 64, mediaType: "video/h264", keyframe: true),
            data: payload
        )
        await fulfillment(of: [displayed], timeout: 3)
    }

    func testWindowsResultDecodesAndFallsBackToDefaults() throws {
        let json = """
        {
          "windows": [
            {
              "id": 7,
              "pid": 123,
              "owner": "Finder",
              "name": "Documents",
              "x": 10,
              "y": 25,
              "w": 800,
              "h": 600,
              "on_screen": true
            },
            { "name": "No id" }
          ],
          "permissions": {
            "screen_capture": true,
            "accessibility": false,
            "post_event": true
          },
          "status": "正在镜像 Finder · Documents",
          "mirrored": {
            "id": 7,
            "pid": 123,
            "owner": "Finder",
            "name": "Documents",
            "x": 10,
            "y": 25,
            "w": 800,
            "h": 600,
            "on_screen": true
          }
        }
        """
        let result = try JSONDecoder().decode(
            ComputerWindowsResultPayload.self,
            from: Data(json.utf8)
        )
        XCTAssertEqual(result.windows.count, 2)
        XCTAssertEqual(result.windows[0].id, 7)
        XCTAssertEqual(result.windows[0].pid, 123)
        XCTAssertEqual(result.windows[0].displayName, "Finder · Documents")
        XCTAssertEqual(result.windows[0].sizeText, "800 × 600")
        XCTAssertTrue(result.windows[0].onScreen)
        XCTAssertEqual(result.windows[1].id, 0)
        XCTAssertEqual(result.windows[1].owner, "")
        XCTAssertEqual(result.windows[1].w, 0)
        XCTAssertFalse(result.windows[1].onScreen)
        XCTAssertTrue(result.permissions.screenCapture)
        XCTAssertFalse(result.permissions.accessibility)
        XCTAssertTrue(result.permissions.postEvent)
        XCTAssertFalse(result.permissions.isComplete)
        XCTAssertEqual(result.status, "正在镜像 Finder · Documents")
        XCTAssertEqual(result.mirrored?.id, 7)
    }

    func testEmptyWindowsResultUsesDefaults() throws {
        let result = try JSONDecoder().decode(
            ComputerWindowsResultPayload.self,
            from: Data("{}".utf8)
        )
        XCTAssertTrue(result.windows.isEmpty)
        XCTAssertEqual(result.permissions, ComputerPermissionsPayload())
        XCTAssertEqual(result.status, "")
        XCTAssertNil(result.mirrored)
    }

    func testStateDecodesWatchingMirrorAndPermissions() throws {
        let json = """
        {
          "watching": true,
          "mirrored": true,
          "window": {"id": 4, "owner": "Safari", "name": "Start Page"},
          "permissions": {"screen_capture": true, "accessibility": true, "post_event": true},
          "status": "正在镜像 Safari · Start Page"
        }
        """
        let state = try JSONDecoder().decode(
            ComputerStatePayload.self,
            from: Data(json.utf8)
        )
        XCTAssertTrue(state.watching)
        XCTAssertTrue(state.mirrored)
        XCTAssertEqual(state.window?.id, 4)
        XCTAssertEqual(state.window?.displayName, "Safari · Start Page")
        XCTAssertTrue(state.permissions.isComplete)
        XCTAssertEqual(state.status, "正在镜像 Safari · Start Page")
        XCTAssertFalse(state.notWatching.watching)
        XCTAssertTrue(state.notWatching.mirrored)
        XCTAssertEqual(state.notWatching.window?.id, 4)
    }

    func testEmptyStateUsesDefaults() throws {
        let state = try JSONDecoder().decode(
            ComputerStatePayload.self,
            from: Data("{}".utf8)
        )
        XCTAssertFalse(state.watching)
        XCTAssertFalse(state.mirrored)
        XCTAssertNil(state.window)
        XCTAssertEqual(state.permissions, ComputerPermissionsPayload())
        XCTAssertEqual(state.status, "")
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

@MainActor
final class ComputerAppModelTests: XCTestCase {
    private var fake: FakeJijmClient!
    private var model: AppModel!
    private var defaults: UserDefaults!
    private var suiteName: String!
    private var docsURL: URL!

    override func setUp() async throws {
        suiteName = "jijm.computer.tests.\(UUID().uuidString)"
        defaults = UserDefaults(suiteName: suiteName)
        fake = FakeJijmClient()
        docsURL = FileManager.default.temporaryDirectory
            .appendingPathComponent("jijm-computer-tests-\(UUID().uuidString)", isDirectory: true)
            .appendingPathComponent("docs", isDirectory: true)
        model = AppModel(
            client: fake,
            calendar: .current,
            docs: try LocalDocs(directory: docsURL),
            defaults: defaults
        )
    }

    override func tearDown() async throws {
        defaults.removePersistentDomain(forName: suiteName)
        try? FileManager.default.removeItem(at: docsURL.deletingLastPathComponent())
    }

    private func window(id: UInt32 = 1) -> ComputerWindowPayload {
        ComputerWindowPayload(
            id: id,
            pid: 42,
            owner: "Fixture",
            name: "Window \(id)",
            x: 0,
            y: 0,
            w: 900,
            h: 600,
            onScreen: true
        )
    }

    private func videoHeader(seq: UInt64, width: Int = 900, height: Int = 600) -> ComputerFrameHeaderPayload {
        ComputerFrameHeaderPayload(
            seq: seq,
            width: width,
            height: height,
            atMS: Int64(seq) * 100,
            mediaType: "video/h264",
            keyframe: seq == 1
        )
    }

    private func ready() {
        fake.state = .ready
        model.handle(.state(.ready))
    }

    // MARK: State and frames

    func testComputerStateSelectsTheDesktopWindow() {
        ready()
        model.handle(.computerState(ComputerStatePayload(
            watching: true,
            mirrored: true,
            window: window(id: 9),
            permissions: ComputerPermissionsPayload(
                screenCapture: true,
                accessibility: true,
                postEvent: true
            ),
            status: "正在镜像 Fixture · Window 9"
        )))

        XCTAssertEqual(model.computerSelectedWindowID, 9)
        XCTAssertEqual(model.computerSelection?.id, 9)
        XCTAssertTrue(model.computerWatching)
        XCTAssertEqual(model.computerState?.status, "正在镜像 Fixture · Window 9")
    }

    func testScreenCastCapabilityExplainsUnavailabilityAndRecoversAfterReconnect() {
        ready()
        model.handle(.hello(HelloEventPayload(screenCast: ScreenCastCapability(
            available: false,
            canControl: false,
            reason: "direct_connection_required"
        ))))

        XCTAssertEqual(model.screenCastMenuHostID, "")
        XCTAssertNil(model.screenCastHostID)
        XCTAssertNotNil(model.screenCastUnavailableMessage(hostID: ""))
        XCTAssertEqual(model.screenCastUnavailableDetail(hostID: ""), "网络连接受限")

        model.handle(.hello(HelloEventPayload(screenCast: ScreenCastCapability(
            available: true,
            canControl: true,
            reason: nil
        ))))

        XCTAssertEqual(model.screenCastHostID, "")
        XCTAssertNil(model.screenCastUnavailableMessage(hostID: ""))
        XCTAssertTrue(model.screenCastControlHosts.contains(""))

        model.handle(.state(.disconnected))
        XCTAssertNil(model.screenCastMenuHostID)
        XCTAssertNil(model.screenCastHostID)

        ready()
        model.handle(.hello(HelloEventPayload(screenCast: ScreenCastCapability(
            available: true,
            canControl: false,
            reason: nil
        ))))
        XCTAssertEqual(model.screenCastHostID, "")
        XCTAssertFalse(model.screenCastControlHosts.contains(""))
    }

    func testDesktopWindowSwitchClearsTheOldFrameAndSeq() {
        ready()
        model.handle(.computerState(ComputerStatePayload(
            watching: true,
            mirrored: true,
            window: window(id: 1)
        )))
        model.handle(.computerFrame(ComputerFrameEvent(
            header: videoHeader(seq: 1),
            data: Data([0x01])
        )))
        XCTAssertEqual(model.computerFrameSeq, 1)
        XCTAssertNotNil(model.computerFrame)

        model.handle(.computerState(ComputerStatePayload(
            watching: true,
            mirrored: true,
            window: window(id: 2)
        )))
        XCTAssertEqual(model.computerSelectedWindowID, 2)
        XCTAssertNil(model.computerFrame)
        XCTAssertEqual(model.computerFrameSeq, 0)
    }

    func testFramesDropWhenSeqIsNotNewer() {
        ready()
        model.handle(.computerFrame(ComputerFrameEvent(
            header: videoHeader(seq: 2),
            data: Data([0x02])
        )))
        XCTAssertEqual(model.computerFrameSeq, 2)
        XCTAssertEqual(model.computerFrame?.data, Data([0x02]))

        model.handle(.computerFrame(ComputerFrameEvent(
            header: videoHeader(seq: 1),
            data: Data([0x01])
        )))
        XCTAssertEqual(model.computerFrameSeq, 2)
        XCTAssertEqual(model.computerFrame?.data, Data([0x02]))

        model.handle(.computerFrame(ComputerFrameEvent(
            header: videoHeader(seq: 3),
            data: Data([0x03])
        )))
        XCTAssertEqual(model.computerFrameSeq, 3)
        XCTAssertEqual(model.computerFrame?.data, Data([0x03]))
        XCTAssertTrue(model.computerFrame?.isVideo == true)
    }

    func testJPEGFrameDecodesOffTheMainActor() async throws {
        ready()
        // 1x1 PNG; UIImage decodes the bytes regardless of the header's label.
        let png = try XCTUnwrap(Data(base64Encoded:
            "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+ip1sAAAAASUVORK5CYII="
        ))
        let header = ComputerFrameHeaderPayload(
            seq: 1,
            width: 1,
            height: 1,
            atMS: 1,
            mediaType: "image/jpeg",
            keyframe: true
        )
        model.handle(.computerFrame(ComputerFrameEvent(header: header, data: png)))

        for _ in 0..<100 where model.computerFrame?.image == nil {
            try? await Task.sleep(nanoseconds: 10_000_000)
        }
        XCTAssertNotNil(model.computerFrame?.image)
        XCTAssertEqual(model.computerFrame?.header.seq, 1)
    }

    func testDisconnectClearsStateButKeepsTheLastFrameAndSelection() {
        ready()
        model.handle(.computerState(ComputerStatePayload(
            watching: true,
            mirrored: true,
            window: window(id: 3),
            permissions: ComputerPermissionsPayload(
                screenCapture: true,
                accessibility: true,
                postEvent: true
            ),
            status: "正在镜像"
        )))
        model.handle(.computerFrame(ComputerFrameEvent(
            header: videoHeader(seq: 1),
            data: Data([0x01])
        )))

        model.handle(.state(.disconnected))

        XCTAssertNil(model.computerState)
        XCTAssertFalse(model.computerWatching)
        XCTAssertEqual(model.computerSelectedWindowID, 3)
        XCTAssertEqual(model.computerFrameSeq, 1)
        XCTAssertEqual(model.computerFrame?.data, Data([0x01]))
    }

    // MARK: Actions

    func testWatchSendsTheProfileAndAppliesTheState() async {
        ready()
        fake.computerWindowsResult = ComputerWindowsResultPayload(
            windows: [window(id: 1)],
            permissions: ComputerPermissionsPayload(
                screenCapture: true,
                accessibility: true,
                postEvent: true
            ),
            status: "正在镜像 Fixture · Window 1",
            mirrored: window(id: 1)
        )

        await model.watchComputer(windowID: 1)

        XCTAssertEqual(fake.computerWatches.count, 1)
        XCTAssertEqual(fake.computerWatches.first?.windowID, 1)
        XCTAssertEqual(fake.computerWatches.first?.profile, "auto")
        XCTAssertTrue(model.computerWatchDesired)
        XCTAssertTrue(model.computerWatching)
        XCTAssertEqual(model.computerSelectedWindowID, 1)
        XCTAssertNotNil(model.computerWatchStartedAt)
    }

    func testAutoProfileFallsBackToSaverOnACellularPath() async {
        ready()
        fake.computerNetworkExpensive = true
        fake.computerWindowsResult = ComputerWindowsResultPayload(
            windows: [window(id: 1)],
            mirrored: window(id: 1)
        )

        await model.watchComputer(windowID: 1)

        XCTAssertEqual(fake.computerWatches.first?.profile, "saver")
        XCTAssertTrue(model.computerShowsCellularSaver)
        XCTAssertEqual(model.computerProfile, "auto")
    }

    func testManualProfileDisablesTheCellularFallback() async {
        ready()
        fake.computerNetworkExpensive = true
        fake.computerWindowsResult = ComputerWindowsResultPayload(
            windows: [window(id: 1)],
            mirrored: window(id: 1)
        )
        model.setComputerProfile("sharp")

        await model.watchComputer(windowID: 1)

        XCTAssertEqual(fake.computerWatches.first?.profile, "sharp")
        XCTAssertFalse(model.computerShowsCellularSaver)
        XCTAssertTrue(model.computerProfileManual)
    }

    func testProfilePersistsAcrossModels() throws {
        model.setComputerProfile("saver")

        let second = AppModel(
            client: FakeJijmClient(),
            docs: try LocalDocs(directory: docsURL),
            defaults: defaults
        )

        XCTAssertEqual(second.computerProfile, "saver")
        XCTAssertTrue(second.computerProfileManual)
    }

    func testRefreshAdoptsTheMirroredWindowWithoutStreaming() async {
        ready()
        fake.computerWindowsResult = ComputerWindowsResultPayload(
            windows: [window(id: 5)],
            permissions: ComputerPermissionsPayload(
                screenCapture: true,
                accessibility: true,
                postEvent: true
            ),
            status: "正在镜像 Fixture · Window 5",
            mirrored: window(id: 5)
        )

        await model.refreshComputerWindows()

        XCTAssertEqual(model.computerWindows.map(\.id), [5])
        XCTAssertEqual(model.computerSelectedWindowID, 5)
        XCTAssertEqual(model.computerState?.status, "正在镜像 Fixture · Window 5")
        XCTAssertTrue(model.computerState?.mirrored == true)
        XCTAssertTrue(fake.computerWatches.isEmpty, "opening the tab must not start a stream")
    }

    func testPageAppearanceRewatchesAWindowTheDesktopStillMirrors() async {
        ready()
        let mirrored = window(id: 2)
        fake.computerWindowsResult = ComputerWindowsResultPayload(
            windows: [mirrored],
            mirrored: mirrored
        )
        // The first visit watched and then left the page; the desktop kept
        // mirroring the same window.
        await model.watchComputer(windowID: 2)
        await model.unwatchComputer()
        XCTAssertFalse(model.computerWatchDesired)

        await model.computerPageAppeared()

        XCTAssertEqual(fake.computerWatches.last?.windowID, 2)
        XCTAssertTrue(model.computerWatchDesired)
    }

    func testPageAppearanceResumesAfterTheDesktopDroppedTheMirror() async {
        ready()
        fake.computerWindowsResult = ComputerWindowsResultPayload(
            windows: [window(id: 2)],
            mirrored: window(id: 2)
        )
        await model.watchComputer(windowID: 2)
        await model.unwatchComputer()
        // The fixture has no desktop panel: unwatch released the shared mirror,
        // so the next refresh reports nothing mirrored.
        fake.computerWindowsResult = ComputerWindowsResultPayload(
            windows: [window(id: 2)],
            mirrored: nil
        )
        // The server pushes this state right after unwatch; it must not wipe
        // the remembered window.
        model.handle(.computerState(ComputerStatePayload(
            watching: false,
            mirrored: false,
            window: nil,
            status: "已停止"
        )))

        await model.computerPageAppeared()

        XCTAssertEqual(fake.computerWatches.last?.windowID, 2)
        XCTAssertTrue(model.computerWatchDesired)
        XCTAssertTrue(model.computerState?.watching == true)
    }

    func testDesktopStopClearsTheIntentToResume() async {
        ready()
        fake.computerWindowsResult = ComputerWindowsResultPayload(
            windows: [window(id: 2)],
            mirrored: window(id: 2)
        )
        await model.watchComputer(windowID: 2)

        // The desktop stopped the shared mirror while this page was open.
        model.handle(.computerState(ComputerStatePayload(
            watching: true,
            mirrored: false,
            window: nil,
            status: "已停止"
        )))
        await model.unwatchComputer()
        fake.computerWindowsResult = ComputerWindowsResultPayload(
            windows: [window(id: 2)],
            mirrored: nil
        )
        await model.computerPageAppeared()

        XCTAssertFalse(model.computerWatchDesired)
        XCTAssertEqual(fake.computerWatches.count, 1, "a desktop stop must not be undone by returning")
    }

    func testUnwatchClearsDesiredAndSendsTheRequest() async {
        ready()
        fake.computerWindowsResult = ComputerWindowsResultPayload(
            windows: [window(id: 1)],
            mirrored: window(id: 1)
        )
        await model.watchComputer(windowID: 1)
        await model.unwatchComputer()

        XCTAssertEqual(fake.computerUnwatches, 1)
        XCTAssertFalse(model.computerWatchDesired)
        XCTAssertFalse(model.computerWatching)
        XCTAssertTrue(model.computerState?.mirrored == true)
        XCTAssertFalse(model.computerState?.watching ?? true)
    }

    func testRefreshComputerReListsAndReArmsTheSelectedStream() async {
        ready()
        fake.computerWindowsResult = ComputerWindowsResultPayload(
            windows: [window(id: 1)],
            permissions: ComputerPermissionsPayload(
                screenCapture: true,
                accessibility: true,
                postEvent: true
            ),
            status: "正在镜像 Fixture · Window 1",
            mirrored: window(id: 1)
        )
        await model.watchComputer(windowID: 1)
        model.handle(.computerFrame(ComputerFrameEvent(
            header: videoHeader(seq: 4),
            data: Data([0x04])
        )))
        XCTAssertEqual(model.computerFrameSeq, 4)
        XCTAssertNotNil(model.computerFrame)

        await model.refreshComputer()

        XCTAssertEqual(fake.computerWindowRequests, 1)
        XCTAssertEqual(fake.computerWatches.count, 2, "refresh must re-arm the stream, not just re-list")
        XCTAssertEqual(fake.computerWatches.last?.windowID, 1)
        // The teardown is what closes the shared encoder, so the new watch
        // starts on a fresh one and its first frame is an IDR. It must be
        // sent before the watch, and it must not clear the page's intent.
        XCTAssertEqual(fake.computerUnwatches, 1)
        XCTAssertEqual(
            fake.computerCalls,
            ["watch:1", "windows", "unwatch", "watch:1"],
            "refresh must unwatch before it watches again"
        )
        XCTAssertEqual(model.computerFrameSeq, 0)
        XCTAssertNil(model.computerFrame)
        XCTAssertNil(model.computerFrameAt)
        XCTAssertTrue(model.computerWatching)
        XCTAssertTrue(model.computerWatchDesired)
    }

    func testRefreshWithoutASelectionDoesNotStartAStream() async {
        ready()
        fake.computerWindowsResult = ComputerWindowsResultPayload(
            windows: [],
            mirrored: nil
        )

        await model.refreshComputer()

        XCTAssertEqual(fake.computerWindowRequests, 1)
        XCTAssertTrue(fake.computerWatches.isEmpty)
        XCTAssertEqual(fake.computerUnwatches, 0, "nothing to tear down without a selection")
        XCTAssertFalse(model.computerWatchDesired)
    }

    func testStaleWatchResponseDoesNotOverwriteANewerWatch() async {
        ready()
        fake.computerWindowsResult = ComputerWindowsResultPayload(
            windows: [window(id: 1), window(id: 2)],
            mirrored: nil
        )
        fake.computerWatchDelays = [1: 120_000_000]

        let first = Task { await model.watchComputer(windowID: 1) }
        try? await Task.sleep(nanoseconds: 30_000_000)
        await model.watchComputer(windowID: 2)
        await first.value

        XCTAssertEqual(model.computerSelectedWindowID, 2)
        XCTAssertEqual(model.computerState?.window?.id, 2)
        XCTAssertTrue(model.computerWatching)
    }

    func testAppliedFrameRecordsItsArrivalTime() {
        ready()
        model.handle(.computerFrame(ComputerFrameEvent(
            header: videoHeader(seq: 1),
            data: Data([0x01])
        )))
        XCTAssertNotNil(model.computerFrameAt)

        let first = model.computerFrameAt
        // A duplicate seq is dropped, so it must not refresh the timestamp.
        model.handle(.computerFrame(ComputerFrameEvent(
            header: videoHeader(seq: 1),
            data: Data([0x02])
        )))
        XCTAssertEqual(first, model.computerFrameAt)
    }

    func testInputActionsForwardCoordinatesAndKeys() async {
        ready()
        await model.sendComputerClick(x: 0.25, y: 0.75, button: "right", clicks: 1)
        await model.sendComputerScroll(x: 0.5, y: 0.4, dx: -0.1, dy: 0.2)
        await model.sendComputerText("hello")
        await model.sendComputerKeys(["cmd+c"])

        XCTAssertEqual(fake.computerClicks.count, 1)
        XCTAssertEqual(fake.computerClicks.first?.x, 0.25)
        XCTAssertEqual(fake.computerClicks.first?.y, 0.75)
        XCTAssertEqual(fake.computerClicks.first?.button, "right")
        XCTAssertEqual(fake.computerClicks.first?.clicks, 1)
        XCTAssertEqual(fake.computerScrolls.first?.dx, -0.1)
        XCTAssertEqual(fake.computerScrolls.first?.dy, 0.2)
        XCTAssertEqual(fake.computerTypes.first?.text, "hello")
        XCTAssertEqual(fake.computerTypes.first?.enter, false)
        XCTAssertEqual(fake.computerKeyCalls, [["cmd+c"]])
    }

    func testComputerTypeRejectsMoreThan512Bytes() async {
        ready()
        let text = String(repeating: "字", count: 200) // 600 UTF-8 bytes
        let sent = await model.sendComputerText(text)

        XCTAssertFalse(sent)
        XCTAssertTrue(fake.computerTypes.isEmpty)
        XCTAssertEqual(model.notice, "一次最多输入 512 字节")
    }

    func testInputFailureRaisesANoticeWithoutTouchingTheFrame() async {
        ready()
        model.handle(.computerFrame(ComputerFrameEvent(
            header: videoHeader(seq: 1),
            data: Data([0x01])
        )))
        fake.nextComputerError = JijmClientError(code: "no_window")

        await model.sendComputerClick(x: 0.5, y: 0.5)

        XCTAssertEqual(model.notice, "没有镜像窗口")
        XCTAssertNotNil(model.computerFrame)
    }

    /// Spec §12.5: the Mac refuses mirroring over a relay unless its setting
    /// is on; the phone names the reason instead of showing the raw code.
    func testRelayComputerOffRaisesAUserFacingNotice() async {
        ready()
        fake.nextComputerError = JijmClientError(code: "relay_computer_off")

        await model.sendComputerClick(x: 0.5, y: 0.5)

        XCTAssertEqual(model.notice, "中转模式下未开启电脑画面")
    }
}

final class ComputerGestureTests: XCTestCase {
    /// 400x300 canvas; an 800x400 image letterboxes to 400x200 at y=50.
    private func mapping() -> ComputerCanvasMapping {
        ComputerCanvasMapping(
            canvasSize: CGSize(width: 400, height: 300),
            imageSize: CGSize(width: 800, height: 400)
        )
    }

    private func model() -> ComputerGestureModel {
        ComputerGestureModel(mapping: mapping())
    }

    // MARK: Coordinate mapping

    func testAspectFitLetterboxMapping() {
        let mapping = mapping()
        assertPoint(mapping.normalizedPoint(for: CGPoint(x: 200, y: 150)), 0.5, 0.5)
        assertPoint(mapping.normalizedPoint(for: CGPoint(x: 100, y: 50)), 0.25, 0)
        assertPoint(mapping.normalizedPoint(for: CGPoint(x: 300, y: 250)), 0.75, 1)
        XCTAssertNil(mapping.normalizedPoint(for: CGPoint(x: 200, y: 20)))
        XCTAssertNil(mapping.normalizedPoint(for: CGPoint(x: 200, y: 280)))
    }

    // MARK: Auto-fill

    func testPortraitCanvasWithLandscapeWindowStartsCoverCappedAtTwo() {
        var model = ComputerGestureModel()
        model.updateCanvas(size: CGSize(width: 390, height: 844))
        model.updateImageSize(CGSize(width: 900, height: 600))

        // Aspect-fit is 390x260; covering 844 points of height would need 3.25x.
        XCTAssertEqual(model.mapping.fillHeightZoom, 2, accuracy: 0.0001)
        XCTAssertEqual(model.mapping.zoom, 2, accuracy: 0.0001)
        XCTAssertEqual(model.mapping.offset, .zero)
        XCTAssertTrue(model.autoZoom)
    }

    func testPortraitCanvasUsesTheExactCoverZoomBelowTheCap() {
        var model = ComputerGestureModel()
        model.updateCanvas(size: CGSize(width: 300, height: 400))
        model.updateImageSize(CGSize(width: 800, height: 600))

        // Aspect-fit is 300x225; 400 / 225 = 1.78x covers the height.
        XCTAssertEqual(model.mapping.zoom, 400.0 / 225.0, accuracy: 0.0001)
        XCTAssertTrue(model.autoZoom)
    }

    func testLandscapeCanvasDoesNotAutoZoom() {
        var model = ComputerGestureModel()
        model.updateCanvas(size: CGSize(width: 700, height: 390))
        model.updateImageSize(CGSize(width: 800, height: 400))

        XCTAssertEqual(model.mapping.fillHeightZoom, 1, accuracy: 0.0001)
        XCTAssertEqual(model.mapping.zoom, 1, accuracy: 0.0001)
        XCTAssertEqual(model.mapping.offset, .zero)
    }

    func testPinchDisablesAutoZoom() {
        var model = ComputerGestureModel()
        model.updateCanvas(size: CGSize(width: 390, height: 844))
        model.updateImageSize(CGSize(width: 900, height: 600))
        XCTAssertEqual(model.mapping.zoom, 2, accuracy: 0.0001)

        model.beginPinch(anchor: CGPoint(x: 195, y: 422))
        XCTAssertFalse(model.autoZoom)

        model.updatePinch(magnification: 1)
        model.endPinch()
        model.updateCanvas(size: CGSize(width: 390, height: 700))
        XCTAssertEqual(model.mapping.zoom, 2, accuracy: 0.0001, "a resize must not override the pinch")
    }

    func testNewImageSizeReArmsAutoZoom() {
        var model = ComputerGestureModel()
        model.updateCanvas(size: CGSize(width: 390, height: 844))
        model.updateImageSize(CGSize(width: 900, height: 600))
        model.beginPinch(anchor: CGPoint(x: 195, y: 422))
        model.updatePinch(magnification: 0.5)
        model.endPinch()
        XCTAssertFalse(model.autoZoom)
        XCTAssertEqual(model.mapping.zoom, 1, accuracy: 0.0001)

        // A new window (or a window resize) re-arms the cover fit.
        model.updateImageSize(CGSize(width: 1200, height: 800))
        XCTAssertTrue(model.autoZoom)
        XCTAssertEqual(model.mapping.zoom, 2, accuracy: 0.0001)
    }

    func testZoomedPointUsesTheInverseTransform() {
        var mapping = mapping()
        mapping.zoom = 2
        mapping.offset = .zero

        assertPoint(mapping.normalizedPoint(for: CGPoint(x: 200, y: 150)), 0.5, 0.5)
        assertPoint(mapping.normalizedPoint(for: CGPoint(x: 0, y: 50)), 0.25, 0.25)

        mapping.offset = CGSize(width: 20, height: 10)
        assertPoint(mapping.normalizedPoint(for: CGPoint(x: 200, y: 150)), 0.475, 0.475)
    }

    func testScrollDeltaIsNormalizedAndDividedByZoom() {
        var mapping = mapping()
        let plain = mapping.normalizedScroll(from: CGSize(width: 40, height: 20))
        XCTAssertEqual(plain.dx, 0.1, accuracy: 0.0001)
        XCTAssertEqual(plain.dy, 0.1, accuracy: 0.0001)

        mapping.zoom = 2
        let zoomed = mapping.normalizedScroll(from: CGSize(width: 40, height: 20))
        XCTAssertEqual(zoomed.dx, 0.05, accuracy: 0.0001)
        XCTAssertEqual(zoomed.dy, 0.05, accuracy: 0.0001)
    }

    // MARK: Taps

    func testSingleTapExpiresAfter220ms() {
        var model = model()
        _ = model.dragChanged(at: CGPoint(x: 200, y: 150), translation: .zero, time: 0)
        let ended = model.dragEnded(
            at: CGPoint(x: 200, y: 150),
            translation: .zero,
            time: 0.05
        )
        XCTAssertTrue(ended.isEmpty)
        XCTAssertTrue(model.hasPendingClick)

        let early = model.expirePendingClick(at: 0.2)
        XCTAssertTrue(early.isEmpty)

        let actions = model.expirePendingClick(at: 0.28)
        XCTAssertEqual(actions, [.click(x: 0.5, y: 0.5, clicks: 1)])
        XCTAssertFalse(model.hasPendingClick)
    }

    func testSecondTapWithinWindowBecomesADoubleClick() {
        var model = model()
        let point = CGPoint(x: 200, y: 150)
        _ = model.dragChanged(at: point, translation: .zero, time: 0)
        _ = model.dragEnded(at: point, translation: .zero, time: 0.04)

        _ = model.dragChanged(at: CGPoint(x: 204, y: 152), translation: .zero, time: 0.18)
        let actions = model.dragEnded(
            at: CGPoint(x: 204, y: 152),
            translation: .zero,
            time: 0.22
        )

        XCTAssertEqual(actions, [.click(x: 0.51, y: 0.51, clicks: 2)])
        XCTAssertFalse(model.hasPendingClick)
        XCTAssertTrue(model.expirePendingClick(at: 1).isEmpty)
    }

    func testSecondTapTooFarAwayStartsItsOwnCandidate() {
        var model = model()
        _ = model.dragChanged(at: CGPoint(x: 80, y: 150), translation: .zero, time: 0)
        _ = model.dragEnded(at: CGPoint(x: 80, y: 150), translation: .zero, time: 0.04)

        _ = model.dragChanged(at: CGPoint(x: 300, y: 150), translation: .zero, time: 0.10)
        let actions = model.dragEnded(
            at: CGPoint(x: 300, y: 150),
            translation: .zero,
            time: 0.14
        )
        XCTAssertEqual(actions, [.click(x: 0.2, y: 0.5, clicks: 1)])

        // The new candidate was armed at 0.14, so it needs a full 220 ms.
        XCTAssertEqual(
            model.expirePendingClick(at: 0.40),
            [.click(x: 0.75, y: 0.5, clicks: 1)]
        )
    }

    func testTapOutsideTheLetterboxIsIgnored() {
        var model = model()
        _ = model.dragChanged(at: CGPoint(x: 200, y: 10), translation: .zero, time: 0)
        _ = model.dragEnded(at: CGPoint(x: 200, y: 10), translation: .zero, time: 0.04)

        XCTAssertFalse(model.hasPendingClick)
        XCTAssertTrue(model.expirePendingClick(at: 1).isEmpty)
    }

    // MARK: Long press

    func testLongPressSendsRightClickAndSuppressesTheLeftClick() {
        var model = model()
        let point = CGPoint(x: 200, y: 150)
        _ = model.dragChanged(at: point, translation: .zero, time: 0)

        XCTAssertTrue(model.fireLongPress(at: 0.4).isEmpty)
        XCTAssertEqual(
            model.fireLongPress(at: 0.56),
            [.rightClick(x: 0.5, y: 0.5)]
        )
        // Moving the same finger after the right click must not scroll too.
        XCTAssertTrue(model.dragChanged(
            at: point,
            translation: CGSize(width: 40, height: 0),
            time: 0.6
        ).isEmpty)
        XCTAssertTrue(model.dragEnded(
            at: point,
            translation: .zero,
            time: 0.7
        ).isEmpty)
        XCTAssertFalse(model.hasPendingClick)
    }

    func testMovingBeforeTheLongPressDeadlineCancelsIt() {
        var model = model()
        _ = model.dragChanged(
            at: CGPoint(x: 200, y: 150),
            translation: CGSize(width: 20, height: 0),
            time: 0.1
        )
        XCTAssertTrue(model.fireLongPress(at: 0.8).isEmpty)
    }

    // MARK: Drag scroll and pan

    func testDragScrollIsThrottledAndAccumulates() {
        var model = model()
        _ = model.dragChanged(
            at: CGPoint(x: 200, y: 150),
            translation: CGSize(width: 0, height: -40),
            time: 0
        )
        let first = model.dragChanged(
            at: CGPoint(x: 200, y: 150),
            translation: CGSize(width: 0, height: -40),
            time: 0.01
        )
        XCTAssertEqual(first.count, 0, "only one scroll per 40 ms")

        let second = model.dragChanged(
            at: CGPoint(x: 200, y: 150),
            translation: CGSize(width: 0, height: -58),
            time: 0.02
        )
        XCTAssertTrue(second.isEmpty, "still inside the throttle window")

        let third = model.dragChanged(
            at: CGPoint(x: 200, y: 150),
            translation: CGSize(width: 0, height: -58),
            time: 0.045
        )
        XCTAssertEqual(third.count, 1)
        guard case .scroll(let x, let y, let dx, let dy) = third[0] else {
            return XCTFail("expected scroll")
        }
        XCTAssertEqual(x, 0.5, accuracy: 0.0001)
        XCTAssertEqual(y, 0.5, accuracy: 0.0001)
        XCTAssertEqual(dx, 0, accuracy: 0.0001)
        XCTAssertEqual(dy, -0.09, accuracy: 0.0001)
    }

    func testFirstDragDeltaScrollsImmediately() {
        var model = model()
        let actions = model.dragChanged(
            at: CGPoint(x: 200, y: 150),
            translation: CGSize(width: 0, height: -40),
            time: 0
        )
        XCTAssertEqual(actions, [
            .scroll(x: 0.5, y: 0.5, dx: 0, dy: -0.2)
        ])
    }

    func testDragEndFlushesTheAccumulatedScroll() {
        var model = model()
        _ = model.dragChanged(
            at: CGPoint(x: 200, y: 150),
            translation: CGSize(width: 0, height: -40),
            time: 0
        )
        _ = model.dragChanged(
            at: CGPoint(x: 200, y: 150),
            translation: CGSize(width: 0, height: -50),
            time: 0.01
        )
        let ended = model.dragEnded(
            at: CGPoint(x: 200, y: 160),
            translation: CGSize(width: 0, height: -50),
            time: 0.02
        )
        guard case .scroll(_, _, _, let dy)? = ended.first else {
            return XCTFail("expected the pending scroll to flush")
        }
        XCTAssertEqual(dy, -0.05, accuracy: 0.0001)
    }

    func testZoomedSingleDragPansInsteadOfScrolling() {
        var model = model()
        model.mapping.zoom = 2
        _ = model.dragChanged(
            at: CGPoint(x: 200, y: 150),
            translation: CGSize(width: 20, height: 10),
            time: 0
        )
        XCTAssertEqual(model.mapping.offset, CGSize(width: 20, height: 10))

        _ = model.dragChanged(
            at: CGPoint(x: 200, y: 150),
            translation: CGSize(width: 30, height: 10),
            time: 0.02
        )
        XCTAssertEqual(model.mapping.offset, CGSize(width: 30, height: 10))
        XCTAssertTrue(model.dragEnded(
            at: CGPoint(x: 200, y: 150),
            translation: CGSize(width: 30, height: 10),
            time: 0.1
        ).isEmpty)
    }

    func testPanIsClampedToTheScaledImage() {
        var model = model()
        model.mapping.zoom = 2
        _ = model.dragChanged(
            at: CGPoint(x: 200, y: 150),
            translation: CGSize(width: 10_000, height: -10_000),
            time: 0
        )
        XCTAssertEqual(model.mapping.offset, CGSize(width: 200, height: -50))
    }

    // MARK: Pinch and two-finger scroll

    func testPinchScalesAroundTheAnchorAndResetsAtOne() {
        var model = model()
        let anchor = CGPoint(x: 300, y: 150)
        model.beginPinch(anchor: anchor)
        model.updatePinch(magnification: 2)
        XCTAssertEqual(model.mapping.zoom, 2)
        XCTAssertEqual(model.mapping.offset, CGSize(width: -100, height: 0))
        assertPoint(
            model.mapping.normalizedPoint(for: anchor),
            0.75,
            0.5,
            "the image point under the fingers must not move"
        )

        model.updatePinch(magnification: 10)
        XCTAssertEqual(model.mapping.zoom, 4)
        model.updatePinch(magnification: 0.25)
        XCTAssertEqual(model.mapping.zoom, 1)
        XCTAssertEqual(model.mapping.offset, .zero)
        model.endPinch()
    }

    func testTwoFingerDragScrollsAtTheGestureCenter() {
        var model = model()
        model.mapping.zoom = 2
        model.beginTwoFinger(at: CGPoint(x: 200, y: 150), time: 0)
        let actions = model.updateTwoFinger(
            translation: CGSize(width: 0, height: -30),
            time: 0
        )
        XCTAssertEqual(actions, [
            .scroll(x: 0.5, y: 0.5, dx: 0, dy: -0.075)
        ])
        XCTAssertTrue(model.endTwoFinger(time: 0.1).isEmpty)
        XCTAssertFalse(model.isTwoFingerScrolling)
    }

    func testTwoFingerPressDoesNotFireARightClick() {
        var model = model()
        let point = CGPoint(x: 200, y: 150)
        _ = model.dragChanged(at: point, translation: .zero, time: 0)
        model.beginTwoFinger(at: point, time: 0.1)

        XCTAssertTrue(model.fireLongPress(at: 1).isEmpty)
    }

    // MARK: Helpers

    private func assertPoint(
        _ point: CGPoint?,
        _ x: CGFloat,
        _ y: CGFloat,
        _ message: String = "",
        file: StaticString = #filePath,
        line: UInt = #line
    ) {
        guard let point else {
            return XCTFail("point is nil \(message)", file: file, line: line)
        }
        XCTAssertEqual(point.x, x, accuracy: 0.0001, message, file: file, line: line)
        XCTAssertEqual(point.y, y, accuracy: 0.0001, message, file: file, line: line)
    }
}

/// The mirror must stop spinning when the first frame never arrives; the
/// watchdog measures from the start of the watch in that case.
final class ComputerStalenessTests: XCTestCase {
    private let now = Date(timeIntervalSince1970: 1_000)

    func testNoWatchOrNoConnectionIsNeverStale() {
        XCTAssertFalse(ComputerStaleness.isStale(
            connected: false,
            watching: true,
            frameAt: nil,
            watchStartedAt: now.addingTimeInterval(-60),
            now: now
        ))
        XCTAssertFalse(ComputerStaleness.isStale(
            connected: true,
            watching: false,
            frameAt: nil,
            watchStartedAt: now.addingTimeInterval(-60),
            now: now
        ))
    }

    func testMissingFirstFrameGoesStaleAfterEightSeconds() {
        XCTAssertFalse(ComputerStaleness.isStale(
            connected: true,
            watching: true,
            frameAt: nil,
            watchStartedAt: now.addingTimeInterval(-7.9),
            now: now
        ))
        XCTAssertTrue(ComputerStaleness.isStale(
            connected: true,
            watching: true,
            frameAt: nil,
            watchStartedAt: now.addingTimeInterval(-8.1),
            now: now
        ))
    }

    func testNewestFrameIsTheReferenceOnceOneArrives() {
        XCTAssertFalse(ComputerStaleness.isStale(
            connected: true,
            watching: true,
            frameAt: now.addingTimeInterval(-1),
            watchStartedAt: now.addingTimeInterval(-60),
            now: now
        ))
        XCTAssertTrue(ComputerStaleness.isStale(
            connected: true,
            watching: true,
            frameAt: now.addingTimeInterval(-9),
            watchStartedAt: now,
            now: now
        ))
    }

    func testNoReferenceAtAllIsNotReportedStale() {
        XCTAssertFalse(ComputerStaleness.isStale(
            connected: true,
            watching: true,
            frameAt: nil,
            watchStartedAt: nil,
            now: now
        ))
    }
}
