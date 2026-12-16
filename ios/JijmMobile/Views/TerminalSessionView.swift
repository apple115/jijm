import SwiftUI

/// Mutable observable state and actions shared between `TerminalSessionView`
/// and its enclosing screen chrome (navigation bars, embedded headers, menus).
@Observable
@MainActor
final class TerminalSessionHandle {
    let controller = VTerminalController()

    var isAttached: Bool = false
    var isUnsupported: Bool = false
    var hasVTContent: Bool = false
    var isLoading: Bool = true
    var attachError: String?
    var exitMessage: String?
    var hudMessage: String?
    var draftText: String = ""
    var showDraftBar: Bool = false
    var isSendingDraft: Bool = false

    @ObservationIgnored private var hudTask: Task<Void, Never>?
    @ObservationIgnored fileprivate var reloadHandler: (@MainActor () async -> Void)?
    @ObservationIgnored fileprivate var syncSizeHandler: (@MainActor () async -> Void)?

    func showHUD(_ message: String) {
        hudTask?.cancel()
        hudMessage = message
        hudTask = Task { @MainActor [weak self] in
            try? await Task.sleep(nanoseconds: 1_500_000_000)
            guard !Task.isCancelled else { return }
            self?.hudMessage = nil
        }
    }

    func cancelHUD() {
        hudTask?.cancel()
        hudTask = nil
    }

    func applyFontSize(_ next: Double, storage: Binding<Double>) {
        let clamped = TerminalFontSizing.clamp(next)
        storage.wrappedValue = clamped
        showHUD("\(TerminalFontSizing.format(clamped))pt")
    }

    func reload() async {
        await reloadHandler?()
    }

    func syncSizeToHost() async {
        await syncSizeHandler?()
    }
}

/// Shared font sizing and remote grid sync controls placed inside each
/// terminal screen's action menu.
struct TerminalFontMenuSection: View {
    let handle: TerminalSessionHandle
    @Binding var fontSize: Double

    var body: some View {
        Section("\(handle.controller.gridSize.cols)×\(handle.controller.gridSize.rows) · \(TerminalFontSizing.format(fontSize))pt") {
            Button("放大字号 (A+)") {
                handle.applyFontSize(fontSize + TerminalFontSizing.step, storage: $fontSize)
            }
            .disabled(fontSize >= TerminalFontSizing.maxSize)

            Button("缩小字号 (A-)") {
                handle.applyFontSize(fontSize - TerminalFontSizing.step, storage: $fontSize)
            }
            .disabled(fontSize <= TerminalFontSizing.minSize)

            Button("重置字号 (11.5pt)") {
                handle.applyFontSize(TerminalFontSizing.defaultSize, storage: $fontSize)
            }
            .disabled(abs(fontSize - TerminalFontSizing.defaultSize) < 0.05)

            if handle.isAttached && !handle.isUnsupported {
                Button("同步本机尺寸到远端") {
                    Task { await handle.syncSizeToHost() }
                }
            }
        }
    }
}

/// Unified interactive terminal session container shared by Project Terminals,
/// Worker Run Terminals, and the Personal Shell. Owns FIFO/coalesced input,
/// SwiftTerm VT rendering, debounced PTY resize, pinch-zoom HUD, accessory
/// bar, collapsible draft bar, auto-reattach on ready epochs, and clean
/// fallback routing.
struct TerminalSessionView<FallbackContent: View>: View {
    @MainActor
    private final class SessionCoordinator {
        var sendRaw: (@MainActor (Data) async -> Void)?
        var activeDetach: (@MainActor () async -> Void)?
        var queue: TerminalInputQueue?
    }

    let handle: TerminalSessionHandle
    let sessionKey: String
    let readyEpoch: Int
    let isConnected: Bool
    let canAttach: Bool
    let showVTView: Bool
    var showStatusStrip: Bool = true
    var showLoadingOverlay: Bool = true
    var showInputControls: Bool = true
    var autoFocusKeyboard: Bool = false
    var supportsFallbackDraft: Bool = true
    var showsFallbackDraftWhenUnattached: Bool = false
    let accessibilityPrefix: String
    let vtAccessibilityID: String
    var vtAccessibilityLabel: String? = nil
    var vtAccessibilityValue: String? = nil
    let draftFieldIdentifier: String
    let draftSendIdentifier: String
    let onAttach: (_ cols: Int, _ rows: Int, _ onFrame: @escaping (TerminalFramePayload) -> Void) async -> TerminalAttachOutcome
    let onRawInput: (Data) async -> Void
    let onResize: (_ cols: Int, _ rows: Int) async -> Void
    let onDetach: () async -> Void
    var onFallbackKey: ((String) async -> Void)? = nil
    var onFallbackDraft: ((String) async -> Bool)? = nil
    var onStartFallback: (() async -> Void)? = nil
    var onEpochWillReload: (() async -> Void)? = nil
    @ViewBuilder let fallbackContent: () -> FallbackContent

