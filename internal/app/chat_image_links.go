package app

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"

	jui "jijm/internal/ui"
)

// chatMarkdown preserves Markdown's default links while routing file images
// to the app. Options live with this message so heading anchors still scroll.
func (a *App) chatMarkdown(text string) {
	a.chatMarkdownFor(text, a.chatFileOriginFor(a.active()))
}

func (a *App) chatMarkdownFor(text string, origin chatFileOrigin) {
	a.chatMarkdownForItem(text, origin, "")
}

// chatMarkdownForItem renders one message's Markdown. itemID names the row in
// the diagram cache, so the same block keeps its page across frames; the
// older entry point leaves it empty for callers without a row identity.
func (a *App) chatMarkdownForItem(text string, origin chatFileOrigin, itemID string) {
	a.chatMarkdownRow(text, origin, itemID, false)
}

func (a *App) chatMarkdownForChatItem(item ChatItem, origin chatFileOrigin) {
	a.chatMarkdownForChatItemCapped(item, origin, 0)
}

func (a *App) chatMarkdownForAssistantItem(item ChatItem, origin chatFileOrigin) {
	a.chatMarkdownForReply(item, origin, jui.ChatContentWidth)
}

func (a *App) chatMarkdownForChatItemCapped(item ChatItem, origin chatFileOrigin, proseMaxWidth float32) {
	a.chatMarkdownRowCapped(item.Text, origin, item.ID, false, proseMaxWidth)
}

// chatMarkdownForReply draws a reply's Markdown. The reply's pictures are not
// drawn here: the message draws them itself, from the machine it ran on, and a
// click on one opens the preview.
func (a *App) chatMarkdownForReply(item ChatItem, origin chatFileOrigin, proseMaxWidth float32) {
	a.chatMarkdownReply(item.Text, origin, item.ID, proseMaxWidth)
}

func (a *App) chatMarkdownReply(text string, origin chatFileOrigin, itemID string, proseMaxWidth float32) {
	a.chatMarkdownRowStripImages(text, origin, itemID, proseMaxWidth)
}

func (a *App) chatMarkdownRow(text string, origin chatFileOrigin, itemID string, streaming bool) {
	a.chatMarkdownRowCapped(text, origin, itemID, streaming, 0)
}

func (a *App) chatMarkdownRowCapped(text string, origin chatFileOrigin, itemID string, streaming bool, proseMaxWidth float32) {
	a.chatMarkdownRowWith(text, origin, itemID, streaming, proseMaxWidth, false)
}

// chatMarkdownRowStripImages draws a reply whose pictures the message draws
// below its text: the picture-only paragraphs leave the Markdown, so the same
// picture is not drawn twice and no dead picture stays behind.
func (a *App) chatMarkdownRowStripImages(text string, origin chatFileOrigin, itemID string, proseMaxWidth float32) {
	a.chatMarkdownRowWith(text, origin, itemID, false, proseMaxWidth, true)
}

