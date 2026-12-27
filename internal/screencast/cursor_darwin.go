//go:build darwin && !ios

package screencast

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"math"
	"sync"
	"time"
	"unsafe"

	"github.com/ebitengine/purego/objc"
)

const cursorPollInterval = 50 * time.Millisecond

type cursorAPI struct {
	seed func() int32
}

var loadCursor = sync.OnceValues(func() (*cursorAPI, error) {
	api := &cursorAPI{}
	cg, err := openFramework(frameworkCoreGraphics)
	if err != nil {
		return nil, err
	}
	if err := bindFunc(cg, "CGSCurrentCursorSeed", &api.seed); err != nil {
		return nil, err
	}
	_, _ = openFramework(frameworkAppKit)
	return api, nil
})

func watchCursor(ctx context.Context, onChange func(CursorShape)) {
	if onChange == nil {
		return
	}
	api, err := loadCursor()
	if err != nil {
		return
	}
	capAPI, err := loadCapture()
	if err != nil {
		return
	}
	var lastSeed int32
	emit := func(force bool) {
		seed := api.seed()
		if !force && seed == lastSeed {
			return
		}
		shape, ok := readCurrentCursor(capAPI, seed)
		if !ok {
			return
		}
		lastSeed = seed
		onChange(shape)
	}
	emit(true)
	ticker := time.NewTicker(cursorPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			emit(false)
		}
	}
}

func readCurrentCursor(capAPI *captureAPI, seed int32) (CursorShape, bool) {
	var shape CursorShape
	var ok bool
	withPool(func() {
		cursorCls := objc.GetClass("NSCursor")
		if cursorCls == 0 {
			return
		}
		cur := objc.ID(cursorCls).Send(objc.RegisterName("currentSystemCursor"))
		if cur == 0 {
			return
		}
		img := cur.Send(objc.RegisterName("image"))
		if img == 0 {
			return
		}
		size := objc.Send[cgSize](img, objc.RegisterName("size"))
		if size.Width < 1 || size.Height < 1 || math.IsNaN(size.Width) || math.IsNaN(size.Height) {
			return
		}
		hot := objc.Send[cgPoint](cur, objc.RegisterName("hotSpot"))
		proposed := cgRect{X: 0, Y: 0, Width: size.Width * 2, Height: size.Height * 2}
		cgImg := img.Send(
			objc.RegisterName("CGImageForProposedRect:context:hints:"),
			unsafe.Pointer(&proposed), objc.ID(0), objc.ID(0),
		)
		if cgImg == 0 {
			return
		}
		pxW := capAPI.imageWidth(cgImg)
		pxH := capAPI.imageHeight(cgImg)
		if pxW < 1 || pxH < 1 {
			return
		}
		pngData := encodeCursorPNG(cgImg)
		if len(pngData) == 0 {
			return
		}
		accessScale := accessibilityCursorScale()
		backingScale := float64(pxW) / size.Width
		if backingScale < 1 {
			backingScale = 1
		}
		logicalW, logicalH := size.Width, size.Height
		hotX, hotY := hot.X, hot.Y
		if cropped, cw, ch, dx, dy, trimmed := cropCursorPNG(pngData); trimmed {
			pngData = cropped
			logicalW = float64(cw) / backingScale
			logicalH = float64(ch) / backingScale
			hotX = hot.X - float64(dx)/backingScale
			hotY = hot.Y - float64(dy)/backingScale
		}
		shape = CursorShape{
			Seed:   seed,
			PNG:    pngData,
			Width:  logicalW * accessScale,
			Height: logicalH * accessScale,
			HotX:   hotX * accessScale,
			HotY:   hotY * accessScale,
			Scale:  backingScale,
		}
		ok = true
	})
	return shape, ok
}

func cropCursorPNG(raw []byte) (cropped []byte, w, h, offsetX, offsetY int, ok bool) {
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, 0, 0, 0, 0, false
	}
	b := img.Bounds()
	minX, minY := b.Max.X, b.Max.Y
	maxX, maxY := b.Min.X, b.Min.Y
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			_, _, _, a := img.At(x, y).RGBA()
			if a != 0 {
				if x < minX {
					minX = x
				}
				if x+1 > maxX {
					maxX = x + 1
				}
				if y < minY {
					minY = y
				}
				if y+1 > maxY {
					maxY = y + 1
				}
			}
		}
	}
	if maxX <= minX || maxY <= minY {
		return nil, 0, 0, 0, 0, false
	}
	// Keep 1px transparent safety pad so edge antialiasing/filtering never clips.
	if minX > b.Min.X {
		minX--
	}
	if minY > b.Min.Y {
		minY--
	}
	if maxX < b.Max.X {
		maxX++
	}
	if maxY < b.Max.Y {
		maxY++
	}
	if minX == b.Min.X && minY == b.Min.Y && maxX == b.Max.X && maxY == b.Max.Y {
		return nil, 0, 0, 0, 0, false
	}
	rect := image.Rect(0, 0, maxX-minX, maxY-minY)
	dst := image.NewNRGBA(rect)
	for y := minY; y < maxY; y++ {
		for x := minX; x < maxX; x++ {
			dst.Set(x-minX, y-minY, img.At(x, y))
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, dst); err != nil {
		return nil, 0, 0, 0, 0, false
	}
	return buf.Bytes(), rect.Dx(), rect.Dy(), minX - b.Min.X, minY - b.Min.Y, true
}

const nsBitmapImageFileTypePNG = 4

func encodeCursorPNG(image objc.ID) []byte {
	rep := objc.ID(objc.GetClass("NSBitmapImageRep")).Send(selAlloc).Send(
		objc.RegisterName("initWithCGImage:"), image,
	)
	if rep == 0 {
		return nil
	}
	defer releaseObject(rep)
	data := rep.Send(
		objc.RegisterName("representationUsingType:properties:"), uint64(nsBitmapImageFileTypePNG),
		objc.ID(objc.GetClass("NSDictionary")).Send(objc.RegisterName("dictionary")),
	)
	if data == 0 {
		return nil
	}
	length := objc.Send[uint64](data, objc.RegisterName("length"))
	if length < 16 || length > 128*1024 {
		return nil
	}
	ptr := data.Send(objc.RegisterName("bytes"))
	if ptr == 0 {
		return nil
	}
	out := make([]byte, length)
	copy(out, goBytes(uintptr(ptr), int(length)))
	return out
}

func accessibilityCursorScale() float64 {
	defaultsCls := objc.GetClass("NSUserDefaults")
	if defaultsCls == 0 {
		return 1.0
	}
	defaults := objc.ID(defaultsCls).Send(objc.RegisterName("standardUserDefaults"))
	if defaults == 0 {
		return 1.0
	}
	domain := defaults.Send(objc.RegisterName("persistentDomainForName:"), nsString("com.apple.universalaccess"))
	if domain == 0 {
		return 1.0
	}
	val := domain.Send(objc.RegisterName("objectForKey:"), nsString("mouseDriverCursorSize"))
	if val == 0 {
		return 1.0
	}
	scale := objc.Send[float64](val, objc.RegisterName("doubleValue"))
	if math.IsNaN(scale) || scale < 1.0 {
		return 1.0
	}
	if scale > 4.0 {
		return 4.0
	}
	return scale
}
