import Foundation

/// Pure decisions for the iPad shell's local session state.
///
/// The restored chat is UI state, not host state: it only decides which
/// conversation the workspace subscribes to on launch. A chat that no longer
/// exists is never returned.
enum PadSessionState {
    /// The chat to show on launch: the remembered one while it still exists,
    /// otherwise the most recently updated chat, otherwise nothing.
    static func resolveCurrentChat(chats: [ChatSummary], lastChatID: String?) -> String? {
        if let lastChatID, chats.contains(where: { $0.id == lastChatID }) {
            return lastChatID
        }
        return chats.max { left, right in
            if left.updatedMS != right.updatedMS {
                return left.updatedMS < right.updatedMS
            }
            // A stable tie-break keeps a relaunch from flipping between two
            // chats the host reported at the same time.
            return left.id > right.id
        }?.id
    }
}
