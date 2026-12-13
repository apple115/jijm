import SwiftUI
import UIKit

// MARK: - Chrome

extension ToolbarContent {
    /// iOS 26 wraps bar buttons in glass capsules by default. The artboards use
    /// flat, unboxed bar buttons, so opt out where the SDK supports it.
    @ToolbarContentBuilder
    func jijmPlainBackground() -> some ToolbarContent {
        if #available(iOS 26.0, *) {
            self.sharedBackgroundVisibility(.hidden)
        } else {
            self
        }
    }
}

// MARK: - Surfaces

struct PanelCard<Content: View>: View {
    var cornerRadius: CGFloat = 10
    @ViewBuilder var content: () -> Content

    var body: some View {
        content()
            .background(Theme.surface, in: RoundedRectangle(cornerRadius: cornerRadius, style: .continuous))
            .clipShape(RoundedRectangle(cornerRadius: cornerRadius, style: .continuous))
            .overlay {
                RoundedRectangle(cornerRadius: cornerRadius, style: .continuous)
                    .strokeBorder(Theme.line, lineWidth: 0.5)
            }
    }
}

struct Hairline: View {
    var body: some View {
        Rectangle()
            .fill(Theme.line)
            .frame(height: 0.5)
    }
}

struct SectionHeader: View {
    let title: String
    var identifier: String? = nil

    var body: some View {
        Text(title)
            .font(Theme.text(10, weight: .semibold))
            .foregroundStyle(Theme.faint)
            .tracking(0.2)
            .padding(.horizontal, 20)
            .padding(.top, 10)
            .padding(.bottom, 6)
            .frame(maxWidth: .infinity, alignment: .leading)
            .accessibilityIdentifier(identifier ?? "section.\(title)")
    }
}

// MARK: - Status

struct StatusDot: View {
    enum Kind {
        case running
        case done
        case blocked
        case idle
    }

    let kind: Kind

    var body: some View {
        ZStack {
            if kind == .running {
                Circle()
                    .fill(Theme.signalSoft)
                    .frame(width: 14, height: 14)
            }
            Circle()
                .fill(color)
                .frame(width: 8, height: 8)
        }
        .frame(width: 14, height: 14)
        .accessibilityHidden(true)
    }

    private var color: Color {
        switch kind {
        case .running: return Theme.signal
        case .done: return Theme.ok
        // Waiting on a person is a warning state, not an error. The danger
        // role stays reserved for rejection and failure.
        case .blocked: return Theme.warn
        case .idle: return Theme.idleDot
        }
    }
}

extension ChatStatus {
    var dotKind: StatusDot.Kind {
        switch self {
        case .running: return .running
        case .done: return .done
        case .blocked: return .blocked
        case .idle: return .idle
        }
    }
}

extension RunStatus {
    var dotKind: StatusDot.Kind {
        switch self {
        case .running: return .running
        case .awaitingApproval: return .blocked
        case .completed: return .done
        case .unknown: return .idle
        }
    }
}

struct ApprovalTag: View {
    var body: some View {
        Text("待审批")
            .font(Theme.text(11, weight: .medium))
            .lineLimit(1)
            .padding(.horizontal, 6)
            .padding(.vertical, 3)
            .foregroundStyle(Theme.warn)
            .background(Theme.warnSoft, in: RoundedRectangle(cornerRadius: 5, style: .continuous))
            .accessibilityLabel("待审批")
    }
}

/// A pending permission row that asks questions reads differently from a
/// plain approval. It uses the accent role so it cannot be mistaken for an
/// error or a rejection.
struct NeedsAnswerTag: View {
    var body: some View {
        Text("需要你回答")
            .font(Theme.text(11, weight: .medium))
            .lineLimit(1)
            .padding(.horizontal, 6)
            .padding(.vertical, 3)
            .foregroundStyle(Theme.accent)
            .background(Theme.accentSoft, in: RoundedRectangle(cornerRadius: 5, style: .continuous))
            .overlay {
                RoundedRectangle(cornerRadius: 5, style: .continuous)
                    .strokeBorder(Theme.accent.opacity(0.25), lineWidth: 0.5)
            }
            .accessibilityLabel("需要你回答")
    }
}

