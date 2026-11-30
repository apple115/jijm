import SwiftUI
import UIKit

final class ImageZoomSource {
    var rect: CGRect = .zero
}

struct ChatImageZoomViewer: View {
    let data: Data?
    let name: String
    let position: Int
    let count: Int
    let source: ImageZoomSource
    let sourceCornerRadius: CGFloat
    let onClose: () -> Void

    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    @State private var progress: CGFloat = 0
    @State private var settled = false
    @State private var closing = false
    @State private var resetToken = 0

    private var image: UIImage? {
        data.flatMap(UIImage.init(data:))
    }

    private var showsCounter: Bool {
        count > 1 && position >= 1 && position <= count
    }

    var body: some View {
        GeometryReader { proxy in
            let origin = proxy.frame(in: .global).origin
            let container = proxy.size
            let clearance: CGFloat = showsCounter ? 96 : 64
            let available = CGSize(
                width: max(container.width - 16, 1),
                height: max(container.height - clearance, 1)
            )
            let fitted = image.map { imageViewerFittedSize($0.size, in: available) }
                ?? CGSize(width: 1, height: 1)
            let target = CGRect(
                x: (container.width - fitted.width) / 2,
                y: (container.height - fitted.height) / 2,
                width: fitted.width,
                height: fitted.height
            )
            let sourceRect = localSourceRect(origin: origin, target: target)

            ZStack(alignment: .topLeading) {
                Rectangle()
                    .fill(.regularMaterial)
                    .ignoresSafeArea()
                    .opacity(progress)
                    .contentShape(Rectangle())
                    .onTapGesture { if settled { close() } }
                    .accessibilityIdentifier("chat.image.viewer.backdrop")
                    .accessibilityLabel("关闭图片")
                    .accessibilityAddTraits(.isButton)

                if let image {
                    ZoomingImage(
                        image: image,
                        progress: progress,
                        sourceRect: sourceRect,
                        targetRect: target,
                        sourceCornerRadius: sourceCornerRadius
                    )
                    .shadow(color: .black.opacity(0.16), radius: 22, y: 10)
                    .transition(.identity)

                    if settled {
                        ZoomablePicture(
                            image: image,
                            fittedSize: fitted,
                            containerSize: container,
                            accessibilityName: name,
                            resetToken: resetToken
                        )
                        .frame(width: container.width, height: container.height)
                        .shadow(color: .black.opacity(0.16), radius: 22, y: 10)
                        .transition(.identity)
                    }
                } else {
                    VStack(spacing: 10) {
                        ProgressView()
                            .tint(Theme.muted)
                        Text("正在加载图片…")
                            .font(Theme.text(12.5))
                            .foregroundStyle(Theme.muted)
                    }
                    .frame(width: container.width, height: container.height)
                    .accessibilityIdentifier("chat.image.viewer.loading")
                }
            }
            .overlay(alignment: .topLeading) {
                if settled {
                    closeButton
                        .transition(.opacity)
                }
            }
            .overlay(alignment: .bottom) {
                if settled && showsCounter {
                    counterPill
                        .transition(.opacity)
                }
            }
            .animation(.easeOut(duration: 0.18), value: settled)
        }
        .accessibilityElement(children: .contain)
        .accessibilityIdentifier("chat.image.viewer")
        .onAppear(perform: start)
    }

