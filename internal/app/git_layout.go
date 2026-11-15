package app

import (
	"strconv"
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

// gitNavButton is one view of the panel's tab bar: its icon, its name, and
// for the change list how many entries it holds. The panel has one column at
// every width, so the two views are tabs above the page, not panes beside it.
func gitNavButton(c *ui.Context, ic *ui.SVG, label, text string, count int, selected bool) bool {
	t := c.Theme()
	color := t.TextMuted
	if selected {
		color = t.Text
	}
	b := ui.ButtonBase(c).Height(26).Padding(0, 9).Radius(6).Gap(5).Label(label).Tooltip(text).
		Children(func() {
			ui.Icon(c, ic).FontSize(11).TextColor(color)
			ui.Text(c, text).FontSize(textSize(textInterface, 0)).TextColor(color).SingleLine()
			if count > 0 {
				ui.Text(c, strconv.Itoa(count)).Font("monospace").FontSize(textSize(textCode, -1)).
					TextColor(color.Alpha(0.6)).SingleLine()
			}
		})
	switch {
	case selected:
		b.Background(t.Surface)
	case b.Hovered():
		b.Background(t.SurfaceHover)
	}
	return b.Clicked()
}

// gitChevronWidth is the disclosure cell every row reserves, so the text
// after it starts at one x. The history's GraphAfter connector lines pad by
// the same cell plus the row's gap, keeping Git's graph glyphs aligned
// under the commit's own graph cell.
const gitChevronWidth float32 = 12

// gitChevron is the disclosure mark of a row with an inline patch: right
// while closed, down while open.
func gitChevron(c *ui.Context, open bool, color ui.Color) {
	ic := iconChevronRight
	if open {
		ic = iconChevronDown
	}
	ui.Icon(c, ic).FontSize(10).TextColor(color).Width(gitChevronWidth).Shrink(0)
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
	// The page above already scrolls: the commits and their patches are one
	// full-width column, each patch opening under its own row.
	ui.Column(c).FillWidth().Children(func() {
		for _, commit := range a.git.data.Log.Commits {
			// The row and Git's own connector lines must share one line
			// height; a taller row leaves gaps the pipe glyphs cannot bridge.
			open := commit.Hash == a.git.selectedCommit.Hash
			row := ui.ButtonBase(c).FillWidth().Gap(5).Padding(0).Label("commit " + commit.Hash).
				Tooltip(commit.Hash + "\n" + commitTimeTip(commit) + "\n" + commit.Parents).Children(func() {
				if a.remoteGitReadOnly() {
					// No commit-diff RPC: the row is a reading row, not a
					// disclosure.
					ui.Box(c).Width(gitChevronWidth).Shrink(0)
				} else {
					gitChevron(c, open, t.TextMuted)
				}
				ui.Text(c, commit.Graph).Font("monospace").FontSize(textSize(textCode, 0)).SingleLine().Width(graphWidth).Shrink(0).TextColor(t.Text)
				ui.Text(c, commit.Short).Font("monospace").FontSize(textSize(textCode, 0)).SingleLine().TextColor(t.TextMuted).Shrink(0)
				ui.Text(c, commit.Subject).FontSize(textSize(textInterface, 0)).SingleLine().Grow(1).MinWidth(0).Tooltip(commit.Subject)
				ui.Text(c, commit.Author).FontSize(textSize(textInterface, 0)).SingleLine().MaxWidth(64).TextColor(t.TextMuted).Tooltip(gitAuthor(commit))
				ui.Text(c, relativeTime(commit.Time, now)).FontSize(textSize(textInterface, 0)).SingleLine().TextColor(t.TextMuted).Shrink(0)
			})
			if open {
				row.Background(t.SurfaceHover)
			}
			if row.Clicked() && !a.remoteGitReadOnly() {
				// A remote log is a list: the host has no commit-diff RPC.
				a.selectGitCommit(commit)
			}
			for _, line := range strings.Split(strings.TrimSuffix(commit.GraphAfter, "\n"), "\n") {
				if line != "" {
					// The disclosure cell is reserved here too, so the
					// connector glyphs sit under the row's graph glyphs.
					ui.Row(c).FillWidth().Children(func() {
						ui.Box(c).Width(gitChevronWidth + 5).Shrink(0)
						ui.Text(c, line).Font("monospace").FontSize(textSize(textCode, 0)).SingleLine().TextColor(t.Text)
					})
				}
			}
			if open {
				a.gitCommitInlinePatch(c, commit)
			}
		}
	})
}

// gitCommitInlinePatch is one commit's patch, opened under its log row. The
// band names the author and the absolute time the log row shows only as an
// age; the sections follow on the same quiet surface as a file's patch.
func (a *App) gitCommitInlinePatch(c *ui.Context, commit git.Commit) {
	t := c.Theme()
	ui.Column(c).FillWidth().Background(gitSubsurface(t)).
		BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).
		Label("git commit diff " + commit.Hash).Children(func() {
		ui.Row(c).FillWidth().Height(26).Padding(0, 12).Gap(8).AlignItems(ui.Center).
			BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).Children(func() {
			ui.Text(c, gitAuthor(commit)).FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted).
				SingleLine().MinWidth(0).Grow(1).Tooltip(commitTimeTip(commit))
			if commit.Time > 0 {
				ui.Text(c, time.Unix(commit.Time, 0).Format("2006-01-02 15:04")).
					Font("monospace").FontSize(textSize(textCode, -1)).TextColor(t.TextMuted).SingleLine().Shrink(0)
			}
			if commit.Refs != "" {
				ui.Text(c, commit.Refs).FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted).
					SingleLine().MaxWidth(200)
			}
		})
		a.gitPatchSections(c, "")
	})
}
