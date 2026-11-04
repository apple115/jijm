package app

import (
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
)

// writeTestPNG writes a solid picture and returns its path.
func writeTestPNG(t *testing.T, dir, name string, w, h int) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: uint8(x), G: uint8(y), B: 80, A: 255})
		}
	}
	path := filepath.Join(dir, name)
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestMarkdownImageDest(t *testing.T) {
	text := "one ![a](/tmp/a.png) two ![b](shots/b.JPG \"title\")\n" +
		"![c](<with space/c.webp>) ![d](https://x/d.png) ![e](data:image/png;base64,AA)\n" +
		"![f](notes.txt) [link](g.png)"
	got := markdownImageDest(text)
	want := []string{"/tmp/a.png", "shots/b.JPG", "with space/c.webp"}
	if !slices.Equal(got, want) {
		t.Fatalf("destinations = %v, want %v", got, want)
	}
}

func TestMarkdownImageDestCapsALongReply(t *testing.T) {
	text := ""
	for i := 0; i < maxMessageImages+3; i++ {
		text += "![x](/tmp/" + string(rune('a'+i)) + ".png) "
	}
	if got := len(markdownImageDest(text)); got != maxMessageImages {
		t.Fatalf("images = %d, want %d", got, maxMessageImages)
	}
}

func TestResolveChatImagePath(t *testing.T) {
	dir := t.TempDir()
	other := t.TempDir()
	want := writeTestPNG(t, dir, "shot.png", 8, 6)

	if got, ok := resolveChatImagePath("shot.png", []string{other, dir}); !ok || got != want {
		t.Fatalf("relative = %q, %v; want %q", got, ok, want)
	}
	if got, ok := resolveChatImagePath(want, nil); !ok || got != want {
		t.Fatalf("absolute = %q, %v; want %q", got, ok, want)
	}
	if _, ok := resolveChatImagePath("missing.png", []string{dir}); ok {
		t.Fatal("a missing file resolved")
	}
	if _, ok := resolveChatImagePath("shot.txt", []string{dir}); ok {
		t.Fatal("a non-image resolved")
	}
}

func TestChatImageDirs(t *testing.T) {
	a := New("")
	a.cwd = "/fallback"
	a.projects = []Project{{ID: "p1", Path: "/srv/app", Machine: "box"}}
	a.chats[0].meta.ProjectID = "p1"

	dirs, remote := a.chatImageDirs()
	if !remote || len(dirs) != 0 {
		t.Fatalf("remote project = %v, %v", dirs, remote)
	}

	a.projects[0].Machine = ""
	a.runs = []Run{{ID: "r1", Cwd: "/srv/app/work"}}
	a.selectedRun = "r1"
	dirs, remote = a.chatImageDirs()
	if remote {
		t.Fatal("a local project was reported remote")
	}
	want := []string{"/srv/app/work", "/srv/app"}
	if !slices.Equal(dirs, want) {
		t.Fatalf("dirs = %v, want %v", dirs, want)
	}
}

func TestFirstToolImagePath(t *testing.T) {
	item := ChatItem{
		ToolDetail:  "node render.js --out /tmp/out.png --fmt png",
		ToolSummary: "wrote /tmp/second.jpg",
	}
	if got := firstToolImagePath(item); got != "/tmp/out.png" {
		t.Fatalf("path = %q", got)
	}
	// Only the head is searched.
	long := "/tmp/" + string(make([]byte, toolImageScanBytes)) + "/late.png"
	if got := firstToolImagePath(ChatItem{ToolDetail: long}); got != "" {
		t.Fatalf("a path past the scan limit was found: %q", got)
	}
	if got := firstToolImagePath(ChatItem{ToolDetail: "ls src"}); got != "" {
		t.Fatalf("path = %q", got)
	}
}

func TestAssistantMessageRendersALocalThumbnail(t *testing.T) {
	dir := t.TempDir()
	path := writeTestPNG(t, dir, "shot.png", 64, 48)

	a := New("")
	a.projects = []Project{{ID: "p1", Path: dir}}
	a.chats[0].meta.ProjectID = "p1"
	a.chat = []ChatItem{{
		ID:   "as:1",
		Kind: ChatAssistant,
		Text: "见 ![shot](shot.png)",
	}}

	tt := ui.NewTester(a.View, 1100, 720)
	tt.Frame()
	if _, ok := tt.Find("image " + path); !ok {
		t.Fatalf("thumbnail missing; labels: %q", tt.Texts())
	}
}

