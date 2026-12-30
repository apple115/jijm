package app

import (
	"testing"
	"time"

	"github.com/egoist/mygo"
)

func stubIdleThresholds(t *testing.T, light, deep, sleep time.Duration) {
	t.Helper()
	oldLight, oldDeep, oldSleep := idleLightAfter, idleDeepAfter, idleSleepAfter
	idleLightAfter, idleDeepAfter, idleSleepAfter = light, deep, sleep
	t.Cleanup(func() { idleLightAfter, idleDeepAfter, idleSleepAfter = oldLight, oldDeep, oldSleep })
}

// windowIdleStubApp routes submit through a queue the test drains on its
// own goroutine, mirroring the production frame loop: every App mutation
// then happens on one thread, so timer callbacks cannot race the test.
func windowIdleStubApp() (*App, chan func()) {
	a := New("")
	posted := make(chan func(), 64)
	a.post = func(fn func()) { posted <- fn }
	return a, posted
}

func drainIdleUntil(t *testing.T, posted chan func(), what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		select {
		case fn := <-posted:
			fn()
			continue
		default:
		}
		if cond() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func drainIdle(posted chan func()) {
	for {
		select {
		case fn := <-posted:
			fn()
		default:
			return
		}
	}
}

func TestWindowIdleLightReleasesRenderResources(t *testing.T) {
	stubIdleThresholds(t, 30*time.Millisecond, time.Hour, 2*time.Hour)
	a, posted := windowIdleStubApp()
	defer a.stopIdleTimers()

	pane := &fakeDiagramPane{}
	key := diagramKey{chatID: "chat-1", itemID: "item-1"}
	a.diagrams.init()
	a.diagrams.entries[key] = &diagramEntry{key: key, pane: pane, ready: true}
	a.chatImageCache["img"] = chatImageEntry{bytes: 10}
	a.chatImageBytes = 10

	a.noteWindowHidden(true)
	a.noteWindowHidden(true) // duplicate transition is a no-op

	drainIdleUntil(t, posted, "light idle cleanup", func() bool {
		_, _, _, destroyed := pane.state()
		return destroyed && len(a.diagrams.entries) == 0 && len(a.chatImageCache) == 0 && a.chatImageBytes == 0
	})
	if a.diagrams.factory != nil {
		// factory is only set by AttachWindow; release must not clear the
		// page path a later lazy re-render depends on.
		t.Fatal("release must keep diagram factory state intact")
	}

	a.noteWindowHidden(false)
	drainIdle(posted)
	a.idleMu.Lock()
	stage := a.idleStage
	a.idleMu.Unlock()
	if stage != idleStageNone {
		t.Fatalf("stage after show = %d, want %d", stage, idleStageNone)
	}
}

// A zero mygo.Window is a sufficient stand-in for identity checks, but it
// must never be Destroy()ed in tests: without a running app loop its
// onMain delivery blocks forever. closeSnapshotWindow's flag-clearing is
// therefore asserted with a nil snapshot; the Destroy itself is one line
// exercised only in the real app.
func TestRecreateWindowAfterSnapshotDestroy(t *testing.T) {
	a, posted := windowIdleStubApp()
	defer a.stopIdleTimers()

	creates := 0
	a.windowFactory = func() { creates++ }
	a.snapshotWin = &mygo.Window{}
	a.winDestroyed = true

	a.focusWindow()
	a.focusWindow() // double wake must not build two windows
	drainIdle(posted)

	if creates != 1 {
		t.Fatalf("window factory calls = %d, want 1", creates)
	}
	if a.winDestroyed {
		t.Fatal("winDestroyed still set after recreate started")
	}

	a.snapshotWin = nil // avoid Destroy on the zero-value stand-in (see above)
	a.winDestroyed = true
	a.closeSnapshotWindow()
	if a.winDestroyed {
		t.Fatal("winDestroyed not cleared on ready")
	}

	a.recreateWindow() // nothing destroyed anymore: no-op
	if creates != 1 {
		t.Fatalf("window factory calls after no-op recreate = %d, want 1", creates)
	}
}

func TestActivateFromDockRecreatesOnlyWhenDestroyed(t *testing.T) {
	a, posted := windowIdleStubApp()
	defer a.stopIdleTimers()

	creates := 0
	a.windowFactory = func() { creates++ }

	a.ActivateFromDock() // live window: Dock click keeps existing behavior
	drainIdle(posted)
	if creates != 0 {
		t.Fatalf("factory calls with live window = %d, want 0", creates)
	}

	a.winDestroyed = true
	a.ActivateFromDock()
	drainIdle(posted)
	if creates != 1 {
		t.Fatalf("factory calls after Dock wake = %d, want 1", creates)
	}
}

func TestDestroyWindowWithSnapshotSkipsWithoutWindow(t *testing.T) {
	a := New("")
	a.windowFactory = func() {}
	a.destroyWindowWithSnapshot()
	if a.winDestroyed || a.snapshotWin != nil {
		t.Fatal("destroy proceeded without a live window")
	}

	// Without a factory there is nothing to recreate the window with, so it
	// must also stay alive.
	a.win = &mygo.Window{}
	a.windowFactory = nil
	a.destroyWindowWithSnapshot()
	if a.winDestroyed {
		t.Fatal("destroy proceeded without a window factory")
	}
}

func TestWindowIdleShowBeforeLightKeepsResources(t *testing.T) {
	stubIdleThresholds(t, 80*time.Millisecond, time.Hour, 2*time.Hour)
	a, posted := windowIdleStubApp()
	defer a.stopIdleTimers()

	pane := &fakeDiagramPane{}
	key := diagramKey{chatID: "chat-1", itemID: "item-1"}
	a.diagrams.init()
	a.diagrams.entries[key] = &diagramEntry{key: key, pane: pane, ready: true}

	a.noteWindowHidden(true)
	a.noteWindowHidden(false)
	time.Sleep(200 * time.Millisecond)
	drainIdle(posted)

	if _, _, _, destroyed := pane.state(); destroyed {
		t.Fatal("diagram pane destroyed although the window showed before the light threshold")
	}
	if len(a.diagrams.entries) != 1 {
		t.Fatalf("entries = %d, want 1", len(a.diagrams.entries))
	}
}
