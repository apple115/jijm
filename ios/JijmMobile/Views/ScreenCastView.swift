import SwiftUI
import UIKit

struct ScreenCastView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.scenePhase) private var scenePhase
    @Environment(\.displayScale) private var displayScale

    let hostID: String
    var onClose: (() -> Void)? = nil

    @State private var overviewRenderer: ComputerVideoRenderer?
    @State private var detailRenderer: ComputerVideoRenderer?
    @State private var surfaceID = UUID()
    @State private var receivedFrame = false
    @State private var detailVisible = false
    @State private var detailRegion: ScreenCastRegion?
    @State private var sourceAspect: CGFloat = 1.6
    @State private var controlCapability: Bool?
    @State private var typingCapability: Bool?
    @State private var error: String?
    @State private var locked = false
    @State private var keyboardVisible = false
    @State private var showControls = false
    @State private var source: ScreenCastWindow?
    @State private var showSources = false
    @State private var camera = ScreenCastCamera()
    @State private var pointer = CGPoint(x: 0.5, y: 0.5)
    @FocusState private var hardwareFocused: Bool

    private var windowID: UInt32 { source?.id ?? 0 }
    private var canControl: Bool {
        controlCapability ?? (windowID == 0 && model.screenCastControlHosts.contains(hostID))
    }
    private var inputEnabled: Bool { canControl && !locked && receivedFrame && error == nil }
    private var keyboardEnabled: Bool { inputEnabled && (typingCapability ?? canControl) }
    private var hostName: String {
        model.hostEntries.first { $0.id == hostID }?.name ?? "Mac"
    }

    var body: some View {
        GeometryReader { proxy in
            let size = proxy.size
            let picture = camera.image(aspect: sourceAspect, in: size)
            let viewport = receivedFrame && error == nil && controlCapability != nil
                ? camera.viewport(aspect: sourceAspect, in: size, displayScale: displayScale) : nil
            ZStack {
                stage(picture: picture)
                if let error {
                    VStack(spacing: 10) {
                        Image(systemName: "wifi.slash")
                            .font(.title3)
                        Text(error)
                            .multilineTextAlignment(.center)
                        Button("重新连接") {
                            locked = true
                            resetSurface()
                        }
                        .buttonStyle(.borderedProminent)
                    }
                    .foregroundStyle(.white)
                    .padding(20)
                } else if !receivedFrame {
                    ProgressView(anchorLabel)
                        .tint(.white)
                        .foregroundStyle(.white)
                }
                if showControls {
                    Color.black.opacity(0.12)
                        .onTapGesture { showControls = false }
                        .accessibilityHidden(true)
                }
            }
            .frame(width: size.width, height: size.height)
            .clipped()
            .overlay(alignment: .bottomTrailing) {
                if !keyboardVisible {
                    if showControls { controls(size: size).padding(12) }
                    else { controlButton.padding(12) }
                }
            }
            .task(id: viewport) {
                guard let viewport else { return }
                do {
                    try await Task.sleep(for: .milliseconds(260))
                    guard let client = model.screenCastClient(hostID: hostID) else { return }
                    await client.sendScreenInput(ScreenCastInput(action: "viewport", viewport: viewport))
                } catch {
                    return
                }
            }
        }
        .background((keyboardVisible ? Theme.background : Theme.mirrorBackground).ignoresSafeArea(.container))
        .accessibilityElement(children: .contain)
        .accessibilityIdentifier(receivedFrame ? "screenCast.playing" : "screenCast.connecting")
        .focusable(keyboardEnabled && !keyboardVisible)
        .focused($hardwareFocused)
        .onKeyPress(phases: [.down, .repeat], action: forwardHardwareKey)
        .safeAreaInset(edge: .bottom, spacing: 0) {
            if keyboardVisible && keyboardEnabled {
                ScreenCastKeyboard(send: send) {
                    keyboardVisible = false
                }
                .background(Theme.background)
            }
        }
        .task(id: overviewRenderer != nil && detailRenderer != nil && scenePhase == .active ? surfaceID : nil) {
            guard let overviewRenderer, let detailRenderer, scenePhase == .active else { return }
            await play(overviewRenderer, detail: detailRenderer)
        }
        .onChange(of: scenePhase) { _, phase in
            if phase == .active {
                resetSurface()
            } else {
                keyboardVisible = false
                showControls = false
                locked = true
            }
        }
        .onChange(of: keyboardEnabled) { _, enabled in
            hardwareFocused = enabled && !keyboardVisible
            if !enabled { keyboardVisible = false }
        }
        .onChange(of: keyboardVisible) { _, visible in
            hardwareFocused = keyboardEnabled && !visible
        }
        .sheet(isPresented: $showSources) {
            ScreenCastSources(hostID: hostID, selected: windowID, choose: selectSource)
                .presentationDetents([.medium, .large])
        }
    }

    private var anchorLabel: String { "正在连接 \(hostName)" }

    private func stage(picture: CGRect) -> some View {
        let id = surfaceID
        let detail = detailRegion?.inImage(picture) ?? .zero
        return ZStack {
            ScreenCastSurface(onRenderer: {
                if id == surfaceID { overviewRenderer = $0 }
            }, onDisplay: {
                if id == surfaceID { receivedFrame = true }
            })
            .frame(width: picture.width, height: picture.height)
            .position(x: picture.midX, y: picture.midY)
            .id("overview-\(id)")

            ScreenCastSurface(onRenderer: {
                if id == surfaceID { detailRenderer = $0 }
            }, onDisplay: {
                if id == surfaceID { detailVisible = true }
            })
            .frame(width: detail.width, height: detail.height)
            .position(x: detail.midX, y: detail.midY)
            .opacity(detailVisible && camera.zoom > 1 ? 1 : 0)
            .id("detail-\(id)")

            if receivedFrame && error == nil {
                ScreenCastTrackpad(
                    picture: picture, pointer: pointer, controlling: inputEnabled,
                    forwardsDoubleClick: controlCapability != nil, send: send,
                    moved: { pointer = $0 },
                    zoomed: { scale, start, end, size in
                        camera.pinch(scale: scale, from: start, to: end, aspect: sourceAspect, in: size)
                    },
                    panned: { delta, size in camera.pan(delta, aspect: sourceAspect, in: size) }
                )
                if inputEnabled {
                    Image(systemName: "cursorarrow")
                        .font(.system(size: 17, weight: .semibold))
                        .foregroundStyle(.white)
                        .shadow(color: .black, radius: 1, x: 1, y: 1)
                        .offset(x: 4, y: 5)
                        .position(x: picture.minX + pointer.x * picture.width,
                                  y: picture.minY + pointer.y * picture.height)
                        .allowsHitTesting(false)
                        .accessibilityHidden(true)
                }
            }
        }
    }

    private var controlButton: some View {
        Button {
            showControls = true
        } label: {
            Image(systemName: "ellipsis")
                .font(.system(size: 17, weight: .semibold))
                .frame(width: 46, height: 46)
                .foregroundStyle(Theme.text)
                .jijmFloatingSurface(in: Circle(), interactive: true)
                .contentShape(Circle())
                .environment(\.colorScheme, .dark)
        }
        .buttonStyle(.plain)
        .accessibilityLabel("投屏控制")
        .accessibilityIdentifier("screenCast.controls")
    }

    private func controls(size: CGSize) -> some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack {
                VStack(alignment: .leading, spacing: 2) {
                    Text(hostName).font(.headline)
                    Text(source?.label ?? "桌面")
                        .font(.footnote)
                        .foregroundStyle(.secondary)
                        .lineLimit(1)
                }
                Spacer()
                Button { showControls = false } label: {
                    Image(systemName: "xmark").frame(width: 44, height: 44)
                }
                .accessibilityLabel("收起投屏控制")
            }
            HStack(spacing: 4) {
                controlAction("桌面", "display", selected: source == nil) { selectSource(nil) }
                controlAction("选择窗口", "macwindow", selected: source != nil) {
                    showControls = false
                    showSources = true
                }
            }
            if receivedFrame && !canControl {
                Text("仅观看").font(.footnote).foregroundStyle(.secondary)
            }
            if receivedFrame && error == nil {
                HStack(spacing: 4) {
                    controlAction("键盘", "keyboard") {
                        showControls = false
                        keyboardVisible = true
                    }
                    .disabled(!keyboardEnabled)

                    controlAction(locked ? "开始操控" : "只看", locked ? "lock.open" : "lock") {
                        if !locked { send(ScreenCastInput(action: "release")) }
                        locked.toggle()
                        showControls = false
                    }
                    .disabled(!canControl)

                    controlAction(camera.zoom > 1 ? "恢复适配" : "放大", "arrow.up.left.and.arrow.down.right") {
                        if camera.zoom > 1 { camera.reset() }
                        else {
                            let center = CGPoint(x: size.width / 2, y: size.height / 2)
                            camera.pinch(scale: 1.5, from: center, to: center, aspect: sourceAspect, in: size)
                        }
                        showControls = false
                    }
                }
            }
            if let onClose {
                Button(role: .destructive) { onClose() } label: {
                    Label("结束投屏", systemImage: "xmark")
                        .frame(maxWidth: .infinity, minHeight: 44)
                }
                .foregroundStyle(Theme.danger)
            }
        }
        .padding(10)
        .font(.subheadline)
        .buttonStyle(.plain)
        .frame(maxWidth: min(342, max(0, size.width - 24)))
        .jijmFloatingSurface(in: RoundedRectangle(cornerRadius: 25))
    }

    private func controlAction(_ title: String, _ symbol: String, selected: Bool = false,
                               action: @escaping () -> Void) -> some View {
        Button(action: action) {
            Label(title, systemImage: symbol)
                .font(.footnote.weight(selected ? .semibold : .medium))
                .frame(maxWidth: .infinity, minHeight: 44)
                .background(.primary.opacity(selected ? 0.12 : 0.05), in: RoundedRectangle(cornerRadius: 14))
                .contentShape(Rectangle())
        }
    }

    private func send(_ input: ScreenCastInput) {
        guard inputEnabled, let client = model.screenCastClient(hostID: hostID) else { return }
        var input = input
        if controlCapability == nil, input.action == "key", let flags = input.modifiers, flags != 0 {
            guard flags == 8, let key = input.key, ["a", "c", "v", "z"].contains(key) else { return }
            input.key = "cmd+\(key)"
            input.modifiers = nil
        }
        let action = input
        let id = surfaceID
        Task { @MainActor in
            guard id == surfaceID else { return }
            await client.sendScreenInput(action)
        }
    }

    private func selectSource(_ window: ScreenCastWindow?) {
        showSources = false
        showControls = false
        guard window?.id != source?.id else { return }
        source = window
        keyboardVisible = false
        camera.reset()
        pointer = CGPoint(x: 0.5, y: 0.5)
        resetSurface()
    }

    private func resetSurface() {
        overviewRenderer = nil
        detailRenderer = nil
        receivedFrame = false
        detailVisible = false
        detailRegion = nil
        controlCapability = nil
        typingCapability = nil
        error = nil
        surfaceID = UUID()
    }

    private func play(_ overview: ComputerVideoRenderer, detail: ComputerVideoRenderer) async {
        guard let client = model.screenCastClient(hostID: hostID) else {
            error = "Mac 已断开"
            return
        }
        let current = surfaceID
        do {
            try await client.watchScreen(windowID: windowID) { frame in
                let header = frame.header
                let region = header.screenRegion
                let isDetail = region != nil && region != .full
                if header.keyframe {
                    Task { @MainActor in
                        guard current == surfaceID else { return }
                        if let aspect = header.screenAspect, aspect.isFinite, aspect > 0 {
                            sourceAspect = aspect
                        } else if header.height > 0 && header.width > 0 && !isDetail {
                            sourceAspect = CGFloat(header.width) / CGFloat(header.height)
                        }
                        controlCapability = header.screenCanControl
                        typingCapability = header.screenCanType
                        if isDetail { detailRegion = region }
                        else { detailVisible = false }
                    }
                }
                (isDetail ? detail : overview).enqueue(header, data: frame.data)
            }
            if !Task.isCancelled && current == surfaceID { error = "投屏已断开" }
        } catch {
            guard !Task.isCancelled, current == surfaceID else { return }
            self.error = (error as? JijmClientError)?.message ?? "投屏连接已断开"
        }
    }

    private func forwardHardwareKey(_ press: KeyPress) -> KeyPress.Result {
        guard keyboardEnabled, !keyboardVisible else { return .ignored }
        var modifiers: UInt8 = 0
        if press.modifiers.contains(.control) { modifiers |= 1 }
        if press.modifiers.contains(.shift) { modifiers |= 2 }
        if press.modifiers.contains(.option) { modifiers |= 4 }
        if press.modifiers.contains(.command) { modifiers |= 8 }
        let special: [KeyEquivalent: String] = [
            .escape: "esc", .tab: "tab", .delete: "backspace", .return: "enter",
            .upArrow: "up", .downArrow: "down", .leftArrow: "left", .rightArrow: "right"
        ]
        if let key = special[press.key] {
            send(ScreenCastInput(action: "key", key: key, modifiers: modifiers))
        } else if modifiers & 13 != 0 {
            let key = String(press.key.character).lowercased()
            guard key.utf8.count == 1 else { return .ignored }
            if controlCapability != nil {
                send(ScreenCastInput(action: "key", key: key, modifiers: modifiers))
            } else if modifiers == 8 && ["a", "c", "v", "z"].contains(key) {
                send(ScreenCastInput(action: "key", key: "cmd+\(key)"))
            } else {
                return .ignored
            }
        } else if !press.characters.isEmpty {
            send(ScreenCastInput(action: "text", text: press.characters))
        } else {
            return .ignored
        }
        return .handled
    }
}

