//go:build darwin

package native

import (
	"errors"
	"fmt"
	"math"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"

	"jijm/internal/computer/capturelog"
)

const (
	// pixelFormatNV12 is kCVPixelFormatType_420YpCbCr8BiPlanarVideoRange
	// ('420v'): two planes, luma and interleaved Cb/Cr, video range.
	pixelFormatNV12         uint32 = 0x34323076 // '420v'
	pixelBufferLockReadOnly uint64 = 1
	// defaultMaxWidth matches computer.MaxCaptureWidth: a Retina window keeps
	// its native backing pixels up to this ceiling, and a caller that passes
	// no width gets the same quality.
	defaultMaxWidth   = 2560
	completionTimeout = 15 * time.Second

	// sizeCheckInterval is how often a polled capture re-reads the window's
	// bounds. A resized window would otherwise keep the old configuration
	// pixel size and stretch its picture; a quarter second keeps a drag
	// resize responsive without querying the window server on all 10 fps
	// ticks.
	sizeCheckInterval = 250 * time.Millisecond

	// defaultPollFPS is the fallback sampling rate when the caller does not ask
	// for a positive one.
	defaultPollFPS = 10
	// minPollInterval bounds how often a screenshot is requested. A one-shot
	// capture renders the whole window, so polling faster than this spends CPU
	// without a visible benefit.
	minPollInterval = 50 * time.Millisecond

	// SCFrameStatus from SCStream.h: a sample may carry one of these in its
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
	// produces 2x2 placeholder buffers for idle or blank content.
	minFrameSide = 8
	// minStreamSide is the smallest stream configuration side.
	minStreamSide = 16

	// yuvMatrixBT709 names BT.709 among the YCbCr matrices ScreenCaptureKit
	// applies to 420v output; the strings have CoreVideo's values.
	yuvMatrixBT709 = "ITU_R_709_2"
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
	selSetColorMatrix      = objc.RegisterName("setColorMatrix:")
	selSetCapturesAudio    = objc.RegisterName("setCapturesAudio:")
	selSetIgnoreShadows    = objc.RegisterName("setIgnoreShadowsSingleWindow:")

	// selCaptureSampleBuffer is SCScreenshotManager's one-shot capture class
	// method (macOS 14+). Signature: v@:@@@? — filter, configuration,
	// completion block receiving a CMSampleBuffer and an NSError.
	selCaptureSampleBuffer = objc.RegisterName("captureSampleBufferWithFilter:configuration:completionHandler:")

	// Read-back selectors for SCStreamConfiguration plus the NSError
	// description selectors, used only by the capture diagnostics.
	selWidth       = objc.RegisterName("width")
	selHeight      = objc.RegisterName("height")
	selQueueDepth  = objc.RegisterName("queueDepth")
	selPixelFormat = objc.RegisterName("pixelFormat")
	selDescription = objc.RegisterName("description")
)

// captureState is one polled capture. SCScreenshotManager is a one-shot API,
// so a goroutine asks it for a frame on a fixed interval and the completion
// block converts and delivers the sample. Only one capture is in flight at a
// time, which also guarantees onFrame is never called concurrently.
type captureState struct {
	onFrame  func(Frame)
	interval time.Duration

	// resize returns the stream size the window needs now, or zero sizes
	// when the bounds cannot be read. configWidth and configHeight are the
	// size the configuration currently carries.
	resize                    func() (int, int)
	configWidth, configHeight int

	done    chan struct{}
	loop    sync.WaitGroup
	pending sync.WaitGroup

	inFlight atomic.Bool
	stopped  atomic.Bool
	seq      atomic.Uint64
	calls    atomic.Uint64
	frames   atomic.Uint64
	lastErr  atomic.Pointer[string]
}

func newCaptureState(onFrame func(Frame), fps int) *captureState {
	return &captureState{
		onFrame:  onFrame,
		interval: pollInterval(fps),
		done:     make(chan struct{}),
	}
}

