//go:build darwin

package native

import (
	"errors"
	"fmt"
	"math"
	"sync"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

const (
	pixelFormatBGRA          uint32 = 0x42475241 // 'BGRA'
	scStreamOutputTypeScreen int64  = 0
	pixelBufferLockReadOnly  uint64 = 1
	defaultMaxWidth                 = 1280
	defaultFPS                      = 30
	completionTimeout               = 15 * time.Second

	// SCFrameStatus from SCStream.h: a sample carries one of these in its
	// SCStreamFrameInfoStatus attachment.
	scFrameStatusComplete  int64 = 0
	scFrameStatusIdle      int64 = 1
	scFrameStatusBlank     int64 = 2
	scFrameStatusSuspended int64 = 3
	scFrameStatusStarted   int64 = 4
	scFrameStatusStopped   int64 = 5

	// scFrameInfoStatusKey is the exported key's name, used to resolve the
	// framework's CFString global and as the literal fallback.
	scFrameInfoStatusKey = "SCStreamFrameInfoStatus"

	// minFrameSide is the smallest accepted sample buffer side. ScreenCaptureKit
	// sends 2x2 placeholder buffers for idle or blank streams.
	minFrameSide = 8
	// minStreamSide is the smallest stream configuration side.
	minStreamSide = 16
)

var (
	selGetShareableContent = objc.RegisterName("getShareableContentExcludingDesktopWindows:onScreenWindowsOnly:completionHandler:")
	selWindows             = objc.RegisterName("windows")
	selCount               = objc.RegisterName("count")
	selObjectAtIndex       = objc.RegisterName("objectAtIndex:")
	selWindowID            = objc.RegisterName("windowID")
	selPointPixelScale     = objc.RegisterName("pointPixelScale")
	selFilterInitWindow    = objc.RegisterName("initWithDesktopIndependentWindow:")
	selSetWidth            = objc.RegisterName("setWidth:")
	selSetHeight           = objc.RegisterName("setHeight:")
	selSetQueueDepth       = objc.RegisterName("setQueueDepth:")
	selSetShowsCursor      = objc.RegisterName("setShowsCursor:")
	selSetPixelFormat      = objc.RegisterName("setPixelFormat:")
	selSetCapturesAudio    = objc.RegisterName("setCapturesAudio:")
	selSetIgnoreShadows    = objc.RegisterName("setIgnoreShadowsSingleWindow:")
	selStreamInit          = objc.RegisterName("initWithFilter:configuration:delegate:")
	selAddStreamOutput     = objc.RegisterName("addStreamOutput:type:sampleHandlerQueue:error:")
	selStartCapture        = objc.RegisterName("startCaptureWithCompletionHandler:")
	selStopCapture         = objc.RegisterName("stopCaptureWithCompletionHandler:")
	selStreamDidOutput     = objc.RegisterName("stream:didOutputSampleBuffer:ofType:")
)

type captureState struct {
	mu       sync.Mutex
	cond     *sync.Cond
	active   int
	stopped  bool
	onFrame  func(Frame)
	interval time.Duration
	last     time.Time
	seq      uint64
}

func newCaptureState(onFrame func(Frame), fps int) *captureState {
	if fps <= 0 {
		fps = defaultFPS
	}
	state := &captureState{
		onFrame:  onFrame,
		interval: time.Second / time.Duration(fps),
	}
	state.cond = sync.NewCond(&state.mu)
	return state
}

// captureRegistry associates the SCStreamOutput instance with its stream
// state. Access is safe from the arbitrary queue ScreenCaptureKit uses.
var captureRegistry sync.Map // objc.ID -> *captureState

func streamOutputMethod(self objc.ID, _cmd objc.SEL, _stream objc.ID, sampleBuffer unsafe.Pointer, outputType int64) {
	if outputType != scStreamOutputTypeScreen || sampleBuffer == nil {
		return
	}
	value, ok := captureRegistry.Load(self)
	if !ok {
		return
	}
	state, ok := value.(*captureState)
	if !ok {
		return
	}
	state.handle(uintptr(sampleBuffer))
}

func (s *captureState) handle(sampleBuffer uintptr) {
	// Idle, blank, suspended and stopped samples carry a placeholder picture,
	// not the window. Letting one through would overwrite the last real frame.
	if !frameStatusAllowed(sampleFrameStatus(sampleBuffer)) {
		return
	}
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return
	}
	if s.interval > 0 && !s.last.IsZero() && time.Since(s.last) < s.interval {
		s.mu.Unlock()
		return
	}
	s.last = time.Now()
	s.seq++
	seq := s.seq
	s.active++
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		s.active--
		if s.active == 0 && s.stopped {
			s.cond.Broadcast()
		}
		s.mu.Unlock()
	}()

	if frame, ok := copyPixelBuffer(sampleBuffer, seq); ok {
		s.onFrame(frame)
	}
}

