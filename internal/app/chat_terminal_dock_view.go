package app

import (
	"slices"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/i18n"
	jui "jijm/internal/ui"
)

type chatTerminalToggleSummary struct {
	open  bool
	count int
}

func (a *App) chatTerminalToggleSummary() chatTerminalToggleSummary {
	_, b := a.activeChatTerminalBucket()
	if b == nil {
		return chatTerminalToggleSummary{}
	}
	return chatTerminalToggleSummary{open: b.open, count: len(b.items)}
}

func (a *App) chatTerminalToggle() {
	c := ui.Current()
	open := sel(a, func() bool { return a.chatTerminalToggleSummary().open })
	a.chatStatusToggle("chat terminal toggle", i18n.T("Terminal (⌘J)", "终端 (⌘J)"), open, iconTerminal, func() {
		if a.mobileMode && c.Size().Peek().Width >= mobileWideBreakpoint {
			a.mobileOpenModule(mobileModTerminal)
			return
		}
		a.toggleChatTerminalDock()
	})
}

type chatTerminalDockKey struct {
	chatID    string
	active    string
	attaching bool
	attachErr string
	exited    bool
	exitText  string
	hasScreen bool
	loading   bool
	creating  bool
	bucketErr string
}

func (a *App) chatTerminalDockView() {
	open := sel(a, a.chatTerminalDockVisible)
	ui.Show(open, func() {
		dock := a.chatTerminalDock()
		heightSig := ui.NewSignal(dock.height)
		ui.Column().Label("chat terminal dock").Style(
			s.Width(s.Fill),
			s.Height(heightSig.Get),
			s.NoShrink(true),
			s.Background(s.Palette.Background),
			s.Radius(jui.RadiusXL, jui.RadiusXL, 0, 0),
			s.BorderColor(s.Palette.Border),
			s.BorderWidth(0.5, 0.5, 0, 0.5),
			s.Overflow(s.Clip),
			jui.DrawerMotion(),
		).Children(func() {
			a.chatTerminalDockGrip(heightSig)
			a.chatTerminalDockHeader()
			a.chatTerminalDockBody()
		})
	})
}

func (a *App) chatTerminalDockGrip(heightSig *ui.Signal[float32]) {
	hover, dragging := ui.NewSignal(false), ui.NewSignal(false)
	grip := ui.Box().Label("chat terminal resize").KeepFocus().Style(
		s.Width(s.Fill), s.Height(7), s.NoShrink(true),
		s.Padding(jui.SpaceTight, 0, 0, 0),
		s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorResizeNS),
	).Tooltip(i18n.T("Drag resize · 2× reset", "拖动调整 · 双击重置"))
	grip.Children(func() {
		ui.Box().Style(
			s.Width(28), s.Height(3), s.Radius(jui.RadiusXS),
			s.Background(func() s.Color {
				t := ui.Current().Theme()
				if hover.Get() || dragging.Get() {
					return t.Text.Alpha(.5)
				}
				return t.Text.Alpha(.18)
			}),
		)
	})
	grip.OnHover(func(in bool) { hover.Set(in) })
	var startY, startH float32
	grip.OnPointer(func(ev ui.PointerEvent) {
		switch ev.Kind {
		case ui.PointerPress:
			if ev.Button != 0 {
				return
			}
			if ev.Clicks == 2 {
				a.chatTerminalDock().height = chatTerminalDefaultHeight
				heightSig.Set(chatTerminalDefaultHeight)
				return
			}
			startY, startH = ev.Window.Y, heightSig.Peek()
			dragging.Set(true)
		case ui.PointerMove:
			if dragging.Peek() {
				next := max(chatTerminalMinHeight, min(chatTerminalMaxHeight, startH+(startY-ev.Window.Y)))
				a.chatTerminalDock().height = next
				heightSig.Set(next)
			}
		case ui.PointerRelease, ui.PointerCancel:
			dragging.Set(false)
		}
	})
}

type chatTerminalTabList struct {
	items    []chatTerminalInfo
	active   string
	creating bool
}

func sameChatTerminalTabList(x, y chatTerminalTabList) bool {
	return x.active == y.active && x.creating == y.creating && slices.Equal(x.items, y.items)
}

// chatTerminalHostLabel names the host the active chat's terminals run
// on, so a terminal dock is never mistaken for a terminal on the
// device the window happens to be opened on.
type chatTerminalHostLabel struct {
	label string
	tip   string
}

