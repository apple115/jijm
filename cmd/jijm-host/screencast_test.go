package main

import (
	"bytes"
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestPermissionsRejectsMissingAction(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := permissionsCommand(nil, &stdout, &stderr); code != 2 {
		t.Fatalf("exit = %d, want 2", code)
	}
	if !strings.Contains(stderr.String(), "permissions status|request") {
		t.Fatalf("stderr = %q", stderr.String())
	}
}

func TestWaitForScreenRecordingStopsOnTimeoutAndCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if waitForScreenRecording(ctx, func() bool { return false }, time.Millisecond, 5*time.Millisecond) {
		t.Fatal("unavailable permission reported granted")
	}
	var granted atomic.Bool
	granted.Store(true)
	if !waitForScreenRecording(ctx, granted.Load, time.Millisecond, time.Second) {
		t.Fatal("granted permission was not observed")
	}
}

func TestRequestRestartOnlySignalsManagedHost(t *testing.T) {
	r := &hostRuntime{restartCh: make(chan struct{}, 1)}
	t.Setenv("JIJM_MANAGED_DESKTOP", "")
	if r.requestRestart() {
		t.Fatal("unmanaged host requested restart")
	}
	t.Setenv("JIJM_MANAGED_DESKTOP", "1")
	if !r.requestRestart() {
		t.Fatal("managed host did not request restart")
	}
	select {
	case <-r.restartCh:
	default:
		t.Fatal("restart signal is missing")
	}
}

func TestPermissionsReportsStates(t *testing.T) {
	for _, action := range []string{"status", "request"} {
		t.Run(action, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := permissionsCommand([]string{action}, &stdout, &stderr)
			if code != 0 && code != 1 {
				t.Fatalf("exit = %d", code)
			}
			if !strings.Contains(stdout.String(), "screen recording: ") {
				t.Fatalf("stdout = %q", stdout.String())
			}
		})
	}
}
