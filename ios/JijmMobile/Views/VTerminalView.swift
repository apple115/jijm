import Observation
import QuartzCore
import SwiftTerm
import SwiftUI
import UIKit

/// Serializes raw terminal input bytes in strict FIFO order while coalescing
/// synchronous bursts (e.g. IME replacements or repeated backspaces) into a
/// single wire write.
@MainActor
final class TerminalInputQueue {
    private let send: @MainActor (Data) async -> Void
    private var pending = Data()
    private var drainTask: Task<Void, Never>?
    private var generation = 0

    init(send: @escaping @MainActor (Data) async -> Void) {
        self.send = send
    }

    func enqueue(_ data: Data) {
        guard !data.isEmpty else { return }
        pending.append(data)
        guard drainTask == nil else { return }
        let activeGeneration = generation
        drainTask = Task { @MainActor [weak self] in
            await self?.drainLoop(expectedGeneration: activeGeneration)
        }
    }

    func reset() {
        generation += 1
        drainTask?.cancel()
        drainTask = nil
        pending.removeAll(keepingCapacity: false)
    }

    private func drainLoop(expectedGeneration: Int) async {
        defer {
            if generation == expectedGeneration {
                drainTask = nil
            }
        }
        while generation == expectedGeneration, !Task.isCancelled, !pending.isEmpty {
            let batch = pending
            pending.removeAll(keepingCapacity: true)
            await send(batch)
        }
    }
}

/// Shared terminal font-size bounds, quantization, and server-column fit logic.
enum TerminalFontSizing {
    static let storageKey = "jijm.terminal.fontSize"
    static let defaultSize: Double = 11.5
    static let minSize: Double = 7.5
    static let maxSize: Double = 22.0
    static let step: Double = 0.5

    static func clamp(_ value: Double) -> Double {
        let bounded = min(max(value, minSize), maxSize)
        let quantized = (bounded / step).rounded() * step
        return min(max(quantized, minSize), maxSize)
    }

    static func fitSize(serverCols: Int, currentCols: Int, currentFontSize: Double) -> Double {
        guard serverCols > 0, currentCols > 0, currentFontSize > 0 else {
            return clamp(currentFontSize)
        }
        let target = currentFontSize * Double(currentCols) / Double(serverCols)
        let floored = floor(target / step) * step
        return min(max(floored, minSize), maxSize)
    }

    static func format(_ value: Double) -> String {
        value.truncatingRemainder(dividingBy: 1) == 0
            ? String(format: "%.0f", value)
            : String(format: "%.1f", value)
    }
}

/// Named key actions dispatched directly through SwiftTerm so terminal modes
/// (such as DECCKM application cursor) and FIFO ordering apply automatically.
enum TerminalActionKey: Hashable, Sendable {
    case esc
    case tab
    case shiftTab
    case enter
    case up
    case down
    case left
    case right
    case home
    case end
    case pageUp
    case pageDown
    case ctrlC
    case ctrlD
    case ctrlL
    case ctrlZ
    case text(String)
}

/// Imperative bridge between an async VT/ANSI frame stream and a SwiftTerm
/// `TerminalView`. Buffers any frames that arrive before the UIKit view is
/// mounted so initial screen repaints are never dropped, and exposes live
/// modifier, scroll, and size state for mobile accessory controls.
@Observable
@MainActor
final class VTerminalController {
    private(set) var gridSize: (cols: Int, rows: Int) = (80, 24)
    private(set) var hasLaidOutSize: Bool = false
    private(set) var serverGridSize: (cols: Int, rows: Int)? = nil
    private(set) var controlModifier: Bool = false
    private(set) var metaModifier: Bool = false
    private(set) var allowMouseReporting: Bool = true
    private(set) var isScrolledUp: Bool = false
    private(set) var terminalTitle: String = ""

