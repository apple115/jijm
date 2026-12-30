package remote

import (
	"context"
	"net"
	"testing"
	"time"

	"jijm/internal/screencast"
)

type pacerTestClock struct{ now time.Time }

func (c *pacerTestClock) Now() time.Time { return c.now }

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

	wait, accepted := pacer.reserve(1_400_000, false)
	if accepted || wait <= screenCastMaxPacerWait {
		t.Fatalf("huge reserve = wait %v accepted %v, want rejection", wait, accepted)
	}
	clock.now = clock.now.Add(30 * time.Millisecond)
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

	wait, accepted := pacer.reserve(2*burst, false)
	if !accepted || wait < 29*time.Millisecond || wait > 31*time.Millisecond {
		t.Fatalf("reserve after idle = wait %v accepted %v, want ~30ms/true", wait, accepted)
	}
}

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

	// Slow start: initial rate is half the cap.
	bps, changed := controller.apply(screenCastStatsReport{Frames: 120, WindowMS: 2000})
	if !changed || bps != 6_600_000 {
		t.Fatalf("good window from slow start = %d changed=%v, want 6600000/true", bps, changed)
	}

	bps, changed = controller.apply(screenCastStatsReport{Frames: 118, Freezes: 1, WindowMS: 2000})
	if !changed || bps != 4_950_000 {
		t.Fatalf("freeze window = %d changed=%v, want 4950000/true", bps, changed)
	}

	bps, _ = controller.apply(screenCastStatsReport{Frames: 0, WindowMS: 2000})
	if bps != 3_712_500 {
		t.Fatalf("silent window = %d, want 3712500", bps)
	}

	bps, changed = controller.apply(screenCastStatsReport{Frames: 120, SeqGaps: 2, WindowMS: 2000})
	if !changed || bps != 4_083_750 {
		t.Fatalf("recovery window = %d changed=%v, want 4083750/true", bps, changed)
	}

	bps, _ = controller.apply(screenCastStatsReport{Frames: 120, SeqGaps: 3, WindowMS: 2000})
	if bps != 3_062_812 {
		t.Fatalf("gap window = %d, want 3062812", bps)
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
	pacer := newTestPacer(clock)

	pacer.setBitrate(16_000_000)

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

	// Slow start: controller opens at half the 12M cap (6M); a freeze
	// window cuts to 4.5M, a good window grows AIMD back to 4.95M.
	sendStats(`{"action":"cast_stats","received_frames":110,"freezes":2,"window_ms":2000}`)
	waitBitrate(4_500_000)

	sendStats(`{"action":"cast_stats","received_frames":118,"seq_gaps":1,"window_ms":2000}`)
	waitBitrate(4_950_000)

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

func TestScreenCastRateControllerUsesQueueDelay(t *testing.T) {
	controller := newScreenCastRateController(12_000_000)

	// Standing queue (p95-min = 50ms): hold, do not grow. Slow start
	// opens this controller at half the 12M cap.
	bps, changed := controller.apply(screenCastStatsReport{
		Frames: 120, WindowMS: 1000, AgeMinMS: 5, AgeP95MS: 55, HasAge: true,
	})
	if changed || bps != 6_000_000 {
		t.Fatalf("queue hold window = %d changed=%v, want 6000000/unchanged", bps, changed)
	}

	// Queue building (95ms) without any freeze yet: cut early.
	bps, changed = controller.apply(screenCastStatsReport{
		Frames: 120, WindowMS: 1000, AgeMinMS: 5, AgeP95MS: 100, HasAge: true,
	})
	if !changed || bps != 4_500_000 {
		t.Fatalf("queue cut window = %d changed=%v, want 4500000/true", bps, changed)
	}

	// Clean link (3ms queue): grow fast (+25%).
	bps, changed = controller.apply(screenCastStatsReport{
		Frames: 120, WindowMS: 1000, AgeMinMS: 2, AgeP95MS: 5, HasAge: true,
	})
	if !changed || bps != 5_625_000 {
		t.Fatalf("clean window = %d changed=%v, want 5625000/true", bps, changed)
	}
}

func TestFramePacerWouldRejectMatchesReserve(t *testing.T) {
	clock := &pacerTestClock{}
	pacer := newTestPacer(clock)

	// Burst available: not rejected, and peek must not consume tokens.
	if pacer.wouldReject(42_000) {
		t.Fatal("peek rejected a frame within burst")
	}
	if _, accepted := pacer.reserve(42_000, false); !accepted {
		t.Fatal("reserve after peek should still have its burst")
	}
	// Tokens exhausted: a huge frame would wait >100ms -> reject.
	if !pacer.wouldReject(1_400_000) {
		t.Fatal("peek accepted a frame that would wait past the cap")
	}
	// After enough simulated time passes, tokens refill.
	clock.now = clock.now.Add(200 * time.Millisecond)
	if pacer.wouldReject(42_000) {
		t.Fatal("peek rejected after refill")
	}
}

func TestFramePacerBurstAdaptation(t *testing.T) {
	clock := &pacerTestClock{}
	pacer := newTestPacer(clock) // 8Mbps -> pacing 1.4MB/s, burst 30ms = 42KB

	// Congested burst (10ms) caps the bucket at a third of clean.
	pacer.setBurstDuration(screenCastBurstCongested)
	if pacer.burstBytes != 14_000 {
		t.Fatalf("congested burst = %v, want 14000", pacer.burstBytes)
	}
	wait, accepted := pacer.reserve(42_000, false)
	if !accepted || wait < 15*time.Millisecond || wait > 25*time.Millisecond {
		t.Fatalf("reserve 42KB congested = wait %v accepted %v, want ~20ms/true", wait, accepted)
	}
	// Restoring the clean burst restores the 30ms bucket.
	pacer.setBurstDuration(screenCastBurstDuration)
	if pacer.burstBytes != 42_000 {
		t.Fatalf("clean burst = %v, want 42000", pacer.burstBytes)
	}
}