func terminalHeaderIconButton(ic *ui.SVG, label, tip string, disabled bool, fn func()) ui.Element {
	b := ui.ButtonBase().KeepFocus().Style(
		s.Width(24), s.Height(24), s.NoShrink(true), s.Padding(0), s.Radius(jui.RadiusMD),
		s.Align(s.Center), s.Justify(s.Center),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
		s.Pressed(s.Scale(0.94)),
		s.Disabled(s.Opacity(0.35)),
		ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 110 * time.Millisecond, Ease: ui.EaseOut}, Colors: true, Pose: true}),
	).Label(label).Tooltip(tip).Disabled(disabled).Children(func() {
		ui.Icon(ic).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
	})
	b.OnClick(func() {
		if !disabled {
			fn()
		}
	})
	return b
}

func (a *App) chatTerminalDockHeader() {
	t := ui.Current().Theme()
	tabs := selFunc(a, func() chatTerminalTabList {
		_, b := a.activeChatTerminalBucket()
		if b == nil {
			return chatTerminalTabList{}
		}
		return chatTerminalTabList{
			items:    append([]chatTerminalInfo(nil), b.items...),
			active:   b.active,
			creating: b.creating,
		}
	}, sameChatTerminalTabList)
	hostLabel := sel(a, func() chatTerminalHostLabel {
		chat, b := a.activeChatTerminalBucket()
		if chat == nil || b == nil {
			return chatTerminalHostLabel{}
		}
		label, tip := a.headerHostLabel(chat)
		for _, item := range b.items {
			if item.Address == b.active && item.Cwd != "" {
				if tip != "" {
					tip += "\n"
				}
				tip += item.Cwd
				break
			}
		}
		return chatTerminalHostLabel{label: label, tip: tip}
	})

	ui.Row().Label("chat terminal header").Style(
		s.Width(s.Fill), s.Height(29), s.NoShrink(true),
		s.Padding(0, jui.Space12), s.Gap(jui.Space4), s.Align(s.Center),
	).Children(func() {
		ui.Dynamic(func() {
			state := tabs.Get()
			for _, item := range state.items {
				item := item
				selected := item.Address == state.active
				tab := ui.Row().Label("terminal tab "+item.Name).Style(
					s.Height(26), s.Padding(0, jui.Space8, 0, jui.Space8), s.Gap(jui.Space4), s.Radius(jui.RadiusMD),
					s.Align(s.Center), s.NoShrink(true),
				)
				tab.Children(func() {
					dotColor := s.Palette.Success
					if item.Status == "exited" {
						dotColor = s.Palette.TextMuted
					}
					weight := 500
					if selected {
						weight = 600
					}
					selectBtn := ui.ButtonBase().KeepFocus().Label("select terminal "+item.Address).
						Tooltip(item.Cwd).
						Style(s.Position(s.Relative), s.Height(26), s.Gap(jui.Space4), s.Align(s.Center)).
						Children(func() {
							ui.Box().Style(s.Width(6), s.Height(6), s.Radius(jui.RadiusXS), s.Background(dotColor), s.NoShrink(true))
							textColor := s.Palette.TextMuted
							if selected {
								textColor = s.Palette.Text
							}
							ui.Row().Style(s.Position(s.Relative), s.Align(s.Center)).Children(func() {
								ui.Text(item.Name).Style(s.FontSize(11), s.FontWeight(weight), s.TextColor(textColor), s.SingleLine(true))
								if selected {
									ui.Box().Style(
										s.Position(s.Absolute), s.Left(0), s.Right(0), s.Bottom(-7), s.Height(5),
										s.Align(s.Center), s.Justify(s.Center),
									).Children(func() {
										ui.Box().Style(s.Width(16), s.Height(4)).Draw(func(p *ui.Painter, r ui.Rect) {
											var path ui.Path
											path.MoveTo(r.X+1, r.Y+0.8)
											path.QuadTo(r.X+r.W/2, r.Y+r.H+1.4, r.X+r.W-1, r.Y+0.8)
											p.StrokePath(&path, 1.8, t.Text)
										})
									})
								}
							})
						})
					selectBtn.OnClick(func() { a.selectChatTerminal(item.Address) })

					closeBtn := ui.ButtonBase().KeepFocus().Label("close terminal "+item.Address).
						Tooltip(i18n.T("End terminal", "结束终端")).
						Style(
							s.Width(16), s.Height(16), s.Radius(jui.RadiusSM),
							s.Align(s.Center), s.Justify(s.Center),
							s.Hover(s.Background(s.Palette.SurfaceHover)),
							s.Pressed(s.Scale(0.9)),
						).
						Children(func() {
							ui.Icon(iconClose).Style(s.FontSize(9), s.TextColor(s.Palette.TextMuted))
						})
					closeBtn.OnClick(func() { a.closeChatTerminal(item.Address) })
				})
			}

			if len(state.items) < maxChatTerminals {
				terminalHeaderIconButton(iconPlus, "new chat terminal", i18n.T("New terminal", "新建终端"), state.creating, a.newChatTerminal)
			}
			if hl := hostLabel.Get(); hl.label != "" {
				ui.Text(hl.label).Label("chat terminal host "+hl.label).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.NoShrink(true)).Tooltip(hl.tip)
			}
		})
		ui.Spacer()
		terminalHeaderIconButton(jui.IconChevronDown, "hide chat terminal", i18n.T("Collapse (⌘J)", "收起 (⌘J)"), false, a.toggleChatTerminalDock)
	})
}

