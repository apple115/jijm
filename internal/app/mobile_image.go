package app

import (
	"bytes"
	"image"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
	"math"
	"os"
	"time"

	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"

	"jijm/internal/remote"
)

const (
	// remoteImageCaptureTimeout bounds the wait for the UI thread to hand
	// back one chat row. The file read and any re-encode happen after it,
	// on the server goroutine.
	remoteImageCaptureTimeout = 5 * time.Second
	// chatImageMaxEdge is the longest side of a re-encoded picture. A
	// retina screenshot stays legible on a phone at this size.
	chatImageMaxEdge = 1600
	// chatImageQuality is the first JPEG quality tried, and the step each
	// retry drops by until the payload fits remote.MaxChatImageBytes. If
	// the floor still does not fit, the dimensions shrink instead.
	chatImageQuality     = 82
	chatImageQualityStep = 10
	chatImageMinQuality  = 30
	// chatImageMinEdge stops the dimension shrink loop. A JPEG this small
	// cannot reach the byte cap, so every path terminates.
	chatImageMinEdge = 64
)

// chatImageLookup is what the UI thread hands back for one chat.image
// request: a person's selected attachment, or everything needed to resolve
// an assistant row's Markdown pictures off the UI thread.
type chatImageLookup struct {
	kind   ChatKind
	image  ChatImage
	text   string
	origin chatFileOrigin
	err    error
}

// ChatImage returns one picture named by a ChatItem.Images ref. The chat
// and item lookup runs on the UI thread, like remoteGitTarget; the file
// read and re-encode run on the calling (server) goroutine.
func (a *App) ChatImage(chatID, itemID string, index int) (remote.ChatImageResult, error) {
	lookup, err := a.remoteChatImageLookup(chatID, itemID, index)
	if err != nil {
		return remote.ChatImageResult{}, err
	}
	if lookup.kind == ChatUser {
		img := lookup.image
		if len(img.Data) == 0 {
			// A row restored from the document carries only the content
			// address; the bytes come from the host's blob store.
			if img.BlobID == "" || a.localDocs == nil {
				return remote.ChatImageResult{}, remote.ErrUnknownImage
			}
			data, err := a.localDocs.Blob(img.BlobID)
			if err != nil {
				return remote.ChatImageResult{}, remote.ErrUnknownImage
			}
			img.Data = data
		}
		return normalizeChatImage(img.Data)
	}
	return a.assistantChatImage(lookup, index)
}

// remoteChatImageLookup posts the chat/item lookup to the UI thread and
// waits for it. The App's chats are UI-thread only, so every read of them
// is captured there before the slow work starts.
func (a *App) remoteChatImageLookup(chatID, itemID string, index int) (chatImageLookup, error) {
	ch := make(chan chatImageLookup, 1)
	a.submit(func() {
		c := a.chatByID(chatID)
		if c == nil {
			ch <- chatImageLookup{err: remote.ErrUnknownChat}
			return
		}
		var found *ChatItem
		for i := range c.items {
			// The phone names a row by the id it received on the wire, which
			// is the document id (remoteChatItem). A live row keeps a local id
			// (msg:12) and a replayed row is "doc:<id>", so both of those must
			// also match on DocID.
			if c.items[i].ID == itemID ||
				(c.items[i].DocID != "" && c.items[i].DocID == itemID) {
				found = &c.items[i]
				break
			}
		}
		if found == nil {
			ch <- chatImageLookup{err: remote.ErrUnknownImage}
			return
		}
		item := *found
		switch item.Kind {
		case ChatUser:
			if index < 0 || index >= len(item.Images) {
				ch <- chatImageLookup{err: remote.ErrUnknownImage}
				return
			}
			img := item.Images[index]
			if (len(img.Data) == 0 && img.BlobID == "") || img.MediaType == "" {
				ch <- chatImageLookup{err: remote.ErrUnknownImage}
				return
			}
			ch <- chatImageLookup{kind: ChatUser, image: img}
		case ChatAssistant:
			ch <- chatImageLookup{
				kind:   ChatAssistant,
				text:   item.Text,
				origin: a.messageFileOrigin(item),
			}
		default:
			ch <- chatImageLookup{err: remote.ErrUnknownImage}
		}
	})
	select {
	case lookup := <-ch:
		return lookup, lookup.err
	case <-time.After(remoteImageCaptureTimeout):
		return chatImageLookup{}, remote.ErrNotReady
	}
}

