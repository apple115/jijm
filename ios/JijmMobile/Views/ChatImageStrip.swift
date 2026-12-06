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
    /// The tile radius that matches the bubble's radius less its inset.
    var cornerRadius: CGFloat = 10
    /// The bubble's tight corner, when the strip is the bubble's last content.
    var tailCorner: ChatImageTailCorner? = nil
    /// Nil draws plain pictures with no viewer behind them.
    var onOpen: ((ChatImageRefPayload, ImageZoomSource) -> Void)?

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
                corners: corners(at: 0),
                onTap: tap(image)
            )
        } else if images.count == 2 {
            HStack(alignment: .top, spacing: spacing) {
                ForEach(images.indices, id: \.self) { index in
                    ChatImageTile(
                        chatID: chatID,
                        itemID: itemID,
                        image: images[index],
                        idPrefix: idPrefix,
                        maxWidth: (maxWidth - spacing) / 2,
                        maxHeight: 150,
                        placeholderWidth: nil,
                        placeholderHeight: 120,
                        corners: corners(at: index),
                        onTap: tap(images[index])
                    )
                }
            }
            .frame(maxWidth: maxWidth, alignment: .leading)
        } else if images.count > 2 {
            LazyVGrid(columns: [
                GridItem(.flexible(), spacing: spacing),
                GridItem(.flexible(), spacing: spacing)
            ], spacing: spacing) {
                ForEach(images.indices, id: \.self) { index in
                    ChatImageTile(
                        chatID: chatID,
                        itemID: itemID,
                        image: images[index],
                        idPrefix: idPrefix,
                        maxWidth: .infinity,
                        maxHeight: 120,
                        placeholderWidth: nil,
                        placeholderHeight: 100,
                        corners: corners(at: index),
                        onTap: tap(images[index])
                    )
                }
            }
            .frame(maxWidth: maxWidth)
        }
    }

    private func corners(at index: Int) -> ChatImageCorners {
        var corners = ChatImageCorners(
            topLeading: cornerRadius,
            topTrailing: cornerRadius,
            bottomLeading: cornerRadius,
            bottomTrailing: cornerRadius
        )
        guard let tailCorner, ownsTailCorner(at: index) else { return corners }
        switch tailCorner {
        case .bottomLeading: corners.bottomLeading = 0
        case .bottomTrailing: corners.bottomTrailing = 0
        }
        return corners
    }

    private func ownsTailCorner(at index: Int) -> Bool {
        guard let tailCorner else { return false }
        let count = images.count
        if count == 1 { return true }
        switch tailCorner {
        case .bottomLeading:
            return index == (count.isMultiple(of: 2) ? count - 2 : count - 1)
        case .bottomTrailing:
            return count.isMultiple(of: 2) && index == count - 1
        }
    }

    private func tap(_ image: ChatImageRefPayload) -> ((ImageZoomSource) -> Void)? {
        guard let onOpen else { return nil }
        return { onOpen(image, $0) }
    }
}

enum ChatImageTailCorner {
    case bottomLeading
    case bottomTrailing
}

struct ChatImageCorners {
    var topLeading: CGFloat
    var topTrailing: CGFloat
    var bottomLeading: CGFloat
    var bottomTrailing: CGFloat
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
    let corners: ChatImageCorners
    /// Nil keeps the picture inert; there is no viewer on this surface.
    let onTap: ((ImageZoomSource) -> Void)?

    @State private var zoomSource = ImageZoomSource()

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
                    Button { onTap(zoomSource) } label: {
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
        .onGeometryChange(for: CGRect.self) { proxy in
            proxy.frame(in: .global)
        } action: { rect in
            zoomSource.rect = rect
        }
        .accessibilityIdentifier("\(idPrefix)\(itemID).\(image.index)")
        .accessibilityLabel(image.name.isEmpty ? "图片" : image.name)
        .accessibilityValue(loadState)
    }

    private var shape: UnevenRoundedRectangle {
        UnevenRoundedRectangle(
            topLeadingRadius: corners.topLeading,
            bottomLeadingRadius: corners.bottomLeading,
            bottomTrailingRadius: corners.bottomTrailing,
            topTrailingRadius: corners.topTrailing,
            style: .continuous
        )
    }

    private func thumbnail(_ picture: UIImage) -> some View {
        Image(uiImage: picture)
            .resizable()
            .scaledToFit()
            .frame(maxWidth: maxWidth, maxHeight: maxHeight)
            .clipShape(shape)
            .contentShape(shape)
    }

    private var placeholder: some View {
        ZStack {
            shape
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
            shape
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
    let data: Data?
    let source: ImageZoomSource
    let cornerRadius: CGFloat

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

    @State private var resetToken = 0

    private var image: UIImage? {
        data.flatMap(UIImage.init(data:))
    }

    private var showsCounter: Bool {
        count > 1 && position >= 1 && position <= count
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
                    ZoomablePicture(
                        image: image,
                        fittedSize: imageViewerFittedSize(image.size, in: available),
                        containerSize: proxy.size,
                        accessibilityName: name,
                        resetToken: resetToken
                    )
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
            .overlay(alignment: .top) {
                ViewerTopBar(name: name, onClose: onClose)
            }
            .overlay(alignment: .bottom) {
                if showsCounter {
                    ViewerCounterBar(position: position, count: count)
                }
            }
        }
        .background(Color.black.ignoresSafeArea())
        .statusBarHidden(true)
        .onChange(of: data) { _, _ in
            resetToken += 1
        }
        .accessibilityElement(children: .contain)
        .accessibilityIdentifier("chat.image.viewer")
    }
}

struct ViewerBarBackground: View {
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
