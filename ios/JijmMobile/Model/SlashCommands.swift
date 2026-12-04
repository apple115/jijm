import Foundation

/// The draft rules and filtering shared by the composer and its palette: a
/// slash command is only being typed while the draft starts with `/` and has
/// no whitespace yet, the same rule the desktop composer uses.
enum SlashCommands {
    static func query(in draft: String) -> String? {
        guard draft.hasPrefix("/") else { return nil }
        let body = draft.dropFirst()
        guard !body.contains(where: \.isWhitespace) else { return nil }
        return String(body).lowercased()
    }

    static func matches(_ commands: [ChatCommandPayload], query: String) -> [ChatCommandPayload] {
        guard !query.isEmpty else { return commands }
        return commands.filter { command in
            searchableFields(command).contains { $0.localizedCaseInsensitiveContains(query) }
        }
    }

    static func insertion(for command: ChatCommandPayload) -> String {
        "/" + command.name.trimmingCharacters(in: CharacterSet(charactersIn: "/")) + " "
    }

    private static func searchableFields(_ command: ChatCommandPayload) -> [String] {
        let name = command.name.hasPrefix("/") ? String(command.name.dropFirst()) : command.name
        return [name, command.description, command.argumentHint] + command.aliases
    }
}
