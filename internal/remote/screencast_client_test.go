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

	_ = sc.Close()
	select {
	case <-sc.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for ScreenCastClient close")
	}
}

func TestCastStatsTrackerWindowsAndAges(t *testing.T) {
	var tr castStatsTracker
	at := time.Now().Add(-20 * time.Millisecond).UnixMilli()
	if gap := tr.record(1, at); gap {
		t.Fatal("first frame reported a gap")
	}
	tr.record(2, at)
	if gap := tr.record(5, at); !gap {
		t.Fatal("seq jump 2->5 did not report a gap")
	}
	tr.noteKeyFrameRequest()
	tr.noteKeyFrameRequest()

	input := tr.flush()
	if input.Action != "cast_stats" || input.ReceivedFrames != 3 {
		t.Fatalf("flush frames = %+v, want cast_stats/3", input)
	}
	if input.SeqGaps != 2 {
		t.Fatalf("flush gaps = %d, want 2 (seq 3,4 missing)", input.SeqGaps)
	}
	if input.KeyframeRequests != 2 {
		t.Fatalf("flush keyframe requests = %d, want 2", input.KeyframeRequests)
	}
	if input.AgeMinMS <= 0 || input.AgeP95MS < input.AgeMinMS {
		t.Fatalf("flush ages min=%d p95=%d, want min>0 and p95>=min", input.AgeMinMS, input.AgeP95MS)
	}
	// Window resets after flush.
	again := tr.flush()
	if again.ReceivedFrames != 0 || again.SeqGaps != 0 || again.KeyframeRequests != 0 {
		t.Fatalf("second flush not reset: %+v", again)
	}
}