    @AppStorage(TerminalFontSizing.storageKey) private var fontSize: Double = TerminalFontSizing.defaultSize

    @State private var coordinator = SessionCoordinator()
    @State private var attachTask: Task<Void, Never>?
    @State private var resizeDebounceTask: Task<Void, Never>?
    @State private var keyboardVisible = false
    @State private var didAutoFocus = false

    private var usingFallbackInput: Bool {
        if handle.isUnsupported || !showVTView {
            return true
        }
        return !handle.isAttached
    }

    private var accessoryEnabled: Bool {
        guard canAttach else { return false }
        if showVTView && !handle.isUnsupported {
            return handle.isAttached
        }
        return true
    }

    private var draftBarVisible: Bool {
        if handle.isAttached && !handle.isUnsupported {
            return handle.showDraftBar
        }
        if handle.isUnsupported || !showVTView {
            return supportsFallbackDraft
        }
        return supportsFallbackDraft && (handle.showDraftBar || showsFallbackDraftWhenUnattached)
    }

    var body: some View {
        VStack(spacing: 0) {
            if showStatusStrip && !handle.isUnsupported {
                TerminalStatusStrip(
                    isConnected: isConnected,
                    attachError: handle.attachError,
                    controller: handle.controller,
                    onRetryAttach: {
                        Task { await reloadSession() }
                    },
                    onFitHostToPhone: {
                        Task { await syncHostSize() }
                    },
                    onFitPhoneFont: { serverCols in
                        let fitted = TerminalFontSizing.fitSize(
                            serverCols: serverCols,
                            currentCols: handle.controller.gridSize.cols,
                            currentFontSize: fontSize
                        )
                        handle.applyFontSize(fitted, storage: $fontSize)
                    }
                )
            }

            terminalSurface

            if let exitMessage = handle.exitMessage, !exitMessage.isEmpty {
                exitBanner(exitMessage)
            }

            if showInputControls {
                hairlineDivider

                TerminalAccessoryBar(
                    controller: handle.controller,
                    enabled: accessoryEnabled,
                    keyboardVisible: keyboardVisible,
                    draftOpen: draftBarVisible,
                    isPlainTextFallback: usingFallbackInput,
                    accessibilityPrefix: accessibilityPrefix,
                    onToggleDraft: {
                        guard !usingFallbackInput else { return }
                        withAnimation(.easeOut(duration: 0.15)) {
                            handle.showDraftBar.toggle()
                        }
                    },
                    onFallbackKey: { key in
                        Task { await onFallbackKey?(key) }
                    },
                    onModeNotice: { text in
                        handle.showHUD(text)
                    }
                )

                if draftBarVisible {
                    hairlineDivider
                    TerminalDraftComposerBar(
                        text: Bindable(handle).draftText,
                        enabled: canAttach,
                        isSending: handle.isSendingDraft,
                        showCloseButton: handle.isAttached && !handle.isUnsupported,
                        fieldIdentifier: draftFieldIdentifier,
                        sendIdentifier: draftSendIdentifier,
                        onSubmit: sendDraft,
                        onClose: {
                            withAnimation(.easeOut(duration: 0.15)) {
                                handle.showDraftBar = false
                            }
                        }
                    )
                }
            }
        }
        .observeKeyboardVisibility($keyboardVisible)
        .onAppear {
            syncCoordinator()
            if canAttach && showVTView && !handle.isUnsupported && !handle.isAttached && attachTask == nil {
                triggerAttach()
            }
        }
        .onChange(of: sessionKey) { _, _ in
            handleSessionKeyChange()
        }
        .onChange(of: canAttach) { _, ready in
            handleCanAttachChange(ready: ready)
        }
        .onChange(of: readyEpoch) { _, _ in
            guard !handle.isUnsupported else { return }
            Task { @MainActor in
                await onEpochWillReload?()
                if canAttach && showVTView {
                    await reloadSession()
                }
            }
        }
        .onDisappear {
            teardownOnDisappear()
        }
    }

    @ViewBuilder
    private var terminalSurface: some View {
        if showVTView {
            ZStack {
                vtRepresentable
                    .padding(.horizontal, 4)
                    .padding(.top, 4)
                    .background(Theme.terminalBackground)
                    .accessibilityIdentifier(vtAccessibilityID)

                TerminalFloatingHUD(
                    controller: handle.controller,
                    hudMessage: handle.hudMessage,
                    showScrollToBottom: handle.isAttached
                )

                if showLoadingOverlay && canAttach && handle.isLoading && !handle.isAttached && handle.attachError == nil {
                    ProgressView()
                        .tint(Theme.terminalText)
                }
            }
        } else {
            fallbackContent()
        }
    }

