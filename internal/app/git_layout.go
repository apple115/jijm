package app

import (
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"jijm/internal/model"
)

func gitAuthor(commit model.Commit) string {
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

// gitLogRowGap is the air between the disclosure cell, the graph, the hash
// and the subject. The connector rows repeat it so their glyphs sit under
// the row's own graph cell.
const gitLogRowGap float32 = 6

// gitLogRowInset is the row's own left inset: one step of paper in, so a
// hovered or open row reads as a card laid on the page rather than a band
// across it.
const gitLogRowInset float32 = 6

// gitChevronLead is the x where a connector line's glyphs start: the row's
// inset, the disclosure cell and the row's gap, in that order.
const gitChevronLead = gitLogRowInset + gitChevronWidth + gitLogRowGap

// gitChevron is the disclosure mark of a row with an inline patch: right
// while closed, down while open.
func gitChevron(c *ui.Context, open bool, color ui.Color) {
	ic := iconChevronRight
	if open {
		ic = iconChevronDown
	}
	ui.Icon(c, ic).FontSize(10).TextColor(color).Width(gitChevronWidth).Shrink(0)
}

// gitHistoryList is the history page: one 36 DIP row per commit, the tree
// drawn in its gutter (git_graph.go), a day's caption above the first commit
// of each day, and the selected commit's patch opening under its own row.
// Only the rows in view are built.
func (a *App) gitHistoryList(c *ui.Context) {
	t := c.Theme()
	now := time.Now()
	commits := a.git.data.Log.Commits
	rows := gitGraphLayout(commits)
	graphWidth := gitGraphWidth(rows)
	count := len(commits)
	ui.List(c.Key("git-log"), &a.git.logList, count, func(i int) {
		top, bottom := float32(0), float32(0)
		if i == 0 {
			top = 6
		}
		if i == count-1 {
			bottom = 4
		}
		commit := commits[i]
		ui.Column(c).FillWidth().Padding(top, 10, bottom, 10).Children(func() {
			open := commit.Hash == a.git.selectedCommit.Hash
			// A day's caption groups the page without cutting a lane: the
			// lanes above stop at it and resume under it, as a new page of
			// the same list.
			if day := commitDayLabel(commit.Time, now); day != "" &&
				(i == 0 || day != commitDayLabel(commits[i-1].Time, now)) {
				gitDayCaption(c, day)
			}
			kind := gitNodePlain
			switch {
			case i == 0:
				kind = gitNodeHead
			case len(strings.Fields(commit.Parents)) > 1:
				kind = gitNodeMerge
			}
			hovered := false
			row := ui.ButtonBase(c).FillWidth().Height(gitLogRowHeight).Gap(gitLogRowGap).
				Padding(0, gitLogRowInset).Radius(6).AlignItems(ui.Center).
				Label("commit " + commit.Hash).
				Tooltip(commit.Hash + "\n" + commitTimeTip(commit) + "\n" + commit.Parents).Children(func() {
				gitChevron(c, open, inkTertiaryColor(t))
				gitGraphCell(c, rows[i], graphWidth, gitLogRowHeight, kind, &hovered)
				ui.Text(c, commit.Short).Font("monospace").FontSize(textSize(textCode, -1)).SingleLine().
					TextColor(inkTertiaryColor(t)).Shrink(0)
				ui.Text(c, commit.Subject).FontSize(textSize(textInterface, 0)).SingleLine().Grow(1).MinWidth(0).
					TextColor(t.Text).Tooltip(commit.Subject)
				ui.Text(c, relativeTime(commit.Time, now)).Font("monospace").
					FontSize(textSize(textCode, -1)).SingleLine().TextColor(inkTertiaryColor(t)).Shrink(0)
			})
			switch {
			case open:
				row.Background(t.SurfacePressed)
			case row.Hovered():
				hovered = true
				row.Background(t.SurfaceHover)
			}
			if row.Clicked() {
				a.selectGitCommit(commit)
			}
			if open && !a.git.split {
				a.gitCommitInlinePatch(c, commit)
			}
		})
	}).Grow(1).MinHeight(0).FillWidth().Label("git commit list")
}

// gitDayCaption is a group's one label: the day, in the section-caption
// step, on the page's paper and never inside a card.
func gitDayCaption(c *ui.Context, label string) {
	t := c.Theme()
	ui.Row(c).FillWidth().Height(gitDayCapHeight).Padding(0, gitLogRowInset).
		AlignItems(ui.End).Label("git day " + label).Children(func() {
		ui.Text(c, label).FontSize(textSize(textInterface, -2)).FontWeight(600).
			TextColor(inkTertiaryColor(t)).SingleLine()
	})
}

// gitCommitInlinePatch is one commit's patch, opened under its log row. The
// band names the author and the absolute time the log row shows only as an
// age; the sections follow on the same quiet surface as a file's patch.
func (a *App) gitCommitInlinePatch(c *ui.Context, commit model.Commit) {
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
