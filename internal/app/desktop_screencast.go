package app

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/i18n"
	jui "jijm/internal/ui"
)

func (a *App) castRemoteHostStates() []RemoteHostState {
	local := a.localExecutionHostID()
	states := a.remoteHostStates()
	out := make([]RemoteHostState, 0, len(states))
	for _, state := range states {
		if state.Local || state.HostID == "" || state.HostID == local {
			continue
		}
		out = append(out, state)
	}
	return out
}

func hostSupportsScreenCast(kind string) bool {
	return kind == "windows" || kind == "macos"
}

func (a *App) castRemoteHostState(hostID string) (RemoteHostState, bool) {
	for _, state := range a.castRemoteHostStates() {
		if state.HostID == hostID {
			return state, true
		}
	}
	return RemoteHostState{}, false
}

func (a *App) historyMachineCastRow(machine string) {
	hostID, ok := strings.CutPrefix(machine, "host:")
	if !ok || hostID == "" {
		return
	}
	state, ok := a.castRemoteHostState(hostID)
	if !ok || !hostSupportsScreenCast(state.Kind) {
		return
	}
	name := strings.TrimSpace(state.Name)
	if name == "" {
		name = hostID
	}
	kind := remoteHostKindLabel(state.Kind)
	active := sel(a, func() bool {
		return a.workbenchPage == pageScreenCast && a.screenCastHostID == hostID
	})
	rowStyle := s.Of(
		s.Width(s.Fill),
		s.Height(28),
		s.Radius(jui.RadiusSM),
		s.Padding(0, jui.Space12, 0, jui.Space16),
		s.Gap(jui.Space8),
		s.Align(s.Center),
		s.Dynamic(func() s.Attr {
			if active.Get() {
				return sidebarActiveRow(ui.Current().Theme())
			}
			return s.Of()
		}),
		s.When(func() bool { return !active.Get() }, s.Hover(s.Background(s.Palette.SurfaceHover))),
	)
	row := ui.ButtonBase().Label("machine screen cast " + hostID).
		Tooltip(i18n.T("Screen Cast", "投屏") + " · " + name + " · " + kind).
		Style(rowStyle)
	row.Children(func() {
		ui.Icon(jui.IconMonitor).Style(s.FontSize(13), s.TextColor(func() s.Color {
			if active.Get() {
				return ui.Current().Theme().Text
			}
			return jui.InkTertiaryColor(ui.Current().Theme())
		}))
		ui.Text(i18n.T("Screen Cast", "投屏")).Style(
			s.FontSize(textSize(textInterface, 0)),
			s.TextColor(s.Palette.Text),
			s.SingleLine(true),
			s.MinWidth(0),
			s.Grow(1),
		)
	})
	row.OnClick(func() {
		a.openDesktopScreenCast(hostID)
		a.publishUI()
	})
}

func (a *App) openDesktopScreenCast(hostID string) {
	hostID = strings.TrimSpace(hostID)
	if hostID == "" {
		return
	}
	if a.workbenchPage == pageScreenCast && a.screenCastHostID == hostID {
		if p := a.castClient.phase; p == castConnecting || p == castPlaying {
			return
		}
	}
	if a.settingsOpen {
		a.closeSettings()
		if a.settingsOpen {
			return
		}
	}
	if a.archive.open {
		a.closeArchive()
	}
	a.clearActiveWebAsset()
	a.mobileUI.castOpen = false
	a.workbenchPage = pageScreenCast
	a.screenCastHostID = hostID
	a.startScreenCastSession(hostID)
	a.publishUI()
}

func (a *App) stopDesktopScreenCastSession() {
	a.stopScreenCastSession()
	a.screenCastHostID = ""
}

func (a *App) closeDesktopScreenCast() {
	a.stopDesktopScreenCastSession()
	if a.workbenchPage == pageScreenCast {
		a.workbenchPage = pageChat
		a.ensureWorkbenchChat()
	}
	a.publishUI()
}

