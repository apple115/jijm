package app

import (
	"math"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/i18n"
	jui "jijm/internal/ui"
)

type mobileCastGesture struct {
	dragging bool
	moved    bool
	downX    float64
	downY    float64
	lastTap  time.Time
	lastX    float64
	lastY    float64
}

func (a *App) mobileScreenCastView() {
	open := sel(a, func() bool { return a.mobileUI.castOpen })
	ui.Show(open, func() {
		ui.Box().Label("mobile.screencast.cover").Style(
			s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0), s.Bottom(0),
			s.Background(s.Palette.Background),
		).Children(a.mobileScreenCastBody)
	})
}

func (a *App) mobileScreenCastBody() {
	st := &a.castClient
	phase := sel(a, func() castPhase { return st.phase })
	errMsg := sel(a, func() string { return st.errMsg })
	appsOpen := sel(a, func() bool { return st.appsOpen })
	pipActive := sel(a, func() bool { return st.pipActive })
	keySig := a.bindString(&st.keyInput)
	gesture := &mobileCastGesture{}

	ui.Column().Label("mobile.screencast").Style(s.Width(s.Fill), s.Height(s.Fill), s.Overflow(s.Clip)).Children(func() {
		// Top bar.
		ui.Row().Style(
			s.Width(s.Fill), s.Height(46), s.NoShrink(true),
			s.Padding(0, 10), s.Gap(8), s.Align(s.Center),
			s.Background(s.Palette.Surface),
			s.BorderWidth(0, 0, 0.5, 0), s.BorderColor(s.Palette.Border),
		).Children(func() {
			a.mobileIconButton(jui.IconClose, "cast.close", i18n.T("Close", "关闭"), nil, a.closeScreenCast)
			ui.Box().Style(s.Width(8), s.Height(8), s.Radius(4), s.NoShrink(true), s.Background(func() s.Color {
				switch phase.Get() {
				case castPlaying:
					return s.Hex("#16a34a")
				case castConnecting:
					return s.Hex("#d97706")
				default:
					return s.Palette.Danger
				}
			}))
			ui.Text(func() string {
				switch phase.Get() {
				case castPlaying:
					return i18n.T("Live Screen Cast", "正在投屏")
				case castConnecting:
					return i18n.T("Connecting…", "正在连接投屏…")
				case castUnavailable:
					return i18n.T("Screen Cast unavailable", "投屏不可用")
				case castError:
					return i18n.T("Disconnected", "已断开")
				default:
					return i18n.T("Screen Cast", "投屏")
				}
			}).Style(s.Grow(1), s.MinWidth(0), s.FontSize(14), s.FontWeight(600), s.TextColor(s.Palette.Text), s.SingleLine(true))
			a.mobilePillButton(i18n.T("Apps", "窗口"), "cast.apps", false, a.loadScreenCastApps).Style(s.Height(30), s.Padding(0, 10))
			if st.pipSupported {
				a.mobilePillButtonDyn(func() string {
					if pipActive.Get() {
						return i18n.T("Exit PiP", "退出画中画")
					}
					return "PiP"
				}, "cast.pip", false, func() {
					if st.view != nil {
						st.view.TogglePiP()
					}
				}).Style(s.Height(30), s.Padding(0, 10))
			}
			a.mobileIconButton(jui.IconRefresh, "cast.reconnect", i18n.T("Reconnect", "重连"), nil, func() {
				a.startScreenCastSession(st.hostID)
				a.publishUI()
			})
		})

		// Video stage + pointer overlay.
		ui.Box().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Background(s.Hex("#09090b")), s.Overflow(s.Clip)).Children(func() {
			ui.DynamicOn(sel(a, func() int { return st.gen }).Get, func(int) {
				if st.view != nil {
					ui.NativeView(st.view).Style(s.Width(s.Fill), s.Height(s.Fill))
				}
			})
			var overlay ui.Element
			overlay = ui.Box().Label("cast.touchOverlay").Style(
				s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0), s.Bottom(0),
			)
			overlay.OnPointer(func(ev ui.PointerEvent) {
				b := overlay.Bounds()
				if b.W <= 0 || b.H <= 0 {
					return
				}
				nx := clamp01(float64(ev.X / b.W))
				ny := clamp01(float64(ev.Y / b.H))
				switch ev.Kind {
				case ui.PointerPress:
					if ev.Button == 1 {
						a.castRightClick(nx, ny)
						return
					}
					gesture.dragging = true
					gesture.moved = false
					gesture.downX = nx
					gesture.downY = ny
					a.castPointer("down", nx, ny)
				case ui.PointerMove:
					if !gesture.dragging {
						return
					}
					if math.Abs(nx-gesture.downX) > 0.015 || math.Abs(ny-gesture.downY) > 0.015 {
						gesture.moved = true
					}
					a.castPointer("drag", nx, ny)
				case ui.PointerRelease:
					if !gesture.dragging {
						return
					}
					gesture.dragging = false
					a.castPointer("up", nx, ny)
					if !gesture.moved {
						now := time.Now()
						isDouble := now.Sub(gesture.lastTap) < 320*time.Millisecond &&
							math.Abs(nx-gesture.lastX) < 0.04 && math.Abs(ny-gesture.lastY) < 0.04
						gesture.lastTap = now
						gesture.lastX = nx
						gesture.lastY = ny
						a.castTap(nx, ny, isDouble)
					}
				case ui.PointerCancel:
					if gesture.dragging {
						gesture.dragging = false
						a.castPointer("up", nx, ny)
					}
				}
			})
			overlay.OnScroll(func(ev ui.ScrollEvent) bool {
				b := overlay.Bounds()
				if b.W <= 0 || b.H <= 0 {
					return false
				}
				dx, dy := ev.Distance()
				a.castScroll(float64(ev.X/b.W), float64(ev.Y/b.H), float64(dx), float64(dy))
				return true
			})

			ui.Show(sel(a, func() bool { return phase.Get() != castPlaying }), func() {
				ui.Column().Style(
					s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0), s.Bottom(0),
					s.Align(s.Center), s.Justify(s.Center), s.Gap(10), s.Padding(24),
				).Children(func() {
					ui.Text(func() string {
						if errMsg.Get() != "" {
							return errMsg.Get()
						}
						return i18n.T("Waiting for video stream…", "正在等待投屏画面…")
					}).Style(s.FontSize(14), s.TextColor(s.Hex("#e4e4e7")))
					ui.Show(sel(a, func() bool { return phase.Get() == castError || phase.Get() == castUnavailable }), func() {
						a.mobilePillButton(i18n.T("Reconnect", "重新连接"), "cast.retry", true, func() {
							a.startScreenCastSession(st.hostID)
							a.publishUI()
						})
					})
				})
			})

			// App / window picker overlay.
			ui.Show(appsOpen, func() {
				ui.Column().Label("cast.appPicker").Style(
					s.Position(s.Absolute), s.Top(12), s.Left(12), s.Right(12), s.MaxHeight(360),
					s.Radius(12), s.Padding(12), s.Gap(8),
					s.Background(s.Palette.Surface), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
				).Children(func() {
					ui.Row().Style(s.Align(s.Center)).Children(func() {
						ui.Text(i18n.T("Choose window", "选择窗口")).Style(s.Grow(1), s.FontSize(14), s.FontWeight(600), s.TextColor(s.Palette.Text))
						a.mobileIconButton(jui.IconClose, "cast.apps.close", i18n.T("Close", "关闭"), nil, func() {
							st.appsOpen = false
							a.publishUI()
						})
					})
					rev := a.mobileUIRev()
					ui.Dynamic(func() {
						rev.Get()
						if st.appsLoading {
							ui.Text(i18n.T("Loading…", "加载中…")).Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted))
							return
						}
						if st.appsErr != "" {
							ui.Text(st.appsErr).Style(s.FontSize(13), s.TextColor(s.Palette.Danger))
							return
						}
						if len(st.apps) == 0 {
							ui.Text(i18n.T("No shareable windows", "暂无可切换窗口")).Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted))
							return
						}
						ui.ScrollView().Style(s.Grow(1), s.MaxHeight(260)).Children(func() {
							for _, appItem := range st.apps {
								item := appItem
								b := ui.ButtonBase().Label("cast.app."+item.AppName).Style(
									s.Width(s.Fill), s.Padding(10, 12), s.Radius(8), s.Margin(0, 0, 4, 0),
									s.Background(s.Palette.Background), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
								)
								b.Children(func() {
									ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
										ui.Text(item.AppName).Style(s.FontSize(13.5), s.FontWeight(600), s.TextColor(s.Palette.Text), s.SingleLine(true))
										if item.Title != "" {
											ui.Text(item.Title).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
										}
									})
								})
								b.OnClick(func() { a.showWindowOnCast(item.WindowID) })
							}
						})
					})
				})
			})
		})

		// Quick keys + text bar.
		ui.Column().Style(
			s.Width(s.Fill), s.NoShrink(true),
			s.Background(s.Palette.Surface),
			s.BorderWidth(0.5, 0, 0, 0), s.BorderColor(s.Palette.Border),
		).Children(func() {
			quickKeys := []struct{ label, key string }{
				{"Esc", "esc"}, {"Tab", "tab"}, {"Enter", "enter"}, {"⌫", "backspace"},
				{"←", "left"}, {"→", "right"}, {"↑", "up"}, {"↓", "down"},
				{"⌘C", "cmd+c"}, {"⌘V", "cmd+v"}, {"⌘A", "cmd+a"}, {"⌘Z", "cmd+z"},
			}
			ui.ScrollView().Style(
				s.Width(s.Fill), s.Height(38), s.Direction(s.Horizontal), s.Overflow(s.ScrollX),
				s.Padding(4, 8), s.Gap(6), s.Align(s.Center),
			).Children(func() {
				for _, qk := range quickKeys {
					entry := qk
					b := ui.ButtonBase().Label("cast.key."+entry.key).Style(
						s.Height(28), s.Padding(0, 10), s.Radius(6),
						s.Background(s.Palette.Background), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
						s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
					)
					b.Children(func() {
						ui.Text(entry.label).Style(s.Font("monospace"), s.FontSize(12), s.TextColor(s.Palette.Text))
					})
					b.OnClick(func() { a.castSendKey(entry.key) })
				}
			})
			ui.Row().Style(s.Width(s.Fill), s.Padding(4, 10, 8, 10), s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.TextInput(keySig).Label("cast.textInput").Placeholder(i18n.T("Type text to send…", "输入要发送到 Mac 的文字…")).
					Style(s.Grow(1), s.MinWidth(0), s.Height(34), s.Padding(0, 10), s.Radius(8),
						s.Background(s.Palette.Background), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
						s.FontSize(13))
				a.mobilePillButton(i18n.T("Send", "发送"), "cast.sendText", true, func() {
					text := st.keyInput
					st.keyInput = ""
					a.castSendText(text)
					a.publishUI()
				}).Style(s.Height(34), s.Padding(0, 12))
			})
		})
	})
}
