import SwiftUI

struct PhoneRootView: View {
    @Environment(AppModel.self) private var model
    @State private var path: [AppRoute] = []
    @State private var screenCastTarget: ScreenCastTarget?
    @State private var showShell = false
    @State private var gitPickerProject: ChatFilter?
    @State private var pendingGitRoute: AppRoute?
    @State private var notifications = AttentionNotifications.shared

    var body: some View {
        VStack(spacing: 0) {
            // The banner takes layout space above the stack: an inset on the
            // NavigationStack would draw over a chat's own header and hide
            // its back button until the notice cleared.
            if let notice = model.notice {
                NoticeBar(
                    text: notice,
                    onRetry: model.noticeHasRetry ? { await model.retryNotice() } : nil
                ) {
                    model.dismissNotice()
                }
                .padding(.horizontal, 16)
                .padding(.top, 4)
                .padding(.bottom, 6)
                .transition(.opacity.combined(with: .move(edge: .top)))
            }
            NavigationStack(path: $path) {
                chats()
                .navigationDestination(for: AppRoute.self) { route in
                    destination(for: route)
                }
            }
            .sheet(item: $gitPickerProject, onDismiss: openSelectedGit) { project in
                if let projectID = project.project {
                    GitWorkspacePicker(projectID: projectID, title: project.label) { repo in
                        guard pendingGitRoute == nil else { return }
                        pendingGitRoute = .projectGit(projectID: projectID, repo: repo, title: project.label)
                        gitPickerProject = nil
                    }
                }
            }
            .fullScreenCover(item: $screenCastTarget) { target in
                ScreenCastView(hostID: target.id) {
                    screenCastTarget = nil
                }
            }
            .fullScreenCover(isPresented: $showShell) {
                ShellView()
                    .jijmNoticeBanner()
            }
            .tint(Theme.accent)
        }
        .background(Theme.background.ignoresSafeArea())
        .animation(.easeInOut(duration: 0.16), value: model.notice)
        .task(id: model.notice) {
            guard let notice = model.notice else { return }
            // A retryable failure gives the user time to reach the button;
            // otherwise long errors get more reading time, never forever.
            let seconds = model.noticeHasRetry ? 15 : min(12, 5 + Double(notice.count) / 12)
            try? await Task.sleep(nanoseconds: UInt64(seconds * 1_000_000_000))
            guard !Task.isCancelled else { return }
            model.dismissNotice()
        }
        .task {
            openChat(fromNotification: notifications.consumePendingChat())
        }
        .onChange(of: notifications.pendingChatID) { _, chatID in
            openChat(fromNotification: chatID)
            notifications.pendingChatID = nil
        }
        .onChange(of: model.migratedChatIDs) { _, migrated in
            guard !migrated.isEmpty else { return }
            path = path.map { route in
                switch route {
                case .chat(let id):
                    return .chat(migrated[id] ?? id)
                case .workbench(let id):
                    return .workbench(chatID: migrated[id] ?? id)
                default:
                    return route
                }
            }
        }
    }

    private func chats(projectHistory: ChatFilter? = nil) -> some View {
        ChatsView(
            onOpenChat: { chatID in
                path.append(.chat(chatID))
            },
            onOpenBot: { projectID in
                beginBotEntry(projectID)
                path.append(.bot(projectID))
            },
            onOpenSettings: {
                path.append(.settings)
            },
            onOpenScreenCast: {
                guard let hostID = model.screenCastMenuHostID else { return }
                screenCastTarget = ScreenCastTarget(id: hostID)
            },
            onOpenShell: { showShell = true },
            onOpenProjectTerminal: { projectID, address in
                path.append(.projectTerminal(projectID: projectID, address: address))
            },
            onOpenProjectGit: { gitPickerProject = $0 },
            projectHistory: projectHistory,
            onOpenProjectHistory: { path.append(.projectHistory($0)) }
        )
    }

