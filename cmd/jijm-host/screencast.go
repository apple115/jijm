package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"sync"
	"time"

	"jijm/internal/platform"
	"jijm/internal/remote"
	"jijm/internal/screencast"
)

const (
	hostRestartForPermission = 75
	screenPermissionPoll     = time.Second
	screenPermissionWait     = 10 * time.Minute
)

var screenRecordingAvailable = screencast.Available

type screenPermission string

const (
	permScreenRecording screenPermission = "screen-recording"
	permAccessibility   screenPermission = "accessibility"
)

var _ remote.ScreenCastBackend = (*hostRuntime)(nil)

func (r *hostRuntime) ScreenCastAvailable() bool {
	return screencast.Available()
}

func (r *hostRuntime) RequestScreenCastPermission() {
	r.screenPermissionOnce.Do(func() {
		go r.awaitScreenRecordingPermission()
	})
}

func (r *hostRuntime) awaitScreenRecordingPermission() {
	if screenRecordingAvailable() {
		return
	}
	r.logInfo("requesting screen recording permission", nil)

	go func() {
		if screencast.RequestRecording() {
			return
		}
		if r.ctx.Err() != nil {
			return
		}
		if err := startPermissionGuideForKind(permScreenRecording); err != nil {
			r.logInfo("cannot show screen recording guide: "+err.Error(), nil)
		}
	}()
	if !waitForScreenRecording(r.ctx, screenRecordingAvailable, screenPermissionPoll, screenPermissionWait) {
		return
	}
	if r.requestRestart() {
		r.logInfo("screen recording permission granted; restarting host", nil)
		return
	}
	r.logInfo("screen recording permission granted; restart the host to use it", nil)
}

func (r *hostRuntime) RequestScreenControlPermission() {
	r.controlPermissionOnce.Do(func() {
		go func() {
			if screencast.CanControl() {
				return
			}
			r.logInfo("requesting input control permission", nil)
			if screencast.RequestControl() {
				return
			}
			if r.ctx.Err() != nil {
				return
			}
			if err := startPermissionGuideForKind(permAccessibility); err != nil {
				r.logInfo("cannot show input control guide: "+err.Error(), nil)
			}
		}()
	})
}

func waitForScreenRecording(ctx context.Context, available func() bool, every, timeout time.Duration) bool {
	if available() {
		return true
	}
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for {
		select {
		case <-ctx.Done():
			return false
		case <-deadline.C:
			return false
		case <-ticker.C:
			if available() {
				return true
			}
		}
	}
}

func (r *hostRuntime) requestRestart() bool {
	if r.restartCh == nil || os.Getenv("JIJM_MANAGED_DESKTOP") != "1" {
		return false
	}
	select {
	case r.restartCh <- struct{}{}:
		return true
	default:
		return false
	}
}

func (r *hostRuntime) CaptureScreen(ctx context.Context, config screencast.Config, deliver func(context.Context, screencast.Frame) error) error {
	err := screencast.Capture(ctx, config, deliver)
	if err != nil && ctx.Err() == nil {
		r.logInfo("screen cast capture: "+err.Error(), nil)
	}
	return err
}

func (r *hostRuntime) ScreenCastWindows(ctx context.Context) ([]screencast.Window, error) {

	releasePower, err := screencast.KeepDisplayAwake()
	if err == nil {
		defer releasePower()
	}
	windows, err := screencast.Windows(ctx)
	if err != nil {
		r.logInfo("screen cast windows: "+err.Error(), nil)
	}
	return windows, err
}

func (r *hostRuntime) ScreenCastApps(ctx context.Context) ([]screencast.App, error) {
	releasePower, err := screencast.KeepDisplayAwake()
	if err == nil {
		defer releasePower()
	}
	apps, err := screencast.Applications(ctx)
	if err != nil {
		r.logInfo("screen cast apps: "+err.Error(), nil)
	}
	return apps, err
}

