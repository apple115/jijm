import Combine
import SwiftUI
import UIKit

/// Shared mobile terminal accessory bar rendered directly above the software
/// keyboard (or at the bottom edge when collapsed). Sends keys straight into
/// SwiftTerm in VT mode so DECCKM cursor mode, Ctrl/Alt modifiers, and FIFO
/// ordering work naturally; falls back to named-key RPCs only in plain-text
/// fallback mode.
struct TerminalAccessoryBar: View {
    let controller: VTerminalController
    let enabled: Bool
    let keyboardVisible: Bool
    let draftOpen: Bool
    let isPlainTextFallback: Bool
    let accessibilityPrefix: String
    let onToggleDraft: () -> Void
    var onFallbackKey: ((String) -> Void)? = nil
    var onModeNotice: ((String) -> Void)? = nil

    private struct KeyItem: Identifiable {
        let id: String
        let label: String
        let accessibilityLabel: String
        let action: TerminalActionKey
        let fallbackKey: String?
        let repeatable: Bool
        let minWidth: CGFloat

        init(
            id: String,
            label: String,
            accessibilityLabel: String,
            action: TerminalActionKey,
            fallbackKey: String? = nil,
            repeatable: Bool = false,
            minWidth: CGFloat = 38
        ) {
            self.id = id
            self.label = label
            self.accessibilityLabel = accessibilityLabel
            self.action = action
            self.fallbackKey = fallbackKey
            self.repeatable = repeatable
            self.minWidth = minWidth
        }
    }

    private static let leadingKeys: [KeyItem] = [
        KeyItem(id: "esc", label: "Esc", accessibilityLabel: "Esc 键", action: .esc, fallbackKey: "esc", minWidth: 40),
        KeyItem(id: "tab", label: "Tab", accessibilityLabel: "Tab 键", action: .tab, fallbackKey: "tab", minWidth: 40),
        KeyItem(id: "shift-tab", label: "⇧Tab", accessibilityLabel: "Shift+Tab 键", action: .shiftTab, minWidth: 46),
    ]

    private static let trailingKeys: [KeyItem] = [
        KeyItem(id: "ctrl-c", label: "⌃C", accessibilityLabel: "Ctrl+C", action: .ctrlC, fallbackKey: "ctrl+c"),
        KeyItem(id: "up", label: "↑", accessibilityLabel: "上方向键", action: .up, fallbackKey: "up", repeatable: true, minWidth: 34),
        KeyItem(id: "down", label: "↓", accessibilityLabel: "下方向键", action: .down, fallbackKey: "down", repeatable: true, minWidth: 34),
        KeyItem(id: "left", label: "←", accessibilityLabel: "左方向键", action: .left, fallbackKey: "left", repeatable: true, minWidth: 34),
        KeyItem(id: "right", label: "→", accessibilityLabel: "右方向键", action: .right, fallbackKey: "right", repeatable: true, minWidth: 34),
        KeyItem(id: "slash", label: "/", accessibilityLabel: "斜杠", action: .text("/"), minWidth: 32),
        KeyItem(id: "dash", label: "-", accessibilityLabel: "连字符", action: .text("-"), minWidth: 32),
        KeyItem(id: "pipe", label: "|", accessibilityLabel: "管道符", action: .text("|"), minWidth: 32),
        KeyItem(id: "tilde", label: "~", accessibilityLabel: "波浪号", action: .text("~"), minWidth: 32),
        KeyItem(id: "underscore", label: "_", accessibilityLabel: "下划线", action: .text("_"), minWidth: 32),
        KeyItem(id: "backtick", label: "`", accessibilityLabel: "反引号", action: .text("`"), minWidth: 32),
        KeyItem(id: "ctrl-d", label: "⌃D", accessibilityLabel: "Ctrl+D", action: .ctrlD, fallbackKey: "ctrl+d"),
        KeyItem(id: "ctrl-l", label: "⌃L", accessibilityLabel: "Ctrl+L 清屏", action: .ctrlL, fallbackKey: "ctrl+l"),
        KeyItem(id: "ctrl-z", label: "⌃Z", accessibilityLabel: "Ctrl+Z", action: .ctrlZ, fallbackKey: "ctrl+z"),
        KeyItem(id: "home", label: "Home", accessibilityLabel: "Home 键", action: .home, minWidth: 46),
        KeyItem(id: "end", label: "End", accessibilityLabel: "End 键", action: .end, minWidth: 42),
        KeyItem(id: "pgup", label: "PgUp", accessibilityLabel: "向上翻页", action: .pageUp, minWidth: 46),
        KeyItem(id: "pgdn", label: "PgDn", accessibilityLabel: "向下翻页", action: .pageDown, minWidth: 46),
        KeyItem(id: "enter", label: "⏎", accessibilityLabel: "回车", action: .enter, fallbackKey: "enter", minWidth: 36),
    ]