    @ViewBuilder
    private func destination(for route: AppRoute) -> some View {
        switch route {
        case .chat(let chatID):
            ChatView(
                chatID: chatID,
                onOpenWorkbench: { path.append(.workbench(chatID: chatID)) }
            ) { nextID in
                if case .chat = path.last { path[path.count - 1] = .chat(nextID) }
            }
        case .workbench(let chatID):
            WorkbenchView(chatID: chatID)
        case .projectTerminal(let projectID, let address):
            ProjectTerminalView(projectID: projectID, address: address)
                .jijmInteractiveBack()
        case .projectGit(let projectID, let repo, let title):
            GitChangesView(projectID: projectID, repo: repo)
                .background(Theme.background.ignoresSafeArea())
                .navigationTitle("Git · \(title)")
                .navigationBarTitleDisplayMode(.inline)
                .toolbar(.visible, for: .navigationBar)
        case .bot(let projectID):
            PhoneBotView(projectID: projectID) {
                pop()
            } onOpenChat: { chatID in
                path.append(.chat(chatID))
            }
        case .projectHistory(let project):
            chats(projectHistory: project)
        case .settings:
            SettingsView {
                pop()
            }
        }
    }

    private func openSelectedGit() {
        guard let route = pendingGitRoute else { return }
        pendingGitRoute = nil
        path.append(route)
    }

    private func pop() {
        guard !path.isEmpty else { return }
        path.removeLast()
    }

    private struct ScreenCastTarget: Identifiable {
        let id: String
    }

    private func openChat(fromNotification chatID: String?) {
        guard let chatID else { return }
        path = [.chat(chatID)]
    }

    /// The bot row tap is the observable t0 for a Bot entry. Trace-only; the
    /// guard inside BotEntryTrace keeps an untraced launch a no-op.
    private func beginBotEntry(_ projectID: String) {
        guard BotEntryTrace.enabled else { return }
        let botChatID = model.botProjects.first { $0.id == projectID }?.botChatID
        BotEntryTrace.beginTabEntry(
            tag: "bot",
            botChatID: botChatID,
            threadLoadedBefore: botChatID.map { model.isThreadLoaded($0) }
        )
    }
}

struct NoticeBar: View {
    let text: String
    var onRetry: (() async -> Void)? = nil
    let onDismiss: () -> Void

    private var isTransient: Bool { onRetry != nil }

    var body: some View {
        HStack(alignment: .center, spacing: 8) {
            Button(action: onDismiss) {
                HStack(alignment: .top, spacing: 7) {
                    Image(systemName: isTransient ? "exclamationmark.arrow.circlepath" : "exclamationmark.circle")
                        .font(.system(size: 12))
                        .padding(.top, 1)
                    // No line limit: an error is read in full, never clipped.
                    Text(text)
                        .font(Theme.text(12))
                        .multilineTextAlignment(.leading)
                        .fixedSize(horizontal: false, vertical: true)
                }
                .foregroundStyle(isTransient ? Theme.warn : Theme.danger)
                .frame(maxWidth: .infinity, alignment: .leading)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityIdentifier("app.notice")
            .accessibilityLabel(text)
            .accessibilityHint("点按关闭")

            if let onRetry {
                Button {
                    Task { await onRetry() }
                } label: {
                    Text("重试")
                        .font(Theme.text(12, weight: .medium))
                        .foregroundStyle(Theme.text)
                        .padding(.horizontal, 10)
                        .padding(.vertical, 4)
                        .background(Theme.raise, in: Capsule())
                }
                .buttonStyle(.plain)
                .accessibilityIdentifier("app.notice.retry")
                .accessibilityLabel("重试")
                .accessibilityHint("重新执行刚才的操作")
            }
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 8)
        .background(
            isTransient ? Theme.warnSoft : Theme.dangerSoft,
            in: RoundedRectangle(cornerRadius: 9, style: .continuous)
        )
        .overlay {
            RoundedRectangle(cornerRadius: 9, style: .continuous)
                .strokeBorder(Theme.line, lineWidth: 0.5)
        }
    }
}

/// Shows the same notice bar inside a sheet, where the root inset is covered
/// by the presentation. The auto-dismiss timer still runs at the root.
struct NoticeBannerModifier: ViewModifier {
    @Environment(AppModel.self) private var model

    func body(content: Content) -> some View {
        content.safeAreaInset(edge: .top, spacing: 0) {
            if let notice = model.notice {
                NoticeBar(
                    text: notice,
                    onRetry: model.noticeHasRetry ? { await model.retryNotice() } : nil
                ) {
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
