package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/remote"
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

// TestChatImageDirsFollowTheChatNotTheSelectedRun is the audit case: two
// chats each have a run and a shot.png. With chat B active, the sidebar's
// selected run may still belong to chat A, but B's picture must resolve in
// B's directory.
func TestChatImageDirsFollowTheChatNotTheSelectedRun(t *testing.T) {
	dirA, dirB := t.TempDir(), t.TempDir()
	writeTestPNG(t, dirA, "shot.png", 6, 4)
	wantB := writeTestPNG(t, dirB, "shot.png", 6, 4)

	a := New("")
	chatA := newChatState("A", "")
	chatB := newChatState("B", "")
	a.chats = []*chatState{chatA, chatB}
	a.chatsLoaded = true
	a.loadActiveMirror(chatB)
	a.runs = []Run{
		{ID: "run-a", ChatID: chatA.meta.ID, Cwd: dirA},
		{ID: "run-b", ChatID: chatB.meta.ID, Cwd: dirB},
	}
	// The run list still follows a run of the other chat.
	a.selectedRun = "run-a"

	dirs, remote := a.chatImageDirs()
	if remote {
		t.Fatal("a local chat was reported remote")
	}
	if !slices.Equal(dirs, []string{dirB}) {
		t.Fatalf("dirs = %v, want only chat B's run directory", dirs)
	}
	got, ok := resolveChatImagePath("shot.png", dirs)
	if !ok || got != wantB {
		t.Fatalf("shot.png resolved to %q, want %q", got, wantB)
	}

	// Switching chats moves the resolution to A without touching the
	// sidebar selection.
	a.loadActiveMirror(chatA)
	dirs, _ = a.chatImageDirs()
	if !slices.Equal(dirs, []string{dirA}) {
		t.Fatalf("dirs after switching = %v, want only chat A's", dirs)
	}
}

// TestChatImageDirsTakeUnlabelledRunsOfTheSameProject covers the fallback
// rule: before every run carries a chat label, one labelled with the
// chat's project still contributes its cwd.
func TestChatImageDirsTakeUnlabelledRunsOfTheSameProject(t *testing.T) {
	a := New("")
	a.projects = []Project{{ID: "proj1", Name: "app", Path: "/srv/app"}}
	c := newChatState("B", "proj1")
	a.chats = []*chatState{c}
	a.chatsLoaded = true
	a.loadActiveMirror(c)
	a.runs = []Run{
		{ID: "mine", Project: "proj1", Cwd: "/srv/app/mine"},
		{ID: "other", Project: "proj2", Cwd: "/srv/other"},
	}

	dirs, remote := a.chatImageDirs()
	if remote {
		t.Fatal("a local project was reported remote")
	}
	want := []string{"/srv/app/mine", "/srv/app"}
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

	posted := make(chan func(), 4)
	a.post = func(fn func()) { posted <- fn }
	tt := ui.NewTester(a.View, float32(1100), float32(720))
	tt.Frame()
	nextPost(t, posted)
	tt.Frame()
	if _, ok := tt.Find("image " + path); !ok {
		t.Fatalf("thumbnail missing; labels: %q", tt.Texts())
	}
}

func TestAssistantStandaloneScreenshotOpensPreview(t *testing.T) {
	dir := t.TempDir()
	path := writeTestPNG(t, dir, "compare.png", 780, 380)
	a, tt, posted := imageLinkTester(t, dir, "**修改前后对比**（上旧下新）\n\n"+path)
	nextPost(t, posted)
	tt.Frame()
	if err := tt.Click("image " + path); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.Find("image preview " + path); !ok || a.imagePreview.src == nil {
		t.Fatal("clicking the screenshot did not show a decoded preview")
	}
}

