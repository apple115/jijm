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
			jui.PageInMotion(),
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
	confirmClear := sel(a, func() bool { return st.confirmClear })
	thinLabel := i18n.T("Thin", "细")
	medLabel := i18n.T("Med", "中")
	boldLabel := i18n.T("Bold", "粗")
	widthValueFor := func(label string) float64 {
		switch label {
		case thinLabel:
			return 2.0
		case boldLabel:
			return 8.0
		default:
			return 4.0
		}
	}
	widthLabelFor := func(w float64) string {
		if w <= 2.5 {
			return thinLabel
		}
		if w >= 6.0 {
			return boldLabel
		}
		return medLabel
	}

	ui.Column().Label("mobile.sketch").Style(s.Width(s.Fill), s.Height(s.Fill), s.Overflow(s.Clip)).Children(func() {
		// Top bar: title top-left, Undo/Redo/More/Close top-right.
		ui.Row().Style(
			s.Width(s.Fill), s.Height(46), s.NoShrink(true),
			s.Padding(0, jui.Space12), s.Gap(jui.Space4), s.Align(s.Center),
			s.Background(s.Palette.Surface),
		).Children(func() {
			ui.Text(i18n.T("Sketch", "画板")).Style(
				s.Grow(1), s.MinWidth(0), s.Padding(0, jui.Space4),
				mobileFontSize(15), s.FontWeight(600), s.TextColor(s.Palette.Text), s.SingleLine(true),
			)
			a.mobileIconButton(jui.IconUndo, "sketch.undo", i18n.T("Undo", "撤销"), nil, func() {
				if canvas != nil {
					canvas.Undo()
				}
			})
			a.mobileIconButton(jui.IconRedo, "sketch.redo", i18n.T("Redo", "重做"), nil, func() {
				if canvas != nil {
					canvas.Redo()
				}
			})
			more := ui.ButtonBase().Label("sketch.more").Tooltip(i18n.T("More actions", "更多操作")).Style(
				s.Width(34), s.Height(34), s.Radius(jui.RadiusSM), s.NoShrink(true),
				s.Align(s.Center), s.Justify(s.Center),
				s.Hover(s.Background(s.Palette.SurfaceHover)),
			).PopoverMenuButton(func(m *ui.Menu) {
				m.Style(jui.MenuStyleForPlacement(ui.Placement{Align: s.End}))
				m.Item(i18n.T("Clear canvas", "清空画板")).Icon(jui.MenuIcon(jui.IconTrash)).Danger().OnClick(func() {
					st.confirmClear = true
					a.publishUI()
				})
			}, ui.PopoverMenuButtonOptions{Placement: ui.Placement{Align: s.End}})
			more.Children(func() {
				ui.Icon(jui.IconMore).Style(s.FontSize(16), s.TextColor(s.Palette.Text))
			})
			a.mobileIconButton(jui.IconClose, "sketch.close", i18n.T("Close", "关闭"), nil, func() {
				st.confirmClear = false
				a.mobileUI.sketchOpen = false
				a.publishUI()
			})
		})
		mobileHairline(0)

		ui.Show(confirmClear, func() {
			ui.Row().Style(
				s.Enter(s.Opacity(0), s.Y(-6)),
				s.Exit(s.Opacity(0), s.Y(-4)),
				ui.Animate(&ui.Transition{
					Animation:    ui.Animation{Duration: jui.ScaledMs(180), Ease: jui.FastOut()},
					ExitDuration: jui.ScaledMs(120),
					ExitEase:     jui.EaseInLeave(),
					Opacity:      true,
					Pose:         true,
				}),
				s.Width(s.Fill), s.Padding(jui.Space8, jui.Space12), s.Gap(jui.Space8), s.Align(s.Center),
				s.Background(func() s.Color { return jui.GroupSurface(ui.Current().Theme()) }),
			).Children(func() {
				ui.Text(i18n.T("Clear all strokes?", "清空所有笔迹？")).Style(
					s.Grow(1), s.MinWidth(0), mobileFontSize(13), s.FontWeight(500), s.TextColor(s.Palette.Text),
				)
				a.mobilePillButton(i18n.T("Cancel", "取消"), "sketch.clear.cancel", false, func() {
					st.confirmClear = false
					a.publishUI()
				}).Style(s.Height(30), s.Padding(0, jui.Space12))
				confirmBtn := ui.ButtonBase().Label("sketch.clear.confirm").Style(
					s.Height(30), s.Padding(0, jui.Space12), s.Radius(jui.RadiusSM), s.NoShrink(true),
					s.Align(s.Center), s.Justify(s.Center),
					s.Background(s.Palette.Danger),
				)
				confirmBtn.Children(func() {
					ui.Text(i18n.T("Clear", "清空")).Style(mobileFontSize(12.5), s.FontWeight(500), s.TextColor(s.Palette.Background), s.SingleLine(true))
				})
				confirmBtn.OnClick(func() {
					st.confirmClear = false
					if canvas != nil {
						canvas.Clear()
					}
					a.publishUI()
				})
			})
		})

		ui.Box().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Background(s.Hex("#ffffff"))).Children(func() {
			if canvas != nil {
				ui.NativeView(canvas).Style(s.Width(s.Fill), s.Height(s.Fill))
				return
			}
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Padding(jui.Space24)).Children(func() {
				msg := st.errMsg
				if msg == "" {
					msg = i18n.T("PencilKit canvas is unavailable on this platform.", "当前平台不支持 PencilKit 画板。")
				}
				ui.Text(msg).Style(mobileFontSize(14), s.TextColor(s.Palette.TextMuted))
			})
		})

		// Bottom thumb bar: tool track + width track + primary Send pinned bottom-right.
		mobileHairline(0)
		ui.Row().Style(
			s.Width(s.Fill), s.NoShrink(true),
			s.Padding(jui.Space8, jui.Space12, jui.Space12, jui.Space12), s.Gap(jui.Space8), s.Align(s.Center),
			s.Background(s.Palette.Surface),
		).Children(func() {
			mobileSegmentedTrackStyled("sketch.tool", []mobileChoice{
				{"pen", i18n.T("Pen", "画笔")},
				{"eraser", i18n.T("Eraser", "橡皮")},
			}, tool.Get, func(val string) {
				st.tool = val
				if canvas != nil {
					canvas.SetTool(st.tool, st.width)
				}
				a.publishUI()
			}, false)
			mobileSegmentedTrackStyled("sketch.width", []mobileChoice{
				{thinLabel, thinLabel},
				{medLabel, medLabel},
				{boldLabel, boldLabel},
			}, func() string {
				return widthLabelFor(width.Get())
			}, func(label string) {
				st.width = widthValueFor(label)
				if canvas != nil {
					canvas.SetTool(st.tool, st.width)
				}
				a.publishUI()
			}, false)
			ui.Spacer()
			a.mobilePillButton(i18n.T("Send", "发送"), "sketch.send", true, a.sendSketchToDraft).
				Tooltip(i18n.T("Send sketch to chat", "发送到对话")).
				Style(s.Height(36), s.Padding(0, jui.Space16))
		})
	})
}
