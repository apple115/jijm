import MarkdownView
import SwiftUI
import Textual
import UIKit
import WebKit

/// One top-level Mermaid fence found by `MermaidMarkdownSplitter`.
///
/// `code` is the diagram source without the fences; `source` is the original
/// fenced block, used as the visible fallback so a failed render never leaves
/// an empty hole in the conversation.
struct MermaidDiagramBlock: Identifiable, Equatable {
    /// The opening line's zero-based index in the message.
    let id: Int
    let code: String
    let source: String
}

enum MermaidMarkdownSegment: Equatable {
    case markdown(String)
    case diagram(MermaidDiagramBlock)
}

/// Splits assistant Markdown around closed, top-level Mermaid fences.
///
/// Only a fence whose opening line is exactly ```mermaid (case-insensitive,
/// optional trailing spaces, column 0) and which has a later closing ```
/// line is a diagram. Everything else stays in the Markdown stream, so a
/// fence that is still streaming keeps showing as a code block.
enum MermaidMarkdownSplitter {
    static func split(_ markdown: String) -> [MermaidMarkdownSegment] {
        let lines = markdown.components(separatedBy: "\n")
        var segments: [MermaidMarkdownSegment] = []
        var markdownLines: [String] = []
        var lineIndex = 0
        var foundDiagram = false

        func flushMarkdown() {
            let text = markdownLines.joined(separator: "\n")
            if !text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                segments.append(.markdown(text))
            }
            markdownLines.removeAll(keepingCapacity: true)
        }

        while lineIndex < lines.count {
            guard isOpeningFence(lines[lineIndex]) else {
                markdownLines.append(lines[lineIndex])
                lineIndex += 1
                continue
            }

            var closingIndex = lineIndex + 1
            while closingIndex < lines.count, !isClosingFence(lines[closingIndex]) {
                closingIndex += 1
            }
            guard closingIndex < lines.count else {
                // The closing fence has not arrived yet. Keep the opening
                // line in the Markdown so the stream still reads as code.
                markdownLines.append(lines[lineIndex])
                lineIndex += 1
                continue
            }

            flushMarkdown()
            let code = lines[(lineIndex + 1)..<closingIndex].joined(separator: "\n")
            let source = lines[lineIndex...closingIndex].joined(separator: "\n")
            segments.append(.diagram(
                MermaidDiagramBlock(id: lineIndex, code: code, source: source)
            ))
            foundDiagram = true
            lineIndex = closingIndex + 1
        }

        flushMarkdown()
        // No diagram means the exact original string goes to StructuredText.
        // This also keeps an unclosed/streaming fence byte-for-byte unchanged.
        if !foundDiagram {
            return [.markdown(markdown)]
        }
        return segments
    }

    private static func isOpeningFence(_ line: String) -> Bool {
        withoutCarriageReturn(line).range(
            of: "^```mermaid *$",
            options: [.regularExpression, .caseInsensitive]
        ) != nil
    }

    private static func isClosingFence(_ line: String) -> Bool {
        withoutCarriageReturn(line).range(
            of: "^```[ \\t]*$",
            options: [.regularExpression]
        ) != nil
    }

    private static func withoutCarriageReturn(_ line: String) -> String {
        line.hasSuffix("\r") ? String(line.dropLast()) : line
    }
}

/// Assistant Markdown with closed Mermaid fences replaced by live diagrams.
/// Ordinary messages take the same single `StructuredText` path as before.
struct MermaidMarkdownText: View {
    let markdown: String
    let accessibilityIdentifier: String
    var bodyFont: Font = Theme.text(13)
    var isStreaming = false
    var onOpenDiagram: (MermaidDiagramBlock) -> Void = { _ in }

