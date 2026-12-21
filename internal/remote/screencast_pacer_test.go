package remote

import (
	"context"
	"net"
	"testing"
	"time"

	"jijm/internal/screencast"
)

// pacerTestClock is a manually advanced clock for framePacer tests.
type pacerTestClock struct{ now time.Time }

func (c *pacerTestClock) Now() time.Time { return c.now }

// newTestPacer returns a pacer for an 8 Mbps encoder: pacing rate
// 1.4 MB/s, burst allowance 30 ms of that rate (42,000 bytes).
func newTestPacer(clock *pacerTestClock) *framePacer {
	pacer := newFramePacer(8_000_000)
	pacer.now = clock.Now
	clock.now = time.Unix(1_700_000_000, 0)
	pacer.last = clock.now
	return pacer
}

func TestFramePacerBurstThenWait(t *testing.T) {
	clock := &pacerTestClock{}
	pacer := newTestPacer(clock)
	const burst = 42_000

	wait, accepted := pacer.reserve(burst, false)
	if !accepted || wait != 0 {
		t.Fatalf("burst reserve = wait %v accepted %v, want 0/true", wait, accepted)
	}
	// 14,000 more bytes at a 1.4 MB/s pacing rate cost a 10 ms wait.
	wait, accepted = pacer.reserve(14_000, false)
	if !accepted || wait < 9*time.Millisecond || wait > 11*time.Millisecond {
		t.Fatalf("over-burst reserve = wait %v accepted %v, want ~10ms/true", wait, accepted)
	}
}

func TestFramePacerRejectsBeyondMaxWaitWithoutSpending(t *testing.T) {
	clock := &pacerTestClock{}
	pacer := newTestPacer(clock)
	const burst = 42_000

	if _, accepted := pacer.reserve(burst, false); !accepted {
		t.Fatal("burst reserve rejected")
	}
	// A 1.4 MB frame would wait a full second: rejected, and the tokens
	// it did not spend must still be there afterwards.
	wait, accepted := pacer.reserve(1_400_000, false)
	if accepted || wait <= screenCastMaxPacerWait {
		t.Fatalf("huge reserve = wait %v accepted %v, want rejection", wait, accepted)
	}
	clock.now = clock.now.Add(30 * time.Millisecond) // refills one burst
	wait, accepted = pacer.reserve(burst, false)
	if !accepted || wait != 0 {
		t.Fatalf("reserve after rejection = wait %v accepted %v, want 0/true", wait, accepted)
	}
}

func TestFramePacerKeyframeAcceptedAndDebtForgiven(t *testing.T) {
	clock := &pacerTestClock{}
	pacer := newTestPacer(clock)
	const burst = 42_000

	wait, accepted := pacer.reserve(10*burst, true)
	if !accepted || wait != 0 {
		t.Fatalf("keyframe reserve = wait %v accepted %v, want immediate", wait, accepted)
	}
	// Debt is forgiven below one burst, so after 30 ms of refill the
	// pacer is back near zero instead of owing nine bursts: one more
	// burst waits ~30 ms rather than being rejected outright.
	clock.now = clock.now.Add(30 * time.Millisecond)
	wait, accepted = pacer.reserve(burst, false)
	if !accepted || wait < 29*time.Millisecond || wait > 31*time.Millisecond {
		t.Fatalf("reserve after keyframe debt = wait %v accepted %v, want ~30ms/true", wait, accepted)
	}
}

func TestFramePacerRefillCapsAtBurst(t *testing.T) {
	clock := &pacerTestClock{}
	pacer := newTestPacer(clock)
	const burst = 42_000

	clock.now = clock.now.Add(10 * time.Second)
	// Even after a long idle the bucket holds only one burst allowance.
	wait, accepted := pacer.reserve(2*burst, false)
	if !accepted || wait < 29*time.Millisecond || wait > 31*time.Millisecond {
		t.Fatalf("reserve after idle = wait %v accepted %v, want ~30ms/true", wait, accepted)
	}
}

// keyframeRequestBackend records the FrameControl handed to capture so the
// test can observe keyframe requests arriving over the input channel.
type keyframeRequestBackend struct {
	Backend
	actions chan screencast.Input
	control chan *screencast.FrameControl
	stopped chan struct{}
}

func (b *keyframeRequestBackend) ScreenCastAvailable() bool { return true }
func (b *keyframeRequestBackend) CanControlScreen() bool    { return true }

func (b *keyframeRequestBackend) CaptureScreen(ctx context.Context, config screencast.Config,
	send func(context.Context, screencast.Frame) error) error {
	defer close(b.stopped)
	b.control <- config.Control
	if err := send(ctx, screencast.Frame{Data: []byte{1}, Width: 640, Height: 360, Keyframe: true}); err != nil {
		return err
	}
	<-ctx.Done()
	return ctx.Err()
}

func (b *keyframeRequestBackend) NewScreenController(uint32) screencast.Controller {
	return testScreenController{b.actions}
}