func (a *App) desktopScreenCastPage() {
	v := a.newCastViewCtx()
	st := &a.castClient
	hostID := a.screenCastHostID
	name := sel(a, func() string {
		if state, ok := a.castRemoteHostState(hostID); ok {
			if n := strings.TrimSpace(state.Name); n != "" {
				return n
			}
		}
		return hostID
	})
	kind := sel(a, func() string {
		if state, ok := a.castRemoteHostState(hostID); ok {
			return remoteHostKindLabel(state.Kind)
		}
		return ""
	})
	selectedApp := sel(a, func() string { return st.selectedAppName })
	locked := sel(a, func() bool { return st.locked })

	ui.Column().Label("desktop.screencast").Style(s.Width(s.Fill), s.Height(s.Fill), s.Overflow(s.Clip)).Children(func() {
		ui.Row().Label("desktop.screencast header").Style(
			s.Width(s.Fill), s.Height(44), s.NoShrink(true),
			s.Padding(0, jui.Space16), s.Gap(jui.Space8), s.Align(s.Center),
			s.BorderWidth(0, 0, 0.5, 0), s.BorderColor(s.Palette.Border),
		).Children(func() {
			ui.Icon(jui.IconMonitor).Style(s.FontSize(14), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
			ui.Text(i18n.T("Screen Cast", "投屏")).Style(
				s.FontSize(textSize(textInterface, 0)), s.FontWeight(600), s.TextColor(s.Palette.Text), s.NoShrink(true),
			)
			ui.Text(name.Get()).Style(
				s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted),
				s.SingleLine(true), s.MinWidth(0),
			)
			ui.Text(kind.Get()).Style(
				s.FontSize(textSize(textInterface, -2)), s.TextColor(s.Palette.TextMuted), s.NoShrink(true),
			)
			ui.Spacer()

			apps := ui.ButtonBase().KeepFocus().Label("cast.apps").Tooltip(i18n.T("Apps", "应用")).
				Style(s.Height(26), s.Padding(0, jui.Space8), s.Radius(jui.RadiusSM), s.Gap(jui.Space4), s.Align(s.Center),
					s.Hover(s.Background(s.Palette.SurfaceHover)))
			apps.Children(func() {
				ui.Icon(jui.IconBoard).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
				ui.Dynamic(func() {
					text := selectedApp.Get()
					if text == "" {
						text = i18n.T("Apps", "应用")
					}
					ui.Text(text).Style(
						s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.Text),
						s.SingleLine(true), s.MaxWidth(96),
					)
				})
			})
			apps.OnClick(a.loadScreenCastApps)

			lock := ui.ButtonBase().KeepFocus().Label("cast.lockToggle").
				Tooltip(func() string {
					if locked.Get() {
						return i18n.T("Control", "操控")
					}
					return i18n.T("Watch only", "只看")
				}).
				Style(s.Height(26), s.Padding(0, jui.Space8), s.Radius(jui.RadiusSM), s.Gap(jui.Space4), s.Align(s.Center),
					s.Dynamic(func() s.Attr {
						if locked.Get() {
							return s.Background(s.Palette.SurfacePressed)
						}
						return s.Hover(s.Background(s.Palette.SurfaceHover))
					}))
			lock.Children(func() {
				ui.Icon(jui.IconLock).Style(s.FontSize(12), s.TextColor(func() s.Color {
					if locked.Get() {
						return s.Palette.Text
					}
					return s.Palette.TextMuted
				}), s.NoShrink(true))
				ui.Dynamic(func() {
					text := i18n.T("Watch only", "只看")
					if locked.Get() {
						text = i18n.T("Control", "操控")
					}
					ui.Text(text).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.Text))
				})
			})
			lock.OnClick(func() {
				if !st.locked {
					a.castRelease()
				}
				st.locked = !st.locked
				a.castUpdateLocalCursor()
				a.publishUI()
			})

			reconnect := iconButton(jui.IconRefresh, "cast.reconnect", i18n.T("Reconnect", "重连"), false, func() {
				a.startScreenCastSession(hostID)
				a.publishUI()
			})
			reconnect.KeepFocus()
			iconButton(jui.IconClose, "cast.close", i18n.T("Close", "关闭"), false, func() {
				a.closeDesktopScreenCast()
			})
		})
		ui.Box().Label("desktop.screencast stage").Style(
			s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Position(s.Relative),
		).Children(func() {
			a.mobileScreenCastStage(v, false)
			a.mobileScreenCastAppPicker(v)
		})
	})
}

