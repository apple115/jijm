//go:build darwin && !race

package native

import (
	"bytes"
	"errors"
	"math"
	"testing"
)

// H.264 is lossy, so decoded planes never match the encoder input byte for
// byte. The gradient below is blocks of one luma value, which H.264
// reproduces closely; eight levels of mean error still leaves a wide margin
// against something that is not the input picture at all (misordered frames
// differ by tens of levels).
const (
	decoderLumaTolerance   = 8.0
	decoderChromaTolerance = 8.0
)

// testH264Frame builds an NV12 frame whose luma comes from luma and whose
// chroma is neutral. The layout is the same one H264Encoder accepts.
func testH264Frame(width, height int, luma func(x, y int) byte) NV12Frame {
	frame := NV12Frame{
		Y: make([]byte, width*height), UV: make([]byte, width*((height+1)/2)),
		YStride: width, UVStride: width, W: width, H: height,
	}
	for y := range height {
		for x := range width {
			frame.Y[y*width+x] = luma(x, y)
		}
	}
	for i := range frame.UV {
		frame.UV[i] = 128
	}
	return frame
}

// planeMean averages the visible bytes of one plane, stride included.
func planeMean(data []byte, stride, width, height int) float64 {
	if width <= 0 || height <= 0 || stride < width || len(data) < stride*height {
		return math.NaN()
	}
	total := 0
	for y := range height {
		for _, value := range data[y*stride : y*stride+width] {
			total += int(value)
		}
	}
	return float64(total) / float64(width*height)
}

func newTestDecoderAndEncoder(t *testing.T) (*H264Decoder, *H264Encoder) {
	t.Helper()
	decoder, err := NewH264Decoder()
	if err != nil {
		t.Skipf("VideoToolbox unavailable: %v", err)
	}
	t.Cleanup(decoder.Close)
	encoder, err := NewH264Encoder(H264Config{Width: 320, Height: 240, FPS: 10, Bitrate: 500_000})
	if err != nil {
		t.Skipf("VideoToolbox encoder unavailable: %v", err)
	}
	t.Cleanup(encoder.Close)
	return decoder, encoder
}

func TestParseH264KeyframePayload(t *testing.T) {
	sps := []byte{0x67, 0x42, 0x00, 0x1f}
	pps := []byte{0x68, 0xce, 0x3c, 0x80}
	accessUnit := []byte{0x00, 0x00, 0x00, 0x03, 0x65, 0x88, 0x84}

	payload := h264KeyframePayload(accessUnit, sps, pps)
	gotSPS, gotPPS, gotAccessUnit, err := parseH264KeyframePayload(payload)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if !bytes.Equal(gotSPS, sps) {
		t.Fatalf("SPS = %x, want %x", gotSPS, sps)
	}
	if !bytes.Equal(gotPPS, pps) {
		t.Fatalf("PPS = %x, want %x", gotPPS, pps)
	}
	if !bytes.Equal(gotAccessUnit, accessUnit) {
		t.Fatalf("access unit = %x, want %x", gotAccessUnit, accessUnit)
	}
}

func TestParseH264KeyframePayloadRejectsMalformed(t *testing.T) {
	sps := []byte{0x67, 0x42, 0x00, 0x1f}
	pps := []byte{0x68, 0xce, 0x3c, 0x80}
	accessUnit := []byte{0x00, 0x00, 0x00, 0x03, 0x65, 0x88, 0x84}
	shortSPS := []byte{0x67, 0x42}
	tests := []struct {
		name    string
		payload []byte
	}{
		{"empty", nil},
		{"truncated sps length", []byte{0x00}},
		{"zero sps length", []byte{0x00, 0x00}},
		{"truncated sps", []byte{0x00, 0x04, 0x67, 0x42}},
		{"empty sps", h264KeyframePayload(accessUnit, nil, pps)},
		{"not an sps", h264KeyframePayload(accessUnit, []byte{0x41, 0x42}, pps)},
		{"missing pps length", h264KeyframePayload(accessUnit, shortSPS, nil)[:2+len(shortSPS)]},
		{"zero pps length", h264KeyframePayload(accessUnit, sps, nil)},
		{"truncated pps", []byte{0x00, 0x04, 0x67, 0x42, 0x00, 0x1f, 0x00, 0x04, 0x68}},
		{"not a pps", h264KeyframePayload(accessUnit, sps, []byte{0x41, 0xce})},
		{"missing access unit", h264KeyframePayload(nil, sps, pps)},
		{"empty nal", h264KeyframePayload([]byte{0x00, 0x00, 0x00, 0x00}, sps, pps)},
		{"truncated access unit", h264KeyframePayload([]byte{0x00, 0x00, 0x00, 0x05, 0x65}, sps, pps)},
		{"bare access unit", accessUnit},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, _, _, err := parseH264KeyframePayload(test.payload); err == nil {
				t.Fatal("malformed keyframe payload accepted")
			}
		})
	}
}

