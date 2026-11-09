//go:build darwin

package native

// H.264 encoding through VideoToolbox, called with purego (no cgo). The
// encoder is fed NV12 planes directly and returns one AVCC access unit per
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

	// CFNumberType and CFStringEncoding values from CoreFoundation.
	cfNumberSInt32  = 3
	cfNumberSInt64  = 4
	cfNumberFloat64 = 6

	// kCVAttachmentMode_ShouldPropagate makes the color tags travel with
	// the picture into the encoder.
	attachmentModeShouldPropagate = 1

	// h264EncodeTimeout bounds one Encode call. VideoToolbox normally
	// answers in milliseconds; a stall means the session is unusable and
	// the caller should restart it.
	h264EncodeTimeout = 5 * time.Second

	minH264Side = 2
)

// NV12Frame is one picture for the encoder: a luma plane and an interleaved
// Cb/Cr plane, both with their own row strides. The encoder never retains
// the slices.
type NV12Frame struct {
	Y, UV             []byte
	YStride, UVStride int
	W, H              int
}

// H264Config configures one encoder session. Width and height are the coded
// picture size; the caller scales first.
type H264Config struct {
	Width   int
	Height  int
	FPS     int
	Bitrate int
}

// H264Encoder is one VideoToolbox compression session. Encode must not be
// called concurrently; ForceKeyframe and SetBitrate may be called from any
// goroutine.
type H264Encoder struct {
	id      uintptr
	width   int
	height  int
	fps     int
	bitrate int

	mu            sync.Mutex
	session       unsafe.Pointer
	closed        bool
	forceKeyframe bool
	nextPTS       int64
	pending       chan h264Output

	forceProperties unsafe.Pointer
}

// h264Output is one encoded access unit as the callback saw it.
type h264Output struct {
	data     []byte
	keyframe bool
	err      error
}

