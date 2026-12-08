package app

import (
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/i18n"
)

var settingsTextSizeLabels = [...]string{"Small", "Standard", "Large", "Extra large"}

func settingsTextSizeDisplay(preset int) string {
	switch preset {
	case 0:
		return i18n.T("Small", "小")
	case 1:
		return i18n.T("Standard", "标准")
	case 2:
		return i18n.T("Large", "大")
	default:
		return i18n.T("Extra large", "特大")
	}
}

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
	ui.Column().Style(style.Width(style.Fill), style.Gap(0)).Label("text size settings").Children(func() {
		a.settingsTextSizeRow(textInterface, i18n.T("Interface", "界面"), "interface")
		a.settingsTextSizeRow(textBody, i18n.T("Body", "正文"), "body")
		a.settingsTextSizeRow(textCode, i18n.T("Code", "代码"), "code")
		a.settingsTextSizeRow(textTerminal, i18n.T("Terminal", "终端"), "terminal")
	})
}

func (a *App) settingsTextSizeRow(category textCategory, title, label string) {
	family := sel(a, func() string { return textSizeSampleFamily(a, category) })
	size := sel(a, func() float32 { return textSizeWith(a.cfg.Sizes, category, 0) })
	t := ui.Current().Theme()
	a.settingsFormRow(label+" text size", title, func() {
		ui.Row().Style(style.Width(style.Fill), style.Gap(12), style.Align(style.Center)).Children(func() {
			// The sample uses the setting it describes on the same line, keeping
			// the row compact and aligned with the segmented preset buttons.
			ui.Text(textSizeSample(category)).Style(style.Font(family), style.FontSize(size), style.TextColor(settingsTextSecondary(t)), style.SingleLine(true), style.MinWidth(0), style.Grow(1)).
				Label(label + " text size sample")
			ui.Row().Style(style.Gap(2), style.Align(style.Center), style.NoShrink(true)).Children(func() {
				for preset, name := range settingsTextSizeLabels {
					p := textSizePreset(preset)
					active := sel(a, func() bool { return textSizePresetForOffset(a.cfg.Sizes.offset(category)) == p })
					b := ui.ButtonBase().Label(label+" text size "+name).
						Style(style.Height(26), style.Padding(0, 10), style.Radius(6), style.Hover(style.Background(settingsSurfaceHover(t))), style.Dynamic(func() style.Attr {
							if active.Get() {
								return style.Background(settingsSurface(t))
							}
							return style.Attr{}
						}))
					b.Children(func() {
						ui.Text(settingsTextSizeDisplay(preset)).Style(style.FontSize(textSize(textInterface, -0.5)), style.FontWeight(func() style.Weight {
							if active.Get() {
								return 500
							}
							return 400
						}), style.TextColor(func() style.Color {
							if active.Get() {
								return settingsTextPrimary(t)
							}
							return settingsTextSecondary(t)
						}))
					})
					b.OnClick(func() {
						a.applySettingsTextSize(category, p)
					})
				}
			})
		})
	})
}

func textSizeSample(category textCategory) string {
	switch category {
	case textInterface:
		return i18n.T("Interface Aa 0123", "界面 Aa 0123")
	case textBody:
		return i18n.T("Body preview: let the conversation lead", "正文预览：让聊天成为主角")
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
