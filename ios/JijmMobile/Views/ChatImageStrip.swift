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

    /// States what is on screen, so a test can separate a decoded picture from
    /// its placeholder without reading pixels.
    private var loadState: String {
        if picture != nil { return "已加载" }
        return isLoading ? "加载中" : "占位"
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
