package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/claude"
)

func TestComposerPermissionChipShowsSelectedMode(t *testing.T) {
	_, chat, tt := composerFixture(t)
	chat.meta.Mode = "bypassPermissions"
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
	chat.meta.Mode = "auto"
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
	row, ok := tt.Find("chat permission bypassPermissions")
	if !ok {
		t.Fatalf("bypassPermissions row missing: %q", tt.Texts())
	}
	tt.MoveTo(ui.Point{X: row.X + row.W/2, Y: row.Y + row.H/2})
	tt.Advance(700 * time.Millisecond)
	tt.Frame()
	if !tt.HasText(permissionModeDescription("bypassPermissions")) {
		t.Fatalf("permission description missing: %q", tt.Texts())
	}
}

func TestComposerPermissionClickPersistsAndRestartsIdleSession(t *testing.T) {
	old := startSidecar
	t.Cleanup(func() { startSidecar = old })
	started := make(chan claude.Options, 2)
	startSidecar = func(_ context.Context, opts claude.Options) (engineSession, error) {
		started <- opts
		return nil, errors.New("stub start")
	}

	a, chat, tt := composerFixture(t)
	a.runCtx = context.Background()
	chat.orch, chat.generation, chat.orchMode = &fakeOrch{}, 3, "auto"
	chat.meta.SessionID = "sess-perm"
	a.mirrorActive(chat)
	tt.Frame()
	if err := tt.Click("chat permission"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("chat permission bypassPermissions"); err != nil {
		t.Fatal(err)
	}
	opts := waitOptions(t, started)
	if opts.PermissionMode != "bypassPermissions" || chat.meta.Mode != "bypassPermissions" {
		t.Fatalf("permission restart opts=%+v meta=%q", opts, chat.meta.Mode)
	}
	requireComposerPopup(t, tt, "permission palette", false)
	if !tt.Focused("message") {
		t.Fatal("permission selection did not restore focus")
	}
}

func TestComposerPermissionEscapeRestoresComposerFocus(t *testing.T) {
	_, chat, tt := composerFixture(t)
	chat.meta.Mode = "auto"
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
	// auto is first, bypassPermissions is last.
	if err := tt.Click("chat permission"); err != nil {
		t.Fatal(err)
	}
	tt.Key(0, ui.KeyUp)
	tt.Key(0, ui.KeyEnter)
	if chat.meta.Mode != "bypassPermissions" {
		t.Fatalf("Up+Enter selected %q, want bypassPermissions", chat.meta.Mode)
	}
	requireComposerPopup(t, tt, "permission palette", false)
	if !tt.Focused("message") {
		t.Fatal("keyboard selection lost composer focus")
	}
	if err := tt.Click("chat permission"); err != nil {
		t.Fatal(err)
	}
	tt.Key(0, ui.KeyDown)
	tt.Key(0, ui.KeyEnter)
	if chat.meta.Mode != "auto" {
		t.Fatalf("Down+Enter selected %q, want auto", chat.meta.Mode)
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