/// Quiet “this chat is running” badge for list rows, in the same shape as
/// `ApprovalTag` but in the accent role.
struct RunningTag: View {
    var body: some View {
        Text("运行中")
            .font(Theme.text(11, weight: .medium))
            .lineLimit(1)
            .padding(.horizontal, 6)
            .padding(.vertical, 3)
            .foregroundStyle(Theme.signal)
            .background(Theme.signalSoft, in: RoundedRectangle(cornerRadius: 5, style: .continuous))
            .overlay {
                RoundedRectangle(cornerRadius: 5, style: .continuous)
                    .strokeBorder(Theme.signal.opacity(0.25), lineWidth: 0.5)
            }
            .accessibilityLabel("运行中")
    }
}

// MARK: - Navigation

/// Drives a UIKit pop with an edge-limited pan. The same navigation stack
/// remains in charge of both pages and only removes a route on completion.
private struct InteractiveBackBridge: UIViewControllerRepresentable {
    let isEnabled: Bool

    func makeUIViewController(context: Context) -> Controller {
        let controller = Controller()
        controller.isEnabled = isEnabled
        return controller
    }

    func updateUIViewController(_ controller: Controller, context: Context) {
        controller.isEnabled = isEnabled
    }

    static func dismantleUIViewController(_ controller: Controller, coordinator: ()) {
        controller.detachPan()
    }

    final class Controller: UIViewController, UIGestureRecognizerDelegate, UINavigationControllerDelegate {
        var isEnabled = true
        private weak var host: UINavigationController?
        private weak var originalDelegate: (any UINavigationControllerDelegate)?
        private var interaction: UIPercentDrivenInteractiveTransition?
        private var nativeEdgeWasEnabled = false
        private lazy var pan: UIPanGestureRecognizer = {
            let gesture = UIPanGestureRecognizer(target: self, action: #selector(dragged))
            gesture.maximumNumberOfTouches = 1
            gesture.delegate = self
            return gesture
        }()

        override func viewDidLoad() {
            super.viewDidLoad()
            view.isUserInteractionEnabled = false
        }

        override func viewDidAppear(_ animated: Bool) {
            super.viewDidAppear(animated)
            guard let navigationController,
                  navigationController.viewControllers.count > 1,
                  ownsTopScreen(in: navigationController),
                  host == nil else { return }
            host = navigationController
            let nativeEdge = navigationController.interactivePopGestureRecognizer
            nativeEdgeWasEnabled = nativeEdge?.isEnabled ?? false
            nativeEdge?.isEnabled = false
            navigationController.view.addGestureRecognizer(pan)
        }

        override func viewDidDisappear(_ animated: Bool) {
            super.viewDidDisappear(animated)
            detachPan()
        }

        func detachPan() {
            guard let host else { return }
            host.view.removeGestureRecognizer(pan)
            if ownsTopScreen(in: host) || host.viewControllers.count <= 1 {
                host.interactivePopGestureRecognizer?.isEnabled = nativeEdgeWasEnabled
            }
            self.host = nil
        }

        func gestureRecognizer(_ gestureRecognizer: UIGestureRecognizer, shouldReceive touch: UITouch) -> Bool {
            guard isEnabled, let host, let view = gestureRecognizer.view else { return false }
            let x = touch.location(in: view).x
            return direction(in: host) == 1 ? x <= 24 : x >= view.bounds.width - 24
        }

        func gestureRecognizerShouldBegin(_ gestureRecognizer: UIGestureRecognizer) -> Bool {
            guard isEnabled, let host, host.viewControllers.count > 1,
                  host.transitionCoordinator == nil, host.presentedViewController == nil,
                  interaction == nil, ownsTopScreen(in: host)
            else { return false }
            let velocity = pan.velocity(in: host.view)
            return velocity.x * direction(in: host) > abs(velocity.y)
        }

        func gestureRecognizer(_ gestureRecognizer: UIGestureRecognizer,
                               shouldBeRequiredToFailBy other: UIGestureRecognizer) -> Bool {
            other is UIPanGestureRecognizer
        }

        @objc private func dragged(_ gesture: UIPanGestureRecognizer) {
            guard let host else { return }
            let sign = direction(in: host)
            let width = max(host.view.bounds.width, 1)
            let distance = gesture.translation(in: host.view).x * sign
            let progress = min(max(distance / width, 0), 1)
            switch gesture.state {
            case .began:
                let driver = UIPercentDrivenInteractiveTransition()
                driver.completionCurve = .easeOut
                interaction = driver
                originalDelegate = host.delegate
                host.delegate = self
                if host.popViewController(animated: true) == nil {
                    restoreNavigationDelegate(on: host)
                }
            case .changed:
                interaction?.update(progress)
            case .ended:
                let speed = gesture.velocity(in: host.view).x * sign
                if speed > -600 && (progress >= 0.46 || (progress >= 0.07 && speed > 600)) {
                    interaction?.finish()
                } else {
                    interaction?.cancel()
                }
            case .cancelled, .failed:
                interaction?.cancel()
            default:
                break
            }
        }

        private func ownsTopScreen(in navigationController: UINavigationController) -> Bool {
            guard let top = navigationController.topViewController else { return false }
            var ancestor = parent
            while let controller = ancestor {
                if controller === top { return true }
                ancestor = controller.parent
            }
            return false
        }

        private func direction(in navigationController: UINavigationController) -> CGFloat {
            navigationController.view.effectiveUserInterfaceLayoutDirection == .rightToLeft ? -1 : 1
        }

        private func restoreNavigationDelegate(on navigationController: UINavigationController) {
            if navigationController.delegate === self { navigationController.delegate = originalDelegate }
            originalDelegate = nil
            interaction = nil
        }

        func navigationController(_ navigationController: UINavigationController, animationControllerFor operation: UINavigationController.Operation,
                                  from fromVC: UIViewController, to toVC: UIViewController) -> (any UIViewControllerAnimatedTransitioning)? {
            guard operation == .pop, interaction != nil else {
                return originalDelegate?.navigationController?(navigationController, animationControllerFor: operation, from: fromVC, to: toVC)
            }
            return BackSlideAnimator(direction: direction(in: navigationController)) { [weak navigationController] in
                guard let navigationController else { return }
                self.restoreNavigationDelegate(on: navigationController)
            }
        }

        func navigationController(_ navigationController: UINavigationController,
                                  interactionControllerFor animationController: any UIViewControllerAnimatedTransitioning) -> (any UIViewControllerInteractiveTransitioning)? {
            if animationController is BackSlideAnimator { return interaction }
            return originalDelegate?.navigationController?(navigationController, interactionControllerFor: animationController)
        }

        override func responds(to selector: Selector!) -> Bool {
            super.responds(to: selector) || originalDelegate?.responds(to: selector) == true
        }

        override func forwardingTarget(for selector: Selector!) -> Any? {
            if originalDelegate?.responds(to: selector) == true { return originalDelegate }
            return super.forwardingTarget(for: selector)
        }
    }
}

private final class BackSlideAnimator: NSObject, UIViewControllerAnimatedTransitioning {
    let direction: CGFloat
    let finished: () -> Void

