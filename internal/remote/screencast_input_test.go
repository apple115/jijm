package remote

import (
	"context"
	"net"
	"reflect"
	"testing"
	"time"

	"jijm/internal/model"
	"jijm/internal/screencast"
)

func TestCastInputQueueCoalescesMovesAndDropsStaleSeq(t *testing.T) {
	q := newCastInputQueue()
	defer q.Close()

	if !q.PushMove(model.Input{Action: "move", Seq: 5, X: 0.2, Y: 0.2}) {
		t.Fatal("expected seq 5 move to be accepted")
	}
	if q.PushMove(model.Input{Action: "move", Seq: 3, X: 0.1, Y: 0.1}) {
		t.Fatal("expected out-of-order seq 3 move to be rejected")
	}
	if !q.PushMove(model.Input{Action: "move", Seq: 8, X: 0.8, Y: 0.7}) {
		t.Fatal("expected seq 8 move to overwrite seq 5")
	}

	got, ok := q.Pop(context.Background())
	if !ok || got.Action != "move" || got.Seq != 8 || got.X != 0.8 || got.Y != 0.7 {
		t.Fatalf("unexpected popped move: ok=%v got=%+v", ok, got)
	}

	// Reliable click must drop any pending move and reject older in-flight moves.
	q.PushMove(model.Input{Action: "move", Seq: 10, X: 0.3, Y: 0.3})
	q.PushReliable(model.Input{Action: "click", Seq: 11, X: 0.6, Y: 0.5})
	if q.PushMove(model.Input{Action: "move", Seq: 10, X: 0.3, Y: 0.3}) {
		t.Fatal("expected move with seq <= reliable seq to be dropped")
	}

	got, ok = q.Pop(context.Background())
	if !ok || got.Action != "click" || got.Seq != 11 {
		t.Fatalf("expected click without preceding stale move, got ok=%v %+v", ok, got)
	}
	q.Close()
	if extra, ok := q.Pop(context.Background()); ok {
		t.Fatalf("expected queue to be empty after click, got %+v", extra)
	}
}

func TestCastInputQueueFoldsScrollAndCoalescesDrag(t *testing.T) {
	q := newCastInputQueue()
	defer q.Close()

	q.PushReliable(model.Input{Action: "scroll", Seq: 1, X: 0.5, Y: 0.5, DX: 10, DY: -20})
	q.PushReliable(model.Input{Action: "scroll", Seq: 2, X: 0.5, Y: 0.5, DX: 15, DY: -35})
	q.PushReliable(model.Input{Action: "down", Seq: 3, X: 0.1, Y: 0.1})
	q.PushReliable(model.Input{Action: "drag", Seq: 4, X: 0.2, Y: 0.2})
	q.PushReliable(model.Input{Action: "drag", Seq: 5, X: 0.4, Y: 0.4})
	q.PushReliable(model.Input{Action: "up", Seq: 6, X: 0.4, Y: 0.4})

	want := []model.Input{
		{Action: "scroll", Seq: 2, X: 0.5, Y: 0.5, DX: 25, DY: -55},
		{Action: "down", Seq: 3, X: 0.1, Y: 0.1},
		{Action: "drag", Seq: 5, X: 0.4, Y: 0.4},
		{Action: "up", Seq: 6, X: 0.4, Y: 0.4},
	}
	for i, w := range want {
		got, ok := q.Pop(context.Background())
		if !ok {
			t.Fatalf("step %d: queue unexpectedly closed", i)
		}
		if !reflect.DeepEqual(got, w) {
			t.Fatalf("step %d: got %+v, want %+v", i, got, w)
		}
	}
}

