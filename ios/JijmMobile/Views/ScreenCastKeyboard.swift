import SwiftUI
import UIKit

struct ScreenCastKeyboard: View {
    let send: (ScreenCastInput) -> Void
    let onClose: () -> Void
    @State private var state = ScreenCastKeyState()

    var body: some View {
        ScreenCastKeyBar(state: state, key: { name, flags in
            send(ScreenCastInput(action: "key", key: name, modifiers: flags ?? state.consumeModifiers()))
        }, close: onClose)
        .overlay(alignment: .bottom) {
            ScreenCastTypingField(state: state, send: send)
                .frame(width: 1, height: 1)
                .opacity(0.02)
                .allowsHitTesting(false)
        }
    }
}

private struct ScreenCastTypingField: UIViewRepresentable {
    let state: ScreenCastKeyState
    let send: (ScreenCastInput) -> Void

    func makeCoordinator() -> Coordinator { Coordinator(state: state) }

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
        private let state: ScreenCastKeyState

        init(state: ScreenCastKeyState) { self.state = state }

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
            state.reset()
        }

        @objc func textChanged(_ field: UITextField) {
            guard active, field.markedTextRange == nil, let text = field.text, !text.isEmpty else { return }
            field.text = ""
            let modifiers = state.consumeModifiers()
            if modifiers & 13 != 0, text.utf8.count == 1 {
                send?(ScreenCastInput(action: "key", key: text.lowercased(), modifiers: modifiers))
            } else {
                let text = modifiers & 2 != 0 ? text.uppercased() : text
                send?(ScreenCastInput(action: "text", text: text))
            }
        }

        func textFieldShouldReturn(_ textField: UITextField) -> Bool {
            guard textField.markedTextRange == nil else { return false }
            key("enter")
            return false
        }

        func key(_ name: String, modifiers: UInt8? = nil) {
            guard active else { return }
            send?(ScreenCastInput(action: "key", key: name, modifiers: modifiers ?? state.consumeModifiers()))
        }
    }
}

@Observable
final class ScreenCastKeyState {
    private(set) var modifiers: UInt8 = 0

    func toggle(_ modifier: UInt8) { modifiers ^= modifier }

    func consumeModifiers() -> UInt8 {
        defer { if modifiers != 0 { modifiers = 0 } }
        return modifiers
    }

    func reset() {
        if modifiers != 0 { modifiers = 0 }
    }
}

struct ScreenCastKeyBar: View {
    let state: ScreenCastKeyState
    let key: (String, UInt8?) -> Void
    let close: () -> Void

    var body: some View {
        HStack(spacing: 8) {
            ScrollView(.horizontal) {
                HStack(spacing: 0) {
                    Button { key("esc", nil) } label: {
                        Text("Esc")
                            .frame(width: 44, height: 44)
                            .contentShape(Rectangle())
                    }
                    modifier("control", "Control", 1)
                    modifier("shift", "Shift", 2)
                    modifier("option", "Option", 4)
                    modifier("command", "Command", 8)
                    icon("delete.left", label: "退格") { key("backspace", nil) }
                }
                .padding(.horizontal, 4)
            }
            .scrollIndicators(.hidden)
            .fixedSize(horizontal: false, vertical: true)
            .jijmFloatingSurface(in: Capsule())

            HStack(spacing: 0) {
                ScreenCastDirectionStick(state: state, send: key)
                    .frame(width: 56, height: 44)
                icon("keyboard.chevron.compact.down", label: "收起键盘", action: close)
            }
            .padding(.trailing, 4)
            .jijmFloatingSurface(in: Capsule())
        }
        .buttonStyle(.plain)
        .font(.system(size: 15, weight: .semibold))
        .foregroundStyle(.primary)
        .frame(maxWidth: 700)
        .padding(.horizontal, 10)
        .frame(maxWidth: .infinity)
        .frame(height: 60)
        .jijmGlassGroup()
    }

    private func modifier(_ symbol: String, _ label: String, _ flag: UInt8) -> some View {
        let selected = state.modifiers & flag != 0
        return icon(symbol, label: label) { state.toggle(flag) }
            .background(selected ? Color.accentColor.opacity(0.14) : .clear, in: Circle())
            .foregroundStyle(selected ? Color.accentColor : .primary)
            .accessibilityAddTraits(selected ? .isSelected : [])
    }

