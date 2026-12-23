package app

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/draw"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"sync"

	moegowebp "github.com/MoeForge/moego/webp"
	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/math/f64"
	_ "golang.org/x/image/webp"
)

const (
	// attachmentMaxEdge keeps high-DPI screenshots detailed enough for the
	// model to read their text instead of collapsing them to thumbnail size.
	attachmentMaxEdge = 3072
	// attachmentPreferredMinEdge is the resolution floor ordinary screenshots
	// stay above while JPEG quality absorbs the byte budget.
	attachmentPreferredMinEdge = 2048
	// attachmentFallbackMinEdge is the last-resort long edge for unusually
	// detailed pictures, still above the old 1568px attachment cap.
	attachmentFallbackMinEdge = 1568

	attachmentJPEGQuality            = 82
	attachmentReadableMinJPEGQuality = 60
	attachmentLowJPEGQuality         = 45
	attachmentJPEGQualityStep        = 8
)

// normalizeAttachmentImage writes a fresh image from pixels so no source
// metadata survives into the chat blob or model request, and fits the encoded
// bytes into maxBytes. Pictures first try lossless WebP (moego): screenshots
// and flat graphics fit pixel-perfect at the largest preferred edge, and
// transparent pictures keep their alpha losslessly down the whole edge plan.
// Anything lossless cannot fit (typically photos) falls back to JPEG: the
// long edge stays within 2048..3072 where the source allows, quality drops
// to 60 before dimensions shrink, and only a picture that still cannot fit
// trades below 2048 down to the 1568 fallback floor (with quality down to
// 45). Transparency that no lossless size can keep is flattened onto white
// and follows the same JPEG path.
func normalizeAttachmentImage(raw []byte, maxBytes int) (data []byte, mime string, err error) {
	if len(raw) > maxImageBytes {
		return nil, "", errImageLarge
	}
	if maxBytes <= 0 {
		return nil, "", errImagesFull
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return nil, "", err
	}
	switch format {
	case "png", "jpeg", "webp", "gif":
	default:
		return nil, "", errImageType
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > maxImagePixels {
		return nil, "", errImagePixels
	}
	src, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, "", err
	}

	opaque := true
	if o, ok := src.(interface{ Opaque() bool }); ok {
		opaque = o.Opaque()
	}
	orientation := 1
	if format == "jpeg" {
		orientation = attachmentJPEGOrientation(raw)
	}
	preferred, fallback := attachmentEdgePlan(max(src.Bounds().Dx(), src.Bounds().Dy()))
	if !opaque && (format == "png" || format == "gif" || format == "webp") {
		// Alpha is worth resolution: walk the whole edge plan losslessly
		// before giving it up.
		edges := make([]int, 0, len(preferred)+len(fallback))
		edges = append(edges, preferred...)
		edges = append(edges, fallback...)
		for _, edge := range edges {
			oriented := orientAttachmentImage(fitAttachmentImage(src, edge), orientation)
			data, ok, err := encodeAttachmentLosslessWebP(oriented, maxBytes)
			if err != nil {
				return nil, "", err
			}
			if ok {
				return data, "image/webp", nil
			}
		}
		// Transparency cannot survive a byte budget that even the smallest
		// lossless size exceeds: put the picture on white for the readable
		// JPEG path.
		src = flattenAttachmentImage(src)
	} else {
		// One lossless attempt at the largest preferred edge. Screenshots
		// fit pixel-perfect here; photos fall through to the JPEG ladder.
		first := orientAttachmentImage(fitAttachmentImage(src, preferred[0]), orientation)
		data, ok, err := encodeAttachmentLosslessWebP(first, maxBytes)
		if err != nil {
			return nil, "", err
		}
		if ok {
			return data, "image/webp", nil
		}
	}
	// Pass 1: keep the long edge in 2048..3072 while quality is at least 60.
	for _, edge := range preferred {
		oriented := orientAttachmentImage(fitAttachmentImage(src, edge), orientation)
		data, ok, err := encodeAttachmentJPEG(oriented, maxBytes, attachmentJPEGQuality, attachmentReadableMinJPEGQuality)
		if err != nil {
			return nil, "", err
		}
		if ok {
			return data, "image/jpeg", nil
		}
	}
	// Pass 2: keep the same resolution but spend the remaining quality range
	// before giving up any pixels.
	for _, edge := range preferred {
		oriented := orientAttachmentImage(fitAttachmentImage(src, edge), orientation)
		data, ok, err := encodeAttachmentJPEG(oriented, maxBytes, attachmentReadableMinJPEGQuality-1, attachmentLowJPEGQuality)
		if err != nil {
			return nil, "", err
		}
		if ok {
			return data, "image/jpeg", nil
		}
	}
	// Pass 3: only a highly detailed picture under a very small share falls
	// here, trading resolution down to 1568 at usable quality.
	for _, edge := range fallback {
		oriented := orientAttachmentImage(fitAttachmentImage(src, edge), orientation)
		data, ok, err := encodeAttachmentJPEG(oriented, maxBytes, attachmentJPEGQuality, attachmentLowJPEGQuality)
		if err != nil {
			return nil, "", err
		}
		if ok {
			return data, "image/jpeg", nil
		}
	}
	return nil, "", errImagesFull
}