    init(direction: CGFloat, finished: @escaping () -> Void) {
        self.direction = direction
        self.finished = finished
    }

    func transitionDuration(using transitionContext: (any UIViewControllerContextTransitioning)?) -> TimeInterval {
        0.32
    }

    func animateTransition(using context: any UIViewControllerContextTransitioning) {
        guard let departing = context.view(forKey: .from),
              let returning = context.view(forKey: .to),
              let destination = context.viewController(forKey: .to) else {
            context.completeTransition(false)
            finished()
            return
        }
        let container = context.containerView
        let distance = container.bounds.width * direction
        returning.frame = context.finalFrame(for: destination)
        returning.transform = CGAffineTransform(translationX: -distance * 0.28, y: 0)
        container.insertSubview(returning, belowSubview: departing)
        UIView.animate(withDuration: transitionDuration(using: context), delay: 0, options: .curveLinear) {
            returning.transform = .identity
            departing.transform = CGAffineTransform(translationX: distance, y: 0)
        } completion: { _ in
            let cancelled = context.transitionWasCancelled
            if cancelled { returning.removeFromSuperview() }
            departing.transform = .identity
            returning.transform = .identity
            context.completeTransition(!cancelled)
            self.finished()
            if cancelled {
                UIAccessibility.post(notification: .layoutChanged, argument: nil)
            }
        }
    }
}

extension View {
    func jijmInteractiveBack(isEnabled: Bool = true) -> some View {
        background {
            InteractiveBackBridge(isEnabled: isEnabled)
                .frame(width: 0, height: 0)
                .accessibilityHidden(true)
        }
    }
}

struct MonoChip: View {
    let text: String
    var body: some View {
        Text(text)
            .font(Theme.mono(10.5))
            .foregroundStyle(Theme.muted)
            .lineLimit(1)
            .padding(.horizontal, 5)
            .padding(.vertical, 2)
            .background(Theme.surface, in: RoundedRectangle(cornerRadius: 4, style: .continuous))
            .overlay {
                RoundedRectangle(cornerRadius: 4, style: .continuous)
                    .strokeBorder(Theme.lineStrong, lineWidth: 0.5)
            }
    }
}

// MARK: - Terminal

struct TerminalCard: View {
    let run: Run
    @Binding var followTail: Bool

