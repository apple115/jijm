package app

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"

	jui "jijm/internal/ui"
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
	a.chatMarkdownForChatItemCapped(c, item, origin, 0)
}

func (a *App) chatMarkdownForAssistantItem(c *ui.Context, item ChatItem, origin chatFileOrigin) {
	a.chatMarkdownForChatItemCapped(c, item, origin, jui.ChatContentWidth)
}

func (a *App) chatMarkdownForChatItemCapped(c *ui.Context, item ChatItem, origin chatFileOrigin, proseMaxWidth float32) {
	streaming := a.itemStreaming(item)
	if streaming {
		if shown := a.streamShownText(item.ID); shown != "" {
			item.Text = shown
		}
	}
	a.chatMarkdownRowCapped(c, item.Text, origin, item.ID, streaming, proseMaxWidth)
}

func (a *App) chatMarkdownRow(c *ui.Context, text string, origin chatFileOrigin, itemID string, streaming bool) {
	a.chatMarkdownRowCapped(c, text, origin, itemID, streaming, 0)
}

func (a *App) chatMarkdownRowCapped(c *ui.Context, text string, origin chatFileOrigin, itemID string, streaming bool, proseMaxWidth float32) {
	text = a.chatRefMarkdown(text)
	box := ui.Column(c).FillWidth()
	o := ui.Local(box, "image links", func() markdown.Options {
		return a.newChatMarkdownOptions(c, origin, itemID, 1)
	})
	fontSize := textSize(textBody, 0)
	o.Theme.Font = a.fontFamily(fontBody)
	o.Theme.FontSize = fontSize
	o.Theme.CodeSize = markdownCodeSize(fontSize)
	o.Code["mermaid"] = func(c *ui.Context, b *markdown.CodeBlockView) {
		a.chatDiagram(c, b, origin, itemID)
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

	if proseMaxWidth <= 0 {
		box.Children(func() {
			renderChatMarkdownSegment(c, text, o, streaming)
		})
		return
	}

	segCache := ui.Local(box, "md segments", func() chatMarkdownSegmentCache {
		return chatMarkdownSegmentCache{}
	})
	if segCache.src != text {
		segCache.src = text
		segCache.segments = splitChatMarkdownSegments(text)
	}
	segments := segCache.segments

	box.Children(func() {
		if len(segments) == 1 {
			seg := segments[0]
			wrap := ui.Column(c).FillWidth()
			if !seg.wide {
				wrap.MaxWidth(proseMaxWidth)
			}
			wrap.Children(func() {
				renderChatMarkdownSegment(c, seg.text, o, streaming)
			})
			return
		}
		for _, seg := range segments {
			wrap := ui.Column(c).FillWidth()
			if !seg.wide {
				wrap.MaxWidth(proseMaxWidth)
			}
			if seg.topEm > 0 {
				wrap.Margin(seg.topEm*fontSize, 0, 0, 0)
			}
			segOpts := ui.Local(wrap, "md seg opts", func() markdown.Options {
				return a.newChatMarkdownOptions(c, origin, itemID, seg.blockIndex)
			})
			segOpts.Theme.Font = o.Theme.Font
			segOpts.Theme.FontSize = o.Theme.FontSize
			segOpts.Theme.CodeSize = o.Theme.CodeSize
			segOpts.Anchor = o.Anchor
			segOpts.AnchorVersion = o.AnchorVersion
			segOpts.LinkMenu = o.LinkMenu
			segOpts.OnLink = o.OnLink
			segOpts.Preview = o.Preview
			blockBase := seg.blockIndex
			segOpts.Code["mermaid"] = func(c *ui.Context, b *markdown.CodeBlockView) {
				a.chatDiagramAt(c, b, origin, itemID, blockBase+b.Index-1)
			}
			wrap.Children(func() {
				renderChatMarkdownSegment(c, seg.text, segOpts, streaming)
			})
		}
	})
}

func (a *App) newChatMarkdownOptions(c *ui.Context, origin chatFileOrigin, itemID string, blockBase int) markdown.Options {
	fontSize := textSize(textBody, 0)
	return markdown.Options{
		Theme: &markdown.Theme{
			Font:     a.fontFamily(fontBody),
			FontSize: fontSize,
			CodeFont: "monospace",
			CodeSize: markdownCodeSize(fontSize),
		},
		Code: map[string]func(*ui.Context, *markdown.CodeBlockView){
			"mermaid": func(c *ui.Context, b *markdown.CodeBlockView) {
				a.chatDiagramAt(c, b, origin, itemID, blockBase+b.Index-1)
			},
		},
	}
}

func renderChatMarkdownSegment(c *ui.Context, text string, o *markdown.Options, streaming bool) {
	if streaming {
		o.Reveal = &markdown.Reveal{Unit: markdown.AtOnce, Fade: -1}
		markdown.Stream(c, text, o)
		return
	}
	o.Reveal = nil
	markdown.View(c, text, o)
}

type chatMarkdownSegment struct {
	text       string
	wide       bool
	blockIndex int
	topEm      float32
}

type chatMarkdownSegmentCache struct {
	src      string
	segments []chatMarkdownSegment
}

func isWideMarkdownBlock(b *parser.Block) bool {
	if b.Kind == parser.Table {
		return true
	}
	return b.Kind == parser.CodeBlock && b.Language() == "mermaid"
}

func markdownBlockLineStart(src string, off int) int {
	if off < 0 {
		return 0
	}
	if off > len(src) {
		return len(src)
	}
	ls := off
	for ls > 0 && src[ls-1] != '\n' && src[ls-1] != '\r' {
		if src[ls-1] != ' ' && src[ls-1] != '\t' {
			return off
		}
		ls--
	}
	return ls
}

func markdownBlockLineEnd(src string, off int) int {
	if off < 0 {
		return 0
	}
	if off > len(src) {
		return len(src)
	}
	le := off
	for le < len(src) && src[le] != '\n' && src[le] != '\r' {
		le++
	}
	return le
}

func segmentGapEm(prevHeading, firstHeading int) float32 {
	top := float32(0.75)
	if prevHeading > 0 {
		top = 0.55
	}
	if firstHeading > 0 {
		top = max(top, 1.4)
	}
	return top
}

// splitChatMarkdownSegments splits top-level tables and Mermaid diagrams out of
// the prose reading column so wide structured blocks can span the chat pane
// while surrounding prose keeps its readable measure.
func splitChatMarkdownSegments(src string) []chatMarkdownSegment {
	d := parser.Parse(src)
	hasWide := false
	for j := 1; j < d.Len(); j = d.Block(j).Next {
		if isWideMarkdownBlock(d.Block(j)) {
			hasWide = true
			break
		}
	}
	if !hasWide {
		return []chatMarkdownSegment{{text: src, blockIndex: 1}}
	}

	var segments []chatMarkdownSegment
	pos := 0
	prevHeading := 0
	hasProse := false
	proseFirstHeading := 0
	proseLastHeading := 0

	appendProse := func(end int) {
		if !hasProse || end <= pos {
			pos = max(pos, end)
			hasProse = false
			proseFirstHeading = 0
			proseLastHeading = 0
			return
		}
		chunk := strings.Trim(src[pos:end], "\r\n")
		if strings.TrimSpace(chunk) != "" {
			top := float32(0)
			if len(segments) > 0 {
				top = segmentGapEm(prevHeading, proseFirstHeading)
			}
			segments = append(segments, chatMarkdownSegment{
				text:       chunk,
				wide:       false,
				blockIndex: 1,
				topEm:      top,
			})
			prevHeading = proseLastHeading
		}
		pos = end
		hasProse = false
		proseFirstHeading = 0
		proseLastHeading = 0
	}

	for j := 1; j < d.Len(); j = d.Block(j).Next {
		b := d.Block(j)
		if isWideMarkdownBlock(b) {
			start := markdownBlockLineStart(src, b.Start)
			end := markdownBlockLineEnd(src, max(start, b.End))
			appendProse(start)
			wideText := strings.Trim(src[start:end], "\r\n")
			if strings.TrimSpace(wideText) != "" {
				top := float32(0)
				if len(segments) > 0 {
					top = segmentGapEm(prevHeading, 0)
				}
				segments = append(segments, chatMarkdownSegment{
					text:       wideText,
					wide:       true,
					blockIndex: j,
					topEm:      top,
				})
				prevHeading = 0
			}
			pos = end
			continue
		}
		if b.Kind == parser.Paragraph && d.LineCount(j) == 0 {
			continue
		}
		heading := 0
		if b.Kind == parser.Heading {
			heading = b.Level
		}
		if !hasProse {
			proseFirstHeading = heading
			hasProse = true
		}
		proseLastHeading = heading
	}

	appendProse(len(src))
	if len(segments) == 0 {
		return []chatMarkdownSegment{{text: src, blockIndex: 1}}
	}
	return segments
}