var (
	h264Sessions   sync.Map // uintptr -> *H264Encoder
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
	encoder := value.(*H264Encoder)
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

// NewH264Encoder creates a real-time, no-B-frame Main profile session. It
// reports an error when VideoToolbox or its encoder is unavailable, which is
// the caller's cue to fall back to JPEG.
func NewH264Encoder(cfg H264Config) (*H264Encoder, error) {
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
	encoder := &H264Encoder{
		id:      h264SessionSeq.Add(1),
		width:   cfg.Width,
		height:  cfg.Height,
		fps:     cfg.FPS,
		bitrate: cfg.Bitrate,
		pending: make(chan h264Output, 1),
	}
	h264Sessions.Store(encoder.id, encoder)

	var session unsafe.Pointer
	status := api.compressionSessionCreate(nil, int32(cfg.Width), int32(cfg.Height),
		codecTypeH264, nil, nil, nil, h264CallbackAddress(), pointerFromUintptr(encoder.id), &session)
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

// configure sets the low-latency properties the phone stream relies on.
// Important properties must apply; cosmetic ones may be unsupported by a
// particular encoder without failing the session.
func (e *H264Encoder) configure(api *vtAPI) error {
	type property struct {
		key      unsafe.Pointer
		value    unsafe.Pointer
		critical bool
		release  bool
		describe string
	}
	number32 := func(v int32) (unsafe.Pointer, bool) { return api.numberInt32(v), true }
	number64 := func(v int64) (unsafe.Pointer, bool) { return api.numberInt64(v), true }
	numberF := func(v float64) (unsafe.Pointer, bool) { return api.numberFloat64(v), true }
	fps32, _ := number32(int32(e.fps))
	gop, _ := number32(int32(e.fps * 2))
	delay, _ := number32(1)
	duration, _ := numberF(2)
	rate, _ := number64(int64(e.bitrate))
	properties := []property{
		{key: api.keyRealTime, value: api.booleanTrue, critical: true, describe: "RealTime"},
		{key: api.keyAllowFrameReordering, value: api.booleanFalse, critical: true, describe: "AllowFrameReordering"},
		{key: api.keyProfileLevel, value: api.mainAutoLevel, critical: false, describe: "ProfileLevel"},
		{key: api.keyExpectedFrameRate, value: fps32, release: true, describe: "ExpectedFrameRate"},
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

// ForceKeyframe asks the next encoded frame to be an IDR. A watcher that
// joins, or an encoder that restarted, calls this so the decoder has a
// complete reference immediately. The request is carried in the next
// Encode's frame properties as kVTEncodeFrameOptionKey_ForceKeyFrame.
func (e *H264Encoder) ForceKeyframe() {
	e.mu.Lock()
	e.forceKeyframe = true
	e.mu.Unlock()
}

// SetBitrate updates AverageBitRate. The encoder varies around it on its own.
func (e *H264Encoder) SetBitrate(bitsPerSecond int) error {
	bitsPerSecond = min(max(bitsPerSecond, 100_000), 20_000_000)
	api, err := videoToolboxAPI()
	if err != nil {
		return err
	}
	e.mu.Lock()
	session := e.session
	closed := e.closed
	e.mu.Unlock()
	if closed || session == nil {
		return errors.New("h264: session is closed")
	}
	value := api.numberInt64(int64(bitsPerSecond))
	defer api.cf.release(value)
	if status := api.setProperty(session, api.keyAverageBitRate, value); status != 0 {
		return fmt.Errorf("h264: setting AverageBitRate failed (%d)", status)
	}
	e.mu.Lock()
	e.bitrate = bitsPerSecond
	e.mu.Unlock()
	return nil
}

// Encode submits one picture and returns its AVCC access unit. It waits for
// the output callback, so at most one frame is in flight and no encoded
// picture can be overwritten.
func (e *H264Encoder) Encode(frame NV12Frame) ([]byte, bool, error) {
	if frame.W != e.width || frame.H != e.height {
		return nil, false, fmt.Errorf("h264: frame is %dx%d, session is %dx%d", frame.W, frame.H, e.width, e.height)
	}
	if !validNV12(frame) {
		return nil, false, errors.New("h264: malformed NV12 frame")
	}
	api, err := videoToolboxAPI()
	if err != nil {
		return nil, false, err
	}
	e.mu.Lock()
	session := e.session
	closed := e.closed
	forced := e.forceKeyframe
	e.forceKeyframe = false
	pts := e.nextPTS
	e.nextPTS++
	e.mu.Unlock()
	if closed || session == nil {
		return nil, false, errors.New("h264: session is closed")
	}

	pixelBuffer, err := e.createPixelBuffer(api, frame)
	if err != nil {
		return nil, false, err
	}
	defer api.cf.release(pixelBuffer)

	// Encode is serial, so the slot is empty; clearing it only protects
	// against a stale output from a timed-out earlier call.
	select {
	case <-e.pending:
	default:
	}
	var properties unsafe.Pointer
	if forced {
		properties = e.forceProperties
	}
	ptsTime := cmTime{Value: pts, Timescale: int32(e.fps), Flags: cmTimeFlagsValid}
	var infoFlags uint32
	status := api.encodeFrame(session, pixelBuffer, ptsTime, cmTime{}, properties, nil, &infoFlags)
	if status != 0 {
		e.ForceKeyframe()
		return nil, false, fmt.Errorf("h264: VTCompressionSessionEncodeFrame failed (%d)", status)
	}
	select {
	case out := <-e.pending:
		if out.err != nil {
			e.ForceKeyframe()
			return nil, false, out.err
		}
		return out.data, out.keyframe, nil
	case <-time.After(h264EncodeTimeout):
		e.ForceKeyframe()
		return nil, false, errors.New("h264: VideoToolbox did not return a frame")
	}
}

// Close flushes pending frames, invalidates the session and releases it. It
// is idempotent.
func (e *H264Encoder) Close() {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return
	}
	e.closed = true
	session := e.session
	e.session = nil
	e.mu.Unlock()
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

// createPixelBuffer allocates one 420v buffer, tags it BT.709 video range and
// copies the frame's planes into it. The caller owns the returned buffer.
func (e *H264Encoder) createPixelBuffer(api *vtAPI, frame NV12Frame) (unsafe.Pointer, error) {
	formatValue := api.numberInt32(int32(pixelFormatNV12))
	widthValue := api.numberInt32(int32(e.width))
	heightValue := api.numberInt32(int32(e.height))
	defer api.cf.release(formatValue)
	defer api.cf.release(widthValue)
	defer api.cf.release(heightValue)
	empty := api.cf.dictionaryCreate(nil, nil, nil, 0, api.dictKeyCallbacks, api.dictValueCallbacks)
	if empty == nil {
		return nil, errors.New("h264: cannot create IOSurfaceProperties")
	}
	defer api.cf.release(empty)
	keys := []unsafe.Pointer{api.keyPixelFormat, api.keyWidth, api.keyHeight, api.keyIOSurface}
	values := []unsafe.Pointer{formatValue, widthValue, heightValue, empty}
	attributes := api.cf.dictionaryCreate(nil, &keys[0], &values[0], len(keys),
		api.dictKeyCallbacks, api.dictValueCallbacks)
	if attributes == nil {
		return nil, errors.New("h264: cannot create pixel buffer attributes")
	}
	defer api.cf.release(attributes)

	var buffer unsafe.Pointer
	if status := api.pixelBufferCreate(nil, e.width, e.height, pixelFormatNV12, attributes, &buffer); status != 0 || buffer == nil {
		return nil, fmt.Errorf("h264: CVPixelBufferCreate failed (%d)", status)
	}
	api.setColorAttachment(buffer, api.keyYCbCrMatrix, api.valueBT709)
	api.setColorAttachment(buffer, api.keyColorPrimaries, api.valueBT709)
	api.setColorAttachment(buffer, api.keyTransferFunction, api.valueBT709)

	if status := api.lockBase(buffer, 0); status != 0 {
		api.cf.release(buffer)
		return nil, fmt.Errorf("h264: CVPixelBufferLockBaseAddress failed (%d)", status)
	}
	yBase := api.baseOfPlane(buffer, 0)
	uvBase := api.baseOfPlane(buffer, 1)
	yStride := api.bytesPerRow(buffer, 0)
	uvStride := api.bytesPerRow(buffer, 1)
	cw := (e.width + 1) / 2
	err := error(nil)
	if yBase == nil || uvBase == nil || yStride < e.width || uvStride < 2*cw {
		err = errors.New("h264: pixel buffer layout is unusable")
	} else {
		copyPlaneRows(yBase, yStride, frame.Y, frame.YStride, e.width, e.height)
		copyPlaneRows(uvBase, uvStride, frame.UV, frame.UVStride, 2*cw, (e.height+1)/2)
	}
	api.unlockBase(buffer, 0)
	if err != nil {
		api.cf.release(buffer)
		return nil, err
	}
	return buffer, nil
}

// readOutput turns one callback sample into an AVCC access unit. It runs on
// the VideoToolbox thread and copies every byte it keeps.
func (e *H264Encoder) readOutput(status int32, sampleBuffer unsafe.Pointer) h264Output {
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
	var lengthAtOffset, totalLength int
	var dataPointer unsafe.Pointer
	if status := api.blockGetDataPointer(block, 0, &lengthAtOffset, &totalLength, &dataPointer); status != 0 ||
		dataPointer == nil || totalLength <= 0 {
		return h264Output{err: fmt.Errorf("h264: CMBlockBufferGetDataPointer failed (%d)", status)}
	}
	accessUnit := h264AVCC(unsafe.Slice((*byte)(dataPointer), totalLength))
	keyframe := h264IsKeyframe(api, sampleBuffer)
	if keyframe {
		if format := api.sampleGetFormatDescription(sampleBuffer); format != nil {
			if sps, pps, ok := h264ParameterSets(api, format); ok {
				accessUnit = h264KeyframePayload(accessUnit, sps, pps)
			}
		}
	}
	return h264Output{data: accessUnit, keyframe: keyframe}
}

// validNV12 reports whether the frame's planes hold its picture.
func validNV12(frame NV12Frame) bool {
	if frame.W <= 0 || frame.H <= 0 || frame.YStride < frame.W || frame.UVStride <= 0 || frame.UVStride%2 != 0 {
		return false
	}
	cw, ch := (frame.W+1)/2, (frame.H+1)/2
	if frame.UVStride < 2*cw {
		return false
	}
	yNeed := int64(frame.YStride)*int64(frame.H-1) + int64(frame.W)
	uvNeed := int64(frame.UVStride)*int64(ch-1) + int64(2*cw)
	return int64(len(frame.Y)) >= yNeed && int64(len(frame.UV)) >= uvNeed
}

// copyPlaneRows copies rows of rowBytes from a Go slice with srcStride into
// a C buffer with dstStride. Both buffers must hold rows rows.
func copyPlaneRows(dst unsafe.Pointer, dstStride int, src []byte, srcStride, rowBytes, rows int) {
	target := unsafe.Slice((*byte)(dst), dstStride*rows)
	for y := range rows {
		copy(target[y*dstStride:y*dstStride+rowBytes], src[y*srcStride:y*srcStride+rowBytes])
	}
}

// h264IsKeyframe reads the NotSync attachment: absent means an IDR.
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

// h264KeyframePayload prefixes an access unit with length-prefixed SPS and
// PPS, the wire form every keyframe carries.
func h264KeyframePayload(accessUnit, sps, pps []byte) []byte {
	out := make([]byte, 0, 4+len(sps)+len(pps)+len(accessUnit))
	var length [2]byte
	binary.BigEndian.PutUint16(length[:], uint16(len(sps)))
	out = append(out, length[:]...)
	out = append(out, sps...)
	binary.BigEndian.PutUint16(length[:], uint16(len(pps)))
	out = append(out, length[:]...)
	out = append(out, pps...)
	out = append(out, accessUnit...)
	return out
}

// h264AVCC returns a copy of one access unit in AVCC form. VideoToolbox
// normally emits 4-byte length-prefixed NAL units already; a fallback
// encoder may emit Annex B, which is converted here.
//
// The naive "starts with 00 00 01" test is wrong for AVCC: a NAL of length
// 256..511 begins with 00 00 01 xx, exactly like a start code. The chain of
// lengths is validated first, and a buffer that already parses as AVCC is
// left alone.
func h264AVCC(data []byte) []byte {
	if len(data) < 5 {
		return append([]byte(nil), data...)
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
		return append([]byte(nil), data...)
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
		return append([]byte(nil), data...)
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
		return append([]byte(nil), data...)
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
		return append([]byte(nil), data...)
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

	dataIsReady         func(sampleBuffer unsafe.Pointer) uint8
	sampleGetDataBuffer func(sampleBuffer unsafe.Pointer) unsafe.Pointer
	blockGetDataPointer func(blockBuffer unsafe.Pointer, offset int,
		lengthAtOffset, totalLength *int, dataPointer *unsafe.Pointer) int32
	sampleGetFormatDescription func(sampleBuffer unsafe.Pointer) unsafe.Pointer
	sampleGetAttachments       func(sampleBuffer unsafe.Pointer, createIfNecessary uint8) unsafe.Pointer
	parameterSet               func(format unsafe.Pointer, index int, pointerOut *unsafe.Pointer,
		sizeOut, countOut *int, headerLengthOut *int32) int32

	pixelBufferCreate func(allocator unsafe.Pointer, width, height int, pixelFormat uint32,
		attributes unsafe.Pointer, bufferOut *unsafe.Pointer) int32
	lockBase            func(buffer unsafe.Pointer, flags uint64) int32
	unlockBase          func(buffer unsafe.Pointer, flags uint64) int32
	baseOfPlane         func(buffer unsafe.Pointer, plane int) unsafe.Pointer
	bytesPerRow         func(buffer unsafe.Pointer, plane int) int
	bufferSetAttachment func(buffer, key, value unsafe.Pointer, mode uint32)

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
	keyPixelFormat                 unsafe.Pointer
	keyWidth                       unsafe.Pointer
	keyHeight                      unsafe.Pointer
	keyIOSurface                   unsafe.Pointer
	keyYCbCrMatrix                 unsafe.Pointer
	keyColorPrimaries              unsafe.Pointer
	keyTransferFunction            unsafe.Pointer

	mainAutoLevel unsafe.Pointer
	valueBT709    unsafe.Pointer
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

// setColorAttachment tags the picture with its YCbCr matrix, primaries and
// transfer function, so VideoToolbox interprets the 420v samples as BT.709
// video range instead of guessing.
func (api *vtAPI) setColorAttachment(buffer, key, value unsafe.Pointer) {
	if key != nil && value != nil && api.bufferSetAttachment != nil {
		api.bufferSetAttachment(buffer, key, value, attachmentModeShouldPropagate)
	}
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
	cvHandle, err := openFramework(frameworkCoreVideo)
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
		{cmHandle, "CMBlockBufferGetDataPointer", &api.blockGetDataPointer},
		{cmHandle, "CMSampleBufferGetFormatDescription", &api.sampleGetFormatDescription},
		{cmHandle, "CMSampleBufferGetSampleAttachmentsArray", &api.sampleGetAttachments},
		{cmHandle, "CMVideoFormatDescriptionGetH264ParameterSetAtIndex", &api.parameterSet},

		{cvHandle, "CVPixelBufferCreate", &api.pixelBufferCreate},
		{cvHandle, "CVPixelBufferLockBaseAddress", &api.lockBase},
		{cvHandle, "CVPixelBufferUnlockBaseAddress", &api.unlockBase},
		{cvHandle, "CVPixelBufferGetBaseAddressOfPlane", &api.baseOfPlane},
		{cvHandle, "CVPixelBufferGetBytesPerRowOfPlane", &api.bytesPerRow},
		{cvHandle, "CVBufferSetAttachment", &api.bufferSetAttachment},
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
		{&api.keyPixelFormat, "PixelFormatType"},
		{&api.keyWidth, "Width"},
		{&api.keyHeight, "Height"},
		{&api.keyIOSurface, "IOSurfaceProperties"},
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
	// Attachment keys are CFString globals; the literal name is the same
	// value, so a missing symbol still works.
	for _, key := range []struct {
		target  *unsafe.Pointer
		global  string
		literal string
	}{
		{&api.keyYCbCrMatrix, "kCVImageBufferYCbCrMatrixKey", "YCbCrMatrix"},
		{&api.keyColorPrimaries, "kCVImageBufferColorPrimariesKey", "ColorPrimaries"},
		{&api.keyTransferFunction, "kCVImageBufferTransferFunctionKey", "TransferFunction"},
	} {
		value, err := cfGlobal(cvHandle, key.global)
		if err != nil {
			value = api.cf.stringCreate(nil, key.literal, cfStringEncodingUTF8)
		}
		if value == nil {
			return errors.New("h264: cannot resolve " + key.global)
		}
		*key.target = value
	}
	api.mainAutoLevel = api.cf.stringCreate(nil, "H264_Main_AutoLevel", cfStringEncodingUTF8)
	api.valueBT709 = api.cf.stringCreate(nil, "ITU_R_709_2", cfStringEncodingUTF8)
	if api.mainAutoLevel == nil || api.valueBT709 == nil {
		return errors.New("h264: cannot create encoder constants")
	}
	return nil
}

// cfGlobal reads a global variable holding a CFTypeRef.
func cfGlobal(handle uintptr, name string) (unsafe.Pointer, error) {
	address, err := purego.Dlsym(handle, name)
	if err != nil || address == 0 {
		return nil, fmt.Errorf("h264: %s: %w", name, err)
	}
	value := loadPointer(address)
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
