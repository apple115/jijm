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
	f := &a.settingsForm
	draft := &f.textSizeDrafts[category]
	if *draft == "" && !f.textSizeFocus[category] {
		*draft = formatTextSize(textSizeWith(a.cfg.Sizes, category, 0))
	}
	sig := a.bindString(draft)
	lo, hi := textSizeBounds(category)
	a.settingsFormRow(label+" text size", title, func() {
		ui.Row().Style(style.Width(style.Fill), style.Gap(jui.Space12), style.Align(style.Center)).Children(func() {
			ui.Text(textSizeSample(category)).Style(style.Font(family), style.FontSize(size), style.TextColor(settingsTextSecondary(t)), style.SingleLine(true), style.MinWidth(0), style.Grow(1)).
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
				in.Style(style.Width(56), style.FontSize(textSize(textInterface, -0.5)), style.TextColor(settingsTextPrimary(t)), style.BorderWidth(0.5), style.BorderColor(t.Border), style.Background(t.Surface), style.Radius(jui.RadiusSM), style.Padding(0, jui.Space8), style.Height(28))
				ui.Text("px").Style(style.FontSize(textSize(textInterface, -0.5)), style.TextColor(settingsTextSecondary(t)))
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
