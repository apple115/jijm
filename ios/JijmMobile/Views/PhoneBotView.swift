import PhotosUI
import SwiftUI
import Textual

/// The phone's Bot page: one project's bot conversation, Telegram shaped. It
/// is pushed from the BOT section of the list. The board, goals and memory
/// stay one tap away in a menu of sheets. `BotView` stays the iPad rail's
/// board-first surface.
struct PhoneBotView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    let projectID: String?
    let onBack: () -> Void
    let onOpenChat: (String) -> Void

    @State private var showBoard = false
    @State private var showGoals = false
    @State private var showMemory = false
    @State private var showBotActions = false
    @Namespace private var botSheetNamespace
    /// A board row tapped inside the sheet: the push waits for the dismiss.
    @State private var boardChatID: String?
    @State private var draft = ""
    @State private var recentlyEditedDraft = false
    @State private var dictation = ComposerDictation()
    @State private var attachments: [ComposerImage.Attachment] = []
    @State private var preparingCount = 0
    @State private var attachmentError: String?
    @State private var nextAttachmentNumber = 1
    @State private var photoPickerItems: [PhotosPickerItem] = []
    @State private var isSending = false
    @State private var showStopConfirm = false
    @State private var viewerImage: ChatImageSelection?
    @State private var linkImageTarget: ChatImageLinkTarget?
    @State private var enlargedMermaid: MermaidDiagramBlock?
    @State private var linkFileTarget: ChatFileLinkTarget?
    @FocusState private var composerFocused: Bool
    /// Rows older than the first page the person asked to see. Reset when the
    /// selected bot changes, so every entry starts at the newest page.
    @State private var earlierCount = 0
    /// The row that was on top when older rows were revealed; it stays on top.
    @State private var earlierAnchor: String?

    private static let headerOverlap: CGFloat = 74
    private static let composerOverlap: CGFloat = 36

    private static let bottomID = "bot.thread.bottom"

    private var projects: [BotProject] { model.botProjects }

    private var selected: BotProject? {
        if let projectID, let match = projects.first(where: { $0.id == projectID }) {
            return match
        }
        return projects.first
    }

    private var botChatID: String? { selected?.botChatID }

    /// The bounded conversation slice the thread renders. The model keeps every
    /// row in a memoized projection; the window keeps the entry cost
    /// independent of the thread's length.
    private var window: BotThreadWindow {
        guard let botChatID else { return BotThreadWindow(rows: []) }
        guard BotEntryTrace.enabled else {
            return BotThreadWindow(
                rows: model.botThreadRows(for: botChatID),
                earlierCount: earlierCount
            )
        }
        // Trace-only branch: the same memoized read, with its cost recorded so
        // the entry trace still shows each body pass's projection.
        let start = BotEntryTrace.now()
        let rows = model.botThreadRows(for: botChatID)
        let window = BotThreadWindow(rows: rows, earlierCount: earlierCount)
        BotEntryTrace.event("rows.pass", [
            "chat": botChatID,
            "rows": "\(rows.count)",
            "visible": "\(window.visibleCount)",
            "hidden": "\(window.hiddenCount)",
            "ms": BotEntryTrace.millis(BotEntryTrace.now() - start),
        ])
        return window
    }

    private var isPrewarming: Bool {
        guard let botChatID else { return false }
        return model.isThreadPrewarming(botChatID)
    }

    private var trimmedDraft: String {
        draft.trimmingCharacters(in: .whitespacesAndNewlines)
    }

    private var canSend: Bool {
        guard let botChatID, !isSending, !dictation.isActive else { return false }
        return model.canSend(
            chatID: botChatID,
            hasText: !trimmedDraft.isEmpty,
            hasImages: !attachments.isEmpty
        )
    }

    /// Slots taken by ready pictures plus picks still being compressed.
    private var attachmentCount: Int {
        attachments.count + preparingCount
    }

    private var canAttach: Bool {
        attachmentCount < ComposerImage.maxCount
    }

    var body: some View {
        VStack(spacing: 0) {
            header.zIndex(2)
            conversation
            if selected != nil {
                composer.zIndex(1)
            }
        }
        .background(Theme.background)
        .accessibilityHidden(showBotActions)
        .overlay {
            PhoneActionsMenu(title: "Bot 功能", isPresented: showBotActions, onDismiss: { setBotActions(false) }) {
                PhoneMenuAction(title: "看板", icon: "rectangle.grid.2x2") {
                    setBotActions(false)
                    showBoard = true
                }
                .accessibilityIdentifier("bot.board.open")
                Divider()
                PhoneMenuAction(title: "目标", icon: "target") {
                    setBotActions(false)
                    showGoals = true
                }
                .accessibilityIdentifier("bot.goals")
                Divider()
                PhoneMenuAction(title: "记忆", icon: "books.vertical") {
                    setBotActions(false)
                    showMemory = true
                }
                .accessibilityIdentifier("bot.memory")
            }
        }
        .task(id: draft) {
            recentlyEditedDraft = !draft.isEmpty
            guard recentlyEditedDraft else { return }
            do {
                try await Task.sleep(for: .seconds(4))
                recentlyEditedDraft = false
            } catch is CancellationError {
                // The next edit owns the typing timeout.
            } catch {
                recentlyEditedDraft = false
            }
        }
        .jijmInteractiveBack(isEnabled: viewerImage == nil)
        .toolbar(.hidden, for: .navigationBar)
        .chatLinks(
            chatID: botChatID ?? "",
            projectID: selected?.id ?? projectID,
            client: { selected.flatMap { model.botClient($0) } },
            onOpenFile: { linkFileTarget = $0 },
            onOpenImage: { linkImageTarget = $0 }
        )
        .sheet(item: $linkFileTarget) { target in
            ChatFileSheet(link: target)
                .jijmNoticeBanner()
                .presentationDetents([.large])
                .presentationDragIndicator(.visible)
        }
        .fullScreenCover(item: $linkImageTarget) { target in
            ChatImageLinkViewer(target: target) {
                linkImageTarget = nil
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
        .fullScreenCover(item: $enlargedMermaid) { diagram in
            MermaidDiagramFullScreenView(diagram: diagram) {
                enlargedMermaid = nil
            }
        }
        .onAppear {
            if BotEntryTrace.enabled {
                BotEntryTrace.event("phoneBot.onAppear", [
                    "chat": selected?.botChatID ?? "none",
                    "ms_since_tab_tap": BotEntryTrace.msSinceTabEntry ?? "none",
                ])
            }
            openSelectedChat()
        }
        // Fallback for a bot chat the launch prewarm did not know about yet;
        // the model claims the chat, so this cannot start a second load.
        .task(id: botChatID) {
            guard let botChatID else { return }
            model.prewarmThread(botChatID)
        }
        .onChange(of: showBoard || showGoals || showMemory) { _, shown in
            if shown { dictation.cancel() }
        }
        .onChange(of: botChatID) { _, _ in
            dictation.cancel()
            earlierCount = 0
            earlierAnchor = nil
            openSelectedChat()
        }
        .onChange(of: showBoard) { _, shown in
            guard !shown, let boardChatID else { return }
            self.boardChatID = nil
            onOpenChat(boardChatID)
        }
        .sheet(isPresented: $showBoard) {
            if let selected {
                BotBoardSheet(project: selected, idPrefix: "bot") { chatID in
                    boardChatID = chatID
                    showBoard = false
                }
                .navigationTransition(.zoom(sourceID: "bot.tools.source", in: botSheetNamespace))
            }
        }
        .sheet(isPresented: $showGoals) {
            if let selected {
                BotGoalsSheet(project: selected, idPrefix: "bot")
                    .navigationTransition(.zoom(sourceID: "bot.tools.source", in: botSheetNamespace))
            }
        }
        .sheet(isPresented: $showMemory) {
            if let selected {
                BotMemorySheet(project: selected, idPrefix: "bot")
                    .navigationTransition(.zoom(sourceID: "bot.tools.source", in: botSheetNamespace))
            }
        }
        .onChange(of: photoPickerItems) { _, items in
            guard !items.isEmpty else { return }
            let picked = items
            photoPickerItems = []
            Task { await addPickedPhotos(picked) }
        }
    }

    private func setBotActions(_ shown: Bool) {
        withAnimation(PhoneActionsMenuMotion.animation(reduceMotion: reduceMotion)) {
            showBotActions = shown
        }
    }

    private func openSelectedChat() {
        guard let botChatID else { return }
        Task { await model.openChat(botChatID) }
    }

    // MARK: - Header

    private var header: some View {
        HStack(alignment: .top, spacing: 8) {
            Button(action: onBack) {
                Image(systemName: "chevron.left")
                    .font(.system(size: 17, weight: .medium))
                    .foregroundStyle(Theme.muted)
                    .frame(width: 44, height: 44)
                    .jijmThreadChromeSurface(in: Circle(), fillOpacity: 0.44, shadowOpacity: 0.075, interactive: true)
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityIdentifier("bot.back")
            .accessibilityLabel("返回")

            VStack(spacing: 5) {
                PhoneBotAvatar(variant: botChatID.map(BotAvatarVariant.matching) ?? .square,
                               phase: avatarPhase, greetsOnAppear: true)
                HStack(spacing: 5) {
                    Text(botTitle)
                        .font(.footnote.weight(.semibold))
                        .foregroundStyle(Theme.text)
                        .lineLimit(1)
                        .accessibilityIdentifier("bot.title")
                    if let project = selected?.projectName, !project.isEmpty {
                        Text(project)
                            .font(.caption)
                            .foregroundStyle(Theme.muted)
                            .lineLimit(1)
                            .accessibilityIdentifier("bot.project")
                    }
                    Circle().fill(avatarPhase.tint).frame(width: 5, height: 5)
                        .accessibilityHidden(true)
                    Text(avatarPhase.label)
                        .font(.caption)
                        .foregroundStyle(Theme.muted)
                        .fixedSize()
                        .accessibilityIdentifier("bot.status")
                }
                .padding(.horizontal, 10)
                .padding(.vertical, 5)
                .jijmThreadChromeSurface(in: Capsule(), fillOpacity: 1, shadowOpacity: 0.075)
            }
            .frame(maxWidth: .infinity)

            Button {
                KeyboardDismiss.resign()
                setBotActions(true)
            } label: {
                Image(systemName: "ellipsis")
                    .font(.system(size: 16, weight: .medium))
                    .foregroundStyle(Theme.muted)
                    .frame(width: 44, height: 44)
                    .jijmThreadChromeSurface(in: Circle(), fillOpacity: 0.44, shadowOpacity: 0.075, interactive: true)
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .matchedTransitionSource(id: "bot.tools.source", in: botSheetNamespace) { config in
                config
                    .background(Theme.surface)
                    .clipShape(RoundedRectangle(cornerRadius: 22, style: .continuous))
            }
            .accessibilityIdentifier("bot.menu")
            .accessibilityLabel("看板、目标与记忆")
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 6)
        .jijmGlassGroup()
        .background {
            if #unavailable(iOS 26.0) {
                Rectangle().fill(.ultraThinMaterial)
                    .opacity(0.28)
                    .mask {
                        LinearGradient(stops: [
                            .init(color: .black.opacity(0.70), location: 0),
                            .init(color: .black, location: 0.38),
                            .init(color: .clear, location: 1)
                        ], startPoint: .top, endPoint: .bottom)
                    }
                    .allowsHitTesting(false)
            }
        }
    }

    private var botTitle: String {
        guard let botChatID else { return "Bot" }
        let title = model.chat(id: botChatID)?.title ?? ""
        return title.isEmpty ? "Bot" : title
    }

    private var avatarPhase: PhoneBotPhase {
        guard let selected, let botChatID else { return .offline }
        return .resolved(online: model.botHostOnline(selected), chat: model.chat(id: botChatID),
                         running: model.loadedChatTurnRunning(botChatID), typing: dictation.isActive || recentlyEditedDraft)
    }

    // MARK: - Conversation

    @ViewBuilder
    private var conversation: some View {
        if projects.isEmpty {
            ScrollView {
                BotStateView(
                    kind: model.connection.isReady
                        ? .empty(
                            title: "还没有项目 bot",
                            detail: "桌面端为项目创建 bot 后，这里会显示对话和看板。"
                        )
                        : .offline,
                    idPrefix: "bot"
                )
                .jijmDismissKeyboardOnTap()
            }
            .scrollDismissesKeyboard(.interactively)
        } else if let selected {
            // One projection read per body pass: the window carries the rows.
            let window = self.window
            if !model.botHostOnline(selected) && window.rows.isEmpty {
                ScrollView {
                    BotStateView(kind: .offline, idPrefix: "bot")
                        .jijmDismissKeyboardOnTap()
                }
                .scrollDismissesKeyboard(.interactively)
            } else if window.rows.isEmpty && isPrewarming {
                // The document is on its way off the main actor; a spinner is
                // honest, the start-a-conversation copy would not be.
                ScrollView {
                    BotStateView(kind: .loading, idPrefix: "bot")
                        .jijmDismissKeyboardOnTap()
                }
                .scrollDismissesKeyboard(.interactively)
            } else if window.rows.isEmpty {
                ScrollView {
                    BotStateView(
                        kind: .empty(
                            title: "和 Bot 开始对话",
                            detail: "发出的消息会出现在这里；工具活动留在「对话」里的完整会话。"
                        ),
                        idPrefix: "bot"
                    )
                    .jijmDismissKeyboardOnTap()
                }
                .scrollDismissesKeyboard(.interactively)
            } else {
                thread(window)
                    .id(botChatID)
            }
        }
    }

    /// The newest page of the conversation plus whatever older pages were
    /// revealed. Only these rows are ever built, so a long thread costs the
    /// same as a short one.
    private func thread(_ window: BotThreadWindow) -> some View {
        ScrollViewReader { proxy in
            ScrollView {
                LazyVStack(alignment: .leading, spacing: 8) {
                    Color.clear
                        .frame(height: 1)
                        .id(Self.bottomID)

                    // Place the newest row at the scroll view's origin so the
                    // lazy stack can lay it out before measuring older rows.
                    ForEach(window.visible.reversed()) { row in
                        bubbleView(row.bubble)
                            .scaleEffect(x: 1, y: -1)
                    }
                    if window.canShowEarlier {
                        earlierButton(window)
                            .scaleEffect(x: 1, y: -1)
                    }
                }
                .padding(.horizontal, 16)
                .padding(.vertical, 12)
            }
            .defaultScrollAnchor(.bottom, for: .alignment)
            .jijmThreadScrollEdges(top: Self.composerOverlap, bottom: Self.headerOverlap)
            .scaleEffect(x: 1, y: -1)
            .scrollDismissesKeyboard(.interactively)
            // A tap anywhere in the history (bubble or gap) means the person
            // wants to read, so the keyboard leaves; the tap still reaches
            // links and buttons inside a bubble.
            .jijmDismissKeyboardOnTap()
            .onChange(of: window.rows.last?.id) { _, _ in
                scrollForNewRows(proxy, count: window.rows.count)
            }
            .onChange(of: earlierCount) { _, _ in
                keepReadingPosition(proxy)
            }
        }
        .padding(.top, -Self.headerOverlap)
        .padding(.bottom, -Self.composerOverlap)
    }

    /// Follow the newest row after the thread has mounted.
    private func scrollForNewRows(_ proxy: ScrollViewProxy, count: Int) {
        let span = BotEntryTrace.begin(.scrollChange)
        let start = BotEntryTrace.enabled ? BotEntryTrace.now() : 0
        withAnimation(.easeOut(duration: 0.18)) {
            proxy.scrollTo(Self.bottomID, anchor: .top)
        }
        BotEntryTrace.end(.scrollChange, span, event: "scroll.onChange", [
            "ms": BotEntryTrace.millis(BotEntryTrace.now() - start),
            "count": "\(count)",
        ])
    }

    /// Revealing older rows grows the thread above the reading position: the
    /// row that was on top stays on top instead of snapping to the newest one.
    private func keepReadingPosition(_ proxy: ScrollViewProxy) {
        guard let anchor = earlierAnchor else { return }
        earlierAnchor = nil
        proxy.scrollTo(anchor, anchor: .bottom)
    }

    /// One quiet row above the first visible bubble, in the same muted voice
    /// the system rows use. It is the only way older history is rendered.
    private func earlierButton(_ window: BotThreadWindow) -> some View {
        Button {
            earlierAnchor = window.visible.first?.id
            earlierCount += BotThreadWindow.pageSize
        } label: {
            Text("显示更早的消息 · \(window.hiddenCount)")
                .font(Theme.text(11.5))
                .foregroundStyle(Theme.faint)
                .frame(maxWidth: .infinity, alignment: .center)
                .padding(.vertical, 4)
                .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier("bot.thread.earlier")
        .accessibilityLabel("显示更早的消息，还有 \(window.hiddenCount) 条")
    }

    // MARK: - Bubbles

    @ViewBuilder
    private func bubbleView(_ bubble: BotBubble) -> some View {
        // Trace-only: how many row views this entry actually materializes.
        let _ = BotEntryTrace.noteRowBuilt(bubble.id)
        switch bubble {
        case .user(let message):
            userBubble(message)
        case .bot(let message):
            botBubble(message)
        case .system(let id, let text):
            Text(text)
                .font(Theme.text(11.5))
                .foregroundStyle(Theme.faint)
                .multilineTextAlignment(.center)
                .textSelection(.enabled)
                .frame(maxWidth: .infinity, alignment: .center)
                .padding(.vertical, 2)
                .accessibilityIdentifier("bot.system.\(id)")
        }
    }

    /// The text of a bubble source message. Both spoken kinds carry text; the
    /// other kinds never reach this view.
    private func text(of message: ChatMessage) -> String {
        switch message.kind {
        case .user(let text), .orchestrator(let text):
            return text
        default:
            return ""
        }
    }

    // MARK: - User bubble

    private func userBubble(_ message: ChatMessage) -> some View {
        let text = text(of: message)
        let hasImages = !message.images.isEmpty
        let waiting = message.itemStatus?.isWaitingForModel == true
        return HStack(alignment: .top, spacing: 8) {
            Spacer(minLength: 40)

            VStack(alignment: .trailing, spacing: 3) {
                VStack(alignment: .trailing, spacing: hasImages && !text.isEmpty ? 2 : 0) {
                    // The same strip the full chat draws, in the bot thread's
                    // own accessibility namespace.
                    if hasImages {
                        // The chat this bubble belongs to is the one whose
                        // projection produced it, so `botChatID` is set.
                        ChatImageStrip(
                            chatID: botChatID ?? "",
                            itemID: message.id,
                            images: message.images,
                            idPrefix: "bot.message.image.",
                            cornerRadius: 10,
                            tailCorner: text.isEmpty ? .bottomTrailing : nil,
                            onOpen: { image, source in
                                openViewer(
                                    itemID: message.id,
                                    image: image,
                                    count: message.images.count,
                                    source: source,
                                    cornerRadius: 10
                                )
                            }
                        )
                        .opacity(waiting ? 0.65 : 1)
                        .accessibilityHint(waiting ? "等待模型读取" : "")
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
                            // With pictures the bubble's own inset supplies most
                            // of the gap; text-only bubbles keep the original
                            // padding.
                            .padding(.horizontal, hasImages ? 7 : 13)
                            .padding(.vertical, hasImages ? 4 : 10)
                            .accessibilityIdentifier("bot.message.\(message.id)")
                            .accessibilityLabel(text)
                            .accessibilityHint(waiting ? "等待模型读取" : "")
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
                .messageCopyAction(text: text)

                if let status = message.itemStatus, status != .done {
                    Text(status.label)
                        .font(Theme.text(11))
                        .foregroundStyle(Theme.faint)
                }
            }

        }
        .frame(maxWidth: .infinity, alignment: .trailing)
    }

    // MARK: - Bot bubble

    private func botBubble(_ message: ChatMessage) -> some View {
        let text = text(of: message)
        return HStack(alignment: .top, spacing: 8) {

            VStack(alignment: .leading, spacing: 6) {
                if !text.isEmpty {
                    MermaidMarkdownText(
                        markdown: text,
                        accessibilityIdentifier: "bot.message.\(message.id)",
                        bodyFont: .body,
                        onOpenDiagram: { enlargedMermaid = $0 }
                    )
                }

                if !message.images.isEmpty {
                    ChatImageStrip(
                        chatID: botChatID ?? "",
                        itemID: message.id,
                        images: message.images,
                        idPrefix: "bot.message.image.",
                        cornerRadius: 3,
                        tailCorner: text.isEmpty ? .bottomLeading : nil,
                        onOpen: { image, source in
                            openViewer(
                                itemID: message.id,
                                image: image,
                                count: message.images.count,
                                source: source,
                                cornerRadius: 3
                            )
                        }
                    )
                }
            }
            .padding(.horizontal, 13)
            .padding(.vertical, 10)
            .background(
                Theme.field,
                in: UnevenRoundedRectangle(
                    topLeadingRadius: 16,
                    bottomLeadingRadius: 6,
                    bottomTrailingRadius: 16,
                    topTrailingRadius: 16,
                    style: .continuous
                )
            )
            .overlay {
                UnevenRoundedRectangle(
                    topLeadingRadius: 16,
                    bottomLeadingRadius: 6,
                    bottomTrailingRadius: 16,
                    topTrailingRadius: 16,
                    style: .continuous
                )
                .strokeBorder(Theme.line, lineWidth: 0.5)
            }
            .messageCopyAction(text: text)

            Spacer(minLength: 28)
        }
        .frame(maxWidth: .infinity, alignment: .leading)
    }

    // MARK: - Avatars

    private func openViewer(
        itemID: String,
        image: ChatImageRefPayload,
        count: Int,
        source: ImageZoomSource,
        cornerRadius: CGFloat
    ) {
        guard let chatID = botChatID, !chatID.isEmpty else { return }
        let key = AppModel.chatImageKey(chatID: chatID, itemID: itemID, index: image.index)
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
            chatID: botChatID ?? "",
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
        VStack(spacing: 0) {
            if !attachments.isEmpty || preparingCount > 0 || attachmentError != nil {
                ComposerAttachmentStrip(
                    attachments: attachments,
                    preparingCount: preparingCount,
                    error: attachmentError,
                    idPrefix: "bot.composer.attachment",
                    onRemove: removeAttachment,
                    onOpen: { attachment, source in
                        openComposerViewer(attachment, source: source)
                    }
                )
                .padding(.horizontal, 14)
                .padding(.top, 7)
            }

            ComposerDictationStatus(dictation: dictation, idPrefix: "bot.composer")
                .padding(.horizontal, 14)

            if let botChatID, model.loadedChatTurnRunning(botChatID) {
                ComposerStopPill(id: "bot.composer.stop", title: "Bot 运行中") {
                    showStopConfirm = true
                } onHold: {
                    Task { await model.interruptChat(chatID: botChatID) }
                }
            }

            HStack(alignment: .center, spacing: 7) {
                ComposerAttachButton(
                    selection: $photoPickerItems,
                    maxSelectionCount: ComposerImage.maxCount - attachmentCount,
                    isEnabled: canAttach && !dictation.isActive,
                    identifier: "bot.composer.attach"
                )

                HStack(alignment: .center, spacing: 0) {
                    ComposerTextView(
                        text: $draft,
                        placeholder: composerPlaceholder,
                        isFocused: $composerFocused,
                        onPasteImages: { sources in
                            Task { await addPastedImages(sources) }
                        },
                        onSend: send,
                        identifier: "bot.composer",
                        accessibilityLabel: "给 Bot 发消息",
                        isEditable: !dictation.isActive
                    )
                    ComposerDictationButton(
                        draft: $draft,
                        dictation: dictation,
                        idPrefix: "bot.composer",
                        isEnabled: !isSending
                    )
                }
                .jijmThreadChromeSurface(in: ComposerFieldShape(), fillOpacity: 0.76, shadowOpacity: 0.095)
                .accessibilityAction(named: Text("发送")) {
                    if canSend { send() }
                }

            }
            .padding(.horizontal, 14)
            .padding(.top, 4)
            .padding(.bottom, 2)
            .jijmGlassGroup()
        }
        .background {
            if #unavailable(iOS 26.0) {
                Rectangle().fill(.ultraThinMaterial)
                    .opacity(0.28)
                    .mask {
                        LinearGradient(colors: [.clear, .black], startPoint: .top, endPoint: .bottom)
                    }
                    .allowsHitTesting(false)
            }
        }
        .alert("中断这次运行？", isPresented: $showStopConfirm) {
            Button("中断运行", role: .destructive) {
                Haptics.warning()
                if let botChatID {
                    Task { await model.interruptChat(chatID: botChatID) }
                }
            }
            Button("取消", role: .cancel) {}
        } message: {
            Text("host 上正在运行的这一轮会被中断。")
        }
    }

    private var composerPlaceholder: String {
        guard let botChatID else { return "没有项目 bot" }
        if model.canSend(chatID: botChatID, hasText: true, hasImages: false) {
            return "给 Bot 发消息…"
        }
        return model.composerPlaceholder(chatID: botChatID)
    }

    /// Sends the draft and any ready pictures through the same chat channel
    /// the full chat uses. A pick still being compressed keeps the draft and
    /// says why instead of silently dropping the picture.
    private func send() {
        guard let botChatID, !isSending else { return }
        guard preparingCount == 0 else {
            attachmentError = "图片还在处理中"
            return
        }
        guard canSend else { return }
        let text = draft
        let images = attachments.map {
            ChatImageUpload(
                name: $0.name,
                mediaType: ComposerImage.mediaType,
                data: $0.data
            )
        }
        draft = ""
        isSending = true
        Task {
            // Sending from another surface (or after a pushed chat closed the
            // subscription) must not leave the reply without a listener.
            await model.openChat(botChatID)
            let sent = await model.send(text, chatID: botChatID, images: images)
            if sent {
                attachments = []
                attachmentError = nil
                Haptics.impact(.light, intensity: 0.6)
            } else {
                if draft.isEmpty {
                    // A refused send hands the words back; the pictures stay too.
                    draft = text
                }
                Haptics.error()
            }
            isSending = false
        }
    }

    // MARK: - Attachments

    private func removeAttachment(_ id: String) {
        Haptics.selection()
        withAnimation(ListExitMotion.animation(reduceMotion: reduceMotion)) {
            attachments.removeAll { $0.id == id }
            if attachments.isEmpty {
                attachmentError = nil
            }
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
    /// still occupies a preparing slot, counts against the four-image and
    /// 600 KiB limits, and reports the same inline errors.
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

    // MARK: - Board sheet
}

/// The bot 24 pt mark at the start of a run of its messages.
private struct BotAvatar: View {
    var body: some View {
        Image(systemName: "sparkles")
            .font(.system(size: 11, weight: .medium))
            .foregroundStyle(Theme.accent)
            .frame(width: 24, height: 24)
            .background(Theme.accentSoft, in: Circle())
            .overlay {
                Circle().strokeBorder(Theme.line, lineWidth: 0.5)
            }
            .accessibilityLabel("Bot")
            .accessibilityIdentifier("bot.avatar.bot")
    }
}

/// The person avatar, matching the desktop: a 24 pt circle with the short
/// account mark, and the full name for VoiceOver.
private struct UserAvatar: View {
    var body: some View {
        Text("a115")
            .font(Theme.mono(9, weight: .medium))
            .foregroundStyle(Theme.muted)
            .lineLimit(1)
            .minimumScaleFactor(0.7)
            .frame(width: 24, height: 24)
            .background(Theme.raise, in: Circle())
            .overlay {
                Circle().strokeBorder(Theme.line, lineWidth: 0.5)
            }
            .accessibilityLabel("apple115")
            .accessibilityIdentifier("bot.avatar.user")
    }
}

/// The board sheet keeps the board identifiers the phone page always had:
/// `bot.board`, the four `bot.group.*` headings and each `bot.row.*`. A row
/// reports the chat it wants and lets the presenting page push it after the
/// sheet is gone.
struct BotBoardSheet: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss

    let project: BotProject
    let idPrefix: String
    var onOpen: (String) -> Void

    private var state: BotBoardState { model.botBoardState(project) }

    var body: some View {
        NavigationStack {
            ScrollView {
                content
                    .padding(.top, 4)
                    .padding(.bottom, 24)
            }
            .background(Theme.background)
            .navigationTitle("看板")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .topBarTrailing) {
                    Button {
                        dismiss()
                    } label: {
                        Image(systemName: "xmark")
                            .font(.system(size: 13, weight: .semibold))
                            .foregroundStyle(Theme.muted)
                            .frame(width: 44, height: 44)
                            .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                    .accessibilityIdentifier("\(idPrefix).board.close")
                    .accessibilityLabel("关闭")
                }
            }
            .refreshable { await model.refreshBotBoard(project) }
            .task { await model.refreshBotBoard(project) }
        }
        .tint(Theme.accent)
    }

    @ViewBuilder
    private var content: some View {
        VStack(alignment: .leading, spacing: 0) {
            if !model.botHostOnline(project) && state.board == nil {
                BotStateView(kind: .offline, idPrefix: idPrefix)
            } else if let error = state.error, !state.loaded {
                BotStateView(kind: .error(error), idPrefix: idPrefix) {
                    Task { await model.refreshBotBoard(project) }
                }
            } else if !state.loaded {
                BotStateView(kind: .loading, idPrefix: idPrefix)
            } else if let board = state.board {
                if board.rowCount == 0 {
                    BotStateView(
                        kind: .empty(
                            title: "看板还是空的",
                            detail: "bot 派活后，进行中、等你、完成和异常都会出现在这里。"
                        ),
                        idPrefix: idPrefix
                    )
                } else {
                    if !model.botHostOnline(project) {
                        BotStateView(kind: .offline, idPrefix: idPrefix)
                    }

                    BotBoardSections(board: board, idPrefix: idPrefix, now: Date()) { chatID in
                        onOpen(chatID)
                    }
                }
            }
        }
    }
}
