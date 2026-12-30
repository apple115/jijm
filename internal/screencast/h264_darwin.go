//go:build darwin && !ios

package screencast

import (
	"encoding/binary"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
)

const (
	frameworkVideoToolbox = "/System/Library/Frameworks/VideoToolbox.framework/VideoToolbox"

	codecTypeH264 = 0x61766331

	codecTypeHEVC = 0x68766331

	cfNumberSInt32  = 3
	cfNumberSInt64  = 4
	cfNumberFloat64 = 6

	h264EncodeTimeout = 5 * time.Second

	minH264Side = 2

	// Encoder rate/GOP policy. The GOP ceiling is effectively unbounded:
	// keyframes are produced only on demand (session start, size change,
	// pacer drop, or receiver request), never periodically. A periodic
	// IDR every ~2s is a large bitrate spike receiver-side (measured
	// 38-62x a P-frame for HEVC) that stalls constrained links.
	encoderGOPMaxFrames  = 7200
	encoderGOPMaxSeconds = 240

	// The encoder aims below the delivery target so pacer bursts and
	// keyframe spikes have headroom; DataRateLimits hard-caps the
	// short-window rate the soft AverageBitRate otherwise overshoots
	// (incompressible content measured at 4-9x target without it).
	encoderBitrateHeadroom     = 0.80
	encoderMinBitrateBps       = 300_000
	encoderDataRateWindowSec   = 0.5
	encoderDataRateBurstFactor = 1.5
)

type h264Config struct {
	Width   int
	Height  int
	FPS     int
	Bitrate int
	Hevc    bool
}

type h264Encoder struct {
	width   int
	height  int
	fps     int
	bitrate int

	session         unsafe.Pointer
	nextPTS         int64
	pending         chan h264Output // encoded outputs, drained by the delivery goroutine
	forceProperties unsafe.Pointer
	forceNext       atomic.Bool
	hevc            bool
	stop            chan struct{} // closed by Close: delivery goroutine exits
	stopOnce        sync.Once
}

func (e *h264Encoder) mediaType() string {
	if e.hevc {
		return "video/hevc"
	}
	return "video/h264"
}

type h264Output struct {
	data     []byte
	keyframe bool
	err      error
}

// h264Sessions maps the encoder pointer passed as the VideoToolbox output
// callback refcon back to its encoder. The refcon must be a real heap
// pointer: passing a small integer id made GC treat it as an invalid
// pointer on the callback stack ("invalid pointer found on stack").
var (
	h264Sessions   sync.Map // *h264Encoder -> *h264Encoder
	h264Callback   uintptr
	h264CallbackMu sync.Once
)

func pointerFromUintptr(value uintptr) unsafe.Pointer {
	return *(*unsafe.Pointer)(unsafe.Pointer(&value))
}

func uintptrFromPointer(pointer unsafe.Pointer) uintptr {
	return *(*uintptr)(unsafe.Pointer(&pointer))
}

func h264CallbackAddress() uintptr {
	h264CallbackMu.Do(func() {
		h264Callback = purego.NewCallback(h264OutputCallback)
	})
	return h264Callback
}

// kVTEncodeInfo_FrameDropped (VTCompressionSession.h): the encoder
// dropped this frame instead of exceeding its rate limits. A dropped
// P-frame breaks the reference chain, so the caller must force the
// next frame to be a keyframe and continue, not fail the session.
const vtEncodeInfoFrameDropped = 1 << 1

func h264OutputCallback(refcon unsafe.Pointer, _ unsafe.Pointer, status int32, infoFlags uint32, sampleBuffer unsafe.Pointer) {
	encoder := (*h264Encoder)(refcon)
	if _, ok := h264Sessions.Load(encoder); !ok {
		return
	}
	var out h264Output
	if infoFlags&vtEncodeInfoFrameDropped != 0 {
		out = h264Output{err: ErrFrameDropped}
	} else {
		out = encoder.readOutput(status, sampleBuffer)
	}
	// Never block the VideoToolbox callback: if the delivery side is
	// too far behind, drop this output and force the next submitted
	// frame to be a keyframe (the chain loses this frame either way).
	select {
	case encoder.pending <- out:
	default:
		encoder.forceNext.Store(true)
	}
}