    private let bottomID = "terminal.bottom"

    var body: some View {
        VStack(spacing: 0) {
            HStack(spacing: 6) {
                Text(run.terminalID)
                Text(run.machine.isEmpty ? run.status.label : run.machine)
                Spacer(minLength: 0)
                Text(followTail ? "只读 · 跟随" : "只读")
            }
            .font(Theme.mono(10.5))
            .foregroundStyle(Theme.terminalHeaderText)
            .padding(.horizontal, 12)
            .frame(height: 28)
            .background(Theme.terminalBackground)
            .overlay(alignment: .bottom) {
                Rectangle()
                    .fill(Theme.terminalHeaderLine)
                    .frame(height: 0.5)
            }

            ScrollViewReader { proxy in
                ScrollView {
                    VStack(spacing: 0) {
                        TerminalOutputText(run: run, large: false)
                        Color.clear
                            .frame(height: 1)
                            .id(bottomID)
                    }
                }
                .simultaneousGesture(
                    DragGesture(minimumDistance: 8).onChanged { value in
                        if value.translation.height < -12 {
                            followTail = false
                        } else if value.translation.height > 12 {
                            followTail = true
                        }
                    }
                )
                .onChange(of: run.terminalText) { _, _ in
                    guard followTail else { return }
                    proxy.scrollTo(bottomID, anchor: .bottom)
                }
                .onAppear {
                    proxy.scrollTo(bottomID, anchor: .bottom)
                }
            }
        }
        .background(Theme.terminalBackground)
        .clipShape(RoundedRectangle(cornerRadius: 12, style: .continuous))
        .accessibilityElement(children: .contain)
        .accessibilityIdentifier("run.terminal.card")
    }
}

struct TerminalOutputText: View {
    let run: Run
    let large: Bool

    var body: some View {
        Text(attributedOutput)
            .font(Theme.mono(large ? 13.5 : 11.5))
            .lineSpacing(large ? 6 : 4.8)
            .frame(maxWidth: .infinity, alignment: .leading)
            .padding(.horizontal, large ? 18 : 12)
            .padding(.vertical, large ? 16 : 10)
            .textSelection(.enabled)
            .accessibilityLabel(plainOutput)
            .accessibilityIdentifier("run.terminal.output")
    }

    private var plainOutput: String {
        if !run.terminalText.isEmpty {
            return run.terminalText
        }
        return run.output.map { $0.text.isEmpty ? " " : $0.text }.joined(separator: "\n")
    }

    private var attributedOutput: AttributedString {
        if !run.terminalText.isEmpty {
            var live = AttributedString(run.terminalText)
            live.foregroundColor = Theme.terminalText
            return live
        }

        var result = AttributedString()

        for (index, line) in run.output.enumerated() {
            if index > 0 {
                result += AttributedString("\n")
            }
            if line.text.isEmpty {
                result += AttributedString(" ")
                continue
            }

            let prefix: String?
            let prefixColor: Color?
            switch line.kind {
            case .prompt:
                prefix = ">"
                prefixColor = Theme.terminalAccent
            case .bullet:
                prefix = "●"
                prefixColor = Theme.terminalAccent
            case .ok:
                prefix = "✓"
                prefixColor = Theme.terminalGreen
            case .warn:
                prefix = "✻"
                prefixColor = Theme.terminalYellow
            case .plain, .dim:
                prefix = nil
                prefixColor = nil
            }

            if let prefix, let prefixColor, line.text.hasPrefix(prefix) {
                var head = AttributedString(prefix)
                head.foregroundColor = prefixColor
                result += head

                var tail = AttributedString(String(line.text.dropFirst()))
                tail.foregroundColor = Theme.terminalText
                result += tail
            } else {
                var piece = AttributedString(line.text)
                piece.foregroundColor = lineColor(for: line.kind)
                result += piece
            }
        }
        return result
    }

