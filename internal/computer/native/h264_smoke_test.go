//go:build darwin && !race

package native

import (
	"encoding/binary"
	"testing"
	"time"
)

// TestH264EncoderSmoke runs the real VideoToolbox session. A machine without
// a usable encoder skips; one with a broken binding fails here rather than in
// the app.
//
// It is excluded from -race builds: purego's reflect-based callback bridge
// crashes the race detector with "bad pointer in frame reflect.Value.call"
// while VideoToolbox invokes the output callback. The same sequence is stable
// in ordinary builds (and with checkptr=2), so the encoder itself is fine.
func TestH264EncoderSmoke(t *testing.T) {
	encoder, err := NewH264Encoder(H264Config{Width: 320, Height: 240, FPS: 10, Bitrate: 500_000})
	if err != nil {
		t.Skipf("VideoToolbox unavailable: %v", err)
	}
	defer encoder.Close()

	frame := NV12Frame{
		Y: make([]byte, 320*240), UV: make([]byte, 320*120),
		YStride: 320, UVStride: 320, W: 320, H: 240,
	}
	for i := range frame.Y {
		frame.Y[i] = 16 + byte(i/37%200)
	}
	for i := range frame.UV {
		frame.UV[i] = 128
	}

	encoder.ForceKeyframe()
	started := time.Now()
	key, keyframe, err := encoder.Encode(frame)
	if err != nil {
		t.Fatalf("keyframe encode: %v", err)
	}
	if len(key) == 0 || !keyframe {
		t.Fatalf("first frame = %d bytes, keyframe=%v", len(key), keyframe)
	}
	// A keyframe begins with a length-prefixed SPS that parses as AVCC.
	if len(key) < 6 {
		t.Fatalf("keyframe too short: %x", key)
	}
	spsLength := int(binary.BigEndian.Uint16(key))
	if spsLength <= 0 || 2+spsLength+2 > len(key) {
		t.Fatalf("SPS length = %d in a %d-byte keyframe", spsLength, len(key))
	}
	if ppsLength := int(binary.BigEndian.Uint16(key[2+spsLength:])); ppsLength <= 0 {
		t.Fatalf("PPS length = %d", ppsLength)
	}
	if elapsed := time.Since(started); elapsed > h264EncodeTimeout {
		t.Fatalf("keyframe took %v", elapsed)
	}

	for i := range frame.Y {
		frame.Y[i] = 16 + byte((i+13)/29%200)
	}
	delta, _, err := encoder.Encode(frame)
	if err != nil {
		t.Fatalf("second encode: %v", err)
	}
	if len(delta) == 0 {
		t.Fatal("second encode produced nothing")
	}
	if err := encoder.SetBitrate(800_000); err != nil {
		t.Fatalf("SetBitrate: %v", err)
	}
}

// h264ContainsIDR reports whether an encoded access unit carries an IDR NAL.
// A keyframe arrives as uint16-length-prefixed SPS and PPS followed by AVCC
// units; a delta frame is AVCC alone.
func h264ContainsIDR(data []byte) bool {
	offset := 0
	for range 2 {
		if offset+2 > len(data) {
			return false
		}
		length := int(binary.BigEndian.Uint16(data[offset:]))
		offset += 2
		if length <= 0 || offset+length > len(data) {
			return false
		}
		if data[offset]&0x1f == 5 {
			return true
		}
		offset += length
	}
	for offset+4 <= len(data) {
		length := int(binary.BigEndian.Uint32(data[offset:]))
		offset += 4
		if length <= 0 || offset+length > len(data) {
			return false
		}
		if data[offset]&0x1f == 5 {
			return true
		}
		offset += length
	}
	return false
}

// TestH264EncoderForceKeyframeAfterIdle guards the frame-option key. A phone
// re-watch reuses the running session and forces an IDR; VideoToolbox ignores
// an unknown frame property silently, so a key that is not the framework's
// own kVTEncodeFrameOptionKey_ForceKeyFrame ("EncoderForceKeyframe") yields a
// P-frame that a fresh watcher cannot decode.
func TestH264EncoderForceKeyframeAfterIdle(t *testing.T) {
	encoder, err := NewH264Encoder(H264Config{Width: 320, Height: 240, FPS: 10, Bitrate: 500_000})
	if err != nil {
		t.Skipf("VideoToolbox unavailable: %v", err)
	}
	defer encoder.Close()

	frame := NV12Frame{
		Y: make([]byte, 320*240), UV: make([]byte, 320*120),
		YStride: 320, UVStride: 320, W: 320, H: 240,
	}
	for i := range frame.Y {
		frame.Y[i] = 16 + byte(i/37%200)
	}
	for i := range frame.UV {
		frame.UV[i] = 128
	}
	encoder.ForceKeyframe()
	first, keyframe, err := encoder.Encode(frame)
	if err != nil {
		t.Fatalf("first encode: %v", err)
	}
	if !keyframe || !h264ContainsIDR(first) {
		t.Fatalf("first frame is not an IDR (keyframe=%v)", keyframe)
	}

	// The phone leaves the tab long enough for the shared session to go idle,
	// then asks for the window again.
	time.Sleep(300 * time.Millisecond)
	for i := range frame.Y {
		frame.Y[i] = 16 + byte((i+13)/29%200)
	}
	encoder.ForceKeyframe()
	second, keyframe, err := encoder.Encode(frame)
	if err != nil {
		t.Fatalf("re-watch encode: %v", err)
	}
	if !keyframe {
		t.Fatal("forced re-watch frame is a P-frame, not a keyframe")
	}
	if !h264ContainsIDR(second) {
		t.Fatal("forced re-watch frame has no IDR NAL")
	}
}