    var body: some View {
        HStack(spacing: 0) {
            ScrollView(.horizontal, showsIndicators: false) {
                HStack(spacing: 6) {
                    ForEach(Self.leadingKeys) { item in
                        keyChip(item)
                    }

                    modifierChip(
                        id: "ctrl",
                        label: "Ctrl",
                        accessibilityLabel: "Ctrl 修饰键",
                        active: controller.controlModifier
                    ) {
                        controller.toggleControl()
                    }

                    modifierChip(
                        id: "alt",
                        label: "Alt",
                        accessibilityLabel: "Alt/Meta 修饰键",
                        active: controller.metaModifier
                    ) {
                        controller.toggleMeta()
                    }

                    ForEach(Self.trailingKeys) { item in
                        keyChip(item)
                    }
                }
                .padding(.horizontal, 10)
                .padding(.vertical, 6)
            }

            Rectangle()
                .fill(Theme.terminalHeaderLine)
                .frame(width: 0.5, height: 26)

            utilityCluster
                .padding(.horizontal, 6)
        }
        .frame(height: 44)
        .background(Theme.terminalBackground)
    }

    @ViewBuilder
    private func keyChip(_ item: KeyItem) -> some View {
        let chipEnabled = enabled && (!isPlainTextFallback || item.fallbackKey != nil)
        if item.repeatable {
            RepeatableTerminalKeyButton(
                label: item.label,
                minWidth: item.minWidth,
                enabled: chipEnabled
            ) {
                triggerKey(item)
            }
            .accessibilityIdentifier("\(accessibilityPrefix).key.\(item.id)")
            .accessibilityLabel(item.accessibilityLabel)
        } else {
            Button {
                triggerKey(item)
            } label: {
                TerminalKeyLabel(label: item.label, minWidth: item.minWidth, active: false)
            }
            .buttonStyle(.plain)
            .disabled(!chipEnabled)
            .opacity(chipEnabled ? 1 : 0.35)
            .accessibilityIdentifier("\(accessibilityPrefix).key.\(item.id)")
            .accessibilityLabel(item.accessibilityLabel)
        }
    }

    private func modifierChip(
        id: String,
        label: String,
        accessibilityLabel: String,
        active: Bool,
        action: @escaping () -> Void
    ) -> some View {
        let chipEnabled = enabled && !isPlainTextFallback
        return Button {
            playHaptic(.light)
            action()
        } label: {
            TerminalKeyLabel(label: label, minWidth: 40, active: active)
        }
        .buttonStyle(.plain)
        .disabled(!chipEnabled)
        .opacity(chipEnabled ? 1 : 0.35)
        .accessibilityIdentifier("\(accessibilityPrefix).key.\(id)")
        .accessibilityLabel(accessibilityLabel)
        .accessibilityAddTraits(active ? .isSelected : [])
    }

    private var utilityCluster: some View {
        HStack(spacing: 4) {
            utilityButton(
                systemName: "doc.on.clipboard",
                identifier: "\(accessibilityPrefix).tool.paste",
                label: "粘贴",
                active: false,
                disabled: !enabled || isPlainTextFallback
            ) {
                controller.pasteFromClipboard()
            }

            utilityButton(
                systemName: controller.allowMouseReporting ? "hand.tap" : "text.cursor",
                identifier: "\(accessibilityPrefix).tool.mouse",
                label: controller.allowMouseReporting ? "切换为滚动/选择模式" : "切换为终端鼠标模式",
                active: !controller.allowMouseReporting,
                disabled: isPlainTextFallback
            ) {
                controller.toggleMouseReporting()
                onModeNotice?(controller.allowMouseReporting ? "终端鼠标模式" : "滚动 / 选择模式")
            }

            utilityButton(
                systemName: draftOpen ? "text.bubble.fill" : "text.bubble",
                identifier: "\(accessibilityPrefix).tool.draft",
                label: draftOpen ? "收起命令草稿栏" : "展开命令草稿栏",
                active: draftOpen,
                disabled: false
            ) {
                onToggleDraft()
            }

            if !isPlainTextFallback {
                utilityButton(
                    systemName: keyboardVisible ? "keyboard.chevron.compact.down" : "keyboard",
                    identifier: "\(accessibilityPrefix).tool.keyboard",
                    label: keyboardVisible ? "收起键盘" : "显示键盘",
                    active: false,
                    disabled: !enabled
                ) {
                    if keyboardVisible {
                        controller.dismissKeyboard()
                        KeyboardDismiss.resign()
                    } else {
                        controller.focusKeyboard()
                    }
                }
            }
        }
    }

