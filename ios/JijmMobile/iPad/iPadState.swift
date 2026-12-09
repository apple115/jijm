import Foundation

enum iPadModule: String, CaseIterable, Identifiable {
    case chat
    case bot
    case git
    case cron
    case terminal
    case screencast

    var id: String { rawValue }

    var title: String {
        switch self {
        case .chat: return "Chat"
        case .bot: return "Bot"
        case .git: return "Git"
        case .cron: return "Cron"
        case .terminal: return "Terminal"
        case .screencast: return "投屏"
        }
    }

    var systemImage: String {
        switch self {
        case .chat: return "bubble.left.and.bubble.right.fill"
        case .bot: return "cpu.fill"
        case .git: return "arrow.triangle.branch"
        case .cron: return "clock.arrow.2.circlepath"
        case .terminal: return "terminal.fill"
        case .screencast: return "display"
        }
    }
}

enum iPadTerminalTarget: Equatable, Hashable {
    case shell
    case project(projectID: String, address: String)
    case run(runID: String, chatID: String)
}

enum iPadSessionResolver {
    static func resolveChatID(
        chats: [ChatSummary],
        currentChatID: String?,
        lastChatID: String?
    ) -> String? {
        let activeChats = chats.filter { $0.archivedAt == 0 }
        if let currentChatID, activeChats.contains(where: { $0.id == currentChatID }) {
            return currentChatID
        }
        if let lastChatID, !lastChatID.isEmpty, activeChats.contains(where: { $0.id == lastChatID }) {
            return lastChatID
        }
        return activeChats.first?.id
    }

    static func resolveProjectID(
        projects: [ProjectSummary],
        currentChat: ChatSummary?,
        preferredProjectID: String?
    ) -> String? {
        if let preferredProjectID, projects.contains(where: { $0.id == preferredProjectID }) {
            return preferredProjectID
        }
        if let chatProjectID = currentChat?.projectID,
           !chatProjectID.isEmpty,
           projects.contains(where: { $0.id == chatProjectID }) {
            return chatProjectID
        }
        return projects.first?.id
    }
}

struct iPadSidebarProjectGroup: Identifiable, Equatable {
    let id: String
    let title: String
    let subtitle: String
    let chats: [ChatSummary]
    let terminals: [ProjectTerminal]
    let botProject: BotProject?
}

enum iPadSidebarProjection {
    static func build(
        projects: [ProjectSummary],
        chats: [ChatSummary],
        botProjects: [BotProject],
        projectTerminals: [String: [ProjectTerminal]],
        runs: [Run],
        query: String
    ) -> (
        groups: [iPadSidebarProjectGroup],
        unassignedChats: [ChatSummary],
        runs: [Run]
    ) {
        let terms = query
            .trimmingCharacters(in: .whitespacesAndNewlines)
            .lowercased()
            .split(whereSeparator: \.isWhitespace)
            .map(String.init)

        func matches(_ fields: [String]) -> Bool {
            guard !terms.isEmpty else { return true }
            let haystack = fields.joined(separator: " ").lowercased()
            return terms.allSatisfy { haystack.contains($0) }
        }

        let activeChats = chats.filter { $0.archivedAt == 0 }
        let botByProject = Dictionary(
            botProjects.map { ($0.projectID, $0) },
            uniquingKeysWith: { first, _ in first }
        )

        var groups: [iPadSidebarProjectGroup] = []
        var assignedChatIDs = Set<String>()

        for project in projects where !project.id.isEmpty {
            let projectLabel = project.displayName
            let projectChats = activeChats.filter { $0.projectID == project.id }
            projectChats.forEach { assignedChatIDs.insert($0.id) }

            let terminals = projectTerminals[project.id] ?? []
            let bot = botByProject[project.id]

            let projectMatches = matches([projectLabel, project.path ?? "", project.machine ?? ""])
            let filteredChats = projectMatches
                ? projectChats
                : projectChats.filter { matches([$0.title, projectLabel]) }
            let filteredTerminals = projectMatches
                ? terminals
                : terminals.filter { matches([$0.name, $0.address, projectLabel]) }

            if projectMatches || !filteredChats.isEmpty || !filteredTerminals.isEmpty {
                groups.append(iPadSidebarProjectGroup(
                    id: project.id,
                    title: projectLabel,
                    subtitle: project.displaySubtitle,
                    chats: filteredChats,
                    terminals: filteredTerminals,
                    botProject: bot
                ))
            }
        }

        let unassignedChats = activeChats
            .filter { !assignedChatIDs.contains($0.id) }
            .filter { matches([$0.title.isEmpty ? "新对话" : $0.title]) }

        let filteredRuns = runs.filter {
            matches([$0.name, $0.id, $0.cwd, $0.machine])
        }

        return (groups, unassignedChats, filteredRuns)
    }
}

extension ProjectSummary {
    var displayName: String {
        if let name, !name.isEmpty { return name }
        if let path, !path.isEmpty { return path }
        return id
    }

    var displaySubtitle: String {
        let m = machine ?? ""
        let p = path ?? ""
        if !m.isEmpty && !p.isEmpty { return "\(m) · \(p)" }
        return !m.isEmpty ? m : p
    }
}