private struct ScreenCastSources: View {
    @Environment(AppModel.self) private var model
    let hostID: String
    let selected: UInt32
    let choose: (ScreenCastWindow?) -> Void
    @State private var windows: [ScreenCastWindow] = []
    @State private var loading = true
    @State private var failed = false

    var body: some View {
        NavigationStack {
            List {
                source("桌面", icon: "display", id: 0) { choose(nil) }
                Section("窗口") {
                    ForEach(windows) { window in
                        source(window.label, icon: "macwindow", id: window.id) { choose(window) }
                    }
                    if loading { ProgressView() }
                    else if failed { Text("无法获取窗口列表").foregroundStyle(.secondary) }
                    else if windows.isEmpty { Text("Mac 上没有可投屏的窗口").foregroundStyle(.secondary) }
                }
            }
            .navigationTitle("投屏来源")
            .task {
                defer { loading = false }
                do {
                    guard let client = model.screenCastClient(hostID: hostID) else { throw CancellationError() }
                    windows = try await client.screenCastWindows()
                } catch {
                    if !Task.isCancelled { failed = true }
                }
            }
        }
    }

    private func source(_ name: String, icon: String, id: UInt32, action: @escaping () -> Void) -> some View {
        Button(action: action) {
            HStack {
                Label(name, systemImage: icon)
                Spacer()
                if selected == id { Image(systemName: "checkmark") }
            }
        }
    }
}
