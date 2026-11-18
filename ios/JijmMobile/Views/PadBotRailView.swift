import SwiftUI

/// The iPad rail's Bot pane. It draws the same board, goals and memory
/// subviews as the phone tab; only the chrome differs. The rail has no
/// navigation stack of its own, so a row switches the primary chat and the
/// sheets present from inside the panel, which works in the wide, overlay and
/// sheet bands (a sibling presentation from the root would be refused in the
/// narrow bands).
struct PadBotRailView: View {
    @Environment(AppModel.self) private var model

    @State private var selectedID: String?
    @State private var showGoals = false
    @State private var showMemory = false

    private var projects: [BotProject] { model.botProjects }

    private var selected: BotProject? {
        if let selectedID, let match = projects.first(where: { $0.id == selectedID }) {
            return match
        }
        return projects.first
    }

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 0) {
                if projects.isEmpty {
                    BotStateView(
                        kind: model.connection.isReady
                            ? .empty(
                                title: "还没有项目 bot",
                                detail: "桌面端为项目创建 bot 后，这里会显示看板。"
                            )
                            : .offline,
                        idPrefix: "pad.bot"
                    )
                } else if let selected {
                    if projects.count > 1 {
                        BotProjectPicker(
                            projects: projects,
                            selectedID: selected.id,
                            showsHost: model.botShowsHostLabel,
                            idPrefix: "pad.bot"
                        ) { project in
                            selectedID = project.id
                        }
                        .padding(.top, 4)
                        .padding(.bottom, 2)
                    }

                    BotHeader(
                        project: selected,
                        chatTitle: botChatTitle(selected),
                        status: botChatStatus(selected),
                        idPrefix: "pad.bot",
                        onOpenChat: {
                            Task { await model.openBotChat(selected) }
                        },
                        onGoals: { showGoals = true },
                        onMemory: { showMemory = true },
                        onRename: { name in
                            Task { await model.renameBot(selected, to: name) }
                        }
                    )

                    Hairline()
                    board(selected)
                        .padding(.top, 14)
                        .padding(.bottom, 24)
                }
            }
        }
        .background(Theme.background)
        .refreshable { await refresh() }
        .task(id: selected?.id) { await refresh() }
        .onChange(of: model.hostEntries) { _, _ in
            Task { await refresh() }
        }
        .sheet(isPresented: $showGoals) {
            if let selected {
                BotGoalsSheet(project: selected, idPrefix: "pad.bot")
            }
        }
        .sheet(isPresented: $showMemory) {
            if let selected {
                BotMemorySheet(project: selected, idPrefix: "pad.bot")
            }
        }
        .accessibilityIdentifier("pad.bot")
        .accessibilityElement(children: .contain)
    }

    @ViewBuilder
    private func board(_ project: BotProject) -> some View {
        let state = model.botBoardState(project)
        if !model.botHostOnline(project) {
            BotStateView(kind: .offline, idPrefix: "pad.bot")
        }
        if let error = state.error {
            BotStateView(kind: .error(error), idPrefix: "pad.bot") {
                Task { await refresh() }
            }
        } else if !state.loaded {
            BotStateView(kind: .loading, idPrefix: "pad.bot")
        } else if let board = state.board {
            if board.rowCount == 0 {
                BotStateView(
                    kind: .empty(
                        title: "看板还是空的",
                        detail: "bot 派活后，进行中、等你、完成和异常都会出现在这里。"
                    ),
                    idPrefix: "pad.bot"
                )
            } else {
                // A row is a jump in the primary surface: the rail stays open
                // so the board is still there when the person looks back.
                BotBoardSections(board: board, idPrefix: "pad.bot", now: Date()) { chatID in
                    Task { await model.openChat(chatID) }
                }
            }
        }
    }

    private func botChatTitle(_ project: BotProject) -> String {
        let title = model.chat(id: project.botChatID)?.title ?? ""
        return title.isEmpty ? "Bot" : title
    }

    private func botChatStatus(_ project: BotProject) -> String {
        guard let chat = model.chat(id: project.botChatID) else { return "空闲" }
        return BotPresentation.chatStatus(chat.status)
    }

    private func refresh() async {
        guard let selected else { return }
        await model.refreshBotBoard(selected)
    }
}
