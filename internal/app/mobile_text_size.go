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
	selected := sel(a, func() textSizePreset { return activeTextSizePreset(a.cfg.Sizes) })
	ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space12)).Children(func() {
		ui.Text(i18n.T("Text size", "文字大小")).Style(mobileFontSize(12.5), s.FontWeight(500), s.TextColor(s.Palette.TextMuted))

		ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space8)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space4), s.Padding(jui.SpaceTight), s.Radius(jui.RadiusSM), s.Background(func() s.Color { return jui.ControlSurface(ui.Current().Theme()) })).Children(func() {
				for _, opt := range textSizePresetOptions() {
					opt := opt
					active := sel(a, func() bool { return selected.Get() == opt.preset })
					b := ui.ButtonBase().Label("settings.textSize.preset." + opt.key).Style(
						s.Grow(1), s.Height(32), s.Radius(jui.RadiusXS), s.Align(s.Center), s.Justify(s.Center),
						s.Background(func() s.Color {
							if active.Get() {
								return jui.RaisedSurface(ui.Current().Theme())
							}
							return s.Transparent
						}),
					)
					b.Children(func() {
						ui.Dynamic(func() {
							color := s.Palette.TextMuted
							weight := s.Weight(400)
							if active.Get() {
								color = s.Palette.Text
								weight = 500
							}
							ui.Text(opt.label).Style(mobileFontSize(13), s.FontWeight(weight), s.TextColor(color), s.SingleLine(true))
						})
					})
					b.OnClick(func() {
						a.applySettingsTextScalePreset(opt.preset)
					})
				}
			})
			ui.Text(textSizeSample(textBody)).Style(
				s.Font(textSizeSampleFamily(a, textBody)),
				s.FontSize(sel(a, func() float32 { return textSizeWith(a.cfg.Sizes, textBody, 0) })),
				s.TextColor(s.Palette.TextMuted), s.SingleLine(true),
			).Label("body text size sample")
		})

		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(jui.Space12)).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(jui.SpaceTight)).Children(func() {
				ui.Text(i18n.T("Terminal", "终端")).Style(mobileFontSize(14), s.FontWeight(500), s.TextColor(s.Palette.Text))
				ui.Text(textSizeSample(textTerminal)).Style(
					s.Font(textSizeSampleFamily(a, textTerminal)),
					s.FontSize(sel(a, func() float32 { return textSizeWith(a.cfg.Sizes, textTerminal, 0) })),
					s.TextColor(s.Palette.TextMuted), s.SingleLine(true),
				).Label("terminal text size sample")
			})

			ui.Row().Style(s.Gap(jui.SpaceTight), s.Align(s.Center), s.NoShrink(true), s.Padding(jui.SpaceTight), s.Radius(jui.RadiusSM), s.Background(func() s.Color { return jui.ControlSurface(ui.Current().Theme()) })).Children(func() {
				a.mobilePillButton("-", "settings.textSize.terminal.decrease", false, func() {
					a.mobileAdjustTextSize(textTerminal, -mobileTextSizeStep)
				}).Style(s.Width(36), s.Height(28), s.Padding(0), s.Background(s.Transparent))
				ui.Row().Style(s.Width(52), s.Justify(s.Center)).Children(func() {
					ui.Text(sel(a, func() string {
						return formatTextSize(textSizeWith(a.cfg.Sizes, textTerminal, 0)) + " px"
					})).Style(mobileFontSize(13), s.FontFeatures("tnum"), s.TextColor(s.Palette.Text), s.SingleLine(true)).
						Label("terminal text size value")
				})
				a.mobilePillButton("+", "settings.textSize.terminal.increase", false, func() {
					a.mobileAdjustTextSize(textTerminal, mobileTextSizeStep)
				}).Style(s.Width(36), s.Height(28), s.Padding(0), s.Background(s.Transparent))
			})
		})
	})
}
