package layerfs

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestNativeChatWorkspace(t *testing.T) {
	if os.Getenv("JIJM_TEST_LAYERFS") != "1" {
		t.Skip("set JIJM_TEST_LAYERFS=1 to exercise the local LayerFS NFS mount")
	}
	c, err := newClient()
	if err != nil {
		t.Fatal(err)
	}
	c.home = filepath.Join(t.TempDir(), "layerfs home")
	src := t.TempDir()
	ctx := context.Background()
	runGit := func(dir string, args ...string) string {
		t.Helper()
		result, err := git(ctx, dir, args...)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	write := func(dir, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "probe"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	read := func(dir string) string {
		t.Helper()
		content, err := os.ReadFile(filepath.Join(dir, "probe"))
		if err != nil {
			t.Fatal(err)
		}
		return string(content)
	}
	runGit(src, "init")
	write(src, "base")
	runGit(src, "add", "probe")
	runGit(src, "-c", "user.name=Probe", "-c", "user.email=probe@example.invalid", "commit", "-m", "base")
	write(src, "dirty source")

	const project = "jijm/probe"
	create := func(id string) string {
		t.Helper()
		branch := branchName(id)
		t.Cleanup(func() {
			_ = c.run(ctx, nil, "workspace", "unmount", branch+":"+branch, "--discard")
			_ = c.run(ctx, nil, "sandbox", "close", branch)
		})
		path, err := c.create(ctx, project, src, id)
		if err != nil {
			t.Fatal(err)
		}
		if got := runGit(path, "branch", "--show-current"); got != branch {
			t.Fatalf("Git branch = %q, want %q", got, branch)
		}
		return path
	}
	a := create("aaaaaaaa")
	b := create("bbbbbbbb")
	write(a, "chat a")
	runGit(a, "add", "probe")
	commit := runGit(a, "-c", "user.name=Probe", "-c", "user.email=probe@example.invalid", "commit", "-m", "chat a")
	if commit == "" {
		t.Fatal("Git did not report a commit")
	}
	head := runGit(a, "rev-parse", "HEAD")
	if got := read(b); got != "base" {
		t.Fatalf("second workspace = %q, want base", got)
	}
	if got := read(src); got != "dirty source" {
		t.Fatalf("source = %q, want dirty source", got)
	}
	if err := c.checkpoint(ctx, "aaaaaaaa"); err != nil {
		t.Fatal(err)
	}
	if err := c.run(ctx, nil, "workspace", "unmount", "chat-aaaaaaaa:chat-aaaaaaaa"); err != nil {
		t.Fatal(err)
	}
	reopened, err := c.open(ctx, project, "aaaaaaaa")
	if err != nil {
		t.Fatal(err)
	}
	if got := runGit(reopened, "rev-parse", "HEAD"); got != head {
		t.Fatalf("reopened Git HEAD = %q, want %q", got, head)
	}
	if got := read(reopened); got != "chat a" {
		t.Fatalf("reopened workspace = %q, want chat a", got)
	}
}
