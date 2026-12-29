package app

import (
	"fmt"
	"math"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/core"
	"jijm/internal/i18n"
	rd "jijm/internal/remotedesktop"
	jui "jijm/internal/ui"
)

const remoteDesktopMoveInterval = 16 * time.Millisecond // 60Hz pointer coalescing

type remoteDesktopPageKey struct {
	state      rd.State
	hasCert    bool
	err        string
	hasNative  bool
	scaleMode  rd.ScaleMode
	assetHost  string
	assetPort  int
	assetTitle string
}

// Zero-topbar full-bleed native 60fps remote desktop (RDP / VNC) inside the main white floating card.
func (a *App) remoteDesktopPage(assetID string) {
	asset, _, ok := a.webAssetByID(assetID)
	if !ok || !asset.IsRemoteDesktop() {
		a.clearActiveWebAsset()
		a.workbenchChatPage()
		return
	}
	a.ensureRemoteDesktopEntry(asset)

	key := sel(a, func() remoteDesktopPageKey {
		cur, _, ok := a.webAssetByID(assetID)
		if !ok {
			return remoteDesktopPageKey{}
		}
		e := a.remoteDesktopEntry(assetID)
		k := remoteDesktopPageKey{
			assetHost:  cur.Host,
			assetPort:  cur.EffectivePort(),
			assetTitle: cur.DisplayTitle(),
		}
		if e != nil {
			k.state = e.state
			k.hasCert = e.certPrompt != nil
			k.err = e.err
			k.hasNative = e.presenter != nil && e.presenter.NativeView() != 0
			k.scaleMode = e.scaleMode
		}
		return k
	})

	ui.Column().Label("remote desktop page").Style(s.Width(s.Fill), s.Height(s.Fill), s.Overflow(s.Clip)).Children(func() {
		ui.DynamicOn(key.Get, func(k remoteDesktopPageKey) {
			cur, _, ok := a.webAssetByID(assetID)
			if !ok {
				return
			}
			entry := a.remoteDesktopEntry(assetID)
			if entry == nil {
				return
			}
			switch {
			case k.hasCert && entry.certPrompt != nil:
				a.remoteDesktopCertCard(cur, entry.certPrompt)
			case k.state == rd.StateConnected:
				a.remoteDesktopCanvas(cur, entry)
			case k.state == rd.StateConnecting:
				a.remoteDesktopConnectingView(cur)
			default:
				a.remoteDesktopFallbackCard(cur, entry)
			}
		})
	})
}

