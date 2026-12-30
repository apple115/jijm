package app

import (
	"context"
	"math"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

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

	spec := castAdaptiveVirtualSpec(stageW, stageH, false)
	specAspect := float64(spec.Width) / float64(spec.Height)
	stageAspect := stageW / stageH
	if math.Abs(specAspect-stageAspect) > 0.02 {
		t.Fatalf("spec aspect %v diverges from stage aspect %v (spec=%+v stage=%vx%v)",
			specAspect, stageAspect, spec, stageW, stageH)
	}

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

	sender.QueueMove(0.75, 0.85)
	sender.QueueReliable(screencast.Input{Action: "up", X: 0.75, Y: 0.85})
	<-relGate
	<-relGate

	mu.Lock()
	if len(reliable) != 3 || reliable[1].Action != "drag" || reliable[2].Action != "up" {
		t.Fatalf("expected drag flushed before up, got %+v", reliable)
	}
	mu.Unlock()

	select {
	case <-staleCh:
		if !stale.Load() {
			t.Fatal("stale callback did not mark stale")
		}
	case <-time.After(time.Second):
		t.Fatal("expected watchdog to fire on unacked reliable input")
	}
}

func TestPreferredScreenCastCodec(t *testing.T) {
	tests := []struct {
		name       string
		hostKind   string
		advertised []string
		want       string
	}{
		{name: "mac default", hostKind: "mac", advertised: nil, want: "h264"},
		{name: "mac advertising hevc", hostKind: "mac", advertised: []string{"h264", "hevc"}, want: "hevc"},
		{name: "windows defaults to hevc", hostKind: "windows", advertised: nil, want: "hevc"},
		{name: "windows with advertised hevc", hostKind: "windows", advertised: []string{"hevc", "h264"}, want: "hevc"},
		{name: "linux default", hostKind: "linux", advertised: nil, want: "h264"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := preferredScreenCastCodec(tc.hostKind, tc.advertised); got != tc.want {
				t.Fatalf("preferredScreenCastCodec(%q, %v) = %q, want %q", tc.hostKind, tc.advertised, got, tc.want)
			}
		})
	}
}

func TestDesktopCastKeyNamesValidForProtocol(t *testing.T) {
	for key, name := range castKeyNames {
		if err := (screencast.Input{Action: "key", Key: name}).Validate(); err != nil {
			t.Fatalf("key %v maps to invalid cast key %q: %v", key, name, err)
		}
	}
	for _, key := range []ui.Key{ui.KeyDelete, ui.KeyHome, ui.KeyEnd, ui.KeyPageUp, ui.KeyPageDown, ui.KeyF1, ui.KeyF12} {
		if _, ok := castKeyNames[key]; !ok {
			t.Fatalf("desktop cast key %v has no protocol name", key)
		}
	}
}

func TestCastModifierBitsMapsPlatformModifiers(t *testing.T) {
	if got := castModifierBits(ui.Cmd | ui.Shift); got != 8|2 {
		t.Fatalf("Cmd+Shift bits = %d, want %d", got, 8|2)
	}
	if got := castModifierBits(ui.Ctrl | ui.Alt); got != 1|4 {
		t.Fatalf("Ctrl+Alt bits = %d, want %d", got, 1|4)
	}
}

func TestDesktopScreenCastOverlayRendersAndKeepsKeyboardInput(t *testing.T) {
	a, tt, _, _ := sidebarUXFixture(t)
	a.workbenchPage = pageScreenCast
	a.screenCastHostID = "aaaaaaaaaaaaaaaa"
	a.castClient.hostID = "aaaaaaaaaaaaaaaa"
	a.castClient.phase = castError
	a.castClient.errMsg = "offline"
	a.castClient.keyboardOpen = true
	tt.Frame()
	if _, ok := tt.Find("cast.close"); !ok {
		t.Fatalf("desktop screen cast overlay missing close control: %q", tt.Texts())
	}
	if _, ok := tt.Find("cast.textInput"); !ok {
		t.Fatalf("desktop screen cast overlay missing keyboard capture input: %q", tt.Texts())
	}
	if tt.HasText("Trackpad") {
		t.Fatalf("desktop screen cast overlay rendered mobile trackpad: %q", tt.Texts())
	}
}

func TestMachineScreenCastRowOpensRightMainPage(t *testing.T) {
	a, tt, _, _ := sidebarUXFixture(t)
	hostID := "bbbbbbbbbbbbbbbb"
	rec := testRemoteHostRecord(hostID, "apple115")
	rec.Kind = "windows"
	a.remoteHosts = settingsHostManagerForTest(t, rec)
	tt.Frame()
	requireSidebarRect(t, tt, "history machine host:"+hostID)
	requireSidebarRect(t, tt, "machine screen cast "+hostID)

	// Drop pairing before clicking so opening the page fails immediately instead of dialing 192.0.2.10.
	a.remoteHosts = nil
	if err := tt.Click("machine screen cast " + hostID); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.workbenchPage != pageScreenCast || a.screenCastHostID != hostID {
		t.Fatalf("cast page = %v host=%q", a.workbenchPage, a.screenCastHostID)
	}
	if _, ok := tt.Find("cast.close"); !ok {
		t.Fatalf("right main cast page missing close control: %q", tt.Texts())
	}
	if _, ok := tt.Find("cast.textInput"); !ok {
		t.Fatalf("right main cast page missing keyboard capture input: %q", tt.Texts())
	}
	requireSidebarRect(t, tt, "new chat")
	stage := requireSidebarRect(t, tt, "cast.stage")
	if stage.X < 250 || stage.W < 300 || stage.H < 200 {
		t.Fatalf("cast stage is not embedded in the right main area: %+v", stage)
	}
}
