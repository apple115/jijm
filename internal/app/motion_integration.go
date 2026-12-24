package app

import (
	"fmt"
	"math"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/i18n"
	jui "jijm/internal/ui"
)

// motionTunerState remembers the floating tuning panel across frames: the
// selected kind, speed switch, per-row slider signals and replay generation.
type motionTunerState struct {
	open       bool
	ctx        *ui.Context
	kind       *ui.Signal[int]
	speed      *ui.Signal[int]
	rows       map[string]*ui.Signal[float64]
	previewGen int
}

func (t *motionTunerState) ensure(c *ui.Context) {
	if t.ctx == c && t.kind != nil {
		return
	}
	t.ctx = c
	t.kind = ui.NewSignal(0)
	speed := 1.0
	if jui.Motion().Speed <= 0.5 {
		speed = 0.25
	}
	idx := 0
	if speed < 1 {
		idx = 1
	}
	t.speed = ui.NewSignal(idx)
	t.rows = make(map[string]*ui.Signal[float64])
	t.previewGen++
}

func (t *motionTunerState) rowSignal(key string, initial float64) *ui.Signal[float64] {
	if t.rows == nil {
		t.rows = make(map[string]*ui.Signal[float64])
	}
	sig := t.rows[key]
	if sig == nil {
		sig = ui.NewSignal(initial)
		t.rows[key] = sig
	}
	return sig
}

type motionToastState struct {
	ctx *ui.Context
}

// installMotionToasts replaces the default toaster once per window context
// with one that gives every toast the edge spring and lets the stack shift
// on the same spring.
func (a *App) installMotionToasts(c *ui.Context) {
	if a.toast.ctx == c {
		return
	}
	a.toast.ctx = c
	ui.ToastViewportBase(func(v ui.Element) {
		v.Style(s.Position(s.Absolute), s.Left(0), s.Right(0), s.Bottom(16), s.Align(s.Center), s.Gap(jui.Space8))
	}, func(t ui.ToastParts) {
		t.Root.Style(
			s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(jui.Space12), s.Padding(jui.Space8, jui.Space16), s.Radius(jui.RadiusSM), s.MaxWidth(480),
			s.Background(s.Palette.Inverse), s.TextColor(s.Palette.InverseText),
			s.Shadow(s.BoxShadow{Y: 4, Blur: 16, Color: s.RGBA(0, 0, 0, 0.2)}),
			jui.ToastMotion(),
		)
		if t.Type == "error" {
			t.Root.Style(s.Background(s.Palette.Danger), s.TextColor(s.Palette.AccentText))
		}
		ui.Column().Style(s.Grow(1), s.Gap(jui.SpaceTight)).Children(func() {
			ui.Text(t.Title).Style(s.FontWeight(s.Medium))
			if t.Description != "" {
				ui.Text(t.Description).Style(s.Opacity(0.75))
			}
		})
		if t.Action != "" {
			b := t.ActionButton()
			b.Style(
				s.Height(26),
				s.Padding(0, jui.Space12),
				s.Radius(jui.RadiusPill),
				s.Align(s.Center),
				s.Justify(s.Center),
				s.Background(s.RGBA(255, 255, 255, 0.14)),
				s.TextColor(s.Palette.InverseText),
				s.Hover(s.Background(s.RGBA(255, 255, 255, 0.24))),
				s.Pressed(s.Background(s.RGBA(255, 255, 255, 0.32))),
			)
			b.Children(func() { ui.Text(t.Action).Style(s.FontWeight(600), s.SingleLine(true)) })
		}
	})
}

// overlayRecede reports whether the page behind should step back for a
// dialog or preview that is open over it.
func (a *App) overlayRecede() bool {
	if a.commandPalette.open || a.imagePreview.open || a.diagramModal.open ||
		a.renameDialog.open || a.newBotDialog.open || a.botProjectsDialog.open ||
		(a.confirmDialog.open && a.confirmDialog.anchor == "") || a.newWorkerOpen || a.templateModalOpen ||
		a.pathPicker.open || a.settingsForm.picker.open || a.mobilePairing.open ||
		a.archive.open || a.botSurface.goalsOpen {
		return true
	}
	if a.schedules != nil && a.schedules.open {
		return true
	}
	if a.settingsForm.hosts.addOpen || a.settingsForm.hosts.removeHostID != "" {
		return true
	}
	return false
}

