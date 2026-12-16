import SwiftUI

struct iPadRootView: View {
    @Environment(AppModel.self) private var model

    @AppStorage("jijm.ipad.lastChatID") private var lastChatID = ""
    @State private var selectedModule: iPadModule = .chat
    @State private var selectedProjectID: String?
    @State private var selectedTerminalTarget: iPadTerminalTarget = .chat

    @State private var sidebarOpen = false
    @State private var dragOffset: CGFloat = 0
    @State private var isDraggingSidebar = false

    @State private var showFilesDrawer = false
    @State private var showTerminalDrawer = false
    @State private var showSettings = false
    @State private var notifications = AttentionNotifications.shared

    private let sidebarWidth: CGFloat = 380

    private var currentChat: ChatSummary? {
        guard let id = model.currentChatID else { return nil }
        return model.chat(id: id)
    }

    private var currentProject: ProjectSummary? {
        let resolvedID = iPadSessionResolver.resolveProjectID(
            projects: model.projects,
            currentChat: currentChat,
            preferredProjectID: selectedProjectID
        )
        return model.projects.first { $0.id == resolvedID }
    }

    private var navigationTitleText: String {
        switch selectedModule {
        case .chat:
            if let title = currentChat?.title, !title.isEmpty {
                return title
            }
            return "Chat"
        case .bot:
            return currentProject.map { "Bot · \($0.displayName)" } ?? "Bot"
        case .git:
            return currentProject.map { "Git · \($0.displayName)" } ?? "Git"
        case .cron:
            return currentProject.map { "Cron · \($0.displayName)" } ?? "Cron"
        case .terminal:
            return "Terminal"
        case .screencast:
            return "投屏"
        }
    }

    private var effectiveSidebarOffset: CGFloat {
        if sidebarOpen {
            return min(0, max(-sidebarWidth, dragOffset))
        } else {
            return min(0, max(-sidebarWidth, -sidebarWidth + dragOffset))
        }
    }

    private var backdropOpacity: Double {
        let progress = Double((sidebarWidth + effectiveSidebarOffset) / sidebarWidth)
        return max(0, min(1, progress)) * 0.14
    }

    var body: some View {
        ZStack(alignment: .leading) {
            mainWorkspace
                .disabled(sidebarOpen)

            backdropView
            sidebarDrawerView
        }
        .overlay(alignment: .leading) {
            if !sidebarOpen {
                Color.clear
                    .frame(width: 28)
                    .contentShape(Rectangle())
                    .gesture(edgeRevealGesture)
            }
        }
        .simultaneousGesture(globalLeftToRightRevealGesture)
        .animation(.spring(response: 0.3, dampingFraction: 0.86), value: sidebarOpen)
        .sheet(isPresented: $showFilesDrawer) {
            iPadFilesDrawer(projectID: $selectedProjectID)
                .jijmNoticeBanner()
                .presentationDetents([.medium, .large])
                .presentationDragIndicator(.visible)
        }
        .sheet(isPresented: $showTerminalDrawer) {
            if let chatID = model.currentChatID {
                ChatTerminalView(chatID: chatID)
                    .jijmNoticeBanner()
                    .presentationDetents([.medium, .large])
                    .presentationDragIndicator(.visible)
            }
        }
        .sheet(isPresented: $showSettings) {
            NavigationStack {
                SettingsView {
                    showSettings = false
                }
            }
            .presentationDetents([.large])
            .presentationDragIndicator(.visible)
        }
        .onAppear {
            resolveInitialSession()
        }
        .onChange(of: model.chats) { _, _ in
            resolveInitialSession()
        }
        .onChange(of: model.currentChatID) { _, chatID in
            guard let chatID else { return }
            lastChatID = chatID
            if let projectID = model.chat(id: chatID)?.projectID, !projectID.isEmpty {
                selectedProjectID = projectID
            }
        }
        .onChange(of: notifications.pendingChatID) { _, chatID in
            guard let chatID else { return }
            selectChat(chatID)
            selectedModule = .chat
            notifications.pendingChatID = nil
        }
    }

