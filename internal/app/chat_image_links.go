package app

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

// chatMarkdown preserves Markdown's default links while routing file images
// to the app. Options live with this message so heading anchors still scroll.
func (a *App) chatMarkdown(c *ui.Context, text string) {
	a.chatMarkdownFor(c, text, a.chatFileOriginFor(a.active()))
}

func (a *App) chatMarkdownFor(c *ui.Context, text string, origin chatFileOrigin) {
	a.chatMarkdownForItem(c, text, origin, "")
}

// chatMarkdownForItem renders one message's Markdown. itemID names the row in
// the diagram cache, so the same block keeps its page across frames; the
// older entry point leaves it empty for callers without a row identity.
func (a *App) chatMarkdownForItem(c *ui.Context, text string, origin chatFileOrigin, itemID string) {
	a.chatMarkdownRow(c, text, origin, itemID, false)
}

func (a *App) chatMarkdownForChatItem(c *ui.Context, item ChatItem, origin chatFileOrigin) {
	streaming := a.itemStreaming(item)
	if streaming {
		if shown := a.streamShownText(item.ID); shown != "" {
			item.Text = shown
		}
	}
	a.chatMarkdownRow(c, item.Text, origin, item.ID, streaming)
}

func (a *App) chatMarkdownRow(c *ui.Context, text string, origin chatFileOrigin, itemID string, streaming bool) {
	text = a.chatRefMarkdown(text)
	box := ui.Column(c).FillWidth()
	o := ui.Local(box, "image links", func() markdown.Options {
		return markdown.Options{Theme: &markdown.Theme{
			FontSize: textSize(textBody, 0),
			CodeFont: "monospace",
			CodeSize: markdownCodeSize(textSize(textBody, 0)),
		}}
	})
	o.Theme.Font = a.fontFamily(fontBody)
	o.Code = map[string]func(*ui.Context, *markdown.CodeBlockView){
		"mermaid": func(c *ui.Context, b *markdown.CodeBlockView) {
			a.chatDiagram(c, b, origin, itemID)
		},
	}
	o.LinkMenu = func(m *ui.Menu, dest string) {
		if a.chatPreviewMenu(m, dest, origin.ChatID) {
			a.chatLinkTunnel(origin.ChatID, dest)
		}
		if m.Item("复制链接").Chosen() {
			c.WriteClipboard(dest)
		}
	}
	o.OnLink = func(dest string) {
		if target, ok := parseChatRefDest(dest); ok {
			a.chatRefPending = &target
			c.After(0)
		} else if path, ok := imageLinkPath(dest); ok {
			a.openChatImageLinkFrom(path, origin)
		} else if ref, ok := chatFileDestination(dest); ok {
			if _, image := imageMime(ref.Path); image {
				a.openChatImageLinkFrom(ref.Path, origin)
			} else {
				a.openChatFile(origin, ref, nil)
			}
		} else if strings.HasPrefix(dest, "#") {
			o.Anchor = dest
			o.AnchorVersion++
		} else if !a.chatLinkTunnel(origin.ChatID, dest) && ui.SafeToOpen(dest) {
			c.OpenURL(dest)
		}
	}
	o.Preview = func(c *ui.Context, dest string) func(tip ui.Element) {
		target, ok := parseChatRefDest(dest)
		if !ok {
			return nil
		}
		chat := a.chatByID(target.Chat)
		if chat == nil {
			return nil
		}
		title := strings.TrimSpace(chat.meta.Title)
		if title == "" {
			title = "对话 " + chat.meta.ID
		}
		if chatArchived(chat) {
			title += "（已归档）"
		}
		return func(tip ui.Element) {
			tip.Padding(8).Children(func() { ui.Text(c, title) })
		}
	}
	box.Children(func() {
		if streaming {
			o.Reveal = &markdown.Reveal{Unit: markdown.AtOnce, Fade: -1}
			markdown.Stream(c, text, o)
			return
		}
		markdown.View(c, text, o)
	})
}