    private func lineColor(for kind: TerminalLineKind) -> Color {
        switch kind {
        case .dim: return Theme.terminalDim
        case .plain, .prompt, .bullet, .ok, .warn: return Theme.terminalText
        }
    }
}

/// Picks the host the personal shell talks to. Hidden with a single host;
/// every shell call is scoped to the picked host.
struct ToolHostBar: View {
    @Environment(AppModel.self) private var model

    var body: some View {
        if model.hostEntries.count > 1 {
            HStack(spacing: 8) {
                Image(systemName: "desktopcomputer")
                    .font(.system(size: 12))
                Menu {
                    ForEach(model.hostEntries) { host in
                        Button {
                            Task { await model.selectToolHost(host.id) }
                        } label: {
                            if host.id == model.effectiveToolHostID {
                                Label(host.name, systemImage: "checkmark")
                            } else {
                                Text(host.name)
                            }
                        }
                    }
                } label: {
                    Text(model.hostEntries.first { $0.id == model.effectiveToolHostID }?.name ?? "选择 Mac")
                        .font(.system(size: 13, weight: .medium))
                    Image(systemName: "chevron.up.chevron.down")
                        .font(.system(size: 10))
                }
                .accessibilityIdentifier("tool.hostPicker")
                Spacer()
            }
            .foregroundStyle(Theme.faint)
            .padding(.horizontal, 16)
            .padding(.vertical, 6)
        }
    }
}

/// The undo bar for a reversible action, such as archiving a chat. It floats
/// over the list, names what just happened and keeps 撤销 reachable until the
/// model's timer lapses. One bar at a time: a second action replaces it.
struct UndoBar: View {
    let text: String
    let onUndo: () -> Void
    let onDismiss: () -> Void

    var body: some View {
        HStack(spacing: 8) {
            Button(action: onDismiss) {
                Text(text)
                    .font(Theme.text(13))
                    .foregroundStyle(Theme.text)
                    .lineLimit(1)
                    .truncationMode(.middle)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityIdentifier("app.undo.text")
            .accessibilityLabel(text)
            .accessibilityHint("点按关闭")

            Button(action: onUndo) {
                Text("撤销")
                    .font(Theme.text(13, weight: .semibold))
                    .foregroundStyle(Theme.text)
                    .padding(.horizontal, 11)
                    .padding(.vertical, 5)
                    .background(Theme.raise, in: Capsule())
                    .contentShape(Capsule())
            }
            .buttonStyle(.plain)
            .accessibilityIdentifier("app.undo")
            .accessibilityLabel("撤销")
            .accessibilityHint("恢复刚才归档的对话")
        }
        .padding(.leading, 14)
        .padding(.trailing, 6)
        .frame(minHeight: 44)
        .jijmFloatingSurface(in: Capsule(), interactive: true)
        .padding(.horizontal, 16)
    }
}

extension View {
    @ViewBuilder
    func jijmFloatingSurface<S: Shape>(in shape: S, interactive: Bool = false) -> some View {
        if #available(iOS 26.0, *) {
            glassEffect(.regular.interactive(interactive), in: shape)
        } else {
            background(Theme.field, in: shape)
                .overlay { shape.stroke(Theme.line, lineWidth: 0.5).allowsHitTesting(false) }
                .shadow(color: .black.opacity(0.10), radius: 6, y: 3)
        }
    }

    @ViewBuilder
    func jijmGlassGroup() -> some View {
        if #available(iOS 26.0, *) {
            GlassEffectContainer(spacing: 0) { self }
        } else {
            self
        }
    }

    @ViewBuilder
    func jijmThreadScrollEdges(top: CGFloat, bottom: CGFloat, enabled: Bool = true) -> some View {
        if #available(iOS 26.0, *), enabled {
            // Match the existing overlap with the sibling header and composer.
            scrollEdgeEffectStyle(.soft, for: .vertical)
                .safeAreaBar(edge: .top, spacing: 0) {
                    Color.clear.frame(height: top).allowsHitTesting(false).accessibilityHidden(true)
                }
                .safeAreaBar(edge: .bottom, spacing: 0) {
                    Color.clear.frame(height: bottom).allowsHitTesting(false).accessibilityHidden(true)
                }
        } else {
            contentMargins(.top, top, for: .scrollContent)
                .contentMargins(.bottom, bottom, for: .scrollContent)
        }
    }
}

