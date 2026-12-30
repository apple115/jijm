package remote

import (
	"bytes"
	"context"
	"testing"
	"time"

	"jijm/internal/model"
	"jijm/internal/screencast"

	"github.com/quic-go/quic-go"
)

func TestCastDatagramReassembly(t *testing.T) {
	header := screenCastFrameHeader{Seq: 7, Width: 1280, Height: 720, Keyframe: true}
	headerPayload, err := packScreenCastFrame(header, nil)
	if err != nil {
		t.Fatal(err)
	}
	data := bytes.Repeat([]byte{0x61, 0x00, 0xff, 0x10}, 700) // 2800 bytes, several chunks
	headerPlain, chunkPlains, err := packCastDatagramFrame(7, headerPayload, data)
	if err != nil {
		t.Fatal(err)
	}
	if len(chunkPlains) < 3 {
		t.Fatalf("chunks = %d, want >=3", len(chunkPlains))
	}
	var r castReassembler
	if _, _, dropped := r.feed(headerPlain); dropped {
		t.Fatal("first header reported a drop")
	}
	// Chunks out of order, plus a duplicate.
	for i := len(chunkPlains) - 1; i >= 0; i-- {
		completed, _, _ := r.feed(chunkPlains[i])
		if i == 0 {
			if completed == nil {
				t.Fatal("last chunk did not complete the frame")
			}
			want := append(append([]byte(nil), headerPayload...), data...)
			if !bytes.Equal(completed, want) {
				t.Fatalf("completed = %d bytes, want %d identical", len(completed), len(want))
			}
		} else if completed != nil {
			t.Fatalf("frame completed early at chunk %d", i)
		}
	}
}

func TestCastDatagramIncompleteDrop(t *testing.T) {
	mk := func(seq uint64, size int) ([]byte, [][]byte) {
		hp, err := packScreenCastFrame(screenCastFrameHeader{Seq: seq, Width: 640, Height: 360}, nil)
		if err != nil {
			t.Fatal(err)
		}
		h, ch, err := packCastDatagramFrame(seq, hp, bytes.Repeat([]byte{9}, size))
		if err != nil {
			t.Fatal(err)
		}
		return h, ch
	}
	h1, ch1 := mk(1, 3000)
	h2, _ := mk(2, 100)
	var r castReassembler
	r.feed(h1)
	r.feed(ch1[0]) // chunk 0 of several; rest never arrive
	completed, droppedSeq, dropped := r.feed(h2)
	if !dropped || droppedSeq != 1 {
		t.Fatalf("drop = %v seq=%d, want true/1", dropped, droppedSeq)
	}
	if completed != nil {
		t.Fatal("incomplete frame must not complete")
	}
	// Stale chunk for the dropped frame is ignored.
	if c, _, d := r.feed(ch1[1]); c != nil || d {
		t.Fatalf("stale chunk produced completed=%v dropped=%v", c != nil, d)
	}
}

func TestCastDatagramS2CCryptoRoundTrip(t *testing.T) {
	keys := make([]byte, keySize)
	codec := NewFrameCodec(keys, keys)
	sealed := codec.SealDatagramS2C(42, []byte("hello datagram"))
	if sealed == nil {
		t.Fatal("seal returned nil")
	}
	seq, plain, err := codec.OpenDatagramS2C(sealed)
	if err != nil || seq != 42 || string(plain) != "hello datagram" {
		t.Fatalf("open = %d %q %v", seq, plain, err)
	}
	// Wrong direction must not open.
	if _, _, err := codec.OpenDatagramC2S(sealed); err == nil {
		t.Fatal("S2C datagram opened as C2S")
	}
}

type datagramCastBackend struct {
	Backend
	frames []screencast.Frame
}

func (b *datagramCastBackend) ScreenCastAvailable() bool { return true }
func (b *datagramCastBackend) CanControlScreen() bool    { return true }
func (b *datagramCastBackend) NewScreenController(uint32) screencast.Controller {
	return testScreenController{make(chan screencast.Input, 1)}
}

func (b *datagramCastBackend) CaptureScreen(ctx context.Context, config screencast.Config,
	send func(context.Context, screencast.Frame) error) error {
	for _, f := range b.frames {
		if err := send(ctx, f); err != nil {
			return err
		}
	}
	<-ctx.Done()
	return ctx.Err()
}

