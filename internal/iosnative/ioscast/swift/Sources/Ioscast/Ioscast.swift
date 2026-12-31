import AVFoundation
import AVKit
import CoreMedia
import CoreVideo
import QuartzCore
import VideoToolbox
#if canImport(UIKit)
import UIKit
#elseif canImport(AppKit)
import AppKit
#endif

@MainActor func makeCastView() -> any CastView {
#if os(iOS)
    IosCastViewImpl()
#else
    MacCastViewImpl()
#endif
}

#if canImport(UIKit)
@MainActor
final class IosCastViewImpl: UIView, CastView {
    private let videoLayerView = VideoLayerView()
    private let jpegView = UIImageView()
    private let cursorLayer = CALayer()
    private var renderer: VideoRenderer?
    private let pip = PiPController()

    private var needsKeyFrameCallback: (@Sendable () -> Void)?
    private var pipCallback: (@Sendable (Bool, String) -> Void)?

    private var cursorNX: Double = 0.5
    private var cursorNY: Double = 0.5
    private var sourceLogicalW: Double = 1000
    private var sourceLogicalH: Double = 1000
    private var cursorVisible = false
    private var cursorHidden = false
    private var cursorLogicalW: Double = 22
    private var cursorLogicalH: Double = 28
    private var cursorHotX: Double = 3
    private var cursorHotY: Double = 3

    override init(frame: CGRect) {
        super.init(frame: frame)
        backgroundColor = .black
        isUserInteractionEnabled = false

        videoLayerView.frame = bounds
        videoLayerView.autoresizingMask = [.flexibleWidth, .flexibleHeight]
        addSubview(videoLayerView)

        jpegView.frame = bounds
        jpegView.autoresizingMask = [.flexibleWidth, .flexibleHeight]
        jpegView.contentMode = .scaleAspectFit
        jpegView.backgroundColor = .black
        jpegView.isHidden = true
        addSubview(jpegView)

        cursorLayer.contentsGravity = .resize
        cursorLayer.contentsScale = UIScreen.main.scale
        cursorLayer.zPosition = 10
        cursorLayer.isHidden = true
        cursorLayer.contents = Self.makeDefaultArrowCursor().cgImage
        layer.addSublayer(cursorLayer)

        renderer = VideoRenderer(layer: videoLayerView.displayLayer) { [weak self] in
            self?.needsKeyFrameCallback?()
        }
        pip.onStateChanged = { [weak self] active, errMsg in
            self?.pipCallback?(active, errMsg ?? "")
        }
        pip.attach(layer: videoLayerView.displayLayer)
    }

    @available(*, unavailable)
    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    override func layoutSubviews() {
        super.layoutSubviews()
        updateCursorLayer()
    }

    func enqueueFrame(seq: UInt64, width: Int, height: Int, atMS: Int64, mediaType: String, keyframe: Bool, data: Data) {
        guard !data.isEmpty else { return }
        if mediaType == "image/jpeg" || mediaType == "image/png" {
            if let img = UIImage(data: data) {
                jpegView.image = img
                jpegView.isHidden = false
                videoLayerView.isHidden = true
            }
            return
        }
        if !jpegView.isHidden {
            jpegView.isHidden = true
        }
        if videoLayerView.isHidden {
            videoLayerView.isHidden = false
        }
        renderer?.enqueue(seq: seq, atMS: atMS, mediaType: mediaType, keyframe: keyframe, data: data)
    }

    func setCursorPosition(nx: Double, ny: Double, sourceLogicalW: Double, sourceLogicalH: Double, visible: Bool) {
        cursorNX = min(max(nx, 0), 1)
        cursorNY = min(max(ny, 0), 1)
        if sourceLogicalW > 1 {
            self.sourceLogicalW = sourceLogicalW
        }
        if sourceLogicalH > 1 {
            self.sourceLogicalH = sourceLogicalH
        }
        cursorVisible = visible
        updateCursorLayer()
    }

    func setCursorImage(png: Data, width: Double, height: Double, hotX: Double, hotY: Double, scale: Double, hidden: Bool) {
        cursorHidden = hidden
        if !hidden && !png.isEmpty, let img = UIImage(data: png, scale: CGFloat(max(scale, 1.0))), let cg = img.cgImage {
            cursorLayer.contents = cg
            cursorLayer.contentsScale = CGFloat(max(scale, 1.0))
            if width >= 1 && height >= 1 {
                cursorLogicalW = width
                cursorLogicalH = height
                cursorHotX = min(max(hotX, 0), width)
                cursorHotY = min(max(hotY, 0), height)
            }
        }
        updateCursorLayer()
    }

