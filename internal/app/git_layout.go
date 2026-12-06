package app

import (
	"jijm/internal/model"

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
	ic := jui.IconChevronRight
	if open {
		ic = jui.IconChevronDown
	}
	ui.Icon(c, ic).FontSize(10).TextColor(color).Width(gitChevronWidth).Shrink(0)
}

// gitDayCaption is a group's one label: the day, in the section-caption
// step, on the page's paper and never inside a card.
func gitDayCaption(c *ui.Context, label string) {
	t := c.Theme()
	ui.Row(c).FillWidth().Height(gitDayCapHeight).Padding(0, gitLogRowInset).
		AlignItems(ui.End).Label("git day " + label).Children(func() {
		ui.Text(c, label).FontSize(textSize(textInterface, -2)).FontWeight(600).
			TextColor(jui.InkTertiaryColor(t)).SingleLine()
	})
}