// copyPixelBuffer converts one BGRA CVPixelBuffer into a fresh RGBA frame.
func copyPixelBuffer(sampleBuffer uintptr, seq uint64) (Frame, bool) {
	api, err := media()
	if err != nil {
		return Frame{}, false
	}
	pixelBuffer := api.sampleBufferGetImageBuffer(sampleBuffer)
	if pixelBuffer == 0 {
		return Frame{}, false
	}
	if api.pixelBufferLockBaseAddress(pixelBuffer, pixelBufferLockReadOnly) != 0 {
		return Frame{}, false
	}
	defer api.pixelBufferUnlockBaseAddress(pixelBuffer, pixelBufferLockReadOnly)

	if api.pixelBufferGetPixelFormat(pixelBuffer) != pixelFormatBGRA {
		return Frame{}, false
	}
	width := int(api.pixelBufferGetWidth(pixelBuffer))
	height := int(api.pixelBufferGetHeight(pixelBuffer))
	if width < minFrameSide || height < minFrameSide {
		return Frame{}, false
	}
	stride := int(api.pixelBufferGetBytesPerRow(pixelBuffer))
	base := api.pixelBufferGetBaseAddress(pixelBuffer)
	if width <= 0 || height <= 0 || base == 0 || stride < width*4 {
		return Frame{}, false
	}

	src := goBytes(base, stride*height)
	pix, ok := bgraToRGBA(src, width, height, stride)
	if !ok {
		return Frame{}, false
	}
	return Frame{Pix: pix, W: width, H: height, Seq: seq}, true
}

// frameStatusValues is the sample-attachment surface frame parsing needs. The
// CF implementation reads a CFDictionary; tests use a map.
type frameStatusValues interface {
	FrameStatus() (int64, bool)
}

// sampleFrameStatus reads the SCFrameStatus attachment of one sample buffer.
// nil means the sample has no attachment, which describes a regular frame
// rather than a placeholder.
func sampleFrameStatus(sampleBuffer uintptr) frameStatusValues {
	api, err := media()
	if err != nil {
		return nil
	}
	cf, err := coreFoundation()
	if err != nil {
		return nil
	}
	attachments := api.sampleBufferGetAttachments(sampleBuffer, 0)
	if attachments == 0 || cf.arrayGetCount(attachments) <= 0 {
		return nil
	}
	dict := cf.arrayGetValueAtIndex(attachments, 0)
	if dict == 0 {
		return nil
	}
	return cfFrameStatusValues{cf: cf, key: scFrameStatusKey(), dict: dict}
}

// frameStatusAllowed reports whether a sample may reach onFrame. A sample with
// no status attachment is a regular frame; of the known statuses only Complete
// and Started carry a new picture.
func frameStatusAllowed(values frameStatusValues) bool {
	if values == nil {
		return true
	}
	status, present := values.FrameStatus()
	if !present {
		return true
	}
	return status == scFrameStatusComplete || status == scFrameStatusStarted
}

// cfFrameStatusValues reads the status number out of one sample attachment
// dictionary.
type cfFrameStatusValues struct {
	cf   *cfAPI
	key  uintptr
	dict uintptr
}

func (v cfFrameStatusValues) FrameStatus() (int64, bool) {
	if v.cf == nil || v.key == 0 || v.dict == 0 {
		return 0, false
	}
	ref := v.cf.dictionaryGetValue(v.dict, v.key)
	if ref == 0 || v.cf.getTypeID(ref) != v.cf.numberGetTypeID() {
		return 0, false
	}
	var value int64
	if v.cf.numberGetValue(ref, kCFNumberSInt64Type, unsafe.Pointer(&value)) == 0 {
		return 0, false
	}
	return value, true
}

var (
	frameStatusKeyOnce sync.Once
	frameStatusKeyRef  uintptr
)