    /// Columns are what wrap output, so only a column mismatch needs the
    /// banner. Comparing rows too created a layout loop: showing the banner
    /// changes the terminal's height, which changes its row count, which can
    /// make the mismatch disappear and hide the banner on every pass. A
    /// height change never changes the column count, so the banner stays put
    /// while the keyboard resizes the terminal.
    var hasServerSizeMismatch: Bool {
        guard hasLaidOutSize, let server = serverGridSize else { return false }
        return server.cols != gridSize.cols
    }

    @ObservationIgnored private weak var terminalView: SwiftTerm.TerminalView?
    @ObservationIgnored private var wantsFocusOnBind = false
    @ObservationIgnored private var pendingChunks: [Data] = []
    @ObservationIgnored private var initialSizeContinuations: [UUID: CheckedContinuation<(cols: Int, rows: Int), Never>] = [:]
    @ObservationIgnored private var initialSizeTimeouts: [UUID: Task<Void, Never>] = [:]

    func noteGridSize(cols: Int, rows: Int) {
        guard cols > 0, rows > 0 else { return }
        gridSize = (cols, rows)
        hasLaidOutSize = true

        let continuations = initialSizeContinuations
        initialSizeContinuations.removeAll()
        let timeouts = initialSizeTimeouts
        initialSizeTimeouts.removeAll()
        for task in timeouts.values {
            task.cancel()
        }
        for continuation in continuations.values {
            continuation.resume(returning: gridSize)
        }
    }

    func waitForInitialGridSize(timeoutNanoseconds: UInt64 = 250_000_000) async -> (cols: Int, rows: Int) {
        if hasLaidOutSize {
            return gridSize
        }
        let token = UUID()
        return await withTaskCancellationHandler {
            await withCheckedContinuation { continuation in
                if hasLaidOutSize {
                    continuation.resume(returning: gridSize)
                    return
                }
                initialSizeContinuations[token] = continuation
                initialSizeTimeouts[token] = Task { @MainActor [weak self] in
                    try? await Task.sleep(nanoseconds: timeoutNanoseconds)
                    guard let self,
                          let pending = self.initialSizeContinuations.removeValue(forKey: token) else {
                        return
                    }
                    self.initialSizeTimeouts.removeValue(forKey: token)
                    pending.resume(returning: self.gridSize)
                }
            }
        } onCancel: {
            Task { @MainActor [weak self] in
                guard let self else { return }
                self.initialSizeTimeouts.removeValue(forKey: token)?.cancel()
                if let pending = self.initialSizeContinuations.removeValue(forKey: token) {
                    pending.resume(returning: self.gridSize)
                }
            }
        }
    }

    func noteServerGridSize(cols: Int, rows: Int) {
        guard cols > 0, rows > 0 else { return }
        serverGridSize = (cols, rows)
    }

    func clearServerGridSize() {
        serverGridSize = nil
    }

    func noteScrollPosition(_ position: Double, canScroll: Bool) {
        isScrolledUp = canScroll && position < 0.995
    }

    func noteTitle(_ title: String) {
        terminalTitle = title
    }

    func syncControlModifierReset() {
        controlModifier = false
    }

    func syncMetaModifierReset() {
        metaModifier = false
    }

    func bind(_ view: SwiftTerm.TerminalView) {
        let isNewBinding = terminalView !== view
        terminalView = view
        if isNewBinding {
            view.allowMouseReporting = allowMouseReporting
            view.controlModifier = controlModifier
            view.metaModifier = metaModifier
        }
        if wantsFocusOnBind {
            wantsFocusOnBind = false
            _ = view.becomeFirstResponder()
        }
        guard !pendingChunks.isEmpty else { return }
        let chunks = pendingChunks
        pendingChunks.removeAll()
        for chunk in chunks {
            feedImmediately(chunk, into: view)
        }
    }

    func unbind(_ view: SwiftTerm.TerminalView) {
        guard terminalView === view else { return }
        terminalView = nil
    }