// settingsDeveloper is the Developer settings page: the switch that reveals
// the floating motion tuning panel.
func (a *App) settingsDeveloper() {
	t := ui.Current().Theme()
	dev := ui.NewSignal(a.cfg.DeveloperMode)
	a.settingsFormRow("developer mode row", i18n.T("Developer mode", "开发者模式"), func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space12), s.Align(s.Center)).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(jui.SpaceTight)).Children(func() {
				ui.Text(i18n.T("Motion tuning panel", "动效调参面板")).Style(s.FontSize(textSize(textInterface, -0.5)), s.TextColor(t.Text))
				ui.Text(i18n.T("Tune entrances live, replay the current element, and copy the motion tokens back into code.", "实时调整入场动效、重播当前元素，并把令牌复制回代码。")).Style(s.FontSize(textSize(textInterface, -1.5)), s.TextColor(t.TextMuted))
			})
			ui.Switch(dev, "").Label("developer mode").OnChange(func() {
				on := dev.Peek()
				a.cfg.DeveloperMode = on
				a.motionTuner.open = on
				queueSettings(func(st *settingsState) { st.DeveloperMode = on })
				a.publishUI()
			})
		})
	})
}

// tunerRow describes one slider in the tuning panel.
type tunerRow struct {
	key   string
	label string
	min   float64
	max   float64
	def   float64
	get   func(jui.MotionValues) float64
	set   func(*jui.MotionValues, float64)
	show  func(float64) string
}

