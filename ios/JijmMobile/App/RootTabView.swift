import SwiftUI

enum RootTab: Hashable, CaseIterable {
    case bot
    case chats
    case computer
    case settings

    /// The phone opening tab stays 对话 even though Bot is first in the bar.
    static let defaultPhoneSelection: RootTab = .chats

    var title: String {
        switch self {
        case .bot: return "Bot"
        case .chats: return "对话"
        case .computer: return "电脑"
        case .settings: return "设置"
        }
    }

    var systemImage: String {
        switch self {
        case .bot: return "sparkles"
        case .chats: return "bubble.left"
        case .computer: return "display"
        case .settings: return "gearshape"
        }
    }

    var accessibilityID: String {
        switch self {
        case .bot: return "tab.bot"
        case .chats: return "tab.chats"
        case .computer: return "tab.computer"
        case .settings: return "tab.settings"
        }
    }
}

struct RootTabView: View {
    @Environment(AppModel.self) private var model
    @State private var selection: RootTab = RootTab.defaultPhoneSelection
    @State private var openChatID: String?
    /// A bot conversation requested by a notification. The Bot tab owns the
    /// rows that the ordinary list hides, so the tap has to land there.
    @State private var botChatID: String?
    @State private var notifications = AttentionNotifications.shared

    var body: some View {
        TabView(selection: $selection) {
            ForEach(RootTab.allCases, id: \.self) { tab in
                tabContent(tab)
                    .tabItem {
                        Label(tab.title, systemImage: tab.systemImage)
                            .accessibilityIdentifier(tab.accessibilityID)
                    }
                    .tag(tab)
            }
        }
        .tint(Theme.accent)
        .toolbarBackground(Theme.background, for: .tabBar)
        .toolbarBackground(.visible, for: .tabBar)
        // A safe-area inset pushes the page down instead of covering its
        // header. Long error text wraps in full and the bar dismisses itself.
        .safeAreaInset(edge: .top, spacing: 0) {
            if let notice = model.notice {
                NoticeBar(text: notice) {
                    model.dismissNotice()
                }
                .padding(.horizontal, 16)
                .padding(.top, 4)
                .transition(.opacity.combined(with: .move(edge: .top)))
            }
        }
        .animation(.easeInOut(duration: 0.16), value: model.notice)
        .task(id: model.notice) {
            guard let notice = model.notice else { return }
            // Long errors get more reading time; never linger forever.
            let seconds = min(12, 5 + Double(notice.count) / 12)
            try? await Task.sleep(nanoseconds: UInt64(seconds * 1_000_000_000))
            guard !Task.isCancelled else { return }
            model.dismissNotice()
        }
        // A notification tap lands here whether the app was cold-started or
        // already running (the delegate stores it and this view consumes it).
        .task {
            openChat(fromNotification: notifications.consumePendingChat())
        }
        .onChange(of: notifications.pendingChatID) { _, chatID in
            openChat(fromNotification: chatID)
            notifications.pendingChatID = nil
        }
        // The tab tap is the only observable t0 for a Bot entry: the selection
        // binding changes before PhoneBotView's body runs. Trace-only; the
        // guard inside BotEntryTrace keeps an untraced launch a no-op. The
        // chats tab uses the same capture as the plain TabView-switch control.
        .onChange(of: selection) { _, tab in
            guard BotEntryTrace.enabled else { return }
            switch tab {
            case .bot:
                let botChatID = model.botProjects.first?.botChatID
                BotEntryTrace.beginTabEntry(
                    tag: "bot",
                    botChatID: botChatID,
                    threadLoadedBefore: botChatID.map { model.isThreadLoaded($0) }
                )
            case .chats:
                BotEntryTrace.beginTabEntry(
                    tag: "chats", botChatID: nil, threadLoadedBefore: nil
                )
            default:
                break
            }
        }
    }

    /// The phone root iterates `RootTab.allCases`, so the enum declares the
    /// tab order once and the bar cannot drift from it.
    @ViewBuilder
    private func tabContent(_ tab: RootTab) -> some View {
        switch tab {
        case .bot: PhoneBotView(openChatID: $botChatID)
        case .chats: ChatsTab(openChatID: $openChatID)
        case .computer: ComputerTab()
        case .settings: SettingsView()
        }
    }

    private func openChat(fromNotification chatID: String?) {
        guard let chatID else { return }
        // A bot conversation has no row in 对话, so its notification opens
        // the Bot tab and pushes the full chat there. Everything else keeps
        // the ordinary list -> chat path.
        if model.isBotChat(chatID) {
            botChatID = chatID
            selection = .bot
        } else {
            selection = .chats
            openChatID = chatID
        }
    }
}

struct NoticeBar: View {
    let text: String
    let onDismiss: () -> Void

    var body: some View {
        Button(action: onDismiss) {
            HStack(alignment: .top, spacing: 7) {
                Image(systemName: "exclamationmark.circle")
                    .font(.system(size: 12))
                    .padding(.top, 1)
                // No line limit: an error is read in full, never clipped.
                Text(text)
                    .font(Theme.text(12))
                    .multilineTextAlignment(.leading)
                    .fixedSize(horizontal: false, vertical: true)
                Spacer(minLength: 0)
            }
            .foregroundStyle(Theme.danger)
            .padding(.horizontal, 12)
            .padding(.vertical, 8)
            .background(Theme.dangerSoft, in: RoundedRectangle(cornerRadius: 9, style: .continuous))
            .overlay {
                RoundedRectangle(cornerRadius: 9, style: .continuous)
                    .strokeBorder(Theme.line, lineWidth: 0.5)
            }
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityElement(children: .combine)
        .accessibilityIdentifier("app.notice")
        .accessibilityLabel(text)
        .accessibilityHint("点按关闭")
    }
}

/// Shows the same notice bar inside a sheet, where the root inset is covered
/// by the presentation. The auto-dismiss timer still runs at the root.
struct NoticeBannerModifier: ViewModifier {
    @Environment(AppModel.self) private var model

    func body(content: Content) -> some View {
        content.safeAreaInset(edge: .top, spacing: 0) {
            if let notice = model.notice {
                NoticeBar(text: notice) {
                    model.dismissNotice()
                }
                .padding(.horizontal, 16)
                .padding(.top, 4)
            }
        }
    }
}

extension View {
    func jijmNoticeBanner() -> some View {
        modifier(NoticeBannerModifier())
    }
}

struct ChatsTab: View {
    @Binding var openChatID: String?
    @State private var path: [AppRoute] = []

    var body: some View {
        NavigationStack(path: $path) {
            ChatsView { chatID in
                path.append(.chat(chatID))
            }
            .navigationDestination(for: AppRoute.self) { route in
                destination(for: route)
            }
        }
        .tint(Theme.accent)
        .onChange(of: openChatID) { _, chatID in
            open(chatID)
        }
        .onAppear {
            open(openChatID)
        }
    }

    /// A notification tap replaces the stack with that one conversation, so
    /// Back always returns to the chat list.
    private func open(_ chatID: String?) {
        guard let chatID else { return }
        openChatID = nil
        path = [.chat(chatID)]
    }

    @ViewBuilder
    private func destination(for route: AppRoute) -> some View {
        switch route {
        case .chat(let chatID):
            ChatView(chatID: chatID)
        case .workbench(let chatID):
            WorkbenchView(chatID: chatID)
        }
    }
}

struct ComputerTab: View {
    var body: some View {
        NavigationStack {
            ComputerView()
        }
        .tint(Theme.accent)
    }
}
