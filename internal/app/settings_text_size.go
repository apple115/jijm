package app

import "github.com/egoist/mygo/ui"

var settingsTextSizeLabels = [...]string{"小", "标准", "大", "特大"}

// applySettingsTextSize saves one category's preset. The next frame's
// applyTheme installs it, which also reapplies the terminal font size.
func (a *App) applySettingsTextSize(category textCategory, preset textSizePreset) {
	offset := textSizePresetOffset(preset)
	if a.cfg.Sizes.offset(category) == offset {
		return
	}
	a.cfg.Sizes.setOffset(category, offset)
	queueSettings(func(s *settingsState) { s.Sizes.setOffset(category, offset) })
}

func (a *App) settingsTextSizes(c *ui.Context) {
	ui.Column(c).FillWidth().Gap(16).Label("text size settings").Children(func() {
		settingsGroupHeading(c, "文字大小")
		a.settingsTextSizeRow(c, textInterface, "界面", "interface")
		a.settingsTextSizeRow(c, textBody, "正文", "body")
		a.settingsTextSizeRow(c, textCode, "代码", "code")
		a.settingsTextSizeRow(c, textTerminal, "终端", "terminal")
	})
}

func (a *App) settingsTextSizeRow(c *ui.Context, category textCategory, title, label string) {
	t := c.Theme()
	selected := textSizePresetForOffset(a.cfg.Sizes.offset(category))
	a.settingsFormRow(c, label+" text size", title, func() {
		ui.Row(c).FillWidth().Gap(3).AlignItems(ui.Center).Children(func() {
			for preset, name := range settingsTextSizeLabels {
				p := textSizePreset(preset)
				b := ui.ButtonBase(c).Label(label+" text size "+name).
					Height(26).Padding(0, 9).Radius(5).
					BorderWidth(0.5).BorderColor(t.Border)
				color := t.TextMuted
				if p == selected {
					color = t.Text
					b.Background(t.Surface)
				} else if b.Hovered() {
					b.Background(t.SurfaceHover)
				}
				b.Children(func() {
					ui.Text(c, name).FontSize(textSize(textInterface, 0)).TextColor(color)
				})
				if b.Clicked() {
					a.applySettingsTextSize(category, p)
				}
			}
		})
		// The sample uses the setting it describes, at the size it will
		// render, so a choice can be judged before leaving settings.
		ui.Text(c, textSizeSample(category)).Font(textSizeSampleFamily(a, category)).
			FontSize(textSize(category, 0)).TextColor(t.TextMuted).SingleLine().
			Label(label + " text size sample")
	})
}

func textSizeSample(category textCategory) string {
	switch category {
	case textInterface:
		return "界面 Aa 0123"
	case textBody:
		return "正文预览：让聊天成为主角"
	case textCode:
		return "func main() { return 42 }"
	default:
		return "$ jijm --text-size"
	}
}

func textSizeSampleFamily(a *App, category textCategory) string {
	switch category {
	case textInterface:
		return a.fontFamily(fontInterface)
	case textBody:
		return a.fontFamily(fontBody)
	case textCode:
		return "monospace"
	default:
		return a.fontFamily(fontTerminal)
	}
}
