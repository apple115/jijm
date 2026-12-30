//go:build darwin && !ios

package screencast

import (
	"context"
	"encoding/binary"
	"os"
	"testing"
	"time"
	"unsafe"
)

func TestLoadNativeCaptureBindings(t *testing.T) {
	if _, err := loadCapture(); err != nil {
		t.Fatal(err)
	}
	if _, err := videoToolboxAPI(); err != nil {
		t.Fatal(err)
	}
	if _, err := loadInput(); err != nil {
		t.Fatal(err)
	}
}

func TestCaptureKeepsLatestPendingFrame(t *testing.T) {
	refs := make(map[unsafe.Pointer]int)
	api := &captureAPI{
		retain: func(buffer unsafe.Pointer) unsafe.Pointer {
			refs[buffer]++
			return buffer
		},
		release: func(buffer unsafe.Pointer) { refs[buffer]-- },
	}
	output := &captureOutput{api: api, wake: make(chan struct{}, 1)}
	first, latest := unsafe.Pointer(new(byte)), unsafe.Pointer(new(byte))
	output.offer(pixelFrame{buffer: first, width: 64, height: 64})
	output.offer(pixelFrame{buffer: latest, width: 128, height: 64})
	if len(output.wake) != 1 || refs[first] != 0 || refs[latest] != 1 {
		t.Fatal("superseded frame retained or wake notification lost")
	}
	<-output.wake
	frame := output.take()
	if frame.buffer != latest || frame.width != 128 {
		t.Fatal("capture returned a superseded frame")
	}
	api.release(frame.buffer)
	output.offer(pixelFrame{buffer: first})
	output.close()
	output.offer(pixelFrame{buffer: latest})
	if frame := output.take(); frame.buffer != nil || refs[first] != 0 || refs[latest] != 0 {
		t.Fatal("capture retained a buffer after closing")
	}
}

func TestEncodeNativeNV12Buffer(t *testing.T) {
	if os.Getenv("JIJM_TEST_VIDEOTOOLBOX") != "1" {
		t.Skip("set JIJM_TEST_VIDEOTOOLBOX=1 in an environment with access to the macOS encoder")
	}
	api, err := loadCapture()
	if err != nil {
		t.Fatal(err)
	}
	coreVideo, err := openFramework(frameworkCoreVideo)
	if err != nil {
		t.Fatal(err)
	}
	var create func(unsafe.Pointer, int, int, uint32, unsafe.Pointer, *unsafe.Pointer) int32
	if err := bindFunc(coreVideo, "CVPixelBufferCreate", &create); err != nil {
		t.Fatal(err)
	}
	const width, height = 64, 64
	var buffer unsafe.Pointer
	if status := create(nil, width, height, pixelFormatNV12, nil, &buffer); status != 0 || buffer == nil {
		t.Fatalf("CVPixelBufferCreate returned %d", status)
	}
	defer api.release(buffer)
	encoder, err := newH264Encoder(h264Config{Width: width, Height: height, FPS: 30, Bitrate: 200_000})
	if err != nil {
		t.Fatal(err)
	}
	defer encoder.Close()

	data, keyframe, err := encoder.encode(buffer)
	if err != nil {
		t.Fatal(err)
	}
	if !keyframe {
		t.Fatal("first frame is not a keyframe")
	}
	for _, nalType := range []byte{7, 8} {
		if len(data) < 3 {
			t.Fatal("keyframe is missing a parameter set")
		}
		size := int(binary.BigEndian.Uint16(data))
		if size < 1 || size > len(data)-2 || data[2]&31 != nalType {
			t.Fatalf("invalid keyframe parameter set, want NAL type %d", nalType)
		}
		data = data[2+size:]
	}
	if len(data) < 5 || int(binary.BigEndian.Uint32(data)) > len(data)-4 {
		t.Fatal("keyframe is missing its AVCC access unit")
	}
}

