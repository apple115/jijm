package app

import (
	"context"
	"math"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"jijm/internal/screencast"
)

func TestCastPortraitLayoutMetricsSubtractsSafeArea(t *testing.T) {
	// iPhone portrait 393x852 with 50pt top + 34pt bottom safe area.
	stageW, stageH, reserve := castPortraitLayoutMetrics(393, 852, 50, 0, 34, 0)
	availW := 393.0
	availH := 852.0 - 50.0 - 34.0

	if math.Abs((stageW+castPortraitStagePadX)-availW) > 0.01 {
		t.Fatalf("stageW=%v + pad != availW=%v", stageW, availW)
	}
	if math.Abs((stageH+reserve+castPortraitToolbarHeight+castPortraitStagePadTop)-availH) > 0.01 {
		t.Fatalf("stageH=%v + reserve=%v + chrome != availH=%v", stageH, reserve, availH)
	}
	// The stage keeps its original size: the trackpad absorbs the removed
	// second toolbar row, so stageH is unchanged from the two-row layout.
	if stageH >= 460 {
		t.Fatalf("expected stageH < 460 with safe area subtracted, got %v", stageH)
	}
	wantReserve := availH*0.35 - castPortraitTrackpadStep + (castPortraitChromeHeight - castPortraitToolbarHeight)
	if math.Abs(reserve-wantReserve) > 0.05 {
		t.Fatalf("reserve=%v, want trackpad shrunk one row below 35%% plus absorbed row (=%v)", reserve, wantReserve)
	}
	if math.Abs(stageH-447.2) > 0.1 {
		t.Fatalf("expected stageH preserved at 447.2, got %v", stageH)
	}

	// Virtual display spec built from stageW/stageH must match stage aspect ratio closely.
	spec := castAdaptiveVirtualSpec(stageW, stageH, false)
	specAspect := float64(spec.Width) / float64(spec.Height)
	stageAspect := stageW / stageH
	if math.Abs(specAspect-stageAspect) > 0.02 {
		t.Fatalf("spec aspect %v diverges from stage aspect %v (spec=%+v stage=%vx%v)",
			specAspect, stageAspect, spec, stageW, stageH)
	}

	// Fitted camera image at zoom=1 must never exceed stageBox bounds.
	cam := newCastCamera()
	pic := cam.image(specAspect, stageW, stageH)
	if pic.W > stageW+0.01 || pic.H > stageH+0.01 {
		t.Fatalf("fitted videoBox %+v exceeds stageBox %vx%v", pic, stageW, stageH)
	}
}

func TestCastInputSenderCoalesceDropFlushAndWatchdog(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var (
		mu       sync.Mutex
		moves    [][2]float64
		reliable []screencast.Input
		seq      atomic.Uint64
		stale    atomic.Bool
	)
	staleCh := make(chan struct{}, 1)
	moveGate := make(chan struct{}, 10)
	relGate := make(chan struct{}, 10)

	sender := newCastInputSender(
		func(x, y float64) (uint64, error) {
			mu.Lock()
			moves = append(moves, [2]float64{x, y})
			mu.Unlock()
			moveGate <- struct{}{}
			return seq.Add(1), nil
		},
		func(in screencast.Input) (uint64, error) {
			s := seq.Add(1)
			in.Seq = s
			mu.Lock()
			reliable = append(reliable, in)
			mu.Unlock()
			relGate <- struct{}{}
			return s, nil
		},
		80*time.Millisecond,
		func() {
			stale.Store(true)
			select {
			case staleCh <- struct{}{}:
			default:
			}
		},
	)
	go sender.Run(ctx)
	defer sender.Close()

	// First move sends immediately; burst within 60Hz window coalesces to latest, and FlushMove sends trailing position.
	sender.QueueMove(0.1, 0.1)
	<-moveGate
	sender.QueueMove(0.2, 0.2)
	sender.QueueMove(0.3, 0.3)
	sender.FlushMove()
	<-moveGate

	mu.Lock()
	if len(moves) != 2 || moves[1] != [2]float64{0.3, 0.3} {
		t.Fatalf("expected coalesced move to (0.3,0.3), got %+v", moves)
	}
	mu.Unlock()

	// Click must discard any unsent pending move and send click directly.
	sender.QueueMove(0.4, 0.4)
	sender.QueueReliable(screencast.Input{Action: "click", X: 0.6, Y: 0.6})
	<-relGate

	mu.Lock()
	if len(reliable) != 1 || reliable[0].Action != "click" || reliable[0].X != 0.6 {
		t.Fatalf("expected click, got %+v", reliable)
	}
	clickSeq := reliable[0].Seq
	mu.Unlock()
	sender.Ack(clickSeq)

	// Up must flush pending move as a drag before sending up.
	sender.QueueMove(0.75, 0.85)
	sender.QueueReliable(screencast.Input{Action: "up", X: 0.75, Y: 0.85})
	<-relGate
	<-relGate

	mu.Lock()
	if len(reliable) != 3 || reliable[1].Action != "drag" || reliable[2].Action != "up" {
		t.Fatalf("expected drag flushed before up, got %+v", reliable)
	}
	mu.Unlock()

	// Do not ack the up; watchdog should fire stale callback.
	select {
	case <-staleCh:
		if !stale.Load() {
			t.Fatal("stale callback did not mark stale")
		}
	case <-time.After(time.Second):
		t.Fatal("expected watchdog to fire on unacked reliable input")
	}
}
