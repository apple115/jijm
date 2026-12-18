package app

import (
	"jijm/internal/model"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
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

// gitDayCapHeight is a day's caption row.
const gitDayCapHeight float32 = 26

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
func gitChevron(open bool, color s.Color) {
	ic := jui.IconChevronRight
	if open {
		ic = jui.IconChevronDown
	}
	ui.Icon(ic).Style(s.FontSize(10), s.TextColor(color), s.Width(gitChevronWidth), s.NoShrink(true))
}

// gitDayCaption is a group's one label: the day, in the section-caption
// step, on the page's paper and never inside a card.
func gitDayCaption(label string) {
	c := ui.Current()
	t := c.Theme()
	ui.Row().Style(s.Width(s.Fill), s.Height(gitDayCapHeight), s.Padding(0, gitLogRowInset), s.Align(s.End)).Label("git day " + label).Children(func() {
		ui.Text(label).Style(s.FontSize(textSize(textInterface, -2)), s.FontWeight(600), s.TextColor(jui.InkTertiaryColor(t)), s.SingleLine(true))
	})
}
