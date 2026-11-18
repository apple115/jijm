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

/// The right-hand panel's remembered tab (spec 16.1). Whether the panel is
/// open is stored separately; the tab itself is pure, so a value left over
/// from an older build (the dropped chat tab) or a damaged default lands on
/// the sketch tab instead of an empty panel.
enum PadPanelState {
    static let defaultTab: PadRailTab = .sketch

    static func tab(from rawValue: String) -> PadRailTab {
        PadRailTab(rawValue: rawValue) ?? defaultTab
    }

    /// What the top bar's Bot entry does. The entry reveals the Bot pane and
    /// closes it again, so the three-way decision lives here where a unit test
    /// holds it instead of inside the button.
    static func botToggle(open: Bool, tab: PadRailTab) -> PadBotPanelAction {
        guard open else { return .openAndSelect }
        return tab == .bot ? .close : .select
    }
}

enum PadBotPanelAction: Equatable {
    case openAndSelect
    case select
    case close
}
