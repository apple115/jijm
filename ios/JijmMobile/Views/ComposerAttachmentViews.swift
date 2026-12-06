import PhotosUI
import SwiftUI
import UIKit

/// The composer's photo-picker capsule. Both composers offer the same button,
/// the same four-picture ceiling and the same disabled look; only the
/// accessibility namespace changes (`chat.composer.attach` /
/// `bot.composer.attach`).
struct ComposerAttachButton: View {
    @Binding var selection: [PhotosPickerItem]
    let maxSelectionCount: Int
    let isEnabled: Bool
    let identifier: String
    var label: String = "添加图片"

    var body: some View {
        PhotosPicker(
            selection: $selection,
            maxSelectionCount: max(1, maxSelectionCount),
            matching: .images,
            photoLibrary: .shared()
        ) {
            Image(systemName: "plus")
                .font(.system(size: 16, weight: .regular))
                .foregroundStyle(isEnabled ? Theme.muted : Theme.faint)
                .frame(width: 36, height: 36)
                .jijmThreadChromeSurface(in: Circle(), fillOpacity: 0.63, shadowOpacity: 0.105, interactive: isEnabled)
                .frame(width: 44, height: 44)
                .contentShape(Rectangle())
        }
        .disabled(!isEnabled)
        .accessibilityIdentifier(identifier)
        .accessibilityLabel(label)
    }
}

/// Ready thumbnails plus one quiet spinner per pick still being decoded. It
/// scrolls horizontally so four 44 pt tiles never squeeze the text field.
struct ComposerAttachmentStrip: View {
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    let attachments: [ComposerImage.Attachment]
    let preparingCount: Int
    let error: String?
    var showsThumbnails: Bool = true
    /// `chat.composer.attachment` or `bot.composer.attachment`.
    let idPrefix: String
    let onRemove: (String) -> Void
    var onOpen: ((ComposerImage.Attachment, ImageZoomSource) -> Void)? = nil

    var body: some View {
        VStack(alignment: .leading, spacing: 5) {
            if showsThumbnails {
                ScrollView(.horizontal, showsIndicators: false) {
                    HStack(spacing: 7) {
                        ForEach(Array(attachments.enumerated()), id: \.element.id) { index, attachment in
                            ComposerAttachmentThumbnail(
                                attachment: attachment,
                                index: index,
                                idPrefix: idPrefix,
                                onOpen: onOpen.map { open in
                                    { source in open(attachment, source) }
                                },
                                onRemove: { onRemove(attachment.id) }
                            )
                            .transition(ListExitMotion.chipTransition(reduceMotion: reduceMotion))
                        }

                        ForEach(0..<preparingCount, id: \.self) { _ in
                            ZStack {
                                RoundedRectangle(cornerRadius: 8, style: .continuous)
                                    .fill(Theme.raise)

                                ProgressView()
                                    .controlSize(.mini)
                                    .tint(Theme.muted)
                            }
                            .frame(width: 44, height: 44)
                            .overlay {
                                RoundedRectangle(cornerRadius: 8, style: .continuous)
                                    .strokeBorder(Theme.line, lineWidth: 0.5)
                            }
                            .accessibilityIdentifier("\(idPrefix).loading")
                            .accessibilityLabel("正在处理图片")
                        }
                    }
                }
            }

            if let error {
                HStack(spacing: 4) {
                    Image(systemName: "exclamationmark.circle")
                        .font(.system(size: 10))

                    Text(error)
                        .font(Theme.text(11))
                        .lineLimit(2)
                }
                .foregroundStyle(Theme.danger)
                .accessibilityElement(children: .combine)
                .accessibilityIdentifier("\(idPrefix).error")
                .accessibilityLabel(error)
            }
        }
    }
}

private struct ComposerAttachmentThumbnail: View {
    let attachment: ComposerImage.Attachment
    let index: Int
    let idPrefix: String
    let onOpen: ((ImageZoomSource) -> Void)?
    let onRemove: () -> Void

    @State private var zoomSource = ImageZoomSource()

    var body: some View {
        ZStack(alignment: .topTrailing) {
            picture
            removeButton
        }
        .frame(width: 44, height: 44)
        .onGeometryChange(for: CGRect.self) { proxy in
            proxy.frame(in: .global)
        } action: { rect in
            zoomSource.rect = rect
        }
    }

    @ViewBuilder
    private var picture: some View {
        let content = Group {
            if let ui = UIImage(data: attachment.data) {
                Image(uiImage: ui)
                    .resizable()
                    .scaledToFill()
                    .frame(width: 44, height: 44)
                    .clipShape(RoundedRectangle(cornerRadius: 8, style: .continuous))
            } else {
                RoundedRectangle(cornerRadius: 8, style: .continuous)
                    .fill(Theme.raise)
                    .frame(width: 44, height: 44)
            }
        }
        .overlay {
            RoundedRectangle(cornerRadius: 8, style: .continuous)
                .strokeBorder(Theme.lineStrong, lineWidth: 0.5)
        }

        if let onOpen {
            Button {
                onOpen(zoomSource)
            } label: {
                content
            }
            .buttonStyle(.plain)
            .accessibilityIdentifier("\(idPrefix).\(index)")
            .accessibilityLabel(attachment.name)
        } else {
            content
                .accessibilityIdentifier("\(idPrefix).\(index)")
                .accessibilityLabel(attachment.name)
        }
    }

    private var removeButton: some View {
        Button(action: onRemove) {
            Image(systemName: "xmark")
                .font(.system(size: 8, weight: .bold))
                .foregroundStyle(.white)
                .frame(width: 16, height: 16)
                .background(Color.black.opacity(0.62), in: Circle())
                .overlay {
                    Circle().strokeBorder(Color.white.opacity(0.45), lineWidth: 0.5)
                }
                .frame(width: 24, height: 24, alignment: .topTrailing)
                .contentShape(Rectangle())
                .frame(width: 44, height: 44, alignment: .topTrailing)
        }
        .buttonStyle(.plain)
        .offset(x: 2, y: -2)
        .accessibilityIdentifier("\(idPrefix).remove.\(index)")
        .accessibilityLabel("移除图片 \(index + 1)")
    }
}