func TestAssistantMessagePreviewsAMachineImage(t *testing.T) {
	const path = "/srv/app/shots/shot.png"
	fake := &fakeFilesRPC{execRes: okExec(base64.StdEncoding.EncodeToString(pngBytes(t)))}
	a := New("")
	a.files.rpc = fake
	a.projects = []Project{{ID: "p1", Path: "/srv/app", Machine: "box"}}
	a.chats[0].meta.ProjectID = "p1"
	a.chat = []ChatItem{{
		ID:   "as:1",
		Kind: ChatAssistant,
		Text: "见 ![shot](shots/shot.png)",
	}}

	posted := make(chan func(), 4)
	a.post = func(fn func()) { posted <- fn }
	tt := ui.NewTester(a.View, float32(1100), float32(720))
	tt.Frame()
	nextPost(t, posted)
	tt.Frame()
	if err := tt.Click("image " + path); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.imagePreview.open || a.imagePreview.src == nil {
		t.Fatalf("machine image did not open in the preview: %+v", a.imagePreview)
	}
	if len(fake.execSpecs) != 1 || fake.execSpecs[0].On != "box" ||
		!slices.Equal(fake.execSpecs[0].Argv, []string{"base64", path}) {
		t.Fatalf("image reads = %+v, want one read of %s on box", fake.execSpecs, path)
	}
}

func TestRemoteChatAssistantImageLoadsFromTheHost(t *testing.T) {
	f := newRemoteGitFilesTestFixture(t, "127.0.0.1:0")
	const itemID = "aaaabbbbccccdddd"
	f.backend.setChatImage(remote.ChatImageResult{MediaType: "image/png", Data: pngBytes(t)})
	f.backend.setChatSnapshot(remote.ChatSnapshot{Version: 1, Items: []remote.ChatItem{{
		ID: itemID, Kind: "assistant", Text: "见 ![shot](shots/shot.png)",
	}}})
	f.online()
	f.ui.do(t, func() {
		f.app.projects = []Project{{
			ID: remoteGitFilesProjectID, Name: "Work",
			HostID: f.hostSvc.DeviceID(), Path: "/host/work",
		}}
		f.app.projectsLoaded = true
		f.app.files.rpc = &forbiddenFilesRPC{t: t}
	})
	waitFor(t, "the host reply to reach the chat", 10*time.Second, func() bool {
		reached := false
		f.ui.do(t, func() {
			for _, item := range f.app.chat {
				if item.Text == "见 ![shot](shots/shot.png)" {
					reached = true
				}
			}
		})
		return reached
	})

	var tt *ui.Tester
	f.ui.do(t, func() { tt = ui.NewTester(f.app.View, float32(1100), float32(720)) })
	waitFor(t, "the host picture to render", 10*time.Second, func() bool {
		var found bool
		f.ui.do(t, func() {
			tt.Frame()
			_, found = tt.Find("image shots/shot.png")
		})
		return found
	})
	var clickErr error
	var open bool
	var src ui.ImageSource
	f.ui.do(t, func() {
		clickErr = tt.Click("image shots/shot.png")
		tt.Frame()
		open, src = f.app.imagePreview.open, f.app.imagePreview.src
	})
	if clickErr != nil {
		t.Fatal(clickErr)
	}
	if !open || src == nil {
		t.Fatal("the host picture did not open in the preview")
	}
	want := []remoteGitFilesImageCall{{ChatID: remoteGitFilesChatID, ItemID: itemID, Index: 0}}
	if got := f.backend.imageRequests(); !slices.Equal(got, want) {
		t.Fatalf("chat.image calls = %+v, want %+v", got, want)
	}
}

func TestToolRowRendersAnImageThumbnail(t *testing.T) {
	dir := t.TempDir()
	path := writeTestPNG(t, dir, "shot.png", 40, 30)

	a := New("")
	a.chat = []ChatItem{toolItem("tool:1", "open "+path+" now", true, true)}

	posted := make(chan func(), 4)
	a.post = func(fn func()) { posted <- fn }
	tt := ui.NewTester(a.View, float32(1100), float32(720))
	tt.Frame()
	nextPost(t, posted)
	tt.Frame()
	if _, ok := tt.Find("tool image " + path); !ok {
		t.Fatalf("tool thumbnail missing; labels: %q", tt.Texts())
	}
}

func TestToolRowImageFailureIsSilent(t *testing.T) {
	a := New("")
	a.chat = []ChatItem{toolItem("tool:1", "open /tmp/does-not-exist.png", true, true)}

	tt := ui.NewTester(a.View, float32(1100), float32(720))
	tt.Frame()
	if _, ok := tt.Find("tool image /tmp/does-not-exist.png"); ok {
		t.Fatal("a missing file left a thumbnail")
	}
}

