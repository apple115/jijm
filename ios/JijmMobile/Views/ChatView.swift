import PhotosUI
import SwiftUI
import Textual
import UIKit

/// The iPad's readable chat column (spec 16.3). A window narrower than the cap
/// keeps the phone layout exactly as it was.
enum ChatLayout {
    static let maxColumnWidth: CGFloat = 760
}

struct ChatView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss

    let chatID: String

    @State private var draft = ""
    @State private var attachments: [ComposerImage.Attachment] = []
    @State private var preparingCount = 0
    @State private var attachmentError: String?
    @State private var nextAttachmentNumber = 1
    @State private var photoPickerItems: [PhotosPickerItem] = []
    @State private var showShell = false
    /// Expansion is per message, so one tool row never opens another.
    @State private var expandedTools: Set<String> = []
    /// A folded run is keyed by its first tool id. Groups stay collapsed
    /// until the person opens one, and several groups may be open at once.
    @State private var expandedToolGroups: Set<String> = []
    @State private var activePicker: ComposerChipKind?
    @State private var composerHeight: CGFloat = 0
    @State private var viewerImage: ChatImageSelection?
    @State private var enlargedMermaid: MermaidDiagramBlock?
    @State private var didLandOnThread = false
    @State private var isSending = false
    @State private var resolvingApprovals: Set<Int> = []
    @State private var submittingQuestions: Set<Int> = []
    // Not @State: the geometry callback fires inside scroll-view layout, and
    // writing observed state there dirties the graph mid-layout. With a lazy
    // list that re-measures on every pass, the update loop never settles
    // (pegged CPU, empty accessibility snapshots). Nothing renders from this
    // value; it is read imperatively when new content arrives.
    @State private var scrollMetrics = ThreadScrollMetrics()
    @State private var showNewMessages = false
    @State private var justSent = false
    @State private var lastMessageCount = 0
    @State private var showDeleteMissingAlert = false
    /// The retained copy's clear action is destructive; it asks first.
    @State private var showClearRetainedAlert = false
    /// The stop button asks before it reaches the host; the running turn is
    /// already working, so a mis-tap should not silently end it.
    @State private var showStopConfirm = false
    @FocusState private var composerFocused: Bool

    private var chat: ChatSummary? { model.chat(id: chatID) }
    private var messages: [ChatMessage] { model.messages(for: chatID) }
    /// Memoized in the model against the thread revision; a body pass with no
    /// new thread content reuses the same rows instead of re-folding the
    /// message array.
    private var rows: [ThreadRow] { model.threadRows(for: chatID) }
    private var threadRevision: Int { model.threadRevision(for: chatID) }
    private var run: Run? {
        guard let runID = chat?.runID else { return nil }
        return model.run(id: runID)
    }

    /// True while this thread holds an unanswered question card. The
    /// summary's `needsAnswer` covers the list; the thread itself is
    /// authoritative once open.
    private var needsAnswer: Bool {
        // The list projection paints first; the thread confirms it as soon as
        // the snapshot or delta lands.
        if chat?.needsAnswer == true { return true }
        return model.threadNeedsAnswer(for: chatID)
    }

    /// A chat kept read-only after another device deleted it. The thread is
    /// still readable, but every live action is gated off.
    private var isRetainedChat: Bool {
        model.isRetainedChat(chatID)
    }

    private var canSend: Bool {
        !isSending
            && model.canSend(
                chatID: chatID,
                hasText: !draft.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty,
                hasImages: !attachments.isEmpty
            )
    }

    /// Attachments that already occupy a slot: ready ones plus picks still
    /// being decoded and compressed.
    private var attachmentCount: Int {
        attachments.count + preparingCount
    }

    private var canAttach: Bool {
        attachmentCount < ComposerImage.maxCount
    }

    var body: some View {
        VStack(spacing: 0) {
            if chat == nil {
                missingChatState
            } else {
            contextStrip

            if isRetainedChat {
                retainedBanner
            }

            ScrollViewReader { proxy in
                ScrollView {
                    // Lazy rows: a long conversation builds only what is on
                    // screen, so a streaming publish does not rebuild the
                    // whole thread.
                    LazyVStack(alignment: .leading, spacing: 10) {
                        ForEach(rows) { row in
                            rowView(row)
                        }

                        Color.clear
                            .frame(height: 1)
                            .id("thread.bottom")
                    }
                    .padding(.horizontal, 16)
                    .padding(.top, 12)
                    .padding(.bottom, 8)
                }
                // The cached thread paints before `messages.count` can change,
                // so a listener alone never lands on the latest message. Anchor
                // the initial offset only: growing image tiles must not pull a
                // reader who is browsing history (sizeChanges stays off).
                .defaultScrollAnchor(.bottom, for: .initialOffset)
                .scrollDismissesKeyboard(.interactively)
                .onScrollGeometryChange(for: ThreadGeometry.self) { geometry in
                    ThreadGeometry(
                        distanceFromBottom: max(
                            0,
                            geometry.contentSize.height - geometry.visibleRect.maxY
                        ),
                        contentHeight: geometry.contentSize.height
                    )
                } action: { old, new in
                    scrollMetrics.distanceFromBottom = new.distanceFromBottom
                    if new.distanceFromBottom < 32, showNewMessages {
                        withAnimation(.easeOut(duration: 0.12)) {
                            showNewMessages = false
                        }
                    }
                    // Content can grow without a new message (a lazy row
                    // materializes, images decode, a run snapshot fills in
                    // the approval card). Follow that growth only when the
                    // reader was already near the bottom. Never scroll from
                    // inside this callback though: it runs during scroll-view
                    // layout, and scrolling here re-dirties the graph being
                    // measured, so the lazy list never settles (pegged CPU,
                    // empty accessibility snapshots). Defer one tick instead.
                    if new.contentHeight > old.contentHeight + 1,
                       old.distanceFromBottom < ThreadScroll.nearBottom {
                        scheduleGrowthFollow(proxy)
                    }
                }
                .overlay(alignment: .bottom) {
                    if showNewMessages {
                        newMessagesPill(proxy)
                    }
                }
                .onAppear {
                    lastMessageCount = messages.count
                    landOnThreadBottom(proxy)
                }
                .onDisappear {
                    didLandOnThread = false
                }
                .onChange(of: messages.isEmpty) { _, isEmpty in
                    if !isEmpty {
                        landOnThreadBottom(proxy)
                    }
                }
                // A cheap revision instead of an Equatable compare of the
                // whole message array on every update.
                .onChange(of: threadRevision) { _, _ in
                    let newMessages = messages
                    let grew = newMessages.count > lastMessageCount
                    lastMessageCount = newMessages.count
                    guard !newMessages.isEmpty else { return }
                    if ThreadScroll.shouldFollow(
                        distanceFromBottom: scrollMetrics.distanceFromBottom,
                        justSent: justSent
                    ) {
                        justSent = false
                        showNewMessages = false
                        // Deferred like the growth follow: scrolling from
                        // inside this update (a send also dismisses the
                        // keyboard and grows the thread) parks the lazy list
                        // in an endless measuring pass on iOS 26.5.
                        scheduleFollow(proxy)
                    } else if grew {
                        withAnimation(.easeOut(duration: 0.12)) {
                            showNewMessages = true
                        }
                    }
                }
                .onChange(of: isSending) { _, sending in
                    if sending {
                        // Same deferral as the send follow: an animated scroll
                        // started from inside this update runs while the
                        // keyboard goes away and the thread grows, which parks
                        // the lazy list in a measuring pass it never leaves.
                        scheduleFollow(proxy)
                    }
                }
            }

            // The in-flight send sits directly under the thread, never inside
            // the lazy stack: inserting a conditional row beside the ForEach
            // makes iOS 26.5 re-measure the list forever (pegged CPU, empty
            // accessibility tree) as soon as the send starts.
            if isSending {
                sendingRow
                    .padding(.horizontal, 16)
                    .padding(.vertical, 4)
            }

            if !isRetainedChat {
                shellEntry

                composer
            }
            }
        }
        // The iPad's readable column (spec 16.3): thread, cards, composer and
        // the context strip share one 760 pt lane, centered in a wider band.
        // Under 760 pt both frames are no-ops, so the phone layout is
        // unchanged.
        .frame(maxWidth: ChatLayout.maxColumnWidth)
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .background(Theme.background.ignoresSafeArea())
        .leadingEdgeBackGesture(isEnabled: activePicker == nil && !composerFocused) {
            dismiss()
        }
        .navigationBarTitleDisplayMode(.inline)
        .navigationBarBackButtonHidden(true)
        .toolbar {
            ToolbarItem(placement: .topBarLeading) {
                Button {
                    dismiss()
                } label: {
                    HStack(spacing: 1) {
                        Image(systemName: "chevron.left")
                            .font(.system(size: 18, weight: .semibold))
                        Text("对话")
                            .font(Theme.text(16))
                    }
                    .foregroundStyle(Theme.accent)
                    .frame(minWidth: 64, alignment: .leading)
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityIdentifier("chat.back")
                .accessibilityLabel("返回对话")
            }
            .jijmPlainBackground()

            ToolbarItem(placement: .principal) {
                Text(chat?.title ?? "对话")
                    .font(Theme.text(15, weight: .semibold))
                    .foregroundStyle(Theme.text)
                    .lineLimit(1)
                    .accessibilityIdentifier("chat.title")
            }

            ToolbarItem(placement: .topBarTrailing) {
                NavigationLink(value: AppRoute.workbench(chatID: chatID)) {
                    Image(systemName: "terminal")
                        .font(.system(size: 19))
                        .foregroundStyle(Theme.accent)
                        .frame(width: 36, height: 36)
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .disabled(chat == nil || isRetainedChat)
                .accessibilityIdentifier("chat.workbench")
                .accessibilityLabel("工作区")
            }
            .jijmPlainBackground()
        }
        .toolbarBackground(Theme.background, for: .navigationBar)
        .toolbarBackground(.visible, for: .navigationBar)
        .toolbar(.hidden, for: .tabBar)
        .fullScreenCover(item: $viewerImage) { selection in
            ChatImageViewer(
                data: model.chatImages[selection.id],
                name: selection.name,
                onClose: { viewerImage = nil }
            )
        }
        .fullScreenCover(item: $enlargedMermaid) { diagram in
            MermaidDiagramFullScreenView(diagram: diagram) {
                enlargedMermaid = nil
            }
        }
        .fullScreenCover(isPresented: $showShell) {
            ShellView()
                .jijmNoticeBanner()
        }
        .overlay {
            composerPickerOverlay
        }
        .onPreferenceChange(ComposerHeightPreferenceKey.self) { composerHeight = $0 }
        .alert("清除本地副本？", isPresented: $showClearRetainedAlert) {
            Button("清除", role: .destructive) {
                if model.clearRetainedChat(id: chatID) {
                    dismiss()
                }
            }
            .accessibilityIdentifier("chat.clearLocal.confirm")
            .accessibilityLabel("清除本地副本")
            Button("取消", role: .cancel) {}
        } message: {
            Text("这份对话只存在本机，清除后无法恢复。")
        }
        .onChange(of: photoPickerItems) { _, items in
            guard !items.isEmpty else { return }
            let picked = items
            photoPickerItems = []
            Task { await addPickedPhotos(picked) }
        }
        .onChange(of: model.connection.isReady) { _, ready in
            if !ready { activePicker = nil }
        }
        .task {
            await model.openChat(chatID)
            // Gives the always-visible shell row a live host and state
            // without opening the drawer. A retained copy has no shell row.
            if !isRetainedChat {
                await model.refreshShellStatus()
            }
        }
        .onDisappear {
            Task { await model.closeChat() }
        }
    }

    // MARK: - Missing chat

    /// The workspace row can disappear while this screen is open, either
    /// deleted on the Mac or on another phone. No live action remains, so the
    /// page offers the one honest one: finish the deletion locally and leave.
    private var missingChatState: some View {
        VStack(spacing: 10) {
            Image(systemName: "trash")
                .font(.system(size: 24, weight: .light))
                .foregroundStyle(Theme.faint)

            Text("对话不存在")
                .font(Theme.text(15, weight: .medium))
                .foregroundStyle(Theme.text)

            Text("它可能已在 Mac 上删除。你仍可以删除本地记录，这会同步到所有设备。")
                .font(Theme.text(12.5))
                .foregroundStyle(Theme.faint)
                .multilineTextAlignment(.center)
                .fixedSize(horizontal: false, vertical: true)
                .padding(.horizontal, 32)

            Button {
                showDeleteMissingAlert = true
            } label: {
                Text("删除对话")
                    .font(Theme.text(14, weight: .semibold))
                    .foregroundStyle(Theme.danger)
                    .padding(.horizontal, 18)
                    .frame(minHeight: 44)
                    .background(
                        Theme.dangerSoft,
                        in: RoundedRectangle(cornerRadius: 10, style: .continuous)
                    )
                    .overlay {
                        RoundedRectangle(cornerRadius: 10, style: .continuous)
                            .strokeBorder(Theme.line, lineWidth: 0.5)
                    }
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .padding(.top, 4)
            .accessibilityIdentifier("chat.delete")
            .accessibilityLabel("删除对话")
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .padding(.top, 24)
        .accessibilityIdentifier("chat.missing")
        .alert("删除对话", isPresented: $showDeleteMissingAlert) {
            Button("删除", role: .destructive) {
                if model.deleteChat(id: chatID) {
                    dismiss()
                }
            }
            .accessibilityIdentifier("chat.delete.confirm")
            .accessibilityLabel("删除")
            Button("取消", role: .cancel) {}
        } message: {
            Text("删除后无法恢复，对话会从所有设备移除。")
        }
    }

    // MARK: - Context

    /// The retained copy's only action. It sits directly under the context
    /// strip so the read-only state is visible before the thread starts.
    private var retainedBanner: some View {
        HStack(spacing: 6) {
            Image(systemName: "icloud.slash")
                .font(.system(size: 11, weight: .medium))
                .foregroundStyle(Theme.faint)

            Text("已在其他设备删除 · 本机保留只读副本")
                .font(Theme.text(11.5))
                .foregroundStyle(Theme.muted)
                .lineLimit(1)

            Spacer(minLength: 4)

            Button("清除") {
                showClearRetainedAlert = true
            }
            .font(Theme.text(12, weight: .semibold))
            .foregroundStyle(Theme.danger)
            .accessibilityIdentifier("chat.clearLocal")
            .accessibilityLabel("清除本地副本")
        }
        .padding(.horizontal, 16)
        .frame(height: 30)
        .background(Theme.contextBackground)
        .overlay(alignment: .top) { Hairline() }
        .overlay(alignment: .bottom) { Hairline() }
        .accessibilityElement(children: .contain)
        .accessibilityIdentifier("chat.retained.banner")
    }

    private var contextStrip: some View {
        HStack(spacing: 6) {
            Circle()
                .fill(Theme.accent)
                .frame(width: 6, height: 6)

            Text(chat?.project ?? "jijm")
                .font(Theme.text(11.5, weight: .semibold))
                .foregroundStyle(Theme.text)
                .lineLimit(1)
                .truncationMode(.tail)
                .accessibilityIdentifier("chat.context.project")

            MonoChip(text: run?.terminalID ?? "—")
                .accessibilityIdentifier("chat.context.terminal")

            Text(run?.branch ?? "—")
                .font(Theme.text(11.5))
                .foregroundStyle(Theme.muted)
                .lineLimit(1)
                .truncationMode(.tail)
                .accessibilityIdentifier("chat.context.branch")

            if needsAnswer {
                NeedsAnswerTag()
                    .accessibilityIdentifier("chat.context.needsAnswer")
            }

            Spacer(minLength: 4)

            if let chat {
                statusIndicator(chat.status)
            }

            Text(run?.elapsed ?? "—")
                .font(Theme.mono(10.5))
                .foregroundStyle(Theme.faint)
                .layoutPriority(1)
                .accessibilityIdentifier("chat.context.elapsed")
        }
        .padding(.horizontal, 16)
        .frame(height: 27)
        .background(Theme.contextBackground)
        .overlay(alignment: .bottom) {
            Hairline()
        }
    }

    private func statusIndicator(_ status: ChatStatus) -> some View {
        HStack(spacing: 4) {
            StatusDot(kind: status.dotKind)

            Text(statusLabel(status))
                .font(Theme.text(11.5, weight: .medium))
                .foregroundStyle(statusColor(status))
                .lineLimit(1)
                .accessibilityIdentifier("chat.context.status")
                .accessibilityLabel(statusLabel(status))
        }
        .fixedSize(horizontal: true, vertical: false)
        .layoutPriority(1)
    }

    private func statusLabel(_ status: ChatStatus) -> String {
        switch status {
        case .running: return "运行中"
        case .blocked: return "待审批"
        case .done: return "已完成"
        case .idle: return "空闲"
        }
    }

    private func statusColor(_ status: ChatStatus) -> Color {
        switch status {
        case .running: return Theme.accent
        // Pending is a warning role; danger belongs to rejection and errors.
        case .blocked: return Theme.warn
        case .done: return Theme.ok
        case .idle: return Theme.faint
        }
    }

    // MARK: - Personal shell entry

    /// A thin, menu-free entry directly above the composer. It stays out of
    /// the chips row's way and shows the live projection once the chat has
    /// refreshed it.
    private var shellEntry: some View {
        Button {
            showShell = true
        } label: {
            HStack(spacing: 7) {
                Image(systemName: "terminal")
                    .font(.system(size: 12, weight: .medium))
                    .foregroundStyle(Theme.accent)

                Text("Shell")
                    .font(Theme.text(12, weight: .semibold))
                    .foregroundStyle(Theme.text)

                if let host = model.shellStatus?.host, !host.isEmpty {
                    Text(host)
                        .font(Theme.mono(10.5))
                        .foregroundStyle(Theme.faint)
                        .lineLimit(1)
                        .truncationMode(.tail)
                }

                Spacer(minLength: 4)

                Circle()
                    .fill(shellStateColor)
                    .frame(width: 6, height: 6)

                Text(shellStateLabel)
                    .font(Theme.text(11))
                    .foregroundStyle(Theme.muted)
                    .lineLimit(1)

                Image(systemName: "chevron.right")
                    .font(.system(size: 10, weight: .semibold))
                    .foregroundStyle(Theme.faint)
            }
            .padding(.horizontal, 16)
            .frame(height: 28)
            .background(Theme.contextBackground)
            .overlay(alignment: .top) {
                Hairline()
            }
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityElement(children: .combine)
        .accessibilityIdentifier("chat.shell.entry")
        .accessibilityLabel("个人 Shell")
    }

    private var shellStateLabel: String {
        guard let status = model.shellStatus, !status.status.isEmpty else {
            return "未启动"
        }
        return status.status
    }

    private var shellStateColor: Color {
        switch model.shellStatus?.state {
        case "connected": return Theme.ok
        case "starting", "reconnecting": return Theme.warn
        case "exited", "failed": return Theme.danger
        default: return Theme.idleDot
        }
    }

    // MARK: - Thread

    /// One landing per appearance: the thread can arrive from cache already
    /// populated, so waiting for a count change would never run. Resetting the
    /// flag on disappear also re-lands after returning from RunView.
    private func landOnThreadBottom(_ proxy: ScrollViewProxy) {
        guard !didLandOnThread else { return }
        didLandOnThread = true
        // Let the cached rows lay out before asking for the bottom marker.
        DispatchQueue.main.async {
            proxy.scrollTo("thread.bottom", anchor: .bottom)
        }
    }

    /// A single deferred bottom pin per layout pass. Scrolling must happen
    /// after the pass that reported the growth: doing it from inside the
    /// geometry callback re-dirties the lazy list's measuring pass, which
    /// then never settles. The near-bottom decision was made from the
    /// pre-growth geometry, so it is not re-checked here.
    private func scheduleGrowthFollow(_ proxy: ScrollViewProxy) {
        guard !scrollMetrics.growthFollowScheduled else { return }
        scrollMetrics.growthFollowScheduled = true
        DispatchQueue.main.async {
            scrollMetrics.growthFollowScheduled = false
            proxy.scrollTo("thread.bottom", anchor: .bottom)
        }
    }

    /// The send follow, deferred and unanimated: the update that appends the
    /// first row of a send also dismisses the keyboard, and an animated scroll
    /// started from inside it leaves the lazy list re-measuring forever as soon
    /// as an accessibility client reads the tree (pegged CPU, empty snapshot).
    /// The growth follow below already pins without animating, so the thread
    /// behaves the same way whether the reader or a decode moved it.
    private func scheduleFollow(_ proxy: ScrollViewProxy) {
        guard !scrollMetrics.followScheduled else { return }
        scrollMetrics.followScheduled = true
        DispatchQueue.main.async {
            scrollMetrics.followScheduled = false
            // Right after a send the thread is usually already pinned, and
            // asking the scroll view for the bottom again re-enters its
            // layout for nothing: that re-entry is what livelocks the lazy
            // list once an accessibility client reads the tree. Only the
            // reader who was away from the bottom needs the move.
            guard scrollMetrics.distanceFromBottom > 1 else { return }
            proxy.scrollTo("thread.bottom", anchor: .bottom)
        }
    }

    /// An in-flight send has no server echo yet, so a quiet row makes the
    /// action visible without faking a message bubble.
    private var sendingRow: some View {
        HStack(spacing: 6) {
            Spacer(minLength: 72)
            ProgressView()
                .controlSize(.mini)
                .tint(Theme.faint)
            Text("正在发送…")
                .font(Theme.text(11.5))
                .foregroundStyle(Theme.faint)
        }
        .frame(maxWidth: .infinity, alignment: .trailing)
        .accessibilityElement(children: .combine)
        .accessibilityIdentifier("chat.sending")
        .accessibilityLabel("正在发送")
    }

    private func newMessagesPill(_ proxy: ScrollViewProxy) -> some View {
        Button {
            justSent = false
            showNewMessages = false
            withAnimation(.easeOut(duration: 0.2)) {
                proxy.scrollTo("thread.bottom", anchor: .bottom)
            }
        } label: {
            HStack(spacing: 4) {
                Text("新消息")
                Image(systemName: "arrow.down")
            }
            .font(Theme.text(11.5, weight: .medium))
            .foregroundStyle(Theme.accent)
            .padding(.horizontal, 10)
            .frame(height: 30)
            .background(Theme.accentSoft, in: Capsule())
            .overlay {
                Capsule()
                    .strokeBorder(Theme.accent.opacity(0.24), lineWidth: 0.5)
            }
            .frame(minWidth: 44, minHeight: 44)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .padding(.bottom, 6)
        .accessibilityIdentifier("chat.newMessages")
        .accessibilityLabel("新消息，跳到最新")
    }

    @ViewBuilder
    private func rowView(_ row: ThreadRow) -> some View {
        switch row {
        case .message(let message):
            messageView(message)
        case .toolGroup(let tools):
            ToolGroupRow(
                tools: tools,
                expanded: expandedToolGroups.contains(tools.first?.id ?? ""),
                expandedTools: expandedTools,
                onToggle: { toggleToolGroup(tools.first?.id ?? "") },
                onToggleTool: toggleTool
            )
        }
    }

    private func toggleTool(_ messageID: String) {
        withAnimation(.easeInOut(duration: 0.18)) {
            if expandedTools.contains(messageID) {
                expandedTools.remove(messageID)
            } else {
                expandedTools.insert(messageID)
            }
        }
    }

    private func toggleToolGroup(_ groupID: String) {
        withAnimation(.easeInOut(duration: 0.18)) {
            if expandedToolGroups.contains(groupID) {
                expandedToolGroups.remove(groupID)
            } else {
                expandedToolGroups.insert(groupID)
            }
        }
    }

    @ViewBuilder
    private func messageView(_ message: ChatMessage) -> some View {
        switch message.kind {
        case .date(let text):
            Text(text)
                .font(Theme.text(11))
                .foregroundStyle(Theme.faint)
                .frame(maxWidth: .infinity, alignment: .center)
                .padding(.bottom, 2)
                .accessibilityIdentifier("chat.thread.date")

        case .user(let text):
            userBubble(
                text,
                message: message,
                identifier: message.accessibilityID ?? "chat.message.user"
            )

        case .orchestrator(let text):
            VStack(alignment: .leading, spacing: 5) {
                Text("编排器")
                    .font(Theme.text(11.5, weight: .semibold))
                    .foregroundStyle(Theme.faint)

                MermaidMarkdownText(
                    markdown: text,
                    accessibilityIdentifier: message.accessibilityID ?? "chat.message.orchestrator",
                    onOpenDiagram: { enlargedMermaid = $0 }
                )

                if !message.images.isEmpty {
                    ChatImageStrip(
                        chatID: chatID,
                        itemID: message.id,
                        images: message.images,
                        onOpen: { openViewer(itemID: message.id, image: $0) }
                    )
                    .padding(.top, 1)
                }
            }
            .frame(maxWidth: .infinity, alignment: .leading)

        case .tool(let summary, let detail):
            ToolActivityRow(
                messageID: message.id,
                summary: summary,
                detail: detail,
                expanded: expandedTools.contains(message.id),
                onToggle: { toggleTool(message.id) }
            )

        case .runCard(let runID):
            if let cardRun = model.run(id: runID) {
                if isRetainedChat {
                    RunCard(run: cardRun)
                        .accessibilityIdentifier("chat.run.card")
                        .accessibilityLabel("运行 \(cardRun.name)，终端 \(cardRun.terminalID)，\(cardRun.status.label)，只读")
                } else {
                    NavigationLink(value: AppRoute.workbench(chatID: chatID)) {
                        RunCard(run: cardRun)
                    }
                    .buttonStyle(.plain)
                    .accessibilityIdentifier("chat.run.card")
                    .accessibilityLabel("运行 \(cardRun.name)，终端 \(cardRun.terminalID)，\(cardRun.status.label)，打开工作区")
                }
            }

        case .approval(let command, let hint):
            ApprovalCard(
                state: message.permissionState,
                command: command,
                hint: hint,
                workingDirectory: run?.cwd,
                isConnected: !isRetainedChat && model.connection.isReady,
                isResolving: message.permissionID.map { resolvingApprovals.contains($0) } ?? false,
                onDeny: { resolve(message, allow: false) },
                onAllow: { resolve(message, allow: true) }
            )

        case .question:
            QuestionCard(
                questions: message.questions,
                state: message.permissionState,
                answers: message.questionAnswers,
                isConnected: !isRetainedChat && model.connection.isReady,
                isSubmitting: message.permissionID.map { submittingQuestions.contains($0) } ?? false,
                onSubmit: { answers in submitAnswers(message, answers: answers) }
            )

        case .system(let text):
            HStack(spacing: 5) {
                Image(systemName: "checkmark.circle")
                    .font(.system(size: 11))
                Text(text)
                    .font(Theme.text(11.5))
            }
            .foregroundStyle(Theme.faint)
            .frame(maxWidth: .infinity, alignment: .center)
            .accessibilityElement(children: .combine)
            .accessibilityIdentifier(message.accessibilityID ?? "chat.message.system")
            .accessibilityLabel(text)
        }
    }

    private func userBubble(_ text: String, message: ChatMessage, identifier: String) -> some View {
        let hasImages = !message.images.isEmpty
        return HStack(alignment: .bottom, spacing: 0) {
            Spacer(minLength: 72)

            VStack(alignment: .trailing, spacing: 3) {
                VStack(alignment: .trailing, spacing: hasImages && !text.isEmpty ? 2 : 0) {
                    if hasImages {
                        ChatImageStrip(
                            chatID: chatID,
                            itemID: message.id,
                            images: message.images,
                            onOpen: { openViewer(itemID: message.id, image: $0) }
                        )
                    }

                    if !text.isEmpty {
                        InlineText(markdown: text)
                            .textual.inlineStyle(MarkdownStyle.inline)
                            .font(Theme.text(15))
                            .lineSpacing(4)
                            .foregroundStyle(Theme.text)
                            .fixedSize(horizontal: false, vertical: true)
                            // With pictures the bubble's own inset supplies most of
                            // the gap; text-only bubbles keep the original padding.
                            .padding(.horizontal, hasImages ? 7 : 13)
                            .padding(.vertical, hasImages ? 4 : 10)
                            .accessibilityIdentifier(identifier)
                            .accessibilityLabel(text)
                    }
                }
                .padding(hasImages ? 6 : 0)
                .background(
                    Theme.bubble,
                    in: UnevenRoundedRectangle(
                        topLeadingRadius: 16,
                        bottomLeadingRadius: 16,
                        bottomTrailingRadius: 6,
                        topTrailingRadius: 16,
                        style: .continuous
                    )
                )

                if let status = message.itemStatus {
                    statusRow(status, messageID: message.id)
                }
            }
        }
        .frame(maxWidth: .infinity, alignment: .trailing)
    }

    /// The phone's honest progress under a sent bubble. Only a failed or
    /// interrupted host execution offers retry; nothing animates.
    private func statusRow(_ status: ItemSyncStatus, messageID: String) -> some View {
        let label = model.userRowStatusText(status, chatID: chatID)
        return HStack(spacing: 2) {
            Text(label)
                .accessibilityIdentifier("chat.message.status")

            if status.canRetry && !isRetainedChat {
                Button {
                    model.retryMessage(chatID: chatID, itemID: messageID)
                } label: {
                    Text("重试")
                        .font(Theme.text(11, weight: .medium))
                        .foregroundStyle(Theme.faint)
                        .frame(minWidth: 44, minHeight: 44)
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityIdentifier("chat.message.retry")
                .accessibilityLabel("重试")
            }
        }
        .font(Theme.text(11))
        .foregroundStyle(Theme.faint)
    }

    private func openViewer(itemID: String, image: ChatImageRefPayload) {
        let key = AppModel.chatImageKey(chatID: chatID, itemID: itemID, index: image.index)
        // Only a decoded thumbnail can fill the viewer; a failed fetch keeps
        // its quiet placeholder and stays put.
        guard model.chatImages[key] != nil else { return }
        viewerImage = ChatImageSelection(
            chatID: chatID,
            itemID: itemID,
            index: image.index,
            name: image.name
        )
    }

    // MARK: - Composer

    private var composer: some View {
        VStack(spacing: 0) {
            Hairline()

            chipsRow
                .padding(.horizontal, 14)
                .padding(.top, 7)

            if !attachments.isEmpty || preparingCount > 0 || attachmentError != nil {
                attachmentSection
                    .padding(.horizontal, 14)
                    .padding(.top, 7)
            }

            HStack(alignment: .bottom, spacing: 8) {
                PhotosPicker(
                    selection: $photoPickerItems,
                    maxSelectionCount: max(1, ComposerImage.maxCount - attachmentCount),
                    matching: .images,
                    photoLibrary: .shared()
                ) {
                    Image(systemName: "photo.badge.plus")
                        .font(.system(size: 15, weight: .medium))
                        .foregroundStyle(canAttach ? Theme.muted : Theme.faint)
                        .frame(width: 30, height: 30)
                        .background(Theme.raise, in: Circle())
                        .overlay {
                            Circle().strokeBorder(Theme.lineStrong, lineWidth: 0.5)
                        }
                        .frame(width: 44, height: 44)
                        .contentShape(Rectangle())
                }
                .disabled(!canAttach)
                .accessibilityIdentifier("chat.composer.attach")
                .accessibilityLabel("添加图片")
                .padding(.bottom, 6)

                ComposerTextView(
                    text: $draft,
                    placeholder: model.composerPlaceholder(chatID: chatID),
                    isFocused: $composerFocused,
                    onPasteImages: { sources in
                        Task { await addPastedImages(sources) }
                    },
                    onSend: sendDraft
                )
                    .frame(minHeight: 42)
                    .background(Theme.surface, in: Capsule())
                    .overlay {
                        Capsule().strokeBorder(Theme.lineStrong, lineWidth: 0.5)
                    }

                if model.chatTurnRunning(chatID) {
                    Button {
                        showStopConfirm = true
                    } label: {
                        ZStack {
                            Circle()
                                .fill(Theme.raise)
                                .frame(width: 30, height: 30)
                                .overlay {
                                    Circle().strokeBorder(Theme.lineStrong, lineWidth: 0.5)
                                }

                            Image(systemName: "stop.fill")
                                .font(.system(size: 12, weight: .semibold))
                                .foregroundStyle(Theme.danger)
                        }
                        .frame(width: 44, height: 44)
                        .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                    .accessibilityIdentifier("chat.composer.stop")
                    .accessibilityLabel("中断运行")
                    .padding(.bottom, 6)
                } else {
                    Button(action: sendDraft) {
                        ZStack {
                            Circle()
                                .fill(Theme.accent.opacity(canSend ? 1 : 0.38))
                                .frame(width: 30, height: 30)

                            if isSending {
                                ProgressView()
                                    .controlSize(.mini)
                                    .tint(.white)
                            } else {
                                Image(systemName: "arrow.up")
                                    .font(.system(size: 16, weight: .semibold))
                                    .foregroundStyle(.white)
                            }
                        }
                        .frame(width: 44, height: 44)
                        .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                    .disabled(!canSend)
                    .accessibilityIdentifier("chat.composer.send")
                    .accessibilityLabel(isSending ? "正在发送" : "发送")
                    .padding(.bottom, 6)
                }
            }
            .padding(.horizontal, 12)
            .padding(.top, 7)
            .padding(.bottom, 7)
        }
        // A native alert, not .confirmationDialog: on iOS 26.5 the dialog
        // modifier on this screen reproducibly parks SwiftUI in a layout
        // feedback loop (99% CPU, empty accessibility tree), while the alert
        // presents the same title, copy and destructive button.
        .alert("中断这次运行？", isPresented: $showStopConfirm) {
            Button("中断运行", role: .destructive) {
                Task { await model.interruptChat(chatID: chatID) }
            }
            Button("取消", role: .cancel) {}
        } message: {
            Text("host 上正在运行的这一轮会被中断。")
        }
        .background(Theme.background)
        .background {
            GeometryReader { proxy in
                Color.clear.preference(
                    key: ComposerHeightPreferenceKey.self,
                    value: proxy.size.height
                )
            }
        }
    }

    // MARK: - Composer attachments

    /// Ready thumbnails plus one quiet spinner per pick still being decoded.
    /// The strip sits above the field and scrolls horizontally so four 44pt
    /// tiles never squeeze the text field.
    private var attachmentSection: some View {
        VStack(alignment: .leading, spacing: 5) {
            ScrollView(.horizontal, showsIndicators: false) {
                HStack(spacing: 7) {
                    ForEach(Array(attachments.enumerated()), id: \.element.id) { index, attachment in
                        attachmentThumbnail(attachment, index: index)
                    }

                    ForEach(0..<preparingCount, id: \.self) { _ in
                        ZStack {
                            RoundedRectangle(cornerRadius: 8, style: .continuous)
                                .fill(Theme.raise)

                            ProgressView()
                                .controlSize(.mini)
                                .tint(Theme.muted)
                        }
                        .frame(width: 44, height: 44)
                        .overlay {
                            RoundedRectangle(cornerRadius: 8, style: .continuous)
                                .strokeBorder(Theme.line, lineWidth: 0.5)
                        }
                        .accessibilityIdentifier("chat.composer.attachment.loading")
                        .accessibilityLabel("正在处理图片")
                    }
                }
            }

            if let attachmentError {
                HStack(spacing: 4) {
                    Image(systemName: "exclamationmark.circle")
                        .font(.system(size: 10))

                    Text(attachmentError)
                        .font(Theme.text(11))
                        .lineLimit(2)
                }
                .foregroundStyle(Theme.danger)
                .accessibilityElement(children: .combine)
                .accessibilityIdentifier("chat.composer.attachment.error")
                .accessibilityLabel(attachmentError)
            }
        }
    }

    private func attachmentThumbnail(
        _ attachment: ComposerImage.Attachment,
        index: Int
    ) -> some View {
        ZStack(alignment: .topTrailing) {
            Group {
                if let picture = UIImage(data: attachment.data) {
                    Image(uiImage: picture)
                        .resizable()
                        .scaledToFill()
                        .frame(width: 44, height: 44)
                        .clipShape(RoundedRectangle(cornerRadius: 8, style: .continuous))
                } else {
                    RoundedRectangle(cornerRadius: 8, style: .continuous)
                        .fill(Theme.raise)
                        .frame(width: 44, height: 44)
                }
            }
            .overlay {
                RoundedRectangle(cornerRadius: 8, style: .continuous)
                    .strokeBorder(Theme.lineStrong, lineWidth: 0.5)
            }
            .accessibilityIdentifier("chat.composer.attachment.\(index)")
            .accessibilityLabel(attachment.name)

            Button {
                removeAttachment(attachment.id)
            } label: {
                Image(systemName: "xmark")
                    .font(.system(size: 8, weight: .bold))
                    .foregroundStyle(.white)
                    .frame(width: 16, height: 16)
                    .background(Color.black.opacity(0.62), in: Circle())
                    .overlay {
                        Circle().strokeBorder(Color.white.opacity(0.45), lineWidth: 0.5)
                    }
                    // Visual stays 16 pt; the tappable area meets 44 pt.
                    .frame(width: 44, height: 44, alignment: .topTrailing)
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .offset(x: 2, y: -2)
            .accessibilityIdentifier("chat.composer.attachment.remove.\(index)")
            .accessibilityLabel("移除图片 \(index + 1)")
        }
        .frame(width: 44, height: 44)
    }

    private func removeAttachment(_ id: String) {
        attachments.removeAll { $0.id == id }
        if attachments.isEmpty {
            attachmentError = nil
        }
    }

    private func addPickedPhotos(_ items: [PhotosPickerItem]) async {
        attachmentError = nil
        for item in items {
            guard ComposerImage.maxCount - attachmentCount > 0 else { break }
            await addPickedPhoto(item)
        }
    }

    /// Loads one pick, then takes the same compression and budget path as a
    /// pasted picture. A failed photo only raises the inline note; the others
    /// are kept.
    private func addPickedPhoto(_ item: PhotosPickerItem) async {
        preparingCount += 1
        defer { preparingCount -= 1 }

        guard let data = try? await item.loadTransferable(type: Data.self),
              !data.isEmpty else {
            attachmentError = "无法读取所选图片"
            return
        }
        await addImageData(data)
    }

    /// Paste delivers raw bytes instead of a `PhotosPickerItem`. Each one
    /// still occupies a 44pt preparing slot, counts against the four-image
    /// and 600 KiB limits, and reports the same inline errors. Extra pictures
    /// beyond the free slots are dropped rather than silently replacing one.
    private func addPastedImages(_ sources: [Data]) async {
        attachmentError = nil
        for data in sources {
            guard ComposerImage.maxCount - attachmentCount > 0 else {
                attachmentError = "最多只能添加 4 张图片"
                break
            }
            preparingCount += 1
            await addImageData(data)
            preparingCount -= 1
        }
    }

    /// Compresses one picture off the main actor and appends it when the
    /// remaining send budget still covers the result.
    private func addImageData(_ data: Data) async {
        let used = attachments.reduce(0) { $0 + $1.data.count }
        let budget = ComposerImage.maxTotalBytes - used
        guard budget > 0 else {
            attachmentError = "图片总大小已达到上限"
            return
        }

        let prepared: ComposerImage.Prepared
        do {
            prepared = try await Task.detached(priority: .userInitiated) {
                try ComposerImage.prepare(data, maxBytes: budget)
            }.value
        } catch let failure as ComposerImage.Failure {
            switch failure {
            case .undecodable:
                attachmentError = "这张图片无法读取"
            case .tooLarge:
                attachmentError = "图片过大，无法压缩到 600 KiB 内"
            }
            return
        } catch {
            attachmentError = "这张图片无法读取"
            return
        }

        guard ComposerImage.maxCount - attachments.count > 0 else {
            attachmentError = "最多只能添加 4 张图片"
            return
        }
        attachments.append(ComposerImage.Attachment(
            id: UUID().uuidString,
            name: ComposerImage.displayName(nextAttachmentNumber),
            data: prepared.data
        ))
        nextAttachmentNumber += 1
    }

    // MARK: - Composer settings chips

    private var chipsRow: some View {
        let settings = model.chatSettings[chatID]
        return HStack(spacing: 6) {
            ForEach(ComposerChipKind.allCases) { kind in
                chip(kind, settings: settings)
            }
            Spacer(minLength: 0)
        }
    }

    private func chip(_ kind: ComposerChipKind, settings: ChatSettingsPayload?) -> some View {
        let name = kind.name(in: settings)
        let active = activePicker == kind
        let error = kind.error(in: settings)
        let pending = kind.pending(in: settings)
        return Button {
            guard model.connection.isReady else { return }
            composerFocused = false
            withAnimation(.easeOut(duration: 0.12)) {
                activePicker = active ? nil : kind
            }
        } label: {
            HStack(spacing: 4) {
                Text(name)
                    .font(Theme.text(12))
                    .foregroundStyle(active ? Theme.accent : Theme.muted)
                    .lineLimit(1)

                if let error {
                    Image(systemName: "exclamationmark.circle.fill")
                        .font(.system(size: 10))
                        .foregroundStyle(Theme.danger)
                        .accessibilityLabel(error)
                } else if pending {
                    ProgressView()
                        .controlSize(.mini)
                        .tint(Theme.muted)
                } else {
                    Image(systemName: "chevron.down")
                        .font(.system(size: 9, weight: .semibold))
                        .foregroundStyle(active ? Theme.accent : Theme.faint)
                }
            }
            .padding(.horizontal, 8)
            .frame(height: 26)
            .background(
                active ? Theme.accentSoft : Theme.raise,
                in: RoundedRectangle(cornerRadius: 7, style: .continuous)
            )
            .overlay {
                RoundedRectangle(cornerRadius: 7, style: .continuous)
                    .strokeBorder(active ? Theme.accent : Theme.line, lineWidth: 0.5)
            }
            .frame(minWidth: 44, minHeight: 44)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .disabled(!model.connection.isReady)
        .accessibilityIdentifier("chat.composer.\(kind.rawValue)")
        .accessibilityLabel("\(kind.title)，\(name)")
    }

    @ViewBuilder
    private var composerPickerOverlay: some View {
        if let kind = activePicker {
            ZStack(alignment: .bottom) {
                Theme.scrim
                    .ignoresSafeArea()
                    .contentShape(Rectangle())
                    .onTapGesture { closePicker() }

                ComposerPickerPanel(
                    kind: kind,
                    settings: model.chatSettings[chatID],
                    onSelect: { value in select(kind: kind, value: value) }
                )
                .padding(.horizontal, 16)
                .padding(.bottom, composerHeight)
                .transition(.opacity)
            }
        }
    }

    private func closePicker() {
        withAnimation(.easeOut(duration: 0.12)) {
            activePicker = nil
        }
    }

    private func select(kind: ComposerChipKind, value: String) {
        closePicker()
        Task {
            switch kind {
            case .model:
                await model.setChatModel(chatID: chatID, value: value)
            case .effort:
                await model.setChatEffort(chatID: chatID, value: value)
            case .permission:
                await model.setChatPermission(chatID: chatID, value: value)
            }
        }
    }

    private func sendDraft() {
        // A pick still being compressed must not be silently dropped from a
        // text send; keep the draft and say why.
        guard !isSending else { return }
        guard preparingCount == 0 else {
            attachmentError = "图片还在处理中"
            return
        }
        let text = draft
        let images = attachments.map {
            ChatImageUpload(name: $0.name, mediaType: ComposerImage.mediaType, data: $0.data)
        }
        isSending = true
        justSent = true
        Task {
            let sent = await model.send(text, chatID: chatID, images: images)
            isSending = false
            if sent {
                draft = ""
                attachments = []
                attachmentError = nil
                composerFocused = false
            } else {
                justSent = false
            }
        }
    }

    private func resolve(_ message: ChatMessage, allow: Bool) {
        guard let permissionID = message.permissionID,
              !resolvingApprovals.contains(permissionID) else {
            return
        }
        resolvingApprovals.insert(permissionID)
        Task {
            await model.resolveApproval(
                chatID: chatID,
                permissionID: permissionID,
                allow: allow
            )
            resolvingApprovals.remove(permissionID)
        }
    }

    private func submitAnswers(_ message: ChatMessage, answers: [String: String]) {
        guard let permissionID = message.permissionID,
              !submittingQuestions.contains(permissionID) else {
            return
        }
        submittingQuestions.insert(permissionID)
        Task {
            await model.answerQuestion(
                chatID: chatID,
                permissionID: permissionID,
                answers: answers
            )
            submittingQuestions.remove(permissionID)
        }
    }
}

/// Scroll metrics kept for the follow rule. A plain reference type keeps the
/// geometry callback's writes out of SwiftUI's observation graph, so a
/// measuring pass does not invalidate the view it is measuring.
private final class ThreadScrollMetrics {
    var distanceFromBottom: CGFloat = 0
    var growthFollowScheduled = false
    var followScheduled = false
}

/// Decides whether an incoming thread update should follow the bottom. Kept
/// outside the view so the near-bottom rule is unit-testable.
private struct ThreadGeometry: Equatable {
    var distanceFromBottom: CGFloat
    var contentHeight: CGFloat
}

enum ThreadScroll {
    static let nearBottom: CGFloat = 80

    static func shouldFollow(
        distanceFromBottom: CGFloat,
        justSent: Bool,
        nearBottom: CGFloat = ThreadScroll.nearBottom
    ) -> Bool {
        justSent || distanceFromBottom < nearBottom
    }
}

// MARK: - Thread pieces

/// The pictures attached to one item: one large thumbnail, two side by side,
/// or a two-column grid with bounded tiles.
private struct ChatImageStrip: View {
    let chatID: String
    let itemID: String
    let images: [ChatImageRefPayload]
    let onOpen: (ChatImageRefPayload) -> Void

    private let maxWidth: CGFloat = 260
    private let spacing: CGFloat = 6

    var body: some View {
        if images.count == 1, let image = images.first {
            ChatImageTile(
                chatID: chatID,
                itemID: itemID,
                image: image,
                maxWidth: maxWidth,
                maxHeight: 200,
                placeholderWidth: 220,
                placeholderHeight: 150,
                onTap: { onOpen(image) }
            )
        } else if images.count == 2 {
            HStack(alignment: .top, spacing: spacing) {
                ForEach(images, id: \.index) { image in
                    ChatImageTile(
                        chatID: chatID,
                        itemID: itemID,
                        image: image,
                        maxWidth: (maxWidth - spacing) / 2,
                        maxHeight: 150,
                        placeholderWidth: nil,
                        placeholderHeight: 120,
                        onTap: { onOpen(image) }
                    )
                }
            }
            .frame(maxWidth: maxWidth, alignment: .leading)
        } else if images.count > 2 {
            LazyVGrid(columns: [
                GridItem(.flexible(), spacing: spacing),
                GridItem(.flexible(), spacing: spacing)
            ], spacing: spacing) {
                ForEach(images, id: \.index) { image in
                    ChatImageTile(
                        chatID: chatID,
                        itemID: itemID,
                        image: image,
                        maxWidth: .infinity,
                        maxHeight: 120,
                        placeholderWidth: nil,
                        placeholderHeight: 100,
                        onTap: { onOpen(image) }
                    )
                }
            }
            .frame(maxWidth: maxWidth)
        }
    }
}

private struct ChatImageTile: View {
    @Environment(AppModel.self) private var model

    let chatID: String
    let itemID: String
    let image: ChatImageRefPayload
    let maxWidth: CGFloat
    let maxHeight: CGFloat
    let placeholderWidth: CGFloat?
    let placeholderHeight: CGFloat
    let onTap: () -> Void

    private var key: String {
        AppModel.chatImageKey(chatID: chatID, itemID: itemID, index: image.index)
    }

    private var picture: UIImage? {
        model.chatImages[key].flatMap(UIImage.init(data:))
    }

    private var isLoading: Bool {
        model.chatImagesLoading.contains(key)
    }

    var body: some View {
        Group {
            if let picture {
                Button(action: onTap) {
                    Image(uiImage: picture)
                        .resizable()
                        .scaledToFit()
                        .frame(maxWidth: maxWidth, maxHeight: maxHeight)
                        .clipShape(RoundedRectangle(cornerRadius: 10, style: .continuous))
                        .contentShape(RoundedRectangle(cornerRadius: 10, style: .continuous))
                }
                .buttonStyle(.plain)
            } else {
                placeholder
            }
        }
        // Readiness is part of the id so a tile whose fetch failed during a
        // reconnect retries as soon as the connection is ready again.
        .task(id: "\(key)|\(model.connection.isReady)") {
            await model.loadChatImage(chatID: chatID, itemID: itemID, index: image.index)
        }
        .accessibilityIdentifier("chat.message.image.\(itemID).\(image.index)")
        .accessibilityLabel(image.name.isEmpty ? "图片" : image.name)
    }

    private var placeholder: some View {
        ZStack {
            RoundedRectangle(cornerRadius: 10, style: .continuous)
                .fill(Theme.raise)

            if isLoading {
                ProgressView()
                    .controlSize(.small)
                    .tint(Theme.muted)
            } else {
                Image(systemName: "photo")
                    .font(.system(size: 18))
                    .foregroundStyle(Theme.faint)
            }
        }
        .frame(width: placeholderWidth, height: placeholderHeight)
        .frame(maxWidth: placeholderWidth == nil ? .infinity : nil)
        .overlay {
            RoundedRectangle(cornerRadius: 10, style: .continuous)
                .strokeBorder(Theme.line, lineWidth: 0.5)
        }
    }
}

/// Identifies one picture for the full-screen viewer.
private struct ChatImageSelection: Identifiable {
    let chatID: String
    let itemID: String
    let index: Int
    let name: String

    var id: String {
        AppModel.chatImageKey(chatID: chatID, itemID: itemID, index: index)
    }
}

/// Black full-screen viewer. The picture is sized to its fit rect so taps on
/// the blank area around it reach the dismissing backdrop while taps on the
/// picture itself do nothing.
private struct ChatImageViewer: View {
    let data: Data?
    let name: String
    let onClose: () -> Void

    private var image: UIImage? {
        data.flatMap(UIImage.init(data:))
    }

    var body: some View {
        GeometryReader { proxy in
            ZStack {
                Color.black
                    .ignoresSafeArea()
                    .contentShape(Rectangle())
                    .onTapGesture(perform: onClose)
                    .accessibilityIdentifier("chat.image.viewer.backdrop")
                    .accessibilityLabel("关闭图片")
                    .accessibilityAddTraits(.isButton)

                if let image {
                    let size = fittedSize(
                        image.size,
                        in: CGSize(
                            width: max(proxy.size.width - 24, 1),
                            height: max(proxy.size.height - 112, 1)
                        )
                    )
                    Image(uiImage: image)
                        .resizable()
                        .scaledToFit()
                        .frame(width: size.width, height: size.height)
                        .contentShape(Rectangle())
                        // Consume taps on the picture so the backdrop below
                        // does not treat them as a dismissal.
                        .onTapGesture {}
                        .accessibilityIdentifier("chat.image.viewer.image")
                        .accessibilityLabel(name.isEmpty ? "图片" : name)
                }
            }
            .overlay(alignment: .topTrailing) {
                Button(action: onClose) {
                    Image(systemName: "xmark")
                        .font(.system(size: 15, weight: .semibold))
                        .foregroundStyle(.white)
                        .frame(width: 36, height: 36)
                        .background(Color.white.opacity(0.14), in: Circle())
                }
                .buttonStyle(.plain)
                .padding(.trailing, 14)
                .padding(.top, 10)
                .accessibilityIdentifier("chat.image.viewer.close")
                .accessibilityLabel("关闭图片")
            }
        }
        .background(Color.black.ignoresSafeArea())
        .statusBarHidden(true)
        .accessibilityElement(children: .contain)
        .accessibilityIdentifier("chat.image.viewer")
    }

    private func fittedSize(_ imageSize: CGSize, in available: CGSize) -> CGSize {
        guard imageSize.width > 0, imageSize.height > 0 else { return available }
        let scale = min(available.width / imageSize.width, available.height / imageSize.height)
        return CGSize(width: imageSize.width * scale, height: imageSize.height * scale)
    }
}

private struct ToolGroupRow: View {
    let tools: [ChatMessage]
    let expanded: Bool
    let expandedTools: Set<String>
    let onToggle: () -> Void
    let onToggleTool: (String) -> Void

    private var groupID: String { tools.first?.id ?? "" }
    private var status: ToolGroupStatus { ThreadRow.status(of: tools) }
    private var lastSummary: String { tools.last?.toolSummary ?? "" }
    private var failureDetail: String { ThreadRow.failureDetail(of: tools) }

    var body: some View {
        VStack(spacing: 0) {
            Button(action: onToggle) {
                HStack(spacing: 7) {
                    Image(systemName: "chevron.right")
                        .font(.system(size: 11, weight: .semibold))
                        .foregroundStyle(Theme.faint)
                        .rotationEffect(.degrees(expanded ? 90 : 0))

                    statusGlyph

                    Image(systemName: "wrench.and.screwdriver")
                        .font(.system(size: 13))
                        .foregroundStyle(Theme.faint)

                    Text("\(tools.count)")
                        .font(Theme.text(12))
                        .foregroundStyle(Theme.muted)

                    Text(lastSummary)
                        .font(Theme.mono(11.5))
                        .foregroundStyle(Theme.muted)
                        .lineLimit(1)
                        .frame(maxWidth: .infinity, alignment: .leading)
                }
                .padding(.horizontal, 11)
                .frame(minHeight: 44)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityIdentifier("chat.tool.group.\(groupID)")
            .accessibilityLabel("工具活动，\(tools.count) 个调用")
            .accessibilityValue(expanded ? "已展开" : "已收起")
            .accessibilityHint(failureDetail)
            .help(failureDetail)

            if expanded {
                ForEach(tools) { tool in
                    Hairline()
                        .padding(.horizontal, 11)

                    ToolActivityRow(
                        messageID: tool.id,
                        summary: tool.toolSummary ?? "",
                        detail: tool.toolDetail ?? "",
                        expanded: expandedTools.contains(tool.id),
                        showsCard: false,
                        onToggle: { onToggleTool(tool.id) }
                    )
                }
            }
        }
        .background(Theme.raise, in: RoundedRectangle(cornerRadius: 9, style: .continuous))
    }

    @ViewBuilder
    private var statusGlyph: some View {
        switch status {
        case .failed:
            Image(systemName: "exclamationmark.triangle.fill")
                .font(.system(size: 11))
                .foregroundStyle(Theme.danger)
                .accessibilityHidden(true)
        case .running:
            ProgressView()
                .controlSize(.mini)
                .tint(Theme.muted)
                .frame(width: 12, height: 12)
                .accessibilityHidden(true)
        case .unknown:
            Circle()
                .fill(Theme.muted)
                .frame(width: 5, height: 5)
                .accessibilityHidden(true)
        case .succeeded:
            Image(systemName: "checkmark")
                .font(.system(size: 11, weight: .semibold))
                .foregroundStyle(Theme.muted)
                .accessibilityHidden(true)
        case .neutral:
            Circle()
                .strokeBorder(Theme.faint, lineWidth: 1)
                .frame(width: 6, height: 6)
                .accessibilityHidden(true)
        }
    }
}

private struct ToolActivityRow: View {
    let messageID: String
    let summary: String
    let detail: String
    let expanded: Bool
    var showsCard = true
    let onToggle: () -> Void

    @State private var detailHeight: CGFloat = 0

    var body: some View {
        VStack(spacing: 0) {
            Button(action: onToggle) {
                HStack(spacing: 7) {
                    Image(systemName: "wrench.and.screwdriver")
                        .font(.system(size: 13))
                        .foregroundStyle(Theme.faint)

                    Text(summary)
                        .font(Theme.text(12.5))
                        .foregroundStyle(Theme.muted)
                        .lineLimit(1)
                        .frame(maxWidth: .infinity, alignment: .leading)

                    Image(systemName: "chevron.right")
                        .font(.system(size: 11, weight: .semibold))
                        .foregroundStyle(Theme.faint)
                        .rotationEffect(.degrees(expanded ? 90 : 0))
                }
                .padding(.horizontal, 11)
                .frame(minHeight: 44)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityIdentifier("chat.tool.row.\(messageID)")
            .accessibilityLabel("工具活动，\(summary)")
            .accessibilityValue(expanded ? "已展开" : "已收起")

            if expanded {
                Hairline()
                    .padding(.horizontal, 11)

                // Detail is capped around 280 pt and scrolls on its own, so a
                // long tool log can never bury the conversation.
                ScrollView(.vertical) {
                    Text(detail)
                        .font(Theme.mono(11.5))
                        .foregroundStyle(Theme.muted)
                        .lineSpacing(3)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .padding(.horizontal, 11)
                        .padding(.vertical, 9)
                        .accessibilityIdentifier("chat.tool.detail.\(messageID)")
                        .background {
                            GeometryReader { proxy in
                                Color.clear.preference(
                                    key: ToolDetailHeightKey.self,
                                    value: proxy.size.height
                                )
                            }
                        }
                }
                .frame(height: min(max(detailHeight, 1), 280))
                .onPreferenceChange(ToolDetailHeightKey.self) { detailHeight = $0 }
            }
        }
        .background(
            showsCard ? Theme.raise : Color.clear,
            in: RoundedRectangle(cornerRadius: 9, style: .continuous)
        )
    }
}

private struct ToolDetailHeightKey: PreferenceKey {
    static let defaultValue: CGFloat = 0

    static func reduce(value: inout CGFloat, nextValue: () -> CGFloat) {
        value = max(value, nextValue())
    }
}

private struct RunCard: View {
    let run: Run

    private var outputPreview: String {
        if !run.terminalText.isEmpty {
            return run.terminalText
                .split(separator: "\n", omittingEmptySubsequences: false)
                .suffix(2)
                .joined(separator: "\n")
        }
        return run.output.suffix(2).map { $0.text.isEmpty ? " " : $0.text }.joined(separator: "\n")
    }

    private var statusColor: Color {
        switch run.status {
        case .running: return Theme.accent
        case .awaitingApproval: return Theme.warn
        case .completed: return Theme.ok
        case .unknown: return Theme.muted
        }
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack(spacing: 7) {
                Text(run.name)
                    .font(Theme.text(14, weight: .semibold))
                    .foregroundStyle(Theme.text)
                    .lineLimit(1)

                MonoChip(text: run.terminalID)

                Text(run.status.label)
                    .font(Theme.text(11.5, weight: .medium))
                    .foregroundStyle(statusColor)
                    .lineLimit(1)

                Spacer(minLength: 0)
            }

            Text(outputPreview)
                .font(Theme.mono(11.5))
                .lineSpacing(4.2)
                .foregroundStyle(Theme.muted)
                .frame(maxWidth: .infinity, alignment: .leading)
                .padding(.horizontal, 9)
                .padding(.vertical, 7)
                .background(Theme.raise, in: RoundedRectangle(cornerRadius: 7, style: .continuous))

            HStack(spacing: 2) {
                Spacer(minLength: 0)
                Text("查看终端")
                    .font(Theme.text(13, weight: .medium))
                Image(systemName: "chevron.right")
                    .font(.system(size: 11, weight: .semibold))
            }
            .foregroundStyle(Theme.accent)
        }
        .padding(.leading, 14)
        .padding(.trailing, 12)
        .padding(.top, 11)
        .padding(.bottom, 9)
        .background(Theme.surface)
        .overlay(alignment: .leading) {
            Rectangle()
                .fill(Theme.accent)
                .frame(width: 2)
        }
        .clipShape(RoundedRectangle(cornerRadius: 13, style: .continuous))
        .overlay {
            RoundedRectangle(cornerRadius: 13, style: .continuous)
                .strokeBorder(Theme.line, lineWidth: 0.5)
        }
        .contentShape(Rectangle())
    }
}

private struct ApprovalCard: View {
    let state: ApprovalState?
    let command: String
    let hint: String
    let workingDirectory: String?
    let isConnected: Bool
    let isResolving: Bool
    let onDeny: () -> Void
    let onAllow: () -> Void

    @State private var commandExpanded = false
    @State private var copied = false
    @State private var copyResetTask: Task<Void, Never>?

    private var decision: ApprovalDecision? { state?.decision }
    private var isExpired: Bool { state == .expired }
    private var isLongCommand: Bool {
        command.count > 180 || command.filter { $0 == "\n" }.count > 3
    }
    private var actionsDisabled: Bool { !isConnected || isResolving }

    private var headerIcon: String {
        if isExpired { return "clock.badge.exclamationmark" }
        guard let decision else { return "exclamationmark.triangle.fill" }
        return decision == .allowed ? "checkmark.circle.fill" : "xmark.circle.fill"
    }

    private var headerColor: Color {
        if isExpired { return Theme.faint }
        guard let decision else { return Theme.warn }
        return decision == .allowed ? Theme.ok : Theme.danger
    }

    private var title: String {
        if isExpired { return "审批已过期" }
        return decision == nil ? "需要审批" : "审批已处理"
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack(spacing: 6) {
                Image(systemName: headerIcon)
                    .font(.system(size: 14))
                Text(title)
                    .font(Theme.text(13, weight: .semibold))
                    .accessibilityIdentifier("chat.approval.title")
            }
            .foregroundStyle(headerColor)

            Text(isExpired ? "这条命令已失效，不再等待审批。" : "允许执行下面的命令？")
                .font(Theme.text(13.5))
                .foregroundStyle(Theme.text)
                .accessibilityIdentifier("chat.approval.question")

            // An approval surface must never hide the command it is asking
            // about: wrap it over as many lines as it needs and let a long
            // command expand on demand.
            Text(command)
                .font(Theme.mono(12))
                .foregroundStyle(Theme.commandText)
                .lineLimit(isLongCommand && !commandExpanded ? 5 : nil)
                .frame(maxWidth: .infinity, alignment: .leading)
                .padding(.horizontal, 9)
                .padding(.vertical, 7)
                .background(Theme.commandBackground, in: RoundedRectangle(cornerRadius: 6, style: .continuous))
                .overlay {
                    RoundedRectangle(cornerRadius: 6, style: .continuous)
                        .strokeBorder(Theme.commandBorder, lineWidth: 0.5)
                }
                .textSelection(.enabled)
                .accessibilityIdentifier("chat.approval.command")
                .accessibilityLabel(command)

            HStack(spacing: 8) {
                if let workingDirectory, !workingDirectory.isEmpty {
                    HStack(spacing: 3) {
                        Image(systemName: "folder")
                            .font(.system(size: 9))
                        Text(workingDirectory)
                            .font(Theme.mono(10.5))
                            .lineLimit(1)
                            .truncationMode(.middle)
                    }
                    .foregroundStyle(Theme.faint)
                    .accessibilityElement(children: .combine)
                    .accessibilityIdentifier("chat.approval.cwd")
                    .accessibilityLabel("工作目录，\(workingDirectory)")
                }

                Spacer(minLength: 0)

                if isLongCommand {
                    Button(commandExpanded ? "收起" : "展开") {
                        withAnimation(.easeOut(duration: 0.14)) {
                            commandExpanded.toggle()
                        }
                    }
                    .font(Theme.text(11, weight: .medium))
                    .foregroundStyle(Theme.accent)
                    .frame(minWidth: 44, minHeight: 44)
                    .contentShape(Rectangle())
                    .accessibilityIdentifier("chat.approval.expand")
                    .accessibilityLabel(commandExpanded ? "收起命令" : "展开完整命令")
                }

                Button {
                    UIPasteboard.general.string = command
                    copied = true
                    copyResetTask?.cancel()
                    copyResetTask = Task {
                        try? await Task.sleep(nanoseconds: 1_500_000_000)
                        guard !Task.isCancelled else { return }
                        copied = false
                    }
                } label: {
                    HStack(spacing: 3) {
                        Image(systemName: copied ? "checkmark" : "doc.on.doc")
                            .font(.system(size: 10))
                        Text(copied ? "已复制" : "复制")
                            .font(Theme.text(11, weight: .medium))
                    }
                    .foregroundStyle(copied ? Theme.ok : Theme.accent)
                    .frame(minWidth: 44, minHeight: 44)
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityIdentifier("chat.approval.copy")
                .accessibilityLabel(copied ? "已复制命令" : "复制命令")
            }

            Text(hint)
                .font(Theme.text(11.5))
                .foregroundStyle(Theme.faint)
                .accessibilityIdentifier("chat.approval.hint")

            if let decision {
                HStack(spacing: 6) {
                    Image(systemName: decision == .allowed ? "checkmark.circle.fill" : "xmark.circle.fill")
                        .font(.system(size: 15))
                    Text(decision.rawValue)
                        .font(Theme.text(13.5, weight: .semibold))
                }
                .foregroundStyle(decision == .allowed ? Theme.ok : Theme.danger)
                .accessibilityElement(children: .combine)
                .accessibilityIdentifier("chat.approval.state")
                .accessibilityLabel(decision.rawValue)

                Text(decision == .allowed ? "已记录，命令可以继续执行。" : "已拒绝，这条命令不会执行。")
                    .font(Theme.text(11.5))
                    .foregroundStyle(Theme.faint)
                    .accessibilityIdentifier("chat.approval.note")
            } else if !isExpired {
                if !isConnected {
                    Text("未连接 Mac，无法审批")
                        .font(Theme.text(11.5))
                        .foregroundStyle(Theme.faint)
                        .accessibilityIdentifier("chat.approval.offline")
                }

                HStack(spacing: 8) {
                    if isResolving {
                        ProgressView()
                            .controlSize(.mini)
                            .tint(Theme.muted)
                        Text("正在处理…")
                            .font(Theme.text(11.5))
                            .foregroundStyle(Theme.faint)
                    }

                    Spacer(minLength: 0)

                    Button("拒绝", action: onDeny)
                        .buttonStyle(SecondaryActionStyle(danger: true))
                        .disabled(actionsDisabled)
                        .opacity(actionsDisabled ? 0.5 : 1)
                        .accessibilityIdentifier("chat.approval.deny")
                        .accessibilityLabel("拒绝")

                    Button("允许", action: onAllow)
                        .buttonStyle(PrimaryActionStyle())
                        .disabled(actionsDisabled)
                        .opacity(actionsDisabled ? 0.5 : 1)
                        .accessibilityIdentifier("chat.approval.allow")
                        .accessibilityLabel("允许")
                }
            }
        }
        .padding(12)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(Theme.surface, in: RoundedRectangle(cornerRadius: 13, style: .continuous))
        .overlay {
            RoundedRectangle(cornerRadius: 13, style: .continuous)
                .strokeBorder(Theme.approvalBorder, lineWidth: 0.5)
        }
        .onDisappear {
            copyResetTask?.cancel()
        }
    }
}

/// An AskUserQuestion permission card. It shares the approval card's surface,
/// hairline separators and quiet type, and shows one block per question while
/// the card is pending. The selection lives only in this view; submitting
/// sends the answers and the desktop's next delta settles the card.
private struct QuestionCard: View {
    let questions: [ChatQuestionPayload]
    let state: ApprovalState?
    let answers: [String: String]
    let isConnected: Bool
    let isSubmitting: Bool
    let onSubmit: ([String: String]) -> Void

    @State private var selections: [Int: Set<Int>] = [:]
    @State private var freeTexts: [Int: String] = [:]

    private var isExpired: Bool { state == .expired }

    /// Anything but pending means the desktop already settled the row; no
    /// option can be changed then.
    private var isSettled: Bool {
        switch state {
        case .answered, .expired, .allowed, .denied: return true
        case .pending, nil: return false
        }
    }

    private var stateText: String? {
        if state == .answered { return "已回答" }
        if isExpired { return "已失效" }
        return nil
    }

    private var allAnswered: Bool {
        !questions.isEmpty && questions.indices.allSatisfy {
            !answerText(for: $0, question: questions[$0]).isEmpty
        }
    }

    private var canSubmit: Bool { isConnected && allAnswered && !isSubmitting }

    private var builtAnswers: [String: String] {
        var result: [String: String] = [:]
        for (index, question) in questions.enumerated() {
            let answer = answerText(for: index, question: question)
            if !answer.isEmpty {
                result[question.question] = answer
            }
        }
        return result
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 9) {
            header

            Hairline()

            ForEach(Array(questions.enumerated()), id: \.offset) { index, question in
                if index > 0 {
                    Hairline()
                }
                questionBlock(index: index, question: question)
            }

            footer
        }
        .padding(12)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(Theme.surface, in: RoundedRectangle(cornerRadius: 13, style: .continuous))
        .overlay {
            RoundedRectangle(cornerRadius: 13, style: .continuous)
                .strokeBorder(Theme.line, lineWidth: 0.5)
        }
        .accessibilityElement(children: .contain)
    }

    private var header: some View {
        HStack(spacing: 6) {
            Image(systemName: "questionmark.circle")
                .font(.system(size: 14))

            Text("Claude 提问")
                .font(Theme.text(13, weight: .semibold))
                .accessibilityIdentifier("chat.question.title")

            Spacer(minLength: 0)

            if let stateText {
                Text(stateText)
                    .font(Theme.text(12))
                    .foregroundStyle(isExpired ? Theme.faint : Theme.ok)
                    .accessibilityIdentifier("chat.question.state")
            }
        }
        .foregroundStyle(Theme.accent)
    }

    @ViewBuilder
    private func questionBlock(index: Int, question: ChatQuestionPayload) -> some View {
        VStack(alignment: .leading, spacing: 7) {
            if !question.header.isEmpty {
                Text(question.header)
                    .font(Theme.text(11, weight: .semibold))
                    .foregroundStyle(Theme.muted)
                    .lineLimit(1)
                    .padding(.horizontal, 6)
                    .padding(.vertical, 2)
                    .background(
                        Theme.raise,
                        in: RoundedRectangle(cornerRadius: 4, style: .continuous)
                    )
                    .overlay {
                        RoundedRectangle(cornerRadius: 4, style: .continuous)
                            .strokeBorder(Theme.line, lineWidth: 0.5)
                    }
                    .accessibilityIdentifier("chat.question.\(index).header")
            }

            Text(question.question)
                .font(Theme.text(13))
                .foregroundStyle(Theme.text)
                .fixedSize(horizontal: false, vertical: true)
                .accessibilityIdentifier("chat.question.\(index).text")
                .accessibilityLabel(question.question)
                // Each question is a Rotor heading, so VoiceOver can jump
                // between questions instead of walking every option.
                .accessibilityHeading(.h3)

            if isSettled {
                Text(settledAnswer(for: question))
                    .font(Theme.text(13))
                    .foregroundStyle(Theme.text)
                    .fixedSize(horizontal: false, vertical: true)
                    .accessibilityIdentifier("chat.question.\(index).answer")
            } else {
                ForEach(Array(question.options.enumerated()), id: \.offset) { optionIndex, option in
                    optionRow(
                        index: index,
                        optionIndex: optionIndex,
                        question: question,
                        option: option
                    )
                }

                otherRow(index: index, question: question)
            }
        }
        .accessibilityElement(children: .contain)
        .accessibilityIdentifier("chat.question.\(index).block")
    }

    private func optionRow(
        index: Int,
        optionIndex: Int,
        question: ChatQuestionPayload,
        option: ChatQuestionOptionPayload
    ) -> some View {
        let selected = selections[index]?.contains(optionIndex) == true
        return Button {
            withAnimation(.easeOut(duration: 0.12)) {
                toggle(index: index, optionIndex: optionIndex, question: question)
            }
        } label: {
            HStack(alignment: .top, spacing: 8) {
                indicator(selected: selected, multiSelect: question.multiSelect)
                    .padding(.top, 1)

                VStack(alignment: .leading, spacing: 1) {
                    Text(option.label)
                        .font(Theme.text(12.5))
                        .foregroundStyle(selected ? Theme.accent : Theme.text)
                        .multilineTextAlignment(.leading)

                    if let description = option.description, !description.isEmpty {
                        Text(description)
                            .font(Theme.text(11.5))
                            .foregroundStyle(Theme.faint)
                            .multilineTextAlignment(.leading)
                    }
                }

                Spacer(minLength: 0)
            }
            .padding(.horizontal, 10)
            .padding(.vertical, 7)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(
                selected ? Theme.accentSoft : Theme.raise,
                in: RoundedRectangle(cornerRadius: 8, style: .continuous)
            )
            .overlay {
                RoundedRectangle(cornerRadius: 8, style: .continuous)
                    .strokeBorder(selected ? Theme.accent : Theme.line, lineWidth: 0.5)
            }
            .frame(minHeight: 44)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier("chat.question.\(index).option.\(optionIndex)")
        .accessibilityLabel(optionLabel(option))
        .accessibilityValue(selected ? "已选择" : "未选择")
        .accessibilityAddTraits(selected ? [.isSelected] : [])
    }

    private func optionLabel(_ option: ChatQuestionOptionPayload) -> String {
        guard let description = option.description, !description.isEmpty else {
            return option.label
        }
        return "\(option.label)，\(description)"
    }

    /// A 14pt radio for single-select questions and a rounded checkbox for
    /// multi-select ones.
    @ViewBuilder
    private func indicator(selected: Bool, multiSelect: Bool) -> some View {
        if multiSelect {
            ZStack {
                RoundedRectangle(cornerRadius: 3.5, style: .continuous)
                    .fill(selected ? Theme.accent : Color.clear)

                if selected {
                    Image(systemName: "checkmark")
                        .font(.system(size: 8, weight: .bold))
                        .foregroundStyle(.white)
                }
            }
            .frame(width: 14, height: 14)
            .overlay {
                RoundedRectangle(cornerRadius: 3.5, style: .continuous)
                    .strokeBorder(selected ? Theme.accent : Theme.lineStrong, lineWidth: 0.8)
            }
        } else {
            ZStack {
                Circle()
                    .fill(selected ? Theme.accent : Color.clear)

                if selected {
                    Circle()
                        .fill(.white)
                        .frame(width: 5, height: 5)
                }
            }
            .frame(width: 14, height: 14)
            .overlay {
                Circle()
                    .strokeBorder(selected ? Theme.accent : Theme.lineStrong, lineWidth: 0.8)
            }
        }
    }

    private func otherRow(index: Int, question: ChatQuestionPayload) -> some View {
        HStack(spacing: 8) {
            Image(systemName: "pencil")
                .font(.system(size: 11))
                .foregroundStyle(Theme.faint)

            Text("其他")
                .font(Theme.text(12.5))
                .foregroundStyle(Theme.muted)

            TextField(
                "输入自定义回答",
                text: freeTextBinding(index: index, multiSelect: question.multiSelect)
            )
            .font(Theme.text(12.5))
            .foregroundStyle(Theme.text)
            .tint(Theme.accent)
            .textFieldStyle(.plain)
            .submitLabel(.done)
            .accessibilityIdentifier("chat.question.\(index).other")
            .accessibilityLabel("其他，为「\(question.question)」输入自定义回答")
        }
        .padding(.horizontal, 10)
        .padding(.vertical, 8)
        .frame(minHeight: 44)
        .background(Theme.raise, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
        .overlay {
            RoundedRectangle(cornerRadius: 8, style: .continuous)
                .strokeBorder(Theme.line, lineWidth: 0.5)
        }
    }

    @ViewBuilder
    private var footer: some View {
        if isSettled {
            Text(isExpired ? "已失效，这条提问不再等待回答。" : "已回答，Claude 会继续处理。")
                .font(Theme.text(11.5))
                .foregroundStyle(Theme.faint)
                .accessibilityIdentifier("chat.question.explanation")
        } else {
            if !isConnected {
                Text("未连接 Mac，无法回答")
                    .font(Theme.text(11.5))
                    .foregroundStyle(Theme.faint)
                    .accessibilityIdentifier("chat.question.offline")
            } else if !allAnswered {
                Text("回答全部问题后提交")
                    .font(Theme.text(11.5))
                    .foregroundStyle(Theme.faint)
                    .accessibilityIdentifier("chat.question.hint")
            }

            HStack(spacing: 8) {
                Spacer(minLength: 0)

                Button {
                    onSubmit(builtAnswers)
                } label: {
                    HStack(spacing: 7) {
                        if isSubmitting {
                            ProgressView()
                                .controlSize(.small)
                                .tint(.white)
                        }
                        Text(isSubmitting ? "提交中…" : "提交")
                    }
                }
                .buttonStyle(PrimaryActionStyle())
                .disabled(!canSubmit)
                .opacity(canSubmit ? 1 : 0.5)
                .accessibilityIdentifier("chat.question.submit")
                .accessibilityLabel(isSubmitting ? "正在提交" : "提交")
            }
        }
    }

    private func settledAnswer(for question: ChatQuestionPayload) -> String {
        let value = answers[question.question] ?? ""
        return value.isEmpty ? "—" : value
    }

    private func freeTextBinding(index: Int, multiSelect: Bool) -> Binding<String> {
        Binding(
            get: { freeTexts[index] ?? "" },
            set: { value in
                freeTexts[index] = value
                // Typed text is the single-select answer, so an earlier choice
                // must not silently win the merge.
                if !multiSelect,
                   !value.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                    selections[index] = []
                }
            }
        )
    }

    private func toggle(index: Int, optionIndex: Int, question: ChatQuestionPayload) {
        if question.multiSelect {
            var current = selections[index] ?? []
            if current.contains(optionIndex) {
                current.remove(optionIndex)
            } else {
                current.insert(optionIndex)
            }
            selections[index] = current
        } else {
            selections[index] = [optionIndex]
            freeTexts[index] = ""
        }
    }

    /// Mirrors the desktop's answer merge: for a single-select question the
    /// trimmed free text wins; for multi-select it is appended to the chosen
    /// labels; labels join with a comma and a space.
    private func answerText(for index: Int, question: ChatQuestionPayload) -> String {
        let free = (freeTexts[index] ?? "")
            .trimmingCharacters(in: .whitespacesAndNewlines)
        let labels = question.options.enumerated()
            .filter { selections[index]?.contains($0.offset) == true }
            .map { $0.element.label }

        if question.multiSelect {
            var parts = labels
            if !free.isEmpty {
                parts.append(free)
            }
            return parts.joined(separator: ", ")
        }
        return free.isEmpty ? (labels.first ?? "") : free
    }
}

/// A quiet outlined action. Destructive approvals use the danger outline
/// instead of relying on tint alone.
private struct SecondaryActionStyle: ButtonStyle {
    var danger = false

    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .font(Theme.text(14, weight: .medium))
            .foregroundStyle(danger ? Theme.danger : Theme.text)
            .padding(.horizontal, 15)
            .frame(minWidth: 68, minHeight: 44)
            .background(Theme.surface, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
            .overlay {
                RoundedRectangle(cornerRadius: 10, style: .continuous)
                    .strokeBorder(
                        danger ? Theme.danger.opacity(0.45) : Theme.lineStrong,
                        lineWidth: danger ? 1 : 0.5
                    )
            }
            .opacity(configuration.isPressed ? 0.6 : 1)
    }
}

private struct PrimaryActionStyle: ButtonStyle {
    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .font(Theme.text(14, weight: .medium))
            .foregroundStyle(.white)
            .padding(.horizontal, 15)
            .frame(minWidth: 68, minHeight: 44)
            .background(Theme.accent, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
            .overlay {
                RoundedRectangle(cornerRadius: 10, style: .continuous)
                    .strokeBorder(Theme.accent, lineWidth: 0.5)
            }
            .opacity(configuration.isPressed ? 0.75 : 1)
    }
}

// MARK: - Composer settings

private enum ComposerChipKind: String, CaseIterable, Identifiable {
    case model
    case effort
    case permission

    var id: String { rawValue }

    var title: String {
        switch self {
        case .model: return "模型"
        case .effort: return "推理强度"
        case .permission: return "权限模式"
        }
    }

    var fallback: String {
        switch self {
        case .model: return "模型"
        case .effort: return "继承"
        case .permission: return "仅 hc"
        }
    }

    func name(in settings: ChatSettingsPayload?) -> String {
        guard let settings else { return fallback }
        let value: String
        switch self {
        case .model: value = settings.modelName
        case .effort: value = settings.effortName
        case .permission: value = settings.modeName
        }
        return value.isEmpty ? fallback : value
    }

    func pending(in settings: ChatSettingsPayload?) -> Bool {
        guard let settings else { return false }
        switch self {
        case .model: return settings.modelPending
        case .effort: return settings.effortPending
        case .permission: return settings.modePending
        }
    }

    func error(in settings: ChatSettingsPayload?) -> String? {
        guard let settings else { return nil }
        let value: String
        switch self {
        case .model: value = settings.modelError
        case .effort: value = settings.effortError
        case .permission: value = settings.modeError
        }
        return value.isEmpty ? nil : value
    }

    func selectedValue(in settings: ChatSettingsPayload?) -> String {
        guard let settings else { return "" }
        switch self {
        case .model: return settings.model
        case .effort: return settings.effort
        case .permission: return settings.mode
        }
    }

    func options(in settings: ChatSettingsPayload?) -> [ComposerPickerOption] {
        guard let settings else { return [] }
        switch self {
        case .model:
            return settings.models.map {
                ComposerPickerOption(
                    value: $0.value,
                    name: $0.name.isEmpty ? ($0.value.isEmpty ? "默认" : $0.value) : $0.name,
                    description: nil
                )
            }
        case .effort:
            return settings.efforts.map {
                ComposerPickerOption(
                    value: $0.value,
                    name: $0.name.isEmpty ? ($0.value.isEmpty ? "继承" : $0.value) : $0.name,
                    description: nil
                )
            }
        case .permission:
            return settings.modes.map {
                ComposerPickerOption(value: $0.value, name: $0.name, description: $0.description)
            }
        }
    }
}

private struct ComposerPickerOption: Identifiable {
    let value: String
    let name: String
    let description: String?

    var id: String { value }
}

private struct ComposerPickerPanel: View {
    let kind: ComposerChipKind
    let settings: ChatSettingsPayload?
    let onSelect: (String) -> Void

    private var options: [ComposerPickerOption] {
        kind.options(in: settings)
    }

    private var rowHeight: CGFloat {
        kind == .permission ? 46 : 42
    }

    private var scrollHeight: CGFloat {
        let separators = CGFloat(max(0, options.count - 1)) * 0.5
        return min(320, CGFloat(options.count) * rowHeight + separators)
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            Text(kind.title)
                .font(Theme.text(11.5, weight: .semibold))
                .foregroundStyle(Theme.faint)
                .padding(.horizontal, 8)
                .padding(.top, 2)
                .padding(.bottom, 5)
                .accessibilityIdentifier("chat.composer.picker")
                .accessibilityLabel(kind.title)

            if options.isEmpty {
                Text("暂无选项")
                    .font(Theme.text(12))
                    .foregroundStyle(Theme.faint)
                    .padding(.horizontal, 8)
                    .frame(height: 42)
            } else {
                ScrollView {
                    VStack(spacing: 0) {
                        ForEach(Array(options.enumerated()), id: \.element.id) { index, option in
                            if index > 0 {
                                Hairline().padding(.leading, 8)
                            }
                            Button {
                                onSelect(option.value)
                            } label: {
                                row(option, selected: option.value == kind.selectedValue(in: settings))
                            }
                            .buttonStyle(.plain)
                            .accessibilityIdentifier("chat.composer.\(kind.rawValue).\(option.value)")
                            .accessibilityLabel(option.name)
                        }
                    }
                }
                .frame(height: scrollHeight)
            }
        }
        .padding(6)
        .background(
            Theme.surface,
            in: RoundedRectangle(cornerRadius: 12, style: .continuous)
        )
        .overlay {
            RoundedRectangle(cornerRadius: 12, style: .continuous)
                .strokeBorder(Theme.line, lineWidth: 0.5)
        }
        .shadow(color: Theme.panelShadow, radius: 28, y: 10)
    }

    private func row(_ option: ComposerPickerOption, selected: Bool) -> some View {
        HStack(spacing: 9) {
            VStack(alignment: .leading, spacing: 1) {
                Text(option.name)
                    .font(Theme.text(13.5, weight: selected ? .medium : .regular))
                    .foregroundStyle(selected ? Theme.accent : Theme.text)
                    .lineLimit(1)

                if let description = option.description, !description.isEmpty {
                    Text(description)
                        .font(Theme.text(11.5))
                        .foregroundStyle(Theme.muted)
                        .lineLimit(2)
                }
            }

            Spacer(minLength: 0)

            if selected {
                Image(systemName: "checkmark")
                    .font(.system(size: 13, weight: .semibold))
                    .foregroundStyle(Theme.accent)
            }
        }
        .padding(.horizontal, 8)
        .padding(.vertical, 4)
        .frame(maxWidth: .infinity, minHeight: rowHeight, alignment: .leading)
        .background(
            selected ? Theme.accentSoft : Color.clear,
            in: RoundedRectangle(cornerRadius: 8, style: .continuous)
        )
        .contentShape(Rectangle())
    }
}

private struct ComposerHeightPreferenceKey: PreferenceKey {
    static let defaultValue: CGFloat = 0

    static func reduce(value: inout CGFloat, nextValue: () -> CGFloat) {
        value = max(value, nextValue())
    }
}

