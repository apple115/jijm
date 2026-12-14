import Foundation

struct HostPreviewTarget: Sendable {
    let url: URL
    let host: String
    let port: UInt16

    init?(_ url: URL) {
        guard let host = url.host(percentEncoded: false)?.lowercased(),
              let scheme = url.scheme?.lowercased(), scheme == "http" || scheme == "https",
              let port = url.port.flatMap(UInt16.init(exactly:)), port >= 1024 else { return nil }
        switch host {
        case "localhost", "127.0.0.1", "::1":
            self.url = url
            self.host = host
        case "0.0.0.0":
            guard var components = URLComponents(url: url, resolvingAgainstBaseURL: false) else { return nil }
            components.host = "127.0.0.1"
            guard let localURL = components.url else { return nil }
            self.url = localURL
            self.host = "127.0.0.1"
        default:
            return nil
        }
        self.port = port
    }

    func applying(origin: String) -> URL? {
        guard let originComponents = URLComponents(string: origin),
              let scheme = originComponents.scheme, !scheme.isEmpty,
              let encodedHost = originComponents.encodedHost, !encodedHost.isEmpty,
              var targetComponents = URLComponents(url: url, resolvingAgainstBaseURL: false) else {
            return nil
        }
        targetComponents.scheme = scheme
        targetComponents.encodedHost = encodedHost
        targetComponents.port = originComponents.port
        return targetComponents.url
    }
}

enum HostPreviewError: LocalizedError, Equatable {
    case hostOffline
    case hostOutdated
    case noPreviewAddress
    case targetUnavailable
    case requestFailed(String)

    var errorDescription: String? {
        switch self {
        case .hostOffline:
            return "请先连接这个对话或终端的宿主机。"
        case .hostOutdated:
            return "宿主机版本较旧，尚未支持 Tailscale 直连预览。请先更新宿主机上的 jijm / jijm-host。"
        case .noPreviewAddress:
            return "宿主机没有可用的 Tailscale 或局域网地址，无法建立直连预览。"
        case .targetUnavailable:
            return "宿主机打不开这个端口。请确认网页服务仍在运行。"
        case .requestFailed(let message):
            return message.isEmpty ? "无法打开宿主机预览。" : message
        }
    }
}

final class HostPreviewSession: @unchecked Sendable {
    let url: URL
    let externalURL: URL
    let displayHost: String
    let port: Int
    let isTailscale: Bool

    private let lock = NSLock()
    private var onStop: (@Sendable () -> Void)?

    init(
        url: URL,
        externalURL: URL,
        displayHost: String,
        port: Int,
        isTailscale: Bool,
        onStop: (@Sendable () -> Void)? = nil
    ) {
        self.url = url
        self.externalURL = externalURL
        self.displayHost = displayHost
        self.port = port
        self.isTailscale = isTailscale
        self.onStop = onStop
    }

    deinit { stop() }

    func stop() {
        let stopAction = lock.withLock {
            let current = onStop
            onStop = nil
            return current
        }
        stopAction?()
    }
}

enum HostPreviewResolver {
    static func replyUsesTailscaleAddress(host: String, tailscale: Bool?) -> Bool {
        if tailscale == true { return true }
        return ConnectionPath.kind(of: host) == .tailscale
    }

    static func open(
        target: HostPreviewTarget,
        client: (any JijmClientProtocol)?
    ) async throws -> HostPreviewSession {
        guard let client, await client.currentState().isReady else {
            throw HostPreviewError.hostOffline
        }
        let reply: PreviewOpenPayload
        do {
            reply = try await client.openPreview(host: target.host, port: Int(target.port))
        } catch let error as JijmClientError {
            switch error.code {
            case "target_unavailable":
                throw HostPreviewError.targetUnavailable
            case "no_preview_address":
                throw HostPreviewError.noPreviewAddress
            case "unsupported":
                throw HostPreviewError.hostOutdated
            case "bad_request" where (error.message ?? "").localizedCaseInsensitiveContains("unknown method"):
                throw HostPreviewError.hostOutdated
            case "not_connected", "disconnected":
                throw HostPreviewError.hostOffline
            default:
                throw HostPreviewError.requestFailed(error.message ?? error.code)
            }
        } catch is CancellationError {
            throw CancellationError()
        } catch {
            throw HostPreviewError.requestFailed(error.localizedDescription)
        }

        guard let remoteURL = target.applying(origin: reply.url) else {
            throw HostPreviewError.requestFailed("宿主机返回了无效的预览地址")
        }
        let displayHost = reply.host.isEmpty ? (remoteURL.host(percentEncoded: false) ?? target.host) : reply.host
        let port = reply.port > 0 ? reply.port : Int(target.port)
        let isTailscale = reply.tailscale ?? false
        let replyUsesTailscale = replyUsesTailscaleAddress(host: displayHost, tailscale: reply.tailscale)

        #if JIJM_EMBEDDED_TS
        let connectionUsesEmbeddedTailscale: Bool
        if case .embeddedTailscale = await client.currentConnectionPath() {
            connectionUsesEmbeddedTailscale = true
        } else {
            connectionUsesEmbeddedTailscale = false
        }
        let embeddedTailscaleReady = await MainActor.run {
            EmbeddedTailscale.shared.mode == .embedded && EmbeddedTailscale.shared.state == .ready
        }
        if embeddedTailscaleReady, replyUsesTailscale || connectionUsesEmbeddedTailscale {
            let bridge: EmbeddedTailscalePreviewBridge = try await withCheckedThrowingContinuation { continuation in
                DispatchQueue.global(qos: .userInitiated).async {
                    do {
                        let created = try EmbeddedTailscalePreviewBridge(host: displayHost, port: port)
                        continuation.resume(returning: created)
                    } catch {
                        continuation.resume(throwing: error)
                    }
                }
            }
            if Task.isCancelled {
                bridge.close()
                throw CancellationError()
            }
            guard let webViewURL = target.applying(origin: "http://127.0.0.1:\(bridge.localPort)") else {
                bridge.close()
                throw HostPreviewError.requestFailed("无法构造内嵌 Tailscale 本地预览地址")
            }
            ConnectionLog.shared.info(
                "preview open ok (embedded ts) target=\(target.host):\(target.port) remote=\(reply.url) local_port=\(bridge.localPort)"
            )
            return HostPreviewSession(
                url: webViewURL,
                externalURL: remoteURL,
                displayHost: displayHost,
                port: port,
                isTailscale: isTailscale,
                onStop: { bridge.close() }
            )
        }
        #endif

        // Serve the app from this device's loopback so the page keeps a
        // trustworthy origin; every byte still travels to the host itself.
        if let mirror = try? PreviewMirror(host: displayHost, port: UInt16(clamping: port)),
           let localURL = target.applying(origin: mirror.origin.absoluteString) {
            ConnectionLog.shared.info(
                "preview open ok (mirror) target=\(target.host):\(target.port) remote=\(reply.url) local_port=\(mirror.port)"
            )
            return HostPreviewSession(
                url: localURL,
                externalURL: remoteURL,
                displayHost: displayHost,
                port: port,
                isTailscale: isTailscale,
                onStop: { mirror.close() }
            )
        }
        ConnectionLog.shared.info("preview open ok target=\(target.host):\(target.port) url=\(reply.url) tailscale=\(isTailscale)")
        return HostPreviewSession(
            url: remoteURL,
            externalURL: remoteURL,
            displayHost: displayHost,
            port: port,
            isTailscale: isTailscale
        )
    }
}
