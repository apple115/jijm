package app

import (
	"math"
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/i18n"
	jui "jijm/internal/ui"
)

// castTapSlop is how far a finger may settle between landing and lifting
// and still count as a tap. A fingertip's contact centroid shifts several
// points as the finger lays down, so a tight budget classifies real taps
// as drags: the pointer moved but no click was ever sent.
const castTapSlop = 14.0

// Stage-as-trackpad timings: holding a still finger this long and then
// moving starts a drag; lifting a still finger after this long is a
// right-click at the cursor instead of a click.
const (
	castLongPressDrag  = 350 * time.Millisecond
	castRightClickHold = 400 * time.Millisecond
)

type castTouchPoint struct {
	id           uint64
	x, y         float64
	startX       float64
	startY       float64
	lastX, lastY float64
}

type castPadState struct {
	touches       map[uint64]*castTouchPoint
	lastTouchAt   time.Time
	active        bool
	dragging      bool
	moved         bool
	longDrag      bool
	scrollZone    bool
	scrollAccum   float64
	downAt        time.Time
	downX, downY  float64
	lastX, lastY  float64
	lastMoveAt    time.Time
	lastTapAt     time.Time
	lastTapX      float64
	lastTapY      float64
	lastTapNX     float64
	lastTapNY     float64
	lastClickAt   time.Time
	lastClickX    float64
	lastClickY    float64
	multiTouch    bool
	multiMoved    bool
	twoFingerDist float64
	twoFingerMidX float64
	twoFingerMidY float64
	twoFingerAt   time.Time
	lastSendAt    time.Time

	pinchSeen           bool
	lastPinchCX         float64
	lastPinchCY         float64
	lastPinchViewportAt time.Time
	panStartX           float64
	panStartY           float64
	panDragging         bool
}

func newCastPadState() *castPadState {
	return &castPadState{
		touches: make(map[uint64]*castTouchPoint),
	}
}

func (a *App) mobileScreenCastView() {
	open := sel(a, func() bool { return a.mobileUI.castOpen })
	ui.Show(open, func() {
		ui.Box().Label("mobile.screencast.cover").Style(
			jui.PageInMotion(),
			s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0), s.Bottom(0),
			s.Background(s.Palette.Background),
		).Children(a.mobileScreenCastBody)
	})
}

type castViewCtx struct {
	c               *ui.Context
	st              *mobileCastState
	phase           *ui.Memo[castPhase]
	errMsg          *ui.Memo[string]
	appsOpen        *ui.Memo[bool]
	pipActive       *ui.Memo[bool]
	pipSupportedSig *ui.Memo[bool]
	lockedSig       *ui.Memo[bool]
	kbOpenSig       *ui.Memo[bool]
	selectedAppSig  *ui.Memo[string]
	keySig          *ui.Signal[string]
	searchSig       *ui.Signal[string]
	camRev          *ui.Signal[int]
	pad             *castPadState
	stagePad        *castPadState
	useOnPinch      bool
	stageBoxRef     ui.Element
	hasStageBox     bool
}

func (v *castViewCtx) bumpCam() {
	v.camRev.Update(func(n int) int { return n + 1 })
}

func (v *castViewCtx) canControl() bool {
	return !v.st.locked && v.st.phase == castPlaying
}

func (v *castViewCtx) layoutSafeBottom(bottom float64) float64 {
	if v.st.keyboardOpen {
		if v.st.closedSafeBottom > 0 {
			return v.st.closedSafeBottom
		}
		return bottom
	}
	v.st.closedSafeBottom = bottom
	return bottom
}

func (v *castViewCtx) computeStageSize(split bool) (float64, float64) {
	sz := v.c.Size().Get()
	safe := v.c.SafeArea().Get()
	w, h := float64(sz.Width), float64(sz.Height)
	if !split {
		return max(1, w-float64(safe.Left+safe.Right)), max(1, h-float64(safe.Top)-v.layoutSafeBottom(float64(safe.Bottom)))
	}
	sw, sh, _ := castPortraitLayoutMetrics(
		w, h,
		float64(safe.Top), float64(safe.Right), v.layoutSafeBottom(float64(safe.Bottom)), float64(safe.Left),
	)
	return sw, sh
}

func (v *castViewCtx) actualStageSize(split bool) (float64, float64) {
	if v.hasStageBox {
		b := v.stageBoxRef.Bounds()
		if b.W > 1 && b.H > 1 {
			return float64(b.W), float64(b.H)
		}
	}
	return v.computeStageSize(split)
}

func (v *castViewCtx) sendViewport(a *App, stageW, stageH float64) {
	if v.st.phase != castPlaying {
		return
	}
	vp := v.st.camera.viewport(v.st.sourceAspect, stageW, stageH, 2)
	a.castSendViewport(vp)
}

func (v *castViewCtx) updateDetachedPointer(a *App, dx, dy, padW, stageW, stageH, speed float64) {
	pic := v.st.camera.image(v.st.sourceAspect, stageW, stageH)
	if pic.isEmpty() {
		return
	}
	nx, ny := castDetachedDelta(dx, dy, padW, stageW, pic.W, pic.H, 1.35, speed)
	px := clamp01(v.st.pointerX + nx)
	py := clamp01(v.st.pointerY + ny)
	if vis := pic.intersect(stageW, stageH); !vis.isEmpty() {
		minX := (vis.X - pic.X) / pic.W
		maxX := (vis.X + vis.W - pic.X) / pic.W
		minY := (vis.Y - pic.Y) / pic.H
		maxY := (vis.Y + vis.H - pic.Y) / pic.H
		px = min(max(px, minX), maxX)
		py = min(max(py, minY), maxY)
	}
	v.st.pointerX = px
	v.st.pointerY = py
	a.castUpdateLocalCursor()
}

func (a *App) newCastViewCtx() *castViewCtx {
	c := ui.Current()
	st := &a.castClient
	if st.sourceAspect <= 0 {
		st.sourceAspect = 1.6
	}
	if st.camera.zoom <= 0 {
		st.camera = newCastCamera()
	}
	return &castViewCtx{
		c:               c,
		st:              st,
		phase:           sel(a, func() castPhase { return st.phase }),
		errMsg:          sel(a, func() string { return st.errMsg }),
		appsOpen:        sel(a, func() bool { return st.appsOpen }),
		pipActive:       sel(a, func() bool { return st.pipActive }),
		pipSupportedSig: sel(a, func() bool { return st.pipSupported }),
		lockedSig:       sel(a, func() bool { return st.locked }),
		kbOpenSig:       sel(a, func() bool { return st.keyboardOpen }),
		selectedAppSig:  sel(a, func() string { return st.selectedAppName }),
		keySig:          a.bindString(&st.keyInput),
		searchSig:       a.bindString(&st.appsQuery),
		camRev:          ui.NewSignal(0),
		pad:             newCastPadState(),
		stagePad:        newCastPadState(),
		useOnPinch:      runtime.GOOS == "ios" || runtime.GOOS == "android" || runtime.GOOS == "darwin",
	}
}

