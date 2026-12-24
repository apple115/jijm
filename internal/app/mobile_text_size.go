package app

import (
	"math"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/i18n"
	jui "jijm/internal/ui"
)

func mobileFontSize(base float32) s.Attr {
	return s.FontSize(mobileInterfaceSize(base))
}

func mobileMonoFontSize(base float32) s.Attr {
	return s.FontSize(mobileCodeSize(base))
}

func mobileInterfaceSize(base float32) float32 {
	return max(8, base+currentTextSizes.offset(textInterface))
}

func mobileCodeSize(base float32) float32 {
	return max(8, base+currentTextSizes.offset(textCode))
}

const mobileTextSizeStep float32 = 0.5

func (a *App) mobileAdjustTextSize(category textCategory, delta float32) {
	lo, hi := textSizeBounds(category)
	size := textSizeWith(a.cfg.Sizes, category, 0) + delta
	size = float32(math.Round(float64(size/mobileTextSizeStep))) * mobileTextSizeStep
	size = max(lo, min(hi, size))
	a.applySettingsTextSize(category, size)
}

func (a *App) mobileTextSizeSettings() {
	ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space12)).Children(func() {
		ui.Text(i18n.T("Text size", "文字大小")).Style(mobileFontSize(12.5), s.FontWeight(500), s.TextColor(s.Palette.TextMuted))
		rows := []struct {
			category textCategory
			title    string
			label    string
		}{
			{textInterface, i18n.T("Interface", "界面"), "interface"},
			{textBody, i18n.T("Body", "正文"), "body"},
			{textCode, i18n.T("Code", "代码"), "code"},
			{textTerminal, i18n.T("Terminal", "终端"), "terminal"},
		}
		for _, row := range rows {
			category := row.category
			ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space4)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(jui.Space12)).Children(func() {
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(jui.SpaceTight)).Children(func() {
						ui.Text(row.title).Style(mobileFontSize(14), s.FontWeight(500), s.TextColor(s.Palette.Text))
						ui.Text(textSizeSample(category)).Style(
							s.Font(textSizeSampleFamily(a, category)),
							s.FontSize(textSizeWith(a.cfg.Sizes, category, 0)),
							s.TextColor(s.Palette.TextMuted), s.SingleLine(true),
						).Label(row.label + " text size sample")
					})

					ui.Row().Style(s.Gap(jui.SpaceTight), s.Align(s.Center), s.NoShrink(true), s.Padding(jui.SpaceTight), s.Radius(jui.RadiusSM), s.Background(func() s.Color { return jui.ControlSurface(ui.Current().Theme()) })).Children(func() {
						a.mobilePillButton("-", "settings.textSize."+row.label+".decrease", false, func() {
							a.mobileAdjustTextSize(category, -mobileTextSizeStep)
						}).Style(s.Width(36), s.Height(28), s.Padding(0), s.Background(s.Transparent))
						ui.Row().Style(s.Width(52), s.Justify(s.Center)).Children(func() {
							ui.Text(sel(a, func() string {
								return formatTextSize(textSizeWith(a.cfg.Sizes, category, 0)) + " px"
							})).Style(mobileFontSize(13), s.TextColor(s.Palette.Text), s.SingleLine(true)).
								Label(row.label + " text size value")
						})
						a.mobilePillButton("+", "settings.textSize."+row.label+".increase", false, func() {
							a.mobileAdjustTextSize(category, mobileTextSizeStep)
						}).Style(s.Width(36), s.Height(28), s.Padding(0), s.Background(s.Transparent))
					})
				})
			})
		}
	})
}
