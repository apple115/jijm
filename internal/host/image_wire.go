package host

import (
	"bytes"
	"errors"
	"image"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"math"
	"sync"

	moegowebp "github.com/MoeForge/moego/webp"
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
// re-encodes an image to fit within maxBytes: lossless WebP (moego) first,
// then the JPEG quality ladder.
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
	if data, ok, err := encodeWireLosslessWebP(scaled, maxBytes); err != nil {
		return "", 0, 0, nil, errWireImageUnsupported
	} else if ok {
		return "image/webp", w, h, data, nil
	}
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

// wireWebPBufferPool reuses moego encoder buffers across encodes; this
// process normalizes many images over its lifetime.
var wireWebPBufferPool = sync.Pool{
	New: func() any { return new(moegowebp.EncoderBuffer) },
}

type wireWebPPool struct{}

func (wireWebPPool) Get() *moegowebp.EncoderBuffer {
	return wireWebPBufferPool.Get().(*moegowebp.EncoderBuffer)
}

func (wireWebPPool) Put(buf *moegowebp.EncoderBuffer) {
	wireWebPBufferPool.Put(buf)
}

// encodeWireLosslessWebP encodes picture as lossless WebP via moego; ok is
// false when the encoded bytes exceed maxBytes.
func encodeWireLosslessWebP(picture image.Image, maxBytes int) ([]byte, bool, error) {
	var output bytes.Buffer
	enc := &moegowebp.Encoder{
		CompressionLevel: moegowebp.DefaultCompression,
		BufferPool:       wireWebPPool{},
	}
	if err := enc.Encode(&output, picture); err != nil {
		return nil, false, err
	}
	if output.Len() > maxBytes {
		return nil, false, nil
	}
	return output.Bytes(), true, nil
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
