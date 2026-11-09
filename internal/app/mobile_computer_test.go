package app

import (
	"bytes"
	"context"
	"errors"
	"image/jpeg"
	"strings"
	"sync"
	"testing"
	"time"

	"jijm/internal/computer"
	"jijm/internal/remote"
)

func TestMobileProfileMapping(t *testing.T) {
	tests := []struct {
		name   string
		width  int
		fps    int
		minBPS int
		maxBPS int
	}{
		{"auto", 1000, 8, 450_000, 1_500_000},
		{"sharp", 1280, 8, 700_000, 2_000_000},
		{"saver", 720, 4, 450_000, 800_000},
	}
	for _, test := range tests {
		profile := mobileProfile(test.name)
		if profile.name != test.name || profile.width != test.width || profile.fps != test.fps {
			t.Fatalf("%s profile = %+v", test.name, profile)
		}
		if profile.minBitrate != test.minBPS || profile.maxBitrate != test.maxBPS {
			t.Fatalf("%s bitrate range = %d..%d", test.name, profile.minBitrate, profile.maxBitrate)
		}
		if profile.startBitrate < profile.minBitrate || profile.startBitrate > profile.maxBitrate {
			t.Fatalf("%s start bitrate %d is outside its range", test.name, profile.startBitrate)
		}
		if profile.activeInterval >= profile.idleInterval {
			t.Fatalf("%s active interval %v is not faster than idle %v", test.name, profile.activeInterval, profile.idleInterval)
		}
		if profile.jpegQuality <= 0 {
			t.Fatalf("%s has no JPEG quality", test.name)
		}
	}
	if got := mobileProfile("").name; got != "auto" {
		t.Fatalf("empty profile = %q, want auto", got)
	}
	if got := mobileProfile("ultra").name; got != "auto" {
		t.Fatalf("unknown profile = %q, want auto", got)
	}
}

func TestJPEGVideoEncoderFitsAndDecodes(t *testing.T) {
	frame := mobileTestNoise(1280, 720)
	encoder := newJPEGVideoEncoder(mobileEncoderConfig{
		width: frame.W, height: frame.H,
		profile: mobileProfile("auto"),
	})
	video, err := encoder.Encode(frame)
	if err != nil {
		t.Fatal(err)
	}
	if video.mediaType != remote.ComputerMediaJPEG || video.keyframe {
		t.Fatalf("video = %s keyframe=%v", video.mediaType, video.keyframe)
	}
	if len(video.data) > remote.MaxComputerFrameBytes {
		t.Fatalf("JPEG = %d bytes, over the %d-byte budget", len(video.data), remote.MaxComputerFrameBytes)
	}
	picture, err := jpeg.Decode(bytes.NewReader(video.data))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if bounds := picture.Bounds(); bounds.Dx() != video.width || bounds.Dy() != video.height {
		t.Fatalf("decoded %dx%d, header says %dx%d", bounds.Dx(), bounds.Dy(), video.width, video.height)
	}
}

func TestComputerFrameCRCDetectsChanges(t *testing.T) {
	frame := computerTestFrame(64, 32, 1)
	first := computerFrameCRC(frame)
	if again := computerFrameCRC(frame); again != first {
		t.Fatalf("same picture hashed %08x then %08x", first, again)
	}
	changed := frame
	changed.Y = append([]byte(nil), frame.Y...)
	changed.Y[17] ^= 0xff
	if computerFrameCRC(changed) == first {
		t.Fatal("a changed picture hashed the same")
	}
	broken := computer.Frame{Y: []byte{1, 2}, YStride: 64, W: 64, H: 32}
	if got := computerFrameCRC(broken); got != 0 {
		t.Fatalf("malformed frame hashed %08x, want 0", got)
	}
}

// fakeMobileVideoEncoder counts encodes and returns a distinct picture each
// time, so a test can see exactly how far the loop ran.
type fakeMobileVideoEncoder struct {
	mu       sync.Mutex
	encodes  int
	closes   int
	bitrates []int
	forces   int
}

