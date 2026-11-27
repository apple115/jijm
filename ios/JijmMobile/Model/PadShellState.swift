import Foundation

enum PadToolPresentation {
    case floating
    case page
    case sheet
}

enum PadTool: String, CaseIterable, Identifiable {
    case files
    case diff
    case terminal
    case sketch
    case computer

    var id: String { rawValue }

    var title: String {
        switch self {
        case .files: return "文件"
        case .diff: return "变更"
        case .terminal: return "终端"
        case .sketch: return "草图"
        case .computer: return "投屏"
        }
    }

    var systemImage: String {
        switch self {
        case .files: return "folder"
        case .diff: return "plus.forwardslash.minus"
        case .terminal: return "terminal"
        case .sketch: return "pencil.tip"
        case .computer: return "display"
        }
    }

    var accessibilityID: String { "pad.tool.\(rawValue)" }

    var presentation: PadToolPresentation {
        switch self {
        case .diff: return .floating
        case .sketch: return .sheet
        case .files, .terminal, .computer: return .page
        }
    }

    func isAvailable(projectID: String?, hasRun: Bool) -> Bool {
        switch self {
        case .diff, .files:
            return !(projectID ?? "").isEmpty
        case .terminal:
            return hasRun
        case .sketch, .computer:
            return true
        }
    }
}

struct PadToolMemory {
    private var tools: [String: PadTool] = [:]

    func tool(for chatID: String) -> PadTool? {
        tools[chatID]
    }

    mutating func select(_ tool: PadTool, for chatID: String) {
        if tools[chatID] == tool {
            tools[chatID] = nil
        } else {
            tools[chatID] = tool
        }
    }

    mutating func close(for chatID: String) {
        tools[chatID] = nil
    }
}

struct SelectedProjectTerminal: Equatable, Hashable {
    let projectID: String
    let address: String
}

struct PadSidebarBotRow: Equatable {
    let project: BotProject
    let chat: ChatSummary?
}

struct PadSidebarSection: Identifiable, Equatable {
    static let unassignedID = "unassigned"

    let id: String
    let projectID: String
    let title: String
    let host: String
    let hostID: String
    let bot: PadSidebarBotRow?
    let chats: [ChatSummary]
    var terminals: [ProjectTerminal] = []
}

