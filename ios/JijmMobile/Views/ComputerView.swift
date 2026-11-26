import SwiftUI
import UIKit

/// The fourth tab: list the Mac's windows, mirror one into a canvas, and
/// forward taps, drags, keys and typed text back to the desktop.
struct ComputerView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.scenePhase) private var scenePhase

    @State private var gestures = ComputerGestureModel()
    @State private var showWindows = false
    @State private var showConnection = false
    @State private var text = ""
    @State private var inputOpen = false
    @State private var longPressTask: Task<Void, Never>?
    @State private var clickExpiryTask: Task<Void, Never>?
    @State private var staleTask: Task<Void, Never>?
    @State private var pendingUnwatch: Task<Void, Never>?
    @State private var frameStale = false
    @State private var pinching = false
    @FocusState private var inputFocused: Bool

    private var state: ComputerStatePayload? { model.computerState }
    private var frame: ComputerDisplayFrame? { model.computerFrame }
    private var selection: ComputerWindowPayload? { model.computerSelection }
    private var connected: Bool { model.toolHostReady }

    var body: some View {
        VStack(spacing: 0) {
            header
            ToolHostBar()
            if !connected {
                offlineBanner
            }
            windowRow
            if let permissionWarning {
                permissionRow(permissionWarning)
            }
            mirror
            if inputOpen {
                inputTray
            }
        }
        .background(Theme.background.ignoresSafeArea())
        .toolbar(.hidden, for: .navigationBar)
        .sheet(isPresented: $showWindows) {
            ComputerWindowPicker()
                .jijmNoticeBanner()
        }
        .sheet(isPresented: $showConnection) {
            ConnectionView()
                .jijmNoticeBanner()
        }
        .onAppear {
            cancelPendingUnwatch()
            startStaleTimer()
            Task { await model.computerPageAppeared() }
        }
        .onDisappear {
            cancelTimers()
            scheduleUnwatch()
        }
        .onChange(of: scenePhase) { _, phase in
            if phase == .active {
                cancelPendingUnwatch()
                startStaleTimer()
                Task { await model.computerPageAppeared() }
            } else {
                cancelTimers()
                scheduleUnwatch()
            }
        }
        .onChange(of: model.effectiveToolHostID) { _, _ in
            Task { await model.refreshComputerWindows() }
        }
        .onChange(of: model.computerWatching) { _, watching in
            if watching {
                startStaleTimer()
            } else {
                staleTask?.cancel()
                staleTask = nil
                frameStale = false
            }
        }
        .onChange(of: model.computerFrameSeq) { _, _ in
            frameStale = false
        }
        .onChange(of: frameStale) { _, stale in
            // A first frame that never arrives is often a missing Mac
            // permission; refresh the projection so the permission row can
            // explain it instead of leaving only a spinner.
            if stale, frame == nil {
                Task { await model.refreshComputerWindows() }
            }
        }
        .onChange(of: model.toolHostReady) { _, ready in
            guard ready else { return }
            Task {
                await model.refreshComputerWindows()
                await model.resumeComputerWatch()
            }
        }
    }

    // MARK: - Page lifecycle

    /// Leaving the page releases the stream only after a short grace period.
    /// A fast tab switch would otherwise land its unwatch after the returning
    /// page's watch and kill the fresh stream.
    private func scheduleUnwatch() {
        pendingUnwatch?.cancel()
        pendingUnwatch = Task {
            try? await Task.sleep(nanoseconds: 1_200_000_000)
            guard !Task.isCancelled else { return }
            await model.unwatchComputer()
        }
    }

    private func cancelPendingUnwatch() {
        pendingUnwatch?.cancel()
        pendingUnwatch = nil
    }

    private func startStaleTimer() {
        staleTask?.cancel()
        staleTask = Task {
            while !Task.isCancelled {
                evaluateStale()
                try? await Task.sleep(nanoseconds: 2_000_000_000)
            }
        }
    }

    private func evaluateStale() {
        frameStale = ComputerStaleness.isStale(
            connected: connected,
            watching: model.computerWatching,
            frameAt: model.computerFrameAt,
            watchStartedAt: model.computerWatchStartedAt
        )
    }

    // MARK: - Header

    private var header: some View {
        HStack(spacing: 4) {
            Text("电脑")
                .font(Theme.text(15, weight: .semibold))
                .foregroundStyle(Theme.text)
                .accessibilityIdentifier("computer.title")

            Spacer(minLength: 8)

            qualityMenu

            Button {
                Task { await model.refreshComputer() }
            } label: {
                Image(systemName: "arrow.clockwise")
                    .font(.system(size: 17, weight: .regular))
                    .foregroundStyle(Theme.accent)
                    .frame(width: 36, height: 36)
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .disabled(!connected || model.computerWindowsLoading)
            .opacity(!connected || model.computerWindowsLoading ? 0.4 : 1)
            .accessibilityIdentifier("computer.refresh")
            .accessibilityLabel("刷新窗口")
        }
        .padding(.horizontal, 16)
        .frame(height: 44)
    }

    private var qualityMenu: some View {
        Menu {
            ForEach(Self.qualityChoices, id: \.value) { choice in
                Button {
                    model.setComputerProfile(choice.value)
                } label: {
                    if model.computerProfile == choice.value {
                        Label(choice.name, systemImage: "checkmark")
                    } else {
                        Text(choice.name)
                    }
                }
            }
        } label: {
            HStack(spacing: 4) {
                Image(systemName: "slider.horizontal.3")
                    .font(.system(size: 11, weight: .medium))
                Text(qualityName(for: model.computerProfile))
                    .font(Theme.text(12, weight: .medium))
            }
            .foregroundStyle(Theme.accent)
            .padding(.horizontal, 9)
            .frame(height: 28)
            .background(Theme.accentSoft, in: Capsule())
            .overlay {
                Capsule()
                    .strokeBorder(Theme.accent.opacity(0.22), lineWidth: 0.5)
            }
            .contentShape(Capsule())
        }
        .accessibilityIdentifier("computer.quality")
        .accessibilityLabel("画质，\(qualityName(for: model.computerProfile))")
    }

    private static let qualityChoices: [(value: String, name: String)] = [
        ("auto", "自动"),
        ("sharp", "清晰"),
        ("saver", "省流")
    ]

    private func qualityName(for value: String) -> String {
        Self.qualityChoices.first { $0.value == value }?.name ?? "自动"
    }

    private var offlineBanner: some View {
        HStack(spacing: 6) {
            Image(systemName: "wifi.slash")
                .font(.system(size: 11))
            Text(offlineText)
                .font(Theme.text(11.5))
                .lineLimit(1)
            Spacer(minLength: 0)
        }
        .foregroundStyle(Theme.faint)
        .padding(.horizontal, 16)
        .frame(height: 26)
        .background(Theme.contextBackground)
        .overlay(alignment: .bottom) { Hairline() }
        .accessibilityElement(children: .combine)
        .accessibilityIdentifier("computer.offline")
        .accessibilityLabel(offlineText)
    }

    private var offlineText: String {
        switch model.connection {
        case .reconnecting(let attempt):
            return "未连接 · 正在重试（第 \(attempt) 次）"
        default:
            return "未连接 · 保留最后一帧"
        }
    }

    // MARK: - Window row

    /// One row doubles as the picker trigger and the status line, so the
    /// mirror gets every point the old separate status row used.
    private var windowRow: some View {
        ZStack {
            // The button sits behind the visual row (which does not take
            // touches), keeping `computer.picker` and `computer.status` as
            // separate accessibility elements.
            Button {
                showWindows = true
            } label: {
                Color.clear
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityIdentifier("computer.picker")
            .accessibilityLabel("选择窗口")
            .accessibilityValue(selection?.displayName ?? "未选择")

            HStack(spacing: 10) {
                Image(systemName: "macwindow")
                    .font(.system(size: 14, weight: .regular))
                    .foregroundStyle(Theme.faint)
                    .frame(width: 20)

                VStack(alignment: .leading, spacing: 2) {
                    HStack(spacing: 8) {
                        Text(selection?.displayName ?? "选择窗口")
                            .font(Theme.text(13.5, weight: .medium))
                            .foregroundStyle(Theme.text)
                            .lineLimit(1)
                            .truncationMode(.middle)

                        Spacer(minLength: 6)

                        if let selection {
                            Text(selection.sizeText)
                                .font(Theme.mono(10.5))
                                .foregroundStyle(Theme.faint)
                                .lineLimit(1)
                        }
                    }

                    HStack(spacing: 5) {
                        Circle()
                            .fill(statusColor)
                            .frame(width: 6, height: 6)

                        Text(statusText)
                            .font(Theme.text(11.5))
                            .foregroundStyle(Theme.muted)
                            .lineLimit(1)
                            .truncationMode(.tail)
                            .accessibilityIdentifier("computer.status")
                            .accessibilityLabel("电脑状态")
                            .accessibilityValue(statusText)

                        if model.computerShowsCellularSaver {
                            Text("蜂窝网络 · 省流")
                                .font(Theme.text(10.5, weight: .medium))
                                .foregroundStyle(Theme.warn)
                                .lineLimit(1)
                                .accessibilityIdentifier("computer.cellular")
                                .accessibilityLabel("蜂窝网络，省流")
                        }
                    }
                }

                Image(systemName: "chevron.right")
                    .font(.system(size: 11, weight: .semibold))
                    .foregroundStyle(Theme.faint)
            }
            .padding(.horizontal, 16)
            .allowsHitTesting(false)
        }
        .frame(height: 48)
        .overlay(alignment: .bottom) { Hairline() }
    }

    private var statusText: String {
        if !connected {
            return "尚未连接 Mac"
        }
        if let state, !state.status.isEmpty {
            return state.status
        }
        if model.computerWindowsLoading {
            return "正在读取窗口…"
        }
        if state?.mirrored == true {
            return "正在镜像"
        }
        return "没有镜像窗口"
    }

    private var statusColor: Color {
        guard connected else { return Theme.idleDot }
        if state?.mirrored == true, model.computerWatching {
            return Theme.ok
        }
        if state?.mirrored == true {
            return Theme.accent
        }
        return Theme.idleDot
    }

    private var permissionWarning: String? {
        guard let permissions = state?.permissions, !permissions.isComplete else {
            return nil
        }
        var missing: [String] = []
        if !permissions.screenCapture { missing.append("屏幕录制") }
        if !permissions.accessibility { missing.append("辅助功能") }
        if !permissions.postEvent { missing.append("事件投递") }
        guard !missing.isEmpty else { return nil }
        return "在 Mac 上授予\(missing.joined(separator: "、"))权限"
    }

    private func permissionRow(_ text: String) -> some View {
        HStack(alignment: .top, spacing: 6) {
            Image(systemName: "exclamationmark.triangle")
                .font(.system(size: 10.5))
                .padding(.top, 1)
            Text(text)
                .font(Theme.text(11))
                .fixedSize(horizontal: false, vertical: true)
            Spacer(minLength: 0)
        }
        .foregroundStyle(Theme.warn)
        .padding(.horizontal, 16)
        .padding(.vertical, 5)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(Theme.warnSoft)
        .accessibilityElement(children: .combine)
        .accessibilityIdentifier("computer.permission")
        .accessibilityLabel(text)
    }

    // MARK: - Mirror

    private var mirror: some View {
        GeometryReader { geometry in
            ZStack {
                Theme.mirrorBackground

                if let frame {
                    frameContent(frame)
                } else {
                    mirrorPlaceholder
                }

                // The canvas itself is the element the smoke test reads for
                // "frame WxH seq N". It sits under the gesture surface and
                // never takes touches, so the placeholder's buttons still work.
                Color.clear
                    .allowsHitTesting(false)
                    .accessibilityElement(children: .ignore)
                    .accessibilityIdentifier("computer.mirror")
                    .accessibilityLabel("电脑画面")
                    .accessibilityValue(mirrorValue)

                if frame != nil {
                    gestureSurface
                }

                VStack(spacing: 0) {
                    Spacer(minLength: 0)
                    HStack(alignment: .bottom, spacing: 8) {
                        if showsStale {
                            staleCapsule
                        }
                        Spacer(minLength: 0)
                        inputToggle
                    }
                    .padding(12)
                }
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)
            .clipped()
            .onChange(of: geometry.size, initial: true) { _, size in
                gestures.updateCanvas(size: size)
            }
            .onChange(of: frame?.size, initial: true) { _, size in
                if let size {
                    gestures.updateImageSize(size)
                }
            }
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
    }

    private var showsStale: Bool {
        connected && model.computerWatching && frameStale
    }

    private var staleCapsule: some View {
        Button {
            Task { await model.refreshComputer() }
        } label: {
            Text(frame == nil ? "没有收到画面 · 点按重连" : "画面已暂停 · 点按重连")
                .font(Theme.text(11, weight: .medium))
                .foregroundStyle(.white.opacity(0.92))
                .padding(.horizontal, 10)
                .frame(height: 26)
                .background(Color.black.opacity(0.58), in: Capsule())
                .overlay {
                    Capsule()
                        .strokeBorder(.white.opacity(0.16), lineWidth: 0.5)
                }
                .frame(minWidth: 44, minHeight: 44)
                .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier("computer.stale")
        .accessibilityLabel(
            frame == nil ? "没有收到画面，点按重连" : "画面已暂停，点按重连"
        )
    }

    private var inputToggle: some View {
        Button {
            withAnimation(.easeInOut(duration: 0.16)) {
                inputOpen.toggle()
            }
            if !inputOpen {
                inputFocused = false
            }
        } label: {
            HStack(spacing: 4) {
                Image(systemName: inputOpen ? "chevron.down" : "keyboard")
                    .font(.system(size: 11, weight: .medium))
                Text(inputOpen ? "收起" : "输入")
                    .font(Theme.text(12, weight: .medium))
            }
            .foregroundStyle(Theme.accent)
            .padding(.horizontal, 10)
            .frame(height: 30)
            .background(Theme.accentSoft, in: Capsule())
            .overlay {
                Capsule()
                    .strokeBorder(Theme.accent.opacity(0.22), lineWidth: 0.5)
            }
            .contentShape(Capsule())
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier("computer.input.toggle")
        .accessibilityLabel(inputOpen ? "收起输入" : "显示输入")
    }

    private var mirrorValue: String {
        guard let frame else { return "no frame" }
        let media = frame.header.isVideo ? "h264" : "jpeg"
        return "frame \(frame.header.width)x\(frame.header.height) seq \(frame.header.seq) \(media)"
    }

    @ViewBuilder
    private func frameContent(_ frame: ComputerDisplayFrame) -> some View {
        Group {
            if frame.isVideo {
                ComputerVideoView(header: frame.header, data: frame.data)
            } else if let image = frame.image {
                Image(uiImage: image)
                    .resizable()
                    .aspectRatio(contentMode: .fit)
            }
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .scaleEffect(gestures.mapping.zoom)
        .offset(
            x: gestures.mapping.offset.width,
            y: gestures.mapping.offset.height
        )
        .opacity(dimsFrame ? 0.55 : 1)
    }

    private var dimsFrame: Bool {
        !connected || !model.computerWatching || state?.mirrored == false
    }

    @ViewBuilder
    private var mirrorPlaceholder: some View {
        VStack(spacing: 10) {
            if !connected {
                Image(systemName: "wifi.slash")
                    .font(.system(size: 22, weight: .light))
                    .foregroundStyle(Theme.mirrorDim)
                Text("尚未连接 Mac")
                    .font(Theme.text(13, weight: .medium))
                    .foregroundStyle(Theme.mirrorDim)
                Button {
                    showConnection = true
                } label: {
                    Text("连接 Mac")
                        .font(Theme.text(12.5, weight: .semibold))
                        .foregroundStyle(.white)
                        .padding(.horizontal, 14)
                        .frame(height: 30)
                        .background(Theme.accent, in: Capsule())
                }
                .buttonStyle(.plain)
                .accessibilityIdentifier("computer.connect")
                .accessibilityLabel("连接 Mac")
            } else if model.computerWatching {
                if frameStale {
                    Image(systemName: "display.trianglebadge.exclamationmark")
                        .font(.system(size: 22, weight: .light))
                        .foregroundStyle(Theme.mirrorDim)
                    Text("没有收到画面")
                        .font(Theme.text(12.5, weight: .medium))
                        .foregroundStyle(Theme.mirrorDim)
                    Text("检查窗口是否仍在，或授予屏幕录制权限。")
                        .font(Theme.text(11.5))
                        .foregroundStyle(Theme.mirrorDim)
                        .multilineTextAlignment(.center)
                } else {
                    ProgressView()
                        .tint(Theme.mirrorDim)
                    Text("正在等待画面…")
                        .font(Theme.text(12.5))
                        .foregroundStyle(Theme.mirrorDim)
                }
            } else if let selection {
                Image(systemName: "display")
                    .font(.system(size: 24, weight: .light))
                    .foregroundStyle(Theme.mirrorDim)
                Text(selection.displayName)
                    .font(Theme.text(12.5))
                    .foregroundStyle(Theme.mirrorDim)
                    .lineLimit(1)
                Button {
                    Task { await model.watchComputer(windowID: selection.id) }
                } label: {
                    Text("点按开始观看")
                        .font(Theme.text(12.5, weight: .semibold))
                        .foregroundStyle(.white)
                        .padding(.horizontal, 14)
                        .frame(height: 30)
                        .background(Theme.accent, in: Capsule())
                }
                .buttonStyle(.plain)
                .accessibilityIdentifier("computer.start")
                .accessibilityLabel("点按开始观看")
            } else {
                Image(systemName: "display")
                    .font(.system(size: 24, weight: .light))
                    .foregroundStyle(Theme.mirrorDim)
                Text("选择一个窗口开始")
                    .font(Theme.text(12.5))
                    .foregroundStyle(Theme.mirrorDim)
            }
        }
        .padding(20)
    }

    // MARK: Gestures

    private var gestureSurface: some View {
        Color.clear
            .contentShape(Rectangle())
            .gesture(
                TwoFingerPanGesture(
                    onBegan: { point in
                        gestures.beginTwoFinger(
                            at: point,
                            time: Date.timeIntervalSinceReferenceDate
                        )
                    },
                    onChanged: { _, translation in
                        handle(gestures.updateTwoFinger(
                            translation: translation,
                            time: Date.timeIntervalSinceReferenceDate
                        ))
                    },
                    onEnded: { _, _ in
                        handle(gestures.endTwoFinger(
                            time: Date.timeIntervalSinceReferenceDate
                        ))
                    }
                )
            )
            .simultaneousGesture(dragGesture)
            .simultaneousGesture(magnifyGesture)
            .accessibilityHidden(true)
    }

    private var dragGesture: some Gesture {
        DragGesture(minimumDistance: 0)
            .onChanged { value in
                guard frame != nil else { return }
                let wasDragging = gestures.isDragging
                let actions = gestures.dragChanged(
                    at: value.startLocation,
                    translation: value.translation,
                    time: value.time.timeIntervalSinceReferenceDate
                )
                handle(actions)
                if !wasDragging, gestures.isDragging {
                    scheduleLongPress()
                }
            }
            .onEnded { value in
                guard frame != nil else { return }
                longPressTask?.cancel()
                longPressTask = nil
                handle(gestures.dragEnded(
                    at: value.location,
                    translation: value.translation,
                    time: value.time.timeIntervalSinceReferenceDate
                ))
                if gestures.hasPendingClick {
                    scheduleClickExpiry()
                }
            }
    }

    private var magnifyGesture: some Gesture {
        MagnifyGesture()
            .onChanged { value in
                if !pinching {
                    pinching = true
                    gestures.beginPinch(anchor: value.startLocation)
                }
                gestures.updatePinch(magnification: value.magnification)
            }
            .onEnded { _ in
                pinching = false
                gestures.endPinch()
            }
    }

    private func scheduleLongPress() {
        longPressTask?.cancel()
        longPressTask = Task {
            // Slightly longer than the model's 0.55 s so the comparison
            // cannot lose to a task that wakes a hair early.
            try? await Task.sleep(nanoseconds: 560_000_000)
            guard !Task.isCancelled else { return }
            handle(gestures.fireLongPress(
                at: Date.timeIntervalSinceReferenceDate
            ))
        }
    }

    private func scheduleClickExpiry() {
        clickExpiryTask?.cancel()
        clickExpiryTask = Task {
            // A short margin keeps the model's 220 ms comparison true when
            // the sleep wakes a fraction early.
            try? await Task.sleep(nanoseconds: 232_000_000)
            guard !Task.isCancelled else { return }
            handle(gestures.expirePendingClick(
                at: Date.timeIntervalSinceReferenceDate
            ))
        }
    }

    private func cancelTimers() {
        longPressTask?.cancel()
        longPressTask = nil
        clickExpiryTask?.cancel()
        clickExpiryTask = nil
        staleTask?.cancel()
        staleTask = nil
        frameStale = false
    }

    private func handle(_ actions: [ComputerGestureModel.Action]) {
        for action in actions {
            switch action {
            case .click(let x, let y, let clicks):
                Task {
                    await model.sendComputerClick(
                        x: x,
                        y: y,
                        button: "left",
                        clicks: clicks
                    )
                }
            case .rightClick(let x, let y):
                Task {
                    await model.sendComputerClick(
                        x: x,
                        y: y,
                        button: "right",
                        clicks: 1
                    )
                }
            case .scroll(let x, let y, let dx, let dy):
                Task {
                    await model.sendComputerScroll(x: x, y: y, dx: dx, dy: dy)
                }
            }
        }
    }

    // MARK: - Keys

    private struct ComputerKey: Identifiable {
        let id: String
        let key: String
        let label: String
        let accessibilityLabel: String
    }

    private static let keys: [ComputerKey] = [
        ComputerKey(id: "esc", key: "esc", label: "esc", accessibilityLabel: "Esc 键"),
        ComputerKey(id: "tab", key: "tab", label: "tab", accessibilityLabel: "Tab 键"),
        ComputerKey(id: "enter", key: "enter", label: "enter", accessibilityLabel: "回车键"),
        ComputerKey(id: "up", key: "up", label: "↑", accessibilityLabel: "上方向键"),
        ComputerKey(id: "down", key: "down", label: "↓", accessibilityLabel: "下方向键"),
        ComputerKey(id: "left", key: "left", label: "←", accessibilityLabel: "左方向键"),
        ComputerKey(id: "right", key: "right", label: "→", accessibilityLabel: "右方向键"),
        ComputerKey(id: "cmd-a", key: "cmd+a", label: "⌘A", accessibilityLabel: "Command+A"),
        ComputerKey(id: "cmd-c", key: "cmd+c", label: "⌘C", accessibilityLabel: "Command+C"),
        ComputerKey(id: "cmd-v", key: "cmd+v", label: "⌘V", accessibilityLabel: "Command+V"),
        ComputerKey(id: "cmd-z", key: "cmd+z", label: "⌘Z", accessibilityLabel: "Command+Z"),
        ComputerKey(id: "cmd-w", key: "cmd+w", label: "⌘W", accessibilityLabel: "Command+W"),
        ComputerKey(id: "ctrl-c", key: "ctrl+c", label: "⌃C", accessibilityLabel: "Control+C"),
        ComputerKey(id: "shift-tab", key: "shift+tab", label: "⇧Tab", accessibilityLabel: "Shift+Tab"),
        ComputerKey(id: "space", key: "space", label: "space", accessibilityLabel: "空格键")
    ]

    /// The input affordance is opt-in: the tray exists only while the floating
    /// toggle says so, so its controls leave the accessibility tree when
    /// closed. Nothing here focuses the text field on its own.
    private var inputTray: some View {
        VStack(spacing: 0) {
            Hairline()
            inputBar
            keyBar
        }
        .background(Theme.background)
    }

    private var keyBar: some View {
        ScrollView(.horizontal, showsIndicators: false) {
            HStack(spacing: 7) {
                ForEach(Self.keys) { key in
                    Button {
                        Task { await model.sendComputerKeys([key.key]) }
                    } label: {
                        Text(key.label)
                            .font(Theme.mono(12, weight: .medium))
                            .foregroundStyle(Theme.text)
                            .padding(.horizontal, 9)
                            .frame(minWidth: 42)
                            .frame(height: 34)
                            .background(
                                Theme.raise,
                                in: RoundedRectangle(cornerRadius: 7, style: .continuous)
                            )
                            .overlay {
                                RoundedRectangle(cornerRadius: 7, style: .continuous)
                                    .strokeBorder(Theme.lineStrong, lineWidth: 0.5)
                            }
                            .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                    .disabled(!connected)
                    .opacity(connected ? 1 : 0.35)
                    .accessibilityIdentifier("computer.key.\(key.id)")
                    .accessibilityLabel(key.accessibilityLabel)
                }
            }
            .padding(.horizontal, 12)
            .padding(.vertical, 7)
        }
        .background(Theme.background)
        .overlay(alignment: .top) { Hairline() }
    }

    // MARK: - Text input

    private var inputBar: some View {
        HStack(spacing: 8) {
            TextField("输入文字…", text: $text)
                .font(Theme.text(13))
                .foregroundStyle(Theme.text)
                .tint(Theme.accent)
                .textFieldStyle(.plain)
                .submitLabel(.send)
                .onSubmit(sendText)
                .disabled(!connected)
                .padding(.horizontal, 12)
                .frame(height: 38)
                .background(
                    Theme.raise,
                    in: RoundedRectangle(cornerRadius: 9, style: .continuous)
                )
                .overlay {
                    RoundedRectangle(cornerRadius: 9, style: .continuous)
                        .strokeBorder(Theme.lineStrong, lineWidth: 0.5)
                }
                .focused($inputFocused)
                .accessibilityIdentifier("computer.input.field")
                .accessibilityLabel("输入文字")

            Button(action: sendText) {
                Image(systemName: "arrow.up")
                    .font(.system(size: 15, weight: .semibold))
                    .foregroundStyle(.white)
                    .frame(width: 34, height: 34)
                    .background(
                        canSendText ? Theme.accent : Theme.raise,
                        in: Circle()
                    )
            }
            .buttonStyle(.plain)
            .disabled(!canSendText)
            .accessibilityIdentifier("computer.input.send")
            .accessibilityLabel("发送文字")
        }
        .padding(.horizontal, 12)
        .padding(.top, 7)
        .padding(.bottom, 8)
        .background(Theme.background)
    }

    private var canSendText: Bool {
        connected
            && !text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
    }

    private func sendText() {
        let value = text
        guard canSendText else { return }
        Task {
            if await model.sendComputerText(value) {
                text = ""
            }
        }
    }
}

/// A mirror is stale when no frame arrived for eight seconds, measured from
/// the newest frame or — before any frame exists — from the start of the
/// watch. Kept pure so the first-frame rule is unit-testable.
enum ComputerStaleness {
    static let limit: TimeInterval = 8

    static func isStale(
        connected: Bool,
        watching: Bool,
        frameAt: Date?,
        watchStartedAt: Date?,
        now: Date = Date()
    ) -> Bool {
        guard connected, watching, let reference = frameAt ?? watchStartedAt else {
            return false
        }
        return now.timeIntervalSince(reference) > limit
    }
}

// MARK: - Window picker sheet

private struct ComputerWindowPicker: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss

    private var connected: Bool { model.toolHostReady }

    var body: some View {
        VStack(spacing: 0) {
            header

            ScrollView {
                VStack(spacing: 10) {
                    if model.computerWindows.isEmpty {
                        emptyState
                    } else {
                        windowCard
                    }

                    if let warning = permissionWarning {
                        Text(warning)
                            .font(Theme.text(11))
                            .foregroundStyle(Theme.warn)
                            .frame(maxWidth: .infinity, alignment: .leading)
                            .padding(.horizontal, 2)
                            .accessibilityIdentifier("computer.windows.permission")
                            .accessibilityLabel(warning)
                    }
                }
                .padding(.horizontal, 16)
                .padding(.top, 10)
                .padding(.bottom, 24)
            }
        }
        .background(Theme.background.ignoresSafeArea())
        .accessibilityIdentifier("computer.windows")
    }

    private var header: some View {
        HStack {
            Text("选择窗口")
                .font(Theme.text(20, weight: .bold))
                .tracking(-0.3)
                .foregroundStyle(Theme.text)
                .accessibilityIdentifier("computer.windows.title")

            Spacer()

            Button {
                Task { await model.refreshComputerWindows() }
            } label: {
                Image(systemName: "arrow.clockwise")
                    .font(.system(size: 15))
                    .foregroundStyle(Theme.accent)
                    .frame(width: 34, height: 34)
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .disabled(!connected || model.computerWindowsLoading)
            .opacity(!connected || model.computerWindowsLoading ? 0.4 : 1)
            .accessibilityIdentifier("computer.windows.refresh")
            .accessibilityLabel("刷新窗口列表")

            Button("关闭") {
                dismiss()
            }
            .font(Theme.text(15, weight: .medium))
            .foregroundStyle(Theme.accent)
            .accessibilityIdentifier("computer.windows.close")
            .accessibilityLabel("关闭")
        }
        .padding(.horizontal, 16)
        .frame(height: 52)
    }

    private var emptyState: some View {
        VStack(spacing: 8) {
            Image(systemName: "macwindow")
                .font(.system(size: 22, weight: .light))
                .foregroundStyle(Theme.faint)
            Text(connected ? "没有可镜像的窗口" : "尚未连接 Mac")
                .font(Theme.text(12.5))
                .foregroundStyle(Theme.muted)
        }
        .frame(maxWidth: .infinity)
        .padding(.vertical, 34)
        .accessibilityIdentifier("computer.windows.empty")
    }

    private var windowCard: some View {
        PanelCard {
            VStack(spacing: 0) {
                ForEach(Array(model.computerWindows.enumerated()), id: \.element.id) { index, window in
                    row(window)
                    if index < model.computerWindows.count - 1 {
                        Hairline()
                            .padding(.leading, 14)
                    }
                }
            }
        }
    }

    private func row(_ window: ComputerWindowPayload) -> some View {
        Button {
            dismiss()
            Task { await model.watchComputer(windowID: window.id) }
        } label: {
            HStack(spacing: 11) {
                Image(systemName: "macwindow")
                    .font(.system(size: 15))
                    .foregroundStyle(Theme.faint)
                    .frame(width: 22)

                VStack(alignment: .leading, spacing: 3) {
                    Text(window.displayName)
                        .font(Theme.text(14, weight: .medium))
                        .foregroundStyle(Theme.text)
                        .lineLimit(1)
                        .truncationMode(.middle)

                    HStack(spacing: 6) {
                        Text(window.sizeText)
                            .font(Theme.mono(10.5))
                            .foregroundStyle(Theme.faint)

                        if !window.onScreen {
                            Text("不可见")
                                .font(Theme.text(10, weight: .medium))
                                .foregroundStyle(Theme.faint)
                                .padding(.horizontal, 5)
                                .padding(.vertical, 2)
                                .background(
                                    Theme.raise,
                                    in: RoundedRectangle(cornerRadius: 4, style: .continuous)
                                )
                        }
                    }
                }

                Spacer(minLength: 4)

                if model.computerSelectedWindowID == window.id {
                    Image(systemName: "checkmark")
                        .font(.system(size: 12, weight: .semibold))
                        .foregroundStyle(Theme.accent)
                }
            }
            .padding(.horizontal, 14)
            .padding(.vertical, 11)
            .frame(minHeight: 56)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier("computer.window.\(window.id)")
        .accessibilityLabel(window.displayName)
        .accessibilityValue(
            window.onScreen
                ? window.sizeText
                : "\(window.sizeText)，不可见"
        )
    }

    private var permissionWarning: String? {
        guard let permissions = model.computerState?.permissions,
              !permissions.isComplete else {
            return nil
        }
        var missing: [String] = []
        if !permissions.screenCapture { missing.append("屏幕录制") }
        if !permissions.accessibility { missing.append("辅助功能") }
        if !permissions.postEvent { missing.append("事件投递") }
        guard !missing.isEmpty else { return nil }
        return "在 Mac 上授予\(missing.joined(separator: "、"))权限"
    }
}

// MARK: - Two-finger pan

/// SwiftUI's `DragGesture` only tracks one finger. This bridge adds a
/// two-finger pan for scrolling while the canvas is zoomed.
private struct TwoFingerPanGesture: UIGestureRecognizerRepresentable {
    let onBegan: (CGPoint) -> Void
    let onChanged: (CGPoint, CGSize) -> Void
    let onEnded: (CGPoint, CGSize) -> Void

    @MainActor
    final class Coordinator: NSObject, UIGestureRecognizerDelegate {
        func gestureRecognizer(
            _ gestureRecognizer: UIGestureRecognizer,
            shouldRecognizeSimultaneouslyWith otherGestureRecognizer: UIGestureRecognizer
        ) -> Bool {
            true
        }
    }

    func makeCoordinator(
        converter: UIGestureRecognizerRepresentableCoordinateSpaceConverter
    ) -> Coordinator {
        Coordinator()
    }

    func makeUIGestureRecognizer(context: Context) -> UIPanGestureRecognizer {
        let recognizer = UIPanGestureRecognizer()
        recognizer.minimumNumberOfTouches = 2
        recognizer.maximumNumberOfTouches = 2
        recognizer.cancelsTouchesInView = false
        recognizer.delegate = context.coordinator
        return recognizer
    }

    func handleUIGestureRecognizerAction(
        _ recognizer: UIPanGestureRecognizer,
        context: Context
    ) {
        let point = recognizer.location(in: recognizer.view)
        let offset = recognizer.translation(in: recognizer.view)
        let translation = CGSize(width: offset.x, height: offset.y)
        switch recognizer.state {
        case .began:
            onBegan(point)
        case .changed:
            onChanged(point, translation)
        case .ended, .cancelled, .failed:
            onEnded(point, translation)
        default:
            break
        }
    }
}
