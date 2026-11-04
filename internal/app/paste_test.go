package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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

// stubClipboardCommand replaces the platform helper runner for one test.
// Nothing is executed, so the person's pasteboard is never read.
func stubClipboardCommand(t *testing.T, fn func(context.Context, string, ...string) ([]byte, error)) {
	t.Helper()
	old := runClipboardCommand
	runClipboardCommand = fn
	t.Cleanup(func() { runClipboardCommand = old })
}

// pastePost installs the test seam background clipboard results come back
// through.
func pastePost(a *App) chan func() {
	posted := make(chan func(), 8)
	a.post = func(fn func()) { posted <- fn }
	return posted
}

// nextPost runs the next result a background clipboard read posted, or
// fails the test when none arrives.
func nextPost(t *testing.T, posted chan func()) {
	t.Helper()
	select {
	case fn := <-posted:
		fn()
	case <-time.After(3 * time.Second):
		t.Fatal("clipboard read never reported back")
	}
}

func TestPasteImageAddsChipAndTakesPaste(t *testing.T) {
	a := New("")
	c := activeChat(t, a)
	data := pngBytes(t)
	stubClipboardImage(t, data, nil)
	posted := pastePost(a)

	tt := ui.NewTester(a.View, 1100, 720)
	if !tt.Focused("message") {
		t.Fatalf("composer is not focused: %q", tt.Texts())
	}
	// Text on the clipboard must not also land in the draft.
	tt.SetClipboard("not text")
	tt.Command("paste")
	nextPost(t, posted)
	tt.Frame()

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
	posted := pastePost(a)

	tt := ui.NewTester(a.View, 1100, 720)
	tt.SetClipboard("not text")
	tt.Command("paste")
	nextPost(t, posted)
	tt.Frame()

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
	posted := pastePost(a)

	tt := ui.NewTester(a.View, 1100, 720)
	tt.Command("paste")
	nextPost(t, posted)
	tt.Frame()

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

// TestPasteFallsBackToOSAScript is the chain mygo could not finish: with no
// picture from mygo, the osascript helper writes the pasteboard's PNG to a
// temporary file, and that picture is attached after the UI thread takes
// the result. The file is gone by then.
func TestPasteFallsBackToOSAScript(t *testing.T) {
	a := New("")
	c := activeChat(t, a)
	stubClipboardImage(t, nil, nil)
	data := pngBytes(t)
	var tempDir string
	stubClipboardCommand(t, func(_ context.Context, name string, args ...string) ([]byte, error) {
		if name != "osascript" {
			t.Errorf("unexpected helper %q", name)
			return nil, errors.New("unexpected helper")
		}
		out := args[len(args)-1]
		tempDir = filepath.Dir(out)
		if strings.Contains(args[1], "PNGf") {
			return nil, os.WriteFile(out, data, 0o600)
		}
		return nil, os.WriteFile(out, append([]byte("TIFF"), data...), 0o600)
	})
	posted := pastePost(a)

	tt := ui.NewTester(a.View, 1100, 720)
	tt.SetClipboard("")
	tt.Command("paste")
	nextPost(t, posted)

	if len(a.draftImages) != 1 || len(c.images) != 1 {
		t.Fatalf("draft images %d, chat mirror %d", len(a.draftImages), len(c.images))
	}
	img := a.draftImages[0]
	if img.Name != "剪贴板图片" || img.MediaType != "image/png" ||
		len(img.Data) != len(data) || img.Source == nil {
		t.Fatalf("pasted image %+v", img)
	}
	if a.draft != "" || len(a.notices) != 0 {
		t.Fatalf("draft %q notices %+v", a.draft, a.notices)
	}
	if a.clipboardBusy {
		t.Fatal("clipboard read is still busy")
	}
	if tempDir == "" {
		t.Fatal("the helper never received a temporary file")
	}
	if _, err := os.Stat(tempDir); !os.IsNotExist(err) {
		t.Fatalf("temporary file %s survived the read", tempDir)
	}
}

// TestPasteFallbackAllFailLeavesTextPaste: a clipboard with text never
// waits on a helper, and a failed helper never turns into a toast.
func TestPasteFallbackAllFailLeavesTextPaste(t *testing.T) {
	a := New("")
	activeChat(t, a)
	stubClipboardImage(t, nil, nil)
	stubClipboardCommand(t, func(context.Context, string, ...string) ([]byte, error) {
		return nil, errors.New("no picture")
	})
	posted := pastePost(a)

	tt := ui.NewTester(a.View, 1100, 720)
	tt.SetClipboard("hello")
	tt.Command("paste")

	if a.draft != "hello" || len(a.draftImages) != 0 || len(a.notices) != 0 {
		t.Fatalf("draft %q images %d notices %+v", a.draft, len(a.draftImages), a.notices)
	}
	select {
	case <-posted:
		t.Fatal("a text paste waited on a clipboard helper")
	default:
	}
	if a.clipboardBusy {
		t.Fatal("clipboard read started for a text paste")
	}
}

// TestPasteFallbackNothingFoundIsSilent: an image-only paste whose readers
// all fail leaves the composer as it was and reports nothing.
func TestPasteFallbackNothingFoundIsSilent(t *testing.T) {
	a := New("")
	activeChat(t, a)
	stubClipboardImage(t, nil, nil)
	stubClipboardCommand(t, func(context.Context, string, ...string) ([]byte, error) {
		return nil, errors.New("no picture")
	})
	posted := pastePost(a)

	tt := ui.NewTester(a.View, 1100, 720)
	tt.SetClipboard("")
	tt.Command("paste")
	nextPost(t, posted)

	if a.draft != "" || len(a.draftImages) != 0 || len(a.notices) != 0 {
		t.Fatalf("draft %q images %d notices %+v", a.draft, len(a.draftImages), a.notices)
	}
	if a.clipboardBusy {
		t.Fatal("clipboard read is still busy")
	}
}

// TestPasteFallbackTimesOut: a helper that never answers is cut off at the
// deadline and the read still reports back.
func TestPasteFallbackTimesOut(t *testing.T) {
	oldTimeout := clipboardImageTimeout
	clipboardImageTimeout = 40 * time.Millisecond
	t.Cleanup(func() { clipboardImageTimeout = oldTimeout })

	a := New("")
	activeChat(t, a)
	stubClipboardImage(t, nil, nil)
	cutOff := make(chan struct{}, len(clipboardImageFallbacks))
	stubClipboardCommand(t, func(ctx context.Context, name string, args ...string) ([]byte, error) {
		select {
		case <-ctx.Done():
			cutOff <- struct{}{}
			return nil, ctx.Err()
		case <-time.After(2 * time.Second):
			return nil, errors.New("helper ignored its deadline")
		}
	})
	posted := pastePost(a)

	tt := ui.NewTester(a.View, 1100, 720)
	tt.SetClipboard("")
	start := time.Now()
	tt.Command("paste")
	nextPost(t, posted)

	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("fallbacks took %v past a %v deadline", elapsed, clipboardImageTimeout)
	}
	if len(cutOff) != len(clipboardImageFallbacks) {
		t.Fatalf("%d of %d helpers were cut off", len(cutOff), len(clipboardImageFallbacks))
	}
	if len(a.draftImages) != 0 || len(a.notices) != 0 || a.clipboardBusy {
		t.Fatalf("images %d notices %+v busy %v", len(a.draftImages), a.notices, a.clipboardBusy)
	}
}