func TestWindowViewportCropsNV12BeforeH264Encoding(t *testing.T) {
	api, err := loadCapture()
	if err != nil {
		t.Fatal(err)
	}
	cropper, err := newWindowCropper(api)
	if err != nil {
		t.Fatal(err)
	}
	defer cropper.close()
	var source unsafe.Pointer
	if code := cropper.api.create(nil, 128, 80, pixelFormatNV12, nil, &source); code != 0 || source == nil {
		t.Fatalf("could not create source buffer: %d", code)
	}
	defer api.release(source)
	if status := cropper.api.lock(source, 0); status != 0 {
		t.Fatalf("could not write source buffer: %d", status)
	}
	stride := cropper.api.stride(source, 0)
	for y := range 80 {
		row := unsafe.Slice((*byte)(unsafe.Add(cropper.api.plane(source, 0), y*stride)), 128)
		for x := range row {
			row[x] = byte(x)
		}
	}
	cropper.api.unlock(source, 0)

	frame, actual, err := cropper.crop(pixelFrame{buffer: source, width: 128, height: 80},
		Region{X: .25, Y: .25, Width: .5, Height: .5})
	if err != nil || frame.width != 64 || frame.height != 40 ||
		actual == nil || *actual != (Region{X: .25, Y: .25, Width: .5, Height: .5}) {
		t.Fatalf("wrong crop: %+v %+v %v", frame, actual, err)
	}
	if status := cropper.api.lock(frame.buffer, 1); status != 0 {
		t.Fatalf("could not read cropped buffer: %d", status)
	}
	first := *(*byte)(cropper.api.plane(frame.buffer, 0))
	cropper.api.unlock(frame.buffer, 1)
	if first != 32 {
		t.Fatalf("crop begins at luma value %d, want source x=32", first)
	}
	encoder, err := newH264Encoder(h264Config{Width: frame.width, Height: frame.height, FPS: 30, Bitrate: 400_000})
	if err != nil {
		t.Fatal(err)
	}
	defer encoder.Close()
	data, keyframe, err := encoder.encode(frame.buffer)
	if err != nil || len(data) == 0 || !keyframe {
		t.Fatalf("could not encode the crop as a keyframe: bytes=%d keyframe=%v err=%v", len(data), keyframe, err)
	}
}