    @ViewBuilder
    private var backdropView: some View {
        if sidebarOpen || isDraggingSidebar {
            Color.black
                .opacity(backdropOpacity)
                .ignoresSafeArea()
                .onTapGesture {
                    closeSidebar()
                }
                .gesture(dismissDragGesture)
        }
    }

    private var sidebarDrawerView: some View {
        iPadSidebarView(
            selectedModule: $selectedModule,
            selectedProjectID: $selectedProjectID,
            selectedTerminalTarget: $selectedTerminalTarget,
            onSelectChat: { chatID in
                selectChat(chatID)
            },
            onNewChat: { projectID in
                Task {
                    if let chatID = await model.newChat(projectID: projectID, hostID: nil) {
                        selectChat(chatID)
                        selectedModule = .chat
                    }
                }
            },
            onOpenSettings: {
                showSettings = true
            },
            onDismiss: {
                closeSidebar()
            }
        )
        .frame(width: sidebarWidth)
        .offset(x: effectiveSidebarOffset)
        .gesture(dismissDragGesture)
    }

    private var mainWorkspace: some View {
        NavigationStack {
            VStack(spacing: 0) {
                if let notice = model.notice {
                    NoticeBar(
                        text: notice,
                        onRetry: model.noticeHasRetry ? { await model.retryNotice() } : nil
                    ) {
                        model.dismissNotice()
                    }
                    .padding(.horizontal, 16)
                    .padding(.top, 6)
                }

                activeModuleView
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
            }
            .background(Theme.background.ignoresSafeArea())
            .navigationTitle(navigationTitleText)
            .navigationBarTitleDisplayMode(.inline)
            .toolbar(selectedModule == .screencast ? .hidden : .visible, for: .navigationBar)
            .toolbar {
                ToolbarItem(placement: .topBarLeading) {
                    HStack(spacing: 10) {
                        Button {
                            openSidebar()
                        } label: {
                            Image(systemName: "sidebar.left")
                                .foregroundStyle(Theme.text)
                        }
                        .help("打开侧边栏")

                        Menu {
                            Button {
                                selectedProjectID = nil
                            } label: {
                                if selectedProjectID == nil {
                                    Label("全部项目", systemImage: "checkmark")
                                } else {
                                    Text("全部项目")
                                }
                            }

                            if !model.projects.isEmpty {
                                Divider()
                                ForEach(model.projects) { project in
                                    Button {
                                        selectedProjectID = project.id
                                    } label: {
                                        if selectedProjectID == project.id {
                                            Label(project.displayName, systemImage: "checkmark")
                                        } else {
                                            Text(project.displayName)
                                        }
                                    }
                                }
                            }
                        } label: {
                            HStack(spacing: 4) {
                                Text(currentProject?.displayName ?? "全部项目")
                                    .font(.system(size: 14, weight: .medium))
                                    .foregroundStyle(Theme.text)
                                Image(systemName: "chevron.down")
                                    .font(.system(size: 10, weight: .semibold))
                                    .foregroundStyle(Theme.muted)
                            }
                            .padding(.horizontal, 8)
                            .padding(.vertical, 4)
                            .background(Theme.raise, in: RoundedRectangle(cornerRadius: 7, style: .continuous))
                        }
                    }
                }

                ToolbarItemGroup(placement: .topBarTrailing) {
                    if let chatID = model.currentChatID {
                        Button {
                            KeyboardDismiss.resign()
                            showTerminalDrawer = true
                        } label: {
                            ZStack(alignment: .topTrailing) {
                                Image(systemName: "terminal")
                                    .foregroundStyle(Theme.text)
                                if !(model.chatTerminals[model.resolvedChatID(for: chatID)] ?? []).isEmpty {
                                    Circle()
                                        .fill(Theme.terminalGreen)
                                        .frame(width: 6, height: 6)
                                        .offset(x: 3, y: -2)
                                }
                            }
                        }
                        .help("终端")
                    }

                    Button {
                        showFilesDrawer = true
                    } label: {
                        Image(systemName: "folder")
                            .foregroundStyle(Theme.text)
                    }
                    .help("文件")

                    Button {
                        showSettings = true
                    } label: {
                        Image(systemName: "gearshape")
                            .foregroundStyle(Theme.text)
                    }
                    .help("设置")
                }
            }
        }
    }