// pollInterval maps a requested frame rate to the polling period, with a
// floor so a one-shot screenshot is never requested more often than the
// mirror can use it. A non-positive fps falls back to defaultPollFPS.
func pollInterval(fps int) time.Duration {
	if fps <= 0 {
		fps = defaultPollFPS
	}
	interval := time.Second / time.Duration(fps)
	if interval < minPollInterval {
		return minPollInterval
	}
	return interval
}

// beginCapture claims the single in-flight slot. It returns false while a
// previous screenshot is still being delivered, and the tick is skipped.
func (s *captureState) beginCapture() bool {
	return s.inFlight.CompareAndSwap(false, true)
}

func (s *captureState) endCapture() {
	s.inFlight.Store(false)
}

// run polls until stop closes done. The first capture happens immediately so
// the mirror shows content without waiting a full interval.
func (s *captureState) run(filter, config objc.ID) {
	defer s.loop.Done()
	s.capture(filter, config)
	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()
	nextSizeCheck := time.Now().Add(sizeCheckInterval)
	for {
		select {
		case <-s.done:
			return
		case now := <-ticker.C:
			if !now.Before(nextSizeCheck) {
				nextSizeCheck = now.Add(sizeCheckInterval)
				s.refreshSize(config)
			}
			s.capture(filter, config)
		}
	}
}

// nextSize reports a new configuration size when the window changed and no
// capture is reading the configuration. It records the size so the next
// check does not rewrite the same values.
func (s *captureState) nextSize() (width, height int, changed bool) {
	if s.resize == nil || s.stopped.Load() || s.inFlight.Load() {
		return 0, 0, false
	}
	width, height = s.resize()
	if width <= 0 || height <= 0 ||
		(width == s.configWidth && height == s.configHeight) {
		return 0, 0, false
	}
	s.configWidth, s.configHeight = width, height
	return width, height, true
}

// refreshSize updates the configuration when the mirrored window changed
// size. It runs only between captures, so no screenshot is reading the
// configuration while its width and height change.
func (s *captureState) refreshSize(config objc.ID) {
	width, height, changed := s.nextSize()
	if !changed {
		return
	}
	config.Send(selSetWidth, int64(width))
	config.Send(selSetHeight, int64(height))
	if capturelog.Enabled() {
		capturelog.Logf("native-resize config=%dx%d", width, height)
	}
}

// capture asks SCScreenshotManager for one frame. The call returns
// immediately; the completion block converts the sample buffer and delivers
// it. A capture that is still in flight makes the next tick a no-op.
func (s *captureState) capture(filter, config objc.ID) {
	if s.stopped.Load() || !s.beginCapture() {
		return
	}
	s.pending.Add(1)
	call := s.calls.Add(1)
	debug := capturelog.Enabled() && capturelog.Sampled(call)

	block := objc.NewBlock(func(_ objc.Block, sampleBuffer objc.ID, nsErr objc.ID) {
		defer s.pending.Done()
		defer s.endCapture()

		var (
			frame   Frame
			status  frameStatusValues
			ok      bool
			reason  string
			message string
		)
		withPool(func() {
			if nsErr != 0 {
				message = nsErrorDescription(nsErr)
				return
			}
			if sampleBuffer == 0 {
				message = "SCScreenshotManager returned no sample buffer"
				return
			}
			status = sampleFrameStatus(uintptr(sampleBuffer))
			if !frameStatusAllowed(status) {
				reason = "status"
				return
			}
			frame, ok, reason = copyPixelBufferResult(uintptr(sampleBuffer))
		})

		if message != "" {
			s.lastErr.Store(&message)
			if debug {
				capturelog.Logf("native-poll call=%d err=%s", call, message)
			}
			return
		}
		if !ok {
			if debug {
				capturelog.Logf("native-poll call=%d status=%s copy=fail reason=%s",
					call, describeFrameStatus(status), reason)
			}
			return
		}
		if s.stopped.Load() {
			return
		}
		frame.Seq = s.seq.Add(1)
		s.frames.Add(1)
		s.lastErr.Store(nil)
		if debug {
			capturelog.Logf("native-poll call=%d seq=%d w=%d h=%d status=%s",
				call, frame.Seq, frame.W, frame.H, describeFrameStatus(status))
		}
		s.onFrame(frame)
	})

	// Autorelease the temporaries the class method creates on this goroutine.
	withPool(func() {
		objc.ID(objc.GetClass("SCScreenshotManager")).Send(selCaptureSampleBuffer, filter, config, block)
	})
	block.Release()
}