    private func updateCursorLayer() {
        CATransaction.begin()
        CATransaction.setDisableActions(true)
        defer { CATransaction.commit() }

        let w = bounds.width
        let h = bounds.height
        guard cursorVisible, !cursorHidden, w > 1, h > 1, cursorLogicalW > 0, cursorLogicalH > 0 else {
            cursorLayer.isHidden = true
            return
        }
        let displayScale = sourceLogicalW > 1 ? (w / CGFloat(sourceLogicalW)) : 1.0
        var drawW = max(1, CGFloat(cursorLogicalW) * displayScale)
        var drawH = max(1, CGFloat(cursorLogicalH) * displayScale)
        if drawH < 18.0 {
            let boost = 18.0 / drawH
            drawW *= boost
            drawH = 18.0
        }
        let anchorX = min(max(CGFloat(cursorHotX / cursorLogicalW), 0), 1)
        let anchorY = min(max(CGFloat(cursorHotY / cursorLogicalH), 0), 1)
        cursorLayer.anchorPoint = CGPoint(x: anchorX, y: anchorY)
        cursorLayer.bounds = CGRect(x: 0, y: 0, width: drawW, height: drawH)
        cursorLayer.position = CGPoint(x: CGFloat(cursorNX) * w, y: CGFloat(cursorNY) * h)
        cursorLayer.isHidden = false
    }

    private static func makeDefaultArrowCursor() -> UIImage {
        let size = CGSize(width: 22, height: 28)
        let fmt = UIGraphicsImageRendererFormat.default()
        fmt.scale = 3.0
        fmt.opaque = false
        let renderer = UIGraphicsImageRenderer(size: size, format: fmt)
        return renderer.image { ctx in
            let path = UIBezierPath()
            path.move(to: CGPoint(x: 3, y: 3))
            path.addLine(to: CGPoint(x: 3, y: 21))
            path.addLine(to: CGPoint(x: 8.2, y: 16.4))
            path.addLine(to: CGPoint(x: 12.1, y: 24.5))
            path.addLine(to: CGPoint(x: 15.2, y: 23.0))
            path.addLine(to: CGPoint(x: 11.4, y: 15.0))
            path.addLine(to: CGPoint(x: 17.8, y: 15.0))
            path.close()
            path.lineJoinStyle = .round
            path.lineCapStyle = .round

            ctx.cgContext.setShadow(offset: CGSize(width: 0, height: 1), blur: 2, color: UIColor.black.withAlphaComponent(0.35).cgColor)
            UIColor.white.setStroke()
            path.lineWidth = 2.6
            path.stroke()

            ctx.cgContext.setShadow(offset: .zero, blur: 0, color: nil)
            UIColor.black.setFill()
            path.fill()
        }
    }

    func restartStream() {
        renderer?.restartStream()
    }

    func togglePiP() {
        pip.toggle()
    }

    func piPSupported() -> Bool {
        pip.isSupported
    }

    func onNeedsKeyFrame(f: @escaping @Sendable () -> Void) -> any Closer {
        needsKeyFrameCallback = f
        return NativeCloser { [weak self] in
            self?.needsKeyFrameCallback = nil
        }
    }

    func onPiPChanged(f: @escaping @Sendable (Bool, String) -> Void) -> any Closer {
        pipCallback = f
        return NativeCloser { [weak self] in
            self?.pipCallback = nil
        }
    }

    func close() throws {
        needsKeyFrameCallback = nil
        pipCallback = nil
        pip.detach()
        renderer?.stop()
        renderer = nil
    }
}

private final class VideoLayerView: UIView {
    override class var layerClass: AnyClass {
        AVSampleBufferDisplayLayer.self
    }

    var displayLayer: AVSampleBufferDisplayLayer {
        layer as! AVSampleBufferDisplayLayer
    }

    override init(frame: CGRect) {
        super.init(frame: frame)
        isUserInteractionEnabled = false
        backgroundColor = .black
        displayLayer.videoGravity = .resizeAspect
    }

    @available(*, unavailable)
    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }
}

#endif