    private func icon(_ symbol: String, label: String, action: @escaping () -> Void) -> some View {
        Button(action: action) {
            Image(systemName: symbol)
                .font(.system(size: 19, weight: .medium))
                .frame(width: 44, height: 44)
                .contentShape(Rectangle())
        }
        .accessibilityLabel(label)
    }
}

private struct ScreenCastDirectionStick: View {
    enum Direction: String, CaseIterable, Identifiable {
        case up, down, left, right
        var id: String { rawValue }
        var symbol: String { "arrow.\(rawValue)" }
        var name: String {
            switch self {
            case .up: "上"
            case .down: "下"
            case .left: "左"
            case .right: "右"
            }
        }
    }

    let state: ScreenCastKeyState
    let send: (String, UInt8?) -> Void
    @State private var offset = CGSize.zero
    @State private var direction: Direction?
    @State private var repetition: Task<Void, Never>?
    @State private var heldModifiers: UInt8?
    @GestureState private var touching = false

    var body: some View {
        Circle()
            .fill(Color.secondary.opacity(touching ? 0.13 : 0))
            .frame(width: 44, height: 44)
            .overlay {
                ZStack {
                    Image(systemName: "dpad")
                        .font(.system(size: 19, weight: .medium))
                        .foregroundStyle(.primary)
                        .opacity(direction == nil ? 1 : 0)
                    Circle()
                        .fill(direction == nil ? Color.secondary.opacity(0.35) : Color.accentColor)
                        .frame(width: 20, height: 20)
                        .overlay {
                            if let direction {
                                Image(systemName: direction.symbol)
                                    .font(.system(size: 10, weight: .semibold))
                                    .foregroundStyle(.white)
                            }
                        }
                        .offset(offset)
                        .opacity(direction == nil ? 0 : 1)
                        .allowsHitTesting(false)
                }
                .scaleEffect(touching ? 1.06 : 1)
                .animation(.snappy(duration: 0.14), value: touching)
                .animation(.snappy(duration: 0.12), value: direction)
            }
            .contentShape(Circle())
            .gesture(
                DragGesture(minimumDistance: 0)
                    .updating($touching) { _, active, _ in active = true }
                    .onChanged { update($0.location) }
                    .onEnded { _ in stop() }
            )
            .onChange(of: touching) { _, active in
                if !active { stop() }
            }
            .onDisappear { stop() }
            .accessibilityLabel("方向键")
            .accessibilityHint("按住后向任意方向滑动。轻扫一次移动一步，保持滑动方向可连续移动")
            .accessibilityAction(named: Text("上")) { send("up", nil) }
            .accessibilityAction(named: Text("下")) { send("down", nil) }
            .accessibilityAction(named: Text("左")) { send("left", nil) }
            .accessibilityAction(named: Text("右")) { send("right", nil) }
    }

    private func update(_ point: CGPoint) {
        let x = point.x - 22
        let y = point.y - 22
        let distance = hypot(x, y)
        let scale = distance > 0 ? min(1, 11 / distance) : 1
        offset = CGSize(width: x * scale, height: y * scale)
        let next: Direction? = distance < 6 ? nil
            : abs(x) > abs(y) ? (x < 0 ? .left : .right) : (y < 0 ? .up : .down)
        guard direction != next else { return }
        repetition?.cancel()
        direction = next
        guard let next else { return }
        Haptics.selection()
        let modifiers = heldModifiers ?? state.consumeModifiers()
        heldModifiers = modifiers
        send(next.rawValue, modifiers)
        repetition = Task { @MainActor in
            do {
                try await Task.sleep(for: .milliseconds(330))
                while !Task.isCancelled {
                    send(next.rawValue, modifiers)
                    try await Task.sleep(for: .milliseconds(95))
                }
            } catch is CancellationError {
                return
            } catch {
                return
            }
        }
    }

    private func stop() {
        repetition?.cancel()
        repetition = nil
        direction = nil
        offset = .zero
        heldModifiers = nil
    }
}
