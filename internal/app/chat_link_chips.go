package app

import (
	"net/url"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown/parser"

	jui "jijm/internal/ui"
)

const chatLinkLimit = 6
const chatLinkTextLimit = 2048

const chatLinkLabelRunes = 48

type chatLinkRef struct {
	url   string
	label string
}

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

func chatAssistantLinks(c *chatState, text string) []chatLinkRef {
	if c == nil || ChatRoleOf(c.meta) == ChatRoleBot {
		return nil
	}
	return chatTextLinks(text)
}

func (a *App) assistantLinkRefs(item ChatItem) (string, []chatLinkRef) {
	chat := a.chatByID(item.FileOrigin.ChatID)
	if chat == nil {
		chat = a.active()
	}
	chatID := ""
	if chat != nil {
		chatID = chat.meta.ID
	}
	if chat != nil {
		return chatID, chat.partsFor(item).linkRefs(chat)
	}
	return chatID, chatAssistantLinks(nil, item.Text)
}

func (a *App) assistantLinkRows(item ChatItem) {
	chatID, refs := a.assistantLinkRefs(item)
	if len(refs) == 0 {
		return
	}
	a.renderAssistantLinkRows(chatID, refs)
}

func (a *App) assistantLinkRowsLive(itemFn func() ChatItem) {
	type liveLinkRefs struct {
		chatID string
		refs   []chatLinkRef
	}
	state := ui.NewMemoFunc(func() liveLinkRefs {
		a.chatRows.Get()
		chatID, refs := a.assistantLinkRefs(itemFn())
		return liveLinkRefs{chatID: chatID, refs: refs}
	}, func(x, y liveLinkRefs) bool { return x.chatID == y.chatID && slices.Equal(x.refs, y.refs) })
	ui.Dynamic(func() {
		cur := state.Get()
		if len(cur.refs) == 0 {
			return
		}
		a.renderAssistantLinkRows(cur.chatID, cur.refs)
	})
}

func (a *App) renderAssistantLinkRows(chatID string, refs []chatLinkRef) {
	c := ui.Current()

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
