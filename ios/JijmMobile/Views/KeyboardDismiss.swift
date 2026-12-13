import SwiftUI
import UIKit

/// One place for leaving the keyboard. No extra bar is drawn over the
/// keyboard: tapping the conversation says the person wants to read history,
/// so that tap dismisses the keyboard and keeps the tab bar reachable again.
enum KeyboardDismiss {
    /// Resigns whatever responder owns the keyboard. A screen with a
    /// `@FocusState` binding sees the value flip by itself when the responder
    /// goes away, so callers do not need to clear their own binding first.
    static func resign() {
        UIApplication.shared.sendAction(
            #selector(UIResponder.resignFirstResponder),
            to: nil,
            from: nil,
            for: nil
        )
    }
}

/// A blank-area tap target that lives *behind* content. Rows, links, buttons
/// and images drawn above it are hit first and keep their own taps; only the
/// gaps the content leaves empty reach this catcher.
struct KeyboardBlankTapCatcher: View {
    var body: some View {
        Color.clear
            .contentShape(Rectangle())
            .onTapGesture { KeyboardDismiss.resign() }
            .accessibilityHidden(true)
    }
}

// MarkdownView opens links in touchesEnded. A SwiftUI TapGesture on the
// thread cancels that touch even when installed as a simultaneous gesture.
private struct KeyboardDismissTap: UIGestureRecognizerRepresentable {
    let onTap: () -> Void

    final class Coordinator: NSObject, UIGestureRecognizerDelegate {
        func gestureRecognizer(
            _ gestureRecognizer: UIGestureRecognizer,
            shouldRecognizeSimultaneouslyWith otherGestureRecognizer: UIGestureRecognizer
        ) -> Bool { true }
    }

    func makeCoordinator(converter: CoordinateSpaceConverter) -> Coordinator { Coordinator() }

    func makeUIGestureRecognizer(context: Context) -> UITapGestureRecognizer {
        let tap = UITapGestureRecognizer()
        tap.delegate = context.coordinator
        tap.cancelsTouchesInView = false
        return tap
    }

    func handleUIGestureRecognizerAction(_ recognizer: UITapGestureRecognizer, context: Context) {
        KeyboardDismiss.resign()
        onTap()
    }
}

extension View {
    func jijmObserveKeyboard(isVisible: Binding<Bool>) -> some View {
        onReceive(NotificationCenter.default.publisher(for: UIResponder.keyboardWillShowNotification)) { _ in
            isVisible.wrappedValue = true
        }
        .onReceive(NotificationCenter.default.publisher(for: UIResponder.keyboardDidHideNotification)) { _ in
            isVisible.wrappedValue = false
        }
        .onDisappear { isVisible.wrappedValue = false }
    }

    /// Dismisses the keyboard when a tap lands anywhere in this view, without
    /// taking the tap from what is drawn inside it: links, buttons and
    /// pictures still receive the same tap, and the keyboard leaves as well.
    /// Use it on a conversation or history area, where a tap means the person
    /// wants to read rather than type.
    func jijmDismissKeyboardOnTap(onTap: @escaping () -> Void = {}) -> some View {
        gesture(KeyboardDismissTap(onTap: onTap))
    }

    /// Dismisses the keyboard when a tap lands on this view's blank areas.
    /// Apply it to lists whose rows keep their own taps, never to a whole
    /// page that has its own tap gestures (the screen-cast canvas, the terminal).
    func jijmDismissKeyboardOnBlankTap() -> some View {
        background { KeyboardBlankTapCatcher() }
    }
}
