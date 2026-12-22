package app

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/i18n"
	jui "jijm/internal/ui"
)

func (a *App) mobileSketchView() {
	open := sel(a, func() bool { return a.mobileUI.sketchOpen })
	ui.Show(open, func() {
		ui.Box().Label("mobile.sketch.cover").Style(
			s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0), s.Bottom(0),
			s.Background(s.Palette.Background),
		).Children(a.mobileSketchBody)
	})
}

func (a *App) mobileSketchBody() {
	st := &a.mobileSketch
	canvas := a.ensureSketchCanvas()
	tool := sel(a, func() string { return st.tool })
	width := sel(a, func() float64 { return st.width })

	ui.Column().Label("mobile.sketch").Style(s.Width(s.Fill), s.Height(s.Fill), s.Overflow(s.Clip)).Children(func() {
		ui.ScrollView().Style(
			s.Width(s.Fill), s.Height(48), s.NoShrink(true),
			s.Direction(s.Horizontal), s.Overflow(s.ScrollX),
			s.Padding(0, 10), s.Gap(6), s.Align(s.Center),
			s.Background(s.Palette.Surface),
			s.BorderWidth(0, 0, 0.5, 0), s.BorderColor(s.Palette.Border),
		).Children(func() {
			a.mobileIconButton(jui.IconClose, "sketch.close", i18n.T("Close", "关闭"), nil, func() {
				a.mobileUI.sketchOpen = false
				a.publishUI()
			})
			for _, item := range []struct {
				id   string
				text string
			}{
				{"pen", i18n.T("Pen", "画笔")},
				{"eraser", i18n.T("Eraser", "橡皮")},
			} {
				entry := item
				b := ui.ButtonBase().Label("sketch.tool."+entry.id).Style(
					s.Height(30), s.Padding(0, 10), s.Radius(7), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
					s.Background(func() s.Color {
						if tool.Get() == entry.id {
							return s.Palette.Text
						}
						return s.Palette.Background
					}),
					s.BorderWidth(0.5),
					s.BorderColor(func() s.Color {
						if tool.Get() == entry.id {
							return s.Transparent
						}
						return s.Palette.Border
					}),
				)
				fg := func() s.Color {
					if tool.Get() == entry.id {
						return s.Palette.Background
					}
					return s.Palette.Text
				}
				b.Children(func() {
					ui.Text(entry.text).Style(s.FontSize(12.5), s.FontWeight(500), s.TextColor(fg))
				})
				b.OnClick(func() {
					st.tool = entry.id
					if canvas != nil {
						canvas.SetTool(st.tool, st.width)
					}
					a.publishUI()
				})
			}
			for _, w := range []struct {
				val  float64
				text string
			}{
				{2.0, i18n.T("Thin", "细")},
				{4.0, i18n.T("Med", "中")},
				{8.0, i18n.T("Bold", "粗")},
			} {
				entry := w
				b := ui.ButtonBase().Label("sketch.width."+entry.text).Style(
					s.Height(30), s.Padding(0, 9), s.Radius(7), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
					s.Background(func() s.Color {
						if width.Get() == entry.val {
							return s.Palette.SurfaceHover
						}
						return s.Palette.Background
					}),
					s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
				)
				b.Children(func() {
					ui.Text(entry.text).Style(s.FontSize(12), s.TextColor(s.Palette.Text))
				})
				b.OnClick(func() {
					st.width = entry.val
					if canvas != nil {
						canvas.SetTool(st.tool, st.width)
					}
					a.publishUI()
				})
			}
			a.mobilePillButton(i18n.T("Undo", "撤销"), "sketch.undo", false, func() {
				if canvas != nil {
					canvas.Undo()
				}
			}).Style(s.Height(30), s.Padding(0, 9))
			a.mobilePillButton(i18n.T("Redo", "重做"), "sketch.redo", false, func() {
				if canvas != nil {
					canvas.Redo()
				}
			}).Style(s.Height(30), s.Padding(0, 9))
			a.mobilePillButton(i18n.T("Clear", "清空"), "sketch.clear", false, func() {
				if canvas != nil {
					canvas.Clear()
				}
			}).Style(s.Height(30), s.Padding(0, 9))
			a.mobilePillButton(i18n.T("Send", "发送到对话"), "sketch.send", true, a.sendSketchToDraft).
				Style(s.Height(30), s.Padding(0, 12))
		})

		ui.Box().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Background(s.Hex("#ffffff"))).Children(func() {
			if canvas != nil {
				ui.NativeView(canvas).Style(s.Width(s.Fill), s.Height(s.Fill))
				return
			}
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Padding(24)).Children(func() {
				msg := st.errMsg
				if msg == "" {
					msg = i18n.T("PencilKit canvas is unavailable on this platform.", "当前平台不支持 PencilKit 画板。")
				}
				ui.Text(msg).Style(s.FontSize(14), s.TextColor(s.Palette.TextMuted))
			})
		})
	})
}
