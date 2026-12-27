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

func (a *App) mobileScreenCastBody() {
	c := ui.Current()
	st := &a.castClient
	if st.sourceAspect <= 0 {
		st.sourceAspect = 1.6
	}
	if st.camera.zoom <= 0 {
		st.camera = newCastCamera()
	}

	phase := sel(a, func() castPhase { return st.phase })
	errMsg := sel(a, func() string { return st.errMsg })
	appsOpen := sel(a, func() bool { return st.appsOpen })
	pipActive := sel(a, func() bool { return st.pipActive })
	pipSupportedSig := sel(a, func() bool { return st.pipSupported })
	lockedSig := sel(a, func() bool { return st.locked })
	kbOpenSig := sel(a, func() bool { return st.keyboardOpen })
	selectedAppSig := sel(a, func() string { return st.selectedAppName })
	keySig := a.bindString(&st.keyInput)
	searchSig := a.bindString(&st.appsQuery)

	camRev := ui.NewSignal(0)
	bumpCam := func() { camRev.Update(func(v int) int { return v + 1 }) }

	canControl := func() bool { return !st.locked && st.phase == castPlaying }
	isSplitPortrait := sel(a, func() bool {
		sz := c.Size().Get()
		return sz.Width < mobileWideBreakpoint && sz.Height > sz.Width
	})

	pad := newCastPadState()
	stagePad := newCastPadState()

	useOnPinch := runtime.GOOS == "ios" || runtime.GOOS == "android" || runtime.GOOS == "darwin"

	computeStageSize := func(split bool) (float64, float64) {
		sz := c.Size().Get()
		safe := c.SafeArea().Get()
		w, h := float64(sz.Width), float64(sz.Height)
		if !split {
			return max(1, w-float64(safe.Left+safe.Right)), max(1, h-float64(safe.Top+safe.Bottom))
		}
		sw, sh, _ := castPortraitLayoutMetrics(
			w, h,
			float64(safe.Top), float64(safe.Right), float64(safe.Bottom), float64(safe.Left),
			st.keyboardOpen,
		)
		return sw, sh
	}

	var stageBoxRef ui.Element
	var hasStageBox bool
	actualStageSize := func(split bool) (float64, float64) {
		if hasStageBox {
			b := stageBoxRef.Bounds()
			if b.W > 1 && b.H > 1 {
				return float64(b.W), float64(b.H)
			}
		}
		return computeStageSize(split)
	}

	sendViewport := func(stageW, stageH float64) {
		if st.phase != castPlaying {
			return
		}
		vp := st.camera.viewport(st.sourceAspect, stageW, stageH, 2)
		a.castSendViewport(vp)
	}

	updateDetachedPointer := func(dx, dy, padW, stageW, stageH, speed float64) {
		pic := st.camera.image(st.sourceAspect, stageW, stageH)
		if pic.isEmpty() {
			return
		}
		nx, ny := castDetachedDelta(dx, dy, padW, stageW, pic.W, pic.H, 1.35, speed)
		px := clamp01(st.pointerX + nx)
		py := clamp01(st.pointerY + ny)
		if vis := pic.intersect(stageW, stageH); !vis.isEmpty() {
			minX := (vis.X - pic.X) / pic.W
			maxX := (vis.X + vis.W - pic.X) / pic.W
			minY := (vis.Y - pic.Y) / pic.H
			maxY := (vis.Y + vis.H - pic.Y) / pic.H
			px = min(max(px, minX), maxX)
			py = min(max(py, minY), maxY)
		}
		st.pointerX = px
		st.pointerY = py
		a.castUpdateLocalCursor()
	}

	renderStage := func(split bool) {
		var stageBox ui.Element
		stageStyle := s.Of(s.Width(s.Fill), s.Background(s.Hex("#09090b")), s.Overflow(s.Clip))
		if split {
			stageStyle = s.Of(stageStyle, s.Grow(1), s.MinHeight(180), s.Radius(jui.RadiusLG))
		} else {
			stageStyle = s.Of(stageStyle, s.Grow(1), s.MinHeight(0))
		}
		stageBox = ui.Box().Label("cast.stage").Style(stageStyle)
		stageBoxRef = stageBox
		hasStageBox = true
		stageBox.Children(func() {
			videoBox := ui.Box().Style(
				s.Position(s.Absolute),
				s.Left(func() float32 {
					camRev.Get()
					kbOpenSig.Get()
					sw, sh := computeStageSize(split)
					if b := stageBox.Bounds(); b.W > 1 && b.H > 1 {
						sw, sh = float64(b.W), float64(b.H)
					}
					return float32(st.camera.image(st.sourceAspect, sw, sh).X)
				}),
				s.Top(func() float32 {
					camRev.Get()
					kbOpenSig.Get()
					sw, sh := computeStageSize(split)
					if b := stageBox.Bounds(); b.W > 1 && b.H > 1 {
						sw, sh = float64(b.W), float64(b.H)
					}
					return float32(st.camera.image(st.sourceAspect, sw, sh).Y)
				}),
				s.Width(func() float32 {
					camRev.Get()
					kbOpenSig.Get()
					sw, sh := computeStageSize(split)
					if b := stageBox.Bounds(); b.W > 1 && b.H > 1 {
						sw, sh = float64(b.W), float64(b.H)
					}
					return float32(st.camera.image(st.sourceAspect, sw, sh).W)
				}),
				s.Height(func() float32 {
					camRev.Get()
					kbOpenSig.Get()
					sw, sh := computeStageSize(split)
					if b := stageBox.Bounds(); b.W > 1 && b.H > 1 {
						sw, sh = float64(b.W), float64(b.H)
					}
					return float32(st.camera.image(st.sourceAspect, sw, sh).H)
				}),
			)
			videoBox.Children(func() {
				ui.DynamicOn(sel(a, func() int { return st.gen }).Get, func(int) {
					if st.view != nil {
						ui.NativeView(st.view).Style(s.Width(s.Fill), s.Height(s.Fill))
					}
				})
			})

			var overlay ui.Element
			overlay = ui.Box().Label("cast.stageOverlay").Style(
				s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0), s.Bottom(0),
			)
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
						stagePad.twoFingerDist, stagePad.twoFingerMidX, stagePad.twoFingerMidY = castTwoFingerMetrics(stagePad.touches)
					} else if len(stagePad.touches) == 1 {
						stagePad.multiTouch = false
						stagePad.moved = false
						stagePad.downAt = time.Now()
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
						if !useOnPinch && stagePad.twoFingerDist > 8 && dist > 8 {
							scale := dist / stagePad.twoFingerDist
							st.camera.pinch(scale, stagePad.twoFingerMidX, stagePad.twoFingerMidY, mx, my, st.sourceAspect, sw, sh)
							bumpCam()
						}
						stagePad.twoFingerDist, stagePad.twoFingerMidX, stagePad.twoFingerMidY = dist, mx, my
						return
					}
					if math.Hypot(tp.x-stagePad.downX, tp.y-stagePad.downY) > 6 {
						stagePad.moved = true
					}
					if !split && canControl() {
						nx, ny := directPoint(tp.x, tp.y)
						st.pointerX, st.pointerY = nx, ny
						a.castUpdateLocalCursor()
						a.castMove(nx, ny)
					} else if st.camera.zoom > 1 {
						st.camera.pan(dx, dy, st.sourceAspect, sw, sh)
						bumpCam()
					}
				case ui.TouchEnded, ui.TouchCanceled:
					wasSingle := len(stagePad.touches) == 1 && !stagePad.multiTouch
					tp := stagePad.touches[ev.ID]
					delete(stagePad.touches, ev.ID)
					if stagePad.multiTouch && len(stagePad.touches) == 0 {
						stagePad.multiTouch = false
						sendViewport(sw, sh)
						return
					}
					if ev.Phase == ui.TouchCanceled || tp == nil || !wasSingle {
						return
					}
					if !split && canControl() {
						if !stagePad.moved {
							nx, ny := directPoint(tp.x, tp.y)
							now := time.Now()
							// Snap rapid multi-taps to the first tap's point so macOS double/triple-click triggers reliably.
							if now.Sub(stagePad.lastTapAt) <= 450*time.Millisecond &&
								math.Hypot(tp.x-stagePad.lastTapX, tp.y-stagePad.lastTapY) <= 24 {
								nx, ny = stagePad.lastTapNX, stagePad.lastTapNY
							} else {
								stagePad.lastTapX, stagePad.lastTapY = tp.x, tp.y
								stagePad.lastTapNX, stagePad.lastTapNY = nx, ny
							}
							stagePad.lastTapAt = now
							st.pointerX, st.pointerY = nx, ny
							a.castUpdateLocalCursor()
							a.castClick(nx, ny, false)
						} else {
							a.castFlushMove()
						}
					} else if st.camera.zoom > 1 {
						sendViewport(sw, sh)
					}
				}
			})
			overlay.OnPinch(func(pinch ui.Pinch) {
				if !useOnPinch {
					return
				}
				b := overlay.Bounds()
				sw, sh := float64(b.W), float64(b.H)
				if sw <= 0 || sh <= 0 {
					return
				}
				stagePad.multiTouch = true
				stagePad.moved = true
				st.camera.pinch(float64(pinch.Scale), float64(pinch.X), float64(pinch.Y), float64(pinch.X), float64(pinch.Y), st.sourceAspect, sw, sh)
				bumpCam()
				if now := time.Now(); now.Sub(stagePad.lastPinchViewportAt) >= 250*time.Millisecond {
					stagePad.lastPinchViewportAt = now
					sendViewport(sw, sh)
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
					if !split && canControl() && ev.Button == 1 {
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
					if math.Hypot(lx-stagePad.downX, ly-stagePad.downY) > 6 {
						stagePad.moved = true
					}
					if !split && canControl() {
						nx, ny := directPoint(lx, ly)
						st.pointerX, st.pointerY = nx, ny
						a.castUpdateLocalCursor()
						a.castMove(nx, ny)
					} else if st.camera.zoom > 1 {
						st.camera.pan(dx, dy, st.sourceAspect, sw, sh)
						bumpCam()
					}
				case ui.PointerRelease:
					if !stagePad.dragging {
						return
					}
					stagePad.dragging = false
					if stagePad.multiTouch {
						stagePad.multiTouch = false
						sendViewport(sw, sh)
						return
					}
					if !split && canControl() {
						if !stagePad.moved {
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

			ui.Show(sel(a, func() bool { return phase.Get() != castPlaying }), func() {
				ui.Column().Style(
					s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0), s.Bottom(0),
					s.Align(s.Center), s.Justify(s.Center), s.Gap(jui.Space12), s.Padding(jui.Space24),
				).Children(func() {
					ui.Text(func() string {
						if errMsg.Get() != "" {
							return errMsg.Get()
						}
						return i18n.T("Waiting for video stream…", "正在等待投屏画面…")
					}).Style(mobileFontSize(14), s.TextColor(s.Hex("#e4e4e7")))
					ui.Show(sel(a, func() bool { return phase.Get() == castError || phase.Get() == castUnavailable }), func() {
						a.mobilePillButton(i18n.T("Reconnect", "重新连接"), "cast.retry", true, func() {
							a.startScreenCastSession(st.hostID)
							a.publishUI()
						})
					})
				})
			})
		})
	}

	renderKeyboardStrip := func() {
		ui.Column().Label("cast.keyboardBar").Style(
			s.Width(s.Fill), s.NoShrink(true),
			s.Background(s.Palette.Surface),
		).Children(func() {
			mobileHairline(0)
			clusters := [][]struct{ label, key string }{
				{{"Esc", "esc"}, {"Tab", "tab"}, {"Enter", "enter"}, {"⌫", "backspace"}},
				{{"←", "left"}, {"→", "right"}, {"↑", "up"}, {"↓", "down"}},
				{{"⌘C", "cmd+c"}, {"⌘V", "cmd+v"}, {"⌘A", "cmd+a"}, {"⌘Z", "cmd+z"}},
			}
			ui.ScrollView().Style(
				s.Width(s.Fill), s.Height(40), s.Direction(s.Horizontal), s.Overflow(s.ScrollX),
				s.Padding(jui.Space4, jui.Space12), s.Gap(jui.Space16), s.Align(s.Center),
			).Children(func() {
				for _, group := range clusters {
					ui.Row().Style(s.Gap(jui.Space4), s.Align(s.Center), s.NoShrink(true)).Children(func() {
						for _, qk := range group {
							entry := qk
							mobileKeyChip(entry.label, "cast.key."+entry.key, true, func() {
								a.castSendKey(entry.key)
							})
						}
					})
				}
			})
			ui.Row().Style(s.Width(s.Fill), s.Padding(jui.Space4, jui.Space12, jui.Space8, jui.Space12), s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
				ui.TextInput(keySig).Label("cast.textInput").Placeholder(i18n.T("Type text to send…", "输入要发送到 Mac 的文字…")).
					Style(s.Grow(1), s.MinWidth(0), s.Height(36), s.Padding(0, jui.Space12), s.Radius(20),
						s.Background(s.Palette.Background), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
						mobileFontSize(13))
				a.mobilePillButton(i18n.T("Send", "发送"), "cast.sendText", true, func() {
					text := st.keyInput
					st.keyInput = ""
					a.castSendText(text)
					a.publishUI()
				}).Style(s.Height(36), s.Padding(0, jui.Space16), s.Radius(20))
				a.mobileIconButton(jui.IconChevronDown, "cast.keyboardHide", i18n.T("Hide keyboard", "收起键盘"), nil, func() {
					st.keyboardOpen = false
					a.publishUI()
				})
			})
		})
	}

	renderAppsButton := func() {
		b := ui.ButtonBase().Label("cast.apps").Tooltip(i18n.T("Switch App", "切换 App")).Style(
			s.Height(34), s.Padding(0, jui.Space12), s.Radius(jui.RadiusLG), s.Gap(jui.Space4), s.Align(s.Center), s.NoShrink(true),
			s.Background(func() s.Color { return jui.ControlSurface(c.Theme()) }),
			s.Hover(s.Background(s.Palette.SurfacePressed)),
		)
		b.Children(func() {
			ui.Icon(jui.IconBoard).Style(s.FontSize(13), s.TextColor(s.Palette.Text), s.NoShrink(true))
			ui.Text(func() string {
				if name := selectedAppSig.Get(); name != "" {
					return name
				}
				return i18n.T("Apps", "切换 App")
			}).Style(mobileFontSize(12.5), s.FontWeight(600), s.TextColor(s.Palette.Text), s.SingleLine(true), s.MaxWidth(84))
		})
		b.OnClick(a.loadScreenCastApps)
	}

	renderCircleToggle := func(label, tip string, ic *ui.SVG, active bool, fn func()) {
		b := ui.ButtonBase().Label(label).Tooltip(tip).Style(
			s.Width(34), s.Height(34), s.Radius(jui.RadiusLG), s.NoShrink(true),
			s.Align(s.Center), s.Justify(s.Center),
			s.Background(func() s.Color {
				if active {
					return s.Palette.Text
				}
				return jui.ControlSurface(c.Theme())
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

	renderCloseButton := func() {
		b := ui.ButtonBase().Label("cast.close").Tooltip(i18n.T("Close", "结束投屏")).Style(
			s.Width(34), s.Height(34), s.Radius(jui.RadiusLG), s.NoShrink(true),
			s.Align(s.Center), s.Justify(s.Center),
			s.Background(func() s.Color { return jui.ControlSurface(c.Theme()) }),
			s.Hover(s.Background(s.Palette.SurfacePressed)),
		)
		b.Children(func() {
			ui.Icon(jui.IconClose).Style(s.FontSize(15), s.TextColor(s.Palette.Text))
		})
		b.OnClick(a.closeScreenCast)
	}

	renderKeyboardToggle := func(kbOn bool) {
		renderCircleToggle("cast.keyboardToggle", i18n.T("Keyboard", "键盘"), jui.IconKeyboard, kbOn, func() {
			st.keyboardOpen = !st.keyboardOpen
			a.publishUI()
		})
	}

	renderLockToggle := func(locked bool) {
		lockTip := i18n.T("Lock input (watch only)", "只看模式")
		if locked {
			lockTip = i18n.T("Unlock control", "开始操控")
		}
		renderCircleToggle("cast.lockToggle", lockTip, jui.IconLock, !locked, func() {
			if !st.locked {
				a.castRelease()
			}
			st.locked = !st.locked
			a.castUpdateLocalCursor()
			a.publishUI()
		})
	}

	renderPiPToggle := func(pipOn bool) {
		tip := i18n.T("Picture in Picture", "画中画")
		if pipOn {
			tip = i18n.T("Exit Picture in Picture", "退出画中画")
		}
		renderCircleToggle("cast.pip", tip, jui.IconPiP, pipOn, func() {
			if st.view != nil {
				st.view.TogglePiP()
			}
		})
	}

	renderReconnectButton := func() {
		a.mobileIconButton(jui.IconRefresh, "cast.reconnect", i18n.T("Reconnect", "重连"), nil, func() {
			a.startScreenCastSession(st.hostID)
			a.publishUI()
		})
	}

	renderShortcutChips := func(split bool) {
		mobileKeyChip("⌘C", "cast.cmdC", true, func() { a.castSendKeyMods("c", 8) })
		mobileKeyChip("⌘V", "cast.cmdV", true, func() { a.castSendKeyMods("v", 8) })
		mobileKeyChip("Esc", "cast.esc", true, func() { a.castSendKey("esc") })
		mobileKeyChip(i18n.T("Right", "右键"), "cast.rightClick", false, func() {
			if canControl() {
				a.castRightClick(st.pointerX, st.pointerY)
			}
		})
		if st.camera.zoom > 1 {
			mobileKeyChip("1×", "cast.resetZoom", true, func() {
				st.camera.reset()
				bumpCam()
				sw, sh := actualStageSize(split)
				sendViewport(sw, sh)
			})
		}
	}

	renderActionControls := func(split bool) {
		ui.Dynamic(func() {
			kbOn := kbOpenSig.Get()
			locked := lockedSig.Get()
			camRev.Get()
			pipOn := pipActive.Get()
			pipSupported := pipSupportedSig.Get()
			renderKeyboardToggle(kbOn)
			renderLockToggle(locked)
			renderShortcutChips(split)
			if pipSupported {
				renderPiPToggle(pipOn)
			}
			renderReconnectButton()
		})
	}

	renderPortraitToolbar := func() {
		ui.Column().Label("cast.toolbar").Style(
			s.Width(s.Fill), s.Height(float32(castPortraitToolbarHeight)), s.NoShrink(true),
			s.Padding(0, jui.Space12), s.Gap(jui.SpaceNone), s.Justify(s.Center),
		).Children(func() {
			ui.Row().Label("cast.toolbar.row.main").Style(
				s.Width(s.Fill), s.Height(float32(castPortraitToolbarRowH)), s.Align(s.Center), s.Gap(jui.Space4),
			).Children(func() {
				renderAppsButton()
				ui.Spacer()
				ui.Dynamic(func() {
					kbOn := kbOpenSig.Get()
					locked := lockedSig.Get()
					pipOn := pipActive.Get()
					pipSupported := pipSupportedSig.Get()
					renderKeyboardToggle(kbOn)
					renderLockToggle(locked)
					if pipSupported {
						renderPiPToggle(pipOn)
					}
					renderReconnectButton()
				})
				renderCloseButton()
			})
			ui.Row().Label("cast.toolbar.row.keys").Style(
				s.Width(s.Fill), s.Height(float32(castPortraitToolbarRowH)), s.Align(s.Center), s.Gap(jui.Space4),
			).Children(func() {
				ui.Dynamic(func() {
					camRev.Get()
					renderShortcutChips(true)
				})
			})
		})
	}

	renderDetachedTrackpad := func() {
		slab := ui.Box().Label("cast.trackpad").Style(
			s.Width(s.Fill),
			s.Height(func() float32 {
				sz := c.Size().Get()
				safe := c.SafeArea().Get()
				_, _, reserve := castPortraitLayoutMetrics(
					float64(sz.Width), float64(sz.Height),
					float64(safe.Top), float64(safe.Right), float64(safe.Bottom), float64(safe.Left),
					false,
				)
				return float32(reserve)
			}),
			s.NoShrink(true),
			s.Radius(jui.RadiusXL, jui.RadiusXL, 0, 0), s.Overflow(s.Clip),
			s.Background(func() s.Color { return jui.GroupSurface(c.Theme()) }),
			s.Align(s.Center), s.Justify(s.Center),
		)

		var touchArea ui.Element
		slab.Children(func() {

			ui.Text(func() string {
				if phase.Get() != castPlaying {
					return i18n.T("Waiting for video", "等待画面")
				}
				if lockedSig.Get() {
					return i18n.T("Watch only", "只看模式")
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
				s.Background(func() s.Color { return c.Theme().Text.Alpha(0.03) }),
			).Children(func() {
				ui.Box().Style(s.Position(s.Absolute), s.Top(0), s.Bottom(0), s.Left(0), s.Width(1)).Draw(func(p *ui.Painter, r ui.Rect) {
					var path ui.Path
					path.MoveTo(r.X+0.5, r.Y).LineTo(r.X+0.5, r.Y+r.H)
					p.StrokePath(&path, 0.5, c.Theme().Border)
				})
				ui.Icon(jui.IconDown).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
			})

			touchArea = ui.Box().Style(s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0), s.Bottom(0))
			inScrollZone := func(x, padW float64) bool {
				return x >= padW-castScrollZoneWidth(padW)
			}
			touchArea.OnTouch(func(ev ui.Touch) {
				pad.lastTouchAt = time.Now()
				b := touchArea.Bounds()
				padW := float64(b.W)
				sw, sh := actualStageSize(true)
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
						if !useOnPinch && pad.twoFingerDist > 12 && dist > 12 && math.Abs(dist-pad.twoFingerDist) > 4 {
							scale := dist / pad.twoFingerDist
							st.camera.pinch(scale, sw/2, sh/2, sw/2, sh/2, st.sourceAspect, sw, sh)
							bumpCam()
						} else if !useOnPinch && canControl() && (math.Abs(mdx) > 0.5 || math.Abs(mdy) > 0.5) {
							a.castScroll(st.pointerX, st.pointerY, mdx, mdy)
						}
						pad.twoFingerDist, pad.twoFingerMidX, pad.twoFingerMidY = dist, mx, my
						return
					}
					if pad.scrollZone {
						if canControl() {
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
						if canControl() && now.Sub(pad.downAt) >= 350*time.Millisecond {
							pad.longDrag = true
							mygo.Haptics.Medium()
							a.castPointer("down", st.pointerX, st.pointerY)
						}
					}
					if !canControl() {
						st.camera.pan(dx, dy, st.sourceAspect, sw, sh)
						bumpCam()
						return
					}
					dt := max(1.0/240, min(0.06, now.Sub(pad.lastMoveAt).Seconds()))
					pad.lastMoveAt = now
					speed := math.Hypot(dx, dy) / dt
					updateDetachedPointer(dx, dy, padW, sw, sh, speed)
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
						if wasTwo && !pad.multiMoved && ev.Phase == ui.TouchEnded && canControl() {
							pad.lastClickAt = time.Time{}
							mygo.Haptics.Medium()
							a.castRightClick(st.pointerX, st.pointerY)
						}
						if len(pad.touches) == 0 {
							pad.multiTouch = false
							if st.camera.zoom > 1 {
								sendViewport(sw, sh)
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
						if math.Abs(pad.scrollAccum) >= 0.5 && canControl() {
							a.castScroll(st.pointerX, st.pointerY, 0, pad.scrollAccum)
						}
						pad.scrollAccum = 0
						pad.scrollZone = false
						return
					}
					if !pad.moved && canControl() {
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
					} else if pad.moved && canControl() {
						a.castFlushMove()
					}
				}
			})
			touchArea.OnPinch(func(pinch ui.Pinch) {
				if !useOnPinch {
					return
				}
				sw, sh := actualStageSize(true)
				if sw <= 0 || sh <= 0 {
					return
				}
				pad.multiTouch = true
				pad.multiMoved = true
				cx, cy := float64(pinch.X), float64(pinch.Y)
				scale := float64(pinch.Scale)
				centerMoved := pad.pinchSeen && math.Hypot(cx-pad.lastPinchCX, cy-pad.lastPinchCY) > 1
				if centerMoved && math.Abs(math.Log(max(scale, 1e-6))) < 0.02 {

					if canControl() {
						a.castScroll(st.pointerX, st.pointerY, cx-pad.lastPinchCX, cy-pad.lastPinchCY)
					}
				} else if scale > 0 {
					st.camera.pinch(scale, sw/2, sh/2, sw/2, sh/2, st.sourceAspect, sw, sh)
					bumpCam()
				}
				pad.pinchSeen = true
				pad.lastPinchCX, pad.lastPinchCY = cx, cy
				if now := time.Now(); now.Sub(pad.lastPinchViewportAt) >= 250*time.Millisecond {
					pad.lastPinchViewportAt = now
					sendViewport(sw, sh)
				}
			})
			touchArea.OnPointer(func(ev ui.PointerEvent) {
				if time.Since(pad.lastTouchAt) < 500*time.Millisecond {
					return
				}
				b := touchArea.Bounds()
				padW := float64(b.W)
				sw, sh := actualStageSize(true)
				if padW <= 0 || sw <= 0 || sh <= 0 {
					return
				}
				lx, ly := float64(ev.X), float64(ev.Y)
				switch ev.Kind {
				case ui.PointerPress:
					if ev.Button == 1 && canControl() {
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
						if canControl() {
							a.castScroll(st.pointerX, st.pointerY, 0, dy*3.0)
						}
						return
					}
					if !canControl() {
						st.camera.pan(dx, dy, st.sourceAspect, sw, sh)
						bumpCam()
						return
					}
					now := time.Now()
					dt := max(1.0/240, min(0.06, now.Sub(pad.lastMoveAt).Seconds()))
					pad.lastMoveAt = now
					updateDetachedPointer(dx, dy, padW, sw, sh, math.Hypot(dx, dy)/dt)
					a.castMove(st.pointerX, st.pointerY)
				case ui.PointerRelease:
					if !pad.dragging {
						return
					}
					pad.dragging = false
					if pad.multiTouch {
						pad.multiTouch = false
						if st.camera.zoom > 1 {
							sendViewport(sw, sh)
						}
						return
					}
					if !pad.moved && !pad.scrollZone && canControl() {
						a.castClick(st.pointerX, st.pointerY, false)
					} else if pad.moved && !pad.scrollZone && canControl() {
						a.castFlushMove()
					}
					pad.scrollZone = false
				case ui.PointerCancel:
					pad.dragging = false
					pad.scrollZone = false
				}
			})

			panBtn := ui.Box().Label("cast.panHandle").Tooltip(i18n.T("Tap to zoom 2×, drag to pan", "点按 2× 缩放，拖动平移")).Style(
				s.Position(s.Absolute), s.Top(8),
				s.Right(func() float32 {
					b := slab.Bounds()
					return float32(castScrollZoneWidth(float64(b.W)) + 8)
				}),
				s.Width(36), s.Height(36), s.Radius(20),
				s.Align(s.Center), s.Justify(s.Center),
				s.Background(func() s.Color {
					camRev.Get()
					if st.camera.zoom > 1 {
						return s.Palette.Text
					}
					return jui.ControlSurface(c.Theme())
				}),
			)
			panBtn.Children(func() {
				ui.Icon(jui.IconExpand).Style(s.FontSize(14), s.TextColor(func() s.Color {
					camRev.Get()
					if st.camera.zoom > 1 {
						return s.Palette.Background
					}
					return s.Palette.Text
				}))
			})
			panBtn.OnPointer(func(ev ui.PointerEvent) {
				sw, sh := actualStageSize(true)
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
						bumpCam()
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
						bumpCam()
					}
					sendViewport(sw, sh)
				case ui.PointerCancel:
					pad.panDragging = false
				}
			})
		})
	}

	renderAppPicker := func() {
		ui.Show(appsOpen, func() {
			ui.Column().Label("cast.appPicker").Style(
				jui.DialogMotion(), s.Origin(0.5, 0),
				s.Position(s.Absolute), s.Top(12), s.Left(12), s.Right(12), s.MaxHeight(420),
				s.Radius(jui.RadiusLG), s.Padding(jui.Space12), s.Gap(jui.Space8),
				s.Background(s.Palette.Surface), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
			).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(jui.Space8)).Children(func() {
					ui.Text(i18n.T("Switch App", "切换 App")).Style(s.Grow(1), mobileFontSize(14.5), s.FontWeight(600), s.TextColor(s.Palette.Text))
					a.mobileIconButton(jui.IconRefresh, "cast.apps.refresh", i18n.T("Refresh", "刷新"), nil, a.loadScreenCastApps)
					a.mobileIconButton(jui.IconClose, "cast.apps.close", i18n.T("Close", "关闭"), nil, func() {
						st.appsOpen = false
						a.publishUI()
					})
				})
				ui.TextInput(searchSig).Label("cast.apps.search").Placeholder(i18n.T("Search apps or windows…", "搜索 App 或窗口…")).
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
					var wins []struct {
						idx   int
						owner string
						title string
					}
					for i, w := range st.windows {
						if needle == "" || strings.Contains(strings.ToLower(w.Owner), needle) || strings.Contains(strings.ToLower(w.Title), needle) {
							wins = append(wins, struct {
								idx   int
								owner string
								title string
							}{i, w.Owner, w.Title})
						}
					}
					var apps []int
					for i, app := range st.installedApps {
						if needle == "" || strings.Contains(strings.ToLower(app.Name), needle) || strings.Contains(strings.ToLower(app.BundleID), needle) {
							apps = append(apps, i)
						}
					}
					if len(wins) == 0 && len(apps) == 0 {
						ui.Text(i18n.T("No matching windows or apps", "没有匹配的窗口或应用")).Style(mobileFontSize(13), s.TextColor(s.Palette.TextMuted))
						return
					}
					ui.ScrollView().Style(s.Grow(1), s.MaxHeight(300)).Children(func() {
						if len(wins) > 0 {
							ui.Text(i18n.T("Open windows", "当前窗口")).Style(s.Padding(jui.Space4, jui.Space4, jui.SpaceTight, jui.Space4), mobileFontSize(11.5), s.FontWeight(600), s.TextColor(s.Palette.TextMuted))
							for i, item := range wins {
								if i > 0 {
									mobileHairline(0)
								}
								win := st.windows[item.idx]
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
							ui.Text(i18n.T("Mac apps", "Mac 应用")).Style(s.Padding(jui.Space12, jui.Space4, jui.SpaceTight, jui.Space4), mobileFontSize(11.5), s.FontWeight(600), s.TextColor(s.Palette.TextMuted))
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

	ui.Column().Label("mobile.screencast").Style(s.Width(s.Fill), s.Height(s.Fill), s.Overflow(s.Clip)).Children(func() {
		ui.DynamicOn(isSplitPortrait.Get, func(split bool) {
			if split {
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.Palette.Background)).Children(func() {
					ui.Box().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(180), s.Padding(jui.Space4, jui.Space8, 0, jui.Space8)).Children(func() {
						renderStage(true)
						renderAppPicker()
					})

					renderPortraitToolbar()
					ui.Show(kbOpenSig, renderKeyboardStrip, renderDetachedTrackpad)
				})
				return
			}

			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.Palette.Background)).Children(func() {
				ui.Box().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
					renderStage(false)
					ui.Row().Style(
						s.Position(s.Absolute), s.Top(10), s.Left(10), s.Right(10),
						s.Gap(jui.Space8), s.Align(s.Center),
					).Children(func() {
						renderAppsButton()
						ui.Spacer()
						renderActionControls(false)
						renderCloseButton()
					})
					renderAppPicker()
				})
				ui.Show(kbOpenSig, renderKeyboardStrip)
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
