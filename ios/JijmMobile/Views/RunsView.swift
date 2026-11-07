import SwiftUI

struct RunsView: View {
    @Environment(AppModel.self) private var model

    private let groupOrder: [RunStatus] = [.running, .awaitingApproval, .completed, .unknown]

    var body: some View {
        VStack(spacing: 0) {
            header

            ScrollView {
                VStack(spacing: 0) {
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
                .padding(.bottom, 10)
            }
        }
        .background(Theme.background.ignoresSafeArea())
        .toolbar(.hidden, for: .navigationBar)
    }

    private var header: some View {
        HStack {
            Text("运行")
                .font(Theme.text(30, weight: .bold))
                .tracking(-0.6)
                .foregroundStyle(Theme.text)
                .accessibilityIdentifier("runs.title")
            Spacer()
        }
        .padding(.horizontal, 16)
        .frame(height: 52)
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
