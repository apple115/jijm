package host

import (
	"bytes"
	"errors"
	"image"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"math"

	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"

	"jijm/internal/core"
)

const (
	wireImageMaxEdge     = 1600
	wireImageQuality     = 82
	wireImageQualityStep = 10
	wireImageMinQuality  = 30
	wireImageMinEdge     = 64
)

var errWireImageUnsupported = errors.New("unsupported wire image")

// NormalizeWireImage validates and, if larger than maxBytes, downscales and
// re-encodes an image into a JPEG that fits within maxBytes.
func NormalizeWireImage(raw []byte, maxBytes int) (mediaType string, width, height int, data []byte, err error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return "", 0, 0, nil, errWireImageUnsupported
	}
	actual, ok := wireImageMediaType(format)
	if !ok || cfg.Width <= 0 || cfg.Height <= 0 {
		return "", 0, 0, nil, errWireImageUnsupported
	}
	if int64(cfg.Width)*int64(cfg.Height) > core.MaxImagePixels {
		return "", 0, 0, nil, errWireImageUnsupported
	}
	if len(raw) <= maxBytes {
		return actual, cfg.Width, cfg.Height, raw, nil
	}
	src, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return "", 0, 0, nil, errWireImageUnsupported
	}
	w, h := fitWireImageEdge(src.Bounds().Dx(), src.Bounds().Dy(), wireImageMaxEdge)
	scaled := scaleWireImage(src, w, h)
	quality := wireImageQuality
	for {
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, scaled, &jpeg.Options{Quality: quality}); err != nil {
			return "", 0, 0, nil, errWireImageUnsupported
		}
		if buf.Len() <= maxBytes {
			return "image/jpeg", w, h, buf.Bytes(), nil
		}
		if quality > wireImageMinQuality {
			quality -= wireImageQualityStep
			if quality < wireImageMinQuality {
				quality = wireImageMinQuality
			}
			continue
		}
		if w <= wireImageMinEdge || h <= wireImageMinEdge {
			return "image/jpeg", w, h, buf.Bytes(), nil
		}
		w = max(1, w*3/4)
		h = max(1, h*3/4)
		scaled = scaleWireImage(src, w, h)
		quality = wireImageQuality
	}
}

func wireImageMediaType(format string) (string, bool) {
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

func fitWireImageEdge(w, h, edge int) (int, int) {
	if w <= 0 || h <= 0 || (w <= edge && h <= edge) {
		return w, h
	}
	if w >= h {
		return edge, max(1, int(math.Round(float64(h)*float64(edge)/float64(w))))
	}
	return max(1, int(math.Round(float64(w)*float64(edge)/float64(h)))), edge
}

func scaleWireImage(src image.Image, w, h int) image.Image {
	if src.Bounds().Dx() == w && src.Bounds().Dy() == h {
		return src
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	xdraw.BiLinear.Scale(dst, dst.Bounds(), src, src.Bounds(), xdraw.Src, nil)
	return dst
}