func tunerRows(kind int) []tunerRow {
	pct := func(v float64) string { return fmt.Sprintf("+%.1f%%", jui.OvershootPercent(v)) }
	ms := func(v float64) string { return fmt.Sprintf("%.0fms", v) }
	px := func(v float64) string { return fmt.Sprintf("%.1fpx", v) }
	num := func(v float64) string { return fmt.Sprintf("%.2f", v) }
	scale := func(v float64) string { return fmt.Sprintf("%.2f×", v) }
	kinds := []jui.MotionKind{
		jui.MotionMenu, jui.MotionSubmenu, jui.MotionPanel, jui.MotionPreview, jui.MotionToolbar,
		jui.MotionTooltip, jui.MotionAccordion, jui.MotionList, jui.MotionToast, jui.MotionTab,
	}
	k := kinds[0]
	if kind >= 0 && kind < len(kinds) {
		k = kinds[kind]
	}
	switch k {
	case jui.MotionMenu:
		return []tunerRow{
			{"menu-squash", "Squash", 0.5, 1, 0.86, func(v jui.MotionValues) float64 { return v.MenuSquash }, func(v *jui.MotionValues, x float64) { v.MenuSquash = x }, num},
			{"menu-offset", "Offset", 0, 24, 6, func(v jui.MotionValues) float64 { return v.MenuOffset }, func(v *jui.MotionValues, x float64) { v.MenuOffset = x }, px},
			{"menu-bounce", "Bounce", 1, 2.2, 1.45, func(v jui.MotionValues) float64 { return v.MenuBounceY }, func(v *jui.MotionValues, x float64) { v.MenuBounceY = x }, pct},
		}
	case jui.MotionSubmenu:
		return []tunerRow{
			{"sub-squash", "Squash", 0.5, 1, 0.88, func(v jui.MotionValues) float64 { return v.SubmenuSquash }, func(v *jui.MotionValues, x float64) { v.SubmenuSquash = x }, num},
			{"sub-offset", "Offset", 0, 24, 8, func(v jui.MotionValues) float64 { return v.SubmenuOffset }, func(v *jui.MotionValues, x float64) { v.SubmenuOffset = x }, px},
			{"sub-bounce", "Bounce", 1, 2.2, 1.45, func(v jui.MotionValues) float64 { return v.SubmenuBounceY }, func(v *jui.MotionValues, x float64) { v.SubmenuBounceY = x }, pct},
		}
	case jui.MotionPanel:
		return []tunerRow{
			{"panel-scale", "Start scale", 0.6, 1, 0.94, func(v jui.MotionValues) float64 { return v.PanelScale }, func(v *jui.MotionValues, x float64) { v.PanelScale = x }, scale},
			{"panel-damp", "Damping ratio", 0.35, 1, 0.68, func(v jui.MotionValues) float64 { return v.PanelDamping }, func(v *jui.MotionValues, x float64) { v.PanelDamping = x }, num},
		}
	case jui.MotionPreview:
		return []tunerRow{
			{"preview-scale", "Start scale", 0.5, 1, 0.78, func(v jui.MotionValues) float64 { return v.PreviewScale }, func(v *jui.MotionValues, x float64) { v.PreviewScale = x }, scale},
			{"preview-damp", "Damping", 16, 50, 26, func(v jui.MotionValues) float64 { return v.PreviewDamping }, func(v *jui.MotionValues, x float64) { v.PreviewDamping = x }, func(v float64) string { return fmt.Sprintf("%.0f", v) }},
		}
	case jui.MotionToolbar:
		return []tunerRow{
			{"toolbar-lag", "Lag", 0, 120, 30, func(v jui.MotionValues) float64 { return v.ToolbarLag }, func(v *jui.MotionValues, x float64) { v.ToolbarLag = x }, ms},
			{"toolbar-slide", "Slide", 0, 40, 10, func(v jui.MotionValues) float64 { return v.ToolbarSlide }, func(v *jui.MotionValues, x float64) { v.ToolbarSlide = x }, px},
		}
	case jui.MotionTooltip:
		return []tunerRow{
			{"tip-dur", "Duration", 60, 600, 140, func(v jui.MotionValues) float64 { return v.TooltipDuration }, func(v *jui.MotionValues, x float64) { v.TooltipDuration = x }, ms},
			{"tip-off", "Offset", 0, 16, 4, func(v jui.MotionValues) float64 { return v.TooltipOffset }, func(v *jui.MotionValues, x float64) { v.TooltipOffset = x }, px},
			{"tip-stag", "Stagger", 0, 80, 25, func(v jui.MotionValues) float64 { return v.TooltipStagger }, func(v *jui.MotionValues, x float64) { v.TooltipStagger = x }, ms},
		}
	case jui.MotionAccordion:
		return []tunerRow{
			{"acc-dur", "Duration", 120, 600, 280, func(v jui.MotionValues) float64 { return v.AccordionDuration }, func(v *jui.MotionValues, x float64) { v.AccordionDuration = x }, ms},
			{"acc-off", "Offset", 0, 24, 6, func(v jui.MotionValues) float64 { return v.AccordionOffset }, func(v *jui.MotionValues, x float64) { v.AccordionOffset = x }, px},
			{"acc-stag", "Stagger", 0, 120, 40, func(v jui.MotionValues) float64 { return v.AccordionStagger }, func(v *jui.MotionValues, x float64) { v.AccordionStagger = x }, ms},
		}
	case jui.MotionList:
		return []tunerRow{
			{"list-dur", "Duration", 120, 600, 240, func(v jui.MotionValues) float64 { return v.ListDuration }, func(v *jui.MotionValues, x float64) { v.ListDuration = x }, ms},
			{"list-off", "Offset", 0, 24, 8, func(v jui.MotionValues) float64 { return v.ListOffset }, func(v *jui.MotionValues, x float64) { v.ListOffset = x }, px},
			{"list-stag", "Stagger", 0, 80, 30, func(v jui.MotionValues) float64 { return v.ListStagger }, func(v *jui.MotionValues, x float64) { v.ListStagger = x }, ms},
		}
	case jui.MotionToast:
		return []tunerRow{
			{"toast-dur", "Duration", 150, 800, 360, func(v jui.MotionValues) float64 { return v.ToastDuration }, func(v *jui.MotionValues, x float64) { v.ToastDuration = x }, ms},
			{"toast-off", "Offset", 0, 32, 12, func(v jui.MotionValues) float64 { return v.ToastOffset }, func(v *jui.MotionValues, x float64) { v.ToastOffset = x }, px},
			{"toast-stag", "Stagger", 0, 80, 0, func(v jui.MotionValues) float64 { return v.ToastStagger }, func(v *jui.MotionValues, x float64) { v.ToastStagger = x }, ms},
		}
	default:
		return []tunerRow{
			{"tab-dur", "Duration", 120, 600, 240, func(v jui.MotionValues) float64 { return v.TabDuration }, func(v *jui.MotionValues, x float64) { v.TabDuration = x }, ms},
			{"tab-off", "Offset", 0, 24, 8, func(v jui.MotionValues) float64 { return v.TabOffset }, func(v *jui.MotionValues, x float64) { v.TabOffset = x }, px},
			{"tab-stag", "Stagger", 0, 80, 25, func(v jui.MotionValues) float64 { return v.TabStagger }, func(v *jui.MotionValues, x float64) { v.TabStagger = x }, ms},
		}
	}
}

