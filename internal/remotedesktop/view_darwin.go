//go:build darwin && !ios

package remotedesktop

import (
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const (
	cfNumberSInt32Type  = 3
	pixelFormat32BGRA   = 0x42475241 // 'BGRA'
	presentFramePeriod  = time.Second / 60
	kIOSurfaceLockEmpty = 0
)

var (
	darwinOnce sync.Once
	darwinOK   bool

	// CoreFoundation
	cfDictionaryCreate func(allocator uintptr, keys, values *uintptr, numValues int, keyCB, valCB uintptr) uintptr
	cfNumberCreate     func(allocator uintptr, theType int, valuePtr unsafe.Pointer) uintptr
	cfRelease          func(cf uintptr)
	kCFKeyCallbacks    uintptr
	kCFValCallbacks    uintptr

	// IOSurface
	ioSurfaceCreate         func(props uintptr) uintptr
	ioSurfaceLock           func(surf uintptr, opts uint32, seed *uint32) int32
	ioSurfaceUnlock         func(surf uintptr, opts uint32, seed *uint32) int32
	ioSurfaceGetBaseAddress func(surf uintptr) uintptr
	ioSurfaceGetBytesPerRow func(surf uintptr) uintptr

	kIOSurfaceWidth           uintptr
	kIOSurfaceHeight          uintptr
	kIOSurfaceBytesPerElement uintptr
	kIOSurfacePixelFormat     uintptr
	kIOSurfaceBytesPerRow     uintptr

	// QuartzCore gravity NSStrings
	caGravityResizeAspect uintptr
	caGravityResize       uintptr

	// Objective-C classes & selectors
	clsNSView             objc.Class
	clsCATransaction      objc.Class
	selAlloc              objc.SEL
	selInit               objc.SEL
	selRelease            objc.SEL
	selSetWantsLayer      objc.SEL
	selLayer              objc.SEL
	selSetContents        objc.SEL
	selSetContentsGravity objc.SEL
	selSetContentsScale   objc.SEL
	selSetOpaque          objc.SEL
	selBegin              objc.SEL
	selCommit             objc.SEL
	selSetDisableActions  objc.SEL
)

func initDarwinPresenter() bool {
	darwinOnce.Do(func() {
		cf, err := purego.Dlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", purego.RTLD_LAZY)
		if err != nil {
			return
		}
		ios, err := purego.Dlopen("/System/Library/Frameworks/IOSurface.framework/IOSurface", purego.RTLD_LAZY)
		if err != nil {
			return
		}
		qc, err := purego.Dlopen("/System/Library/Frameworks/QuartzCore.framework/QuartzCore", purego.RTLD_LAZY)
		if err != nil {
			return
		}
		_, err = purego.Dlopen("/System/Library/Frameworks/AppKit.framework/AppKit", purego.RTLD_LAZY)
		if err != nil {
			return
		}

		purego.RegisterLibFunc(&cfDictionaryCreate, cf, "CFDictionaryCreate")
		purego.RegisterLibFunc(&cfNumberCreate, cf, "CFNumberCreate")
		purego.RegisterLibFunc(&cfRelease, cf, "CFRelease")
		kCFKeyCallbacks, _ = purego.Dlsym(cf, "kCFTypeDictionaryKeyCallBacks")
		kCFValCallbacks, _ = purego.Dlsym(cf, "kCFTypeDictionaryValueCallBacks")

		purego.RegisterLibFunc(&ioSurfaceCreate, ios, "IOSurfaceCreate")
		purego.RegisterLibFunc(&ioSurfaceLock, ios, "IOSurfaceLock")
		purego.RegisterLibFunc(&ioSurfaceUnlock, ios, "IOSurfaceUnlock")
		purego.RegisterLibFunc(&ioSurfaceGetBaseAddress, ios, "IOSurfaceGetBaseAddress")
		purego.RegisterLibFunc(&ioSurfaceGetBytesPerRow, ios, "IOSurfaceGetBytesPerRow")

		loadPtr := func(lib uintptr, sym string) uintptr {
			addr, err := purego.Dlsym(lib, sym)
			if err != nil || addr == 0 {
				return 0
			}
			return *(*uintptr)(unsafe.Pointer(addr))
		}
		kIOSurfaceWidth = loadPtr(ios, "kIOSurfaceWidth")
		kIOSurfaceHeight = loadPtr(ios, "kIOSurfaceHeight")
		kIOSurfaceBytesPerElement = loadPtr(ios, "kIOSurfaceBytesPerElement")
		kIOSurfacePixelFormat = loadPtr(ios, "kIOSurfacePixelFormat")
		kIOSurfaceBytesPerRow = loadPtr(ios, "kIOSurfaceBytesPerRow")
		caGravityResizeAspect = loadPtr(qc, "kCAGravityResizeAspect")
		caGravityResize = loadPtr(qc, "kCAGravityResize")

		clsNSView = objc.GetClass("NSView")
		clsCATransaction = objc.GetClass("CATransaction")
		selAlloc = objc.RegisterName("alloc")
		selInit = objc.RegisterName("init")
		selRelease = objc.RegisterName("release")
		selSetWantsLayer = objc.RegisterName("setWantsLayer:")
		selLayer = objc.RegisterName("layer")
		selSetContents = objc.RegisterName("setContents:")
		selSetContentsGravity = objc.RegisterName("setContentsGravity:")
		selSetContentsScale = objc.RegisterName("setContentsScale:")
		selSetOpaque = objc.RegisterName("setOpaque:")
		selBegin = objc.RegisterName("begin")
		selCommit = objc.RegisterName("commit")
		selSetDisableActions = objc.RegisterName("setDisableActions:")

		darwinOK = clsNSView != 0 && clsCATransaction != 0 && kIOSurfaceWidth != 0 && caGravityResizeAspect != 0
	})
	return darwinOK
}

func makeIOSurface(w, h int) uintptr {
	if w <= 0 || h <= 0 {
		return 0
	}
	// Align row stride to 16 bytes for optimal Metal/CoreAnimation tiling.
	bpr := ((w*4 + 15) / 16) * 16
	cfNum := func(v int32) uintptr {
		return cfNumberCreate(0, cfNumberSInt32Type, unsafe.Pointer(&v))
	}
	vW := cfNum(int32(w))
	vH := cfNum(int32(h))
	vBPE := cfNum(4)
	vFmt := cfNum(int32(pixelFormat32BGRA))
	vBPR := cfNum(int32(bpr))
	defer func() {
		cfRelease(vW)
		cfRelease(vH)
		cfRelease(vBPE)
		cfRelease(vFmt)
		cfRelease(vBPR)
	}()

	keys := [5]uintptr{kIOSurfaceWidth, kIOSurfaceHeight, kIOSurfaceBytesPerElement, kIOSurfacePixelFormat, kIOSurfaceBytesPerRow}
	vals := [5]uintptr{vW, vH, vBPE, vFmt, vBPR}
	dict := cfDictionaryCreate(0, &keys[0], &vals[0], len(keys), kCFKeyCallbacks, kCFValCallbacks)
	if dict == 0 {
		return 0
	}
	defer cfRelease(dict)
	return ioSurfaceCreate(dict)
}

type darwinPresenter struct {
	mu           sync.Mutex
	closed       bool
	nsView       atomic.Uintptr
	caLayer      uintptr
	scaleMode    ScaleMode
	backingScale float64

	// Double-buffered IOSurfaces
	surfaces  [2]uintptr
	frontIdx  int
	surfW     int
	surfH     int
	prevDirty DirtyRect

	// Staging BGRA buffer for 60Hz coalesced flips
	stage     []byte
	stageW    int
	stageH    int
	stageStr  int
	pending   DirtyRect
	hasUpdate bool

	wake chan struct{}
	done chan struct{}
}

func NewSurfacePresenter() SurfacePresenter {
	if !initDarwinPresenter() {
		return newBitmapPresenter()
	}
	p := &darwinPresenter{
		scaleMode:    ScaleFit,
		backingScale: 2.0,
		wake:         make(chan struct{}, 1),
		done:         make(chan struct{}),
	}
	ready := make(chan struct{})
	mygo.RunOnMain(func() {
		defer close(ready)
		view := objc.ID(clsNSView).Send(selAlloc).Send(selInit)
		if view == 0 {
			return
		}
		view.Send(selSetWantsLayer, uintptr(1))
		layer := view.Send(selLayer)
		if layer != 0 {
			layer.Send(selSetContentsGravity, caGravityResizeAspect)
			layer.Send(selSetOpaque, uintptr(1))
			setLayerContentsScale(layer, p.backingScale)
		}
		p.mu.Lock()
		p.caLayer = uintptr(layer)
		p.mu.Unlock()
		p.nsView.Store(uintptr(view))
	})
	<-ready
	if p.nsView.Load() == 0 {
		return newBitmapPresenter()
	}
	go p.loop()
	return p
}

var setLayerContentsScaleFn func(id objc.ID, sel objc.SEL, scale float64)
var setLayerContentsScaleOnce sync.Once

func setLayerContentsScale(layer objc.ID, scale float64) {
	if layer == 0 || scale <= 0 {
		return
	}
	setLayerContentsScaleOnce.Do(func() {
		lib, err := purego.Dlopen("/usr/lib/libobjc.A.dylib", purego.RTLD_LAZY)
		if err != nil {
			return
		}
		purego.RegisterLibFunc(&setLayerContentsScaleFn, lib, "objc_msgSend")
	})
	if setLayerContentsScaleFn != nil {
		setLayerContentsScaleFn(layer, selSetContentsScale, scale)
	}
}

func (p *darwinPresenter) NativeView() uintptr {
	return p.nsView.Load()
}

func (p *darwinPresenter) FallbackBitmap() *ui.Bitmap { return nil }

func (p *darwinPresenter) FrameSize() (int, int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stageW, p.stageH
}

func (p *darwinPresenter) SetScaleMode(mode ScaleMode) {
	p.mu.Lock()
	if p.closed || p.scaleMode == mode {
		p.mu.Unlock()
		return
	}
	p.scaleMode = mode
	layer := objc.ID(p.caLayer)
	p.mu.Unlock()

	if layer == 0 {
		return
	}
	gravity := caGravityResizeAspect
	if mode == ScaleNative {
		gravity = caGravityResize
	}
	mygo.RunOnMain(func() {
		if p.nsView.Load() == 0 {
			return
		}
		objc.ID(clsCATransaction).Send(selBegin)
		objc.ID(clsCATransaction).Send(selSetDisableActions, uintptr(1))
		layer.Send(selSetContentsGravity, gravity)
		objc.ID(clsCATransaction).Send(selCommit)
	})
}

func (p *darwinPresenter) SetBackingScale(scale float64) {
	if scale <= 0 {
		return
	}
	p.mu.Lock()
	if p.closed || p.backingScale == scale {
		p.mu.Unlock()
		return
	}
	p.backingScale = scale
	layer := objc.ID(p.caLayer)
	p.mu.Unlock()
	if layer == 0 {
		return
	}
	mygo.RunOnMain(func() {
		if p.nsView.Load() == 0 {
			return
		}
		setLayerContentsScale(layer, scale)
	})
}

func (p *darwinPresenter) PresentBGRA(src []byte, w, h, stride int, dirty DirtyRect) {
	if w <= 0 || h <= 0 || stride < w*4 || len(src) < stride*h {
		return
	}
	dirty = dirty.Clamp(w, h)
	if dirty.Empty() {
		dirty = DirtyRect{X: 0, Y: 0, W: w, H: h}
	}

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	need := w * h * 4
	if p.stageW != w || p.stageH != h || len(p.stage) < need {
		p.stage = make([]byte, need)
		p.stageW = w
		p.stageH = h
		p.stageStr = w * 4
		dirty = DirtyRect{X: 0, Y: 0, W: w, H: h}
	}
	dstStride := p.stageStr
	rowBytes := dirty.W * 4
	for y := dirty.Y; y < dirty.Y+dirty.H; y++ {
		sOff := y*stride + dirty.X*4
		dOff := y*dstStride + dirty.X*4
		copy(p.stage[dOff:dOff+rowBytes], src[sOff:sOff+rowBytes])
	}
	p.pending = p.pending.Union(dirty)
	p.hasUpdate = true
	p.mu.Unlock()

	select {
	case p.wake <- struct{}{}:
	default:
	}
}

func (p *darwinPresenter) loop() {
	var lastFlip time.Time
	for {
		select {
		case <-p.done:
			return
		case <-p.wake:
		}
		if elapsed := time.Since(lastFlip); elapsed < presentFramePeriod {
			timer := time.NewTimer(presentFramePeriod - elapsed)
			select {
			case <-p.done:
				timer.Stop()
				return
			case <-timer.C:
			}
		}
		p.flush()
		lastFlip = time.Now()
	}
}

func (p *darwinPresenter) flush() {
	p.mu.Lock()
	if p.closed || !p.hasUpdate || p.stageW <= 0 || p.stageH <= 0 {
		p.mu.Unlock()
		return
	}
	w, h, srcStride := p.stageW, p.stageH, p.stageStr
	dirty := p.pending
	p.pending = DirtyRect{}
	p.hasUpdate = false

	// Rebuild IOSurfaces on resolution change.
	recreated := false
	var old0, old1 uintptr
	if p.surfW != w || p.surfH != h || p.surfaces[0] == 0 || p.surfaces[1] == 0 {
		old0, old1 = p.surfaces[0], p.surfaces[1]
		p.surfaces[0] = makeIOSurface(w, h)
		p.surfaces[1] = makeIOSurface(w, h)
		p.surfW, p.surfH = w, h
		p.frontIdx = 0
		p.prevDirty = DirtyRect{}
		dirty = DirtyRect{X: 0, Y: 0, W: w, H: h}
		recreated = true
	}

	backIdx := 1 - p.frontIdx
	backSurf := p.surfaces[backIdx]
	if backSurf == 0 {
		p.mu.Unlock()
		if old0 != 0 {
			cfRelease(old0)
		}
		if old1 != 0 {
			cfRelease(old1)
		}
		return
	}

	// Because we double-buffer, copy union(dirty, prevDirty) into backSurf so it
	// stays in sync with the previous frame's dirty update too.
	copyRect := dirty.Union(p.prevDirty).Clamp(w, h)
	if recreated || copyRect.Empty() {
		copyRect = DirtyRect{X: 0, Y: 0, W: w, H: h}
	}

	if ioSurfaceLock(backSurf, kIOSurfaceLockEmpty, nil) == 0 {
		base := ioSurfaceGetBaseAddress(backSurf)
		dstBPR := int(ioSurfaceGetBytesPerRow(backSurf))
		if base != 0 && dstBPR >= w*4 {
			dstSlice := unsafe.Slice((*byte)(unsafe.Pointer(base)), dstBPR*h)
			rowBytes := copyRect.W * 4
			for y := copyRect.Y; y < copyRect.Y+copyRect.H; y++ {
				sOff := y*srcStride + copyRect.X*4
				dOff := y*dstBPR + copyRect.X*4
				copy(dstSlice[dOff:dOff+rowBytes], p.stage[sOff:sOff+rowBytes])
			}
		}
		ioSurfaceUnlock(backSurf, kIOSurfaceLockEmpty, nil)
	}

	p.frontIdx = backIdx
	p.prevDirty = dirty
	layer := objc.ID(p.caLayer)
	p.mu.Unlock()

	if layer == 0 || p.nsView.Load() == 0 {
		if old0 != 0 {
			cfRelease(old0)
		}
		if old1 != 0 {
			cfRelease(old1)
		}
		return
	}
	mygo.RunOnMain(func() {
		if p.nsView.Load() != 0 {
			objc.ID(clsCATransaction).Send(selBegin)
			objc.ID(clsCATransaction).Send(selSetDisableActions, uintptr(1))
			layer.Send(selSetContents, backSurf)
			objc.ID(clsCATransaction).Send(selCommit)
		}
		if old0 != 0 {
			cfRelease(old0)
		}
		if old1 != 0 {
			cfRelease(old1)
		}
	})
}

func (p *darwinPresenter) Close() {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.closed = true
	close(p.done)
	layer := objc.ID(p.caLayer)
	p.caLayer = 0
	s0, s1 := p.surfaces[0], p.surfaces[1]
	p.surfaces[0], p.surfaces[1] = 0, 0
	p.stage = nil
	p.mu.Unlock()

	view := objc.ID(p.nsView.Swap(0))
	mygo.RunOnMain(func() {
		if layer != 0 {
			objc.ID(clsCATransaction).Send(selBegin)
			objc.ID(clsCATransaction).Send(selSetDisableActions, uintptr(1))
			layer.Send(selSetContents, uintptr(0))
			objc.ID(clsCATransaction).Send(selCommit)
		}
		if view != 0 {
			view.Send(selRelease)
		}
		if s0 != 0 {
			cfRelease(s0)
		}
		if s1 != 0 {
			cfRelease(s1)
		}
	})
}