// TestPasteImageButtonAttaches: the composer's button is the entry that
// does not need the input to have the keyboard.
func TestPasteImageButtonAttaches(t *testing.T) {
	a := New("")
	c := activeChat(t, a)
	a.orch = &fakeOrch{}
	data := pngBytes(t)
	stubClipboardImage(t, data, nil)
	posted := pastePost(a)

	tt := ui.NewTester(a.View, 1100, 720)
	if err := tt.Click("paste image"); err != nil {
		t.Fatalf("paste image button: %v", err)
	}
	nextPost(t, posted)
	tt.Frame()

	if len(a.draftImages) != 1 || len(c.images) != 1 {
		t.Fatalf("draft images %d, chat mirror %d", len(a.draftImages), len(c.images))
	}
	if a.draft != "" || len(a.notices) != 0 {
		t.Fatalf("draft %q notices %+v", a.draft, a.notices)
	}
	if !tt.HasText("attachment 1 剪贴板图片") {
		t.Fatalf("chip missing: %q", tt.Texts())
	}
}

// TestPasteImageButtonReportsEmptyClipboard: an explicit click says so when
// there is no picture, with a quiet notice rather than an error.
func TestPasteImageButtonReportsEmptyClipboard(t *testing.T) {
	a := New("")
	activeChat(t, a)
	a.orch = &fakeOrch{}
	stubClipboardImage(t, nil, nil)
	stubClipboardCommand(t, func(context.Context, string, ...string) ([]byte, error) {
		return nil, errors.New("no picture")
	})
	posted := pastePost(a)

	tt := ui.NewTester(a.View, 1100, 720)
	if err := tt.Click("paste image"); err != nil {
		t.Fatalf("paste image button: %v", err)
	}
	nextPost(t, posted)

	if len(a.draftImages) != 0 {
		t.Fatalf("images %+v", a.draftImages)
	}
	if len(a.notices) != 1 || a.notices[0].isErr || !strings.Contains(a.notices[0].text, "没有图片") {
		t.Fatalf("notices %+v", a.notices)
	}
}

// TestCmdVPastesTextWhenComposerFocused: the window shortcut must leave the
// key to a focused input, so plain text still pastes as it always did.
func TestCmdVPastesTextWhenComposerFocused(t *testing.T) {
	a := New("")
	activeChat(t, a)
	stubClipboardImage(t, nil, nil)
	stubClipboardCommand(t, func(context.Context, string, ...string) ([]byte, error) {
		return nil, errors.New("no picture")
	})
	posted := pastePost(a)

	tt := ui.NewTester(a.View, 1100, 720)
	if !tt.Focused("message") {
		t.Fatalf("composer is not focused: %q", tt.Texts())
	}
	tt.SetClipboard("hi there")
	tt.Key(ui.Cmd, ui.KeyV)

	if a.draft != "hi there" || len(a.draftImages) != 0 {
		t.Fatalf("draft %q images %d", a.draft, len(a.draftImages))
	}
	select {
	case <-posted:
		t.Fatal("the shortcut took a paste meant for the input")
	default:
	}
}

// TestClipboardShortcutAttachesImage: the same handler the window shortcut
// runs attaches a picture, for when no text input holds the keyboard.
func TestClipboardShortcutAttachesImage(t *testing.T) {
	a := New("")
	c := activeChat(t, a)
	stubClipboardImage(t, pngBytes(t), nil)
	posted := pastePost(a)

	a.pasteClipboardImageKey()
	nextPost(t, posted)

	if len(a.draftImages) != 1 || len(c.images) != 1 {
		t.Fatalf("draft images %d, chat mirror %d", len(a.draftImages), len(c.images))
	}
	if len(a.notices) != 0 {
		t.Fatalf("notices %+v", a.notices)
	}
}
