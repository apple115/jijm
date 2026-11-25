package mobilehost

import (
	"bytes"
	"image"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
	"math"
	"os"

	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"

	"jijm/internal/core"
	"jijm/internal/fsutil"
	"jijm/internal/remote"
)

const (
	chatImageMaxEdge     = 1600
	chatImageQuality     = 82
	chatImageQualityStep = 10
	chatImageMinQuality  = 30
	chatImageMinEdge     = 64
)

type ImageRequest struct {
	kind   core.ChatKind
	image  core.ChatImage
	text   string
	origin core.ChatFileOrigin
	index  int
}

func CaptureImage(items []core.ChatItem, itemID string, index int, origin func(core.ChatItem) core.ChatFileOrigin) (ImageRequest, error) {
	for _, item := range items {
		if item.ID != itemID && (item.DocID == "" || item.DocID != itemID) {
			continue
		}
		switch item.Kind {
		case core.ChatUser:
			if index >= 0 && index < len(item.Images) {
				img := item.Images[index]
				if (len(img.Data) > 0 || img.BlobID != "") && img.MediaType != "" {
					return ImageRequest{kind: item.Kind, image: img}, nil
				}
			}
		case core.ChatAssistant:
			return ImageRequest{kind: item.Kind, text: item.Text, origin: origin(item), index: index}, nil
		}
		break
	}
	return ImageRequest{}, remote.ErrUnknownImage
}

func (r ImageRequest) Load(blob func(string) ([]byte, error)) (remote.ChatImageResult, error) {
	if r.kind == core.ChatAssistant {
		return r.loadAssistant()
	}
	data := r.image.Data
	if len(data) == 0 {
		if r.image.BlobID == "" || blob == nil {
			return remote.ChatImageResult{}, remote.ErrUnknownImage
		}
		var err error
		data, err = blob(r.image.BlobID)
		if err != nil {
			return remote.ChatImageResult{}, remote.ErrUnknownImage
		}
	}
	return normalizeChatImage(data)
}

func (r ImageRequest) loadAssistant() (remote.ChatImageResult, error) {
	origin := r.origin
	if origin.Err != "" || origin.Target.On != "" {
		return remote.ChatImageResult{}, remote.ErrUnsupported
	}
	dests := core.MarkdownImageDestinations(r.text)
	if r.index < 0 || r.index >= len(dests) {
		return remote.ChatImageResult{}, remote.ErrUnknownImage
	}
	path, ok := fsutil.ResolveImagePath(dests[r.index], []string{origin.Target.Root})
	if !ok {
		return remote.ChatImageResult{}, remote.ErrUnknownImage
	}
	if _, ok := core.ImageMIME(path); !ok {
		return remote.ChatImageResult{}, remote.ErrUnknownImage
	}
	file, err := os.Open(path)
	if err != nil {
		return remote.ChatImageResult{}, remote.ErrUnsupported
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, core.MaxImageBytes+1))
	if err != nil || len(data) > core.MaxImageBytes {
		return remote.ChatImageResult{}, remote.ErrUnsupported
	}
	return normalizeChatImage(data)
}

func normalizeChatImage(raw []byte) (remote.ChatImageResult, error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return remote.ChatImageResult{}, remote.ErrUnsupported
	}
	actual, ok := chatImageMediaType(format)
	if !ok || cfg.Width <= 0 || cfg.Height <= 0 {
		return remote.ChatImageResult{}, remote.ErrUnsupported
	}
	if int64(cfg.Width)*int64(cfg.Height) > core.MaxImagePixels {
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
			return remote.ChatImageResult{
				MediaType: "image/jpeg",
				Width:     w,
				Height:    h,
				Data:      buf.Bytes(),
			}, nil
		}
		w = max(1, w*3/4)
		h = max(1, h*3/4)
		scaled = scaleChatImage(src, w, h)
		quality = chatImageQuality
	}
}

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

func fitChatImageEdge(w, h, edge int) (int, int) {
	if w <= 0 || h <= 0 || (w <= edge && h <= edge) {
		return w, h
	}
	if w >= h {
		return edge, max(1, int(math.Round(float64(h)*float64(edge)/float64(w))))
	}
	return max(1, int(math.Round(float64(w)*float64(edge)/float64(h)))), edge
}

func scaleChatImage(src image.Image, w, h int) image.Image {
	if src.Bounds().Dx() == w && src.Bounds().Dy() == h {
		return src
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, src.Bounds(), xdraw.Src, nil)
	return dst
}