var tunerKindLabels = []string{"Menu", "Sub", "Panel", "Preview", "Toolbar", "Tip", "Fold", "List", "Toast", "Page"}

func tunerKindOf(index int) jui.MotionKind {
	kinds := []jui.MotionKind{
		jui.MotionMenu, jui.MotionSubmenu, jui.MotionPanel, jui.MotionPreview, jui.MotionToolbar,
		jui.MotionTooltip, jui.MotionAccordion, jui.MotionList, jui.MotionToast, jui.MotionTab,
	}
	if index < 0 || index >= len(kinds) {
		return jui.MotionMenu
	}
	return kinds[index]
}

func (a *App) motionTunerView() {
	if !a.cfg.DeveloperMode {
		return
	}
	c := ui.Current()
	panelW := float32(470)
	if w := c.Size().Get().Width - 32; w < panelW {
		panelW = max(w, 240)
	}
	t := &a.motionTuner
	t.ensure(c)
	if !t.open {
		return
	}
	th := c.Theme()
	ui.Overlay(func() {
		ui.Column().Key("motion-tuner").Style(
			s.Position(s.Absolute), s.Right(16), s.Bottom(16), s.Width(panelW), s.MaxHeight(680),
			s.Padding(jui.Space16), s.Gap(jui.Space8), s.Radius(jui.RadiusLG),
			s.Background(jui.RaisedSurface(th)), s.BorderWidth(0.5), s.BorderColor(th.Border),
			s.Shadow(s.BoxShadow{Y: 14, Blur: 38, Spread: -8, Color: s.RGBA(0, 0, 0, 0.35)}),
			jui.DialogMotion(),
		).Label("motion tuning panel").Children(func() {
			a.motionTunerHeader()
			a.motionTunerControls()
			a.motionTunerCurve()
			a.motionTunerPreview()
		})
	})
}

func tunerButton(label string, primary bool, fn func()) ui.Element {
	b := ui.ButtonBase().Label(label).Style(
		s.Height(26), s.Padding(0, jui.Space12), s.Radius(jui.RadiusSM), s.Align(s.Center), s.Justify(s.Center),
		s.Background(s.Palette.Surface), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
	)
	if primary {
		b.Style(s.Background(s.Palette.Accent), s.TextColor(s.Palette.AccentText), s.BorderColor(s.Palette.Accent))
	}
	b.Children(func() {
		ui.Text(label).Style(s.FontSize(textSize(textInterface, -0.5)), s.FontWeight(500), s.SingleLine(true))
	})
	b.OnClick(fn)
	return b
}

func (a *App) motionTunerHeader() {
	t := &a.motionTuner
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(jui.Space8)).Children(func() {
		ui.Text("Motion tuning").Style(s.FontSize(textSize(textInterface, 1)), s.FontWeight(600), s.TextColor(s.Palette.Text), s.Grow(1))
		if jui.KindDirty(tunerKindOf(t.kind.Peek())) {
			tunerButton("Reset", false, func() {
				jui.ResetMotion(tunerKindOf(t.kind.Peek()))
				t.previewGen++
				a.publishUI()
			})
		}
		tunerButton("Replay", false, func() {
			t.previewGen++
			a.publishUI()
		})
		tunerButton("Copy", false, func() {
			ui.Current().WriteClipboard(jui.TokenSnippet())
			ui.Current().Toast(i18n.T("Motion tokens copied", "动效令牌已复制"))
		})
		tunerButton("×", false, func() {
			t.open = false
			a.publishUI()
		})
	})
}

