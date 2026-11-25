import SwiftUI
import UIKit

struct MessageCopyAction: ViewModifier {
    let text: String

    @ViewBuilder
    func body(content: Content) -> some View {
        if text.isEmpty {
            content
        } else {
            content
                .accessibilityAction(named: Text("复制整条"), copy)
        }
    }

    private func copy() {
        UIPasteboard.general.string = text
        UINotificationFeedbackGenerator().notificationOccurred(.success)
    }
}

extension View {
    func messageCopyAction(text: String) -> some View {
        modifier(MessageCopyAction(text: text))
    }
}
