//go:build darwin

package screencast

import (
	"encoding/binary"
	"os"
	"testing"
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