// scFrameStatusKey resolves ScreenCaptureKit's SCStreamFrameInfoStatus global,
// a CFStringRef exported from the framework, and falls back to the literal key
// name when the symbol is unavailable.
func scFrameStatusKey() uintptr {
	frameStatusKeyOnce.Do(func() {
		if handle, err := screenCaptureKit(); err == nil {
			if symbol, err := purego.Dlsym(handle, scFrameInfoStatusKey); err == nil {
				frameStatusKeyRef = loadPointer(symbol)
			}
		}
		if frameStatusKeyRef == 0 {
			frameStatusKeyRef = cfKey(scFrameInfoStatusKey)
		}
	})
	return frameStatusKeyRef
}

// loadPointer reads the pointer-sized value stored at addr. The uintptr ->
// pointer conversion goes through a slot so go vet can see the deliberate
// round trip, as goBytes does.
func loadPointer(addr uintptr) uintptr {
	if addr == 0 {
		return 0
	}
	var p *uintptr
	*(*uintptr)(unsafe.Pointer(&p)) = addr
	return *p
}

// streamSize derives SCStreamConfiguration's pixel size from a window's point
// size and its pointPixelScale. ScreenCaptureKit sizes sample buffers from the
// configuration, so an implausible result must never be used: a bad scale or a
// result below minStreamSide falls back to the point size, clamped to maxWidth
// with the aspect ratio preserved.
func streamSize(windowW, windowH, scale float64, maxWidth int) (int, int) {
	if maxWidth <= 0 {
		maxWidth = defaultMaxWidth
	}
	if !finitePositive(scale) {
		scale = 1
	}
	width, height := clampStreamWidth(windowW*scale, windowH*scale, maxWidth)
	if !usableStreamSize(width, height) {
		width, height = clampStreamWidth(windowW, windowH, maxWidth)
	}
	if !finitePositive(width) || width < minStreamSide {
		width = minStreamSide
	}
	if !finitePositive(height) || height < minStreamSide {
		height = minStreamSide
	}
	return int(math.Round(width)), int(math.Round(height))
}

func clampStreamWidth(width, height float64, maxWidth int) (float64, float64) {
	if width > float64(maxWidth) {
		ratio := float64(maxWidth) / width
		return width * ratio, height * ratio
	}
	return width, height
}

func usableStreamSize(width, height float64) bool {
	return finitePositive(width) && finitePositive(height) &&
		width >= minStreamSide && height >= minStreamSide
}

func finitePositive(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v > 0
}

// bgraToRGBA converts a BGRA buffer to tightly packed RGBA, discarding any
// row padding. src must contain stride*height bytes.
func bgraToRGBA(src []byte, width, height, stride int) ([]byte, bool) {
	if width <= 0 || height <= 0 || stride < width*4 || len(src) < stride*height {
		return nil, false
	}
	pix := make([]byte, width*height*4)
	for y := 0; y < height; y++ {
		row := src[y*stride : y*stride+width*4]
		dst := pix[y*width*4 : (y+1)*width*4]
		for x := 0; x < width*4; x += 4 {
			dst[x+0] = row[x+2] // R
			dst[x+1] = row[x+1] // G
			dst[x+2] = row[x+0] // B
			dst[x+3] = row[x+3] // A
		}
	}
	return pix, true
}

var (
	outputClassOnce sync.Once
	outputClass     objc.Class
	outputClassErr  error
)

// streamOutputProtocol returns ScreenCaptureKit's SCStreamOutput protocol.
// ScreenCaptureKit is a Swift framework: unlike pure Objective-C frameworks it
// does not register the protocol in the ObjC runtime when dlopen'ed. ObjC
// clients normally get a client-side protocol definition emitted by the
// linker, so a runtime-only client has to synthesize the same protocol.
func streamOutputProtocol() (*objc.Protocol, error) {
	if protocol := objc.GetProtocol("SCStreamOutput"); protocol != nil {
		return protocol, nil
	}
	protocol := objc.AllocateProtocol("SCStreamOutput")
	if protocol == nil {
		return nil, errors.New("could not allocate SCStreamOutput protocol")
	}
	protocol.AddMethodDescription(
		objc.RegisterName("stream:didOutputSampleBuffer:ofType:"),
		"v@:@^vq",
		false, // optional in SCStream.h
		true,
	)
	protocol.Register()
	if registered := objc.GetProtocol("SCStreamOutput"); registered != nil {
		return registered, nil
	}
	return protocol, nil
}

