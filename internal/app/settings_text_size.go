package app

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/i18n"

	jui "jijm/internal/ui"
)

func textSizeBounds(category textCategory) (float32, float32) {
	if category == textInterface {
		return 9, 16
	}
	return 9, 24
}

func formatTextSize(size float32) string {
	return fmt.Sprintf("%g", size)
}

func parseTextSizeInput(text string) (float32, bool) {
	text = strings.TrimSpace(strings.ToLower(text))
	if strings.HasSuffix(text, "px") {
		text = strings.TrimSpace(strings.TrimSuffix(text, "px"))
	}
	value, err := strconv.ParseFloat(text, 32)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
		return 0, false
	}
	return float32(value), true
}

func (a *App) applySettingsTextScalePreset(preset textSizePreset) {
	offset := textSizePresetOffset(preset)
	if a.cfg.Sizes.Interface == offset && a.cfg.Sizes.Body == offset && a.cfg.Sizes.Code == offset {
		return
	}
	a.cfg.Sizes.applyUnifiedOffset(offset)
	queueSettings(func(s *settingsState) { s.Sizes.applyUnifiedOffset(offset) })
	a.publishUI()
}

func (a *App) applySettingsTextSize(category textCategory, size float32) {
	offset := size - textCategoryDefault(category)
	if a.cfg.Sizes.offset(category) == offset {
		return
	}
	a.cfg.Sizes.setOffset(category, offset)
	queueSettings(func(s *settingsState) { s.Sizes.setOffset(category, offset) })
	a.publishUI()
}

func (a *App) commitTextSizeDraft(category textCategory) {
	f := &a.settingsForm
	lo, hi := textSizeBounds(category)
	size, ok := parseTextSizeInput(f.textSizeDrafts[category])
	if !ok {
		f.textSizeDrafts[category] = formatTextSize(textSizeWith(a.cfg.Sizes, category, 0))
		a.publishUI()
		return
	}
	size = max(lo, min(hi, size))
	f.textSizeDrafts[category] = formatTextSize(size)
	a.applySettingsTextSize(category, size)
}

type textSizePresetOption struct {
	preset textSizePreset
	key    string
	label  string
}

func textSizePresetOptions() []textSizePresetOption {
	return []textSizePresetOption{
		{textPresetCompact, "compact", i18n.T("Compact", "紧凑")},
		{textPresetStandard, "standard", i18n.T("M", "标准")},
		{textPresetLarge, "large", i18n.T("L", "大")},
		{textPresetExtraLarge, "extra-large", i18n.T("XL", "特大")},
	}
}

func (a *App) settingsTextSizes() {
	ui.Column().Style(style.Width(style.Fill), style.Gap(0)).Label("text size settings").Children(func() {
		a.settingsUnifiedTextSizeRow()
		a.settingsTextSizeRow(textTerminal, i18n.T("Terminal", "终端"), "terminal")
	})
}