func TestH264DecoderDecodesKeyframe(t *testing.T) {
	decoder, encoder := newTestDecoderAndEncoder(t)

	input := testH264Frame(320, 240, func(x, y int) byte {
		return 16 + byte(((x/16)*13+(y/16)*7)%200)
	})
	encoder.ForceKeyframe()
	payload, keyframe, err := encoder.Encode(input)
	if err != nil {
		t.Fatalf("encode keyframe: %v", err)
	}
	if !keyframe {
		t.Fatal("forced frame is not a keyframe")
	}

	got, err := decoder.Decode(payload, 7)
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if got.W != input.W || got.H != input.H {
		t.Fatalf("decoded %dx%d, want %dx%d", got.W, got.H, input.W, input.H)
	}
	if got.Seq != 7 {
		t.Fatalf("Seq = %d, want 7", got.Seq)
	}
	if got.YStride < got.W || got.UVStride < 2*((got.W+1)/2) {
		t.Fatalf("strides %d/%d are too small for %d wide", got.YStride, got.UVStride, got.W)
	}
	if len(got.Y) < got.YStride*got.H || len(got.UV) < got.UVStride*((got.H+1)/2) {
		t.Fatalf("planes are short: Y %d, UV %d", len(got.Y), len(got.UV))
	}

	wantMean := planeMean(input.Y, input.YStride, input.W, input.H)
	gotMean := planeMean(got.Y, got.YStride, got.W, got.H)
	if math.Abs(gotMean-wantMean) > decoderLumaTolerance {
		t.Fatalf("luma mean %.1f, want %.1f (±%.0f)", gotMean, wantMean, decoderLumaTolerance)
	}
	wantChroma := 128.0
	gotChroma := planeMean(got.UV, got.UVStride, 2*((got.W+1)/2), (got.H+1)/2)
	if math.Abs(gotChroma-wantChroma) > decoderChromaTolerance {
		t.Fatalf("chroma mean %.1f, want %.1f (±%.0f)", gotChroma, wantChroma, decoderChromaTolerance)
	}
}

func TestH264DecoderDecodesDeltaFrame(t *testing.T) {
	decoder, encoder := newTestDecoderAndEncoder(t)

	first := testH264Frame(320, 240, func(x, y int) byte {
		return 16 + byte(((x/16)*13+(y/16)*7)%200)
	})
	encoder.ForceKeyframe()
	keyframePayload, keyframe, err := encoder.Encode(first)
	if err != nil || !keyframe {
		t.Fatalf("encode keyframe: keyframe=%v err=%v", keyframe, err)
	}
	keyframeFrame, err := decoder.Decode(keyframePayload, 1)
	if err != nil {
		t.Fatalf("decode keyframe: %v", err)
	}

	// A flat, bright picture: visibly different from the gradient above and
	// cheap to encode as a P-frame.
	second := testH264Frame(320, 240, func(x, y int) byte { return 220 })
	deltaPayload, keyframe, err := encoder.Encode(second)
	if err != nil {
		t.Fatalf("encode delta: %v", err)
	}
	if keyframe {
		t.Fatal("second frame is a keyframe, not a delta frame")
	}
	deltaFrame, err := decoder.Decode(deltaPayload, 2)
	if err != nil {
		t.Fatalf("decode delta: %v", err)
	}
	if deltaFrame.W != second.W || deltaFrame.H != second.H || deltaFrame.Seq != 2 {
		t.Fatalf("delta frame = %dx%d seq %d", deltaFrame.W, deltaFrame.H, deltaFrame.Seq)
	}

	firstMean := planeMean(keyframeFrame.Y, keyframeFrame.YStride, keyframeFrame.W, keyframeFrame.H)
	wantMean := planeMean(second.Y, second.YStride, second.W, second.H)
	gotMean := planeMean(deltaFrame.Y, deltaFrame.YStride, deltaFrame.W, deltaFrame.H)
	if math.Abs(gotMean-wantMean) > decoderLumaTolerance {
		t.Fatalf("delta luma mean %.1f, want %.1f (±%.0f)", gotMean, wantMean, decoderLumaTolerance)
	}
	if wantMean-firstMean < 50 || gotMean-firstMean < 50 {
		t.Fatalf("picture did not change toward the delta frame: keyframe %.1f, delta decoded %.1f, delta input %.1f",
			firstMean, gotMean, wantMean)
	}
}

func TestH264DecoderDeltaBeforeKeyframe(t *testing.T) {
	decoder, encoder := newTestDecoderAndEncoder(t)

	first := testH264Frame(320, 240, func(x, y int) byte { return 16 + byte((x/16)%200) })
	encoder.ForceKeyframe()
	if _, _, err := encoder.Encode(first); err != nil {
		t.Fatalf("encode keyframe: %v", err)
	}
	second := testH264Frame(320, 240, func(x, y int) byte { return 200 })
	delta, keyframe, err := encoder.Encode(second)
	if err != nil || keyframe {
		t.Fatalf("encode delta: keyframe=%v err=%v", keyframe, err)
	}

	if _, err := decoder.Decode(delta, 1); !errors.Is(err, ErrH264NoKeyframe) {
		t.Fatalf("Decode before keyframe = %v, want ErrH264NoKeyframe", err)
	}
}

func TestH264DecoderRejectsGarbage(t *testing.T) {
	decoder, err := NewH264Decoder()
	if err != nil {
		t.Skipf("VideoToolbox unavailable: %v", err)
	}
	defer decoder.Close()

	if _, err := decoder.Decode([]byte{0xde, 0xad, 0xbe, 0xef, 0x00, 0x11}, 1); err == nil {
		t.Fatal("garbage payload decoded without an error")
	}
}

func TestH264DecoderCloseThenDecodeFails(t *testing.T) {
	decoder, err := NewH264Decoder()
	if err != nil {
		t.Skipf("VideoToolbox unavailable: %v", err)
	}
	decoder.Close()
	decoder.Close() // idempotent

	if _, err := decoder.Decode([]byte{0x00, 0x00, 0x00, 0x02, 0x65, 0x88}, 1); !errors.Is(err, ErrH264Closed) {
		t.Fatalf("Decode after Close = %v, want ErrH264Closed", err)
	}
}