struct ComposerStopPill: View {
    let id: String
    let title: String
    let onTap: () -> Void
    let onHold: () -> Void
    @GestureState private var pressing = false

    var body: some View {
        HStack(spacing: 7) {
            Circle().fill(Theme.signal).frame(width: 6, height: 6)
            if !title.isEmpty {
                Text(title).foregroundStyle(Theme.text)
            }
            Label("终止", systemImage: "stop.fill")
                .fixedSize(horizontal: true, vertical: false)
                .foregroundStyle(Theme.danger)
                .padding(.horizontal, 12)
                .padding(.vertical, 5)
                .background {
                    GeometryReader { proxy in
                        Capsule().fill(Theme.signalSoft)
                            .overlay(alignment: .leading) {
                                Capsule().fill(Theme.danger.opacity(0.18))
                                    .frame(width: pressing ? proxy.size.width : 0)
                                    .animation(pressing ? .linear(duration: 0.8) : nil, value: pressing)
                            }
                    }
                }
        }
        .font(.footnote.weight(.medium))
        .padding(.horizontal, 11)
        // Same height as the agent status pill it sits beside.
        .frame(minHeight: 40)
        .jijmFloatingSurface(in: Capsule(), interactive: true)
        .contentShape(Capsule())
        .gesture(
            LongPressGesture(minimumDuration: 0.8, maximumDistance: 16)
                .updating($pressing) { value, state, _ in state = value }
                .exclusively(before: TapGesture())
                .onEnded { result in
                    switch result {
                    case .first:
                        Haptics.impact(.medium)
                        onHold()
                    case .second:
                        onTap()
                    }
                }
        )
        .accessibilityElement(children: .ignore)
        .accessibilityAddTraits(.isButton)
        .accessibilityLabel("中断运行")
        .accessibilityIdentifier(id)
        .accessibilityAction { onTap() }
    }
}

extension View {
    @ViewBuilder
    func jijmGlass<S: Shape>(in shape: S, interactive: Bool = false) -> some View {
        if #available(iOS 26.0, *) {
            glassEffect(.clear.interactive(interactive), in: shape)
        } else {
            background(.regularMaterial, in: shape)
                .overlay { shape.stroke(Theme.line, lineWidth: 0.5).allowsHitTesting(false) }
        }
    }
}

enum PhoneActionsMenuMotion {
    static let duration: Double = 0.36

    static func animation(reduceMotion: Bool) -> Animation? {
        reduceMotion ? nil : .timingCurve(0.32, 0.72, 0, 1, duration: duration)
    }
}

struct PhoneActionsMenu<Actions: View>: View {
    let title: String
    var isPresented: Bool = true
    let onDismiss: () -> Void
    @ViewBuilder let actions: () -> Actions

    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @State private var itemsRevealed = false

    private var panelTransition: AnyTransition {
        guard !reduceMotion else { return .opacity }
        return .asymmetric(
            insertion: .scale(scale: 0.82, anchor: .topTrailing)
                .combined(with: .offset(x: 4, y: -8))
                .combined(with: .opacity),
            removal: .scale(scale: 0.86, anchor: .topTrailing)
                .combined(with: .offset(x: 4, y: -6))
                .combined(with: .opacity)
        )
    }

