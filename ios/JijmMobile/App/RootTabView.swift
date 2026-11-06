import SwiftUI

enum RootTab: Hashable {
    case chats
    case runs
    case settings
}

struct RootTabView: View {
    @State private var selection: RootTab = .chats

    var body: some View {
        TabView(selection: $selection) {
            ChatsTab()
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
    }
}

struct ChatsTab: View {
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
