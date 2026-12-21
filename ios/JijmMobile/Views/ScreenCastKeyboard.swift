import SwiftUI
import UIKit

struct ScreenCastKeyboard: View {
    let send: (ScreenCastInput) -> Void

    var body: some View {
        ScreenCastTypingField(send: send)
            .frame(width: 1, height: 1)
            .opacity(0.02)
    }
}

private struct ScreenCastTypingField: UIViewRepresentable {
    let send: (ScreenCastInput) -> Void

    func makeCoordinator() -> Coordinator { Coordinator() }

    func makeUIView(context: Context) -> Field {
        let field = Field()
        let coordinator = context.coordinator
        field.delegate = coordinator
        field.addTarget(coordinator, action: #selector(Coordinator.textChanged(_:)), for: .editingChanged)
        field.onDelete = { [weak coordinator] in coordinator?.key("backspace") }
        field.autocorrectionType = .no
        field.autocapitalizationType = .none
        field.spellCheckingType = .no
        field.smartQuotesType = .no
        field.smartDashesType = .no
        field.accessibilityLabel = "输入到 Mac"
        field.inputAssistantItem.leadingBarButtonGroups = []
        field.inputAssistantItem.trailingBarButtonGroups = []
        field.onAttached = { [weak coordinator, weak field] in
            guard let field else { return }
            coordinator?.updateFocus(field)
        }
        return field
    }

    func updateUIView(_ field: Field, context: Context) {
        let coordinator = context.coordinator
        coordinator.active = true
        field.acceptsInput = true
        coordinator.send = send
        coordinator.updateFocus(field)
    }

    static func dismantleUIView(_ field: Field, coordinator: Coordinator) {
        coordinator.active = false
        field.acceptsInput = false
        coordinator.dismiss(field)
    }

    final class Field: UITextField {
        var onDelete: (() -> Void)?
        var onAttached: (() -> Void)?
        var acceptsInput = false

        override var canBecomeFirstResponder: Bool { acceptsInput && super.canBecomeFirstResponder }

        override func didMoveToWindow() {
            super.didMoveToWindow()
            if window != nil { onAttached?() }
        }

        override func deleteBackward() {
            if markedTextRange == nil, text?.isEmpty != false {
                onDelete?()
            } else {
                super.deleteBackward()
            }
        }
    }

    final class Coordinator: NSObject, UITextFieldDelegate {
        var active = false
        var send: ((ScreenCastInput) -> Void)?

        func updateFocus(_ field: Field) {
            if !active {
                dismiss(field)
            } else if !field.isFirstResponder, field.window != nil {
                // SwiftUI may be in the middle of laying out the safe area.
                DispatchQueue.main.async { [weak self, weak field] in
                    guard let self, self.active, let field, field.window != nil, !field.isFirstResponder else { return }
                    field.becomeFirstResponder()
                }
            }
        }

        func dismiss(_ field: Field) {
            if field.isFirstResponder { field.resignFirstResponder() }
            if field.text?.isEmpty == false { field.text = "" }
        }

        @objc func textChanged(_ field: UITextField) {
            guard active, field.markedTextRange == nil, let text = field.text, !text.isEmpty else { return }
            field.text = ""
            send?(ScreenCastInput(action: "text", text: text))
        }

        func textFieldShouldReturn(_ textField: UITextField) -> Bool {
            guard textField.markedTextRange == nil else { return false }
            key("enter")
            return false
        }

        func key(_ name: String) {
            guard active else { return }
            send?(ScreenCastInput(action: "key", key: name))
        }
    }
}
