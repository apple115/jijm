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
		if connection.allowsScreenCast() {
			t.Errorf("relay admitted: %s", address)
		}
	}
	if connection := (&conn{remoteAddr: "203.0.113.1"}); connection.allowsScreenCast() {
		t.Error("public address admitted")
	}
}