func TestScreenCastKeyframeInputRequestsKeyFrame(t *testing.T) {
	server, phone := net.Pipe()
	defer server.Close()
	defer phone.Close()
	_ = phone.SetDeadline(time.Now().Add(2 * time.Second))

	backend := &keyframeRequestBackend{
		actions: make(chan screencast.Input, 1),
		control: make(chan *screencast.FrameControl, 1),
		stopped: make(chan struct{}),
	}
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
	if _, err := peer.Open(DirectionS2C, wire); err != nil {
		t.Fatal(err)
	}
	var control *screencast.FrameControl
	select {
	case control = <-backend.control:
	case <-time.After(time.Second):
		t.Fatal("capture never started")
	}
	if control == nil {
		t.Fatal("capture config carries no FrameControl")
	}

	if _, err := phone.Write(peer.Seal(DirectionC2S, []byte(`{"action":"keyframe"}`))); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for !control.PendingKeyFrameRequest() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !control.PendingKeyFrameRequest() {
		t.Fatal("keyframe input did not reach FrameControl")
	}
	select {
	case input := <-backend.actions:
		t.Fatalf("keyframe input leaked to screen controller: %+v", input)
	default:
	}

	_ = phone.Close()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("cast kept running after the client closed its stream")
	}
}

func TestScreenCastRateControllerCutsOnBadAndRecoversOnGood(t *testing.T) {
	controller := newScreenCastRateController(12_000_000)

	// A good window at the cap does not change anything.
	bps, changed := controller.apply(screenCastStatsReport{Frames: 120, WindowMS: 2000})
	if changed || bps != 12_000_000 {
		t.Fatalf("good window at cap = %d changed=%v, want cap/unchanged", bps, changed)
	}
	// A freeze cuts multiplicatively.
	bps, changed = controller.apply(screenCastStatsReport{Frames: 118, Freezes: 1, WindowMS: 2000})
	if !changed || bps != 9_000_000 {
		t.Fatalf("freeze window = %d changed=%v, want 9000000/true", bps, changed)
	}
	// A silent window (no frames at all) is also bad.
	bps, _ = controller.apply(screenCastStatsReport{Frames: 0, WindowMS: 2000})
	if bps != 6_750_000 {
		t.Fatalf("silent window = %d, want 6750000", bps)
	}
	// Good windows recover gradually: +10% each.
	bps, changed = controller.apply(screenCastStatsReport{Frames: 120, SeqGaps: 2, WindowMS: 2000})
	if !changed || bps != 7_425_000 {
		t.Fatalf("recovery window = %d changed=%v, want 7425000/true", bps, changed)
	}
	// Many seq gaps are bad even with frames flowing.
	bps, _ = controller.apply(screenCastStatsReport{Frames: 120, SeqGaps: 3, WindowMS: 2000})
	if bps != 5_568_750 {
		t.Fatalf("gap window = %d, want 5568750", bps)
	}
}

func TestScreenCastRateControllerFloorAndCap(t *testing.T) {
	controller := newScreenCastRateController(2_000_000)
	bad := screenCastStatsReport{Frames: 0, WindowMS: 2000}
	for range 40 {
		controller.apply(bad)
	}
	if got := controller.currentBps(); got != 500_000 {
		t.Fatalf("floor = %d, want cap/4 = 500000", got)
	}
	for range 90 {
		controller.apply(screenCastStatsReport{Frames: 60, WindowMS: 2000})
	}
	if got := controller.currentBps(); got != 2_000_000 {
		t.Fatalf("cap = %d, want 2000000", got)
	}
}

func TestFramePacerSetBitrateRetunesBucket(t *testing.T) {
	clock := &pacerTestClock{}
	pacer := newTestPacer(clock) // 8 Mbps: rate 1.4 MB/s, burst 42,000

	pacer.setBitrate(16_000_000) // rate 2.8 MB/s, burst 84,000
	// Existing tokens (42,000) are kept; the next 42,000 bytes now wait
	// only 15 ms instead of 30 ms at the old rate.
	wait, accepted := pacer.reserve(84_000, false)
	if !accepted || wait < 14*time.Millisecond || wait > 16*time.Millisecond {
		t.Fatalf("reserve after retune = wait %v accepted %v, want ~15ms/true", wait, accepted)
	}
}

func TestScreenCastStatsInputAdjustsBitrate(t *testing.T) {
	server, phone := net.Pipe()
	defer server.Close()
	defer phone.Close()
	_ = phone.SetDeadline(time.Now().Add(2 * time.Second))

	backend := &keyframeRequestBackend{
		actions: make(chan screencast.Input, 1),
		control: make(chan *screencast.FrameControl, 1),
		stopped: make(chan struct{}),
	}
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
	if _, err := peer.Open(DirectionS2C, wire); err != nil {
		t.Fatal(err)
	}
	var control *screencast.FrameControl
	select {
	case control = <-backend.control:
	case <-time.After(time.Second):
		t.Fatal("capture never started")
	}

	sendStats := func(payload string) {
		t.Helper()
		if _, err := phone.Write(peer.Seal(DirectionC2S, []byte(payload))); err != nil {
			t.Fatal(err)
		}
	}
	waitBitrate := func(want int) {
		t.Helper()
		deadline := time.Now().Add(time.Second)
		for control.DesiredBitrateBps() != want && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		if got := control.DesiredBitrateBps(); got != want {
			t.Fatalf("desired bitrate = %d, want %d", got, want)
		}
	}

	// Direct cap is 12 Mbps; one freeze-heavy window cuts to 9 Mbps.
	sendStats(`{"action":"cast_stats","received_frames":110,"freezes":2,"window_ms":2000}`)
	waitBitrate(9_000_000)
	// A clean window then recovers by 10%.
	sendStats(`{"action":"cast_stats","received_frames":118,"seq_gaps":1,"window_ms":2000}`)
	waitBitrate(9_900_000)

	select {
	case input := <-backend.actions:
		t.Fatalf("cast_stats leaked to screen controller: %+v", input)
	default:
	}

	_ = phone.Close()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("cast kept running after the client closed its stream")
	}
}