type cmTime struct {
	Value     int64
	Timescale int32
	Flags     uint32
	Epoch     int64
}

const cmTimeFlagsValid = 1

func newH264Encoder(cfg h264Config) (*h264Encoder, error) {
	if cfg.Width < minH264Side || cfg.Height < minH264Side || cfg.FPS <= 0 {
		return nil, fmt.Errorf("h264: invalid size %dx%d at %d fps", cfg.Width, cfg.Height, cfg.FPS)
	}
	if cfg.Bitrate <= 0 {
		cfg.Bitrate = 1_000_000
	}
	api, err := videoToolboxAPI()
	if err != nil {
		return nil, err
	}
	encoder := &h264Encoder{
		width:   cfg.Width,
		height:  cfg.Height,
		fps:     cfg.FPS,
		bitrate: cfg.Bitrate,
		pending: make(chan h264Output, 8),
		stop:    make(chan struct{}),
		hevc:    cfg.Hevc,
	}
	h264Sessions.Store(encoder, encoder)

	codecType := uint32(codecTypeH264)
	if cfg.Hevc {
		codecType = codecTypeHEVC
	}
	var session unsafe.Pointer
	status := api.compressionSessionCreate(nil, int32(cfg.Width), int32(cfg.Height),
		codecType, nil, nil, nil, h264CallbackAddress(), unsafe.Pointer(encoder), &session)
	if status != 0 || session == nil {
		h264Sessions.Delete(encoder)
		return nil, fmt.Errorf("h264: VTCompressionSessionCreate failed (%d)", status)
	}
	encoder.session = session
	if err := encoder.configure(api); err != nil {
		encoder.Close()
		return nil, err
	}
	return encoder, nil
}

func (api *vtAPI) profileLevel(e *h264Encoder) unsafe.Pointer {
	if e.hevc {
		return api.hevcMainAutoLevel
	}
	return api.mainAutoLevel
}

func (e *h264Encoder) configure(api *vtAPI) error {
	type property struct {
		key      unsafe.Pointer
		value    unsafe.Pointer
		critical bool
		release  bool
		describe string
	}
	fps := api.numberInt32(int32(e.fps))
	gop := api.numberInt32(encoderGOPMaxFrames)
	// Frame delay count adds encoder-side buffering latency. Zero for
	// H.264 and HEVC up to 1440p; only large HEVC frames need one
	// frame of delay to sustain throughput.
	delayFrames := int32(0)
	if e.hevc && e.width*e.height > 2560*1440 {
		delayFrames = 1
	}
	delay := api.numberInt32(delayFrames)
	duration := api.numberFloat64(encoderGOPMaxSeconds)
	rate := api.numberInt64(int64(effectiveEncoderBitrateBps(e.bitrate)))
	properties := []property{
		{key: api.keyRealTime, value: api.booleanTrue, critical: true, describe: "RealTime"},
		{key: api.keyAllowFrameReordering, value: api.booleanFalse, critical: true, describe: "AllowFrameReordering"},
		{key: api.keyProfileLevel, value: api.profileLevel(e), critical: false, describe: "ProfileLevel"},
		{key: api.keyExpectedFrameRate, value: fps, release: true, describe: "ExpectedFrameRate"},
		{key: api.keyMaxKeyFrameInterval, value: gop, release: true, describe: "MaxKeyFrameInterval"},
		{key: api.keyMaxKeyFrameIntervalDuration, value: duration, release: true, describe: "MaxKeyFrameIntervalDuration"},

		{key: api.keyMaxFrameDelayCount, value: delay, release: true, describe: "MaxFrameDelayCount"},
		{key: api.keyPrioritizeSpeed, value: api.booleanTrue, describe: "PrioritizeEncodingSpeedOverQuality"},
		{key: api.keyAverageBitRate, value: rate, release: true, describe: "AverageBitRate"},
	}
	defer func() {
		for _, p := range properties {
			if p.release && p.value != nil {
				api.cf.release(p.value)
			}
		}
	}()
	for _, p := range properties {
		if p.value == nil {
			if p.critical {
				return fmt.Errorf("h264: cannot build the %s property", p.describe)
			}
			continue
		}
		if status := api.setProperty(e.session, p.key, p.value); status != 0 && p.critical {
			return fmt.Errorf("h264: setting %s failed (%d)", p.describe, status)
		}
	}
	// Hard short-window cap; failure is non-fatal (some profiles reject it).
	_ = e.applyDataRateLimits(api, e.bitrate)
	keys := []unsafe.Pointer{api.keyForceKeyFrame}
	values := []unsafe.Pointer{api.booleanTrue}
	e.forceProperties = api.cf.dictionaryCreate(nil, &keys[0], &values[0], 1,
		api.dictKeyCallbacks, api.dictValueCallbacks)
	if e.forceProperties == nil {
		return errors.New("h264: cannot build ForceKeyFrame properties")
	}
	return nil
}

