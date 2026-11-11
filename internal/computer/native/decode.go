//go:build darwin

package native

// H.264 decoding through VideoToolbox, called with purego (no cgo). The
// decoder consumes the wire format h264.go produces and the phone decodes
// with VideoToolbox as well:
//
//	uint16 BE SPS length | SPS | uint16 BE PPS length | PPS | AVCC access unit
//
// is a keyframe; every later frame is a bare AVCC access unit. A keyframe
// (re)creates the format description and decompression session when its
// parameter sets change, so a watcher can join at any keyframe.
//
// Decode is synchronous to its caller: it submits one access unit and waits
// for that unit's output callback. The callback runs on a VideoToolbox
// thread; it retains the decoded CVImageBuffer and hands it to Decode, which
// copies the NV12 planes, unlocks the buffer and releases it. Frames come out
// as native.Frame in kCVPixelFormatType_420YpCbCr8BiPlanarVideoRange, ready
// for ui.Bitmap.UpdateYUV.

import (
	"bytes"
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
	// h264DecodeTimeout bounds one Decode call. VideoToolbox normally answers
	// in milliseconds; a stall means the session is unusable.
	h264DecodeTimeout = 5 * time.Second

	// h264NALUnitHeaderLength is the AVCC NAL length prefix h264AVCC emits and
	// every access unit on the wire uses.
	h264NALUnitHeaderLength = 4
)

// ErrH264NoKeyframe reports an access unit that arrived before a keyframe
// configured the decoder. The caller should wait for the host's next keyframe.
var ErrH264NoKeyframe = errors.New("h264: no keyframe decoded yet")

// ErrH264Closed reports use of a decoder after Close.
var ErrH264Closed = errors.New("h264: decoder is closed")

// H264Decoder is one VideoToolbox decompression session plus the format
// description its keyframe installed. Decode must not be called concurrently;
// Close may be called from any goroutine.
type H264Decoder struct {
	id  uintptr
	api *vtAPI
	dap *vtDecoderAPI

	mu        sync.Mutex
	closed    bool
	session   unsafe.Pointer
	format    unsafe.Pointer
	sps, pps  []byte
	width     int
	height    int
	nextToken uintptr

	pending chan h264DecodedOutput
	done    chan struct{}

	outMu     sync.Mutex
	outClosed bool
}

// h264DecodedOutput is one decompression callback as Decode consumes it. The
// image is retained by the callback and released by the receiver.
type h264DecodedOutput struct {
	token uintptr
	image unsafe.Pointer
	err   error
}

var (
	h264Decoders          sync.Map // uintptr -> *H264Decoder
	h264DecoderSeq        atomic.Uintptr
	h264DecoderCallback   uintptr
	h264DecoderCallbackMu sync.Once
)

// NewH264Decoder creates a decoder. No session is built until the first
// keyframe arrives; an error means VideoToolbox or the decoder entry points
// are unavailable.
func NewH264Decoder() (*H264Decoder, error) {
	api, err := videoToolboxAPI()
	if err != nil {
		return nil, err
	}
	dap, err := decoderAPI()
	if err != nil {
		return nil, err
	}
	decoder := &H264Decoder{
		id:        h264DecoderSeq.Add(1),
		api:       api,
		dap:       dap,
		nextToken: 1,
		pending:   make(chan h264DecodedOutput, 1),
		done:      make(chan struct{}),
	}
	h264Decoders.Store(decoder.id, decoder)
	return decoder, nil
}

// Decode decodes one wire payload and returns its picture. A keyframe payload
// carries SPS and PPS in front of its access unit and installs them when they
// changed; a bare access unit is decoded with the current session.
func (d *H264Decoder) Decode(payload []byte, seq uint64) (Frame, error) {
	d.mu.Lock()
	closed := d.closed
	d.mu.Unlock()
	if closed {
		return Frame{}, ErrH264Closed
	}

	sps, pps, accessUnit, parseErr := parseH264KeyframePayload(payload)
	if parseErr == nil {
		if err := d.configure(sps, pps); err != nil {
			return Frame{}, err
		}
	} else {
		accessUnit = payload
		if err := h264ValidAccessUnit(accessUnit); err != nil {
			return Frame{}, fmt.Errorf("h264: malformed access unit: %w", err)
		}
		d.mu.Lock()
		ready := d.session != nil && d.format != nil
		d.mu.Unlock()
		if !ready {
			return Frame{}, ErrH264NoKeyframe
		}
	}
	return d.decodeAccessUnit(accessUnit, seq)
}

