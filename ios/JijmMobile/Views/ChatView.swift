import PhotosUI
import QuickLook
import SwiftUI
import Textual
import UIKit
import UniformTypeIdentifiers

/// The iPad's readable chat column (spec 16.3). A window narrower than the cap
/// keeps the phone layout exactly as it was.
enum ChatLayout {
    static let maxColumnWidth: CGFloat = 760
}

struct ChatView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    @Environment(\.horizontalSizeClass) private var sizeClass
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    let chatID: String
    var columnWidth: CGFloat = ChatLayout.maxColumnWidth
    var closesChatOnDisappear = true
    var embeddedInPad = false
    /// The workspace lives on the stack the chat is already in, so the phone
    /// root owns the push and the header only asks for it. A chat shown
    /// inside another view's own stack (the bot list) passes nothing and its
    /// menu leaves the workspace item out.
    var onOpenWorkbench: (() -> Void)? = nil
    /// The header menu's 投屏: the phone root presents the cast full-screen,
    /// so a chat inside another stack (the iPad shell, which has its own
    /// 投屏 module) passes nothing and its menu leaves the item out.
    var onOpenScreenCast: ((String) -> Void)? = nil
    var onSwitchChat: ((String) -> Void)? = nil

    @State private var draft = ""
    @State private var savedDraft = ""
    @State private var historyIndex: Int?
    @State private var showSettingsSheet = false
    @State private var showPhotoPicker = false
    @State private var keyboardVisible = false
    @State private var keyboardRising = false
    @State private var showAttachmentFiles = false
    @State private var dictation = ComposerDictation()
    @State private var attachments: [ComposerImage.Attachment] = []
    @State private var fileAttachments: [PendingFileAttachment] = []
    @State private var preparingCount = 0
    @State private var attachmentError: String?
    @State private var nextAttachmentNumber = 1
    @State private var photoPickerItems: [PhotosPickerItem] = []
    @State private var photoCardHeight: CGFloat = 0
    @State private var photoLibrary = ComposerPhotoLibrary()
    @State private var preparingPhotoIDs: Set<String> = []
    /// Expansion is per message, so one tool row never opens another.
    @State private var expandedTools: Set<String> = []
    /// Turn process windows stay collapsed by default and open as a bounded
    /// scrollable viewport keyed by their first step id.
    @State private var expandedTurnProcesses: Set<String> = []
    @State private var viewerImage: ChatImageSelection?
    @State private var linkFileTarget: ChatFileLinkTarget?
    @State private var linkImageTarget: ChatImageLinkTarget?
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
    /// The header menu's 删除: an archive is a hide, a delete is not, so the
    /// delete asks first, with the same wording as the list's row menu.
    @State private var showDeleteConfirm = false
    @State private var showChatMore = false
    @State private var showChatSwitcher = false
    /// The stop button asks before it reaches the host; the running turn is
    /// already working, so a mis-tap should not silently end it.
    @State private var showStopConfirm = false
    @State private var showBtwSheet = false
    @State private var showAgentStatusSheet = false
    @State private var showTerminalSheet = false
    @State private var btwReference: String?
    @State private var composerCaretRequest = 0
    @FocusState private var composerFocused: Bool

    private var chat: ChatSummary? { model.chat(id: chatID) }
    private var messages: [ChatMessage] { model.loadedMessages(for: chatID) }
    /// Memoized in the model against the thread revision; non-blocking so
    /// opening a cold 12+ MB chat never stalls the main thread during push.
    private var rows: [ThreadRow] { model.loadedThreadRows(for: chatID) }
    private var isLoadingThread: Bool {
        !model.isThreadLoaded(chatID) && model.isThreadPrewarming(chatID)
    }
    private var threadRevision: Int { model.threadRevision(for: chatID) }
    private var hasTerminal: Bool {
        !(model.chatTerminals[model.resolvedChatID(for: chatID)] ?? []).isEmpty
    }
    private var run: Run? {
        guard let runID = chat?.runID else { return nil }
        return model.run(id: runID, chatID: chatID)
    }

    private var composerShowsStop: Bool {
        model.chatTurnInterruptible(chatID)
    }

    private var canSend: Bool {
        !isSending
            && !dictation.isActive
            && model.canSend(
                chatID: chatID,
                hasText: !draft.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty,
                hasImages: !attachments.isEmpty,
                hasFiles: !fileAttachments.isEmpty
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

    private var canAttachFiles: Bool {
        model.chatAttachmentsSupported(chatID: chatID) && fileAttachments.count < 12
    }

    // MARK: - Slash commands

    private var slashQuery: String? { SlashCommands.query(in: draft) }

    private var slashState: ChatCommandsPayload? { model.chatCommands[chatID] }

    private var slashMatches: [ChatCommandPayload] {
        guard let query = slashQuery else { return [] }
        return SlashCommands.matches(slashState?.commands ?? [], query: query)
    }

    private var showsSlashPalette: Bool {
        // The draft alone decides: a half-typed command is unambiguous even
        // when the field is not first responder (hardware keyboards and a
        // restored draft both happen).
        slashQuery != nil
            && !dictation.isActive
            && photoCardHeight == 0
    }

    private var showsAttachmentStrip: Bool {
        attachmentError != nil
            || (photoCardHeight <= 0 && (!attachments.isEmpty || !fileAttachments.isEmpty || preparingCount > 0))
    }

    private var attachedPhotoIDs: Set<String> {
        Set(attachments.compactMap(\.assetID))
    }

    var body: some View {
        VStack(spacing: 0) {
            if chat == nil {
                missingChatState
            } else {
            if sizeClass == .compact {
                phoneHeader.zIndex(2)
            }

            ScrollViewReader { proxy in
                VStack(spacing: 0) {
                    ScrollView {
                        // Lazy rows: a long conversation builds only what is on
                        // screen, so a streaming publish does not rebuild the
                        // whole thread.
                        LazyVStack(alignment: .leading, spacing: 16) {
                            ForEach(rows) { row in
                                rowView(row)
                            }

                            Color.clear
                                .frame(height: 1)
                                .id("thread.bottom")
                        }
                        .padding(.horizontal, 16)
                        .padding(.top, 16)
                        .padding(.bottom, 8)
                    }
                    // The cached thread paints before `messages.count` can change,
                    // so a listener alone never lands on the latest message. Anchor
                    // the initial offset only: growing image tiles must not pull a
                    // reader who is browsing history.
                    .defaultScrollAnchor(.bottom, for: .initialOffset)
                    .defaultScrollAnchor(keyboardRising ? .bottom : nil, for: .sizeChanges)
                    .jijmThreadScrollEdges(top: sizeClass == .compact ? 48 : 0,
                                           bottom: 32,
                                           enabled: sizeClass == .compact)
                    .scrollDismissesKeyboard(.interactively)
                    .onReceive(NotificationCenter.default.publisher(
                        for: UIResponder.keyboardWillShowNotification
                    )) { note in
                        followKeyboardRise(note)
                    }
                    .onReceive(NotificationCenter.default.publisher(
                        for: UIResponder.keyboardDidShowNotification
                    )) { _ in
                        finishKeyboardRise(proxy: proxy)
                    }
                    .onReceive(NotificationCenter.default.publisher(
                        for: UIResponder.keyboardDidHideNotification
                    )) { _ in
                        keyboardRising = false
                    }
                    .jijmDismissKeyboardOnTap {
                        if model.isChatUnread(chatID) {
                            Task { await model.markChatRead(chatID) }
                        }
                    }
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
                        if !scrollMetrics.userPaused,
                           new.contentHeight > old.contentHeight + 1,
                           old.distanceFromBottom < ThreadScroll.nearBottom {
                            scheduleGrowthFollow(proxy)
                        }
                    }
                    .onScrollPhaseChange { _, phase in
                        switch phase {
                        case .interacting:
                            scrollMetrics.userPaused = true
                            if model.isChatUnread(chatID) {
                                Task { await model.markChatRead(chatID) }
                            }
                        case .decelerating:
                            scrollMetrics.userPaused = true
                        case .idle:
                            if scrollMetrics.distanceFromBottom < 4 {
                                scrollMetrics.userPaused = false
                            }
                        default:
                            break
                        }
                    }
                    .overlay {
                        if rows.isEmpty && isLoadingThread {
                            VStack(spacing: 10) {
                                ProgressView()
                                    .tint(Theme.muted)
                                Text("正在加载对话…")
                                    .font(Theme.text(12.5))
                                    .foregroundStyle(Theme.muted)
                            }
                            .frame(maxWidth: .infinity, maxHeight: .infinity)
                            .accessibilityIdentifier("chat.loading")
                        }
                    }
                    .onAppear {
                        model.prewarmThread(chatID)
                        lastMessageCount = messages.count
                        if !messages.isEmpty {
                            landOnThreadBottom(proxy)
                        }
                    }
                    .onDisappear {
                        didLandOnThread = false
                    }
                    .onChange(of: chatID) { _, newChatID in
                        didLandOnThread = false
                        model.prewarmThread(newChatID)
                        let count = model.loadedMessages(for: newChatID).count
                        lastMessageCount = count
                        if count > 0 {
                            landOnThreadBottom(proxy)
                        }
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
                            justSent: justSent,
                            userPaused: scrollMetrics.userPaused
                        ) {
                            justSent = false
                            scrollMetrics.userPaused = false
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
                            scrollMetrics.userPaused = false
                            // Same deferral as the send follow: an animated scroll
                            // started from inside this update runs while the
                            // keyboard goes away and the thread grows, which parks
                            // the lazy list in a measuring pass it never leaves.
                            scheduleFollow(proxy)
                        }
                    }
                    .padding(.top, sizeClass == .compact ? -48 : 0)
                    .padding(.bottom, -32)

                    VStack(spacing: 0) {
                        if showNewMessages {
                            newMessagesPill(proxy)
                                .frame(height: 0, alignment: .bottom)
                        }
                        if isSending {
                            sendingRow.padding(.horizontal, 16).padding(.vertical, 4)
                        }
                        if let btw = model.chatBtw(for: chatID), btw.open { btwBanner(btw) }
                        composer
                    }
                    .zIndex(1)
                }
            }
            }
        }
        // The iPad's readable column: thread, cards, composer and the
        // context strip share one lane, centered in a wider band. The default
        // is 760 pt; the iPad shell passes 660, or 540 beside the diff float.
        .frame(maxWidth: columnWidth)
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .ignoresSafeArea(.container, edges: .bottom)
        .background(Theme.background.ignoresSafeArea())
        .jijmObserveKeyboard(isVisible: $keyboardVisible)
        .jijmInteractiveBack(isEnabled: !embeddedInPad && viewerImage == nil)
        .navigationBarTitleDisplayMode(.inline)
        .navigationBarBackButtonHidden(true)
        .toolbar {
            if !embeddedInPad {
                ToolbarItem(placement: .topBarLeading) {
                    Button {
                        dismiss()
                    } label: {
                        Image(systemName: "chevron.left")
                            .font(.system(size: 18, weight: .medium))
                            .foregroundStyle(Theme.muted)
                            .frame(width: 44, height: 44)
                            .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                    .accessibilityIdentifier("chat.back")
                    .accessibilityLabel("返回对话")
                }
                .jijmPlainBackground()

                ToolbarItem(placement: .principal) {
                    chatTitlePill
                }

                ToolbarItemGroup(placement: .topBarTrailing) {
                    chatTerminalButton
                    moreMenu
                }
                .jijmPlainBackground()
            }
        }
        .toolbarBackground(Theme.background, for: .navigationBar)
        .toolbarBackground(.visible, for: .navigationBar)
        .toolbar(embeddedInPad || sizeClass == .compact ? .hidden : .visible, for: .navigationBar)
        .toolbar(.hidden, for: .tabBar)
        .chatLinks(
            chatID: chatID,
            projectID: chat?.projectID,
            client: { model.chatClient(chatID) },
            onOpenFile: { linkFileTarget = $0 },
            onOpenImage: { linkImageTarget = $0 }
        )
        .sheet(item: $linkFileTarget) { target in
            ChatFileSheet(link: target)
                .jijmNoticeBanner()
                .presentationDetents([.medium, .large])
                .presentationDragIndicator(.visible)
        }
        .fullScreenCover(item: $linkImageTarget) { target in
            ChatImageLinkViewer(target: target) {
                linkImageTarget = nil
            }
        }
        .fullScreenCover(item: $enlargedMermaid) { diagram in
            MermaidDiagramFullScreenView(diagram: diagram) {
                enlargedMermaid = nil
            }
        }
        .overlay {
            if let selection = viewerImage {
                ChatImageZoomViewer(
                    data: selection.data,
                    name: selection.name,
                    position: selection.index + 1,
                    count: selection.count,
                    source: selection.source,
                    sourceCornerRadius: selection.cornerRadius,
                    onClose: { viewerImage = nil }
                )
            }
        }
        .onChange(of: photoPickerItems) { _, items in
            guard !items.isEmpty else { return }
            let picked = items
            photoPickerItems = []
            Task { await addPickedPhotos(picked) }
        }
        .onChange(of: composerFocused) { _, focused in
            if focused {
                closePhotoCard()
                if model.isChatUnread(chatID) {
                    Task { await model.markChatRead(chatID) }
                }
            }
        }
        .onChange(of: showSettingsSheet || showStopConfirm) { _, shown in
            if shown { dictation.cancel() }
        }
        .sheet(isPresented: $showSettingsSheet) {
            ChatSettingsSheet(chatID: chatID)
        }
        .sheet(isPresented: $showChatSwitcher) {
            if let switchableChats {
                ChatSwitcherSheet(
                    currentID: chatID,
                    projectName: chat?.project ?? "",
                    chats: switchableChats
                ) { nextID in
                    showChatSwitcher = false
                    guard nextID != chatID else { return }
                    Haptics.selection()
                    onSwitchChat?(nextID)
                }
            }
        }
        .onChange(of: chatID) { _, _ in
            dictation.cancel()
            viewerImage = nil
            closePhotoCard()
        }
        .sheet(isPresented: $showBtwSheet, onDismiss: { btwReference = nil }) {
            ChatBtwSheet(chatID: chatID, reference: btwReference)
                .jijmNoticeBanner()
        }
        .sheet(isPresented: $showAgentStatusSheet) {
            ChatAgentStatusSheet(chatID: chatID)
                .jijmNoticeBanner()
        }
        .sheet(isPresented: $showTerminalSheet) {
            ChatTerminalView(chatID: chatID)
                .jijmNoticeBanner()
                .presentationDetents([.medium, .large])
                .presentationDragIndicator(.visible)
        }
        .task(id: chatID) {
            await model.refreshChatTerminals(chatID: chatID)
        }
        .task {
            await model.openChat(chatID, markRead: closesChatOnDisappear)
        }
        .onDisappear {
            guard closesChatOnDisappear else { return }
            Task {
                guard model.currentChatID == chatID else { return }
                await model.closeChat()
            }
        }
    }

    // MARK: - Title

    private func btwBanner(_ btw: ChatBtwStatePayload) -> some View {
        HStack(spacing: 8) {
            Button {
                showBtwSheet = true
            } label: {
                HStack(spacing: 8) {
                    Text("/btw")
                        .font(Theme.mono(11, weight: .semibold))
                        .foregroundStyle(Theme.accent)
                        .padding(.horizontal, 6)
                        .padding(.vertical, 2)
                        .background(Theme.accentSoft, in: Capsule())

                    if btw.working {
                        ProgressView()
                            .controlSize(.mini)
                    }

                    Text(btw.turns.last?.question ?? "临时旁白")
                        .font(Theme.text(12, weight: .medium))
                        .foregroundStyle(Theme.text)
                        .lineLimit(1)

                    if btw.turns.count > 1 {
                        Text("\(btw.turns.count) 轮")
                            .font(Theme.text(11))
                            .foregroundStyle(Theme.muted)
                    }

                    Spacer(minLength: 0)
                }
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityIdentifier("chat.btw.open")

            if btw.working {
                Button {
                    Task { await model.interruptChatBtw(chatID: chatID) }
                } label: {
                    Image(systemName: "stop.fill")
                        .font(.system(size: 10, weight: .semibold))
                        .foregroundStyle(Theme.danger)
                        .frame(width: 26, height: 26)
                        .background(Theme.raise, in: Circle())
                }
                .buttonStyle(.plain)
                .accessibilityIdentifier("chat.btw.stop")
                .accessibilityLabel("中断 /btw")
            }

            Button {
                Task { await model.closeChatBtw(chatID: chatID) }
            } label: {
                Image(systemName: "xmark")
                    .font(.system(size: 11, weight: .medium))
                    .foregroundStyle(Theme.muted)
                    .frame(width: 26, height: 26)
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityIdentifier("chat.btw.close")
            .accessibilityLabel("关闭 /btw")
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 7)
        .background(Theme.surface, in: RoundedRectangle(cornerRadius: 12, style: .continuous))
        .overlay {
            RoundedRectangle(cornerRadius: 12, style: .continuous)
                .strokeBorder(Theme.line, lineWidth: 1)
        }
        .padding(.horizontal, 16)
        .padding(.top, 4)
    }

    private var phoneHeader: some View {
        HStack(spacing: 10) {
            Button { dismiss() } label: {
                Image(systemName: "chevron.left")
                    .frame(width: 44, height: 44)
                    .jijmThreadChromeSurface(in: Circle(), interactive: true)
                    .contentShape(Circle())
            }
            .buttonStyle(.plain)
            .accessibilityIdentifier("chat.back")
            .accessibilityLabel("返回对话")

            phoneTitle
                .frame(maxWidth: .infinity)

            Button { openTerminalSheet() } label: {
                ZStack(alignment: .topTrailing) {
                    Image(systemName: "terminal")
                        .frame(width: 44, height: 44)
                        .jijmThreadChromeSurface(in: Circle(), interactive: true)
                        .contentShape(Circle())
                    if !(model.chatTerminals[model.resolvedChatID(for: chatID)] ?? []).isEmpty {
                        Circle()
                            .fill(Theme.terminalGreen)
                            .frame(width: 7, height: 7)
                            .offset(x: -9, y: 9)
                    }
                }
            }
            .buttonStyle(.plain)
            .disabled(chat == nil)
            .accessibilityIdentifier("chat.terminal")
            .accessibilityLabel("终端")

            // On iOS 26 a Menu grows over the title and ellipsis, putting
            // its first action under the next tap on either control.
            Button { showChatMore = true } label: {
                Image(systemName: "ellipsis")
                    .frame(width: 44, height: 44)
                    .jijmThreadChromeSurface(in: Circle(), interactive: true)
                    .contentShape(Circle())
            }
            .buttonStyle(.plain)
            .accessibilityIdentifier("chat.more")
            .accessibilityLabel("更多")
            .popover(isPresented: $showChatMore, arrowEdge: .top) {
                VStack(spacing: 0) {
                    chatMoreItems
                }
                .buttonStyle(ChatActionStyle())
                .padding(.horizontal, 16)
                .padding(.vertical, 8)
                .frame(width: 250)
                .presentationCompactAdaptation(.popover)
            }
        }
        .font(.system(size: 16, weight: .medium))
        .foregroundStyle(Theme.muted)
        .padding(.horizontal, 14)
        .padding(.vertical, 5)
        .jijmGlassGroup()
        .background {
            if #unavailable(iOS 26.0) {
                Rectangle().fill(.ultraThinMaterial).opacity(0.44).allowsHitTesting(false)
            }
        }
    }

    private struct ChatActionStyle: ButtonStyle {
        @Environment(\.isEnabled) private var isEnabled

        func makeBody(configuration: Configuration) -> some View {
            configuration.label
                .font(.body)
                .foregroundStyle(configuration.role == .destructive ? Theme.danger : Theme.text)
                .frame(maxWidth: .infinity, minHeight: 48, alignment: .leading)
                .contentShape(Rectangle())
                .opacity(isEnabled ? (configuration.isPressed ? 0.5 : 1) : 0.4)
        }
    }

    /// Opening the terminal must not leave the keyboard owned by the hidden
    /// chat composer; the terminal claims focus itself once attached.
    private func openTerminalSheet() {
        composerFocused = false
        KeyboardDismiss.resign()
        showTerminalSheet = true
    }

    private func openChatSwitcher() {
        guard switchableChats != nil else { return }
        composerFocused = false
        KeyboardDismiss.resign()
        Haptics.selection()
        showChatSwitcher = true
    }

    private var chatTerminalButton: some View {
        Button {
            openTerminalSheet()
        } label: {
            ZStack(alignment: .topTrailing) {
                Image(systemName: "terminal")
                    .font(.system(size: 16, weight: .medium))
                    .foregroundStyle(hasTerminal ? Theme.text : Theme.muted)
                    .frame(width: 44, height: 44)
                    .contentShape(Rectangle())
                if hasTerminal {
                    Circle()
                        .fill(Theme.terminalGreen)
                        .frame(width: 6, height: 6)
                        .offset(x: -10, y: 10)
                }
            }
        }
        .buttonStyle(.plain)
        .disabled(chat == nil)
        .accessibilityIdentifier("chat.terminal")
        .accessibilityLabel("终端")
    }

    /// The same menu for the regular navigation bar's trailing item, where the
    /// bar supplies the surface.
    private var moreMenu: some View {
        Menu {
            chatMoreItems
        } label: {
            Image(systemName: "ellipsis")
                .font(.system(size: 17, weight: .medium))
                .foregroundStyle(Theme.muted)
                .frame(width: 44, height: 44)
                .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .disabled(chat == nil)
        .accessibilityIdentifier("chat.more")
        .accessibilityLabel("更多")
    }

    /// The host this chat's 投屏 casts, nil when no host supports casting
    /// (or the embedding stack cannot present a cast at all).
    private var screenCastHostID: String? {
        guard onOpenScreenCast != nil else { return nil }
        return model.screenCastHostID(forChat: chatID)
    }

    /// A supported-but-unavailable host keeps its entry, with the reason in
    /// the title (the list menu's detail, the archive item's pattern):
    /// tapping still opens the cast page, which explains how to fix it.
    private var screenCastLabel: String {
        if let hostID = screenCastHostID,
           let detail = model.screenCastUnavailableDetail(hostID: hostID) {
            return "投屏（\(detail)）"
        }
        return "投屏"
    }

    /// The header's 更多 menu:投屏 first, then the workspace, then this
    /// conversation's own lifecycle — archive (reversible, with an undo bar
    /// on the list) and delete (confirmed). Archive is disabled with its
    /// reason while the chat can still move, so the refusal shows before
    /// the tap, not after it.
    @ViewBuilder
    private var chatMoreItems: some View {
        if let onOpenScreenCast, let hostID = screenCastHostID {
            Button {
                showChatMore = false
                onOpenScreenCast(hostID)
            } label: {
                Label(screenCastLabel, systemImage: "display")
            }
            .accessibilityIdentifier("chat.more.screenCast")
            Divider()
        }
        if let onOpenWorkbench {
            Button {
                showChatMore = false
                onOpenWorkbench()
            } label: {
                Label("工作区", systemImage: "macwindow")
            }
            .accessibilityIdentifier("chat.more.workbench")
            Divider()
        }
        if let chat {
            if chat.archivedAt > 0 {
                Button {
                    showChatMore = false
                    restoreChat()
                } label: {
                    Label("恢复对话", systemImage: "arrow.uturn.backward")
                }
                .accessibilityIdentifier("chat.more.restore")
            } else {
                Button {
                    showChatMore = false
                    archiveChat()
                } label: {
                    Label(archiveLabel, systemImage: "archivebox")
                }
                .disabled(archiveBlocker != nil)
                .accessibilityIdentifier("chat.more.archive")
            }
            Divider()
            Button(role: .destructive) {
                showChatMore = false
                showDeleteConfirm = true
            } label: {
                Label("删除对话", systemImage: "trash")
            }
            .accessibilityIdentifier("chat.more.delete")
        }
    }

    private var archiveBlocker: String? {
        model.chatArchiveBlocker(id: chatID)
    }

    private var archiveStatus: String? {
        model.chatArchiveStatus(id: chatID)
    }

    /// The refusal or the live activity rides in the item itself: an iOS menu
    /// has no subtitle. Busy chats still show their status but stay clickable;
    /// only a bot's own conversation is disabled.
    private var archiveLabel: String {
        if let blocker = archiveBlocker { return "归档对话（\(blocker)）" }
        if let status = archiveStatus { return "归档对话（\(status)）" }
        return "归档对话"
    }

    /// Archiving leaves this screen: the chat no longer belongs in the list
    /// behind it, and the undo bar there is the way back.
    private func archiveChat() {
        guard archiveBlocker == nil, model.archiveChat(id: chatID) else { return }
        Haptics.impact(.light)
        if !embeddedInPad { dismiss() }
    }

    private func restoreChat() {
        guard model.setChatArchived(id: chatID, archived: false) else { return }
        Haptics.impact(.light)
    }

    private func deleteChat() {
        if model.deleteChat(id: chatID) {
            Haptics.warning()
            if !embeddedInPad { dismiss() }
        } else {
            Haptics.error()
        }
    }

    @ViewBuilder
    private var phoneTitle: some View {
        if switchableChats != nil {
            Button { openChatSwitcher() } label: {
                phoneTitleSurface
            }
            .buttonStyle(.plain)
            .accessibilityIdentifier("chat.title")
            .accessibilityLabel("切换对话，当前 \(chat?.title ?? "对话")")
            .accessibilityHint("打开项目内的对话列表")
        } else {
            phoneTitleSurface.accessibilityIdentifier("chat.title")
        }
    }

    private var phoneTitleSurface: some View {
        let settings = model.chatSettings[chatID]
        let isOffline = !model.connection.isReady || chat?.hostOnline == false
        let status: (Color, String) = {
            if isOffline { return (Theme.warn, "离线") }
            if chat?.needsAnswer == true || chat?.needsApproval == true || chat?.status == .blocked {
                return (Theme.warn, "待处理")
            }
            if model.loadedChatTurnRunning(chatID) || chat?.status == .running {
                return (Theme.signal, "运行中")
            }
            return chat?.status == .done ? (Theme.ok, "已完成") : (Theme.faint, "空闲")
        }()
        return VStack(spacing: 3) {
            Text(chat?.title ?? "对话")
                .font(.headline)
                .foregroundStyle(Theme.text)
                .lineLimit(1)
            HStack(spacing: 4) {
                if isOffline {
                    Image(systemName: "exclamationmark.circle.fill")
                        .font(.system(size: 10))
                        .foregroundStyle(Theme.warn)
                        .accessibilityLabel(status.1)
                } else {
                    Circle().fill(status.0).frame(width: 6, height: 6)
                        .accessibilityLabel(status.1)
                }
                Image(systemName: "folder")
                Text(chat?.project ?? "").lineLimit(1)
                if let settings {
                    let modelName = settings.modelName.lowercased()
                    let engine = settings.engine.isEmpty
                        && ["sonnet", "opus", "haiku", "claude"].contains(where: modelName.contains)
                        ? "claude" : settings.engine
                    ChatEngineGlyph(engine: engine, name: settings.engineName).padding(.leading, 4)
                }
            }
            .font(.caption2)
            .foregroundStyle(Theme.muted)
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 6)
        .frame(maxWidth: .infinity, minHeight: 46)
        .jijmFloatingSurface(in: Capsule(), interactive: switchableChats != nil)
        .accessibilityElement(children: .combine)
    }

    @ViewBuilder
    private var chatTitlePill: some View {
        if switchableChats != nil {
            Button { openChatSwitcher() } label: {
                titlePill(showsChevron: true)
            }
            .buttonStyle(.plain)
            .accessibilityIdentifier("chat.title")
            .accessibilityLabel("切换对话，当前 \(chat?.title ?? "对话")")
            .accessibilityHint("打开项目内的对话列表")
        } else {
            titlePill(showsChevron: false)
        }
    }

    private func titlePill(showsChevron: Bool) -> some View {
        let isOffline = !model.connection.isReady || chat?.hostOnline == false
        return HStack(spacing: 6) {
            if isOffline {
                Image(systemName: "exclamationmark.circle.fill")
                    .font(.system(size: 11))
                    .foregroundStyle(Theme.warn)
            }
            Text(chat?.title ?? "对话")
                .font(Theme.text(13, weight: .medium))
                .foregroundStyle(Theme.text)
                .lineLimit(1)
                .accessibilityIdentifier(showsChevron ? "chat.title.label" : "chat.title")

            if showsChevron {
                Image(systemName: "chevron.down")
                    .font(.system(size: 9, weight: .semibold))
                    .foregroundStyle(Theme.faint)
            }
        }
        .padding(.horizontal, 10)
        .frame(width: 250, height: 30)
        .background(Theme.surface, in: RoundedRectangle(cornerRadius: 9, style: .continuous))
        .overlay {
            RoundedRectangle(cornerRadius: 9, style: .continuous)
                .strokeBorder(Theme.line, lineWidth: 1)
        }
        .contentShape(Rectangle())
    }

    private var switchableChats: [ChatSummary]? {
        guard onSwitchChat != nil else { return nil }
        let projectID = chat?.projectID ?? ""
        let candidates = model.chats.filter { candidate in
            guard !model.isBotChat(candidate.id) else { return false }
            guard candidate.id == chatID || candidate.archivedAt == 0 else { return false }
            guard !projectID.isEmpty else { return true }
            return candidate.projectID == projectID
        }
        guard candidates.contains(where: { $0.id != chatID }) else { return nil }
        return candidates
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
                let deleted = withAnimation(ListExitMotion.animation(reduceMotion: reduceMotion)) {
                    model.deleteChat(id: chatID)
                }
                if deleted {
                    Haptics.warning()
                    dismiss()
                } else {
                    Haptics.error()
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

    // MARK: - Thread

    /// One landing per appearance: the thread can arrive from cache already
    /// populated, so waiting for a count change would never run. Resetting the
    /// flag on disappear also re-lands after returning from RunView.
    private func landOnThreadBottom(_ proxy: ScrollViewProxy) {
        guard !didLandOnThread else { return }
        didLandOnThread = true
        scrollMetrics.userPaused = false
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
            guard !scrollMetrics.userPaused else { return }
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
            guard !scrollMetrics.userPaused,
                  scrollMetrics.distanceFromBottom > 1 else { return }
            proxy.scrollTo("thread.bottom", anchor: .bottom)
        }
    }

    private func followKeyboardRise(_ note: Notification) {
        let info = note.userInfo
        let duration = (info?[UIResponder.keyboardAnimationDurationUserInfoKey] as? NSNumber)?
            .doubleValue ?? 0.25
        let curve = (info?[UIResponder.keyboardAnimationCurveUserInfoKey] as? NSNumber)?
            .uintValue ?? UInt(UIView.AnimationCurve.easeInOut.rawValue)
        justSent = false
        scrollMetrics.userPaused = false
        showNewMessages = false
        withAnimation(reduceMotion ? nil : ThreadScroll.keyboardAnimation(duration: duration, curve: curve)) {
            keyboardRising = true
        }
    }

    private func finishKeyboardRise(proxy: ScrollViewProxy) {
        keyboardRising = false
        DispatchQueue.main.async {
            guard !scrollMetrics.userPaused,
                  scrollMetrics.distanceFromBottom > 1 else { return }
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
            scrollMetrics.userPaused = false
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
        case .turnProcess(let steps):
            let processID = steps.first?.id ?? ""
            let isChatRunning = model.loadedChatTurnRunning(chatID) || chat?.status == .running
            let isLive = isChatRunning && row.id == rows.last?.id
            TurnProcessWindow(
                steps: steps,
                isLive: isLive,
                expanded: expandedTurnProcesses.contains(processID),
                expandedTools: expandedTools,
                onToggle: { toggleTurnProcess(processID) },
                onToggleTool: toggleTool
            )
        }
    }

    private func toggleTurnProcess(_ processID: String) {
        withAnimation(.easeInOut(duration: 0.18)) {
            if expandedTurnProcesses.contains(processID) {
                expandedTurnProcesses.remove(processID)
            } else {
                expandedTurnProcesses.insert(processID)
            }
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
                    .font(.caption)
                    .foregroundStyle(Theme.muted)

                MermaidMarkdownText(
                    markdown: text,
                    accessibilityIdentifier: message.accessibilityID ?? "chat.message.orchestrator",
                    bodyFont: .body,
                    isStreaming: message.itemStatus == .running,
                    onOpenDiagram: { enlargedMermaid = $0 }
                )

                if !text.isEmpty {
                    Menu {
                        Button("针对这条 /btw 追问", systemImage: "text.bubble") {
                            btwReference = String(text.prefix(4_000))
                            showBtwSheet = true
                        }
                    } label: {
                        Image(systemName: "ellipsis")
                            .foregroundStyle(Theme.faint)
                            .frame(width: 44, height: 28)
                    }
                    .accessibilityLabel("回复操作")
                }

                if !message.images.isEmpty {
                    ChatImageStrip(
                        chatID: chatID,
                        itemID: message.id,
                        images: message.images,
                        onOpen: { image, source in
                            openViewer(itemID: message.id, image: image, count: message.images.count, source: source)
                        }
                    )
                    .padding(.top, 1)
                }
                if !message.attachments.isEmpty {
                    ChatFileAttachmentStrip(chatID: chatID, attachments: message.attachments)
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
            if let cardRun = model.run(id: runID, chatID: chatID) {
                NavigationLink(value: AppRoute.workbench(chatID: chatID)) {
                    RunCard(run: cardRun)
                }
                .buttonStyle(.plain)
                .accessibilityIdentifier("chat.run.card")
                .accessibilityLabel("运行 \(cardRun.name)，终端 \(cardRun.terminalID)，\(cardRun.status.label)，打开工作区")
            }

        case .approval(let command, let hint):
            ApprovalCard(
                state: message.permissionState,
                command: command,
                hint: hint,
                workingDirectory: run?.cwd,
                isConnected: model.connection.isReady,
                isResolving: message.permissionID.map { resolvingApprovals.contains($0) } ?? false,
                onDeny: { resolve(message, allow: false) },
                onAllow: { resolve(message, allow: true) }
            )

        case .question:
            QuestionCard(
                questions: message.questions,
                state: message.permissionState,
                answers: message.questionAnswers,
                isConnected: model.connection.isReady,
                isSubmitting: message.permissionID.map { submittingQuestions.contains($0) } ?? false,
                onSubmit: { answers in submitAnswers(message, answers: answers) }
            )

        case .system(let text):
            HStack(spacing: 5) {
                Image(systemName: "checkmark.circle")
                    .font(.system(size: 11))
                Text(text)
                    .font(Theme.text(11.5))
                    .textSelection(.enabled)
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
        let waiting = message.itemStatus?.isWaitingForModel == true
        return HStack(alignment: .bottom, spacing: 0) {
            Spacer(minLength: 72)

            VStack(alignment: .trailing, spacing: 3) {
                VStack(alignment: .trailing, spacing: hasImages && !text.isEmpty ? 2 : 0) {
                    if hasImages {
                        ChatImageStrip(
                            chatID: chatID,
                            itemID: message.id,
                            images: message.images,
                            cornerRadius: 6,
                            onOpen: { image, source in
                                openViewer(
                                    itemID: message.id,
                                    image: image,
                                    count: message.images.count,
                                    source: source,
                                    cornerRadius: 6
                                )
                            }
                        )
                        .opacity(waiting ? 0.65 : 1)
                        .accessibilityHint(waiting ? "等待模型读取" : "")
                    }

                    if !message.attachments.isEmpty {
                        ChatFileAttachmentStrip(chatID: chatID, attachments: message.attachments)
                            .opacity(waiting ? 0.65 : 1)
                    }

                    if !text.isEmpty {
                        InlineText(markdown: text)
                            .textual.inlineStyle(waiting ? MarkdownStyle.waitingInline : MarkdownStyle.inline)
                            .textual.textSelection(.enabled)
                            .textual.copyAllText(text)
                            .font(.body)
                            .lineSpacing(3)
                            .foregroundStyle(waiting ? Theme.muted : Theme.text)
                            .fixedSize(horizontal: false, vertical: true)
                            .padding(.horizontal, hasImages || !message.attachments.isEmpty ? 7 : 12)
                            .padding(.vertical, hasImages ? 4 : 9)
                            .accessibilityIdentifier(identifier)
                            .accessibilityLabel(text)
                            .accessibilityHint(waiting ? "等待模型读取" : "")
                    }
                }
                .padding(hasImages || !message.attachments.isEmpty ? 6 : 0)
                .background(
                    Theme.bubble,
                    in: RoundedRectangle(cornerRadius: 12, style: .continuous)
                )

                if let status = message.itemStatus,
                   let label = model.userRowStatusText(status, chatID: chatID, itemID: message.id) {
                    statusRow(label, messageID: message.id, retryable: status.canRetry)
                }
            }
        }
        .frame(maxWidth: .infinity, alignment: .trailing)
        .contextMenu {
            if !text.isEmpty {
                Button("填入输入框重编", systemImage: "pencil") {
                    historyIndex = nil
                    savedDraft = ""
                    draft = text
                    composerFocused = true
                }
            }
            if !text.isEmpty {
                Button("复制", systemImage: "document.on.document") { UIPasteboard.general.string = text }
            }
        }
    }

    /// The phone's honest progress under a sent bubble. Only a failed or
    /// interrupted host execution offers retry; nothing animates.
    private func statusRow(_ label: String, messageID: String, retryable: Bool) -> some View {
        HStack(spacing: 2) {
            Text(label)
                .accessibilityIdentifier("chat.message.status")

            if retryable {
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

    private func openViewer(
        itemID: String,
        image: ChatImageRefPayload,
        count: Int,
        source: ImageZoomSource,
        cornerRadius: CGFloat = 10
    ) {
        let key = AppModel.chatImageKey(chatID: chatID, itemID: itemID, index: image.index)
        // Only a decoded thumbnail can fill the viewer; a failed fetch keeps
        // its quiet placeholder and stays put.
        guard let data = model.chatImages[key] else { return }
        viewerImage = ChatImageSelection(
            chatID: chatID,
            itemID: itemID,
            index: image.index,
            count: count,
            name: image.name,
            data: data,
            source: source,
            cornerRadius: cornerRadius
        )
    }

    private func openComposerViewer(_ attachment: ComposerImage.Attachment, source: ImageZoomSource) {
        guard UIImage(data: attachment.data) != nil else { return }
        viewerImage = ChatImageSelection(
            chatID: chatID,
            itemID: "composer.\(attachment.id)",
            index: 0,
            count: 1,
            name: attachment.name,
            data: attachment.data,
            source: source,
            cornerRadius: 8
        )
    }

    // MARK: - Composer

    private var composer: some View {
        let showsSend = !keyboardVisible && !composerFocused && (canSend || isSending)
        let rowInset: CGFloat = 12
        // The 36 pt buttons sit inside 44 pt tap targets.
        let buttonInset: CGFloat = 4
        return VStack(spacing: 6) {
            if showsAttachmentStrip {
                ComposerAttachmentStrip(
                    attachments: attachments,
                    preparingCount: preparingCount,
                    error: attachmentError,
                    showsThumbnails: photoCardHeight <= 0,
                    idPrefix: "chat.composer.attachment",
                    onRemove: removeAttachment,
                    onOpen: { attachment, source in
                        openComposerViewer(attachment, source: source)
                    }
                )
                .padding(.horizontal, 16)
            }
            if !fileAttachments.isEmpty {
                ComposerFileAttachmentStrip(files: fileAttachments) { index in
                    guard fileAttachments.indices.contains(index) else { return }
                    fileAttachments.remove(at: index)
                }
                .padding(.horizontal, 16)
            }

            if let historyIndex {
                HStack(spacing: 6) {
                    Text("历史 \(historyIndex + 1) / \(historyPrompts.count)")
                    if !savedDraft.isEmpty { Text("· 已暂存草稿").foregroundStyle(Theme.muted) }
                    Button("恢复草稿", systemImage: "xmark", action: restoreDraft)
                        .labelStyle(.iconOnly)
                        .buttonStyle(.plain)
                        .padding(.leading, 4)
                }
                .font(.footnote)
                .padding(.horizontal, 12)
                .padding(.vertical, 6)
                .jijmThreadChromeSurface(in: Capsule())
                .accessibilityIdentifier("chat.composer.history")
            }

            if composerShowsStop, let agentStatus = model.chatAgentStatus(for: chatID) {
                HStack(spacing: 8) {
                    ChatAgentStatusPill(status: agentStatus) {
                        showAgentStatusSheet = true
                    }
                    .frame(maxWidth: .infinity, alignment: .leading)
                    ComposerStopPill(id: "chat.composer.stop", title: "") {
                        showStopConfirm = true
                    } onHold: {
                        Task { await model.interruptChat(chatID: chatID) }
                    }
                    .fixedSize(horizontal: true, vertical: false)
                }
                .padding(.leading, rowInset + buttonInset)
                .padding(.trailing, rowInset + (showsSend ? buttonInset : 0))
                .transition(.opacity.combined(with: .scale(scale: 0.94)))
            } else if let agentStatus = model.chatAgentStatus(for: chatID) {
                ChatAgentStatusPill(status: agentStatus) {
                    showAgentStatusSheet = true
                }
                .padding(.horizontal, 12)
                .transition(.opacity.combined(with: .scale(scale: 0.94)))
            } else if composerShowsStop {
                ComposerStopPill(id: "chat.composer.stop", title: "编排器运行中") {
                    showStopConfirm = true
                } onHold: {
                    Task { await model.interruptChat(chatID: chatID) }
                }
            }

            ComposerDictationStatus(dictation: dictation, idPrefix: "chat.composer")
                .padding(.horizontal, 16)

            if showsSlashPalette {
                SlashCommandPalette(
                    commands: slashMatches,
                    query: slashQuery ?? "",
                    loaded: slashState?.loaded ?? false,
                    failure: slashState?.error ?? "",
                    canRetry: !model.chatCommandsUnsupported.contains(chatID),
                    idPrefix: "chat.composer",
                    onChoose: chooseSlashCommand,
                    onRetry: { Task { await model.retryChatCommands(chatID: chatID) } }
                )
                .padding(.horizontal, 12)
                .transition(.opacity.combined(with: .move(edge: .bottom)))
                .task {
                    await model.prepareChatCommands(chatID: chatID)
                }
            }

            HStack(alignment: .bottom, spacing: 7) {
                Menu {
                    Button("文件", systemImage: "doc") { showAttachmentFiles = true }
                        .disabled(!canAttachFiles || dictation.isActive)
                    if UIPasteboard.general.hasImages {
                        Button("粘贴截图", systemImage: "clipboard") {
                            let sources = (UIPasteboard.general.images ?? []).compactMap { $0.pngData() }
                            Task { await addPastedImages(sources) }
                        }
                        .disabled(!canAttach || dictation.isActive)
                    }
                    Button("对话配置", systemImage: "slider.horizontal.3") {
                        KeyboardDismiss.resign()
                        showSettingsSheet = true
                    }
                    .accessibilityIdentifier("chat.composer.settings")
                    if !historyPrompts.isEmpty {
                        Menu("最近输入", systemImage: "clock.arrow.circlepath") {
                            ForEach(Array(historyPrompts.prefix(12).enumerated()), id: \.offset) { index, text in
                                Button(text) { selectHistory(index) }
                            }
                        }
                    }
                } label: {
                    Image(systemName: "plus")
                        .font(.system(size: 17))
                        .rotationEffect(.degrees(photoCardHeight > 0 ? 45 : 0))
                        .frame(width: 36, height: 36)
                        .jijmThreadChromeSurface(in: Circle(), interactive: true)
                        .frame(width: 44, height: 44)
                } primaryAction: {
                    if photoCardHeight > 0 {
                        closePhotoCard()
                    } else {
                        openPhotoCard()
                    }
                }
                .foregroundStyle(Theme.text)
                .animation(.snappy(duration: 0.24), value: photoCardHeight > 0)
                .simultaneousGesture(
                    LongPressGesture(minimumDuration: 0.3)
                        .onEnded { _ in closePhotoCard() }
                )
                .accessibilityIdentifier("chat.composer.attach")
                .accessibilityLabel("照片与更多")

                HStack(alignment: .bottom, spacing: 0) {
                    ComposerTextView(
                        text: $draft,
                        placeholder: model.composerPlaceholder(chatID: chatID),
                        isFocused: $composerFocused,
                        onPasteImages: { sources in
                            Task { await addPastedImages(sources) }
                        },
                        onSend: sendDraft,
                        identifier: "chat.composer.field",
                        accessibilityLabel: "回复编排器",
                        isEditable: !dictation.isActive,
                        onHistorySwipe: handleHistorySwipe,
                        allowsMultilineHistorySwipe: historyIndex != nil,
                        caretRequest: composerCaretRequest
                    )
                    ComposerDictationButton(
                        draft: $draft,
                        dictation: dictation,
                        idPrefix: "chat.composer",
                        isEnabled: !isSending
                    )
                }
                .jijmThreadChromeSurface(in: ComposerFieldShape(), fillOpacity: 0.84)

                if showsSend {
                    Button(action: sendDraft) {
                        Image(systemName: "arrow.up")
                            .font(.system(size: 14, weight: .semibold))
                            .foregroundStyle(.white)
                            .frame(width: 36, height: 36)
                            .background {
                                RoundedRectangle(cornerRadius: 11)
                                    .fill(.black)
                                    .strokeBorder(.primary.opacity(0.18), lineWidth: 0.5)
                                    .shadow(color: .black.opacity(0.22), radius: 5, y: 3)
                            }
                            .frame(width: 44, height: 44)
                    }
                    .buttonStyle(.plain)
                    .disabled(!canSend)
                    .accessibilityIdentifier("chat.composer.send")
                    .accessibilityLabel("发送")
                }
            }
            .padding(.horizontal, rowInset)
            .padding(.bottom, photoCardHeight > 0 || keyboardVisible ? 7 : 20)
            .jijmGlassGroup()

            ComposerPhotoCardView(
                height: $photoCardHeight,
                geometry: ComposerPhotoCardGeometry(bottomInset: 0),
                library: photoLibrary,
                attachedIDs: attachedPhotoIDs,
                preparingIDs: preparingPhotoIDs,
                canAddMore: canAttach,
                onTapItem: togglePhotoItem,
                onOpenAll: { showPhotoPicker = true },
                onClose: { photoLibrary.deactivate() }
            )
        }
        .padding(.top, 5)
        .animation(reduceMotion ? nil : .easeOut(duration: 0.16), value: showsSlashPalette)
        .background {
            if #available(iOS 26.0, *), sizeClass == .compact {
                EmptyView()
            } else {
                Rectangle()
                    .fill(.ultraThinMaterial)
                    .opacity(photoCardHeight > 0 ? 0 : 0.44)
                    .animation(.easeOut(duration: 0.25), value: photoCardHeight > 0)
                    .allowsHitTesting(false)
            }
        }
        .photosPicker(isPresented: $showPhotoPicker, selection: $photoPickerItems,
                      maxSelectionCount: max(1, ComposerImage.maxCount - attachmentCount), matching: .images)
        .fileImporter(
            isPresented: $showAttachmentFiles,
            allowedContentTypes: [.item],
            allowsMultipleSelection: true
        ) { result in
            guard let urls = try? result.get() else { return }
            Task { await addPickedFiles(urls) }
        }
        .alert("中断这次运行？", isPresented: $showStopConfirm) {
            Button("中断运行", role: .destructive) {
                Haptics.warning()
                Task { await model.interruptChat(chatID: chatID) }
            }
            Button("取消", role: .cancel) {}
        } message: {
            Text("host 上正在运行的这一轮会被中断。")
        }
        .alert("删除对话", isPresented: $showDeleteConfirm) {
            Button("删除", role: .destructive) { deleteChat() }
                .accessibilityIdentifier("chat.more.delete.confirm")
            Button("取消", role: .cancel) {}
        } message: {
            Text("删除后无法恢复，对话会从所有设备移除。")
        }
    }

    private var historyPrompts: [String] {
        messages.reversed().compactMap {
            if case .user(let text) = $0.kind, !text.isEmpty { return text }
            return nil
        }
    }

    private func selectHistory(_ index: Int) {
        let history = historyPrompts
        guard history.indices.contains(index) else {
            UINotificationFeedbackGenerator().notificationOccurred(.warning)
            return
        }
        if historyIndex == nil { savedDraft = draft }
        historyIndex = index
        draft = history[index]
        UISelectionFeedbackGenerator().selectionChanged()
    }

    private func restoreDraft() {
        guard historyIndex != nil else { return }
        draft = savedDraft
        savedDraft = ""
        historyIndex = nil
    }

    private func handleHistorySwipe(_ older: Bool) {
        if older {
            selectHistory((historyIndex ?? -1) + 1)
        } else if let historyIndex {
            if historyIndex == 0 { restoreDraft() } else { selectHistory(historyIndex - 1) }
        } else if draft.isEmpty {
            composerFocused = false
        }
    }

    // MARK: - Attachments

    /// Drops one ready picture; an empty strip clears its inline note.
    private func removeAttachment(_ id: String) {
        Haptics.selection()
        withAnimation(ListExitMotion.animation(reduceMotion: reduceMotion)) {
            attachments.removeAll { $0.id == id }
            if attachments.isEmpty {
                attachmentError = nil
            }
        }
    }

    // MARK: - Photo card

    private func openPhotoCard() {
        guard !dictation.isActive else { return }
        composerFocused = false
        KeyboardDismiss.resign()
        Task { await photoLibrary.activate() }
        withAnimation(.snappy(duration: 0.3)) {
            photoCardHeight = ComposerPhotoCardGeometry(bottomInset: 0).compactHeight
        }
    }

    private func closePhotoCard() {
        photoLibrary.deactivate()
        guard photoCardHeight > 0 else { return }
        withAnimation(.snappy(duration: 0.3)) {
            photoCardHeight = 0
        }
    }

    /// A tap on a recent picture attaches it — the same path as a picked or
    /// pasted image — and a tap on an attached one takes it back out.
    private func togglePhotoItem(_ item: ComposerPhotoItem) {
        if let attachment = attachments.first(where: { $0.assetID == item.id }) {
            removeAttachment(attachment.id)
            return
        }
        guard !preparingPhotoIDs.contains(item.id) else { return }
        guard canAttach, !dictation.isActive else {
            if !canAttach { attachmentError = "最多只能添加 4 张图片" }
            return
        }
        Haptics.selection()
        preparingPhotoIDs.insert(item.id)
        Task {
            defer { preparingPhotoIDs.remove(item.id) }
            guard let data = await photoLibrary.imageData(for: item.id) else {
                attachmentError = "无法读取这张照片"
                return
            }
            await addImageData(data, assetID: item.id)
        }
    }

    private func addPickedFiles(_ urls: [URL]) async {
        attachmentError = nil
        for url in urls {
            let accessible = url.startAccessingSecurityScopedResource()
            defer { if accessible { url.stopAccessingSecurityScopedResource() } }
            guard let data = try? Data(contentsOf: url), !data.isEmpty else {
                attachmentError = "无法读取所选文件"
                continue
            }
            let type = UTType(filenameExtension: url.pathExtension)
            if type?.conforms(to: .image) == true {
                await addPastedImages([data])
                continue
            }
            guard data.count <= 32 * 1024 * 1024 else {
                attachmentError = "单个文件不能超过 32 MiB"
                continue
            }
            guard fileAttachments.count < 12 else {
                attachmentError = "一次最多添加 12 个文件"
                continue
            }
            let mediaType = type?.preferredMIMEType ?? "application/octet-stream"
            let name = url.lastPathComponent.isEmpty ? "attachment" : url.lastPathComponent
            fileAttachments.append(PendingFileAttachment(
                name: name,
                mediaType: mediaType,
                data: data
            ))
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
        await addImageData(data, assetID: item.itemIdentifier)
    }

    /// Paste delivers raw bytes instead of a `PhotosPickerItem`. Each one
    /// still occupies a 44pt preparing slot, counts against the four-image
    /// and 720 KiB limits, and reports the same inline errors. Extra pictures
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
    private func addImageData(_ data: Data, assetID: String? = nil) async {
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
                attachmentError = "图片过大，无法压缩到 720 KiB 内"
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
            data: prepared.data,
            assetID: assetID
        ))
        nextAttachmentNumber += 1
    }

    private func sendDraft() {
        // With the palette open, Return commits the top command instead of
        // sending a half-typed `/` as a user message.
        if showsSlashPalette, let command = slashMatches.first {
            chooseSlashCommand(command)
            return
        }
        // A pick still being compressed must not be silently dropped from a
        // text send; keep the draft and say why.
        guard !isSending, !dictation.isActive else { return }
        guard preparingCount == 0, preparingPhotoIDs.isEmpty else {
            attachmentError = "图片还在处理中"
            return
        }
        closePhotoCard()
        let text = draft
        let images = attachments.map {
            ChatImageUpload(name: $0.name, mediaType: ComposerImage.mediaType, data: $0.data)
        }
        let files = fileAttachments
        isSending = true
        justSent = true
        Task {
            let sent = await model.send(text, chatID: chatID, images: images, files: files)
            isSending = false
            if sent {
                draft = ""
                historyIndex = nil
                savedDraft = ""
                attachments = []
                fileAttachments = []
                attachmentError = nil
                composerFocused = false
                Haptics.impact(.light, intensity: 0.6)
            } else {
                justSent = false
                Haptics.error()
            }
        }
    }

    private func chooseSlashCommand(_ command: ChatCommandPayload) {
        draft = SlashCommands.insertion(for: command)
        composerCaretRequest += 1
        composerFocused = true
        Haptics.selection()
    }

    private func resolve(_ message: ChatMessage, allow: Bool) {
        guard let permissionID = message.permissionID,
              !resolvingApprovals.contains(permissionID) else {
            return
        }
        resolvingApprovals.insert(permissionID)
        Task {
            let resolved = await model.resolveApproval(
                chatID: chatID,
                permissionID: permissionID,
                allow: allow
            )
            resolvingApprovals.remove(permissionID)
            if !resolved { Haptics.error() }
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
    var userPaused = false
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

    static func keyboardAnimation(duration: Double, curve: UInt) -> Animation {
        switch UIView.AnimationCurve(rawValue: Int(curve)) {
        case .easeIn:
            return .timingCurve(0.42, 0, 1, 1, duration: duration)
        case .easeOut:
            return .timingCurve(0, 0, 0.58, 1, duration: duration)
        case .linear:
            return .linear(duration: duration)
        default:
            return .timingCurve(0.42, 0, 0.58, 1, duration: duration)
        }
    }

    static func shouldFollow(
        distanceFromBottom: CGFloat,
        justSent: Bool,
        userPaused: Bool,
        nearBottom: CGFloat = ThreadScroll.nearBottom
    ) -> Bool {
        if justSent { return true }
        if userPaused { return false }
        return distanceFromBottom < nearBottom
    }
}

// MARK: - Thread pieces

struct PressScaleStyle: ButtonStyle {
    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .scaleEffect(configuration.isPressed ? 0.92 : 1)
            .opacity(configuration.isPressed ? 0.85 : 1)
            .animation(.easeOut(duration: 0.12), value: configuration.isPressed)
    }
}

private struct TurnProcessWindow: View {
    let steps: [ChatMessage]
    let isLive: Bool
    let expanded: Bool
    let expandedTools: Set<String>
    let onToggle: () -> Void
    let onToggleTool: (String) -> Void

    private static let maxViewportHeight: CGFloat = 220

    @State private var contentHeight: CGFloat = maxViewportHeight

    private var groupID: String { steps.first?.id ?? "" }
    private var tools: [ChatMessage] { steps.filter(\.isTool) }
    private var lastToolID: String? { tools.last?.id }
    private var failedCount: Int { tools.filter { $0.toolState == .failed }.count }
    private var failureDetail: String { ThreadRow.failureDetail(of: steps) }

    /// Only the last tool of the active turn in a running chat reads as
    /// actively running; older or historical unfinished calls stay settled.
    private var effectiveStatus: ToolGroupStatus {
        let raw = ThreadRow.status(of: steps)
        if raw == .running && !isLive {
            return .neutral
        }
        return raw
    }

    private var viewportHeight: CGFloat {
        min(max(contentHeight, 44), Self.maxViewportHeight)
    }

    var body: some View {
        VStack(spacing: 0) {
            Button(action: onToggle) {
                HStack(spacing: 6) {
                    Image(systemName: "chevron.right")
                        .font(.system(size: 11, weight: .semibold))
                        .foregroundStyle(Theme.faint)
                        .rotationEffect(.degrees(expanded ? 90 : 0))

                    statusGlyph

                    Text("执行过程 · \(tools.count) 步")
                        .font(Theme.text(12, weight: .medium))
                        .foregroundStyle(Theme.muted)
                        .lineLimit(1)

                    if failedCount > 0 {
                        Text("· \(failedCount) 项失败")
                            .font(Theme.text(12, weight: .medium))
                            .foregroundStyle(Theme.danger)
                            .lineLimit(1)
                    }

                    Spacer(minLength: 0)
                }
                .padding(.horizontal, 12)
                .frame(minHeight: 38)
                .background(failedCount > 0 ? Theme.danger.opacity(0.08) : Theme.surface)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityIdentifier("chat.turn.process.\(groupID)")
            .accessibilityLabel("执行过程，\(tools.count) 步")
            .accessibilityValue(expanded ? "已展开" : "已收起")
            .accessibilityHint(failureDetail)

            if expanded {
                Hairline()

                ScrollView(.vertical) {
                    stepsColumn
                        .onGeometryChange(for: CGFloat.self) { proxy in
                            proxy.size.height
                        } action: { measured in
                            if measured > 0 {
                                contentHeight = measured
                            }
                        }
                }
                .frame(height: viewportHeight)
                .accessibilityIdentifier("chat.turn.process.scroll.\(groupID)")
            }
        }
        .background(Theme.surface, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
        .clipShape(RoundedRectangle(cornerRadius: 10, style: .continuous))
        .overlay {
            RoundedRectangle(cornerRadius: 10, style: .continuous)
                .strokeBorder(Theme.line, lineWidth: 1)
        }
    }

    private var stepsColumn: some View {
        VStack(alignment: .leading, spacing: 6) {
            ForEach(steps) { step in
                switch step.kind {
                case .orchestrator(let text):
                    let trimmed = text.trimmingCharacters(in: .whitespacesAndNewlines)
                    if !trimmed.isEmpty {
                        Text(trimmed)
                            .font(Theme.text(12))
                            .foregroundStyle(Theme.muted)
                            .textSelection(.enabled)
                            .frame(maxWidth: .infinity, alignment: .leading)
                    }
                case .tool(let summary, let detail):
                    toolStepRow(step: step, summary: summary, detail: detail)
                default:
                    EmptyView()
                }
            }
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 8)
        .frame(maxWidth: .infinity, alignment: .leading)
    }

    private static func firstLine(of text: String) -> String {
        text.split(whereSeparator: \.isNewline)
            .map { $0.trimmingCharacters(in: .whitespacesAndNewlines) }
            .first { !$0.isEmpty } ?? ""
    }

    @ViewBuilder
    private func toolStepRow(step: ChatMessage, summary: String, detail: String) -> some View {
        let isFailed = step.toolState == .failed
        let isActivelyRunning = isLive && step.id == lastToolID && step.toolState == .running
        let isExpanded = expandedTools.contains(step.id)
        let title = {
            let s = Self.firstLine(of: summary)
            if !s.isEmpty { return s }
            let d = Self.firstLine(of: detail)
            if !d.isEmpty { return d }
            return "工具"
        }()

        VStack(alignment: .leading, spacing: 4) {
            Button(action: { onToggleTool(step.id) }) {
                HStack(spacing: 6) {
                    stepDot(isFailed: isFailed, isActivelyRunning: isActivelyRunning)

                    Text(title)
                        .font(Theme.mono(11.5))
                        .foregroundStyle(isFailed ? Theme.danger : Theme.muted)
                        .lineLimit(1)
                        .frame(maxWidth: .infinity, alignment: .leading)
                }
                .padding(.vertical, 2)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityIdentifier("chat.turn.process.tool.\(step.id)")

            if isFailed && !isExpanded && !detail.isEmpty {
                Text(detail)
                    .font(Theme.mono(11))
                    .foregroundStyle(Theme.faint)
                    .lineLimit(2)
                    .padding(.leading, 12)
            }

            if isExpanded && !detail.isEmpty {
                Text(detail)
                    .font(Theme.mono(11))
                    .foregroundStyle(Theme.muted)
                    .textSelection(.enabled)
                    .padding(.leading, 12)
                    .padding(.top, 2)
            }
        }
    }

    @ViewBuilder
    private func stepDot(isFailed: Bool, isActivelyRunning: Bool) -> some View {
        if isFailed {
            Circle()
                .fill(Theme.danger)
                .frame(width: 6, height: 6)
        } else if isActivelyRunning {
            ProgressView()
                .controlSize(.mini)
                .tint(Theme.muted)
                .frame(width: 10, height: 10)
        } else {
            Circle()
                .fill(Theme.faint)
                .frame(width: 5, height: 5)
        }
    }

    @ViewBuilder
    private var statusGlyph: some View {
        switch effectiveStatus {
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
                .fill(Theme.faint)
                .frame(width: 5, height: 5)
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
                        .font(Theme.mono(11.5, weight: .medium))
                        .foregroundStyle(Theme.text)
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
                        .textSelection(.enabled)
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
            showsCard ? Theme.surface : Color.clear,
            in: RoundedRectangle(cornerRadius: 10, style: .continuous)
        )
        .overlay {
            if showsCard {
                RoundedRectangle(cornerRadius: 10, style: .continuous)
                    .strokeBorder(Theme.line, lineWidth: 1)
            }
        }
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
        case .running: return Theme.signal
        case .awaitingApproval: return Theme.warn
        case .completed: return Theme.ok
        case .unknown: return Theme.muted
        }
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 5) {
            HStack(spacing: 7) {
                Text(run.name)
                    .font(Theme.mono(11, weight: .semibold))
                    .foregroundStyle(Theme.text)
                    .lineLimit(1)

                Spacer(minLength: 4)

                Text(run.status.label)
                    .font(Theme.text(10, weight: .semibold))
                    .foregroundStyle(statusColor)
                    .lineLimit(1)
            }

            Text(outputPreview)
                .font(Theme.mono(11))
                .lineSpacing(3.6)
                .foregroundStyle(Theme.muted)
                .frame(maxWidth: .infinity, alignment: .leading)

            HStack(spacing: 5) {
                Text(run.terminalID)
                Text("·")
                Text("查看终端")
                Spacer(minLength: 0)
                Image(systemName: "chevron.right")
                    .font(.system(size: 9, weight: .semibold))
            }
            .font(Theme.mono(10))
            .foregroundStyle(Theme.faint)
        }
        .padding(12)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(Theme.surface, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
        .overlay {
            RoundedRectangle(cornerRadius: 10, style: .continuous)
                .strokeBorder(Theme.line, lineWidth: 1)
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
            approvalHeader

            Text(command)
                .font(Theme.mono(11))
                .foregroundStyle(Theme.muted)
                .lineLimit(isLongCommand && !commandExpanded ? 5 : nil)
                .frame(maxWidth: .infinity, alignment: .leading)
                .textSelection(.enabled)
                .accessibilityIdentifier("chat.approval.command")
                .accessibilityLabel(command)

            HStack(spacing: 8) {
                if let workingDirectory, !workingDirectory.isEmpty {
                    HStack(spacing: 3) {
                        Image(systemName: "folder")
                            .font(.system(size: 9))
                        Text(workingDirectory)
                            .font(Theme.mono(10))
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
                    .foregroundStyle(Theme.muted)
                    .frame(minWidth: 44, minHeight: 32)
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
                    .foregroundStyle(copied ? Theme.ok : Theme.muted)
                    .frame(minWidth: 44, minHeight: 32)
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityIdentifier("chat.approval.copy")
                .accessibilityLabel(copied ? "已复制命令" : "复制命令")
            }

            if decision == nil, !isExpired, !hint.isEmpty {
                Text(hint)
                    .font(Theme.text(10.5))
                    .foregroundStyle(Theme.faint)
                    .accessibilityIdentifier("chat.approval.hint")
            }

            if let decision {
                HStack(spacing: 6) {
                    Image(systemName: decision == .allowed ? "checkmark.circle.fill" : "xmark.circle.fill")
                        .font(.system(size: 14))
                    Text(decision.rawValue)
                        .font(Theme.text(13, weight: .semibold))
                }
                .foregroundStyle(decision == .allowed ? Theme.ok : Theme.danger)
                .accessibilityElement(children: .combine)
                .accessibilityIdentifier("chat.approval.state")
                .accessibilityLabel(decision.rawValue)

                Text(decision == .allowed ? "已记录，命令可以继续执行。" : "已拒绝，这条命令不会执行。")
                    .font(Theme.text(11))
                    .foregroundStyle(Theme.faint)
                    .accessibilityIdentifier("chat.approval.note")
            } else if !isExpired {
                if !isConnected {
                    Text("未连接 Mac，无法审批")
                        .font(Theme.text(11))
                        .foregroundStyle(Theme.faint)
                        .accessibilityIdentifier("chat.approval.offline")
                }

                HStack(spacing: 8) {
                    Button("拒绝", action: onDeny)
                        .buttonStyle(SecondaryActionStyle())
                        .disabled(actionsDisabled)
                        .opacity(actionsDisabled ? 0.5 : 1)
                        .accessibilityIdentifier("chat.approval.deny")
                        .accessibilityLabel("拒绝")

                    Button("允许一次", action: onAllow)
                        .buttonStyle(PrimaryActionStyle())
                        .disabled(actionsDisabled)
                        .opacity(actionsDisabled ? 0.5 : 1)
                        .accessibilityIdentifier("chat.approval.allow")
                        .accessibilityLabel("允许一次")

                    if isResolving {
                        ProgressView()
                            .controlSize(.mini)
                            .tint(Theme.muted)
                    }

                    Spacer(minLength: 0)
                }
            }
        }
        .padding(12)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(Theme.surface, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
        .overlay {
            RoundedRectangle(cornerRadius: 10, style: .continuous)
                .strokeBorder(
                    decision == nil && !isExpired ? Theme.approvalBorder : Theme.line,
                    lineWidth: decision == nil && !isExpired ? 1 : 0.5
                )
        }
        .onDisappear {
            copyResetTask?.cancel()
        }
        .sensoryFeedback(.success, trigger: decision) { _, new in
            new == ApprovalDecision.allowed
        }
        .sensoryFeedback(.warning, trigger: decision) { _, new in
            new == ApprovalDecision.denied
        }
    }

    @ViewBuilder
    private var approvalHeader: some View {
        if decision == nil, !isExpired {
            Text("允许执行这条命令？")
                .font(Theme.text(13, weight: .medium))
                .foregroundStyle(Theme.text)
                .accessibilityIdentifier("chat.approval.title")
        } else {
            HStack(spacing: 6) {
                Image(systemName: headerIcon)
                    .font(.system(size: 13))
                Text(title)
                    .font(Theme.text(13, weight: .semibold))
                    .accessibilityIdentifier("chat.approval.title")
            }
            .foregroundStyle(headerColor)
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
        .background(Theme.surface, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
        .overlay {
            RoundedRectangle(cornerRadius: 10, style: .continuous)
                .strokeBorder(Theme.line, lineWidth: 1)
        }
        .accessibilityElement(children: .contain)
    }

    private var header: some View {
        HStack(spacing: 6) {
            Image(systemName: "questionmark.circle")
                .font(.system(size: 13))
                .foregroundStyle(Theme.muted)

            Text("Claude 提问")
                .font(Theme.text(13, weight: .semibold))
                .foregroundStyle(Theme.text)
                .accessibilityIdentifier("chat.question.title")

            Spacer(minLength: 0)

            if let stateText {
                Text(stateText)
                    .font(Theme.text(11))
                    .foregroundStyle(isExpired ? Theme.faint : Theme.ok)
                    .accessibilityIdentifier("chat.question.state")
            }
        }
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
                                .tint(Theme.onPrimary)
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
    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .font(Theme.text(12))
            .foregroundStyle(Theme.muted)
            .padding(.horizontal, 16)
            .frame(minHeight: 34)
            .background(Theme.field, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
            .overlay {
                RoundedRectangle(cornerRadius: 8, style: .continuous)
                    .strokeBorder(Theme.line, lineWidth: 1)
            }
            .opacity(configuration.isPressed ? 0.6 : 1)
    }
}

private struct PrimaryActionStyle: ButtonStyle {
    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .font(Theme.text(12, weight: .medium))
            .foregroundStyle(Theme.onPrimary)
            .padding(.horizontal, 16)
            .frame(minHeight: 34)
            .background(Theme.accent, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
            .opacity(configuration.isPressed ? 0.75 : 1)
    }
}

// MARK: - Chat settings sheet

private struct ChatSettingsOption: Identifiable {
    let value: String
    let name: String
    let description: String?

    var id: String { value }
}

private struct ChatSettingsSheet: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss

    let chatID: String

    @State private var pendingEngine: String?
    @State private var pendingModel: String?
    @State private var pendingEffort: String?
    @State private var pendingPermission: String?
    @State private var restarting = false
    @State private var showRestartConfirm = false

    private var settings: ChatSettingsPayload? {
        model.chatSettings[chatID]
    }

    private var isReady: Bool {
        model.connection.isReady
    }

    private var activeEngine: String {
        pendingEngine ?? settings?.engine ?? ""
    }

    private var engineOptions: [ChatSettingsOption] {
        (settings?.engines ?? []).map {
            ChatSettingsOption(
                value: $0.value,
                name: $0.name.isEmpty ? $0.value : $0.name,
                description: nil
            )
        }
    }

    private var modelOptions: [ChatSettingsOption] {
        (settings?.models ?? []).map {
            ChatSettingsOption(
                value: $0.value,
                name: $0.name.isEmpty ? ($0.value.isEmpty ? "默认" : $0.value) : $0.name,
                description: nil
            )
        }
    }

    private var effortOptions: [ChatSettingsOption] {
        (settings?.efforts ?? []).map {
            ChatSettingsOption(
                value: $0.value,
                name: $0.name.isEmpty ? ($0.value.isEmpty ? "继承" : $0.value) : $0.name,
                description: nil
            )
        }
    }

    private var permissionOptions: [ChatSettingsOption] {
        (settings?.modes ?? []).map {
            ChatSettingsOption(value: $0.value, name: $0.name, description: $0.description)
        }
    }

    private var activeModel: String {
        pendingModel ?? settings?.model ?? ""
    }

    private var activeEffort: String {
        pendingEffort ?? settings?.effort ?? ""
    }

    private var activePermission: String {
        pendingPermission ?? settings?.mode ?? ""
    }

    private var engineDisplayName: String {
        if let pendingEngine,
           let match = engineOptions.first(where: { $0.value == pendingEngine }) {
            return match.name
        }
        let name = settings?.engineName ?? ""
        return name.isEmpty ? "Claude Code" : name
    }

    private var modelDisplayName: String {
        if let pendingModel,
           let match = modelOptions.first(where: { $0.value == pendingModel }) {
            return match.name
        }
        let name = settings?.modelName ?? ""
        return name.isEmpty ? "默认" : name
    }

    private var effortDisplayName: String {
        if let pendingEffort,
           let match = effortOptions.first(where: { $0.value == pendingEffort }) {
            return match.name
        }
        let name = settings?.effortName ?? ""
        return name.isEmpty ? "继承" : name
    }

    private var modelSectionError: String? {
        let messages = [settings?.modelError, settings?.effortError]
            .compactMap { $0 }
            .filter { !$0.isEmpty }
        return messages.isEmpty ? nil : messages.joined(separator: "\n")
    }

    var body: some View {
        NavigationStack {
            Form {
                Section {
                    if !engineOptions.isEmpty {
                        LabeledContent {
                            menuControl(
                                options: engineOptions,
                                selectedValue: activeEngine,
                                displayName: engineDisplayName,
                                pending: pendingEngine != nil,
                                identifier: "chat.settings.engine",
                                onSelect: selectEngine
                            )
                        } label: {
                            Label {
                                Text("引擎")
                            } icon: {
                                ChatEngineGlyph(engine: activeEngine, name: engineDisplayName)
                                    .foregroundStyle(Theme.muted)
                                    .frame(width: 20, height: 20)
                            }
                        }
                    }

                    LabeledContent {
                        menuControl(
                            options: modelOptions,
                            selectedValue: activeModel,
                            displayName: modelDisplayName,
                            pending: pendingModel != nil || settings?.modelPending == true,
                            enabled: isReady && pendingEngine == nil,
                            identifier: "chat.settings.model",
                            onSelect: selectModel
                        )
                    } label: {
                        Label("模型", systemImage: "cube")
                    }

                    LabeledContent {
                        menuControl(
                            options: effortOptions,
                            selectedValue: activeEffort,
                            displayName: effortDisplayName,
                            pending: pendingEffort != nil || settings?.effortPending == true,
                            enabled: isReady && pendingEngine == nil,
                            identifier: "chat.settings.effort",
                            onSelect: selectEffort
                        )
                    } label: {
                        Label("推理强度", systemImage: "sparkles")
                    }
                } header: {
                    Text("模型与推理")
                } footer: {
                    VStack(alignment: .leading, spacing: 4) {
                        if let modelSectionError {
                            Text(modelSectionError)
                                .foregroundStyle(Theme.danger)
                        }
                        if !isReady {
                            Text("未连接 Mac，暂无法修改配置。")
                        }
                    }
                }

                Section {
                    if permissionOptions.isEmpty {
                        Text("暂无可用权限模式")
                            .foregroundStyle(.secondary)
                    } else {
                        ForEach(permissionOptions) { option in
                            let isSelected = option.value == activePermission
                            let isSwitchingHere = pendingPermission == option.value
                                || (isSelected && settings?.modePending == true)

                            Button {
                                selectPermission(option.value)
                            } label: {
                                HStack(spacing: 12) {
                                    VStack(alignment: .leading, spacing: 2) {
                                        Text(option.name)
                                            .foregroundStyle(.primary)

                                        if let description = option.description, !description.isEmpty {
                                            Text(description)
                                                .font(.footnote)
                                                .foregroundStyle(.secondary)
                                                .fixedSize(horizontal: false, vertical: true)
                                        }
                                    }

                                    Spacer(minLength: 8)

                                    if isSwitchingHere {
                                        ProgressView()
                                            .controlSize(.small)
                                    } else if isSelected {
                                        Image(systemName: "checkmark")
                                            .font(.body.weight(.semibold))
                                            .foregroundStyle(Theme.accent)
                                    }
                                }
                                .contentShape(Rectangle())
                            }
                            .tint(.primary)
                            .disabled(!isReady)
                            .accessibilityIdentifier("chat.settings.permission.\(option.value)")
                            .accessibilityLabel(option.name)
                            .accessibilityAddTraits(isSelected ? .isSelected : [])
                        }
                    }
                } header: {
                    HStack(spacing: 6) {
                        Text("权限模式")
                        if settings?.modePending == true && pendingPermission == nil {
                            ProgressView()
                                .controlSize(.mini)
                        }
                    }
                } footer: {
                    if let error = settings?.modeError, !error.isEmpty {
                        Text(error)
                            .foregroundStyle(Theme.danger)
                    }
                }

                if model.chatRestartSupported(chatID: chatID) {
                    Section {
                        Button {
                            showRestartConfirm = true
                        } label: {
                            HStack(spacing: 12) {
                                Label("重启会话", systemImage: "arrow.clockwise")
                                    .foregroundStyle(.primary)

                                Spacer(minLength: 8)

                                if restarting {
                                    ProgressView()
                                        .controlSize(.small)
                                }
                            }
                            .contentShape(Rectangle())
                        }
                        .tint(.primary)
                        .disabled(!isReady || restarting)
                        .accessibilityIdentifier("chat.settings.restart")
                        .accessibilityLabel("重启会话")
                    } header: {
                        Text("会话")
                    } footer: {
                        Text("结束当前引擎进程并重新启动，聊天记录保留。运行中的回答会被中断。")
                    }
                }
            }
            .navigationTitle("对话配置")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .topBarTrailing) {
                    Button("完成", systemImage: "checkmark") {
                        Haptics.selection()
                        dismiss()
                    }
                    .tint(.primary)
                    .accessibilityIdentifier("chat.settings.done")
                }
            }
        }
        .tint(Theme.accent)
        .alert("重启会话？", isPresented: $showRestartConfirm) {
            Button("重启", role: .destructive) {
                Haptics.warning()
                Task {
                    restarting = true
                    await model.restartChat(chatID: chatID)
                    restarting = false
                }
            }
            Button("取消", role: .cancel) {}
        } message: {
            Text("将重新启动引擎会话，聊天记录保留。运行中的回答会被中断。")
        }
        .presentationDetents([.fraction(0.76), .large])
        .presentationDragIndicator(.visible)
        .accessibilityIdentifier("chat.settings.sheet")
    }

    @ViewBuilder
    private func menuControl(
        options: [ChatSettingsOption],
        selectedValue: String,
        displayName: String,
        pending: Bool,
        enabled: Bool = true,
        identifier: String,
        onSelect: @escaping (String) -> Void
    ) -> some View {
        let interactive = isReady && enabled
        if options.isEmpty {
            HStack(spacing: 6) {
                if pending {
                    ProgressView()
                        .controlSize(.mini)
                }
                Text(displayName)
                    .foregroundStyle(.secondary)
            }
            .accessibilityIdentifier(identifier)
        } else {
            Menu {
                ForEach(options) { option in
                    Button {
                        onSelect(option.value)
                    } label: {
                        if option.value == selectedValue {
                            Label(option.name, systemImage: "checkmark")
                        } else {
                            Text(option.name)
                        }
                    }
                    .accessibilityIdentifier("\(identifier).\(option.value)")
                }
            } label: {
                HStack(spacing: 6) {
                    if pending {
                        ProgressView()
                            .controlSize(.mini)
                    }
                    Text(displayName)
                        .lineLimit(1)
                    Image(systemName: "chevron.up.chevron.down")
                        .font(.caption2.weight(.semibold))
                }
                .foregroundStyle(interactive ? .secondary : .tertiary)
            }
            .disabled(!interactive)
            .accessibilityIdentifier(identifier)
            .accessibilityValue(displayName)
        }
    }

    private func selectEngine(_ value: String) {
        guard isReady, value != activeEngine else { return }
        Haptics.selection()
        pendingEngine = value
        Task {
            await model.setChatEngine(chatID: chatID, value: value)
            pendingEngine = nil
        }
    }

    private func selectModel(_ value: String) {
        guard isReady, value != activeModel else { return }
        Haptics.selection()
        pendingModel = value
        Task {
            await model.setChatModel(chatID: chatID, value: value)
            pendingModel = nil
        }
    }

    private func selectEffort(_ value: String) {
        guard isReady, value != activeEffort else { return }
        Haptics.selection()
        pendingEffort = value
        Task {
            await model.setChatEffort(chatID: chatID, value: value)
            pendingEffort = nil
        }
    }

    private func selectPermission(_ value: String) {
        guard isReady, value != activePermission else { return }
        Haptics.selection()
        pendingPermission = value
        Task {
            await model.setChatPermission(chatID: chatID, value: value)
            pendingPermission = nil
        }
    }
}

private struct ChatBtwSheet: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss

    let chatID: String
    var reference: String? = nil

    @State private var followUp = ""
    @State private var isSending = false

    private var btw: ChatBtwStatePayload? {
        model.chatBtw(for: chatID)
    }

    private var canSend: Bool {
        !isSending && !followUp.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
    }

    var body: some View {
        NavigationStack {
            VStack(spacing: 0) {
                ScrollView {
                    LazyVStack(alignment: .leading, spacing: 14) {
                        if let btw {
                            if let err = btw.error, !err.isEmpty {
                                Text(err)
                                    .font(Theme.text(12))
                                    .foregroundStyle(Theme.danger)
                                    .padding(10)
                                    .frame(maxWidth: .infinity, alignment: .leading)
                                    .background(Theme.surface, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
                            }
                            ForEach(btw.turns) { turn in
                                turnView(turn)
                            }
                        } else {
                            Text("临时旁白已关闭")
                                .font(Theme.text(13))
                                .foregroundStyle(Theme.muted)
                                .padding(.top, 24)
                        }
                    }
                    .padding(16)
                }

                Hairline()

                if let reference {
                    Label(reference, systemImage: "quote.opening")
                        .font(.footnote)
                        .lineLimit(2)
                        .foregroundStyle(Theme.muted)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .padding(.horizontal, 14)
                        .padding(.top, 8)
                }

                HStack(alignment: .bottom, spacing: 8) {
                    TextField("继续追问 /btw…", text: $followUp, axis: .vertical)
                        .font(Theme.text(14))
                        .lineLimit(1...4)
                        .padding(.horizontal, 12)
                        .padding(.vertical, 8)
                        .background(Theme.field, in: RoundedRectangle(cornerRadius: 12, style: .continuous))
                        .overlay {
                            RoundedRectangle(cornerRadius: 12, style: .continuous)
                                .strokeBorder(Theme.line, lineWidth: 1)
                        }

                    if btw?.working == true {
                        Button {
                            Task { await model.interruptChatBtw(chatID: chatID) }
                        } label: {
                            Image(systemName: "stop.fill")
                                .font(.system(size: 12, weight: .semibold))
                                .foregroundStyle(Theme.danger)
                                .frame(width: 36, height: 36)
                                .background(Theme.raise, in: Circle())
                        }
                        .buttonStyle(.plain)
                        .accessibilityIdentifier("chat.btw.sheet.stop")
                        .accessibilityLabel("中断 /btw")
                    }

                    Button {
                        sendFollowUp()
                    } label: {
                        Image(systemName: "arrow.up")
                            .font(.system(size: 14, weight: .semibold))
                            .foregroundStyle(canSend ? .white : Theme.faint)
                            .frame(width: 36, height: 36)
                            .background(canSend ? Theme.accent : Theme.raise, in: Circle())
                    }
                    .buttonStyle(.plain)
                    .disabled(!canSend)
                    .accessibilityIdentifier("chat.btw.sheet.send")
                    .accessibilityLabel("发送 /btw")
                }
                .padding(.horizontal, 16)
                .padding(.vertical, 10)
                .background(Theme.background)
            }
            .background(Theme.background.ignoresSafeArea())
            .navigationTitle("/btw 旁白")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .topBarLeading) {
                    Button("关闭会话") {
                        Task {
                            await model.closeChatBtw(chatID: chatID)
                            dismiss()
                        }
                    }
                    .foregroundStyle(Theme.danger)
                    .accessibilityIdentifier("chat.btw.sheet.closeSession")
                }
                ToolbarItem(placement: .topBarTrailing) {
                    Button("收起") {
                        dismiss()
                    }
                    .accessibilityIdentifier("chat.btw.sheet.dismiss")
                }
            }
        }
    }

    private func turnView(_ turn: ChatBtwTurnPayload) -> some View {
        VStack(alignment: .leading, spacing: 8) {
            Text(turn.question)
                .font(Theme.text(14, weight: .medium))
                .foregroundStyle(Theme.text)
                .padding(.horizontal, 12)
                .padding(.vertical, 8)
                .frame(maxWidth: .infinity, alignment: .leading)
                .background(Theme.accentSoft, in: RoundedRectangle(cornerRadius: 10, style: .continuous))

            if let tools = turn.tools, !tools.isEmpty {
                Text(tools.joined(separator: " · "))
                    .font(Theme.mono(11))
                    .foregroundStyle(Theme.muted)
                    .lineLimit(2)
            }

            if let answer = turn.answer, !answer.isEmpty {
                Text(answer)
                    .font(Theme.text(14))
                    .foregroundStyle(Theme.text)
                    .textSelection(.enabled)
                    .frame(maxWidth: .infinity, alignment: .leading)
            } else if turn.working {
                HStack(spacing: 6) {
                    ProgressView()
                        .controlSize(.small)
                    Text("思考中…")
                        .font(Theme.text(12))
                        .foregroundStyle(Theme.muted)
                }
            }

            if let err = turn.error, !err.isEmpty {
                Text(err)
                    .font(Theme.text(12))
                    .foregroundStyle(Theme.danger)
            }
        }
        .padding(12)
        .background(Theme.surface, in: RoundedRectangle(cornerRadius: 12, style: .continuous))
        .overlay {
            RoundedRectangle(cornerRadius: 12, style: .continuous)
                .strokeBorder(Theme.line, lineWidth: 1)
        }
    }

    private func sendFollowUp() {
        let text = followUp
        guard !isSending, !text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty else {
            return
        }
        isSending = true
        Task {
            let question = reference.map { "针对下列回复：\n\($0)\n\n问题：\(text)" } ?? text
            let sent = await model.sendChatBtw(chatID: chatID, text: question)
            isSending = false
            if sent {
                followUp = ""
            }
        }
    }
}

// MARK: - Chat Activities (loops / plan / running work)

/// The collapsed line: what is running, what is scheduled, how far the plan
/// got, and one preview. Every kind shares this shape.
struct ChatAgentStatusPill: View {
    let status: ChatAgentStatusPayload
    let onTap: () -> Void

    private var activities: [ChatActivityPayload] { status.activeActivities() }
    private var running: [ChatActivityPayload] { status.runningTasks() }
    private var loops: [ChatActivityPayload] { status.loops() }
    private var todos: [ChatActivityPayload] { status.todos() }
    private var todosDone: Int { todos.filter(\.isDone).count }

    private var leadingDotColor: Color {
        if activities.contains(where: \.isFailed) { return Theme.danger }
        if !running.isEmpty { return Theme.warn }
        if !loops.isEmpty { return Theme.ok }
        return Theme.unread
    }

    var body: some View {
        Button(action: onTap) {
            HStack(spacing: 7) {
                Circle()
                    .fill(leadingDotColor)
                    .frame(width: 6, height: 6)

                if !running.isEmpty {
                    pillTag("运行 \(running.count)", fg: Theme.warn, bg: Theme.warnSoft)
                }
                if !loops.isEmpty {
                    pillTag("循环 \(loops.count)", fg: Theme.ok, bg: Theme.okSoft)
                }
                if !todos.isEmpty {
                    pillTag("Todo \(todosDone)/\(todos.count)", fg: Theme.unread, bg: Theme.unread.opacity(0.14))
                }
                if let preview, !preview.isEmpty {
                    Text(preview)
                        .font(.footnote.weight(.medium))
                        .foregroundStyle(Theme.text)
                        .lineLimit(1)
                }

                Image(systemName: "chevron.right")
                    .font(.system(size: 11, weight: .semibold))
                    .foregroundStyle(Theme.faint)
            }
            .padding(.horizontal, 12)
            .frame(minHeight: 40)
            .jijmFloatingSurface(in: Capsule(), interactive: true)
            .contentShape(Capsule())
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier("chat.agentStatus.pill")
        .accessibilityLabel(accessibilitySummary)
    }

    /// Running work first, then the next scheduled thing, then the plan's
    /// current step — the same order the list uses.
    private var preview: String? {
        if let task = running.first { return task.title }
        if let loop = loops.first {
            let when = loop.schedule ?? ""
            return when.isEmpty ? loop.title : "\(when) · \(loop.title)"
        }
        for todo in todos where !todo.isDone {
            if let detail = todo.detail, !detail.isEmpty { return detail }
            return todo.title
        }
        return nil
    }

    private func pillTag(_ text: String, fg: Color, bg: Color) -> some View {
        Text(text)
            .font(Theme.mono(11, weight: .semibold))
            .foregroundStyle(fg)
            .padding(.horizontal, 7)
            .padding(.vertical, 2)
            .background(bg, in: Capsule())
            .fixedSize(horizontal: true, vertical: false)
    }

    private var accessibilitySummary: String {
        var parts: [String] = []
        if !running.isEmpty { parts.append("\(running.count) 个在运行") }
        if !loops.isEmpty { parts.append("\(loops.count) 个循环任务") }
        if !todos.isEmpty { parts.append("待办 \(todosDone) / \(todos.count)") }
        return "查看 Agent 活动：" + parts.joined(separator: "，")
    }
}

private struct ChatAgentStatusSheet: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss

    let chatID: String
    @State private var sendingCommand = false

    private var status: ChatAgentStatusPayload? {
        model.chatAgentStatus(for: chatID)
    }

    private var activities: [ChatActivityPayload] {
        status?.activeActivities() ?? []
    }

    private var isChatBusy: Bool {
        sendingCommand || model.loadedChatTurnRunning(chatID)
    }

    private var engineLabel: String {
        let name = model.chatSettings[chatID]?.engineName ?? ""
        return name.isEmpty ? "当前引擎" : name
    }

    var body: some View {
        NavigationStack {
            ScrollView {
                VStack(alignment: .leading, spacing: 10) {
                    Text("由 \(engineLabel) 的原生工具和这台机器上的 hc worker 上报，jijm 只做状态投影，有活运行时保持会话不休眠。")
                        .font(Theme.text(12))
                        .foregroundStyle(Theme.muted)
                        .frame(maxWidth: .infinity, alignment: .leading)

                    if activities.isEmpty {
                        Text("当前没有正在跑或待办的事")
                            .font(Theme.text(14))
                            .foregroundStyle(Theme.muted)
                            .frame(maxWidth: .infinity, alignment: .center)
                            .padding(.vertical, 28)
                    } else {
                        ForEach(activities) { activity in
                            activityRow(activity)
                        }
                    }
                }
                .padding(.horizontal, 16)
                .padding(.bottom, 20)
            }
            .padding(.top, 8)
            .background(Theme.background.ignoresSafeArea())
            .navigationTitle("Agent 活动")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .topBarTrailing) {
                    Button("完成") { dismiss() }
                        .accessibilityIdentifier("chat.agentStatus.sheet.dismiss")
                }
            }
        }
        .presentationDetents([.medium, .large])
        .presentationDragIndicator(.visible)
    }

    @ViewBuilder
    private func activityRow(_ activity: ChatActivityPayload) -> some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack(spacing: 6) {
                statusBadge(statusLabel(activity.status), fg: statusColor(activity.status), bg: statusBackground(activity.status))
                statusBadge(kindLabel(activity), fg: Theme.muted, bg: Theme.raise)
                if activity.recurring == true {
                    statusBadge("循环", fg: Theme.ok, bg: Theme.okSoft)
                }
                if activity.isFromHost {
                    statusBadge("hc", fg: Theme.muted, bg: Theme.raise)
                }
                Spacer(minLength: 4)
                Text(activity.id)
                    .font(Theme.mono(11))
                    .foregroundStyle(Theme.faint)
                    .lineLimit(1)
            }

            Text(activity.title.isEmpty ? "（未提供内容）" : activity.title)
                .font(Theme.text(14))
                .foregroundStyle(Theme.text)
                .textSelection(.enabled)
                .frame(maxWidth: .infinity, alignment: .leading)

            if let detail = activity.detail, !detail.isEmpty, detail != activity.title {
                Text(detail)
                    .font(Theme.text(12))
                    .foregroundStyle(Theme.muted)
                    .frame(maxWidth: .infinity, alignment: .leading)
            }

            HStack(spacing: 12) {
                if let schedule = activity.schedule, !schedule.isEmpty { Text(schedule) }
                if let createdAtMs = activity.createdAtMs, createdAtMs > 0 {
                    Text("创建于 \(formatClock(createdAtMs))")
                }
                if let expiresAtMs = activity.expiresAtMs, expiresAtMs > 0 {
                    Text("到期 \(formatClock(expiresAtMs))")
                }
            }
            .font(Theme.text(12))
            .foregroundStyle(Theme.muted)

            if activity.isStoppable {
                Divider().overlay(Theme.line)
                HStack {
                    if isChatBusy {
                        Text("当前回复运行中，完成后可停止")
                            .font(Theme.text(11))
                            .foregroundStyle(Theme.faint)
                    } else if activity.isFromHost {
                        Text("在桌面或这台机器上停止 worker")
                            .font(Theme.text(11))
                            .foregroundStyle(Theme.faint)
                    }
                    Spacer()
                    if !activity.isFromHost {
                        Button {
                            sendEngineInstruction(stopInstruction(activity))
                        } label: {
                            Text("停止")
                                .font(Theme.text(12, weight: .semibold))
                                .foregroundStyle(isChatBusy ? Theme.faint : Theme.danger)
                                .padding(.horizontal, 12)
                                .padding(.vertical, 6)
                                .background(isChatBusy ? Theme.raise : Theme.dangerSoft, in: Capsule())
                        }
                        .buttonStyle(.plain)
                        .disabled(isChatBusy)
                        .accessibilityIdentifier("chat.agentStatus.stop.\(activity.id)")
                    }
                }
            }
        }
        .padding(12)
        .background(Theme.surface, in: RoundedRectangle(cornerRadius: 14, style: .continuous))
        .overlay {
            RoundedRectangle(cornerRadius: 14, style: .continuous)
                .strokeBorder(Theme.line, lineWidth: 1)
        }
    }

    private func statusLabel(_ status: String) -> String {
        switch status {
        case ChatActivityPayload.statusRunning: return "运行中"
        case ChatActivityPayload.statusDone: return "已完成"
        case ChatActivityPayload.statusFailed: return "失败"
        case ChatActivityPayload.statusCancelled: return "已取消"
        default: return "等待"
        }
    }

    private func statusColor(_ status: String) -> Color {
        switch status {
        case ChatActivityPayload.statusRunning: return Theme.warn
        case ChatActivityPayload.statusDone: return Theme.ok
        case ChatActivityPayload.statusFailed: return Theme.danger
        default: return Theme.muted
        }
    }

    private func statusBackground(_ status: String) -> Color {
        switch status {
        case ChatActivityPayload.statusRunning: return Theme.warnSoft
        case ChatActivityPayload.statusDone: return Theme.okSoft
        case ChatActivityPayload.statusFailed: return Theme.dangerSoft
        default: return Theme.raise
        }
    }

    private func kindLabel(_ activity: ChatActivityPayload) -> String {
        if activity.isLoop { return activity.recurring == true ? "定时" : "单次" }
        if activity.isTodo { return "计划" }
        if activity.tool.isEmpty { return "后台" }
        return activity.tool
    }

    private func stopInstruction(_ activity: ChatActivityPayload) -> String {
        guard let stop = activity.stop else { return "" }
        switch stop.tool {
        case "TaskStop":
            return "请调用 TaskStop 停止后台任务 \(stop.id)（\(activity.title)）。"
        case "CronDelete":
            return "请调用 CronDelete 取消定时循环 \(stop.id)。"
        case "ScheduleWakeup":
            return "请调用 ScheduleWakeup 并传入 stop: true 停止当前定时循环。"
        case "manage_task":
            return "请调用 manage_task 取消任务 \(stop.id)。"
        case "manage_subagents":
            return "请调用 manage_subagents 停止子代理 \(stop.id)。"
        case "swarm":
            return "请用 swarm 的 kill 停掉 \(stop.id)。"
        default:
            return "请用 \(stop.tool) 停掉 \(stop.id)。"
        }
    }

    private func statusBadge(_ text: String, fg: Color, bg: Color, mono: Bool = false) -> some View {
        Text(text)
            .font(mono ? Theme.mono(11, weight: .semibold) : Theme.text(11, weight: .semibold))
            .foregroundStyle(fg)
            .padding(.horizontal, 8)
            .padding(.vertical, 2)
            .background(bg, in: Capsule())
    }

    private func formatClock(_ ms: Int64) -> String {
        let date = Date(timeIntervalSince1970: TimeInterval(ms) / 1000)
        return date.formatted(date: .omitted, time: .shortened)
    }

    private func sendEngineInstruction(_ instruction: String) {
        guard !isChatBusy, !instruction.isEmpty else { return }
        sendingCommand = true
        Task {
            let sent = await model.send(instruction, chatID: chatID)
            sendingCommand = false
            if sent {
                dismiss()
            }
        }
    }
}


/// Composer chips for original files awaiting upload.
private struct ComposerFileAttachmentStrip: View {
    let files: [PendingFileAttachment]
    let onRemove: (Int) -> Void

    var body: some View {
        ScrollView(.horizontal, showsIndicators: false) {
            HStack(spacing: 8) {
                ForEach(Array(files.enumerated()), id: \.offset) { index, file in
                    HStack(spacing: 6) {
                        Image(systemName: file.mediaType.hasPrefix("video/") ? "play.rectangle" : "doc")
                            .font(.system(size: 13))
                            .foregroundStyle(Theme.muted)
                        VStack(alignment: .leading, spacing: 1) {
                            Text(file.name)
                                .font(Theme.text(12, weight: .medium))
                                .foregroundStyle(Theme.text)
                                .lineLimit(1)
                            Text(ByteCountFormatter.string(fromByteCount: Int64(file.data.count), countStyle: .file))
                                .font(Theme.text(10))
                                .foregroundStyle(Theme.muted)
                        }
                        Button {
                            onRemove(index)
                        } label: {
                            Image(systemName: "xmark.circle.fill")
                                .font(.system(size: 15))
                                .foregroundStyle(Theme.muted)
                        }
                        .buttonStyle(.plain)
                        .accessibilityLabel("移除 \(file.name)")
                    }
                    .padding(.horizontal, 8)
                    .padding(.vertical, 5)
                    .background(Theme.field, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
                    .frame(maxWidth: 220)
                }
            }
        }
        .accessibilityIdentifier("chat.composer.files")
    }
}

/// Sent file cards. Tap downloads the original blob and opens Quick Look.
struct ChatFileAttachmentStrip: View {
    @Environment(AppModel.self) private var model
    let chatID: String
    let attachments: [ChatAttachmentRefPayload]
    @State private var previewFile: PreviewAttachmentFile?
    @State private var failedName: String?

    var body: some View {
        ScrollView(.horizontal, showsIndicators: false) {
            HStack(spacing: 6) {
                ForEach(Array(attachments.enumerated()), id: \.offset) { _, attachment in
                    Button {
                        Task { await open(attachment) }
                    } label: {
                        HStack(spacing: 6) {
                            Image(systemName: (attachment.mediaType ?? "").hasPrefix("video/") ? "play.rectangle" : "doc")
                                .font(.system(size: 15))
                                .foregroundStyle(Theme.muted)
                            VStack(alignment: .leading, spacing: 1) {
                                Text(attachment.name.isEmpty ? "附件" : attachment.name)
                                    .font(Theme.text(12, weight: .medium))
                                    .foregroundStyle(Theme.text)
                                    .lineLimit(1)
                                Text(sizeLabel(attachment.size))
                                    .font(Theme.text(10))
                                    .foregroundStyle(Theme.muted)
                            }
                            Image(systemName: "arrow.down.circle")
                                .font(.system(size: 12))
                                .foregroundStyle(Theme.muted)
                        }
                        .padding(.horizontal, 8)
                        .padding(.vertical, 6)
                        .background(Theme.field, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
                        .frame(maxWidth: 230)
                    }
                    .buttonStyle(.plain)
                    .accessibilityLabel("文件 \(attachment.name)")
                    .accessibilityHint("点击打开附件")
                }
            }
        }
        .sheet(item: $previewFile) { item in
            QuickLookAttachmentPreview(url: item.url)
                .ignoresSafeArea()
        }
        .alert("无法打开附件", isPresented: Binding(
            get: { failedName != nil },
            set: { if !$0 { failedName = nil } }
        )) {
            Button("好", role: .cancel) {}
        } message: {
            Text(failedName ?? "")
        }
    }

    private func sizeLabel(_ size: Int64?) -> String {
        guard let size, size > 0 else { return "文件" }
        return ByteCountFormatter.string(fromByteCount: size, countStyle: .file)
    }

    private func open(_ attachment: ChatAttachmentRefPayload) async {
        guard let data = await model.attachmentBytes(blobID: attachment.blobID, chatID: chatID) else {
            failedName = attachment.name
            return
        }
        let safeName = attachment.name.isEmpty ? "attachment" : attachment.name
        let dir = FileManager.default.temporaryDirectory.appendingPathComponent("jijm-attachments", isDirectory: true)
        try? FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        let url = dir.appendingPathComponent(String(attachment.blobID.prefix(12)) + "-" + safeName)
        do {
            try data.write(to: url, options: .atomic)
            previewFile = PreviewAttachmentFile(url: url)
        } catch {
            failedName = error.localizedDescription
        }
    }
}


private struct PreviewAttachmentFile: Identifiable {
    let id = UUID()
    let url: URL
}

private struct QuickLookAttachmentPreview: UIViewControllerRepresentable {
    let url: URL

    func makeCoordinator() -> Coordinator { Coordinator(url: url) }

    func makeUIViewController(context: Context) -> QLPreviewController {
        let controller = QLPreviewController()
        controller.dataSource = context.coordinator
        return controller
    }

    func updateUIViewController(_ controller: QLPreviewController, context: Context) {
        controller.reloadData()
    }

    final class Coordinator: NSObject, QLPreviewControllerDataSource {
        let url: URL

        init(url: URL) { self.url = url }

        func numberOfPreviewItems(in controller: QLPreviewController) -> Int { 1 }

        func previewController(
            _ controller: QLPreviewController,
            previewItemAt index: Int
        ) -> QLPreviewItem {
            url as NSURL
        }
    }
}
