import SwiftUI
import UIKit

/// The composer's multiline field, backed by `UITextView` so a system Paste
/// (long-press menu or hardware Cmd+V) can route picture bytes into the same
/// attachment pipeline as the photo picker. Text paste still goes through
/// `UITextView.paste`, so selection replacement, undo and smart punctuation
/// behave exactly as they did in the SwiftUI `TextField`.
struct ComposerTextView: UIViewRepresentable {
    @Binding var text: String
    let placeholder: String
    let isFocused: FocusState<Bool>.Binding
    let onPasteImages: ([Data]) -> Void
    let onSend: () -> Void
    /// The field's accessibility namespace, so the chat thread and the phone
    /// Bot page keep their own identifiers and VoiceOver labels.
    var identifier: String = "chat.composer.field"
    var accessibilityLabel: String = "回复编排器"
    var isEditable = true
    var onHistorySwipe: ((Bool) -> Void)? = nil
    var allowsMultilineHistorySwipe = false
    /// Bump to move the caret to the end after a programmatic insertion (the
    /// slash palette replacing the draft). Typing never bumps it.
    var caretRequest: Int = 0

    func makeCoordinator() -> Coordinator {
        Coordinator(self)
    }

    func makeUIView(context: Context) -> ComposerUITextView {
        let view = ComposerUITextView()
        view.delegate = context.coordinator
        view.returnKeyType = .send
        let swipe = UIPanGestureRecognizer(target: context.coordinator, action: #selector(Coordinator.historySwiped))
        swipe.delegate = context.coordinator
        swipe.cancelsTouchesInView = false
        view.addGestureRecognizer(swipe)
        view.onPasteImages = { [weak coordinator = context.coordinator] data in
            coordinator?.parent.onPasteImages(data)
        }
        view.onSend = { [weak coordinator = context.coordinator] in
            coordinator?.parent.onSend()
        }
        view.font = Self.font
        view.adjustsFontForContentSizeCategory = true
        view.textColor = UIColor(Theme.text)
        view.tintColor = UIColor(Theme.accent)
        view.backgroundColor = .clear
        view.isScrollEnabled = true
        view.showsVerticalScrollIndicator = false
        view.alwaysBounceVertical = false
        view.textContainerInset = UIEdgeInsets(
            top: ComposerUITextView.verticalInset,
            left: ComposerUITextView.horizontalInset,
            bottom: ComposerUITextView.verticalInset,
            right: ComposerUITextView.horizontalInset
        )
        view.textContainer.lineFragmentPadding = 0
        view.setContentHuggingPriority(.defaultLow, for: .horizontal)
        view.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
        // The UIView owns the accessibility element, so the ids stay on the
        // field itself instead of a SwiftUI wrapper.
        view.accessibilityIdentifier = identifier
        view.accessibilityLabel = accessibilityLabel
        view.placeholder = placeholder
        view.accessibilityValue = text
        return view
    }

    func updateUIView(_ view: ComposerUITextView, context: Context) {
        context.coordinator.parent = self
        view.onPasteImages = onPasteImages
        view.onSend = onSend
        view.accessibilityIdentifier = identifier
        view.accessibilityLabel = accessibilityLabel
        view.isEditable = isEditable
        if view.text != text {
            view.text = text
            view.invalidateIntrinsicContentSize()
        }
        view.placeholder = placeholder
        view.accessibilityValue = text
        view.refreshPlaceholder()

        if context.coordinator.lastCaretRequest != caretRequest {
            context.coordinator.lastCaretRequest = caretRequest
            view.selectedRange = NSRange(location: (view.text as NSString).length, length: 0)
        }

        // Only follow a real focus transition. A tap focuses the UITextView
        // before the delegate writes the binding, so resigning on every
        // update where the binding still reads false would eat the tap.
        let focused = isFocused.wrappedValue
        if focused != context.coordinator.lastFocusValue {
            context.coordinator.lastFocusValue = focused
            if focused {
                DispatchQueue.main.async {
                    guard view.isEditable,
                          context.coordinator.parent.isFocused.wrappedValue,
                          !view.isFirstResponder else { return }
                    view.becomeFirstResponder()
                }
            } else if view.isFirstResponder {
                view.resignFirstResponder()
            }
        }
    }

    func sizeThatFits(
        _ proposal: ProposedViewSize,
        uiView: ComposerUITextView,
        context: Context
    ) -> CGSize? {
        guard let width = proposal.width, width > 0 else { return nil }
        return CGSize(width: width, height: uiView.fittingHeight(for: width))
    }

    private static let font = UIFont.preferredFont(forTextStyle: .body)

    final class Coordinator: NSObject, UITextViewDelegate, UIGestureRecognizerDelegate {
        func gestureRecognizerShouldBegin(_ recognizer: UIGestureRecognizer) -> Bool {
            guard parent.onHistorySwipe != nil, parent.isEditable,
                  let pan = recognizer as? UIPanGestureRecognizer,
                  let view = recognizer.view as? ComposerUITextView,
                  view.markedTextRange == nil,
                  view.selectedRange.length == 0 else { return false }
            let singleLineHeight = max(ComposerUITextView.minHeight,
                (view.font?.lineHeight ?? 0) + ComposerUITextView.verticalInset * 2)
            guard parent.allowsMultilineHistorySwipe || view.fittingHeight(for: view.bounds.width) <= singleLineHeight + 2
            else { return false }
            let velocity = pan.velocity(in: view)
            return abs(velocity.y) > abs(velocity.x) * 1.4
        }

        func gestureRecognizer(
            _ gestureRecognizer: UIGestureRecognizer,
            shouldRecognizeSimultaneouslyWith other: UIGestureRecognizer
        ) -> Bool {
            true
        }

        @objc func historySwiped(_ gesture: UIPanGestureRecognizer) {
            guard gesture.state == .ended else { return }
            let distance = gesture.translation(in: gesture.view).y
            if distance <= -22 { parent.onHistorySwipe?(true) }
            if distance >= 28 { parent.onHistorySwipe?(false) }
        }

        var parent: ComposerTextView
        /// The most recent focus value SwiftUI asked for. Taps update the
        /// binding from the delegate, so only a change here is an external
        /// focus request that should move the responder.
        var lastFocusValue: Bool
        var lastCaretRequest: Int

        init(_ parent: ComposerTextView) {
            self.parent = parent
            self.lastFocusValue = parent.isFocused.wrappedValue
            self.lastCaretRequest = parent.caretRequest
        }

        func textViewDidChange(_ textView: UITextView) {
            parent.text = textView.text
            textView.accessibilityValue = textView.text
            (textView as? ComposerUITextView)?.refreshPlaceholder()
            textView.invalidateIntrinsicContentSize()
        }

        func textViewDidBeginEditing(_ textView: UITextView) {
            if !parent.isFocused.wrappedValue {
                parent.isFocused.wrappedValue = true
            }
            (textView as? ComposerUITextView)?.refreshPlaceholder()
        }

        func textViewDidEndEditing(_ textView: UITextView) {
            if parent.isFocused.wrappedValue {
                parent.isFocused.wrappedValue = false
            }
        }

        /// Return keeps its existing send behavior. Shift-Return is not a
        /// composer gesture in the app; multiline growth comes from wrapping.
        func textView(
            _ textView: UITextView,
            shouldChangeTextIn range: NSRange,
            replacementText text: String
        ) -> Bool {
            if text == "\n" {
                parent.onSend()
                return false
            }
            return true
        }
    }
}

/// A growing `UITextView` with an inset placeholder and image-aware paste.
final class ComposerUITextView: UITextView {
    static let minHeight: CGFloat = 40
    static let horizontalInset: CGFloat = 14
    static let verticalInset: CGFloat = 8

