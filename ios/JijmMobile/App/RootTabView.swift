import SwiftUI

enum RootTab: Hashable {
    case chats
    case runs
    case computer
    case settings
}

struct RootTabView: View {
    @Environment(AppModel.self) private var model
    @State private var selection: RootTab = .chats
    @State private var openChatID: String?
    @State private var notifications = AttentionNotifications.shared

    var body: some View {
        TabView(selection: $selection) {
            ChatsTab(openChatID: $openChatID)
                .tabItem {
                    Label("对话", systemImage: "bubble.left")
                        .accessibilityIdentifier("tab.chats")
                }
                .tag(RootTab.chats)

            RunsTab()
                .tabItem {
                    Label("运行", systemImage: "play.rectangle")
                        .accessibilityIdentifier("tab.runs")
                }
                .tag(RootTab.runs)

            ComputerTab()
                .tabItem {
                    Label("电脑", systemImage: "display")
                        .accessibilityIdentifier("tab.computer")
                }
                .tag(RootTab.computer)

            SettingsView()
                .tabItem {
                    Label("设置", systemImage: "gearshape")
                        .accessibilityIdentifier("tab.settings")
                }
                .tag(RootTab.settings)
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
    }

    private func openChat(fromNotification chatID: String?) {
        guard let chatID else { return }
        selection = .chats
        openChatID = chatID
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
        case .run(let runID, let backTitle):
            RunView(runID: runID, backTitle: backTitle)
        }
    }
}

struct RunsTab: View {
    var body: some View {
        NavigationStack {
            RunsView()
                .navigationDestination(for: AppRoute.self) { route in
                    switch route {
                    case .chat(let chatID):
                        ChatView(chatID: chatID)
                    case .run(let runID, let backTitle):
                        RunView(runID: runID, backTitle: backTitle)
                    }
                }
        }
        .tint(Theme.accent)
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
