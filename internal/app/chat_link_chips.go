package app

import (
	"net/url"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown/parser"

	jui "jijm/internal/ui"
)

// chatLinkLimit bounds one assistant row's link chips; chatLinkTextLimit
// bounds one URL. A chip is a page the reply names in inline code, so only
// http(s) addresses with a host qualify.
const chatLinkLimit = 6
const chatLinkTextLimit = 2048

// chatLinkLabelRunes truncates the visible label. The tooltip keeps the
// whole address, so a long path costs no width and still stays readable.
const chatLinkLabelRunes = 48

type chatLinkRef struct {
	url   string
	label string
}

// chatTextLinks mines inline code for http(s) URLs. Bare URLs in prose are
// GFM autolinks the body already opens, and links are body references, so
// neither grows a chip: only code spans do, and each URL appears once.
func chatTextLinks(text string) []chatLinkRef {
	if len(text) > chatFileTextLimit {
		return nil
	}
	doc := parser.Parse(text)
	var refs []chatLinkRef
	seen := make(map[string]bool)
	for i := 0; i < doc.Len(); i++ {
		inlines := doc.Inlines(i)
		for at := 0; at < len(inlines); at++ {
			in := inlines[at]
			if in.Kind == parser.Image || in.Kind == parser.Link {
				at = in.Next - 1
				continue
			}
			if in.Kind != parser.Code {
				continue
			}
			raw := strings.TrimSpace(in.Text)
			if raw == "" || len(raw) > chatLinkTextLimit {
				continue
			}
			u, err := url.Parse(raw)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
				continue
			}
			key := u.String()
			if seen[key] {
				continue
			}
			seen[key] = true
			refs = append(refs, chatLinkRef{url: raw, label: chatLinkLabel(u)})
			if len(refs) >= chatLinkLimit {
				return refs
			}
		}
	}
	return refs
}

// chatLinkLabel is the host and path the chip shows, shortened to fit one
// quiet row.
func chatLinkLabel(u *url.URL) string {
	label := u.Host
	if p := u.EscapedPath(); p != "" && p != "/" {
		label += p
	}
	r := []rune(label)
	if len(r) > chatLinkLabelRunes {
		label = string(r[:chatLinkLabelRunes-1]) + "…"
	}
	return label
}

// chatAssistantLinks is a bot chat's own words, which never become links:
// the bot is talking, and a URL in its prose is already a body link. Work
// chats and the person's chat mine their assistant rows.
func chatAssistantLinks(c *chatState, text string) []chatLinkRef {
	if c == nil || ChatRoleOf(c.meta) == ChatRoleBot {
		return nil
	}
	return chatTextLinks(text)
}

// assistantLinkRows draws the pages an assistant reply named in inline code.
// Chips are derived from the text at render time, so no row state and no
// document field is involved.
func (a *App) assistantLinkRows(item ChatItem) {
	c := ui.Current()
	chat := a.chatByID(item.FileOrigin.ChatID)
	if chat == nil {
		chat = a.active()
	}
	chatID := ""
	if chat != nil {
		chatID = chat.meta.ID
	}
	var refs []chatLinkRef
	if chat != nil {
		refs = chat.partsFor(item).linkRefs(chat)
	} else {
		refs = chatAssistantLinks(nil, item.Text)
	}
	if len(refs) == 0 {
		return
	}

	ui.Row().Style(s.Width(s.Fill), s.MaxWidth(jui.ChatContentWidth), s.Wrap(true), s.Gap(jui.Space8), s.Align(s.Center)).Label("chat links").Children(func() {
		ui.For(refs, func(ref chatLinkRef) string { return ref.url }, func(ref chatLinkRef) {
			chip := ui.ButtonBase().Style(s.Height(20), s.Padding(0, jui.Space8), s.Radius(jui.RadiusXS), s.Gap(jui.Space4), s.Background(s.Palette.
				SurfaceHover), s.MaxWidth(240)).
				Label("chat link " + ref.url).Tooltip(ref.url)
			chip.Children(func() {
				ui.Text(ref.label).Style(s.FontSize(textSize(textInterface, -2)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.MinWidth(0), s.Shrink(1))
			})
			chip.OnClick(func() {
				if !a.chatLinkTunnel(chatID, ref.url) && !a.openMobileLink(ref.url) && ui.SafeToOpen(ref.url) {
					c.OpenURL(ref.url)
				}
			})
			chip.ContextMenu(func(m *ui.Menu) {
				m.Style(jui.MenuStyle())
				if label, ok := a.chatPreviewLabel(chatID, ref.url); ok {
					m.Item(label).OnClick(func() {
						a.chatLinkTunnel(chatID, ref.url)
					})
					m.Separator()
				}
				m.Item("在浏览器打开").OnClick(func() {
					if ui.SafeToOpen(ref.url) {
						c.OpenURL(ref.url)
					}
				})
				m.Item("复制链接").OnClick(func() {
					c.WriteClipboard(ref.url)
				})
			})
		})
	})
}
