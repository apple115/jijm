import SwiftUI

/// v1 shows the terminal projection only: there is no change or browser data
/// over the mobile protocol, so no dead segments are offered (spec §10.3).
struct RunView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss

    let runID: String
    let backTitle: String

    @State private var showFullTerminal = false
    @State private var showInterruptConfirm = false
    @State private var followTerminal = true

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
        .confirmationDialog(
            "中断这次运行？",
            isPresented: $showInterruptConfirm,
            titleVisibility: .visible
        ) {
            Button("中断运行", role: .destructive) {
                Task { await model.interrupt(runID: runID) }
            }
            Button("取消", role: .cancel) {}
        } message: {
            Text("运行中的 worker 会被要求停止。")
        }
        .task {
            await model.watchTerminal(runID: runID)
        }
        .onDisappear {
            Task { await model.unwatchTerminal() }
        }
    }

    private func content(_ run: Run) -> some View {
        VStack(alignment: .leading, spacing: 12) {
            statusRow(run)
            metaCard(run)
            TerminalCard(run: run, followTail: $followTerminal)

            Spacer(minLength: 12)

            HStack(spacing: 10) {
                Button {
                    showInterruptConfirm = true
                } label: {
                    HStack(spacing: 7) {
                        Image(systemName: "stop.circle")
                            .font(.system(size: 15))
                        Text("中断运行")
                            .font(Theme.text(14, weight: .medium))
                    }
                    .foregroundStyle(canInterrupt(run) ? Theme.danger : Theme.faint)
                    .frame(maxWidth: .infinity)
                    .frame(height: 44)
                    .background(Theme.surface, in: RoundedRectangle(cornerRadius: 11, style: .continuous))
                    .overlay {
                        RoundedRectangle(cornerRadius: 11, style: .continuous)
                            .strokeBorder(Theme.lineStrong, lineWidth: 0.5)
                    }
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .disabled(!canInterrupt(run))
                .accessibilityIdentifier("run.interrupt")
                .accessibilityLabel("中断运行")

                Button {
                    showFullTerminal = true
                } label: {
                    HStack(spacing: 7) {
                        Image(systemName: "terminal")
                            .font(.system(size: 16))
                        Text("全屏终端")
                            .font(Theme.text(14, weight: .semibold))
                    }
                    .foregroundStyle(.white)
                    .frame(maxWidth: .infinity)
                    .frame(height: 44)
                    .background(Theme.accent, in: RoundedRectangle(cornerRadius: 11, style: .continuous))
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityIdentifier("run.openTerminal")
                .accessibilityLabel("打开全屏终端")
            }
        }
        .padding(.horizontal, 16)
        .padding(.top, 14)
        .padding(.bottom, 14)
    }

    private func canInterrupt(_ run: Run) -> Bool {
        (run.status == .running || run.status == .awaitingApproval) && model.connection.isReady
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
        case .unknown: return Theme.muted
        }
    }

    private func statusSoftColor(_ run: Run) -> Color {
        switch run.status {
        case .running: return Theme.accentSoft
        case .awaitingApproval: return Theme.warnSoft
        case .completed: return Theme.okSoft
        case .unknown: return Theme.raise
        }
    }

    private func metaCard(_ run: Run) -> some View {
        PanelCard {
            VStack(spacing: 0) {
                HStack(spacing: 0) {
                    metaCell("机器", run.machine.isEmpty ? "—" : run.machine, identifier: "run.meta.machine")
                    Rectangle()
                        .fill(Theme.line)
                        .frame(width: 0.5, height: 54)
                    metaCell("终端", run.terminalID, mono: true, identifier: "run.meta.terminal")
                }

                Hairline()

                HStack(spacing: 0) {
                    metaCell("分支", run.branch.isEmpty ? "—" : run.branch, mono: true, identifier: "run.meta.branch")
                    Rectangle()
                        .fill(Theme.line)
                        .frame(width: 0.5, height: 54)
                    metaCell("项目", run.project.isEmpty ? "—" : run.project, identifier: "run.meta.project")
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
}

// MARK: - Full-screen terminal

private struct FullScreenTerminal: View {
    @Environment(\.dismiss) private var dismiss

    let run: Run

    @State private var followTail = true
    private let bottomID = "terminal.fullscreen.bottom"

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
                    Text("全屏终端 · 只读")
                        .font(Theme.mono(10.5))
                        .foregroundStyle(Theme.terminalHeaderText)
                        .accessibilityIdentifier("run.terminal.fullscreen")
                    Text(run.name)
                        .font(Theme.text(15, weight: .semibold))
                        .foregroundStyle(Theme.terminalText)
                }

                Spacer(minLength: 0)

                Text(run.terminalID)
                    .font(Theme.mono(10.5))
                    .foregroundStyle(Theme.terminalHeaderText)
            }
            .padding(.horizontal, 12)
            .frame(height: 52)
            .background(Theme.terminalBackground)

            Rectangle()
                .fill(Theme.terminalHeaderLine)
                .frame(height: 0.5)

            ScrollViewReader { proxy in
                ScrollView {
                    VStack(spacing: 0) {
                        TerminalOutputText(run: run, large: true)
                            .frame(maxWidth: .infinity, alignment: .topLeading)
                        Color.clear
                            .frame(height: 1)
                            .id(bottomID)
                    }
                }
                .simultaneousGesture(
                    DragGesture(minimumDistance: 8).onChanged { value in
                        if value.translation.height < -12 {
                            followTail = false
                        } else if value.translation.height > 12 {
                            followTail = true
                        }
                    }
                )
                .onChange(of: run.terminalText) { _, _ in
                    guard followTail else { return }
                    proxy.scrollTo(bottomID, anchor: .bottom)
                }
                .onAppear {
                    proxy.scrollTo(bottomID, anchor: .bottom)
                }
            }
        }
        .background(Theme.terminalBackground.ignoresSafeArea())
        .preferredColorScheme(.dark)
    }
}
