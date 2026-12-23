package app

import (
	"regexp"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	jui "jijm/internal/ui"
)

// A reply or a document often carries a picture on a line of its own. The
// Markdown view draws those as plain pictures with no destination of their
// own, so a click had nothing to open. The app draws them instead: as wide as
// the column allows, and a click opens the app's own image preview — the same
// one a link to the file opens.

// chatImageParagraph matches a paragraph made of images alone. Each image
// keeps its description and its destination; a title in the destination's
// parentheses is dropped with it, as the Markdown parser does.
var chatImageParagraph = regexp.MustCompile(`(?m)^\s*(?:!\[([^\]]*)\]\(([^)\s]+)(?:\s+"[^"]*")?\)\s*)+$`)

var chatImageToken = regexp.MustCompile(`!\[([^\]]*)\]\(([^)\s]+)(?:\s+"[^"]*")?\)`)

// chatMarkdownChunk is one piece of a message: prose the Markdown view still
// draws, or pictures the app draws itself.
type chatMarkdownChunk struct {
	text   string
	images []chatImageRef
}

type chatImageRef struct {
	alt  string
	dest string
}

// splitChatImageParagraphs cuts a message at its picture-only paragraphs.
// A message without one comes back as a single prose chunk, so every other
// message takes the old path untouched.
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

// chatMarkdownChunks draws a message cut into prose and pictures: each prose
// piece keeps every option the whole message had, and each picture opens the
// app's preview.
func (a *App) chatMarkdownChunks(chunks []chatMarkdownChunk, origin chatFileOrigin, itemID string, anchor *ui.Signal[string], base *markdown.Options, streaming bool, proseMaxWidth float32, stripImages bool) {
	fontSize := textSize(textBody, 0)
	maxWidth := proseMaxWidth
	if maxWidth <= 0 {
		maxWidth = jui.ChatContentWidth
	}
	uiBase := 0
	ui.Column().Style(s.Width(s.Fill), s.Gap(fontSize*0.5)).Children(func() {
		for _, chunk := range chunks {
			if len(chunk.images) > 0 {
				if stripImages {
					// The message draws its own pictures below the text.
					continue
				}
				ui.Column().Style(s.Width(s.Fill), s.Gap(fontSize*0.4)).Children(func() {
					for _, ref := range chunk.images {
						a.chatImageBlock(ref, origin, maxWidth)
					}
				})
				continue
			}
			o := a.newChatMarkdownOptions(origin, itemID, 1)
			o.Theme.Font = base.Theme.Font
			o.Theme.FontSize = base.Theme.FontSize
			o.Theme.CodeSize = base.Theme.CodeSize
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
				renderChatMarkdownSegment(chunk.text, o, streaming)
			})
		}
	})
}

// chatImageBlock draws one picture: as wide as its column allows, keeping the
// picture's shape, and a click opens the preview. A remote chat, an unreadable
// file and a file that is not a picture fall back to one quiet row that still
// opens the preview, so the message is never a dead picture.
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
			// A tall picture gives way first: it never takes the whole column.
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

// chatImageBlockSource reads and decodes a local picture once, keeping it in
// the same cache the preview fills: opening the preview then costs nothing.
// A remote chat's picture is not read here; the preview owns that read.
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

// pictureSize is a decoded picture's pixel size, 0 when it has none.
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