    func feed(_ data: Data) {
        guard !data.isEmpty else { return }
        guard let view = terminalView else {
            pendingChunks.append(data)
            return
        }
        feedImmediately(data, into: view)
    }

    func reset() {
        pendingChunks.removeAll()
        controlModifier = false
        metaModifier = false
        isScrolledUp = false
        serverGridSize = nil
        terminalView?.controlModifier = false
        terminalView?.metaModifier = false
        // RIS (Reset to Initial State) clears screen, attributes, and cursor.
        let ris: [UInt8] = [0x1B, 0x63]
        terminalView?.feed(byteArray: ris[...])
    }

    func toggleControl() {
        controlModifier.toggle()
        terminalView?.controlModifier = controlModifier
    }

    func toggleMeta() {
        metaModifier.toggle()
        terminalView?.metaModifier = metaModifier
    }

    func toggleMouseReporting() {
        allowMouseReporting.toggle()
        terminalView?.allowMouseReporting = allowMouseReporting
    }

    func focusKeyboard() {
        guard let view = terminalView else {
            wantsFocusOnBind = true
            return
        }
        wantsFocusOnBind = false
        _ = view.becomeFirstResponder()
    }

    func dismissKeyboard() {
        _ = terminalView?.resignFirstResponder()
    }

    func scrollToBottom() {
        terminalView?.scroll(toPosition: 1.0)
        isScrolledUp = false
    }

    func pasteFromClipboard() {
        terminalView?.paste(nil)
    }

    func sendKey(_ key: TerminalActionKey) {
        guard let view = terminalView else { return }
        switch key {
        case .esc:
            view.send([0x1B])
        case .tab:
            view.send([0x09])
        case .shiftTab:
            view.send([0x1B, 0x5B, 0x5A])
        case .enter:
            view.send([0x0D])
        case .up:
            view.sendKeyUp()
        case .down:
            view.sendKeyDown()
        case .left:
            view.sendKeyLeft()
        case .right:
            view.sendKeyRight()
        case .home:
            view.sendKeyHome()
        case .end:
            view.sendKeyEnd()
        case .pageUp:
            view.send([0x1B, 0x5B, 0x35, 0x7E])
        case .pageDown:
            view.send([0x1B, 0x5B, 0x36, 0x7E])
        case .ctrlC:
            view.send([0x03])
        case .ctrlD:
            view.send([0x04])
        case .ctrlL:
            view.send([0x0C])
        case .ctrlZ:
            view.send([0x1A])
        case .text(let s):
            if !s.isEmpty {
                view.send(txt: s)
            }
        }
    }

    func sendText(_ text: String, enter: Bool) {
        guard let view = terminalView else { return }
        if !text.isEmpty {
            if text.contains("\n") || text.contains("\r") {
                view.pasteText(text)
            } else {
                view.send(txt: text)
            }
        }
        if enter {
            view.send([0x0D])
        }
    }

    private func feedImmediately(_ data: Data, into view: SwiftTerm.TerminalView) {
        let bytes = [UInt8](data)
        view.feed(byteArray: bytes[...])
    }
}

/// Native iOS VT100/xterm terminal view backed by SwiftTerm. Supports full
/// 16/256/TrueColor ANSI sequences, cursor positioning, Metal rendering,
/// pinch-to-zoom font scaling, and full-screen TUIs.
struct VTerminalView: UIViewRepresentable {
    @Environment(\.openURL) private var openURL

    let controller: VTerminalController
    var fontSize: CGFloat = CGFloat(TerminalFontSizing.defaultSize)
    var onRawInput: (Data) -> Void
    var onResize: (Int, Int) -> Void
    var onFontSizeChanged: ((Double) -> Void)? = nil
    var onCopyNotice: (() -> Void)? = nil

    func makeCoordinator() -> Coordinator {
        Coordinator(
            controller: controller,
            onRawInput: onRawInput,
            onResize: onResize,
            openURL: openURL,
            onFontSizeChanged: onFontSizeChanged,
            onCopyNotice: onCopyNotice
        )
    }

