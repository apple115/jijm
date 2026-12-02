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

extension ChatSummary {
    /// Rank in the activity section: 0 needs an answer, 1 needs approval,
    /// 2 blocked, 3 running, 4 quiet. Connectivity is deliberately not part
    /// of the rank: a host reconnecting for a moment must not move every row
    /// out of 动态 and back. The row itself shows “等待 host”.
    var activityRank: Int {
        guard !deletedRemotely else { return 4 }
        if needsAnswer { return 0 }
        if needsApproval { return 1 }
        if status == .blocked { return 2 }
        return status == .running ? 3 : 4
    }
}

/// The line under one of the person's own rows. Live progress is the
/// composer's stop pill, so only a row the host has not stored and a result
/// a retry can re-queue raise their own line.
enum ChatUserExecLabel {
    static func text(for status: ItemSyncStatus?, health: ChatHostHealth) -> String? {
        guard let status else { return nil }
        switch status {
        case .pendingSync:
            switch health {
            case .online: return "未同步"
            case .connecting: return "连接中"
            case .offline: return "等待 host"
            }
        case .failed, .interrupted:
            return "需要重试"
        case .queued, .waitingAttachment, .running, .done:
            return nil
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
