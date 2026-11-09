//go:build darwin && !race

package main

import (
	"encoding/binary"
	"testing"
	"time"

	"jijm/internal/remote"
)

// TestFixtureComputerH264WhenAvailable proves the fixture's real encoder
// path produces the same wire-shaped keyframe the app does. A machine where
// VideoToolbox cannot start skips; the JPEG test covers that path.
//
// It is excluded from -race builds for the same reason as the native
// encoder's smoke test: purego's callback bridge crashes the race detector.
func TestFixtureComputerH264WhenAvailable(t *testing.T) {
	t.Setenv("JIJM_FIXTURE_JPEG", "")
	c := newFixtureComputer()
	t.Cleanup(c.close)

	if _, err := c.ComputerWatch(fixtureComputerWindowA, "auto"); err != nil {
		t.Fatal(err)
	}
	frame, ok := c.ComputerFrame()
	if !ok {
		t.Fatal("no first frame")
	}
	if frame.MediaType != remote.ComputerMediaH264 {
		t.Skipf("VideoToolbox unavailable; fixture used %s", frame.MediaType)
	}
	if frame.Seq != 1 || !frame.Keyframe {
		t.Fatalf("first frame = seq %d keyframe=%v", frame.Seq, frame.Keyframe)
	}
	if len(frame.Data) < 6 {
		t.Fatalf("keyframe = %x", frame.Data)
	}
	spsLength := int(binary.BigEndian.Uint16(frame.Data))
	if spsLength <= 0 || 2+spsLength+2 > len(frame.Data) {
		t.Fatalf("SPS length %d in %d bytes", spsLength, len(frame.Data))
	}
	if ppsLength := int(binary.BigEndian.Uint16(frame.Data[2+spsLength:])); ppsLength <= 0 {
		t.Fatalf("PPS length = %d", ppsLength)
	}

	if err := c.ComputerClick(0.5, 0.5, "left", 1); err != nil {
		t.Fatal(err)
	}
	if _, ok := c.ComputerFrame(); !ok {
		t.Fatal("the click produced no H.264 frame")
	}
}

// nextFixtureFrame calls ComputerFrame the way the server's Publish tick does
// and fails when the encoder does not answer within the deadline. The call
// runs off the test goroutine so a stuck VideoToolbox session is reported as
// a missing frame instead of hanging the test run.
func nextFixtureFrame(t *testing.T, c *fixtureComputer, within time.Duration) remote.ComputerFrame {
	t.Helper()
	type result struct {
		frame remote.ComputerFrame
		ok    bool
	}
	answer := make(chan result, 1)
	go func() {
		frame, ok := c.ComputerFrame()
		answer <- result{frame: frame, ok: ok}
	}()
	select {
	case got := <-answer:
		if !got.ok {
			t.Fatalf("fixture produced no frame within %s", within)
		}
		return got.frame
	case <-time.After(within):
		t.Fatalf("fixture did not produce a frame within %s", within)
		return remote.ComputerFrame{}
	}
}

// newH264FixtureComputer skips when VideoToolbox cannot start, so the test
// guards the H.264 path on the machines that run it.
func newH264FixtureComputer(t *testing.T) *fixtureComputer {
	t.Helper()
	t.Setenv("JIJM_FIXTURE_JPEG", "")
	c := newFixtureComputer()
	t.Cleanup(c.close)
	if _, err := c.ComputerWatch(fixtureComputerWindowA, "auto"); err != nil {
		t.Fatal(err)
	}
	first := nextFixtureFrame(t, c, 5*time.Second)
	if first.MediaType != remote.ComputerMediaH264 {
		t.Skipf("VideoToolbox unavailable; fixture used %s", first.MediaType)
	}
	if first.Seq != 1 || !first.Keyframe {
		t.Fatalf("first frame = seq %d keyframe=%v", first.Seq, first.Keyframe)
	}
	return c
}

// TestFixtureComputerH264RepeatedWatchProducesKeyframe reproduces a phone
// asking for the same window again while the shared encoder is running: the
// app's repeated-watch path retunes the live session and forces an IDR. The
// reused VideoToolbox session must answer with the next seq as a keyframe.
func TestFixtureComputerH264RepeatedWatchProducesKeyframe(t *testing.T) {
	c := newH264FixtureComputer(t)

	if _, err := c.ComputerWatch(fixtureComputerWindowA, "auto"); err != nil {
		t.Fatal(err)
	}
	frame := nextFixtureFrame(t, c, 3*time.Second)
	if frame.Seq != 2 || !frame.Keyframe {
		t.Fatalf("re-watch frame = seq %d keyframe=%v media=%s", frame.Seq, frame.Keyframe, frame.MediaType)
	}
}

// TestFixtureComputerH264RefreshAfterUnwatchProducesKeyframe is the iOS
// refresh sequence: computer.unwatch closes the shared encoder, then a watch
// on the same connection must start a fresh stream on seq 2 with an IDR.
func TestFixtureComputerH264RefreshAfterUnwatchProducesKeyframe(t *testing.T) {
	c := newH264FixtureComputer(t)

	c.ComputerUnwatch()
	if _, err := c.ComputerWatch(fixtureComputerWindowA, "auto"); err != nil {
		t.Fatal(err)
	}
	frame := nextFixtureFrame(t, c, 3*time.Second)
	if frame.Seq != 2 || !frame.Keyframe {
		t.Fatalf("refresh frame = seq %d keyframe=%v media=%s", frame.Seq, frame.Keyframe, frame.MediaType)
	}
}