// assistantChatImage re-derives an assistant row's Markdown destinations
// and reads the requested one. The origin keeps a remote project's paths
// from ever being interpreted on this machine.
func (a *App) assistantChatImage(lookup chatImageLookup, index int) (remote.ChatImageResult, error) {
	origin := lookup.origin
	if origin.err != "" || origin.target.on != "" {
		return remote.ChatImageResult{}, remote.ErrUnsupported
	}
	dests := markdownImageDest(lookup.text)
	if index < 0 || index >= len(dests) {
		return remote.ChatImageResult{}, remote.ErrUnknownImage
	}
	path, ok := resolveChatImagePath(dests[index], []string{origin.target.root})
	if !ok {
		return remote.ChatImageResult{}, remote.ErrUnknownImage
	}
	if _, ok := imageMime(path); !ok {
		return remote.ChatImageResult{}, remote.ErrUnknownImage
	}
	file, err := os.Open(path)
	if err != nil {
		return remote.ChatImageResult{}, remote.ErrUnsupported
	}
	defer file.Close()
	// The file may grow after the projection's stat; the read itself is
	// capped so a changing file cannot exhaust memory.
	data, err := io.ReadAll(io.LimitReader(file, maxImageBytes+1))
	if err != nil || len(data) > maxImageBytes {
		return remote.ChatImageResult{}, remote.ErrUnsupported
	}
	return normalizeChatImage(data)
}

// normalizeChatImage keeps a small supported picture byte-for-byte and
// re-encodes anything else as JPEG no larger than MaxChatImageBytes. The
// format comes from the bytes, not the extension, so a renamed file still
// reports what it really is.
func normalizeChatImage(raw []byte) (remote.ChatImageResult, error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return remote.ChatImageResult{}, remote.ErrUnsupported
	}
	actual, ok := chatImageMediaType(format)
	if !ok || cfg.Width <= 0 || cfg.Height <= 0 {
		return remote.ChatImageResult{}, remote.ErrUnsupported
	}
	// The compressed size is bounded already, but a small PNG can decode
	// to an enormous bitmap. Refuse that before the phone allocates it,
	// matching the desktop's own limit.
	if int64(cfg.Width)*int64(cfg.Height) > maxImagePixels {
		return remote.ChatImageResult{}, remote.ErrUnsupported
	}
	if len(raw) <= remote.MaxChatImageBytes {
		return remote.ChatImageResult{
			MediaType: actual,
			Width:     cfg.Width,
			Height:    cfg.Height,
			Data:      raw,
		}, nil
	}
	src, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return remote.ChatImageResult{}, remote.ErrUnsupported
	}
	// An animated GIF or WebP reaches this path only when re-encoding is
	// required; image.Decode returns its first frame, so the JPEG carries
	// that frame. A small animation passes through unchanged above.
	w, h := fitChatImageEdge(src.Bounds().Dx(), src.Bounds().Dy(), chatImageMaxEdge)
	scaled := scaleChatImage(src, w, h)
	quality := chatImageQuality
	for {
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, scaled, &jpeg.Options{Quality: quality}); err != nil {
			return remote.ChatImageResult{}, remote.ErrUnsupported
		}
		if buf.Len() <= remote.MaxChatImageBytes {
			return remote.ChatImageResult{
				MediaType: "image/jpeg",
				Width:     w,
				Height:    h,
				Data:      buf.Bytes(),
			}, nil
		}
		if quality > chatImageMinQuality {
			quality -= chatImageQualityStep
			if quality < chatImageMinQuality {
				quality = chatImageMinQuality
			}
			continue
		}
		if w <= chatImageMinEdge || h <= chatImageMinEdge {
			// A JPEG this small cannot reach the cap; returning it keeps a
			// degenerate encoder from looping forever.
			return remote.ChatImageResult{
				MediaType: "image/jpeg",
				Width:     w,
				Height:    h,
				Data:      buf.Bytes(),
			}, nil
		}
		w = maxInt(1, w*3/4)
		h = maxInt(1, h*3/4)
		scaled = scaleChatImage(src, w, h)
		quality = chatImageQuality
	}
}

// chatImageMediaType maps the registered decoder's format name onto one of
// the four media types the protocol supports.
func chatImageMediaType(format string) (string, bool) {
	switch format {
	case "png":
		return "image/png", true
	case "jpeg":
		return "image/jpeg", true
	case "gif":
		return "image/gif", true
	case "webp":
		return "image/webp", true
	}
	return "", false
}

// fitChatImageEdge shrinks a picture so its long edge is at most edge. A
// smaller picture keeps its size, so the aspect ratio never changes.
func fitChatImageEdge(w, h, edge int) (int, int) {
	if w <= 0 || h <= 0 || (w <= edge && h <= edge) {
		return w, h
	}
	if w >= h {
		return edge, maxInt(1, int(math.Round(float64(h)*float64(edge)/float64(w))))
	}
	return maxInt(1, int(math.Round(float64(w)*float64(edge)/float64(h)))), edge
}

// scaleChatImage draws src at the requested size. An already-sized picture
// is returned as is, so the JPEG encoder skips an unnecessary copy.
func scaleChatImage(src image.Image, w, h int) image.Image {
	if src.Bounds().Dx() == w && src.Bounds().Dy() == h {
		return src
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, src.Bounds(), xdraw.Src, nil)
	return dst
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