    private var closeButton: some View {
        Button(action: close) {
            Image(systemName: "xmark")
                .font(.system(size: 13, weight: .semibold))
                .foregroundStyle(Theme.text)
                .frame(width: 32, height: 32)
                .jijmThreadChromeSurface(in: Circle(), interactive: true)
                .frame(width: 44, height: 44)
                .contentShape(Circle())
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier("chat.image.viewer.close")
        .accessibilityLabel("关闭图片")
        .padding(.leading, 4)
        .padding(.top, 4)
    }

    private var counterPill: some View {
        Text("\(position) / \(count)")
            .font(.system(size: 10.5, weight: .medium))
            .monospacedDigit()
            .foregroundStyle(Theme.muted)
            .padding(.horizontal, 10)
            .padding(.vertical, 4)
            .jijmThreadChromeSurface(in: Capsule(), fillOpacity: 0.5, shadowOpacity: 0.08)
            .padding(.bottom, 10)
            .accessibilityIdentifier("chat.image.viewer.counter")
            .accessibilityLabel("第 \(position) 张，共 \(count) 张")
    }

    private func localSourceRect(origin: CGPoint, target: CGRect) -> CGRect {
        let global = source.rect
        guard global.width >= 1, global.height >= 1 else {
            let side = min(target.width, target.height) * 0.12
            return CGRect(
                x: target.midX - side / 2,
                y: target.midY - side / 2,
                width: max(side, 1),
                height: max(side, 1)
            )
        }
        return CGRect(
            x: global.minX - origin.x,
            y: global.minY - origin.y,
            width: global.width,
            height: global.height
        )
    }

    private func start() {
        guard progress == 0 else { return }
        if reduceMotion {
            progress = 1
            settled = true
            return
        }
        withAnimation(.spring(response: 0.36, dampingFraction: 0.86), completionCriteria: .removed) {
            progress = 1
        } completion: {
            settled = true
        }
    }

    private func close() {
        guard settled, !closing else { return }
        closing = true
        if reduceMotion {
            onClose()
            return
        }
        settled = false
        DispatchQueue.main.async {
            withAnimation(.spring(response: 0.32, dampingFraction: 0.9), completionCriteria: .removed) {
                progress = 0
            } completion: {
                onClose()
            }
        }
    }
}

private struct ZoomingImage: View, Animatable {
    let image: UIImage
    var progress: CGFloat
    let sourceRect: CGRect
    let targetRect: CGRect
    let sourceCornerRadius: CGFloat

    var animatableData: CGFloat {
        get { progress }
        set { progress = newValue }
    }

    var body: some View {
        let t = min(max(progress, 0), 1)
        let rect = CGRect(
            x: sourceRect.minX + (targetRect.minX - sourceRect.minX) * t,
            y: sourceRect.minY + (targetRect.minY - sourceRect.minY) * t,
            width: max(sourceRect.width + (targetRect.width - sourceRect.width) * t, 1),
            height: max(sourceRect.height + (targetRect.height - sourceRect.height) * t, 1)
        )
        Image(uiImage: image)
            .resizable()
            .scaledToFill()
            .frame(width: rect.width, height: rect.height)
            .clipShape(RoundedRectangle(cornerRadius: sourceCornerRadius * (1 - t), style: .continuous))
            .position(x: rect.midX, y: rect.midY)
    }
}

struct ZoomablePicture: View {
    let image: UIImage
    let fittedSize: CGSize
    let containerSize: CGSize
    var accessibilityID: String = "chat.image.viewer.image"
    var accessibilityName: String = ""
    var resetToken: Int = 0

    @State private var scale: CGFloat = 1
    @State private var gestureScale: CGFloat = 1
    @State private var offset: CGSize = .zero
    @State private var dragTranslation: CGSize = .zero

    private var effectiveScale: CGFloat {
        min(max(scale * gestureScale, 1), 6)
    }

