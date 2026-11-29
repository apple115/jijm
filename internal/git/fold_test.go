package git

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestFoldMarksClassifyAttributes(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	dir := t.TempDir()
	localGit(t, dir, "init", "-q", "-b", "main")
	writeFile(t, dir, ".gitattributes", strings.Join([]string{
		"vendor/** linguist-vendored",
		"generated/** linguist-generated",
		"off/** linguist-vendored=false",
		"nodiff/** -diff",
		"binary/** binary",
		"driver/** diff=custom",
		"plain/**",
	}, "\n")+"\n")
	for _, name := range []string{
		"vendor/a.go", "generated/a.go", "off/a.go",
		"nodiff/a.go", "binary/a.go", "driver/a.go", "plain/a.go",
	} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		writeFile(t, dir, name, "x\n")
	}

	marks, err := New(execRunner{}, "", dir).FoldMarks(context.Background(), []string{
		"vendor/a.go", "generated/a.go", "off/a.go", "nodiff/a.go",
		"binary/a.go", "driver/a.go", "plain/a.go", "",
		// A deleted path keeps the pattern's mark: the worktree file is gone
		// but the attribute still applies.
		"vendor/removed.go",
	})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"vendor/a.go":       FoldVendored,
		"vendor/removed.go": FoldVendored,
		"generated/a.go":    FoldGenerated,
		"nodiff/a.go":       FoldBinary,
		"binary/a.go":       FoldBinary,
	}
	if !reflect.DeepEqual(marks, want) {
		t.Fatalf("marks = %#v, want %#v", marks, want)
	}
}

func TestFoldMarksWithoutAttributes(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	dir := t.TempDir()
	localGit(t, dir, "init", "-q", "-b", "main")
	writeFile(t, dir, "plain.go", "x\n")

	marks, err := New(execRunner{}, "", dir).FoldMarks(context.Background(), []string{"plain.go"})
	if err != nil {
		t.Fatal(err)
	}
	if len(marks) != 0 {
		t.Fatalf("marks = %#v, want none", marks)
	}
}