    var onPasteImages: (([Data]) -> Void)?
    var onSend: (() -> Void)?
    var placeholder: String = "" {
        didSet {
            if placeholderLabel.text != placeholder {
                placeholderLabel.text = placeholder
            }
        }
    }

    private let placeholderLabel = UILabel()
    private var lastLayoutWidth: CGFloat = 0

    init() {
        super.init(frame: .zero, textContainer: nil)
        placeholderLabel.font = UIFont.preferredFont(forTextStyle: .body)
        placeholderLabel.adjustsFontForContentSizeCategory = true
        placeholderLabel.textColor = UIColor(Theme.faint)
        placeholderLabel.numberOfLines = 1
        placeholderLabel.lineBreakMode = .byTruncatingTail
        placeholderLabel.isUserInteractionEnabled = false
        addSubview(placeholderLabel)
        placeholderLabel.translatesAutoresizingMaskIntoConstraints = false
        NSLayoutConstraint.activate([
            placeholderLabel.leadingAnchor.constraint(
                equalTo: leadingAnchor,
                constant: Self.horizontalInset
            ),
            placeholderLabel.trailingAnchor.constraint(
                lessThanOrEqualTo: trailingAnchor,
                constant: -Self.horizontalInset
            ),
            placeholderLabel.topAnchor.constraint(
                equalTo: topAnchor,
                constant: Self.verticalInset
            )
        ])
        NotificationCenter.default.addObserver(
            self,
            selector: #selector(inputModeDidChange),
            name: UITextInputMode.currentInputModeDidChangeNotification,
            object: nil
        )
    }

