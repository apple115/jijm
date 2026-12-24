//go:build darwin

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/permissionflow"
)

const (
	permissionGuideAppName = "jijm 投屏"
	permissionGuideTimeout = 10 * time.Minute
)

func guideTarget(p permissionflow.Permission) (appPath, name string) {
	if p == permissionflow.ScreenRecording {
		if exe, err := os.Executable(); err == nil {
			if outer, ok := enclosingAppBundle(exe); ok {
				return outer, strings.TrimSuffix(filepath.Base(outer), filepath.Ext(outer))
			}
		}
	}
	return "", permissionGuideAppName
}

func enclosingAppBundle(exe string) (string, bool) {
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	hostApp := filepath.Dir(filepath.Dir(filepath.Dir(exe)))
	resources := filepath.Dir(hostApp)
	outerContents := filepath.Dir(resources)
	outer := filepath.Dir(outerContents)
	if !strings.HasSuffix(hostApp, ".app") || filepath.Base(resources) != "Resources" || filepath.Base(outerContents) != "Contents" || !strings.HasSuffix(outer, ".app") {
		return "", false
	}
	if _, err := os.Stat(filepath.Join(outer, "Contents", "Info.plist")); err != nil {
		return "", false
	}
	return outer, true
}

func runPermissionGuideCommand(p permissionflow.Permission, stdout, stderr io.Writer) int {
	if _, err := permissionflow.Check(p); errors.Is(err, errors.ErrUnsupported) {
		fmt.Fprintf(stderr, "jijm-host: %s permissions are unsupported on this system\n", p.Title())
		return 1
	}

	appPath, name := guideTarget(p)
	mygo.App.SetName(name)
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
			st, err := permissionflow.Guide(ctx, p, permissionflow.GuideOptions{App: appPath, Name: name})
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

func runPermissionGuideForKind(kind screenPermission, stdout, stderr io.Writer) int {
	return runPermissionGuideCommand(permissionflow.Permission(kind), stdout, stderr)
}

func startPermissionGuideForKind(kind screenPermission) error {
	return startPermissionGuide(permissionflow.Permission(kind))
}