func (a *App) bindDesktopScreenCastPointer(v *castViewCtx, overlay ui.Element) {
	st := v.st
	stagePad := v.stagePad
	overlay.KeepFocus()
	// While controlling a playing cast, the OS pointer is hidden and the
	// native cast view draws the client-side virtual cursor at the local
	// pointer position. Outside the stage, and in watch-only mode, the
	// normal system pointer stays visible for the rest of the app.
	overlay.Style(s.Cursor(sel(a, func() s.CursorShape {
		if a.castClient.phase == castPlaying && !a.castClient.locked {
			return s.CursorNone
		}
		return s.CursorDefault
	})))
	directPoint := func(lx, ly float64) (float64, float64) {
		b := overlay.Bounds()
		sw, sh := float64(b.W), float64(b.H)
		pic := st.camera.image(st.sourceAspect, sw, sh)
		if pic.isEmpty() {
			return st.pointerX, st.pointerY
		}
		return clamp01((lx - pic.X) / pic.W), clamp01((ly - pic.Y) / pic.H)
	}

	overlay.OnPointerMove(func(x, y float32) {
		if stagePad.dragging || !v.canControl() {
			return
		}
		nx, ny := directPoint(float64(x), float64(y))
		st.pointerX, st.pointerY = nx, ny
		a.castUpdateLocalCursor()
		a.castMove(nx, ny)
	})

	overlay.OnPointer(func(ev ui.PointerEvent) {
		switch ev.Kind {
		case ui.PointerPress:
			if !v.canControl() {
				return
			}
			nx, ny := directPoint(float64(ev.X), float64(ev.Y))
			st.pointerX, st.pointerY = nx, ny
			a.castUpdateLocalCursor()
			if ev.Button == 1 {
				a.castRightClick(nx, ny)
				return
			}
			if ev.Button != 0 {
				return
			}
			stagePad.dragging = true
			stagePad.moved = false
			stagePad.multiTouch = false
			stagePad.downX, stagePad.downY = float64(ev.X), float64(ev.Y)
			a.castPointer("down", nx, ny)
		case ui.PointerMove:
			if !stagePad.dragging || !v.canControl() {
				return
			}
			nx, ny := directPoint(float64(ev.X), float64(ev.Y))
			st.pointerX, st.pointerY = nx, ny
			if dx, dy := float64(ev.X)-stagePad.downX, float64(ev.Y)-stagePad.downY; dx*dx+dy*dy > 4 {
				stagePad.moved = true
			}
			a.castUpdateLocalCursor()
			a.castPointer("drag", nx, ny)
		case ui.PointerRelease:
			if !stagePad.dragging {
				return
			}
			stagePad.dragging = false
			nx, ny := directPoint(float64(ev.X), float64(ev.Y))
			st.pointerX, st.pointerY = nx, ny
			a.castUpdateLocalCursor()
			if v.canControl() {
				a.castPointer("up", nx, ny)
			}
			stagePad.moved = false
		case ui.PointerCancel:
			if stagePad.dragging {
				stagePad.dragging = false
				stagePad.moved = false
				if v.canControl() {
					a.castPointer("up", st.pointerX, st.pointerY)
				}
			}
		}
	})

	overlay.OnScroll(func(ev ui.ScrollEvent) bool {
		if !v.canControl() {
			return false
		}
		nx, ny := directPoint(float64(ev.X), float64(ev.Y))
		st.pointerX, st.pointerY = nx, ny
		a.castUpdateLocalCursor()
		dx, dy := scrollSteps(ev.DX, ev.Precise), scrollSteps(ev.DY, ev.Precise)
		if dx == 0 && dy == 0 {
			return false
		}
		a.castScroll(nx, ny, float64(dx*3), float64(dy*3))
		return true
	})
}

