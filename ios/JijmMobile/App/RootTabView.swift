import SwiftUI

enum RootTab: Hashable {
    case chats
    case runs
    case settings
}

struct RootTabView: View {
    @Environment(AppModel.self) private var model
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
        .overlay(alignment: .top) {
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
    }
}

private struct NoticeBar: View {
    let text: String
    let onDismiss: () -> Void

    var body: some View {
        Button(action: onDismiss) {
            HStack(spacing: 7) {
                Image(systemName: "exclamationmark.circle")
                    .font(.system(size: 12))
                Text(text)
                    .font(Theme.text(12))
                    .lineLimit(2)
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