// effectiveEncoderBitrateBps maps a delivery target bitrate to the rate
// the encoder should aim at: 80% of target, floored.
func effectiveEncoderBitrateBps(bps int) int {
	eff := int(float64(bps) * encoderBitrateHeadroom)
	if eff < encoderMinBitrateBps {
		return encoderMinBitrateBps
	}
	return eff
}

// applyDataRateLimits sets the DataRateLimits property:
// [maxBytes per window, window seconds]. The byte budget allows a
// burst factor over the effective bitrate within the window.
func (e *h264Encoder) applyDataRateLimits(api *vtAPI, bps int) error {
	if e.session == nil || api.keyDataRateLimits == nil || api.cf.arrayCreate == nil {
		return nil
	}
	eff := effectiveEncoderBitrateBps(bps)
	bytesLimit := int64(float64(eff) / 8 * encoderDataRateBurstFactor * encoderDataRateWindowSec)
	if bytesLimit < 30_000 {
		bytesLimit = 30_000
	}
	limitNum := api.numberInt64(bytesLimit)
	windowNum := api.numberFloat64(encoderDataRateWindowSec)
	if limitNum == nil || windowNum == nil {
		return errors.New("h264: cannot build DataRateLimits values")
	}
	defer api.cf.release(limitNum)
	defer api.cf.release(windowNum)
	values := []unsafe.Pointer{limitNum, windowNum}
	arr := api.cf.arrayCreate(nil, &values[0], 2, api.arrayCallbacks)
	if arr == nil {
		return errors.New("h264: cannot build DataRateLimits array")
	}
	defer api.cf.release(arr)
	if status := api.setProperty(e.session, api.keyDataRateLimits, arr); status != 0 {
		return fmt.Errorf("h264: setting DataRateLimits failed (%d)", status)
	}
	return nil
}

func (e *h264Encoder) setBitrateBps(bps int) error {
	if bps < 1 {
		return fmt.Errorf("h264: invalid bitrate %d", bps)
	}
	e.bitrate = bps
	if e.session == nil {
		return nil
	}
	api, err := videoToolboxAPI()
	if err != nil {
		return err
	}
	rate := api.numberInt64(int64(effectiveEncoderBitrateBps(bps)))
	if rate == nil {
		return errors.New("h264: cannot build AverageBitRate value")
	}
	defer api.cf.release(rate)
	if status := api.setProperty(e.session, api.keyAverageBitRate, rate); status != 0 {
		return fmt.Errorf("h264: setting AverageBitRate failed (%d)", status)
	}
	_ = e.applyDataRateLimits(api, bps)
	return nil
}