private final class VideoRenderer: @unchecked Sendable {
    private let decodeQueue = DispatchQueue(label: "dev.jijm.ioscast.decode", qos: .userInteractive)
    private let lock = NSLock()
    private weak var layer: AVSampleBufferDisplayLayer?
    private var session: VTDecompressionSession?
    private var format: CMVideoFormatDescription?
    private var waitingForKeyframe = true
    private var stopped = false
    private var lastSeq: UInt64?
    // Blocks dispatched to decodeQueue but not yet processed. Bounded
    // so a slow decoder/display cannot accumulate unbounded stale
    // frames: past the limit, P-frames are dropped (and a keyframe
    // requested) instead of decoding ever-older pictures.
    private var pendingDecode = 0
    private static let maxPendingDecode = 4
    private let onNeedsKeyFrame: @MainActor () -> Void

    init(layer: AVSampleBufferDisplayLayer, onNeedsKeyFrame: @escaping @MainActor () -> Void) {
        self.layer = layer
        self.onNeedsKeyFrame = onNeedsKeyFrame
    }

    deinit {
        stop()
    }

    func enqueue(seq: UInt64, atMS: Int64, mediaType: String, keyframe: Bool, data: Data) {
        lock.lock()
        if stopped {
            lock.unlock()
            return
        }
        if pendingDecode > Self.maxPendingDecode && !keyframe {
            let wasWaiting = waitingForKeyframe
            waitingForKeyframe = true
            lock.unlock()
            if !wasWaiting {
                let cb = onNeedsKeyFrame
                Task { @MainActor in cb() }
            }
            return
        }
        pendingDecode += 1
        lock.unlock()
        decodeQueue.async { [weak self] in
            guard let self else { return }
            defer {
                self.lock.lock()
                if self.pendingDecode > 0 { self.pendingDecode -= 1 }
                self.lock.unlock()
            }
            self.enqueueOnDecodeQueue(seq: seq, atMS: atMS, mediaType: mediaType, keyframe: keyframe, data: data)
        }
    }

    private func enqueueOnDecodeQueue(seq: UInt64, atMS: Int64, mediaType: String, keyframe: Bool, data: Data) {
        lock.lock()
        if stopped {
            lock.unlock()
            return
        }
        if let lastSeq, seq <= lastSeq {
            lock.unlock()
            return
        }
        lastSeq = seq
        let needsKeyframe = waitingForKeyframe
        let currentFormat = format
        lock.unlock()

        if keyframe {
            enqueueKeyframe(atMS: atMS, mediaType: mediaType, data: data)
            return
        }
        guard !needsKeyframe, let currentFormat else { return }
        guard let sample = SampleBufferBuilder.make(accessUnit: data, format: currentFormat, atMS: atMS, keyframe: false) else {
            failAndFlush()
            return
        }
        decode(sample)
    }

    func restartStream() {
        decodeQueue.async { [weak self] in
            guard let self else { return }
            self.failAndFlush()
            self.lock.lock()
            self.lastSeq = nil
            self.lock.unlock()
        }
    }

    func stop() {
        lock.lock()
        stopped = true
        let oldSession = session
        session = nil
        format = nil
        layer = nil
        waitingForKeyframe = true
        pendingDecode = 0
        lock.unlock()
        if let oldSession {
            VTDecompressionSessionInvalidate(oldSession)
            VTDecompressionSessionWaitForAsynchronousFrames(oldSession)
        }
    }

    private func enqueueKeyframe(atMS: Int64, mediaType: String, data: Data) {
        let parsed: (CMVideoFormatDescription, Data)?
        if mediaType == "video/hevc" {
            parsed = ParamSets.parseHEVC(data).flatMap { s in
                ParamSets.makeHEVCFormat(vps: s.vps, sps: s.sps, pps: s.pps).map { ($0, s.accessUnit) }
            }
        } else {
            parsed = ParamSets.parseH264(data).flatMap { s in
                ParamSets.makeH264Format(sps: s.sps, pps: s.pps).map { ($0, s.accessUnit) }
            }
        }
        guard let (description, accessUnit) = parsed else {
            failAndFlush()
            return
        }
        lock.lock()
        if stopped {
            lock.unlock()
            return
        }
        let same = format.map { CMFormatDescriptionEqual($0, otherFormatDescription: description) } ?? false
        if session == nil || !same {
            if let old = session {
                VTDecompressionSessionInvalidate(old)
            }
            session = makeSession(format: description)
        }
        format = description
        let ready = session != nil
        if ready { waitingForKeyframe = false }
        lock.unlock()

        guard ready, let sample = SampleBufferBuilder.make(accessUnit: accessUnit, format: description, atMS: atMS, keyframe: true) else {
            failAndFlush()
            return
        }
        decode(sample)
    }

