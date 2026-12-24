package app

import (
	"net/url"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/i18n"
	jui "jijm/internal/ui"
)

func (a *App) attachLinkWeb(w *mygo.Window) {
	a.linkWebFactory = func() (*mygo.WebView, error) {
		return w.NewWebView(mygo.WebViewOptions{
			Page: mygo.PageOptions{Untrusted: true},
		})
	}
}

func (a *App) openMobileLink(rawURL string) bool {
	if !a.mobileMode || a.linkWebFactory == nil {
		return false
	}
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return false
	}
	if a.linkWeb == nil {
		v, err := a.linkWebFactory()
		if err != nil || v == nil {
			return false
		}
		a.linkWeb = v
		a.watchLinkWeb(v)
	}
	if err := a.linkWeb.Page().LoadURL(rawURL); err != nil {
		return false
	}
	m := &a.mobileUI
	m.linkOpen = true
	m.linkURL = rawURL
	m.linkErr = ""
	m.linkLoading = true
	m.linkChatID = a.activeChatID
	m.linkPeekText = ""
	m.linkPeekBase = ""
	a.publishUI()
	return true
}

func (a *App) watchLinkWeb(v *mygo.WebView) {
	page := v.Page()
	page.OnDidFinishLoad(func() {
		a.submit(func() {
			m := &a.mobileUI
			m.linkLoading = false
			m.linkErr = ""
			if got := page.URL(); got != "" {
				m.linkURL = got
			}
			a.publishUI()
		})
	})
	page.OnDidFailLoad(func(loadErr *mygo.LoadError) {
		a.submit(func() {
			m := &a.mobileUI
			m.linkLoading = false
			if m.linkOpen {
				m.linkErr = loadErr.Error()
			}
			a.publishUI()
		})
	})
}

func (a *App) closeMobileLink() {
	m := &a.mobileUI
	m.linkOpen = false
	m.linkErr = ""
	m.linkPeekText = ""
	m.linkPeekBase = ""
	a.publishUI()
}

func (a *App) noteSentWhileLinkOpen(c *chatState, text string) {
	if c == nil || !a.mobileUI.linkOpen {
		return
	}
	m := &a.mobileUI
	m.linkChatID = c.meta.ID
	m.linkPeekText = text
	m.linkPeekBase = latestAssistantID(c)
}

func latestAssistantID(c *chatState) string {
	for i := len(c.items) - 1; i >= 0; i-- {
		it := c.items[i]
		if it.Kind == ChatAssistant && !it.Subagent {
			return it.ID
		}
	}
	return ""
}

func (a *App) linkPeek() string {
	m := &a.mobileUI
	if m.linkPeekText == "" {
		return ""
	}
	c := a.active()
	if c == nil || c.meta.ID != m.linkChatID {
		return ""
	}
	for i := len(c.items) - 1; i >= 0; i-- {
		it := c.items[i]
		if it.Kind != ChatAssistant || it.Subagent {
			continue
		}
		if it.ID != "" && it.ID != m.linkPeekBase && strings.TrimSpace(it.Text) != "" {
			return i18n.T("Agent: ", "agent：") + truncateRunes(strings.TrimSpace(it.Text), 120)
		}
		break
	}
	return i18n.T("You: ", "你：") + truncateRunes(m.linkPeekText, 120) + i18n.T(" ✓ sent", " ✓ 已发送")
}

func mobileLinkLabel(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return rawURL
	}
	return u.Host
}

func (a *App) linkFloatBtn(icon *ui.SVG, label, tip string, fn func()) {
	b := ui.ButtonBase().Label(label).Tooltip(tip).Style(
		s.Width(36), s.Height(36), s.Radius(jui.RadiusPill),
		s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
		s.Background(s.Hex("#17181d")),
		s.BorderWidth(0.5), s.BorderColor(s.Hex("#3a3d47")),
		s.Shadow(s.BoxShadow{Y: 3, Blur: 10, Color: s.RGBA(0, 0, 0, 0.35)}),
	)
	b.Children(func() {
		ui.Icon(icon).Style(s.FontSize(16), s.TextColor(s.Hex("#ffffff")))
	})
	b.OnClick(fn)
}

