import AVKit
import AVFoundation
import SwiftUI
import UIKit

enum ScreenCastVirtualPreset: String, CaseIterable, Identifiable, Equatable {
    case tall5x3
    case tall6x3
    case tall4x3

    var id: String { rawValue }

    var title: String {
        switch self {
        case .tall5x3: return "5:3 长屏"
        case .tall6x3: return "6:3 超长"
        case .tall4x3: return "4:3 竖屏"
        }
    }

    var shortTitle: String {
        switch self {
        case .tall5x3: return "5:3"
        case .tall6x3: return "6:3"
        case .tall4x3: return "4:3"
        }
    }

    var resolutionLabel: String {
        switch self {
        case .tall5x3: return "900×1500"
        case .tall6x3: return "840×1680"
        case .tall4x3: return "960×1280"
        }
    }

    /// Logical portrait width / height ratio (height > width).
    var portraitAspect: CGFloat {
        switch self {
        case .tall5x3: return 3.0 / 5.0
        case .tall6x3: return 3.0 / 6.0
        case .tall4x3: return 3.0 / 4.0
        }
    }

    var trackpadYGain: CGFloat {
        switch self {
        case .tall5x3: return 2.3
        case .tall6x3: return 3.0
        case .tall4x3: return 1.65
        }
    }

    func spec(for containerSize: CGSize, isPad: Bool) -> ScreenCastVirtualDisplay {
        if containerSize.width > containerSize.height, containerSize.height > 0 {
            let ratio = containerSize.width / containerSize.height
            let logicalH = isPad ? 960 : 720
            let rawW = Int((CGFloat(logicalH) * ratio).rounded())
            let logicalW = min(1920, max(640, (rawW / 8) * 8))
            return ScreenCastVirtualDisplay(width: logicalW, height: logicalH, scale: 2)
        }
        if isPad, containerSize.width > 0, containerSize.height > 0 {
            let ratio = containerSize.height / containerSize.width
            let logicalW = 1024
            let rawH = Int((CGFloat(logicalW) * ratio).rounded())
            let logicalH = min(1600, max(768, (rawH / 8) * 8))
            return ScreenCastVirtualDisplay(width: logicalW, height: logicalH, scale: 2)
        }
        switch self {
        case .tall5x3:
            return ScreenCastVirtualDisplay(width: 900, height: 1500, scale: 2)
        case .tall6x3:
            return ScreenCastVirtualDisplay(width: 840, height: 1680, scale: 2)
        case .tall4x3:
            return ScreenCastVirtualDisplay(width: 960, height: 1280, scale: 2)
        }
    }
}

enum ScreenCastSourceMode: Equatable {
    case desktop
    case virtual
    case window(ScreenCastWindow)

    var windowID: UInt32 {
        if case .window(let w) = self { return w.id }
        return 0
    }

    var isVirtual: Bool {
        if case .virtual = self { return true }
        return false
    }

    func label(preset: ScreenCastVirtualPreset) -> String {
        switch self {
        case .desktop: return "桌面"
        case .virtual: return "虚拟桌面 · \(preset.title)"
        case .window(let w): return w.label
        }
    }
}

