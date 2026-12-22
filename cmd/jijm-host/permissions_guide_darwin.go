//go:build darwin

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"syscall"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/permissionflow"
)

const (
	permissionGuideAppName = "jijm 投屏"
	permissionGuideTimeout = 10 * time.Minute
)

// runPermissionGuideCommand opens the matching page of System Settings and
// shows permissionflow's panel with the app to drag into its list. The helper
// runs in its own process because it owns a small native event loop; it is
// the same jijm-host executable, so macOS sees it as the same app.
func runPermissionGuideCommand(p permissionflow.Permission, stdout, stderr io.Writer) int {
	if _, err := permissionflow.Check(p); errors.Is(err, errors.ErrUnsupported) {
		fmt.Fprintf(stderr, "jijm-host: %s permissions are unsupported on this system\n", p.Title())
		return 1
	}

	mygo.App.SetName(permissionGuideAppName)
	mygo.App.SetActivationPolicy(mygo.ActivationPolicyAccessory)

	type outcome struct {
		status permissionflow.Status
		err    error
	}
	done := make(chan outcome, 1)
	mygo.App.WhenReady(func() {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), permissionGuideTimeout)
			defer cancel()
			st, err := permissionflow.Guide(ctx, p, permissionflow.GuideOptions{Name: permissionGuideAppName})
			done <- outcome{status: st, err: err}
			mygo.App.Quit()
		}()
	})

	runErr := mygo.App.Run()
	var result outcome
	select {
	case result = <-done:
	default:
		if runErr == nil {
			runErr = errors.New("permission guide ended before the panel was shown")
		}
	}
	if runErr != nil {
		fmt.Fprintf(stderr, "jijm-host: permissions guide: %v\n", runErr)
		return 1
	}
	if result.err != nil {
		fmt.Fprintf(stderr, "jijm-host: %s: %v\n", p.Title(), result.err)
		return 1
	}
	fmt.Fprintf(stdout, "%s: %s\n", p.Title(), result.status)
	if result.status != permissionflow.Granted {
		return 1
	}
	return 0
}

// startPermissionGuide launches the guide helper detached from the host so it
// survives the host restart that follows a Screen Recording grant.
func startPermissionGuide(p permissionflow.Permission) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, "permissions", "guide", string(p))
	cmd.Env = os.Environ()
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

// The headless host passes its plain permission kind through these seams so
// only this guide helper file imports the GUI permissionflow package.
func runPermissionGuideForKind(kind screenPermission, stdout, stderr io.Writer) int {
	return runPermissionGuideCommand(permissionflow.Permission(kind), stdout, stderr)
}

func startPermissionGuideForKind(kind screenPermission) error {
	return startPermissionGuide(permissionflow.Permission(kind))
}
