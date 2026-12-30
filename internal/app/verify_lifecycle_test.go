package app

import (
	"context"
	"testing"
	"time"

	"jijm/internal/host"
)

func TestStopIsIdempotentAndCancelsTimersAndWatchers(t *testing.T) {
	a := New("")
	canceled := false
	_, cancel := context.WithCancel(context.Background())
	a.liveGit = &liveGitState{
		cwd: t.TempDir(),
		cancel: func() {
			canceled = true
			cancel()
		},
	}
	a.resizeTimer = time.AfterFunc(time.Hour, func() {})
	a.assets.sleepTimer = time.AfterFunc(time.Hour, func() {})
	a.assets.rd = &remoteDesktopManager{
		entries: map[string]*remoteDesktopEntry{
			"rd1": {
				assetID:     "rd1",
				resizeTimer: time.AfterFunc(time.Hour, func() {}),
			},
		},
		idleTimer: time.AfterFunc(time.Hour, func() {}),
	}

	a.Stop()
	a.Stop()

	if !canceled || a.liveGit != nil {
		t.Fatalf("liveGit not canceled/cleared: canceled=%v liveGit=%v", canceled, a.liveGit)
	}
	if a.resizeTimer != nil || a.assets.sleepTimer != nil || a.assets.rd.idleTimer != nil {
		t.Fatalf("timers not cleared after Stop: resize=%v sleep=%v rdIdle=%v", a.resizeTimer, a.assets.sleepTimer, a.assets.rd.idleTimer)
	}
	if len(a.assets.rd.entries) != 0 {
		t.Fatalf("remote desktop entries not destroyed: %d", len(a.assets.rd.entries))
	}
}

func TestRunRemoteGitWriteOfflineSnapshot(t *testing.T) {
	msg := runRemoteGitWrite(context.Background(), remotePanelTarget{}, false, nil, gitRequest{}, host.WriteOp{})
	if msg == "" {
		t.Fatal("expected offline error message")
	}
}