    private func makeSession(format: CMVideoFormatDescription) -> VTDecompressionSession? {
        let attrs: [String: Any] = [
            kCVPixelBufferPixelFormatTypeKey as String: kCVPixelFormatType_420YpCbCr8BiPlanarVideoRange,
            kCVPixelBufferIOSurfacePropertiesKey as String: [:] as [String: Any]
        ]
        var cb = VTDecompressionOutputCallbackRecord(
            decompressionOutputCallback: Self.outputCallback,
            decompressionOutputRefCon: Unmanaged.passUnretained(self).toOpaque()
        )
        var created: VTDecompressionSession?
        let status = VTDecompressionSessionCreate(
            allocator: kCFAllocatorDefault,
            formatDescription: format,
            decoderSpecification: nil,
            imageBufferAttributes: attrs as CFDictionary,
            outputCallback: &cb,
            decompressionSessionOut: &created
        )
        return status == noErr ? created : nil
    }

    private func decode(_ sample: CMSampleBuffer) {
        lock.lock()
        let s = session
        lock.unlock()
        guard let s else {
            failAndFlush()
            return
        }
        var flags = VTDecodeInfoFlags()
        let decodeFlags: VTDecodeFrameFlags = [._EnableAsynchronousDecompression, ._EnableTemporalProcessing]
        if VTDecompressionSessionDecodeFrame(s, sampleBuffer: sample, flags: decodeFlags, frameRefcon: nil, infoFlagsOut: &flags) != noErr {
            failAndFlush()
        }
    }

    private static let outputCallback: VTDecompressionOutputCallback = { refcon, _, status, _, imageBuffer, pts, dur in
        guard let refcon else { return }
        let renderer = Unmanaged<VideoRenderer>.fromOpaque(refcon).takeUnretainedValue()
        renderer.handleOutput(status: status, imageBuffer: imageBuffer, pts: pts, dur: dur)
    }

    private func handleOutput(status: OSStatus, imageBuffer: CVImageBuffer?, pts: CMTime, dur: CMTime) {
        if status != noErr || imageBuffer == nil {
        }
        guard status == noErr, let imageBuffer,
              let sample = SampleBufferBuilder.makeDecoded(imageBuffer: imageBuffer, pts: pts, dur: dur) else {
            decodeQueue.async { [weak self] in self?.failAndFlush() }
            return
        }
        lock.lock()
        let layer = self.layer
        let isStopped = self.stopped
        lock.unlock()
        guard !isStopped, let layer else { return }
        if Self.layerStatus(layer) == .failed {
            decodeQueue.async { [weak self] in self?.failAndFlush() }
            return
        }
        Self.enqueueSample(sample, on: layer)
    }

    private static func layerStatus(_ layer: AVSampleBufferDisplayLayer) -> AVQueuedSampleBufferRenderingStatus {
        if #available(macOS 14.0, iOS 17.0, *) {
            return layer.sampleBufferRenderer.status
        }
        return layer.status
    }

    private static func enqueueSample(_ sample: CMSampleBuffer, on layer: AVSampleBufferDisplayLayer) {
        if #available(macOS 14.0, iOS 17.0, *) {
            layer.sampleBufferRenderer.enqueue(sample)
        } else {
            layer.enqueue(sample)
        }
    }

    private static func flushLayer(_ layer: AVSampleBufferDisplayLayer) {
        if #available(macOS 14.0, iOS 17.0, *) {
            layer.sampleBufferRenderer.flush()
        } else {
            layer.flush()
        }
    }

    private func failAndFlush() {
        lock.lock()
        if let old = session { VTDecompressionSessionInvalidate(old) }
        session = nil
        format = nil
        let wasWaiting = waitingForKeyframe
        waitingForKeyframe = true
        let layer = self.layer
        lock.unlock()
        if !wasWaiting {
            let cb = onNeedsKeyFrame
            Task { @MainActor in cb() }
        }
        if let layer {
            Self.flushLayer(layer)
        }
    }
}

