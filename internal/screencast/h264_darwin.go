//go:build darwin && !ios

package screencast

// H.264 encoding through VideoToolbox, called with purego (no cgo). The
// encoder takes a ScreenCaptureKit NV12 buffer and returns one AVCC access unit per
// call. Keyframes carry their SPS and PPS in front of the access unit:
//
//	uint16 BE SPS length | SPS | uint16 BE PPS length | PPS | AVCC access unit
//
// A decoder that joins late or reconnects can configure itself from any
// keyframe, which is why the phone always starts on one.
//
// The output callback runs on a VideoToolbox thread. It copies the sample's
// bytes before returning; the sample buffer itself is only valid during the
// callback. Encode holds at most one unclaimed output.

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

	// kCMVideoCodecType_H264 and kCVPixelFormatType_420YpCbCr8BiPlanarVideoRange.
	codecTypeH264 = 0x61766331 // 'avc1'
	// kCMVideoCodecType_HEVC.
	codecTypeHEVC = 0x68766331 // 'hvc1'

	// CFNumberType and CFStringEncoding values from CoreFoundation.
	cfNumberSInt32  = 3
	cfNumberSInt64  = 4
	cfNumberFloat64 = 6

	// h264EncodeTimeout bounds one Encode call. VideoToolbox normally
	// answers in milliseconds; a stall means the session is unusable and
	// the caller should restart it.
	h264EncodeTimeout = 5 * time.Second

	minH264Side = 2
)

// h264Config configures one encoder session. Width and height are the coded
// picture size; the caller scales first.
type h264Config struct {
	Width   int
	Height  int
	FPS     int
	Bitrate int
	Hevc    bool
}

// h264Encoder owns a VideoToolbox session on the capture goroutine.
type h264Encoder struct {
	id      uintptr
	width   int
	height  int
	fps     int
	bitrate int

	session         unsafe.Pointer
	nextPTS         int64
	pending         chan h264Output
	forceProperties unsafe.Pointer
	forceNext       bool // encode the next submitted picture as a keyframe
	hevc            bool
}

// mediaType is the wire media type for frames this encoder produces.
func (e *h264Encoder) mediaType() string {
	if e.hevc {
		return "video/hevc"
	}
	return "video/h264"
}

// h264Output is one encoded access unit as the callback saw it.
type h264Output struct {
	data     []byte
	keyframe bool
	err      error
}

var (
	h264Sessions   sync.Map // uintptr -> *h264Encoder
	h264SessionSeq atomic.Uintptr
	h264Callback   uintptr
	h264CallbackMu sync.Once
)

// pointerFromUintptr and uintptrFromPointer carry the session id through
// VideoToolbox's opaque refcon without handing C a Go heap pointer. The
// values are never dereferenced by Go.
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

// h264OutputCallback receives one encoded sample. It is called on a
// VideoToolbox thread; readOutput copies everything it needs.
func h264OutputCallback(refcon unsafe.Pointer, _ unsafe.Pointer, status int32, _ uint32, sampleBuffer unsafe.Pointer) {
	value, ok := h264Sessions.Load(uintptrFromPointer(refcon))
	if !ok {
		return
	}
	encoder := value.(*h264Encoder)
	out := encoder.readOutput(status, sampleBuffer)
	select {
	case encoder.pending <- out:
	default:
		// Encode drains this slot before submitting; a second output for
		// one input would break the one-frame contract, so drop it.
	}
}

// cmTime mirrors CoreMedia's CMTime. kCMTimeFlags_Valid is 1.
type cmTime struct {
	Value     int64
	Timescale int32
	Flags     uint32
	Epoch     int64
}

const cmTimeFlagsValid = 1

