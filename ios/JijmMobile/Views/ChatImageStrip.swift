import SwiftUI
import UIKit

/// The pictures attached to one item: one large thumbnail, two side by side,
/// or a two-column grid with bounded tiles. The chat thread and the phone Bot
/// thread share this view; only the accessibility namespace and the tap
/// action differ.
struct ChatImageStrip: View {
    let chatID: String
    let itemID: String
    let images: [ChatImageRefPayload]
    /// Tiles stay in one namespace per surface, so a UI test can tell which
    /// screen drew them: `chat.message.image.` or `bot.message.image.`.
    var idPrefix: String = "chat.message.image."
    /// Nil draws plain pictures with no viewer behind them.
    var onOpen: ((ChatImageRefPayload) -> Void)?

    private let maxWidth: CGFloat = 260
    private let spacing: CGFloat = 6

    var body: some View {
        if images.count == 1, let image = images.first {
            ChatImageTile(
                chatID: chatID,
                itemID: itemID,
                image: image,
                idPrefix: idPrefix,
                maxWidth: maxWidth,
                maxHeight: 200,
                placeholderWidth: 220,
                placeholderHeight: 150,
                onTap: tap(image)
            )
        } else if images.count == 2 {
            HStack(alignment: .top, spacing: spacing) {
                ForEach(images, id: \.index) { image in
                    ChatImageTile(
                        chatID: chatID,
                        itemID: itemID,
                        image: image,
                        idPrefix: idPrefix,
                        maxWidth: (maxWidth - spacing) / 2,
                        maxHeight: 150,
                        placeholderWidth: nil,
                        placeholderHeight: 120,
                        onTap: tap(image)
                    )
                }
            }
            .frame(maxWidth: maxWidth, alignment: .leading)
        } else if images.count > 2 {
            LazyVGrid(columns: [
                GridItem(.flexible(), spacing: spacing),
                GridItem(.flexible(), spacing: spacing)
            ], spacing: spacing) {
                ForEach(images, id: \.index) { image in
                    ChatImageTile(
                        chatID: chatID,
                        itemID: itemID,
                        image: image,
                        idPrefix: idPrefix,
                        maxWidth: .infinity,
                        maxHeight: 120,
                        placeholderWidth: nil,
                        placeholderHeight: 100,
                        onTap: tap(image)
                    )
                }
            }
            .frame(maxWidth: maxWidth)
        }
    }

    private func tap(_ image: ChatImageRefPayload) -> (() -> Void)? {
        guard let onOpen else { return nil }
        return { onOpen(image) }
    }
}

/// One picture of a strip. Its bytes arrive through `chat.image`, so the tile
/// starts as a quiet placeholder, shows a spinner while the fetch is in
/// flight, and becomes a tappable thumbnail once it decodes.
struct ChatImageTile: View {
    @Environment(AppModel.self) private var model

    let chatID: String
    let itemID: String
    let image: ChatImageRefPayload
    let idPrefix: String
    let maxWidth: CGFloat
    let maxHeight: CGFloat
    let placeholderWidth: CGFloat?
    let placeholderHeight: CGFloat
    /// Nil keeps the picture inert; there is no viewer on this surface.
    let onTap: (() -> Void)?

    private var key: String {
        AppModel.chatImageKey(chatID: chatID, itemID: itemID, index: image.index)
    }

    private var picture: UIImage? {
        model.chatImages[key].flatMap(UIImage.init(data:))
    }

    private var isLoading: Bool {
        model.chatImagesLoading.contains(key)
    }

    private var isFailed: Bool {
        model.chatImagesFailed.contains(key)
    }

    /// States what is on screen, so a test can separate a decoded picture from
    /// its placeholder without reading pixels.
    private var loadState: String {
        if picture != nil { return "已加载" }
        if isLoading { return "加载中" }
        return isFailed ? "加载失败" : "占位"
    }

    var body: some View {
        Group {
            if let picture {
                if let onTap {
                    Button(action: onTap) {
                        thumbnail(picture)
                    }
                    .buttonStyle(.plain)
                } else {
                    thumbnail(picture)
                }
            } else if isFailed && !isLoading {
                Button {
                    Task {
                        await model.loadChatImage(chatID: chatID, itemID: itemID, index: image.index)
                    }
                } label: {
                    placeholder
                }
                .buttonStyle(.plain)
            } else {
                placeholder
            }
        }
        // Readiness is part of the id so a tile whose fetch failed during a
        // reconnect retries as soon as the connection is ready again.
        .task(id: "\(key)|\(model.connection.isReady)") {
            await model.loadChatImage(chatID: chatID, itemID: itemID, index: image.index)
        }
        .accessibilityIdentifier("\(idPrefix)\(itemID).\(image.index)")
        .accessibilityLabel(image.name.isEmpty ? "图片" : image.name)
        .accessibilityValue(loadState)
    }