func (a *App) mobileScreenCastBody() {
	v := a.newCastViewCtx()
	isSplitPortrait := sel(a, func() bool {
		sz := v.c.Size().Get()
		return a.mobileMode && sz.Width < mobileWideBreakpoint && sz.Height > sz.Width
	})

	ui.Column().Label("mobile.screencast").Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
		ui.DynamicOn(isSplitPortrait.Get, func(split bool) {
			if split {
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.Palette.Background)).Children(func() {
					ui.Box().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(180), s.Padding(jui.Space4, jui.Space8, 0, jui.Space8)).Children(func() {
						a.mobileScreenCastStage(v, true)
						a.mobileScreenCastAppPicker(v)
					})
					a.mobileScreenCastPortraitToolbar(v)
					ui.Show(v.kbOpenSig, mobileScreenCastKeyboardSpacer, func() {
						a.mobileScreenCastTrackpad(v)
					})
				})
				return
			}

			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.Palette.Background)).Children(func() {
				ui.Box().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
					a.mobileScreenCastStage(v, false)
					ui.Row().Style(
						s.Position(s.Absolute), s.Top(10), s.Left(10), s.Right(10),
						s.Gap(jui.Space8), s.Align(s.Center),
					).Children(func() {
						a.mobileScreenCastHostPill(v)
						a.mobileScreenCastAppsButton(v)
						ui.Spacer()
						a.mobileScreenCastActionControls(v, true)
						a.mobileScreenCastCloseButton(v)
					})
					a.mobileScreenCastAppPicker(v)
				})
			})
		})
	})
}

func (a *App) mobileScreenCastStage(v *castViewCtx, split bool) {
	st := v.st
	stageStyle := s.Of(s.Width(s.Fill), s.Background(s.Hex("#09090b")), s.Overflow(s.Clip))
	if split {
		stageStyle = s.Of(stageStyle, s.Radius(jui.RadiusLG))
	}
	stageStyle = s.Of(stageStyle, s.Dynamic(func() s.Attr {
		v.kbOpenSig.Get()
		if st.keyboardOpen {
			_, fh := v.computeStageSize(split)
			return s.Of(s.Height(float32(fh)))
		}
		if split {
			return s.Of(s.Grow(1), s.MinHeight(180))
		}
		return s.Of(s.Grow(1), s.MinHeight(0))
	}))
	stageBox := ui.Box().Label("cast.stage").Style(stageStyle)
	v.stageBoxRef = stageBox
	v.hasStageBox = true

	videoRect := func() castRect {
		v.camRev.Get()
		v.kbOpenSig.Get()
		sw, sh := v.computeStageSize(split)
		if b := stageBox.Bounds(); b.W > 1 && b.H > 1 {
			sw, sh = float64(b.W), float64(b.H)
		}
		return st.camera.image(st.sourceAspect, sw, sh)
	}

	stageBox.Children(func() {
		videoBox := ui.Box().Style(
			s.Position(s.Absolute),
			s.Left(func() float32 { return float32(videoRect().X) }),
			s.Top(func() float32 { return float32(videoRect().Y) }),
			s.Width(func() float32 { return float32(videoRect().W) }),
			s.Height(func() float32 { return float32(videoRect().H) }),
		)
		videoBox.Children(func() {
			ui.Show(sel(a, func() bool {
				return st.view != nil && st.phase == castPlaying
			}), func() {
				ui.NativeView(st.view).Style(s.Width(s.Fill), s.Height(s.Fill))
			})
		})

		overlay := ui.Box().Label("cast.stageOverlay").Style(
			s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0), s.Bottom(0),
		)
		a.bindScreenCastStageGestures(v, overlay, split)
		a.mobileScreenCastStageOverlays(v)
		if a.mobileMode && split {
			ui.Row().Label("cast.hostRow").Style(
				s.Position(s.Absolute), s.Top(8), s.Left(8), s.ZIndex(6),
			).Children(func() {
				a.mobileScreenCastHostPill(v)
			})
		}
	})
}

