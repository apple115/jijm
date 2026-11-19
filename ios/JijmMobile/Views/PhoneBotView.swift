import PhotosUI
import SwiftUI
import Textual

/// The phone's Bot tab: the selected project's bot conversation, Telegram
/// shaped. The board, goals and memory stay one tap away in sheets, and the
/// full chat (with tool rows and approvals) can be pushed from a notification.
/// The ordinary 对话 list leaves this conversation out. `BotView` stays the
/// iPad rail's board-first surface.
struct PhoneBotView: View {
    @Environment(AppModel.self) private var model
    /// A notification asked for a specific bot chat; the root clears it once
    /// the push has been made.
    @Binding var openChatID: String?

    @State private var selectedID: String?
    @State private var path: [BotChatRoute] = []
    /// A requested chat whose project is not in `botProjects` yet. The first
    /// projects event resolves it, so the picker and the pushed chat agree.
    @State private var pendingChatID: String?
    @State private var showBoard = false
    @State private var showGoals = false
    @State private var showMemory = false
    /// A board row tapped inside the sheet: the push waits for the dismiss.
    @State private var boardChatID: String?
    @State private var draft = ""
    @State private var attachments: [ComposerImage.Attachment] = []
    @State private var preparingCount = 0
    @State private var attachmentError: String?
    @State private var nextAttachmentNumber = 1
    @State private var photoPickerItems: [PhotosPickerItem] = []
    @State private var isSending = false
    @FocusState private var composerFocused: Bool
    /// Rows older than the first page the person asked to see. Reset when the
    /// selected bot changes, so every entry starts at the newest page.
    @State private var earlierCount = 0
    /// Whether this appearance's landing scroll has run. The first content
    /// population is placed by it, so it is not animated.
    @State private var didLand = false
    /// The row that was on top when older rows were revealed; it stays on top.
    @State private var earlierAnchor: String?

    private static let bottomID = "bot.thread.bottom"

    private var projects: [BotProject] { model.botProjects }

