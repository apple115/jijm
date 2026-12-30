package app

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	jui "jijm/internal/ui"
)

var chatImageParagraph = regexp.MustCompile(`(?m)^\s*(?:!\[([^\]]*)\]\(([^)\s]+)(?:\s+"[^"]*")?\)\s*)+$`)

var chatImageToken = regexp.MustCompile(`!\[([^\]]*)\]\(([^)\s]+)(?:\s+"[^"]*")?\)`)

type chatMarkdownChunk struct {
	text   string
	images []chatImageRef
}

type chatImageRef struct {
	alt  string
	dest string
}

func splitChatImageParagraphs(src string) []chatMarkdownChunk {
	if !strings.Contains(src, "![") {
		return []chatMarkdownChunk{{text: src}}
	}
	paras := strings.SplitAfter(src, "\n\n")
	chunks := make([]chatMarkdownChunk, 0, len(paras))
	var prose strings.Builder
	flush := func() {
		if text := prose.String(); strings.TrimSpace(text) != "" {
			chunks = append(chunks, chatMarkdownChunk{text: text})
		}
		prose.Reset()
	}
	for _, para := range paras {
		trimmed := strings.TrimRight(para, "\n")
		if !chatImageParagraph.MatchString(trimmed) {
			prose.WriteString(para)
			continue
		}
		flush()
		images := make([]chatImageRef, 0, 2)
		for _, m := range chatImageToken.FindAllStringSubmatch(trimmed, -1) {
			dest := m[2]
			if strings.HasPrefix(dest, "<") && strings.HasSuffix(dest, ">") {
				dest = dest[1 : len(dest)-1]
			}
			images = append(images, chatImageRef{alt: m[1], dest: dest})
		}
		chunks = append(chunks, chatMarkdownChunk{images: images})
	}
	flush()
	if len(chunks) == 0 {
		return []chatMarkdownChunk{{text: src}}
	}
	return chunks
}

func (a *App) chatMarkdownChunks(chunks []chatMarkdownChunk, origin chatFileOrigin, itemID string, anchor *ui.Signal[string], base *markdown.Options, done func() bool, proseMaxWidth float32, stripImages bool) {
	fontSize := textSize(textBody, 0)
	maxWidth := proseMaxWidth
	if maxWidth <= 0 {
		maxWidth = jui.ChatContentWidth
	}
	uiBase := 0
	ui.Column().Style(s.Width(s.Fill), s.Gap(fontSize*0.5)).Children(func() {
		for chunkIndex, chunk := range chunks {
			if len(chunk.images) > 0 {
				if stripImages {

					continue
				}
				if len(chunk.images) == 1 {
					ui.Column().Style(s.Width(s.Fill), s.Gap(fontSize*0.4)).Children(func() {
						for _, ref := range chunk.images {
							a.chatImageBlock(ref, origin, maxWidth)
						}
					})
				} else {
					foldKey := "imggrp:md:" + itemID + ":" + strconv.Itoa(chunkIndex) + ":" + chunk.images[0].dest
					a.chatImageGroupBlock(chunk.images, origin, maxWidth, foldKey)
				}
				continue
			}
			o := a.newChatMarkdownOptions(origin, itemID, 1)
			o.Theme = base.Theme
			o.Anchor = anchor.Get
			o.LinkMenu = base.LinkMenu
			o.OnLink = base.OnLink
			o.Preview = base.Preview
			a.attachUICodeHandlers(o, chunk.text, origin, itemID, uiBase)
			uiBase += countUIFencesBeforeLine(chunk.text, 0)
			width := []s.Attr{s.Width(s.Fill)}
			if proseMaxWidth > 0 {
				width = append(width, s.MaxWidth(proseMaxWidth))
			}
			ui.Column().Style(width...).Children(func() {
				renderChatMarkdownSegment(chunk.text, o, done)
			})
		}
	})
}