func (a *App) motionTunerControls() {
	t := &a.motionTuner
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(jui.Space8)).Children(func() {
		ui.Text("Speed").Style(s.FontSize(textSize(textInterface, -0.5)), s.TextColor(s.Palette.TextMuted))
		ui.Segmented(t.speed, "1×", "0.25×").OnChange(func() {
			speed := 1.0
			if t.speed.Peek() == 1 {
				speed = 0.25
			}
			jui.UpdateMotion(func(v *jui.MotionValues) { v.Speed = speed })
			t.previewGen++
			a.publishUI()
		})
		ui.Spacer()
	})
	tabs := ui.Tabs(t.kind, tunerKindLabels...)
	tabs.Style(s.Width(s.Fill), s.Gap(jui.SpaceTight))
	tabs.OnChange(func() {
		t.previewGen++
		a.publishUI()
	})
	kindIdx := t.kind.Peek()
	v := jui.Motion()
	for _, row := range tunerRows(kindIdx) {
		cur := row.get(v)
		sig := t.rowSignal(fmt.Sprintf("%d:%s", kindIdx, row.key), cur)
		if math.Abs(sig.Peek()-cur) > 1e-6 {
			sig.Set(cur)
		}
		r := row
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(jui.Space8)).Children(func() {
			ui.Text(r.label).Style(s.Width(96), s.FontSize(textSize(textInterface, -0.5)), s.TextColor(s.Palette.Text), s.SingleLine(true))
			ui.Box().Style(s.Width(160), s.Height(20), s.Position(s.Relative), s.NoShrink(true)).Children(func() {
				sl := ui.Slider(sig, r.min, r.max)
				sl.Style(s.Width(160))
				sl.Label(r.label)
				sl.OnChange(func() {
					x := sig.Peek()
					jui.UpdateMotion(func(m *jui.MotionValues) { r.set(m, x) })
					t.previewGen++
					a.publishUI()
				})
				frac := float32((r.def - r.min) / (r.max - r.min))
				ui.Box().Style(
					s.Position(s.Absolute), s.Left(10+frac*140), s.Top(15), s.Width(1.5), s.Height(5),
					s.Background(s.Palette.TextMuted),
				)
			})
			ui.Box().Style(
				s.Width(64), s.Height(22), s.Align(s.Center), s.Justify(s.End), s.Padding(0, jui.Space8),
				s.Radius(jui.RadiusXS), s.Background(s.Palette.Surface), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
			).Children(func() {
				ui.Text(r.show(sig.Peek())).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -1)), s.TextColor(s.Palette.Text), s.SingleLine(true))
			})
		})
	}
}

func tunerCurveSample(kind int, v jui.MotionValues) (values []float64, totalMs float64) {
	dur := 360.0 / v.Speed
	var ease ui.Easing
	spring := ui.SpringOptions{}
	useSpring := false
	total := 360.0
	switch tunerKindOf(kind) {
	case jui.MotionMenu:
		ease, total = jui.MenuCurve(v.MenuBounceY), 360
	case jui.MotionSubmenu:
		ease, total = jui.MenuCurve(v.SubmenuBounceY), 360
	case jui.MotionPanel:
		useSpring, spring, total = true, jui.PanelSpring(v.PanelDamping), 320
	case jui.MotionPreview:
		useSpring, spring, total = true, jui.PreviewSpring(v.PreviewDamping), 560
	case jui.MotionToast:
		useSpring, spring, total = true, jui.ToastSpring(), 420
	case jui.MotionTooltip:
		ease, total = jui.FastOut(), v.TooltipDuration
	case jui.MotionToolbar:
		ease, total = jui.FastOut(), 160
	case jui.MotionAccordion:
		ease, total = jui.FastOut(), v.AccordionDuration
	case jui.MotionList:
		ease, total = jui.FastOut(), v.ListDuration
	default:
		ease, total = jui.FastOut(), v.TabDuration
	}
	totalMs = total / v.Speed
	if totalMs < 40 {
		totalMs = 40
	}
	n := 96
	values = make([]float64, n+1)
	for i := 0; i <= n; i++ {
		x := float64(i) / float64(n)
		if useSpring {
			values[i] = spring.Progress(time.Duration(x * totalMs * float64(time.Millisecond)))
		} else {
			values[i] = float64(ease(float32(x)))
		}
	}
	_ = dur
	return values, totalMs
}