func TestFrameCodecDatagramOutOfOrderAndTamper(t *testing.T) {
	c2s := make([]byte, keySize)
	s2c := make([]byte, keySize)
	for i := range c2s {
		c2s[i] = byte(i + 1)
		s2c[i] = byte(i + 33)
	}
	client := NewFrameCodec(c2s, s2c)
	server := NewFrameCodec(c2s, s2c)

	p1 := packMotionDatagram(0.25, 0.75)
	p2 := packMotionDatagram(0.5, 0.125)
	d1 := client.SealDatagramC2S(1, p1[:])
	d2 := client.SealDatagramC2S(2, p2[:])
	if d1 == nil || d2 == nil {
		t.Fatal("failed to seal datagrams")
	}

	// Open out-of-order: seq 2 before seq 1 must succeed without touching stream counters.
	seq2, raw2, err := server.OpenDatagramC2S(d2)
	if err != nil || seq2 != 2 {
		t.Fatalf("OpenDatagramC2S(d2) = (%d, %v), want (2, nil)", seq2, err)
	}
	x2, y2, ok := unpackMotionDatagram(raw2)
	if !ok || x2 != 0.5 || y2 != 0.125 {
		t.Fatalf("unpack d2 = (%v, %v, %v)", x2, y2, ok)
	}
	seq1, raw1, err := server.OpenDatagramC2S(d1)
	if err != nil || seq1 != 1 {
		t.Fatalf("OpenDatagramC2S(d1) = (%d, %v), want (1, nil)", seq1, err)
	}
	x1, y1, ok := unpackMotionDatagram(raw1)
	if !ok || x1 != 0.25 || y1 != 0.75 {
		t.Fatalf("unpack d1 = (%v, %v, %v)", x1, y1, ok)
	}

	// Tampered datagram must fail authentication.
	bad := append([]byte(nil), d1...)
	bad[len(bad)-1] ^= 0xff
	if _, _, err := server.OpenDatagramC2S(bad); err == nil {
		t.Fatal("expected tampered datagram to fail auth")
	}

	// Stream AEAD counters remain unaffected.
	wire := client.Seal(DirectionC2S, []byte("hello"))
	plain, err := server.Open(DirectionC2S, wire)
	if err != nil || string(plain) != "hello" {
		t.Fatalf("stream after datagrams: plain=%q err=%v", string(plain), err)
	}
}

type cursorTestBackend struct {
	testScreenCast
	hideCursor chan bool
}

func (b *cursorTestBackend) CaptureScreen(ctx context.Context, cfg screencast.Config, send func(context.Context, screencast.Frame) error) error {
	select {
	case b.hideCursor <- cfg.HideCursor:
	default:
	}
	return b.testScreenCast.CaptureScreen(ctx, cfg, send)
}

func (b *cursorTestBackend) WatchScreenCastCursor(ctx context.Context, onChange func(model.CursorShape)) {
	onChange(model.CursorShape{
		Seed:   42,
		PNG:    []byte{0x89, 'P', 'N', 'G'},
		Width:  24,
		Height: 32,
		HotX:   4,
		HotY:   5,
		Scale:  2,
	})
	<-ctx.Done()
}

func TestScreenCastCursorAndAckEvents(t *testing.T) {
	server, phone := net.Pipe()
	defer server.Close()
	defer phone.Close()

	backend := &cursorTestBackend{
		testScreenCast: testScreenCast{
			actions: make(chan screencast.Input, 4),
			stopped: make(chan struct{}),
		},
		hideCursor: make(chan bool, 1),
	}
	srvConn := &conn{
		srv: &Server{backend: backend}, stream: server, remoteAddr: "127.0.0.1",
		done: make(chan struct{}), deviceID: "phone",
	}
	keys := make([]byte, keySize)
	srvConn.setCodec(keys, keys)

	sc := &ScreenCastClient{
		stream:  phone,
		codec:   NewFrameCodec(keys, keys),
		frames:  make(chan ScreenCastFrame, 2),
		cursors: make(chan model.CursorShape, 4),
		acks:    make(chan uint64, 8),
		errs:    make(chan string, 4),
		done:    make(chan struct{}),
	}
	go sc.readLoop()
	defer sc.Close()

	done := make(chan struct{})
	go func() {
		defer close(done)
		srvConn.serveScreenCast(screenCastHello{HideCursor: true})
	}()

	select {
	case hidden := <-backend.hideCursor:
		if !hidden {
			t.Fatal("expected CaptureScreen to receive HideCursor=true")
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for CaptureScreen")
	}

	select {
	case <-sc.Frames():
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for initial frame")
	}

	select {
	case shape := <-sc.Cursors():
		if shape.Seed != 42 || shape.Width != 24 || shape.Height != 32 || shape.HotX != 4 || shape.HotY != 5 || len(shape.PNG) != 4 {
			t.Fatalf("unexpected cursor shape: %+v", shape)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for cursor shape")
	}

	seq, err := sc.SendInputSeq(model.Input{Action: "click", X: 0.4, Y: 0.6})
	if err != nil || seq == 0 {
		t.Fatalf("SendInputSeq: seq=%d err=%v", seq, err)
	}
	select {
	case got := <-backend.actions:
		if got.Action != "click" || got.Seq != seq {
			t.Fatalf("unexpected input delivered: %+v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for click input")
	}
	select {
	case acked := <-sc.Acks():
		if acked != seq {
			t.Fatalf("ack seq = %d, want %d", acked, seq)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for input ack")
	}

	_ = sc.Close()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("serveScreenCast did not stop")
	}
}