    private func utilityButton(
        systemName: String,
        identifier: String,
        label: String,
        active: Bool,
        disabled: Bool,
        action: @escaping () -> Void
    ) -> some View {
        Button {
            playHaptic(.light)
            action()
        } label: {
            Image(systemName: systemName)
                .font(.system(size: 14, weight: .medium))
                .foregroundStyle(active ? Theme.terminalAccent : Theme.terminalText)
                .frame(width: 34, height: 32)
                .background(
                    active ? Theme.terminalAccent.opacity(0.18) : Theme.terminalHeaderLine.opacity(0.75),
                    in: RoundedRectangle(cornerRadius: 7, style: .continuous)
                )
                .overlay {
                    RoundedRectangle(cornerRadius: 7, style: .continuous)
                        .strokeBorder(
                            active ? Theme.terminalAccent.opacity(0.6) : Theme.terminalDim.opacity(0.22),
                            lineWidth: 0.5
                        )
                }
                .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .disabled(disabled)
        .opacity(disabled ? 0.35 : 1)
        .accessibilityIdentifier(identifier)
        .accessibilityLabel(label)
    }

    private func triggerKey(_ item: KeyItem) {
        playHaptic(.light)
        if isPlainTextFallback {
            if let fallbackKey = item.fallbackKey {
                onFallbackKey?(fallbackKey)
            }
            return
        }
        controller.sendKey(item.action)
    }

    private func playHaptic(_ style: UIImpactFeedbackGenerator.FeedbackStyle) {
        UIImpactFeedbackGenerator(style: style).impactOccurred(intensity: 0.65)
    }
}

private struct TerminalKeyLabel: View {
    let label: String
    let minWidth: CGFloat
    let active: Bool

    var body: some View {
        Text(label)
            .font(Theme.mono(12, weight: .medium))
            .foregroundStyle(active ? Theme.terminalAccent : Theme.terminalText)
            .padding(.horizontal, 8)
            .frame(minWidth: minWidth, minHeight: 32, maxHeight: 32)
            .background(
                active ? Theme.terminalAccent.opacity(0.18) : Theme.terminalHeaderLine,
                in: RoundedRectangle(cornerRadius: 7, style: .continuous)
            )
            .overlay {
                RoundedRectangle(cornerRadius: 7, style: .continuous)
                    .strokeBorder(
                        active ? Theme.terminalAccent.opacity(0.6) : Theme.terminalDim.opacity(0.25),
                        lineWidth: 0.5
                    )
            }
            .contentShape(Rectangle())
    }
}

private struct RepeatableTerminalKeyButton: View {
    let label: String
    let minWidth: CGFloat
    let enabled: Bool
    let onTrigger: () -> Void

    @State private var repeatTask: Task<Void, Never>?
    @State private var didRepeat = false

    var body: some View {
        Button {
            if didRepeat {
                didRepeat = false
                return
            }
            onTrigger()
        } label: {
            TerminalKeyLabel(label: label, minWidth: minWidth, active: false)
        }
        .buttonStyle(PressTrackingButtonStyle { pressing in
            if pressing {
                startRepeat()
            } else {
                stopRepeat()
            }
        })
        .disabled(!enabled)
        .opacity(enabled ? 1 : 0.35)
        .onChange(of: enabled) { _, isEnabled in
            if !isEnabled {
                stopRepeat()
            }
        }
        .onDisappear {
            stopRepeat()
        }
    }

    private func startRepeat() {
        stopRepeat()
        didRepeat = false
        repeatTask = Task { @MainActor in
            try? await Task.sleep(nanoseconds: 400_000_000)
            guard !Task.isCancelled, enabled else { return }
            didRepeat = true
            onTrigger()
            while !Task.isCancelled, enabled {
                try? await Task.sleep(nanoseconds: 85_000_000)
                guard !Task.isCancelled, enabled else { break }
                onTrigger()
            }
        }
    }