private enum ParamSets {
    private static func readParam(_ data: Data, _ idx: inout Int, prefixBytes: Int) -> Data? {
        guard data.endIndex - idx >= prefixBytes else { return nil }
        var len = 0
        for i in 0..<prefixBytes {
            len = (len << 8) | Int(data[idx + i])
        }
        idx += prefixBytes
        guard len > 0, data.endIndex - idx >= len else { return nil }
        let slice = Data(data[idx..<idx + len])
        idx += len
        return slice
    }

    private static func isH264Type(_ nalu: Data, _ type: Int) -> Bool {
        guard let first = nalu.first else { return false }
        return Int(first & 0x1F) == type
    }

    private static func isHEVCType(_ nalu: Data, _ type: Int) -> Bool {
        guard let first = nalu.first else { return false }
        return Int((first >> 1) & 0x3F) == type
    }

    private static func parseH264(_ data: Data, prefixBytes: Int) -> (sps: Data, pps: Data, accessUnit: Data)? {
        var idx = data.startIndex
        guard let sps = readParam(data, &idx, prefixBytes: prefixBytes), isH264Type(sps, 7),
              let pps = readParam(data, &idx, prefixBytes: prefixBytes), isH264Type(pps, 8) else { return nil }
        return (sps, pps, Data(data[idx...]))
    }

    static func parseH264(_ data: Data) -> (sps: Data, pps: Data, accessUnit: Data)? {
        parseH264(data, prefixBytes: 2) ?? parseH264(data, prefixBytes: 4)
    }

    private static func parseHEVC(_ data: Data, prefixBytes: Int) -> (vps: Data, sps: Data, pps: Data, accessUnit: Data)? {
        var idx = data.startIndex
        guard let vps = readParam(data, &idx, prefixBytes: prefixBytes), isHEVCType(vps, 32),
              let sps = readParam(data, &idx, prefixBytes: prefixBytes), isHEVCType(sps, 33),
              let pps = readParam(data, &idx, prefixBytes: prefixBytes), isHEVCType(pps, 34) else { return nil }
        return (vps, sps, pps, Data(data[idx...]))
    }

    static func parseHEVC(_ data: Data) -> (vps: Data, sps: Data, pps: Data, accessUnit: Data)? {
        parseHEVC(data, prefixBytes: 2) ?? parseHEVC(data, prefixBytes: 4)
    }

    static func makeH264Format(sps: Data, pps: Data) -> CMVideoFormatDescription? {
        var desc: CMVideoFormatDescription?
        let status = sps.withUnsafeBytes { spsB -> OSStatus in
            pps.withUnsafeBytes { ppsB -> OSStatus in
                guard let sp = spsB.bindMemory(to: UInt8.self).baseAddress,
                      let pp = ppsB.bindMemory(to: UInt8.self).baseAddress else { return -1 }
                return CMVideoFormatDescriptionCreateFromH264ParameterSets(
                    allocator: kCFAllocatorDefault,
                    parameterSetCount: 2,
                    parameterSetPointers: [sp, pp],
                    parameterSetSizes: [sps.count, pps.count],
                    nalUnitHeaderLength: 4,
                    formatDescriptionOut: &desc
                )
            }
        }
        return status == noErr ? desc : nil
    }

    static func makeHEVCFormat(vps: Data, sps: Data, pps: Data) -> CMVideoFormatDescription? {
        var desc: CMVideoFormatDescription?
        let status = vps.withUnsafeBytes { vpsB -> OSStatus in
            sps.withUnsafeBytes { spsB -> OSStatus in
                pps.withUnsafeBytes { ppsB -> OSStatus in
                    guard let vp = vpsB.bindMemory(to: UInt8.self).baseAddress,
                          let sp = spsB.bindMemory(to: UInt8.self).baseAddress,
                          let pp = ppsB.bindMemory(to: UInt8.self).baseAddress else { return -1 }
                    return CMVideoFormatDescriptionCreateFromHEVCParameterSets(
                        allocator: kCFAllocatorDefault,
                        parameterSetCount: 3,
                        parameterSetPointers: [vp, sp, pp],
                        parameterSetSizes: [vps.count, sps.count, pps.count],
                        nalUnitHeaderLength: 4,
                        extensions: nil,
                        formatDescriptionOut: &desc
                    )
                }
            }
        }
        return status == noErr ? desc : nil
    }
}