func (a *App) motionTunerCurve() {
	t := &a.motionTuner
	kindIdx := t.kind.Peek()
	v := jui.Motion()
	values, totalMs := tunerCurveSample(kindIdx, v)
	peak := 0.0
	peakAt := 0
	for i, val := range values {
		if val > peak {
			peak, peakAt = val, i
		}
	}
	peakMs := float64(peakAt) / float64(len(values)-1) * totalMs
	caption := fmt.Sprintf("settles at %.0fms", totalMs)
	if peak > 1.002 {
		caption = fmt.Sprintf("peak +%.1f%% · %.0fms", (peak-1)*100, peakMs)
	}
	ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space4)).Children(func() {
		ui.Box().Style(s.Width(s.Fill), s.Height(96), s.Radius(jui.RadiusSM), s.Background(s.Palette.Surface), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border)).Draw(func(p *ui.Painter, r ui.Rect) {
			pad := float32(8)
			w, h := r.W-2*pad, r.H-2*pad
			ymax := 1.08
			if peak > ymax {
				ymax = peak * 1.06
			}
			// baseline at 1
			var base ui.Path
			base.MoveTo(r.X+pad, r.Y+pad+h-float32(1/ymax)*h)
			base.LineTo(r.X+pad+w, r.Y+pad+h-float32(1/ymax)*h)
			p.StrokePath(&base, 1, s.Palette.Border)
			var path ui.Path
			for i, val := range values {
				x := r.X + pad + float32(float64(i)/float64(len(values)-1))*w
				y := r.Y + pad + h - float32(val/ymax)*h
				if i == 0 {
					path.MoveTo(x, y)
				} else {
					path.LineTo(x, y)
				}
			}
			p.StrokePath(&path, 2, s.Palette.Text)
			if peak > 1.002 {
				x := r.X + pad + float32(float64(peakAt)/float64(len(values)-1))*w
				y := r.Y + pad + h - float32(peak/ymax)*h
				p.Fill(ui.Rect{X: x - 3, Y: y - 3, W: 6, H: 6}, s.Palette.Accent, 3)
			}
		})
		ui.Text(caption).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -1)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
	})
}

