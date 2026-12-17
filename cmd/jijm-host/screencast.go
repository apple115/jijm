package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"jijm/internal/remote"
	"jijm/internal/screencast"
)

const (
	hostRestartForPermission = 75
	screenPermissionPoll     = time.Second
	screenPermissionWait     = 10 * time.Minute
)

var (
	screenRecordingAvailable = screencast.Available
	screenRecordingRequest   = screencast.RequestRecording
)

var _ remote.ScreenCastBackend = (*hostRuntime)(nil)

// ScreenCastAvailable reports whether this host process can capture the local
// desktop session (platform support plus OS permissions).
func (r *hostRuntime) ScreenCastAvailable() bool {
	return screencast.Available()
}

// RequestScreenCastPermission triggers the macOS Screen Recording prompt once
// for this host process. If the user grants access in System Settings, a
// managed host restarts so the new TCC decision applies to the new process.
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
	// CGRequestScreenCaptureAccess can stay blocked while its system alert is
	// on screen. Watch the TCC state independently so a grant still restarts
	// the managed host even if that call never returns.
	go screenRecordingRequest()
	if !waitForScreenRecording(r.ctx, screenRecordingAvailable, screenPermissionPoll, screenPermissionWait) {
		return
	}
	if r.requestRestart() {
		r.logInfo("screen recording permission granted; restarting host", nil)
		return
	}
	r.logInfo("screen recording permission granted; restart the host to use it", nil)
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

// CaptureScreen captures and encodes the desktop or selected window via the
// platform screencast backend.
func (r *hostRuntime) CaptureScreen(ctx context.Context, config screencast.Config, deliver func(context.Context, screencast.Frame) error) error {
	return screencast.Capture(ctx, config, deliver)
}

// ScreenCastWindows lists capturable windows on this host.
func (r *hostRuntime) ScreenCastWindows(ctx context.Context) ([]screencast.Window, error) {
	return screencast.Windows(ctx)
}

// CanControlScreen reports whether this host process has OS permission to
// inject pointer and keyboard events.
func (r *hostRuntime) CanControlScreen() bool {
	return screencast.CanControl()
}

// NewScreenController returns an OS-specific input controller for the active
// screen cast session.
func (r *hostRuntime) NewScreenController(windowID uint32) screencast.Controller {
	return screencast.NewController(windowID)
}

// NewVirtualDisplay creates an on-demand virtual display sized for a remote viewer.
func (r *hostRuntime) NewVirtualDisplay(spec screencast.VirtualDisplaySpec) (screencast.VirtualDisplay, error) {
	return screencast.NewVirtualDisplay(spec)
}

// NewDisplayController returns an input controller bound to a specific display ID.
func (r *hostRuntime) NewDisplayController(displayID uint32) screencast.Controller {
	return screencast.NewDisplayController(displayID)
}

func permissionsCommand(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("permissions", flag.ContinueOnError)
	fs.SetOutput(stderr)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(stderr, "usage: jijm-host permissions status|request")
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
		granted := screencast.RequestRecording()
		fmt.Fprintf(stdout, "screen recording: %t\n", granted)
		if !granted {
			fmt.Fprintln(stderr, "jijm-host: approve Screen Recording for this executable, then restart the Mac app")
			return 1
		}
		return 0
	default:
		fmt.Fprintf(stderr, "jijm-host: unknown permissions action %q\n", fs.Arg(0))
		return 2
	}
}