func TestFilesPanelPreviewsALocalImage(t *testing.T) {
	dir := t.TempDir()
	path := writeTestPNG(t, dir, "shot.png", 20, 10)
	req := filesRequest{
		target: filesTarget{Key: "project:p1", Root: dir},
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
	req := filesRequest{target: filesTarget{Root: dir}, file: bad}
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
		target: filesTarget{Root: dir}, file: large,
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
	fake := &fakeFilesRPC{execRes: okExec(base64.StdEncoding.EncodeToString(raw))}
	req := filesRequest{
		target: filesTarget{Key: "run:1", On: "box", Root: "/srv/app"},
		file:   "/srv/app/shot.png",
	}
	data := fetchFiles(context.Background(), fake, req)
	if data.err != "" || data.image == nil {
		t.Fatalf("data = %+v", data)
	}
	// file.read would corrupt the bytes on the wire, so the picture must
	// come back through base64 on machine.exec with an argv, not a shell.
	if fake.reads != 0 {
		t.Fatalf("image went through file.read %d times", fake.reads)
	}
	if len(fake.execSpecs) != 1 {
		t.Fatalf("exec calls = %d", len(fake.execSpecs))
	}
	spec := fake.execSpecs[0]
	if spec.On != "box" || !slices.Equal(spec.Argv, []string{"base64", "/srv/app/shot.png"}) || spec.Line != "" {
		t.Fatalf("spec = %+v", spec)
	}
}

func TestFilesPanelReportsARemoteImageFailure(t *testing.T) {
	fake := &fakeFilesRPC{execErr: context.DeadlineExceeded}
	req := filesRequest{
		target: filesTarget{Key: "run:1", On: "box", Root: "/srv/app"},
		file:   "/srv/app/shot.png",
	}
	data := fetchFiles(context.Background(), fake, req)
	if data.image != nil || !data.binary || !strings.Contains(data.imageErr, "远程图片读取失败") {
		t.Fatalf("data = %+v", data)
	}
}

// hugePNGHeader builds a valid PNG header for a picture too large to
// decode. Only IHDR is written, so the check never allocates the bitmap.
func hugePNGHeader(t *testing.T, w, h uint32) []byte {
	t.Helper()
	var buf bytes.Buffer
	buf.WriteString("\x89PNG\r\n\x1a\n")
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:], w)
	binary.BigEndian.PutUint32(ihdr[4:], h)
	ihdr[8] = 8 // bit depth
	ihdr[9] = 6 // color type: RGBA
	var chunk bytes.Buffer
	binary.Write(&chunk, binary.BigEndian, uint32(len(ihdr)))
	chunk.WriteString("IHDR")
	chunk.Write(ihdr)
	binary.Write(&chunk, binary.BigEndian, crc32.ChecksumIEEE(chunk.Bytes()[4:]))
	buf.Write(chunk.Bytes())
	return buf.Bytes()
}

func TestDecodeImageRejectsAnOversizeHeader(t *testing.T) {
	data := hugePNGHeader(t, 20000, 20000)
	if len(data) > 1024 {
		t.Fatalf("the test header is %d bytes; it should be tiny", len(data))
	}
	if _, err := decodeImageBounded(data); !errors.Is(err, errImagePixels) {
		t.Fatalf("err = %v, want %v", err, errImagePixels)
	}
}

func TestFilesPanelRejectsAnOversizeImageHeader(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "huge.png")
	if err := os.WriteFile(path, hugePNGHeader(t, 20000, 20000), 0o644); err != nil {
		t.Fatal(err)
	}
	data := fetchFiles(context.Background(), &fakeFilesRPC{}, filesRequest{
		target: filesTarget{Root: dir},
		file:   path,
	})
	if data.image != nil || !data.binary || data.imageErr != errImagePixels.Error() {
		t.Fatalf("data = %+v", data)
	}
}

// currentGoroutineID identifies the goroutine running the test, which
// stands in for the UI thread in a headless tester.
func currentGoroutineID() uint64 {
	buf := make([]byte, 64)
	n := runtime.Stack(buf, false)
	rest, ok := strings.CutPrefix(string(buf[:n]), "goroutine ")
	if !ok {
		return 0
	}
	id, _ := strconv.ParseUint(rest[:strings.IndexByte(rest, ' ')], 10, 64)
	return id
}

