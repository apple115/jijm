//go:build darwin && !ios

package screencast

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/ebitengine/purego/objc"
)

const (
	pixelFormatNV12      uint32 = 0x34323076
	pixelFormatBGRA      uint32 = 0x42475241
	captureTimeout              = 10 * time.Second
	windowPreviewTimeout        = 3 * time.Second
	// A captured frame older than this is stale: encoding and sending
	// it would only add latency behind newer content. Skip it and
	// force the next encoded frame to be a keyframe.
	staleCaptureFrameAge = 250 * time.Millisecond
)

type captureAPI struct {
	retain        func(unsafe.Pointer) unsafe.Pointer
	release       func(unsafe.Pointer)
	imageBuffer   func(unsafe.Pointer) unsafe.Pointer
	pixelWidth    func(unsafe.Pointer) int
	pixelHeight   func(unsafe.Pointer) int
	pixelFormat   func(unsafe.Pointer) uint32
	queueCreate   func(string, uintptr) objc.ID
	mainDisplayID func() uint32
	imageWidth    func(objc.ID) int
	imageHeight   func(objc.ID) int
	retainImage   func(objc.ID) objc.ID
	releaseImage  func(objc.ID)

	frameStatusKey unsafe.Pointer
	outputClass    objc.Class
	delegateClass  objc.Class
}

var loadCapture = sync.OnceValues(func() (*captureAPI, error) {
	api := &captureAPI{}
	sck, err := openFramework(frameworkScreenCaptureKit)
	if err != nil {
		return nil, err
	}
	const statusKey = "SCStreamFrameInfoStatus"
	api.frameStatusKey, err = cfGlobal(sck, statusKey)
	if err != nil {
		vt, err := videoToolboxAPI()
		if err != nil {
			return nil, err
		}
		api.frameStatusKey = vt.cf.stringCreate(nil, statusKey, cfStringEncodingUTF8)
		if api.frameStatusKey == nil {
			return nil, errors.New("cannot load SCStream frame status key")
		}
	}
	type binding struct {
		name   string
		target any
	}
	for _, framework := range []struct {
		path      string
		functions []binding
	}{
		{frameworkCoreFoundation, []binding{
			{"CFRetain", &api.retain}, {"CFRelease", &api.release},
		}},
		{frameworkCoreMedia, []binding{
			{"CMSampleBufferGetImageBuffer", &api.imageBuffer},
		}},
		{frameworkCoreVideo, []binding{
			{"CVPixelBufferGetWidth", &api.pixelWidth}, {"CVPixelBufferGetHeight", &api.pixelHeight},
			{"CVPixelBufferGetPixelFormatType", &api.pixelFormat},
		}},
		{frameworkCoreGraphics, []binding{
			{"CGMainDisplayID", &api.mainDisplayID},
			{"CGImageGetWidth", &api.imageWidth}, {"CGImageGetHeight", &api.imageHeight},
			{"CGImageRetain", &api.retainImage}, {"CGImageRelease", &api.releaseImage},
		}},
		{frameworkAppKit, nil},
		{"/usr/lib/libSystem.B.dylib", []binding{
			{"dispatch_queue_create", &api.queueCreate},
		}},
	} {
		handle, err := openFramework(framework.path)
		if err != nil {
			return nil, err
		}
		for _, fn := range framework.functions {
			if err := bindFunc(handle, fn.name, fn.target); err != nil {
				return nil, err
			}
		}
	}

	outputMethod := objc.RegisterName("stream:didOutputSampleBuffer:ofType:")
	outputProtocol := objc.GetProtocol("SCStreamOutput")
	if outputProtocol == nil {
		outputProtocol = objc.AllocateProtocol("SCStreamOutput")
		if outputProtocol == nil {
			return nil, errors.New("cannot load SCStreamOutput protocol")
		}
		outputProtocol.AddMethodDescription(outputMethod, "v@:@^vq", false, true)
		outputProtocol.Register()
	}
	api.outputClass, err = objc.RegisterClass("JijmScreenCastOutput", objc.GetClass("NSObject"),
		[]*objc.Protocol{outputProtocol}, nil, []objc.MethodDef{{Cmd: outputMethod, Fn: receiveSample}})
	if err != nil {
		return nil, err
	}
	delegateMethod := objc.RegisterName("stream:didStopWithError:")
	api.delegateClass, err = objc.RegisterClass("JijmScreenCastDelegate", objc.GetClass("NSObject"),
		nil, nil, []objc.MethodDef{{Cmd: delegateMethod, Fn: receiveStreamError}})
	return api, err
})

