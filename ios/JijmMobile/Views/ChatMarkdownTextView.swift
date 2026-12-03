import MarkdownView
import SwiftUI
import UIKit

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
        view.linkHandler = { payload, _, _ in
            switch payload {
            case .url(let url):
                context.coordinator.openURL(url)
            case .string(let string):
                guard let url = URL(string: string) else { return }
                context.coordinator.openURL(url)
            }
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

        private static let throttleInterval: TimeInterval = 1 / 20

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
            let elapsed = Date().timeIntervalSince(lastApplyDate)
            guard elapsed < Self.throttleInterval else {
                apply(on: view)
                return
            }
            scheduledTask = Task { @MainActor [weak self, weak view] in
                try? await Task.sleep(
                    nanoseconds: UInt64((Self.throttleInterval - elapsed) * 1_000_000_000)
                )
                guard let self, !Task.isCancelled, let view else { return }
                scheduledTask = nil
                apply(on: view)
            }
        }

        private func apply(on view: MarkdownStreamView) {
            guard let markdown = targetMarkdown, let theme = targetTheme else { return }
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