func (a *App) remoteDesktopCanvas(asset core.Asset, entry *remoteDesktopEntry) {
	c := ui.Current()
	winSize := c.Size()
	winScale := c.Scale()
	frameRev := sel(a, func() uint64 {
		if e := a.remoteDesktopEntry(asset.ID); e != nil {
			return e.frameRev
		}
		return 0
	})

	container := ui.Box().Label("remote desktop canvas " + asset.ID).Style(
		s.Position(s.Relative),
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Background(s.Hex("#111111")),
		s.Overflow(s.Clip),
	)
	container.Children(func() {
		if entry.presenter != nil && entry.presenter.NativeView() != 0 {
			ui.NativeView(entry.presenter).Label("remote desktop native surface").Style(
				s.Position(s.Absolute),
				s.Top(0), s.Right(0), s.Bottom(0), s.Left(0),
			)
		} else if entry.presenter != nil {
			fit := ui.Contain
			if entry.scaleMode == rd.ScaleNative {
				fit = ui.NaturalSize
			}
			ui.Image(func() ui.ImageSource {
				_ = frameRev.Get()
				if e := a.remoteDesktopEntry(asset.ID); e != nil && e.presenter != nil {
					return e.presenter.FallbackBitmap()
				}
				return nil
			}).Fit(fit).Style(s.Width(s.Fill), s.Height(s.Fill))
		}

		// Transparent interactive input surface on top of the native/bitmap presenter.
		overlay := ui.Box().Label("remote desktop input " + asset.ID).
			Focusable().
			FocusRing(false).
			Style(
				s.Position(s.Absolute),
				s.Top(0), s.Right(0), s.Bottom(0), s.Left(0),
				s.Cursor(s.CursorDefault),
			)

		syncBounds := func() (float32, float32) {
			b := overlay.Bounds()
			if b.W > 0 && b.H > 0 {
				sc := float64(winScale.Peek())
				if sc <= 0 {
					sc = 2.0
				}
				a.scheduleRemoteDesktopResize(asset.ID, b.W, b.H, sc)
				return b.W, b.H
			}
			return entry.viewW, entry.viewH
		}

		// React to window size / DPI changes to keep backing scale and RDP desktop size synced.
		ui.Dynamic(func() {
			_ = winSize.Get()
			sc := float64(winScale.Get())
			if sc <= 0 {
				sc = 2.0
			}
			if b := overlay.Bounds(); b.W > 0 && b.H > 0 {
				a.scheduleRemoteDesktopResize(asset.ID, b.W, b.H, sc)
			}
		})

		overlay.OnFocus(func(in bool) {
			a.setRemoteDesktopFocus(asset.ID, in)
		})

		mapCoords := func(x, y float32) (int, int, bool) {
			e := a.remoteDesktopEntry(asset.ID)
			if e == nil || e.session == nil {
				return 0, 0, false
			}
			vw, vh := syncBounds()
			rw, rh := e.remoteW, e.remoteH
			if (rw <= 0 || rh <= 0) && e.presenter != nil {
				rw, rh = e.presenter.FrameSize()
			}
			return rd.MapPointer(float64(x), float64(y), float64(vw), float64(vh), rw, rh, e.scaleMode)
		}

		overlay.OnPointer(func(ev ui.PointerEvent) {
			e := a.remoteDesktopEntry(asset.ID)
			if e == nil || e.session == nil {
				return
			}
			btnBit := pointerButtonBit(ev.Button)
			switch ev.Kind {
			case ui.PointerPress:
				overlay.Focus()
				e.buttons |= btnBit
				if rx, ry, ok := mapCoords(ev.X, ev.Y); ok {
					e.session.SendPointer(rx, ry, e.buttons)
				}
			case ui.PointerMove:
				now := time.Now()
				if now.Sub(e.lastMoveSent) < remoteDesktopMoveInterval {
					return
				}
				e.lastMoveSent = now
				if rx, ry, ok := mapCoords(ev.X, ev.Y); ok {
					e.session.SendPointer(rx, ry, e.buttons)
				}
			case ui.PointerRelease, ui.PointerCancel:
				e.buttons &^= btnBit
				if rx, ry, ok := mapCoords(ev.X, ev.Y); ok {
					e.session.SendPointer(rx, ry, e.buttons)
				}
			}
		})

		overlay.OnPointerMove(func(x, y float32) {
			e := a.remoteDesktopEntry(asset.ID)
			if e == nil || e.session == nil {
				return
			}
			now := time.Now()
			if now.Sub(e.lastMoveSent) < remoteDesktopMoveInterval {
				return
			}
			e.lastMoveSent = now
			if rx, ry, ok := mapCoords(x, y); ok {
				e.session.SendPointer(rx, ry, e.buttons)
			}
		})

		overlay.OnScroll(func(ev ui.ScrollEvent) bool {
			e := a.remoteDesktopEntry(asset.ID)
			if e == nil || e.session == nil {
				return false
			}
			rx, ry, ok := mapCoords(ev.X, ev.Y)
			if !ok {
				return false
			}
			dx := scrollSteps(ev.DX, ev.Precise)
			dy := scrollSteps(ev.DY, ev.Precise)
			if dx != 0 || dy != 0 {
				e.session.SendWheel(rx, ry, dx, dy)
			}
			return true
		})

		overlay.OnKey(func(ev ui.KeyEvent) bool {
			return a.handleRemoteDesktopKey(asset.ID, ev, true)
		})
		overlay.OnKeyUp(func(ev ui.KeyEvent) bool {
			return a.handleRemoteDesktopKey(asset.ID, ev, false)
		})

		ui.OnCleanup(func() {
			a.setRemoteDesktopFocus(asset.ID, false)
		})
	})
}

func pointerButtonBit(button int) uint8 {
	switch button {
	case 0:
		return rd.ButtonLeft
	case 1:
		return rd.ButtonRight
	case 2:
		return rd.ButtonMiddle
	default:
		return 0
	}
}

func scrollSteps(delta float32, precise bool) int {
	if delta == 0 {
		return 0
	}
	if precise {
		// Trackpad pixels: scale gently so smooth scrolling feels controllable.
		v := int(math.Round(float64(delta) / 24.0))
		if v == 0 {
			if delta > 0 {
				return 1
			}
			return -1
		}
		return v
	}
	if delta > 0 {
		return 1
	}
	return -1
}