    private func thumbnail(_ picture: UIImage) -> some View {
        Image(uiImage: picture)
            .resizable()
            .scaledToFit()
            .frame(maxWidth: maxWidth, maxHeight: maxHeight)
            .clipShape(RoundedRectangle(cornerRadius: 10, style: .continuous))
            .contentShape(RoundedRectangle(cornerRadius: 10, style: .continuous))
    }

    private var placeholder: some View {
        ZStack {
            RoundedRectangle(cornerRadius: 10, style: .continuous)
                .fill(Theme.raise)

            if isLoading {
                ProgressView()
                    .controlSize(.small)
                    .tint(Theme.muted)
            } else if isFailed {
                VStack(spacing: 4) {
                    Image(systemName: "arrow.clockwise")
                        .font(.system(size: 16, weight: .medium))
                        .foregroundStyle(Theme.muted)
                    Text("点击重试")
                        .font(Theme.text(10.5))
                        .foregroundStyle(Theme.muted)
                }
            } else {
                Image(systemName: "photo")
                    .font(.system(size: 18))
                    .foregroundStyle(Theme.faint)
            }
        }
        .frame(width: placeholderWidth, height: placeholderHeight)
        .frame(maxWidth: placeholderWidth == nil ? .infinity : nil)
        .overlay {
            RoundedRectangle(cornerRadius: 10, style: .continuous)
                .strokeBorder(Theme.line, lineWidth: 0.5)
        }
    }
}

/// Identifies one picture for the full-screen viewer.
struct ChatImageSelection: Identifiable {
    let chatID: String
    let itemID: String
    let index: Int
    let count: Int
    let name: String

    var id: String {
        AppModel.chatImageKey(chatID: chatID, itemID: itemID, index: index)
    }
}

/// Loads and displays a Markdown/file image link in the full-screen viewer.
struct ChatImageLinkViewer: View {
    @Environment(AppModel.self) private var model

    let target: ChatImageLinkTarget
    let onClose: () -> Void

    @State private var imageData: Data?
    @State private var loading = true
    @State private var error: String?
    @State private var attempt = 0

    var body: some View {
        ChatImageViewer(
            data: imageData,
            name: target.name,
            position: 1,
            count: 1,
            isLoading: loading,
            error: error,
            onRetry: { attempt += 1 },
            onClose: onClose
        )
        .task(id: attempt) {
            loading = true
            error = nil
            imageData = nil
            do {
                let result = try await model.chatFile(
                    chatID: target.chatID,
                    projectID: target.projectID,
                    path: target.path
                )
                if Task.isCancelled { return }
                if let data = result.imageData, !data.isEmpty, UIImage(data: data) != nil {
                    imageData = data
                } else if result.size > 5 * 1024 * 1024 {
                    error = "图片过大，无法在手机上预览"
                } else if !result.candidates.isEmpty {
                    error = "找到多个同名图片，无法直接预览"
                } else {
                    error = "无法显示此图片"
                }
            } catch {
                if !Task.isCancelled {
                    self.error = ChatFilesPane.errorText(error)
                }
            }
            if !Task.isCancelled {
                loading = false
            }
        }
    }
}

/// Black full-screen viewer with pinch zoom, pan, double-tap reset/zoom,
/// loading and error feedback. Taps on the blank backdrop dismiss it.
struct ChatImageViewer: View {
    let data: Data?
    let name: String
    let position: Int
    let count: Int
    var isLoading: Bool = false
    var error: String? = nil
    var onRetry: (() -> Void)? = nil
    let onClose: () -> Void

    @State private var scale: CGFloat = 1
    @State private var gestureScale: CGFloat = 1
    @State private var offset: CGSize = .zero
    @State private var dragTranslation: CGSize = .zero

    private var image: UIImage? {
        data.flatMap(UIImage.init(data:))
    }

    private var showsCounter: Bool {
        count > 1 && position >= 1 && position <= count
    }