var castKeyNames = map[ui.Key]string{
	ui.KeyEnter: "enter", ui.KeyBackspace: "backspace", ui.KeyEscape: "esc", ui.KeyTab: "tab",
	ui.KeyLeft: "left", ui.KeyRight: "right", ui.KeyUp: "up", ui.KeyDown: "down",
	ui.KeyDelete: "delete", ui.KeyHome: "home", ui.KeyEnd: "end",
	ui.KeyPageUp: "pageup", ui.KeyPageDown: "pagedown",
	ui.KeySpace: " ", ui.KeyMinus: "-", ui.KeyEqual: "=", ui.KeyComma: ",", ui.KeyPeriod: ".",
	ui.KeySlash: "/", ui.KeySemicolon: ";", ui.KeyQuote: "'",
	ui.KeyBracketLeft: "[", ui.KeyBracketRight: "]", ui.KeyBackslash: "\\", ui.KeyBackquote: "`",
	ui.KeyA: "a", ui.KeyB: "b", ui.KeyC: "c", ui.KeyD: "d", ui.KeyE: "e", ui.KeyF: "f", ui.KeyG: "g",
	ui.KeyH: "h", ui.KeyI: "i", ui.KeyJ: "j", ui.KeyK: "k", ui.KeyL: "l", ui.KeyM: "m", ui.KeyN: "n",
	ui.KeyO: "o", ui.KeyP: "p", ui.KeyQ: "q", ui.KeyR: "r", ui.KeyS: "s", ui.KeyT: "t", ui.KeyU: "u",
	ui.KeyV: "v", ui.KeyW: "w", ui.KeyX: "x", ui.KeyY: "y", ui.KeyZ: "z",
	ui.Key0: "0", ui.Key1: "1", ui.Key2: "2", ui.Key3: "3", ui.Key4: "4",
	ui.Key5: "5", ui.Key6: "6", ui.Key7: "7", ui.Key8: "8", ui.Key9: "9",
	ui.KeyF1: "f1", ui.KeyF2: "f2", ui.KeyF3: "f3", ui.KeyF4: "f4", ui.KeyF5: "f5", ui.KeyF6: "f6",
	ui.KeyF7: "f7", ui.KeyF8: "f8", ui.KeyF9: "f9", ui.KeyF10: "f10", ui.KeyF11: "f11", ui.KeyF12: "f12",
}

func castModifierBits(mods ui.Modifiers) uint8 {
	var bits uint8
	if mods&ui.Ctrl != 0 {
		bits |= 1
	}
	if mods&ui.Shift != 0 {
		bits |= 2
	}
	if mods&ui.Alt != 0 {
		bits |= 4
	}
	if mods&ui.Super != 0 {
		bits |= 8
	}
	return bits
}

func (a *App) refocusCastInput() {
	st := &a.castClient
	if a.mobileMode || st.phase == castIdle {
		return
	}
	st.keyboardOpen = true
	st.focusGen++
}

func (a *App) handleDesktopCastKey(k ui.TextKey) bool {
	if k.Mods == ui.Cmd {
		switch k.Key {
		case ui.KeyQ, ui.KeyW, ui.KeyH, ui.KeyM, ui.KeyComma:
			return false
		case ui.KeyV:
			if a.castClient.phase == castPlaying && !a.castClient.locked && a.uiCtx != nil {
				if clip := a.uiCtx.Clipboard().Text(); clip != "" {
					a.castSendText(clip)
				}
			}
			return true
		}
	}
	name, ok := castKeyNames[k.Key]
	if !ok {
		return true
	}
	if a.castClient.phase == castPlaying && !a.castClient.locked {
		a.castSendKeyMods(name, castModifierBits(k.Mods))
	}
	return true
}