// Close invalidates and releases the session and format description and drops
// any picture a callback left behind. It is idempotent.
func (d *H264Decoder) Close() {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return
	}
	d.closed = true
	session, format := d.session, d.format
	d.session, d.format = nil, nil
	d.sps, d.pps = nil, nil
	d.mu.Unlock()

	h264Decoders.Delete(d.id)
	close(d.done)

	d.outMu.Lock()
	d.outClosed = true
	if session != nil {
		d.dap.invalidate(session)
		d.api.cf.release(session)
	}
	if format != nil {
		d.api.cf.release(format)
	}
	for {
		select {
		case out := <-d.pending:
			if out.image != nil {
				d.api.cf.release(out.image)
			}
		default:
			d.outMu.Unlock()
			return
		}
	}
}

// configure installs a keyframe's parameter sets. The session is rebuilt only
// when the sets differ from the ones in use (or none exist yet).
func (d *H264Decoder) configure(sps, pps []byte) error {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return ErrH264Closed
	}
	if d.session != nil && bytes.Equal(d.sps, sps) && bytes.Equal(d.pps, pps) {
		d.mu.Unlock()
		return nil
	}
	d.mu.Unlock()

	format, err := createH264FormatDescription(d.dap, sps, pps)
	if err != nil {
		return err
	}
	dimensions := d.dap.formatGetDimensions(format)
	if dimensions.Width <= 0 || dimensions.Height <= 0 {
		d.api.cf.release(format)
		return fmt.Errorf("h264: keyframe has no picture size (%dx%d)", dimensions.Width, dimensions.Height)
	}
	session, err := d.createSession(format)
	if err != nil {
		d.api.cf.release(format)
		return err
	}

	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		d.dap.invalidate(session)
		d.api.cf.release(session)
		d.api.cf.release(format)
		return ErrH264Closed
	}
	oldSession, oldFormat := d.session, d.format
	d.session, d.format = session, format
	d.width, d.height = int(dimensions.Width), int(dimensions.Height)
	d.sps = append([]byte(nil), sps...)
	d.pps = append([]byte(nil), pps...)
	d.mu.Unlock()

	if oldSession != nil {
		d.dap.invalidate(oldSession)
		d.api.cf.release(oldSession)
	}
	if oldFormat != nil {
		d.api.cf.release(oldFormat)
	}
	return nil
}

// createH264FormatDescription builds the format description a keyframe's SPS
// and PPS describe. The caller owns the returned description.
func createH264FormatDescription(dap *vtDecoderAPI, sps, pps []byte) (unsafe.Pointer, error) {
	if len(sps) == 0 || len(pps) == 0 {
		return nil, errors.New("h264: keyframe carries an empty parameter set")
	}
	pointers := []unsafe.Pointer{unsafe.Pointer(&sps[0]), unsafe.Pointer(&pps[0])}
	sizes := []int{len(sps), len(pps)}
	var format unsafe.Pointer
	status := dap.formatCreateFromH264(nil, len(pointers), &pointers[0], &sizes[0],
		h264NALUnitHeaderLength, &format)
	if status != 0 || format == nil {
		return nil, fmt.Errorf("h264: CMVideoFormatDescriptionCreateFromH264ParameterSets failed (%d)", status)
	}
	return format, nil
}

// createSession builds a decompression session that outputs NV12 video-range
// pictures. The caller owns the returned session.
func (d *H264Decoder) createSession(format unsafe.Pointer) (unsafe.Pointer, error) {
	attributes, err := d.destinationAttributes()
	if err != nil {
		return nil, err
	}
	defer d.api.cf.release(attributes)
	record := vtDecompressionOutputCallbackRecord{
		refcon:   pointerFromUintptr(d.id),
		callback: h264DecoderCallbackAddress(),
	}
	var session unsafe.Pointer
	status := d.dap.createSession(nil, format, nil, attributes, unsafe.Pointer(&record), &session)
	if status != 0 || session == nil {
		return nil, fmt.Errorf("h264: VTDecompressionSessionCreate failed (%d)", status)
	}
	return session, nil
}