// chatImageGroupBlock renders 2+ images of one markdown paragraph as a
// single capped adaptive block (see chatImageGroupRects). Cells crop with
// Cover; clicking a cell opens the image as before, and the +N cell (or the
// toggle row) expands the group in place. Single images keep chatImageBlock.
func (a *App) chatImageGroupBlock(refs []chatImageRef, origin chatFileOrigin, maxWidth float32, foldKey string) {
	width := min(maxWidth, float32(chatImageGroupMaxWidth))
	if width <= 0 {
		width = chatImageGroupMaxWidth
	}
	n := len(refs)
	var open *ui.Signal[bool]
	if n > 4 {
		open = a.foldSignal(foldKey, toolFoldImageGroup)
	}
	render := func(expanded bool) {
		t := ui.Current().Theme()
		rects, h := chatImageGroupRects(n, width, expanded)
		ui.Column().Style(s.Gap(jui.Space4)).Children(func() {
			ui.Box().Style(s.Position(s.Relative), s.Width(width), s.Height(h)).Children(func() {
				for _, r := range rects {
					ref := refs[r.Index]
					name := ref.alt
					if strings.TrimSpace(name) == "" {
						name = ref.dest
					}
					cell := ui.Box().Label("chat image "+name).Tooltip(name).Style(
						s.Position(s.Absolute), s.Left(r.X), s.Top(r.Y), s.Width(r.W), s.Height(r.H),
						s.Radius(jui.RadiusSM), s.Overflow(s.Clip), s.Hover(s.Opacity(.92)),
					)
					dest := ref.dest
					if r.More > 0 {
						cell.OnClick(func() { a.setChatImageGroupOpen(foldKey, open, true) })
					} else {
						cell.OnClick(func() { a.openChatImageLinkFrom(dest, origin) })
					}
					cell.Children(func() {
						if src, _, _ := a.chatImageBlockSource(ref.dest, origin); src != nil {
							ui.Image(func() ui.ImageSource { return src }).Fit(ui.Cover).
								Style(s.Width(r.W), s.Height(r.H), s.Radius(jui.RadiusSM))
						} else {
							ui.Box().Style(s.Width(r.W), s.Height(r.H), s.Radius(jui.RadiusSM), s.Background(t.SurfaceHover), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
								ui.Row().Style(s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
									ui.Icon(jui.IconImage).Style(s.FontSize(12), s.TextColor(t.TextMuted))
									ui.Text(name).Style(s.FontSize(textSize(textBody, -1)), s.TextColor(t.TextMuted), s.SingleLine(true), s.MaxWidth(max(0, r.W-28)))
								})
							})
						}
						if r.More > 0 {
							chatImageMoreOverlay(r.More)
						}
					})
				}
			})
			if n > 4 {
				if expanded {
					a.chatImageGroupToggleRow(foldKey, open, "收起")
				} else {
					a.chatImageGroupToggleRow(foldKey, open, fmt.Sprintf("展开全部 · 共 %d 张", n))
				}
			}
		})
	}
	if open != nil {
		ui.Dynamic(func() { render(open.Get()) })
	} else {
		render(false)
	}
}

func (a *App) chatImageBlock(ref chatImageRef, origin chatFileOrigin, maxWidth float32) {
	t := ui.Current().Theme()
	open := func() { a.openChatImageLinkFrom(ref.dest, origin) }
	name := ref.alt
	if strings.TrimSpace(name) == "" {
		name = ref.dest
	}
	if src, w, h := a.chatImageBlockSource(ref.dest, origin); src != nil {
		width := min(maxWidth, 520)
		if width <= 0 {
			width = 520
		}
		height := float32(0)
		if w > 0 && h > 0 {
			height = width * h / w

			if height > 360 {
				height = 360
				width = 360 * w / h
			}
		}
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Start)).Children(func() {
			b := ui.Box().Label("chat image "+name).Tooltip(name).
				Style(s.Width(width), s.NoShrink(true), s.Radius(jui.RadiusSM), s.Overflow(s.Clip), s.Hover(s.Opacity(.92)))
			if height > 0 {
				b.Style(s.Height(height))
			}
			b.OnClick(open)
			b.Children(func() {
				ui.Image(func() ui.ImageSource { return src }).Fit(ui.Contain).
					Style(s.Width(width), s.Height(s.Fill), s.Radius(jui.RadiusSM))
			})
		})
		return
	}

	b := ui.Box().Label("chat image "+name).Tooltip(name).
		Style(s.AlignSelf(s.Start), s.Padding(jui.Space8, jui.Space8), s.Radius(jui.RadiusSM), s.Background(t.SurfaceHover), s.Hover(s.Background(t.SurfacePressed)))
	b.OnClick(open)
	b.Children(func() {
		ui.Row().Style(s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
			ui.Icon(jui.IconImage).Style(s.FontSize(12), s.TextColor(t.TextMuted))
			ui.Text(name).Style(s.FontSize(textSize(textBody, -1)), s.TextColor(t.TextMuted), s.SingleLine(true))
		})
	})
}

func (a *App) chatImageBlockSource(dest string, origin chatFileOrigin) (ui.ImageSource, float32, float32) {
	if origin.Err != "" || isRemoteFilesTarget(origin.Target) {
		return nil, 0, 0
	}
	dirs, remote := a.chatImageDirs()
	if remote {
		return nil, 0, 0
	}
	path, size, mod, data, err := readChatImageRaw(dest, dirs)
	if err != nil || len(data) == 0 {
		return nil, 0, 0
	}
	key := imageLinkCacheKey("", path)
	if e, ok := a.chatImageCache[key]; ok && e.src != nil && e.modTime.Equal(mod) && e.size == size {
		w, h := pictureSize(e.src)
		return e.src, w, h
	}
	entry := decodeChatImageData(data, size, mod)
	if entry.err != nil || entry.src == nil {
		return nil, 0, 0
	}
	entry.path = path
	entry.checkedAt = time.Now()
	a.putChatImageCache(key, entry)
	w, h := pictureSize(entry.src)
	return entry.src, w, h
}

func pictureSize(src ui.ImageSource) (float32, float32) {
	switch pic := src.(type) {
	case *ui.Bitmap:
		w, h := pic.Size()
		return float32(w), float32(h)
	case *ui.SVG:
		return pic.Size()
	}
	return 0, 0
}