    private func stopRepeat() {
        repeatTask?.cancel()
        repeatTask = nil
    }
}

private struct PressTrackingButtonStyle: ButtonStyle {
    let onPressChange: (Bool) -> Void

    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .scaleEffect(configuration.isPressed ? 0.94 : 1.0)
            .opacity(configuration.isPressed ? 0.8 : 1.0)
            .onChange(of: configuration.isPressed) { _, pressing in
                onPressChange(pressing)
            }
    }
}

/// Optional bottom bar for composing Chinese text, dictation, or multiline
/// prompts before committing to the terminal. Hidden by default in VT mode so
/// the terminal keeps full vertical space, and always shown in plain-text fallback.
struct TerminalDraftComposerBar: View {
    @Binding var text: String
    let enabled: Bool
    let isSending: Bool
    let showCloseButton: Bool
    let fieldIdentifier: String
    let sendIdentifier: String
    let onSubmit: () -> Void
    let onClose: () -> Void

    private var canSubmit: Bool {
        enabled && !isSending && !text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
    }

    var body: some View {
        HStack(spacing: 8) {
            if showCloseButton {
                Button(action: onClose) {
                    Image(systemName: "chevron.down")
                        .font(.system(size: 13, weight: .semibold))
                        .foregroundStyle(Theme.terminalDim)
                        .frame(width: 30, height: 34)
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityLabel("收起命令草稿栏")
            }

            TextField("输入命令、中文或长文本…", text: $text)
                .font(Theme.mono(13))
                .foregroundStyle(Theme.terminalText)
                .tint(Theme.terminalAccent)
                .textFieldStyle(.plain)
                .textInputAutocapitalization(.never)
                .autocorrectionDisabled()
                .submitLabel(.send)
                .onSubmit {
                    if canSubmit {
                        onSubmit()
                    }
                }
                .disabled(!enabled)
                .padding(.horizontal, 10)
                .frame(height: 36)
                .background(Theme.terminalHeaderLine, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
                .overlay {
                    RoundedRectangle(cornerRadius: 8, style: .continuous)
                        .strokeBorder(Theme.terminalDim.opacity(0.25), lineWidth: 0.5)
                }
                .accessibilityIdentifier(fieldIdentifier)
                .accessibilityLabel("输入命令")

            Button {
                onSubmit()
            } label: {
                Image(systemName: "arrow.up.circle.fill")
                    .font(.system(size: 26))
                    .foregroundStyle(canSubmit ? Theme.terminalAccent : Theme.terminalFaint)
            }
            .buttonStyle(.plain)
            .disabled(!canSubmit)
            .accessibilityIdentifier(sendIdentifier)
            .accessibilityLabel("发送")
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 7)
        .background(Theme.terminalBackground)
    }
}

/// Thin contextual status banners shown above the terminal viewport for
/// disconnect recovery, attach failures, and desktop/phone grid size mismatches.
struct TerminalStatusStrip: View {
    let isConnected: Bool
    let attachError: String?
    let controller: VTerminalController
    let onRetryAttach: () -> Void
    let onFitHostToPhone: () -> Void
    let onFitPhoneFont: (Int) -> Void

    var body: some View {
        VStack(spacing: 0) {
            if !isConnected {
                bannerRow(
                    icon: "wifi.slash",
                    iconColor: Theme.terminalYellow,
                    message: "连接已断开，重连后将自动恢复终端…"
                )
            }

            if let attachError, !attachError.isEmpty {
                bannerRow(
                    icon: "exclamationmark.triangle.fill",
                    iconColor: Theme.danger,
                    message: attachError
                ) {
                    if isConnected {
                        pillButton("重试", accent: true, action: onRetryAttach)
                    }
                }
            }

            if controller.hasServerSizeMismatch, let server = controller.serverGridSize {
                bannerRow(
                    icon: "rectangle.arrowtriangle.2.outward",
                    iconColor: Theme.terminalAccent,
                    message: "远端 \(server.cols)×\(server.rows) · 本机 \(controller.gridSize.cols)×\(controller.gridSize.rows)"
                ) {
                    HStack(spacing: 6) {
                        pillButton("适配本机", accent: true, action: onFitHostToPhone)
                        pillButton("缩小字号", accent: false) {
                            onFitPhoneFont(server.cols)
                        }
                    }
                }
            }
        }
    }

    private func bannerRow<Trailing: View>(
        icon: String,
        iconColor: Color,
        message: String,
        @ViewBuilder trailing: () -> Trailing = { EmptyView() }
    ) -> some View {
        VStack(spacing: 0) {
            HStack(spacing: 7) {
                Image(systemName: icon)
                    .font(.system(size: 11.5))
                    .foregroundStyle(iconColor)

                Text(message)
                    .font(Theme.mono(11))
                    .foregroundStyle(Theme.terminalText)
                    .lineLimit(2)

                Spacer(minLength: 6)

                trailing()
            }
            .padding(.horizontal, 12)
            .padding(.vertical, 6)
            .background(Theme.terminalHeaderLine.opacity(0.9))

            Rectangle()
                .fill(Theme.terminalHeaderLine)
                .frame(height: 0.5)
        }
    }

    private func pillButton(_ title: String, accent: Bool, action: @escaping () -> Void) -> some View {
        Button(action: action) {
            Text(title)
                .font(Theme.text(11, weight: .medium))
                .foregroundStyle(accent ? Theme.terminalAccent : Theme.terminalText)
                .padding(.horizontal, 8)
                .padding(.vertical, 3)
                .background(
                    accent ? Theme.terminalAccent.opacity(0.16) : Theme.terminalBackground.opacity(0.75),
                    in: Capsule()
                )
                .overlay {
                    Capsule()
                        .strokeBorder(Theme.terminalDim.opacity(0.28), lineWidth: 0.5)
                }
        }
        .buttonStyle(.plain)
    }
}

/// Overlay HUD showing transient zoom/copy/mode feedback and a jump-to-bottom
/// button when scrolled into scrollback history.
struct TerminalFloatingHUD: View {
    let controller: VTerminalController
    let hudMessage: String?
    let showScrollToBottom: Bool

    var body: some View {
        ZStack {
            VStack {
                if let hudMessage, !hudMessage.isEmpty {
                    Text(hudMessage)
                        .font(Theme.mono(11.5, weight: .medium))
                        .foregroundStyle(Theme.terminalText)
                        .padding(.horizontal, 12)
                        .padding(.vertical, 6)
                        .background(
                            Theme.terminalHeaderLine.opacity(0.95),
                            in: Capsule()
                        )
                        .overlay {
                            Capsule()
                                .strokeBorder(Theme.terminalDim.opacity(0.3), lineWidth: 0.5)
                        }
                        .padding(.top, 10)
                        .transition(.opacity.combined(with: .scale(scale: 0.96)))
                        .allowsHitTesting(false)
                }
                Spacer(minLength: 0)
            }

            if showScrollToBottom && controller.isScrolledUp {
                VStack {
                    Spacer(minLength: 0)
                    HStack {
                        Spacer(minLength: 0)
                        Button {
                            controller.scrollToBottom()
                        } label: {
                            HStack(spacing: 4) {
                                Image(systemName: "arrow.down.to.line")
                                    .font(.system(size: 11.5, weight: .semibold))
                                Text("回到底部")
                                    .font(Theme.text(11.5, weight: .medium))
                            }
                            .foregroundStyle(Theme.terminalText)
                            .padding(.horizontal, 11)
                            .padding(.vertical, 7)
                            .background(
                                Theme.terminalHeaderLine.opacity(0.94),
                                in: Capsule()
                            )
                            .overlay {
                                Capsule()
                                    .strokeBorder(Theme.terminalDim.opacity(0.35), lineWidth: 0.5)
                            }
                            .shadow(color: .black.opacity(0.35), radius: 6, y: 2)
                        }
                        .buttonStyle(.plain)
                        .padding(.trailing, 12)
                        .padding(.bottom, 10)
                    }
                }
                .transition(.opacity)
            }
        }
        .animation(.easeOut(duration: 0.16), value: hudMessage)
        .animation(.easeOut(duration: 0.16), value: controller.isScrolledUp)
    }
}

private struct KeyboardVisibilityModifier: ViewModifier {
    @Binding var isVisible: Bool

    func body(content: Content) -> some View {
        content
            .onReceive(NotificationCenter.default.publisher(for: UIResponder.keyboardWillShowNotification)) { _ in
                isVisible = true
            }
            .onReceive(NotificationCenter.default.publisher(for: UIResponder.keyboardWillHideNotification)) { _ in
                isVisible = false
            }
    }
}

extension View {
    func observeKeyboardVisibility(_ isVisible: Binding<Bool>) -> some View {
        modifier(KeyboardVisibilityModifier(isVisible: isVisible))
    }
}