    var body: some View {
        let currentOffset = clampedOffset(
            CGSize(
                width: offset.width + dragTranslation.width,
                height: offset.height + dragTranslation.height
            ),
            fittedSize: fittedSize,
            available: containerSize,
            scale: effectiveScale
        )
        Image(uiImage: image)
            .resizable()
            .scaledToFit()
            .frame(width: fittedSize.width, height: fittedSize.height)
            .scaleEffect(effectiveScale)
            .offset(currentOffset)
            .contentShape(Rectangle())
            .gesture(
                TapGesture(count: 2)
                    .onEnded {
                        withAnimation(.easeOut(duration: 0.2)) {
                            if scale > 1.05 {
                                scale = 1
                                offset = .zero
                            } else {
                                scale = 2.5
                            }
                        }
                    }
                    .exclusively(before: TapGesture(count: 1).onEnded {})
            )
            .simultaneousGesture(
                MagnifyGesture()
                    .onChanged { value in
                        gestureScale = value.magnification
                    }
                    .onEnded { value in
                        let targetScale = min(max(scale * value.magnification, 1), 6)
                        scale = targetScale
                        gestureScale = 1
                        if targetScale <= 1.01 {
                            withAnimation(.easeOut(duration: 0.16)) {
                                scale = 1
                                offset = .zero
                            }
                        } else {
                            offset = clampedOffset(
                                offset,
                                fittedSize: fittedSize,
                                available: containerSize,
                                scale: targetScale
                            )
                        }
                    }
            )
            .simultaneousGesture(
                DragGesture(minimumDistance: 6)
                    .onChanged { value in
                        guard effectiveScale > 1.01 else { return }
                        dragTranslation = value.translation
                    }
                    .onEnded { value in
                        guard scale > 1.01 else {
                            dragTranslation = .zero
                            return
                        }
                        offset = clampedOffset(
                            CGSize(
                                width: offset.width + value.translation.width,
                                height: offset.height + value.translation.height
                            ),
                            fittedSize: fittedSize,
                            available: containerSize,
                            scale: scale
                        )
                        dragTranslation = .zero
                    }
            )
            .accessibilityIdentifier(accessibilityID)
            .accessibilityLabel(accessibilityName.isEmpty ? "图片" : accessibilityName)
            .onChange(of: resetToken) { _, _ in
                scale = 1
                gestureScale = 1
                offset = .zero
                dragTranslation = .zero
            }
    }

    private func clampedOffset(
        _ proposed: CGSize,
        fittedSize: CGSize,
        available: CGSize,
        scale: CGFloat
    ) -> CGSize {
        let maxX = max(0, (fittedSize.width * scale - available.width) / 2)
        let maxY = max(0, (fittedSize.height * scale - available.height) / 2)
        return CGSize(
            width: min(max(proposed.width, -maxX), maxX),
            height: min(max(proposed.height, -maxY), maxY)
        )
    }
}

struct ViewerTopBar: View {
    let name: String
    let onClose: () -> Void

    var body: some View {
        HStack(spacing: 10) {
            Button(action: onClose) {
                Image(systemName: "xmark")
                    .font(.system(size: 14, weight: .semibold))
                    .foregroundStyle(.white)
                    .frame(width: 34, height: 34)
                    .background(Color.white.opacity(0.16), in: Circle())
                    .contentShape(Circle())
            }
            .buttonStyle(PressScaleStyle())
            .accessibilityIdentifier("chat.image.viewer.close")
            .accessibilityLabel("关闭图片")

            Text(name.isEmpty ? "图片" : name)
                .font(.system(size: 12, weight: .semibold))
                .foregroundStyle(.white)
                .lineLimit(1)
                .truncationMode(.middle)
                .accessibilityLabel(name.isEmpty ? "图片" : name)

            Spacer(minLength: 8)
        }
        .padding(.horizontal, 14)
        .frame(height: 52)
        .background(ViewerBarBackground(edge: .top))
    }
}

struct ViewerCounterBar: View {
    let position: Int
    let count: Int

    var body: some View {
        Text("\(position) / \(count)")
            .font(.system(size: 11, weight: .medium))
            .monospacedDigit()
            .foregroundStyle(.white.opacity(0.94))
            .frame(maxWidth: .infinity)
            .frame(height: 40)
            .background(ViewerBarBackground(edge: .bottom))
            .accessibilityIdentifier("chat.image.viewer.counter")
            .accessibilityLabel("第 \(position) 张，共 \(count) 张")
    }
}

func imageViewerFittedSize(_ imageSize: CGSize, in available: CGSize) -> CGSize {
    guard imageSize.width > 0, imageSize.height > 0 else { return available }
    let scale = min(available.width / imageSize.width, available.height / imageSize.height)
    return CGSize(width: imageSize.width * scale, height: imageSize.height * scale)
}