private enum SampleBufferBuilder {
    static func make(accessUnit: Data, format: CMVideoFormatDescription, atMS: Int64, keyframe: Bool) -> CMSampleBuffer? {
        guard !accessUnit.isEmpty else { return nil }
        var block: CMBlockBuffer?
        let len = accessUnit.count
        guard CMBlockBufferCreateWithMemoryBlock(
            allocator: kCFAllocatorDefault, memoryBlock: nil, blockLength: len,
            blockAllocator: kCFAllocatorDefault, customBlockSource: nil,
            offsetToData: 0, dataLength: len, flags: 0, blockBufferOut: &block
        ) == kCMBlockBufferNoErr, let block else { return nil }
        let ok = accessUnit.withUnsafeBytes { bytes -> OSStatus in
            guard let base = bytes.baseAddress else { return -1 }
            return CMBlockBufferReplaceDataBytes(with: base, blockBuffer: block, offsetIntoDestination: 0, dataLength: len)
        }
        guard ok == kCMBlockBufferNoErr else { return nil }
        var timing = CMSampleTimingInfo(duration: .invalid, presentationTimeStamp: CMTime(value: CMTimeValue(atMS), timescale: 1000), decodeTimeStamp: .invalid)
        var size = len
        var sample: CMSampleBuffer?
        guard CMSampleBufferCreateReady(
            allocator: kCFAllocatorDefault, dataBuffer: block, formatDescription: format,
            sampleCount: 1, sampleTimingEntryCount: 1, sampleTimingArray: &timing,
            sampleSizeEntryCount: 1, sampleSizeArray: &size, sampleBufferOut: &sample
        ) == noErr, let sample else { return nil }
        if let arr = CMSampleBufferGetSampleAttachmentsArray(sample, createIfNecessary: true), CFArrayGetCount(arr) > 0 {
            let dict = unsafeBitCast(CFArrayGetValueAtIndex(arr, 0), to: CFMutableDictionary.self)
            CFDictionarySetValue(dict, Unmanaged.passUnretained(kCMSampleAttachmentKey_NotSync).toOpaque(),
                                 Unmanaged.passUnretained(keyframe ? kCFBooleanFalse : kCFBooleanTrue).toOpaque())
        }
        return sample
    }

    static func makeDecoded(imageBuffer: CVImageBuffer, pts: CMTime, dur: CMTime) -> CMSampleBuffer? {
        var fmt: CMVideoFormatDescription?
        guard CMVideoFormatDescriptionCreateForImageBuffer(allocator: kCFAllocatorDefault, imageBuffer: imageBuffer, formatDescriptionOut: &fmt) == noErr, let fmt else {
            return nil
        }
        var timing = CMSampleTimingInfo(duration: dur, presentationTimeStamp: pts, decodeTimeStamp: .invalid)
        var sample: CMSampleBuffer?
        guard CMSampleBufferCreateForImageBuffer(
            allocator: kCFAllocatorDefault, imageBuffer: imageBuffer, dataReady: true,
            makeDataReadyCallback: nil, refcon: nil, formatDescription: fmt, sampleTiming: &timing, sampleBufferOut: &sample
        ) == noErr, let sample else { return nil }
        if let arr = CMSampleBufferGetSampleAttachmentsArray(sample, createIfNecessary: true), CFArrayGetCount(arr) > 0 {
            let dict = unsafeBitCast(CFArrayGetValueAtIndex(arr, 0), to: CFMutableDictionary.self)
            CFDictionarySetValue(dict, Unmanaged.passUnretained(kCMSampleAttachmentKey_DisplayImmediately).toOpaque(),
                                 Unmanaged.passUnretained(kCFBooleanTrue).toOpaque())
        }
        return sample
    }
}

#if canImport(UIKit)
@MainActor
private final class PiPController: NSObject, AVPictureInPictureControllerDelegate, AVPictureInPictureSampleBufferPlaybackDelegate {
    let isSupported = AVPictureInPictureController.isPictureInPictureSupported()
    var onStateChanged: ((Bool, String?) -> Void)?

    private var controller: AVPictureInPictureController?
    private var layer: AVSampleBufferDisplayLayer?
    private var activatedAudio = false