    @available(*, unavailable)
    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    deinit {
        NotificationCenter.default.removeObserver(self)
    }

    override func becomeFirstResponder() -> Bool {
        let became = super.becomeFirstResponder()
        if became {
            KeyboardLanguage.note(textInputMode?.primaryLanguage)
        }
        return became
    }

    @objc private func inputModeDidChange() {
        KeyboardLanguage.note(textInputMode?.primaryLanguage)
    }

    override var intrinsicContentSize: CGSize {
        let width = bounds.width > 0 ? bounds.width : UIScreen.main.bounds.width
        return CGSize(width: UIView.noIntrinsicMetric, height: fittingHeight(for: width))
    }

    override func layoutSubviews() {
        super.layoutSubviews()
        // The height depends on the offered width; a rotation or a split-view
        // resize must re-measure the wrapped lines.
        if abs(bounds.width - lastLayoutWidth) > 0.5 {
            lastLayoutWidth = bounds.width
            invalidateIntrinsicContentSize()
        }
    }

    func fittingHeight(for width: CGFloat) -> CGFloat {
        guard width > 0 else { return Self.minHeight }
        let measured = sizeThatFits(
            CGSize(width: width, height: .greatestFiniteMagnitude)
        ).height
        return min(max(measured, Self.minHeight), maxHeight)
    }

    func refreshPlaceholder() {
        placeholderLabel.text = placeholder
        placeholderLabel.isHidden = !text.isEmpty
        placeholderLabel.font = font
        placeholderLabel.textColor = UIColor(Theme.faint)
    }

    /// A plain `UITextView` only advertises text paste, so the edit menu would
    /// omit Paste for an image-only clipboard even though `paste(_:)` below
    /// can handle it. Claim the action when the clipboard holds a picture.
    override func canPerformAction(
        _ action: Selector,
        withSender sender: Any?
    ) -> Bool {
        if action == NSSelectorFromString("paste:"),
           isEditable, UIPasteboard.general.hasImages {
            return true
        }
        return super.canPerformAction(action, withSender: sender)
    }

    override func paste(_ sender: Any?) {
        guard isEditable else { return }
        let board = UIPasteboard.general
        var images = board.hasImages ? ComposerPaste.imageData(from: board.items) : []
        if images.isEmpty, board.hasImages, let pasted = board.images {
            images = pasted.compactMap {
                $0.jpegData(compressionQuality: 1) ?? $0.pngData()
            }
        }
        switch ComposerPaste.route(imageData: images, hasText: board.hasStrings) {
        case .images(let data):
            onPasteImages?(data)
        case .text, .none:
            super.paste(sender)
        }
    }

    private var maxHeight: CGFloat {
        let lineHeight = (font ?? UIFont.systemFont(ofSize: 15)).lineHeight
        return ceil(lineHeight * 6) + Self.verticalInset * 2
    }
}

struct ComposerFieldShape: InsettableShape {
    var insetAmount: CGFloat = 0

    static func cornerRadius(for height: CGFloat) -> CGFloat {
        min(height / 2, 22)
    }

    func path(in rect: CGRect) -> Path {
        let box = rect.insetBy(dx: insetAmount, dy: insetAmount)
        let radius = Self.cornerRadius(for: box.height)
        let style: RoundedCornerStyle = radius * 2 >= box.height ? .circular : .continuous
        return Path(roundedRect: box, cornerRadius: radius, style: style)
    }

    func inset(by amount: CGFloat) -> ComposerFieldShape {
        var shape = self
        shape.insetAmount += amount
        return shape
    }
}