func (a *App) bindScreenCastStageGestures(v *castViewCtx, overlay ui.Element, split bool) {
	if !a.mobileMode {
		a.bindDesktopScreenCastPointer(v, overlay)
		return
	}
	st := v.st
	stagePad := v.stagePad
	directPoint := func(lx, ly float64) (float64, float64) {
		b := overlay.Bounds()
		sw, sh := float64(b.W), float64(b.H)
		pic := st.camera.image(st.sourceAspect, sw, sh)
		if pic.isEmpty() {
			return st.pointerX, st.pointerY
		}
		return clamp01((lx - pic.X) / pic.W), clamp01((ly - pic.Y) / pic.H)
	}
	overlay.OnTouch(func(ev ui.Touch) {
		stagePad.lastTouchAt = time.Now()
		b := overlay.Bounds()
		sw, sh := float64(b.W), float64(b.H)
		if sw <= 0 || sh <= 0 {
			return
		}
		switch ev.Phase {
		case ui.TouchBegan:
			stagePad.touches[ev.ID] = &castTouchPoint{
				id: ev.ID, x: float64(ev.X), y: float64(ev.Y),
				startX: float64(ev.StartX), startY: float64(ev.StartY),
				lastX: float64(ev.X), lastY: float64(ev.Y),
			}
			if len(stagePad.touches) == 2 {
				stagePad.multiTouch = true
				stagePad.multiMoved = false
				stagePad.pinchSeen = false
				stagePad.twoFingerDist, stagePad.twoFingerMidX, stagePad.twoFingerMidY = castTwoFingerMetrics(stagePad.touches)
				if stagePad.longDrag {
					stagePad.longDrag = false
					a.castPointer("up", st.pointerX, st.pointerY)
				}
			} else if len(stagePad.touches) == 1 {
				stagePad.multiTouch = false
				stagePad.moved = false
				stagePad.longDrag = false
				stagePad.pinchSeen = false
				stagePad.downAt = time.Now()
				stagePad.lastMoveAt = stagePad.downAt
				stagePad.downX = float64(ev.X)
				stagePad.downY = float64(ev.Y)
			}
		case ui.TouchMoved:
			tp := stagePad.touches[ev.ID]
			if tp == nil {
				return
			}
			dx, dy := float64(ev.X)-tp.lastX, float64(ev.Y)-tp.lastY
			tp.lastX, tp.lastY = float64(ev.X), float64(ev.Y)
			tp.x, tp.y = float64(ev.X), float64(ev.Y)
			if len(stagePad.touches) >= 2 {
				dist, mx, my := castTwoFingerMetrics(stagePad.touches)
				mdx, mdy := mx-stagePad.twoFingerMidX, my-stagePad.twoFingerMidY
				if math.Hypot(mdx, mdy) > 3 || math.Abs(dist-stagePad.twoFingerDist) > 6 {
					stagePad.multiMoved = true
				}
				if !v.useOnPinch && stagePad.twoFingerDist > 12 && dist > 12 && math.Abs(dist-stagePad.twoFingerDist) > 4 {
					scale := dist / stagePad.twoFingerDist
					st.camera.pinch(scale, stagePad.twoFingerMidX, stagePad.twoFingerMidY, mx, my, st.sourceAspect, sw, sh)
					v.bumpCam()
				} else if !v.useOnPinch && !split && v.canControl() && (math.Abs(mdx) > 0.5 || math.Abs(mdy) > 0.5) {
					a.castScroll(st.pointerX, st.pointerY, mdx, mdy)
				}
				stagePad.twoFingerDist, stagePad.twoFingerMidX, stagePad.twoFingerMidY = dist, mx, my
				return
			}
			justMoved := !stagePad.moved && math.Hypot(tp.x-stagePad.downX, tp.y-stagePad.downY) > castTapSlop
			if justMoved {
				stagePad.moved = true
			}
			if !split && v.canControl() {
				// The stage is a trackpad: the finger drives the cursor by
				// relative travel (with acceleration), never by landing
				// point. Holding still past the long-press delay and then
				// moving starts a drag.
				now := time.Now()
				if justMoved && now.Sub(stagePad.downAt) >= castLongPressDrag {
					stagePad.longDrag = true
					mygo.Haptics.Medium()
					a.castPointer("down", st.pointerX, st.pointerY)
				}
				dt := max(1.0/240, min(0.06, now.Sub(stagePad.lastMoveAt).Seconds()))
				stagePad.lastMoveAt = now
				speed := math.Hypot(dx, dy) / dt
				v.updateDetachedPointer(a, dx, dy, sw, sw, sh, speed)
				if stagePad.longDrag {
					a.castPointer("drag", st.pointerX, st.pointerY)
				} else {
					a.castMove(st.pointerX, st.pointerY)
				}
			} else if st.camera.zoom > 1 {
				st.camera.pan(dx, dy, st.sourceAspect, sw, sh)
				v.bumpCam()
			}
		case ui.TouchEnded, ui.TouchCanceled:
			wasSingle := len(stagePad.touches) == 1 && !stagePad.multiTouch
			tp := stagePad.touches[ev.ID]
			delete(stagePad.touches, ev.ID)
			if stagePad.multiTouch && len(stagePad.touches) == 0 {
				stagePad.multiTouch = false
				stagePad.pinchSeen = false
				v.sendViewport(a, sw, sh)
				return
			}
			if ev.Phase == ui.TouchCanceled || tp == nil || !wasSingle {
				return
			}
			tp.x, tp.y = float64(ev.X), float64(ev.Y)
			if stagePad.longDrag {
				stagePad.longDrag = false
				a.castPointer("up", st.pointerX, st.pointerY)
				return
			}
			if !split && v.canControl() {
				if math.Hypot(tp.x-stagePad.downX, tp.y-stagePad.downY) <= castTapSlop {
					now := time.Now()
					if now.Sub(stagePad.downAt) >= castRightClickHold {
						// A still long-press is the one-finger right-click:
						// two-finger taps are awkward on a held iPad.
						a.castRightClick(st.pointerX, st.pointerY)
					} else {
						if !stagePad.lastClickAt.IsZero() && now.Sub(stagePad.lastClickAt) <= 380*time.Millisecond {
							stagePad.lastClickAt = time.Time{}
							mygo.Haptics.Medium()
						} else {
							stagePad.lastClickAt = now
							mygo.Haptics.Light()
						}
						a.castClick(st.pointerX, st.pointerY, false)
					}
					a.castUpdateLocalCursor()
				} else {
					a.castFlushMove()
				}
			} else if st.camera.zoom > 1 {
				v.sendViewport(a, sw, sh)
			}
		}
	})
	overlay.OnPinch(func(pinch ui.Pinch) {
		if !v.useOnPinch {
			return
		}
		b := overlay.Bounds()
		sw, sh := float64(b.W), float64(b.H)
		if sw <= 0 || sh <= 0 {
			return
		}
		stagePad.multiTouch = true
		stagePad.moved = true
		cx, cy := float64(pinch.X), float64(pinch.Y)
		scale := float64(pinch.Scale)
		centerMoved := stagePad.pinchSeen && math.Hypot(cx-stagePad.lastPinchCX, cy-stagePad.lastPinchCY) > 1
		if centerMoved && math.Abs(math.Log(max(scale, 1e-6))) < 0.02 {
			// Two fingers travelling together without spreading is a
			// scroll at the cursor, not a zoom.
			if !split && v.canControl() {
				a.castScroll(st.pointerX, st.pointerY, cx-stagePad.lastPinchCX, cy-stagePad.lastPinchCY)
			}
		} else if scale > 0 {
			st.camera.pinch(scale, cx, cy, cx, cy, st.sourceAspect, sw, sh)
			v.bumpCam()
		}
		stagePad.pinchSeen = true
		stagePad.lastPinchCX, stagePad.lastPinchCY = cx, cy
		if now := time.Now(); now.Sub(stagePad.lastPinchViewportAt) >= 250*time.Millisecond {
			stagePad.lastPinchViewportAt = now
			v.sendViewport(a, sw, sh)
		}
	})
	overlay.OnPointer(func(ev ui.PointerEvent) {
		if time.Since(stagePad.lastTouchAt) < 500*time.Millisecond {
			return
		}
		b := overlay.Bounds()
		sw, sh := float64(b.W), float64(b.H)
		if sw <= 0 || sh <= 0 {
			return
		}
		lx, ly := float64(ev.X), float64(ev.Y)
		switch ev.Kind {
		case ui.PointerPress:
			if !split && v.canControl() && ev.Button == 1 {
				nx, ny := directPoint(lx, ly)
				st.pointerX, st.pointerY = nx, ny
				a.castRightClick(nx, ny)
				return
			}
			stagePad.dragging = true
			stagePad.moved = false
			stagePad.multiTouch = false
			stagePad.downX, stagePad.downY = lx, ly
			stagePad.lastX, stagePad.lastY = lx, ly
		case ui.PointerMove:
			if !stagePad.dragging || stagePad.multiTouch {
				return
			}
			dx, dy := lx-stagePad.lastX, ly-stagePad.lastY
			stagePad.lastX, stagePad.lastY = lx, ly
			if math.Hypot(lx-stagePad.downX, ly-stagePad.downY) > castTapSlop {
				stagePad.moved = true
			}
			if !split && v.canControl() {
				nx, ny := directPoint(lx, ly)
				st.pointerX, st.pointerY = nx, ny
				a.castUpdateLocalCursor()
				a.castMove(nx, ny)
			} else if st.camera.zoom > 1 {
				st.camera.pan(dx, dy, st.sourceAspect, sw, sh)
				v.bumpCam()
			}
		case ui.PointerRelease:
			if !stagePad.dragging {
				return
			}
			stagePad.dragging = false
			if stagePad.multiTouch {
				stagePad.multiTouch = false
				v.sendViewport(a, sw, sh)
				return
			}
			if !split && v.canControl() {
				if math.Hypot(lx-stagePad.downX, ly-stagePad.downY) <= castTapSlop {
					nx, ny := directPoint(lx, ly)
					st.pointerX, st.pointerY = nx, ny
					a.castUpdateLocalCursor()
					a.castClick(nx, ny, false)
				} else {
					a.castFlushMove()
				}
			}
		case ui.PointerCancel:
			stagePad.dragging = false
		}
	})
}