func isLocalAppReservedShortcut(ev ui.KeyEvent) bool {
	if ev.Mods != ui.Cmd {
		return false
	}
	switch ev.Key {
	case ui.KeyQ, ui.KeyW, ui.KeyH, ui.KeyM, ui.KeyBackslash, ui.KeyComma:
		return true
	}
	return false
}

func isCmdEditKey(k ui.Key) bool {
	switch k {
	case ui.KeyC, ui.KeyV, ui.KeyX, ui.KeyA, ui.KeyZ:
		return true
	}
	return false
}

func (a *App) handleRemoteDesktopKey(assetID string, ev ui.KeyEvent, down bool) bool {
	if isLocalAppReservedShortcut(ev) {
		return false
	}
	entry := a.remoteDesktopEntry(assetID)
	if entry == nil || entry.session == nil || entry.state != rd.StateConnected {
		return false
	}

	// Default macOS UX: map Cmd+C/V/X/A/Z -> remote Ctrl+C/V/X/A/Z unless rawModifiers is enabled.
	if !entry.rawModifiers && ev.Mods == ui.Cmd && isCmdEditKey(ev.Key) {
		if down {
			if ev.Key == ui.KeyV && a.uiCtx != nil {
				if clip := a.uiCtx.Clipboard().Text(); clip != "" {
					entry.session.SetClipboard(clip)
				}
			}
			km, ok := rd.MapKeyEvent(ev)
			if !ok {
				return true
			}
			// Release Cmd if pressed on remote, then send Ctrl + key + release.
			entry.session.SendKey(0x5B, true, 0xFFEB, false)
			entry.session.SendKey(0x1D, false, 0xFFE3, true)
			entry.session.SendKey(km.Scancode, km.Extended, km.Keysym, true)
			entry.session.SendKey(km.Scancode, km.Extended, km.Keysym, false)
			entry.session.SendKey(0x1D, false, 0xFFE3, false)
		}
		return true
	}

	km, ok := rd.MapKeyEvent(ev)
	if !ok {
		return false
	}
	entry.session.SendKey(km.Scancode, km.Extended, km.Keysym, down)
	return true
}

func (a *App) remoteDesktopConnectingView(asset core.Asset) {
	t := ui.Current().Theme()
	ui.Column().Label("remote desktop connecting").Style(
		s.Width(s.Fill), s.Grow(1), s.MinHeight(0),
		s.Align(s.Center), s.Justify(s.Center), s.Gap(jui.Space8), s.Padding(jui.Space24),
	).Children(func() {
		ui.Icon(jui.IconMonitor).Style(s.FontSize(22), s.TextColor(jui.InkTertiaryColor(t)))
		ui.Text(asset.DisplayTitle()).Style(s.FontSize(textSize(textInterface, 2)), s.FontWeight(600), s.TextColor(s.Palette.Text))
		ui.Text(fmt.Sprintf("%s:%d", asset.Host, asset.EffectivePort())).Style(
			s.FontSize(textSize(textInterface, -0.5)), s.Font("monospace"), s.TextColor(s.Palette.TextMuted),
		)
		ui.Text(i18n.T("Connecting…", "正在连接…")).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted))
		cancel := ui.ButtonBase().Label("remote desktop cancel connect").Style(
			s.Height(28), s.Padding(0, jui.Space12), s.Margin(jui.Space8, 0, 0, 0),
			s.Radius(jui.RadiusSM), s.Background(s.Palette.SurfaceHover),
		).Children(func() {
			ui.Text(i18n.T("Cancel", "取消")).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Text))
		})
		cancel.OnClick(func() { a.disconnectRemoteDesktopAsset(asset.ID) })
	})
}