// attachmentEdgePlan lists the long edges to try, largest first. Sources
// smaller than a floor are never enlarged.
func attachmentEdgePlan(long int) (preferred, fallback []int) {
	start := min(long, attachmentMaxEdge)
	preferredFloor := min(long, attachmentPreferredMinEdge)
	for edge := start; ; {
		preferred = append(preferred, edge)
		if edge <= preferredFloor {
			break
		}
		next := max(preferredFloor, edge*3/4)
		if next >= edge {
			break
		}
		edge = next
	}
	fallbackFloor := min(long, attachmentFallbackMinEdge)
	if preferredFloor > fallbackFloor {
		from := max(fallbackFloor, preferredFloor*3/4)
		if from >= preferredFloor {
			from = fallbackFloor
		}
		for edge := from; ; {
			fallback = append(fallback, edge)
			if edge <= fallbackFloor {
				break
			}
			next := max(fallbackFloor, edge*3/4)
			if next >= edge {
				break
			}
			edge = next
		}
	}
	return preferred, fallback
}

func encodeAttachmentJPEG(picture image.Image, maxBytes, fromQuality, minQuality int) ([]byte, bool, error) {
	for quality := fromQuality; ; quality = max(minQuality, quality-attachmentJPEGQualityStep) {
		var output bytes.Buffer
		if err := jpeg.Encode(&output, picture, &jpeg.Options{Quality: quality}); err != nil {
			return nil, false, err
		}
		if output.Len() <= maxBytes {
			return output.Bytes(), true, nil
		}
		if quality <= minQuality {
			return nil, false, nil
		}
	}
}

// attachmentWebPBufferPool reuses moego encoder buffers across encodes;
// a cold lossless encode of a large picture allocates heavily, and this
// process prepares many attachments over its lifetime.
var attachmentWebPBufferPool = sync.Pool{
	New: func() any { return new(moegowebp.EncoderBuffer) },
}

type attachmentWebPPool struct{}

func (attachmentWebPPool) Get() *moegowebp.EncoderBuffer {
	return attachmentWebPBufferPool.Get().(*moegowebp.EncoderBuffer)
}

func (attachmentWebPPool) Put(buf *moegowebp.EncoderBuffer) {
	attachmentWebPBufferPool.Put(buf)
}

// encodeAttachmentLosslessWebP encodes picture as lossless WebP via moego.
// ok is false when the encoded bytes exceed maxBytes. WebP stores 8 bits
// per channel, matching the JPEG fallback's depth.
func encodeAttachmentLosslessWebP(picture image.Image, maxBytes int) ([]byte, bool, error) {
	var output bytes.Buffer
	enc := &moegowebp.Encoder{
		CompressionLevel: moegowebp.DefaultCompression,
		BufferPool:       attachmentWebPPool{},
	}
	if err := enc.Encode(&output, picture); err != nil {
		return nil, false, err
	}
	if output.Len() > maxBytes {
		return nil, false, nil
	}
	return output.Bytes(), true, nil
}

