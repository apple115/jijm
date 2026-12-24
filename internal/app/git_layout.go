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

const gitDayCapHeight float32 = 26

const gitChevronWidth float32 = 12

const gitLogRowGap float32 = 6

const gitLogRowInset float32 = 6

const gitChevronLead = gitLogRowInset + gitChevronWidth + gitLogRowGap

func gitChevron(open bool, color s.Color) {
	ic := jui.IconChevronRight
	if open {
		ic = jui.IconChevronDown
	}
	ui.Icon(ic).Style(s.FontSize(10), s.TextColor(color), s.Width(gitChevronWidth), s.NoShrink(true))
}

func gitDayCaption(label string) {
	c := ui.Current()
	t := c.Theme()
	ui.Row().Style(s.Width(s.Fill), s.Height(gitDayCapHeight), s.Padding(0, gitLogRowInset), s.Align(s.End)).Label("git day " + label).Children(func() {
		ui.Text(label).Style(s.FontSize(textSize(textInterface, -2)), s.FontWeight(600), s.TextColor(jui.InkTertiaryColor(t)), s.SingleLine(true))
	})
}