func (r *hostRuntime) CanControlScreen() bool {
	return screencast.CanControl()
}

func (r *hostRuntime) NewScreenController(windowID uint32) screencast.Controller {
	return screencast.NewController(windowID)
}

func (r *hostRuntime) WatchScreenCastCursor(ctx context.Context, onChange func(screencast.CursorShape)) {
	screencast.WatchCursor(ctx, onChange)
}

type reusableVirtualDisplay struct {
	mu      sync.Mutex
	current screencast.VirtualDisplay
	refs    int

	layoutMu  sync.Mutex
	layoutSeq uint64
}

func (v *reusableVirtualDisplay) acquire(spec screencast.VirtualDisplaySpec) (screencast.VirtualDisplay, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.current != nil && !screencast.VirtualDisplayUsable(v.current) {
		dead := v.current
		v.current = nil
		v.refs = 0
		dead.Close()
	}
	if v.current == nil {
		created, err := screencast.NewVirtualDisplay(spec)
		if err != nil {
			return nil, err
		}
		v.current = created
		v.refs = 1
		return v.current, nil
	}
	if err := screencast.ReconfigureVirtualDisplay(v.current, spec); err != nil {

	}
	v.refs++
	return v.current, nil
}

func (v *reusableVirtualDisplay) release(vd screencast.VirtualDisplay) {
	if vd == nil {
		return
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.current != vd || v.refs == 0 {
		return
	}
	v.refs--
	if v.refs == 0 {
		v.current = nil
		vd.Close()
	}
}

type virtualDisplayLease struct {
	screencast.VirtualDisplay
	releasePower  func()
	restoreLayout func() error
	release       func()
	logError      func(error)
	closeOnce     sync.Once
}

func (l *virtualDisplayLease) Close() {
	l.closeOnce.Do(func() {
		if l.restoreLayout != nil {
			if err := l.restoreLayout(); err != nil && l.logError != nil {
				l.logError(err)
			}
		}
		if l.releasePower != nil {
			l.releasePower()
		}
		if l.release != nil {
			l.release()
		}
	})
}

func (r *hostRuntime) HasVirtualDisplay() bool {
	return screencast.HasVirtualDisplay()
}

func (r *hostRuntime) NewVirtualDisplay(spec screencast.VirtualDisplaySpec) (screencast.VirtualDisplay, error) {

	releasePower, err := screencast.KeepDisplayAwake()
	if err != nil {
		releasePower = func() {}
	}
	v := &r.virtualDisplay
	v.layoutMu.Lock()
	vd, err := v.acquire(spec)
	if err != nil {
		v.layoutMu.Unlock()
		r.logInfo("screen cast virtual display: "+err.Error(), nil)
		releasePower()
		return nil, err
	}
	v.layoutSeq++
	seq := v.layoutSeq
	v.layoutMu.Unlock()

	var restoreMain func() error

	updateMain := func(locked bool) {
		v.layoutMu.Lock()
		defer v.layoutMu.Unlock()
		if v.layoutSeq != seq {
			return
		}
		if locked {
			if restoreMain != nil {
				return
			}
			restore, err := screencast.MakeDisplayMain(vd.DisplayID())
			if err != nil {
				r.logInfo("screen cast main display: "+err.Error(), nil)
				return
			}
			restoreMain = restore
			return
		}
		if restoreMain == nil {
			return
		}
		restore := restoreMain
		restoreMain = nil
		if err := restore(); err != nil {
			r.logInfo("screen cast restore main display: "+err.Error(), nil)
		}
	}

	initialLocked := screenLocked()
	updateMain(initialLocked)
	watchCtx, stopWatch := context.WithCancel(context.Background())
	go func() {
		ticker := time.NewTicker(300 * time.Millisecond)
		defer ticker.Stop()
		locked := initialLocked
		for {
			select {
			case <-watchCtx.Done():
				return
			case <-ticker.C:
				next := screenLocked()
				if next != locked {
					locked = next
					updateMain(next)
				}
			}
		}
	}()

	restoreLayout := func() error {
		stopWatch()
		v.layoutMu.Lock()
		defer v.layoutMu.Unlock()
		if v.layoutSeq != seq {

			return nil
		}
		v.layoutSeq++
		restore := restoreMain
		restoreMain = nil
		if restore == nil {
			return nil
		}
		return restore()
	}
	return &virtualDisplayLease{
		VirtualDisplay: vd, releasePower: releasePower, restoreLayout: restoreLayout,
		release:  func() { v.release(vd) },
		logError: func(err error) { r.logInfo("screen cast restore main display: "+err.Error(), nil) },
	}, nil
}

func (r *hostRuntime) NewDisplayController(displayID uint32) screencast.Controller {
	controller := screencast.NewDisplayController(displayID)
	if controller == nil {
		return nil
	}
	if !screenLocked() {
		window, err := screencast.FrontmostWindow()
		if err == nil {
			if err := controller.Send(screencast.Input{Action: "show_window", WindowID: window.ID}); err != nil {
				r.logInfo("screen cast auto app: "+err.Error(), nil)
			} else {
				r.logInfo("screen cast auto app: "+window.Owner, nil)
			}
		}
	}
	r.autoUnlockScreen(controller)
	return r.wrapScreenController(controller)
}

func permissionsCommand(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("permissions", flag.ContinueOnError)
	fs.SetOutput(stderr)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() < 1 || fs.NArg() > 2 {
		fmt.Fprintln(stderr, "usage: jijm-host permissions status|request [screen-recording|control]|guide screen-recording|control")
		return 2
	}

	switch fs.Arg(0) {
	case "status":
		recording := screencast.Available()
		fmt.Fprintf(stdout, "screen recording: %t\n", recording)
		fmt.Fprintf(stdout, "input control: %t\n", screencast.CanControl())
		if !recording {
			return 1
		}
		return 0
	case "request":
		p, ok := permissionArgument(fs.Arg(1))
		if !ok {
			fmt.Fprintf(stderr, "jijm-host: unknown permission %q\n", fs.Arg(1))
			return 2
		}
		name := "screen recording"
		granted := screencast.RequestRecording()
		if p == permAccessibility {
			name = "input control"
			granted = screencast.RequestControl()
		}
		fmt.Fprintf(stdout, "%s: %t\n", name, granted)
		if !granted {
			settingsURL := "x-apple.systempreferences:com.apple.preference.security?Privacy_ScreenCapture"
			if p == permAccessibility {
				settingsURL = "x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility"
			}
			if openErr := platform.OpenPath(settingsURL); openErr != nil {
				fmt.Fprintf(stderr, "jijm-host: open System Settings: %v\n", openErr)
			}
			if p == permScreenRecording {
				fmt.Fprintln(stderr, "jijm-host: approve Screen Recording for this executable, then restart the Mac app")
			} else {
				fmt.Fprintln(stderr, "jijm-host: allow jijm-host under Accessibility to control the Mac")
			}
			return 1
		}
		return 0
	case "guide":
		if fs.NArg() != 2 {
			fmt.Fprintln(stderr, "usage: jijm-host permissions guide screen-recording|control")
			return 2
		}
		p, ok := permissionArgument(fs.Arg(1))
		if !ok {
			fmt.Fprintf(stderr, "jijm-host: unknown permission %q\n", fs.Arg(1))
			return 2
		}
		return runPermissionGuideForKind(p, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "jijm-host: unknown permissions action %q\n", fs.Arg(0))
		return 2
	}
}

func permissionArgument(arg string) (screenPermission, bool) {
	switch arg {
	case "", "screen-recording", "recording", "screen":
		return permScreenRecording, true
	case "control", "accessibility", "access":
		return permAccessibility, true
	default:
		return permScreenRecording, false
	}
}