func (a *App) mobileLinkSheetView() {
	c := ui.Current()
	urlText := sel(a, func() string { return mobileLinkLabel(a.mobileUI.linkURL) })
	peek := sel(a, a.linkPeek)

	ui.Column().Label("mobile.linkSheet").Style(
		s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Overflow(s.Clip),
		s.Background(s.Palette.Background),
		s.Enter(s.Y(56), s.Opacity(0), s.Scale(0.98)),
		s.Exit(s.Y(56), s.Opacity(0), s.Scale(0.98)),
		ui.Animate(&ui.Transition{
			Animation:    ui.Animation{Duration: jui.ScaledMs(jui.Motion().TabDuration), Ease: jui.FastOut()},
			Pose:         true,
			Opacity:      true,
			ExitDuration: jui.ScaledMs(150),
			ExitEase:     jui.EaseInLeave(),
		}),
	).Children(func() {
		ui.Box().Label("mobile.link.stage").Style(
			s.Position(s.Relative), s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Overflow(s.Clip),
			s.Background(s.Palette.Background),
		).Children(func() {
			ui.Show(sel(a, func() bool { return a.mobileUI.linkErr != "" }), func() {
				ui.Column().Label("mobile.link.error").Style(
					s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center),
					s.Padding(jui.Space24, jui.Space24, jui.Space64, jui.Space24), s.Gap(jui.Space12),
					s.Background(s.Palette.Background),
				).Children(func() {
					ui.Icon(jui.IconGlobe).Style(s.FontSize(32), s.TextColor(s.Palette.TextMuted))
					errText := sel(a, func() string { return a.mobileUI.linkErr })
					ui.Text(errText).Style(mobileFontSize(13.5), s.TextColor(s.Palette.TextMuted), s.Align(s.Center))
					retry := a.mobilePillButton(i18n.T("Retry", "重试"), "mobile.link.retry", true, func() {
						a.openMobileLink(a.mobileUI.linkURL)
					})
					retry.Style(s.Height(40), s.Padding(0, jui.Space20))
				})
			}, func() {
				ui.Box().Label("mobile.link.page").Style(
					s.Width(s.Fill), s.Height(s.Fill), s.Background(s.Palette.Background),
				).Children(func() {
					if a.linkWeb != nil {
						ui.WebView(a.linkWeb).Style(s.Width(s.Fill), s.Height(s.Fill))
						return
					}
					ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
						ui.Text(i18n.T("Loading…", "加载中…")).Style(mobileFontSize(14), s.TextColor(s.Palette.TextMuted))
					})
				})
			})

			ui.Row().Label("mobile.link.floatbar").Style(
				s.Position(s.Absolute), s.Left(14), s.Right(14), s.Bottom(14),
				s.Gap(jui.Space8), s.Align(s.Center),
				s.Enter(s.Y(18), s.Opacity(0)),
				s.Exit(s.Y(18), s.Opacity(0)),
				ui.Animate(&ui.Transition{
					Animation:    ui.Animation{Duration: jui.ScaledMs(jui.Motion().TabDuration), Ease: jui.FastOut(), Delay: jui.ScaledMs(jui.Motion().ToolbarLag + 50)},
					Pose:         true,
					Opacity:      true,
					ExitDuration: jui.ScaledMs(150),
					ExitEase:     jui.EaseInLeave(),
				}),
			).Children(func() {
				a.linkFloatBtn(jui.IconClose, "mobile.link.close", i18n.T("Back to chat", "返回对话"), func() {
					a.closeMobileLink()
				})
				pill := ui.Row().Label("mobile.link.domain").Style(
					s.Grow(1), s.MinWidth(0), s.Height(38), s.Radius(jui.RadiusPill), s.NoShrink(true),
					s.Padding(0, jui.Space12), s.Gap(jui.Space4), s.Align(s.Center), s.Justify(s.Center),
					s.Background(s.Hex("#17181d")),
					s.BorderWidth(0.5), s.BorderColor(s.Hex("#3a3d47")),
					s.Shadow(s.BoxShadow{Y: 3, Blur: 10, Color: s.RGBA(0, 0, 0, 0.35)}),
				)
				pill.Children(func() {
					ui.Icon(jui.IconGlobe).Style(s.FontSize(14), s.TextColor(s.Hex("#9aa0aa")))
					ui.Text(urlText).Style(mobileFontSize(14.5), s.FontWeight(700), s.TextColor(s.Hex("#ffffff")), s.SingleLine(true))
				})
				pill.OnClick(func() {
					if a.mobileUI.linkURL != "" {
						c.WriteClipboard(a.mobileUI.linkURL)
						a.notify(i18n.T("Link copied", "链接已复制"), false)
					}
				})
				a.linkFloatBtn(jui.IconRefresh, "mobile.link.reload", i18n.T("Reload", "刷新"), func() {
					if a.linkWeb != nil && a.mobileUI.linkURL != "" {
						a.mobileUI.linkLoading = true
						a.mobileUI.linkErr = ""
						_ = a.linkWeb.Page().LoadURL(a.mobileUI.linkURL)
						a.publishUI()
					}
				})
				a.linkFloatBtn(jui.IconExternal, "mobile.link.external", i18n.T("Open in Safari", "在 Safari 打开"), func() {
					if a.mobileUI.linkURL != "" && ui.SafeToOpen(a.mobileUI.linkURL) {
						c.OpenURL(a.mobileUI.linkURL)
					}
				})
			})
		})

		ui.Show(sel(a, func() bool { return peek.Get() != "" }), func() {
			row := ui.Row().Label("mobile.link.peek").Style(
				s.Width(s.Fill), s.NoShrink(true),
				s.Padding(jui.Space8, jui.Space12), s.Gap(jui.Space8), s.Align(s.Center),
				s.Background(s.Palette.SurfaceHover),
				s.BorderWidth(0.5, 0, 0, 0), s.BorderColor(s.Palette.Border),
			)
			row.Children(func() {
				ui.Text(peek).Style(s.Grow(1), s.MinWidth(0), mobileFontSize(12.5), s.TextColor(s.Palette.Text), s.SingleLine(true))
				ui.Icon(jui.IconChevronRight).Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted))
			})
			row.OnClick(func() { a.closeMobileLink() })
		})
	})
}
