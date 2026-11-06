package app

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"jijm/internal/git"
)

func gitAuthor(commit git.Commit) string {
	if commit.Email == "" {
		return commit.Author
	}
	if commit.Author == "" {
		return commit.Email
	}
	return commit.Author + " <" + commit.Email + ">"
}

const (
	gitNavRatio    float32 = 0.46
	gitNavMaxWidth float32 = 340
)

// gitNavWidth keeps the navigation readable in the wide split without
// letting it squeeze the diff on large windows.
func gitNavWidth(inspector float32) float32 {
	return min(inspector*gitNavRatio, gitNavMaxWidth)
}

// gitDetailOpen reports whether the pane on the right of the navigation has
// content. The separator is drawn only then, so the empty state does not end
// in a dangling vertical line.
func (a *App) gitDetailOpen() bool {
	return a.git.selectedPath != "" || a.git.selectedCommit.Hash != "" || a.git.allChanges
}

func (a *App) gitWideBody(c *ui.Context) {
	t := c.Theme()
	a.gitErrorText(c)
	detailOpen := a.gitDetailOpen()
	border := float32(0)
	if detailOpen {
		border = 0.5
	}
	ui.Row(c).Grow(1).FillWidth().MinHeight(0).Label("git wide workspace").Children(func() {
		ui.Column(c).Width(gitNavWidth(a.inspectorWidth(c))).Shrink(0).FillHeight().MinHeight(0).
			BorderWidth(0, border, 0, 0).BorderColor(t.Border).Label("git navigation").Children(func() {
			ui.Row(c).Gap(4).Padding(6, 8).Children(func() {
				changes := ui.ButtonBase(c).Label("git changes").Tooltip("变更").Padding(5).Children(func() { ui.Icon(c, iconFile).FontSize(12) })
				if !a.git.historyTab {
					changes.Background(t.SurfaceHover)
				}
				if changes.Clicked() {
					a.git.historyTab = false
				}
				history := ui.ButtonBase(c).Label("git history").Tooltip("历史").Padding(5).Children(func() { ui.Icon(c, iconGit).FontSize(12) })
				if a.git.historyTab {
					history.Background(t.SurfaceHover)
				}
				if history.Clicked() {
					a.git.historyTab = true
				}
				ui.Spacer(c)
			})
			if a.git.historyTab {
				a.gitLogView(c)
			} else {
				a.gitChangesView(c)
				a.gitStatView(c)
			}
		})
		ui.Column(c).Grow(1).MinWidth(0).FillHeight().Label("git detail").Children(func() {
			if detailOpen {
				a.gitDiffView(c)
			} else {
				ui.Column(c).Grow(1).FillWidth().Center().Children(func() {
					ui.Icon(c, iconGit).FontSize(26).TextColor(t.TextMuted).
						Label("git detail empty").Tooltip("选择变更或提交查看 diff")
				})
			}
		})
	})
}

// The graph cells are emitted by Git, including merge/fork connector rows.
// No relation is inferred from the visible page or its order.
func (a *App) gitHistoryRows(c *ui.Context) {
	t := c.Theme()
	now := time.Now()
	graphWidth := float32(0)
	for _, commit := range a.git.data.Log.Commits {
		graphWidth = max(graphWidth, float32(len(commit.Graph))*7.3)
		for _, line := range strings.Split(commit.GraphAfter, "\n") {
			graphWidth = max(graphWidth, float32(len(line))*7.3)
		}
	}
	ui.Scroll(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
		ui.Column(c).FillWidth().Padding(0, 8).Children(func() {
			for _, commit := range a.git.data.Log.Commits {
				// The row and Git's own connector lines must share one line
				// height; a taller row leaves gaps the pipe glyphs cannot bridge.
				row := ui.ButtonBase(c).FillWidth().Gap(5).Padding(0).Label("commit " + commit.Hash).
					Tooltip(commit.Hash + "\n" + commitTimeTip(commit) + "\n" + commit.Parents).Children(func() {
					ui.Text(c, commit.Graph).Font("monospace").FontSize(12).SingleLine().Width(graphWidth).Shrink(0).TextColor(t.Text)
					ui.Text(c, commit.Short).Font("monospace").FontSize(12).SingleLine().TextColor(t.TextMuted).Shrink(0)
					ui.Text(c, commit.Subject).FontSize(12).SingleLine().Grow(1).MinWidth(0).Tooltip(commit.Subject)
					ui.Text(c, commit.Author).FontSize(12).SingleLine().MaxWidth(64).TextColor(t.TextMuted).Tooltip(gitAuthor(commit))
					ui.Text(c, relativeTime(commit.Time, now)).FontSize(12).SingleLine().TextColor(t.TextMuted).Shrink(0)
				})
				if commit.Hash == a.git.selectedCommit.Hash {
					row.Background(t.SurfaceHover)
				}
				if row.Clicked() {
					a.selectGitCommit(commit)
				}
				for _, line := range strings.Split(strings.TrimSuffix(commit.GraphAfter, "\n"), "\n") {
					if line != "" {
						ui.Text(c, line).Font("monospace").FontSize(12).SingleLine().TextColor(t.Text)
					}
				}
			}
		})
	})
}
