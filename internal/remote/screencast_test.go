package remote

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"net"
	"testing"
	"time"

	"jijm/internal/screencast"
)

type testScreenCast struct {
	Backend
	actions chan screencast.Input
	stopped chan struct{}
}

func (b testScreenCast) ScreenCastAvailable() bool { return true }
func (b testScreenCast) CanControlScreen() bool    { return true }

func (b testScreenCast) CaptureScreen(ctx context.Context, _ screencast.Config, send func(context.Context, screencast.Frame) error) error {
	defer close(b.stopped)
	if err := send(ctx, screencast.Frame{Data: []byte{1, 2, 3}, Width: 640, Height: 360, Keyframe: true}); err != nil {
		return err
	}
	<-ctx.Done()
	return ctx.Err()
}

func (b testScreenCast) NewScreenController(uint32) screencast.Controller {
	return testScreenController{b.actions}
}

type testScreenController struct{ actions chan screencast.Input }

func (b testScreenController) Send(input screencast.Input) error {
	b.actions <- input
	return nil
}

func (b testScreenController) Close() {}

func TestScreenCastFrameInputAndCancellation(t *testing.T) {
	server, phone := net.Pipe()
	defer server.Close()
	defer phone.Close()
	_ = phone.SetDeadline(time.Now().Add(time.Second))

	backend := testScreenCast{actions: make(chan screencast.Input, 1), stopped: make(chan struct{})}
	conn := &conn{
		srv: &Server{backend: backend}, stream: server, remoteAddr: "127.0.0.1",
		done: make(chan struct{}), deviceID: "phone",
	}

	keys := make([]byte, keySize)
	conn.setCodec(keys, keys)
	peer := NewFrameCodec(keys, keys)
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn.serveScreenCast(screenCastHello{})
	}()

	wire, err := readWireFrame(phone)
	if err != nil {
		t.Fatal(err)
	}
	payload, err := peer.Open(DirectionS2C, wire)
	if err != nil {
		t.Fatal(err)
	}
	if len(payload) < 8 || payload[0] != 0 {
		t.Fatalf("invalid video frame %x", payload)
	}
	end := 5 + int(binary.BigEndian.Uint32(payload[1:5]))
	if end > len(payload) || string(payload[end:]) != "\x01\x02\x03" {
		t.Fatalf("invalid video body %x", payload)
	}
	var envelope struct {
		Event string                `json:"event"`
		Data  screenCastFrameHeader `json:"data"`
	}
	if err := json.Unmarshal(payload[5:end], &envelope); err != nil || envelope.Event != "computer.frame" ||
		envelope.Data.Seq != 1 || !envelope.Data.Keyframe || envelope.Data.Width != 640 || envelope.Data.Height != 360 {
		t.Fatalf("invalid video header %+v, error %v", envelope, err)
	}

	if _, err := phone.Write(peer.Seal(DirectionC2S, []byte(`{"action":"text","text":"你好"}`))); err != nil {
		t.Fatal(err)
	}
	select {
	case input := <-backend.actions:
		if input.Action != "text" || input.Text != "你好" {
			t.Fatalf("invalid control input %+v", input)
		}
	case <-time.After(time.Second):
		t.Fatal("control input was not forwarded")
	}

	if err := phone.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("cast kept running after the client closed its stream")
	}
	select {
	case <-backend.stopped:
	default:
		t.Fatal("capture was not stopped")
	}
}

func TestScreenCastLocalPaths(t *testing.T) {
	for _, address := range []string{"127.0.0.1", "::1", "192.168.0.1", "100.64.1.1", "fd7a:115c:a1e0::1"} {
		connection := &conn{remoteAddr: address}
		if !connection.allowsScreenCast() {
			t.Errorf("local address rejected: %s", address)
		}
		connection.relayed = true
		if !connection.allowsScreenCast() {
			t.Errorf("authenticated relay rejected: %s", address)
		}
	}
	if connection := (&conn{remoteAddr: "203.0.113.1"}); connection.allowsScreenCast() {
		t.Error("public address admitted")
	}
}

func TestScreenCastCapabilityExplainsUnavailableConnection(t *testing.T) {
	backend := testScreenCast{actions: make(chan screencast.Input), stopped: make(chan struct{})}
	tests := []struct {
		name       string
		connection *conn
		available  bool
		reason     string
		control    bool
	}{
		{
			name:       "direct and ready",
			connection: &conn{srv: &Server{backend: backend}, remoteAddr: "192.168.1.20"},
			available:  true,
			control:    true,
		},
		{
			name:       "authenticated relay is ready",
			connection: &conn{srv: &Server{backend: backend}, remoteAddr: "192.168.1.20", relayed: true},
			available:  true,
			control:    true,
		},
		{
			name:       "unsupported backend is omitted",
			connection: &conn{srv: &Server{}, remoteAddr: "192.168.1.20"},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := screenCastCapabilityFor(test.connection)
			if test.name == "unsupported backend is omitted" {
				if got != nil {
					t.Fatalf("capability = %+v, want nil", got)
				}
				return
			}
			if got == nil {
				t.Fatal("capability is missing")
			}
			if got.Available != test.available || got.Reason != test.reason || got.CanControl != test.control {
				t.Fatalf("capability = %+v", got)
			}
		})
	}
}

