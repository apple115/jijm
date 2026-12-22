package remote

import (
	"net"
	"testing"
	"time"
)

func TestScreenCastClientReceivesFramesAndSendsInput(t *testing.T) {
	serverSide, clientSide := net.Pipe()
	key := [32]byte{1, 2, 3, 4}
	serverCodec := NewFrameCodec(key[:], key[:])
	clientCodec := NewFrameCodec(key[:], key[:])

	sc := &ScreenCastClient{
		stream: clientSide,
		codec:  clientCodec,
		frames: make(chan ScreenCastFrame, 8),
		errs:   make(chan string, 4),
		done:   make(chan struct{}),
	}
	go sc.readLoop()
	defer sc.Close()

	// Send one encrypted computer.frame from server -> client.
	payload, err := packScreenCastFrame(ScreenCastFrameHeader{
		Seq:       7,
		Width:     1280,
		Height:    720,
		AtMS:      time.Now().UnixMilli(),
		MediaType: "video/h264",
		Keyframe:  true,
	}, []byte{0, 0, 0, 1, 0x65})
	if err != nil {
		t.Fatalf("packScreenCastFrame: %v", err)
	}
	sealed := serverCodec.Seal(DirectionS2C, payload)
	if _, err := serverSide.Write(sealed); err != nil {
		t.Fatalf("server write: %v", err)
	}

	select {
	case frame := <-sc.Frames():
		if frame.Header.Seq != 7 || !frame.Header.Keyframe || frame.Header.Width != 1280 || len(frame.Data) != 5 {
			t.Fatalf("unexpected frame: %+v", frame)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for screen cast frame")
	}

	// Send keyframe request from client -> server (net.Pipe is unbuffered).
	errCh := make(chan error, 1)
	go func() {
		errCh <- sc.RequestKeyFrame()
	}()
	wire, err := readWireFrame(serverSide)
	if err != nil {
		t.Fatalf("server readWireFrame: %v", err)
	}
	if err := <-errCh; err != nil {
		t.Fatalf("RequestKeyFrame: %v", err)
	}
	plain, err := serverCodec.Open(DirectionC2S, wire)
	if err != nil {
		t.Fatalf("server Open: %v", err)
	}
	if string(plain) != `{"action":"keyframe"}` {
		t.Fatalf("unexpected input payload: %s", string(plain))
	}

	// Close cleanly.
	_ = sc.Close()
	select {
	case <-sc.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for ScreenCastClient close")
	}
}