// destinationAttributes pins the decoder's output to NV12 video range so the
// picture drops straight into ui.Bitmap.UpdateYUV.
func (d *H264Decoder) destinationAttributes() (unsafe.Pointer, error) {
	formatValue := d.api.numberInt32(int32(pixelFormatNV12))
	if formatValue == nil {
		return nil, errors.New("h264: cannot create the pixel format value")
	}
	defer d.api.cf.release(formatValue)
	empty := d.api.cf.dictionaryCreate(nil, nil, nil, 0, d.api.dictKeyCallbacks, d.api.dictValueCallbacks)
	if empty == nil {
		return nil, errors.New("h264: cannot create IOSurfaceProperties")
	}
	defer d.api.cf.release(empty)
	keys := []unsafe.Pointer{d.api.keyPixelFormat, d.api.keyIOSurface}
	values := []unsafe.Pointer{formatValue, empty}
	attributes := d.api.cf.dictionaryCreate(nil, &keys[0], &values[0], len(keys),
		d.api.dictKeyCallbacks, d.api.dictValueCallbacks)
	if attributes == nil {
		return nil, errors.New("h264: cannot create decoder image attributes")
	}
	return attributes, nil
}

// decodeAccessUnit submits one AVCC access unit and waits for its picture.
func (d *H264Decoder) decodeAccessUnit(accessUnit []byte, seq uint64) (Frame, error) {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return Frame{}, ErrH264Closed
	}
	session, format := d.session, d.format
	width, height := d.width, d.height
	token := d.nextToken
	d.nextToken++
	d.mu.Unlock()
	if session == nil || format == nil {
		return Frame{}, ErrH264NoKeyframe
	}

	sampleBuffer, err := d.makeSampleBuffer(format, accessUnit, seq)
	if err != nil {
		return Frame{}, err
	}
	defer d.api.cf.release(sampleBuffer)

	// A timed-out earlier call may have left an output behind; it belongs to
	// an older token and must not be mistaken for this access unit.
	for {
		select {
		case stale := <-d.pending:
			if stale.image != nil {
				d.api.cf.release(stale.image)
			}
			continue
		default:
		}
		break
	}

	var infoFlags uint32
	if status := d.dap.decodeFrame(session, sampleBuffer, 0, pointerFromUintptr(token), &infoFlags); status != 0 {
		return Frame{}, fmt.Errorf("h264: VTDecompressionSessionDecodeFrame failed (%d)", status)
	}
	timeout := time.NewTimer(h264DecodeTimeout)
	defer timeout.Stop()
	for {
		select {
		case out := <-d.pending:
			if out.token != token {
				if out.image != nil {
					d.api.cf.release(out.image)
				}
				continue
			}
			if out.err != nil {
				return Frame{}, out.err
			}
			if out.image == nil {
				return Frame{}, errors.New("h264: decoder returned no picture")
			}
			frame, err := d.copyFrame(out.image, width, height, seq)
			d.api.cf.release(out.image)
			if err != nil {
				return Frame{}, err
			}
			return frame, nil
		case <-d.done:
			return Frame{}, ErrH264Closed
		case <-timeout.C:
			return Frame{}, errors.New("h264: VideoToolbox did not return a picture")
		}
	}
}

// makeSampleBuffer wraps an AVCC access unit in a sample buffer tied to the
// keyframe's format description.
func (d *H264Decoder) makeSampleBuffer(format unsafe.Pointer, accessUnit []byte, seq uint64) (unsafe.Pointer, error) {
	var block unsafe.Pointer
	status := d.dap.blockBufferCreate(nil, nil, len(accessUnit), nil, nil, 0, len(accessUnit), 0, &block)
	if status != 0 || block == nil {
		return nil, fmt.Errorf("h264: CMBlockBufferCreateWithMemoryBlock failed (%d)", status)
	}
	defer d.api.cf.release(block)
	if status := d.dap.blockBufferReplace(unsafe.Pointer(&accessUnit[0]), block, 0, len(accessUnit)); status != 0 {
		return nil, fmt.Errorf("h264: CMBlockBufferReplaceDataBytes failed (%d)", status)
	}
	timing := cmSampleTimingInfo{
		PresentationTimeStamp: cmTime{Value: int64(seq), Timescale: 1, Flags: cmTimeFlagsValid},
	}
	size := len(accessUnit)
	var sampleBuffer unsafe.Pointer
	status = d.dap.sampleBufferCreate(nil, block, 1, 0, nil, format,
		1, 1, unsafe.Pointer(&timing), 1, &size, &sampleBuffer)
	if status != 0 || sampleBuffer == nil {
		return nil, fmt.Errorf("h264: CMSampleBufferCreate failed (%d)", status)
	}
	return sampleBuffer, nil
}

