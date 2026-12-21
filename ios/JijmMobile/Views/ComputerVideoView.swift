import AVFoundation
import CoreMedia
import CoreVideo
import SwiftUI
import VideoToolbox

/// Hosts the `AVSampleBufferDisplayLayer`. Interaction stays off so the
/// SwiftUI gesture surface above it receives every touch.
final class ComputerVideoLayerView: UIView {
    override class var layerClass: AnyClass {
        AVSampleBufferDisplayLayer.self
    }

    var displayLayer: AVSampleBufferDisplayLayer {
        // `layerClass` above guarantees the type.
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

/// Decodes the H.264 access units from `computer.frame` straight into
/// `CVPixelBuffer`s with VideoToolbox and enqueues those buffers on an
/// `AVSampleBufferDisplayLayer`. Nothing is converted to `UIImage` and no
/// RGBA work happens on the CPU.
///
/// The renderer waits for a keyframe after start, a decode error or a failed
/// layer; a keyframe then rebuilds the format description and session.
final class ComputerVideoRenderer: @unchecked Sendable {
    private let lock = NSLock()
    private weak var layer: AVSampleBufferDisplayLayer?
    private var session: VTDecompressionSession?
    private var format: CMVideoFormatDescription?
    private var waitingForKeyframe = true
    private var lastSeq: UInt64?
    private let onDisplay: (@MainActor () -> Void)?
    private let onNeedsKeyFrame: (@MainActor () -> Void)?

    // onDisplay stays last so existing trailing-closure call sites keep
    // binding to it.
    init(layer: AVSampleBufferDisplayLayer, onNeedsKeyFrame: (@MainActor () -> Void)? = nil,
         onDisplay: (@MainActor () -> Void)? = nil) {
        self.layer = layer
        self.onDisplay = onDisplay
        self.onNeedsKeyFrame = onNeedsKeyFrame
    }

    deinit {
        stop()
    }

    func enqueue(_ header: ComputerFrameHeaderPayload, data: Data) {
        guard header.isVideo, !data.isEmpty else { return }

        lock.lock()
        if let lastSeq, header.seq <= lastSeq {
            lock.unlock()
            return
        }
        lastSeq = header.seq
        let needsKeyframe = waitingForKeyframe
        let currentFormat = format
        lock.unlock()

        if header.keyframe {
            enqueueKeyframe(header: header, data: data)
            return
        }
        guard !needsKeyframe, let currentFormat else { return }
        guard let sample = H264SampleBuffer.make(
            accessUnit: data,
            format: currentFormat,
            atMS: header.atMS,
            keyframe: false
        ) else {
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

    func pictureInPictureLayer() -> AVSampleBufferDisplayLayer? {
        lock.lock()
        let layer = self.layer
        lock.unlock()
        return layer
    }

    func stop() {
        lock.lock()
        let session = self.session
        self.session = nil
        format = nil
        layer = nil
        waitingForKeyframe = true
        lock.unlock()
        if let session {
            VTDecompressionSessionInvalidate(session)
            VTDecompressionSessionWaitForAsynchronousFrames(session)
        }
    }

    // MARK: Keyframes

    private func enqueueKeyframe(header: ComputerFrameHeaderPayload, data: Data) {
        let parsed: (description: CMVideoFormatDescription, accessUnit: Data)?
        if header.mediaType == "video/hevc" {
            parsed = HEVCParameterSets.parse(data).flatMap { sets in
                HEVCFormat.make(vps: sets.vps, sps: sets.sps, pps: sets.pps)
                    .map { ($0, sets.accessUnit) }
            }
        } else {
            parsed = H264ParameterSets.parse(data).flatMap { sets in
                H264Format.make(sps: sets.sps, pps: sets.pps).map { ($0, sets.accessUnit) }
            }
        }
        guard let (description, accessUnit) = parsed else {
            failAndFlush()
            return
        }

        lock.lock()
        let existing = format
        let sameFormat = existing.map {
            CMFormatDescriptionEqual($0, otherFormatDescription: description)
        } ?? false
        let needsSession = session == nil || !sameFormat
        if needsSession {
            if let old = session {
                VTDecompressionSessionInvalidate(old)
            }
            session = makeSession(format: description)
        }
        format = description
        let ready = session != nil
        if ready {
            waitingForKeyframe = false
        }
        lock.unlock()

        guard ready,
              let sample = H264SampleBuffer.make(
                  accessUnit: accessUnit,
                  format: description,
                  atMS: header.atMS,
                  keyframe: true
              ) else {
            failAndFlush()
            return
        }
        decode(sample)
    }

    private func makeSession(format: CMVideoFormatDescription) -> VTDecompressionSession? {
        let attributes: [String: Any] = [
            // Keep the decoder output in the same 420v YUV the encoder sends;
            // the display layer consumes it directly without a CPU RGBA copy.
            kCVPixelBufferPixelFormatTypeKey as String: kCVPixelFormatType_420YpCbCr8BiPlanarVideoRange,
            kCVPixelBufferIOSurfacePropertiesKey as String: [:] as [String: Any]
        ]
        var callback = VTDecompressionOutputCallbackRecord(
            decompressionOutputCallback: Self.outputCallback,
            decompressionOutputRefCon: Unmanaged.passUnretained(self).toOpaque()
        )
        var created: VTDecompressionSession?
        let status = VTDecompressionSessionCreate(
            allocator: kCFAllocatorDefault,
            formatDescription: format,
            decoderSpecification: nil,
            imageBufferAttributes: attributes as CFDictionary,
            outputCallback: &callback,
            decompressionSessionOut: &created
        )
        return status == noErr ? created : nil
    }

    private func decode(_ sample: CMSampleBuffer) {
        lock.lock()
        let session = self.session
        lock.unlock()
        guard let session else {
            failAndFlush()
            return
        }
        var flags = VTDecodeInfoFlags()
        let status = VTDecompressionSessionDecodeFrame(
            session,
            sampleBuffer: sample,
            flags: [],
            frameRefcon: nil,
            infoFlagsOut: &flags
        )
        if status != noErr {
            failAndFlush()
        }
    }

    // MARK: Output

    private static let outputCallback: VTDecompressionOutputCallback = {
        refcon, _, status, _, imageBuffer, presentationTimeStamp, presentationDuration in
        guard let refcon else { return }
        let renderer = Unmanaged<ComputerVideoRenderer>
            .fromOpaque(refcon)
            .takeUnretainedValue()
        renderer.handleOutput(
            status: status,
            imageBuffer: imageBuffer,
            presentationTimeStamp: presentationTimeStamp,
            presentationDuration: presentationDuration
        )
    }

    private func handleOutput(
        status: OSStatus,
        imageBuffer: CVImageBuffer?,
        presentationTimeStamp: CMTime,
        presentationDuration: CMTime
    ) {
        guard status == noErr else {
            // A failed picture breaks the reference chain; flush and wait for
            // the encoder's next IDR instead of displaying stale frames. Never
            // invalidate the session from inside its own callback queue.
            DispatchQueue.main.async { [weak self] in
                self?.failAndFlush()
            }
            return
        }
        guard let imageBuffer else { return }
        guard let sample = H264SampleBuffer.makeDecoded(
            imageBuffer: imageBuffer,
            presentationTimeStamp: presentationTimeStamp,
            presentationDuration: presentationDuration
        ) else {
            DispatchQueue.main.async { [weak self] in
                self?.failAndFlush()
            }
            return
        }
        // UIKit layers are main-thread only; the VideoToolbox callback runs on
        // its own queue.
        DispatchQueue.main.async { [weak self] in
            self?.display(sample)
        }
    }

    @MainActor private func display(_ sample: CMSampleBuffer) {
        lock.lock()
        let layer = self.layer
        lock.unlock()
        guard let layer else { return }
        // `.unknown` right after creation is normal; only the failed state
        // means the pipeline must be rebuilt before another frame.
        let renderer = layer.sampleBufferRenderer
        if renderer.status == .failed {
            failAndFlush()
            return
        }
        renderer.enqueue(sample)
        onDisplay?()
    }

    private func failAndFlush() {
        lock.lock()
        if let session {
            VTDecompressionSessionInvalidate(session)
        }
        session = nil
        format = nil
        let wasWaitingForKeyframe = waitingForKeyframe
        waitingForKeyframe = true
        lock.unlock()
        if !wasWaitingForKeyframe {
            // Only the transition into waiting asks the host for a
            // keyframe; repeated failures while already waiting would
            // just multiply requests (the host throttles them too).
            // failAndFlush runs off the main actor, so hop before calling
            // the main-actor-isolated callback.
            let onNeedsKeyFrame = self.onNeedsKeyFrame
            Task { @MainActor in onNeedsKeyFrame?() }
        }
        DispatchQueue.main.async { [weak self] in
            self?.layer?.sampleBufferRenderer.flush()
        }
    }
}

struct ScreenCastStatsSnapshot: Equatable, Sendable {
    let receivedFrames: Int
    let seqGaps: Int
    let freezes: Int
    let keyframeRequests: Int
    let windowMS: Int
}

/// Delivery statistics for one cast session, fed from the frame callback
/// thread and snapshotted by the view every two seconds. A freeze is an
/// arrival gap over 200 ms between consecutive frames — the same bar the
/// public remote-desktop benchmarks use — counted across the whole stream
/// (both the full-frame and cropped-region branches share one seq space).
final class ScreenCastStatsCollector: @unchecked Sendable {
    private let lock = NSLock()
    private var frames = 0
    private var seqGaps = 0
    private var freezes = 0
    private var keyframeRequests = 0
    private var lastSeq: UInt64?
    private var lastArrival: Date?
    private var windowStart: Date?
    private var receivedAnyFrame = false

    var hasReceivedAnyFrame: Bool {
        lock.lock()
        defer { lock.unlock() }
        return receivedAnyFrame
    }

    func record(seq: UInt64, now: Date = Date()) {
        lock.lock()
        frames += 1
        receivedAnyFrame = true
        if let lastSeq, seq > lastSeq + 1 {
            seqGaps += Int(seq - lastSeq - 1)
        }
        if let lastArrival, now.timeIntervalSince(lastArrival) > 0.2 {
            freezes += 1
        }
        lastSeq = seq
        lastArrival = now
        if windowStart == nil { windowStart = now }
        lock.unlock()
    }

    func recordKeyFrameRequest() {
        lock.lock()
        keyframeRequests += 1
        lock.unlock()
    }

    /// Returns the measurements since the previous snapshot and resets the
    /// window; seq/arrival history carries over so a burst spanning the
    /// boundary is still counted once.
    func snapshot(now: Date = Date()) -> ScreenCastStatsSnapshot {
        lock.lock()
        defer {
            frames = 0
            seqGaps = 0
            freezes = 0
            keyframeRequests = 0
            windowStart = now
            lock.unlock()
        }
        let start = windowStart ?? now
        return ScreenCastStatsSnapshot(
            receivedFrames: frames,
            seqGaps: seqGaps,
            freezes: freezes,
            keyframeRequests: keyframeRequests,
            windowMS: max(0, Int(now.timeIntervalSince(start) * 1000))
        )
    }
}

// MARK: - Bitstream helpers

enum H264ParameterSets {
    struct Sets {
        let sps: Data
        let pps: Data
        /// The AVCC access unit that follows the parameter sets.
        let accessUnit: Data
    }

    /// Keyframe payload: uint16 SPS length | SPS | uint16 PPS length | PPS |
    /// AVCC access unit. Non-keyframes carry only the access unit.
    static func parse(_ data: Data) -> Sets? {
        var index = data.startIndex
        guard let spsLength = readUInt16(data, index: &index),
              spsLength > 0,
              data.endIndex - index >= spsLength else {
            return nil
        }
        let sps = Data(data[index..<index + spsLength])
        index += spsLength

        guard let ppsLength = readUInt16(data, index: &index),
              ppsLength > 0,
              data.endIndex - index >= ppsLength else {
            return nil
        }
        let pps = Data(data[index..<index + ppsLength])
        index += ppsLength

        return Sets(sps: sps, pps: pps, accessUnit: Data(data[index...]))
    }

    private static func readUInt16(_ data: Data, index: inout Int) -> Int? {
        guard data.endIndex - index >= 2 else { return nil }
        let value = Int(data[index]) << 8 | Int(data[index + 1])
        index += 2
        return value
    }
}

enum H264Format {
    static func make(sps: Data, pps: Data) -> CMVideoFormatDescription? {
        var description: CMVideoFormatDescription?
        let status = sps.withUnsafeBytes { spsBytes -> OSStatus in
            pps.withUnsafeBytes { ppsBytes -> OSStatus in
                guard let spsPointer = spsBytes.bindMemory(to: UInt8.self).baseAddress,
                      let ppsPointer = ppsBytes.bindMemory(to: UInt8.self).baseAddress else {
                    return -1
                }
                let pointers: [UnsafePointer<UInt8>] = [spsPointer, ppsPointer]
                let sizes = [sps.count, pps.count]
                return CMVideoFormatDescriptionCreateFromH264ParameterSets(
                    allocator: kCFAllocatorDefault,
                    parameterSetCount: 2,
                    parameterSetPointers: pointers,
                    parameterSetSizes: sizes,
                    nalUnitHeaderLength: 4,
                    formatDescriptionOut: &description
                )
            }
        }
        return status == noErr ? description : nil
    }
}

enum HEVCParameterSets {
    struct Sets {
        let vps: Data
        let sps: Data
        let pps: Data
        /// The AVCC access unit that follows the parameter sets.
        let accessUnit: Data
    }

    /// Keyframe payload: uint16 VPS length | VPS | uint16 SPS length | SPS |
    /// uint16 PPS length | PPS | AVCC access unit.
    static func parse(_ data: Data) -> Sets? {
        var index = data.startIndex
        func readSet() -> Data? {
            guard data.endIndex - index >= 2 else { return nil }
            let length = Int(data[index]) << 8 | Int(data[index + 1])
            index += 2
            guard length > 0, data.endIndex - index >= length else { return nil }
            let set = Data(data[index..<index + length])
            index += length
            return set
        }
        guard let vps = readSet(), let sps = readSet(), let pps = readSet() else {
            return nil
        }
        return Sets(vps: vps, sps: sps, pps: pps, accessUnit: Data(data[index...]))
    }
}

enum HEVCFormat {
    static func make(vps: Data, sps: Data, pps: Data) -> CMVideoFormatDescription? {
        var description: CMVideoFormatDescription?
        let status = vps.withUnsafeBytes { vpsBytes -> OSStatus in
            sps.withUnsafeBytes { spsBytes -> OSStatus in
                pps.withUnsafeBytes { ppsBytes -> OSStatus in
                    guard let vpsPointer = vpsBytes.bindMemory(to: UInt8.self).baseAddress,
                          let spsPointer = spsBytes.bindMemory(to: UInt8.self).baseAddress,
                          let ppsPointer = ppsBytes.bindMemory(to: UInt8.self).baseAddress else {
                        return -1
                    }
                    let pointers: [UnsafePointer<UInt8>] = [vpsPointer, spsPointer, ppsPointer]
                    let sizes = [vps.count, sps.count, pps.count]
                    return CMVideoFormatDescriptionCreateFromHEVCParameterSets(
                        allocator: kCFAllocatorDefault,
                        parameterSetCount: 3,
                        parameterSetPointers: pointers,
                        parameterSetSizes: sizes,
                        nalUnitHeaderLength: 4,
                        extensions: nil,
                        formatDescriptionOut: &description
                    )
                }
            }
        }
        return status == noErr ? description : nil
    }
}

enum H264SampleBuffer {
    /// Wraps one AVCC access unit (4-byte big-endian NAL lengths) in the
    /// sample buffer VideoToolbox expects. PTS is the server's `at_ms`.
    static func make(
        accessUnit: Data,
        format: CMVideoFormatDescription,
        atMS: Int64,
        keyframe: Bool
    ) -> CMSampleBuffer? {
        guard !accessUnit.isEmpty else { return nil }
        var blockBuffer: CMBlockBuffer?
        let length = accessUnit.count
        guard CMBlockBufferCreateWithMemoryBlock(
            allocator: kCFAllocatorDefault,
            memoryBlock: nil,
            blockLength: length,
            blockAllocator: kCFAllocatorDefault,
            customBlockSource: nil,
            offsetToData: 0,
            dataLength: length,
            flags: 0,
            blockBufferOut: &blockBuffer
        ) == kCMBlockBufferNoErr, let blockBuffer else {
            return nil
        }
        let copied = accessUnit.withUnsafeBytes { bytes -> OSStatus in
            guard let base = bytes.baseAddress else { return -1 }
            return CMBlockBufferReplaceDataBytes(
                with: base,
                blockBuffer: blockBuffer,
                offsetIntoDestination: 0,
                dataLength: length
            )
        }
        guard copied == kCMBlockBufferNoErr else { return nil }

        var timing = CMSampleTimingInfo(
            duration: .invalid,
            presentationTimeStamp: CMTime(value: CMTimeValue(atMS), timescale: 1000),
            decodeTimeStamp: .invalid
        )
        var sampleSize = length
        var sample: CMSampleBuffer?
        guard CMSampleBufferCreateReady(
            allocator: kCFAllocatorDefault,
            dataBuffer: blockBuffer,
            formatDescription: format,
            sampleCount: 1,
            sampleTimingEntryCount: 1,
            sampleTimingArray: &timing,
            sampleSizeEntryCount: 1,
            sampleSizeArray: &sampleSize,
            sampleBufferOut: &sample
        ) == noErr, let sample else {
            return nil
        }
        setNotSync(!keyframe, on: sample)
        return sample
    }

    /// Re-wraps a decoded pixel buffer for the display layer. Its PTS is the
    /// compressed sample's PTS, so frame order is preserved.
    static func makeDecoded(
        imageBuffer: CVImageBuffer,
        presentationTimeStamp: CMTime,
        presentationDuration: CMTime
    ) -> CMSampleBuffer? {
        var format: CMVideoFormatDescription?
        guard CMVideoFormatDescriptionCreateForImageBuffer(
            allocator: kCFAllocatorDefault,
            imageBuffer: imageBuffer,
            formatDescriptionOut: &format
        ) == noErr, let format else {
            return nil
        }
        var timing = CMSampleTimingInfo(
            duration: presentationDuration,
            presentationTimeStamp: presentationTimeStamp,
            decodeTimeStamp: .invalid
        )
        var sample: CMSampleBuffer?
        guard CMSampleBufferCreateForImageBuffer(
            allocator: kCFAllocatorDefault,
            imageBuffer: imageBuffer,
            dataReady: true,
            makeDataReadyCallback: nil,
            refcon: nil,
            formatDescription: format,
            sampleTiming: &timing,
            sampleBufferOut: &sample
        ) == noErr, let sample else {
            return nil
        }
        if let attachments = CMSampleBufferGetSampleAttachmentsArray(sample, createIfNecessary: true),
           CFArrayGetCount(attachments) > 0 {
            let dictionary = unsafeBitCast(CFArrayGetValueAtIndex(attachments, 0), to: CFMutableDictionary.self)
            CFDictionarySetValue(
                dictionary,
                Unmanaged.passUnretained(kCMSampleAttachmentKey_DisplayImmediately).toOpaque(),
                Unmanaged.passUnretained(kCFBooleanTrue).toOpaque()
            )
        }
        return sample
    }

    private static func setNotSync(_ notSync: Bool, on sample: CMSampleBuffer) {
        guard let attachments = CMSampleBufferGetSampleAttachmentsArray(
            sample,
            createIfNecessary: true
        ), CFArrayGetCount(attachments) > 0 else {
            return
        }
        let dictionary = unsafeBitCast(
            CFArrayGetValueAtIndex(attachments, 0),
            to: CFMutableDictionary.self
        )
        CFDictionarySetValue(
            dictionary,
            Unmanaged.passUnretained(kCMSampleAttachmentKey_NotSync).toOpaque(),
            Unmanaged.passUnretained(notSync ? kCFBooleanTrue : kCFBooleanFalse).toOpaque()
        )
    }
}

struct ScreenCastSurface: UIViewRepresentable {
    let onRenderer: @MainActor (ComputerVideoRenderer) -> Void
    let onDisplay: @MainActor () -> Void
    var onNeedsKeyFrame: @MainActor () -> Void = {}

    func makeCoordinator() -> Coordinator { Coordinator() }

    func makeUIView(context: Context) -> ComputerVideoLayerView {
        let view = ComputerVideoLayerView()
        let renderer = ComputerVideoRenderer(layer: view.displayLayer, onNeedsKeyFrame: onNeedsKeyFrame,
                                             onDisplay: onDisplay)
        let coordinator = context.coordinator
        coordinator.renderer = renderer
        Task { @MainActor in
            // SwiftUI may create and immediately dismantle a transitional
            // representable while settling layout. A dismantled renderer has
            // already dropped its layer, so publishing it would make every
            // decoded frame display into nil and leave the phone connecting.
            guard coordinator.renderer === renderer else { return }
            onRenderer(renderer)
        }
        return view
    }

    func updateUIView(_ uiView: ComputerVideoLayerView, context: Context) {}

    static func dismantleUIView(_ uiView: ComputerVideoLayerView, coordinator: Coordinator) {
        coordinator.renderer?.stop()
        coordinator.renderer = nil
    }

    final class Coordinator {
        var renderer: ComputerVideoRenderer?
    }
}
