import SwiftUI

/// The four evidence segments of the iPad rail (spec 5.4). Each one projects
/// an existing phone view; the rail never owns chat, diff, run or mirror
/// business logic of its own.
enum PadRailTab: String, CaseIterable, Identifiable {
    case chat
    case diff
    case terminal
    case computer

    var id: String { rawValue }

    var title: String {
        switch self {
        case .chat: return "对话"
        case .diff: return "Diff"
        case .terminal: return "终端"
        case .computer: return "电脑"
        }
    }

    var systemImage: String {
        switch self {
        case .chat: return "bubble.left"
        case .diff: return "plus.forwardslash.minus"
        case .terminal: return "terminal"
        case .computer: return "display"
        }
    }

    var accessibilityID: String { "pad.rail.tab.\(rawValue)" }
}

/// Where the rail sits. The wide rail collapses to a strip; the overlay and
/// sheet variants are dismissed instead.
enum PadRailStyle {
    case wide
    case overlay
    case sheet

    var isDismissing: Bool {
        switch self {
        case .wide: return false
        case .overlay, .sheet: return true
        }
    }
}

struct PadRail: View {
    @Environment(AppModel.self) private var model

    @Binding var tab: PadRailTab
    var style: PadRailStyle = .wide
    var onClose: () -> Void
    var onRequestSwitcher: () -> Void
    var onNewChat: () -> Void
    /// Overlay rails close on a downward drag from the header. Attached to the
    /// header only, so a thread scroll inside the rail is never intercepted.
    var onDismissDrag: (() -> Void)? = nil

    @State private var expandedTab: PadRailTab?

    private var chat: ChatSummary? {
        guard let chatID = model.currentChatID else { return nil }
        return model.chat(id: chatID)
    }

    var body: some View {
        VStack(spacing: 0) {
            header
            Hairline()
            content
        }
        .background(Theme.background)
        .accessibilityElement(children: .contain)
        .accessibilityIdentifier("pad.rail")
        .fullScreenCover(item: $expandedTab) { expanded in
            PadExpandedTab(tab: expanded, chat: chat)
        }
    }

    // MARK: - Header

