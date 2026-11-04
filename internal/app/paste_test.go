package app

import (
	"errors"
	"testing"

	"github.com/egoist/mygo/ui"
)

// stubClipboardImage replaces the pasteboard reader for one test, so the
// paste path runs without mygo's app or the person's clipboard.
func stubClipboardImage(t *testing.T, data []byte, err error) {
	t.Helper()
	old := readClipboardImage
	readClipboardImage = func() ([]byte, error) { return data, err }
	t.Cleanup(func() { readClipboardImage = old })
}

func TestPasteImageAddsChipAndTakesPaste(t *testing.T) {
	a := New("")
	c := activeChat(t, a)
	data := pngBytes(t)
	stubClipboardImage(t, data, nil)

	tt := ui.NewTester(a.View, 1100, 720)
	if !tt.Focused("message") {
		t.Fatalf("composer is not focused: %q", tt.Texts())
	}
	// Text on the clipboard must not also land in the draft.
	tt.SetClipboard("not text")
	tt.Command("paste")

	if len(a.draftImages) != 1 || len(c.images) != 1 {
		t.Fatalf("draft images %d, chat mirror %d", len(a.draftImages), len(c.images))
	}
	img := a.draftImages[0]
	if img.Name != "剪贴板图片" || img.MediaType != "image/png" ||
		len(img.Data) != len(data) || img.Source == nil {
		t.Fatalf("pasted image %+v", img)
	}
	if a.draft != "" {
		t.Fatalf("pasted text leaked into the draft: %q", a.draft)
	}
	if len(a.notices) != 0 {
		t.Fatalf("unexpected notices %+v", a.notices)
	}
	if !tt.HasText("remove image attachment 1 剪贴板图片") {
		t.Fatalf("chip missing: %q", tt.Texts())
	}
}

func TestPasteWithoutImageLeavesTextPaste(t *testing.T) {
	a := New("")
	activeChat(t, a)
	stubClipboardImage(t, nil, nil)

	tt := ui.NewTester(a.View, 1100, 720)
	tt.SetClipboard("hello")
	tt.Command("paste")

	if a.draft != "hello" || len(a.draftImages) != 0 || len(a.notices) != 0 {
		t.Fatalf("draft %q images %d notices %+v", a.draft, len(a.draftImages), a.notices)
	}
}

func TestPasteRejectsOversizeImage(t *testing.T) {
	a := New("")
	activeChat(t, a)
	data := append(pngBytes(t), make([]byte, maxImageBytes)...)
	stubClipboardImage(t, data, nil)

	tt := ui.NewTester(a.View, 1100, 720)
	tt.SetClipboard("not text")
	tt.Command("paste")

	if len(a.draftImages) != 0 {
		t.Fatalf("accepted an oversize image: %+v", a.draftImages)
	}
	if a.draft != "" {
		t.Fatalf("rejected image fell back to text: %q", a.draft)
	}
	if !tt.HasText("5 MB") {
		t.Fatalf("no oversize toast: %q", tt.Texts())
	}
}

func TestPasteRejectsOverTotalLimit(t *testing.T) {
	a := New("")
	activeChat(t, a)
	a.draftImages = []ChatImage{{
		Name: "existing.png", MediaType: "image/png",
		Data: make([]byte, maxImagesBytes-1<<20),
	}}
	data := append(pngBytes(t), make([]byte, 2<<20)...)
	stubClipboardImage(t, data, nil)

	tt := ui.NewTester(a.View, 1100, 720)
	tt.Command("paste")

	if len(a.draftImages) != 1 {
		t.Fatalf("added past the total limit: %d", len(a.draftImages))
	}
	if !tt.HasText("10 MB") {
		t.Fatalf("no total-limit toast: %q", tt.Texts())
	}
}

func TestPasteClipboardErrorIsSilent(t *testing.T) {
	a := New("")
	activeChat(t, a)
	stubClipboardImage(t, nil, errors.New("permission denied"))

	tt := ui.NewTester(a.View, 1100, 720)
	tt.SetClipboard("still types")
	tt.Command("paste")

	if a.draft != "still types" || len(a.draftImages) != 0 {
		t.Fatalf("draft %q images %d", a.draft, len(a.draftImages))
	}
	if len(a.notices) != 0 {
		t.Fatalf("a clipboard error was reported: %+v", a.notices)
	}
}

func TestPasteNonImageContentLeavesTextPaste(t *testing.T) {
	a := New("")
	activeChat(t, a)
	stubClipboardImage(t, []byte("plain text on the pasteboard"), nil)

	tt := ui.NewTester(a.View, 1100, 720)
	tt.SetClipboard("typed")
	tt.Command("paste")

	if a.draft != "typed" || len(a.draftImages) != 0 || len(a.notices) != 0 {
		t.Fatalf("draft %q images %d notices %+v", a.draft, len(a.draftImages), a.notices)
	}
}