    func makeUIView(context: Context) -> SwiftTerm.TerminalView {
        let view = SwiftTerm.TerminalView(frame: .zero)
        view.terminalDelegate = context.coordinator
        view.font = UIFont.monospacedSystemFont(ofSize: fontSize, weight: .regular)
        let bg = UIColor(hex: 0xFFFFFF)
        view.backgroundColor = bg
        view.nativeBackgroundColor = bg
        view.nativeForegroundColor = UIColor(hex: 0x1F1E1C)
        view.caretColor = UIColor(hex: 0x7F0019)
        view.keyboardAppearance = .light
        view.installColors(Self.ansiPalette)
        view.changeScrollback(5000)
        // ProjectTerminalView and ShellView render their own quick-keys bar,
        // so suppress SwiftTerm's built-in accessory toolbar to avoid duplicate bars.
        view.inputAccessoryView = nil
        // Keep SwiftTerm's non-opaque layer-backed setup for clean CoreGraphics
        // scrolling when Metal is unavailable, and enable Metal when supported.
        try? view.setUseMetal(true)

        let pinch = UIPinchGestureRecognizer(
            target: context.coordinator,
            action: #selector(Coordinator.handlePinch(_:))
        )
        view.addGestureRecognizer(pinch)

        context.coordinator.attach(to: view)
        controller.bind(view)
        return view
    }

    func updateUIView(_ uiView: SwiftTerm.TerminalView, context: Context) {
        context.coordinator.onRawInput = onRawInput
        context.coordinator.onResize = onResize
        context.coordinator.openURL = openURL
        context.coordinator.onFontSizeChanged = onFontSizeChanged
        context.coordinator.onCopyNotice = onCopyNotice
        if abs(Double(uiView.font.pointSize) - Double(fontSize)) > 0.05 {
            uiView.font = UIFont.monospacedSystemFont(ofSize: fontSize, weight: .regular)
        }
        controller.bind(uiView)
    }

    static func dismantleUIView(_ uiView: SwiftTerm.TerminalView, coordinator: Coordinator) {
        coordinator.teardown()
        coordinator.controller?.unbind(uiView)
        closeWhenMetalIsIdle(uiView)
    }

    @MainActor
    private static func closeWhenMetalIsIdle(_ view: SwiftTerm.TerminalView) {
        guard !view.updateUiClosed() else { return }
        DispatchQueue.main.asyncAfter(deadline: .now() + 0.1) { @MainActor in
            closeWhenMetalIsIdle(view)
        }
    }

    /// 16-color ANSI palette tuned for legibility on the paper-white terminal
    /// surface (#FFFFFF), sharing the warm ink and signal accents of the app.
    private static let ansiPalette: [SwiftTerm.Color] = [
        // Normal 0..7
        SwiftTerm.Color(red8: 0x1F, green8: 0x1E, blue8: 0x1C), // black
        SwiftTerm.Color(red8: 0xA6, green8: 0x32, blue8: 0x3C), // red
        SwiftTerm.Color(red8: 0x23, green8: 0x7A, blue8: 0x42), // green
        SwiftTerm.Color(red8: 0x8A, green8: 0x5A, blue8: 0x00), // yellow
        SwiftTerm.Color(red8: 0x1F, green8: 0x5F, blue8: 0xA8), // blue
        SwiftTerm.Color(red8: 0x7A, green8: 0x3E, blue8: 0x9D), // magenta
        SwiftTerm.Color(red8: 0x1B, green8: 0x74, blue8: 0x80), // cyan
        SwiftTerm.Color(red8: 0x8C, green8: 0x87, blue8: 0x7E), // white
        // Bright 8..15
        SwiftTerm.Color(red8: 0x6E, green8: 0x6A, blue8: 0x63), // bright black
        SwiftTerm.Color(red8: 0xC4, green8: 0x3B, blue8: 0x47), // bright red
        SwiftTerm.Color(red8: 0x2E, green8: 0x9A, blue8: 0x55), // bright green
        SwiftTerm.Color(red8: 0xA6, green8: 0x6A, blue8: 0x00), // bright yellow
        SwiftTerm.Color(red8: 0x2F, green8: 0x77, blue8: 0xC4), // bright blue
        SwiftTerm.Color(red8: 0x9A, green8: 0x55, blue8: 0xBD), // bright magenta
        SwiftTerm.Color(red8: 0x26, green8: 0x91, blue8: 0x9F), // bright cyan
        SwiftTerm.Color(red8: 0xA3, green8: 0x9E, blue8: 0x95)  // bright white
    ]