// copyFrame copies the decoded picture's NV12 planes into fresh slices and
// unlocks it. The caller releases the image buffer afterwards.
func (d *H264Decoder) copyFrame(image unsafe.Pointer, width, height int, seq uint64) (Frame, error) {
	if format := d.dap.pixelBufferGetPixelFormat(image); format != pixelFormatNV12 {
		return Frame{}, fmt.Errorf("h264: decoded picture is not NV12 (format %08x)", format)
	}
	if status := d.api.lockBase(image, 0); status != 0 {
		return Frame{}, fmt.Errorf("h264: CVPixelBufferLockBaseAddress failed (%d)", status)
	}
	yBase := d.api.baseOfPlane(image, 0)
	uvBase := d.api.baseOfPlane(image, 1)
	yStride := d.api.bytesPerRow(image, 0)
	uvStride := d.api.bytesPerRow(image, 1)
	chromaWidth, chromaHeight := (width+1)/2, (height+1)/2
	if yBase == nil || uvBase == nil || yStride < width || uvStride < 2*chromaWidth {
		d.api.unlockBase(image, 0)
		return Frame{}, errors.New("h264: decoded picture layout is unusable")
	}
	y := make([]byte, yStride*height)
	uv := make([]byte, uvStride*chromaHeight)
	copy(y, unsafe.Slice((*byte)(yBase), len(y)))
	copy(uv, unsafe.Slice((*byte)(uvBase), len(uv)))
	d.api.unlockBase(image, 0)
	return Frame{
		Y: y, UV: uv, YStride: yStride, UVStride: uvStride,
		W: width, H: height, Seq: seq,
	}, nil
}

// parseH264KeyframePayload splits a keyframe payload and validates that it
// really is SPS, PPS and a decodable AVCC access unit. A payload that does not
// parse is a delta frame (or garbage) and is handled as a bare access unit.
func parseH264KeyframePayload(payload []byte) (sps, pps, accessUnit []byte, err error) {
	sps, rest, err := h264SplitParameterSet(payload, "SPS")
	if err != nil {
		return nil, nil, nil, err
	}
	pps, rest, err = h264SplitParameterSet(rest, "PPS")
	if err != nil {
		return nil, nil, nil, err
	}
	if len(sps) == 0 || sps[0]&0x1f != 7 {
		return nil, nil, nil, errors.New("h264: keyframe does not start with an SPS")
	}
	if len(pps) == 0 || pps[0]&0x1f != 8 {
		return nil, nil, nil, errors.New("h264: keyframe has no PPS after its SPS")
	}
	if err := h264ValidAccessUnit(rest); err != nil {
		return nil, nil, nil, err
	}
	return sps, pps, rest, nil
}

// h264SplitParameterSet reads one uint16-length-prefixed parameter set.
func h264SplitParameterSet(data []byte, kind string) (set, rest []byte, err error) {
	if len(data) < 2 {
		return nil, nil, fmt.Errorf("h264: keyframe has no %s length", kind)
	}
	length := int(binary.BigEndian.Uint16(data))
	if length <= 0 {
		return nil, nil, fmt.Errorf("h264: keyframe has an empty %s", kind)
	}
	if 2+length > len(data) {
		return nil, nil, fmt.Errorf("h264: keyframe %s runs past the payload", kind)
	}
	return data[2 : 2+length], data[2+length:], nil
}

// h264ValidAccessUnit reports whether data is a complete chain of
// length-prefixed NAL units.
func h264ValidAccessUnit(data []byte) error {
	if len(data) < 5 {
		return errors.New("h264: access unit is too short")
	}
	offset := 0
	for offset < len(data) {
		if offset+4 > len(data) {
			return errors.New("h264: access unit has a truncated NAL length")
		}
		length := int(binary.BigEndian.Uint32(data[offset:]))
		if length <= 0 {
			return errors.New("h264: access unit has an empty NAL unit")
		}
		offset += 4
		if offset+length > len(data) {
			return errors.New("h264: access unit NAL runs past the payload")
		}
		offset += length
	}
	return nil
}

func h264DecoderCallbackAddress() uintptr {
	h264DecoderCallbackMu.Do(func() {
		h264DecoderCallback = purego.NewCallback(h264DecoderOutputCallback)
	})
	return h264DecoderCallback
}

