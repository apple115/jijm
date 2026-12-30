package remote

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"jijm/internal/core"
	"jijm/internal/model"
)

type noVDDScreenBackend struct {
	*fakeBackend
	hasVDD          bool
	capturedWindow  atomic.Uint32
	capturedDisplay atomic.Uint32
	capturedCodec   atomic.Value
	calledNewVD     atomic.Bool
}

func (b *noVDDScreenBackend) ScreenCastAvailable() bool { return true }
func (b *noVDDScreenBackend) HasVirtualDisplay() bool   { return b.hasVDD }
func (b *noVDDScreenBackend) CanControlScreen() bool    { return true }
func (b *noVDDScreenBackend) NewScreenController(uint32) core.CastController {
	return nil
}
func (b *noVDDScreenBackend) NewVirtualDisplay(model.VirtualDisplaySpec) (core.CastVirtualDisplay, error) {
	b.calledNewVD.Store(true)
	return nil, ErrNotReady
}
func (b *noVDDScreenBackend) NewDisplayController(uint32) core.CastController {
	return nil
}
func (b *noVDDScreenBackend) CaptureScreen(ctx context.Context, cfg model.Config, deliver func(context.Context, model.Frame) error) error {
	b.capturedWindow.Store(cfg.WindowID)
	b.capturedDisplay.Store(cfg.DisplayID)
	b.capturedCodec.Store(cfg.Codec)
	_ = deliver(ctx, model.Frame{
		Data:         []byte{0, 0, 0, 4, 0x40, 0x01, 0x0c, 0x01},
		Width:        1920,
		Height:       1080,
		Keyframe:     true,
		SourceAspect: 16.0 / 9.0,
		MediaType:    "video/hevc",
	})
	<-ctx.Done()
	return ctx.Err()
}

func TestScreenCastCapabilityVirtualDisplayFlag(t *testing.T) {
	noVDD := &noVDDScreenBackend{fakeBackend: newFakeBackend(), hasVDD: false}
	c1 := &conn{srv: &Server{backend: noVDD}, remoteAddr: "127.0.0.1"}
	cap1 := screenCastCapabilityFor(c1)
	if cap1 == nil || !cap1.Available || cap1.VirtualDisplay {
		t.Fatalf("no-VDD capability = %+v, want Available=true VirtualDisplay=false", cap1)
	}

	withVDD := &noVDDScreenBackend{fakeBackend: newFakeBackend(), hasVDD: true}
	c2 := &conn{srv: &Server{backend: withVDD}, remoteAddr: "127.0.0.1"}
	cap2 := screenCastCapabilityFor(c2)
	if cap2 == nil || !cap2.Available || !cap2.VirtualDisplay {
		t.Fatalf("with-VDD capability = %+v, want Available=true VirtualDisplay=true", cap2)
	}
}

func TestScreenCastFallsBackToPhysicalDisplayWhenNoVDD(t *testing.T) {
	server, phone := net.Pipe()
	defer server.Close()
	defer phone.Close()
	_ = phone.SetDeadline(time.Now().Add(2 * time.Second))

	backend := &noVDDScreenBackend{fakeBackend: newFakeBackend(), hasVDD: false}
	c := &conn{
		srv:        &Server{backend: backend},
		stream:     server,
		remoteAddr: "127.0.0.1",
		done:       make(chan struct{}),
		deviceID:   "phone",
	}
	keys := make([]byte, keySize)
	c.setCodec(keys, keys)
	peer := NewFrameCodec(keys, keys)

	done := make(chan struct{})
	go func() {
		defer close(done)
		c.serveScreenCast(screenCastHello{
			Virtual: &model.VirtualDisplaySpec{Width: 1000, Height: 1320, Scale: 2},
			Codec:   "hevc",
		})
	}()

	wire, err := readWireFrame(phone)
	if err != nil {
		t.Fatalf("readWireFrame: %v", err)
	}
	payload, err := peer.Open(DirectionS2C, wire)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if len(payload) < 8 || payload[0] != 0 {
		t.Fatalf("invalid video frame %x", payload)
	}
	end := 5 + int(binary.BigEndian.Uint32(payload[1:5]))
	var env struct {
		Event string                `json:"event"`
		Data  screenCastFrameHeader `json:"data"`
	}
	if err := json.Unmarshal(payload[5:end], &env); err != nil {
		t.Fatalf("unmarshal header: %v", err)
	}
	if env.Event != "computer.frame" || env.Data.Width != 1920 || env.Data.Height != 1080 || env.Data.MediaType != "video/hevc" {
		t.Fatalf("unexpected frame header: %+v", env)
	}
	if backend.calledNewVD.Load() {
		t.Fatal("NewVirtualDisplay was called despite HasVirtualDisplay()==false")
	}
	if backend.capturedWindow.Load() != 0 || backend.capturedDisplay.Load() != 0 {
		t.Fatalf("captured (%d, %d), want primary physical display (0, 0)", backend.capturedWindow.Load(), backend.capturedDisplay.Load())
	}
	if got, _ := backend.capturedCodec.Load().(string); got != "hevc" {
		t.Fatalf("captured codec = %q, want hevc", got)
	}

	_ = phone.Close()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("serveScreenCast did not exit after client close")
	}
}