    @MainActor
    final class Coordinator: NSObject, TerminalViewDelegate {
        private static let controlResetNotification = Notification.Name("SwiftTerm.TerminalView.controlModifierReset")
        private static let metaResetNotification = Notification.Name("SwiftTerm.TerminalView.metaModifierReset")

        weak var controller: VTerminalController?
        var onRawInput: (Data) -> Void
        var onResize: (Int, Int) -> Void
        var openURL: OpenURLAction
        var onFontSizeChanged: ((Double) -> Void)?
        var onCopyNotice: (() -> Void)?

        private var lastSize: (cols: Int, rows: Int) = (0, 0)
        private var pinchBaseFontSize: Double = TerminalFontSizing.defaultSize
        private var lastBellTime: CFTimeInterval = 0
        private weak var observedView: SwiftTerm.TerminalView?
        private var notificationTokens: [NSObjectProtocol] = []
        private var contentOffsetObserver: NSKeyValueObservation?
        private var scrollSyncQueued = false

        init(
            controller: VTerminalController,
            onRawInput: @escaping (Data) -> Void,
            onResize: @escaping (Int, Int) -> Void,
            openURL: OpenURLAction,
            onFontSizeChanged: ((Double) -> Void)?,
            onCopyNotice: (() -> Void)?
        ) {
            self.controller = controller
            self.onRawInput = onRawInput
            self.onResize = onResize
            self.openURL = openURL
            self.onFontSizeChanged = onFontSizeChanged
            self.onCopyNotice = onCopyNotice
        }

        func attach(to view: SwiftTerm.TerminalView) {
            teardown()
            observedView = view
            let center = NotificationCenter.default
            notificationTokens.append(
                center.addObserver(
                    forName: Self.controlResetNotification,
                    object: view,
                    queue: .main
                ) { [weak self] _ in
                    MainActor.assumeIsolated {
                        self?.controller?.syncControlModifierReset()
                    }
                }
            )
            notificationTokens.append(
                center.addObserver(
                    forName: Self.metaResetNotification,
                    object: view,
                    queue: .main
                ) { [weak self] _ in
                    MainActor.assumeIsolated {
                        self?.controller?.syncMetaModifierReset()
                    }
                }
            )
            // Defer scrollPosition/canScroll reads off the KVO callback so we
            // never re-enter SwiftTerm's terminalLock while updateScrollerLocked holds it.
            contentOffsetObserver = view.observe(\.contentOffset, options: [.new]) { [weak self] _, _ in
                Task { @MainActor [weak self] in
                    self?.scheduleScrollSync()
                }
            }
        }

        func teardown() {
            let center = NotificationCenter.default
            for token in notificationTokens {
                center.removeObserver(token)
            }
            notificationTokens.removeAll()
            contentOffsetObserver?.invalidate()
            contentOffsetObserver = nil
            observedView = nil
        }

        private func scheduleScrollSync() {
            guard !scrollSyncQueued, observedView != nil else { return }
            scrollSyncQueued = true
            DispatchQueue.main.async { [weak self] in
                guard let self else { return }
                self.scrollSyncQueued = false
                guard let view = self.observedView else { return }
                self.controller?.noteScrollPosition(view.scrollPosition, canScroll: view.canScroll)
            }
        }