    private static let markdownTheme: MarkdownTheme = {
        var theme = MarkdownTheme.default
        let body = UIFont.preferredFont(forTextStyle: .body)
        theme.fonts.body = body
        theme.fonts.bold = UIFont.systemFont(ofSize: body.pointSize, weight: .semibold)
        theme.fonts.italic = UIFont.italicSystemFont(ofSize: body.pointSize)
        theme.fonts.code = UIFont.monospacedSystemFont(
            ofSize: ceil(body.pointSize * 0.85),
            weight: .regular
        )
        theme.fonts.codeInline = UIFont.monospacedSystemFont(
            ofSize: body.pointSize,
            weight: .regular
        )
        theme.fonts.largeTitle = UIFont.systemFont(ofSize: body.pointSize, weight: .bold)
        theme.fonts.title = UIFont.systemFont(ofSize: body.pointSize, weight: .bold)
        theme.fonts.footnote = UIFont.preferredFont(forTextStyle: .footnote)
        theme.colors.body = UIColor(Theme.text)
        theme.colors.highlight = UIColor(Theme.signal)
        theme.colors.emphasis = UIColor(Theme.signal)
        theme.colors.code = UIColor(Theme.text)
        theme.colors.codeBackground = UIColor(Theme.raise)
        theme.colors.codeBlockBackground = UIColor(Theme.raise)
        theme.colors.codeBlockBarBackground = UIColor(Theme.raise)
        theme.colors.selectionBackground = UIColor(Theme.signal).withAlphaComponent(0.2)
        theme.spacings.paragraph = 8
        theme.spacings.headingBefore = 10
        theme.spacings.general = 6
        theme.spacings.list = 4
        theme.spacings.cell = 24
        theme.spacings.final = 8
        theme.table.borderColor = UIColor(Theme.line)
        theme.table.headerBackgroundColor = UIColor(Theme.raise)
        theme.table.cellBackgroundColor = .clear
        theme.table.stripeCellBackgroundColor = UIColor(Theme.raise).withAlphaComponent(0.4)
        return theme
    }()

    private var segments: [MermaidMarkdownSegment] {
        MermaidMarkdownSplitter.split(markdown)
    }

    private var hasDiagram: Bool {
        segments.contains {
            if case .diagram = $0 { return true }
            return false
        }
    }

    var body: some View {
        content
    }

    @ViewBuilder
    private var content: some View {
        if hasDiagram {
            VStack(alignment: .leading, spacing: 6) {
                ForEach(Array(segments.enumerated()), id: \.offset) { _, segment in
                    switch segment {
                    case .markdown(let text):
                        markdownText(text)
                    case .diagram(let diagram):
                        Button {
                            onOpenDiagram(diagram)
                        } label: {
                            VStack(alignment: .leading, spacing: 4) {
                                HStack(spacing: 6) {
                                    Text("Mermaid")
                                        .font(Theme.text(10.5, weight: .medium))
                                        .foregroundStyle(Theme.faint)

                                    Spacer(minLength: 8)

                                    Image(systemName: "arrow.up.left.and.arrow.down.right")
                                        .font(.system(size: 11.5, weight: .medium))
                                        .foregroundStyle(Theme.faint)
                                }
                                .padding(.horizontal, 2)

                                MermaidDiagramView(diagram: diagram)
                            }
                            .contentShape(Rectangle())
                            .overlay {
                                // The wrapped UIView is not interactive, but
                                // this SwiftUI layer guarantees the tap reaches
                                // the button for the large view.
                                Color.clear.contentShape(Rectangle())
                            }
                        }
                        .buttonStyle(.plain)
                        .contentShape(Rectangle())
                        .accessibilityIdentifier("chat.mermaid")
                        .accessibilityLabel("放大 Mermaid 图表")
                    }
                }
            }
            .accessibilityElement(children: .contain)
            .accessibilityIdentifier(accessibilityIdentifier)
        } else {
            markdownText(markdown)
        }
    }

    private func markdownText(_ text: String) -> some View {
        ChatMarkdownTextView(
            markdown: text,
            theme: Self.markdownTheme,
            isStreaming: isStreaming
        )
        .frame(maxWidth: .infinity, alignment: .topLeading)
        .accessibilityElement(children: .ignore)
        .accessibilityIdentifier(accessibilityIdentifier)
        .accessibilityLabel(text)
    }
}

/// Renders one Mermaid block in a transparent, non-scrolling WKWebView and
/// reports the height the page measured. The parent chat owns scrolling.
struct MermaidDiagramView: View {
    let diagram: MermaidDiagramBlock
    var maxRenderedHeight: CGFloat = 2400
    var onMeasuredHeight: (CGFloat) -> Void = { _ in }

    @Environment(\.colorScheme) private var colorScheme
    @State private var width: CGFloat = 0
    @State private var state: RenderState = .loading
    @State private var measuredHeight: CGFloat = 0

    private enum RenderState: Equatable {
        case loading
        case ready
        case failed(String)
    }

