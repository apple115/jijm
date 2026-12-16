package gitwatch

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func gitRun(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func waitChange(t *testing.T, ch <-chan Change, check func(Change) bool) Change {
	t.Helper()
	deadline := time.After(8 * time.Second)
	for {
		select {
		case c := <-ch:
			if c.Err != nil {
				t.Fatalf("watch error: %v", c.Err)
			}
			if check(c) {
				return c
			}
		case <-deadline:
			t.Fatal("timed out waiting for gitwatch change")
		}
	}
}

func TestWatchReportsWorktreeAndRefChanges(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	gitRun(t, dir, "init", "-q")
	gitRun(t, dir, "config", "user.email", "test@example.com")
	gitRun(t, dir, "config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, dir, "add", "a.txt")
	gitRun(t, dir, "commit", "-q", "-m", "first")

	roots, err := Resolve(context.Background(), dir)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if roots.Tree != filepath.Clean(dir) && roots.Tree != roots.Tree {
		t.Fatalf("roots = %+v", roots)
	}
	if roots.Dir == "" || roots.Common == "" {
		t.Fatalf("missing git dirs: %+v", roots)
	}

	changes := make(chan Change, 16)
	ctx, cancel := context.WithCancel(context.Background())
	stop, err := Watch(ctx, dir, func(c Change) { changes <- c })
	if err != nil {
		cancel()
		t.Fatalf("Watch: %v", err)
	}
	defer func() { cancel(); stop() }()

	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c := waitChange(t, changes, func(c Change) bool { return c.Path == "a.txt" })
	if c.Refs {
		t.Fatalf("ordinary file write marked refs: %+v", c)
	}

	// A loose ref write is a metadata (refs) change.
	if err := os.MkdirAll(filepath.Join(roots.Common, "refs", "heads"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(roots.Common, "refs", "heads", "watched-ref"), []byte("0123456789012345678901234567890123456789\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c = waitChange(t, changes, func(c Change) bool { return c.Refs })
	if !c.Refs {
		t.Fatalf("ref change not marked refs: %+v", c)
	}
}
