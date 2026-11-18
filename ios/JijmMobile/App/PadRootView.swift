import SwiftUI

/// The iPad root (spec 16): chat is the primary surface at every width, and
/// the sketch, diff, terminal and computer live in the right-hand panel. The
/// panel's open state and tab are remembered; the sketch store is only loaded
/// the first time the sketch panel is opened (spec 16.4).
struct PadRootView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.scenePhase) private var scenePhase

    @AppStorage("jijm.pad.lastChatID") private var lastChatID = ""
    @AppStorage("jijm.pad.panelOpen") private var panelOpen = false
    @AppStorage("jijm.pad.panelTab") private var panelTabRaw = PadRailTab.sketch.rawValue
    @State private var sketchStore = SketchStore()
    @State private var sketchLoading = false
    @State private var showSwitcher = false
    @State private var showSettings = false
    @State private var requestedChatID: String?
    @State private var pendingBotPanel = false
    @State private var notifications = AttentionNotifications.shared

    private var currentChat: ChatSummary? {
        guard let chatID = model.currentChatID else { return nil }
        return model.chat(id: chatID)
    }

    private var panelTab: PadRailTab {
        PadPanelState.tab(from: panelTabRaw)
    }

    /// The binding the rail's segments and the strip write to, so the last tab
    /// survives a relaunch (spec 16.1).
    private var panelTabBinding: Binding<PadRailTab> {
        Binding(
            get: { PadPanelState.tab(from: panelTabRaw) },
            set: { panelTabRaw = $0.rawValue }
        )
    }

    /// True whenever a surface that reads the sketch store is on screen.
    private var sketchNeeded: Bool {
        panelOpen && panelTab == .sketch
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
            .onChange(of: showSwitcher) { _, open in
                // The switcher's Bot row waits for its popover to finish
                // dismissing before the panel presents: in the sheet band the
                // two are sibling presentations and a same-update swap is
                // refused.
                guard !open, pendingBotPanel else { return }
                pendingBotPanel = false
                openBotPanel()
            }
            .onChange(of: scenePhase) { _, phase in
                // Backgrounding is a forced save point (spec 6.5), but only
                // once the sketch store has actually been opened.
                guard phase != .active, sketchStore.isLoaded else { return }
                Task { await sketchStore.flush() }
            }
            .onChange(of: sketchNeeded, initial: true) { _, needed in
                guard needed else { return }
                prepareSketchIfNeeded()
            }
        }
        .background(Theme.background.ignoresSafeArea())
        .sheet(isPresented: $showSettings) {
            SettingsView()
                .jijmNoticeBanner()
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

    /// The sketch notebook is cold at launch; its pages, drawings and
    /// thumbnails only come off disk the first time the panel shows them
    /// (spec 16.4). One guarded task keeps a fast open/close toggle from
    /// racing two loads and minting an extra page.
    private func prepareSketchIfNeeded() {
        guard !sketchStore.isLoaded, !sketchLoading else { return }
        sketchLoading = true
        Task {
            await sketchStore.prepare()
            sketchLoading = false
        }
    }

    // MARK: - Top bar

    /// jijm, the current chat and the chrome. The page name and save state
    /// belong to the sketch panel now (spec 16.1).
    private func topBar(mode: PadLayoutMode) -> some View {
        HStack(spacing: 8) {
            HStack(spacing: 8) {
                Text("jijm")
                    .font(Theme.text(11.5, weight: .semibold))
                    .tracking(0.4)
                    .foregroundStyle(Theme.faint)
                    // The launch probe lives on the wordmark, not on the bar:
                    // an id on the bar would override every button id inside
                    // it. The wordmark is the element every band draws.
                    .accessibilityIdentifier("pad.topbar")

                Rectangle()
                    .fill(Theme.line)
                    .frame(width: 0.5, height: 16)

                chatButton
            }
            .layoutPriority(1)

            Spacer(minLength: 8)

            hostStatusButton
            settingsButton
            botButton(mode: mode)
            panelButton
        }
        .padding(.horizontal, 16)
        .frame(height: 56)
        .background(Theme.background)
        .overlay(alignment: .bottom) {
            Hairline()
        }
    }

    private var chatButton: some View {
        Button {
            showSwitcher.toggle()
        } label: {
            HStack(spacing: 5) {
                Text(currentChat?.title ?? "选择对话")
                    .font(Theme.text(13, weight: .medium))
                    .foregroundStyle(currentChat == nil ? Theme.faint : Theme.text)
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
                onNewChat: newChat,
                onOpenBot: {
                    pendingBotPanel = true
                    showSwitcher = false
                }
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

    /// The Bot entry. Bot is a panel surface, not a chat: a closed panel opens
    /// on its Bot segment, another open tab switches to it, and the entry
    /// closes a panel that is already showing Bot.
    private func botButton(mode: PadLayoutMode) -> some View {
        let active = panelOpen && panelTab == .bot

        return Button {
            switch PadPanelState.botToggle(open: panelOpen, tab: panelTab) {
            case .openAndSelect:
                openBotPanel()
            case .select:
                withAnimation(.easeOut(duration: 0.16)) {
                    panelTabRaw = PadRailTab.bot.rawValue
                }
            case .close:
                withAnimation(.easeOut(duration: 0.16)) {
                    panelOpen = false
                }
            }
        } label: {
            HStack(spacing: 5) {
                Image(systemName: "sparkles")
                    .font(.system(size: 17, weight: .regular))

                // Wide has room for the word; split and sheet keep the 44 pt
                // icon so the chat title and host status keep theirs.
                if mode == .wide {
                    Text("Bot")
                        .font(Theme.text(12, weight: .medium))
                        .lineLimit(1)
                }
            }
            .foregroundStyle(active ? Theme.accent : Theme.muted)
            .padding(.horizontal, mode == .wide ? 8 : 0)
            .frame(minWidth: 44, minHeight: 44)
            .background {
                if active {
                    RoundedRectangle(cornerRadius: 9, style: .continuous)
                        .fill(Theme.accentSoft)
                }
            }
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier("pad.bot.open")
        .accessibilityLabel(active ? "关闭 Bot 面板" : "打开 Bot 看板")
        .accessibilityHint(active ? "" : "项目 bot 的看板、目标和记忆")
    }

    private func openBotPanel() {
        withAnimation(.easeOut(duration: 0.16)) {
            panelTabRaw = PadRailTab.bot.rawValue
            panelOpen = true
        }
    }

    /// The panel toggle. Wide: rail ↔ 44 pt strip. Overlay and sheet:
    /// open/close the slide-over or the full-screen sheet (spec 16.2).
    private var panelButton: some View {
        Button {
            withAnimation(.easeOut(duration: 0.16)) {
                panelOpen.toggle()
            }
        } label: {
            Image(systemName: "sidebar.right")
                .font(.system(size: 17, weight: .regular))
                .foregroundStyle(panelOpen ? Theme.accent : Theme.muted)
                .frame(width: 44, height: 44)
                .background {
                    if panelOpen {
                        RoundedRectangle(cornerRadius: 9, style: .continuous)
                            .fill(Theme.accentSoft)
                    }
                }
                .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier("pad.rail.toggle")
        .accessibilityLabel(panelOpen ? "关闭面板" : "打开面板")
        .accessibilityHint("草图、Diff、终端和电脑")
    }

    // MARK: - Layout

    @ViewBuilder
    private func content(mode: PadLayoutMode) -> some View {
        switch mode {
        case .wide:
            HStack(spacing: 0) {
                chatSurface

                Rectangle()
                    .fill(Theme.line)
                    .frame(width: 0.5)

                if panelOpen {
                    rail(style: .wide)
                        .frame(width: 380)
                } else {
                    PadRailStrip(tab: panelTabBinding) {
                        withAnimation(.easeOut(duration: 0.16)) {
                            panelOpen = true
                        }
                    }
                }
            }

        case .overlay:
            ZStack(alignment: .trailing) {
                chatSurface

                if panelOpen {
                    Theme.scrim
                        .ignoresSafeArea()
                        .onTapGesture {
                            withAnimation(.easeOut(duration: 0.16)) {
                                panelOpen = false
                            }
                        }
                        .transition(.opacity)
                        .accessibilityIdentifier("pad.rail.scrim")
                        .accessibilityLabel("关闭右栏")
                        .accessibilityAddTraits(.isButton)

                    rail(style: .overlay)
                        .frame(width: 400)
                        .background(Theme.background)
                        .shadow(color: Theme.panelShadow, radius: 16, x: -4, y: 0)
                        .transition(.move(edge: .trailing))
                }
            }
            .clipped()

        case .sheet:
            chatSurface
                .fullScreenCover(isPresented: $panelOpen) {
                    rail(style: .sheet)
                        .background(Theme.background.ignoresSafeArea())
                }
        }
    }

    private func rail(style: PadRailStyle) -> some View {
        PadRail(
            tab: panelTabBinding,
            style: style,
            sketchStore: sketchStore,
            onClose: {
                withAnimation(.easeOut(duration: 0.16)) {
                    panelOpen = false
                }
            },
            onRequestSwitcher: { showSwitcher = true },
            onNewChat: newChat,
            onDismissDrag: style == .overlay
                ? {
                    withAnimation(.easeOut(duration: 0.16)) {
                        panelOpen = false
                    }
                }
                : nil
        )
    }

    /// The middle band is the chat thread at every width (spec 16.1). The
    /// phone's navigation chrome stays out of the way; the top bar is the
    /// chrome here.
    @ViewBuilder
    private var chatSurface: some View {
        if let chatID = model.currentChatID, model.chat(id: chatID) != nil {
            NavigationStack {
                ChatView(chatID: chatID)
                    .toolbar(.hidden, for: .navigationBar)
            }
            .id(chatID)
            .frame(maxWidth: .infinity, maxHeight: .infinity)
            .accessibilityIdentifier("pad.chat")
        } else {
            emptyChat
                .frame(maxWidth: .infinity, maxHeight: .infinity)
        }
    }

    private var emptyChat: some View {
        VStack(spacing: 10) {
            Image(systemName: "bubble.left")
                .font(.system(size: 22))
                .foregroundStyle(Theme.faint)

            Text("选择对话")
                .font(Theme.text(16, weight: .semibold))
                .foregroundStyle(Theme.text)

            Text("草图、Diff、终端和电脑都跟着当前对话走。")
                .font(Theme.text(12))
                .foregroundStyle(Theme.faint)
                .multilineTextAlignment(.center)
                .fixedSize(horizontal: false, vertical: true)

            HStack(spacing: 8) {
                quietButton("选择对话", prominent: true) {
                    showSwitcher = true
                }

                quietButton("新建对话", prominent: false) {
                    newChat()
                }
            }
            .padding(.top, 4)
        }
        .padding(24)
        .background(Theme.background)
        .accessibilityElement(children: .contain)
        .accessibilityIdentifier("pad.chat.empty")
    }

    private func quietButton(
        _ title: String,
        prominent: Bool,
        action: @escaping () -> Void
    ) -> some View {
        Button(action: action) {
            Text(title)
                .font(Theme.text(13, weight: prominent ? .semibold : .regular))
                .foregroundStyle(prominent ? Theme.accent : Theme.muted)
                .padding(.horizontal, 16)
                .frame(height: 44)
                .background(
                    prominent ? Theme.accentSoft : Theme.surface,
                    in: Capsule()
                )
                .overlay {
                    Capsule()
                        .strokeBorder(
                            prominent ? Theme.accent.opacity(0.25) : Theme.line,
                            lineWidth: 0.5
                        )
                }
                .contentShape(Capsule())
        }
        .buttonStyle(.plain)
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
