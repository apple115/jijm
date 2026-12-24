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

// MotionKind names one family of entrances the app uses. The tuning panel
// shows one tab per kind and components read the same values through the
// helpers below.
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

// MotionValues are the live motion tokens. The defaults follow the product's
// measured presets; a tuning panel edits this struct and every helper reads
// it on the next build.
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

// MotionDefaults returns the built-in values every reset returns to.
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

// Motion returns a copy of the live motion tokens, safe across goroutines.
func Motion() MotionValues {
	motionStore.mu.RLock()
	defer motionStore.mu.RUnlock()
	return motionStore.v
}

// UpdateMotion edits the live tokens under the store lock.
func UpdateMotion(fn func(*MotionValues)) {
	motionStore.mu.Lock()
	defer motionStore.mu.Unlock()
	fn(&motionStore.v)
	clampMotion(&motionStore.v)
}

// ResetMotion restores a kind's sliders to their defaults, keeping Speed
// untouched so a slowed-down review does not jump back to 1x.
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

// KindDirty reports whether a kind's own values differ from their defaults.
// The panel shows Reset only while this is true.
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

// motionReduced reports whether the active window asks for less motion.
// It is safe outside a render (package-level style vars), where it is false.
func motionReduced() (reduced bool) {
	defer func() {
		if recover() != nil {
			reduced = false
		}
	}()
	c := ui.Current()
	return c != nil && c.Preferences().ReduceMotion
}

// reducedMotion is the reduced-motion variant every entrance falls back
// to: opacity only, no squash, offset, stagger, bounce or height play;
// layout changes happen at once.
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

// scaled turns a duration in ms into a speed-adjusted duration. Speed is a
// multiplier on velocity, so 2 is twice as fast and 0.25 four times slower.
func scaled(ms float64, speed float64) time.Duration {
	if speed <= 0 {
		speed = 1
	}
	return time.Duration(ms / speed * float64(time.Millisecond))
}

// SpeedScale divides a duration by the live Speed factor, for call sites
// outside this package that already hold a duration.
func SpeedScale(d time.Duration) time.Duration {
	speed := Motion().Speed
	if speed <= 0 {
		speed = 1
	}
	return time.Duration(float64(d) / speed)
}

// FastOut is the shared fast-in, slow-out curve.
func FastOut() ui.Easing { return ui.CubicBezier(0.22, 1, 0.36, 1) }

// EaseInLeave is the curve an element leaves on: no bounce.
func EaseInLeave() ui.Easing { return ui.CubicBezier(0.4, 0, 1, 1) }

// MenuCurve is the small-overlay curve with a tunable overshoot.
func MenuCurve(y1 float64) ui.Easing {
	return ui.CubicBezier(0.2, float32(y1), 0.35, 1)
}

// RecedeCurve backs content away behind a dialog or preview.
func RecedeCurve() ui.Easing { return ui.CubicBezier(0.2, 0.9, 0.1, 1) }

// OvershootPercent is the peak overshoot of the menu cubic-bezier at y1,
// as the tuning panel shows it.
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

// PanelSpring returns the physical spring for a damping ratio that settles
// in around 180 ms, mass 1. The ratio 0.68 overshoots by about 5%.
func PanelSpring(ratio float64) ui.SpringOptions {
	z := clamp(ratio, 0.35, 1)
	wn := 4 / (z * 0.18)
	return ui.SpringOptions{Mass: 1, Stiffness: wn * wn, Damping: 2 * z * wn}
}

// PreviewSpring is the spring of a click-opened preview, stiffness 600 and
// tunable damping (26 by default, about 3% overshoot in size).
func PreviewSpring(damping float64) ui.SpringOptions {
	return ui.SpringOptions{Mass: 1, Stiffness: 600, Damping: clamp(damping, 16, 50)}
}

// ToastSpring is the spring toasts and their stack move on.
func ToastSpring() ui.SpringOptions {
	return ui.SpringOptions{Mass: 1, Stiffness: 600, Damping: 30}
}

// PreviewButtonSpring is the softer spring of a preview's own buttons.
func PreviewButtonSpring() ui.SpringOptions {
	return ui.SpringOptions{Mass: 1, Stiffness: 640, Damping: 38}
}

// MenuStyle is the drawn panel's complete motion: a squash along the opening
// axis, a short offset back toward the trigger, a trigger-side origin and the
// measured bounce curve, with a faster ease-in exit.
func MenuStyle() s.Attr { return MenuStyleAt(0, 0) }

// MenuStyleAt is MenuStyle for a panel whose trigger-side corner is known:
// originY 0 grows downward from its top edge (the offset starts up toward
// the trigger above), originY 1 grows upward from its bottom edge (the
// offset starts down toward the trigger below). The squash and offset turn
// with the direction, so a flipped panel squashes from its other edge.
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

