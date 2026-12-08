import SwiftUI

struct PadRootView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.scenePhase) private var scenePhase

    @AppStorage("jijm.pad.lastChatID") private var lastChatID = ""
    @State private var sidebarOpen = false
    @State private var requestedChatID: String?
    @State private var selectedProjectTerminal: SelectedProjectTerminal?
    @State private var showPersonalShell = false
    @State private var notifications = AttentionNotifications.shared
    @State private var toolMemory = PadToolMemory()
    @State private var showBotSheet = false
    @State private var sketchStore = SketchStore()
    @State private var sketchLoading = false

    private var currentChat: ChatSummary? {
        guard let chatID = model.currentChatID else { return nil }
        return model.chat(id: chatID)
    }

    private var currentRun: Run? {
        guard let chat = currentChat, let runID = chat.runID else { return nil }
        return model.run(id: runID, chatID: chat.id)
    }

    private var selectedTool: PadTool? {
        guard let chatID = model.currentChatID else { return nil }
        return toolMemory.tool(for: chatID)
    }

    private var activeTool: PadTool? {
        guard let tool = selectedTool, let chat = currentChat else { return nil }
        return tool.isAvailable(projectID: chat.projectID, hasRun: currentRun != nil)
            ? tool
            : nil
    }

    private var floatOpen: Bool {
        activeTool == .diff
    }

    private var sketchOpen: Bool {
        activeTool == .sketch
    }

    private var toolAvailabilityKey: String {
        "\(model.currentChatID ?? "")|\(currentChat?.projectID ?? "")|\(currentRun?.id ?? "")"
    }

    var body: some View {
        GeometryReader { geometry in
            let mode = PadLayoutMode(width: geometry.size.width)

            shell(mode: mode)
                .background(Theme.background)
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
                .onChange(of: mode) { _, newMode in
                    if newMode != .wide {
                        sidebarOpen = false
                    }
                }
                .onChange(of: toolAvailabilityKey) { _, _ in
                    closeUnavailableTool()
                }
                .onChange(of: scenePhase) { _, phase in
                    guard phase != .active, sketchStore.isLoaded else { return }
                    Task { await sketchStore.flush() }
                }
        }
        .background(Theme.background.ignoresSafeArea())
        .sheet(isPresented: $showBotSheet) {
            PadBotRailView()
                .presentationDetents([.large])
        }
        .fullScreenCover(isPresented: $showPersonalShell) {
            ShellView()
                .jijmNoticeBanner()
        }
        .task(id: model.notice) {
            guard let notice = model.notice else { return }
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
        .accessibilityElement(children: .contain)
        .accessibilityIdentifier("pad.root")
    }

    // MARK: - Layout

    private func shell(mode: PadLayoutMode) -> some View {
        ZStack(alignment: .leading) {
            HStack(spacing: 0) {
                if mode == .wide {
                    sidebar()
                        .frame(width: 264)

                    Rectangle()
                        .fill(Theme.line)
                        .frame(width: 0.5)
                }

                chatColumn(mode: mode)
            }

            if mode == .overlay, sidebarOpen {
                Theme.scrim
                    .ignoresSafeArea()
                    .onTapGesture {
                        closeSidebar()
                    }
                    .transition(.opacity)
                    .accessibilityIdentifier("pad.sidebar.scrim")
                    .accessibilityLabel("关闭对话列表")
                    .accessibilityAddTraits(.isButton)

                sidebar()
                    .frame(width: 280)
                    .background(Theme.surface)
                    .shadow(color: Theme.panelShadow, radius: 16, x: 4, y: 0)
                    .transition(.move(edge: .leading))
            }
        }
        .clipped()
        .fullScreenCover(
            isPresented: Binding(
                get: { mode == .sheet && sidebarOpen },
                set: { if !$0 { sidebarOpen = false } }
            )
        ) {
            sidebar(onClose: closeSidebar)
                .background(Theme.surface.ignoresSafeArea())
        }
    }

    private func sidebar(onClose: (() -> Void)? = nil) -> some View {
        PadSidebarView(
            selectedProjectTerminal: selectedProjectTerminal,
            onSelectChat: selectChat,
            onNewChat: { projectID, hostID in
                newChat(projectID: projectID, hostID: hostID)
            },
            onSelectProjectTerminal: { projectID, address in
                selectProjectTerminal(projectID: projectID, address: address)
            },
            onOpenShell: {
                closeSidebar()
                showPersonalShell = true
            },
            onClosedProjectTerminal: { projectID, address in
                if selectedProjectTerminal == SelectedProjectTerminal(projectID: projectID, address: address) {
                    selectedProjectTerminal = nil
                }
            },
            onClose: onClose
        )
    }

    @ViewBuilder
    private func chatColumn(mode: PadLayoutMode) -> some View {
        if let selected = selectedProjectTerminal {
            ZStack(alignment: .top) {
                ProjectTerminalView(
                    projectID: selected.projectID,
                    address: selected.address,
                    embedded: true,
                    showSidebarButton: mode != .wide,
                    sidebarOpen: sidebarOpen,
                    onToggleSidebar: {
                        withAnimation(.easeOut(duration: 0.16)) {
                            sidebarOpen.toggle()
                        }
                    },
                    onCloseTerminal: {
                        selectedProjectTerminal = nil
                    }
                )
                .id("\(selected.projectID)|\(selected.address)")

                if let notice = model.notice {
                    NoticeBar(
                        text: notice,
                        onRetry: model.noticeHasRetry ? { await model.retryNotice() } : nil
                    ) {
                        model.dismissNotice()
                    }
                    .padding(.horizontal, 16)
                    .padding(.top, 50)
                    .transition(.opacity.combined(with: .move(edge: .top)))
                }
            }
            .background(Theme.terminalBackground)
            .animation(.easeInOut(duration: 0.16), value: model.notice)
        } else {
            VStack(spacing: 0) {
                PadChatHeader(
                    mode: mode,
                    sidebarOpen: sidebarOpen,
                    selectedTool: activeTool,
                    onToggleSidebar: {
                        withAnimation(.easeOut(duration: 0.16)) {
                            sidebarOpen.toggle()
                        }
                    },
                    onSelectTool: selectTool,
                    onOpenBot: {
                        showBotSheet = true
                    }
                )

                if let notice = model.notice {
                    NoticeBar(
                        text: notice,
                        onRetry: model.noticeHasRetry ? { await model.retryNotice() } : nil
                    ) {
                        model.dismissNotice()
                    }
                    .padding(.horizontal, 16)
                    .padding(.top, 4)
                    .transition(.opacity.combined(with: .move(edge: .top)))
                }

                chatBody(mode: mode)
            }
            .background(Theme.background)
            .animation(.easeInOut(duration: 0.16), value: model.notice)
        }
    }

    @ViewBuilder
    private func chatBody(mode: PadLayoutMode) -> some View {
        let pageTool: PadTool? = {
            guard let tool = activeTool, case .page = tool.presentation else { return nil }
            return tool
        }()

        ZStack(alignment: .topTrailing) {
            chatSurface(mode: mode, columnWidth: floatOpen ? 540 : 660)
                .padding(.trailing, floatOpen ? 334 : 0)
                .opacity(pageTool == nil ? 1 : 0)
                .allowsHitTesting(pageTool == nil)
                .accessibilityHidden(pageTool != nil)

            if let pageTool {
                PadToolPage(
                    tool: pageTool,
                    chat: currentChat,
                    run: currentRun,
                    onSelectTool: choosePageTool,
                    onBack: closeTool
                )
                .transition(.opacity)
            }

            if floatOpen, let chat = currentChat {
                PadDiffFloat(projectID: chat.projectID, onClose: closeTool)
                    .frame(width: 320)
                    .frame(maxHeight: .infinity)
                    .padding(.top, 10)
                    .padding(.trailing, 14)
                    .padding(.bottom, 14)
                    .transition(.opacity)
            }

            if sketchOpen {
                sketchOverlay
                    .transition(.opacity)
            }
        }
        .animation(.easeOut(duration: 0.16), value: floatOpen)
        .animation(.easeOut(duration: 0.16), value: pageTool)
        .animation(.easeOut(duration: 0.16), value: sketchOpen)
    }

    private var sketchOverlay: some View {
        ZStack(alignment: .bottom) {
            Theme.scrim
                .onTapGesture {
                    closeTool()
                }
                .accessibilityIdentifier("pad.tool.sheet.scrim")
                .accessibilityLabel("关闭草图")
                .accessibilityAddTraits(.isButton)

            VStack(spacing: 0) {
                Capsule()
                    .fill(Theme.lineStrong)
                    .frame(width: 36, height: 4)
                    .padding(.top, 8)
                    .padding(.bottom, 4)
                    .contentShape(Rectangle())
                    .gesture(
                        DragGesture(minimumDistance: 10)
                            .onEnded { value in
                                if value.translation.height > 60 {
                                    closeTool()
                                }
                            }
                    )
                    .accessibilityElement()
                    .accessibilityIdentifier("pad.tool.sheet")
                    .accessibilityLabel("草图面板")

                PadSketchSheet(chat: currentChat, store: sketchStore)
            }
            .frame(height: 452)
            .frame(maxWidth: .infinity)
            .background(Theme.background)
            .clipShape(
                UnevenRoundedRectangle(
                    topLeadingRadius: 20,
                    topTrailingRadius: 20,
                    style: .continuous
                )
            )
            .transition(.move(edge: .bottom))
        }
    }

    @ViewBuilder
    private func chatSurface(mode: PadLayoutMode, columnWidth: CGFloat) -> some View {
        if let chatID = model.currentChatID, model.chat(id: chatID) != nil {
            NavigationStack {
                ChatView(
                    chatID: chatID,
                    columnWidth: columnWidth,
                    closesChatOnDisappear: false
                )
                    .toolbar(.hidden, for: .navigationBar)
            }
            .id(chatID)
            .frame(maxWidth: .infinity, maxHeight: .infinity)
            .accessibilityIdentifier("pad.chat")
        } else {
            emptyChat(mode: mode)
                .frame(maxWidth: .infinity, maxHeight: .infinity)
        }
    }

    private func emptyChat(mode: PadLayoutMode) -> some View {
        VStack(spacing: 10) {
            Image(systemName: "bubble.left")
                .font(.system(size: 22))
                .foregroundStyle(Theme.faint)

            Text("选择对话")
                .font(Theme.text(16, weight: .semibold))
                .foregroundStyle(Theme.text)

            Text(
                mode == .wide
                    ? "从左侧选择一个项目或对话。"
                    : "打开对话列表，选择一个项目或对话。"
            )
            .font(Theme.text(12))
            .foregroundStyle(Theme.faint)
            .multilineTextAlignment(.center)
            .fixedSize(horizontal: false, vertical: true)

            quietButton(
                mode == .wide ? "新建对话" : "打开对话列表",
                prominent: true
            ) {
                if mode == .wide {
                    newChat(projectID: nil, hostID: nil)
                } else {
                    withAnimation(.easeOut(duration: 0.16)) {
                        sidebarOpen = true
                    }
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

    // MARK: - Tools

    private func selectTool(_ tool: PadTool) {
        guard let chatID = model.currentChatID, let chat = currentChat else { return }
        guard tool.isAvailable(
            projectID: chat.projectID,
            hasRun: currentRun != nil
        ) else { return }

        toolMemory.select(tool, for: chatID)

        if toolMemory.tool(for: chatID) == .sketch {
            prepareSketchIfNeeded()
        }
    }

    private func choosePageTool(_ tool: PadTool) {
        guard let chatID = model.currentChatID, let chat = currentChat else { return }
        guard tool.isAvailable(
            projectID: chat.projectID,
            hasRun: currentRun != nil
        ) else { return }
        guard toolMemory.tool(for: chatID) != tool else { return }
        toolMemory.select(tool, for: chatID)
    }

    private func closeTool() {
        guard let chatID = model.currentChatID else { return }
        toolMemory.close(for: chatID)
    }

    private func closeUnavailableTool() {
        guard let chatID = model.currentChatID,
              let tool = toolMemory.tool(for: chatID) else { return }
        guard !tool.isAvailable(
            projectID: currentChat?.projectID,
            hasRun: currentRun != nil
        ) else { return }
        toolMemory.close(for: chatID)
    }

    private func prepareSketchIfNeeded() {
        guard !sketchStore.isLoaded, !sketchLoading else { return }
        sketchLoading = true
        Task {
            await sketchStore.prepare()
            sketchLoading = false
        }
    }

    // MARK: - Session

    private func resolveSession() {
        guard model.currentChatID == nil, requestedChatID == nil else { return }
        let remembered = lastChatID.isEmpty ? nil : lastChatID
        guard let chatID = PadSessionState.resolveCurrentChat(
            chats: model.chats,
            lastChatID: remembered
        ) else { return }
        requestedChatID = chatID
        lastChatID = chatID
        Task { await model.openChat(chatID, markRead: false) }
    }

    private func selectChat(_ chatID: String) {
        selectedProjectTerminal = nil
        closeSidebar()
        if model.currentChatID == chatID {
            Task { await model.markChatRead(chatID) }
            return
        }
        requestedChatID = chatID
        lastChatID = chatID
        Task { await model.openChat(chatID, markRead: true) }
    }

    private func selectProjectTerminal(projectID: String, address: String) {
        selectedProjectTerminal = SelectedProjectTerminal(projectID: projectID, address: address)
        closeSidebar()
    }

    private func openChat(fromNotification chatID: String?) {
        guard let chatID else { return }
        selectChat(chatID)
    }

    private func newChat(projectID: String?, hostID: String?) {
        selectedProjectTerminal = nil
        closeSidebar()
        Task {
            guard let chatID = await model.newChat(projectID: projectID, hostID: hostID) else {
                return
            }
            requestedChatID = chatID
            lastChatID = chatID
            await model.openChat(chatID)
        }
    }

    private func closeSidebar() {
        withAnimation(.easeOut(duration: 0.16)) {
            sidebarOpen = false
        }
    }
}

enum PadLayoutMode: Equatable {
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