func (e *fakeMobileVideoEncoder) Encode(frame computer.Frame) (mobileEncodedVideo, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.encodes++
	return mobileEncodedVideo{
		data:      []byte{byte(e.encodes)},
		mediaType: remote.ComputerMediaH264,
		keyframe:  true,
		width:     frame.W,
		height:    frame.H,
	}, nil
}

func (e *fakeMobileVideoEncoder) SetBitrate(bitsPerSecond int) {
	e.mu.Lock()
	e.bitrates = append(e.bitrates, bitsPerSecond)
	e.mu.Unlock()
}

func (e *fakeMobileVideoEncoder) ForceKeyframe() {
	e.mu.Lock()
	e.forces++
	e.mu.Unlock()
}

func (e *fakeMobileVideoEncoder) Close() {
	e.mu.Lock()
	e.closes++
	e.mu.Unlock()
}

func (e *fakeMobileVideoEncoder) state() (encodes, closes, forces int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.encodes, e.closes, e.forces
}

func TestMobileComputerDoesNotEncodeAheadOfTheSender(t *testing.T) {
	backend := &fakeComputerBackend{
		perms:   computer.Permissions{ScreenCapture: true, Accessibility: true},
		windows: []computer.Window{{ID: 42, PID: 7, Owner: "Safari", Name: "Docs", W: 1280, H: 720, OnScreen: true}},
	}
	manager := computer.NewManager(backend)
	manager.Start()
	t.Cleanup(manager.Stop)
	ctx := context.Background()
	if _, err := manager.List(ctx); err != nil {
		t.Fatal(err)
	}
	if err := manager.Mirror(ctx, 42); err != nil {
		t.Fatal(err)
	}

	first := computerTestFrame(1280, 720, 1)
	backend.emit(first)

	encoder := &fakeMobileVideoEncoder{}
	m := &mobileComputer{newEncoder: func(mobileEncoderConfig) (mobileVideoEncoder, error) {
		return encoder, nil
	}}
	m.watch(manager, "auto")
	t.Cleanup(func() { m.unwatch() })

	waitMobile(t, 2*time.Second, func() bool {
		encodes, _, _ := encoder.state()
		return encodes == 1
	})
	// The first encoded picture is still pending. A changed capture frame
	// arrives; the loop must not encode it while the sender has not taken
	// the first one.
	second := computerTestFrame(1280, 720, 2)
	second.Y[0] = 200
	backend.emit(second)
	time.Sleep(350 * time.Millisecond)
	if encodes, _, _ := encoder.state(); encodes != 1 {
		t.Fatalf("encoder ran %d times without a consumer, want 1", encodes)
	}

	frame, ok := m.take()
	if !ok {
		t.Fatal("no pending frame")
	}
	if !bytes.Equal(frame.data, []byte{1}) {
		t.Fatalf("first frame data = %v, want the first encode", frame.data)
	}

	waitMobile(t, 2*time.Second, func() bool {
		encodes, _, _ := encoder.state()
		return encodes == 2
	})
	frame, ok = m.take()
	if !ok {
		t.Fatal("no second pending frame")
	}
	if !bytes.Equal(frame.data, []byte{2}) || frame.seq != 2 {
		t.Fatalf("second frame = seq %d data %v", frame.seq, frame.data)
	}

	m.unwatch()
	waitMobile(t, 2*time.Second, func() bool {
		_, closes, _ := encoder.state()
		return closes == 1
	})
}

