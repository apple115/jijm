package app

import (
	"math"

	"jijm/internal/screencast"
)

const castMaxZoom = 6.0

type castRect struct {
	X, Y, W, H float64
}

func (r castRect) isEmpty() bool {
	return r.W <= 0 || r.H <= 0
}

func (r castRect) intersect(stageW, stageH float64) castRect {
	x0 := max(0.0, r.X)
	y0 := max(0.0, r.Y)
	x1 := min(stageW, r.X+r.W)
	y1 := min(stageH, r.Y+r.H)
	if x1 <= x0 || y1 <= y0 {
		return castRect{}
	}
	return castRect{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
}

type castCamera struct {
	zoom    float64
	centerX float64
	centerY float64
}

func newCastCamera() castCamera {
	return castCamera{zoom: 1, centerX: 0.5, centerY: 0.5}
}

func (c *castCamera) reset() {
	*c = newCastCamera()
}

func (c *castCamera) image(aspect, stageW, stageH float64) castRect {
	if c.zoom <= 0 {
		c.zoom = 1
	}
	if aspect <= 0 || stageW <= 0 || stageH <= 0 {
		return castRect{}
	}
	w := min(stageW, stageH*aspect) * c.zoom
	h := w / aspect
	return castRect{
		X: castAxisOrigin(w, stageW, c.centerX),
		Y: castAxisOrigin(h, stageH, c.centerY),
		W: w,
		H: h,
	}
}

func castAxisOrigin(length, available, center float64) float64 {
	if length <= available {
		return (available - length) / 2
	}
	return min(0, max(available-length, available/2-center*length))
}

func (c *castCamera) clamp(aspect, stageW, stageH float64) {
	frame := c.image(aspect, stageW, stageH)
	if frame.isEmpty() {
		return
	}
	c.centerX = (stageW/2 - frame.X) / frame.W
	c.centerY = (stageH/2 - frame.Y) / frame.H
}

func (c *castCamera) pinch(scale, startX, startY, endX, endY, aspect, stageW, stageH float64) {
	before := c.image(aspect, stageW, stageH)
	if before.isEmpty() {
		return
	}
	x := clamp01((startX - before.X) / before.W)
	y := clamp01((startY - before.Y) / before.H)
	c.zoom = min(castMaxZoom, max(1, c.zoom*scale))
	if c.zoom <= 1 {
		c.reset()
		return
	}
	next := c.image(aspect, stageW, stageH)
	c.centerX = x + (stageW/2-endX)/next.W
	c.centerY = y + (stageH/2-endY)/next.H
	c.clamp(aspect, stageW, stageH)
}

func (c *castCamera) pan(dx, dy, aspect, stageW, stageH float64) {
	if c.zoom <= 1 {
		return
	}
	frame := c.image(aspect, stageW, stageH)
	if frame.isEmpty() {
		return
	}
	c.centerX -= dx / frame.W
	c.centerY -= dy / frame.H
	c.clamp(aspect, stageW, stageH)
}

func (c *castCamera) zoomTo(value, aspect, stageW, stageH float64) {
	if aspect <= 0 || stageW <= 0 || stageH <= 0 {
		return
	}
	c.zoom = min(castMaxZoom, max(1, value))
	if c.zoom <= 1 {
		c.reset()
		return
	}
	c.clamp(aspect, stageW, stageH)
}

func (c *castCamera) viewport(aspect, stageW, stageH, displayScale float64) screencast.Viewport {
	frame := c.image(aspect, stageW, stageH)
	visible := frame.intersect(stageW, stageH)
	if visible.isEmpty() {
		return screencast.Viewport{
			Region:     screencast.Region{X: 0, Y: 0, Width: 1, Height: 1},
			PixelsWide: 16,
			PixelsHigh: 16,
		}
	}
	x := (visible.X - frame.X) / frame.W
	y := (visible.Y - frame.Y) / frame.H
	w := visible.W / frame.W
	h := visible.H / frame.H
	left := max(0, math.Floor((x-w*0.12)*16)/16)
	top := max(0, math.Floor((y-h*0.12)*16)/16)
	right := min(1, math.Ceil((x+w*1.12)*16)/16)
	bottom := min(1, math.Ceil((y+h*1.12)*16)/16)
	if displayScale <= 0 {
		displayScale = 2
	}
	budget := func(pts float64) int {
		v := int(math.Ceil(pts*displayScale/64)) * 64
		if v < 16 {
			return 16
		}
		if v > 1920 {
			return 1920
		}
		return v
	}
	rw := right - left
	rh := bottom - top
	return screencast.Viewport{
		Region:     screencast.Region{X: left, Y: top, Width: rw, Height: rh},
		PixelsWide: budget(frame.W * rw),
		PixelsHigh: budget(frame.H * rh),
	}
}

func castPointerAcceleration(speed float64) float64 {
	normalized := clamp01((max(0, speed) - 40) / 900)
	return 1 + 2.6*math.Pow(normalized, 1.6)
}

func castDetachedDelta(dx, dy, padW, canvasW, picW, picH, sensitivity, speed float64) (float64, float64) {
	if padW <= 1 || canvasW <= 1 || picW <= 1 || picH <= 1 {
		return 0, 0
	}
	visual := sensitivity * canvasW * castPointerAcceleration(speed) / padW
	return dx * visual / picW, dy * visual / picH
}

func castRound8(v float64, minV, maxV int) int {
	n := (int(math.Round(v)) / 8) * 8
	if n < minV {
		return minV
	}
	if n > maxV {
		return maxV
	}
	return n
}

const (
	castPortraitStagePadX     = 16.0
	castPortraitStagePadTop   = 4.0
	castPortraitToolbarHeight = 42.0
	castPortraitToolbarRowH   = 38.0
	// Chrome between stage and trackpad. The removed second toolbar row's
	// space goes to the trackpad, so the stage keeps its original size.
	castPortraitChromeHeight = 84.0
	castPortraitTrackpadStep = 36.0
	castPortraitTrackpadMinH = 214.0
	castPortraitTrackpadMaxH = 320.0
)

func castPortraitBottomReserve(availH float64) float64 {
	return min(castPortraitTrackpadMaxH, max(castPortraitTrackpadMinH, availH*0.35-castPortraitTrackpadStep))
}

func castPortraitLayoutMetrics(winW, winH, safeTop, safeRight, safeBottom, safeLeft float64) (stageW, stageH, reserve float64) {
	availW := max(1, winW-safeLeft-safeRight)
	availH := max(180, winH-safeTop-safeBottom)
	reserve = castPortraitBottomReserve(availH) + (castPortraitChromeHeight - castPortraitToolbarHeight)
	stageW = max(1, availW-castPortraitStagePadX)
	stageH = max(180, availH-reserve-castPortraitToolbarHeight-castPortraitStagePadTop)
	return stageW, stageH, reserve
}

func castAdaptiveVirtualSpec(stageW, stageH float64, isPad bool) screencast.VirtualDisplaySpec {
	if stageW <= 0 || stageH <= 0 {
		if isPad {
			return screencast.VirtualDisplaySpec{Width: 1024, Height: 768, Scale: 2}
		}
		return screencast.VirtualDisplaySpec{Width: 1000, Height: 1320, Scale: 2}
	}
	ratio := stageW / stageH
	if !isPad && stageH > stageW {
		logicalW := 1000
		logicalH := castRound8(float64(logicalW)/ratio, 640, 1920)
		return screencast.VirtualDisplaySpec{Width: logicalW, Height: logicalH, Scale: 2}
	}
	if isPad && stageH > stageW {
		logicalW := 1024
		logicalH := castRound8(float64(logicalW)/ratio, 768, 1600)
		return screencast.VirtualDisplaySpec{Width: logicalW, Height: logicalH, Scale: 2}
	}
	logicalH := 720
	if isPad {
		logicalH = 960
	}
	logicalW := castRound8(float64(logicalH)*ratio, 640, 1920)
	return screencast.VirtualDisplaySpec{Width: logicalW, Height: logicalH, Scale: 2}
}

func castScrollZoneWidth(padW float64) float64 {
	return min(padW, max(38, padW*0.10))
}