type pixelFrame struct {
	buffer        unsafe.Pointer
	width, height int
	at            time.Time // set by offer(): when capture delivered it
}

type captureOutput struct {
	api     *captureAPI
	mu      sync.Mutex
	pending pixelFrame
	wake    chan struct{}
	failed  chan error
	closed  bool
	aspect  float64
	region  *Region
	crop    bool
	bitrate int
}

var captureOutputs sync.Map
var selIntegerValue = objc.RegisterName("integerValue")

var captureDelegates sync.Map

func receiveStreamError(self objc.ID, _ objc.SEL, _ objc.ID, nsErr objc.ID) {
	value, ok := captureDelegates.Load(self)
	if !ok {
		return
	}
	output := value.(*captureOutput)
	withPool(func() {
		err := objcError(nsErr)
		if err == nil {
			err = errors.New("screen capture stopped")
		}
		select {
		case output.failed <- err:
		default:
		}
	})
}

func receiveSample(self objc.ID, _ objc.SEL, _ objc.ID, sample unsafe.Pointer, kind int64) {
	value, ok := captureOutputs.Load(self)
	if !ok || kind != 0 || sample == nil {
		return
	}
	output := value.(*captureOutput)
	api := output.api
	vt, err := videoToolboxAPI()
	if err != nil {
		return
	}
	attachments := vt.sampleGetAttachments(sample, 0)
	if attachments == nil || vt.cf.arrayGetCount(attachments) == 0 {
		return
	}
	dict := vt.cf.arrayGetValue(attachments, 0)
	if dict == nil {
		return
	}
	status := vt.cf.dictionaryGetValue(dict, api.frameStatusKey)
	if status == nil {
		return
	}
	code := objc.Send[int64](objc.ID(uintptrFromPointer(status)), selIntegerValue)
	if code != 0 && code != 4 {
		return
	}
	buffer := api.imageBuffer(sample)
	if buffer == nil || api.pixelFormat(buffer) != pixelFormatNV12 {
		return
	}
	width, height := api.pixelWidth(buffer), api.pixelHeight(buffer)
	if width < 16 || height < 16 {
		return
	}
	output.offer(pixelFrame{buffer: buffer, width: width, height: height})
}

func (o *captureOutput) offer(frame pixelFrame) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.closed {
		return
	}
	frame.buffer = o.api.retain(frame.buffer)
	if frame.at.IsZero() {
		frame.at = time.Now()
	}
	if o.pending.buffer != nil {
		o.api.release(o.pending.buffer)
	}
	o.pending = frame
	select {
	case o.wake <- struct{}{}:
	default:
	}
}

func (o *captureOutput) take() pixelFrame {
	o.mu.Lock()
	defer o.mu.Unlock()
	frame := o.pending
	o.pending = pixelFrame{}
	return frame
}

func (o *captureOutput) close() {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.closed = true
	if o.pending.buffer != nil {
		o.api.release(o.pending.buffer)
		o.pending = pixelFrame{}
	}
}

func Available() bool {
	api, err := loadCapture()
	return err == nil && api.mainDisplayID() != 0 && screenRecordingAllowed()
}

func RequestRecording() bool {
	return requestScreenRecordingAccess()
}