// h264DecoderOutputCallback receives one decompressed picture on a
// VideoToolbox thread. It retains the picture and hands it to the waiting
// Decode; the buffer is only valid during the callback.
func h264DecoderOutputCallback(refcon unsafe.Pointer, sourceRefcon unsafe.Pointer, status int32, _ uint32, imageBuffer unsafe.Pointer, _ cmTime, _ cmTime) {
	value, ok := h264Decoders.Load(uintptrFromPointer(refcon))
	if !ok {
		return
	}
	decoder := value.(*H264Decoder)
	out := h264DecodedOutput{token: uintptrFromPointer(sourceRefcon)}
	if status != 0 {
		out.err = fmt.Errorf("h264: decode status %d", status)
	} else if imageBuffer == nil {
		out.err = errors.New("h264: decoder returned no picture")
	} else {
		out.image = decoder.dap.retain(imageBuffer)
		if out.image == nil {
			out.err = errors.New("h264: cannot retain the decoded picture")
		}
	}

	decoder.outMu.Lock()
	if decoder.outClosed {
		decoder.outMu.Unlock()
		if out.image != nil {
			decoder.api.cf.release(out.image)
		}
		return
	}
	select {
	case decoder.pending <- out:
	default:
		// Decode drains this slot before submitting, so a full slot means a
		// stale output; dropping it cannot lose the current picture.
		if out.image != nil {
			decoder.api.cf.release(out.image)
		}
	}
	decoder.outMu.Unlock()
}

// vtDecompressionOutputCallbackRecord mirrors VTDecompressionOutputCallbackRecord.
type vtDecompressionOutputCallbackRecord struct {
	callback uintptr
	refcon   unsafe.Pointer
}

// cmSampleTimingInfo mirrors CMSampleTimingInfo.
type cmSampleTimingInfo struct {
	Duration              cmTime
	PresentationTimeStamp cmTime
	DecodeTimeStamp       cmTime
}

// cmVideoDimensions mirrors CMVideoDimensions.
type cmVideoDimensions struct {
	Width, Height int32
}

// vtDecoderAPI binds the VideoToolbox, CoreMedia and CoreVideo entry points
// the decoder needs on top of vtAPI.
type vtDecoderAPI struct {
	createSession func(allocator, format, decoderSpecification, destinationAttributes unsafe.Pointer,
		callbackRecord unsafe.Pointer, sessionOut *unsafe.Pointer) int32
	decodeFrame func(session, sampleBuffer unsafe.Pointer, flags uint32,
		sourceRefcon unsafe.Pointer, infoFlags *uint32) int32
	invalidate func(session unsafe.Pointer)

	formatCreateFromH264 func(allocator unsafe.Pointer, count int, pointers *unsafe.Pointer,
		sizes *int, headerLength int32, formatOut *unsafe.Pointer) int32
	formatGetDimensions func(format unsafe.Pointer) cmVideoDimensions
	blockBufferCreate   func(allocator, memoryBlock unsafe.Pointer, blockLength int,
		blockAllocator, customBlockSource unsafe.Pointer, offsetToData, dataLength int,
		flags uint32, blockOut *unsafe.Pointer) int32
	blockBufferReplace func(source, block unsafe.Pointer, offset, length int) int32
	sampleBufferCreate func(allocator, dataBuffer unsafe.Pointer, dataReady uint8,
		makeDataReady uintptr, refcon, format unsafe.Pointer, sampleCount, timingCount int,
		timing unsafe.Pointer, sizeCount int, sizeArray *int, sampleOut *unsafe.Pointer) int32
	pixelBufferGetPixelFormat func(buffer unsafe.Pointer) uint32
	retain                    func(ref unsafe.Pointer) unsafe.Pointer
}

var (
	decoderOnce sync.Once
	decoderVal  vtDecoderAPI
	decoderErr  error
)

func decoderAPI() (*vtDecoderAPI, error) {
	decoderOnce.Do(func() {
		decoderErr = loadDecoderAPI(&decoderVal)
	})
	if decoderErr != nil {
		return nil, decoderErr
	}
	return &decoderVal, nil
}

func loadDecoderAPI(api *vtDecoderAPI) error {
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
		{vtHandle, "VTDecompressionSessionCreate", &api.createSession},
		{vtHandle, "VTDecompressionSessionDecodeFrame", &api.decodeFrame},
		{vtHandle, "VTDecompressionSessionInvalidate", &api.invalidate},

		{cmHandle, "CMVideoFormatDescriptionCreateFromH264ParameterSets", &api.formatCreateFromH264},
		{cmHandle, "CMVideoFormatDescriptionGetDimensions", &api.formatGetDimensions},
		{cmHandle, "CMBlockBufferCreateWithMemoryBlock", &api.blockBufferCreate},
		{cmHandle, "CMBlockBufferReplaceDataBytes", &api.blockBufferReplace},
		{cmHandle, "CMSampleBufferCreate", &api.sampleBufferCreate},

		{cvHandle, "CVPixelBufferGetPixelFormatType", &api.pixelBufferGetPixelFormat},

		{cfHandle, "CFRetain", &api.retain},
	}
	for _, bind := range binds {
		if err := bindFunc(bind.handle, bind.name, bind.fn); err != nil {
			return err
		}
	}
	return nil
}