    func attach(layer: AVSampleBufferDisplayLayer?) {
        guard self.layer !== layer else { return }
        detach()
        self.layer = layer
        guard isSupported, let layer else { return }
        let source = AVPictureInPictureController.ContentSource(sampleBufferDisplayLayer: layer, playbackDelegate: self)
        let c = AVPictureInPictureController(contentSource: source)
        c.delegate = self
        c.canStartPictureInPictureAutomaticallyFromInline = true
        controller = c
    }

    func toggle() {
        guard let c = controller else {
            onStateChanged?(false, "当前设备不支持画中画")
            return
        }
        if c.isPictureInPictureActive {
            c.stopPictureInPicture()
        } else {
            let s = AVAudioSession.sharedInstance()
            try? s.setCategory(.playback, mode: .moviePlayback)
            try? s.setActive(true)
            activatedAudio = true
            c.startPictureInPicture()
        }
    }

    func detach() {
        let old = controller
        if old?.isPictureInPictureActive == true { old?.stopPictureInPicture() }
        old?.delegate = nil
        old?.contentSource = nil
        controller = nil
        layer = nil
        if activatedAudio {
            activatedAudio = false
            try? AVAudioSession.sharedInstance().setActive(false, options: .notifyOthersOnDeactivation)
        }
    }

    func pictureInPictureControllerDidStartPictureInPicture(_ controller: AVPictureInPictureController) {
        onStateChanged?(true, nil)
    }

    func pictureInPictureController(_ controller: AVPictureInPictureController, failedToStartPictureInPictureWithError error: any Error) {
        onStateChanged?(false, error.localizedDescription)
    }

    func pictureInPictureControllerDidStopPictureInPicture(_ controller: AVPictureInPictureController) {
        onStateChanged?(false, nil)
    }

    func pictureInPictureController(_ pictureInPictureController: AVPictureInPictureController, setPlaying playing: Bool) {}
    func pictureInPictureControllerTimeRangeForPlayback(_ pictureInPictureController: AVPictureInPictureController) -> CMTimeRange {
        CMTimeRange(start: .zero, duration: .positiveInfinity)
    }
    func pictureInPictureControllerIsPlaybackPaused(_ pictureInPictureController: AVPictureInPictureController) -> Bool { false }
    func pictureInPictureController(_ pictureInPictureController: AVPictureInPictureController, didTransitionToRenderSize newRenderSize: CMVideoDimensions) {}
    func pictureInPictureController(_ pictureInPictureController: AVPictureInPictureController, skipByInterval skipInterval: CMTime, completion completionHandler: @escaping () -> Void) {
        completionHandler()
    }
}
#endif

#if os(macOS)
@MainActor
private final class MacCastViewImpl: NSView, CastView {
    private let videoLayerView = MacVideoLayerView()
    private let imageView = NSImageView()
    private let cursorView = NSImageView()
    private var renderer: VideoRenderer?
    private var needsKeyFrameCallback: (@Sendable () -> Void)?
    private var pipCallback: (@Sendable (Bool, String) -> Void)?

    private var cursorNX: Double = 0.5
    private var cursorNY: Double = 0.5
    private var sourceLogicalW: Double = 1000
    private var sourceLogicalH: Double = 1000
    private var cursorVisible = false
    private var cursorHidden = false
    private var cursorLogicalW: Double = 22
    private var cursorLogicalH: Double = 28
    private var cursorHotX: Double = 3
    private var cursorHotY: Double = 3

    override var isFlipped: Bool { true }

    override init(frame: CGRect) {
        super.init(frame: frame)
        wantsLayer = true
        layer?.backgroundColor = NSColor.black.cgColor

        videoLayerView.frame = bounds
        videoLayerView.autoresizingMask = [.width, .height]
        addSubview(videoLayerView)

        imageView.frame = bounds
        imageView.autoresizingMask = [.width, .height]
        imageView.imageScaling = .scaleProportionallyUpOrDown
        imageView.imageAlignment = .alignCenter
        imageView.isHidden = true
        addSubview(imageView)

        cursorView.imageScaling = .scaleAxesIndependently
        cursorView.image = NSCursor.arrow.image
        cursorView.isHidden = true
        addSubview(cursorView)

        renderer = VideoRenderer(layer: videoLayerView.displayLayer) { [weak self] in
            self?.needsKeyFrameCallback?()
        }
    }