    private var header: some View {
        HStack(spacing: 6) {
            segments
                .frame(maxWidth: .infinity)

            Button {
                expandedTab = tab
            } label: {
                Image(systemName: "arrow.up.left.and.arrow.down.right")
                    .font(.system(size: 12, weight: .medium))
                    .foregroundStyle(Theme.muted)
                    .frame(width: 32, height: 32)
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .disabled(!canExpand)
            .opacity(canExpand ? 1 : 0.35)
            .accessibilityIdentifier("pad.rail.expandTab")
            .accessibilityLabel("展开\(tab.title)")

            Button(action: onClose) {
                Image(systemName: style.isDismissing ? "xmark" : "chevron.right")
                    .font(.system(size: 12, weight: .semibold))
                    .foregroundStyle(Theme.muted)
                    .frame(width: 32, height: 32)
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityIdentifier(style.isDismissing ? "pad.rail.close" : "pad.rail.collapse")
            .accessibilityLabel(style.isDismissing ? "关闭右栏" : "收起右栏")
        }
        .padding(.horizontal, 8)
        .frame(height: 44)
        .gesture(
            DragGesture(minimumDistance: 16)
                .onEnded { value in
                    guard let onDismissDrag,
                          value.translation.height > 60,
                          abs(value.translation.height) > abs(value.translation.width)
                    else { return }
                    onDismissDrag()
                }
        )
    }

    private var segments: some View {
        HStack(spacing: 2) {
            ForEach(PadRailTab.allCases) { item in
                Button {
                    withAnimation(.easeOut(duration: 0.16)) {
                        tab = item
                    }
                } label: {
                    Text(item.title)
                        .font(Theme.text(12, weight: tab == item ? .semibold : .regular))
                        .foregroundStyle(tab == item ? Theme.text : Theme.muted)
                        .lineLimit(1)
                        .minimumScaleFactor(0.85)
                        .frame(maxWidth: .infinity)
                        .frame(height: 32)
                        .background {
                            if tab == item {
                                RoundedRectangle(cornerRadius: 8, style: .continuous)
                                    .fill(Theme.surface)
                                    .overlay {
                                        RoundedRectangle(cornerRadius: 8, style: .continuous)
                                            .strokeBorder(Theme.line, lineWidth: 0.5)
                                    }
                            }
                        }
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityIdentifier(item.accessibilityID)
                .accessibilityLabel(item.title)
                .accessibilityAddTraits(tab == item ? .isSelected : [])
            }
        }
        .padding(3)
        .background(Theme.raise, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
    }

    private var canExpand: Bool {
        switch tab {
        case .chat: return model.currentChatID != nil
        case .diff: return !(chat?.projectID.isEmpty ?? true)
        case .terminal: return chat?.runID != nil
        case .computer: return true
        }
    }

    // MARK: - Tabs

    @ViewBuilder
    private var content: some View {
        switch tab {
        case .chat: chatPane
        case .diff: diffPane
        case .terminal: terminalPane
        case .computer: computerPane
        }
    }

    @ViewBuilder
    private var chatPane: some View {
        if let chatID = model.currentChatID, model.chat(id: chatID) != nil {
            NavigationStack {
                ChatView(chatID: chatID)
                    .toolbar(.hidden, for: .navigationBar)
            }
            .id(chatID)
            .accessibilityIdentifier("pad.rail.chat")
        } else {
            emptyPane(
                icon: "bubble.left",
                title: "选择对话",
                detail: "右栏跟着当前对话走。",
                primaryTitle: "选择对话",
                primaryAction: onRequestSwitcher,
                secondaryTitle: "新建对话",
                secondaryAction: onNewChat
            )
        }
    }

    @ViewBuilder
    private var diffPane: some View {
        if let chat {
            if chat.projectID.isEmpty {
                emptyPane(
                    icon: "plus.forwardslash.minus",
                    title: "没有关联项目",
                    detail: "这条对话没有关联项目，没有可查看的改动。"
                )
            } else {
                GitChangesView(projectID: chat.projectID)
                    .id(chat.projectID)
                    .accessibilityIdentifier("pad.rail.diff")
            }
        } else {
            emptyPane(
                icon: "plus.forwardslash.minus",
                title: "选择对话",
                detail: "Diff 跟着当前对话的项目走。",
                primaryTitle: "选择对话",
                primaryAction: onRequestSwitcher
            )
        }
    }

    @ViewBuilder
    private var terminalPane: some View {
        if let chat {
            if let runID = chat.runID, model.run(id: runID) != nil {
                NavigationStack {
                    RunView(runID: runID, backTitle: "对话")
                        .toolbar(.hidden, for: .navigationBar)
                }
                .id(runID)
                .accessibilityIdentifier("pad.rail.terminal")
            } else {
                emptyPane(
                    icon: "terminal",
                    title: "还没有运行",
                    detail: "这条对话最近没有可查看的终端。"
                )
            }
        } else {
            emptyPane(
                icon: "terminal",
                title: "选择对话",
                detail: "终端跟着当前对话最近的运行走。",
                primaryTitle: "选择对话",
                primaryAction: onRequestSwitcher
            )
        }
    }

    private var computerPane: some View {
        ComputerView()
            .accessibilityIdentifier("pad.rail.computer")
    }

    // MARK: - Empty state

    private func emptyPane(
        icon: String,
        title: String,
        detail: String,
        primaryTitle: String? = nil,
        primaryAction: @escaping () -> Void = {},
        secondaryTitle: String? = nil,
        secondaryAction: @escaping () -> Void = {}
    ) -> some View {
        VStack(spacing: 10) {
            Image(systemName: icon)
                .font(.system(size: 22))
                .foregroundStyle(Theme.faint)

            Text(title)
                .font(Theme.text(13, weight: .semibold))
                .foregroundStyle(Theme.muted)

            Text(detail)
                .font(Theme.text(12))
                .foregroundStyle(Theme.faint)
                .multilineTextAlignment(.center)
                .fixedSize(horizontal: false, vertical: true)

            if primaryTitle != nil || secondaryTitle != nil {
                HStack(spacing: 8) {
                    if let primaryTitle {
                        quietButton(primaryTitle, prominent: true, action: primaryAction)
                    }
                    if let secondaryTitle {
                        quietButton(secondaryTitle, prominent: false, action: secondaryAction)
                    }
                }
                .padding(.top, 4)
            }
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .padding(24)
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

/// A rail tab opened full screen. Chat keeps its own navigation chrome; the
/// evidence views get a quiet header with one close control.
private struct PadExpandedTab: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss

    let tab: PadRailTab
    let chat: ChatSummary?

    var body: some View {
        Group {
            switch tab {
            case .chat:
                if let chatID = model.currentChatID {
                    NavigationStack {
                        ChatView(chatID: chatID)
                    }
                } else {
                    missing
                }
            case .diff:
                if let projectID = chat?.projectID, !projectID.isEmpty {
                    expandedPane(title: "Diff") {
                        GitChangesView(projectID: projectID)
                    }
                } else {
                    expandedPane(title: "Diff") {
                        Text("这条对话没有关联项目")
                            .font(Theme.text(13))
                            .foregroundStyle(Theme.muted)
                            .frame(maxWidth: .infinity, maxHeight: .infinity)
                    }
                }
            case .terminal:
                if let runID = chat?.runID, model.run(id: runID) != nil {
                    expandedPane(title: "终端") {
                        RunView(runID: runID, backTitle: "对话")
                    }
                } else {
                    expandedPane(title: "终端") {
                        Text("还没有运行")
                            .font(Theme.text(13))
                            .foregroundStyle(Theme.muted)
                            .frame(maxWidth: .infinity, maxHeight: .infinity)
                    }
                }
            case .computer:
                expandedPane(title: "电脑") {
                    ComputerView()
                }
            }
        }
        .background(Theme.background.ignoresSafeArea())
    }

    private func expandedPane<Content: View>(
        title: String,
        @ViewBuilder content: () -> Content
    ) -> some View {
        VStack(spacing: 0) {
            HStack(spacing: 8) {
                Text(title)
                    .font(Theme.text(15, weight: .semibold))
                    .foregroundStyle(Theme.text)

                Spacer(minLength: 8)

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
                .accessibilityIdentifier("pad.expanded.close")
                .accessibilityLabel("关闭")
            }
            .padding(.leading, 16)
            .padding(.trailing, 4)
            .frame(height: 44)

            Hairline()
            content()
        }
    }

    private var missing: some View {
        Text("选择对话")
            .font(Theme.text(13))
            .foregroundStyle(Theme.muted)
            .frame(maxWidth: .infinity, maxHeight: .infinity)
    }
}

/// The 44 pt strip a collapsed wide rail leaves behind. Tapping a tool opens
/// the rail on that segment.
struct PadRailStrip: View {
    @Binding var tab: PadRailTab
    let onExpand: () -> Void

    var body: some View {
        VStack(spacing: 0) {
            Button(action: onExpand) {
                Image(systemName: "chevron.left")
                    .font(.system(size: 12, weight: .semibold))
                    .foregroundStyle(Theme.muted)
                    .frame(width: 44, height: 44)
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityIdentifier("pad.rail.expand")
            .accessibilityLabel("展开右栏")

            Hairline()

            ForEach(PadRailTab.allCases) { item in
                Button {
                    tab = item
                    onExpand()
                } label: {
                    Image(systemName: item.systemImage)
                        .font(.system(size: 15, weight: .regular))
                        .foregroundStyle(tab == item ? Theme.accent : Theme.muted)
                        .frame(width: 44, height: 44)
                        .background(
                            tab == item ? Theme.accentSoft : Color.clear,
                            in: RoundedRectangle(cornerRadius: 9, style: .continuous)
                        )
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .padding(.top, 4)
                .accessibilityIdentifier("pad.rail.strip.\(item.rawValue)")
                .accessibilityLabel("展开右栏，\(item.title)")
                .accessibilityAddTraits(tab == item ? .isSelected : [])
            }

            Spacer(minLength: 0)
        }
        .frame(width: 44)
        .background(Theme.background)
        .accessibilityIdentifier("pad.rail.strip")
    }
}
