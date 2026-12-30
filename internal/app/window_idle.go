package app

import (
	"runtime"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Idle cleanup stages, measured from when the window stops showing anything
// (hidden, minimized, on another Space, or fully covered). Cleanup touches
// only the render layer: workers, terminals and hc notifications keep
// running, and every released byte reloads from localstore/blobstore.
var (
	idleLightAfter = 3 * time.Minute
	idleDeepAfter  = 20 * time.Minute
	idleSleepAfter = 6 * time.Hour
)

const (
	idleStageNone = iota
	idleStageLight
	idleStageDeep
	idleStageSleep
)

// noteWindowHidden tracks visibility transitions and arms the staged idle
// timers. It is called from View (WindowHidden covers covered/minimized/
// other-Space) and from the window's OnHide/OnShow/OnMinimize/OnRestore
// callbacks; the transition check makes duplicate calls harmless.
func (a *App) noteWindowHidden(hidden bool) {
	a.idleMu.Lock()
	if a.idleHidden == hidden {
		a.idleMu.Unlock()
		return
	}
	a.idleHidden = hidden
	restore := false
	if hidden {
		a.idleHiddenAt = time.Now()
		a.idleStage = idleStageNone
		a.scheduleIdleLocked()
	} else {
		restore = a.idleStage >= idleStageLight
		a.idleStage = idleStageNone
		a.stopIdleTimerLocked()
	}
	a.idleMu.Unlock()
	if hidden {
		a.releaseAllRemoteDesktopInput()
	}
	if restore {
		a.submit(a.restoreAfterIdle)
	}
}

// scheduleIdleLocked arms one timer for the next stage's threshold.
// a.idleMu must be held.
func (a *App) scheduleIdleLocked() {
	a.stopIdleTimerLocked()
	thresholds := []time.Duration{idleLightAfter, idleDeepAfter, idleSleepAfter}
	if a.idleStage >= len(thresholds) {
		return
	}
	remaining := thresholds[a.idleStage] - time.Since(a.idleHiddenAt)
	if remaining < 0 {
		remaining = 0
	}
	a.idleTimer = time.AfterFunc(remaining, func() { a.submit(a.advanceIdleStage) })
}

func (a *App) stopIdleTimerLocked() {
	if a.idleTimer != nil {
		a.idleTimer.Stop()
		a.idleTimer = nil
	}
}

func (a *App) stopIdleTimers() {
	a.idleMu.Lock()
	defer a.idleMu.Unlock()
	a.stopIdleTimerLocked()
}

// advanceIdleStage runs on the UI submit path; it bumps the stage, releases
// that stage's resources, then re-arms for the next threshold.
func (a *App) advanceIdleStage() {
	if a.stopping {
		return
	}
	a.idleMu.Lock()
	if !a.idleHidden {
		a.idleMu.Unlock()
		return
	}
	a.idleStage++
	stage := a.idleStage
	a.scheduleIdleLocked()
	a.idleMu.Unlock()

	switch stage {
	case idleStageLight:
		a.releaseIdleLight()
	case idleStageDeep:
		a.releaseIdleDeep()
	case idleStageSleep:
		a.releaseIdleSleep()
	}
}

// releaseIdleLight drops the heaviest render-only resources: every embedded
// WebView (its own process) and all decoded image bytes. Diagrams and the
// mobile link sheet recreate their WebViews lazily when shown again.
func (a *App) releaseIdleLight() {
	a.releaseChatImageCaches()
	a.releaseDiagramPanes()
	if a.linkWeb != nil {
		a.linkWeb.Destroy()
		a.linkWeb = nil
	}
}

// releaseIdleDeep evicts loaded chat docs from localstore (they reload from
// disk on the next page load), sleeps every web-asset WebView, then destroys
// the main window behind a frozen-frame placeholder.
func (a *App) releaseIdleDeep() {
	if a.localDocs != nil {
		a.localDocs.EvictIdleDocs()
	}
	a.destroyWindowWithSnapshot()
}

// destroyWindowWithSnapshot captures the window's last frame into a hidden
// placeholder window, then destroys the real window so its
// surface and embedded WebViews free their memory. Without a usable
// snapshot it keeps the window: a destroyed window with no placeholder
// would strand the user. Runs on the submit path.
func (a *App) destroyWindowWithSnapshot() {
	win := a.win
	if win == nil || win.IsDestroyed() || a.snapshotWin != nil || a.windowFactory == nil {
		return
	}
	png, err := win.CapturePage()
	if err != nil || len(png) == 0 {
		return
	}
	src, err := ui.DecodeImage(png)
	if err != nil {
		return
	}
	bounds := win.Bounds()
	snap := mygo.NewWindow(mygo.WindowOptions{
		Title: "jijm",
		X:     bounds.X, Y: bounds.Y,
		Width: bounds.Width, Height: bounds.Height,
		Hidden:      true,
		Frameless:   true,
		Transparent: true,
		DisableMove: true, DisableResize: true,
		DisableMinimize: true, DisableClose: true, DisableMaximize: true,
		Content: ui.View(func() {
			ui.Image(func() ui.ImageSource { return src }).Fit(ui.Cover).
				Style(s.Width(s.Fill), s.Height(s.Fill))
		}),
	})
	// The placeholder stays hidden on purpose: showing it would paste a
	// frozen jijm over whatever app or Space the user moved to. Wake paths
	// are Dock activation (ActivateFromDock) and focusWindow (notifications);
	// if the placeholder ever gains focus, it recreates the same way.
	snap.OnFocus(func() { a.submit(a.recreateWindow) })
	a.snapshotWin = snap

	a.sleepAllWebAssetViews()
	a.releaseDiagramPanes()
	if a.linkWeb != nil {
		a.linkWeb.Destroy()
		a.linkWeb = nil
	}
	win.Destroy()
	a.winDestroyed = true
	if a.frames != nil {
		a.frames.setRun(mygo.RunOnMain)
	}
}

// ActivateFromDock is the Dock-icon wake path (mygo.App.OnActivate): the
// user clicked the app icon while no window was visible, which is exactly
// the deep-idle destroyed state. A live-but-hidden window keeps the
// system's existing behavior.
func (a *App) ActivateFromDock() {
	if a.winDestroyed {
		a.submit(a.recreateWindow)
	}
}

// recreateWindow builds a fresh main window through the factory stored at
// desktop start. AttachWindow rebinds the frame loop and WebView factories
// and closes the snapshot placeholder once the new window's first frame is
// ready; since the placeholder was never shown, the user simply sees the
// rebuilt window appear, first frame drawn from in-memory state.
func (a *App) recreateWindow() {
	if !a.winDestroyed || a.windowFactory == nil {
		return
	}
	// Clear before building: the factory attaches synchronously, and any
	// re-entrant focusWindow must see the window as coming back, not
	// recreate a second one. closeSnapshotWindow clears it again on ready.
	a.winDestroyed = false
	a.windowFactory()
}

func (a *App) closeSnapshotWindow() {
	if a.snapshotWin != nil {
		a.snapshotWin.Destroy()
		a.snapshotWin = nil
	}
	a.winDestroyed = false
}

func (a *App) releaseIdleSleep() {
	runtime.GC()
}

// restoreAfterIdle reopens the mobile link sheet if its WebView was
// destroyed while hidden, then refreshes so lazily-recreated diagrams and
// images appear on the first frame.
func (a *App) restoreAfterIdle() {
	if a.mobileUI.linkOpen && a.linkWeb == nil && a.mobileUI.linkURL != "" {
		a.openMobileLink(a.mobileUI.linkURL)
		return
	}
	a.publishUI()
}
