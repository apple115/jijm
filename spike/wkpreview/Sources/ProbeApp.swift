import SwiftUI
import WebKit

// Loads one URL in WKWebView and prints what the page can do there, so a
// preview design can be checked on a simulator instead of a real phone.
//
//   xcrun simctl launch --console-pty booted dev.jijm.wkpreview "http://[::1]:27319/"
//
// Every finding is printed as one WKPROBE line.
@main
struct ProbeApp: App {
    var body: some Scene {
        WindowGroup {
            ProbeView(url: ProbeView.argumentURL)
        }
    }
}

struct ProbeView: UIViewRepresentable {
    let url: URL

    static var argumentURL: URL {
        let raw = ProcessInfo.processInfo.arguments.dropFirst().first ?? "http://127.0.0.1:27319/"
        return URL(string: raw) ?? URL(string: "http://127.0.0.1:27319/")!
    }

    func makeCoordinator() -> Coordinator { Coordinator(url: url) }

    func makeUIView(context: Context) -> WKWebView {
        let configuration = WKWebViewConfiguration()
        let controller = WKUserContentController()
        controller.add(context.coordinator, name: "probe")
        let hook = """
        window.__probeErrors = [];
        window.addEventListener('error', e => window.__probeErrors.push(String(e.message)));
        window.addEventListener('unhandledrejection', e => window.__probeErrors.push(String(e.reason)));
        """
        controller.addUserScript(WKUserScript(source: hook, injectionTime: .atDocumentStart, forMainFrameOnly: false))
        configuration.userContentController = controller
        let view = WKWebView(frame: .zero, configuration: configuration)
        view.navigationDelegate = context.coordinator
        view.load(URLRequest(url: url))
        return view
    }

    func updateUIView(_ webView: WKWebView, context: Context) {}

    final class Coordinator: NSObject, WKNavigationDelegate, WKScriptMessageHandler {
        let url: URL
        private var reported = false

        init(url: URL) { self.url = url }

        func userContentController(_ controller: WKUserContentController, didReceive message: WKScriptMessage) {
            print("WKPROBE \(message.body)")
        }

        func webView(_ webView: WKWebView, didFinish navigation: WKNavigation!) {
            report(webView)
        }

        func webView(_ webView: WKWebView, didFail navigation: WKNavigation!, withError error: Error) {
            print("WKPROBE failed \(error.localizedDescription)")
        }

        private func report(_ webView: WKWebView) {
            guard !reported else { return }
            reported = true
            let script = """
            (function () {
              const walk = (doc, depth) => {
              if (depth === 0) return [];
              return [...doc.querySelectorAll('iframe')].flatMap(f => {
                let entry = { src: f.getAttribute('src'), text: -1, inner: [] };
                try {
                  if (f.contentDocument) {
                    entry.text = f.contentDocument.body.innerText.length;
                    entry.absolute = f.contentWindow.location.href;
                    entry.inner = walk(f.contentDocument, depth - 1);
                  }
                } catch (e) { entry.text = String(e) }
                return [entry];
              });
            };
            const frames = walk(document, 3);
              let storage = 'ok';
              try { localStorage.setItem('probe', '1'); if (localStorage.getItem('probe') !== '1') storage = 'mismatch' } catch (e) { storage = String(e) }
              const probe = {
                url: location.href,
                secure: isSecureContext,
                uuid: typeof crypto.randomUUID === 'function',
                subtle: !!(crypto.subtle && crypto.subtle.digest),
                serviceWorker: 'serviceWorker' in navigator,
                clipboard: !!(navigator.clipboard),
                storage: storage,
                title: document.title,
                text: document.body.innerText.length,
                frames: frames,
                errors: (window.__probeErrors || []).slice(0, 4)
              };
              window.webkit.messageHandlers.probe.postMessage(JSON.stringify(probe));
            })();
            """
            DispatchQueue.main.asyncAfter(deadline: .now() + 14) {
                webView.evaluateJavaScript(script) { _, error in
                    if let error { print("WKPROBE evaluate \(error.localizedDescription)") }
                }
            }
        }
    }
}
