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
    @State private var showRegionMap = false
    @State private var sourceAspect: CGFloat = 1.6
    @State private var controlCapability: Bool?
    @State private var typingCapability: Bool?
    @State private var error: String?
    @State private var locked = false
    @State private var keyboardVisible = false
    @State private var keyboardTop: CGFloat = 0
    @State private var showControls = false
    @State private var virtualSpec: ScreenCastVirtualDisplay?
    @State private var showApps = false
    @State private var selectedAppName: String?
    @State private var camera = ScreenCastCamera()
    @State private var pointer = CGPoint(x: 0.5, y: 0.5)
    @State private var pictureInPicture = ScreenCastPictureInPicture()
    @State private var pictureInPictureActive = false
    @State private var pictureInPictureError: String?
    @FocusState private var hardwareFocused: Bool

    private struct PlaybackID: Equatable {
        let surface: UUID
        let overview: ObjectIdentifier
        let detail: ObjectIdentifier
        let width: Int
        let height: Int
        let scale: Int
    }

    private var playbackID: PlaybackID? {
        guard let overviewRenderer, let detailRenderer, let virtualSpec,
              scenePhase == .active || pictureInPictureActive else { return nil }
        return PlaybackID(
            surface: surfaceID,
            overview: ObjectIdentifier(overviewRenderer),
            detail: ObjectIdentifier(detailRenderer),
            width: virtualSpec.width,
            height: virtualSpec.height,
            scale: virtualSpec.scale
        )
    }

    private var virtualPreset: ScreenCastVirtualPreset {
        ScreenCastVirtualPreset(rawValue: storedVirtualPreset) ?? .tall5x3
    }

    private var isPad: Bool {
        UIDevice.current.userInterfaceIdiom == .pad
    }

    private var supportsVirtualDisplay: Bool {
        model.screenCastVirtualDisplayHosts.contains(hostID)
    }

    private var canControl: Bool {
        controlCapability ?? model.screenCastControlHosts.contains(hostID)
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
        } else if !supportsVirtualDisplay {
            unavailableView("当前 Mac 暂不支持虚拟屏幕，请更新 Mac 端 jijm 后重试。")
        } else {
            castingBody
        }
    }

    private var castingBody: some View {
        GeometryReader { proxy in
            let size = proxy.size
            let splitPortraitVirtual = !isPad && size.height > size.width
            let desiredSpec = virtualPreset.spec(for: size, isPad: isPad)
            let stageSize = splitStageSize(in: size, splitPortraitVirtual: splitPortraitVirtual)
            let keyboardInset = keyboardVisible && keyboardTop > 0
                ? max(0, proxy.frame(in: .global).maxY - keyboardTop) : 0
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
            .overlay(alignment: .bottomTrailing) {
                if keyboardVisible && keyboardEnabled {
                    Button {
                        keyboardVisible = false
                    } label: {
                        Image(systemName: "keyboard.chevron.compact.down")
                            .font(.system(size: 15, weight: .semibold))
                            .foregroundStyle(.white)
                            .frame(width: 40, height: 40)
                            .jijmFloatingSurface(in: Circle(), interactive: true)
                    }
                    .buttonStyle(.plain)
                    .padding(.trailing, 14)
                    .padding(.bottom, keyboardInset + 12)
                    .accessibilityLabel("收起键盘")
                    .accessibilityIdentifier("screenCast.keyboard.hide")
                }
            }
            .onAppear {
                syncVirtualSpecIfNeeded(desiredSpec)
            }
            .onChange(of: desiredSpec) { _, next in
                syncVirtualSpecIfNeeded(next)
            }
            .onChange(of: camera.zoom) { _, zoom in
                if zoom <= 1 { showRegionMap = false }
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
        .ignoresSafeArea(.keyboard, edges: .bottom)
        .background((keyboardVisible ? Theme.background : Theme.mirrorBackground).ignoresSafeArea(.container))
        .accessibilityElement(children: .contain)
        .accessibilityIdentifier(receivedFrame ? "screenCast.playing" : "screenCast.connecting")
        .focusable(keyboardEnabled && !keyboardVisible)
        .focused($hardwareFocused)
        .onKeyPress(phases: [.down, .repeat], action: forwardHardwareKey)
        .overlay(alignment: .topLeading) {
            if keyboardVisible && keyboardEnabled {
                ScreenCastKeyboard(send: send)
            }
        }
        .onReceive(NotificationCenter.default.publisher(for: UIResponder.keyboardWillChangeFrameNotification)) { note in
            guard let end = note.userInfo?[UIResponder.keyboardFrameEndUserInfoKey] as? CGRect else { return }
            keyboardTop = end.minY
        }
        .onReceive(NotificationCenter.default.publisher(for: UIResponder.keyboardWillHideNotification)) { _ in
            keyboardTop = 0
        }
        .task(id: playbackID) {
            guard let overviewRenderer, let detailRenderer,
                  let virtualSpec,
                  scenePhase == .active || pictureInPictureActive else { return }
            await play(overviewRenderer, detail: detailRenderer, virtualDisplay: virtualSpec)
        }
        .onDisappear {
            pictureInPicture.detach()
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
            if visible { showRegionMap = false } else { keyboardTop = 0 }
        }
        .sheet(isPresented: $showApps) {
            ScreenCastApps(
                hostID: hostID,
                canChoose: receivedFrame && canControl,
                choose: selectApp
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
        let reservedBottom: CGFloat = virtualPreset == .tall6x3 ? 122 : 146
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
        .overlay(alignment: .topLeading) {
            if !keyboardVisible {
                appPickerButton
                    .environment(\.colorScheme, .dark)
                    .padding(10)
            }
        }
        .overlay(alignment: .bottomLeading) {
            if showRegionMap && !keyboardVisible && receivedFrame && error == nil {
                regionMapPanel(canvas: size).padding(12)
            }
        }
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

            if !keyboardVisible {
                virtualGlassToolbar(stageSize: stageSize)
                portraitTrackpadArea(picture: picture, stageSize: stageSize)
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
                    .padding(.horizontal, 10)
                    .padding(.bottom, 6)
            }
        }
        .frame(width: totalSize.width, height: totalSize.height, alignment: .top)
    }

    private func portraitTrackpadArea(picture: CGRect, stageSize: CGSize) -> some View {
        ZStack {
            detachedGlassTrackpad(picture: picture, stageSize: stageSize)
            if showRegionMap && receivedFrame && error == nil {
                regionMapPanel(canvas: stageSize)
                    .transition(.opacity.combined(with: .scale(scale: 0.96)))
            }
        }
        .overlay(alignment: .topTrailing) {
            regionMapButton(canvas: stageSize)
                .padding(8)
                .padding(.trailing, receivedFrame && error == nil ? 30 : 0)
        }
    }

    private func regionMapButton(canvas: CGSize) -> some View {
        Button {
            toggleRegionMap(canvas: canvas)
        } label: {
            Image(systemName: "map")
                .font(.system(size: 13, weight: .semibold))
                .foregroundStyle(showRegionMap ? Theme.accent : .white)
                .frame(width: 36, height: 36)
                .jijmFloatingSurface(in: Circle(), interactive: true)
        }
        .buttonStyle(.plain)
        .disabled(!receivedFrame || error != nil)
        .opacity(receivedFrame && error == nil ? 1 : 0.45)
        .accessibilityLabel(showRegionMap ? "收起区域小地图" : "选择显示区域")
        .accessibilityIdentifier("screenCast.region.toggle")
    }

    private func regionMapPanel(canvas: CGSize) -> some View {
        let region = camera.visibleRegion(aspect: sourceAspect, in: canvas)
        return HStack(spacing: 10) {
            ScreenCastRegionMap(aspect: sourceAspect, region: region) { point in
                camera.moveCenter(to: point, aspect: sourceAspect, in: canvas)
            }
            VStack(alignment: .leading, spacing: 4) {
                Text("拖动小框移动画面")
                    .font(.system(size: 11.5, weight: .semibold))
                    .foregroundStyle(.white)
                    .lineLimit(1)
                Text(String(format: "当前 %.1f×", camera.zoom))
                    .font(.system(size: 10.5).monospacedDigit())
                    .foregroundStyle(.white.opacity(0.62))
                Button("全屏显示") {
                    camera.reset()
                    showRegionMap = false
                }
                .font(.system(size: 11, weight: .semibold))
                .foregroundStyle(.white)
                .padding(.horizontal, 9)
                .frame(height: 25)
                .background(.white.opacity(0.12), in: Capsule())
                .buttonStyle(.plain)
                .accessibilityIdentifier("screenCast.region.reset")
            }
            Button {
                showRegionMap = false
            } label: {
                Image(systemName: "xmark")
                    .font(.system(size: 10, weight: .bold))
                    .foregroundStyle(.white.opacity(0.75))
                    .frame(width: 24, height: 24)
                    .background(.white.opacity(0.10), in: Circle())
            }
            .buttonStyle(.plain)
            .accessibilityLabel("收起区域小地图")
        }
        .padding(8)
        .jijmFloatingSurface(in: RoundedRectangle(cornerRadius: 20, style: .continuous), interactive: true)
        .environment(\.colorScheme, .dark)
        .accessibilityIdentifier("screenCast.region.panel")
    }

    private func toggleRegionMap(canvas: CGSize) {
        if showRegionMap {
            showRegionMap = false
            return
        }
        guard receivedFrame, error == nil, canvas.width > 0, canvas.height > 0 else { return }
        if camera.zoom <= 1.01 {
            camera.zoomTo(2, aspect: sourceAspect, in: canvas)
        }
        keyboardVisible = false
        showRegionMap = true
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
            .accessibilityLabel("虚拟屏比例")

            appPickerButton

            ScrollView(.horizontal, showsIndicators: false) {
                HStack(spacing: 6) {
                    glassToolButton(
                        symbol: keyboardVisible ? "keyboard.chevron.compact.down" : "keyboard",
                        active: keyboardVisible,
                        label: keyboardVisible ? "收起键盘" : "键盘"
                    ) {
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

    private var appPickerButton: some View {
        Button {
            showApps = true
        } label: {
            HStack(spacing: 5) {
                Image(systemName: "square.grid.2x2")
                    .font(.system(size: 12, weight: .semibold))
                Text(selectedAppName ?? "选择 App")
                    .font(.system(size: 12.5, weight: .semibold))
                    .lineLimit(1)
                    .frame(maxWidth: 72, alignment: .leading)
            }
            .foregroundStyle(.white)
            .padding(.horizontal, 11)
            .frame(height: 36)
            .jijmFloatingSurface(in: Capsule(), interactive: true)
        }
        .buttonStyle(.plain)
        .accessibilityLabel(selectedAppName.map { "当前 App：\($0)，点按切换" } ?? "选择 App")
        .accessibilityIdentifier("screenCast.apps.open")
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
                    sensitivityX: 1.35,
                    canvas: stageSize,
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
        .overlay {
            if receivedFrame && error == nil {
                GeometryReader { proxy in
                    let zone = ScreenCastTrackpad.scrollZoneWidth(for: proxy.size.width)
                    HStack(spacing: 0) {
                        Spacer(minLength: 0)
                        ZStack {
                            Rectangle()
                                .fill(.white.opacity(0.035))
                            Rectangle()
                                .fill(.white.opacity(0.07))
                                .frame(width: 1)
                                .frame(maxWidth: .infinity, alignment: .leading)
                            Image(systemName: "arrow.up.arrow.down")
                                .font(.system(size: 11, weight: .semibold))
                                .foregroundStyle(.white.opacity(inputEnabled ? 0.16 : 0.08))
                        }
                        .frame(width: zone)
                    }
                }
                .clipShape(RoundedRectangle(cornerRadius: 24, style: .continuous))
                .allowsHitTesting(false)
            }
        }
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
                if id == surfaceID {
                    receivedFrame = true
                }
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
                        .font(.system(size: 11, weight: .semibold))
                        .foregroundStyle(.white)
                        .shadow(color: .black.opacity(0.9), radius: 0.8, x: 0.6, y: 0.8)
                        .offset(x: 2.5, y: 3)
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
                    Text(selectedAppName.map { "虚拟屏 · \($0)" } ?? "虚拟屏 · \(virtualPreset.title)")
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
                controlAction("选择 App", "square.grid.2x2", selected: selectedAppName != nil) {
                    showControls = false
                    showApps = true
                }
                .accessibilityIdentifier("screenCast.apps.open")
                controlAction(showRegionMap ? "收起区域图" : "选择区域", "map", selected: showRegionMap) {
                    let canvas = CGSize(width: size.width, height: size.height)
                    showControls = false
                    toggleRegionMap(canvas: canvas)
                }
                .accessibilityIdentifier("screenCast.region.toggle")
            }
            if receivedFrame && !canControl {
                Text("仅观看 · 需 Mac 辅助功能").font(.footnote).foregroundStyle(.secondary)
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

    private func selectApp(_ window: ScreenCastWindow) {
        showApps = false
        guard receivedFrame, canControl, let client = model.screenCastClient(hostID: hostID) else { return }
        selectedAppName = window.owner
        let action = ScreenCastInput(action: "show_window", windowID: window.id)
        Task { @MainActor in
            await client.sendScreenInput(action)
        }
    }

    private func selectVirtualPreset(_ preset: ScreenCastVirtualPreset) {
        guard preset != virtualPreset else { return }
        storedVirtualPreset = preset.rawValue
        camera.reset()
        pointer = CGPoint(x: 0.5, y: 0.5)
        virtualSpec = nil
        resetSurface()
    }

    private func syncVirtualSpecIfNeeded(_ next: ScreenCastVirtualDisplay?) {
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
        showRegionMap = false
        controlCapability = nil
        typingCapability = nil
        selectedAppName = nil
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

    private func play(
        _ overview: ComputerVideoRenderer,
        detail: ComputerVideoRenderer,
        virtualDisplay: ScreenCastVirtualDisplay
    ) async {
        guard let client = model.screenCastClient(hostID: hostID) else {
            error = "Mac 已断开"
            return
        }
        let current = surfaceID
        do {
            try await client.watchScreen(windowID: 0, virtualDisplay: virtualDisplay) { frame in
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

private struct ScreenCastApps: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    let hostID: String
    let canChoose: Bool
    let choose: (ScreenCastWindow) -> Void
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
            VStack(alignment: .leading, spacing: 16) {
                header
                if !canChoose {
                    statusCard(
                        title: "等待虚拟屏就绪",
                        detail: "画面连接后即可把 Mac 上的 App 移到虚拟屏。",
                        symbol: "clock",
                        tint: Theme.muted
                    )
                }
                content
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
                    guard let preview = window.preview, !preview.isEmpty else { return false }
                    return UIImage(data: preview) != nil
                }
                .sorted { lhs, rhs in
                    let left = lhs.owner.localizedCaseInsensitiveCompare(rhs.owner)
                    if left == .orderedSame {
                        return lhs.title.localizedCaseInsensitiveCompare(rhs.title) == .orderedAscending
                    }
                    return left == .orderedAscending
                }
            } catch is CancellationError {
                return
            } catch {
                guard !Task.isCancelled else { return }
                windows = []
                self.error = (error as? JijmClientError)?.message ?? "无法获取 Mac 上的 App"
            }
            loading = false
        }
        .accessibilityIdentifier("screenCast.apps")
    }

    private var header: some View {
        HStack(alignment: .center, spacing: 12) {
            VStack(alignment: .leading, spacing: 3) {
                Text("选择 App")
                    .font(Theme.text(24, weight: .bold))
                    .tracking(-0.4)
                    .foregroundStyle(Theme.text)
                Text("轻点 App，把它的窗口移到虚拟屏")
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
            .accessibilityLabel("刷新 App 列表")
            .accessibilityIdentifier("screenCast.apps.refresh")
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
            .accessibilityIdentifier("screenCast.apps.close")
        }
    }

    @ViewBuilder
    private var content: some View {
        if loading && windows.isEmpty {
            HStack(spacing: 10) {
                ProgressView()
                Text("正在查找 Mac 上的 App…")
                    .font(Theme.text(13))
                    .foregroundStyle(Theme.muted)
                Spacer()
            }
            .frame(minHeight: 74)
            .padding(.horizontal, 14)
            .jijmFloatingSurface(in: RoundedRectangle(cornerRadius: 20))
            .accessibilityIdentifier("screenCast.apps.loading")
        } else if let error {
            statusCard(
                title: "App 列表暂时不可用",
                detail: error,
                symbol: "rectangle.slash",
                tint: Theme.warn
            )
            .accessibilityIdentifier("screenCast.apps.error")
        } else if windows.isEmpty {
            statusCard(
                title: "Mac 上还没有打开的 App",
                detail: "先在 Mac 打开一个应用窗口，再点右上角刷新。",
                symbol: "macwindow",
                tint: Theme.faint
            )
            .accessibilityIdentifier("screenCast.apps.empty")
        } else {
            LazyVGrid(columns: columns, spacing: 12) {
                ForEach(windows) { window in
                    appCard(window)
                }
            }
        }
    }

    private func appCard(_ window: ScreenCastWindow) -> some View {
        Button {
            choose(window)
        } label: {
            VStack(alignment: .leading, spacing: 0) {
                ZStack {
                    LinearGradient(
                        colors: [Color(hex: 0x303036), Color(hex: 0x17171A)],
                        startPoint: .topLeading,
                        endPoint: .bottomTrailing
                    )
                    if let preview = window.preview, let image = UIImage(data: preview) {
                        Image(uiImage: image)
                            .resizable()
                            .scaledToFit()
                    }
                }
                .aspectRatio(16 / 10, contentMode: .fit)
                .clipShape(UnevenRoundedRectangle(
                    topLeadingRadius: 20,
                    topTrailingRadius: 20
                ))

                VStack(alignment: .leading, spacing: 3) {
                    Text(window.owner)
                        .font(Theme.text(13.5, weight: .semibold))
                        .foregroundStyle(Theme.text)
                        .lineLimit(1)
                    Text(window.title)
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
                    .stroke(Theme.line, lineWidth: 0.5)
                    .allowsHitTesting(false)
            }
            .contentShape(RoundedRectangle(cornerRadius: 20, style: .continuous))
        }
        .buttonStyle(.plain)
        .disabled(!canChoose)
        .opacity(canChoose ? 1 : 0.55)
        .accessibilityLabel("\(window.owner)，\(window.title)")
        .accessibilityIdentifier("screenCast.app.\(window.id)")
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