func (a *App) settingsUnifiedTextSizeRow() {
	selected := sel(a, func() textSizePreset { return activeTextSizePreset(a.cfg.Sizes) })
	bodyFamily := sel(a, func() string { return textSizeSampleFamily(a, textBody) })
	bodySize := sel(a, func() float32 { return textSizeWith(a.cfg.Sizes, textBody, 0) })
	codeSize := sel(a, func() float32 { return bodySize.Get() * markdownInlineCodeSizeWith(a.cfg.Sizes, bodySize.Get()) })
	t := ui.Current().Theme()

	a.settingsFormRow("overall text size", i18n.T("Overall", "整体"), func() {
		ui.Row().Style(style.Width(style.Fill), style.Gap(jui.Space4), style.Align(style.Center)).Children(func() {
			for _, opt := range textSizePresetOptions() {
				opt := opt
				active := sel(a, func() bool { return selected.Get() == opt.preset })
				b := ui.ButtonBase().Label("text size preset "+opt.key).Style(
					style.Height(28), style.Padding(0, jui.Space12), style.Radius(jui.RadiusSM),
					style.Align(style.Center), style.Justify(style.Center),
					style.When(active, style.Background(style.Palette.SurfacePressed)),
					style.When(func() bool { return !active.Get() }, style.Hover(style.Background(style.Palette.SurfaceHover))),
				)
				b.Children(func() {
					ui.Dynamic(func() {
						color := func() style.Color { return settingsTextSecondary(ui.Current().Theme()) }
						weight := style.Weight(400)
						if active.Get() {
							color = func() style.Color { return settingsTextPrimary(ui.Current().Theme()) }
							weight = 500
						}
						ui.Text(opt.label).Style(style.FontSize(textSize(textInterface, 0)), style.FontWeight(weight), style.TextColor(color), style.SingleLine(true))
					})
				})
				b.OnClick(func() {
					a.applySettingsTextScalePreset(opt.preset)
				})
			}
		})
		ui.Row().Style(style.Width(style.Fill), style.Gap(jui.Space8), style.Align(style.Baseline), style.Padding(jui.Space4, 0, 0, 0)).Children(func() {
			ui.Text(textSizeSample(textBody)).Style(
				style.Font(bodyFamily), style.FontSize(bodySize), style.TextColor(settingsTextSecondary(t)), style.SingleLine(true), style.Shrink(1), style.MinWidth(0),
			).Label("body text size sample")
			ui.Text(func() string {
				return fmt.Sprintf("%gpx", bodySize.Get())
			}).Style(
				style.Font("monospace"), style.FontFeatures("tnum"), style.FontSize(codeSize),
				style.TextColor(jui.InkTertiaryColor(t)), style.SingleLine(true), style.NoShrink(true),
			)
		})
	})
}

func (a *App) settingsTextSizeRow(category textCategory, title, label string) {
	family := sel(a, func() string { return textSizeSampleFamily(a, category) })
	size := sel(a, func() float32 { return textSizeWith(a.cfg.Sizes, category, 0) })
	f := &a.settingsForm
	draft := &f.textSizeDrafts[category]
	if *draft == "" && !f.textSizeFocus[category] {
		*draft = formatTextSize(textSizeWith(a.cfg.Sizes, category, 0))
	}
	sig := a.bindString(draft)
	lo, hi := textSizeBounds(category)
	a.settingsFormRow(label+" text size", title, func() {
		ui.Row().Style(style.Width(style.Fill), style.Gap(jui.Space12), style.Align(style.Center)).Children(func() {
			ui.Text(textSizeSample(category)).Style(style.Font(family), style.FontSize(size), style.TextColor(func() style.Color { return settingsTextSecondary(ui.Current().Theme()) }), style.SingleLine(true), style.MinWidth(0), style.Grow(1)).
				Label(label + " text size sample")
			ui.Row().Style(style.Gap(jui.Space4), style.Align(style.Center), style.NoShrink(true)).Children(func() {
				in := ui.TextInput(sig)
				in.OnSubmit(func() {
					f.textSizeDrafts[category] = sig.Peek()
					a.commitTextSizeDraft(category)
				})
				in.OnFocus(func(on bool) {
					if !on && f.textSizeFocus[category] {
						f.textSizeDrafts[category] = sig.Peek()
						a.commitTextSizeDraft(category)
					}
					f.textSizeFocus[category] = on
					a.publishUI()
				})
				in.Label(label + " text size value")
				in.Tooltip(fmt.Sprintf("%g–%g px · %s %g", lo, hi, i18n.T("default", "默认"), textCategoryDefault(category)))
				in.Style(style.Width(56), style.FontSize(textSize(textInterface, -0.5)), style.FontFeatures("tnum"), style.TextColor(func() style.Color { return settingsTextPrimary(ui.Current().Theme()) }), style.BorderWidth(0.5), style.BorderColor(style.Palette.Border), style.Background(style.Palette.Surface), style.Radius(jui.RadiusSM), style.Padding(0, jui.Space8), style.Height(28))
				ui.Text("px").Style(style.FontSize(textSize(textInterface, -0.5)), style.TextColor(func() style.Color { return settingsTextSecondary(ui.Current().Theme()) }))
			})
		})
	})
}

func textSizeSample(category textCategory) string {
	switch category {
	case textInterface:
		return i18n.T("Aa 0123", "Aa 0123")
	case textBody:
		return i18n.T("Body preview", "正文预览")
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