func (a *App) remoteDesktopCertCard(asset core.Asset, prompt *remoteDesktopCertPrompt) {
	t := ui.Current().Theme()
	title := i18n.T("Trust this RDP server certificate?", "是否信任此 RDP 服务器证书？")
	if prompt.Mismatch {
		title = i18n.T("Warning: RDP server certificate changed", "警告：RDP 服务器证书已变更")
	}
	ui.Column().Label("remote desktop cert prompt").Style(
		s.Width(s.Fill), s.Grow(1), s.MinHeight(0),
		s.Align(s.Center), s.Justify(s.Center), s.Gap(jui.Space12), s.Padding(jui.Space24),
	).Children(func() {
		ui.Icon(jui.IconMonitor).Style(
			s.FontSize(22),
			s.TextColor(func() s.Color {
				if prompt.Mismatch {
					return t.Warning
				}
				return jui.InkTertiaryColor(t)
			}),
		)
		ui.Text(title).Style(s.FontSize(textSize(textInterface, 2)), s.FontWeight(600), s.TextColor(s.Palette.Text))
		ui.Text(fmt.Sprintf("%s:%d", asset.Host, asset.EffectivePort())).Style(
			s.FontSize(textSize(textInterface, -0.5)), s.Font("monospace"), s.TextColor(s.Palette.TextMuted),
		)
		ui.Box().Style(
			s.MaxWidth(460), s.Padding(jui.Space8, jui.Space12),
			s.Radius(jui.RadiusSM), s.Background(s.Palette.SurfaceHover),
			s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
		).Children(func() {
			ui.Column().Style(s.Gap(jui.Space4)).Children(func() {
				ui.Text("SHA-256").Style(s.FontSize(textSize(textInterface, -2)), s.TextColor(jui.InkTertiaryColor(t)))
				ui.Text(prompt.Fingerprint).Style(s.Font("monospace"), s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.Text))
				if prompt.Mismatch && prompt.PreviousFP != "" {
					ui.Text(i18n.T("Previously trusted:", "此前信任的指纹：")).Style(
						s.FontSize(textSize(textInterface, -2)), s.TextColor(s.Palette.Warning), s.Margin(jui.Space4, 0, 0, 0),
					)
					ui.Text(prompt.PreviousFP).Style(s.Font("monospace"), s.FontSize(textSize(textInterface, -1.5)), s.TextColor(s.Palette.TextMuted))
				}
			})
		})
		ui.Row().Style(s.Gap(jui.Space12), s.Margin(jui.Space4, 0, 0, 0)).Children(func() {
			reject := ui.ButtonBase().Label("rdp cert reject").Style(
				s.Height(28), s.Padding(0, jui.Space12), s.Radius(jui.RadiusSM), s.Background(s.Palette.SurfaceHover),
			).Children(func() {
				ui.Text(i18n.T("Cancel", "取消")).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Text))
			})
			reject.OnClick(func() { a.rejectRemoteDesktopCert(asset.ID) })

			trust := ui.ButtonBase().Label("rdp cert trust").Style(
				s.Height(28), s.Padding(0, jui.Space12), s.Radius(jui.RadiusSM), s.Background(s.Palette.Text),
			).Children(func() {
				ui.Text(i18n.T("Trust & Connect", "信任并连接")).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.AccentText))
			})
			trust.OnClick(func() { a.acceptRemoteDesktopCert(asset.ID) })
		})
	})
}

