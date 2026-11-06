import SwiftUI
import UIKit

enum RunSegment: String, CaseIterable, Identifiable {
    case terminal
    case changes
    case browser

    var id: String { rawValue }

    var label: String {
        switch self {
        case .terminal: return "终端"
        case .changes: return "变更"
        case .browser: return "浏览器"
        }
    }

    var accessibilityID: String { "run.seg.\(rawValue)" }
}

struct RunView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss

    let runID: String
    let backTitle: String

    @State private var segment: RunSegment = .terminal
    @State private var showFullTerminal = false

    private var run: Run? { model.run(id: runID) }

    var body: some View {
        Group {
            if let run {
                content(run)
            } else {
                Text("找不到这次运行")
                    .font(Theme.text(15))
                    .foregroundStyle(Theme.muted)
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
                    .accessibilityIdentifier("run.missing")
            }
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
                        Text(backTitle)
                            .font(Theme.text(16))
                    }
                    .foregroundStyle(Theme.accent)
                    .frame(minWidth: 64, alignment: .leading)
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityIdentifier("run.back")
                .accessibilityLabel("返回\(backTitle)")
            }
            .jijmPlainBackground()

            ToolbarItem(placement: .principal) {
                Text(run?.name ?? "运行")
                    .font(Theme.text(15, weight: .semibold))
                    .foregroundStyle(Theme.text)
                    .lineLimit(1)
                    .accessibilityIdentifier("run.title")
            }
        }
        .toolbarBackground(Theme.background, for: .navigationBar)
        .toolbarBackground(.visible, for: .navigationBar)
        .toolbar(.hidden, for: .tabBar)
        .fullScreenCover(isPresented: $showFullTerminal) {
            if let run {
                FullScreenTerminal(run: run)
            }
        }
    }

    private func content(_ run: Run) -> some View {
        VStack(alignment: .leading, spacing: 12) {
            statusRow(run)
            metaCard(run)
            RunSegmentedControl(selection: $segment)

            Group {
                switch segment {
                case .terminal:
                    TerminalCard(run: run)
                case .changes:
                    ChangesPanel(run: run)
                case .browser:
                    BrowserPanel(run: run)
                }
            }

            Spacer(minLength: 12)

            gitRow(run)
            openTerminalButton
        }
        .padding(.horizontal, 16)
        .padding(.top, 14)
        .padding(.bottom, 4)
    }

    // MARK: - Status & metadata

    private func statusRow(_ run: Run) -> some View {
        HStack(spacing: 8) {
            HStack(spacing: 6) {
                ZStack {
                    Circle()
                        .fill(statusColor(run).opacity(0.18))
                        .frame(width: 13, height: 13)
                    Circle()
                        .fill(statusColor(run))
                        .frame(width: 7, height: 7)
                }

                Text(run.status.label)
                    .font(Theme.text(12.5, weight: .semibold))
                    .accessibilityIdentifier("run.status")
                    .accessibilityLabel(run.status.label)
            }
            .foregroundStyle(statusColor(run))
            .padding(.horizontal, 9)
            .frame(height: 26)
            .background(statusSoftColor(run), in: Capsule())

            Text(run.subtitle)
                .font(Theme.text(12.5))
                .foregroundStyle(Theme.faint)
                .lineLimit(1)
                .accessibilityIdentifier("run.subtitle")
                .accessibilityLabel(run.subtitle)

            Spacer(minLength: 4)

            Text(run.elapsed)
                .font(Theme.mono(11.5))
                .foregroundStyle(Theme.faint)
                .accessibilityIdentifier("run.elapsed")
                .accessibilityLabel(run.elapsed)
        }
    }

    private func statusColor(_ run: Run) -> Color {
        switch run.status {
        case .running: return Theme.accent
        case .awaitingApproval: return Theme.warn
        case .completed: return Theme.ok
        }
    }

    private func statusSoftColor(_ run: Run) -> Color {
        switch run.status {
        case .running: return Theme.accentSoft
        case .awaitingApproval: return Theme.warnSoft
        case .completed: return Theme.okSoft
        }
    }

    private func metaCard(_ run: Run) -> some View {
        PanelCard {
            VStack(spacing: 0) {
                HStack(spacing: 0) {
                    metaCell("机器", run.machine, identifier: "run.meta.machine")
                    Rectangle()
                        .fill(Theme.line)
                        .frame(width: 0.5, height: 54)
                    metaCell("终端", run.terminalID, mono: true, identifier: "run.meta.terminal")
                }

                Hairline()

                HStack(spacing: 0) {
                    metaCell("分支", run.branch, mono: true, identifier: "run.meta.branch")
                    Rectangle()
                        .fill(Theme.line)
                        .frame(width: 0.5, height: 54)
                    metaCell("项目", run.project, identifier: "run.meta.project")
                }
            }
        }
    }

    private func metaCell(_ key: String, _ value: String, mono: Bool = false, identifier: String) -> some View {
        VStack(alignment: .leading, spacing: 2) {
            Text(key)
                .font(Theme.text(11))
                .foregroundStyle(Theme.faint)

            Text(value)
                .font(mono ? Theme.mono(12.5) : Theme.text(14, weight: .medium))
                .foregroundStyle(Theme.text)
                .lineLimit(1)
                .accessibilityIdentifier(identifier)
                .accessibilityLabel("\(key)，\(value)")
        }
        .padding(.horizontal, 13)
        .padding(.vertical, 10)
        .frame(maxWidth: .infinity, minHeight: 54, maxHeight: 54, alignment: .leading)
    }

    // MARK: - Bottom

    private func gitRow(_ run: Run) -> some View {
        Button {
            withAnimation(.easeInOut(duration: 0.15)) {
                segment = .changes
            }
        } label: {
            HStack(spacing: 10) {
                Image(systemName: "arrow.triangle.branch")
                    .font(.system(size: 15))
                    .foregroundStyle(Theme.faint)

                Text("变更 \(run.changedFiles.count) 个文件")
                    .font(Theme.text(13.5, weight: .medium))
                    .foregroundStyle(Theme.text)

                Spacer(minLength: 4)

                Text("+\(run.additions)")
                    .font(Theme.mono(11.5))
                    .foregroundStyle(Theme.ok)

                Text("−\(run.deletions)")
                    .font(Theme.mono(11.5))
                    .foregroundStyle(Theme.danger)

                Image(systemName: "chevron.right")
                    .font(.system(size: 12, weight: .semibold))
                    .foregroundStyle(Theme.faint)
            }
            .padding(.horizontal, 13)
            .frame(height: 50)
            .background(Theme.surface, in: RoundedRectangle(cornerRadius: 12, style: .continuous))
            .overlay {
                RoundedRectangle(cornerRadius: 12, style: .continuous)
                    .strokeBorder(Theme.line, lineWidth: 0.5)
            }
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier("run.git.summary")
        .accessibilityLabel("变更 \(run.changedFiles.count) 个文件，新增 \(run.additions) 行，删除 \(run.deletions) 行")
    }

    private var openTerminalButton: some View {
        Button {
            showFullTerminal = true
        } label: {
            HStack(spacing: 7) {
                Image(systemName: "terminal")
                    .font(.system(size: 16))
                Text("打开终端")
                    .font(Theme.text(15, weight: .semibold))
            }
            .foregroundStyle(.white)
            .frame(maxWidth: .infinity)
            .frame(height: 46)
            .background(Theme.accent, in: RoundedRectangle(cornerRadius: 12, style: .continuous))
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier("run.openTerminal")
        .accessibilityLabel("打开终端")
    }
}

// MARK: - Segment control

private struct RunSegmentedControl: View {
    @Binding var selection: RunSegment

    var body: some View {
        HStack(spacing: 2) {
            ForEach(RunSegment.allCases) { segment in
                Button {
                    withAnimation(.easeInOut(duration: 0.15)) {
                        selection = segment
                    }
                } label: {
                    Text(segment.label)
                        .font(Theme.text(13, weight: selection == segment ? .semibold : .regular))
                        .foregroundStyle(selection == segment ? Theme.text : Theme.muted)
                        .frame(maxWidth: .infinity)
                        .frame(height: 30)
                        .background {
                            if selection == segment {
                                RoundedRectangle(cornerRadius: 7, style: .continuous)
                                    .fill(Theme.surface)
                                    .shadow(color: Theme.selectedShadow, radius: 1, x: 0, y: 1)
                            }
                        }
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityIdentifier(segment.accessibilityID)
                .accessibilityLabel(segment.label)
                .accessibilityAddTraits(selection == segment ? .isSelected : [])
            }
        }
        .padding(2)
        .background(Theme.raise, in: RoundedRectangle(cornerRadius: 9, style: .continuous))
    }
}

// MARK: - Changes

private struct ChangesPanel: View {
    let run: Run

    var body: some View {
        PanelCard {
            VStack(spacing: 0) {
                ForEach(Array(run.changedFiles.enumerated()), id: \.element.id) { index, file in
                    HStack(spacing: 8) {
                        Image(systemName: "doc.text")
                            .font(.system(size: 13))
                            .foregroundStyle(Theme.faint)

                        Text(file.path)
                            .font(Theme.mono(12))
                            .foregroundStyle(Theme.text)
                            .lineLimit(1)
                            .truncationMode(.middle)

                        Spacer(minLength: 6)

                        Text("+\(file.additions)")
                            .font(Theme.mono(11.5))
                            .foregroundStyle(Theme.ok)

                        Text("−\(file.deletions)")
                            .font(Theme.mono(11.5))
                            .foregroundStyle(Theme.danger)
                    }
                    .padding(.horizontal, 12)
                    .frame(height: 44)
                    .accessibilityElement(children: .ignore)
                    .accessibilityIdentifier("run.changes.\(file.id)")
                    .accessibilityLabel("\(file.path)，新增 \(file.additions) 行，删除 \(file.deletions) 行")

                    if index < run.changedFiles.count - 1 {
                        Hairline()
                            .padding(.leading, 12)
                    }
                }
            }
        }
    }
}

// MARK: - Browser

private struct BrowserPanel: View {
    let run: Run

    var body: some View {
        PanelCard {
            VStack(alignment: .leading, spacing: 12) {
                HStack(spacing: 8) {
                    Image(systemName: "globe")
                        .font(.system(size: 14))
                        .foregroundStyle(Theme.faint)

                    VStack(alignment: .leading, spacing: 2) {
                        Text("预览地址")
                            .font(Theme.text(11))
                            .foregroundStyle(Theme.faint)

                        if let url = run.browserURL {
                            Text(url.absoluteString)
                                .font(Theme.mono(12.5))
                                .foregroundStyle(Theme.text)
                                .lineLimit(1)
                                .truncationMode(.middle)
                                .accessibilityIdentifier("run.browser.url")
                                .accessibilityLabel(url.absoluteString)
                        } else {
                            Text("此运行没有浏览器页面")
                                .font(Theme.text(13))
                                .foregroundStyle(Theme.muted)
                                .accessibilityIdentifier("run.browser.empty")
                                .accessibilityLabel("此运行没有浏览器页面")
                        }
                    }

                    Spacer(minLength: 0)
                }

                if let url = run.browserURL {
                    Button {
                        UIApplication.shared.open(url)
                    } label: {
                        HStack(spacing: 7) {
                            Image(systemName: "safari")
                                .font(.system(size: 15))
                            Text("在 Safari 中打开")
                                .font(Theme.text(14, weight: .medium))
                        }
                        .foregroundStyle(Theme.accent)
                        .frame(maxWidth: .infinity)
                        .frame(height: 40)
                        .background(Theme.surface, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
                        .overlay {
                            RoundedRectangle(cornerRadius: 10, style: .continuous)
                                .strokeBorder(Theme.lineStrong, lineWidth: 0.5)
                        }
                        .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                    .accessibilityIdentifier("run.browser.open")
                    .accessibilityLabel("在 Safari 中打开")
                }
            }
            .padding(12)
        }
    }
}

// MARK: - Full-screen terminal

private struct FullScreenTerminal: View {
    @Environment(\.dismiss) private var dismiss

    let run: Run

    var body: some View {
        VStack(spacing: 0) {
            HStack(spacing: 10) {
                Button {
                    dismiss()
                } label: {
                    Image(systemName: "xmark")
                        .font(.system(size: 17, weight: .semibold))
                        .foregroundStyle(Theme.terminalText)
                        .frame(width: 40, height: 40)
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityIdentifier("run.terminal.close")
                .accessibilityLabel("关闭终端")

                VStack(alignment: .leading, spacing: 1) {
                    Text("全屏终端")
                        .font(Theme.mono(10.5))
                        .foregroundStyle(Theme.terminalHeaderText)
                        .accessibilityIdentifier("run.terminal.fullscreen")
                    Text(run.name)
                        .font(Theme.text(15, weight: .semibold))
                        .foregroundStyle(Theme.terminalText)
                }

                Spacer(minLength: 0)

                Text("\(run.terminalID) · 120×30")
                    .font(Theme.mono(10.5))
                    .foregroundStyle(Theme.terminalHeaderText)
            }
            .padding(.horizontal, 12)
            .frame(height: 52)
            .background(Theme.terminalBackground)

            Rectangle()
                .fill(Theme.terminalHeaderLine)
                .frame(height: 0.5)

            ScrollView {
                TerminalOutputText(run: run, large: true)
                    .frame(maxWidth: .infinity, alignment: .topLeading)
            }
        }
        .background(Theme.terminalBackground.ignoresSafeArea())
        .preferredColorScheme(.dark)
    }
}
