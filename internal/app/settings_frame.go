package app

import (
	"github.com/egoist/mygo/ui"
)

const (
	settingsFormLabelBase float32 = 116
	settingsFormMaxWidth  float32 = 760
)

func (a *App) settingsFormLabelWidth(c *ui.Context) float32 {
	width, _ := c.Size()
	if float32(width)-a.sidebarWidth-1 < 520 {
		return 88
	}
	return settingsFormLabelBase
}

func settingsSectionHeader(c *ui.Context, title, description string) {
	t := c.Theme()
	ui.Column(c).FillWidth().Gap(6).Children(func() {
		ui.Text(c, title).FontSize(textSize(textInterface, 4)).FontWeight(600).TextColor(t.Text)
		ui.Text(c, description).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
	})
}

func settingsGroupHeading(c *ui.Context, text string) {
	t := c.Theme()
	ui.Text(c, text).FontSize(textSize(textInterface, 1)).FontWeight(600).TextColor(t.Text).
		Padding(0, 0, 2, 0)
}

func (a *App) settingsFormRow(c *ui.Context, id, label string, control func()) {
	t := c.Theme()
	row := ui.Row(c).FillWidth().Gap(16).AlignItems(ui.Center).MinHeight(32).Children(func() {
		ui.Text(c, label).Label(id + " label").FontSize(textSize(textInterface, 0)).
			TextColor(t.TextMuted).Width(a.settingsFormLabelWidth(c)).Shrink(0).SingleLine()
		ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(control)
	})
	row.Label(id)
}

func settingsFormHelp(c *ui.Context, text string) {
	ui.Text(c, text).FontSize(textSize(textInterface, -1)).TextColor(c.Theme().TextMuted).FillWidth()
}

func (a *App) settingsAbout(c *ui.Context) {
	version := a.runningVersion()
	st := &a.updateCheck
	a.settingsFormRow(c, "settings version "+version, "版本", func() {
		ui.Text(c, version).FontSize(textSize(textInterface, 1)).TextColor(c.Theme().Text).
			SingleLine().Label("settings version " + version)
	})
	a.settingsFormRow(c, "settings update", "更新", func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
			btn := actionButton(c, actionNeutral, "检查更新", "check for updates",
				"检查更新 · 当前版本 "+version, st.checking || st.installing || st.installed, func() { a.checkUpdates(st) })
			btn.BorderWidth(0.5).BorderColor(c.Theme().Border)
		})
		a.updateStatusRow(c, st, version)
	})
}
