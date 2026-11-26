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

    init(layer: AVSampleBufferDisplayLayer, onDisplay: (@MainActor () -> Void)? = nil) {
        self.layer = layer
        self.onDisplay = onDisplay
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
        guard let sets = H264ParameterSets.parse(data),
              let description = H264Format.make(sps: sets.sps, pps: sets.pps) else {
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
                  accessUnit: sets.accessUnit,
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
        waitingForKeyframe = true
        lock.unlock()
        DispatchQueue.main.async { [weak self] in
            self?.layer?.sampleBufferRenderer.flush()
        }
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

// MARK: - SwiftUI bridge

struct ComputerVideoView: UIViewRepresentable {
    let header: ComputerFrameHeaderPayload
    let data: Data

    func makeCoordinator() -> Coordinator {
        Coordinator()
    }

    func makeUIView(context: Context) -> ComputerVideoLayerView {
        let view = ComputerVideoLayerView()
        context.coordinator.attach(layer: view.displayLayer)
        return view
    }

    func updateUIView(_ view: ComputerVideoLayerView, context: Context) {
        context.coordinator.enqueue(header: header, data: data)
    }

    static func dismantleUIView(_ view: ComputerVideoLayerView, coordinator: Coordinator) {
        coordinator.stop()
    }

    final class Coordinator {
        private var renderer: ComputerVideoRenderer?

        func attach(layer: AVSampleBufferDisplayLayer) {
            renderer = ComputerVideoRenderer(layer: layer)
        }

        func enqueue(header: ComputerFrameHeaderPayload, data: Data) {
            renderer?.enqueue(header, data: data)
        }

        func stop() {
            renderer?.stop()
            renderer = nil
        }

        deinit {
            stop()
        }
    }
}

struct ScreenCastView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.scenePhase) private var scenePhase

    let hostID: String
    var onClose: (() -> Void)? = nil

    @State private var renderer: ComputerVideoRenderer?
    @State private var surfaceID = UUID()
    @State private var receivedFrame = false
    @State private var videoSize = CGSize.zero
    @State private var error: String?
    @State private var locked = false
    @State private var directTouch = false
    @State private var keyboardVisible = false
    @State private var text = ""
    @State private var windowID: UInt32 = 0
    @State private var windows: [ScreenCastWindow] = []
    @State private var sourceError: String?
    @State private var showSources = false
    @FocusState private var keyboardFocused: Bool
    @FocusState private var hardwareFocused: Bool

    private var canControl: Bool { windowID == 0 && model.screenCastControlHosts.contains(hostID) }
    private var inputEnabled: Bool { canControl && !locked && receivedFrame && error == nil }

    var body: some View {
        VStack(spacing: 0) {
            toolbar
            ZStack {
                let currentSurface = surfaceID
                ScreenCastSurface(onRenderer: {
                    if currentSurface == surfaceID { renderer = $0 }
                }, onDisplay: {
                    if currentSurface == surfaceID { receivedFrame = true }
                })
                .id(surfaceID)

                if inputEnabled {
                    ScreenCastPointer(directTouch: directTouch, videoSize: videoSize, send: send)
                        .id(directTouch)
                }
                if let error {
                    VStack(spacing: 12) {
                        Text(error)
                        Button("重试") { resetSurface() }
                    }
                    .foregroundStyle(.white)
                    .padding()
                } else if !receivedFrame {
                    ProgressView("正在连接投屏")
                        .tint(.white)
                        .foregroundStyle(.white)
                }
            }
            .background(.black)
            .accessibilityIdentifier(receivedFrame ? "screenCast.playing" : "screenCast.connecting")
            .focusable(inputEnabled && !keyboardVisible)
            .focused($hardwareFocused)
            .onKeyPress(phases: [.down, .repeat], action: forwardHardwareKey)
            .onChange(of: inputEnabled) { _, enabled in hardwareFocused = enabled && !keyboardVisible }
            .onChange(of: keyboardVisible) { _, visible in hardwareFocused = inputEnabled && !visible }

            if keyboardVisible && inputEnabled {
                keyboard
            }
        }
        .background(Theme.background)
        .task(id: renderer == nil || scenePhase != .active ? nil : surfaceID) {
            guard let renderer, scenePhase == .active else { return }
            await play(renderer)
        }
        .onChange(of: scenePhase) { _, phase in
            if phase == .active { resetSurface() }
        }
        .sheet(isPresented: $showSources) {
            NavigationStack {
                List {
                    Button("整个显示器") { selectSource(0) }
                    ForEach(windows) { window in
                        Button(window.label) { selectSource(window.id) }
                    }
                    if let sourceError { Text(sourceError).foregroundStyle(.secondary) }
                }
                .navigationTitle("投屏来源")
                .task {
                    guard let client = model.screenCastClient(hostID: hostID) else { return }
                    do {
                        sourceError = nil
                        windows = try await client.screenCastWindows()
                    } catch {
                        sourceError = "无法获取窗口列表"
                    }
                }
            }
            .presentationDetents([.medium, .large])
        }
    }

    private var toolbar: some View {
        HStack(spacing: 8) {
            if let onClose {
                Button(action: onClose) {
                    Label("关闭", systemImage: "chevron.left")
                }
            }
            Spacer()
            Text("投屏").font(.headline)
            Spacer()
            Button {
                showSources = true
            } label: {
                Image(systemName: "macwindow")
            }
            .accessibilityLabel("切换投屏来源")
            if canControl {
                Button {
                    send(ScreenCastInput(action: "release"))
                    directTouch.toggle()
                } label: {
                    Image(systemName: directTouch ? "hand.tap" : "cursorarrow")
                        .frame(width: 36, height: 36)
                        .contentShape(Rectangle())
                }
                .accessibilityLabel(directTouch ? "切回触控板" : "切换直点")
                .disabled(!inputEnabled)

                Button {
                    keyboardVisible.toggle()
                    keyboardFocused = keyboardVisible
                } label: {
                    Image(systemName: "keyboard")
                        .frame(width: 36, height: 36)
                        .contentShape(Rectangle())
                }
                .accessibilityLabel("键盘")
                .disabled(!inputEnabled)

                Button {
                    if !locked {
                        send(ScreenCastInput(action: "release"))
                        keyboardVisible = false
                    }
                    locked.toggle()
                } label: {
                    Image(systemName: locked ? "lock.fill" : "lock.open")
                        .frame(width: 36, height: 36)
                        .contentShape(Rectangle())
                }
                .accessibilityLabel(locked ? "开启操控" : "锁定只看")
            }
        }
        .padding()
    }

    private var keyboard: some View {
        VStack(spacing: 8) {
            HStack {
                ForEach([("Esc", "esc"), ("⇥", "tab"), ("⌫", "backspace"), ("↩", "enter"),
                         ("⌘A", "cmd+a"), ("⌘C", "cmd+c"), ("⌘V", "cmd+v"), ("⌘Z", "cmd+z")], id: \.1) { title, key in
                    Button(title) { send(ScreenCastInput(action: "key", key: key)) }
                        .frame(maxWidth: .infinity)
                }
            }
            HStack {
                TextField("输入文字", text: $text)
                    .textFieldStyle(.roundedBorder)
                    .focused($keyboardFocused)
                    .onSubmit(sendText)
                    .onAppear { keyboardFocused = true }
                Button("发送", action: sendText).disabled(text.isEmpty)
            }
        }
        .padding()
    }

    private func forwardHardwareKey(_ press: KeyPress) -> KeyPress.Result {
        guard inputEnabled, !keyboardVisible else { return .ignored }
        if press.modifiers.contains(.command) {
            let letter = String(press.key.character).lowercased()
            guard ["a", "c", "v", "z"].contains(letter),
                  !press.modifiers.contains(.shift),
                  !press.modifiers.contains(.control),
                  !press.modifiers.contains(.option) else { return .ignored }
            send(ScreenCastInput(action: "key", key: "cmd+\(letter)"))
            return .handled
        }
        guard !press.modifiers.contains(.control), !press.modifiers.contains(.option) else { return .ignored }
        let keys: [KeyEquivalent: String] = [
            .escape: "esc", .tab: "tab", .delete: "backspace", .return: "enter",
            .upArrow: "up", .downArrow: "down", .leftArrow: "left", .rightArrow: "right"
        ]
        if let key = keys[press.key] {
            send(ScreenCastInput(action: "key", key: key))
        } else if !press.characters.isEmpty {
            send(ScreenCastInput(action: "text", text: press.characters))
        } else {
            return .ignored
        }
        return .handled
    }

    private func sendText() {
        guard !text.isEmpty else { return }
        send(ScreenCastInput(action: "text", text: text))
        text = ""
    }

    private func send(_ input: ScreenCastInput) {
        guard inputEnabled, let client = model.screenCastClient(hostID: hostID) else { return }
        Task { await client.sendScreenInput(input) }
    }

    private func selectSource(_ source: UInt32) {
        showSources = false
        guard source != windowID else { return }
        send(ScreenCastInput(action: "release"))
        windowID = source
        keyboardVisible = false
        resetSurface()
    }

    private func resetSurface() {
        renderer = nil
        receivedFrame = false
        videoSize = .zero
        error = nil
        surfaceID = UUID()
    }

    private func play(_ renderer: ComputerVideoRenderer) async {
        guard let client = model.screenCastClient(hostID: hostID) else {
            error = "Mac 已断开"
            return
        }
        let currentSurface = surfaceID
        let source = windowID
        for attempt in 0..<3 {
            do {
                try await client.watchScreen(windowID: source) { frame in
                    if frame.header.keyframe {
                        Task { @MainActor in
                            if currentSurface == surfaceID { videoSize = frame.header.pixelSize }
                        }
                    }
                    renderer.enqueue(frame.header, data: frame.data)
                }
                if !Task.isCancelled && currentSurface == surfaceID { error = "投屏已断开" }
                return
            } catch {
                guard !Task.isCancelled, currentSurface == surfaceID else { return }
                if let refusal = error as? JijmClientError {
                    self.error = refusal.message ?? "投屏连接已断开"
                    return
                }
                if attempt == 2 {
                    self.error = "投屏连接已断开"
                    return
                }
                renderer.restartStream()
                receivedFrame = false
                try? await Task.sleep(for: .milliseconds(300))
                guard !Task.isCancelled, currentSurface == surfaceID else { return }
            }
        }
    }
}

