package hostcore

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jijm/internal/core"
	"jijm/internal/remote"
)

func encodeTestPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: uint8(x * 7), G: uint8(y * 11), B: 180, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

func TestLoadChatFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	root := t.TempDir()
	outside := t.TempDir()

	if err := os.MkdirAll(filepath.Join(root, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "pkg", "a"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "pkg", "b"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, "notes"), 0o755); err != nil {
		t.Fatal(err)
	}

	mustWrite := func(path string, data []byte) {
		t.Helper()
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite(filepath.Join(root, "src", "main.go"), []byte("package main\n"))
	mustWrite(filepath.Join(root, "pkg", "a", "dup.go"), []byte("package a\n"))
	mustWrite(filepath.Join(root, "pkg", "b", "dup.go"), []byte("package b\n"))
	mustWrite(filepath.Join(root, "src", "shot.png"), encodeTestPNG(t, 40, 30))
	mustWrite(filepath.Join(root, "src", "raw.bin"), []byte{0x00, 0xff, 0xfe, 0x01})
	mustWrite(filepath.Join(outside, "ext.md"), []byte("# Outside\n"))
	mustWrite(filepath.Join(home, "notes", "todo.md"), []byte("# Home\n"))

	origin := core.ChatFileOrigin{
		ChatID: "c1",
		Target: core.FilesTarget{Key: "chat:c1", Root: root},
	}

	t.Run("relative_inside_project", func(t *testing.T) {
		res, err := LoadChatFile(origin, "src/main.go")
		if err != nil {
			t.Fatalf("LoadChatFile: %v", err)
		}
		if res.Path != "src/main.go" || res.Text != "package main\n" || res.Binary || res.Dir {
			t.Fatalf("res = %+v", res)
		}
	})

	t.Run("absolute_inside_project", func(t *testing.T) {
		res, err := LoadChatFile(origin, filepath.Join(root, "src", "main.go"))
		if err != nil {
			t.Fatalf("LoadChatFile: %v", err)
		}
		if res.Path != "src/main.go" || res.Text != "package main\n" {
			t.Fatalf("res = %+v", res)
		}
	})

	t.Run("absolute_outside_project", func(t *testing.T) {
		abs := filepath.Join(outside, "ext.md")
		res, err := LoadChatFile(origin, abs)
		if err != nil {
			t.Fatalf("LoadChatFile: %v", err)
		}
		if res.Path != abs || res.Text != "# Outside\n" {
			t.Fatalf("res = %+v", res)
		}
	})

	t.Run("file_urls", func(t *testing.T) {
		abs := filepath.Join(outside, "ext.md")
		for _, raw := range []string{"file://" + abs, "file://localhost" + abs} {
			res, err := LoadChatFile(origin, raw)
			if err != nil {
				t.Fatalf("%q: %v", raw, err)
			}
			if res.Path != abs || res.Text != "# Outside\n" {
				t.Fatalf("%q -> %+v", raw, res)
			}
		}
		if _, err := LoadChatFile(origin, "file://other"+abs); err == nil {
			t.Fatal("accepted remote host file:// URL")
		}
	})

	t.Run("home_tilde", func(t *testing.T) {
		res, err := LoadChatFile(origin, "~/notes/todo.md")
		if err != nil {
			t.Fatalf("LoadChatFile: %v", err)
		}
		wantPath := filepath.Join(home, "notes", "todo.md")
		if res.Path != wantPath || res.Text != "# Home\n" {
			t.Fatalf("res = %+v, want path %q", res, wantPath)
		}
	})

	t.Run("suffix_fallback_single_hit", func(t *testing.T) {
		res, err := LoadChatFile(origin, "main.go")
		if err != nil {
			t.Fatalf("LoadChatFile: %v", err)
		}
		if res.Path != "src/main.go" || res.Text != "package main\n" || !strings.Contains(res.Notice, "src/main.go") {
			t.Fatalf("res = %+v", res)
		}
	})

	t.Run("suffix_fallback_multi_hit", func(t *testing.T) {
		res, err := LoadChatFile(origin, "dup.go")
		if err != nil {
			t.Fatalf("LoadChatFile: %v", err)
		}
		if len(res.Candidates) != 2 || res.Candidates[0] != "pkg/a/dup.go" || res.Candidates[1] != "pkg/b/dup.go" {
			t.Fatalf("candidates = %+v", res)
		}
		if !strings.Contains(res.Notice, "2") {
			t.Fatalf("notice = %q", res.Notice)
		}
	})

	t.Run("directory_listing_and_hint", func(t *testing.T) {
		for _, ref := range []string{"src", "src/"} {
			res, err := LoadChatFile(origin, ref)
			if err != nil {
				t.Fatalf("%q: %v", ref, err)
			}
			if !res.Dir || res.Path != "src" || len(res.Entries) != 3 {
				t.Fatalf("%q -> %+v", ref, res)
			}
		}
		if _, err := LoadChatFile(origin, "src/main.go/"); err == nil || !strings.Contains(err.Error(), "目录") {
			t.Fatalf("regular file with trailing slash err = %v", err)
		}
	})

	t.Run("image_normalization", func(t *testing.T) {
		res, err := LoadChatFile(origin, "src/shot.png")
		if err != nil {
			t.Fatalf("LoadChatFile: %v", err)
		}
		if !res.Binary || res.ImageMediaType == "" || len(res.ImageData) == 0 ||
			res.ImageWidth != 40 || res.ImageHeight != 30 {
			t.Fatalf("image res = %+v (len=%d)", res, len(res.ImageData))
		}
	})

	t.Run("binary_file", func(t *testing.T) {
		res, err := LoadChatFile(origin, "src/raw.bin")
		if err != nil {
			t.Fatalf("LoadChatFile: %v", err)
		}
		if !res.Binary || res.Text != "" || len(res.ImageData) != 0 {
			t.Fatalf("binary res = %+v", res)
		}
	})

	t.Run("missing_file_error", func(t *testing.T) {
		if _, err := LoadChatFile(origin, "does/not/exist.go"); err == nil {
			t.Fatal("expected error for missing file")
		}
	})

	t.Run("remote_origin_unsupported", func(t *testing.T) {
		remoteOrigin := core.ChatFileOrigin{
			ChatID: "c1",
			Target: core.FilesTarget{Key: "remote:c1\x00p1", On: "other-mac", Root: "项目"},
		}
		if _, err := LoadChatFile(remoteOrigin, "src/main.go"); err != remote.ErrUnsupported {
			t.Fatalf("err = %v, want ErrUnsupported", err)
		}
	})
}

