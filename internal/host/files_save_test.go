package host

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestLocalFilesSaveThroughTheHelper pins the helper path a desktop Files
// save has always used: the same python3 operation, now reached through the
// Files domain like every read.
func TestLocalFilesSaveThroughTheHelper(t *testing.T) {
	runner := &fixtureFiles{}
	local := NewLocalHost("local", nil, nil, Caps{}).WithFiles(runner)
	result, err := local.Files().Save(context.Background(), ProjectRef{Cwd: "/work"}, "notes.md", "updated\n", "rev-1")
	if err != nil {
		t.Fatal(err)
	}
	if result.Revision != "rev-2" {
		t.Fatalf("revision = %q, want the helper's answer", result.Revision)
	}
	found := false
	for _, call := range runner.calls {
		if strings.Contains(call, "python3") {
			found = true
		}
	}
	if !found {
		t.Fatalf("save did not run the file helper: %q", runner.calls)
	}
}

// TestLocalFilesSaveRoundTripOnDisk is the server's own write: read computes
// the revision, save checks it and replaces the file, and a stale revision is
// refused instead of overwriting newer content.
func TestLocalFilesSaveRoundTripOnDisk(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "notes.md")
	if err := os.WriteFile(path, []byte("first\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	local := NewLocalHost("local", nil, nil, Caps{})
	ctx := context.Background()
	ref := ProjectRef{Cwd: root}

	read, err := local.Files().Read(ctx, ref, "notes.md")
	if err != nil {
		t.Fatal(err)
	}
	if read.Revision == "" {
		t.Fatal("a writable file read has no revision, so it can never be saved")
	}
	if read.Text != "first\n" {
		t.Fatalf("read = %q", read.Text)
	}

	saved, err := local.Files().Save(ctx, ref, "notes.md", "second\n", read.Revision)
	if err != nil {
		t.Fatal(err)
	}
	onDisk, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(onDisk) != "second\n" {
		t.Fatalf("disk = %q", onDisk)
	}
	if saved.Revision == "" || saved.Revision == read.Revision {
		t.Fatalf("saved revision = %q", saved.Revision)
	}
	again, err := local.Files().Read(ctx, ref, "notes.md")
	if err != nil {
		t.Fatal(err)
	}
	if again.Text != "second\n" || again.Revision != saved.Revision {
		t.Fatalf("re-read = %+v, want the saved content and revision", again)
	}

	if _, err := local.Files().Save(ctx, ref, "notes.md", "stale\n", read.Revision); err == nil {
		t.Fatal("a stale revision overwrote the file")
	} else if !strings.Contains(err.Error(), "冲突") {
		t.Fatalf("stale save err = %v, want the conflict text", err)
	}
	if onDisk, _ := os.ReadFile(path); string(onDisk) != "second\n" {
		t.Fatalf("a refused save changed the file: %q", onDisk)
	}
}

// TestLocalFilesSaveRefusesUnsafePaths pins the same confinement reads have:
// escaping paths never reach the filesystem, and a symlink is not a save
// target.
func TestLocalFilesSaveRefusesUnsafePaths(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	local := NewLocalHost("local", nil, nil, Caps{})
	for _, path := range []string{"../etc/passwd", "/etc/passwd", "a/../../b"} {
		if _, err := local.Files().Save(ctx, ProjectRef{Cwd: root}, path, "x", "rev"); !errors.Is(err, ErrFileInvalid) {
			t.Errorf("save(%q) err = %v, want ErrFileInvalid", path, err)
		}
	}
	target := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(target, []byte("outside"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link.txt")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if _, err := local.Files().Save(ctx, ProjectRef{Cwd: root}, "link.txt", "x", "rev"); err == nil {
		t.Fatal("a symlink was accepted as a save target")
	}
}

// TestRemoteFilesSaveSpeaksTheWire pins the remote half: one files.save call
// carrying the project-relative path, the text and the revision.
func TestRemoteFilesSaveSpeaksTheWire(t *testing.T) {
	runner := &fixtureFiles{}
	local := NewLocalHost("local", nil, nil, Caps{}).WithFiles(runner)
	link := &wireLink{local: local, root: "/work"}
	remote := NewRemoteHost("box", link, Caps{Version: HostWriteAPIVersion, Domains: DomainsAll})
	result, err := remote.Files().Save(context.Background(), ProjectRef{ProjectID: "proj"}, "notes.md", "updated\n", "rev-1")
	if err != nil {
		t.Fatal(err)
	}
	if result.Revision != "rev-2" {
		t.Fatalf("result = %+v", result)
	}
	if len(link.calls) != 1 || link.calls[0] != "files.save" {
		t.Fatalf("link calls = %q", link.calls)
	}
	if !remote.Files().CanWrite() {
		t.Fatal("a host at the write version reports Files CanWrite false")
	}
	old := NewRemoteHost("box", link, Caps{Version: HostWriteAPIVersion - 1, Domains: DomainsAll})
	if old.Files().CanWrite() {
		t.Fatal("a host below the write version reports Files CanWrite true")
	}
}