func TestMobileComputerForcesKeyframeOnWatch(t *testing.T) {
	backend := &fakeComputerBackend{
		perms:   computer.Permissions{ScreenCapture: true, Accessibility: true},
		windows: []computer.Window{{ID: 42, W: 640, H: 360}},
	}
	manager := computer.NewManager(backend)
	manager.Start()
	t.Cleanup(manager.Stop)
	ctx := context.Background()
	if _, err := manager.List(ctx); err != nil {
		t.Fatal(err)
	}
	if err := manager.Mirror(ctx, 42); err != nil {
		t.Fatal(err)
	}
	backend.emit(computerTestFrame(640, 360, 1))

	encoder := &fakeMobileVideoEncoder{}
	m := &mobileComputer{newEncoder: func(mobileEncoderConfig) (mobileVideoEncoder, error) {
		return encoder, nil
	}}
	m.watch(manager, "auto")
	t.Cleanup(func() { m.unwatch() })

	waitMobile(t, 2*time.Second, func() bool {
		encodes, _, _ := encoder.state()
		return encodes == 1
	})
	if _, _, forces := encoder.state(); forces < 2 {
		// createEncoder forces once, and the watch's own force asks again
		// before the first encode.
		t.Fatalf("ForceKeyframe calls = %d, want at least 2", forces)
	}
	frame, ok := m.take()
	if !ok || !frame.keyframe {
		t.Fatalf("first frame = %+v ok=%v, want a keyframe", frame, ok)
	}
}

func TestMobileComputerFallsBackToJPEGAndSaysSo(t *testing.T) {
	a, fake, _ := newComputerPanelHarness(t)
	t.Cleanup(a.stopComputer)
	setComputerPermissions(t, fake, computer.Permissions{ScreenCapture: true, Accessibility: true})
	a.mobileComputer.newEncoder = func(mobileEncoderConfig) (mobileVideoEncoder, error) {
		return nil, errors.New("VideoToolbox unavailable")
	}

	if _, err := a.ComputerWatch(42, "auto"); err != nil {
		t.Fatal(err)
	}
	fake.emit(mobileTestNoise(1280, 720))
	waitMobile(t, 5*time.Second, func() bool {
		return a.mobileComputer.pending.Load() != nil
	})
	if !a.mobileComputer.degraded() {
		t.Fatal("the pending frame is not marked as the JPEG fallback")
	}
	frame, ok := a.mobileComputer.take()
	if !ok {
		t.Fatal("no fallback frame")
	}
	if frame.mediaType != remote.ComputerMediaJPEG || frame.keyframe {
		t.Fatalf("fallback frame = %s keyframe=%v", frame.mediaType, frame.keyframe)
	}
	state := a.ComputerState()
	if !state.Mirrored || !strings.Contains(state.Status, "正在镜像") {
		t.Fatalf("state = %+v", state)
	}
	if !strings.Contains(state.Status, "画面降级：JPEG") {
		t.Fatalf("status = %q, want the JPEG notice", state.Status)
	}
}

// frameRecordingEncoder keeps every picture the loop hands it, so a test can
// see the size the mobile stream prepares before encoding.
type frameRecordingEncoder struct {
	mu     sync.Mutex
	frames []computer.Frame
}

func (e *frameRecordingEncoder) Encode(frame computer.Frame) (mobileEncodedVideo, error) {
	e.mu.Lock()
	e.frames = append(e.frames, frame)
	e.mu.Unlock()
	return mobileEncodedVideo{
		data:      []byte{1},
		mediaType: remote.ComputerMediaH264,
		keyframe:  true,
		width:     frame.W,
		height:    frame.H,
	}, nil
}

func (e *frameRecordingEncoder) SetBitrate(int) {}
func (e *frameRecordingEncoder) ForceKeyframe() {}
func (e *frameRecordingEncoder) Close()         {}

func (e *frameRecordingEncoder) last() (computer.Frame, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.frames) == 0 {
		return computer.Frame{}, false
	}
	return e.frames[len(e.frames)-1], true
}

