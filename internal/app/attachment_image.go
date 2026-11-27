package app

import (
	"bytes"
	"encoding/binary"
	"image"
	_ "image/gif"
	"image/jpeg"
	"image/png"

	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/math/f64"
	_ "golang.org/x/image/webp"
)

const attachmentMaxEdge = 1568

// normalizeAttachmentImage writes a fresh image from pixels so no source
// metadata survives into the chat blob or model request.
func normalizeAttachmentImage(raw []byte) (data []byte, mime string, err error) {
	if len(raw) > maxImageBytes {
		return nil, "", errImageLarge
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

	// Keep screenshots and transparency lossless. Go's GIF decoder gives
	// us the first frame, the same frame desktop chat has always displayed.
	lossless := format == "png" || format == "gif"
	if format == "webp" {
		opaque, ok := src.(interface{ Opaque() bool })
		lossless = !ok || !opaque.Opaque()
	}
	orientation := 1
	if format == "jpeg" {
		orientation = attachmentJPEGOrientation(raw)
	}
	for edge := attachmentMaxEdge; ; edge = max(1, edge*3/4) {
		picture := fitAttachmentImage(src, edge)
		var output bytes.Buffer
		if lossless {
			mime = "image/png"
			err = png.Encode(&output, picture)
		} else {
			mime = "image/jpeg"
			err = jpeg.Encode(&output, orientAttachmentImage(picture, orientation), &jpeg.Options{Quality: 82})
		}
		if err != nil {
			return nil, "", err
		}
		if output.Len() <= maxImageBytes {
			return output.Bytes(), mime, nil
		}
		if edge == 1 {
			return nil, "", errImageLarge
		}
	}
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