struct ScreenCastView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.scenePhase) private var scenePhase
    @Environment(\.displayScale) private var displayScale
    @AppStorage("jijm.screencast.virtualPreset") private var storedVirtualPreset = ScreenCastVirtualPreset.tall5x3.rawValue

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
    @State private var sourceMode: ScreenCastSourceMode = .desktop
    @State private var virtualSpec: ScreenCastVirtualDisplay?
    @State private var showSources = false
    @State private var camera = ScreenCastCamera()
    @State private var pointer = CGPoint(x: 0.5, y: 0.5)
    @State private var pictureInPicture = ScreenCastPictureInPicture()
    @State private var pictureInPictureActive = false
    @State private var pictureInPictureError: String?
    @FocusState private var hardwareFocused: Bool

    private var virtualPreset: ScreenCastVirtualPreset {
        ScreenCastVirtualPreset(rawValue: storedVirtualPreset) ?? .tall5x3
    }

    private var isPad: Bool {
        UIDevice.current.userInterfaceIdiom == .pad
    }

    private var supportsVirtualDisplay: Bool {
        model.screenCastVirtualDisplayHosts.contains(hostID)
    }

    private var windowID: UInt32 { sourceMode.windowID }
    private var canControl: Bool {
        controlCapability ?? (windowID == 0 && model.screenCastControlHosts.contains(hostID))
    }
    private var inputEnabled: Bool { canControl && !locked && receivedFrame && error == nil }
    private var keyboardEnabled: Bool { inputEnabled && (typingCapability ?? canControl) }
    private var hostName: String {
        model.hostEntries.first { $0.id == hostID }?.name ?? "Mac"
    }

    @ViewBuilder
    var body: some View {
        if let unavailable = model.screenCastUnavailableMessage(hostID: hostID) {
            unavailableView(unavailable)
        } else {
            castingBody
        }
    }

    private var castingBody: some View {
        GeometryReader { proxy in
            let size = proxy.size
            let splitPortraitVirtual = sourceMode.isVirtual && !isPad && size.height > size.width
            let desiredSpec = sourceMode.isVirtual ? virtualPreset.spec(for: size, isPad: isPad) : nil
            let stageSize = splitStageSize(in: size, splitPortraitVirtual: splitPortraitVirtual)
            let picture = camera.image(aspect: sourceAspect, in: stageSize)
            let viewport = receivedFrame && error == nil && controlCapability != nil
                ? camera.viewport(aspect: sourceAspect, in: stageSize, displayScale: displayScale) : nil

            Group {
                if splitPortraitVirtual {
                    portraitVirtualBody(
                        totalSize: size,
                        stageSize: stageSize,
                        picture: picture
                    )
                } else {
                    immersiveBody(size: size, picture: picture)
                }
            }
            .frame(width: size.width, height: size.height)
            .onAppear {
                syncVirtualSpecIfNeeded(desiredSpec)
            }
            .onChange(of: desiredSpec) { _, next in
                syncVirtualSpecIfNeeded(next)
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
        .task(id: overviewRenderer != nil && detailRenderer != nil &&
              (!sourceMode.isVirtual || virtualSpec != nil) &&
              (scenePhase == .active || pictureInPictureActive) ? surfaceID : nil) {
            guard let overviewRenderer, let detailRenderer,
                  !sourceMode.isVirtual || virtualSpec != nil,
                  scenePhase == .active || pictureInPictureActive else { return }
            await play(overviewRenderer, detail: detailRenderer)
        }
        .onDisappear {
            pictureInPicture.stop()
            pictureInPictureActive = false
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
            ScreenCastSources(
                hostID: hostID,
                selectedMode: receivedFrame || sourceMode.isVirtual ? sourceMode : nil,
                supportsVirtualDisplay: supportsVirtualDisplay,
                virtualPreset: virtualPreset,
                choose: selectSourceMode
            )
            .presentationDetents([.medium, .large])
            .presentationDragIndicator(.visible)
            .presentationBackground(.clear)
        }
    }

    private func splitStageSize(in total: CGSize, splitPortraitVirtual: Bool) -> CGSize {
        guard splitPortraitVirtual else { return total }
        let horizontalInset: CGFloat = 12
        let stageW = max(1, total.width - horizontalInset)
        let idealH = stageW / virtualPreset.portraitAspect
        // Keep the display tall while always reserving room for the Liquid Glass
        // control strip + a compact thumb trackpad (or keyboard).
        let reservedBottom: CGFloat = keyboardVisible ? 56 : (virtualPreset == .tall6x3 ? 122 : 146)
        let stageH = max(180, min(idealH, total.height - reservedBottom))
        return CGSize(width: stageW, height: stageH)
    }

    private func immersiveBody(size: CGSize, picture: CGRect) -> some View {
        ZStack {
            stage(picture: picture, detachedControl: false)
            stageStatusOverlay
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
    }

    private func portraitVirtualBody(totalSize: CGSize, stageSize: CGSize, picture: CGRect) -> some View {
        VStack(spacing: 8) {
            ZStack {
                stage(picture: picture, detachedControl: true)
                stageStatusOverlay
            }
            .frame(width: stageSize.width, height: stageSize.height)
            .background(Color.black)
            .clipShape(RoundedRectangle(cornerRadius: 16, style: .continuous))
            .padding(.top, 2)

            virtualGlassToolbar(stageSize: stageSize)

            if !keyboardVisible {
                detachedGlassTrackpad(picture: picture, stageSize: stageSize)
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
                    .padding(.horizontal, 10)
                    .padding(.bottom, 6)
            }
        }
        .frame(width: totalSize.width, height: totalSize.height, alignment: .top)
    }

    @ViewBuilder
    private var stageStatusOverlay: some View {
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
    }

    private func virtualGlassToolbar(stageSize: CGSize) -> some View {
        HStack(spacing: 8) {
            Menu {
                Section("虚拟屏比例") {
                    ForEach(ScreenCastVirtualPreset.allCases) { preset in
                        Button {
                            selectVirtualPreset(preset)
                        } label: {
                            if preset == virtualPreset {
                                Label("\(preset.title) (\(preset.resolutionLabel))", systemImage: "checkmark")
                            } else {
                                Text("\(preset.title) (\(preset.resolutionLabel))")
                            }
                        }
                    }
                }
                Divider()
                Button {
                    showSources = true
                } label: {
                    Label("切换投屏来源…", systemImage: "macwindow")
                }
                Button {
                    selectSourceMode(.desktop)
                } label: {
                    Label("切回 Mac 主屏", systemImage: "display")
                }
            } label: {
                HStack(spacing: 5) {
                    Image(systemName: "rectangle.portrait.on.rectangle.portrait")
                        .font(.system(size: 12, weight: .semibold))
                    Text(virtualPreset.shortTitle)
                        .font(.system(size: 12.5, weight: .semibold).monospacedDigit())
                    Image(systemName: "chevron.up.chevron.down")
                        .font(.system(size: 9, weight: .semibold))
                        .opacity(0.7)
                }
                .foregroundStyle(.white)
                .padding(.horizontal, 12)
                .frame(height: 36)
                .jijmFloatingSurface(in: Capsule(), interactive: true)
            }
            .buttonStyle(.plain)
            .accessibilityLabel("虚拟屏比例与来源")

            ScrollView(.horizontal, showsIndicators: false) {
                HStack(spacing: 6) {
                    glassToolButton(symbol: "keyboard", active: keyboardVisible, label: "键盘") {
                        keyboardVisible.toggle()
                    }
                    .disabled(!keyboardEnabled)

                    glassToolButton(
                        symbol: locked ? "lock" : "lock.open",
                        active: !locked,
                        label: locked ? "开始操控" : "只看"
                    ) {
                        if !locked { send(ScreenCastInput(action: "release")) }
                        locked.toggle()
                    }
                    .disabled(!canControl)

                    glassKeyChip("⌘C", label: "复制") {
                        send(ScreenCastInput(action: "key", key: "c", modifiers: 8))
                    }
                    .disabled(!keyboardEnabled)

                    glassKeyChip("⌘V", label: "粘贴") {
                        send(ScreenCastInput(action: "key", key: "v", modifiers: 8))
                    }
                    .disabled(!keyboardEnabled)

                    glassKeyChip("Esc", label: "Esc") {
                        send(ScreenCastInput(action: "key", key: "esc"))
                    }
                    .disabled(!keyboardEnabled)

                    if camera.zoom > 1 {
                        glassKeyChip("1×", label: "恢复缩放") {
                            camera.reset()
                        }
                    }

                    if pictureInPicture.isSupported {
                        glassToolButton(
                            symbol: "pip",
                            active: pictureInPictureActive,
                            label: pictureInPictureActive ? "关闭画中画" : "画中画"
                        ) {
                            pictureInPicture.toggle()
                        }
                    }
                }
                .padding(.vertical, 1)
            }

            if let onClose {
                Button(action: onClose) {
                    Image(systemName: "xmark")
                        .font(.system(size: 13, weight: .semibold))
                        .foregroundStyle(.white)
                        .frame(width: 36, height: 36)
                        .jijmFloatingSurface(in: Circle(), interactive: true)
                }
                .buttonStyle(.plain)
                .accessibilityLabel("结束投屏")
            }
        }
        .padding(.horizontal, 10)
        .jijmGlassGroup()
        .environment(\.colorScheme, .dark)
    }

    private func glassToolButton(
        symbol: String,
        active: Bool = false,
        label: String,
        action: @escaping () -> Void
    ) -> some View {
        Button(action: action) {
            Image(systemName: symbol)
                .font(.system(size: 13.5, weight: .semibold))
                .foregroundStyle(active ? Theme.accent : .white)
                .frame(width: 36, height: 36)
                .jijmFloatingSurface(in: Circle(), interactive: true)
        }
        .buttonStyle(.plain)
        .accessibilityLabel(label)
    }

    private func glassKeyChip(_ text: String, label: String, action: @escaping () -> Void) -> some View {
        Button(action: action) {
            Text(text)
                .font(.system(size: 11.5, weight: .semibold).monospacedDigit())
                .foregroundStyle(.white.opacity(0.92))
                .padding(.horizontal, 10)
                .frame(height: 36)
                .jijmFloatingSurface(in: Capsule(), interactive: true)
        }
        .buttonStyle(.plain)
        .accessibilityLabel(label)
    }

    private func detachedGlassTrackpad(picture: CGRect, stageSize: CGSize) -> some View {
        ZStack {
            Text(inputEnabled ? "触控板" : (locked ? "只看模式" : "等待画面"))
                .font(.system(size: 12, weight: .semibold))
                .foregroundStyle(.white.opacity(0.32))
                .allowsHitTesting(false)

            if receivedFrame && error == nil {
                ScreenCastTrackpad(
                    picture: picture,
                    pointer: pointer,
                    controlling: inputEnabled,
                    forwardsDoubleClick: controlCapability != nil,
                    detached: true,
                    sensitivityX: 1.4,
                    sensitivityY: virtualPreset.trackpadYGain,
                    send: send,
                    moved: { pointer = $0 },
                    zoomed: { scale, start, end, _ in
                        camera.pinch(scale: scale, from: start, to: end, aspect: sourceAspect, in: stageSize)
                    },
                    panned: { delta, _ in
                        camera.pan(delta, aspect: sourceAspect, in: stageSize)
                    }
                )
            }
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .contentShape(RoundedRectangle(cornerRadius: 24, style: .continuous))
        .jijmFloatingSurface(in: RoundedRectangle(cornerRadius: 24, style: .continuous), interactive: true)
        .environment(\.colorScheme, .dark)
        .accessibilityIdentifier("screenCast.virtualTrackpad")
    }

    private func unavailableView(_ message: String) -> some View {
        VStack(spacing: 22) {
            Spacer()
            Image(systemName: "display.and.arrow.down")
                .font(.system(size: 42, weight: .light))
                .foregroundStyle(Theme.text)
                .frame(width: 88, height: 88)
                .jijmFloatingSurface(in: Circle())
            VStack(spacing: 8) {
                Text("投屏需要可用连接")
                    .font(Theme.text(24, weight: .bold))
                    .foregroundStyle(Theme.text)
                Text(message)
                    .font(Theme.text(14))
                    .foregroundStyle(Theme.muted)
                    .multilineTextAlignment(.center)
                    .fixedSize(horizontal: false, vertical: true)
            }
            .frame(maxWidth: 340)
            if let onClose {
                Button("返回", action: onClose)
                    .font(Theme.text(14, weight: .semibold))
                    .foregroundStyle(Theme.text)
                    .padding(.horizontal, 24)
                    .frame(height: 44)
                    .jijmFloatingSurface(in: Capsule(), interactive: true)
                    .buttonStyle(.plain)
            }
            Spacer()
        }
        .padding(28)
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .background(Theme.background.ignoresSafeArea())
        .accessibilityIdentifier("screenCast.unavailable")
    }

    private var anchorLabel: String { "正在连接 \(hostName)" }

    private func stage(picture: CGRect, detachedControl: Bool) -> some View {
        let id = surfaceID
        let detail = detailRegion?.inImage(picture) ?? .zero
        return ZStack {
            ScreenCastSurface(onRenderer: {
                if id == surfaceID {
                    overviewRenderer = $0
                    configurePictureInPicture(layer: $0.pictureInPictureLayer())
                }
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
                    picture: picture, pointer: pointer, controlling: detachedControl ? false : inputEnabled,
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
                    Text(sourceMode.label(preset: virtualPreset))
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
                controlAction("桌面", "display", selected: receivedFrame && sourceMode == .desktop) {
                    selectSourceMode(.desktop)
                }
                if supportsVirtualDisplay {
                    controlAction("虚拟桌面", "rectangle.portrait.on.rectangle.portrait", selected: sourceMode.isVirtual) {
                        selectSourceMode(.virtual)
                    }
                }
                controlAction("选择窗口", "macwindow", selected: windowID != 0) {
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
                            camera.pinch(scale: 2, from: center, to: center, aspect: sourceAspect, in: size)
                        }
                        showControls = false
                    }
                }
                HStack(spacing: 4) {
                    controlAction(
                        pictureInPictureActive ? "关闭画中画" : "画中画",
                        "pip",
                        selected: pictureInPictureActive
                    ) {
                        pictureInPicture.toggle()
                    }
                    .disabled(!pictureInPicture.isSupported)
                    .accessibilityIdentifier("screenCast.pictureInPicture")
                }
                if let pictureInPictureError {
                    Text(pictureInPictureError)
                        .font(.caption)
                        .foregroundStyle(Theme.muted)
                        .fixedSize(horizontal: false, vertical: true)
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

    private func selectSourceMode(_ mode: ScreenCastSourceMode) {
        showSources = false
        showControls = false
        guard mode != sourceMode else { return }
        sourceMode = mode
        if !mode.isVirtual {
            virtualSpec = nil
        }
        keyboardVisible = false
        camera.reset()
        pointer = CGPoint(x: 0.5, y: 0.5)
        resetSurface()
    }

    private func selectVirtualPreset(_ preset: ScreenCastVirtualPreset) {
        guard preset != virtualPreset else { return }
        storedVirtualPreset = preset.rawValue
        camera.reset()
        pointer = CGPoint(x: 0.5, y: 0.5)
        if sourceMode.isVirtual {
            virtualSpec = nil
            resetSurface()
        }
    }

    private func syncVirtualSpecIfNeeded(_ next: ScreenCastVirtualDisplay?) {
        guard sourceMode.isVirtual else {
            virtualSpec = nil
            return
        }
        guard let next, next != virtualSpec else { return }
        let hadSpec = virtualSpec != nil
        virtualSpec = next
        if hadSpec {
            camera.reset()
            resetSurface()
        }
    }

    private func resetSurface() {
        pictureInPicture.stop()
        pictureInPictureActive = false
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

    private func configurePictureInPicture(layer: AVSampleBufferDisplayLayer?) {
        pictureInPicture.onStateChanged = { active, error in
            pictureInPictureActive = active
            pictureInPictureError = error
        }
        pictureInPicture.attach(layer: layer)
    }

    private func play(_ overview: ComputerVideoRenderer, detail: ComputerVideoRenderer) async {
        guard let client = model.screenCastClient(hostID: hostID) else {
            error = "Mac 已断开"
            return
        }
        let current = surfaceID
        do {
            let activeVirtual = sourceMode.isVirtual ? virtualSpec : nil
            try await client.watchScreen(windowID: windowID, virtualDisplay: activeVirtual) { frame in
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
    @Environment(\.dismiss) private var dismiss
    let hostID: String
    let selectedMode: ScreenCastSourceMode?
    let supportsVirtualDisplay: Bool
    let virtualPreset: ScreenCastVirtualPreset
    let choose: (ScreenCastSourceMode) -> Void
    @State private var windows: [ScreenCastWindow] = []
    @State private var loading = true
    @State private var error: String?
    @State private var refreshID = UUID()

    private let columns = [
        GridItem(.flexible(minimum: 132), spacing: 10),
        GridItem(.flexible(minimum: 132), spacing: 10),
    ]

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 18) {
                header
                sectionTitle("屏幕", count: supportsVirtualDisplay ? 2 : 1)
                if supportsVirtualDisplay {
                    LazyVGrid(columns: columns, spacing: 12) {
                        desktopCard
                        virtualDisplayCard
                    }
                } else {
                    desktopCard
                }
                sectionTitle("窗口", count: windows.count)
                windowContent
            }
            .padding(.horizontal, 16)
            .padding(.top, 8)
            .padding(.bottom, 28)
        }
        .scrollIndicators(.hidden)
        .background(Theme.background.ignoresSafeArea())
        .task(id: refreshID) {
            loading = true
            error = nil
            do {
                guard let client = model.screenCastClient(hostID: hostID) else {
                    throw JijmClientError.notConnected
                }
                let listed = try await client.screenCastWindows()
                guard !Task.isCancelled else { return }
                windows = listed.filter { window in
                    guard let preview = window.preview, !preview.isEmpty else {
                        return false
                    }
                    return UIImage(data: preview) != nil
                }
            } catch is CancellationError {
                return
            } catch {
                guard !Task.isCancelled else { return }
                windows = []
                self.error = (error as? JijmClientError)?.message ?? "无法获取可投屏的窗口"
            }
            loading = false
        }
        .accessibilityIdentifier("screenCast.sources")
    }

    private var header: some View {
        HStack(alignment: .center, spacing: 12) {
            VStack(alignment: .leading, spacing: 3) {
                Text("投屏来源")
                    .font(Theme.text(24, weight: .bold))
                    .tracking(-0.4)
                    .foregroundStyle(Theme.text)
                Text("选择即开始投屏")
                    .font(Theme.text(12.5))
                    .foregroundStyle(Theme.muted)
            }
            Spacer()
            Button {
                refreshID = UUID()
            } label: {
                Image(systemName: "arrow.clockwise")
                    .font(.system(size: 15, weight: .semibold))
                    .foregroundStyle(Theme.text)
                    .frame(width: 40, height: 40)
                    .jijmFloatingSurface(in: Circle(), interactive: true)
            }
            .buttonStyle(.plain)
            .disabled(loading)
            .opacity(loading ? 0.55 : 1)
            .accessibilityLabel("刷新投屏来源")
            .accessibilityIdentifier("screenCast.sources.refresh")
            Button {
                dismiss()
            } label: {
                Image(systemName: "xmark")
                    .font(.system(size: 14, weight: .semibold))
                    .foregroundStyle(Theme.text)
                    .frame(width: 40, height: 40)
                    .jijmFloatingSurface(in: Circle(), interactive: true)
            }
            .buttonStyle(.plain)
            .accessibilityLabel("关闭")
            .accessibilityIdentifier("screenCast.sources.close")
        }
    }

    private func sectionTitle(_ title: String, count: Int) -> some View {
        HStack(spacing: 7) {
            Text(title)
                .font(Theme.text(14, weight: .semibold))
                .foregroundStyle(Theme.text)
            Text("\(count)")
                .font(Theme.text(10.5, weight: .semibold).monospacedDigit())
                .foregroundStyle(Theme.faint)
                .padding(.horizontal, 6)
                .padding(.vertical, 2)
                .background(Theme.raise, in: Capsule())
            Spacer()
        }
        .padding(.horizontal, 2)
    }

    private var desktopCard: some View {
        sourceCard(
            title: "桌面",
            detail: "当前 Mac 主屏",
            symbol: "display",
            isSelected: selectedMode == .desktop,
            preview: nil
        ) {
            choose(.desktop)
        }
        .accessibilityIdentifier("screenCast.source.desktop")
    }

    private var virtualDisplayCard: some View {
        sourceCard(
            title: "虚拟桌面",
            detail: "独立副屏 · \(virtualPreset.title)",
            symbol: "rectangle.portrait.on.rectangle.portrait",
            isSelected: selectedMode?.isVirtual == true,
            preview: nil
        ) {
            choose(.virtual)
        }
        .accessibilityIdentifier("screenCast.source.virtual")
    }

    @ViewBuilder
    private var windowContent: some View {
        if loading && windows.isEmpty {
            HStack(spacing: 10) {
                ProgressView()
                Text("正在查找可投屏的窗口…")
                    .font(Theme.text(13))
                    .foregroundStyle(Theme.muted)
                Spacer()
            }
            .frame(minHeight: 74)
            .padding(.horizontal, 14)
            .jijmFloatingSurface(in: RoundedRectangle(cornerRadius: 20))
            .accessibilityIdentifier("screenCast.sources.loading")
        } else if let error {
            statusCard(
                title: "窗口列表暂时不可用",
                detail: error,
                symbol: "rectangle.slash",
                tint: Theme.warn
            )
            .accessibilityIdentifier("screenCast.sources.error")
        } else if windows.isEmpty {
            statusCard(
                title: "没有可投屏的窗口",
                detail: "先打开一个应用窗口，再点右上角刷新。",
                symbol: "macwindow",
                tint: Theme.faint
            )
            .accessibilityIdentifier("screenCast.sources.empty")
        } else {
            LazyVGrid(columns: columns, spacing: 12) {
                ForEach(windows) { window in
                    sourceCard(
                        title: window.title,
                        detail: window.owner,
                        symbol: "macwindow",
                        isSelected: selectedMode?.windowID == window.id,
                        preview: window.preview
                    ) {
                        choose(.window(window))
                    }
                    .accessibilityIdentifier("screenCast.source.window.\(window.id)")
                }
            }
        }
    }

    private func sourceCard(
        title: String,
        detail: String,
        symbol: String,
        isSelected: Bool,
        preview: Data?,
        action: @escaping () -> Void
    ) -> some View {
        Button(action: action) {
            VStack(alignment: .leading, spacing: 0) {
                ZStack {
                    LinearGradient(
                        colors: [Color(hex: 0x303036), Color(hex: 0x17171A)],
                        startPoint: .topLeading,
                        endPoint: .bottomTrailing
                    )
                    if let preview,
                       let image = UIImage(data: preview) {
                        Image(uiImage: image)
                            .resizable()
                            .scaledToFit()
                    } else if symbol == "display" {
                        desktopIllustration
                    } else if symbol == "rectangle.portrait.on.rectangle.portrait" {
                        virtualDisplayIllustration
                    } else {
                        Image(systemName: symbol)
                            .font(.system(size: 30, weight: .light))
                            .foregroundStyle(Theme.mirrorDim)
                    }
                }
                .aspectRatio(16 / 10, contentMode: .fit)
                .overlay(alignment: .topTrailing) {
                    if isSelected {
                        Image(systemName: "checkmark")
                            .font(.system(size: 11, weight: .bold))
                            .foregroundStyle(.white)
                            .frame(width: 24, height: 24)
                            .background(Theme.accent, in: Circle())
                            .overlay { Circle().stroke(.white.opacity(0.8), lineWidth: 1) }
                            .padding(8)
                    }
                }
                .clipShape(UnevenRoundedRectangle(
                    topLeadingRadius: 20,
                    topTrailingRadius: 20
                ))

                VStack(alignment: .leading, spacing: 3) {
                    Text(title)
                        .font(Theme.text(13.5, weight: .semibold))
                        .foregroundStyle(Theme.text)
                        .lineLimit(1)
                    Text(detail)
                        .font(Theme.text(11.5))
                        .foregroundStyle(Theme.muted)
                        .lineLimit(1)
                }
                .frame(maxWidth: .infinity, alignment: .leading)
                .padding(.horizontal, 12)
                .padding(.vertical, 10)
            }
            .background(Theme.surface)
            .clipShape(RoundedRectangle(cornerRadius: 20, style: .continuous))
            .overlay {
                RoundedRectangle(cornerRadius: 20, style: .continuous)
                    .stroke(isSelected ? Theme.text.opacity(0.7) : Theme.line,
                            lineWidth: isSelected ? 2 : 0.5)
                    .allowsHitTesting(false)
            }
            .contentShape(RoundedRectangle(cornerRadius: 20, style: .continuous))
        }
        .buttonStyle(.plain)
        .accessibilityLabel("\(title)，\(detail)\(isSelected ? "，已选择" : "")")
        .accessibilityAddTraits(isSelected ? .isSelected : [])
    }

    private var virtualDisplayIllustration: some View {
        HStack(spacing: 8) {
            RoundedRectangle(cornerRadius: 5)
                .fill(.white.opacity(0.08))
                .frame(width: 58, height: 42)
                .overlay {
                    RoundedRectangle(cornerRadius: 5)
                        .strokeBorder(.white.opacity(0.16), lineWidth: 0.75)
                }
            VStack(spacing: 4) {
                RoundedRectangle(cornerRadius: 6)
                    .fill(LinearGradient(
                        colors: [Theme.accent.opacity(0.45), Theme.accent.opacity(0.14)],
                        startPoint: .topLeading,
                        endPoint: .bottomTrailing
                    ))
                    .frame(width: 34, height: 54)
                    .overlay {
                        RoundedRectangle(cornerRadius: 6)
                            .strokeBorder(.white.opacity(0.42), lineWidth: 1)
                    }
                Capsule()
                    .fill(.white.opacity(0.24))
                    .frame(width: 24, height: 3)
            }
        }
        .accessibilityHidden(true)
    }

    private var desktopIllustration: some View {
        VStack(spacing: 7) {
            ZStack(alignment: .topLeading) {
                RoundedRectangle(cornerRadius: 6)
                    .fill(.white.opacity(0.08))
                HStack(spacing: 3) {
                    Circle().fill(.white.opacity(0.3)).frame(width: 4, height: 4)
                    Circle().fill(.white.opacity(0.2)).frame(width: 4, height: 4)
                    Circle().fill(.white.opacity(0.15)).frame(width: 4, height: 4)
                }
                .padding(7)
                RoundedRectangle(cornerRadius: 3)
                    .fill(LinearGradient(
                        colors: [.white.opacity(0.20), .white.opacity(0.04)],
                        startPoint: .topLeading, endPoint: .bottomTrailing
                    ))
                    .padding(.top, 18)
                    .padding(.horizontal, 7)
                    .padding(.bottom, 7)
            }
            .frame(width: 118, height: 70)
            Capsule()
                .fill(.white.opacity(0.18))
                .frame(width: 66, height: 4)
        }
        .accessibilityHidden(true)
    }

    private func statusCard(title: String, detail: String, symbol: String, tint: Color) -> some View {
        HStack(alignment: .top, spacing: 12) {
            Image(systemName: symbol)
                .font(.system(size: 18, weight: .medium))
                .foregroundStyle(tint)
                .frame(width: 28, height: 28)
            VStack(alignment: .leading, spacing: 4) {
                Text(title)
                    .font(Theme.text(13.5, weight: .semibold))
                    .foregroundStyle(Theme.text)
                Text(detail)
                    .font(Theme.text(12))
                    .foregroundStyle(Theme.muted)
                    .fixedSize(horizontal: false, vertical: true)
            }
            Spacer(minLength: 0)
        }
        .padding(14)
        .frame(maxWidth: .infinity, alignment: .leading)
        .jijmFloatingSurface(in: RoundedRectangle(cornerRadius: 20))
    }
}