func (a *App) mobileScreenCastStageOverlays(v *castViewCtx) {
	st := v.st
	ui.Show(v.kbOpenSig, func() {
		ui.DynamicOn(sel(a, func() int { return st.focusGen }).Get, func(int) {
			ui.TextInput(v.keySig).OnTextKey(func(k ui.TextKey) bool {
				if !a.mobileMode {
					return a.handleDesktopCastKey(k)
				}
				switch {
				case k.Mods == 0 && k.Key == ui.KeyEnter:
					if v.canControl() {
						a.castSendKey("enter")
					}
					return true
				case k.Mods == 0 && k.Key == ui.KeyBackspace && st.keyInput == "":
					if v.canControl() {
						a.castSendKey("backspace")
					}
					return true
				case k.Key == ui.KeyEscape:
					st.keyboardOpen = false
					a.publishUI()
					return true
				}
				return false
			}).Label("cast.textInput").OnChange(func() {
				text := st.keyInput
				if text == "" {
					return
				}
				st.keyInput = ""
				if v.canControl() {
					a.castSendText(text)
				}
				a.publishUI()
			}).AutoFocus().Style(
				s.Position(s.Absolute), s.Top(0), s.Left(0), s.Width(2), s.Height(2),
				s.Padding(jui.Space8), s.Background(s.Transparent), s.BorderWidth(0),
			)
		})
	})

	if a.mobileMode {
		ui.Show(v.kbOpenSig, func() {
			dismissBtn := ui.ButtonBase().KeepFocus().Label("cast.keyboardDismiss").Tooltip(i18n.T("Collapse", "收起")).Style(
				s.Position(s.Absolute), s.Bottom(8), s.Right(8),
				s.Width(36), s.Height(36), s.Radius(20), s.NoShrink(true),
				s.Align(s.Center), s.Justify(s.Center),
				s.Background(s.Palette.Text),
				s.Hover(s.Opacity(0.88)),
			)
			dismissBtn.Children(func() {
				ui.Icon(jui.IconChevronDown).Style(s.FontSize(14), s.TextColor(s.Palette.Background))
			})
			dismissBtn.OnClick(func() {
				st.keyboardOpen = false
				a.publishUI()
			})
		})
	}

	ui.Show(sel(a, func() bool { return v.phase.Get() != castPlaying }), func() {
		ui.Column().Style(
			s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0), s.Bottom(0),
			s.Align(s.Center), s.Justify(s.Center), s.Gap(jui.Space12), s.Padding(jui.Space24),
		).Children(func() {
			ui.Text(func() string {
				if v.errMsg.Get() != "" {
					return v.errMsg.Get()
				}
				return i18n.T("Waiting video…", "等待画面…")
			}).Style(mobileFontSize(14), s.TextColor(s.Hex("#e4e4e7")))
			ui.Show(sel(a, func() bool { return v.phase.Get() == castError || v.phase.Get() == castUnavailable }), func() {
				a.mobilePillButton(i18n.T("Reconnect", "重连"), "cast.retry", true, func() {
					a.startScreenCastSession(st.hostID)
					a.publishUI()
				})
			})
		})
	})
}

func (a *App) mobileScreenCastHostPill(v *castViewCtx) {
	st := v.st
	hosts := a.mobileCastHosts()
	multi := len(hosts) > 1
	b := ui.ButtonBase().Label("cast.host").Tooltip(i18n.T("Cast host", "投屏主机")).Style(
		s.Height(30), s.Padding(0, jui.Space8), s.Radius(jui.RadiusLG), s.Gap(jui.Space4), s.Align(s.Center), s.NoShrink(true),
		s.Background(func() s.Color { return jui.ControlSurface(v.c.Theme()) }),
		s.Hover(s.Background(s.Palette.SurfacePressed)),
	)
	b.Children(func() {
		ui.Icon(jui.IconMonitor).Style(s.FontSize(12), s.TextColor(s.Palette.Text), s.NoShrink(true))
		ui.Text(func() string { return a.mobileCastHostLabel(st.hostID) }).Style(
			mobileFontSize(12), s.FontWeight(600), s.TextColor(s.Palette.Text), s.SingleLine(true), s.MaxWidth(96),
		)
		if multi {
			ui.Icon(jui.IconChevronDown).Style(s.FontSize(10), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
		}
	})
	if multi {
		b.OnClick(func() {
			a.mobileUI.castHostSheet = true
			a.publishUI()
		})
	}
}

func (a *App) mobileCastHostSheet() {
	open := sel(a, func() bool { return a.mobileUI.castHostSheet })
	rev := a.mobileUIRev()
	closeSheet := func() {
		a.mobileUI.castHostSheet = false
		a.publishUI()
	}
	ui.Show(open, func() {
		ui.Box().Label("phone.castHostSheet").Style(
			s.Position(s.Absolute), s.Top(0), s.Right(0), s.Bottom(0), s.Left(0), s.ZIndex(70),
		).Children(func() {
			ui.Box().Style(
				s.Position(s.Absolute), s.Top(0), s.Right(0), s.Bottom(0), s.Left(0),
				jui.ScrimMotion(), s.Background(s.Palette.Text), s.Opacity(0.28),
			).OnClick(closeSheet)
			ui.Column().Style(
				jui.DrawerMotion(),
				s.Position(s.Absolute), s.Left(0), s.Right(0), s.Bottom(0),
				s.MaxHeight(460), s.Padding(jui.Space12, jui.Space16, jui.Space20, jui.Space16), s.Gap(jui.Space8),
				s.Radius(20, 20, 0, 0), s.Background(s.Palette.Surface),
			).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Justify(s.Center), s.Padding(0, 0, jui.SpaceTight, 0)).Children(func() {
					ui.Box().Style(s.Width(36), s.Height(4), s.Radius(jui.RadiusXS), s.Background(s.Palette.Border))
				})
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Padding(0, jui.SpaceTight)).Children(func() {
					ui.Text(i18n.T("Cast to", "选择投屏主机")).Style(s.Grow(1), mobileFontSize(15), s.FontWeight(600), s.TextColor(s.Palette.Text))
					closeBtn := ui.ButtonBase().Label("castHostSheet.close").Style(
						s.Width(30), s.Height(30), s.Radius(jui.RadiusLG),
						s.Align(s.Center), s.Justify(s.Center),
						s.Background(func() s.Color { return jui.ControlSurface(ui.Current().Theme()) }),
					)
					closeBtn.Children(func() {
						ui.Icon(jui.IconClose).Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted))
					})
					closeBtn.OnClick(closeSheet)
				})
				ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
					ui.Dynamic(func() {
						rev.Get()
						hosts := a.mobileCastHosts()
						ui.Column().Style(s.Width(s.Fill)).Children(func() {
							if len(hosts) == 0 {
								ui.Text(i18n.T("No host supports screen cast", "没有支持投屏的主机")).Style(
									s.Padding(jui.Space16, jui.Space8), mobileFontSize(13), s.TextColor(s.Palette.TextMuted),
								)
								return
							}
							for i, host := range hosts {
								h := host
								if i > 0 {
									mobileHairline(34)
								}
								current := sel(a, func() bool { return a.mobileUI.castHostID == h.HostID })
								row := ui.ButtonBase().Label("cast.host."+h.HostID).Style(
									s.Width(s.Fill), s.MinHeight(52), s.Padding(0, jui.Space12), s.Radius(jui.RadiusMD),
									s.Gap(jui.Space12), s.Align(s.Center),
									s.Hover(s.Background(s.Palette.SurfaceHover)),
								)
								row.Children(func() {
									ui.Icon(jui.IconMonitor).Style(s.FontSize(15), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
									ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(jui.SpaceTight)).Children(func() {
										ui.Text(mobileCastHostName(h)).Style(
											mobileFontSize(14.5), s.FontWeight(500), s.TextColor(s.Palette.Text), s.SingleLine(true),
										)
										ui.Row().Style(s.Gap(jui.Space4), s.Align(s.Center)).Children(func() {
											status := i18n.T("Online", "在线")
											color := s.Palette.Success
											if !h.Connected {
												status = i18n.T("Offline", "离线")
												color = s.Palette.TextMuted
											}
											ui.Box().Style(s.Width(6), s.Height(6), s.Radius(jui.RadiusXS), s.NoShrink(true), s.Background(color))
											ui.Text(remoteHostKindLabel(h.Kind)+" · "+status).Style(
												mobileFontSize(12), s.TextColor(s.Palette.TextMuted), s.SingleLine(true),
											)
										})
									})
									ui.Show(current, func() {
										ui.Icon(jui.IconCheck).Style(s.FontSize(14), s.TextColor(s.Palette.Text))
									})
								})
								row.OnClick(func() {
									if a.mobileUI.castOpen && a.castClient.hostID == h.HostID &&
										(a.castClient.phase == castConnecting || a.castClient.phase == castPlaying) {
										closeSheet()
										return
									}
									a.mobileUI.castHostSheet = false
									a.openScreenCast(h.HostID)
								})
							}
						})
					})
				})
			})
		})
	})
}

