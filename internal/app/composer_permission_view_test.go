package app

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/claude"
)

func TestComposerPermissionChipShowsSelectedMode(t *testing.T) {
	_, chat, tt := composerFixture(t)
	chat.meta.Mode = "plan"
	tt.Frame()
	composer, ok := tt.Find("composer")
	if !ok || composer.W <= 0 {
		t.Fatalf("composer missing: %+v", composer)
	}
	chip, ok := tt.Find("chat permission")
	if !ok || chip.W <= 0 || chip.X < composer.X || chip.X+chip.W > composer.X+composer.W ||
		chip.Y < composer.Y || chip.Y+chip.H > composer.Y+composer.H {
		t.Fatalf("permission chip missing or outside composer: %+v composer=%+v", chip, composer)
	}
	if !tt.HasText(permissionModeName(chat.meta.Mode)) {
		t.Fatalf("permission label %q missing: %q", permissionModeName(chat.meta.Mode), tt.Texts())
	}
}

func TestComposerPermissionPaletteListsEveryModeWithDescription(t *testing.T) {
	_, chat, tt := composerFixture(t)
	chat.meta.Mode = "plan"
	tt.Frame()
	if err := tt.Click("chat permission"); err != nil {
		t.Fatal(err)
	}
	requireComposerPopup(t, tt, "permission palette", true)
	for _, value := range permissionModeChoices {
		if _, ok := tt.Find("chat permission " + value); !ok {
			t.Fatalf("permission choice %q missing: %q", value, tt.Texts())
		}
		if !tt.HasText(permissionModeName(value)) {
			t.Fatalf("permission name %q missing: %q", permissionModeName(value), tt.Texts())
		}
	}
	row, ok := tt.Find("chat permission plan")
	if !ok {
		t.Fatalf("plan row missing: %q", tt.Texts())
	}
	tt.Move(row.X+row.W/2, row.Y+row.H/2)
	tt.Advance(700 * time.Millisecond)
	tt.Frame()
	if !tt.HasText(permissionModeDescription("plan")) {
		t.Fatalf("permission description missing: %q", tt.Texts())
	}
}

func TestComposerPermissionClickPersistsAndWritesLiveSession(t *testing.T) {
	a, chat, tt := composerFixture(t)
	posted := make(chan func(), 2)
	a.post = func(fn func()) { posted <- fn }
	session := &permissionSession{modes: make(chan permissionModeCall, 2)}
	chat.orch, chat.generation = session, 3
	a.mirrorActive(chat)
	tt.Frame()
	if err := tt.Click("chat permission"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("chat permission acceptEdits"); err != nil {
		t.Fatal(err)
	}
	call := waitPermissionMode(t, session.modes)
	if call.mode != "acceptEdits" || chat.meta.Mode != "acceptEdits" || !chat.modePending {
		t.Fatalf("permission write call=%+v meta=%q pending=%v", call, chat.meta.Mode, chat.modePending)
	}
	requireComposerPopup(t, tt, "permission palette", false)
	if !tt.Focused("message") {
		t.Fatal("permission selection did not restore focus")
	}
	a.onClaudeFor(chat, claude.Message{Type: "permission_mode", RequestID: call.seq, Mode: "acceptEdits"})
	if chat.modePending {
		t.Fatal("matching acknowledgement did not settle pending")
	}
}

func TestComposerPermissionEscapeRestoresComposerFocus(t *testing.T) {
	_, chat, tt := composerFixture(t)
	chat.meta.Mode = "plan"
	tt.Frame()
	if err := tt.Click("chat permission"); err != nil {
		t.Fatal(err)
	}
	requireComposerPopup(t, tt, "permission palette", true)
	tt.Key(0, ui.KeyEscape)
	requireComposerPopup(t, tt, "permission palette", false)
	if !tt.Focused("message") {
		t.Fatal("permission Escape lost composer focus")
	}
}

func TestComposerPermissionKeyboardSelects(t *testing.T) {
	_, chat, tt := composerFixture(t)
	tt.Frame()
	// The default mode (dontAsk) is the first choice; Up wraps to the last.
	if err := tt.Click("chat permission"); err != nil {
		t.Fatal(err)
	}
	tt.Key(0, ui.KeyUp)
	tt.Key(0, ui.KeyEnter)
	if chat.meta.Mode != "auto" {
		t.Fatalf("Up+Enter selected %q, want auto", chat.meta.Mode)
	}
	requireComposerPopup(t, tt, "permission palette", false)
	if !tt.Focused("message") {
		t.Fatal("keyboard selection lost composer focus")
	}
	// Reopening starts from the selected mode; Down wraps past it.
	if err := tt.Click("chat permission"); err != nil {
		t.Fatal(err)
	}
	tt.Key(0, ui.KeyDown)
	tt.Key(0, ui.KeyDown)
	tt.Key(0, ui.KeyEnter)
	if chat.meta.Mode != "default" {
		t.Fatalf("Down+Enter selected %q, want default", chat.meta.Mode)
	}
}

func TestComposerSettingPalettesAreMutuallyExclusive(t *testing.T) {
	_, _, tt := composerFixture(t)
	tt.Frame()
	if err := tt.Click("chat model"); err != nil {
		t.Fatal(err)
	}
	requireComposerPopup(t, tt, "model palette", true)
	if err := tt.Click("chat effort"); err != nil {
		t.Fatal(err)
	}
	requireComposerPopup(t, tt, "model palette", false)
	requireComposerPopup(t, tt, "effort palette", true)
	if err := tt.Click("chat permission"); err != nil {
		t.Fatal(err)
	}
	requireComposerPopup(t, tt, "effort palette", false)
	requireComposerPopup(t, tt, "permission palette", true)
}
