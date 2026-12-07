package app

import (
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var settingsTextSizeLabels = [...]string{"Small", "Standard", "Large", "Extra large"}

// applySettingsTextSize saves one category's preset. The next frame's
// applyTheme installs it, which also reapplies the terminal font size.
func (a *App) applySettingsTextSize(category textCategory, preset textSizePreset) {
	offset := textSizePresetOffset(preset)
	if a.cfg.Sizes.offset(category) == offset {
		return
	}
	a.cfg.Sizes.setOffset(category, offset)
	queueSettings(func(s *settingsState) { s.Sizes.setOffset(category, offset) })
	a.publishUI()
}

func (a *App) settingsTextSizes() {
	ui.Column().Style(style.Width(style.Fill), style.Gap(16)).Label("text size settings").Children(func() {
		a.settingsTextSizeRow(textInterface, "Interface", "interface")
		a.settingsTextSizeRow(textBody, "Body", "body")
		a.settingsTextSizeRow(textCode, "Code", "code")
		a.settingsTextSizeRow(textTerminal, "Terminal", "terminal")
	})
}

func (a *App) settingsTextSizeRow(category textCategory, title, label string) {
	family := sel(a, func() string { return textSizeSampleFamily(a, category) })
	size := sel(a, func() float32 { return textSizeWith(a.cfg.Sizes, category, 0) })
	a.settingsFormRow(label+" text size", title, func() {
		ui.Row().Style(style.Width(style.Fill), style.Gap(3), style.Align(style.Center)).Children(func() {
			ui.Spacer()
			for preset, name := range settingsTextSizeLabels {
				p := textSizePreset(preset)
				active := sel(a, func() bool { return textSizePresetForOffset(a.cfg.Sizes.offset(category)) == p })
				b := ui.ButtonBase().Label(label+" text size "+name).
					Style(style.Height(26), style.Padding(0, 9), style.Radius(5), style.BorderWidth(0.5), style.BorderColor(style.Palette.
						Border), style.Hover(style.Background(style.Palette.SurfaceHover)), style.Dynamic(func() style.Attr {
						if active.Get() {
							return style.Background(style.Palette.Surface)
						}
						return style.Attr{}
					}))
				b.Children(func() {
					ui.Text(name).Style(style.FontSize(textSize(textInterface, 0)), style.TextColor(func() style.Color {
						if active.Get() {
							return style.Palette.Text
						}
						return style.Palette.TextMuted
					}))
				})
				b.OnClick(func() {
					a.applySettingsTextSize(category, p)
				})
			}
		})
		// The sample uses the setting it describes, at the size it will
		// render, so a choice can be judged before leaving settings.
		ui.Text(textSizeSample(category)).Style(style.Font(family), style.FontSize(size), style.TextColor(style.Palette.
			TextMuted), style.SingleLine(true)).
			Label(label + " text size sample")
	})
}

func textSizeSample(category textCategory) string {
	switch category {
	case textInterface:
		return "Interface Aa 0123"
	case textBody:
		return "Body preview: let the conversation lead"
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