func TestAssistantMessageKeepsARemoteImageAsAGlyph(t *testing.T) {
	a := New("")
	a.projects = []Project{{ID: "p1", Path: "/srv/app", Machine: "box"}}
	a.chats[0].meta.ProjectID = "p1"
	a.chat = []ChatItem{{
		ID:   "as:1",
		Kind: ChatAssistant,
		Text: "见 ![shot](shots/shot.png)",
	}}

	tt := ui.NewTester(a.View, 1100, 720)
	tt.Frame()
	if _, ok := tt.Find("image shots/shot.png"); !ok {
		t.Fatalf("remote glyph missing; labels: %q", tt.Texts())
	}
}

func TestToolRowRendersAnImageThumbnail(t *testing.T) {
	dir := t.TempDir()
	path := writeTestPNG(t, dir, "shot.png", 40, 30)

	a := New("")
	a.chat = []ChatItem{toolItem("tool:1", "open "+path+" now", true, true)}

	tt := ui.NewTester(a.View, 1100, 720)
	tt.Frame()
	if _, ok := tt.Find("tool image " + path); !ok {
		t.Fatalf("tool thumbnail missing; labels: %q", tt.Texts())
	}
}

func TestToolRowImageFailureIsSilent(t *testing.T) {
	a := New("")
	a.chat = []ChatItem{toolItem("tool:1", "open /tmp/does-not-exist.png", true, true)}

	tt := ui.NewTester(a.View, 1100, 720)
	tt.Frame()
	if _, ok := tt.Find("tool image /tmp/does-not-exist.png"); ok {
		t.Fatal("a missing file left a thumbnail")
	}
}

func TestFilesPanelPreviewsALocalImage(t *testing.T) {
	dir := t.TempDir()
	path := writeTestPNG(t, dir, "shot.png", 20, 10)
	req := filesRequest{
		target: filesTarget{key: "project:p1", root: dir},
		file:   path,
	}
	data := fetchFiles(context.Background(), &fakeFilesRPC{}, req)
	if data.err != "" || data.image == nil {
		t.Fatalf("data = %+v", data)
	}
}

func TestFilesPanelKeepsThePlaceholderForABadImage(t *testing.T) {
	dir := t.TempDir()
	bad := filepath.Join(dir, "bad.png")
	if err := os.WriteFile(bad, []byte("not a picture"), 0o644); err != nil {
		t.Fatal(err)
	}
	req := filesRequest{target: filesTarget{root: dir}, file: bad}
	data := fetchFiles(context.Background(), &fakeFilesRPC{}, req)
	if data.image != nil || !data.binary || data.imageErr == "" {
		t.Fatalf("data = %+v", data)
	}

	large := filepath.Join(dir, "large.png")
	if err := os.WriteFile(large, []byte{0x89}, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(large, maxImageBytes+1); err != nil {
		t.Fatal(err)
	}
	data = fetchFiles(context.Background(), &fakeFilesRPC{}, filesRequest{
		target: filesTarget{root: dir}, file: large,
	})
	if data.image != nil || !data.binary || data.imageErr != errImageLarge.Error() {
		t.Fatalf("large data = %+v", data)
	}
}

func TestFilesPanelPreviewsARemoteImage(t *testing.T) {
	dir := t.TempDir()
	path := writeTestPNG(t, dir, "shot.png", 12, 8)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	req := filesRequest{
		target: filesTarget{key: "run:1", on: "box", root: "/srv/app"},
		file:   "/srv/app/shot.png",
	}
	data := fetchFiles(context.Background(), &fakeFilesRPC{readText: string(raw)}, req)
	if data.err != "" || data.image == nil {
		t.Fatalf("data = %+v", data)
	}
}

func TestFilesPanelImagePreviewRenders(t *testing.T) {
	dir := t.TempDir()
	path := writeTestPNG(t, dir, "shot.png", 40, 30)

	a := New("")
	a.git.open = true
	a.inspector.tab = inspectorFiles
	a.files.req = filesRequest{target: filesTarget{key: "run:1", root: dir}, file: path}
	a.files.data = fetchFiles(context.Background(), &fakeFilesRPC{}, a.files.req)

	tt := ui.NewTester(a.View, 1400, 800)
	tt.Frame()
	if _, ok := tt.Find("image preview"); !ok {
		t.Fatalf("preview missing; labels: %q", tt.Texts())
	}
}
