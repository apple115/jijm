import SwiftUI
import Textual

struct ChatView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss

    let chatID: String

    @State private var draft = ""
    @State private var showPanel = false
    @State private var toolExpanded = false
    @State private var activePicker: ComposerChipKind?
    @State private var composerHeight: CGFloat = 0
    @FocusState private var composerFocused: Bool

    private var chat: ChatSummary? { model.chat(id: chatID) }
    private var messages: [ChatMessage] { model.messages(for: chatID) }
    private var run: Run? {
        guard let runID = chat?.runID else { return nil }
        return model.run(id: runID)
    }

    private var canSend: Bool {
        model.connection.isReady
            && !draft.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
    }

    var body: some View {
        VStack(spacing: 0) {
            contextStrip

            ScrollViewReader { proxy in
                ScrollView {
                    VStack(alignment: .leading, spacing: 10) {
                        ForEach(messages) { message in
                            messageView(message)
                        }

                        Color.clear
                            .frame(height: 1)
                            .id("thread.bottom")
                    }
                    .padding(.horizontal, 16)
                    .padding(.top, 12)
                    .padding(.bottom, 8)
                }
                .scrollDismissesKeyboard(.interactively)
                .onChange(of: messages.count) { _, _ in
                    withAnimation(.easeOut(duration: 0.2)) {
                        proxy.scrollTo("thread.bottom", anchor: .bottom)
                    }
                }
            }

            composer
        }
        .background(Theme.background.ignoresSafeArea())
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
                Button {
                    showPanel = true
                } label: {
                    Image(systemName: "sidebar.right")
                        .font(.system(size: 20))
                        .foregroundStyle(Theme.accent)
                        .frame(width: 36, height: 36)
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityIdentifier("chat.panel")
                .accessibilityLabel("运行信息")
            }
            .jijmPlainBackground()
        }
        .toolbarBackground(Theme.background, for: .navigationBar)
        .toolbarBackground(.visible, for: .navigationBar)
        .toolbar(.hidden, for: .tabBar)
        .sheet(isPresented: $showPanel) {
            InspectorSheet(chat: chat, run: run)
                .presentationDetents([.medium])
                .presentationDragIndicator(.visible)
        }
        .overlay {
            composerPickerOverlay
        }
        .onPreferenceChange(ComposerHeightPreferenceKey.self) { composerHeight = $0 }
        .onChange(of: model.connection.isReady) { _, ready in
            if !ready { activePicker = nil }
        }
        .task {
            await model.openChat(chatID)
        }
        .onDisappear {
            Task { await model.closeChat() }
        }
    }

    // MARK: - Context

    private var contextStrip: some View {
        HStack(spacing: 6) {
            Circle()
                .fill(Theme.accent)
                .frame(width: 6, height: 6)

            Text(chat?.project ?? "jijm")
                .font(Theme.text(11.5, weight: .semibold))
                .foregroundStyle(Theme.text)
                .accessibilityIdentifier("chat.context.project")

            MonoChip(text: run?.terminalID ?? "—")
                .accessibilityIdentifier("chat.context.terminal")

            Text(run?.branch ?? "—")
                .font(Theme.text(11.5))
                .foregroundStyle(Theme.muted)
                .accessibilityIdentifier("chat.context.branch")

            Spacer(minLength: 4)

            Text(run?.elapsed ?? "—")
                .font(Theme.mono(10.5))
                .foregroundStyle(Theme.faint)
                .accessibilityIdentifier("chat.context.elapsed")
        }
        .padding(.horizontal, 16)
        .frame(height: 27)
        .background(Theme.contextBackground)
        .overlay(alignment: .bottom) {
            Hairline()
        }
    }

    // MARK: - Thread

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
            userBubble(text, identifier: message.accessibilityID ?? "chat.message.user")

        case .orchestrator(let text):
            VStack(alignment: .leading, spacing: 5) {
                Text("编排器")
                    .font(Theme.text(11.5, weight: .semibold))
                    .foregroundStyle(Theme.faint)

                StructuredText(markdown: text)
                    .textual.structuredTextStyle(MarkdownStyle.structured)
                    .textual.highlighterTheme(MarkdownStyle.codeTheme)
                    .font(Theme.text(15))
                    .lineSpacing(4)
                    .foregroundStyle(Theme.text)
                    .fixedSize(horizontal: false, vertical: true)
                    .accessibilityIdentifier(message.accessibilityID ?? "chat.message.orchestrator")
            }
            .frame(maxWidth: .infinity, alignment: .leading)

        case .tool(let summary, let detail):
            ToolActivityRow(
                summary: summary,
                detail: detail,
                expanded: $toolExpanded
            )

        case .runCard(let runID):
            if let cardRun = model.run(id: runID) {
                NavigationLink(value: AppRoute.run(runID: cardRun.id, backTitle: "对话")) {
                    RunCard(run: cardRun)
                }
                .buttonStyle(.plain)
                .accessibilityIdentifier("chat.run.card")
                .accessibilityLabel("运行 \(cardRun.name)，终端 \(cardRun.terminalID)，\(cardRun.status.label)，查看终端")
            }

        case .approval(let command, let hint):
            ApprovalCard(
                state: message.permissionState,
                command: command,
                hint: hint,
                isConnected: model.connection.isReady,
                onDeny: { resolve(message, allow: false) },
                onAllow: { resolve(message, allow: true) }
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

    private func userBubble(_ text: String, identifier: String) -> some View {
        HStack(alignment: .bottom, spacing: 0) {
            Spacer(minLength: 72)

            InlineText(markdown: text)
                .textual.inlineStyle(MarkdownStyle.inline)
                .font(Theme.text(15))
                .lineSpacing(4)
                .foregroundStyle(Theme.text)
                .fixedSize(horizontal: false, vertical: true)
                .padding(.horizontal, 13)
                .padding(.vertical, 10)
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
                .accessibilityIdentifier(identifier)
                .accessibilityLabel(text)
        }
        .frame(maxWidth: .infinity, alignment: .trailing)
    }

    // MARK: - Composer

    private var composer: some View {
        VStack(spacing: 0) {
            Hairline()

            chipsRow
                .padding(.horizontal, 14)
                .padding(.top, 7)

            HStack(alignment: .bottom, spacing: 8) {
                TextField(
                    model.connection.isReady ? "回复编排器…" : "未连接",
                    text: $draft,
                    axis: .vertical
                )
                    .font(Theme.text(15))
                    .foregroundStyle(Theme.text)
                    .tint(Theme.accent)
                    .textFieldStyle(.plain)
                    .lineLimit(1...4)
                    .submitLabel(.send)
                    .onSubmit(sendDraft)
                    .disabled(!model.connection.isReady)
                    .padding(.horizontal, 14)
                    .padding(.vertical, 10)
                    .frame(minHeight: 42)
                    .background(Theme.surface, in: Capsule())
                    .overlay {
                        Capsule().strokeBorder(Theme.lineStrong, lineWidth: 0.5)
                    }
                    .focused($composerFocused)
                    .accessibilityIdentifier("chat.composer.field")
                    .accessibilityLabel("回复编排器")

                Button(action: sendDraft) {
                    Image(systemName: "arrow.up")
                        .font(.system(size: 16, weight: .semibold))
                        .foregroundStyle(.white)
                        .frame(width: 30, height: 30)
                        .background(Theme.accent.opacity(canSend ? 1 : 0.38), in: Circle())
                }
                .buttonStyle(.plain)
                .disabled(!canSend)
                .accessibilityIdentifier("chat.composer.send")
                .accessibilityLabel("发送")
                .padding(.bottom, 6)
            }
            .padding(.horizontal, 12)
            .padding(.top, 7)
            .padding(.bottom, 7)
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
        let text = draft
        Task {
            if await model.send(text, chatID: chatID) {
                draft = ""
                composerFocused = false
            }
        }
    }

    private func resolve(_ message: ChatMessage, allow: Bool) {
        guard let permissionID = message.permissionID else { return }
        Task {
            await model.resolveApproval(
                chatID: chatID,
                permissionID: permissionID,
                allow: allow
            )
        }
    }
}

// MARK: - Thread pieces

private struct ToolActivityRow: View {
    let summary: String
    let detail: String
    @Binding var expanded: Bool

    var body: some View {
        VStack(spacing: 0) {
            Button {
                withAnimation(.easeInOut(duration: 0.18)) {
                    expanded.toggle()
                }
            } label: {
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
                .frame(minHeight: 34)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityIdentifier("chat.tool.row")
            .accessibilityLabel("工具活动，\(summary)")

            if expanded {
                Hairline()
                    .padding(.horizontal, 11)

                Text(detail)
                    .font(Theme.mono(11.5))
                    .foregroundStyle(Theme.muted)
                    .lineSpacing(3)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(.horizontal, 11)
                    .padding(.vertical, 9)
                    .accessibilityIdentifier("chat.tool.detail")
            }
        }
        .background(Theme.raise, in: RoundedRectangle(cornerRadius: 9, style: .continuous))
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
    let isConnected: Bool
    let onDeny: () -> Void
    let onAllow: () -> Void

    private var decision: ApprovalDecision? { state?.decision }
    private var isPending: Bool { state == nil || state == .pending }
    private var isExpired: Bool { state == .expired }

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

            Text(command)
                .font(Theme.mono(12))
                .foregroundStyle(Theme.commandText)
                .lineLimit(1)
                .frame(maxWidth: .infinity, alignment: .leading)
                .padding(.horizontal, 9)
                .padding(.vertical, 7)
                .background(Theme.commandBackground, in: RoundedRectangle(cornerRadius: 6, style: .continuous))
                .overlay {
                    RoundedRectangle(cornerRadius: 6, style: .continuous)
                        .strokeBorder(Theme.commandBorder, lineWidth: 0.5)
                }
                .accessibilityIdentifier("chat.approval.command")
                .accessibilityLabel(command)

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
                    Spacer(minLength: 0)

                    Button("拒绝", action: onDeny)
                        .buttonStyle(SecondaryActionStyle())
                        .disabled(!isConnected)
                        .opacity(isConnected ? 1 : 0.5)
                        .accessibilityIdentifier("chat.approval.deny")
                        .accessibilityLabel("拒绝")

                    Button("允许", action: onAllow)
                        .buttonStyle(PrimaryActionStyle())
                        .disabled(!isConnected)
                        .opacity(isConnected ? 1 : 0.5)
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
    }
}

private struct SecondaryActionStyle: ButtonStyle {
    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .font(Theme.text(14, weight: .medium))
            .foregroundStyle(Theme.text)
            .padding(.horizontal, 15)
            .frame(minWidth: 68, minHeight: 38)
            .background(Theme.surface, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
            .overlay {
                RoundedRectangle(cornerRadius: 10, style: .continuous)
                    .strokeBorder(Theme.lineStrong, lineWidth: 0.5)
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
            .frame(minWidth: 68, minHeight: 38)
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

// MARK: - Inspector

private struct InspectorSheet: View {
    @Environment(\.dismiss) private var dismiss

    let chat: ChatSummary?
    let run: Run?

    var body: some View {
        VStack(spacing: 0) {
            HStack {
                Text("运行信息")
                    .font(Theme.text(15, weight: .semibold))
                    .foregroundStyle(Theme.text)
                    .accessibilityIdentifier("chat.panel.title")

                Spacer()

                Button("完成") {
                    dismiss()
                }
                .font(Theme.text(15, weight: .medium))
                .foregroundStyle(Theme.accent)
                .accessibilityIdentifier("chat.panel.close")
                .accessibilityLabel("关闭运行信息")
            }
            .padding(.horizontal, 16)
            .frame(height: 48)

            Hairline()

            ScrollView {
                PanelCard {
                    VStack(spacing: 0) {
                        factRow("项目", chat?.project ?? "—", identifier: "chat.panel.project")
                        Hairline().padding(.leading, 14)
                        factRow("运行", run?.name ?? "—", identifier: "chat.panel.run")
                        Hairline().padding(.leading, 14)
                        factRow("终端", run?.terminalID ?? "—", mono: true, identifier: "chat.panel.terminal")
                        Hairline().padding(.leading, 14)
                        factRow("分支", run?.branch ?? "—", mono: true, identifier: "chat.panel.branch")
                        Hairline().padding(.leading, 14)
                        factRow("机器", run?.machine ?? "—", identifier: "chat.panel.machine")
                        Hairline().padding(.leading, 14)
                        factRow("状态", run?.status.label ?? "—", identifier: "chat.panel.status")
                        Hairline().padding(.leading, 14)
                        factRow("已用", run?.elapsed ?? "—", mono: true, identifier: "chat.panel.elapsed")
                    }
                }
                .padding(16)
            }
        }
        .background(Theme.background.ignoresSafeArea())
    }

    private func factRow(_ key: String, _ value: String, mono: Bool = false, identifier: String) -> some View {
        HStack(spacing: 12) {
            Text(key)
                .font(Theme.text(12))
                .foregroundStyle(Theme.faint)
                .frame(width: 42, alignment: .leading)

            Text(value)
                .font(mono ? Theme.mono(13) : Theme.text(14))
                .foregroundStyle(Theme.text)
                .lineLimit(1)
                .frame(maxWidth: .infinity, alignment: .leading)
                .accessibilityIdentifier(identifier)

            Spacer(minLength: 0)
        }
        .padding(.horizontal, 14)
        .frame(height: 44)
    }
}