    private var selected: BotProject? {
        if let selectedID, let match = projects.first(where: { $0.id == selectedID }) {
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
        guard let botChatID, !isSending else { return false }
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
        NavigationStack(path: $path) {
            VStack(spacing: 0) {
                header
                Hairline()
                conversation
                if selected != nil {
                    composer
                }
            }
            .background(Theme.background)
            .navigationBarHidden(true)
            .navigationDestination(for: BotChatRoute.self) { route in
                ChatView(chatID: route.chatID)
                    .toolbar(.visible, for: .navigationBar)
            }
        }
        .tint(Theme.accent)
        .onAppear {
            if BotEntryTrace.enabled {
                BotEntryTrace.event("phoneBot.onAppear", [
                    "chat": selected?.botChatID ?? "none",
                    "ms_since_tab_tap": BotEntryTrace.msSinceTabEntry ?? "none",
                ])
            }
            openSelectedChat()
            openRequestedChat()
        }
        // Fallback for a bot chat the launch prewarm did not know about yet;
        // the model claims the chat, so this cannot start a second load.
        .task(id: botChatID) {
            guard let botChatID else { return }
            model.prewarmThread(botChatID)
        }
        .onChange(of: openChatID) { _, _ in openRequestedChat() }
        // The bot list can arrive after the notification (cold start), so a
        // requested chat waits for its project before selecting the picker.
        .onChange(of: projects.map(\.botChatID)) { _, _ in resolvePendingChat() }
        .onChange(of: selected?.botChatID) { _, _ in
            // A different bot starts at its newest page. `didLand` stays set:
            // a thread already on screen lands through the bottom scroll that
            // follows the row change, not through a fresh appearance.
            earlierCount = 0
            earlierAnchor = nil
            openSelectedChat()
        }
        // A pushed chat takes the host subscription; popping back has to
        // reopen the bot chat or the conversation would stop receiving rows.
        .onChange(of: path.isEmpty) { _, empty in
            if empty { openSelectedChat() }
        }
        .onChange(of: showBoard) { _, shown in
            guard !shown, let boardChatID else { return }
            self.boardChatID = nil
            path.append(BotChatRoute(chatID: boardChatID))
        }
        .sheet(isPresented: $showBoard) {
            if let selected {
                BotBoardSheet(project: selected, idPrefix: "bot") { chatID in
                    boardChatID = chatID
                    showBoard = false
                }
            }
        }
        .sheet(isPresented: $showGoals) {
            if let selected {
                BotGoalsSheet(project: selected, idPrefix: "bot")
            }
        }
        .sheet(isPresented: $showMemory) {
            if let selected {
                BotMemorySheet(project: selected, idPrefix: "bot")
            }
        }
        .onChange(of: photoPickerItems) { _, items in
            guard !items.isEmpty else { return }
            let picked = items
            photoPickerItems = []
            Task { await addPickedPhotos(picked) }
        }
    }

    private func openSelectedChat() {
        guard let botChatID else { return }
        Task { await model.openChat(botChatID) }
    }

    /// A notification named this bot conversation. Select its project when
    /// the list already has it, then push the full chat so approval and tool
    /// rows are readable.
    private func openRequestedChat() {
        guard let chatID = openChatID else { return }
        openChatID = nil
        pendingChatID = chatID
        resolvePendingChat()
        path = [BotChatRoute(chatID: chatID)]
    }

    private func resolvePendingChat() {
        guard let pendingChatID,
              let project = projects.first(where: { $0.botChatID == pendingChatID })
        else { return }
        selectedID = project.id
        self.pendingChatID = nil
    }

    // MARK: - Header

    private var header: some View {
        VStack(spacing: 4) {
            HStack(spacing: 10) {
                Image(systemName: "sparkles")
                    .font(.system(size: 16, weight: .medium))
                    .foregroundStyle(Theme.accent)
                    .frame(width: 22, height: 22)

                VStack(alignment: .leading, spacing: 2) {
                    Text(botTitle)
                        .font(Theme.text(16, weight: .semibold))
                        .foregroundStyle(Theme.text)
                        .lineLimit(1)
                        .accessibilityIdentifier("bot.title")

                    HStack(spacing: 5) {
                        Text(selected?.projectName ?? "")
                            .font(Theme.text(12))
                            .foregroundStyle(Theme.muted)
                            .lineLimit(1)
                            .accessibilityIdentifier("bot.project")

                        Text("·")
                            .font(Theme.text(12))
                            .foregroundStyle(Theme.faint)

                        Text(botStatus)
                            .font(Theme.text(12))
                            .foregroundStyle(botStatus == "进行中" ? Theme.accent : Theme.muted)
                            .lineLimit(1)
                            .accessibilityIdentifier("bot.status")
                    }
                }
                .frame(maxWidth: .infinity, alignment: .leading)

                HStack(spacing: 6) {
                    BotActionPill(
                        icon: "rectangle.grid.2x2",
                        title: "看板",
                        identifier: "bot.board.open",
                        label: "打开看板",
                        hint: "查看进行中、等你、完成和异常的对话"
                    ) { showBoard = true }
                    BotActionPill(
                        icon: "target",
                        title: "目标",
                        identifier: "bot.goals",
                        label: "查看目标",
                        hint: "只读查看项目目标、计划和进度"
                    ) { showGoals = true }
                    BotActionPill(
                        icon: "books.vertical",
                        title: "记忆",
                        identifier: "bot.memory",
                        label: "查看记忆",
                        hint: "只读查看项目记忆、待确认和已删除"
                    ) { showMemory = true }
                }
                .fixedSize()
            }
            .padding(.horizontal, 16)
            .padding(.top, 8)

            if projects.count > 1 {
                BotProjectPicker(
                    projects: projects,
                    selectedID: selected?.id,
                    showsHost: model.botShowsHostLabel,
                    idPrefix: "bot"
                ) { project in
                    selectedID = project.id
                }
                .padding(.bottom, 2)
            }
        }
        .padding(.bottom, 8)
    }

    private var botTitle: String {
        guard let botChatID else { return "Bot" }
        let title = model.chat(id: botChatID)?.title ?? ""
        return title.isEmpty ? "Bot" : title
    }

    private var botStatus: String {
        guard let selected, model.botHostOnline(selected), let botChatID else { return "离线" }
        guard let chat = model.chat(id: botChatID) else { return "空闲" }
        return BotPresentation.chatStatus(chat.status)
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
                    if window.canShowEarlier {
                        earlierButton(window)
                    }
                    ForEach(window.visible) { row in
                        bubbleView(row.bubble, avatar: row.avatar)
                    }

                    Color.clear
                        .frame(height: 1)
                        .id(Self.bottomID)
                }
                .padding(.horizontal, 16)
                .padding(.vertical, 12)
            }
            .scrollDismissesKeyboard(.interactively)
            // A tap anywhere in the history (bubble or gap) means the person
            // wants to read, so the keyboard leaves; the tap still reaches
            // links and buttons inside a bubble.
            .jijmDismissKeyboardOnTap()
            .onAppear {
                land(proxy, rows: window.rows.count)
            }
            .onChange(of: window.rows.count) { _, count in
                scrollForNewRows(proxy, count: count)
            }
            .onChange(of: earlierCount) { _, _ in
                keepReadingPosition(proxy)
            }
        }
    }

    /// The one landing scroll of an entry: the newest row is what the person
    /// came for, so it runs once per appearance and without animation.
    private func land(_ proxy: ScrollViewProxy, rows: Int) {
        let span = BotEntryTrace.begin(.scrollAppear)
        let start = BotEntryTrace.enabled ? BotEntryTrace.now() : 0
        proxy.scrollTo(Self.bottomID, anchor: .bottom)
        didLand = true
        BotEntryTrace.end(.scrollAppear, span, event: "scroll.onAppear", [
            "ms": BotEntryTrace.millis(BotEntryTrace.now() - start),
            "ms_since_tab_tap": BotEntryTrace.msSinceTabEntry ?? "none",
            "rows": "\(rows)",
        ])
    }

    /// A new message follows the bottom. The first content population is
    /// already placed by the landing scroll, so it is not animated.
    private func scrollForNewRows(_ proxy: ScrollViewProxy, count: Int) {
        guard didLand else { return }
        let span = BotEntryTrace.begin(.scrollChange)
        let start = BotEntryTrace.enabled ? BotEntryTrace.now() : 0
        withAnimation(.easeOut(duration: 0.18)) {
            proxy.scrollTo(Self.bottomID, anchor: .bottom)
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
        proxy.scrollTo(anchor, anchor: .top)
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
    private func bubbleView(_ bubble: BotBubble, avatar: BotAvatarSlot) -> some View {
        // Trace-only: how many row views this entry actually materializes.
        let _ = BotEntryTrace.noteRowBuilt(bubble.id)
        switch bubble {
        case .user(let message):
            userBubble(message, avatar: avatar)
        case .bot(let message):
            botBubble(message, avatar: avatar)
        case .system(let id, let text):
            Text(text)
                .font(Theme.text(11.5))
                .foregroundStyle(Theme.faint)
                .multilineTextAlignment(.center)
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

    private func userBubble(_ message: ChatMessage, avatar: BotAvatarSlot) -> some View {
        let text = text(of: message)
        let hasImages = !message.images.isEmpty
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
                            idPrefix: "bot.message.image."
                        )
                    }

                    if !text.isEmpty {
                        InlineText(markdown: text)
                            .textual.inlineStyle(MarkdownStyle.inline)
                            .font(Theme.text(15))
                            .lineSpacing(4)
                            .foregroundStyle(Theme.text)
                            .fixedSize(horizontal: false, vertical: true)
                            // With pictures the bubble's own inset supplies most
                            // of the gap; text-only bubbles keep the original
                            // padding.
                            .padding(.horizontal, hasImages ? 7 : 13)
                            .padding(.vertical, hasImages ? 4 : 10)
                            .accessibilityIdentifier("bot.message.\(message.id)")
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
                .messageCopyMenu(text: text)

                if let status = message.itemStatus, status != .done {
                    Text(status.label)
                        .font(Theme.text(11))
                        .foregroundStyle(Theme.faint)
                }
            }

            userAvatarSlot(avatar)
        }
        .frame(maxWidth: .infinity, alignment: .trailing)
    }

    // MARK: - Bot bubble

    private func botBubble(_ message: ChatMessage, avatar: BotAvatarSlot) -> some View {
        let text = text(of: message)
        return HStack(alignment: .top, spacing: 8) {
            botAvatarSlot(avatar)

            VStack(alignment: .leading, spacing: 4) {
                if !text.isEmpty {
                    MermaidMarkdownText(
                        markdown: text,
                        accessibilityIdentifier: "bot.message.\(message.id)"
                    )
                }

                if !message.images.isEmpty {
                    Text("\(message.images.count) 张图片")
                        .font(Theme.text(11))
                        .foregroundStyle(Theme.faint)
                }
            }
            .padding(.horizontal, 13)
            .padding(.vertical, 10)
            .background(
                Theme.surface,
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
            .messageCopyMenu(text: text)

            Spacer(minLength: 56)
        }
        .frame(maxWidth: .infinity, alignment: .leading)
    }

    // MARK: - Avatars

    @ViewBuilder
    private func userAvatarSlot(_ slot: BotAvatarSlot) -> some View {
        if slot == .user {
            UserAvatar()
        } else {
            Color.clear
                .frame(width: 24, height: 24)
        }
    }

    @ViewBuilder
    private func botAvatarSlot(_ slot: BotAvatarSlot) -> some View {
        if slot == .bot {
            BotAvatar()
        } else {
            Color.clear
                .frame(width: 24, height: 24)
        }
    }

    // MARK: - Composer

    private var composer: some View {
        VStack(spacing: 0) {
            Hairline()

            if !attachments.isEmpty || preparingCount > 0 || attachmentError != nil {
                ComposerAttachmentStrip(
                    attachments: attachments,
                    preparingCount: preparingCount,
                    error: attachmentError,
                    idPrefix: "bot.composer.attachment",
                    onRemove: removeAttachment
                )
                .padding(.horizontal, 14)
                .padding(.top, 7)
            }

            HStack(alignment: .bottom, spacing: 8) {
                ComposerAttachButton(
                    selection: $photoPickerItems,
                    maxSelectionCount: ComposerImage.maxCount - attachmentCount,
                    isEnabled: canAttach,
                    identifier: "bot.composer.attach"
                )
                .padding(.bottom, 6)

                ComposerTextView(
                    text: $draft,
                    placeholder: composerPlaceholder,
                    isFocused: $composerFocused,
                    onPasteImages: { sources in
                        Task { await addPastedImages(sources) }
                    },
                    onSend: send,
                    identifier: "bot.composer",
                    accessibilityLabel: "给 Bot 发消息"
                )
                .frame(minHeight: 42)
                .background(
                    Theme.surface,
                    in: RoundedRectangle(cornerRadius: 18, style: .continuous)
                )
                .overlay {
                    RoundedRectangle(cornerRadius: 18, style: .continuous)
                        .strokeBorder(Theme.line, lineWidth: 0.5)
                }

                Button(action: send) {
                    Image(systemName: "arrow.up")
                        .font(.system(size: 15, weight: .semibold))
                        .foregroundStyle(canSend ? .white : Theme.faint)
                        .frame(width: 34, height: 34)
                        .background(canSend ? Theme.accent : Theme.raise, in: Circle())
                        .overlay {
                            Circle().strokeBorder(Theme.line, lineWidth: 0.5)
                        }
                        .contentShape(Circle())
                }
                .buttonStyle(.plain)
                .disabled(!canSend)
                .accessibilityIdentifier("bot.composer.send")
                .accessibilityLabel("发送")
            }
            .padding(.horizontal, 14)
            .padding(.top, 8)
            .padding(.bottom, 8)
        }
        .background(Theme.background)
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
            } else if draft.isEmpty {
                // A refused send hands the words back; the pictures stay too.
                draft = text
            }
            isSending = false
        }
    }

    // MARK: - Attachments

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