        @objc func handlePinch(_ gesture: UIPinchGestureRecognizer) {
            guard let view = gesture.view as? SwiftTerm.TerminalView else { return }
            switch gesture.state {
            case .began:
                pinchBaseFontSize = Double(view.font.pointSize)
            case .changed:
                let target = TerminalFontSizing.clamp(pinchBaseFontSize * Double(gesture.scale))
                if abs(target - Double(view.font.pointSize)) >= 0.45 {
                    view.font = UIFont.monospacedSystemFont(ofSize: CGFloat(target), weight: .regular)
                    onFontSizeChanged?(target)
                }
            default:
                break
            }
        }

        func sizeChanged(source: SwiftTerm.TerminalView, newCols: Int, newRows: Int) {
            guard newCols > 0, newRows > 0 else { return }
            controller?.noteGridSize(cols: newCols, rows: newRows)
            controller?.noteScrollPosition(source.scrollPosition, canScroll: source.canScroll)
            guard newCols != lastSize.cols || newRows != lastSize.rows else { return }
            lastSize = (newCols, newRows)
            onResize(newCols, newRows)
        }

        func setTerminalTitle(source: SwiftTerm.TerminalView, title: String) {
            controller?.noteTitle(title)
        }

        func hostCurrentDirectoryUpdate(source: SwiftTerm.TerminalView, directory: String?) {}

        func send(source: SwiftTerm.TerminalView, data: ArraySlice<UInt8>) {
            guard !data.isEmpty else { return }
            onRawInput(Data(data))
        }

        func scrolled(source: SwiftTerm.TerminalView, position: Double) {
            controller?.noteScrollPosition(position, canScroll: source.canScroll)
        }

        func requestOpenLink(source: SwiftTerm.TerminalView, request: TerminalLinkRequest) {
            requestOpenLink(source: source, link: request.link, params: [:])
        }

        func requestOpenLink(source: SwiftTerm.TerminalView, link: String, params: [String: String]) {
            guard let url = URL(string: link),
                  let scheme = url.scheme?.lowercased(),
                  scheme == "http" || scheme == "https" else { return }
            openURL(url)
        }

        func bell(source: SwiftTerm.TerminalView) {
            let now = CACurrentMediaTime()
            guard now - lastBellTime >= 0.5 else { return }
            lastBellTime = now
            UIImpactFeedbackGenerator(style: .light).impactOccurred()
        }

        func clipboardCopy(source: SwiftTerm.TerminalView, content: Data) {
            if let text = String(data: content, encoding: .utf8) {
                UIPasteboard.general.string = text
                onCopyNotice?()
            }
        }

        func clipboardRead(source: SwiftTerm.TerminalView) -> Data? { nil }

        func kittyClipboardCapabilities(source: SwiftTerm.TerminalView) -> KittyClipboardCapabilities {
            KittyClipboardCapabilities()
        }

        func kittyClipboardAvailableMimeTypes(
            source: SwiftTerm.TerminalView,
            location: KittyClipboardLocation
        ) -> [String]? { nil }

        func kittyClipboardRead(
            source: SwiftTerm.TerminalView,
            location: KittyClipboardLocation,
            mimeType: String
        ) -> KittyClipboardReadResult? { nil }

        func kittyClipboardWrite(
            source: SwiftTerm.TerminalView,
            location: KittyClipboardLocation,
            content: KittyClipboardWriteContent
        ) -> KittyClipboardWriteResult { .unsupported }

        func kittyClipboardRequestPermission(
            source: SwiftTerm.TerminalView,
            request: KittyClipboardPermissionRequest
        ) -> KittyClipboardPermissionResult { .deny }

        func iTermContent(source: SwiftTerm.TerminalView, content: ArraySlice<UInt8>) {}

        func rangeChanged(source: SwiftTerm.TerminalView, startY: Int, endY: Int) {}
    }
}