    private var displayHeight: CGFloat {
        max(1, min(measuredHeight, maxRenderedHeight))
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 4) {
            if state == .ready {
                webView
                    .frame(height: displayHeight)
            } else {
                fallback
                webView
                    .frame(height: 1)
                    .opacity(0)
                    .accessibilityHidden(true)
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .background {
            GeometryReader { proxy in
                Color.clear
                    .onAppear { updateWidth(proxy.size.width) }
                    .onChange(of: proxy.size.width) { _, newWidth in
                        updateWidth(newWidth)
                    }
            }
        }
    }

    private var webView: some View {
        MermaidWebView(
            code: diagram.code,
            width: width,
            dark: colorScheme == .dark,
            onMeasured: { height in
                measuredHeight = height
                state = .ready
                onMeasuredHeight(height)
            },
            onError: { message in
                state = .failed(message)
            }
        )
    }

    /// The original fence, followed by a short reason when the diagram failed.
    /// This is deliberately the Markdown code block, not a blank placeholder.
    private var fallback: some View {
        VStack(alignment: .leading, spacing: 4) {
            StructuredText(markdown: diagram.source)
                .textual.structuredTextStyle(MarkdownStyle.structured)
                .textual.highlighterTheme(MarkdownStyle.codeTheme)
                .font(Theme.text(15))
                .lineSpacing(4)
                .foregroundStyle(Theme.text)
                .fixedSize(horizontal: false, vertical: true)

            switch state {
            case .loading:
                HStack(spacing: 5) {
                    ProgressView()
                        .controlSize(.mini)
                    Text("正在渲染 Mermaid…")
                        .font(Theme.text(11))
                }
                .foregroundStyle(Theme.faint)
            case .failed(let message):
                Text(message)
                    .font(Theme.text(11))
                    .foregroundStyle(Theme.danger)
                    .lineLimit(3)
            case .ready:
                EmptyView()
            }
        }
    }

    private func updateWidth(_ newWidth: CGFloat) {
        let rounded = max(1, newWidth.rounded())
        guard abs(rounded - width) >= 1 else { return }
        width = rounded
        if case .failed = state {
            state = .loading
        }
    }
}

/// A full-screen view of the same source at the screen width. The diagram is
/// rendered by another WKWebView and a zoom/pan canvas replaces the old
/// vertical ScrollView, so tall charts stay draggable at fit scale too.
struct MermaidDiagramFullScreenView: View {
    let diagram: MermaidDiagramBlock
    let onClose: () -> Void