func (a *App) chatTerminalDockBody() {
	key := sel(a, func() chatTerminalDockKey {
		chat, b := a.activeChatTerminalBucket()
		dock := a.chatTerminalDock()
		if chat == nil || b == nil {
			return chatTerminalDockKey{}
		}
		return chatTerminalDockKey{
			chatID:    chat.meta.ID,
			active:    b.active,
			attaching: dock.attaching,
			attachErr: dock.attachErr,
			exited:    dock.exited,
			exitText:  dock.exitText,
			hasScreen: dock.screen != nil && dock.attachedChatID == chat.meta.ID && dock.attachedAddress == b.active,
			loading:   b.loading,
			creating:  b.creating,
			bucketErr: b.err,
		}
	})

	ui.Column().Label("chat terminal body").Style(
		s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Padding(0, jui.Space12, jui.Space8, jui.Space12),
	).Children(func() {
		ui.DynamicOn(key.Get, func(k chatTerminalDockKey) {
			if k.bucketErr != "" {
				a.chatTerminalMessageRow(k.bucketErr, true, i18n.T("Retry", "重试"), func() {
					if chat := a.active(); chat != nil {
						a.refreshChatTerminals(chat, true)
					}
				})
				return
			}
			if k.loading || k.creating || k.attaching {
				ui.Row().Style(s.Gap(jui.Space8), s.Padding(jui.Space8, jui.Space8), s.Align(s.Center)).Children(func() {
					a.spinner("chat-terminal", s.Palette.TextMuted)
					ui.Text(i18n.T("Starting…", "启动中…")).Style(s.FontSize(11.5), s.TextColor(s.Palette.TextMuted))
				})
				return
			}
			if k.attachErr != "" {
				a.chatTerminalMessageRow(k.attachErr, true, i18n.T("Reconnect", "重连"), func() {
					if chat, b := a.activeChatTerminalBucket(); chat != nil && b != nil && b.active != "" {
						a.attachChatTerminal(chat, b.active)
					}
				})
				return
			}
			dock := a.chatTerminalDock()
			if k.hasScreen && dock.screen != nil {
				a.applyTerminalFont(dock.screen, &dock.font)
				view := dock.screen.View().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0))
				if dock.wantFocus && !k.exited {
					view.AutoFocus()
					dock.wantFocus = false
				}
				if k.exited {
					a.chatTerminalMessageRow(k.exitText, false, i18n.T("Close", "关闭"), func() {
						a.closeChatTerminal(k.active)
					})
				}
				return
			}
			if k.active == "" {
				a.chatTerminalMessageRow(
					i18n.T("No terminals", "暂无终端"),
					false,
					i18n.T("New terminal", "新建终端"),
					a.newChatTerminal,
				)
			}
		})
	})
}

func (a *App) chatTerminalMessageRow(text string, danger bool, actionLabel string, onAction func()) {
	color := s.Palette.TextMuted
	if danger {
		color = s.Palette.Danger
	}
	ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space8), s.Padding(jui.Space8, jui.Space4), s.Align(s.Center), s.NoShrink(true)).Children(func() {
		ui.Text(text).Style(s.FontSize(11.5), s.TextColor(color), s.Grow(1), s.MinWidth(0), s.SingleLine(true)).Tooltip(text)
		btn := ui.ButtonBase().KeepFocus().Label("terminal action "+actionLabel).
			Style(s.Height(22), s.Padding(0, jui.Space8), s.Radius(jui.RadiusSM), s.Align(s.Center), s.Background(s.Palette.SurfaceHover), s.Hover(s.Background(s.Palette.SurfacePressed))).
			Children(func() {
				ui.Text(actionLabel).Style(s.FontSize(11), s.TextColor(s.Palette.Text), s.SingleLine(true))
			})
		btn.OnClick(onAction)
	})
}
