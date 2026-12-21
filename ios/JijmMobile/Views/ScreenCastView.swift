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
    @Environment(\.colorScheme) private var colorScheme
    @AppStorage("jijm.screencast.keyboardReserve") private var storedKeyboardReserve: Double = 0

    let hostID: String
    var onClose: (() -> Void)? = nil

    @State private var overviewRenderer: ComputerVideoRenderer?
    @State private var detailRenderer: ComputerVideoRenderer?
    @State private var statsCollector: ScreenCastStatsCollector?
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
    @State private var virtualSpec: ScreenCastVirtualDisplay?
    @State private var showApps = false
    @State private var selectedAppName: String?
    @State private var camera = ScreenCastCamera()
    @State private var pointer = CGPoint(x: 0.5, y: 0.5)
    @State private var panDragTranslation: CGSize = .zero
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

    private var virtualPreset: ScreenCastVirtualPreset { .tall4x3 }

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
            let defaultKeyboardReserve = min(340, max(260, size.height * 0.35))
            let bottomReserve = storedKeyboardReserve > 0
                ? min(size.height * 0.5, max(200, CGFloat(storedKeyboardReserve)))
                : defaultKeyboardReserve
            let stageSize = splitStageSize(
                in: size,
                splitPortraitVirtual: splitPortraitVirtual,
                bottomReserve: bottomReserve
            )
            let desiredSpec = splitPortraitVirtual
                ? adaptivePortraitSpec(for: stageSize)
                : virtualPreset.spec(for: size, isPad: isPad)
            let picture = camera.image(aspect: sourceAspect, in: stageSize)
            let viewport = receivedFrame && error == nil && controlCapability != nil
                ? camera.viewport(aspect: sourceAspect, in: stageSize, displayScale: displayScale) : nil

            Group {
                if splitPortraitVirtual {
                    portraitVirtualBody(
                        totalSize: size,
                        stageSize: stageSize,
                        picture: picture,
                        bottomReserve: bottomReserve
                    )
                } else {
                    immersiveBody(size: size, picture: picture)
                }
            }
            .frame(width: size.width, height: size.height)
            .overlay(alignment: .bottomTrailing) {
                if keyboardVisible && keyboardEnabled {
                    Button {
                        UIApplication.shared.sendAction(
                            #selector(UIResponder.resignFirstResponder),
                            to: nil, from: nil, for: nil
                        )
                        keyboardVisible = false
                    } label: {
                        Image(systemName: "keyboard.chevron.compact.down")
                            .font(.system(size: 17, weight: .medium))
                            .foregroundStyle(Theme.text.opacity(0.92))
                            .shadow(color: colorScheme == .dark ? .black.opacity(0.75) : .white.opacity(0.85),
                                    radius: 1.2, x: 0, y: 1)
                            .frame(width: 44, height: 44)
                            .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                    .padding(.trailing, 6)
                    .padding(.bottom, bottomReserve + 8)
                    .accessibilityLabel("收起键盘")
                    .accessibilityIdentifier("screenCast.keyboard.hide")
                }
            }
            .onReceive(NotificationCenter.default.publisher(for: UIResponder.keyboardWillShowNotification)) { note in
                guard let end = note.userInfo?[UIResponder.keyboardFrameEndUserInfoKey] as? CGRect else { return }
                let overlap = max(0, proxy.frame(in: .global).maxY - end.minY)
                if overlap >= 120 && overlap < proxy.size.height * 0.6 {
                    storedKeyboardReserve = Double(overlap)
                }
            }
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
        .ignoresSafeArea()
        .background(Theme.background.ignoresSafeArea(.container))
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
        }
        .sheet(isPresented: $showApps) {
            ScreenCastApps(
                hostID: hostID,
                canChoose: receivedFrame && canControl,
                choose: selectApp,
                chooseApp: openApp
            )
            .presentationDetents([.medium, .large])
            .presentationDragIndicator(.visible)
            .presentationBackground(.clear)
        }
    }

    private var topSafeInset: CGFloat {
        UIApplication.shared.connectedScenes
            .compactMap { $0 as? UIWindowScene }
            .flatMap(\.windows)
            .first(where: \.isKeyWindow)?
            .safeAreaInsets.top ?? 47
    }

    /// Just below the status-bar clock with a tiny gap.
    private var stageTopMargin: CGFloat {
        max(4, topSafeInset - 10)
    }

    private let stageHorizontalInset: CGFloat = 0

    private func splitStageSize(in total: CGSize, splitPortraitVirtual: Bool, bottomReserve: CGFloat) -> CGSize {
        guard splitPortraitVirtual else { return total }
        return CGSize(
            width: max(1, total.width - stageHorizontalInset),
            height: max(180, total.height - bottomReserve - stageTopMargin)
        )
    }

    /// Build the single portrait virtual display to match the exact space
    /// above the keyboard/trackpad slab, so the cast has no side letterboxing
    /// and does not resize when the keyboard toggles.
    private func adaptivePortraitSpec(for stage: CGSize) -> ScreenCastVirtualDisplay {
        let ratio = stage.width / max(1, stage.height)
        // 1000 pt at 2x gives a 2000 px wide backing display, reaching a
        // 2560 px long edge for the direct 2K stream.
        let logicalW = 1000
        let rawH = Int((CGFloat(logicalW) / ratio).rounded())
        let logicalH = min(1920, max(640, (rawH / 8) * 8))
        return ScreenCastVirtualDisplay(width: logicalW, height: logicalH, scale: 2)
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
                    .padding(10)
            }
        }
        .overlay(alignment: .bottomTrailing) {
            if !keyboardVisible {
                if showControls { controls(size: size).padding(12) }
                else { controlButton.padding(12) }
            }
        }
    }

    private func portraitVirtualBody(
        totalSize: CGSize,
        stageSize: CGSize,
        picture: CGRect,
        bottomReserve: CGFloat
    ) -> some View {
        VStack(spacing: 0) {
            ZStack {
                stage(picture: picture, detachedControl: true)
                stageStatusOverlay
            }
            .frame(width: stageSize.width, height: stageSize.height)
            .background(Color.black)
            .clipShape(RoundedRectangle(cornerRadius: 16, style: .continuous))
            .padding(.top, stageTopMargin)

            Spacer(minLength: 0)

            if !keyboardVisible {
                VStack(spacing: 8) {
                    virtualGlassToolbar()
                    portraitTrackpadArea(picture: picture, stageSize: stageSize)
                        .frame(maxWidth: .infinity, maxHeight: .infinity)
                }
                .frame(height: bottomReserve)
            }
        }
        .frame(width: totalSize.width, height: totalSize.height, alignment: .top)
        .ignoresSafeArea()
    }

    private func portraitTrackpadArea(picture: CGRect, stageSize: CGSize) -> some View {
        ZStack {
            detachedGlassTrackpad(picture: picture, stageSize: stageSize)
        }
        .overlay(alignment: .topTrailing) {
            panHandle(canvas: stageSize)
                .padding(8)
                .padding(.trailing, receivedFrame && error == nil ? 30 : 0)
        }
    }

    private func panHandle(canvas: CGSize) -> some View {
        Image(systemName: "arrow.up.and.down.and.arrow.left.and.right")
            .font(.system(size: 14, weight: .semibold))
            .foregroundStyle(camera.zoom > 1 ? Theme.accent : Theme.text)
            .frame(width: 38, height: 38)
            .jijmFloatingSurface(in: Circle(), interactive: true)
            .contentShape(Circle())
            .gesture(
                DragGesture(minimumDistance: 0)
                    .onChanged { value in
                        let delta = CGSize(
                            width: value.translation.width - panDragTranslation.width,
                            height: value.translation.height - panDragTranslation.height
                        )
                        panDragTranslation = value.translation
                        guard receivedFrame, error == nil, camera.zoom > 1, delta != .zero else { return }
                        camera.pan(
                            CGPoint(x: -delta.width, y: -delta.height),
                            aspect: sourceAspect,
                            in: canvas
                        )
                    }
                    .onEnded { value in
                        panDragTranslation = .zero
                        guard receivedFrame, error == nil,
                              hypot(value.translation.width, value.translation.height) < 4 else { return }
                        withAnimation(.easeOut(duration: 0.16)) {
                            if camera.zoom > 1 {
                                camera.reset()
                            } else {
                                camera.zoomTo(2, aspect: sourceAspect, in: canvas)
                            }
                        }
                    }
            )
            .opacity(receivedFrame && error == nil ? 1 : 0.45)
            .disabled(!receivedFrame || error != nil)
            .accessibilityLabel(camera.zoom > 1 ? "拖动平移画面，点按恢复全屏" : "放大两倍")
            .accessibilityIdentifier("screenCast.pan.handle")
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

    private func virtualGlassToolbar() -> some View {
        HStack(spacing: 8) {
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
                        .foregroundStyle(Theme.text)
                        .frame(width: 36, height: 36)
                        .jijmFloatingSurface(in: Circle(), interactive: true)
                }
                .buttonStyle(.plain)
                .accessibilityLabel("结束投屏")
            }
        }
        .padding(.horizontal, 10)
        .jijmGlassGroup()
    }

    private var appPickerButton: some View {
        Button {
            showApps = true
        } label: {
            HStack(spacing: 5) {
                Image(systemName: "square.grid.2x2")
                    .font(.system(size: 12, weight: .semibold))
                Text(selectedAppName ?? "切换 App")
                    .font(.system(size: 12.5, weight: .semibold))
                    .lineLimit(1)
                    .frame(maxWidth: 72, alignment: .leading)
            }
            .foregroundStyle(Theme.text)
            .padding(.horizontal, 11)
            .frame(height: 36)
            .jijmFloatingSurface(in: Capsule(), interactive: true)
        }
        .buttonStyle(.plain)
        .accessibilityLabel(selectedAppName.map { "当前 App：\($0)，点按切换" } ?? "切换 App")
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
                .foregroundStyle(active ? Theme.accent : Theme.text)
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
                .foregroundStyle(Theme.text.opacity(0.92))
                .padding(.horizontal, 10)
                .frame(height: 36)
                .jijmFloatingSurface(in: Capsule(), interactive: true)
        }
        .buttonStyle(.plain)
        .accessibilityLabel(label)
    }

    private var trackpadShape: UnevenRoundedRectangle {
        UnevenRoundedRectangle(
            topLeadingRadius: 24,
            bottomLeadingRadius: 0,
            bottomTrailingRadius: 0,
            topTrailingRadius: 24,
            style: .continuous
        )
    }

    private func detachedGlassTrackpad(picture: CGRect, stageSize: CGSize) -> some View {
        ZStack {
            Text(inputEnabled ? "触控板" : (locked ? "只看模式" : "等待画面"))
                .font(.system(size: 12, weight: .semibold))
                .foregroundStyle(Theme.muted.opacity(0.55))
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
        .contentShape(trackpadShape)
        .jijmFloatingSurface(in: trackpadShape, interactive: true)
        .overlay {
            if receivedFrame && error == nil {
                GeometryReader { proxy in
                    let zone = ScreenCastTrackpad.scrollZoneWidth(for: proxy.size.width)
                    HStack(spacing: 0) {
                        Spacer(minLength: 0)
                        ZStack {
                            Rectangle()
                                .fill(Theme.text.opacity(0.035))
                            Rectangle()
                                .fill(Theme.text.opacity(0.07))
                                .frame(width: 1)
                                .frame(maxWidth: .infinity, alignment: .leading)
                            Image(systemName: "arrow.up.arrow.down")
                                .font(.system(size: 11, weight: .semibold))
                                .foregroundStyle(Theme.text.opacity(inputEnabled ? 0.18 : 0.08))
                        }
                        .frame(width: zone)
                    }
                }
                .clipShape(trackpadShape)
                .allowsHitTesting(false)
            }
        }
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
            }, onNeedsKeyFrame: {
                if id == surfaceID { requestKeyFrame() }
            })
            .frame(width: picture.width, height: picture.height)
            .position(x: picture.midX, y: picture.midY)
            .id("overview-\(id)")

            ScreenCastSurface(onRenderer: {
                if id == surfaceID { detailRenderer = $0 }
            }, onDisplay: {
                if id == surfaceID { detailVisible = true }
            }, onNeedsKeyFrame: {
                if id == surfaceID { requestKeyFrame() }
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
                    Text(selectedAppName.map { "虚拟屏 · \($0)" } ?? "虚拟屏")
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

    // Stream-health signal, not a control input: the renderer lost its
    // decode reference and needs the host to send a keyframe now instead
    // of at the next GOP boundary. Deliberately not gated on canControl;
    // the host throttles repeats.
    private func requestKeyFrame() {
        guard receivedFrame, let client = model.screenCastClient(hostID: hostID) else { return }
        statsCollector?.recordKeyFrameRequest()
        let id = surfaceID
        Task { @MainActor in
            guard id == surfaceID else { return }
            await client.sendScreenInput(ScreenCastInput(action: "keyframe"))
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

    private func openApp(_ app: ScreenCastApp) {
        showApps = false
        guard receivedFrame, canControl, let client = model.screenCastClient(hostID: hostID) else { return }
        selectedAppName = app.name
        let action = ScreenCastInput(action: "open_app", bundleID: app.bundleID)
        Task { @MainActor in
            await client.sendScreenInput(action)
        }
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
        let collector = ScreenCastStatsCollector()
        statsCollector = collector
        let reporter = Task { @MainActor in
            while !Task.isCancelled {
                try? await Task.sleep(for: .seconds(2))
                if Task.isCancelled { return }
                guard current == surfaceID, collector.hasReceivedAnyFrame else { continue }
                let snap = collector.snapshot()
                await client.sendScreenInput(ScreenCastInput(
                    action: "cast_stats",
                    receivedFrames: snap.receivedFrames,
                    seqGaps: snap.seqGaps,
                    freezes: snap.freezes,
                    keyframeRequests: snap.keyframeRequests,
                    windowMS: snap.windowMS))
            }
        }
        defer {
            reporter.cancel()
            if statsCollector === collector { statsCollector = nil }
        }
        do {
            try await client.watchScreen(
                windowID: 0,
                virtualDisplay: virtualDisplay,
                preferredCodec: model.screenCastHevcHosts.contains(hostID) ? "hevc" : nil) { frame in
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
                collector.record(seq: header.seq)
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
    let chooseApp: (ScreenCastApp) -> Void
    @State private var windows: [ScreenCastWindow] = []
    @State private var apps: [ScreenCastApp] = []
    @State private var query = ""
    @State private var loading = true
    @State private var error: String?
    @State private var refreshID = UUID()

    private let columns = [
        GridItem(.flexible(minimum: 132), spacing: 10),
        GridItem(.flexible(minimum: 132), spacing: 10),
    ]
    private let appColumns = [
        GridItem(.adaptive(minimum: 92), spacing: 10),
    ]

    private var trimmedQuery: String {
        query.trimmingCharacters(in: .whitespacesAndNewlines)
    }

    private var filteredWindows: [ScreenCastWindow] {
        guard !trimmedQuery.isEmpty else { return windows }
        let needle = trimmedQuery.lowercased()
        return windows.filter {
            $0.owner.lowercased().contains(needle) || $0.title.lowercased().contains(needle)
        }
    }

    private var filteredApps: [ScreenCastApp] {
        guard !trimmedQuery.isEmpty else { return apps }
        let needle = trimmedQuery.lowercased()
        return apps.filter {
            $0.name.lowercased().contains(needle) || $0.bundleID.lowercased().contains(needle)
        }
    }

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 16) {
                header
                searchField
                if !canChoose {
                    statusCard(
                        title: "等待虚拟屏就绪",
                        detail: "画面连接后即可切换 Mac 窗口或打开任意 App。",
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
                let listedApps = (try? await client.screenCastApps()) ?? []
                guard !Task.isCancelled else { return }
                apps = listedApps.sorted { lhs, rhs in
                    if lhs.running != rhs.running { return lhs.running && !rhs.running }
                    return lhs.name.localizedCaseInsensitiveCompare(rhs.name) == .orderedAscending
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

    private var searchField: some View {
        HStack(spacing: 8) {
            Image(systemName: "magnifyingglass")
                .font(.system(size: 13, weight: .semibold))
                .foregroundStyle(Theme.muted)
            TextField("搜索 App 或窗口", text: $query)
                .font(Theme.text(13))
                .foregroundStyle(Theme.text)
                .textInputAutocapitalization(.never)
                .autocorrectionDisabled()
                .submitLabel(.search)
            if !query.isEmpty {
                Button {
                    query = ""
                } label: {
                    Image(systemName: "xmark.circle.fill")
                        .font(.system(size: 14))
                        .foregroundStyle(Theme.muted.opacity(0.65))
                }
                .buttonStyle(.plain)
                .accessibilityLabel("清空搜索")
            }
        }
        .padding(.horizontal, 12)
        .frame(height: 42)
        .jijmFloatingSurface(in: RoundedRectangle(cornerRadius: 14, style: .continuous))
        .accessibilityIdentifier("screenCast.apps.search")
    }

    private var header: some View {
        HStack(alignment: .center, spacing: 12) {
            VStack(alignment: .leading, spacing: 3) {
                Text("切换 App")
                    .font(Theme.text(24, weight: .bold))
                    .tracking(-0.4)
                    .foregroundStyle(Theme.text)
                Text("点窗口切换，或打开任意 Mac App")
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
        if loading && windows.isEmpty && apps.isEmpty {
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
        } else if let error, windows.isEmpty && apps.isEmpty {
            statusCard(
                title: "App 列表暂时不可用",
                detail: error,
                symbol: "rectangle.slash",
                tint: Theme.warn
            )
            .accessibilityIdentifier("screenCast.apps.error")
        } else if filteredWindows.isEmpty && filteredApps.isEmpty {
            if !trimmedQuery.isEmpty {
                statusCard(
                    title: "没有找到匹配的 App",
                    detail: "换个关键词试试，或点右上角刷新 App 列表。",
                    symbol: "magnifyingglass",
                    tint: Theme.muted
                )
            } else {
                statusCard(
                    title: "Mac 上还没有可打开的内容",
                    detail: "先在 Mac 打开一个应用窗口，再点右上角刷新。",
                    symbol: "macwindow",
                    tint: Theme.faint
                )
                .accessibilityIdentifier("screenCast.apps.empty")
            }
        } else {
            VStack(alignment: .leading, spacing: 16) {
                if !filteredWindows.isEmpty {
                    sectionTitle("当前窗口", count: filteredWindows.count)
                    LazyVGrid(columns: columns, spacing: 12) {
                        ForEach(filteredWindows) { window in
                            appCard(window)
                        }
                    }
                }
                if !filteredApps.isEmpty {
                    sectionTitle(trimmedQuery.isEmpty ? "所有 App" : "匹配的 App", count: filteredApps.count)
                    LazyVGrid(columns: appColumns, spacing: 10) {
                        ForEach(filteredApps) { app in
                            appTile(app)
                        }
                    }
                }
            }
        }
    }

    private func sectionTitle(_ title: String, count: Int) -> some View {
        HStack(alignment: .firstTextBaseline, spacing: 7) {
            Text(title)
                .font(Theme.text(13, weight: .semibold))
                .foregroundStyle(Theme.text)
            Text("\(count)")
                .font(Theme.text(11, weight: .medium).monospacedDigit())
                .foregroundStyle(Theme.muted)
            Spacer()
        }
    }

    private func appTile(_ app: ScreenCastApp) -> some View {
        Button {
            chooseApp(app)
        } label: {
            VStack(spacing: 8) {
                ZStack(alignment: .topTrailing) {
                    appIcon(app)
                    if app.running {
                        Circle()
                            .fill(Theme.ok)
                            .frame(width: 9, height: 9)
                            .overlay(Circle().stroke(Theme.surface, lineWidth: 1.5))
                            .offset(x: 3, y: -3)
                    }
                }
                Text(app.name)
                    .font(Theme.text(11.5, weight: .medium))
                    .foregroundStyle(Theme.text)
                    .lineLimit(2)
                    .multilineTextAlignment(.center)
                    .frame(minHeight: 28, alignment: .top)
            }
            .frame(maxWidth: .infinity)
            .padding(.horizontal, 6)
            .padding(.vertical, 11)
            .background(Theme.surface)
            .clipShape(RoundedRectangle(cornerRadius: 18, style: .continuous))
            .overlay {
                RoundedRectangle(cornerRadius: 18, style: .continuous)
                    .stroke(Theme.line, lineWidth: 0.5)
                    .allowsHitTesting(false)
            }
        }
        .buttonStyle(.plain)
        .disabled(!canChoose)
        .opacity(canChoose ? 1 : 0.55)
        .accessibilityLabel(app.running ? "\(app.name)，运行中" : app.name)
        .accessibilityIdentifier("screenCast.application.\(app.bundleID)")
    }

    @ViewBuilder
    private func appIcon(_ app: ScreenCastApp) -> some View {
        if let icon = app.icon, let image = UIImage(data: icon) {
            Image(uiImage: image)
                .resizable()
                .scaledToFit()
                .frame(width: 46, height: 46)
                .clipShape(RoundedRectangle(cornerRadius: 12, style: .continuous))
        } else {
            let colors = appIconColors(app.bundleID)
            RoundedRectangle(cornerRadius: 12, style: .continuous)
                .fill(LinearGradient(colors: colors, startPoint: .topLeading, endPoint: .bottomTrailing))
                .frame(width: 46, height: 46)
                .overlay {
                    Text(String(app.name.prefix(1)))
                        .font(.system(size: 19, weight: .semibold, design: .rounded))
                        .foregroundStyle(.white)
                }
                .overlay {
                    RoundedRectangle(cornerRadius: 12, style: .continuous)
                        .stroke(.white.opacity(0.18), lineWidth: 0.5)
                        .allowsHitTesting(false)
                }
        }
    }

    private func appIconColors(_ bundleID: String) -> [Color] {
        let palettes: [[Int]] = [
            [0x2F7D63, 0x1F5F4A],
            [0x4F7CAC, 0x315A84],
            [0x8A6BBE, 0x63478F],
            [0xD0864C, 0xA86231],
            [0xC95C6B, 0x9A3D4B],
            [0x4C9AA8, 0x2F717D],
        ]
        let sum = bundleID.unicodeScalars.reduce(0) { $0 + Int($1.value) }
        let palette = palettes[sum % palettes.count]
        return palette.map { Color(hex: UInt32($0)) }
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