private struct ScreenCastSurface: UIViewRepresentable {
    let onRenderer: @MainActor (ComputerVideoRenderer) -> Void
    let onDisplay: @MainActor () -> Void

    func makeCoordinator() -> Coordinator { Coordinator() }

    func makeUIView(context: Context) -> ComputerVideoLayerView {
        let view = ComputerVideoLayerView()
        let renderer = ComputerVideoRenderer(layer: view.displayLayer, onDisplay: onDisplay)
        context.coordinator.renderer = renderer
        Task { @MainActor in onRenderer(renderer) }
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

private struct ScreenCastPointer: UIViewRepresentable {
    let directTouch: Bool
    let videoSize: CGSize
    let send: @MainActor (ScreenCastInput) -> Void

    func makeUIView(context: Context) -> InputView { InputView() }

    func updateUIView(_ view: InputView, context: Context) {
        view.directTouch = directTouch
        view.videoSize = videoSize
        view.send = send
    }

    final class InputView: UIView {
        var directTouch = false
        var videoSize = CGSize.zero
        var send: (@MainActor (ScreenCastInput) -> Void)?
        private var pointer = CGPoint(x: 0.5, y: 0.5)
        private var dragTouch = CGPoint.zero
        private var lastUpdate = TimeInterval.zero

        override init(frame: CGRect) {
            super.init(frame: frame)
            let tap = UITapGestureRecognizer(target: self, action: #selector(click))
            let right = UITapGestureRecognizer(target: self, action: #selector(click))
            right.numberOfTouchesRequired = 2
            tap.require(toFail: right)
            let move = UIPanGestureRecognizer(target: self, action: #selector(pan))
            move.maximumNumberOfTouches = 1
            let scroll = UIPanGestureRecognizer(target: self, action: #selector(scroll))
            scroll.minimumNumberOfTouches = 2
            scroll.maximumNumberOfTouches = 2
            let drag = UILongPressGestureRecognizer(target: self, action: #selector(drag))
            drag.minimumPressDuration = 0.35
            [tap, right, move, scroll, drag].forEach(addGestureRecognizer)
        }

        required init?(coder: NSCoder) { nil }

        @objc private func click(_ gesture: UITapGestureRecognizer) {
            if directTouch { movePointer(to: gesture.location(in: self)) }
            emit(gesture.numberOfTouchesRequired == 1 ? "click" : "right")
        }

        @objc private func pan(_ gesture: UIPanGestureRecognizer) {
            guard gesture.state == .changed || gesture.state == .ended else { return }
            if directTouch {
                movePointer(to: gesture.location(in: self))
            } else {
                offsetPointer(by: gesture.translation(in: self))
                gesture.setTranslation(.zero, in: self)
            }
            if gesture.state == .ended || updateDue() { emit("move") }
        }

        @objc private func drag(_ gesture: UILongPressGestureRecognizer) {
            let touch = gesture.location(in: self)
            switch gesture.state {
            case .began:
                if directTouch { movePointer(to: touch) }
                dragTouch = touch
                emit("down")
            case .changed, .ended:
                if directTouch {
                    movePointer(to: touch)
                } else {
                    offsetPointer(by: CGPoint(x: touch.x - dragTouch.x, y: touch.y - dragTouch.y))
                }
                dragTouch = touch
                if gesture.state == .ended { emit("up") }
                else if updateDue() { emit("drag") }
            case .cancelled, .failed:
                emit("up")
            default: break
            }
        }

        @objc private func scroll(_ gesture: UIPanGestureRecognizer) {
            guard gesture.state == .changed && updateDue() else { return }
            let amount = gesture.translation(in: self)
            gesture.setTranslation(.zero, in: self)
            send?(ScreenCastInput(action: "scroll", x: pointer.x, y: pointer.y,
                                  dx: min(500, max(-500, amount.x)), dy: min(500, max(-500, amount.y))))
        }

        private var videoRect: CGRect {
            guard videoSize.width > 0, videoSize.height > 0 else { return bounds }
            return AVMakeRect(aspectRatio: videoSize, insideRect: bounds)
        }

        private func movePointer(to point: CGPoint) {
            let rect = videoRect
            guard rect.width > 0, rect.height > 0 else { return }
            updatePointer(x: (point.x - rect.minX) / rect.width, y: (point.y - rect.minY) / rect.height)
        }

        private func offsetPointer(by amount: CGPoint) {
            let rect = videoRect
            guard rect.width > 0, rect.height > 0 else { return }
            updatePointer(x: pointer.x + amount.x / rect.width, y: pointer.y + amount.y / rect.height)
        }

        private func updatePointer(x: CGFloat, y: CGFloat) {
            pointer = CGPoint(x: min(1, max(0, x)), y: min(1, max(0, y)))
        }

        private func emit(_ action: String) {
            send?(ScreenCastInput(action: action, x: pointer.x, y: pointer.y))
        }

        private func updateDue() -> Bool {
            let now = ProcessInfo.processInfo.systemUptime
            guard now - lastUpdate >= 1.0 / 30 else { return false }
            lastUpdate = now
            return true
        }
    }
}