// MenuStyleForPlacement picks the menu origin and offset direction from a
// popover placement: the panel starts a few pixels back toward its anchor
// and squashes away from the anchor's edge, flipping with the side.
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
	default: // SideBottom and unspecified open downward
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

// SubmenuStyle is the side-opening sibling of MenuStyle. mygo submenus
// inherit the root menu's style, so MenuStyle is what menu call sites apply;
// this helper is available for a side-opened popover.
func SubmenuStyle() s.Attr { return SubmenuStyleAt(0) }

// SubmenuStyleAt flips the squash and offset with the side the submenu
// opens to: originX 0 opens right from its left edge, 1 opens left from
// its right edge after a flip.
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

// PopoverMotion is the shared menu/popover look: app popovers anchored to a
// button use the menu preset.
func PopoverMotion() s.Attr { return MenuStyle() }

// DialogMotion is the centred panel preset: origin centre, 8px rise and
// scale from the tunable start, a damping-ratio spring landing in 180ms.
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

// PreviewMotion is the click-opened preview: the caller sets Origin from
// the clicked point; scale comes from the tunable start size and the spring
// from stiffness 600 with tunable damping.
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

// PreviewButtonMotion is the softer spring of a preview's own controls.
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

// TooltipMotion is the tooltip and hover-card preset: 4px toward the trigger
// with a 0.97 scale, 140ms fast-out, no bounce.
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

// HoverCardMotion is the side-anchored hover card, entering from its trigger
// edge with the tooltip's curve and scale.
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

// AccordionPanelMotion is the expanding section's room: height from 0 at the
// tunable duration on FastOut, leaving faster on ease-in.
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

// AccordionContentMotion is the content inside an expanding section: it
// follows the panel by the stagger delay, sliding from Offset px to rest.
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

// MenuItemMotion is one row of a menu or list following its container:
// it rises a few pixels and fades in 20-40ms apart, capped at eight slots.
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

// ListItemMotion is the entrance of one list/grid/card item: rise Offset px
// and fade, staggered by ListStagger up to eight slots, the rest together.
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

// ListRowMotion is a list row's entrance with the eight-slot stagger, paired
// with a collapsing exit that keeps siblings moving on the same transition.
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

// StaggerIndex is the cap for list and menu stagger slots.
func StaggerIndex(i int) int {
	if i < 0 {
		return 0
	}
	if i > 7 {
		return 7
	}
	return i
}

// ListRowExitMotion collapses and fades removed list rows while keeping
// remaining siblings sliding smoothly in step with the collapsing row:
// the exit half of ListRowMotion for lists that drive their own exits.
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

// ChipMotion is an attachment chip's whole motion: it rises and fades in
// beside its siblings, and on removal collapses its height and shrinks
// away while the row behind it closes up on the same transition.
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

// ToastMotion is one toast coming from its edge and the same spring moving
// the stack of toasts that are already shown.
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

// DrawerMotion slides a sheet, dock or drawer in from its edge with no
// overshoot: room and opacity move on FastOut, and the exit is shorter.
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

// ToolbarMotion is the floating action bar over content: no bounce, the
// surface settles from 3px and 0.96 over 160ms while content trails by the
// tunable lag and slides in from the tunable distance.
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

// ToolbarContentMotion is the row of toolbar buttons trailing the surface.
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

// BannerMotion is an inline notice or banner: its row opens its own height
// while the content fades in a few pixels late, on the shared list curve.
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

// ScaledMs is a token duration in milliseconds, scaled by the live Speed
// factor, for call sites that hold a token value rather than a Duration.
func ScaledMs(ms float64) time.Duration { return scaled(ms, Motion().Speed) }

// ScrimMotion fades a modal scrim in on the panel's curve and out faster
// on ease-in, so the dim arrives with the thing it dims.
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

// PageInMotion is an incoming page or tab panel: a short slide from the
// direction of travel and a fade. Pair with PageOutMotion on the leaving view.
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

// PageOutMotion is the outgoing panel: 120ms fade and a short move away.
func PageOutMotion() s.Attr { return PageInMotion() }

// RecedeMotion backs the page behind a dialog or preview to scale(0.95) and
// blurs it a little, on the recede curve, with no bounce.
func RecedeMotion(active func() bool) s.Attr {
	if motionReduced() {
		return s.Of()
	}
	return s.Of(
		s.Scale(func() float32 {
			if active() {
				return 0.95
			}
			return 1
		}),
		s.Blur(func() float32 {
			if active() {
				return 4
			}
			return 0
		}),
		ui.Animate(&ui.Transition{
			Animation: ui.Animation{Duration: 360 * time.Millisecond, Ease: RecedeCurve()},
			Pose:      true,
		}),
	)
}

// ContentLagMotion gives content its own delayed offset inside a leading
// container: 4% of width (6-10px) and opacity 0.72 or 0.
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

// TokenSnippet renders the current values in the project's Go token format,
// for the tuning panel's Copy button.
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
