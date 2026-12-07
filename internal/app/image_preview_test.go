package app

import (
	"os"
	"testing"

	"github.com/egoist/mygo/ui"
)

// previewTester builds a chat with one decoded assistant picture already
// in the cache. It returns the tester and the picture's path.
func previewTester(t *testing.T) (*App, *ui.Tester, string) {
	t.Helper()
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
	return a, tt, path
}

// TestClickingAChatPictureOpensThePreview is the entry point: the cached
// picture is shown over the chat from its decoded source alone. The file
// is removed before the preview frame to prove no read or decode happens
// on the way in.
func TestClickingAChatPictureOpensThePreview(t *testing.T) {
	a, tt, path := previewTester(t)

	if err := tt.Click("image " + path); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	if !a.imagePreview.open || a.imagePreview.src == nil {
		t.Fatalf("preview did not open: %+v", a.imagePreview)
	}
	if _, ok := tt.Find("image preview " + path); !ok {
		t.Fatalf("preview missing; labels: %q", tt.Texts())
	}
}

// TestClickingASentPictureOpensThePreview covers the person's own bubble,
// whose Source was decoded when the picture entered the draft.
func TestClickingASentPictureOpensThePreview(t *testing.T) {
	a := New("")
	activeChat(t, a)
	src := decodeTestSource(t)
	a.appendUserFor(a.active(), "look", []ChatImage{{
		Name:      "shot.png",
		MediaType: "image/png",
		Data:      pngBytes(t),
		Source:    src,
	}})

	tt := ui.NewTester(a.View, float32(1100), float32(720))
	tt.Frame()
	if err := tt.Click("image shot.png"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	if !a.imagePreview.open || a.imagePreview.src != src {
		t.Fatalf("preview = %+v, want the bubble's source", a.imagePreview)
	}
	if _, ok := tt.Find("image preview shot.png"); !ok {
		t.Fatalf("preview missing; labels: %q", tt.Texts())
	}
}

// TestPreviewEscapeClosesAndKeepsTheDraft types into the composer, opens
// the preview over it, and presses Esc: the draft survives and the
// composer takes the keyboard again once the dialog is gone.
func TestPreviewEscapeClosesAndKeepsTheDraft(t *testing.T) {
	a := New("")
	c := activeChat(t, a)
	a.draft = "keep this"
	c.draft = "keep this"

	tt := ui.NewTester(a.View, float32(1100), float32(720))
	tt.Frame()
	a.openImagePreview(decodeTestSource(t), "image preview shot.png")
	tt.Frame()
	if !a.imagePreview.open {
		t.Fatal("preview did not open")
	}
	if tt.Focused("message") {
		t.Fatal("the composer kept the keyboard under the preview")
	}
	tt.Type("nope")
	if a.draft != "keep this" {
		t.Fatalf("typing under the preview reached the composer: %q", a.draft)
	}

	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	if a.imagePreview.open {
		t.Fatal("Escape did not close the preview")
	}
	if a.draft != "keep this" || c.draft != "keep this" {
		t.Fatalf("Escape touched the draft: app=%q chat=%q", a.draft, c.draft)
	}
	if tt.Focused("image preview shot.png") {
		t.Fatal("the keyboard stayed on the hidden preview")
	}

	tt.Click("message")
	tt.Type(" more")
	if a.draft != "keep this more" {
		t.Fatalf("the chat did not take input after closing: draft=%q", a.draft)
	}
}

// TestClickingThePreviewCloseButton covers the pointer's ways out: the
// independent close button and the dim margin beside the image viewport.
func TestClickingThePreviewCloseButton(t *testing.T) {
	a, tt, path := previewTester(t)
	if err := tt.Click("image " + path); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.imagePreview.open {
		t.Fatal("preview did not open")
	}

	if err := tt.Click("close image preview"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.imagePreview.open {
		t.Fatal("the preview close button did not close it")
	}

	// The dim margin beside the picture closes it too.
	if err := tt.Click("image " + path); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.imagePreview.open {
		t.Fatal("preview did not reopen")
	}
	tt.ClickAt(ui.Point{X: 5, Y: 5})
	tt.Frame()
	if a.imagePreview.open {
		t.Fatal("a click beside the picture did not close it")
	}
}

// TestPlaceholderPictureDoesNotOpenThePreview keeps pictures with no
// decoded source inert: a replayed image is a glyph, not a button.
func TestPlaceholderPictureDoesNotOpenThePreview(t *testing.T) {
	a := New("")
	activeChat(t, a)
	a.chat = []ChatItem{{
		ID:     "u:1",
		Kind:   ChatUser,
		Text:   "old picture",
		Images: []ChatImage{{Name: "replay.png"}},
	}}

	tt := ui.NewTester(a.View, float32(1100), float32(720))
	tt.Frame()
	if _, ok := tt.Find("image"); !ok {
		t.Fatalf("placeholder glyph missing; labels: %q", tt.Texts())
	}
	if err := tt.Click("image"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.imagePreview.open {
		t.Fatal("a picture with no source opened the preview")
	}

	a.openImagePreview(nil, "image preview nil.png")
	if a.imagePreview.open {
		t.Fatal("a nil source opened the preview directly")
	}
}

// draftChipTester puts one decoded picture in the composer and returns
// the tester and that picture's source.
func draftChipTester(t *testing.T) (*App, *ui.Tester, ui.ImageSource) {
	t.Helper()
	a := New("")
	c := activeChat(t, a)
	a.draft = "keep this"
	c.draft = "keep this"
	src := decodeTestSource(t)
	a.draftImages = []ChatImage{{
		Name:      "shot.png",
		MediaType: "image/png",
		Data:      pngBytes(t),
		Source:    src,
	}}
	c.images = a.draftImages

	tt := ui.NewTester(a.View, float32(1100), float32(720))
	tt.Frame()
	if _, ok := tt.Find("attachment 1 shot.png"); !ok {
		t.Fatalf("draft chip missing; labels: %q", tt.Texts())
	}
	return a, tt, src
}

// TestDraftChipOpensThePreview covers the composer's attachment: the
// picture the person is about to send enlarges too, from its decoded
// source.
func TestDraftChipOpensThePreview(t *testing.T) {
	a, tt, src := draftChipTester(t)
	if err := tt.Click("attachment 1 shot.png"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	if !a.imagePreview.open || a.imagePreview.src != src {
		t.Fatalf("preview = %+v, want the chip's source", a.imagePreview)
	}
	if _, ok := tt.Find("image preview shot.png"); !ok {
		t.Fatalf("preview missing; labels: %q", tt.Texts())
	}
}

// TestDraftChipRemoveStillRemoves keeps the X its own action: it drops the
// attachment and does not enlarge anything.
func TestDraftChipRemoveStillRemoves(t *testing.T) {
	a, tt, _ := draftChipTester(t)
	if err := tt.Click("remove image attachment 1 shot.png"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	if len(a.draftImages) != 0 || len(a.active().images) != 0 {
		t.Fatalf("chip not removed: %+v", a.draftImages)
	}
	if a.imagePreview.open {
		t.Fatal("the remove button opened the preview")
	}
}

// TestDraftPreviewClosesWithoutTouchingTheDraft presses Escape and then the
// close button: each closes it, and the composer keeps its text
// and attachment.
func TestDraftPreviewClosesWithoutTouchingTheDraft(t *testing.T) {
	a, tt, _ := draftChipTester(t)

	if err := tt.Click("attachment 1 shot.png"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.imagePreview.open {
		t.Fatal("Escape did not close the preview")
	}

	if err := tt.Click("attachment 1 shot.png"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("close image preview"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.imagePreview.open {
		t.Fatal("a click did not close the preview")
	}

	if len(a.draftImages) != 1 || a.draftImages[0].Source == nil {
		t.Fatalf("the draft lost its attachment: %+v", a.draftImages)
	}
	if a.draft != "keep this" || a.active().draft != "keep this" {
		t.Fatalf("the preview touched the draft: app=%q chat=%q", a.draft, a.active().draft)
	}
}

// TestNilSourceDraftChipDoesNotOpen keeps a replay or placeholder chip
// inert.
func TestNilSourceDraftChipDoesNotOpen(t *testing.T) {
	a := New("")
	c := activeChat(t, a)
	a.draftImages = []ChatImage{{Name: "replay.png"}}
	c.images = a.draftImages

	tt := ui.NewTester(a.View, float32(1100), float32(720))
	tt.Frame()
	if _, ok := tt.Find("attachment 1 replay.png"); !ok {
		t.Fatalf("chip missing; labels: %q", tt.Texts())
	}
	if err := tt.Click("attachment 1 replay.png"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.imagePreview.open {
		t.Fatal("a chip with no source opened the preview")
	}
}

// TestPreviewOpenAndCloseKeepTheRowLayout checks that the overlay is not
// part of the row: the thumbnail returns to the same place after a click
// opens the preview and Escape closes it.
func TestPreviewOpenAndCloseKeepTheRowLayout(t *testing.T) {
	_, tt, path := previewTester(t)

	before, ok := tt.Find("image " + path)
	if !ok {
		t.Fatalf("thumbnail missing; labels: %q", tt.Texts())
	}
	if err := tt.Click("image " + path); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	after, ok := tt.Find("image " + path)
	if !ok {
		t.Fatalf("thumbnail missing after closing; labels: %q", tt.Texts())
	}
	if before != after {
		t.Fatalf("row layout moved: before=%+v after=%+v", before, after)
	}
}
