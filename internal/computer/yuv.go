package computer

import "math"

// valid reports whether the frame's planes hold its W×H picture. The luma
// plane has H rows of W bytes at YStride, and the chroma plane rows of two
// bytes a sample, a half-sized sample grid.
func (f Frame) valid() bool {
	if f.W <= 0 || f.H <= 0 || f.YStride < f.W || f.UVStride <= 0 || f.UVStride%2 != 0 {
		return false
	}
	cw, ch := (f.W+1)/2, (f.H+1)/2
	if f.UVStride < 2*cw {
		return false
	}
	yNeed := int64(f.YStride)*int64(f.H-1) + int64(f.W)
	uvNeed := int64(f.UVStride)*int64(ch-1) + int64(2*cw)
	return int64(len(f.Y)) >= yNeed && int64(len(f.UV)) >= uvNeed
}

// RGBA converts the frame to tightly packed, premultiplied RGBA, as the GPU
// shows it: BT.709 coefficients in video range, with each pixel's chroma
// bilinear between the samples around it. It returns nil when the planes do
// not hold the picture.
func (f Frame) RGBA() []byte {
	if !f.valid() {
		return nil
	}
	w, h := f.W, f.H
	cw, ch := (w+1)/2, (h+1)/2
	pix := make([]byte, 4*w*h)
	chroma := func(x, y, k int) float32 {
		x, y = min(max(x, 0), cw-1), min(max(y, 0), ch-1)
		return float32(f.UV[y*f.UVStride+2*x+k]) / 255
	}
	for y := range h {
		// The chroma sample's center is at (2i+1)/2 in luma pixels.
		fy := (float32(y)+0.5)/2 - 0.5
		y0 := int(math.Floor(float64(fy)))
		ty := fy - float32(y0)
		for x := range w {
			fx := (float32(x)+0.5)/2 - 0.5
			x0 := int(math.Floor(float64(fx)))
			tx := fx - float32(x0)
			var c [2]float32
			for k := range 2 {
				a := chroma(x0, y0, k)*(1-tx) + chroma(x0+1, y0, k)*tx
				b := chroma(x0, y0+1, k)*(1-tx) + chroma(x0+1, y0+1, k)*tx
				c[k] = a*(1-ty) + b*ty
			}
			r, g, b := yuvToRGB(float32(f.Y[y*f.YStride+x])/255, c[0], c[1])
			o := pix[4*(w*y+x):]
			o[0], o[1], o[2], o[3] = r, g, b, 255
		}
	}
	return pix
}

// Scaled returns the frame resized to width×height by averaging the source
// pixels of each destination pixel (a box filter). It never upscales: a
// target larger than the captured picture is clamped to the picture's own
// size. Both sides are then rounded down to even numbers, which keeps the
// result a valid 420v picture, so an odd source side loses one pixel; the
// minimum is 2×2. A frame whose planes are invalid yields a zero Frame.
func (f Frame) Scaled(width, height int) Frame {
	if !f.valid() {
		return Frame{}
	}
	width, height = min(width, f.W), min(height, f.H)
	width &^= 1
	height &^= 1
	if width < 2 {
		width = min(2, f.W)
	}
	if height < 2 {
		height = min(2, f.H)
	}
	if width == f.W && height == f.H {
		return f
	}

	y := make([]byte, width*height)
	for dy := range height {
		sy0 := dy * f.H / height
		sy1 := (dy + 1) * f.H / height
		if sy1 <= sy0 {
			sy1 = sy0 + 1
		}
		for dx := range width {
			sx0 := dx * f.W / width
			sx1 := (dx + 1) * f.W / width
			if sx1 <= sx0 {
				sx1 = sx0 + 1
			}
			sum := 0
			for sy := sy0; sy < sy1; sy++ {
				row := f.Y[sy*f.YStride:]
				for sx := sx0; sx < sx1; sx++ {
					sum += int(row[sx])
				}
			}
			count := (sy1 - sy0) * (sx1 - sx0)
			y[dy*width+dx] = byte((sum + count/2) / count)
		}
	}

	// Chroma is a half-sized sample grid, so its target is half-sized too.
	srcCW, srcCH := (f.W+1)/2, (f.H+1)/2
	dstCW, dstCH := (width+1)/2, (height+1)/2
	uv := make([]byte, 2*dstCW*dstCH)
	for dy := range dstCH {
		sy0 := dy * srcCH / dstCH
		sy1 := (dy + 1) * srcCH / dstCH
		if sy1 <= sy0 {
			sy1 = sy0 + 1
		}
		for dx := range dstCW {
			sx0 := dx * srcCW / dstCW
			sx1 := (dx + 1) * srcCW / dstCW
			if sx1 <= sx0 {
				sx1 = sx0 + 1
			}
			var sumCb, sumCr, count int
			for sy := sy0; sy < sy1; sy++ {
				row := f.UV[sy*f.UVStride:]
				for sx := sx0; sx < sx1; sx++ {
					sumCb += int(row[2*sx])
					sumCr += int(row[2*sx+1])
					count++
				}
			}
			o := 2 * (dy*dstCW + dx)
			uv[o] = byte((sumCb + count/2) / count)
			uv[o+1] = byte((sumCr + count/2) / count)
		}
	}
	return Frame{
		Y: y, UV: uv, YStride: width, UVStride: 2 * dstCW,
		W: width, H: height, Seq: f.Seq,
	}
}

// yuvToRGB converts one pixel's samples, 0 to 1, to RGB, 0 to 255, with
// BT.709 coefficients and video-range scaling.
func yuvToRGB(y, cb, cr float32) (byte, byte, byte) {
	y = (y - 16.0/255) * (255.0 / 219)
	cb = (cb - 128.0/255) * (255.0 / 224)
	cr = (cr - 128.0/255) * (255.0 / 224)
	kr, kb := float32(0.2126), float32(0.0722)
	r := y + 2*(1-kr)*cr
	b := y + 2*(1-kb)*cb
	g := (y - kr*r - kb*b) / (1 - kr - kb)
	return yuv8(r), yuv8(g), yuv8(b)
}

func yuv8(v float32) byte {
	return byte(min(max(v, 0), 1)*255 + 0.5)
}
