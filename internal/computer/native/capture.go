//go:build darwin

package native

import (
	"errors"
	"fmt"
	"math"
	"sync"
	"time"
	"unsafe"

	"github.com/ebitengine/purego/objc"
)

const (
	pixelFormatBGRA          uint32 = 0x42475241 // 'BGRA'
	scStreamOutputTypeScreen int64  = 0
	pixelBufferLockReadOnly  uint64 = 1
	defaultMaxWidth                 = 1280
	defaultFPS                      = 30
	completionTimeout               = 15 * time.Second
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
		if err := screenCaptureKit(); err != nil {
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

// shareableContentWindow finds the SCWindow for windowID. The returned object
// is retained; the caller releases it.
func shareableContentWindow(windowID uint32) (objc.ID, error) {
	if err := screenCaptureKit(); err != nil {
		return 0, err
	}
	class := objc.GetClass("SCShareableContent")
	if class == 0 {
		return 0, errors.New("SCShareableContent unavailable")
	}
	type result struct {
		window objc.ID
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
		return res.window, res.err
	case <-time.After(completionTimeout):
		return 0, errors.New("timed out waiting for SCShareableContent")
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
	if err := screenCaptureKit(); err != nil {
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

	shareableWindow, err := shareableContentWindow(windowID)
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

	scale := 1.0
	if respondsTo(filter, selPointPixelScale) {
		if value := objc.Send[float64](filter, selPointPixelScale); value > 0 {
			scale = value
		}
	}
	width := window.W * scale
	height := window.H * scale
	if width > float64(maxWidth) {
		ratio := float64(maxWidth) / width
		width *= ratio
		height *= ratio
	}
	configWidth := max(2, int(math.Round(width)))
	configHeight := max(2, int(math.Round(height)))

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
