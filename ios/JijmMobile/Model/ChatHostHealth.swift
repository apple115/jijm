import Foundation

/// The chat's bound host, reduced to the three states a person's own message
/// row distinguishes. It mirrors the desktop's `remoteChatHealth`: an open link
/// is online, a link that is dialing or opening is connecting, and everything
/// else is offline with the last error the link reported.
enum ChatHostHealth: Equatable, Sendable {
    case online
    case connecting(lastError: String?)
    case offline(lastError: String?)

    var isOnline: Bool {
        if case .online = self { return true }
        return false
    }

    /// The state a row shows while the host is not online: still connecting,
    /// or away with the reason it went away.
    var isConnecting: Bool {
        if case .connecting = self { return true }
        return false
    }

    /// One connection state mapped to the health a row reads.
    static func from(_ state: ConnectionState) -> ChatHostHealth {
        switch state {
        case .ready:
            return .online
        case .connecting, .authenticating, .reconnecting:
            return .connecting(lastError: nil)
        case .failed(let message):
            return .offline(lastError: message.isEmpty ? nil : message)
        case .unpaired, .disconnected:
            return .offline(lastError: nil)
        }
    }
}

/// The line under one of the person's own rows. This is the desktop's
/// `chatUserExecLabel` rule: a recorded result stays true while its host is
/// away, and everything else reads as 连接中 or 等待 host instead of claiming
/// the host is executing a row it has not reached yet.
enum ChatUserExecLabel {
    static func text(for status: ItemSyncStatus?, health: ChatHostHealth) -> String? {
        guard let status else { return nil }
        if health.isOnline { return status.label }
        switch status {
        case .done, .failed, .interrupted:
            // A recorded result is history, not a live claim.
            return status.label
        case .pendingSync, .queued, .waitingAttachment, .running:
            return health.isConnecting ? "连接中" : "等待 host"
        }
    }

    /// The longer explanation the desktop keeps in its tooltip. The phone has
    /// no tooltip on this row yet, so the text only feeds accessibility.
    static func tip(for status: ItemSyncStatus?, health: ChatHostHealth) -> String? {
        guard let status else { return nil }
        let lastError: String?
        switch health {
        case .online:
            return nil
        case .connecting(let error), .offline(let error):
            lastError = error
        }
        switch status {
        case .done, .failed, .interrupted:
            return nil
        case .pendingSync, .queued, .waitingAttachment, .running:
            var text: String
            if health.isConnecting {
                text = "正在连接 host，连接后消息会送到"
                if let lastError { text += "\n上次错误：" + lastError }
            } else {
                text = "绑定的 host 离线；消息会在它上线后执行"
                if let lastError { text += "\n" + lastError }
            }
            return text
        }
    }
}
