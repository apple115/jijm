import SwiftUI

struct RunsView: View {
    @Environment(AppModel.self) private var model

    @State private var showConnection = false

    private let groupOrder: [RunStatus] = [.running, .awaitingApproval, .completed, .unknown]

    private var isOnline: Bool { model.connection.isReady }

    var body: some View {
        VStack(spacing: 0) {
            header

            if !isOnline && !model.runs.isEmpty {
                offlineBanner
            }

            ScrollView {
                VStack(spacing: 0) {
                    if model.runs.isEmpty {
                        emptyState
                    } else {
                        ForEach(groupOrder, id: \.self) { status in
                            let runs = model.runs(in: status)
                            if !runs.isEmpty {
                                SectionHeader(
                                    title: status.label,
                                    identifier: "runs.group.\(status.rawValue)"
                                )
                                runCard(runs)
                            }
                        }
                    }
                }
                .padding(.bottom, 10)
            }
            // Pull to refresh re-checks the connection as well as the list, so
            // it works from the offline state too.
            .refreshable {
                await model.refresh()
            }
            // Keep the pull gesture available even when the empty state is
            // shorter than the viewport.
            .scrollBounceBehavior(.always, axes: .vertical)
            .accessibilityIdentifier("runs.scroll")
        }
        .background(Theme.background.ignoresSafeArea())
        .toolbar(.hidden, for: .navigationBar)
        .sheet(isPresented: $showConnection) {
            ConnectionView()
                .jijmNoticeBanner()
        }
    }

    /// Unpaired has no reconnect target: send the person to pairing instead of
    /// a retry that cannot succeed. A paired app just re-runs the connection.
    private func retryConnection() {
        if model.pairing == nil {
            showConnection = true
        } else {
            Task { await model.refresh() }
        }
    }

