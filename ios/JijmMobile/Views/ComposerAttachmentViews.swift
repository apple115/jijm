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
            Image(systemName: "photo.badge.plus")
                .font(.system(size: 15, weight: .medium))
                .foregroundStyle(isEnabled ? Theme.muted : Theme.faint)
                .frame(width: 30, height: 30)
                .background(Theme.raise, in: Circle())
                .overlay {
                    Circle().strokeBorder(Theme.lineStrong, lineWidth: 0.5)
                }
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
    let attachments: [ComposerImage.Attachment]
    let preparingCount: Int
    let error: String?
    /// `chat.composer.attachment` or `bot.composer.attachment`.
    let idPrefix: String
    let onRemove: (String) -> Void

    var body: some View {
        VStack(alignment: .leading, spacing: 5) {
            ScrollView(.horizontal, showsIndicators: false) {
                HStack(spacing: 7) {
                    ForEach(Array(attachments.enumerated()), id: \.element.id) { index, attachment in
                        thumbnail(attachment, index: index)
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

    private func thumbnail(
        _ attachment: ComposerImage.Attachment,
        index: Int
    ) -> some View {
        ZStack(alignment: .topTrailing) {
            Group {
                if let picture = UIImage(data: attachment.data) {
                    Image(uiImage: picture)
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
            .accessibilityIdentifier("\(idPrefix).\(index)")
            .accessibilityLabel(attachment.name)

            Button {
                onRemove(attachment.id)
            } label: {
                Image(systemName: "xmark")
                    .font(.system(size: 8, weight: .bold))
                    .foregroundStyle(.white)
                    .frame(width: 16, height: 16)
                    .background(Color.black.opacity(0.62), in: Circle())
                    .overlay {
                        Circle().strokeBorder(Color.white.opacity(0.45), lineWidth: 0.5)
                    }
                    // Visual stays 16 pt; the tappable area meets 44 pt.
                    .frame(width: 44, height: 44, alignment: .topTrailing)
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .offset(x: 2, y: -2)
            .accessibilityIdentifier("\(idPrefix).remove.\(index)")
            .accessibilityLabel("移除图片 \(index + 1)")
        }
        .frame(width: 44, height: 44)
    }
}
