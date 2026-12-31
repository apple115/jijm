package app

import (
	"context"
	"io"
	"math"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/style"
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

// On iPad the cast stage is a trackpad, not a touchscreen: finger travel
// moves the cursor relatively, a tap clicks at the cursor (not at the
// finger point), a still long-press right-clicks, a long-press-and-slide
// drags, and two fingers travelling together scroll.
func TestIPadCastStageTrackpadGestures(t *testing.T) {
	a := NewMobile()
	var mu sync.Mutex
	var reliable []screencast.Input
	var moves [][2]float64
	sender := newCastInputSender(
		func(x, y float64) (uint64, error) {
			mu.Lock()
			moves = append(moves, [2]float64{x, y})
			mu.Unlock()
			return 0, nil
		},
		func(input screencast.Input) (uint64, error) {
			mu.Lock()
			reliable = append(reliable, input)
			mu.Unlock()
			return 0, nil
		},
		0, func() {})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	defer sender.Close()
	go sender.Run(ctx)

	a.mobileMode = true
	a.castClient.sender = sender
	a.castClient.phase = castPlaying
	a.castClient.sourceAspect = 16.0 / 10.0
	a.castClient.camera = newCastCamera()
	a.mobileUI.castOpen = true
	a.publishUI()

	tt := ui.NewTester(a.MobileView, 1180, 820)
	tt.Frame()
	stage, ok := tt.Find("cast.stageOverlay")
	if !ok || stage.W < 200 || stage.H < 200 {
		t.Fatalf("expected iPad cast stage overlay, ok=%v rect=%+v", ok, stage)
	}
	cx := stage.X + stage.W/2
	cy := stage.Y + stage.H/2

	waitFor := func(cond func() bool) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			mu.Lock()
			done := cond()
			mu.Unlock()
			if done {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	snapshot := func() ([]screencast.Input, [][2]float64) {
		mu.Lock()
		defer mu.Unlock()
		return append([]screencast.Input(nil), reliable...), append([][2]float64(nil), moves...)
	}

	reset := func() {
		mu.Lock()
		reliable = nil
		moves = nil
		mu.Unlock()
	}
	actions := func(inputs []screencast.Input) []string {
		out := make([]string, len(inputs))
		for i, in := range inputs {
			out[i] = in.Action
		}
		return out
	}

	// Slide: relative travel moves the cursor; lifting does not click.
	startX := a.castClient.pointerX
	tt.Touch(1, ui.TouchBegan, ui.Point{X: cx, Y: cy})
	tt.Touch(1, ui.TouchMoved, ui.Point{X: cx + 80, Y: cy})
	tt.Touch(1, ui.TouchEnded, ui.Point{X: cx + 80, Y: cy})
	tt.Frame()
	waitFor(func() bool { return len(moves) > 0 })
	got, gotMoves := snapshot()
	if len(got) != 0 {
		t.Fatalf("slide sent reliable=%+v, want no click", got)
	}
	if len(gotMoves) == 0 {
		t.Fatal("slide sent no pointer move")
	}
	cursorX, cursorY := a.castClient.pointerX, a.castClient.pointerY
	if cursorX <= startX+0.05 {
		t.Fatalf("slide did not move cursor right: start=%v now=%v", startX, cursorX)
	}
	reset()

	// Tap far from the cursor: clicks at the cursor, not the finger point.
	tt.Touch(1, ui.TouchBegan, ui.Point{X: stage.X + 60, Y: stage.Y + 60})
	tt.Touch(1, ui.TouchEnded, ui.Point{X: stage.X + 60, Y: stage.Y + 60})
	tt.Frame()
	waitFor(func() bool { return len(reliable) > 0 })
	got, _ = snapshot()
	if len(got) != 1 || got[0].Action != "click" {
		t.Fatalf("tap sent reliable=%+v, want exactly one click", got)
	}
	if math.Abs(got[0].X-cursorX) > 0.001 || math.Abs(got[0].Y-cursorY) > 0.001 {
		t.Fatalf("tap clicked at (%v,%v), want cursor (%v,%v)", got[0].X, got[0].Y, cursorX, cursorY)
	}
	reset()

	// Still long-press, then lift: right-click at the cursor.
	tt.Touch(1, ui.TouchBegan, ui.Point{X: cx, Y: cy})
	time.Sleep(450 * time.Millisecond)
	tt.Touch(1, ui.TouchEnded, ui.Point{X: cx, Y: cy})
	tt.Frame()
	waitFor(func() bool { return len(reliable) > 0 })
	got, _ = snapshot()
	if len(got) != 1 || got[0].Action != "right" {
		t.Fatalf("long-press sent reliable=%+v, want exactly one right-click", got)
	}
	reset()

	// Long-press, then slide: drag down/move/up, no click or right-click.
	tt.Touch(1, ui.TouchBegan, ui.Point{X: cx, Y: cy})
	time.Sleep(400 * time.Millisecond)
	tt.Touch(1, ui.TouchMoved, ui.Point{X: cx + 60, Y: cy})
	tt.Touch(1, ui.TouchMoved, ui.Point{X: cx + 90, Y: cy})
	tt.Touch(1, ui.TouchEnded, ui.Point{X: cx + 90, Y: cy})
	tt.Frame()
	waitFor(func() bool {
		for _, in := range reliable {
			if in.Action == "up" {
				return true
			}
		}
		return false
	})
	got, _ = snapshot()
	if len(got) == 0 || got[0].Action != "down" || got[len(got)-1].Action != "up" {
		t.Fatalf("long-press drag sent actions=%v, want down..up", actions(got))
	}
	for _, in := range got {
		if in.Action == "click" || in.Action == "right" {
			t.Fatalf("long-press drag sent actions=%v, want no click/right", actions(got))
		}
	}
	reset()

	// Two fingers travelling together (pinch scale ~1) scroll at the cursor.
	tt.Touch(1, ui.TouchBegan, ui.Point{X: cx - 50, Y: cy})
	tt.Touch(2, ui.TouchBegan, ui.Point{X: cx + 50, Y: cy})
	tt.Pinch(ui.Point{X: cx, Y: cy}, 1.01)
	tt.Pinch(ui.Point{X: cx, Y: cy + 40}, 0.99)
	tt.Touch(1, ui.TouchEnded, ui.Point{X: cx - 50, Y: cy + 40})
	tt.Touch(2, ui.TouchEnded, ui.Point{X: cx + 50, Y: cy + 40})
	tt.Frame()
	waitFor(func() bool {
		for _, in := range reliable {
			if in.Action == "scroll" {
				return true
			}
		}
		return false
	})
	got, _ = snapshot()
	foundScroll := false
	for _, in := range got {
		if in.Action == "scroll" {
			foundScroll = true
		}
	}
	if !foundScroll {
		t.Fatalf("two-finger travel sent actions=%v, want a scroll", actions(got))
	}
}

type desktopCastViewRecorder struct {
	mu         sync.Mutex
	calls      int
	nx, ny     float64
	logicalW   float64
	logicalH   float64
	visible    bool
	imageCalls int
}

func (v *desktopCastViewRecorder) NativeView() uintptr { return 0 }
func (v *desktopCastViewRecorder) Close() error        { return nil }
func (v *desktopCastViewRecorder) EnqueueFrame(uint64, int, int, int64, string, bool, []byte) {
}
func (v *desktopCastViewRecorder) SetCursorPosition(nx, ny, logicalW, logicalH float64, visible bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.calls++
	v.nx, v.ny = nx, ny
	v.logicalW, v.logicalH = logicalW, logicalH
	v.visible = visible
}
func (v *desktopCastViewRecorder) SetCursorImage([]byte, float64, float64, float64, float64, float64, bool) {
	v.mu.Lock()
	v.imageCalls++
	v.mu.Unlock()
}
func (v *desktopCastViewRecorder) RestartStream() {}
func (v *desktopCastViewRecorder) TogglePiP()     {}
func (v *desktopCastViewRecorder) PiPSupported() bool {
	return false
}
func (v *desktopCastViewRecorder) OnNeedsKeyFrame(func()) io.Closer {
	return closeFunc(func() error { return nil })
}
func (v *desktopCastViewRecorder) OnPiPChanged(func(bool, string)) io.Closer {
	return closeFunc(func() error { return nil })
}

func (v *desktopCastViewRecorder) snapshot() (calls int, nx, ny float64, visible bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.calls, v.nx, v.ny, v.visible
}

type closeFunc func() error

func (f closeFunc) Close() error { return f() }

// Desktop screen cast uses an iOS-style client-side cursor: the remote host
// cursor is excluded from the video, the macOS pointer is hidden over the
// live stage, and every pointer gesture immediately moves a local virtual
// cursor before sending the absolute target position to the host.
func TestDesktopCastUsesLocalVirtualCursor(t *testing.T) {
	a, tt, _, _ := sidebarUXFixture(t)
	a.workbenchPage = pageScreenCast
	a.screenCastHostID = "aaaaaaaaaaaaaaaa"
	a.castClient.hostID = "aaaaaaaaaaaaaaaa"
	a.castClient.phase = castPlaying
	a.castClient.sourceAspect = 16.0 / 10.0
	a.castClient.sourceLogicalW = 1600
	a.castClient.sourceLogicalH = 1000
	a.castClient.camera = newCastCamera()
	a.castClient.keyboardOpen = true
	view := &desktopCastViewRecorder{}
	a.castClient.view = view

	var mu sync.Mutex
	var moves [][2]float64
	var reliable []screencast.Input
	sender := newCastInputSender(
		func(x, y float64) (uint64, error) {
			mu.Lock()
			moves = append(moves, [2]float64{x, y})
			mu.Unlock()
			return 0, nil
		},
		func(in screencast.Input) (uint64, error) {
			mu.Lock()
			reliable = append(reliable, in)
			mu.Unlock()
			return 0, nil
		},
		10*time.Second,
		func() {},
	)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	defer sender.Close()
	go sender.Run(ctx)
	a.castClient.sender = sender
	tt.Frame()

	stage := requireSidebarRect(t, tt, "cast.stage")
	pic := a.castClient.camera.image(a.castClient.sourceAspect, float64(stage.W), float64(stage.H))
	at := func(fx, fy float64) ui.Point {
		return ui.Point{
			X: float32(float64(stage.X) + pic.X + pic.W*fx),
			Y: float32(float64(stage.Y) + pic.Y + pic.H*fy),
		}
	}
	wantAt := func(fx, fy float64) (float64, float64) { return fx, fy }
	checkCursorAt := func(step string, fx, fy float64) {
		t.Helper()
		wantX, wantY := wantAt(fx, fy)
		calls, nx, ny, visible := view.snapshot()
		if calls == 0 || !visible {
			t.Fatalf("%s: virtual cursor not shown (calls=%d visible=%v)", step, calls, visible)
		}
		if math.Abs(nx-wantX) > 0.002 || math.Abs(ny-wantY) > 0.002 {
			t.Fatalf("%s: virtual cursor at (%.4f,%.4f), want (%.4f,%.4f)", step, nx, ny, wantX, wantY)
		}
	}
	waitAction := func(step, action string, wantX, wantY float64) screencast.Input {
		t.Helper()
		deadline := time.Now().Add(time.Second)
		for time.Now().Before(deadline) {
			mu.Lock()
			for _, in := range reliable {
				if in.Action == action &&
					math.Abs(in.X-wantX) <= 0.002 && math.Abs(in.Y-wantY) <= 0.002 {
					mu.Unlock()
					return in
				}
			}
			mu.Unlock()
			time.Sleep(5 * time.Millisecond)
		}
		mu.Lock()
		defer mu.Unlock()
		t.Fatalf("%s: timed out waiting for %s at (%.2f,%.2f), got %+v", step, action, wantX, wantY, reliable)
		return screencast.Input{}
	}

	// Hover: the local virtual cursor moves immediately, the system pointer
	// is hidden over the stage, and the move is an absolute coordinate.
	hover := at(0.25, 0.75)
	tt.MoveTo(hover)
	if tt.Cursor() != style.CursorNone {
		t.Fatalf("system pointer is visible over the cast stage (cursor=%v)", tt.Cursor())
	}
	checkCursorAt("hover", 0.25, 0.75)
	deadline := time.Now().Add(time.Second)
	for {
		mu.Lock()
		var last [2]float64
		ok := len(moves) > 0
		if ok {
			last = moves[len(moves)-1]
		}
		mu.Unlock()
		if ok && math.Abs(last[0]-0.25) < 0.002 && math.Abs(last[1]-0.75) < 0.002 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("host did not receive absolute hover move, got %v", moves)
		}
		time.Sleep(5 * time.Millisecond)
	}

	// Header controls keep the normal system pointer; the virtual cursor
	// stays at its last remote position.
	closeRect := requireSidebarRect(t, tt, "cast.close")
	tt.MoveTo(closeRect.Center())
	if tt.Cursor() == style.CursorNone {
		t.Fatal("system pointer stayed hidden over the cast header")
	}

	// Press at one point and release at another: local cursor transfers to
	// the release point too, and both actions carry absolute coordinates.
	start := at(0.10, 0.20)
	end := at(0.80, 0.60)
	tt.PressButton(start, 0, 1)
	checkCursorAt("press", 0.10, 0.20)
	waitAction("press", "down", 0.10, 0.20)
	tt.ReleaseButton(end, 0)
	checkCursorAt("release", 0.80, 0.60)
	waitAction("release", "up", 0.80, 0.60)

	// Right click jumps the local cursor to the click point and sends the
	// same absolute point directly.
	right := at(0.35, 0.40)
	tt.RightClickAt(right)
	checkCursorAt("right-click", 0.35, 0.40)
	waitAction("right-click", "right", 0.35, 0.40)

	// Scroll also transfers the local cursor to the scroll point.
	tt.MoveTo(at(0.20, 0.20))
	scrollPoint := at(0.65, 0.55)
	tt.Scroll(scrollPoint, 0, 2)
	checkCursorAt("scroll", 0.65, 0.55)
	waitAction("scroll", "scroll", 0.65, 0.55)

	// Watch-only hides the virtual cursor and restores the normal system
	// pointer over the stage instead of leaving no pointer at all.
	a.castClient.locked = true
	a.castUpdateLocalCursor()
	if _, _, _, visible := view.snapshot(); visible {
		t.Fatal("virtual cursor visible in watch-only mode")
	}
	a.publishUI()
	tt.MoveTo(hover)
	if tt.Cursor() == style.CursorNone {
		t.Fatal("system pointer hidden in watch-only mode")
	}
}