type permissionRequestScreenCast struct {
	testScreenCast
	requested chan struct{}
}

func (b *permissionRequestScreenCast) ScreenCastAvailable() bool { return false }
func (b *permissionRequestScreenCast) RequestScreenCastPermission() {
	b.requested <- struct{}{}
}

func TestScreenCastCapabilityRequestsMissingPermission(t *testing.T) {
	backend := &permissionRequestScreenCast{
		testScreenCast: testScreenCast{actions: make(chan screencast.Input), stopped: make(chan struct{})},
		requested:      make(chan struct{}, 1),
	}
	connection := &conn{srv: &Server{backend: backend}, remoteAddr: "192.168.1.20"}
	got := screenCastCapabilityFor(connection)
	if got == nil || got.Available || got.Reason != screenCastRequiresPermission {
		t.Fatalf("capability = %+v", got)
	}
	select {
	case <-backend.requested:
	case <-time.After(time.Second):
		t.Fatal("missing permission did not request the host prompt")
	}
}

type controlPermissionBackend struct {
	testScreenCast
	requested chan struct{}
}

func (controlPermissionBackend) CanControlScreen() bool { return false }
func (controlPermissionBackend) NewScreenController(uint32) screencast.Controller {
	return nil
}
func (b controlPermissionBackend) RequestScreenControlPermission() {
	select {
	case b.requested <- struct{}{}:
	default:
	}
}

func TestMissingControlPermissionRequestsAccessibilityGuide(t *testing.T) {
	backend := controlPermissionBackend{
		testScreenCast: testScreenCast{actions: make(chan screencast.Input, 1), stopped: make(chan struct{})},
		requested:      make(chan struct{}, 1),
	}
	if got := requestControlPermission(backend, nil); got != nil {
		t.Fatalf("controller = %v, want nil", got)
	}
	select {
	case <-backend.requested:
	case <-time.After(time.Second):
		t.Fatal("missing Accessibility permission did not request the guide")
	}
	// A controller that already exists must not ask again.
	existing := testScreenController{backend.actions}
	if got := requestControlPermission(backend, existing); got == nil {
		t.Fatal("existing controller was discarded")
	}
	select {
	case <-backend.requested:
		t.Fatal("requested permission although a controller exists")
	default:
	}
}

type viewportTestBackend struct {
	testScreenCast
	configs chan screencast.Config
}

func (b viewportTestBackend) CaptureScreen(ctx context.Context, cfg screencast.Config, send func(context.Context, screencast.Frame) error) error {
	b.configs <- cfg
	if err := send(ctx, screencast.Frame{Data: []byte{1}, Width: 480, Height: 360, Keyframe: true}); err != nil {
		return err
	}
	<-ctx.Done()
	return ctx.Err()
}

func TestScreenCastUpdatesViewportOnTheSameConnection(t *testing.T) {
	server, phone := net.Pipe()
	defer server.Close()
	defer phone.Close()
	_ = phone.SetDeadline(time.Now().Add(time.Second))
	backend := viewportTestBackend{
		testScreenCast: testScreenCast{actions: make(chan screencast.Input, 1)},
		configs:        make(chan screencast.Config, 2),
	}
	c := &conn{srv: &Server{backend: backend}, stream: server,
		remoteAddr: "127.0.0.1", done: make(chan struct{}), deviceID: "phone"}
	keys := make([]byte, keySize)
	c.setCodec(keys, keys)
	peer := NewFrameCodec(keys, keys)
	done := make(chan struct{})
	go func() {
		defer close(done)
		c.serveScreenCast(screenCastHello{WindowID: 14})
	}()
	readHeader := func() screenCastFrameHeader {
		t.Helper()
		wire, err := readWireFrame(phone)
		if err != nil {
			t.Fatal(err)
		}
		data, err := peer.Open(DirectionS2C, wire)
		if err != nil || len(data) < 6 || data[0] != 0 {
			t.Fatalf("not a video frame: %x %v", data, err)
		}
		var env struct {
			Data screenCastFrameHeader `json:"data"`
		}
		end := 5 + int(binary.BigEndian.Uint32(data[1:5]))
		if err := json.Unmarshal(data[5:end], &env); err != nil {
			t.Fatal(err)
		}
		return env.Data
	}
	if first := readHeader(); first.Seq != 1 {
		t.Fatalf("unexpected first frame %+v", first)
	}
	if initial := <-backend.configs; initial.WindowID != 14 || initial.Viewport != nil ||
		initial.FPS != 60 || initial.MaxWidth != 2560 || initial.Bitrate != 12_000_000 {
		t.Fatalf("unexpected initial configuration %+v", initial)
	}
	request := []byte(`{"action":"viewport","viewport":{"region":{"x":0.25,"y":0.25,"width":0.5,"height":0.5},"pixels_wide":768,"pixels_high":512}}`)
	if _, err := phone.Write(peer.Seal(DirectionC2S, request)); err != nil {
		t.Fatal(err)
	}
	if next := readHeader(); next.Seq != 2 || !next.Keyframe {
		t.Fatalf("expected an in-order keyframe after reframing, got %+v", next)
	}
	if cfg := <-backend.configs; cfg.WindowID != 14 || cfg.Viewport == nil ||
		cfg.Viewport.Region.X != .25 || cfg.Viewport.PixelsWide != 768 {
		t.Fatalf("unexpected viewport configuration %+v", cfg)
	}
	if _, err := phone.Write(peer.Seal(DirectionC2S, []byte(`{"action":"key","key":"esc"}`))); err != nil {
		t.Fatal(err)
	}
	select {
	case input := <-backend.actions:
		if input.Key != "esc" {
			t.Fatalf("viewport was treated as input: %+v", input)
		}
	case <-time.After(time.Second):
		t.Fatal("input was lost after reframing")
	}
	_ = phone.Close()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("reframed stream did not stop")
	}
}