func TestChatImageDecodesOffTheUIThread(t *testing.T) {
	dir := t.TempDir()
	path := writeTestPNG(t, dir, "shot.png", 64, 48)
	a := New("")
	a.projects = []Project{{ID: "p1", Path: dir}}
	a.chats[0].meta.ProjectID = "p1"
	a.chat = []ChatItem{{ID: "as:1", Kind: ChatAssistant, Text: "见 ![shot](shot.png)"}}

	uiGoroutine := currentGoroutineID()
	var called, onUI atomic.Bool
	old := decodePicture
	decodePicture = func(data []byte) (ui.ImageSource, error) {
		called.Store(true)
		if currentGoroutineID() == uiGoroutine {
			onUI.Store(true)
		}
		return old(data)
	}
	t.Cleanup(func() { decodePicture = old })

	posted := make(chan func(), 4)
	a.post = func(fn func()) { posted <- fn }
	tt := ui.NewTester(a.View, float32(1100), float32(720))
	tt.Frame()
	if onUI.Load() {
		t.Fatal("the view decoded the picture on the UI thread")
	}
	nextPost(t, posted)
	tt.Frame()
	if onUI.Load() {
		t.Fatal("a background load decoded on the UI thread")
	}
	if !called.Load() || onUI.Load() {
		t.Fatalf("called=%v onUI=%v", called.Load(), onUI.Load())
	}
	tt.Frame()
	if _, ok := tt.Find("image " + path); !ok {
		t.Fatalf("thumbnail missing; labels: %q", tt.Texts())
	}
}

func TestChatImageCacheEvictsTheLeastRecentlyUsed(t *testing.T) {
	src, err := decodeImageBounded(pngBytes(t))
	if err != nil {
		t.Fatal(err)
	}
	path := func(i int) string { return fmt.Sprintf("/shots/%03d.png", i) }

	a := New("")
	for i := 0; i < chatImageCacheMaxEntries; i++ {
		a.putChatImageCache(path(i), chatImageEntry{src: src, bytes: 1})
	}
	if len(a.chatImageCache) != chatImageCacheMaxEntries {
		t.Fatalf("entries = %d, want %d", len(a.chatImageCache), chatImageCacheMaxEntries)
	}

	// A picture the current reply just drew moves to the newest end, so
	// the next insert costs the second-oldest entry instead.
	a.touchChatImageCache(path(0))
	a.putChatImageCache("/shots/new.png", chatImageEntry{src: src, bytes: 1})
	if _, ok := a.chatImageCache[path(0)]; !ok {
		t.Fatal("a touched picture was evicted")
	}
	if _, ok := a.chatImageCache[path(1)]; ok {
		t.Fatal("the least recently used picture survived")
	}
	if len(a.chatImageCache) != chatImageCacheMaxEntries || len(a.chatImageOrder) != chatImageCacheMaxEntries {
		t.Fatalf("entries = %d order = %d", len(a.chatImageCache), len(a.chatImageOrder))
	}

	// The byte budget evicts too, even when the count would fit.
	b := New("")
	half := chatImageCacheMaxBytes/2 + 1
	b.putChatImageCache("a.png", chatImageEntry{src: src, bytes: half})
	b.putChatImageCache("b.png", chatImageEntry{src: src, bytes: half})
	if _, ok := b.chatImageCache["a.png"]; ok {
		t.Fatal("the byte budget did not evict the oldest picture")
	}
	if _, ok := b.chatImageCache["b.png"]; !ok || b.chatImageBytes != half {
		t.Fatalf("cache = %+v bytes = %d", b.chatImageCache, b.chatImageBytes)
	}
}