// flattenAttachmentImage composites transparent pixels onto white so a last
// resort JPEG does not turn them black.
func flattenAttachmentImage(src image.Image) image.Image {
	b := src.Bounds()
	dst := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(dst, dst.Bounds(), image.White, image.Point{}, draw.Src)
	draw.Draw(dst, dst.Bounds(), src, b.Min, draw.Over)
	return dst
}

func fitAttachmentImage(src image.Image, edge int) image.Image {
	size := src.Bounds().Size()
	long := max(size.X, size.Y)
	if long <= edge {
		return src
	}
	width := max(1, (size.X*edge+long/2)/long)
	height := max(1, (size.Y*edge+long/2)/long)
	dst := image.NewNRGBA(image.Rect(0, 0, width, height))
	xdraw.BiLinear.Scale(dst, dst.Bounds(), src, src.Bounds(), xdraw.Src, nil)
	return dst
}

// attachmentJPEGOrientation reads only the first IFD's orientation tag.
// Everything else in the source segments is discarded by the encoder.
func attachmentJPEGOrientation(raw []byte) int {
	for offset := 2; offset+4 <= len(raw) && raw[offset] == 0xff; {
		marker := raw[offset+1]
		if marker == 0xff {
			offset++
			continue
		}
		if marker == 0xda || marker == 0xd9 {
			break
		}
		size := int(binary.BigEndian.Uint16(raw[offset+2:]))
		end := offset + 2 + size
		if size < 2 || end > len(raw) {
			break
		}
		part := raw[offset+4 : end]
		if marker == 0xe1 && bytes.HasPrefix(part, []byte("Exif\x00\x00")) {
			return attachmentTIFFOrientation(part[6:])
		}
		offset = end
	}
	return 1
}

func attachmentTIFFOrientation(tiff []byte) int {
	if len(tiff) < 8 {
		return 1
	}
	var order binary.ByteOrder
	switch string(tiff[:2]) {
	case "II":
		order = binary.LittleEndian
	case "MM":
		order = binary.BigEndian
	default:
		return 1
	}
	if order.Uint16(tiff[2:]) != 42 {
		return 1
	}
	offset := order.Uint32(tiff[4:])
	if offset < 8 || uint64(offset)+2 > uint64(len(tiff)) {
		return 1
	}
	ifd := tiff[offset:]
	count := int(order.Uint16(ifd))
	for entries := ifd[2:]; count > 0 && len(entries) >= 12; entries, count = entries[12:], count-1 {
		if order.Uint16(entries) == 0x0112 && order.Uint16(entries[2:]) == 3 && order.Uint32(entries[4:]) == 1 {
			if orientation := int(order.Uint16(entries[8:])); orientation >= 1 && orientation <= 8 {
				return orientation
			}
		}
	}
	return 1
}

func orientAttachmentImage(src image.Image, orientation int) image.Image {
	if orientation == 1 {
		return src
	}
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	// Matrices map source pixels to their upright destination positions.
	transforms := [...]f64.Aff3{
		2: {-1, 0, float64(w), 0, 1, 0},
		3: {-1, 0, float64(w), 0, -1, float64(h)},
		4: {1, 0, 0, 0, -1, float64(h)},
		5: {0, 1, 0, 1, 0, 0},
		6: {0, -1, float64(h), 1, 0, 0},
		7: {0, -1, float64(h), -1, 0, float64(w)},
		8: {0, 1, 0, -1, 0, float64(w)},
	}
	if orientation >= 5 {
		w, h = h, w
	}
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	xdraw.NearestNeighbor.Transform(dst, transforms[orientation], src, src.Bounds(), xdraw.Src, nil)
	return dst
}