func capture(ctx context.Context, config Config, deliver func(context.Context, Frame) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	api, err := loadCapture()
	if err != nil {
		return err
	}
	if !screenRecordingAllowed() {
		return errors.New("Mac GUI requires Screen Recording permission")
	}
	if _, err := videoToolboxAPI(); err != nil {
		return err
	}

	output := &captureOutput{api: api, wake: make(chan struct{}, 1), failed: make(chan error, 1)}
	var stop func()
	withPool(func() { stop, err = api.start(ctx, config, output) })
	if err != nil {
		return err
	}
	defer withPool(stop)

	var encoder *h264Encoder
	var cropper *windowCropper
	var lastEncodedBytes atomic.Int64
	// subCtx bounds delivery work: cancelling it unblocks pacer sleeps
	// in the delivery goroutine so capture can wait for it to exit.
	// Exactly one delivery goroutine calls deliver at a time (the
	// previous one is stopped and awaited before a new encoder starts).
	subCtx, cancelSub := context.WithCancel(ctx)
	var deliverDone chan struct{}
	// fatalCh carries fatal delivery/encode errors from per-encoder
	// delivery goroutines back to the submit loop below.
	fatalCh := make(chan error, 1)
	startDeliver := func(enc *h264Encoder, region *Region, aspect float64) chan struct{} {
		done := make(chan struct{})
		go func() {
			defer close(done)
			for {
				select {
				case <-enc.stop:
					return
				case out := <-enc.pending:
					if out.err != nil {
						if errors.Is(out.err, ErrFrameDropped) {
							enc.forceNext.Store(true)
							continue
						}
						select {
						case fatalCh <- out.err:
						default:
						}
						return
					}
					lastEncodedBytes.Store(int64(len(out.data)))
					if err := deliver(subCtx, Frame{Data: out.data, Width: enc.width, Height: enc.height,
						Keyframe: out.keyframe, Region: region, SourceAspect: aspect, MediaType: enc.mediaType()}); err != nil {
						if errors.Is(err, ErrFrameDropped) {
							enc.forceNext.Store(true)
							continue
						}
						if subCtx.Err() != nil {
							return
						}
						select {
						case fatalCh <- err:
						default:
						}
						return
					}
				}
			}
		}()
		return done
	}
	defer func() {
		cancelSub()
		if encoder != nil {
			encoder.Close()
		}
		if deliverDone != nil {
			<-deliverDone
		}
		if cropper != nil {
			cropper.close()
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-output.failed:
			return err
		case err := <-fatalCh:
			return err
		case <-output.wake:
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		frame := output.take()
		if frame.buffer == nil {
			continue
		}
		region := output.region
		captureBuffer := frame.buffer
		if output.crop {
			if cropper == nil {
				cropper, err = newWindowCropper(api)
			}
			if err == nil {
				frame, region, err = cropper.crop(frame, *output.region)
			}
			if err != nil {
				api.release(captureBuffer)
				return err
			}
		}
		if encoder == nil || encoder.width != frame.width || encoder.height != frame.height {
			if encoder != nil {
				encoder.Close()
				if deliverDone != nil {
					<-deliverDone // old delivery goroutine must exit before a new one starts
				}
			}
			encoder, err = newH264Encoder(h264Config{
				Width: frame.width, Height: frame.height, FPS: config.FPS, Bitrate: output.bitrate,
				Hevc: config.Codec == "hevc",
			})
			if err != nil && config.Codec == "hevc" {

				encoder, err = newH264Encoder(h264Config{
					Width: frame.width, Height: frame.height, FPS: config.FPS, Bitrate: output.bitrate,
				})
			}
			if err != nil {
				api.release(captureBuffer)
				return err
			}
			deliverDone = startDeliver(encoder, region, output.aspect)
		}
		if config.Control.ConsumeKeyFrameRequest() {
			encoder.forceNext.Store(true)
		}
		if bps, changed := config.Control.TakeBitrateBps(encoder.bitrate); changed {
			_ = encoder.setBitrateBps(bps)
		}
		if !encoder.forceNext.Load() {
			// Pre-encode skips: the frame never enters the encoder, so
			// the next encoded P-frame still references the last sent
			// frame — no keyframe needed (unlike post-encode drops).
			// 1) Frame-rate adaptation: skip by mod under queue delay.
			if config.Control.ShouldSkipFrame() {
				api.release(captureBuffer)
				continue
			}
			// 2) Stale frames and frames the pacer would certainly drop:
			// encoding them wastes encoder time.
			estimate := int(lastEncodedBytes.Load())
			if estimate <= 0 && encoder.fps > 0 {
				estimate = encoder.bitrate / 8 / encoder.fps
			}
			stale := !frame.at.IsZero() && time.Since(frame.at) > staleCaptureFrameAge
			if stale || (estimate > 0 && !config.Control.ShouldEncode(estimate)) {
				api.release(captureBuffer)
				continue
			}
		}
		// Async submit: VideoToolbox encodes in the background and the
		// per-encoder delivery goroutine paces/writes outputs, so this
		// loop keeps capturing at source rate instead of stalling
		// behind encode+pacer+write. VT retains the pixel buffer.
		if err := encoder.submit(frame.buffer); err != nil {
			api.release(captureBuffer)
			return err
		}
		api.release(captureBuffer)
	}
}

type cgRect struct {
	X, Y, Width, Height float64
}

type windowSource struct {
	candidate windowCandidate
	filter    objc.ID
}

func (api *captureAPI) start(ctx context.Context, config Config, output *captureOutput) (func(), error) {
	filter, width, height, err := api.contentFilter(ctx, config.WindowID, config.DisplayID)
	if err != nil {
		return nil, err
	}
	defer releaseObject(filter)
	streamConfig := objc.ID(objc.GetClass("SCStreamConfiguration")).Send(selNew)
	if streamConfig == 0 {
		return nil, errors.New("cannot create SCStreamConfiguration")
	}
	defer releaseObject(streamConfig)

	pointWidth, pointHeight := width, height
	if config.WindowID == 0 {
		pointScale := objc.RegisterName("pointPixelScale")
		if objc.Send[bool](filter, objc.RegisterName("respondsToSelector:"), pointScale) {
			if scale := float64(objc.Send[float32](filter, pointScale)); scale > 0 {
				width, height = width*scale, height*scale
			}
		}
	}
	output.aspect = width / height
	fullPixelsWide, fullPixelsHigh := int(width), int(height)
	scale := math.Min(1, float64(config.MaxWidth)/math.Max(width, height))
	pixelsWide, pixelsHigh := max(16, int(width*scale)&^1), max(16, int(height*scale)&^1)
	if viewport := config.Viewport; viewport != nil {
		r := viewport.Region
		output.region = &r
		switch {
		case r.IsFull():
			pixelsWide, pixelsHigh = viewport.Dimensions(width, height)
		case config.WindowID == 0:

			streamConfig.Send(objc.RegisterName("setSourceRect:"), cgRect{
				X: r.X * pointWidth, Y: r.Y * pointHeight,
				Width: r.Width * pointWidth, Height: r.Height * pointHeight,
			})
			pixelsWide, pixelsHigh = viewport.Dimensions(width*r.Width, height*r.Height)
		default:

			output.crop = true
			scale := math.Min(1, math.Min(2560/math.Max(width, height),
				math.Min(float64(viewport.PixelsWide)/(width*r.Width), float64(viewport.PixelsHigh)/(height*r.Height))))
			pixelsWide, pixelsHigh = max(16, int(width*scale)&^1), max(16, int(height*scale)&^1)
		}
	}
	output.bitrate = config.Bitrate
	if config.Viewport != nil && config.WindowID == 0 {

		output.bitrate = scaledViewportBitrate(config.Bitrate,
			fullPixelsWide, fullPixelsHigh, pixelsWide, pixelsHigh)
	}
	streamConfig.Send(objc.RegisterName("setWidth:"), pixelsWide)
	streamConfig.Send(objc.RegisterName("setHeight:"), pixelsHigh)
	streamConfig.Send(objc.RegisterName("setMinimumFrameInterval:"), cmTime{Value: 1, Timescale: int32(config.FPS), Flags: cmTimeFlagsValid})
	streamConfig.Send(objc.RegisterName("setQueueDepth:"), 5)
	streamConfig.Send(objc.RegisterName("setPixelFormat:"), pixelFormatNV12)
	streamConfig.Send(objc.RegisterName("setColorMatrix:"), objc.ID(objc.GetClass("NSString")).Send(
		objc.RegisterName("stringWithUTF8String:"), "ITU_R_709_2"))

	// Hide the system cursor when the client renders a local cursor overlay.
	streamConfig.Send(objc.RegisterName("setShowsCursor:"), !config.HideCursor)
	if config.WindowID != 0 {
		ignoreShadows := objc.RegisterName("setIgnoreShadowsSingleWindow:")
		if objc.Send[bool](streamConfig, objc.RegisterName("respondsToSelector:"), ignoreShadows) {
			streamConfig.Send(ignoreShadows, true)
		}
	}

	delegate := objc.ID(api.delegateClass).Send(selNew)
	if delegate == 0 {
		return nil, errors.New("cannot create SCStream delegate")
	}
	stream := objc.ID(objc.GetClass("SCStream")).Send(selAlloc).Send(
		objc.RegisterName("initWithFilter:configuration:delegate:"), filter, streamConfig, delegate)
	if stream == 0 {
		releaseObject(delegate)
		return nil, errors.New("cannot create SCStream")
	}
	receiver := objc.ID(api.outputClass).Send(selNew)
	queue := api.queueCreate("jijm.screencast.capture", 0)
	cleanup := func() {
		captureOutputs.Delete(receiver)
		captureDelegates.Delete(delegate)
		output.close()
		releaseObject(stream)
		releaseObject(receiver)
		releaseObject(queue)
		releaseObject(delegate)
	}
	if receiver == 0 || queue == 0 {
		cleanup()
		return nil, errors.New("cannot create screen capture output")
	}
	captureOutputs.Store(receiver, output)
	captureDelegates.Store(delegate, output)
	var nsErr objc.ID
	if !objc.Send[bool](stream, objc.RegisterName("addStreamOutput:type:sampleHandlerQueue:error:"),
		receiver, int64(0), queue, unsafe.Pointer(&nsErr)) {
		err := objcError(nsErr)
		if err == nil {
			err = errors.New("ScreenCaptureKit refused the output")
		}
		cleanup()
		return nil, fmt.Errorf("add screen capture output: %w", err)
	}

	started := streamOperation(stream, "startCaptureWithCompletionHandler:")
	stop := func() {
		output.close()
		stopped := streamOperation(stream, "stopCaptureWithCompletionHandler:")
		select {
		case <-stopped:
			cleanup()
		case <-time.After(captureTimeout):
			go func() {
				<-stopped
				withPool(cleanup)
			}()
		}
	}
	ctx, cancel := context.WithTimeout(ctx, captureTimeout)
	defer cancel()
	select {
	case err := <-started:
		if err != nil {
			cleanup()
			return nil, err
		}
		return stop, nil
	case <-ctx.Done():
		output.close()
		go func() {
			err := <-started
			withPool(func() {
				if err != nil {
					cleanup()
					return
				}
				stop()
			})
		}()
		return nil, ctx.Err()
	}
}

func streamOperation(stream objc.ID, selector string) <-chan error {
	done := make(chan error, 1)
	block := objc.NewBlock(func(_ objc.Block, nsErr objc.ID) {
		withPool(func() { done <- objcError(nsErr) })
	})
	stream.Send(objc.RegisterName(selector), block)
	block.Release()
	return done
}

type captureSource struct {
	filter        objc.ID
	width, height float64
}

func shareableContent[T any](
	ctx context.Context,
	excludingDesktopWindows bool,
	onScreenWindowsOnly bool,
	read func(objc.ID) (T, error),
	release func(T),
) (T, error) {
	type result struct {
		value T
		err   error
	}
	ctx, cancel := context.WithTimeout(ctx, captureTimeout)
	defer cancel()
	results := make(chan result)
	block := objc.NewBlock(func(_ objc.Block, content, nsErr objc.ID) {
		withPool(func() {
			res := result{err: objcError(nsErr)}
			if res.err == nil && content == 0 {
				res.err = errors.New("ScreenCaptureKit returned no shareable content")
			}
			if res.err == nil {
				res.value, res.err = read(content)
			}
			select {
			case results <- res:
			case <-ctx.Done():
				if release != nil {
					release(res.value)
				}
			}
		})
	})
	objc.ID(objc.GetClass("SCShareableContent")).Send(
		objc.RegisterName("getShareableContentExcludingDesktopWindows:onScreenWindowsOnly:completionHandler:"),
		excludingDesktopWindows, onScreenWindowsOnly, block)
	block.Release()
	select {
	case res := <-results:
		return res.value, res.err
	case <-ctx.Done():
		var zero T
		return zero, ctx.Err()
	}
}

func (api *captureAPI) contentFilter(ctx context.Context, windowID, displayID uint32) (objc.ID, float64, float64, error) {
	source, err := shareableContent(ctx, true, false, func(content objc.ID) (captureSource, error) {
		filter, width, height, err := api.selectSource(content, windowID, displayID)
		return captureSource{filter, width, height}, err
	}, func(source captureSource) { releaseObject(source.filter) })
	return source.filter, source.width, source.height, err
}

func Windows(ctx context.Context) ([]Window, error) {
	if !Available() {
		return nil, errors.New("Mac GUI requires Screen Recording permission")
	}
	var windows []Window
	var err error
	withPool(func() {
		api, loadErr := loadCapture()
		if loadErr != nil {
			err = loadErr
			return
		}
		var windowSources []windowSource
		windowSources, err = shareableContent(ctx, true, true, func(content objc.ID) ([]windowSource, error) {
			items := content.Send(objc.RegisterName("windows"))
			count := objc.Send[uint64](items, objc.RegisterName("count"))
			candidates := make([]windowCandidate, 0, count)
			windowsByID := make(map[uint32]objc.ID)
			for i := uint64(0); i < count; i++ {
				window := items.Send(objc.RegisterName("objectAtIndex:"), i)
				owner := window.Send(objc.RegisterName("owningApplication"))
				if owner == 0 || objc.Send[int64](window, objc.RegisterName("windowLayer")) != 0 {
					continue
				}
				frame := objc.Send[cgRect](window, objc.RegisterName("frame"))
				if frame.Width <= 0 || frame.Height <= 0 {
					continue
				}
				candidate := windowCandidate{
					ID:    objc.Send[uint32](window, objc.RegisterName("windowID")),
					Title: objcString(window.Send(objc.RegisterName("title"))),
					Owner: objcString(owner.Send(objc.RegisterName("applicationName"))),
					Width: int(frame.Width), Height: int(frame.Height),
				}
				if !capturableWindow(candidate) {
					continue
				}
				candidate.Title = trimWindowLabel(candidate.Title)
				candidate.Owner = trimWindowLabel(candidate.Owner)
				candidates = append(candidates, candidate)
				windowsByID[candidate.ID] = window
			}

			selected := selectWindowCandidates(candidates, 12)
			sources := make([]windowSource, 0, len(selected))
			for _, candidate := range selected {
				window := windowsByID[candidate.ID]
				if window == 0 {
					continue
				}
				filter := objc.ID(objc.GetClass("SCContentFilter")).Send(selAlloc)
				filter = filter.Send(objc.RegisterName("initWithDesktopIndependentWindow:"), window)
				if filter != 0 {
					sources = append(sources, windowSource{candidate: candidate, filter: filter})
				}
			}
			return sources, nil
		}, func(list []windowSource) {
			for _, source := range list {
				releaseObject(source.filter)
			}
		})
		if err != nil {
			return
		}
		defer func() {
			for _, source := range windowSources {
				releaseObject(source.filter)
			}
		}()

		sources := make([]Window, len(windowSources))
		for i, source := range windowSources {
			sources[i] = Window{
				ID:    source.candidate.ID,
				Title: source.candidate.Title,
				Owner: source.candidate.Owner,
			}
		}

		previewCtx, previewCancel := context.WithTimeout(ctx, windowPreviewTimeout)
		defer previewCancel()
		jobs := make(chan int)
		var workers sync.WaitGroup
		for range min(4, len(sources)) {
			workers.Add(1)
			go func() {
				defer workers.Done()
				for index := range jobs {
					if previewCtx.Err() != nil {
						return
					}
					withPool(func() {
						sources[index].Preview = api.windowPreview(previewCtx, windowSources[index].filter)
					})
				}
			}()
		}
	queuePreviews:
		for index := range sources {
			select {
			case jobs <- index:
			case <-previewCtx.Done():
				break queuePreviews
			}
		}
		close(jobs)
		workers.Wait()
		windows = windowsWithPreview(sources)
	})
	return windows, err
}

func (api *captureAPI) windowPreview(ctx context.Context, filter objc.ID) []byte {
	if err := ctx.Err(); err != nil {
		return nil
	}
	configuration := objc.ID(objc.GetClass("SCStreamConfiguration")).Send(selNew)
	if configuration == 0 {
		return nil
	}
	defer releaseObject(configuration)
	configuration.Send(objc.RegisterName("setWidth:"), 280)
	configuration.Send(objc.RegisterName("setHeight:"), 176)
	configuration.Send(objc.RegisterName("setScalesToFit:"), true)
	configuration.Send(objc.RegisterName("setPreservesAspectRatio:"), true)
	configuration.Send(objc.RegisterName("setPixelFormat:"), pixelFormatBGRA)
	configuration.Send(objc.RegisterName("setShowsCursor:"), false)
	if objc.Send[bool](configuration, objc.RegisterName("respondsToSelector:"),
		objc.RegisterName("setIgnoreShadowsSingleWindow:")) {
		configuration.Send(objc.RegisterName("setIgnoreShadowsSingleWindow:"), true)
	}
	return captureWindowImage(ctx, objc.GetClass("SCScreenshotManager"), filter, configuration, api)
}

func captureWindowImage(
	ctx context.Context,
	manager objc.Class,
	filter objc.ID,
	configuration objc.ID,
	api *captureAPI,
) []byte {
	type result struct {
		image objc.ID
		err   error
	}
	ctx, cancel := context.WithTimeout(ctx, captureTimeout)
	defer cancel()
	results := make(chan result)
	block := objc.NewBlock(func(_ objc.Block, image, nsErr objc.ID) {
		withPool(func() {
			res := result{err: objcError(nsErr)}
			if res.err == nil && image == 0 {
				res.err = errors.New("ScreenCaptureKit returned no window image")
			}
			if res.err == nil && image != 0 {
				res.image = api.retainImage(image)
			}
			select {
			case results <- res:
			case <-ctx.Done():
				api.releaseImage(res.image)
			}
		})
	})
	objc.ID(manager).Send(objc.RegisterName("captureImageWithFilter:configuration:completionHandler:"),
		filter, configuration, block)
	block.Release()
	select {
	case res := <-results:
		defer api.releaseImage(res.image)
		if res.err != nil || res.image == 0 {
			return nil
		}
		return encodeWindowPreview(res.image, api)
	case <-ctx.Done():
		return nil
	}
}

func encodeWindowPreview(image objc.ID, api *captureAPI) []byte {
	if image == 0 || api.imageWidth(image) < 16 || api.imageHeight(image) < 16 {
		return nil
	}
	rep := objc.ID(objc.GetClass("NSBitmapImageRep")).Send(
		objc.RegisterName("alloc")).Send(objc.RegisterName("initWithCGImage:"), image)
	if rep == 0 {
		return nil
	}
	defer releaseObject(rep)
	data := rep.Send(
		objc.RegisterName("representationUsingType:properties:"), uint64(3),
		objc.ID(objc.GetClass("NSDictionary")).Send(objc.RegisterName("dictionary")),
	)
	if data == 0 {
		return nil
	}
	length := objc.Send[uint64](data, objc.RegisterName("length"))
	if length < 32 || length > 256*1024 {
		return nil
	}
	ptr := data.Send(objc.RegisterName("bytes"))
	if ptr == 0 {
		return nil
	}
	preview := make([]byte, length)
	copy(preview, goBytes(uintptr(ptr), int(length)))
	return preview
}

func (api *captureAPI) selectSource(content objc.ID, windowID, displayID uint32) (objc.ID, float64, float64, error) {
	collection, identifier, wanted := "displays", "displayID", displayID
	if wanted == 0 {
		wanted = api.mainDisplayID()
	}
	if windowID != 0 {
		collection, identifier, wanted = "windows", "windowID", windowID
	}
	sources := content.Send(objc.RegisterName(collection))
	for i, count := uint64(0), objc.Send[uint64](sources, objc.RegisterName("count")); i < count; i++ {
		source := sources.Send(objc.RegisterName("objectAtIndex:"), i)
		if objc.Send[uint32](source, objc.RegisterName(identifier)) != wanted {
			continue
		}
		filter := objc.ID(objc.GetClass("SCContentFilter")).Send(selAlloc)
		if windowID == 0 {
			empty := objc.ID(objc.GetClass("NSArray")).Send(objc.RegisterName("array"))
			filter = filter.Send(objc.RegisterName("initWithDisplay:excludingWindows:"), source, empty)
		} else {
			filter = filter.Send(objc.RegisterName("initWithDesktopIndependentWindow:"), source)
		}
		if filter == 0 {
			break
		}
		var rect cgRect
		if windowID == 0 {
			rect.Width = float64(objc.Send[int64](source, objc.RegisterName("width")))
			rect.Height = float64(objc.Send[int64](source, objc.RegisterName("height")))
		} else {
			rect = objc.Send[cgRect](source, objc.RegisterName("frame"))
			pixelScale := objc.RegisterName("pointPixelScale")
			if objc.Send[bool](filter, objc.RegisterName("respondsToSelector:"), pixelScale) {
				scale := objc.Send[float32](filter, pixelScale)
				if scale > 0 {
					rect.Width *= float64(scale)
					rect.Height *= float64(scale)
				}
			}
		}
		if rect.Width <= 0 || rect.Height <= 0 {
			releaseObject(filter)
			break
		}
		return filter, rect.Width, rect.Height, nil
	}
	return 0, 0, 0, fmt.Errorf("screen capture source %d is unavailable", wanted)
}