func TestChatImageBudgetCountsDecodedPixels(t *testing.T) {
	dir := t.TempDir()
	// A solid picture compresses to a small file but decodes to many
	// pixels; the cache must charge both, or one file passes for megabytes
	// less than it costs.
	bigPath := writeTestPNG(t, dir, "big.png", 600, 600)
	bigData, err := os.ReadFile(bigPath)
	if err != nil {
		t.Fatal(err)
	}
	big := decodeChatImage(bigPath, int64(len(bigData)), time.Now())
	if big.err != nil {
		t.Fatal(big.err)
	}
	const pixels = 600 * 600 * 4
	if big.bytes != len(bigData)+pixels {
		t.Fatalf("large entry bytes = %d, want %d", big.bytes, len(bigData)+pixels)
	}
	if len(bigData) >= pixels/4 {
		t.Fatalf("the large picture should be highly compressible: %d file bytes for %d pixel bytes", len(bigData), pixels)
	}

	smallPath := writeTestPNG(t, dir, "small.png", 16, 16)
	smallData, err := os.ReadFile(smallPath)
	if err != nil {
		t.Fatal(err)
	}
	small := decodeChatImage(smallPath, int64(len(smallData)), time.Now())
	if small.err != nil {
		t.Fatal(small.err)
	}

	// Room for the large picture and two small ones. Adding the third
	// small picture overflows the budget, and the large one goes first
	// although three small ones would fit in its place.
	a := New("")
	a.chatImageBudget = big.bytes + 3*small.bytes - 1
	a.putChatImageCache(bigPath, big)
	for i, path := range []string{smallPath, smallPath + "2", smallPath + "3"} {
		e := small
		e.at = time.Now().Add(time.Duration(i) * time.Millisecond)
		a.putChatImageCache(path, e)
	}
	if _, ok := a.chatImageCache[bigPath]; ok {
		t.Fatal("the pixel-hungry picture survived the byte budget")
	}
	for i, path := range []string{smallPath, smallPath + "2", smallPath + "3"} {
		if _, ok := a.chatImageCache[path]; !ok {
			t.Fatalf("small picture %d was evicted before the large one", i)
		}
	}
	if a.chatImageBytes != 3*small.bytes {
		t.Fatalf("bytes = %d, want %d", a.chatImageBytes, 3*small.bytes)
	}
}

func TestChatImageDecodesAreBounded(t *testing.T) {
	dir := t.TempDir()
	const total = chatImageDecodeWorkers * 3
	paths := make([]string, total)
	for i := range paths {
		paths[i] = writeTestPNG(t, dir, fmt.Sprintf("%d.png", i), 4, 4)
	}

	old := decodePicture
	var inFlight, peak int32
	started := make(chan struct{}, total)
	release := make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	t.Cleanup(unblock)
	decodePicture = func(data []byte) (ui.ImageSource, error) {
		n := atomic.AddInt32(&inFlight, 1)
		for {
			p := atomic.LoadInt32(&peak)
			if n <= p || atomic.CompareAndSwapInt32(&peak, p, n) {
				break
			}
		}
		started <- struct{}{}
		<-release
		atomic.AddInt32(&inFlight, -1)
		return old(data)
	}
	t.Cleanup(func() { decodePicture = old })

	a := New("")
	posted := make(chan func(), total)
	a.post = func(fn func()) { posted <- fn }
	for _, path := range paths {
		a.startChatImageLoad(path, path, nil)
	}
	// Every path waits for a slot, so drawing it again must not queue it
	// a second time.
	if len(a.chatImageLoading) != total {
		t.Fatalf("loading = %d, want %d", len(a.chatImageLoading), total)
	}

	for i := 0; i < chatImageDecodeWorkers; i++ {
		select {
		case <-started:
		case <-time.After(5 * time.Second):
			t.Fatalf("only %d of %d decodes started", i, chatImageDecodeWorkers)
		}
	}
	select {
	case <-started:
		t.Fatalf("more than %d decodes ran at once", chatImageDecodeWorkers)
	case <-time.After(100 * time.Millisecond):
	}

	unblock()
	for i := 0; i < total; i++ {
		select {
		case fn := <-posted:
			fn()
		case <-time.After(5 * time.Second):
			t.Fatalf("only %d of %d decodes finished", i, total)
		}
	}
	if peak != chatImageDecodeWorkers {
		t.Fatalf("peak decodes = %d, want %d", peak, chatImageDecodeWorkers)
	}
	if len(a.chatImageLoading) != 0 {
		t.Fatalf("loading left = %d", len(a.chatImageLoading))
	}
	if len(a.chatImageCache) != total {
		t.Fatalf("cache entries = %d, want %d", len(a.chatImageCache), total)
	}
}