// newH264Encoder creates a real-time, no-B-frame Main profile session. It
// reports an error when VideoToolbox or its encoder is unavailable.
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
		id:      h264SessionSeq.Add(1),
		width:   cfg.Width,
		height:  cfg.Height,
		fps:     cfg.FPS,
		bitrate: cfg.Bitrate,
		pending: make(chan h264Output, 1),
		hevc:    cfg.Hevc,
	}
	h264Sessions.Store(encoder.id, encoder)

	codecType := uint32(codecTypeH264)
	if cfg.Hevc {
		codecType = codecTypeHEVC
	}
	var session unsafe.Pointer
	status := api.compressionSessionCreate(nil, int32(cfg.Width), int32(cfg.Height),
		codecType, nil, nil, nil, h264CallbackAddress(), pointerFromUintptr(encoder.id), &session)
	if status != 0 || session == nil {
		h264Sessions.Delete(encoder.id)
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

// configure sets the low-latency properties the phone stream relies on.
// Important properties must apply; cosmetic ones may be unsupported by a
// particular encoder without failing the session.
func (e *h264Encoder) configure(api *vtAPI) error {
	type property struct {
		key      unsafe.Pointer
		value    unsafe.Pointer
		critical bool
		release  bool
		describe string
	}
	fps := api.numberInt32(int32(e.fps))
	gop := api.numberInt32(int32(e.fps * 2))
	delay := api.numberInt32(1)
	duration := api.numberFloat64(2)
	rate := api.numberInt64(int64(e.bitrate))
	properties := []property{
		{key: api.keyRealTime, value: api.booleanTrue, critical: true, describe: "RealTime"},
		{key: api.keyAllowFrameReordering, value: api.booleanFalse, critical: true, describe: "AllowFrameReordering"},
		{key: api.keyProfileLevel, value: api.profileLevel(e), critical: false, describe: "ProfileLevel"},
		{key: api.keyExpectedFrameRate, value: fps, release: true, describe: "ExpectedFrameRate"},
		{key: api.keyMaxKeyFrameInterval, value: gop, release: true, describe: "MaxKeyFrameInterval"},
		{key: api.keyMaxKeyFrameIntervalDuration, value: duration, release: true, describe: "MaxKeyFrameIntervalDuration"},
		// A hardware encoder may not support this optional hint; RealTime
		// and AllowFrameReordering=false already keep the session at zero
		// frame delay.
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
	keys := []unsafe.Pointer{api.keyForceKeyFrame}
	values := []unsafe.Pointer{api.booleanTrue}
	e.forceProperties = api.cf.dictionaryCreate(nil, &keys[0], &values[0], 1,
		api.dictKeyCallbacks, api.dictValueCallbacks)
	if e.forceProperties == nil {
		return errors.New("h264: cannot build ForceKeyFrame properties")
	}
	return nil
}

// setBitrateBps retunes the running session's average bitrate. It must be
// called from the goroutine that calls encode (the capture loop), never
// concurrently with it.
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
	rate := api.numberInt64(int64(bps))
	if rate == nil {
		return errors.New("h264: cannot build AverageBitRate value")
	}
	defer api.cf.release(rate)
	if status := api.setProperty(e.session, api.keyAverageBitRate, rate); status != 0 {
		return fmt.Errorf("h264: setting AverageBitRate failed (%d)", status)
	}
	return nil
}

// Encode submits one picture and returns its AVCC access unit. It waits for
// the output callback, so at most one frame is in flight and no encoded
// picture can be overwritten.
func (e *h264Encoder) encode(pixelBuffer unsafe.Pointer) ([]byte, bool, error) {
	api, err := videoToolboxAPI()
	if err != nil {
		return nil, false, err
	}
	if e.session == nil {
		return nil, false, errors.New("h264: session is closed")
	}
	pts := e.nextPTS
	e.nextPTS++
	var properties unsafe.Pointer
	if pts == 0 || e.forceNext {
		properties = e.forceProperties
	}
	e.forceNext = false
	ptsTime := cmTime{Value: pts, Timescale: int32(e.fps), Flags: cmTimeFlagsValid}
	var infoFlags uint32
	status := api.encodeFrame(e.session, pixelBuffer, ptsTime, cmTime{}, properties, nil, &infoFlags)
	if status != 0 {
		return nil, false, fmt.Errorf("h264: VTCompressionSessionEncodeFrame failed (%d)", status)
	}
	select {
	case out := <-e.pending:
		if out.err != nil {
			return nil, false, out.err
		}
		return out.data, out.keyframe, nil
	case <-time.After(h264EncodeTimeout):
		return nil, false, errors.New("h264: VideoToolbox did not return a frame")
	}
}

// Close flushes pending frames, invalidates the session and releases it. It
// is idempotent.
func (e *h264Encoder) Close() {
	session := e.session
	e.session = nil
	h264Sessions.Delete(e.id)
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

// readOutput turns one callback sample into an AVCC access unit. It runs on
// the VideoToolbox thread and copies every byte it keeps.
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

// h264ParameterSets copies parameter set index 0 and 1 (SPS, PPS) out of the
// sample's format description.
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

// joinParameterSets prefixes an access unit with length-prefixed
// parameter sets (SPS/PPS for H.264; VPS/SPS/PPS for HEVC), the wire form
// every keyframe carries.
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

// hevcParameterSets copies parameter set indices 0 (VPS), 1 (SPS) and 2
// (PPS) out of the sample's format description.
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

// h264AVCC returns one access unit in AVCC form. VideoToolbox
// normally emits 4-byte length-prefixed NAL units already; a fallback
// encoder may emit Annex B, which is converted here.
//
// The naive "starts with 00 00 01" test is wrong for AVCC: a NAL of length
// 256..511 begins with 00 00 01 xx, exactly like a start code. The chain of
// lengths is validated first, and a buffer that already parses as AVCC is
// left alone.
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
	// Rebuild the positions as (offset, header size) pairs.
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

// ---------------------------------------------------------------------------
// Dynamic bindings

// cfBindings is the CoreFoundation subset the encoder needs.
type cfBindings struct {
	release          func(ref unsafe.Pointer)
	stringCreate     func(allocator unsafe.Pointer, value string, encoding uint32) unsafe.Pointer
	numberCreate     func(allocator unsafe.Pointer, typ int32, value unsafe.Pointer) unsafe.Pointer
	dictionaryCreate func(allocator unsafe.Pointer, keys *unsafe.Pointer, values *unsafe.Pointer,
		count int, keyCallbacks, valueCallbacks unsafe.Pointer) unsafe.Pointer
	booleanGetValue    func(ref unsafe.Pointer) uint8
	arrayGetCount      func(ref unsafe.Pointer) int
	arrayGetValue      func(ref unsafe.Pointer, index int) unsafe.Pointer
	dictionaryGetValue func(dict, key unsafe.Pointer) unsafe.Pointer
	getTypeID          func(ref unsafe.Pointer) uintptr
	booleanTypeID      func() uintptr
}

// vtAPI binds VideoToolbox, CoreMedia, CoreVideo and CoreFoundation.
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

	keyRealTime                    unsafe.Pointer
	keyAllowFrameReordering        unsafe.Pointer
	keyProfileLevel                unsafe.Pointer
	keyExpectedFrameRate           unsafe.Pointer
	keyMaxKeyFrameInterval         unsafe.Pointer
	keyMaxKeyFrameIntervalDuration unsafe.Pointer
	keyMaxFrameDelayCount          unsafe.Pointer
	keyPrioritizeSpeed             unsafe.Pointer
	keyAverageBitRate              unsafe.Pointer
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
		{&api.keyNotSync, "NotSync"},
	}
	for _, key := range keys {
		if *key.target = api.cf.stringCreate(nil, key.name, cfStringEncodingUTF8); *key.target == nil {
			return errors.New("h264: cannot create CFString " + key.name)
		}
	}
	// kVTEncodeFrameOptionKey_ForceKeyFrame is a framework global whose value
	// is "EncoderForceKeyframe", not the identifier VideoToolbox is called by.
	// A reconstructed "ForceKeyFrame" string is silently ignored as an unknown
	// frame option, which turns every forced frame after the first into a
	// P-frame. Read the real constant; fall back to its verified value only
	// when the symbol is missing.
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
	// Optional: without it the HEVC session falls back to the encoder's
	// default profile level; the property is non-critical in configure.
	api.hevcMainAutoLevel = api.cf.stringCreate(nil, "HEVC_Main_AutoLevel", cfStringEncodingUTF8)
	return nil
}

// cfGlobal reads a global variable holding a CFTypeRef.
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

// cfSymbol returns the address of a CoreFoundation global struct.
func cfSymbol(handle uintptr, name string) (unsafe.Pointer, error) {
	address, err := purego.Dlsym(handle, name)
	if err != nil || address == 0 {
		return nil, fmt.Errorf("h264: %s: %w", name, err)
	}
	return pointerFromUintptr(address), nil
}