func TestListNativeWindows(t *testing.T) {
	if os.Getenv("JIJM_TEST_SCREENCAST_WINDOWS") != "1" {
		t.Skip("set JIJM_TEST_SCREENCAST_WINDOWS=1 in a desktop session with Screen Recording permission")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	windows, err := Windows(ctx)
	if err != nil {
		t.Fatalf("Windows failed: %v", err)
	}
	if len(windows) == 0 {
		t.Fatal("expected at least one capturable window with a preview")
	}
	for _, window := range windows {
		if len(window.Preview) == 0 {
			t.Fatalf("window %d (%s) missing preview", window.ID, window.Title)
		}
	}
}

func TestScaledViewportBitrateKeepsPixelBudget(t *testing.T) {
	if got := scaledViewportBitrate(12_000_000, 2000, 2560, 1200, 1536); got != 4_320_000 {
		t.Fatalf("half-area viewport bitrate = %d, want 4320000", got)
	}
	if got := scaledViewportBitrate(12_000_000, 2000, 2560, 2000, 2560); got != 12_000_000 {
		t.Fatalf("full viewport bitrate = %d, want 12000000", got)
	}
	if got := scaledViewportBitrate(2_000_000, 2000, 2560, 100, 100); got != 450_000 {
		t.Fatalf("tiny viewport bitrate = %d, want 450000 floor", got)
	}
}

func TestVirtualDisplaySpecValidation(t *testing.T) {
	if !(VirtualDisplaySpec{Width: 900, Height: 1500, Scale: 2}).Valid() {
		t.Fatal("expected 900x1500@2x to be valid")
	}
	if !(VirtualDisplaySpec{Width: 840, Height: 1680}).Valid() {
		t.Fatal("expected default scale 840x1680 to be valid")
	}
	if (VirtualDisplaySpec{Width: 100, Height: 1500, Scale: 2}).Valid() {
		t.Fatal("expected too-narrow spec to fail validation")
	}
	if (VirtualDisplaySpec{Width: 3000, Height: 3000, Scale: 2}).Valid() {
		t.Fatal("expected >4096px spec to fail validation")
	}
}

func TestVirtualDisplayCaptureLive(t *testing.T) {
	if os.Getenv("JIJM_TEST_VIRTUAL_DISPLAY") != "1" {
		t.Skip("set JIJM_TEST_VIRTUAL_DISPLAY=1 in a desktop session with Screen Recording permission")
	}
	vd, err := NewVirtualDisplay(VirtualDisplaySpec{Width: 900, Height: 1500, Scale: 2})
	if err != nil {
		t.Fatalf("NewVirtualDisplay: %v", err)
	}
	defer vd.Close()
	if vd.DisplayID() == 0 {
		t.Fatal("expected non-zero virtual display ID")
	}
	inAPI, err := loadInput()
	if err != nil {
		t.Fatalf("loadInput: %v", err)
	}
	bounds := inAPI.bounds(vd.DisplayID())
	t.Logf("virtual display id=%d bounds=%+v", vd.DisplayID(), bounds)

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	frames := 0
	err = Capture(ctx, Config{DisplayID: vd.DisplayID()}, func(ctx context.Context, frame Frame) error {
		frames++
		t.Logf("frame %d: %dx%d keyframe=%v bytes=%d aspect=%.3f", frames, frame.Width, frame.Height, frame.Keyframe, len(frame.Data), frame.SourceAspect)
		if frames >= 2 {
			cancel()
		}
		return nil
	})
	if frames < 2 {
		t.Fatalf("captured %d frames, err=%v", frames, err)
	}
}

func TestHEVCKeyframePayloadPrefixesVPS_SPS_PPS(t *testing.T) {
	accessUnit := []byte{0, 0, 0, 2, 0x40, 0x01}
	got := hevcKeyframePayload(accessUnit, []byte{0x40}, []byte{0x42, 0x01}, []byte{0x44, 0x01, 0x02})
	want := []byte{
		0, 1, 0x40,
		0, 2, 0x42, 0x01,
		0, 3, 0x44, 0x01, 0x02,
		0, 0, 0, 2, 0x40, 0x01,
	}
	for i := range want {
		if i >= len(got) || got[i] != want[i] {
			t.Fatalf("hevc keyframe payload = %v, want %v", got, want)
		}
	}
	if len(got) != len(want) {
		t.Fatalf("hevc keyframe payload = %v, want %v", got, want)
	}

	got264 := h264KeyframePayload(accessUnit, []byte{0x67}, []byte{0x68, 0x01})
	want264 := []byte{0, 1, 0x67, 0, 2, 0x68, 0x01, 0, 0, 0, 2, 0x40, 0x01}
	if string(got264) != string(want264) {
		t.Fatalf("h264 keyframe payload = %v, want %v", got264, want264)
	}
}

func TestHEVCEncoderReportsMediaType(t *testing.T) {
	if got := (&h264Encoder{hevc: true}).mediaType(); got != "video/hevc" {
		t.Fatalf("hevc mediaType = %q, want video/hevc", got)
	}
	if got := (&h264Encoder{}).mediaType(); got != "video/h264" {
		t.Fatalf("h264 mediaType = %q, want video/h264", got)
	}
}

func TestHEVCEncoderSessionAndBitrateRetune(t *testing.T) {
	enc, err := newH264Encoder(h264Config{Width: 320, Height: 240, FPS: 30, Bitrate: 1_000_000, Hevc: true})
	if err != nil {
		t.Skipf("HEVC encoder unavailable on this machine: %v", err)
	}
	defer enc.Close()
	if !enc.hevc || enc.mediaType() != "video/hevc" {
		t.Fatalf("encoder codec = hevc:%v mediaType:%q", enc.hevc, enc.mediaType())
	}
	if err := enc.setBitrateBps(500_000); err != nil {
		t.Fatalf("setBitrateBps: %v", err)
	}
	if enc.bitrate != 500_000 {
		t.Fatalf("encoder bitrate = %d, want 500000", enc.bitrate)
	}
}

func TestEncoderSubmitAsyncDeliversOutput(t *testing.T) {
	if os.Getenv("JIJM_TEST_VIDEOTOOLBOX") != "1" {
		t.Skip("set JIJM_TEST_VIDEOTOOLBOX=1 in an environment with access to the macOS encoder")
	}
	api, err := loadCapture()
	if err != nil {
		t.Fatal(err)
	}
	cropper, err := newWindowCropper(api)
	if err != nil {
		t.Fatal(err)
	}
	defer cropper.close()
	var buffer unsafe.Pointer
	if status := cropper.api.create(nil, 128, 80, pixelFormatNV12, nil, &buffer); status != 0 || buffer == nil {
		t.Fatalf("CVPixelBufferCreate returned %d", status)
	}
	defer api.release(buffer)

	encoder, err := newH264Encoder(h264Config{Width: 128, Height: 80, FPS: 30, Bitrate: 400_000})
	if err != nil {
		t.Fatal(err)
	}
	defer encoder.Close()

	// Two async submits must produce two outputs in order; the first
	// is a keyframe, and forceNext set by the submitter is honored.
	if err := encoder.submit(buffer); err != nil {
		t.Fatal(err)
	}
	encoder.forceNext.Store(true)
	if err := encoder.submit(buffer); err != nil {
		t.Fatal(err)
	}
	for i, wantKF := range []bool{true, true} {
		select {
		case out := <-encoder.pending:
			if out.err != nil {
				t.Fatalf("output %d: %v", i, out.err)
			}
			if out.keyframe != wantKF {
				t.Fatalf("output %d keyframe=%v, want %v", i, out.keyframe, wantKF)
			}
			if len(out.data) == 0 {
				t.Fatalf("output %d empty", i)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("output %d never arrived", i)
		}
	}
}
