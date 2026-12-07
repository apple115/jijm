package app

import (
	"image/color"
	"testing"

	"jijm/internal/claude"

	"github.com/egoist/mygo/ui"
)

func round3Rect(t *testing.T, tt *ui.Tester, label string) ui.Rect {
	t.Helper()
	r, ok := tt.Find(label)
	if !ok || r.W <= 0 || r.H <= 0 {
		t.Fatalf("missing usable %q: %+v", label, r)
	}
	return r
}

func TestRound3EscapeFromMenusAndManagersKeepsDraft(t *testing.T) {
	t.Setenv("JIJM_SETTINGS", t.TempDir()+"/settings.json")
	a := New("")
	tt := ui.NewTester(a.View, float32(1400), float32(800))
	chat := a.active()
	fake := &fakeOrch{turns: make(chan string, 1)}
	chat.orch = fake
	chat.modelsLoaded, chat.commandsLoaded = true, true
	chat.models = []claude.ModelInfo{{Value: "default", DisplayName: "Default"}}
	chat.commands = []claude.SlashCommand{{Name: "review", Description: "Review changes"}}
	a.mirrorActive(chat)
	a.draft = "/rev"
	a.draftImages = []ChatImage{previewChatImage(t, "kept.png", color.RGBA{R: 80, G: 80, B: 80, A: 255})}
	chat.images = a.draftImages
	before := len(chat.items)
	tt.Frame()
	if err := tt.Click("message"); err != nil {
		t.Fatal(err)
	}
	requireComposerPopup(t, tt, "slash palette", true)
	tt.Key(0, ui.KeyEscape)
	requireComposerPopup(t, tt, "slash palette", false)
	if !tt.Focused("message") || a.draft != "/rev" {
		t.Fatal("slash Escape changed draft or keyboard focus")
	}
	a.draft = "Draft with attachment"
	tt.Frame()
	if err := tt.Click("message"); err != nil {
		t.Fatal(err)
	}
	if !tt.Focused("message") || a.draft != "Draft with attachment" || len(a.draftImages) != 1 || a.draftImages[0].Name != "kept.png" || len(chat.items) != before || len(fake.turns) != 0 {
		t.Fatalf("composer lost draft/attachment or sent a turn: draft=%q images=%d turns=%d", a.draft, len(a.draftImages), len(fake.turns))
	}
}
