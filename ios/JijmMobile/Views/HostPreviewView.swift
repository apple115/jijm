import SwiftUI
import UIKit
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
    @State private var session: HostPreviewSession?
    @State private var error: String?
    @State private var attempt = 0
    @State private var reloadToken = 0

    private var formattedTitle: String {
        if let session {
            let host = session.displayHost.contains(":") && !session.displayHost.hasPrefix("[")
                ? "[\(session.displayHost)]"
                : session.displayHost
            return "\(host):\(session.port)"
        }
        let host = target.host == "::1" ? "[::1]" : target.host
        return "\(host):\(target.port)"
    }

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
                            session?.stop()
                            session = nil
                            self.error = nil
                            attempt += 1
                        }
                    }
                } else if let session {
                    PreviewWebView(url: session.url, reloadToken: reloadToken) { errorMessage in
                        session.stop()
                        self.session = nil
                        self.error = errorMessage
                    }
                } else {
                    ProgressView("正在连接宿主机…")
                }
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)
            .navigationTitle(Text(verbatim: formattedTitle))
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button("关闭") { dismiss() }
                        .accessibilityIdentifier("hostPreview.close")
                }
                if let session {
                    ToolbarItemGroup(placement: .primaryAction) {
                        Button {
                            reloadToken += 1
                        } label: {
                            Label("刷新", systemImage: "arrow.clockwise")
                        }
                        .accessibilityIdentifier("hostPreview.reload")

                        Button {
                            UIApplication.shared.open(session.externalURL)
                        } label: {
                            Label("在 Safari 中打开", systemImage: "safari")
                        }
                        .accessibilityIdentifier("hostPreview.openSafari")
                    }
                }
            }
        }
        .task(id: attempt) {
            do {
                let resolved = try await HostPreviewResolver.open(target: target, client: client)
                if Task.isCancelled {
                    resolved.stop()
                } else {
                    session = resolved
                }
            } catch {
                if !Task.isCancelled { self.error = error.localizedDescription }
            }
        }
        .onDisappear {
            session?.stop()
            session = nil
        }
    }
}

private struct PreviewWebView: UIViewRepresentable {
    let url: URL
    let reloadToken: Int
    var onError: (String) -> Void

    func makeCoordinator() -> Coordinator {
        Coordinator(url: url, reloadToken: reloadToken, onError: onError)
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
        context.coordinator.url = url
        context.coordinator.onError = onError
        if context.coordinator.lastReloadToken != reloadToken {
            context.coordinator.lastReloadToken = reloadToken
            webView.reload()
        }
    }

    final class Coordinator: NSObject, WKNavigationDelegate {
        var url: URL
        var lastReloadToken: Int
        var onError: (String) -> Void

        init(url: URL, reloadToken: Int, onError: @escaping (String) -> Void) {
            self.url = url
            self.lastReloadToken = reloadToken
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
            let nsError = error as NSError
            if nsError.domain == NSURLErrorDomain, nsError.code == NSURLErrorCancelled {
                return
            }
            if nsError.domain == "WebKitErrorDomain", nsError.code == 102 {
                return
            }
            if nsError.domain == NSURLErrorDomain {
                switch nsError.code {
                case NSURLErrorCannotConnectToHost,
                     NSURLErrorTimedOut,
                     NSURLErrorNetworkConnectionLost,
                     NSURLErrorNotConnectedToInternet,
                     NSURLErrorCannotFindHost:
                    onError("\(error.localizedDescription)\n(\(url.absoluteString))\n请确认手机已开启 Tailscale，且宿主机防火墙放行了 Tailscale 网卡。")
                    return
                default:
                    break
                }
            }
            onError(error.localizedDescription)
        }
    }
}
