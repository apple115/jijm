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
	gitNavRatio        float32 = 0.40
	gitNavDefaultMax   float32 = 320
	gitNavMinWidth     float32 = 200
	gitNavMaxWidth     float32 = 420
	gitNavMinDetail    float32 = 220
	gitNavDividerWidth float32 = 6
)

// gitNavWidth keeps the navigation readable in the wide split without
// letting it squeeze the diff on large windows. A requested width comes
// from dragging the separator; zero uses the default share.
func gitNavWidth(inspector, requested float32) float32 {
	width := requested
	if width == 0 {
		width = min(inspector*gitNavRatio, gitNavDefaultMax)
	}
	limit := max(min(gitNavMaxWidth, inspector-gitNavMinDetail), gitNavMinWidth)
	return min(max(width, gitNavMinWidth), limit)
}

// gitDetailOpen reports whether the pane on the right of the navigation has
// content. The separator is drawn even when it is empty: the change list's
// header rule ends there, and it needs a vertical line to meet.
func (a *App) gitDetailOpen() bool {
	return a.git.selectedPath != "" || a.git.selectedCommit.Hash != "" || a.git.allChanges
}

// gitNavDivider is the draggable separator between the change list and the
// diff. Its line sits at the list's edge so the list header's horizontal
// rule meets it instead of dead-ending.
func (a *App) gitNavDivider(c *ui.Context, nav float32) {
	t := c.Theme()
	d := ui.Box(c).Label("git nav divider").Width(gitNavDividerWidth).Shrink(0).FillHeight().
		AlignItems(ui.Start).Cursor(ui.CursorResizeEW).Focusable().Tooltip("拖动调整变更列表宽度")
	dx, _, held := d.Dragged()
	if held {
		d.Focus()
		if dx != 0 {
			a.git.navWidth = gitNavWidth(a.inspectorWidth(c), nav+dx)
		}
	}
	color := t.Border
	if held || d.Hovered() {
		color = t.Accent
	}
	d.Background(raisedSurface(t)).Children(func() {
		hairline(c, color, true)
	})
}

func (a *App) gitWideBody(c *ui.Context) {
	t := c.Theme()
	a.gitErrorText(c)
	detailOpen := a.gitDetailOpen()
	navWidth := gitNavWidth(a.inspectorWidth(c), a.git.navWidth)
	ui.Row(c).Grow(1).FillWidth().MinHeight(0).Label("git wide workspace").Children(func() {
		ui.Column(c).Width(navWidth).Shrink(0).FillHeight().MinHeight(0).
			Label("git navigation").Padding(8, 10, 0, 10).Children(func() {
			ui.Row(c).Gap(2).Height(28).Padding(0, 0, 4, 0).AlignItems(ui.Center).Children(func() {
				changes := gitNavButton(c, iconFile, "git changes", "变更", !a.git.historyTab)
				if changes.Clicked() {
					a.git.historyTab = false
				}
				history := gitNavButton(c, iconGit, "git history", "历史", a.git.historyTab)
				if history.Clicked() {
					a.git.historyTab = true
				}
				ui.Spacer(c)
			})
			if a.git.historyTab {
				a.gitLogView(c)
			} else {
				a.gitChangesView(c, true)
			}
		})
		a.gitNavDivider(c, navWidth)
		ui.Column(c).Grow(1).MinWidth(0).FillHeight().Label("git detail").Children(func() {
			if detailOpen {
				a.gitDiffView(c)
			} else {
				ui.Column(c).Grow(1).FillWidth().Center().Gap(6).Padding(0, 24).Children(func() {
					ui.Icon(c, iconGit).FontSize(26).TextColor(t.TextMuted).
						Label("git detail empty").Tooltip("选择变更或提交查看 diff")
					ui.Text(c, "选择变更或提交").FontSize(13).TextColor(t.Text).
						Tooltip("选择变更或提交查看 diff")
					ui.Text(c, "在左侧选择一项查看 diff").FontSize(12).TextColor(t.TextMuted)
				})
			}
		})
	})
}

// gitNavButton is one of the navigation's two views: a 26 DIP icon button,
// soft while its view shows.
func gitNavButton(c *ui.Context, ic *ui.SVG, label, tip string, selected bool) ui.Element {
	t := c.Theme()
	color := t.TextMuted
	if selected {
		color = t.Text
	}
	b := ui.ButtonBase(c).Width(26).Height(26).Radius(6).Label(label).Tooltip(tip).
		Children(func() { ui.Icon(c, ic).FontSize(12).TextColor(color) })
	switch {
	case selected:
		b.Background(t.Surface)
	case b.Hovered():
		b.Background(t.SurfaceHover)
	}
	return b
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