func (a *App) remoteDesktopFallbackCard(asset core.Asset, entry *remoteDesktopEntry) {
	t := ui.Current().Theme()
	userSig := a.bindString(&entry.userDraft)
	pwSig := a.bindString(&entry.passwordDraft)
	showPW := ui.NewSignal(entry.showPassword)
	ui.Column().Label("remote desktop fallback").Style(
		s.Width(s.Fill), s.Grow(1), s.MinHeight(0),
		s.Align(s.Center), s.Justify(s.Center), s.Gap(jui.Space8), s.Padding(jui.Space24),
	).Children(func() {
		ui.Icon(jui.IconMonitor).Style(s.FontSize(22), s.TextColor(jui.InkTertiaryColor(t)))
		ui.Text(asset.DisplayTitle()).Style(s.FontSize(textSize(textInterface, 2)), s.FontWeight(600), s.TextColor(s.Palette.Text))
		ui.Text(fmt.Sprintf("%s · %s:%d", asset.RemoteHint(), asset.Host, asset.EffectivePort())).Style(
			s.FontSize(textSize(textInterface, -0.5)), s.Font("monospace"), s.TextColor(s.Palette.TextMuted),
		)
		if entry.err != "" {
			ui.Text(entry.err).Style(
				s.MaxWidth(480), s.FontSize(textSize(textInterface, -0.5)), s.TextColor(s.Palette.Danger),
			)
		} else {
			ui.Text(i18n.T("Disconnected", "未连接")).Style(s.FontSize(textSize(textInterface, -0.5)), s.TextColor(s.Palette.TextMuted))
		}

		if asset.EffectiveKind() == core.AssetKindRDP {
			ui.Row().Style(
				s.Width(260), s.Height(28), s.Padding(0, jui.Space8), s.Margin(jui.Space4, 0, 0, 0),
				s.Align(s.Center), s.Radius(jui.RadiusSM),
				s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
			).Children(func() {
				userInput := ui.TextInputBase(userSig)
				userInput.Placeholder(i18n.T("Username (e.g. Administrator)", "用户名（如 Administrator）"))
				userInput.Label("remote desktop retry username")
				userInput.Style(s.Grow(1), s.MinWidth(0), s.FontSize(textSize(textInterface, -0.5)), s.TextColor(s.Palette.Text))
				userInput.OnChange(func() {
					entry.userDraft = userSig.Peek()
				})
				userInput.OnTextKey(func(k ui.TextKey) bool {
					if k.Key == ui.KeyEnter {
						a.retryRemoteDesktopWithPassword(asset.ID)
						return true
					}
					return false
				})
			})
		}

		// Inline password retry field (updates Keychain if non-empty) with show/hide toggle.
		ui.Row().Style(
			s.Width(260), s.Height(28), s.Padding(0, jui.Space4, 0, jui.Space8), s.Gap(jui.Space4),
			s.Align(s.Center), s.Radius(jui.RadiusSM),
			s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
		).Children(func() {
			pwInput := ui.TextInputBase(pwSig)
			pwInput.Password(func() bool { return !showPW.Get() })
			pwInput.Placeholder(i18n.T("Password (leave empty to reuse)", "输入密码（留空沿用已保存密码）"))
			pwInput.Label("remote desktop retry password")
			pwInput.Style(s.Grow(1), s.MinWidth(0), s.FontSize(textSize(textInterface, -0.5)), s.TextColor(s.Palette.Text))
			pwInput.OnChange(func() {
				entry.passwordDraft = pwSig.Peek()
			})
			pwInput.OnTextKey(func(k ui.TextKey) bool {
				if k.Key == ui.KeyEnter {
					a.retryRemoteDesktopWithPassword(asset.ID)
					return true
				}
				return false
			})
			eye := ui.ButtonBase().Label("toggle retry password visibility").
				Tooltip(func() string {
					if showPW.Get() {
						return i18n.T("Hide password", "隐藏密码")
					}
					return i18n.T("Show password", "显示密码")
				}).
				Style(s.Width(22), s.Height(22), s.Radius(jui.RadiusXS), s.Align(s.Center), s.Justify(s.Center), s.Hover(s.Background(s.Palette.SurfaceHover)))
			eye.Children(func() {
				ui.Icon(jui.IconEye).Style(
					s.FontSize(12),
					s.When(showPW, s.TextColor(s.Palette.Text)),
					s.When(func() bool { return !showPW.Get() }, s.TextColor(jui.InkTertiaryColor(t))),
				)
			})
			eye.OnClick(func() {
				next := !showPW.Peek()
				showPW.Set(next)
				entry.showPassword = next
			})
		})

		ui.Row().Style(s.Gap(jui.Space12), s.Margin(jui.Space8, 0, 0, 0)).Children(func() {
			connect := ui.ButtonBase().Label("remote desktop connect").Style(
				s.Height(28), s.Padding(0, jui.Space12), s.Radius(jui.RadiusSM), s.Background(s.Palette.Text),
			).Children(func() {
				ui.Text(i18n.T("Connect", "连接")).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.AccentText))
			})
			connect.OnClick(func() { a.retryRemoteDesktopWithPassword(asset.ID) })

			edit := ui.ButtonBase().Label("remote desktop edit").Style(
				s.Height(28), s.Padding(0, jui.Space12), s.Radius(jui.RadiusSM), s.Background(s.Palette.SurfaceHover),
			).Children(func() {
				ui.Text(i18n.T("Edit…", "编辑…")).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Text))
			})
			edit.OnClick(func() { a.openWebAssetInlineEdit(asset.ID) })

			ext := ui.ButtonBase().Label("remote desktop external").Style(
				s.Height(28), s.Padding(0, jui.Space12), s.Radius(jui.RadiusSM), s.Background(s.Palette.SurfaceHover),
			).Children(func() {
				ui.Text(i18n.T("Open externally", "外部打开")).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Text))
			})
			ext.OnClick(func() { a.openRemoteDesktopExternal(asset.ID) })
		})
	})
}