    @ViewBuilder
    private var activeModuleView: some View {
        switch selectedModule {
        case .chat:
            if let chatID = model.currentChatID {
                ChatView(
                    chatID: chatID,
                    embeddedInPad: true
                ) { nextID in
                    selectChat(nextID)
                }
                .id(chatID)
            } else {
                ContentUnavailableView {
                    Label("开始新对话", systemImage: "bubble.left.and.bubble.right")
                } description: {
                    Text("从屏幕左侧向右滑动呼出侧边栏，选择或新建对话。")
                } actions: {
                    Button("新建对话") {
                        Task {
                            if let chatID = await model.newChat(projectID: selectedProjectID, hostID: nil) {
                                selectChat(chatID)
                            }
                        }
                    }
                    .buttonStyle(.borderedProminent)
                }
            }

        case .bot:
            iPadBotView(projectID: $selectedProjectID) { chatID in
                selectChat(chatID)
                selectedModule = .chat
            }

        case .git:
            iPadGitView(projectID: $selectedProjectID)

        case .cron:
            iPadCronView(projectID: $selectedProjectID)

        case .terminal:
            iPadTerminalView(target: $selectedTerminalTarget, chatID: model.currentChatID)

        case .screencast:
            iPadScreenCastView()
        }
    }

    private var edgeRevealGesture: some Gesture {
        DragGesture(minimumDistance: 10, coordinateSpace: .global)
            .onChanged { value in
                guard !sidebarOpen, value.translation.width > 0 else { return }
                isDraggingSidebar = true
                dragOffset = value.translation.width
            }
            .onEnded { value in
                guard !sidebarOpen else { return }
                let shouldOpen = value.translation.width > 70 || value.predictedEndTranslation.width > 140
                isDraggingSidebar = false
                dragOffset = 0
                if shouldOpen {
                    openSidebar()
                }
            }
    }

    private var globalLeftToRightRevealGesture: some Gesture {
        DragGesture(minimumDistance: 24, coordinateSpace: .global)
            .onChanged { value in
                guard !sidebarOpen else { return }
                guard value.startLocation.x < 72,
                      value.translation.width > abs(value.translation.height) * 1.25 else {
                    return
                }
                isDraggingSidebar = true
                dragOffset = value.translation.width
            }
            .onEnded { value in
                guard isDraggingSidebar, !sidebarOpen else { return }
                let shouldOpen = value.translation.width > 70 || value.predictedEndTranslation.width > 140
                isDraggingSidebar = false
                dragOffset = 0
                if shouldOpen {
                    openSidebar()
                }
            }
    }

    private var dismissDragGesture: some Gesture {
        DragGesture(minimumDistance: 12, coordinateSpace: .global)
            .onChanged { value in
                guard sidebarOpen, value.translation.width < 0 else { return }
                isDraggingSidebar = true
                dragOffset = value.translation.width
            }
            .onEnded { value in
                guard sidebarOpen else { return }
                let shouldClose = value.translation.width < -70 || value.predictedEndTranslation.width < -140
                isDraggingSidebar = false
                dragOffset = 0
                if shouldClose {
                    closeSidebar()
                }
            }
    }

    private func openSidebar() {
        withAnimation(.spring(response: 0.3, dampingFraction: 0.86)) {
            sidebarOpen = true
        }
    }

    private func closeSidebar() {
        withAnimation(.spring(response: 0.28, dampingFraction: 0.88)) {
            sidebarOpen = false
        }
    }

    private func selectChat(_ chatID: String) {
        Task {
            await model.openChat(chatID)
        }
    }

    private func resolveInitialSession() {
        if let pending = notifications.consumePendingChat() {
            selectChat(pending)
            selectedModule = .chat
            return
        }
        if let resolved = iPadSessionResolver.resolveChatID(
            chats: model.chats,
            currentChatID: model.currentChatID,
            lastChatID: lastChatID
        ), model.currentChatID != resolved {
            selectChat(resolved)
        }
        if selectedProjectID == nil {
            selectedProjectID = iPadSessionResolver.resolveProjectID(
                projects: model.projects,
                currentChat: currentChat,
                preferredProjectID: nil
            )
        }
    }
}
