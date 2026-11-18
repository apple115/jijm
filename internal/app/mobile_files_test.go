package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"jijm/internal/host"
	"jijm/internal/remote"
)

func appFilesList(a *App, projectID, dir string) (remote.FilesListResult, error) {
	return a.Host().Files().List(context.Background(), host.ProjectRef{ProjectID: projectID}, dir)
}

func appFilesRead(a *App, projectID, filePath string) (remote.FilesReadResult, error) {
	return a.Host().Files().Read(context.Background(), host.ProjectRef{ProjectID: projectID}, filePath)
}

// filesTestApp builds an App with one local project rooted at dir. submit
// runs inline because there is no window.
func filesTestApp(t *testing.T, dir string) *App {
	t.Helper()
	a := New("")
	a.post = func(fn func()) { fn() }
	a.projects = []Project{{ID: "proj", Name: "files", Path: dir}}
	return a
}

// writeFilesFixture writes one fixture file, failing the test on error.
func writeFilesFixture(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// newFilesFixture builds a project tree with real directories, text and
// binary files, an over-cap text file, and symlinks inside and outside the
// root.
func newFilesFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeFilesFixture(t, filepath.Join(root, "hello.txt"), []byte("hello world\n"))
	if err := os.MkdirAll(filepath.Join(root, "src", "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFilesFixture(t, filepath.Join(root, "src", "main.go"), []byte("package main\n"))
	writeFilesFixture(t, filepath.Join(root, "src", "nested", "deep.txt"), []byte("deep\n"))
	writeFilesFixture(t, filepath.Join(root, "zeta.txt"), []byte("z"))
	writeFilesFixture(t, filepath.Join(root, "image.bin"), []byte{0x89, 'P', 'N', 'G', 0, 1, 2})
	writeFilesFixture(t, filepath.Join(root, "latin1.bin"), []byte{0xff, 0xfe, 'a'})
	writeFilesFixture(t, filepath.Join(root, "big.txt"),
		bytes.Repeat([]byte("a"), remote.MaxFilesReadBytes+64))

	outside := t.TempDir()
	writeFilesFixture(t, filepath.Join(outside, "secret.txt"), []byte("secret\n"))
	if err := os.Symlink(outside, filepath.Join(root, "outside")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(root, "escape.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("hello.txt", filepath.Join(root, "alias.txt")); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestMobileFilesListRoot(t *testing.T) {
	root := newFilesFixture(t)
	a := filesTestApp(t, root)

	result, err := appFilesList(a, "proj", "")
	if err != nil {
		t.Fatal(err)
	}
	if result.Path != "" {
		t.Fatalf("path = %q", result.Path)
	}
	// Directories first, then names. A symlink is not a directory even when
	// it points at one.
	want := []string{"src", "alias.txt", "big.txt", "escape.txt", "hello.txt", "image.bin", "latin1.bin", "outside", "zeta.txt"}
	if len(result.Entries) != len(want) {
		t.Fatalf("entries = %+v", result.Entries)
	}
	for i, name := range want {
		entry := result.Entries[i]
		if entry.Name != name || entry.Path != name {
			t.Fatalf("entry %d = %+v, want %q", i, entry, name)
		}
	}
	if !result.Entries[0].Dir {
		t.Fatalf("first entry is not the directory: %+v", result.Entries[0])
	}
	for _, entry := range result.Entries[1:] {
		if entry.Dir {
			t.Fatalf("file entry marked as dir: %+v", entry)
		}
	}
	for _, entry := range result.Entries {
		if entry.Name == "hello.txt" && entry.Size != int64(len("hello world\n")) {
			t.Fatalf("hello.txt size = %d", entry.Size)
		}
	}
}

func TestMobileFilesListSubdirectory(t *testing.T) {
	root := newFilesFixture(t)
	a := filesTestApp(t, root)

	result, err := appFilesList(a, "proj", "src")
	if err != nil {
		t.Fatal(err)
	}
	if result.Path != "src" || len(result.Entries) != 2 {
		t.Fatalf("result = %+v", result)
	}
	nested, main := result.Entries[0], result.Entries[1]
	if nested.Name != "nested" || nested.Path != "src/nested" || !nested.Dir {
		t.Fatalf("nested = %+v", nested)
	}
	if main.Name != "main.go" || main.Path != "src/main.go" || main.Dir {
		t.Fatalf("main = %+v", main)
	}
}

func TestMobileFilesReadTextAndBinary(t *testing.T) {
	root := newFilesFixture(t)
	a := filesTestApp(t, root)

	text, err := appFilesRead(a, "proj", "hello.txt")
	if err != nil {
		t.Fatal(err)
	}
	if text.Path != "hello.txt" || text.Text != "hello world\n" ||
		text.Size != int64(len("hello world\n")) || text.Binary || text.Truncated {
		t.Fatalf("text = %+v", text)
	}

	// A symlink that stays inside the root is still readable.
	alias, err := appFilesRead(a, "proj", "alias.txt")
	if err != nil {
		t.Fatal(err)
	}
	if alias.Text != "hello world\n" || alias.Binary {
		t.Fatalf("alias = %+v", alias)
	}

	// A NUL byte marks a file binary and suppresses its text.
	binary, err := appFilesRead(a, "proj", "image.bin")
	if err != nil {
		t.Fatal(err)
	}
	if !binary.Binary || binary.Text != "" || binary.Size != 7 || binary.Truncated {
		t.Fatalf("binary = %+v", binary)
	}

	// Invalid UTF-8 is binary even without a NUL byte.
	invalid, err := appFilesRead(a, "proj", "latin1.bin")
	if err != nil {
		t.Fatal(err)
	}
	if !invalid.Binary || invalid.Text != "" {
		t.Fatalf("invalid = %+v", invalid)
	}
}

func TestMobileFilesReadTruncatesOverCap(t *testing.T) {
	root := newFilesFixture(t)
	a := filesTestApp(t, root)

	result, err := appFilesRead(a, "proj", "big.txt")
	if err != nil {
		t.Fatal(err)
	}
	if !result.Truncated {
		t.Fatalf("over-cap read was not marked truncated: %+v", result)
	}
	if result.Size != int64(remote.MaxFilesReadBytes+64) {
		t.Fatalf("size = %d", result.Size)
	}
	if len(result.Text) != remote.MaxFilesReadBytes {
		t.Fatalf("text = %d bytes, want %d", len(result.Text), remote.MaxFilesReadBytes)
	}
}

func TestMobileFilesRejectsEscapes(t *testing.T) {
	root := newFilesFixture(t)
	a := filesTestApp(t, root)

	for _, path := range []string{
		"../secret.txt",
		"src/../../secret.txt",
		"..",
		"/etc/passwd",
		filepath.Join(root, "hello.txt"),
		"escape.txt",         // symlink to a file outside the root
		"outside/secret.txt", // through a symlinked directory outside the root
	} {
		result, err := appFilesRead(a, "proj", path)
		if !errors.Is(err, remote.ErrFileInvalid) {
			t.Fatalf("read %q: result = %+v, err = %v, want ErrFileInvalid", path, result, err)
		}
	}

	// A directory is not an escape: it is reported as non-regular so the
	// client can browse it instead of treating it as a failed read.
	if _, err := appFilesRead(a, "proj", "src"); !errors.Is(err, remote.ErrFileNotRegular) {
		t.Fatalf("read directory: err = %v, want ErrFileNotRegular", err)
	}

	for _, dir := range []string{"../", "outside", "src/../.."} {
		if _, err := appFilesList(a, "proj", dir); !errors.Is(err, remote.ErrFileInvalid) {
			t.Fatalf("list %q: err = %v, want ErrFileInvalid", dir, err)
		}
	}

	// A missing file is a plain filesystem error, not an escape.
	if _, err := appFilesRead(a, "proj", "missing.txt"); err == nil || errors.Is(err, remote.ErrFileInvalid) {
		t.Fatalf("missing file err = %v", err)
	}
}

func TestMobileFilesUnknownProject(t *testing.T) {
	root := newFilesFixture(t)
	a := filesTestApp(t, root)

	if _, err := appFilesList(a, "missing", ""); !errors.Is(err, remote.ErrUnknownProject) {
		t.Fatalf("list err = %v, want ErrUnknownProject", err)
	}
	if _, err := appFilesRead(a, "missing", "hello.txt"); !errors.Is(err, remote.ErrUnknownProject) {
		t.Fatalf("read err = %v, want ErrUnknownProject", err)
	}

	// A project whose path lives on another machine is not this host's.
	a.projects = append(a.projects, Project{ID: "remote", Name: "box", Machine: "box", Path: root})
	if _, err := appFilesList(a, "remote", ""); !errors.Is(err, remote.ErrUnknownProject) {
		t.Fatalf("remote list err = %v, want ErrUnknownProject", err)
	}
	if _, err := appFilesRead(a, "remote", "hello.txt"); !errors.Is(err, remote.ErrUnknownProject) {
		t.Fatalf("remote read err = %v, want ErrUnknownProject", err)
	}
}

func TestMobileFilesListCapsEntries(t *testing.T) {
	root := t.TempDir()
	many := filepath.Join(root, "many")
	if err := os.MkdirAll(many, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < remote.MaxFilesListEntries+5; i++ {
		writeFilesFixture(t, filepath.Join(many, fmt.Sprintf("f%04d.txt", i)), nil)
	}
	a := filesTestApp(t, root)

	result, err := appFilesList(a, "proj", "many")
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Entries) != remote.MaxFilesListEntries {
		t.Fatalf("entries = %d, want %d", len(result.Entries), remote.MaxFilesListEntries)
	}
	if result.Entries[0].Name != "f0000.txt" ||
		result.Entries[len(result.Entries)-1].Name != fmt.Sprintf("f%04d.txt", remote.MaxFilesListEntries-1) {
		t.Fatalf("first = %q, last = %q", result.Entries[0].Name, result.Entries[len(result.Entries)-1].Name)
	}
}