    @ViewBuilder
    private var vtRepresentable: some View {
        let base = VTerminalView(
            controller: handle.controller,
            fontSize: CGFloat(TerminalFontSizing.clamp(fontSize)),
            onRawInput: { data in
                guard handle.isAttached, canAttach else { return }
                coordinator.sendRaw = onRawInput
                ensureInputQueue().enqueue(data)
            },
            onResize: { cols, rows in
                scheduleResize(cols: cols, rows: rows)
            },
            onFontSizeChanged: { nextSize in
                fontSize = nextSize
                handle.showHUD("\(TerminalFontSizing.format(nextSize))pt · \(handle.controller.gridSize.cols)×\(handle.controller.gridSize.rows)")
            },
            onCopyNotice: {
                handle.showHUD("已复制")
            }
        )
        if let vtAccessibilityLabel, let vtAccessibilityValue {
            base
                .accessibilityLabel(vtAccessibilityLabel)
                .accessibilityValue(vtAccessibilityValue)
        } else if let vtAccessibilityLabel {
            base.accessibilityLabel(vtAccessibilityLabel)
        } else {
            base
        }
    }

    private var hairlineDivider: some View {
        Rectangle()
            .fill(Theme.terminalHeaderLine)
            .frame(height: 0.5)
    }

    private func exitBanner(_ message: String) -> some View {
        HStack(spacing: 6) {
            Image(systemName: "info.circle")
                .font(.system(size: 12))
                .foregroundStyle(Theme.terminalYellow)
            Text(message)
                .font(Theme.mono(11.5))
                .foregroundStyle(Theme.terminalText)
                .lineLimit(2)
            Spacer(minLength: 0)
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 6)
        .background(Theme.terminalHeaderLine)
    }

    // MARK: - Session Coordinator & Lifecycle

    private func syncCoordinator() {
        coordinator.sendRaw = onRawInput
        _ = ensureInputQueue()
        handle.reloadHandler = { [self] in
            await reloadSession()
        }
        handle.syncSizeHandler = { [self] in
            await syncHostSize()
        }
    }

    @discardableResult
    private func ensureInputQueue() -> TerminalInputQueue {
        if let existing = coordinator.queue {
            return existing
        }
        let created = TerminalInputQueue { [coordinator] batch in
            await coordinator.sendRaw?(batch)
        }
        coordinator.queue = created
        return created
    }

    private func handleSessionKeyChange() {
        attachTask?.cancel()
        attachTask = nil
        resizeDebounceTask?.cancel()
        resizeDebounceTask = nil
        coordinator.queue?.reset()
        if handle.isAttached {
            handle.isAttached = false
            if let previousDetach = coordinator.activeDetach {
                coordinator.activeDetach = nil
                Task { await previousDetach() }
            }
        } else {
            coordinator.activeDetach = nil
        }

        handle.isUnsupported = false
        handle.hasVTContent = false
        handle.attachError = nil
        handle.exitMessage = nil
        handle.isLoading = true
        handle.controller.reset()
        syncCoordinator()

        if canAttach && showVTView {
            triggerAttach()
        }
    }

    private func handleCanAttachChange(ready: Bool) {
        if ready {
            syncCoordinator()
            if !handle.isUnsupported && showVTView && !handle.isAttached && attachTask == nil {
                triggerAttach()
            }
        } else {
            attachTask?.cancel()
            attachTask = nil
            resizeDebounceTask?.cancel()
            resizeDebounceTask = nil
            coordinator.queue?.reset()
            if handle.isAttached {
                handle.isAttached = false
                if let activeDetach = coordinator.activeDetach {
                    coordinator.activeDetach = nil
                    Task { await activeDetach() }
                }
            }
        }
    }

    private func teardownOnDisappear() {
        attachTask?.cancel()
        attachTask = nil
        resizeDebounceTask?.cancel()
        resizeDebounceTask = nil
        handle.cancelHUD()
        coordinator.queue?.reset()
        handle.reloadHandler = nil
        handle.syncSizeHandler = nil
        if handle.isAttached {
            handle.isAttached = false
            let detachAction = coordinator.activeDetach ?? onDetach
            coordinator.activeDetach = nil
            Task { await detachAction() }
        }
    }

    private func triggerAttach() {
        attachTask?.cancel()
        attachTask = Task { @MainActor in
            defer { attachTask = nil }
            await startSession()
        }
    }