func (a *App) motionTunerPreview() {
	t := &a.motionTuner
	th := ui.Current().Theme()
	kindIdx := t.kind.Peek()
	kind := tunerKindOf(kindIdx)
	key := fmt.Sprintf("tuner-preview-%d-%d", kindIdx, t.previewGen)
	v := jui.Motion()
	stage := func(child func()) {
		ui.Box().Style(
			s.Width(s.Fill), s.Height(110), s.Align(s.Center), s.Justify(s.Center),
			s.Background(th.Background), s.Radius(jui.RadiusSM), s.BorderWidth(0.5), s.BorderColor(th.Border),
			s.Overflow(s.Clip),
		).Children(child)
	}
	labelStyle := s.FontSize(textSize(textInterface, -0.5))
	stage(func() {
		switch kind {
		case jui.MotionMenu, jui.MotionSubmenu:
			st := jui.MenuStyle()
			if kind == jui.MotionSubmenu {
				st = jui.SubmenuStyle()
			}
			ui.Column().Key(key).Style(st, s.Width(168), s.Padding(jui.Space8), s.Gap(jui.Space4), s.Radius(jui.RadiusSM),
				s.Background(jui.RaisedSurface(th)), s.BorderWidth(0.5), s.BorderColor(th.Border)).Children(func() {
				ui.Text("Rename").Style(labelStyle, s.TextColor(th.Text))
				ui.Text("Duplicate").Style(labelStyle, s.TextColor(th.TextMuted))
			})
		case jui.MotionPanel:
			ui.Box().Key(key).Style(jui.DialogMotion(), s.Width(220), s.Height(64), s.Radius(jui.RadiusMD),
				s.Background(jui.RaisedSurface(th)), s.BorderWidth(0.5), s.BorderColor(th.Border),
				s.Align(s.Center), s.Justify(s.Center)).Children(func() {
				ui.Text("Centred panel").Style(labelStyle, s.TextColor(th.Text))
			})
		case jui.MotionPreview:
			ui.Box().Key(key).Style(jui.PreviewMotion(), s.Origin(0.5, 0.5), s.Width(150), s.Height(68), s.Radius(jui.RadiusSM),
				s.Background(jui.RaisedSurface(th)), s.BorderWidth(0.5), s.BorderColor(th.Border),
				s.Align(s.Center), s.Justify(s.Center)).Children(func() {
				ui.Text("Preview").Style(labelStyle, s.TextColor(th.Text))
			})
		case jui.MotionToolbar:
			ui.Column().Key(key).Style(jui.ToolbarMotion(), s.Padding(jui.Space8), s.Gap(jui.Space4), s.Radius(jui.RadiusMD),
				s.Background(jui.RaisedSurface(th)), s.BorderWidth(0.5), s.BorderColor(th.Border)).Children(func() {
				ui.Row().Style(jui.ToolbarContentMotion(), s.Gap(jui.Space8)).Children(func() {
					for _, label := range []string{"B", "I", "U"} {
						ui.Box().Style(s.Width(24), s.Height(24), s.Radius(jui.RadiusXS), s.Background(th.Surface),
							s.Align(s.Center), s.Justify(s.Center)).Children(func() {
							ui.Text(label).Style(labelStyle, s.TextColor(th.Text))
						})
					}
				})
			})
		case jui.MotionTooltip:
			ui.Box().Key(key).Style(jui.TooltipMotion(), s.Padding(jui.Space4, jui.Space12), s.Radius(jui.RadiusSM),
				s.Background(th.Inverse), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
				ui.Text("Tooltip").Style(labelStyle, s.TextColor(th.InverseText))
			})
		case jui.MotionAccordion:
			ui.Column().Key(key).Style(jui.AccordionPanelMotion(), s.Width(220), s.Padding(jui.Space8), s.Gap(jui.Space4), s.Radius(jui.RadiusSM),
				s.Background(jui.RaisedSurface(th)), s.BorderWidth(0.5), s.BorderColor(th.Border), s.Overflow(s.Clip)).Children(func() {
				ui.Box().Style(jui.AccordionContentMotion(), s.Width(s.Fill)).Children(func() {
					ui.Text("Expanding section content").Style(labelStyle, s.TextColor(th.Text))
				})
			})
		case jui.MotionList:
			ui.Row().Style(s.Gap(jui.Space8), s.Wrap(true)).Children(func() {
				for i := range 8 {
					ui.Box().Key(fmt.Sprintf("%s-%d", key, i)).Style(jui.ListItemMotion(i), s.Width(30), s.Height(30), s.Radius(jui.RadiusSM),
						s.Background(th.SurfaceHover), s.BorderWidth(0.5), s.BorderColor(th.Border),
						s.Align(s.Center), s.Justify(s.Center)).Children(func() {
						ui.Text(fmt.Sprintf("%d", i+1)).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -1)), s.TextColor(th.TextMuted))
					})
				}
			})
		case jui.MotionToast:
			ui.Box().Key(key).Style(jui.ToastMotion(), s.Padding(jui.Space8, jui.Space16), s.Radius(jui.RadiusSM),
				s.Background(th.Inverse), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
				ui.Text("Saved").Style(labelStyle, s.TextColor(th.InverseText))
			})
		default:
			ui.Box().Key(key).Style(jui.PageInMotion(), s.Width(200), s.Height(60), s.Radius(jui.RadiusSM),
				s.Background(jui.RaisedSurface(th)), s.BorderWidth(0.5), s.BorderColor(th.Border),
				s.Align(s.Center), s.Justify(s.Center)).Children(func() {
				ui.Text("Page / tab panel").Style(labelStyle, s.TextColor(th.Text))
			})
		}
	})
	_ = v
}
