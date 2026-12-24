package host

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"jijm/internal/git"
	"jijm/internal/gitwatch"
)

type watchTestRunner struct{}

func (watchTestRunner) Exec(context.Context, string, string, []string) (git.Result, error) {
	return git.Result{}, nil
}

func TestLocalHostWatchGitReportsLocalChange(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q"}, {"config", "user.email", "test@example.com"},
		{"config", "user.name", "Test"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	h := NewLocalHost("local", watchTestRunner{}, nil, Caps{}).WithGitWatch(GitWatchDeps{Resolve: gitwatch.Resolve, WatchMany: gitwatch.WatchMany})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	changes := make(chan GitChange, 8)
	stop, err := h.WatchGit(ctx, ProjectRef{ProjectID: "p1", Cwd: dir}, "", func(c GitChange) { changes <- c })
	if err != nil {
		t.Fatalf("WatchGit: %v", err)
	}
	defer stop()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	select {
	case c := <-changes:
		if c.Error != "" {
			t.Fatalf("change error: %s", c.Error)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("timed out waiting for host WatchGit change")
	}
}
