package app

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"jijm/internal/claude"
	"jijm/internal/transcript"
)

// pngBytes returns a small valid PNG so selection, decoding and rendering
// exercise the real path.
func pngBytes(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 3))
	img.Set(1, 1, color.RGBA{R: 255, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func writeImage(t *testing.T, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func activeChat(t *testing.T, a *App) *chatState {
	t.Helper()
	c := newChatState("chat 1", "")
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	a.loadActiveMirror(c)
	return c
}

func TestAddImagePathsLoadsAndRendersChips(t *testing.T) {
	a := New("")
	c := activeChat(t, a)
	path := writeImage(t, "shot.png", pngBytes(t))

	a.addImagePaths([]string{path})

	if len(a.draftImages) != 1 {
		t.Fatalf("draft images %+v", a.draftImages)
	}
	img := a.draftImages[0]
	if img.Name != "shot.png" || img.MediaType != "image/png" || img.Source == nil {
		t.Fatalf("loaded %+v", img)
	}
	if len(c.images) != 1 {
		t.Fatalf("chat mirror %+v", c.images)
	}

	tt := ui.NewTester(a.View, 1100, 720)
	if !tt.HasText("remove image attachment 1 shot.png") {
		t.Fatalf("chip delete button missing: %q", tt.Texts())
	}
	if err := tt.Click("remove image attachment 1 shot.png"); err != nil {
		t.Fatal(err)
	}
	if len(a.draftImages) != 0 || len(c.images) != 0 {
		t.Fatalf("chip not removed: %+v %+v", a.draftImages, c.images)
	}
}

func TestPickedPhotoStoresNormalizedAttachment(t *testing.T) {
	source := image.NewRGBA(image.Rect(0, 0, 2000, 800))
	draw.Draw(source, source.Bounds(), image.White, image.Point{}, draw.Src)
	draw.Draw(source, image.Rect(0, 0, 600, 400), &image.Uniform{C: color.RGBA{R: 255, A: 255}}, image.Point{}, draw.Src)
	var original bytes.Buffer
	if err := jpeg.Encode(&original, source, nil); err != nil {
		t.Fatal(err)
	}
	// An EXIF IFD with orientation 6 and extra private metadata bytes.
	exif := []byte("Exif\x00\x00II\x2a\x00\x08\x00\x00\x00\x01\x00\x12\x01\x03\x00\x01\x00\x00\x00\x06\x00\x00\x00\x00\x00\x00\x00private camera metadata")
	raw := append([]byte{0xff, 0xd8, 0xff, 0xe1, 0, byte(len(exif) + 2)}, exif...)
	raw = append(raw, original.Bytes()[2:]...)

	a := New("")
	c := activeChat(t, a)
	a.localDocs = mustOpenLocalDocs(t, t.TempDir())
	a.addImagePaths([]string{writeImage(t, "photo.jpg", raw)})
	if len(a.draftImages) != 1 {
		t.Fatalf("draft images = %d, notices = %+v", len(a.draftImages), a.notices)
	}
	attachment := a.draftImages[0]
	a.appendUserFor(c, "photo", a.draftImages)
	items, err := a.localDocs.LoadChatItems(c.meta.ID)
	if err != nil || len(items) != 1 || len(items[0].Images) != 1 {
		t.Fatalf("stored items = %d, err = %v", len(items), err)
	}
	stored, missing, err := readChatBlobBytes(a.localDocs, items[0].Images[0].BlobID)
	if err != nil || missing || !bytes.Equal(stored, attachment.Data) {
		t.Fatalf("stored blob differs from attachment: missing = %t, err = %v", missing, err)
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(stored))
	if err != nil || format != "jpeg" || cfg.Width != 627 || cfg.Height != 1568 {
		t.Fatalf("stored photo = %dx%d %s, err = %v", cfg.Width, cfg.Height, format, err)
	}
	if bytes.Contains(stored, []byte("Exif\x00\x00")) {
		t.Fatal("stored photo still contains the original EXIF segment")
	}
	photo, err := jpeg.Decode(bytes.NewReader(stored))
	if err != nil {
		t.Fatal(err)
	}
	if red, green, blue, _ := photo.At(500, 100).RGBA(); red < 0xe000 || green > 0x2000 || blue > 0x2000 {
		t.Fatal("red top-left source patch did not rotate into the top-right corner")
	}
	if w, h := ui.ImageSize(chatImageSourceOf(&attachment)); w != 627 || h != 1568 {
		t.Fatalf("preview = %vx%v", w, h)
	}
}

func TestClipboardAttachmentScalesAndPreservesTransparency(t *testing.T) {
	source := image.NewNRGBA(image.Rect(0, 0, 3200, 800))
	source.SetNRGBA(0, 0, color.NRGBA{R: 255, A: 128})
	var raw bytes.Buffer
	if err := png.Encode(&raw, source); err != nil {
		t.Fatal(err)
	}
	res, supported := decodeClipboardImage(raw.Bytes())
	if !supported || res.err != nil || res.mime != "image/png" {
		t.Fatalf("clipboard image supported = %t, MIME = %s, err = %v", supported, res.mime, res.err)
	}
	decoded, err := png.Decode(bytes.NewReader(res.data))
	if err != nil {
		t.Fatal(err)
	}
	if got := decoded.Bounds().Size(); got != image.Pt(1568, 392) {
		t.Fatalf("clipboard image size = %v", got)
	}
	if _, _, _, alpha := decoded.At(100, 100).RGBA(); alpha != 0 {
		t.Fatalf("clipboard image background alpha = %d", alpha)
	}
}

// TestPickedImagesStayWithTheChatThatOpenedTheDialog is the audit case:
// the picker used to install its answer into whichever chat was active
// when the dialog closed, so a switch while choosing attached the pictures
// to the wrong conversation.
func TestPickedImagesStayWithTheChatThatOpenedTheDialog(t *testing.T) {
	old := pickImagePaths
	t.Cleanup(func() { pickImagePaths = old })
	path := writeImage(t, "shot.png", pngBytes(t))
	pickImagePaths = func(*mygo.Window) ([]string, error) {
		return []string{path}, nil
	}

	a := New("")
	first := newChatState("first", "")
	second := newChatState("second", "")
	a.chats = []*chatState{first, second}
	a.loadActiveMirror(first)
	posted := make(chan func(), 8)
	a.post = func(fn func()) { posted <- fn }

	a.pickImagesFor(first.meta.ID, nil)
	var install func()
	select {
	case install = <-posted:
	case <-time.After(2 * time.Second):
		t.Fatal("the picked file was never decoded")
	}

	// The person moves to another chat before the answer lands.
	a.loadActiveMirror(second)
	install()

	if len(a.draftImages) != 0 || len(second.images) != 0 || len(first.images) != 0 {
		t.Fatalf("a picked picture landed after a chat switch: draft=%d first=%d second=%d",
			len(a.draftImages), len(first.images), len(second.images))
	}
	if len(a.notices) != 1 || !strings.Contains(a.notices[0].text, "已切换会话") {
		t.Fatalf("notices = %+v", a.notices)
	}

	// The same answer is installed when the chat stayed the one that asked.
	a.notices = nil
	a.loadActiveMirror(first)
	a.installPickedImages(first.meta.ID, []imageLoad{{
		name: "shot.png",
		mime: "image/png",
		data: pngBytes(t),
		src:  decodeTestSource(t),
	}})
	if len(a.draftImages) != 1 || len(first.images) != 1 {
		t.Fatalf("the answer was not installed in its chat: draft=%d first=%d",
			len(a.draftImages), len(first.images))
	}
	if len(a.notices) != 0 {
		t.Fatalf("a matching chat produced notices: %+v", a.notices)
	}
}

// decodeTestSource returns a decoded picture the way the dialog's reads do.
func decodeTestSource(t *testing.T) ui.ImageSource {
	t.Helper()
	src, err := decodePicture(pngBytes(t))
	if err != nil {
		t.Fatal(err)
	}
	return src
}

func TestAddImagePathsRejectsUnsupportedAndOversize(t *testing.T) {
	a := New("")
	activeChat(t, a)

	text := writeImage(t, "notes.txt", []byte("hello"))
	a.addImagePaths([]string{text})
	if len(a.draftImages) != 0 {
		t.Fatalf("accepted a text file: %+v", a.draftImages)
	}
	if len(a.notices) != 1 || !a.notices[0].isErr || !strings.Contains(a.notices[0].text, "只支持") {
		t.Fatalf("notices %+v", a.notices)
	}
	a.notices = nil

	big := writeImage(t, "big.png", make([]byte, maxImageBytes+1))
	a.addImagePaths([]string{big})
	if len(a.draftImages) != 0 {
		t.Fatalf("accepted an oversize image: %+v", a.draftImages)
	}
	if len(a.notices) != 1 || !strings.Contains(a.notices[0].text, "5 MB") {
		t.Fatalf("notices %+v", a.notices)
	}
}

func TestAddDraftImagesEnforcesTotalLimit(t *testing.T) {
	a := New("")
	activeChat(t, a)

	// 4 MB + 4 MB fit; the third 4 MB would exceed 10 MB.
	a.addDraftImages([]ChatImage{
		{Name: "a.png", MediaType: "image/png", Data: make([]byte, 4<<20)},
		{Name: "b.png", MediaType: "image/png", Data: make([]byte, 4<<20)},
		{Name: "c.png", MediaType: "image/png", Data: make([]byte, 4<<20)},
	})
	if len(a.draftImages) != 2 {
		t.Fatalf("draft images %d", len(a.draftImages))
	}
	if len(a.notices) != 1 || !strings.Contains(a.notices[0].text, "10 MB") {
		t.Fatalf("notices %+v", a.notices)
	}

	a.notices = nil
	a.addDraftImages([]ChatImage{
		{Name: "huge.png", MediaType: "image/png", Data: make([]byte, maxImageBytes+1)},
	})
	if len(a.draftImages) != 2 || len(a.notices) != 1 ||
		!strings.Contains(a.notices[0].text, "5 MB") {
		t.Fatalf("draft %d notices %+v", len(a.draftImages), a.notices)
	}
}

func TestSendImageOnly(t *testing.T) {
	a := New("")
	c := activeChat(t, a)
	orch := &fakeOrch{images: make(chan []claude.Image, 1)}
	c.orch = orch
	a.orch = orch

	a.draftImages = []ChatImage{{
		Name:      "shot.png",
		MediaType: "image/png",
		Data:      pngBytes(t),
	}}

	a.send("")

	if len(a.chat) != 1 {
		t.Fatalf("chat %+v", a.chat)
	}
	item := a.chat[0]
	if item.Kind != ChatUser || item.Text != "" || len(item.Images) != 1 {
		t.Fatalf("item %+v", item)
	}
	if len(a.draftImages) != 0 || len(c.images) != 0 {
		t.Fatalf("composer not cleared: %+v %+v", a.draftImages, c.images)
	}
	select {
	case got := <-orch.images:
		if len(got) != 1 || got[0].MediaType != "image/png" || len(got[0].Data) == 0 {
			t.Fatalf("turn images %+v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("an image-only turn was never sent")
	}
}

func TestSendTextWithImageKeepsBoth(t *testing.T) {
	a := New("")
	c := activeChat(t, a)
	orch := &fakeOrch{turns: make(chan string, 1), images: make(chan []claude.Image, 1)}
	c.orch = orch
	a.orch = orch
	a.draftImages = []ChatImage{{Name: "shot.png", MediaType: "image/png", Data: []byte("png")}}

	a.send("  what is this?  ")

	if len(a.chat) != 1 || a.chat[0].Text != "what is this?" || len(a.chat[0].Images) != 1 {
		t.Fatalf("chat %+v", a.chat)
	}
	select {
	case got := <-orch.turns:
		if got != "what is this?" {
			t.Fatalf("turn %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("text was never sent")
	}
	select {
	case got := <-orch.images:
		if len(got) != 1 {
			t.Fatalf("turn images %+v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("image was never sent")
	}
}

func TestImageOnlyTurnQueuesWhileSidecarStarts(t *testing.T) {
	a := New("")
	a.runCtx = context.Background()
	c := activeChat(t, a)
	// The sidecar is already starting; startChatOrchestrator leaves this
	// send in pending instead of spawning a second one.
	c.orchStarting = true
	a.draftImages = []ChatImage{{Name: "shot.png", MediaType: "image/png", Data: []byte("png")}}

	a.send("")

	if len(c.pending) != 1 || c.pending[0].text != "" || len(c.pending[0].images) != 1 {
		t.Fatalf("pending %+v", c.pending)
	}
	if len(c.items) != 1 || len(c.items[0].Images) != 1 {
		t.Fatalf("items %+v", c.items)
	}
}

func TestHistoryImagesBecomePlaceholders(t *testing.T) {
	items := historyItems([]transcript.Item{
		{UUID: "u1", Role: "user", Images: 1},
		{UUID: "u1", Role: "user", Text: "look"},
	})
	// The image and the text belong to one message, so they share a bubble.
	if len(items) != 1 {
		t.Fatalf("items %+v", items)
	}
	item := items[0]
	if item.Kind != ChatUser || item.Text != "look" || len(item.Images) != 1 {
		t.Fatalf("user item %+v", item)
	}
	img := item.Images[0]
	if !img.Placeholder || len(img.Data) != 0 {
		t.Fatalf("replayed image kept data: %+v", img)
	}
}

func TestHistoryImageBlocksShareOneBubble(t *testing.T) {
	// Text first, then two image blocks: one bubble with both pictures.
	items := historyItems([]transcript.Item{
		{UUID: "u1", Role: "user", Text: "look"},
		{UUID: "u1", Role: "user", Images: 1},
		{UUID: "u1", Role: "user", Images: 1},
	})
	if len(items) != 1 || items[0].Text != "look" || len(items[0].Images) != 2 {
		t.Fatalf("text and images should share a bubble: %+v", items)
	}

	// Images only: a single image bubble, not one per block.
	items = historyItems([]transcript.Item{
		{UUID: "u2", Role: "user", Images: 1},
		{UUID: "u2", Role: "user", Images: 1},
	})
	if len(items) != 1 || items[0].Text != "" || len(items[0].Images) != 2 {
		t.Fatalf("image-only message should be one bubble: %+v", items)
	}

	// A different message still gets its own bubble.
	items = historyItems([]transcript.Item{
		{UUID: "u1", Role: "user", Images: 1},
		{UUID: "u2", Role: "user", Text: "next"},
	})
	if len(items) != 2 {
		t.Fatalf("messages were merged across UUIDs: %+v", items)
	}
}

func TestHistoryUnfinishedToolIsUnknown(t *testing.T) {
	items := historyItems([]transcript.Item{
		{UUID: "a1", Role: "assistant", ToolName: "Bash", ToolInput: `{"command":"ls"}`},
	})
	if len(items) != 1 || !items[0].ToolUnknown || items[0].ToolDone {
		t.Fatalf("unanswered call %+v", items)
	}
	running, failed, unknown := toolGroupStatus(append(items, items[0]))
	if running || failed || !unknown {
		t.Fatalf("replay status running=%v failed=%v unknown=%v", running, failed, unknown)
	}
}

func TestMessageImageSizeCapsWithoutEnlarging(t *testing.T) {
	tests := []struct {
		w, h, wantW, wantH float32
	}{
		{64, 64, 64, 64},
		{48, 96, 48, 96},
		{1200, 800, 240, 160},
		{300, 900, 60, 180},
		{240, 180, 240, 180},
		{241, 10, 240, 10},
		{0, 0, 0, 0},
	}
	for _, tc := range tests {
		gotW, gotH := messageImageSize(tc.w, tc.h)
		if math.Abs(float64(gotW-tc.wantW)) > 0.1 || math.Abs(float64(gotH-tc.wantH)) > 0.1 {
			t.Errorf("%gx%g = %gx%g, want %gx%g",
				tc.w, tc.h, gotW, gotH, tc.wantW, tc.wantH)
		}
	}
}

// TestRenderUserMessageWithImages draws a sent message's thumbnails headless.
// The view only reads Source: attachment entry points decode, and a message
// image without one shows the placeholder icon.
func TestRenderUserMessageWithImages(t *testing.T) {
	a := New("")
	activeChat(t, a)
	data := pngBytes(t)
	a.appendUserFor(a.active(), "what is this?", []ChatImage{{
		Name:      "shot.png",
		MediaType: "image/png",
		Data:      data,
	}})

	tt := ui.NewTester(a.View, 1100, 720)
	if !tt.HasText("what is this?") {
		t.Fatalf("text missing: %q", tt.Texts())
	}
	if a.chat[0].Images[0].Source != nil {
		t.Fatal("the view decoded and wrote Source")
	}

	// An attachment that entered through the file picker is decoded by
	// then, so the view draws the real picture.
	a.addImagePaths([]string{writeImage(t, "decoded.png", data)})
	if len(a.draftImages) != 1 || a.draftImages[0].Source == nil {
		t.Fatalf("the file entry point did not decode: %+v", a.draftImages)
	}
	tt.Frame()
	if !tt.HasText("remove image attachment 1 decoded.png") {
		t.Fatalf("decoded chip missing: %q", tt.Texts())
	}
}

// TestMessageImageSourceIsReadOnlyUnderConcurrentSend is the -race shape of
// the sending path: the send goroutine copies the same ChatImage while the
// UI thread draws it. Source must never be written by the view.
func TestMessageImageSourceIsReadOnlyUnderConcurrentSend(t *testing.T) {
	a := New("")
	activeChat(t, a)
	a.appendUserFor(a.active(), "look", []ChatImage{{
		Name:      "shot.png",
		MediaType: "image/png",
		Data:      pngBytes(t),
	}})
	images := a.chat[0].Images

	var wg sync.WaitGroup
	stop := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
				_ = claudeImages(images)
			}
		}
	}()

	tt := ui.NewTester(a.View, 1100, 720)
	for i := 0; i < 5; i++ {
		tt.Frame()
	}
	close(stop)
	wg.Wait()

	if images[0].Source != nil {
		t.Fatal("the view decoded and wrote Source while a send copied it")
	}
}
