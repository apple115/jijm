package ui

import (
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type MotionKind uint8

const (
	MotionMenu MotionKind = iota
	MotionSubmenu
	MotionPanel
	MotionPreview
	MotionToolbar
	MotionTooltip
	MotionAccordion
	MotionList
	MotionToast
	MotionTab
	MotionKindCount
)

type MotionValues struct {
	Speed float64

	MenuSquash    float64
	MenuOffset    float64
	MenuBounceY   float64
	SubmenuSquash float64
	SubmenuOffset float64

	SubmenuBounceY float64

	PanelScale   float64
	PanelDamping float64

	PreviewScale   float64
	PreviewDamping float64

	ToolbarLag   float64
	ToolbarSlide float64

	TooltipDuration float64
	TooltipOffset   float64
	TooltipStagger  float64

	AccordionDuration float64
	AccordionOffset   float64
	AccordionStagger  float64

	ListDuration float64
	ListOffset   float64
	ListStagger  float64

	ToastDuration float64
	ToastOffset   float64
	ToastStagger  float64

	TabDuration float64
	TabOffset   float64
	TabStagger  float64
}

func MotionDefaults() MotionValues {
	return MotionValues{
		Speed:             1,
		MenuSquash:        0.86,
		MenuOffset:        6,
		MenuBounceY:       1.45,
		SubmenuSquash:     0.88,
		SubmenuOffset:     8,
		SubmenuBounceY:    1.45,
		PanelScale:        0.94,
		PanelDamping:      0.68,
		PreviewScale:      0.78,
		PreviewDamping:    26,
		ToolbarLag:        30,
		ToolbarSlide:      10,
		TooltipDuration:   140,
		TooltipOffset:     4,
		TooltipStagger:    25,
		AccordionDuration: 280,
		AccordionOffset:   6,
		AccordionStagger:  40,
		ListDuration:      240,
		ListOffset:        8,
		ListStagger:       30,
		ToastDuration:     360,
		ToastOffset:       12,
		ToastStagger:      0,
		TabDuration:       240,
		TabOffset:         8,
		TabStagger:        25,
	}
}

var motionStore = struct {
	mu sync.RWMutex
	v  MotionValues
}{v: MotionDefaults()}

func Motion() MotionValues {
	motionStore.mu.RLock()
	defer motionStore.mu.RUnlock()
	return motionStore.v
}

func UpdateMotion(fn func(*MotionValues)) {
	motionStore.mu.Lock()
	defer motionStore.mu.Unlock()
	fn(&motionStore.v)
	clampMotion(&motionStore.v)
}

func ResetMotion(kind MotionKind) {
	d := MotionDefaults()
	UpdateMotion(func(v *MotionValues) {
		speed := v.Speed
		switch kind {
		case MotionMenu:
			v.MenuSquash, v.MenuOffset, v.MenuBounceY = d.MenuSquash, d.MenuOffset, d.MenuBounceY
		case MotionSubmenu:
			v.SubmenuSquash, v.SubmenuOffset, v.SubmenuBounceY = d.SubmenuSquash, d.SubmenuOffset, d.SubmenuBounceY
		case MotionPanel:
			v.PanelScale, v.PanelDamping = d.PanelScale, d.PanelDamping
		case MotionPreview:
			v.PreviewScale, v.PreviewDamping = d.PreviewScale, d.PreviewDamping
		case MotionToolbar:
			v.ToolbarLag, v.ToolbarSlide = d.ToolbarLag, d.ToolbarSlide
		case MotionTooltip:
			v.TooltipDuration, v.TooltipOffset, v.TooltipStagger = d.TooltipDuration, d.TooltipOffset, d.TooltipStagger
		case MotionAccordion:
			v.AccordionDuration, v.AccordionOffset, v.AccordionStagger = d.AccordionDuration, d.AccordionOffset, d.AccordionStagger
		case MotionList:
			v.ListDuration, v.ListOffset, v.ListStagger = d.ListDuration, d.ListOffset, d.ListStagger
		case MotionToast:
			v.ToastDuration, v.ToastOffset, v.ToastStagger = d.ToastDuration, d.ToastOffset, d.ToastStagger
		case MotionTab:
			v.TabDuration, v.TabOffset, v.TabStagger = d.TabDuration, d.TabOffset, d.TabStagger
		}
		v.Speed = speed
	})
}

func KindDirty(kind MotionKind) bool {
	v, d := Motion(), MotionDefaults()
	switch kind {
	case MotionMenu:
		return v.MenuSquash != d.MenuSquash || v.MenuOffset != d.MenuOffset || v.MenuBounceY != d.MenuBounceY
	case MotionSubmenu:
		return v.SubmenuSquash != d.SubmenuSquash || v.SubmenuOffset != d.SubmenuOffset || v.SubmenuBounceY != d.SubmenuBounceY
	case MotionPanel:
		return v.PanelScale != d.PanelScale || v.PanelDamping != d.PanelDamping
	case MotionPreview:
		return v.PreviewScale != d.PreviewScale || v.PreviewDamping != d.PreviewDamping
	case MotionToolbar:
		return v.ToolbarLag != d.ToolbarLag || v.ToolbarSlide != d.ToolbarSlide
	case MotionTooltip:
		return v.TooltipDuration != d.TooltipDuration || v.TooltipOffset != d.TooltipOffset || v.TooltipStagger != d.TooltipStagger
	case MotionAccordion:
		return v.AccordionDuration != d.AccordionDuration || v.AccordionOffset != d.AccordionOffset || v.AccordionStagger != d.AccordionStagger
	case MotionList:
		return v.ListDuration != d.ListDuration || v.ListOffset != d.ListOffset || v.ListStagger != d.ListStagger
	case MotionToast:
		return v.ToastDuration != d.ToastDuration || v.ToastOffset != d.ToastOffset || v.ToastStagger != d.ToastStagger
	case MotionTab:
		return v.TabDuration != d.TabDuration || v.TabOffset != d.TabOffset || v.TabStagger != d.TabStagger
	}
	return false
}

func motionReduced() (reduced bool) {
	defer func() {
		if recover() != nil {
			reduced = false
		}
	}()
	c := ui.Current()
	return c != nil && ui.Untrack(func() bool { return c.Preferences().ReduceMotion })
}

func reducedMotion() s.Attr {
	v := Motion()
	return s.Of(
		s.Enter(s.Opacity(0)),
		s.Exit(s.Opacity(0)),
		ui.Animate(&ui.Transition{
			Animation:    ui.Animation{Duration: scaled(120, v.Speed), Ease: ui.EaseOut},
			ExitDuration: scaled(120, v.Speed),
			ExitEase:     EaseInLeave(),
			Opacity:      true,
		}),
	)
}

func staggerDelay(ms float64) time.Duration {
	if motionReduced() || ms <= 0 {
		return 0
	}
	return scaled(ms, Motion().Speed)
}

func clamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func clampMotion(v *MotionValues) {
	v.Speed = clamp(v.Speed, 0.5, 2)
	v.MenuSquash = clamp(v.MenuSquash, 0.5, 1)
	v.MenuOffset = clamp(v.MenuOffset, 0, 24)
	v.MenuBounceY = clamp(v.MenuBounceY, 1, 2.2)
	v.SubmenuSquash = clamp(v.SubmenuSquash, 0.5, 1)
	v.SubmenuOffset = clamp(v.SubmenuOffset, 0, 24)
	v.SubmenuBounceY = clamp(v.SubmenuBounceY, 1, 2.2)
	v.PanelScale = clamp(v.PanelScale, 0.6, 1)
	v.PanelDamping = clamp(v.PanelDamping, 0.35, 1)
	v.PreviewScale = clamp(v.PreviewScale, 0.5, 1)
	v.PreviewDamping = clamp(v.PreviewDamping, 16, 50)
	v.ToolbarLag = clamp(v.ToolbarLag, 0, 120)
	v.ToolbarSlide = clamp(v.ToolbarSlide, 0, 40)
	v.TooltipDuration = clamp(v.TooltipDuration, 60, 600)
	v.TooltipOffset = clamp(v.TooltipOffset, 0, 16)
	v.TooltipStagger = clamp(v.TooltipStagger, 0, 80)
	v.AccordionDuration = clamp(v.AccordionDuration, 120, 600)
	v.AccordionOffset = clamp(v.AccordionOffset, 0, 24)
	v.AccordionStagger = clamp(v.AccordionStagger, 0, 120)
	v.ListDuration = clamp(v.ListDuration, 120, 600)
	v.ListOffset = clamp(v.ListOffset, 0, 24)
	v.ListStagger = clamp(v.ListStagger, 0, 80)
	v.ToastDuration = clamp(v.ToastDuration, 150, 800)
	v.ToastOffset = clamp(v.ToastOffset, 0, 32)
	v.ToastStagger = clamp(v.ToastStagger, 0, 80)
	v.TabDuration = clamp(v.TabDuration, 120, 600)
	v.TabOffset = clamp(v.TabOffset, 0, 24)
	v.TabStagger = clamp(v.TabStagger, 0, 80)
}

func scaled(ms float64, speed float64) time.Duration {
	if speed <= 0 {
		speed = 1
	}
	return time.Duration(ms / speed * float64(time.Millisecond))
}

func SpeedScale(d time.Duration) time.Duration {
	speed := Motion().Speed
	if speed <= 0 {
		speed = 1
	}
	return time.Duration(float64(d) / speed)
}

func FastOut() ui.Easing { return ui.CubicBezier(0.22, 1, 0.36, 1) }

func EaseInLeave() ui.Easing { return ui.CubicBezier(0.4, 0, 1, 1) }

func MenuCurve(y1 float64) ui.Easing {
	return ui.CubicBezier(0.2, float32(y1), 0.35, 1)
}

func RecedeCurve() ui.Easing { return ui.CubicBezier(0.2, 0.9, 0.1, 1) }

func OvershootPercent(y1 float64) float64 {
	cy := 3 * y1
	by := 3*(1-y1) - cy
	ay := 1 - cy - by
	peak := 0.0
	for i := 0; i <= 400; i++ {
		t := float64(i) / 400
		y := ((ay*t+by)*t + cy) * t
		if y > peak {
			peak = y
		}
	}
	return (peak - 1) * 100
}

func PanelSpring(ratio float64) ui.SpringOptions {
	z := clamp(ratio, 0.35, 1)
	wn := 4 / (z * 0.18)
	return ui.SpringOptions{Mass: 1, Stiffness: wn * wn, Damping: 2 * z * wn}
}

func PreviewSpring(damping float64) ui.SpringOptions {
	return ui.SpringOptions{Mass: 1, Stiffness: 600, Damping: clamp(damping, 16, 50)}
}

func ToastSpring() ui.SpringOptions {
	return ui.SpringOptions{Mass: 1, Stiffness: 600, Damping: 30}
}

func PreviewButtonSpring() ui.SpringOptions {
	return ui.SpringOptions{Mass: 1, Stiffness: 640, Damping: 38}
}

func MenuStyle() s.Attr { return MenuStyleAt(0, 0) }

func MenuStyleAt(originX, originY float32) s.Attr {
	if motionReduced() {
		return reducedMotion()
	}
	v := Motion()
	off := float32(v.MenuOffset)
	enterY, exitY := -off, -off*0.5
	if originY > 0.5 {
		enterY, exitY = off, off*0.5
	}
	return s.Of(
		s.Origin(originX, originY),
		s.Enter(s.Opacity(0), s.Y(enterY), s.ScaleX(0.96), s.ScaleY(float32(v.MenuSquash))),
		s.Exit(s.Opacity(0), s.Y(exitY), s.ScaleX(0.98), s.ScaleY(0.95)),
		ui.Animate(&ui.Transition{
			Animation:    ui.Animation{Duration: scaled(360, v.Speed), Ease: MenuCurve(v.MenuBounceY)},
			ExitDuration: scaled(150, v.Speed),
			ExitEase:     EaseInLeave(),
			Opacity:      true,
			Pose:         true,
			Flip:         true,
		}),
	)
}

func MenuStyleForPlacement(p ui.Placement) s.Attr {
	if motionReduced() {
		return reducedMotion()
	}
	alignF := func() float32 {
		switch p.Align {
		case s.End:
			return 1
		case s.Start:
			return 0
		default:
			return 0.5
		}
	}
	v := Motion()
	off := float32(v.MenuOffset)
	var ox, oy, enterX, enterY float32
	switch p.Side {
	case ui.SideTop:
		ox, oy, enterY = alignF(), 1, off
	case ui.SideRight:
		ox, oy, enterX = 0, alignF(), -off
	case ui.SideLeft:
		ox, oy, enterX = 1, alignF(), off
	default:
		ox, oy, enterY = alignF(), 0, -off
	}
	exitX, exitY := enterX*0.5, enterY*0.5
	return s.Of(
		s.Origin(ox, oy),
		s.Enter(s.Opacity(0), s.X(enterX), s.Y(enterY), s.ScaleX(0.96), s.ScaleY(float32(v.MenuSquash))),
		s.Exit(s.Opacity(0), s.X(exitX), s.Y(exitY), s.ScaleX(0.98), s.ScaleY(0.95)),
		ui.Animate(&ui.Transition{
			Animation:    ui.Animation{Duration: scaled(360, v.Speed), Ease: MenuCurve(v.MenuBounceY)},
			ExitDuration: scaled(150, v.Speed),
			ExitEase:     EaseInLeave(),
			Opacity:      true,
			Pose:         true,
			Flip:         true,
		}),
	)
}

func SubmenuStyle() s.Attr { return SubmenuStyleAt(0) }

func SubmenuStyleAt(originX float32) s.Attr {
	if motionReduced() {
		return reducedMotion()
	}
	v := Motion()
	off := float32(v.SubmenuOffset)
	enterX, exitX := -off, -off*0.5
	if originX > 0.5 {
		enterX, exitX = off, off*0.5
	}
	return s.Of(
		s.Origin(originX, 0.5),
		s.Enter(s.Opacity(0), s.X(enterX), s.ScaleX(float32(v.SubmenuSquash)), s.ScaleY(0.98)),
		s.Exit(s.Opacity(0), s.X(exitX), s.ScaleX(0.96), s.ScaleY(0.99)),
		ui.Animate(&ui.Transition{
			Animation:    ui.Animation{Duration: scaled(360, v.Speed), Ease: MenuCurve(v.SubmenuBounceY)},
			ExitDuration: scaled(150, v.Speed),
			ExitEase:     EaseInLeave(),
			Opacity:      true,
			Pose:         true,
			Flip:         true,
		}),
	)
}

func PopoverMotion() s.Attr { return MenuStyle() }

func DialogMotion() s.Attr {
	if motionReduced() {
		return reducedMotion()
	}
	v := Motion()
	return s.Of(
		s.Origin(0.5, 0.5),
		s.Enter(s.Opacity(0), s.Y(8), s.Scale(float32(v.PanelScale))),
		s.Exit(s.Opacity(0), s.Y(4), s.Scale(0.97)),
		ui.Animate(&ui.Transition{
			Animation:    ui.Animation{Spring: PanelSpring(v.PanelDamping)},
			ExitDuration: scaled(150, v.Speed),
			ExitEase:     EaseInLeave(),
			Opacity:      true,
			Pose:         true,
		}),
	)
}

func PreviewMotion() s.Attr {
	if motionReduced() {
		return reducedMotion()
	}
	v := Motion()
	return s.Of(
		s.Enter(s.Opacity(0), s.Scale(float32(v.PreviewScale))),
		s.Exit(s.Opacity(0), s.Scale(0.9)),
		ui.Animate(&ui.Transition{
			Animation:    ui.Animation{Spring: PreviewSpring(v.PreviewDamping)},
			ExitDuration: scaled(150, v.Speed),
			ExitEase:     EaseInLeave(),
			Opacity:      true,
			Pose:         true,
		}),
	)
}

func PreviewButtonMotion() s.Attr {
	if motionReduced() {
		return reducedMotion()
	}
	return s.Of(
		s.Enter(s.Opacity(0), s.Scale(0.7)),
		ui.Animate(&ui.Transition{
			Animation: ui.Animation{Spring: PreviewButtonSpring(), Delay: staggerDelay(60)},
			Opacity:   true,
			Pose:      true,
		}),
	)
}

func TooltipMotion() s.Attr {
	if motionReduced() {
		return reducedMotion()
	}
	v := Motion()
	off := float32(v.TooltipOffset)
	d := scaled(v.TooltipDuration, v.Speed)
	return s.Of(
		s.Origin(0.5, 0.5),
		s.Enter(s.Opacity(0), s.Y(off), s.Scale(0.97)),
		s.Exit(s.Opacity(0), s.Y(off*0.6), s.Scale(0.985)),
		ui.Animate(&ui.Transition{
			Animation:    ui.Animation{Duration: d, Ease: FastOut()},
			ExitDuration: scaled(100, v.Speed),
			ExitEase:     EaseInLeave(),
			Opacity:      true,
			Pose:         true,
			Flip:         true,
		}),
	)
}

func HoverCardMotion() s.Attr {
	if motionReduced() {
		return reducedMotion()
	}
	v := Motion()
	off := float32(v.TooltipOffset)
	d := scaled(v.TooltipDuration, v.Speed)
	return s.Of(
		s.Origin(0, 0.5),
		s.Enter(s.Opacity(0), s.X(-off), s.Scale(0.97)),
		s.Exit(s.Opacity(0), s.X(-off*0.5), s.Scale(0.985)),
		ui.Animate(&ui.Transition{
			Animation:    ui.Animation{Duration: d, Ease: FastOut()},
			ExitDuration: scaled(100, v.Speed),
			ExitEase:     EaseInLeave(),
			Opacity:      true,
			Pose:         true,
		}),
	)
}

func AccordionPanelMotion() s.Attr {
	if motionReduced() {
		return reducedMotion()
	}
	v := Motion()
	return s.Of(
		s.Enter(s.Collapse(true), s.Opacity(0)),
		s.Exit(s.Collapse(true), s.Opacity(0)),
		ui.Animate(&ui.Transition{
			Animation:    ui.Animation{Duration: scaled(v.AccordionDuration, v.Speed), Ease: FastOut()},
			ExitDuration: scaled(200, v.Speed),
			ExitEase:     EaseInLeave(),
			Opacity:      true,
		}),
	)
}

func AccordionContentMotion() s.Attr {
	if motionReduced() {
		return reducedMotion()
	}
	v := Motion()
	off := float32(v.AccordionOffset)
	return s.Of(
		s.Enter(s.Opacity(0), s.Y(-off)),
		s.Exit(s.Opacity(0)),
		ui.Animate(&ui.Transition{
			Animation: ui.Animation{
				Duration: scaled(max(120, v.AccordionDuration-v.AccordionStagger), v.Speed),
				Delay:    staggerDelay(v.AccordionStagger),
				Ease:     FastOut(),
			},
			ExitDuration: scaled(120, v.Speed),
			ExitEase:     EaseInLeave(),
			Opacity:      true,
			Pose:         true,
		}),
	)
}

func MenuItemMotion(index int) s.Attr {
	if motionReduced() {
		return reducedMotion()
	}
	v := Motion()
	if index < 0 {
		index = 0
	}
	if index > 7 {
		index = 7
	}
	return s.Of(
		s.Enter(s.Opacity(0), s.Y(4)),
		ui.Animate(&ui.Transition{
			Animation: ui.Animation{
				Duration: scaled(160, v.Speed),
				Delay:    staggerDelay(float64(index) * v.ListStagger),
				Ease:     FastOut(),
			},
			Opacity: true,
			Pose:    true,
		}),
	)
}

func ListItemMotion(index int) s.Attr {
	if motionReduced() {
		return reducedMotion()
	}
	v := Motion()
	if index < 0 {
		index = 0
	}
	if index > 7 {
		index = 7
	}
	return s.Of(
		s.Enter(s.Opacity(0), s.Y(float32(v.ListOffset))),
		s.Exit(s.Opacity(0)),
		ui.Animate(&ui.Transition{
			Animation: ui.Animation{
				Duration: scaled(v.ListDuration, v.Speed),
				Delay:    staggerDelay(float64(index) * v.ListStagger),
				Ease:     FastOut(),
			},
			ExitDuration: scaled(140, v.Speed),
			ExitEase:     EaseInLeave(),
			Opacity:      true,
			Pose:         true,
			Position:     true,
		}),
	)
}

func ListRowMotion(index int) s.Attr {
	if motionReduced() {
		return reducedMotion()
	}
	v := Motion()
	index = StaggerIndex(index)
	return s.Of(
		s.Enter(s.Opacity(0), s.Y(float32(v.ListOffset))),
		s.Exit(s.Opacity(0), s.Height(0)),
		ui.Animate(&ui.Transition{
			Animation: ui.Animation{
				Duration: scaled(v.ListDuration, v.Speed),
				Delay:    staggerDelay(float64(index) * v.ListStagger),
				Ease:     FastOut(),
			},
			ExitDuration: scaled(160, v.Speed),
			ExitEase:     FastOut(),
			ExitDelay:    -1,
			Opacity:      true,
			Pose:         true,
			Height:       true,
			Position:     true,
		}),
	)
}

func StaggerIndex(i int) int {
	if i < 0 {
		return 0
	}
	if i > 7 {
		return 7
	}
	return i
}

func ListRowExitMotion() s.Attr {
	v := Motion()
	if motionReduced() {
		return reducedMotion()
	}
	return s.Of(
		s.Exit(s.Opacity(0), s.Height(0)),
		ui.Animate(&ui.Transition{
			Animation:    ui.Animation{Duration: scaled(v.ListDuration, v.Speed), Ease: FastOut()},
			ExitDuration: scaled(150, v.Speed),
			ExitEase:     FastOut(),
			Height:       true,
			Opacity:      true,
			Position:     true,
		}),
	)
}

func ChipMotion() s.Attr {
	v := Motion()
	if motionReduced() {
		return reducedMotion()
	}
	return s.Of(
		s.Enter(s.Opacity(0), s.Y(4)),
		s.Exit(s.Opacity(0), s.Height(0), s.Scale(0.9)),
		ui.Animate(&ui.Transition{
			Animation:    ui.Animation{Duration: scaled(160, v.Speed), Ease: FastOut()},
			ExitDuration: scaled(140, v.Speed),
			ExitEase:     FastOut(),
			Height:       true,
			Opacity:      true,
			Pose:         true,
			Position:     true,
		}),
	)
}

func ToastMotion() s.Attr {
	if motionReduced() {
		return reducedMotion()
	}
	v := Motion()
	off := float32(v.ToastOffset)
	return s.Of(
		s.Enter(s.Opacity(0), s.Y(off), s.Scale(0.96)),
		s.Exit(s.Opacity(0), s.Y(off*0.5), s.Scale(0.97)),
		ui.Animate(&ui.Transition{
			Animation:    ui.Animation{Spring: ToastSpring()},
			ExitDuration: scaled(150, v.Speed),
			ExitEase:     EaseInLeave(),
			Opacity:      true,
			Pose:         true,
			Position:     true,
		}),
	)
}

func DrawerMotion() s.Attr {
	if motionReduced() {
		return reducedMotion()
	}
	v := Motion()
	return s.Of(
		s.Enter(s.Collapse(true), s.Opacity(0), s.Y(16)),
		s.Exit(s.Collapse(true), s.Opacity(0), s.Y(10)),
		ui.Animate(&ui.Transition{
			Animation:    ui.Animation{Duration: scaled(v.TabDuration, v.Speed), Ease: FastOut()},
			ExitDuration: scaled(180, v.Speed),
			ExitEase:     EaseInLeave(),
			Opacity:      true,
			Pose:         true,
		}),
	)
}

func ToolbarMotion() s.Attr {
	if motionReduced() {
		return reducedMotion()
	}
	v := Motion()
	return s.Of(
		s.Origin(0.5, 1),
		s.Enter(s.Opacity(0), s.Y(-3), s.Scale(0.96)),
		s.Exit(s.Opacity(0), s.Y(-2), s.Scale(0.98)),
		ui.Animate(&ui.Transition{
			Animation:    ui.Animation{Duration: scaled(160, v.Speed), Ease: FastOut()},
			ExitDuration: scaled(120, v.Speed),
			ExitEase:     EaseInLeave(),
			Opacity:      true,
			Pose:         true,
		}),
	)
}

func ToolbarContentMotion() s.Attr {
	if motionReduced() {
		return reducedMotion()
	}
	v := Motion()
	off := float32(v.ToolbarSlide)
	return s.Of(
		s.Enter(s.Opacity(0.72), s.X(-off)),
		s.Exit(s.Opacity(0)),
		ui.Animate(&ui.Transition{
			Animation: ui.Animation{
				Duration: scaled(280, v.Speed),
				Delay:    staggerDelay(v.ToolbarLag*2/3 + 30),
				Ease:     FastOut(),
			},
			ExitDuration: scaled(100, v.Speed),
			ExitEase:     EaseInLeave(),
			Opacity:      true,
			Pose:         true,
		}),
	)
}

func BannerMotion() s.Attr {
	if motionReduced() {
		return reducedMotion()
	}
	v := Motion()
	return s.Of(
		s.Enter(s.Opacity(0), s.Collapse(true)),
		s.Exit(s.Opacity(0), s.Collapse(true)),
		ui.Animate(&ui.Transition{
			Animation:    ui.Animation{Duration: scaled(v.ListDuration, v.Speed), Ease: FastOut()},
			ExitDuration: scaled(150, v.Speed),
			ExitEase:     EaseInLeave(),
			Opacity:      true,
		}),
	)
}

func ScaledMs(ms float64) time.Duration { return scaled(ms, Motion().Speed) }

func ScrimMotion() s.Attr {
	if motionReduced() {
		return reducedMotion()
	}
	return s.Of(
		s.Enter(s.Opacity(0)),
		s.Exit(s.Opacity(0)),
		ui.Animate(&ui.Transition{
			Animation:    ui.Animation{Duration: ScaledMs(240), Ease: FastOut()},
			ExitDuration: ScaledMs(150),
			ExitEase:     EaseInLeave(),
			Opacity:      true,
		}),
	)
}

func PageInMotion() s.Attr {
	if motionReduced() {
		return reducedMotion()
	}
	v := Motion()
	off := float32(v.TabOffset)
	return s.Of(
		s.Enter(s.Opacity(0), s.X(off)),
		s.Exit(s.Opacity(0), s.X(-off)),
		ui.Animate(&ui.Transition{
			Animation:    ui.Animation{Duration: scaled(v.TabDuration, v.Speed), Ease: FastOut()},
			ExitDuration: scaled(120, v.Speed),
			ExitEase:     EaseInLeave(),
			Opacity:      true,
			Pose:         true,
		}),
	)
}

func PageOutMotion() s.Attr { return PageInMotion() }

func RecedeMotion(active func() bool) s.Attr {
	if motionReduced() {
		return s.Of()
	}
	return s.Of(
		s.Scale(func() float32 {
			if active() {
				return 0.975
			}
			return 1
		}),
		s.Opacity(func() float32 {
			if active() {
				return 0.92
			}
			return 1
		}),
		ui.Animate(&ui.Transition{
			Animation: ui.Animation{Duration: 360 * time.Millisecond, Ease: RecedeCurve()},
			Pose:      true,
			Opacity:   true,
		}),
	)
}

func ContentLagMotion(delayMs, topToBottomPx float64) s.Attr {
	if motionReduced() {
		return reducedMotion()
	}
	v := Motion()
	return s.Of(
		s.Enter(s.Opacity(0), s.Y(-float32(topToBottomPx))),
		ui.Animate(&ui.Transition{
			Animation: ui.Animation{
				Duration: scaled(220, v.Speed),
				Delay:    staggerDelay(delayMs),
				Ease:     FastOut(),
			},
			Opacity: true,
			Pose:    true,
		}),
	)
}

func TokenSnippet() string {
	v := Motion()
	var b strings.Builder
	b.WriteString("// jijm motion tokens (internal/ui/motion.go)\n")
	b.WriteString("var motionDefaults = MotionValues{\n")
	add := func(name string, val float64, unit string) {
		b.WriteString("\t" + name + ": " + trimFloat(val))
		if unit != "" {
			b.WriteString(" // " + unit)
		}
		b.WriteString(",\n")
	}
	add("Speed", v.Speed, "x")
	add("MenuSquash", v.MenuSquash, "")
	add("MenuOffset", v.MenuOffset, "px")
	add("MenuBounceY", v.MenuBounceY, "cubic-bezier y1; overshoot "+trimFloat(OvershootPercent(v.MenuBounceY))+"%")
	add("SubmenuSquash", v.SubmenuSquash, "")
	add("SubmenuOffset", v.SubmenuOffset, "px")
	add("SubmenuBounceY", v.SubmenuBounceY, "cubic-bezier y1")
	add("PanelScale", v.PanelScale, "")
	add("PanelDamping", v.PanelDamping, "")
	add("PreviewScale", v.PreviewScale, "")
	add("PreviewDamping", v.PreviewDamping, "stiffness 600")
	add("ToolbarLag", v.ToolbarLag, "ms")
	add("ToolbarSlide", v.ToolbarSlide, "px")
	add("TooltipDuration", v.TooltipDuration, "ms")
	add("TooltipOffset", v.TooltipOffset, "px")
	add("TooltipStagger", v.TooltipStagger, "ms")
	add("AccordionDuration", v.AccordionDuration, "ms")
	add("AccordionOffset", v.AccordionOffset, "px")
	add("AccordionStagger", v.AccordionStagger, "ms")
	add("ListDuration", v.ListDuration, "ms")
	add("ListOffset", v.ListOffset, "px")
	add("ListStagger", v.ListStagger, "ms")
	add("ToastDuration", v.ToastDuration, "ms")
	add("ToastOffset", v.ToastOffset, "px")
	add("ToastStagger", v.ToastStagger, "ms")
	add("TabDuration", v.TabDuration, "ms")
	add("TabOffset", v.TabOffset, "px")
	add("TabStagger", v.TabStagger, "ms")
	b.WriteString("}\n")
	return b.String()
}

func trimFloat(v float64) string {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return "0"
	}
	s := strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.2f", v), "0"), ".")
	if s == "-0" {
		return "0"
	}
	return s
}