// submit hands one pixel buffer to VideoToolbox without waiting for
// the encoded output; delivery happens asynchronously via the output
// callback into e.pending (drained by the capture pipeline's delivery
// goroutine). The encoder retains the pixel buffer until it is done
// with it, so the caller may release its reference right after submit.
func (e *h264Encoder) submit(pixelBuffer unsafe.Pointer) error {
	api, err := videoToolboxAPI()
	if err != nil {
		return err
	}
	if e.session == nil {
		return errors.New("h264: session is closed")
	}
	pts := e.nextPTS
	e.nextPTS++
	var properties unsafe.Pointer
	if pts == 0 || e.forceNext.Swap(false) {
		properties = e.forceProperties
	}
	ptsTime := cmTime{Value: pts, Timescale: int32(e.fps), Flags: cmTimeFlagsValid}
	var infoFlags uint32
	status := api.encodeFrame(e.session, pixelBuffer, ptsTime, cmTime{}, properties, nil, &infoFlags)
	if status != 0 {
		return fmt.Errorf("h264: VTCompressionSessionEncodeFrame failed (%d)", status)
	}
	return nil
}

// encode is the synchronous wrapper used by tests and the encoder
// benchmark: submit one frame and wait for its output.
func (e *h264Encoder) encode(pixelBuffer unsafe.Pointer) ([]byte, bool, error) {
	if err := e.submit(pixelBuffer); err != nil {
		return nil, false, err
	}
	select {
	case out := <-e.pending:
		if out.err != nil {
			return nil, false, out.err
		}
		return out.data, out.keyframe, nil
	case <-time.After(h264EncodeTimeout):
		e.forceNext.Store(true)
		return nil, false, errors.New("h264: VideoToolbox did not return a frame")
	}
}

func (e *h264Encoder) Close() {
	e.stopOnce.Do(func() { close(e.stop) })
	session := e.session
	e.session = nil
	h264Sessions.Delete(e)
	if api, err := videoToolboxAPI(); err == nil {
		if session != nil {
			api.completeFrames(session, cmTime{})
			api.invalidate(session)
			api.cf.release(session)
		}
		if e.forceProperties != nil {
			api.cf.release(e.forceProperties)
		}
	}
	e.forceProperties = nil
}

func (e *h264Encoder) readOutput(status int32, sampleBuffer unsafe.Pointer) h264Output {
	if status != 0 {
		return h264Output{err: fmt.Errorf("h264: encode status %d", status)}
	}
	api, err := videoToolboxAPI()
	if err != nil {
		return h264Output{err: err}
	}
	if sampleBuffer == nil || api.dataIsReady(sampleBuffer) == 0 {
		return h264Output{err: errors.New("h264: sample buffer is not ready")}
	}
	block := api.sampleGetDataBuffer(sampleBuffer)
	if block == nil {
		return h264Output{err: errors.New("h264: sample has no data buffer")}
	}
	size := api.blockDataLength(block)
	if size <= 0 {
		return h264Output{err: errors.New("h264: sample data is empty")}
	}
	data := make([]byte, size)
	if status := api.blockCopyData(block, 0, size, unsafe.Pointer(&data[0])); status != 0 {
		return h264Output{err: fmt.Errorf("h264: CMBlockBufferCopyDataBytes failed (%d)", status)}
	}
	accessUnit := h264AVCC(data)
	keyframe := h264IsKeyframe(api, sampleBuffer)
	if keyframe {
		format := api.sampleGetFormatDescription(sampleBuffer)
		if format == nil {
			return h264Output{err: errors.New("h264: keyframe has no format description")}
		}
		if e.hevc {
			vps, sps, pps, ok := hevcParameterSets(api, format)
			if !ok {
				return h264Output{err: errors.New("hevc: keyframe is missing VPS, SPS or PPS")}
			}
			accessUnit = hevcKeyframePayload(accessUnit, vps, sps, pps)
		} else {
			sps, pps, ok := h264ParameterSets(api, format)
			if !ok {
				return h264Output{err: errors.New("h264: keyframe is missing SPS or PPS")}
			}
			accessUnit = h264KeyframePayload(accessUnit, sps, pps)
		}
	}
	return h264Output{data: accessUnit, keyframe: keyframe}
}