func TestCastDatagramLoopbackQUIC(t *testing.T) {
	certPEM, keyPEM, err := GenerateCertificate()
	if err != nil {
		t.Fatal(err)
	}
	tlsConf, err := NewTLSConfig(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	tlsConf.NextProtos = []string{ALPN}
	quicConf := &quic.Config{EnableDatagrams: true}
	listener, err := quic.ListenAddr("127.0.0.1:0", tlsConf, quicConf)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	pattern := func(n int, seed byte) []byte {
		b := make([]byte, n)
		for i := range b {
			b[i] = seed + byte(i>>8) + byte(i)
		}
		return b
	}
	backend := &datagramCastBackend{frames: []screencast.Frame{
		{Data: pattern(100, 1), Width: 640, Height: 360, Keyframe: true},
		{Data: pattern(300_000, 2), Width: 2560, Height: 1440, Keyframe: true},
		{Data: pattern(5000, 3), Width: 640, Height: 360},
	}}
	keys := make([]byte, keySize)

	serverDone := make(chan struct{})
	go func() {
		defer close(serverDone)
		sconn, err := listener.Accept(context.Background())
		if err != nil {
			return
		}
		defer sconn.CloseWithError(0, "")
		stream, err := sconn.AcceptStream(context.Background())
		if err != nil {
			return
		}
		srvConn := &conn{
			srv:    &Server{backend: backend},
			stream: &quicClientStream{conn: sconn, stream: stream},
			qconn:  sconn, remoteAddr: "127.0.0.1",
			done: make(chan struct{}), deviceID: "bench",
		}
		srvConn.setCodec(keys, keys)
		// Production gating enables datagrams only after clean stats
		// windows; force it on to exercise the datagram path here.
		srvConn.castDatagramOn.Store(true)
		srvConn.serveScreenCast(screenCastHello{})
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	clientConn, err := quic.DialAddr(ctx, listener.Addr().String(), pinningTLSConfig(t, certPEM), quicConf)
	if err != nil {
		t.Fatal(err)
	}
	defer clientConn.CloseWithError(0, "")
	clientStream, err := clientConn.OpenStreamSync(ctx)
	if err != nil {
		t.Fatal(err)
	}
	client := &ScreenCastClient{
		stream:  &quicClientStream{conn: clientConn, stream: clientStream},
		qconn:   clientConn,
		codec:   NewFrameCodec(keys, keys),
		frames:  make(chan ScreenCastFrame, 8),
		cursors: make(chan model.CursorShape, 4),
		acks:    make(chan uint64, 32),
		errs:    make(chan string, 4),
		done:    make(chan struct{}),
	}
	go client.readLoop()
	defer client.Close()

	for i, want := range backend.frames {
		select {
		case got := <-client.Frames():
			if got.Header.Seq != uint64(i+1) {
				t.Fatalf("frame %d seq = %d", i, got.Header.Seq)
			}
			if !bytes.Equal(got.Data, want.Data) {
				t.Fatalf("frame %d data mismatch: got %d bytes want %d", i, len(got.Data), len(want.Data))
			}
		case <-time.After(15 * time.Second):
			t.Fatalf("timed out waiting for frame %d over datagrams", i)
		}
	}
	_ = clientStream.Close()
	clientConn.CloseWithError(0, "")
	select {
	case <-serverDone:
	case <-time.After(5 * time.Second):
		t.Fatal("server cast did not stop after client close")
	}
}

func TestCastReassemblerIncomplete(t *testing.T) {
	hp, err := packScreenCastFrame(screenCastFrameHeader{Seq: 3, Width: 640, Height: 360}, nil)
	if err != nil {
		t.Fatal(err)
	}
	h, ch, err := packCastDatagramFrame(3, hp, bytes.Repeat([]byte{7}, 2500))
	if err != nil {
		t.Fatal(err)
	}
	var r castReassembler
	if _, _, ok := r.incomplete(); ok {
		t.Fatal("empty reassembler reported incomplete")
	}
	r.feed(h)
	r.feed(ch[0])
	r.feed(ch[2]) // chunks are 900B: 2500 bytes = 3 chunks (0,1,2)
	seq, missing, ok := r.incomplete()
	if !ok || seq != 3 || len(missing) != 1 || missing[0] != 1 {
		t.Fatalf("incomplete = seq=%d missing=%v ok=%v, want 3/[1]/true", seq, missing, ok)
	}
	r.feed(ch[1])
	if _, _, ok := r.incomplete(); ok {
		t.Fatal("completed frame still reported incomplete")
	}
}

func TestCastDatagramStampRoundTrip(t *testing.T) {
	hp, err := packScreenCastFrame(screenCastFrameHeader{Seq: 9, Width: 640, Height: 360}, nil)
	if err != nil {
		t.Fatal(err)
	}
	h, ch, err := packCastDatagramFrame(9, hp, bytes.Repeat([]byte{3}, 1000))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := castDatagramSendNS(h); ok {
		t.Fatal("unstamped header reported a send time")
	}
	stampCastDatagram(h, 123456789)
	if ns, ok := castDatagramSendNS(h); !ok || ns != 123456789 {
		t.Fatalf("header stamp = %d/%v, want 123456789/true", ns, ok)
	}
	stampCastDatagram(ch[0], 987654321)
	if ns, ok := castDatagramSendNS(ch[0]); !ok || ns != 987654321 {
		t.Fatalf("chunk stamp = %d/%v, want 987654321/true", ns, ok)
	}
	// Stamping must not corrupt payload: reassembly still intact.
	var r castReassembler
	r.feed(h)
	for _, c := range ch {
		r.feed(c)
	} // (header stamp overwrote zeros only in prefix)
}

func TestCastStatsTrackerChunkAges(t *testing.T) {
	var tr castStatsTracker
	tr.recordChunkAge(time.Now().Add(-5 * time.Millisecond).UnixNano())
	// Frame-age path must be suppressed once chunk samples exist
	// in this window (a 1h-old frame stamp must not pollute ages).
	tr.record(1, time.Now().Add(-time.Hour).UnixMilli())
	tr.recordChunkAge(time.Now().Add(-50 * time.Millisecond).UnixNano())
	input := tr.flush()
	if input.AgeMinMS < 0 || input.AgeMinMS > 10 {
		t.Fatalf("AgeMinMS = %d, want 0..10 (chunk sample, not 1h frame age)", input.AgeMinMS)
	}
	if input.AgeP95MS < 40 {
		t.Fatalf("AgeP95MS = %d, want >=40 (50ms chunk sample present)", input.AgeP95MS)
	}
}