func TestMobileComputerScalesWideCaptureBeforeEncoding(t *testing.T) {
	backend := &fakeComputerBackend{
		perms:   computer.Permissions{ScreenCapture: true, Accessibility: true},
		windows: []computer.Window{{ID: 42, PID: 7, Owner: "Safari", Name: "Docs", W: 2560, H: 1440, OnScreen: true}},
	}
	manager := computer.NewManager(backend)
	manager.Start()
	t.Cleanup(manager.Stop)
	ctx := context.Background()
	if _, err := manager.List(ctx); err != nil {
		t.Fatal(err)
	}
	if err := manager.Mirror(ctx, 42); err != nil {
		t.Fatal(err)
	}
	// The capture is now native-width; the phone must still receive the old
	// 1280-wide maximum.
	backend.emit(mobileTestNoise(2560, 1440))

	encoder := &frameRecordingEncoder{}
	m := &mobileComputer{newEncoder: func(mobileEncoderConfig) (mobileVideoEncoder, error) {
		return encoder, nil
	}}
	m.watch(manager, "sharp")
	t.Cleanup(func() { m.unwatch() })

	waitMobile(t, 5*time.Second, func() bool {
		return m.pending.Load() != nil
	})
	frame, ok := m.take()
	if !ok {
		t.Fatal("no encoded frame")
	}
	input, ok := encoder.last()
	if !ok {
		t.Fatal("the encoder saw no frame")
	}
	if input.W != 1280 || input.H != 720 {
		t.Fatalf("encoder input = %dx%d, want 1280x720", input.W, input.H)
	}
	if frame.width != input.W || frame.height != input.H {
		t.Fatalf("frame header = %dx%d, encoded input %dx%d", frame.width, frame.height, input.W, input.H)
	}
	if len(frame.data) > remote.MaxComputerFrameBytes {
		t.Fatalf("published %d bytes, over the %d-byte budget", len(frame.data), remote.MaxComputerFrameBytes)
	}
}

// oversizedMobileVideoEncoder returns an over-budget picture once, then a
// small one, so a test can see the loop refuse the first.
type oversizedMobileVideoEncoder struct {
	mu    sync.Mutex
	calls int
}

func (e *oversizedMobileVideoEncoder) Encode(frame computer.Frame) (mobileEncodedVideo, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.calls++
	size := 1
	if e.calls == 1 {
		size = remote.MaxComputerFrameBytes + 1
	}
	return mobileEncodedVideo{
		data:      make([]byte, size),
		mediaType: remote.ComputerMediaH264,
		keyframe:  true,
		width:     frame.W,
		height:    frame.H,
	}, nil
}

func (e *oversizedMobileVideoEncoder) SetBitrate(int) {}
func (e *oversizedMobileVideoEncoder) ForceKeyframe() {}
func (e *oversizedMobileVideoEncoder) Close()         {}

func TestMobileComputerNeverPublishesAnOversizedFrame(t *testing.T) {
	backend := &fakeComputerBackend{
		perms:   computer.Permissions{ScreenCapture: true, Accessibility: true},
		windows: []computer.Window{{ID: 42, W: 640, H: 360}},
	}
	manager := computer.NewManager(backend)
	manager.Start()
	t.Cleanup(manager.Stop)
	ctx := context.Background()
	if _, err := manager.List(ctx); err != nil {
		t.Fatal(err)
	}
	if err := manager.Mirror(ctx, 42); err != nil {
		t.Fatal(err)
	}
	backend.emit(computerTestFrame(640, 360, 1))

	encoder := &oversizedMobileVideoEncoder{}
	m := &mobileComputer{newEncoder: func(mobileEncoderConfig) (mobileVideoEncoder, error) {
		return encoder, nil
	}}
	m.watch(manager, "auto")
	t.Cleanup(func() { m.unwatch() })

	waitMobile(t, 5*time.Second, func() bool {
		return m.pending.Load() != nil
	})
	frame, ok := m.take()
	if !ok {
		t.Fatal("no encoded frame")
	}
	if len(frame.data) != 1 {
		t.Fatalf("published %d bytes, want the replacement picture", len(frame.data))
	}
	encoder.mu.Lock()
	calls := encoder.calls
	encoder.mu.Unlock()
	if calls < 2 {
		t.Fatalf("encoder ran %d time(s), want the oversized picture retried", calls)
	}
}

func waitMobile(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("condition not reached in time")
}

func mobileTestNoise(w, h int) computer.Frame {
	frame := computerTestFrame(w, h, 1)
	for i := range frame.Y {
		frame.Y[i] = byte(16 + (i*37+i/7)%200)
	}
	for i := range frame.UV {
		frame.UV[i] = byte(60 + (i*53)%140)
	}
	return frame
}