func (a *App) mobileScreenCastAppsButton(v *castViewCtx) {
	b := ui.ButtonBase().KeepFocus().Label("cast.apps").Tooltip(i18n.T("Apps", "App")).Style(
		s.Height(34), s.Padding(0, jui.Space12), s.Radius(jui.RadiusLG), s.Gap(jui.Space4), s.Align(s.Center), s.NoShrink(true),
		s.Background(func() s.Color { return jui.ControlSurface(v.c.Theme()) }),
		s.Hover(s.Background(s.Palette.SurfacePressed)),
	)
	b.Children(func() {
		ui.Icon(jui.IconBoard).Style(s.FontSize(13), s.TextColor(s.Palette.Text), s.NoShrink(true))
		ui.Text(func() string {
			if name := v.selectedAppSig.Get(); name != "" {
				return name
			}
			return i18n.T("Apps", "App")
		}).Style(mobileFontSize(12.5), s.FontWeight(600), s.TextColor(s.Palette.Text), s.SingleLine(true), s.MaxWidth(84))
	})
	b.OnClick(a.loadScreenCastApps)
}

func mobileScreenCastCircleToggle(v *castViewCtx, label, tip string, ic *ui.SVG, active bool, fn func()) {
	b := ui.ButtonBase().KeepFocus().Label(label).Tooltip(tip).Style(
		s.Width(34), s.Height(34), s.Radius(jui.RadiusLG), s.NoShrink(true),
		s.Align(s.Center), s.Justify(s.Center),
		s.Background(func() s.Color {
			if active {
				return s.Palette.Text
			}
			return jui.ControlSurface(v.c.Theme())
		}),
		s.When(active, s.Hover(s.Opacity(0.88))),
		s.When(!active, s.Hover(s.Background(s.Palette.SurfacePressed))),
	)
	fg := s.Palette.Text
	if active {
		fg = s.Palette.Background
	}
	b.Children(func() {
		ui.Icon(ic).Style(s.FontSize(15), s.TextColor(fg))
	})
	b.OnClick(fn)
}

func (a *App) mobileScreenCastCloseButton(v *castViewCtx) {
	b := ui.ButtonBase().Label("cast.close").Tooltip(i18n.T("Close", "关闭")).Style(
		s.Width(34), s.Height(34), s.Radius(jui.RadiusLG), s.NoShrink(true),
		s.Align(s.Center), s.Justify(s.Center),
		s.Background(func() s.Color { return jui.ControlSurface(v.c.Theme()) }),
		s.Hover(s.Background(s.Palette.SurfacePressed)),
	)
	b.Children(func() {
		ui.Icon(jui.IconClose).Style(s.FontSize(15), s.TextColor(s.Palette.Text))
	})
	b.OnClick(a.closeScreenCast)
}

func (a *App) mobileScreenCastActionControls(v *castViewCtx, trackCam bool) {
	st := v.st
	ui.Dynamic(func() {
		kbOn := v.kbOpenSig.Get()
		locked := v.lockedSig.Get()
		if trackCam {
			v.camRev.Get()
		}
		pipOn := v.pipActive.Get()
		pipSupported := v.pipSupportedSig.Get()
		if a.mobileMode {
			mobileScreenCastCircleToggle(v, "cast.keyboardToggle", i18n.T("Keyboard", "键盘"), jui.IconKeyboard, kbOn, func() {
				st.keyboardOpen = !st.keyboardOpen
				a.publishUI()
			})
		}
		lockTip := i18n.T("Watch only", "只看")
		if locked {
			lockTip = i18n.T("Control", "操控")
		}
		mobileScreenCastCircleToggle(v, "cast.lockToggle", lockTip, jui.IconLock, !locked, func() {
			if !st.locked {
				a.castRelease()
			}
			st.locked = !st.locked
			a.castUpdateLocalCursor()
			a.publishUI()
		})
		if pipSupported {
			tip := i18n.T("PiP", "画中画")
			if pipOn {
				tip = i18n.T("Exit PiP", "退出画中画")
			}
			mobileScreenCastCircleToggle(v, "cast.pip", tip, jui.IconPiP, pipOn, func() {
				if st.view != nil {
					st.view.TogglePiP()
				}
			})
		}
		reconnect := a.mobileIconButton(jui.IconRefresh, "cast.reconnect", i18n.T("Reconnect", "重连"), nil, func() {
			a.startScreenCastSession(st.hostID)
			a.publishUI()
		})
		reconnect.KeepFocus()
	})
}

func (a *App) mobileScreenCastPortraitToolbar(v *castViewCtx) {
	ui.Column().Label("cast.toolbar").Style(
		s.Width(s.Fill), s.Height(float32(castPortraitToolbarHeight)), s.NoShrink(true),
		s.Padding(0, jui.Space12), s.Gap(jui.SpaceNone), s.Justify(s.Center),
	).Children(func() {
		ui.Row().Label("cast.toolbar.row.main").Style(
			s.Width(s.Fill), s.Height(float32(castPortraitToolbarRowH)), s.Align(s.Center), s.Gap(jui.Space4),
		).Children(func() {
			a.mobileScreenCastAppsButton(v)
			ui.Spacer()
			a.mobileScreenCastActionControls(v, false)
			a.mobileScreenCastCloseButton(v)
		})
	})
}