func h264IsKeyframe(api *vtAPI, sampleBuffer unsafe.Pointer) bool {
	attachments := api.sampleGetAttachments(sampleBuffer, 0)
	if attachments == nil || api.cf.arrayGetCount(attachments) <= 0 {
		return true
	}
	dict := api.cf.arrayGetValue(attachments, 0)
	if dict == nil {
		return true
	}
	value := api.cf.dictionaryGetValue(dict, api.keyNotSync)
	if value == nil || api.cf.getTypeID(value) != api.cf.booleanTypeID() {
		return true
	}
	return api.cf.booleanGetValue(value) == 0
}

func h264ParameterSets(api *vtAPI, format unsafe.Pointer) (sps, pps []byte, ok bool) {
	read := func(index int) ([]byte, bool) {
		var pointer unsafe.Pointer
		var size, count int
		var headerLength int32
		if status := api.parameterSet(format, index, &pointer, &size, &count, &headerLength); status != 0 ||
			pointer == nil || size <= 0 || size > 0xffff {
			return nil, false
		}
		return append([]byte(nil), unsafe.Slice((*byte)(pointer), size)...), true
	}
	sps, ok = read(0)
	if !ok {
		return nil, nil, false
	}
	pps, ok = read(1)
	if !ok {
		return nil, nil, false
	}
	return sps, pps, true
}

func joinParameterSets(accessUnit []byte, sets ...[]byte) []byte {
	size := len(accessUnit)
	for _, set := range sets {
		size += 2 + len(set)
	}
	out := make([]byte, 0, size)
	var length [2]byte
	for _, set := range sets {
		binary.BigEndian.PutUint16(length[:], uint16(len(set)))
		out = append(out, length[:]...)
		out = append(out, set...)
	}
	out = append(out, accessUnit...)
	return out
}

func h264KeyframePayload(accessUnit, sps, pps []byte) []byte {
	return joinParameterSets(accessUnit, sps, pps)
}

func hevcKeyframePayload(accessUnit, vps, sps, pps []byte) []byte {
	return joinParameterSets(accessUnit, vps, sps, pps)
}

func hevcParameterSets(api *vtAPI, format unsafe.Pointer) (vps, sps, pps []byte, ok bool) {
	read := func(index int) ([]byte, bool) {
		var pointer unsafe.Pointer
		var size, count int
		var headerLength int32
		if status := api.hevcParameterSet(format, index, &pointer, &size, &count, &headerLength); status != 0 ||
			pointer == nil || size <= 0 || size > 0xffff {
			return nil, false
		}
		return append([]byte(nil), unsafe.Slice((*byte)(pointer), size)...), true
	}
	vps, ok = read(0)
	if !ok {
		return nil, nil, nil, false
	}
	sps, ok = read(1)
	if !ok {
		return nil, nil, nil, false
	}
	pps, ok = read(2)
	if !ok {
		return nil, nil, nil, false
	}
	return vps, sps, pps, true
}

func h264AVCC(data []byte) []byte {
	if len(data) < 5 {
		return data
	}
	offset := 0
	valid := true
	for offset+4 <= len(data) {
		length := int(binary.BigEndian.Uint32(data[offset:]))
		if length <= 0 || offset+4+length > len(data) {
			valid = false
			break
		}
		offset += 4 + length
	}
	if valid && offset == len(data) {
		return data
	}

	startCode := func(pos int) int {
		if pos+3 > len(data) {
			return 0
		}
		if data[pos] == 0 && data[pos+1] == 0 {
			if data[pos+2] == 1 {
				return 3
			}
			if data[pos+2] == 0 && pos+4 <= len(data) && data[pos+3] == 1 {
				return 4
			}
		}
		return 0
	}
	if startCode(0) == 0 {
		return data
	}
	var positions []int
	for index := 0; index+3 < len(data); {
		if size := startCode(index); size > 0 {
			positions = append(positions, index, size)
			index += size + 1
			continue
		}
		index++
	}

	starts := make([]struct{ offset, size int }, 0, len(positions)/2)
	for i := 0; i+1 < len(positions); i += 2 {
		starts = append(starts, struct{ offset, size int }{positions[i], positions[i+1]})
	}
	if len(starts) == 0 {
		return data
	}
	var out []byte
	for index, start := range starts {
		begin := start.offset + start.size
		end := len(data)
		if index+1 < len(starts) {
			end = starts[index+1].offset
		}
		for end > begin && data[end-1] == 0 {
			end--
		}
		if end <= begin {
			continue
		}
		var header [4]byte
		binary.BigEndian.PutUint32(header[:], uint32(end-begin))
		out = append(out, header[:]...)
		out = append(out, data[begin:end]...)
	}
	if len(out) == 0 {
		return data
	}
	return out
}