// stop halts polling and waits for an in-flight capture so its completion can
// safely finish before the caller releases the filter and configuration. It
// reports false when the completion did not arrive before completionTimeout;
// the caller then leaves the objects owned by ScreenCaptureKit rather than
// freeing them out from under a pending call.
func (s *captureState) stop() bool {
	s.stopped.Store(true)
	close(s.done)
	s.loop.Wait()

	finished := make(chan struct{})
	go func() {
		s.pending.Wait()
		close(finished)
	}()
	select {
	case <-finished:
		if capturelog.Enabled() {
			capturelog.Logf("native-stop frames=%d calls=%d lastErr=%s",
				s.frames.Load(), s.calls.Load(), s.lastErrText())
		}
		return true
	case <-time.After(completionTimeout):
		return false
	}
}

func (s *captureState) lastErrText() string {
	if message := s.lastErr.Load(); message != nil {
		return *message
	}
	return "none"
}

// describeFrameStatus renders the SCFrameStatus attachment for diagnostics.
func describeFrameStatus(values frameStatusValues) string {
	if values == nil {
		return "absent"
	}
	status, present := values.FrameStatus()
	if !present {
		return "present value=?"
	}
	return fmt.Sprintf("present value=%d", status)
}

// copyPixelBufferResult copies one NV12 CVPixelBuffer into a fresh frame, or
// names the guard that rejected the sample. The reason is a static string, so
// a successful copy allocates nothing extra.
func copyPixelBufferResult(sampleBuffer uintptr) (Frame, bool, string) {
	api, err := media()
	if err != nil {
		return Frame{}, false, "media"
	}
	pixelBuffer := api.sampleBufferGetImageBuffer(sampleBuffer)
	if pixelBuffer == 0 {
		return Frame{}, false, "imageBuffer"
	}
	if api.pixelBufferLockBaseAddress(pixelBuffer, pixelBufferLockReadOnly) != 0 {
		return Frame{}, false, "lock"
	}
	defer api.pixelBufferUnlockBaseAddress(pixelBuffer, pixelBufferLockReadOnly)

	if api.pixelBufferGetPixelFormat(pixelBuffer) != pixelFormatNV12 {
		return Frame{}, false, "pixelFormat"
	}
	width := int(api.pixelBufferGetWidth(pixelBuffer))
	height := int(api.pixelBufferGetHeight(pixelBuffer))
	if width < minFrameSide || height < minFrameSide {
		return Frame{W: width, H: height}, false, "minSide"
	}

	yStride := int(api.pixelBufferGetBytesPerRowOfPlane(pixelBuffer, 0))
	uvStride := int(api.pixelBufferGetBytesPerRowOfPlane(pixelBuffer, 1))
	yBase := api.pixelBufferGetBaseAddressOfPlane(pixelBuffer, 0)
	uvBase := api.pixelBufferGetBaseAddressOfPlane(pixelBuffer, 1)
	cw, ch := (width+1)/2, (height+1)/2
	if width <= 0 || height <= 0 || yBase == 0 || uvBase == 0 ||
		yStride < width || uvStride < 2*cw || uvStride%2 != 0 {
		return Frame{W: width, H: height}, false, "layout"
	}
	if yStride > math.MaxInt/height || uvStride > math.MaxInt/ch {
		return Frame{W: width, H: height}, false, "layout"
	}

	y, ok := copyPlane(goBytes(yBase, yStride*height), yStride, height, width)
	if !ok {
		return Frame{W: width, H: height}, false, "yPlane"
	}
	uv, ok := copyPlane(goBytes(uvBase, uvStride*ch), uvStride, ch, 2*cw)
	if !ok {
		return Frame{W: width, H: height}, false, "uvPlane"
	}
	return Frame{Y: y, UV: uv, YStride: yStride, UVStride: uvStride, W: width, H: height}, true, ""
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

// copyPlane copies one plane of rows rows, rowBytes of them each, into a
// fresh Go buffer that keeps the row stride. src must contain stride*rows
// bytes.
func copyPlane(src []byte, stride, rows, rowBytes int) ([]byte, bool) {
	if rows <= 0 || rowBytes <= 0 || stride < rowBytes || stride <= 0 ||
		rows > math.MaxInt/stride || len(src) < stride*rows {
		return nil, false
	}
	dst := make([]byte, stride*rows)
	for y := range rows {
		copy(dst[y*stride:y*stride+rowBytes], src[y*stride:y*stride+rowBytes])
	}
	return dst, true
}

// nsErrorDescription renders an NSError for diagnostics. When its description
// selectors are unavailable it falls back to the raw pointer.
func nsErrorDescription(id objc.ID) string {
	if id == 0 {
		return "<nil>"
	}
	var text string
	withPool(func() {
		if respondsTo(id, selLocalizedDescription) {
			text = objcString(id.Send(selLocalizedDescription))
		}
		if text == "" && respondsTo(id, selDescription) {
			text = objcString(id.Send(selDescription))
		}
	})
	if text == "" {
		return fmt.Sprintf("<raw %#x>", uintptr(id))
	}
	return text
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

func (b *backend) StartCapture(windowID uint32, fps, maxWidth int, onFrame func(Frame)) (func(), error) {
	if onFrame == nil {
		return nil, errors.New("onFrame callback is required")
	}
	capturelog.Check()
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
	if maxWidth <= 0 {
		maxWidth = defaultMaxWidth
	}

	shareableWindow, scale, err := shareableContentWindow(windowID)
	if err != nil {
		return nil, err
	}

	filterClass := objc.GetClass("SCContentFilter")
	configClass := objc.GetClass("SCStreamConfiguration")
	if filterClass == 0 || configClass == 0 {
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
	config.Send(selSetPixelFormat, pixelFormatNV12)
	// 420v carries no matrix of its own; screen content is BT.709.
	if respondsTo(config, selSetColorMatrix) {
		if matrix := cfKey(yuvMatrixBT709); matrix != 0 {
			config.Send(selSetColorMatrix, matrix)
		}
	}
	config.Send(selSetCapturesAudio, false)
	if respondsTo(config, selSetIgnoreShadows) {
		config.Send(selSetIgnoreShadows, true)
	}

	state := newCaptureState(onFrame, fps)
	state.configWidth, state.configHeight = configWidth, configHeight
	// A window resize changes its point size without changing the display
	// scale, so the configuration follows the live bounds while the capture
	// runs. The read happens on the capture goroutine, never concurrently
	// with a configured screenshot.
	state.resize = func() (int, int) {
		current, err := b.lookupWindow(windowID)
		if err != nil || current.W < minStreamSide || current.H < minStreamSide {
			// A minimized or closing window has no usable bounds; keep the
			// last configuration instead of shrinking to placeholders.
			return 0, 0
		}
		return streamSize(current.W, current.H, scale, maxWidth)
	}
	if capturelog.Enabled() {
		readWidth := objc.Send[int64](config, selWidth)
		readHeight := objc.Send[int64](config, selHeight)
		readDepth := objc.Send[int64](config, selQueueDepth)
		readFormat := objc.Send[uint32](config, selPixelFormat)
		capturelog.Logf("native-start window=%d points=%.1fx%.1f scale=%.3f config=%dx%d readback=width:%d height:%d queueDepth:%d pixelFormat:%#x interval_ms=%.1f",
			windowID, window.W, window.H, scale, configWidth, configHeight,
			readWidth, readHeight, readDepth, readFormat,
			float64(state.interval)/float64(time.Millisecond))
	}

	state.loop.Add(1)
	go state.run(filter, config)

	var stopOnce sync.Once
	stop := func() {
		stopOnce.Do(func() {
			if !state.stop() {
				// The pending capture may still touch the filter and
				// configuration; leaking beats freeing them under ScreenCaptureKit.
				if capturelog.Enabled() {
					capturelog.Logf("native-stop timeout: leaving filter/config alive")
				}
				return
			}
			releaseObject(filter)
			releaseObject(config)
		})
	}
	return stop, nil
}