func mobileScreenCastKeyboardSpacer() {
	ui.Box().Label("cast.keyboardSpacer").Style(
		s.Width(s.Fill), s.Height(0), s.NoShrink(true),
		s.Background(s.Palette.Background),
	)
}

func (a *App) mobileScreenCastTrackpad(v *castViewCtx) {
	st := v.st
	pad := v.pad
	trackpadHeight := func() float32 {
		sz := v.c.Size().Get()
		safe := v.c.SafeArea().Get()
		_, _, reserve := castPortraitLayoutMetrics(
			float64(sz.Width), float64(sz.Height),
			float64(safe.Top), float64(safe.Right), v.layoutSafeBottom(float64(safe.Bottom)), float64(safe.Left),
		)
		return float32(reserve)
	}

	slab := ui.Box().Label("cast.trackpad").Style(
		s.Width(s.Fill),
		s.Height(trackpadHeight),
		s.NoShrink(true),
		s.Radius(jui.RadiusXL, jui.RadiusXL, 0, 0), s.Overflow(s.Clip),
		s.Background(func() s.Color { return jui.GroupSurface(v.c.Theme()) }),
		s.Align(s.Center), s.Justify(s.Center),
	)

	slab.Children(func() {
		ui.Text(func() string {
			if v.phase.Get() != castPlaying {
				return i18n.T("Waiting video", "等待画面")
			}
			if v.lockedSig.Get() {
				return i18n.T("Watch only", "只看")
			}
			return i18n.T("Trackpad", "触控板")
		}).Style(mobileFontSize(13), s.FontWeight(600), s.TextColor(s.Palette.TextMuted))

		ui.Row().Style(
			s.Position(s.Absolute), s.Top(0), s.Right(0), s.Bottom(0),
			s.Width(func() float32 {
				b := slab.Bounds()
				return float32(castScrollZoneWidth(float64(b.W)))
			}),
			s.Align(s.Center), s.Justify(s.Center),
			s.Background(func() s.Color { return v.c.Theme().Text.Alpha(0.03) }),
		).Children(func() {
			ui.Box().Style(s.Position(s.Absolute), s.Top(0), s.Bottom(0), s.Left(0), s.Width(1)).Draw(func(p *ui.Painter, r ui.Rect) {
				var path ui.Path
				path.MoveTo(r.X+0.5, r.Y).LineTo(r.X+0.5, r.Y+r.H)
				p.StrokePath(&path, 0.5, v.c.Theme().Border)
			})
			ui.Icon(jui.IconDown).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
		})

		touchArea := ui.Box().Style(s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0), s.Bottom(0))
		a.bindScreenCastTrackpadGestures(v, touchArea)

		panBtn := ui.Box().Label("cast.panHandle").Tooltip(i18n.T("Tap 2× · drag pan", "点按缩放，拖动平移")).Style(
			s.Position(s.Absolute), s.Top(8),
			s.Right(func() float32 {
				b := slab.Bounds()
				return float32(castScrollZoneWidth(float64(b.W)) + 8)
			}),
			s.Width(36), s.Height(36), s.Radius(20),
			s.Align(s.Center), s.Justify(s.Center),
			s.Background(func() s.Color {
				v.camRev.Get()
				if st.camera.zoom > 1 {
					return s.Palette.Text
				}
				return jui.ControlSurface(v.c.Theme())
			}),
		)
		panBtn.Children(func() {
			ui.Icon(jui.IconExpand).Style(s.FontSize(14), s.TextColor(func() s.Color {
				v.camRev.Get()
				if st.camera.zoom > 1 {
					return s.Palette.Background
				}
				return s.Palette.Text
			}))
		})
		panBtn.OnPointer(func(ev ui.PointerEvent) {
			sw, sh := v.actualStageSize(true)
			switch ev.Kind {
			case ui.PointerPress:
				pad.panDragging = true
				pad.panStartX, pad.panStartY = float64(ev.Window.X), float64(ev.Window.Y)
				pad.moved = false
			case ui.PointerMove:
				if !pad.panDragging {
					return
				}
				dx, dy := float64(ev.Window.X)-pad.panStartX, float64(ev.Window.Y)-pad.panStartY
				pad.panStartX, pad.panStartY = float64(ev.Window.X), float64(ev.Window.Y)
				if math.Hypot(dx, dy) > 2 {
					pad.moved = true
				}
				if st.camera.zoom > 1 {
					st.camera.pan(-dx, -dy, st.sourceAspect, sw, sh)
					v.bumpCam()
				}
			case ui.PointerRelease:
				if !pad.panDragging {
					return
				}
				pad.panDragging = false
				if !pad.moved {
					if st.camera.zoom > 1 {
						st.camera.reset()
					} else {
						st.camera.zoomTo(2, st.sourceAspect, sw, sh)
					}
					v.bumpCam()
				}
				v.sendViewport(a, sw, sh)
			case ui.PointerCancel:
				pad.panDragging = false
			}
		})
	})
}