type cfBindings struct {
	release          func(ref unsafe.Pointer)
	stringCreate     func(allocator unsafe.Pointer, value string, encoding uint32) unsafe.Pointer
	numberCreate     func(allocator unsafe.Pointer, typ int32, value unsafe.Pointer) unsafe.Pointer
	dictionaryCreate func(allocator unsafe.Pointer, keys *unsafe.Pointer, values *unsafe.Pointer,
		count int, keyCallbacks, valueCallbacks unsafe.Pointer) unsafe.Pointer
	arrayCreate func(allocator unsafe.Pointer, values *unsafe.Pointer,
		numValues int, callbacks unsafe.Pointer) unsafe.Pointer
	booleanGetValue    func(ref unsafe.Pointer) uint8
	arrayGetCount      func(ref unsafe.Pointer) int
	arrayGetValue      func(ref unsafe.Pointer, index int) unsafe.Pointer
	dictionaryGetValue func(dict, key unsafe.Pointer) unsafe.Pointer
	getTypeID          func(ref unsafe.Pointer) uintptr
	booleanTypeID      func() uintptr
}

type vtAPI struct {
	cf cfBindings

	compressionSessionCreate func(allocator unsafe.Pointer, width, height int32, codecType uint32,
		encoderSpec, imageAttributes, compressedAllocator unsafe.Pointer,
		outputCallback uintptr, refcon unsafe.Pointer, sessionOut *unsafe.Pointer) int32
	setProperty func(session, key, value unsafe.Pointer) int32
	encodeFrame func(session, imageBuffer unsafe.Pointer, pts, duration cmTime,
		frameProperties, sourceRefcon unsafe.Pointer, infoFlags *uint32) int32
	completeFrames func(session unsafe.Pointer, untilPresentationTimeStamp cmTime) int32
	invalidate     func(session unsafe.Pointer)

	dataIsReady                func(sampleBuffer unsafe.Pointer) uint8
	sampleGetDataBuffer        func(sampleBuffer unsafe.Pointer) unsafe.Pointer
	blockDataLength            func(blockBuffer unsafe.Pointer) int
	blockCopyData              func(blockBuffer unsafe.Pointer, offset, length int, destination unsafe.Pointer) int32
	sampleGetFormatDescription func(sampleBuffer unsafe.Pointer) unsafe.Pointer
	sampleGetAttachments       func(sampleBuffer unsafe.Pointer, createIfNecessary uint8) unsafe.Pointer
	parameterSet               func(format unsafe.Pointer, index int, pointerOut *unsafe.Pointer,
		sizeOut, countOut *int, headerLengthOut *int32) int32
	hevcParameterSet func(format unsafe.Pointer, index int, pointerOut *unsafe.Pointer,
		sizeOut, countOut *int, headerLengthOut *int32) int32

	booleanTrue        unsafe.Pointer
	booleanFalse       unsafe.Pointer
	dictKeyCallbacks   unsafe.Pointer
	dictValueCallbacks unsafe.Pointer
	arrayCallbacks     unsafe.Pointer

	keyRealTime                    unsafe.Pointer
	keyAllowFrameReordering        unsafe.Pointer
	keyProfileLevel                unsafe.Pointer
	keyExpectedFrameRate           unsafe.Pointer
	keyMaxKeyFrameInterval         unsafe.Pointer
	keyMaxKeyFrameIntervalDuration unsafe.Pointer
	keyMaxFrameDelayCount          unsafe.Pointer
	keyPrioritizeSpeed             unsafe.Pointer
	keyAverageBitRate              unsafe.Pointer
	keyDataRateLimits              unsafe.Pointer
	keyForceKeyFrame               unsafe.Pointer
	keyNotSync                     unsafe.Pointer

	mainAutoLevel     unsafe.Pointer
	hevcMainAutoLevel unsafe.Pointer
}