// A decoded picture stays as one element while the window keeps drawing
// frames. Housekeeping bumps the app's UI revision every frame, so a picture
// whose view follows the raw revision is torn down and made again each frame:
// it flickers. The element may only change when its own picture does.
func TestChatImagesStayStableAcrossFrames(t *testing.T) {
	dir := t.TempDir()
	toolPath := writeTestPNG(t, dir, "tool-shot.png", 40, 30)
	assistantPath := writeTestPNG(t, dir, "reply-shot.png", 64, 48)

	a := New("")
	a.projects = []Project{{ID: "p1", Path: dir}}
	a.chats[0].meta.ProjectID = "p1"
	a.chat = []ChatItem{
		toolItem("tool:1", "open "+toolPath+" now", true, true),
		{ID: "as:1", Kind: ChatAssistant, Text: "见 ![" + filepath.Base(assistantPath) + "](" + assistantPath + ")"},
	}

	posted := make(chan func(), 8)
	a.post = func(fn func()) { posted <- fn }
	tt := ui.NewTester(a.View, float32(1100), float32(720))
	tt.Frame()
	for {
		select {
		case fn := <-posted:
			fn()
			continue
		default:
		}
		break
	}
	tt.Frame()
	for _, label := range []string{"image " + assistantPath, "tool image " + toolPath} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("%s missing; labels: %q", label, tt.Texts())
		}
	}

	before := tt.Stats()
	for i := 0; i < 4; i++ {
		a.publishUI()
		tt.Frame()
	}
	if made := tt.Stats().Made - before.Made; made != 0 {
		t.Fatalf("stable pictures were rebuilt %d times across idle frames", made)
	}
}

// A turn can name more high-resolution screenshots than used to fit in the
// picture cache. Their thumbnails must decode small enough to stay cached:
// otherwise the oldest is evicted, rebuilt, and decoded again as the view
// asks for it, keeping the decoder and the GPU busy without end.
func TestChatImagesKeepBoundedThumbnailsCached(t *testing.T) {
	dir := t.TempDir()
	const count = 12
	var items []ChatItem
	for i := 0; i < count; i++ {
		path := writeTestPNG(t, dir, fmt.Sprintf("large-%d.png", i), 1600, 1200)
		items = append(items, toolItem(fmt.Sprintf("tool:%d", i), "open "+path+" now", true, true))
	}

	var decodes atomic.Int64
	oldDecode := decodePicture
	decodePicture = func(data []byte) (ui.ImageSource, error) {
		decodes.Add(1)
		return oldDecode(data)
	}
	t.Cleanup(func() { decodePicture = oldDecode })

	a := New("")
	a.cwd = dir
	a.chat = items
	posted := make(chan func(), 256)
	a.post = func(fn func()) { posted <- fn }
	tt := ui.NewTester(a.View, float32(1100), float32(720))
	drain := func(wait time.Duration) {
		for {
			select {
			case fn := <-posted:
				fn()
				continue
			case <-time.After(wait):
			}
			return
		}
	}
	tt.Frame()
	deadline := time.Now().Add(5 * time.Second)
	for len(a.chatImageCache) < count && time.Now().Before(deadline) {
		select {
		case fn := <-posted:
			fn()
		case <-time.After(5 * time.Millisecond):
			tt.Frame()
		}
	}
	if len(a.chatImageCache) != count {
		t.Fatalf("cache holds %d of %d pictures (%d bytes)", len(a.chatImageCache), count, a.chatImageBytes)
	}
	for _, entry := range a.chatImageCache {
		w, h := ui.ImageSize(entry.src)
		if w > chatImageMaxSide || h > chatImageMaxSide {
			t.Fatalf("cached thumbnail is %vx%v, want at most %d on its longer side", w, h, chatImageMaxSide)
		}
	}
	if a.chatImageBytes > chatImageCacheMaxBytes {
		t.Fatalf("cache bytes = %d, over budget %d", a.chatImageBytes, chatImageCacheMaxBytes)
	}

	before := decodes.Load()
	for i := 0; i < 30; i++ {
		time.Sleep(time.Millisecond)
		tt.Frame()
		drain(time.Millisecond)
	}
	if after := decodes.Load(); after != before {
		t.Fatalf("cached pictures were decoded again: %d -> %d decodes over idle frames", before, after)
	}
}
