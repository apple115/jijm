import SwiftUI

/// The iPad root: a sketch page with the evidence rail beside it, never the
/// phone tab bar (spec 5, 11 phase 1). Layout comes from the window width, so
/// Split View and Stage Manager get the same three bands as rotation.
struct PadRootView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.scenePhase) private var scenePhase

    @AppStorage("jijm.pad.lastChatID") private var lastChatID = ""
    @State private var sketchStore = SketchStore()
    @State private var railTab: PadRailTab = .chat
    @State private var railCollapsed = false
    @State private var overlayOpen = false
    @State private var sheetOpen = false
    @State private var showSwitcher = false
    @State private var showSettings = false
    @State private var showPages = false
    @State private var requestedChatID: String?
    @State private var notifications = AttentionNotifications.shared

    private var currentChat: ChatSummary? {
        guard let chatID = model.currentChatID else { return nil }
        return model.chat(id: chatID)
    }

    var body: some View {
        GeometryReader { geometry in
            let mode = PadLayoutMode(width: geometry.size.width)

            VStack(spacing: 0) {
                topBar(mode: mode)

                if let notice = model.notice {
                    NoticeBar(text: notice) {
                        model.dismissNotice()
                    }
                    .padding(.horizontal, 16)
                    .padding(.top, 4)
                    .transition(.opacity.combined(with: .move(edge: .top)))
                }

                content(mode: mode)
            }
            .background(Theme.background)
            .animation(.easeInOut(duration: 0.16), value: model.notice)
            .animation(.easeOut(duration: 0.16), value: overlayOpen)
            .onAppear {
                resolveSession()
            }
            .onChange(of: model.chats) { _, _ in
                resolveSession()
            }
            .onChange(of: model.currentChatID) { _, chatID in
                guard let chatID else { return }
                lastChatID = chatID
                requestedChatID = nil
            }
            .onChange(of: scenePhase) { _, phase in
                // Backgrounding is a forced save point (spec 6.5).
                if phase != .active {
                    Task { await sketchStore.flush() }
                }
            }
            .task {
                await sketchStore.prepare()
            }
        }
        .background(Theme.background.ignoresSafeArea())
        .sheet(isPresented: $showSettings) {
            SettingsView()
                .jijmNoticeBanner()
                .presentationDetents([.large])
        }
        .sheet(isPresented: $showPages) {
            SketchPagesSheet(store: sketchStore)
                .presentationDetents([.large])
        }
        .task(id: model.notice) {
            guard let notice = model.notice else { return }
            // Long errors get more reading time; never linger forever.
            let seconds = min(12, 5 + Double(notice.count) / 12)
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
        .accessibilityElement(children: .contain)
        .accessibilityIdentifier("pad.root")
    }

    // MARK: - Session

    /// Restores the last current chat, then the most recent one (spec 5.3).
    /// This is local UI state: it only decides which chat to subscribe to.
    private func resolveSession() {
        guard model.currentChatID == nil, requestedChatID == nil else { return }
        let remembered = lastChatID.isEmpty ? nil : lastChatID
        guard let chatID = PadSessionState.resolveCurrentChat(
            chats: model.chats,
            lastChatID: remembered
        ) else { return }
        requestedChatID = chatID
        lastChatID = chatID
        Task { await model.openChat(chatID) }
    }

    private func selectChat(_ chatID: String) {
        showSwitcher = false
        guard model.currentChatID != chatID else { return }
        requestedChatID = chatID
        lastChatID = chatID
        Task { await model.openChat(chatID) }
    }

    private func openChat(fromNotification chatID: String?) {
        guard let chatID else { return }
        selectChat(chatID)
    }

    private func newChat() {
        showSwitcher = false
        Task {
            guard let chatID = await model.newChat(projectID: nil) else { return }
            lastChatID = chatID
        }
    }

    // MARK: - Top bar

    private func topBar(mode: PadLayoutMode) -> some View {
        HStack(spacing: 8) {
            HStack(spacing: 8) {
                Text("jijm")
                    .font(Theme.text(11.5, weight: .semibold))
                    .tracking(0.4)
                    .foregroundStyle(Theme.faint)

                Rectangle()
                    .fill(Theme.line)
                    .frame(width: 0.5, height: 16)

                pageTitleButton

                Text(sketchStore.saveState.label)
                    .font(Theme.text(11))
                    .foregroundStyle(Theme.faint)
                    .lineLimit(1)
                    .accessibilityIdentifier("pad.page.saveState")
            }
            .layoutPriority(1)

            Spacer(minLength: 8)

            chatButton
            hostStatusButton
            settingsButton

            if mode != .wide {
                railButton
            }
        }
        .padding(.horizontal, 16)
        .frame(height: 56)
        .background(Theme.background)
        .overlay(alignment: .bottom) {
            Hairline()
        }
        .accessibilityIdentifier("pad.topbar")
    }

    /// The page title is the page-sheet button (spec 5.3, 6.5).
    private var pageTitleButton: some View {
        Button {
            showPages = true
        } label: {
            HStack(spacing: 4) {
                Text(sketchStore.currentPage?.name ?? "草图")
                    .font(Theme.text(15, weight: .semibold))
                    .foregroundStyle(Theme.text)
                    .lineLimit(1)

                Image(systemName: "chevron.down")
                    .font(.system(size: 8, weight: .semibold))
                    .foregroundStyle(Theme.faint)
            }
            .frame(minHeight: 44)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier("pad.page.title")
        .accessibilityLabel(
            "\(sketchStore.currentPage?.name ?? "草图")，\(sketchStore.saveState.label)"
        )
        .accessibilityHint("打开草图页")
    }

    private var chatButton: some View {
        Button {
            showSwitcher.toggle()
        } label: {
            HStack(spacing: 5) {
                Text(currentChat?.title ?? "选择对话")
                    .font(Theme.text(13, weight: .medium))
                    .foregroundStyle(Theme.text)
                    .lineLimit(1)

                if model.hostEntries.count > 1,
                   let host = currentChat?.hostName,
                   !host.isEmpty {
                    Text(host)
                        .font(Theme.text(11))
                        .foregroundStyle(Theme.faint)
                        .lineLimit(1)
                }

                Image(systemName: "chevron.down")
                    .font(.system(size: 9, weight: .semibold))
                    .foregroundStyle(Theme.faint)
            }
            .padding(.horizontal, 10)
            .frame(height: 32)
            .background(Theme.surface, in: RoundedRectangle(cornerRadius: 9, style: .continuous))
            .overlay {
                RoundedRectangle(cornerRadius: 9, style: .continuous)
                    .strokeBorder(Theme.line, lineWidth: 0.5)
            }
            .frame(height: 44)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier("pad.chat.switcher")
        .accessibilityLabel(
            currentChat.map { "当前对话，\($0.title)" } ?? "选择对话"
        )
        .accessibilityHint("打开对话切换")
        .popover(isPresented: $showSwitcher, arrowEdge: .top) {
            PadChatSwitcher(
                onSelect: selectChat,
                onNewChat: newChat
            )
        }
    }

    private var connectionLabel: String {
        switch model.connection {
        case .ready: return "已连接"
        case .reconnecting: return "重连中"
        case .connecting, .authenticating: return "连接中"
        case .unpaired: return "未配对"
        case .disconnected: return "未连接"
        case .failed: return "连接失败"
        }
    }

    private var hostStatusButton: some View {
        Button {
            if model.pairing == nil {
                showSettings = true
            } else {
                model.connect()
            }
        } label: {
            HStack(spacing: 5) {
                Circle()
                    .fill(model.connection.isReady ? Theme.ok : Theme.idleDot)
                    .frame(width: 6, height: 6)

                Text(connectionLabel)
                    .font(Theme.text(11, weight: .medium))
                    .foregroundStyle(model.connection.isReady ? Theme.muted : Theme.warn)
                    .lineLimit(1)
            }
            .frame(minWidth: 44, minHeight: 44)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier("pad.host.status")
        .accessibilityLabel("host 状态，\(connectionLabel)")
        .accessibilityHint(
            model.connection.isReady
                ? ""
                : (model.pairing == nil ? "打开设置" : "点按重连")
        )
    }

    private var settingsButton: some View {
        Button {
            showSettings = true
        } label: {
            Image(systemName: "gearshape")
                .font(.system(size: 17, weight: .regular))
                .foregroundStyle(Theme.muted)
                .frame(width: 44, height: 44)
                .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier("pad.settings")
        .accessibilityLabel("设置")
    }

    private var railButton: some View {
        Button {
            withAnimation(.easeOut(duration: 0.16)) {
                overlayOpen.toggle()
            }
        } label: {
            Image(systemName: "sidebar.right")
                .font(.system(size: 17, weight: .regular))
                .foregroundStyle(Theme.muted)
                .frame(width: 44, height: 44)
                .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier("pad.rail.toggle")
        .accessibilityLabel("右栏")
    }

    // MARK: - Layout

    @ViewBuilder
    private func content(mode: PadLayoutMode) -> some View {
        switch mode {
        case .wide:
            HStack(spacing: 0) {
                canvas

                Rectangle()
                    .fill(Theme.line)
                    .frame(width: 0.5)

                if railCollapsed {
                    PadRailStrip(tab: $railTab) {
                        withAnimation(.easeOut(duration: 0.16)) {
                            railCollapsed = false
                        }
                    }
                } else {
                    PadRail(
                        tab: $railTab,
                        style: .wide,
                        onClose: {
                            withAnimation(.easeOut(duration: 0.16)) {
                                railCollapsed = true
                            }
                        },
                        onRequestSwitcher: { showSwitcher = true },
                        onNewChat: newChat
                    )
                    .frame(width: 380)
                }
            }

        case .overlay:
            ZStack(alignment: .trailing) {
                canvas

                if overlayOpen {
                    Theme.scrim
                        .ignoresSafeArea()
                        .onTapGesture {
                            withAnimation(.easeOut(duration: 0.16)) {
                                overlayOpen = false
                            }
                        }
                        .transition(.opacity)
                        .accessibilityIdentifier("pad.rail.scrim")
                        .accessibilityLabel("关闭右栏")
                        .accessibilityAddTraits(.isButton)

                    PadRail(
                        tab: $railTab,
                        style: .overlay,
                        onClose: {
                            withAnimation(.easeOut(duration: 0.16)) {
                                overlayOpen = false
                            }
                        },
                        onRequestSwitcher: { showSwitcher = true },
                        onNewChat: newChat,
                        onDismissDrag: {
                            withAnimation(.easeOut(duration: 0.16)) {
                                overlayOpen = false
                            }
                        }
                    )
                    .frame(width: 400)
                    .background(Theme.background)
                    .shadow(color: Theme.panelShadow, radius: 16, x: -4, y: 0)
                    .transition(.move(edge: .trailing))
                }
            }
            .clipped()

        case .sheet:
            canvas
                .fullScreenCover(isPresented: $sheetOpen) {
                    PadRail(
                        tab: $railTab,
                        style: .sheet,
                        onClose: { sheetOpen = false },
                        onRequestSwitcher: { showSwitcher = true },
                        onNewChat: newChat
                    )
                    .background(Theme.background.ignoresSafeArea())
                }
        }
    }

    private var canvas: some View {
        SketchWorkspaceView(chat: currentChat, store: sketchStore)
            .frame(maxWidth: .infinity, maxHeight: .infinity)
    }
}

/// The three width bands from spec 5.2. They are computed from the live window
/// width, so portrait, Split View and Stage Manager share one rule.
enum PadLayoutMode {
    case wide
    case overlay
    case sheet

    init(width: CGFloat) {
        if width >= 980 {
            self = .wide
        } else if width >= 700 {
            self = .overlay
        } else {
            self = .sheet
        }
    }
}