func captureOutputStreamClass() (objc.Class, error) {
	outputClassOnce.Do(func() {
		if _, err := screenCaptureKit(); err != nil {
			outputClassErr = err
			return
		}
		protocol, err := streamOutputProtocol()
		if err != nil {
			outputClassErr = err
			return
		}
		class, err := objc.RegisterClass(
			"JijmNativeCaptureOutput",
			objc.GetClass("NSObject"),
			[]*objc.Protocol{protocol},
			nil,
			[]objc.MethodDef{{Cmd: selStreamDidOutput, Fn: streamOutputMethod}},
		)
		if err != nil {
			// A second New() in the same process reuses the registered class.
			if existing := objc.GetClass("JijmNativeCaptureOutput"); existing != 0 {
				outputClass = existing
				return
			}
			outputClassErr = err
			return
		}
		outputClass = class
	})
	return outputClass, outputClassErr
}

// windowPixelScale reads SCWindow.pointPixelScale, the backing scale factor of
// the display showing the window. SCShareableContent.h declares the property on
// SCWindow as a 32-bit float; SCContentFilter does not implement it, so reading
// it from the filter always fell back to 1 and Retina windows were captured at
// point size.
func windowPixelScale(window objc.ID) float64 {
	if !respondsTo(window, selPointPixelScale) {
		return 1
	}
	return normalizePixelScale(objc.Send[float32](window, selPointPixelScale))
}

// normalizePixelScale maps a reported backing scale to a usable one. A window
// that reports zero, a negative value, NaN or infinity falls back to one point
// per pixel.
func normalizePixelScale(scale float32) float64 {
	value := float64(scale)
	if !finitePositive(value) {
		return 1
	}
	return value
}

// shareableContentWindow finds the SCWindow for windowID and reads its
// pointPixelScale. The returned object is retained; the caller releases it.
func shareableContentWindow(windowID uint32) (objc.ID, float64, error) {
	if _, err := screenCaptureKit(); err != nil {
		return 0, 0, err
	}
	class := objc.GetClass("SCShareableContent")
	if class == 0 {
		return 0, 0, errors.New("SCShareableContent unavailable")
	}
	type result struct {
		window objc.ID
		scale  float64
		err    error
	}
	results := make(chan result, 1)
	block := objc.NewBlock(func(_ objc.Block, content objc.ID, nsErr objc.ID) {
		var res result
		withPool(func() {
			if nsErr != 0 {
				res.err = objcError(nsErr)
				return
			}
			if content == 0 {
				res.err = errors.New("SCShareableContent returned nil")
				return
			}
			windows := content.Send(selWindows)
			if windows == 0 {
				res.err = errors.New("SCShareableContent returned no windows")
				return
			}
			count := objc.Send[uint64](windows, selCount)
			for i := uint64(0); i < count; i++ {
				window := windows.Send(selObjectAtIndex, i)
				if window != 0 && objc.Send[uint32](window, selWindowID) == windowID {
					res.scale = windowPixelScale(window)
					res.window = window.Send(selRetain)
					return
				}
			}
			res.err = fmt.Errorf("window %d not present in SCShareableContent", windowID)
		})
		results <- res
	})
	objc.ID(class).Send(selGetShareableContent, false, false, block)
	block.Release()

	select {
	case res := <-results:
		return res.window, res.scale, res.err
	case <-time.After(completionTimeout):
		return 0, 0, errors.New("timed out waiting for SCShareableContent")
	}
}

var errCompletionTimeout = errors.New("ScreenCaptureKit completion timed out")

// captureCompletion runs a ScreenCaptureKit method whose only argument is a
// completion block receiving NSError.
func captureCompletion(call func(objc.Block)) error {
	errs := make(chan error, 1)
	block := objc.NewBlock(func(_ objc.Block, nsErr objc.ID) {
		var err error
		if nsErr != 0 {
			withPool(func() { err = objcError(nsErr) })
		}
		errs <- err
	})
	call(block)
	block.Release()
	select {
	case err := <-errs:
		return err
	case <-time.After(completionTimeout):
		return errCompletionTimeout
	}
}

func releaseCaptureObjects(stream, filter, config, output, queue objc.ID) {
	releaseObject(stream)
	releaseObject(filter)
	releaseObject(config)
	releaseObject(output)
	releaseObject(queue)
}

