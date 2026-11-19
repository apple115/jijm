import SwiftUI
import UIKit

/// The conversation bubble's long-press copy action.
///
/// The action writes the message's original Markdown — never the rendered
/// text — so code fences, Mermaid sources and links paste back unchanged. A
/// picture-only bubble has no text and therefore no menu. VoiceOver reaches
/// the same action through its Actions rotor, so copying never requires a
/// long press.
struct MessageCopyMenu: ViewModifier {
    let text: String

    @ViewBuilder
    func body(content: Content) -> some View {
        if text.isEmpty {
            content
        } else {
            content
                // Without an explicit shape the transparent parts of a bubble
                // would not start the long press.
                .contentShape(Rectangle())
                .contextMenu {
                    Button(action: copy) {
                        Label("复制", systemImage: "doc.on.doc")
                    }
                }
                .accessibilityAction(named: Text("复制"), copy)
        }
    }

    private func copy() {
        UIPasteboard.general.string = text
        UINotificationFeedbackGenerator().notificationOccurred(.success)
    }
}

extension View {
    /// Adds 复制 to a bubble's long-press menu when it has text to copy.
    func messageCopyMenu(text: String) -> some View {
        modifier(MessageCopyMenu(text: text))
    }
}
