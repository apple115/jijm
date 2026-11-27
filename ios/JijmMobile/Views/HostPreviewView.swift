import SwiftUI
import WebKit

extension View {
    func hostPreviewLinks(client: @escaping @MainActor () -> (any JijmClientProtocol)?) -> some View {
        modifier(HostPreviewLinks(client: client))
    }

    func chatLinks(
        chatID: String,
        projectID: String?,
        client: @escaping @MainActor () -> (any JijmClientProtocol)?,
        onOpenFile: @escaping (ChatFileLinkTarget) -> Void,
        onOpenImage: @escaping (ChatImageLinkTarget) -> Void
    ) -> some View {
        modifier(ChatLinksModifier(
            chatID: chatID,
            projectID: projectID,
            client: client,
            onOpenFile: onOpenFile,
            onOpenImage: onOpenImage
        ))
    }
}

struct HostPreviewRequest: Identifiable {
    let id = UUID()
    let target: HostPreviewTarget
    let client: (any JijmClientProtocol)?
}

private struct HostPreviewLinks: ViewModifier {
    let client: @MainActor () -> (any JijmClientProtocol)?
    @State private var request: HostPreviewRequest?

    func body(content: Content) -> some View {
        content
            .environment(\.openURL, OpenURLAction { url in
                guard let target = HostPreviewTarget(url) else { return .systemAction }
                request = HostPreviewRequest(target: target, client: client())
                return .handled
            })
            .sheet(item: $request) { request in
                HostPreviewView(target: request.target, client: request.client)
            }
    }
}

private struct ChatLinksModifier: ViewModifier {
    let chatID: String
    let projectID: String?
    let client: @MainActor () -> (any JijmClientProtocol)?
    let onOpenFile: (ChatFileLinkTarget) -> Void
    let onOpenImage: (ChatImageLinkTarget) -> Void
    @State private var previewRequest: HostPreviewRequest?

    func body(content: Content) -> some View {
        content
            .environment(\.openURL, OpenURLAction { url in
                if let target = HostPreviewTarget(url) {
                    previewRequest = HostPreviewRequest(target: target, client: client())
                    return .handled
                }
                switch ChatLinkDestination.parse(url) {
                case .image(let path, let name):
                    onOpenImage(ChatImageLinkTarget(
                        chatID: chatID,
                        projectID: projectID,
                        path: path,
                        name: name
                    ))
                    return .handled
                case .file(let path, let line, let anchor, let isDirectory):
                    onOpenFile(ChatFileLinkTarget(
                        chatID: chatID,
                        projectID: projectID,
                        path: path,
                        line: line,
                        anchor: anchor,
                        isDirectory: isDirectory
                    ))
                    return .handled
                case .headingAnchor, .ignored:
                    return .handled
                case .external:
                    return .systemAction
                }
            })
            .sheet(item: $previewRequest) { request in
                HostPreviewView(target: request.target, client: request.client)
            }
    }
}

struct HostPreviewView: View {
    @Environment(\.dismiss) private var dismiss
    let target: HostPreviewTarget
    let client: (any JijmClientProtocol)?
    @State private var proxy: HostPreviewProxy?
    @State private var error: String?
    @State private var attempt = 0

    var body: some View {
        NavigationStack {
            Group {
                if let error {
                    ContentUnavailableView {
                        Label("无法打开网页", systemImage: "exclamationmark.circle")
                    } description: {
                        Text(error)
                    } actions: {
                        Button("重试") {
                            proxy?.stop()
                            proxy = nil
                            self.error = nil
                            attempt += 1
                        }
                    }
                } else if proxy != nil {
                    PreviewWebView(url: target.url) { error in
                        self.error = error.localizedDescription
                    }
                } else {
                    ProgressView("正在连接宿主机…")
                }
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)
            .navigationTitle(Text(verbatim: "\(target.host == "::1" ? "[::1]" : target.host):\(target.port)"))
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button("关闭") { dismiss() }
                        .accessibilityIdentifier("hostPreview.close")
                }
            }
        }
        .task(id: attempt) {
            do {
                let started = try await HostPreviewProxy.start(target: target, client: client)
                if Task.isCancelled {
                    started.stop()
                } else {
                    proxy = started
                }
            } catch {
                if !Task.isCancelled { self.error = error.localizedDescription }
            }
        }
        .onDisappear {
            proxy?.stop()
            proxy = nil
        }
    }
}

private struct PreviewWebView: UIViewRepresentable {
    let url: URL
    var onError: (Error) -> Void

    func makeCoordinator() -> Coordinator {
        Coordinator(onError: onError)
    }

    func makeUIView(context: Context) -> WKWebView {
        let configuration = WKWebViewConfiguration()
        configuration.websiteDataStore = .nonPersistent()
        let view = WKWebView(frame: .zero, configuration: configuration)
        view.navigationDelegate = context.coordinator
        view.allowsBackForwardNavigationGestures = true
        view.load(URLRequest(url: url))
        return view
    }

    func updateUIView(_ webView: WKWebView, context: Context) {
        context.coordinator.onError = onError
    }

    final class Coordinator: NSObject, WKNavigationDelegate {
        var onError: (Error) -> Void

        init(onError: @escaping (Error) -> Void) {
            self.onError = onError
        }

        func webView(_ webView: WKWebView, decidePolicyFor action: WKNavigationAction) async -> WKNavigationActionPolicy {
            guard let scheme = action.request.url?.scheme, scheme == "http" || scheme == "https" else { return .cancel }
            if action.targetFrame == nil {
                webView.load(action.request)
                return .cancel
            }
            return .allow
        }

        func webView(_ webView: WKWebView, didFailProvisionalNavigation navigation: WKNavigation!, withError error: Error) {
            if (error as? URLError)?.code != .cancelled { onError(error) }
        }

        func webView(_ webView: WKWebView, didFail navigation: WKNavigation!, withError error: Error) {
            if (error as? URLError)?.code != .cancelled { onError(error) }
        }
    }
}