    @available(*, unavailable)
    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    override func layout() {
        super.layout()
        videoLayerView.frame = bounds
        imageView.frame = bounds
        updateCursorView()
    }

    func enqueueFrame(seq: UInt64, width: Int, height: Int, atMS: Int64, mediaType: String, keyframe: Bool, data: Data) {
        guard !data.isEmpty else { return }
        if mediaType == "image/jpeg" || mediaType == "image/png" {
            if let image = NSImage(data: data) {
                imageView.image = image
                imageView.isHidden = false
                videoLayerView.isHidden = true
            }
            return
        }
        if !imageView.isHidden {
            imageView.isHidden = true
        }
        if videoLayerView.isHidden {
            videoLayerView.isHidden = false
        }
        renderer?.enqueue(seq: seq, atMS: atMS, mediaType: mediaType, keyframe: keyframe, data: data)
    }

    func setCursorPosition(nx: Double, ny: Double, sourceLogicalW: Double, sourceLogicalH: Double, visible: Bool) {
        cursorNX = min(max(nx, 0), 1)
        cursorNY = min(max(ny, 0), 1)
        if sourceLogicalW > 1 {
            self.sourceLogicalW = sourceLogicalW
        }
        if sourceLogicalH > 1 {
            self.sourceLogicalH = sourceLogicalH
        }
        cursorVisible = visible
        updateCursorView()
    }

    func setCursorImage(png: Data, width: Double, height: Double, hotX: Double, hotY: Double, scale: Double, hidden: Bool) {
        cursorHidden = hidden
        if !hidden && !png.isEmpty, let image = NSImage(data: png) {
            cursorView.image = image
            if width >= 1 && height >= 1 {
                cursorLogicalW = width
                cursorLogicalH = height
                cursorHotX = min(max(hotX, 0), width)
                cursorHotY = min(max(hotY, 0), height)
            }
        }
        updateCursorView()
    }

    private func updateCursorView() {
        let w = bounds.width
        let h = bounds.height
        CATransaction.begin()
        CATransaction.setDisableActions(true)
        defer { CATransaction.commit() }
        guard cursorVisible, !cursorHidden, w > 1, h > 1, cursorLogicalW > 0, cursorLogicalH > 0 else {
            cursorView.isHidden = true
            return
        }
        let displayScale = sourceLogicalW > 1 ? (w / CGFloat(sourceLogicalW)) : 1.0
        var drawW = max(1, CGFloat(cursorLogicalW) * displayScale)
        var drawH = max(1, CGFloat(cursorLogicalH) * displayScale)
        if drawH < 18.0 {
            let boost = 18.0 / drawH
            drawW *= boost
            drawH = 18.0
        }
        let anchorX = min(max(CGFloat(cursorHotX / cursorLogicalW), 0), 1)
        let anchorY = min(max(CGFloat(cursorHotY / cursorLogicalH), 0), 1)
        cursorView.frame = NSRect(
            x: CGFloat(cursorNX) * w - anchorX * drawW,
            y: CGFloat(cursorNY) * h - anchorY * drawH,
            width: drawW,
            height: drawH
        )
        cursorView.isHidden = false
    }

    func restartStream() {
        renderer?.restartStream()
    }

    func togglePiP() {}

    func piPSupported() -> Bool { false }

    func onNeedsKeyFrame(f: @escaping @Sendable () -> Void) -> any Closer {
        needsKeyFrameCallback = f
        return NativeCloser { [weak self] in
            self?.needsKeyFrameCallback = nil
        }
    }

    func onPiPChanged(f: @escaping @Sendable (Bool, String) -> Void) -> any Closer {
        pipCallback = f
        return NativeCloser { [weak self] in
            self?.pipCallback = nil
        }
    }

    func close() throws {
        needsKeyFrameCallback = nil
        pipCallback = nil
        renderer?.stop()
        renderer = nil
    }
}

private final class MacVideoLayerView: NSView {
    override func makeBackingLayer() -> CALayer {
        AVSampleBufferDisplayLayer()
    }

    var displayLayer: AVSampleBufferDisplayLayer {
        layer as! AVSampleBufferDisplayLayer
    }

    override init(frame: CGRect) {
        super.init(frame: frame)
        wantsLayer = true
        layer?.backgroundColor = NSColor.black.cgColor
        displayLayer.videoGravity = .resizeAspect
    }

    @available(*, unavailable)
    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }
}
#endif
