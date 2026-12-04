import SwiftUI

/// The composer's slash-command card: a compact native list that sits above
/// the field while a command is being typed. It never owns the draft; choosing
/// a row hands the insertion back to the composer.
struct SlashCommandPalette: View {
    let commands: [ChatCommandPayload]
    let query: String
    let loaded: Bool
    let failure: String
    let canRetry: Bool
    let idPrefix: String
    let onChoose: (ChatCommandPayload) -> Void
    let onRetry: () -> Void

    private var showsFailure: Bool {
        !failure.isEmpty && (!loaded || commands.isEmpty)
    }

    private var showsSpinner: Bool {
        !loaded && failure.isEmpty
    }

    private var statusTitle: String {
        if showsFailure { return failure }
        if !loaded { return "正在加载命令…" }
        if query.isEmpty { return "没有可用的命令" }
        return "没有匹配的命令"
    }

    private var listHeight: CGFloat {
        CGFloat(min(commands.count, 6)) * 44
    }

    var body: some View {
        VStack(spacing: 0) {
            if commands.isEmpty || (!loaded && !failure.isEmpty) {
                statusRow
            }
            if !commands.isEmpty {
                ScrollView {
                    VStack(spacing: 0) {
                        ForEach(Array(commands.enumerated()), id: \.element.id) { index, command in
                            row(command)
                            if index < commands.count - 1 {
                                Rectangle()
                                    .fill(Theme.line.opacity(0.75))
                                    .frame(height: 0.5)
                                    .padding(.leading, 14)
                            }
                        }
                    }
                }
                .frame(height: listHeight)
                .scrollBounceBehavior(.basedOnSize)
                .scrollIndicators(.hidden)
            }
        }
        .frame(maxWidth: .infinity)
        .background {
            // A near-solid native surface: the glass composer chrome is
            // designed for the field, but a menu over a picture needs its
            // text to stay legible.
            let shape = RoundedRectangle(cornerRadius: 16, style: .continuous)
            shape.fill(.regularMaterial)
                .overlay { shape.fill(Theme.field.opacity(0.9)) }
                .overlay { shape.strokeBorder(Theme.line, lineWidth: 0.5) }
                .shadow(color: .black.opacity(0.10), radius: 12, y: 4)
                .allowsHitTesting(false)
        }
        .accessibilityIdentifier("\(idPrefix).commands")
    }

    private var statusRow: some View {
        HStack(spacing: 8) {
            if showsSpinner {
                ProgressView()
                    .controlSize(.small)
                    .tint(Theme.muted)
            } else if showsFailure {
                Image(systemName: "exclamationmark.triangle")
                    .font(.system(size: 11, weight: .medium))
                    .foregroundStyle(Theme.muted)
            }
            Text(statusTitle)
                .font(Theme.text(12.5))
                .foregroundStyle(Theme.muted)
                .lineLimit(2)
            Spacer(minLength: 8)
            if showsFailure, canRetry {
                Button("重试", action: onRetry)
                    .font(Theme.text(13, weight: .medium))
                    .foregroundStyle(Theme.text)
                    .buttonStyle(.plain)
                    .accessibilityIdentifier("\(idPrefix).commands.retry")
            }
        }
        .frame(minHeight: 38)
        .padding(.horizontal, 14)
        .padding(.vertical, 3)
    }

    private func row(_ command: ChatCommandPayload) -> some View {
        Button {
            onChoose(command)
        } label: {
            HStack(spacing: 10) {
                Text("/" + displayName(command))
                    .font(.system(size: 15, weight: .medium, design: .monospaced))
                    .foregroundStyle(Theme.text)
                    .lineLimit(1)
                    .layoutPriority(1)
                let detail = command.description.isEmpty ? command.argumentHint : command.description
                if !detail.isEmpty {
                    Text(detail)
                        .font(Theme.text(12.5))
                        .foregroundStyle(Theme.muted)
                        .lineLimit(1)
                        .truncationMode(.tail)
                }
                Spacer(minLength: 0)
            }
            .padding(.horizontal, 14)
            .frame(height: 44)
            .contentShape(Rectangle())
        }
        .buttonStyle(SlashCommandRowStyle())
        .accessibilityIdentifier("\(idPrefix).command.\(command.name)")
        .accessibilityLabel(accessibilityLabel(for: command))
    }

    private func displayName(_ command: ChatCommandPayload) -> String {
        command.name.hasPrefix("/") ? String(command.name.dropFirst()) : command.name
    }

    private func accessibilityLabel(for command: ChatCommandPayload) -> String {
        let detail = command.description.isEmpty ? command.argumentHint : command.description
        return detail.isEmpty ? "命令 \(displayName(command))" : "命令 \(displayName(command))，\(detail)"
    }
}

private struct SlashCommandRowStyle: ButtonStyle {
    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .background(configuration.isPressed ? Theme.selectedRow.opacity(0.65) : Color.clear)
    }
}