    var body: some View {
        VStack(spacing: 0) {
            HStack(spacing: 8) {
                Text("Mermaid")
                    .font(Theme.text(16, weight: .semibold))
                    .foregroundStyle(Theme.text)
                    .accessibilityIdentifier("chat.mermaid.large")
                    .accessibilityLabel("Mermaid 图表")

                Spacer(minLength: 8)

                Button {
                    UIPasteboard.general.string = diagram.code
                } label: {
                    Image(systemName: "doc.on.doc")
                        .font(.system(size: 16, weight: .medium))
                        .foregroundStyle(Theme.accent)
                        .frame(width: 44, height: 44)
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityIdentifier("chat.mermaid.copy")
                .accessibilityLabel("复制 Mermaid 源码")

                Button(action: onClose) {
                    Image(systemName: "xmark")
                        .font(.system(size: 15, weight: .semibold))
                        .foregroundStyle(Theme.muted)
                        .frame(width: 44, height: 44)
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityIdentifier("chat.mermaid.close")
                .accessibilityLabel("关闭 Mermaid 图表")
            }
            .padding(.horizontal, 12)
            .frame(height: 52)
            .background(Theme.background)

            Hairline()

            MermaidZoomCanvas(diagram: diagram)
                .background(Theme.background)
        }
        .background(Theme.background.ignoresSafeArea())
        .statusBarHidden(true)
    }
}

/// Zoom/pan canvas for the enlarged diagram. The header lives outside this
/// view, so its buttons never compete with the canvas gestures.
private struct MermaidZoomCanvas: View {
    let diagram: MermaidDiagramBlock

    @State private var zoom: CGFloat = 1
    @State private var offset: CGSize = .zero
    @State private var pinchBase: CGFloat = 1
    @State private var dragBaseOffset: CGSize?
    @State private var contentHeight: CGFloat = 0

    private let minZoom: CGFloat = 0.5
    private let maxZoom: CGFloat = 6
    private let horizontalMargin: CGFloat = 16

    private var zoomPercent: String {
        "\(Int((zoom * 100).rounded()))%"
    }

    var body: some View {
        GeometryReader { proxy in
            let viewport = proxy.size
            let contentWidth = max(1, viewport.width - horizontalMargin * 2)

            ZStack(alignment: .bottom) {
                canvas(viewport: viewport, contentWidth: contentWidth)

                controls(viewport: viewport, contentWidth: contentWidth)
                    .padding(.bottom, 14)
            }
            .onChange(of: viewport) { _, _ in
                offset = boundedOffset(
                    offset,
                    viewport: viewport,
                    contentWidth: contentWidth,
                    at: zoom
                )
            }
            .onChange(of: contentHeight) { _, _ in
                offset = boundedOffset(
                    offset,
                    viewport: viewport,
                    contentWidth: contentWidth,
                    at: zoom
                )
            }
        }
    }

    private func canvas(viewport: CGSize, contentWidth: CGFloat) -> some View {
        ZStack {
            MermaidDiagramView(
                diagram: diagram,
                maxRenderedHeight: 10_000,
                onMeasuredHeight: { height in
                    contentHeight = height
                }
            )
            .frame(width: contentWidth)
            .scaleEffect(zoom)
            .offset(boundedOffset(
                offset,
                viewport: viewport,
                contentWidth: contentWidth,
                at: zoom
            ))
        }
        .frame(width: viewport.width, height: viewport.height)
        .contentShape(Rectangle())
        .clipped()
        .gesture(dragGesture(viewport: viewport, contentWidth: contentWidth))
        .simultaneousGesture(
            magnifyGesture(viewport: viewport, contentWidth: contentWidth)
        )
        .onTapGesture(count: 2) {
            let target: CGFloat = zoom > 1.01 ? 1 : 2
            withAnimation(.easeInOut(duration: 0.2)) {
                zoom = target
                pinchBase = target
                offset = .zero
            }
        }
    }

    private func controls(viewport: CGSize, contentWidth: CGFloat) -> some View {
        HStack(spacing: 0) {
            controlButton(
                symbol: "minus.magnifyingglass",
                identifier: "chat.mermaid.zoomOut",
                label: "缩小"
            ) {
                setZoom(
                    zoom / 1.25,
                    viewport: viewport,
                    contentWidth: contentWidth
                )
            }

            controlDivider

            Text(zoomPercent)
                .font(Theme.mono(11.5, weight: .medium))
                .foregroundStyle(Theme.muted)
                .frame(minWidth: 48, minHeight: 40)
                .accessibilityIdentifier("chat.mermaid.zoom")
                .accessibilityLabel(zoomPercent)

            controlDivider

            controlButton(
                symbol: "plus.magnifyingglass",
                identifier: "chat.mermaid.zoomIn",
                label: "放大"
            ) {
                setZoom(
                    zoom * 1.25,
                    viewport: viewport,
                    contentWidth: contentWidth
                )
            }

            controlDivider

            controlButton(
                symbol: "arrow.down.right.and.arrow.up.left",
                identifier: "chat.mermaid.fit",
                label: "适应屏幕"
            ) {
                setZoom(
                    1,
                    viewport: viewport,
                    contentWidth: contentWidth,
                    resetOffset: true
                )
            }
        }
        .padding(.horizontal, 3)
        .background(Theme.surface, in: Capsule())
        .overlay {
            Capsule().strokeBorder(Theme.line, lineWidth: 0.5)
        }
        .shadow(color: Theme.panelShadow, radius: 8, y: 2)
    }

    private var controlDivider: some View {
        Rectangle()
            .fill(Theme.line)
            .frame(width: 0.5, height: 20)
    }

    private func controlButton(
        symbol: String,
        identifier: String,
        label: String,
        action: @escaping () -> Void
    ) -> some View {
        Button(action: action) {
            Image(systemName: symbol)
                .font(.system(size: 14, weight: .medium))
                .foregroundStyle(Theme.text)
                .frame(width: 44, height: 40)
                .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier(identifier)
        .accessibilityLabel(label)
    }

    private func dragGesture(viewport: CGSize, contentWidth: CGFloat) -> some Gesture {
        DragGesture(minimumDistance: 1)
            .onChanged { value in
                if dragBaseOffset == nil {
                    dragBaseOffset = offset
                }
                let base = dragBaseOffset ?? offset
                let proposed = CGSize(
                    width: base.width + value.translation.width,
                    height: base.height + value.translation.height
                )
                offset = boundedOffset(
                    proposed,
                    viewport: viewport,
                    contentWidth: contentWidth,
                    at: zoom
                )
            }
            .onEnded { _ in
                dragBaseOffset = nil
                offset = boundedOffset(
                    offset,
                    viewport: viewport,
                    contentWidth: contentWidth,
                    at: zoom
                )
            }
    }

    private func magnifyGesture(viewport: CGSize, contentWidth: CGFloat) -> some Gesture {
        MagnifyGesture()
            .onChanged { value in
                let target = min(maxZoom, max(minZoom, pinchBase * value.magnification))
                zoom = target
                offset = boundedOffset(
                    offset,
                    viewport: viewport,
                    contentWidth: contentWidth,
                    at: target
                )
            }
            .onEnded { _ in
                pinchBase = zoom
                offset = boundedOffset(
                    offset,
                    viewport: viewport,
                    contentWidth: contentWidth,
                    at: zoom
                )
            }
    }

    private func setZoom(
        _ value: CGFloat,
        viewport: CGSize,
        contentWidth: CGFloat,
        resetOffset: Bool = false
    ) {
        let target = min(maxZoom, max(minZoom, value))
        withAnimation(.easeInOut(duration: 0.16)) {
            zoom = target
            pinchBase = target
            offset = resetOffset ? .zero : boundedOffset(
                offset,
                viewport: viewport,
                contentWidth: contentWidth,
                at: target
            )
        }
    }

    /// Content is centered while it is smaller than the viewport; once it is
    /// larger, the offset is clamped so an edge can reach the viewport edge but
    /// the diagram can never be dragged completely away.
    private func boundedOffset(
        _ proposed: CGSize,
        viewport: CGSize,
        contentWidth: CGFloat,
        at scale: CGFloat
    ) -> CGSize {
        let scaledWidth = max(1, contentWidth * scale)
        let scaledHeight = max(1, contentHeight * scale)
        let maxX = max(0, (scaledWidth - viewport.width) / 2)
        let maxY = max(0, (scaledHeight - viewport.height) / 2)
        return CGSize(
            width: min(max(proposed.width, -maxX), maxX),
            height: min(max(proposed.height, -maxY), maxY)
        )
    }
}

private struct MermaidWebView: UIViewRepresentable {
    let code: String
    let width: CGFloat
    let dark: Bool
    let onMeasured: (CGFloat) -> Void
    let onError: (String) -> Void

    func makeCoordinator() -> Coordinator {
        Coordinator(self)
    }

    func makeUIView(context: Context) -> WKWebView {
        let configuration = WKWebViewConfiguration()
        configuration.websiteDataStore = .nonPersistent()
        configuration.defaultWebpagePreferences.allowsContentJavaScript = true

        let webView = WKWebView(frame: .zero, configuration: configuration)
        webView.isOpaque = false
        webView.backgroundColor = .clear
        webView.scrollView.backgroundColor = .clear
        webView.scrollView.isScrollEnabled = false
        webView.scrollView.bounces = false
        webView.scrollView.contentInsetAdjustmentBehavior = .never
        webView.isUserInteractionEnabled = false
        webView.navigationDelegate = context.coordinator

        context.coordinator.attach(webView)
        return webView
    }

    func updateUIView(_ webView: WKWebView, context: Context) {
        context.coordinator.update(
            code: code,
            width: width,
            dark: dark,
            onMeasured: onMeasured,
            onError: onError
        )
    }

    static func dismantleUIView(_ webView: WKWebView, coordinator: Coordinator) {
        webView.stopLoading()
        webView.navigationDelegate = nil
        coordinator.cancel()
    }

    final class Coordinator: NSObject, WKNavigationDelegate {
        private weak var webView: WKWebView?
        private var code = ""
        private var width: CGFloat = 0
        private var dark = false
        private var onMeasured: (CGFloat) -> Void = { _ in }
        private var onError: (String) -> Void = { _ in }
        private var loaded = false
        private var loading = false
        private var generation = 0
        private var lastRenderKey: String?

        init(_ parent: MermaidWebView) {
            code = parent.code
            width = parent.width
            dark = parent.dark
            onMeasured = parent.onMeasured
            onError = parent.onError
        }

        func attach(_ webView: WKWebView) {
            self.webView = webView
            loadPage()
        }

        func update(
            code: String,
            width: CGFloat,
            dark: Bool,
            onMeasured: @escaping (CGFloat) -> Void,
            onError: @escaping (String) -> Void
        ) {
            self.code = code
            self.width = width
            self.dark = dark
            self.onMeasured = onMeasured
            self.onError = onError
            if loaded {
                renderIfNeeded()
            } else {
                loadPage()
            }
        }

        func cancel() {
            generation += 1
            webView = nil
        }

        private func loadPage() {
            guard let webView, !loaded, !loading else { return }
            guard let url = Bundle.main.url(
                forResource: "index",
                withExtension: "html",
                subdirectory: "mermaid"
            ) else {
                reportError("找不到 Mermaid 页面")
                return
            }
            loading = true
            webView.loadFileURL(
                url,
                allowingReadAccessTo: url.deletingLastPathComponent()
            )
        }

        private func renderIfNeeded() {
            guard let webView, loaded, width >= 1, !code.isEmpty else { return }
            let theme = dark ? "dark" : "default"
            let key = "\(Int(width))|\(theme)|\(code)"
            guard key != lastRenderKey else { return }
            lastRenderKey = key
            generation += 1
            let currentGeneration = generation
            let renderID = "jijm-diagram-\(currentGeneration)"

            let script = """
            const host = document.getElementById('host');
            if (!host) {
              return { error: 'Mermaid 页面缺少 host 元素' };
            }
            try {
              if (document.fonts && document.fonts.ready) {
                await document.fonts.ready;
              }
              host.style.width = width + 'px';
              mermaid.initialize({
                startOnLoad: false,
                securityLevel: 'strict',
                theme: theme,
                fontFamily: font,
                flowchart: { useMaxWidth: true },
                sequence: { useMaxWidth: true }
              });
              const { svg } = await mermaid.render(renderID, code);
              host.innerHTML = svg;
              const rect = host.getBoundingClientRect();
              return { w: Math.ceil(rect.width), h: Math.ceil(rect.height) };
            } catch (error) {
              return { error: String((error && error.message) || error) };
            }
            """

            webView.callAsyncJavaScript(
                script,
                arguments: [
                    "code": code,
                    "width": Double(width),
                    "theme": theme,
                    "font": "-apple-system",
                    "renderID": renderID,
                ],
                in: nil,
                in: .page,
                completionHandler: { [weak self] result in
                    DispatchQueue.main.async {
                        guard let self, self.generation == currentGeneration else { return }
                        switch result {
                        case .failure(let error):
                            self.reportError(MermaidDiagramError.text(error.localizedDescription))
                        case .success(let value):
                            guard let payload = value as? [String: Any] else {
                                self.reportError("Mermaid 渲染失败：页面没有返回尺寸")
                                return
                            }
                            if let message = payload["error"] as? String,
                               !message.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                                self.reportError(MermaidDiagramError.text(message))
                                return
                            }
                            let height = (payload["h"] as? NSNumber)?.doubleValue
                                ?? (payload["h"] as? Double)
                            guard let height, height.isFinite, height >= 1 else {
                                self.reportError("Mermaid 渲染失败：图表尺寸无效")
                                return
                            }
                            self.onMeasured(CGFloat(height))
                        }
                    }
                }
            )
        }

        private func reportError(_ message: String) {
            lastRenderKey = nil
            onError(message)
        }

        func webView(_ webView: WKWebView, didFinish navigation: WKNavigation!) {
            loading = false
            loaded = true
            renderIfNeeded()
        }

        func webView(
            _ webView: WKWebView,
            didFail navigation: WKNavigation!,
            withError error: Error
        ) {
            loading = false
            reportError(MermaidDiagramError.text(error.localizedDescription))
        }

        func webView(
            _ webView: WKWebView,
            didFailProvisionalNavigation navigation: WKNavigation!,
            withError error: Error
        ) {
            loading = false
            reportError(MermaidDiagramError.text(error.localizedDescription))
        }

        func webViewWebContentProcessDidTerminate(_ webView: WKWebView) {
            loaded = false
            loading = false
            lastRenderKey = nil
            reportError("Mermaid 页面已停止响应")
        }
    }
}

private enum MermaidDiagramError {
    static func text(_ message: String) -> String {
        let collapsed = message
            .split(whereSeparator: { $0.isWhitespace })
            .joined(separator: " ")
        let limited = collapsed.count > 240
            ? String(collapsed.prefix(240)) + "…"
            : collapsed
        return "Mermaid 渲染失败：\(limited)"
    }
}