func (a *App) bindScreenCastTrackpadGestures(v *castViewCtx, touchArea ui.Element) {
	st := v.st
	pad := v.pad
	inScrollZone := func(x, padW float64) bool {
		return x >= padW-castScrollZoneWidth(padW)
	}
	touchArea.OnTouch(func(ev ui.Touch) {
		pad.lastTouchAt = time.Now()
		b := touchArea.Bounds()
		padW := float64(b.W)
		sw, sh := v.actualStageSize(true)
		if padW <= 0 || sw <= 0 || sh <= 0 {
			return
		}
		switch ev.Phase {
		case ui.TouchBegan:
			lx, ly := float64(ev.X), float64(ev.Y)
			pad.touches[ev.ID] = &castTouchPoint{
				id: ev.ID, x: lx, y: ly,
				startX: float64(ev.StartX), startY: float64(ev.StartY),
				lastX: lx, lastY: ly,
			}
			if len(pad.touches) == 2 {
				pad.multiTouch = true
				pad.multiMoved = false
				pad.lastClickAt = time.Time{}
				pad.twoFingerAt = time.Now()
				pad.twoFingerDist, pad.twoFingerMidX, pad.twoFingerMidY = castTwoFingerMetrics(pad.touches)
				if pad.longDrag {
					pad.longDrag = false
					a.castPointer("up", st.pointerX, st.pointerY)
				}
			} else if len(pad.touches) == 1 {
				pad.multiTouch = false
				pad.moved = false
				pad.longDrag = false
				pad.scrollAccum = 0
				pad.scrollZone = inScrollZone(lx, padW)
				pad.downAt = time.Now()
				pad.downX, pad.downY = lx, ly
				pad.lastMoveAt = pad.downAt
			}
		case ui.TouchMoved:
			tp := pad.touches[ev.ID]
			if tp == nil {
				return
			}
			lx, ly := float64(ev.X), float64(ev.Y)
			dx, dy := lx-tp.lastX, ly-tp.lastY
			tp.lastX, tp.lastY = lx, ly
			tp.x, tp.y = lx, ly
			now := time.Now()
			if len(pad.touches) >= 2 {
				dist, mx, my := castTwoFingerMetrics(pad.touches)
				mdx, mdy := mx-pad.twoFingerMidX, my-pad.twoFingerMidY
				if math.Hypot(mdx, mdy) > 3 || math.Abs(dist-pad.twoFingerDist) > 6 {
					pad.multiMoved = true
				}
				if !v.useOnPinch && pad.twoFingerDist > 12 && dist > 12 && math.Abs(dist-pad.twoFingerDist) > 4 {
					scale := dist / pad.twoFingerDist
					st.camera.pinch(scale, sw/2, sh/2, sw/2, sh/2, st.sourceAspect, sw, sh)
					v.bumpCam()
				} else if !v.useOnPinch && v.canControl() && (math.Abs(mdx) > 0.5 || math.Abs(mdy) > 0.5) {
					a.castScroll(st.pointerX, st.pointerY, mdx, mdy)
				}
				pad.twoFingerDist, pad.twoFingerMidX, pad.twoFingerMidY = dist, mx, my
				return
			}
			if pad.scrollZone {
				if v.canControl() {
					pad.scrollAccum += dy * 3.0
					if math.Abs(pad.scrollAccum) >= 1.5 && now.Sub(pad.lastSendAt) >= 13*time.Millisecond {
						a.castScroll(st.pointerX, st.pointerY, 0, pad.scrollAccum)
						pad.scrollAccum = 0
						pad.lastSendAt = now
					}
				}
				return
			}
			if !pad.moved && math.Hypot(lx-pad.downX, ly-pad.downY) > 4 {
				pad.moved = true
				pad.lastClickAt = time.Time{}
				if v.canControl() && now.Sub(pad.downAt) >= 350*time.Millisecond {
					pad.longDrag = true
					mygo.Haptics.Medium()
					a.castPointer("down", st.pointerX, st.pointerY)
				}
			}
			if !v.canControl() {
				st.camera.pan(dx, dy, st.sourceAspect, sw, sh)
				v.bumpCam()
				return
			}
			dt := max(1.0/240, min(0.06, now.Sub(pad.lastMoveAt).Seconds()))
			pad.lastMoveAt = now
			speed := math.Hypot(dx, dy) / dt
			v.updateDetachedPointer(a, dx, dy, padW, sw, sh, speed)
			if pad.longDrag {
				a.castPointer("drag", st.pointerX, st.pointerY)
			} else {
				a.castMove(st.pointerX, st.pointerY)
			}
		case ui.TouchEnded, ui.TouchCanceled:
			wasTwo := pad.multiTouch && len(pad.touches) == 2
			wasSingle := len(pad.touches) == 1 && !pad.multiTouch
			tp := pad.touches[ev.ID]
			delete(pad.touches, ev.ID)
			if pad.multiTouch {
				if wasTwo && !pad.multiMoved && ev.Phase == ui.TouchEnded && v.canControl() {
					pad.lastClickAt = time.Time{}
					mygo.Haptics.Medium()
					a.castRightClick(st.pointerX, st.pointerY)
				}
				if len(pad.touches) == 0 {
					pad.multiTouch = false
					if st.camera.zoom > 1 {
						v.sendViewport(a, sw, sh)
					}
				}
				return
			}
			if pad.longDrag {
				pad.longDrag = false
				a.castPointer("up", st.pointerX, st.pointerY)
				return
			}
			if ev.Phase == ui.TouchCanceled || tp == nil || !wasSingle {
				return
			}
			if pad.scrollZone {
				if math.Abs(pad.scrollAccum) >= 0.5 && v.canControl() {
					a.castScroll(st.pointerX, st.pointerY, 0, pad.scrollAccum)
				}
				pad.scrollAccum = 0
				pad.scrollZone = false
				return
			}
			if !pad.moved && v.canControl() {
				now := time.Now()
				lx, ly := float64(ev.X), float64(ev.Y)
				isDouble := !pad.lastClickAt.IsZero() &&
					now.Sub(pad.lastClickAt) <= 380*time.Millisecond &&
					math.Hypot(lx-pad.lastClickX, ly-pad.lastClickY) <= 32
				if isDouble {
					pad.lastClickAt = time.Time{}
					mygo.Haptics.Medium()
				} else {
					pad.lastClickAt = now
					pad.lastClickX, pad.lastClickY = lx, ly
					mygo.Haptics.Light()
				}
				a.castClick(st.pointerX, st.pointerY, false)
			} else if pad.moved && v.canControl() {
				a.castFlushMove()
			}
		}
	})
	touchArea.OnPinch(func(pinch ui.Pinch) {
		if !v.useOnPinch {
			return
		}
		sw, sh := v.actualStageSize(true)
		if sw <= 0 || sh <= 0 {
			return
		}
		pad.multiTouch = true
		pad.multiMoved = true
		cx, cy := float64(pinch.X), float64(pinch.Y)
		scale := float64(pinch.Scale)
		centerMoved := pad.pinchSeen && math.Hypot(cx-pad.lastPinchCX, cy-pad.lastPinchCY) > 1
		if centerMoved && math.Abs(math.Log(max(scale, 1e-6))) < 0.02 {
			if v.canControl() {
				a.castScroll(st.pointerX, st.pointerY, cx-pad.lastPinchCX, cy-pad.lastPinchCY)
			}
		} else if scale > 0 {
			st.camera.pinch(scale, sw/2, sh/2, sw/2, sh/2, st.sourceAspect, sw, sh)
			v.bumpCam()
		}
		pad.pinchSeen = true
		pad.lastPinchCX, pad.lastPinchCY = cx, cy
		if now := time.Now(); now.Sub(pad.lastPinchViewportAt) >= 250*time.Millisecond {
			pad.lastPinchViewportAt = now
			v.sendViewport(a, sw, sh)
		}
	})
	touchArea.OnPointer(func(ev ui.PointerEvent) {
		if time.Since(pad.lastTouchAt) < 500*time.Millisecond {
			return
		}
		b := touchArea.Bounds()
		padW := float64(b.W)
		sw, sh := v.actualStageSize(true)
		if padW <= 0 || sw <= 0 || sh <= 0 {
			return
		}
		lx, ly := float64(ev.X), float64(ev.Y)
		switch ev.Kind {
		case ui.PointerPress:
			if ev.Button == 1 && v.canControl() {
				a.castRightClick(st.pointerX, st.pointerY)
				return
			}
			pad.dragging = true
			pad.moved = false
			pad.multiTouch = false
			pad.pinchSeen = false
			pad.scrollZone = inScrollZone(lx, padW)
			pad.downX, pad.downY = lx, ly
			pad.lastTapX, pad.lastTapY = lx, ly
			pad.lastMoveAt = time.Now()
		case ui.PointerMove:
			if !pad.dragging || pad.multiTouch {
				return
			}
			dx, dy := lx-pad.lastTapX, ly-pad.lastTapY
			pad.lastTapX, pad.lastTapY = lx, ly
			if math.Hypot(lx-pad.downX, ly-pad.downY) > 4 {
				pad.moved = true
			}
			if pad.scrollZone {
				if v.canControl() {
					a.castScroll(st.pointerX, st.pointerY, 0, dy*3.0)
				}
				return
			}
			if !v.canControl() {
				st.camera.pan(dx, dy, st.sourceAspect, sw, sh)
				v.bumpCam()
				return
			}
			now := time.Now()
			dt := max(1.0/240, min(0.06, now.Sub(pad.lastMoveAt).Seconds()))
			pad.lastMoveAt = now
			v.updateDetachedPointer(a, dx, dy, padW, sw, sh, math.Hypot(dx, dy)/dt)
			a.castMove(st.pointerX, st.pointerY)
		case ui.PointerRelease:
			if !pad.dragging {
				return
			}
			pad.dragging = false
			if pad.multiTouch {
				pad.multiTouch = false
				if st.camera.zoom > 1 {
					v.sendViewport(a, sw, sh)
				}
				return
			}
			if !pad.moved && !pad.scrollZone && v.canControl() {
				a.castClick(st.pointerX, st.pointerY, false)
			} else if pad.moved && !pad.scrollZone && v.canControl() {
				a.castFlushMove()
			}
			pad.scrollZone = false
		case ui.PointerCancel:
			pad.dragging = false
			pad.scrollZone = false
		}
	})
}