    private func reloadSession() async {
        attachTask?.cancel()
        attachTask = nil
        resizeDebounceTask?.cancel()
        resizeDebounceTask = nil
        coordinator.queue?.reset()

        handle.isUnsupported = false
        handle.attachError = nil
        handle.exitMessage = nil
        handle.isLoading = true
        handle.controller.reset()

        if handle.isAttached {
            handle.isAttached = false
            let detachAction = coordinator.activeDetach ?? onDetach
            coordinator.activeDetach = nil
            await detachAction()
        }

        guard canAttach && showVTView else {
            handle.isLoading = false
            return
        }
        syncCoordinator()
        triggerAttach()
        await attachTask?.value
    }

    private func startSession() async {
        guard canAttach && showVTView else { return }
        syncCoordinator()
        let size = await handle.controller.waitForInitialGridSize()
        guard !Task.isCancelled, canAttach, showVTView else { return }

        handle.controller.reset()
        handle.hasVTContent = false
        coordinator.activeDetach = onDetach

        let outcome = await onAttach(size.cols, size.rows) { frame in
            if frame.cols > 0, frame.rows > 0 {
                handle.controller.noteServerGridSize(cols: frame.cols, rows: frame.rows)
            }
            if !frame.data.isEmpty {
                handle.controller.feed(frame.data)
                handle.hasVTContent = true
            }
            handle.isLoading = false
            if frame.closed {
                if !frame.error.isEmpty {
                    handle.exitMessage = frame.error
                } else if let code = frame.exitCode {
                    handle.exitMessage = "终端已退出（代码 \(code)）"
                } else {
                    handle.exitMessage = "终端已关闭"
                }
            }
        }

        guard !Task.isCancelled else {
            if case .attached = outcome {
                let detachAction = coordinator.activeDetach ?? onDetach
                coordinator.activeDetach = nil
                await detachAction()
            } else {
                coordinator.activeDetach = nil
            }
            return
        }

        switch outcome {
        case .attached(let info):
            handle.isAttached = true
            handle.isUnsupported = false
            handle.attachError = nil
            handle.isLoading = false
            handle.controller.noteServerGridSize(cols: info.cols, rows: info.rows)
            let settled = handle.controller.gridSize
            if settled.cols != size.cols || settled.rows != size.rows {
                await onResize(settled.cols, settled.rows)
            }
            requestInitialKeyboardFocus()
        case .unsupported:
            handle.isAttached = false
            handle.isUnsupported = true
            handle.attachError = nil
            handle.isLoading = false
            coordinator.activeDetach = nil
            await onStartFallback?()
        case .failed(let message):
            handle.isAttached = false
            handle.isUnsupported = false
            handle.isLoading = false
            handle.attachError = message
            coordinator.activeDetach = nil
        }
    }

    /// Delivers focus only after the terminal is attached and the previous
    /// keyboard has had time to finish hiding, so keyboardWillShow fires and
    /// the accessory bar tracks the terminal's own keyboard.
    private func requestInitialKeyboardFocus() {
        guard autoFocusKeyboard, !didAutoFocus else { return }
        didAutoFocus = true
        Task { @MainActor in
            try? await Task.sleep(nanoseconds: 250_000_000)
            guard !Task.isCancelled, handle.isAttached, canAttach,
                  showVTView, !handle.isUnsupported else { return }
            handle.controller.focusKeyboard()
        }
    }

    private func scheduleResize(cols: Int, rows: Int) {
        guard handle.isAttached, !handle.isUnsupported else { return }
        resizeDebounceTask?.cancel()
        resizeDebounceTask = Task { @MainActor in
            try? await Task.sleep(nanoseconds: 120_000_000)
            guard !Task.isCancelled, handle.isAttached, !handle.isUnsupported else { return }
            await onResize(cols, rows)
        }
    }

    private func syncHostSize() async {
        guard handle.isAttached, !handle.isUnsupported else { return }
        let size = handle.controller.gridSize
        await onResize(size.cols, size.rows)
        handle.showHUD("已发送尺寸 \(size.cols)×\(size.rows)")
    }

    private func sendDraft() {
        let text = handle.draftText
        guard !text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty,
              canAttach,
              !handle.isSendingDraft else {
            return
        }

        if handle.isAttached && !handle.isUnsupported {
            handle.draftText = ""
            handle.controller.sendText(text, enter: true)
            return
        }

        guard let onFallbackDraft else { return }
        handle.isSendingDraft = true
        Task { @MainActor in
            let sent = await onFallbackDraft(text)
            if sent {
                handle.draftText = ""
            }
            handle.isSendingDraft = false
        }
    }
}
