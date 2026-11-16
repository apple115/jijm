package bot

import (
	"context"
	"os"
	"sync"
	"testing"
	"time"
)

var testNow = time.Date(2026, 11, 16, 10, 0, 0, 0, time.UTC)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock(now time.Time) *fakeClock { return &fakeClock{now: now} }

func (f *fakeClock) Now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}

func (f *fakeClock) Advance(d time.Duration) {
	f.mu.Lock()
	f.now = f.now.Add(d)
	f.mu.Unlock()
}

type recordingRunner struct {
	mu      sync.Mutex
	reqs    []RunRequest
	results []RunResult
	errs    []error
}

func (r *recordingRunner) Run(ctx context.Context, req RunRequest) (RunResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reqs = append(r.reqs, req)
	i := len(r.reqs) - 1
	var result RunResult
	var err error
	if i < len(r.results) {
		result = r.results[i]
	}
	if i < len(r.errs) {
		err = r.errs[i]
	}
	return result, err
}

func (r *recordingRunner) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.reqs)
}

func mustFileMode(t *testing.T, path string) os.FileMode {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	return info.Mode().Perm()
}

func eventIDs(events []Event) []string {
	out := make([]string, 0, len(events))
	for _, event := range events {
		out = append(out, event.ID)
	}
	return out
}