func (a *App) mobileScreenCastAppPicker(v *castViewCtx) {
	st := v.st
	ui.Show(v.appsOpen, func() {
		ui.Column().Label("cast.appPicker").Style(
			jui.DialogMotion(), s.Origin(0.5, 0),
			s.Position(s.Absolute), s.Top(12), s.Left(12), s.Right(12), s.MaxHeight(420),
			s.Radius(jui.RadiusLG), s.Padding(jui.Space12), s.Gap(jui.Space8),
			s.Background(s.Palette.Surface), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
		).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(jui.Space8)).Children(func() {
				ui.Text(i18n.T("Apps", "App")).Style(s.Grow(1), mobileFontSize(14.5), s.FontWeight(600), s.TextColor(s.Palette.Text))
				a.mobileIconButton(jui.IconRefresh, "cast.apps.refresh", i18n.T("Refresh", "刷新"), nil, a.loadScreenCastApps)
				a.mobileIconButton(jui.IconClose, "cast.apps.close", i18n.T("Close", "关闭"), nil, func() {
					st.appsOpen = false
					a.refocusCastInput()
					a.publishUI()
				})
			})
			ui.TextInput(v.searchSig).Label("cast.apps.search").Placeholder(i18n.T("Search…", "搜索…")).
				Style(s.Width(s.Fill), s.Height(34), s.Padding(0, jui.Space12), s.Radius(jui.RadiusSM),
					s.Background(s.Palette.Background), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
					mobileFontSize(13)).
				OnChange(a.publishUI)

			rev := a.mobileUIRev()
			ui.Dynamic(func() {
				rev.Get()
				if st.appsLoading {
					ui.Text(i18n.T("Loading…", "加载中…")).Style(mobileFontSize(13), s.TextColor(s.Palette.TextMuted))
					return
				}
				if st.appsErr != "" {
					ui.Text(st.appsErr).Style(mobileFontSize(13), s.TextColor(s.Palette.Danger))
					return
				}
				needle := strings.ToLower(strings.TrimSpace(st.appsQuery))
				var wins []int
				for i, w := range st.windows {
					if needle == "" || strings.Contains(strings.ToLower(w.Owner), needle) || strings.Contains(strings.ToLower(w.Title), needle) {
						wins = append(wins, i)
					}
				}
				var apps []int
				for i, app := range st.installedApps {
					if needle == "" || strings.Contains(strings.ToLower(app.Name), needle) || strings.Contains(strings.ToLower(app.BundleID), needle) {
						apps = append(apps, i)
					}
				}
				if len(wins) == 0 && len(apps) == 0 {
					ui.Text(i18n.T("No matches", "无匹配")).Style(mobileFontSize(13), s.TextColor(s.Palette.TextMuted))
					return
				}
				ui.ScrollView().Style(s.Grow(1), s.MaxHeight(300)).Children(func() {
					if len(wins) > 0 {
						ui.Text(i18n.T("Windows", "窗口")).Style(s.Padding(jui.Space4, jui.Space4, jui.SpaceTight, jui.Space4), mobileFontSize(11.5), s.FontWeight(600), s.TextColor(s.Palette.TextMuted))
						for i, idx := range wins {
							if i > 0 {
								mobileHairline(0)
							}
							win := st.windows[idx]
							b := ui.ButtonBase().Label("cast.window."+win.Owner).Style(
								s.Width(s.Fill), s.Padding(jui.Space8, jui.Space8), s.Radius(jui.RadiusSM),
								s.Background(s.Transparent), s.Hover(s.Background(s.Palette.SurfaceHover)),
							)
							b.Children(func() {
								ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(jui.SpaceTight)).Children(func() {
									ui.Text(win.Owner).Style(mobileFontSize(13.5), s.FontWeight(600), s.TextColor(s.Palette.Text), s.SingleLine(true))
									if win.Title != "" {
										ui.Text(win.Title).Style(mobileFontSize(12), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
									}
								})
							})
							b.OnClick(func() { a.showWindowOnCast(win) })
						}
					}
					if len(apps) > 0 {
						ui.Text(i18n.T("Apps", "App")).Style(s.Padding(jui.Space12, jui.Space4, jui.SpaceTight, jui.Space4), mobileFontSize(11.5), s.FontWeight(600), s.TextColor(s.Palette.TextMuted))
						for pos, idx := range apps {
							if pos > 0 {
								mobileHairline(0)
							}
							app := st.installedApps[idx]
							b := ui.ButtonBase().Label("cast.app."+app.Name).Style(
								s.Width(s.Fill), s.Padding(jui.Space8, jui.Space8), s.Radius(jui.RadiusSM), s.Gap(jui.Space8), s.Align(s.Center),
								s.Background(s.Transparent), s.Hover(s.Background(s.Palette.SurfaceHover)),
							)
							b.Children(func() {
								dot := s.Transparent
								if app.Running {
									dot = s.Palette.Success
								}
								ui.Box().Style(s.Width(6), s.Height(6), s.Radius(jui.RadiusXS), s.NoShrink(true), s.Background(dot))
								ui.Text(app.Name).Style(s.Grow(1), s.MinWidth(0), mobileFontSize(13.5), s.FontWeight(500), s.TextColor(s.Palette.Text), s.SingleLine(true))
							})
							b.OnClick(func() { a.openAppOnCast(app) })
						}
					}
				})
			})
		})
	})
}

func castTwoFingerMetrics(touches map[uint64]*castTouchPoint) (dist, midX, midY float64) {
	if len(touches) < 2 {
		return 0, 0, 0
	}
	var pts [2]*castTouchPoint
	i := 0
	for _, tp := range touches {
		pts[i] = tp
		i++
		if i == 2 {
			break
		}
	}
	dx := pts[1].x - pts[0].x
	dy := pts[1].y - pts[0].y
	return math.Hypot(dx, dy), (pts[0].x + pts[1].x) / 2, (pts[0].y + pts[1].y) / 2
}