    private var effectiveScale: CGFloat {
        min(max(scale * gestureScale, 1), 6)
    }

    var body: some View {
        GeometryReader { proxy in
            let available = CGSize(
                width: max(proxy.size.width - 24, 1),
                height: max(proxy.size.height - 112, 1)
            )
            ZStack {
                Color.black
                    .ignoresSafeArea()
                    .contentShape(Rectangle())
                    .onTapGesture(perform: onClose)
                    .accessibilityIdentifier("chat.image.viewer.backdrop")
                    .accessibilityLabel("关闭图片")
                    .accessibilityAddTraits(.isButton)

                if let image {
                    let size = fittedSize(image.size, in: available)
                    let currentOffset = clampedOffset(
                        CGSize(
                            width: offset.width + dragTranslation.width,
                            height: offset.height + dragTranslation.height
                        ),
                        fittedSize: size,
                        available: proxy.size,
                        scale: effectiveScale
                    )
                    Image(uiImage: image)
                        .resizable()
                        .scaledToFit()
                        .frame(width: size.width, height: size.height)
                        .scaleEffect(effectiveScale)
                        .offset(currentOffset)
                        .contentShape(Rectangle())
                        // Double-tap zooms; single-tap is swallowed so the backdrop
                        // behind the fitted image never treats it as a dismissal.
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
                                            fittedSize: size,
                                            available: proxy.size,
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
                                        fittedSize: size,
                                        available: proxy.size,
                                        scale: scale
                                    )
                                    dragTranslation = .zero
                                }
                        )
                        .accessibilityIdentifier("chat.image.viewer.image")
                        .accessibilityLabel(name.isEmpty ? "图片" : name)
                } else if isLoading {
                    VStack(spacing: 10) {
                        ProgressView()
                            .tint(.white)
                        Text("正在加载图片…")
                            .font(Theme.text(12.5))
                            .foregroundStyle(.white.opacity(0.8))
                    }
                    .accessibilityIdentifier("chat.image.viewer.loading")
                } else if error != nil || data != nil {
                    VStack(spacing: 12) {
                        Image(systemName: "photo.badge.exclamationmark")
                            .font(.system(size: 28))
                            .foregroundStyle(.white.opacity(0.75))
                        Text(error ?? "无法显示此图片")
                            .font(Theme.text(13))
                            .foregroundStyle(.white.opacity(0.85))
                            .multilineTextAlignment(.center)
                            .padding(.horizontal, 24)
                        if let onRetry {
                            Button("重试", action: onRetry)
                                .font(Theme.text(13, weight: .medium))
                                .foregroundStyle(.white)
                                .padding(.horizontal, 16)
                                .padding(.vertical, 7)
                                .background(Color.white.opacity(0.18), in: Capsule())
                                .accessibilityIdentifier("chat.image.viewer.retry")
                        }
                    }
                    .accessibilityIdentifier("chat.image.viewer.error")
                }
            }
            .overlay(alignment: .top) { topBar }
            .overlay(alignment: .bottom) {
                if showsCounter {
                    counterBar
                }
            }
        }
        .background(Color.black.ignoresSafeArea())
        .statusBarHidden(true)
        .onChange(of: data) { _, _ in
            scale = 1
            gestureScale = 1
            offset = .zero
            dragTranslation = .zero
        }
        .accessibilityElement(children: .contain)
        .accessibilityIdentifier("chat.image.viewer")
    }

    private var topBar: some View {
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

    private var counterBar: some View {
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

    private func fittedSize(_ imageSize: CGSize, in available: CGSize) -> CGSize {
        guard imageSize.width > 0, imageSize.height > 0 else { return available }
        let scale = min(available.width / imageSize.width, available.height / imageSize.height)
        return CGSize(width: imageSize.width * scale, height: imageSize.height * scale)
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

private struct ViewerBarBackground: View {
    enum Edge {
        case top
        case bottom
    }

    let edge: Edge

    var body: some View {
        ZStack {
            Rectangle()
                .fill(.ultraThinMaterial)

            LinearGradient(
                colors: edge == .top
                    ? [Color.black.opacity(0.42), Color.black.opacity(0.12)]
                    : [Color.black.opacity(0.12), Color.black.opacity(0.42)],
                startPoint: .top,
                endPoint: .bottom
            )
        }
        .environment(\.colorScheme, .dark)
        .ignoresSafeArea(edges: edge == .top ? .top : .bottom)
    }
}