func (a *App) chatMarkdownRowWith(text string, origin chatFileOrigin, itemID string, streaming bool, proseMaxWidth float32, stripImages bool) {
	c := ui.Current()
	text = a.chatRefMarkdown(text)
	box := ui.Column().Style(s.Width(s.Fill))
	anchor := ui.NewSignal("")
	var views []*markdown.ViewElement
	o := a.newChatMarkdownOptions(origin, itemID, 1)
	a.attachUICodeHandlers(o, text, origin, itemID, 0)
	fontSize := textSize(textBody, 0)
	o.Theme.Font = a.fontFamily(fontBody)
	o.Theme.FontSize = fontSize
	o.Theme.CodeSize = markdownCodeSize(fontSize)
	o.Anchor = anchor.Get
	o.LinkMenu = func(m *ui.Menu, dest string) {
		if label, ok := a.chatPreviewLabel(origin.ChatID, dest); ok {
			m.Item(label).OnClick(func() {
				a.chatLinkTunnel(origin.ChatID, dest)
			})
			m.Separator()
		}
		m.Item("复制链接").OnClick(func() {
			c.WriteClipboard(dest)
		})
	}
	o.OnLink = func(dest string) {
		origin := a.chatFileOriginFor(a.active())
		if target, ok := parseChatRefDest(dest); ok {
			a.chatRefPending = &target
		} else if path, ok := imageLinkPath(dest); ok {
			a.openChatImageLinkFrom(path, origin)
		} else if ref, ok := chatFileDestination(dest); ok {
			if _, image := imageMime(ref.Path); image {
				a.openChatImageLinkFrom(ref.Path, origin)
			} else {
				a.openChatFile(origin, ref, nil)
			}
		} else if strings.HasPrefix(dest, "#") {
			anchor.Set(dest)
			for _, v := range views {
				v.ScrollToAnchor(dest)
			}
		} else if !a.chatLinkTunnel(origin.ChatID, dest) && !a.openMobileLink(dest) && ui.SafeToOpen(dest) {
			c.OpenURL(dest)
		}
	}
	o.Preview = func(dest string) func(tip ui.Element) {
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
			tip.Style(s.Padding(jui.Space8)).Children(func() { ui.Text(title) })
		}
	}

	// A message with pictures on their own lines takes the app's own drawing
	// for those lines: the Markdown view shows a picture with no destination,
	// and a click on it opened nothing.
	if chunks := splitChatImageParagraphs(text); len(chunks) > 1 || len(chunks) == 1 && len(chunks[0].images) > 0 {
		a.chatMarkdownChunks(chunks, origin, itemID, anchor, o, streaming, proseMaxWidth, stripImages)
		return
	}

	if proseMaxWidth <= 0 {
		box.Children(func() {
			views = append(views, renderChatMarkdownSegment(text, o, streaming))
		})
		return
	}

	segments := splitChatMarkdownSegments(text)

	box.Children(func() {
		if len(segments) == 1 {
			seg := segments[0]
			wrap := ui.Column()
			if seg.wide {
				wrap.Style(s.Width(s.Fill))
			} else {
				wrap.Style(s.Width(s.Fill), s.MaxWidth(proseMaxWidth))
			}
			wrap.Children(func() {
				views = append(views, renderChatMarkdownSegment(seg.text, o, streaming))
			})
			return
		}
		for _, seg := range segments {
			style := []s.Attr{s.Width(s.Fill)}
			if !seg.wide {
				style = append(style, s.MaxWidth(proseMaxWidth))
			}
			if seg.topEm > 0 {
				style = append(style, s.Margin(seg.topEm*fontSize, 0, 0, 0))
			}
			wrap := ui.Column().Style(style...)
			segOpts := a.newChatMarkdownOptions(origin, itemID, seg.blockIndex)
			segOpts.Theme.Font = o.Theme.Font
			segOpts.Theme.FontSize = o.Theme.FontSize
			segOpts.Theme.CodeSize = o.Theme.CodeSize
			segOpts.Anchor = anchor.Get
			segOpts.LinkMenu = o.LinkMenu
			segOpts.OnLink = o.OnLink
			segOpts.Preview = o.Preview
			blockBase := seg.blockIndex
			segOpts.Code["mermaid"] = func(b *markdown.CodeBlockView) {
				a.chatDiagramAt(b, origin, itemID, blockBase+b.SourceLine()-1)
			}
			a.attachUICodeHandlers(segOpts, seg.text, origin, itemID, seg.uiBase)
			wrap.Children(func() {
				views = append(views, renderChatMarkdownSegment(seg.text, segOpts, streaming))
			})
		}
	})
}

func (a *App) newChatMarkdownOptions(origin chatFileOrigin, itemID string, blockBase int) *markdown.Options {
	fontSize := textSize(textBody, 0)
	return &markdown.Options{
		Theme: &markdown.Theme{
			Font:     a.fontFamily(fontBody),
			FontSize: fontSize,
			CodeFont: "monospace",
			CodeSize: markdownCodeSize(fontSize),
		},
		Code: map[string]func(*markdown.CodeBlockView){
			"mermaid": func(b *markdown.CodeBlockView) {
				a.chatDiagramAt(b, origin, itemID, blockBase+b.SourceLine()-1)
			},
		},
	}
}

func renderChatMarkdownSegment(text string, o *markdown.Options, streaming bool) *markdown.ViewElement {
	if streaming {
		o.Reveal = &markdown.Reveal{Unit: markdown.AtOnce, Fade: -1}
		return markdown.Stream(text, false, o)
	}
	o.Reveal = nil
	return markdown.View(text, o)
}

func (a *App) attachUICodeHandlers(o *markdown.Options, segText string, origin chatFileOrigin, itemID string, uiBase int) {
	fn := func(b *markdown.CodeBlockView) {
		ord := uiBase + countUIFencesBeforeLine(segText, b.SourceLine())
		a.chatUIBlockAt(b, origin, itemID, ord)
	}
	o.Code["ui"] = fn
	o.Code["jsx-ui"] = fn
}

type chatMarkdownSegment struct {
	text       string
	wide       bool
	blockIndex int
	uiBase     int
	topEm      float32
}

func isWideMarkdownBlock(b *parser.Block) bool {
	if b.Kind == parser.Table {
		return true
	}
	if b.Kind == parser.CodeBlock {
		lang := strings.ToLower(b.Language())
		return lang == "mermaid" || lang == "ui" || lang == "jsx-ui"
	}
	return false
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
	uiOrd := 0
	proseUIBase := 0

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
				uiBase:     proseUIBase,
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
			segUIBase := uiOrd
			if b.Kind == parser.CodeBlock && isUICodeLang(b.Language()) {
				uiOrd++
			}
			if strings.TrimSpace(wideText) != "" {
				top := float32(0)
				if len(segments) > 0 {
					top = segmentGapEm(prevHeading, 0)
				}
				segments = append(segments, chatMarkdownSegment{
					text:       wideText,
					wide:       true,
					blockIndex: j,
					uiBase:     segUIBase,
					topEm:      top,
				})
				prevHeading = 0
			}
			pos = end
			proseUIBase = uiOrd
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
			proseUIBase = uiOrd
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
