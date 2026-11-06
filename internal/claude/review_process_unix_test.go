//go:build !windows

package claude

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestReviewCancelReapsSidecarChild(t *testing.T) {
	request, _ := reviewFixture(t)
	marker := filepath.Join(t.TempDir(), "child-pid")
	// The child ignores TERM and holds stdout open; killing only the sidecar
	// would leave both the child and the Go reader hanging.
	body := "IFS= read -r input\n/bin/sh -c 'trap \"\" TERM; while :; do sleep 10; done' &\nprintf '%s' $! > " + shellQuote(marker) + ".tmp && mv " + shellQuote(marker) + ".tmp " + shellQuote(marker) + "\nwait\n"
	job := startFakeReview(t, request, body, 4*time.Second)
	waitReviewMarker(t, marker)
	pidText, err := os.ReadFile(marker)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(pidText)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	job.Cancel()
	final := finishFakeReview(t, job)
	if final.Status != "canceled" || final.Result != nil {
		t.Fatalf("cancel: %+v", final)
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("SDK child survived review cancellation")
}