func TestStandaloneScreenshotInChatSnapshot(t *testing.T) {
	path := filepath.Join(t.TempDir(), "compare.png")
	if err := os.WriteFile(path, encodeTestPNG(t, 78, 38), 0600); err != nil {
		t.Fatal(err)
	}
	items := []core.ChatItem{{ID: "reply", Kind: core.ChatAssistant, Text: "修改前后对比\n\n" + path}}
	snapshot, resolve := CaptureChat(1, items, nil)
	if resolve != nil {
		resolve(snapshot.Items)
	}
	refs := snapshot.Items[0].Images
	if len(refs) != 1 || refs[0].Name != "compare.png" || refs[0].MediaType != "image/png" {
		t.Fatalf("snapshot images = %+v", refs)
	}
	req, err := CaptureImage(items, "reply", refs[0].Index, func(item core.ChatItem) core.ChatFileOrigin { return item.FileOrigin })
	if err != nil {
		t.Fatal(err)
	}
	img, err := req.Load(nil)
	if err != nil || img.Width != 78 || img.Height != 38 {
		t.Fatalf("image = %dx%d, err = %v", img.Width, img.Height, err)
	}
}

func TestProjectChatItemKeepsBlobOnlyImages(t *testing.T) {
	item := core.ChatItem{
		ID:   "msg-1",
		Kind: core.ChatUser,
		Text: "look",
		Images: []core.ChatImage{
			{Name: "a.png", MediaType: "image/png", BlobID: "abc123"},
			{Name: "empty.png", MediaType: "image/png"},
		},
	}
	projected := projectChatItem(item)
	if !projected.HasImages {
		t.Fatal("HasImages = false, want true")
	}
	if len(projected.Images) != 1 || projected.Images[0].Name != "a.png" || projected.Images[0].Index != 0 {
		t.Fatalf("projected.Images = %+v", projected.Images)
	}
}
