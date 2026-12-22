import AVFoundation
import AVKit
import CoreMedia
import CoreVideo
import UIKit
import VideoToolbox

@MainActor func makeCastView() -> any CastView {
    IosCastViewImpl()
}

@MainActor
final class IosCastViewImpl: UIView, CastView {
    private let videoLayerView = VideoLayerView()
    private let jpegView = UIImageView()
    private var renderer: VideoRenderer?
    private let pip = PiPController()

    private var needsKeyFrameCallback: (@Sendable () -> Void)?
    private var pipCallback: (@Sendable (Bool, String) -> Void)?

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
        jpegView.isHidden = true
        videoLayerView.isHidden = false
        renderer?.enqueue(seq: seq, atMS: atMS, mediaType: mediaType, keyframe: keyframe, data: data)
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

private final class VideoRenderer: @unchecked Sendable {
    private let lock = NSLock()
    private weak var layer: AVSampleBufferDisplayLayer?
    private var session: VTDecompressionSession?
    private var format: CMVideoFormatDescription?
    private var waitingForKeyframe = true
    private var lastSeq: UInt64?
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
        failAndFlush()
        lock.lock()
        lastSeq = nil
        lock.unlock()
    }

    func stop() {
        lock.lock()
        let oldSession = session
        session = nil
        format = nil
        layer = nil
        waitingForKeyframe = true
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
        if VTDecompressionSessionDecodeFrame(s, sampleBuffer: sample, flags: [], frameRefcon: nil, infoFlagsOut: &flags) != noErr {
            failAndFlush()
        }
    }

    private static let outputCallback: VTDecompressionOutputCallback = { refcon, _, status, _, imageBuffer, pts, dur in
        guard let refcon else { return }
        let renderer = Unmanaged<VideoRenderer>.fromOpaque(refcon).takeUnretainedValue()
        renderer.handleOutput(status: status, imageBuffer: imageBuffer, pts: pts, dur: dur)
    }

    private func handleOutput(status: OSStatus, imageBuffer: CVImageBuffer?, pts: CMTime, dur: CMTime) {
        guard status == noErr, let imageBuffer,
              let sample = SampleBufferBuilder.makeDecoded(imageBuffer: imageBuffer, pts: pts, dur: dur) else {
            DispatchQueue.main.async { [weak self] in self?.failAndFlush() }
            return
        }
        DispatchQueue.main.async { [weak self] in
            guard let self else { return }
            self.lock.lock()
            let layer = self.layer
            self.lock.unlock()
            guard let layer else { return }
            let r = layer.sampleBufferRenderer
            if r.status == .failed {
                self.failAndFlush()
                return
            }
            r.enqueue(sample)
        }
    }

    private func failAndFlush() {
        lock.lock()
        if let old = session { VTDecompressionSessionInvalidate(old) }
        session = nil
        format = nil
        let wasWaiting = waitingForKeyframe
        waitingForKeyframe = true
        lock.unlock()
        if !wasWaiting {
            let cb = onNeedsKeyFrame
            Task { @MainActor in cb() }
        }
        DispatchQueue.main.async { [weak self] in
            self?.layer?.sampleBufferRenderer.flush()
        }
    }
}

private enum ParamSets {
    private static func readU16(_ data: Data, _ idx: inout Int) -> Data? {
        guard data.endIndex - idx >= 2 else { return nil }
        let len = Int(data[idx]) << 8 | Int(data[idx + 1])
        idx += 2
        guard len > 0, data.endIndex - idx >= len else { return nil }
        let slice = Data(data[idx..<idx + len])
        idx += len
        return slice
    }

    static func parseH264(_ data: Data) -> (sps: Data, pps: Data, accessUnit: Data)? {
        var idx = data.startIndex
        guard let sps = readU16(data, &idx), let pps = readU16(data, &idx) else { return nil }
        return (sps, pps, Data(data[idx...]))
    }

    static func parseHEVC(_ data: Data) -> (vps: Data, sps: Data, pps: Data, accessUnit: Data)? {
        var idx = data.startIndex
        guard let vps = readU16(data, &idx), let sps = readU16(data, &idx), let pps = readU16(data, &idx) else { return nil }
        return (vps, sps, pps, Data(data[idx...]))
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