func (api *vtAPI) numberInt32(value int32) unsafe.Pointer {
	return api.cf.numberCreate(nil, cfNumberSInt32, unsafe.Pointer(&value))
}

func (api *vtAPI) numberInt64(value int64) unsafe.Pointer {
	return api.cf.numberCreate(nil, cfNumberSInt64, unsafe.Pointer(&value))
}

func (api *vtAPI) numberFloat64(value float64) unsafe.Pointer {
	return api.cf.numberCreate(nil, cfNumberFloat64, unsafe.Pointer(&value))
}

var (
	vtOnce sync.Once
	vtVal  vtAPI
	vtErr  error
)

func videoToolboxAPI() (*vtAPI, error) {
	vtOnce.Do(loadVideoToolbox)
	if vtErr != nil {
		return nil, vtErr
	}
	return &vtVal, nil
}

func loadVideoToolbox() {
	vtErr = loadVideoToolboxOnce(&vtVal)
}

func loadVideoToolboxOnce(api *vtAPI) error {
	cfHandle, err := openFramework(frameworkCoreFoundation)
	if err != nil {
		return err
	}
	cmHandle, err := openFramework(frameworkCoreMedia)
	if err != nil {
		return err
	}
	vtHandle, err := openFramework(frameworkVideoToolbox)
	if err != nil {
		return err
	}
	binds := []struct {
		handle uintptr
		name   string
		fn     any
	}{
		{cfHandle, "CFRelease", &api.cf.release},
		{cfHandle, "CFStringCreateWithCString", &api.cf.stringCreate},
		{cfHandle, "CFNumberCreate", &api.cf.numberCreate},
		{cfHandle, "CFDictionaryCreate", &api.cf.dictionaryCreate},
		{cfHandle, "CFArrayCreate", &api.cf.arrayCreate},
		{cfHandle, "CFBooleanGetValue", &api.cf.booleanGetValue},
		{cfHandle, "CFArrayGetCount", &api.cf.arrayGetCount},
		{cfHandle, "CFArrayGetValueAtIndex", &api.cf.arrayGetValue},
		{cfHandle, "CFDictionaryGetValue", &api.cf.dictionaryGetValue},
		{cfHandle, "CFGetTypeID", &api.cf.getTypeID},
		{cfHandle, "CFBooleanGetTypeID", &api.cf.booleanTypeID},

		{vtHandle, "VTCompressionSessionCreate", &api.compressionSessionCreate},
		{vtHandle, "VTSessionSetProperty", &api.setProperty},
		{vtHandle, "VTCompressionSessionEncodeFrame", &api.encodeFrame},
		{vtHandle, "VTCompressionSessionCompleteFrames", &api.completeFrames},
		{vtHandle, "VTCompressionSessionInvalidate", &api.invalidate},

		{cmHandle, "CMSampleBufferDataIsReady", &api.dataIsReady},
		{cmHandle, "CMSampleBufferGetDataBuffer", &api.sampleGetDataBuffer},
		{cmHandle, "CMBlockBufferGetDataLength", &api.blockDataLength},
		{cmHandle, "CMBlockBufferCopyDataBytes", &api.blockCopyData},
		{cmHandle, "CMSampleBufferGetFormatDescription", &api.sampleGetFormatDescription},
		{cmHandle, "CMSampleBufferGetSampleAttachmentsArray", &api.sampleGetAttachments},
		{cmHandle, "CMVideoFormatDescriptionGetH264ParameterSetAtIndex", &api.parameterSet},
		{cmHandle, "CMVideoFormatDescriptionGetHEVCParameterSetAtIndex", &api.hevcParameterSet},
	}
	for _, bind := range binds {
		if err := bindFunc(bind.handle, bind.name, bind.fn); err != nil {
			return err
		}
	}

	if api.booleanTrue, err = cfGlobal(cfHandle, "kCFBooleanTrue"); err != nil {
		return err
	}
	if api.booleanFalse, err = cfGlobal(cfHandle, "kCFBooleanFalse"); err != nil {
		return err
	}
	if api.dictKeyCallbacks, err = cfSymbol(cfHandle, "kCFTypeDictionaryKeyCallBacks"); err != nil {
		return err
	}
	if api.dictValueCallbacks, err = cfSymbol(cfHandle, "kCFTypeDictionaryValueCallBacks"); err != nil {
		return err
	}
	if api.arrayCallbacks, err = cfSymbol(cfHandle, "kCFTypeArrayCallBacks"); err != nil {
		return err
	}

	keys := []struct {
		target *unsafe.Pointer
		name   string
	}{
		{&api.keyRealTime, "RealTime"},
		{&api.keyAllowFrameReordering, "AllowFrameReordering"},
		{&api.keyProfileLevel, "ProfileLevel"},
		{&api.keyExpectedFrameRate, "ExpectedFrameRate"},
		{&api.keyMaxKeyFrameInterval, "MaxKeyFrameInterval"},
		{&api.keyMaxKeyFrameIntervalDuration, "MaxKeyFrameIntervalDuration"},
		{&api.keyMaxFrameDelayCount, "MaxFrameDelayCount"},
		{&api.keyPrioritizeSpeed, "PrioritizeEncodingSpeedOverQuality"},
		{&api.keyAverageBitRate, "AverageBitRate"},
		{&api.keyDataRateLimits, "DataRateLimits"},
		{&api.keyNotSync, "NotSync"},
	}
	for _, key := range keys {
		if *key.target = api.cf.stringCreate(nil, key.name, cfStringEncodingUTF8); *key.target == nil {
			return errors.New("h264: cannot create CFString " + key.name)
		}
	}

	api.keyForceKeyFrame, err = cfGlobal(vtHandle, "kVTEncodeFrameOptionKey_ForceKeyFrame")
	if err != nil {
		api.keyForceKeyFrame = api.cf.stringCreate(nil, "EncoderForceKeyframe", cfStringEncodingUTF8)
	}
	if api.keyForceKeyFrame == nil {
		return errors.New("h264: cannot resolve kVTEncodeFrameOptionKey_ForceKeyFrame")
	}
	api.mainAutoLevel = api.cf.stringCreate(nil, "H264_Main_AutoLevel", cfStringEncodingUTF8)
	if api.mainAutoLevel == nil {
		return errors.New("h264: cannot create encoder constants")
	}

	api.hevcMainAutoLevel = api.cf.stringCreate(nil, "HEVC_Main_AutoLevel", cfStringEncodingUTF8)
	return nil
}

func cfGlobal(handle uintptr, name string) (unsafe.Pointer, error) {
	address, err := purego.Dlsym(handle, name)
	if err != nil || address == 0 {
		return nil, fmt.Errorf("h264: %s: %w", name, err)
	}
	value := *(*uintptr)(pointerFromUintptr(address))
	if value == 0 {
		return nil, fmt.Errorf("h264: %s is nil", name)
	}
	return pointerFromUintptr(value), nil
}

func cfSymbol(handle uintptr, name string) (unsafe.Pointer, error) {
	address, err := purego.Dlsym(handle, name)
	if err != nil || address == 0 {
		return nil, fmt.Errorf("h264: %s: %w", name, err)
	}
	return pointerFromUintptr(address), nil
}