type fakeVirtualDisplay struct {
	id     uint32
	closed chan struct{}
}

func (f *fakeVirtualDisplay) DisplayID() uint32 { return f.id }
func (f *fakeVirtualDisplay) Close()            { close(f.closed) }

type virtualScreenCastBackend struct {
	Backend
	createdSpec     screencast.VirtualDisplaySpec
	capturedConfigs chan screencast.Config
	controllerID    uint32
	vd              *fakeVirtualDisplay
}

func (b *virtualScreenCastBackend) ScreenCastAvailable() bool { return true }
func (b *virtualScreenCastBackend) CanControlScreen() bool    { return true }
func (b *virtualScreenCastBackend) NewScreenController(uint32) screencast.Controller {
	return nil
}
func (b *virtualScreenCastBackend) NewVirtualDisplay(spec screencast.VirtualDisplaySpec) (screencast.VirtualDisplay, error) {
	b.createdSpec = spec
	return b.vd, nil
}
func (b *virtualScreenCastBackend) NewDisplayController(displayID uint32) screencast.Controller {
	b.controllerID = displayID
	return testScreenController{actions: make(chan screencast.Input, 1)}
}
func (b *virtualScreenCastBackend) CaptureScreen(ctx context.Context, cfg screencast.Config, send func(context.Context, screencast.Frame) error) error {
	b.capturedConfigs <- cfg
	if err := send(ctx, screencast.Frame{Data: []byte{7, 8, 9}, Width: 900, Height: 1500, Keyframe: true, SourceAspect: 0.6}); err != nil {
		return err
	}
	<-ctx.Done()
	return ctx.Err()
}

func TestScreenCastVirtualDisplayLifecycle(t *testing.T) {
	server, phone := net.Pipe()
	defer server.Close()
	defer phone.Close()
	_ = phone.SetDeadline(time.Now().Add(time.Second))

	vd := &fakeVirtualDisplay{id: 77, closed: make(chan struct{})}
	backend := &virtualScreenCastBackend{
		capturedConfigs: make(chan screencast.Config, 1),
		vd:              vd,
	}
	conn := &conn{
		srv: &Server{backend: backend}, stream: server, remoteAddr: "127.0.0.1",
		done: make(chan struct{}), deviceID: "phone", relayed: true,
	}
	cap := screenCastCapabilityFor(conn)
	if cap == nil || !cap.Available || !cap.VirtualDisplay {
		t.Fatalf("expected virtual_display capability, got %+v", cap)
	}

	keys := make([]byte, keySize)
	conn.setCodec(keys, keys)
	peer := NewFrameCodec(keys, keys)
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn.serveScreenCast(screenCastHello{
			Virtual: &screencast.VirtualDisplaySpec{Width: 900, Height: 1500, Scale: 2},
		})
	}()

	wire, err := readWireFrame(phone)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := peer.Open(DirectionS2C, wire); err != nil {
		t.Fatal(err)
	}
	cfg := <-backend.capturedConfigs
	if cfg.WindowID != 0 || cfg.DisplayID != 77 || cfg.FPS != 30 || cfg.MaxWidth != 1920 || cfg.Bitrate != 2_000_000 {
		t.Fatalf("unexpected capture config for relayed virtual display: %+v", cfg)
	}
	if backend.createdSpec.Width != 900 || backend.createdSpec.Height != 1500 || backend.controllerID != 77 {
		t.Fatalf("unexpected virtual display setup: spec=%+v controller=%d", backend.createdSpec, backend.controllerID)
	}

	_ = phone.Close()
	select {
	case <-vd.closed:
	case <-time.After(time.Second):
		t.Fatal("virtual display was not closed after client disconnect")
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("serveScreenCast did not exit")
	}
}
