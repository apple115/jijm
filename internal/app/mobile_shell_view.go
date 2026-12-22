package app

import (
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/i18n"
	jui "jijm/internal/ui"
)

const mobileWideBreakpoint float32 = 720

// MobileView is the unified adaptive entry view shared by iPhone and iPad.
// Wide viewports (>= 720 DIP) render the iPad sidebar + stage workspace;
// compact viewports render the iPhone navigation stack + bottom dock.
func (a *App) MobileView() {
	c := ui.Current()
	a.uiCtx = c
	a.applyTheme()
	c.SetMenuPresentation(ui.PopoverMenus)
	a.installMotionToasts(c)

	isWide := sel(a, func() bool {
		return c.Size().Get().Width >= mobileWideBreakpoint
	})
	ui.Column().Label("mobile root").Style(
		s.Width(s.Fill), s.Height(s.Fill),
		s.Background(s.Palette.Background),
		s.Overflow(s.Clip),
	).Children(func() {
		ui.DynamicOn(isWide.Get, func(wide bool) {
			if wide {
				a.mobileIPadView()
			} else {
				a.mobilePhoneView()
			}
		})

		a.mobileNoticeBanner()
		a.mobileQRScannerView()
		a.mobileScreenCastView()
		a.mobileSketchView()

		a.diagramView()
		a.imagePreviewView()
		a.renameView()
		a.confirmDeleteView()
		a.botGoalsView()
		a.newBotDialogView()
		a.botProjectsDialogView()
	})
}

func (a *App) mobileNoticeBanner() {
	top := sel(a, func() string {
		if len(a.notices) > 0 {
			return a.notices[len(a.notices)-1].text
		}
		return ""
	})
	isErr := sel(a, func() bool {
		if len(a.notices) > 0 {
			return a.notices[len(a.notices)-1].isErr
		}
		return false
	})
	ui.Show(sel(a, func() bool { return top.Get() != "" }), func() {
		ui.Row().Label("mobile notice banner").Style(
			s.Position(s.Absolute), s.Top(8), s.Left(12), s.Right(12),
			s.Padding(10, 14), s.Radius(10), s.Gap(8), s.Align(s.Center),
			s.Background(func() s.Color {
				if isErr.Get() {
					return s.Palette.Danger
				}
				return s.Palette.Surface
			}),
			s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
		).Children(func() {
			ui.Text(top).Style(
				s.Grow(1), s.MinWidth(0), s.FontSize(13),
				s.TextColor(func() s.Color {
					if isErr.Get() {
						return s.Palette.Background
					}
					return s.Palette.Text
				}),
			)
		})
	})
}

func (a *App) mobileOfflineBanner() {
	offline := sel(a, func() bool {
		return a.mobileHasPairedHosts() && a.mobileConnectedHostCount() == 0
	})
	ui.Show(offline, func() {
		ui.Row().Label("mobile offline banner").Style(
			s.Width(s.Fill), s.Padding(8, 12), s.Gap(8), s.Align(s.Center),
			s.Background(s.Palette.SurfaceHover),
			s.BorderWidth(0, 0, 0.5, 0), s.BorderColor(s.Palette.Border),
		).Children(func() {
			ui.Icon(jui.IconPlugOff).Style(s.FontSize(13), s.TextColor(s.Palette.Danger), s.NoShrink(true))
			ui.Text(i18n.T("No paired Mac is currently connected", "当前未连接到已配对的 Mac")).Style(
				s.Grow(1), s.MinWidth(0), s.FontSize(12.5), s.TextColor(s.Palette.Text), s.SingleLine(true),
			)
			b := ui.ButtonBase().Label("mobile reconnect").Style(
				s.Height(26), s.Padding(0, 10), s.Radius(6),
				s.Background(s.Palette.Surface), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
				s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
			)
			b.Children(func() {
				ui.Text(i18n.T("Retry", "重连")).Style(s.FontSize(12), s.FontWeight(500), s.TextColor(s.Palette.Text))
			})
			b.OnClick(a.mobileReconnectAll)
		})
	})
}