    var body: some View {
        ZStack(alignment: .topTrailing) {
            if isPresented {
                Rectangle().fill(.ultraThinMaterial)
                    .overlay { Color.black.opacity(0.08) }
                    .ignoresSafeArea()
                    .onTapGesture(perform: onDismiss)
                    .accessibilityHidden(true)
                    .transition(.opacity)

                VStack(spacing: 0) {
                    HStack {
                        Text(title).font(.footnote.weight(.semibold)).foregroundStyle(Theme.muted)
                        Spacer()
                        Button("关闭菜单", systemImage: "xmark", action: onDismiss)
                            .labelStyle(.iconOnly)
                            .foregroundStyle(Theme.muted)
                            .frame(width: 44, height: 44)
                            .buttonStyle(.plain)
                    }
                    .padding(.leading, 14)
                    Divider()
                    Group(subviews: actions()) { subviews in
                        ForEach(Array(subviews.enumerated()), id: \.element.id) { index, subview in
                            subview
                                .opacity(itemsRevealed || reduceMotion ? 1 : 0)
                                .offset(y: itemsRevealed || reduceMotion ? 0 : -4)
                                .animation(
                                    reduceMotion
                                        ? nil
                                        : .easeOut(duration: 0.16)
                                            .delay(0.16 + Double(min(index / 2, 6)) * 0.025),
                                    value: itemsRevealed
                                )
                        }
                    }
                }
                .frame(width: 242)
                .background(Theme.field, in: RoundedRectangle(cornerRadius: 14, style: .continuous))
                .overlay {
                    RoundedRectangle(cornerRadius: 14, style: .continuous)
                        .strokeBorder(Theme.line, lineWidth: 1)
                        .allowsHitTesting(false)
                }
                .shadow(color: .black.opacity(0.12), radius: 14, y: 6)
                .padding(.top, 54)
                .padding(.trailing, 16)
                .transition(panelTransition)
                .zIndex(1)
                .accessibilityElement(children: .contain)
                .accessibilityIdentifier("phone.actions")
                .accessibilityAction(.escape, onDismiss)
                .task {
                    if reduceMotion {
                        itemsRevealed = true
                        return
                    }
                    itemsRevealed = false
                    await Task.yield()
                    guard !Task.isCancelled else { return }
                    itemsRevealed = true
                }
            }
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topTrailing)
        .allowsHitTesting(isPresented)
        .onChange(of: isPresented) { _, shown in
            if !shown { itemsRevealed = false }
        }
    }
}

struct PhoneMenuAction: View {
    let title: String
    let icon: String
    let detail: String?
    let action: () -> Void

    init(title: String, icon: String, detail: String? = nil, action: @escaping () -> Void) {
        self.title = title
        self.icon = icon
        self.detail = detail
        self.action = action
    }

    var body: some View {
        Button(action: action) {
            HStack {
                VStack(alignment: .leading, spacing: 2) {
                    Text(title)
                    if let detail {
                        Text(detail)
                            .font(.caption)
                            .foregroundStyle(Theme.muted)
                    }
                }
                Spacer()
                Image(systemName: icon).foregroundStyle(Theme.muted)
                    .accessibilityHidden(true)
            }
            .font(.callout)
            .foregroundStyle(Theme.text)
            .padding(.horizontal, 14)
            .frame(minHeight: 44)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
    }
}

struct ChatEngineGlyph: View {
    let engine: String
    let name: String

    var body: some View {
        if engine.lowercased().contains("claude") {
            Canvas { context, size in
                let center = CGPoint(x: size.width / 2, y: size.height / 2)
                var rays = Path()
                for (index, length) in [0.46, 0.39, 0.48, 0.37, 0.43, 0.39, 0.49, 0.36, 0.42, 0.48, 0.37, 0.44].enumerated() {
                    let angle = Double(index) * .pi / 6 + .pi / 18
                    rays.move(to: center)
                    rays.addLine(to: CGPoint(x: center.x + cos(angle) * size.width * length,
                                              y: center.y + sin(angle) * size.height * length))
                }
                context.stroke(rays, with: .foreground, style: StrokeStyle(lineWidth: 1.35, lineCap: .round))
            }
            .frame(width: 13, height: 13)
            .accessibilityLabel(name.isEmpty ? "Claude Code" : name)
        } else if !engine.isEmpty {
            Image(systemName: engine.lowercased().contains("agy") ? "sparkle" : "chevron.left.forwardslash.chevron.right")
                .accessibilityLabel(name.isEmpty ? engine : name)
        }
    }
}

extension View {
    @ViewBuilder
    func jijmThreadChromeSurface<S: InsettableShape>(
        in shape: S,
        fillOpacity: Double = 0.65,
        shadowOpacity: Double = 0.12,
        interactive: Bool = false
    ) -> some View {
        if #available(iOS 26.0, *) {
            glassEffect(.regular.interactive(interactive), in: shape)
        } else {
            background {
                shape.fill(.ultraThinMaterial)
                    .overlay { shape.fill(Theme.field.opacity(fillOpacity)) }
                    .overlay { shape.strokeBorder(Theme.line, lineWidth: 0.5) }
                    .shadow(color: .black.opacity(shadowOpacity), radius: 6, y: 3)
                    .allowsHitTesting(false)
            }
        }
    }
}