func (b *backend) StartCapture(windowID uint32, fps, maxWidth int, onFrame func(Frame)) (func(), error) {
	if onFrame == nil {
		return nil, errors.New("onFrame callback is required")
	}
	window, err := b.lookupWindow(windowID)
	if err != nil {
		return nil, err
	}
	if _, err := screenCaptureKit(); err != nil {
		return nil, err
	}
	if _, err := media(); err != nil {
		return nil, err
	}
	createQueue, err := dispatchQueueCreate()
	if err != nil {
		return nil, err
	}
	if maxWidth <= 0 {
		maxWidth = defaultMaxWidth
	}

	shareableWindow, scale, err := shareableContentWindow(windowID)
	if err != nil {
		return nil, err
	}

	filterClass := objc.GetClass("SCContentFilter")
	configClass := objc.GetClass("SCStreamConfiguration")
	streamClass := objc.GetClass("SCStream")
	if filterClass == 0 || configClass == 0 || streamClass == 0 {
		releaseObject(shareableWindow)
		return nil, errors.New("ScreenCaptureKit classes unavailable")
	}

	filter := objc.ID(filterClass).Send(selAlloc).Send(selFilterInitWindow, shareableWindow)
	releaseObject(shareableWindow)
	if filter == 0 {
		return nil, errors.New("SCContentFilter initWithDesktopIndependentWindow failed")
	}

	configWidth, configHeight := streamSize(window.W, window.H, scale, maxWidth)

	config := objc.ID(configClass).Send(selAlloc).Send(selInit)
	if config == 0 {
		releaseObject(filter)
		return nil, errors.New("SCStreamConfiguration init failed")
	}
	config.Send(selSetWidth, int64(configWidth))
	config.Send(selSetHeight, int64(configHeight))
	config.Send(selSetQueueDepth, int64(1))
	config.Send(selSetShowsCursor, false)
	config.Send(selSetPixelFormat, pixelFormatBGRA)
	config.Send(selSetCapturesAudio, false)
	if respondsTo(config, selSetIgnoreShadows) {
		config.Send(selSetIgnoreShadows, true)
	}

	stream := objc.ID(streamClass).Send(selAlloc).Send(selStreamInit, filter, config, uintptr(0))
	if stream == 0 {
		releaseObject(filter)
		releaseObject(config)
		return nil, errors.New("SCStream initWithFilter:configuration:delegate: failed")
	}

	outputClass, err := captureOutputStreamClass()
	if err != nil {
		releaseCaptureObjects(stream, filter, config, 0, 0)
		return nil, err
	}
	output := objc.ID(outputClass).Send(selAlloc).Send(selInit)
	if output == 0 {
		releaseCaptureObjects(stream, filter, config, 0, 0)
		return nil, errors.New("SCStreamOutput instance creation failed")
	}
	queue := createQueue("jijm.computer.native.capture", 0)
	if queue == 0 {
		releaseCaptureObjects(stream, filter, config, output, 0)
		return nil, errors.New("dispatch_queue_create failed")
	}

	state := newCaptureState(onFrame, fps)
	captureRegistry.Store(output, state)

	var outputError objc.ID
	if ok := objc.Send[bool](stream, selAddStreamOutput, output, scStreamOutputTypeScreen, queue, unsafe.Pointer(&outputError)); !ok {
		captureRegistry.Delete(output)
		message := objcError(outputError)
		releaseCaptureObjects(stream, filter, config, output, objc.ID(queue))
		if message == nil {
			message = errors.New("SCStream addStreamOutput failed")
		}
		return nil, message
	}

	if err := captureCompletion(func(block objc.Block) { stream.Send(selStartCapture, block) }); err != nil {
		captureRegistry.Delete(output)
		if errors.Is(err, errCompletionTimeout) {
			// The stream may still start later, so do not pull its objects out
			// from under ScreenCaptureKit. Leaking beats crashing here.
			return nil, fmt.Errorf("SCStream startCapture: %w", err)
		}
		releaseCaptureObjects(stream, filter, config, output, objc.ID(queue))
		return nil, fmt.Errorf("SCStream startCapture: %w", err)
	}

	var stopOnce sync.Once
	stop := func() {
		stopOnce.Do(func() {
			state.mu.Lock()
			state.stopped = true
			state.mu.Unlock()

			stopErr := captureCompletion(func(block objc.Block) { stream.Send(selStopCapture, block) })

			state.mu.Lock()
			for state.active > 0 {
				state.cond.Wait()
			}
			state.mu.Unlock()
			captureRegistry.Delete(output)

			// If stop never completed the stream may still call the output;
			// leaking is safer than releasing objects out from under it.
			if stopErr == nil {
				releaseCaptureObjects(stream, filter, config, output, objc.ID(queue))
			}
		})
	}
	return stop, nil
}
