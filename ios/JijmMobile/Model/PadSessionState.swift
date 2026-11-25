import Foundation

enum PadSessionState {
    static func resolveCurrentChat(chats: [ChatSummary], lastChatID: String?) -> String? {
        if let lastChatID, chats.contains(where: { $0.id == lastChatID }) {
            return lastChatID
        }
        return chats.max { left, right in
            if left.updatedMS != right.updatedMS {
                return left.updatedMS < right.updatedMS
            }
            return left.id > right.id
        }?.id
    }
}