func (a *App) mobileTerminalAccessoryBar() {
	keys := []struct {
		label string
		key   string
	}{
		{"Esc", "esc"},
		{"Tab", "tab"},
		{"Ctrl+C", "ctrl+c"},
		{"Ctrl+D", "ctrl+d"},
		{"Ctrl+Z", "ctrl+z"},
		{"Ctrl+L", "ctrl+l"},
		{"←", "left"},
		{"↓", "down"},
		{"↑", "up"},
		{"→", "right"},
		{"Enter", "enter"},
	}
	ui.ScrollView().Label("terminal accessory bar").Style(
		s.Width(s.Fill), s.Height(40), s.NoShrink(true),
		s.Direction(s.Horizontal), s.Overflow(s.ScrollX),
		s.Padding(4, 8), s.Gap(6), s.Align(s.Center),
		s.Background(s.Palette.Surface),
		s.BorderWidth(0.5, 0, 0, 0), s.BorderColor(s.Palette.Border),
	).Children(func() {
		kbd := ui.ButtonBase().Label("term key focus").Style(
			s.Height(30), s.Padding(0, 10), s.Radius(6),
			s.Background(s.Palette.Background), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
			s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
		)
		kbd.Children(func() {
			ui.Text(i18n.T("Keyboard", "键盘")).Style(s.FontSize(12), s.TextColor(s.Palette.Text))
		})
		kbd.OnClick(a.focusActiveTerminal)

		for _, item := range keys {
			entry := item
			b := ui.ButtonBase().Label("term key "+entry.key).Style(
				s.Height(30), s.Padding(0, 10), s.Radius(6),
				s.Background(s.Palette.Background), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
				s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
			)
			b.Children(func() {
				ui.Text(entry.label).Style(s.Font("monospace"), s.FontSize(12), s.TextColor(s.Palette.Text))
			})
			b.OnClick(func() { a.sendActiveTerminalActionKey(entry.key) })
		}
	})
}

func (a *App) mobileIconButton(icon *ui.SVG, label, tip string, active func() bool, fn func()) ui.Element {
	b := ui.ButtonBase().Label(label).Tooltip(tip).Style(
		s.Width(34), s.Height(34), s.Radius(8),
		s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
		s.Background(func() s.Color {
			if active != nil && active() {
				return s.Palette.SurfaceHover
			}
			return s.Transparent
		}),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
	)
	b.Children(func() {
		ui.Icon(icon).Style(s.FontSize(16), s.TextColor(s.Palette.Text))
	})
	b.OnClick(fn)
	return b
}

func (a *App) mobilePillButton(text, label string, primary bool, fn func()) ui.Element {
	return a.mobilePillButtonDyn(func() string { return text }, label, primary, fn)
}

func (a *App) mobilePillButtonDyn(text func() string, label string, primary bool, fn func()) ui.Element {
	bg := s.Palette.Surface
	fg := s.Palette.Text
	if primary {
		bg = s.Palette.Text
		fg = s.Palette.Background
	}
	b := ui.ButtonBase().Label(label).Style(
		s.Height(36), s.Padding(0, 14), s.Radius(9),
		s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
		s.Background(bg),
		s.When(!primary, s.Of(s.BorderWidth(0.5), s.BorderColor(s.Palette.Border))),
	)
	b.Children(func() {
		ui.Text(text).Style(s.FontSize(13.5), s.FontWeight(500), s.TextColor(fg), s.SingleLine(true))
	})
	b.OnClick(fn)
	return b
}

func mobileArchivedChats(chats []*chatState) []*chatState {
	out := make([]*chatState, 0)
	for _, ch := range chats {
		if ch != nil && chatArchived(ch) {
			out = append(out, ch)
		}
	}
	sortChatsByRecency(out)
	return out
}

func mobileChatTitle(c *chatState) string {
	if c == nil {
		return ""
	}
	if c.meta.Title != "" {
		return c.meta.Title
	}
	return i18n.T("New chat", "新对话")
}

func mobileSameStrings(x, y []string) bool {
	return slices.Equal(x, y)
}

func (a *App) mobileUIRev() *ui.Memo[uint64] {
	a.initUIRev()
	return a.uiRev.Select(func(v *uint64) uint64 { return *v })
}
