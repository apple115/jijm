import MarkdownView
import SwiftUI
import UIKit

// A scroll view can deliver the same delayed touchesEnded twice to the
// Markdown label. Reset on the next touch, without competing for the tap.
private final class LinkTouchObserver: UIGestureRecognizer {
    var opened = false

    override func touchesBegan(_ touches: Set<UITouch>, with event: UIEvent) {
        opened = false
        state = .failed
    }
}

struct ChatMarkdownTextView: UIViewRepresentable {
    let markdown: String
    let theme: MarkdownTheme
    var isStreaming = false

    @Environment(\.openURL) private var openURL

    func makeCoordinator() -> Coordinator {
        Coordinator()
    }

    func makeUIView(context: Context) -> MarkdownStreamView {
        let view = MarkdownStreamView()
        view.theme = theme
        view.setContentHuggingPriority(.required, for: .vertical)
        view.setContentCompressionResistancePriority(.required, for: .vertical)
        view.setContentHuggingPriority(.defaultLow, for: .horizontal)
        view.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
        context.coordinator.openURL = openURL
        let touch = LinkTouchObserver()
        view.addGestureRecognizer(touch)
        view.linkHandler = { [coordinator = context.coordinator] payload, _, _ in
            guard !touch.opened else { return }
            let url: URL?
            switch payload {
            case .url(let value): url = value
            case .string(let string): url = URL(string: string)
            }
            guard let url else { return }
            touch.opened = true
            coordinator.openURL(url)
        }
        return view
    }

    func updateUIView(_ view: MarkdownStreamView, context: Context) {
        context.coordinator.openURL = openURL
        view.isStreaming = isStreaming
        context.coordinator.update(
            view: view,
            markdown: markdown,
            theme: theme,
            isStreaming: isStreaming
        )
    }

    static func dismantleUIView(_ view: MarkdownStreamView, coordinator: Coordinator) {
        coordinator.cancel()
        view.linkHandler = nil
    }

    func sizeThatFits(
        _ proposal: ProposedViewSize,
        uiView: MarkdownStreamView,
        context: Context
    ) -> CGSize? {
        context.coordinator.sizeThatFits(proposal, for: uiView)
    }

    @MainActor
    final class Coordinator {
        var openURL = OpenURLAction { _ in .systemAction }

        private var targetMarkdown: String?
        private var targetTheme: MarkdownTheme?
        private var targetIsStreaming = false
        private var hasContent = false
        private var width: CGFloat = 0
        private var lastApplyDate = Date.distantPast
        private var scheduledTask: Task<Void, Never>?

        func update(
            view: MarkdownStreamView,
            markdown: String,
            theme: MarkdownTheme,
            isStreaming: Bool
        ) {
            guard !hasContent
                || targetMarkdown != markdown
                || targetTheme != theme
                || targetIsStreaming != isStreaming else {
                return
            }
            targetMarkdown = markdown
            targetTheme = theme
            targetIsStreaming = isStreaming
            requestApply(on: view)
        }

        func cancel() {
            scheduledTask?.cancel()
            scheduledTask = nil
        }

        func sizeThatFits(_ proposal: ProposedViewSize, for view: MarkdownTextView) -> CGSize? {
            if proposal.width == 0 {
                return .zero
            }
            let fittingWidth: CGFloat
            if let proposed = proposal.width, proposed.isFinite, proposed > 0 {
                fittingWidth = proposed
                width = proposed
            } else if width > 0 {
                fittingWidth = width
            } else if view.bounds.width > 0 {
                fittingWidth = view.bounds.width
            } else {
                return nil
            }
            return CGSize(
                width: fittingWidth,
                height: ceil(view.boundingSize(for: fittingWidth).height)
            )
        }

        private func requestApply(on view: MarkdownStreamView) {
            guard scheduledTask == nil else { return }
            let interval = PowerMonitor.shared.tier.markdownThrottleInterval
            let elapsed = Date().timeIntervalSince(lastApplyDate)
            guard elapsed < interval else {
                apply(on: view)
                return
            }
            scheduledTask = Task { @MainActor [weak self, weak view] in
                try? await Task.sleep(
                    nanoseconds: UInt64((interval - elapsed) * 1_000_000_000)
                )
                guard let self, !Task.isCancelled, let view else { return }
                scheduledTask = nil
                apply(on: view)
            }
        }

        private func apply(on view: MarkdownStreamView) {
            guard let markdown = targetMarkdown, let theme = targetTheme else { return }
            EnergyMonitor.shared.recordMarkdownApply()
            let isStreaming = targetIsStreaming
            let content = MarkdownContent(
                markdown: markdown,
                theme: theme,
                isStreaming: isStreaming
            )
            if hasContent, isStreaming, view.theme == theme {
                view.setContent(content)
            } else {
                view.setContentImmediately(content, theme: theme)
            }
            hasContent = true
            lastApplyDate = Date()
        }
    }
}