enum PadSidebarProjection {
    static func make(
        chats: [ChatSummary],
        botProjects: [BotProject],
        projects: [ProjectSummary],
        projectTerminals: [String: [ProjectTerminal]] = [:],
        projectHostIDs: [String: String] = [:],
        query: String = ""
    ) -> [PadSidebarSection] {
        let needle = query.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        let projectNames = Dictionary(
            projects.compactMap { project in project.name.map { (project.id, $0) } },
            uniquingKeysWith: { first, _ in first }
        )
        let projectMachines = Dictionary(
            projects.compactMap { project in project.machine.map { (project.id, $0) } },
            uniquingKeysWith: { first, _ in first }
        )
        let chatsByID = Dictionary(
            chats.map { ("\($0.hostID)|\($0.id)", $0) },
            uniquingKeysWith: { first, _ in first }
        )
        let botChatKeys = Set(botProjects.map { "\($0.hostID)|\($0.botChatID)" })

        struct Group {
            var title: String
            var host: String
            var hostID: String
            var projectID: String
            var bot: PadSidebarBotRow?
            var chats: [ChatSummary] = []
            var terminals: [ProjectTerminal] = []
        }

        var groups: [String: Group] = [:]
        var unassigned: [ChatSummary] = []

        for chat in chats {
            guard !botChatKeys.contains("\(chat.hostID)|\(chat.id)") else { continue }
            guard !chat.projectID.isEmpty else {
                unassigned.append(chat)
                continue
            }
            let key = "\(chat.hostID)|\(chat.projectID)"
            var group = groups[key] ?? Group(
                title: projectNames[chat.projectID] ?? chat.project,
                host: chat.hostName,
                hostID: chat.hostID,
                projectID: chat.projectID,
                bot: nil
            )
            if group.title.isEmpty {
                group.title = projectNames[chat.projectID] ?? chat.projectID
            }
            group.chats.append(chat)
            groups[key] = group
        }

        for bot in botProjects {
            let key = "\(bot.hostID)|\(bot.projectID)"
            var group = groups[key] ?? Group(
                title: projectNames[bot.projectID] ?? bot.projectName,
                host: bot.hostName,
                hostID: bot.hostID,
                projectID: bot.projectID,
                bot: nil
            )
            if group.title.isEmpty {
                group.title = bot.projectName.isEmpty ? bot.projectID : bot.projectName
            }
            group.bot = PadSidebarBotRow(
                project: bot,
                chat: chatsByID["\(bot.hostID)|\(bot.botChatID)"]
            )
            groups[key] = group
        }

        for project in projects where !project.id.isEmpty && project.id != "local" {
            let preferredHostID = projectHostIDs[project.id] ?? ""
            let alreadyPresent: Bool = {
                if !preferredHostID.isEmpty {
                    return groups["\(preferredHostID)|\(project.id)"] != nil
                }
                return groups.values.contains { $0.projectID == project.id }
            }()
            guard !alreadyPresent else { continue }
            let key = "\(preferredHostID)|\(project.id)"
            groups[key] = Group(
                title: (project.name?.isEmpty == false ? project.name : nil) ?? project.id,
                host: project.machine ?? "",
                hostID: preferredHostID,
                projectID: project.id,
                bot: nil
            )
        }

        for (projectID, terms) in projectTerminals where !projectID.isEmpty && projectID != "local" && !terms.isEmpty {
            let preferredHostID = projectHostIDs[projectID] ?? ""
            let preferredKey = "\(preferredHostID)|\(projectID)"
            let targetKey: String
            if !preferredHostID.isEmpty, groups[preferredKey] != nil {
                targetKey = preferredKey
            } else if let matchingKey = groups.keys.sorted().first(where: { groups[$0]?.projectID == projectID }) {
                targetKey = matchingKey
            } else {
                targetKey = preferredKey
                groups[targetKey] = Group(
                    title: projectNames[projectID] ?? projectID,
                    host: projectMachines[projectID] ?? "",
                    hostID: preferredHostID,
                    projectID: projectID,
                    bot: nil
                )
            }
            groups[targetKey]?.terminals = terms
        }

        var sections: [PadSidebarSection] = []

        for key in groups.keys.sorted() {
            guard var group = groups[key] else { continue }
            let titleMatches = matches(group.title, needle)
            let botMatches = group.bot.map { matches($0.project.botName, needle) } ?? false
            var matchesRows = false
            var matchesTerminals = false

            if !titleMatches {
                group.chats = group.chats.filter { matches($0.title, needle) }
                matchesRows = !group.chats.isEmpty
                group.terminals = group.terminals.filter {
                    matches($0.name, needle) || matches($0.address, needle)
                }
                matchesTerminals = !group.terminals.isEmpty
                if !botMatches {
                    group.bot = nil
                }
            }

            guard titleMatches || matchesRows || matchesTerminals || botMatches else { continue }

            group.chats.sort {
                if $0.updatedMS != $1.updatedMS { return $0.updatedMS > $1.updatedMS }
                return $0.title < $1.title
            }
            sections.append(PadSidebarSection(
                id: key,
                projectID: group.projectID,
                title: group.title,
                host: group.host,
                hostID: group.hostID,
                bot: group.bot,
                chats: group.chats,
                terminals: group.terminals
            ))
        }

        if !unassigned.isEmpty {
            let titleMatches = matches("未分组", needle)
            let visible = titleMatches ? unassigned : unassigned.filter { matches($0.title, needle) }
            if !visible.isEmpty {
                sections.append(PadSidebarSection(
                    id: PadSidebarSection.unassignedID,
                    projectID: "",
                    title: "未分组",
                    host: visible.first?.hostName ?? "",
                    hostID: visible.first?.hostID ?? "",
                    bot: nil,
                    chats: visible.sorted {
                        if $0.updatedMS != $1.updatedMS { return $0.updatedMS > $1.updatedMS }
                        return $0.title < $1.title
                    }
                ))
            }
        }

        return sections.sorted {
            if $0.id == PadSidebarSection.unassignedID { return false }
            if $1.id == PadSidebarSection.unassignedID { return true }
            let order = $0.title.localizedStandardCompare($1.title)
            if order != .orderedSame { return order == .orderedAscending }
            return $0.host.localizedStandardCompare($1.host) == .orderedAscending
        }
    }

    static func filteredRuns(_ runs: [Run], query: String) -> [Run] {
        let needle = query.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        guard !needle.isEmpty else { return runs }
        return runs.filter {
            matches($0.name, needle) || matches($0.cwd, needle) || matches($0.project, needle)
        }
    }

    private static func matches(_ text: String, _ needle: String) -> Bool {
        needle.isEmpty || text.lowercased().contains(needle)
    }
}