    private var header: some View {
        HStack(spacing: 8) {
            Text("运行")
                .font(Theme.text(15, weight: .semibold))
                .foregroundStyle(Theme.text)
                .accessibilityIdentifier("runs.title")

            Spacer()

            Button {
                retryConnection()
            } label: {
                HStack(spacing: 4) {
                    Image(systemName: "arrow.clockwise")
                        .font(.system(size: 11, weight: .semibold))
                    Text("刷新")
                        .font(Theme.text(12, weight: .medium))
                }
                .foregroundStyle(Theme.accent)
                .frame(minHeight: 44)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityIdentifier("runs.refresh")
            .accessibilityLabel("刷新运行列表")
            .accessibilityHint("也可以下拉刷新")
        }
        .padding(.horizontal, 16)
        .frame(height: 44)
    }

    /// Shown above a populated list when the Mac is unreachable. The rows stay
    /// readable from the last projection; the banner is the retry affordance.
    private var offlineBanner: some View {
        Button {
            retryConnection()
        } label: {
            HStack(spacing: 6) {
                Image(systemName: "wifi.slash")
                    .font(.system(size: 11))
                Text(offlineText)
                    .font(Theme.text(11.5))
                    .lineLimit(1)
                Spacer(minLength: 0)
                Text("重试")
                    .font(Theme.text(11, weight: .medium))
                    .foregroundStyle(Theme.accent)
            }
            .foregroundStyle(Theme.faint)
            .padding(.horizontal, 16)
            .frame(minHeight: 30)
            .background(Theme.contextBackground)
            .overlay(alignment: .bottom) { Hairline() }
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier("runs.offline")
        .accessibilityLabel(offlineText)
        .accessibilityHint("点按重新连接")
    }

    private var offlineText: String {
        switch model.connection {
        case .reconnecting(let attempt):
            return "未连接 · 正在重试（第 \(attempt) 次）"
        default:
            return model.pairing == nil ? "未连接 · 显示上次同步的运行" : "未连接 Mac · 显示上次同步的运行"
        }
    }

    private var emptyTitle: String {
        if isOnline { return "还没有运行" }
        return model.pairing == nil ? "还没有配对" : "未连接 Mac"
    }

    private var emptyDetail: String {
        if isOnline {
            return "在对话里启动任务后，运行会显示在这里。"
        }
        if model.pairing == nil {
            return "先与 Mac 上的 jijm 配对，运行会显示在这里。"
        }
        return "连接后这里会显示进行中的运行；也可以下拉刷新。"
    }

    private var emptyActionTitle: String {
        if isOnline { return "刷新" }
        return model.pairing == nil ? "配对连接" : "重新连接"
    }

    /// Both the connected-empty and offline-empty cases read as text plus a
    /// real action; the page is never a blank scroll view.
    private var emptyState: some View {
        VStack(spacing: 10) {
            Image(systemName: isOnline ? "play.rectangle" : "wifi.slash")
                .font(.system(size: 24, weight: .light))
                .foregroundStyle(Theme.faint)

            Text(emptyTitle)
                .font(Theme.text(15, weight: .medium))
                .foregroundStyle(Theme.text)

            Text(emptyDetail)
                .font(Theme.text(12.5))
                .foregroundStyle(Theme.muted)
                .multilineTextAlignment(.center)
                .fixedSize(horizontal: false, vertical: true)

            Button {
                retryConnection()
            } label: {
                Text(emptyActionTitle)
                    .font(Theme.text(13, weight: .medium))
                    .foregroundStyle(Theme.accent)
                    .padding(.horizontal, 16)
                    .frame(minHeight: 44)
                    .background(Theme.accentSoft, in: Capsule())
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityIdentifier("runs.empty.action")
            .accessibilityLabel(emptyActionTitle)
        }
        .frame(maxWidth: .infinity)
        .padding(.horizontal, 32)
        .padding(.top, 64)
        .accessibilityElement(children: .contain)
        .accessibilityIdentifier("runs.empty")
    }

    private func runCard(_ runs: [Run]) -> some View {
        PanelCard {
            VStack(spacing: 0) {
                ForEach(Array(runs.enumerated()), id: \.element.id) { index, run in
                    NavigationLink(value: AppRoute.run(runID: run.id, backTitle: "运行")) {
                        runRow(run)
                    }
                    .buttonStyle(.plain)
                    .accessibilityIdentifier("runs.row.\(run.accessibilitySlug)")

                    if index < runs.count - 1 {
                        Hairline()
                            .padding(.leading, 14)
                    }
                }
            }
        }
        .padding(.horizontal, 16)
    }

    private func runRow(_ run: Run) -> some View {
        HStack(alignment: .center, spacing: 11) {
            StatusDot(kind: run.status.dotKind)
                .padding(.top, 2)

            VStack(alignment: .leading, spacing: 3) {
                HStack(spacing: 7) {
                    Text(run.name)
                        .font(Theme.text(15, weight: .semibold))
                        .tracking(-0.15)
                        .foregroundStyle(Theme.text)
                        .lineLimit(1)

                    if run.status == .awaitingApproval {
                        ApprovalTag()
                    }

                    Spacer(minLength: 4)

                    Text(run.elapsed)
                        .font(Theme.text(12))
                        .foregroundStyle(Theme.faint)
                        .lineLimit(1)
                }

                HStack(spacing: 5) {
                    Text(run.project)
                        .font(Theme.mono(11))
                        .foregroundStyle(Theme.faint)
                        .lineLimit(1)

                    Text(run.subtitle)
                        .font(Theme.text(13))
                        .foregroundStyle(Theme.muted)
                        .lineLimit(1)
                }
            }
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 10)
        .frame(minHeight: 68)
        .contentShape(Rectangle())
        .accessibilityElement(children: .ignore)
        .accessibilityLabel("\(run.name)，\(run.project)，\(run.subtitle)，\(run.elapsed)，\(run.status.label)")
    }
}
