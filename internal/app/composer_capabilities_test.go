package app

import (
	"context"
	"errors"
	"fmt"
	"image/color"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/claude"
)

func composerFixture(t *testing.T) (*App, *chatState, *ui.Tester) {
	t.Helper()
	a := New("")
	chat := a.active()
	chat.commandsLoaded, chat.modelsLoaded = true, true
	chat.commands = []claude.SlashCommand{
		{Name: "compact", Description: "Compact conversation", ArgumentHint: "[instructions]", Aliases: []string{"summarize"}},
		{Name: "review", Description: "Review changes", Aliases: []string{"inspect"}},
		{Name: "clear", Description: "Clear conversation"},
	}
	chat.models = []claude.ModelInfo{
		{Value: "sonnet", DisplayName: "Sonnet", Description: "Everyday work", ResolvedModel: "claude-sonnet-resolved"},
		{Value: "opus", DisplayName: "Opus", Description: "Complex work"},
	}
	return a, chat, ui.NewTester(a.View, 1100, 720)
}

func requireComposerPopup(t *testing.T, tt *ui.Tester, label string, open bool) {
	t.Helper()
	_, exists := tt.Find(label)
	if exists != open {
		t.Fatalf("%s visible=%v, want %v; texts %q", label, exists, open, tt.Texts())
	}
}

func TestComposerSlashMatchesNamesAndAliases(t *testing.T) {
	a, chat, tt := composerFixture(t)
	for _, tc := range []struct{ draft, name string }{
		{"/COM", "compact"}, {"/pact", "compact"}, {"/SUMMAR", "compact"}, {"/SPeC", "review"},
	} {
		t.Run(tc.draft, func(t *testing.T) {
			a.draft = tc.draft
			tt.Frame()
			requireComposerPopup(t, tt, "slash palette", true)
			matches := slashMatches(chat.commands, chat.composer.slashQuery)
			if len(matches) != 1 || matches[0].Name != tc.name {
				t.Fatalf("matches %+v", matches)
			}
		})
	}
	for _, draft := range []string{"hi /compact", " /compact", "/compact ", "/compact\n", "/compact\t", "/compact　"} {
		a.draft = draft
		tt.Frame()
		requireComposerPopup(t, tt, "slash palette", false)
	}
}

func TestComposerSlashFloatsAndRetainsFocus(t *testing.T) {
	a, _, tt := composerFixture(t)
	before, _ := tt.Find("message")
	tt.Type("/")
	palette, ok := tt.Find("slash palette")
	if !ok {
		t.Fatal("typing slash did not show commands")
	}
	after, _ := tt.Find("message")
	if before != after || palette.Y+palette.H > after.Y {
		t.Fatalf("palette did not float above stationary input: before=%+v after=%+v palette=%+v", before, after, palette)
	}
	if !tt.HasText("Compact conversation") || tt.HasText("[instructions]") {
		t.Fatalf("command description must take precedence over hint: %q", tt.Texts())
	}
	if !tt.Focused("message") {
		t.Fatal("palette took focus")
	}
	if err := tt.Click("slash command review"); err != nil {
		t.Fatal(err)
	}
	if a.draft != "/review " || !tt.Focused("message") {
		t.Fatalf("click draft=%q focus=%v", a.draft, tt.Focused("message"))
	}
	tt.Type("file")
	if a.draft != "/review file" {
		t.Fatalf("caret did not follow completion: %q", a.draft)
	}
	requireComposerPopup(t, tt, "slash palette", false)
}

func TestComposerSlashKeyboardCompletesWithoutSending(t *testing.T) {
	for _, key := range []ui.Key{ui.KeyEnter, ui.KeyTab} {
		t.Run(fmt.Sprint(key), func(t *testing.T) {
			a, chat, tt := composerFixture(t)
			tt.Type("/")
			tt.Key(0, ui.KeyUp)
			if chat.composer.slashCursor != 2 {
				t.Fatalf("up did not wrap: %d", chat.composer.slashCursor)
			}
			tt.Key(0, ui.KeyDown)
			tt.Key(0, ui.KeyDown)
			tt.Key(0, key)
			if a.draft != "/review " || chat.draft != a.draft || len(chat.items) != 0 {
				t.Fatalf("completion draft=%q chat=%q items=%+v", a.draft, chat.draft, chat.items)
			}
			if !tt.Focused("message") {
				t.Fatal("completion lost input focus")
			}
			tt.Type("argument")
			if a.draft != "/review argument" {
				t.Fatalf("caret position: %q", a.draft)
			}
		})
	}
}

func TestComposerSlashEscapeKeepsDraftAndNoMatchDoesNotSend(t *testing.T) {
	a, chat, tt := composerFixture(t)
	tt.Type("/co")
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.draft != "/co" || !tt.Focused("message") {
		t.Fatalf("escape draft=%q", a.draft)
	}
	requireComposerPopup(t, tt, "slash palette", false)
	tt.Type("m")
	requireComposerPopup(t, tt, "slash palette", true)
	a.draft = "/unavailable"
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Key(0, ui.KeyTab)
	if a.draft != "/unavailable" || len(chat.items) != 0 || !tt.Focused("message") {
		t.Fatalf("empty completion submitted or moved focus: %q %+v", a.draft, chat.items)
	}
}

func TestComposerSlashIMEAndShiftEnter(t *testing.T) {
	a, chat, tt := composerFixture(t)
	tt.Type("/")
	tt.Compose("ni", 2)
	tt.Key(0, ui.KeyDown)
	tt.Key(0, ui.KeyEnter)
	if a.draft != "/" || len(chat.items) != 0 {
		t.Fatalf("IME key completed or sent %q", a.draft)
	}
	tt.Type("你")
	if a.draft != "/你" {
		t.Fatalf("IME commit %q", a.draft)
	}
	a.draft = "/compact"
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyRight)
	tt.Key(ui.Shift, ui.KeyEnter)
	if a.draft != "/compact\n" || len(chat.items) != 0 {
		t.Fatalf("Shift+Enter %q", a.draft)
	}
	requireComposerPopup(t, tt, "slash palette", false)
}

func TestComposerCapabilitiesLoadLazily(t *testing.T) {
	old := startSidecar
	t.Cleanup(func() { startSidecar = old })
	started := make(chan claude.Options, 2)
	startSidecar = func(_ context.Context, opts claude.Options) (claudeSession, error) {
		started <- opts
		return nil, errors.New("fixture")
	}
	a := New("")
	a.runCtx = context.Background()
	posted := make(chan func(), 2)
	a.post = func(fn func()) { posted <- fn }
	chat := a.active()
	tt := ui.NewTester(a.View, 1100, 720)
	select {
	case <-started:
		t.Fatal("render started sidecar before opening a capability")
	default:
	}
	tt.Type("/")
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("slash did not start sidecar")
	}
	requireComposerPopup(t, tt, "slash palette", true)
	if tt.HasText("/compact") {
		t.Fatal("loading displayed fabricated commands")
	}
	tt.Key(0, ui.KeyEnter)
	if a.draft != "/" || len(chat.items) != 0 {
		t.Fatal("loading enter sent draft")
	}
	chat.commands = []claude.SlashCommand{{Name: "compact"}}
	chat.commandsLoaded = true
	tt.Frame()
	if !tt.HasText("/compact") {
		t.Fatal("loaded command did not replace spinner")
	}
	tt.Key(0, ui.KeyTab)
	if a.draft != "/compact " {
		t.Fatalf("loaded completion %q", a.draft)
	}
	// Drain the stub failure while the app is still owned by this test.
	select {
	case fn := <-posted:
		fn()
	case <-time.After(2 * time.Second):
		t.Fatal("stub start did not finish")
	}
}

// Models still load through the chat's sidecar start path. Loading them must
// never change the model the chat is configured to use.
func TestModelLoadingDoesNotChangeStoredSelection(t *testing.T) {
	a := New("")
	chat := a.active()
	chat.modelsLoaded = false
	chat.meta.Model = "opus"
	a.onClaudeFor(chat, claude.Message{Type: "models", Models: []claude.ModelInfo{
		{Value: "sonnet", DisplayName: "Default (recommended)"},
	}})
	if !chat.modelsLoaded || chat.meta.Model != "opus" {
		t.Fatalf("loading models changed the stored selection: %+v", chat)
	}
}

// The composer keeps only its input actions: the model, effort and permission
// controls are gone from it even when the chat has a model, an effort and a
// mode that used to label them (permission mode now lives in the chat header).
func TestComposerNoLongerShowsSettingChips(t *testing.T) {
	_, chat, tt := composerFixture(t)
	chat.models = []claude.ModelInfo{{Value: "default", DisplayName: "Default (recommended)"}}
	chat.currentModel = "default"
	chat.meta.Effort = "max"
	chat.meta.Mode = "dontAsk"
	tt.Frame()
	composer, ok := tt.Find("composer")
	if !ok || composer.W <= 0 {
		t.Fatalf("composer missing: %+v", composer)
	}
	for _, label := range []string{"chat model", "chat effort", "chat permission"} {
		if bounds, ok := tt.Find(label); ok {
			t.Fatalf("%q chip still rendered at %+v", label, bounds)
		}
	}
	for _, text := range []string{"Default (recommended)", "max", "仅 hc"} {
		bounds, ok := tt.Find(text)
		if !ok {
			continue
		}
		if bounds.X >= composer.X && bounds.X+bounds.W <= composer.X+composer.W &&
			bounds.Y >= composer.Y && bounds.Y+bounds.H <= composer.Y+composer.H {
			t.Fatalf("%q still shown in the composer: %q", text, tt.Texts())
		}
	}
	for _, label := range []string{"attach image", "paste image", "send"} {
		bounds, ok := tt.Find(label)
		if !ok || bounds.W <= 0 || bounds.X < composer.X || bounds.X+bounds.W > composer.X+composer.W {
			t.Fatalf("%q missing or outside composer: %+v composer=%+v", label, bounds, composer)
		}
	}
}

func TestComposerSlashScrollsKeyboardSelection(t *testing.T) {
	a, chat, tt := composerFixture(t)
	chat.commands = nil
	for i := 0; i < 24; i++ {
		chat.commands = append(chat.commands, claude.SlashCommand{Name: fmt.Sprintf("cmd%d", i)})
	}
	tt.Type("/")
	for i := 0; i < 23; i++ {
		tt.Key(0, ui.KeyDown)
	}
	row, ok := tt.Find("slash command cmd23")
	panel, _ := tt.Find("slash palette")
	if !ok || row.Y < panel.Y || row.Y+row.H > panel.Y+panel.H {
		t.Fatalf("keyboard selection not visible: row=%+v panel=%+v", row, panel)
	}
	tt.Key(0, ui.KeyTab)
	if a.draft != "/cmd23 " {
		t.Fatalf("completion %q", a.draft)
	}
}

func TestComposerNoArgumentCommandSendsOnceWithImages(t *testing.T) {
	a, chat, tt := composerFixture(t)
	posted := make(chan func(), 2)
	a.post = func(fn func()) { posted <- fn }
	session := &fakeOrch{turns: make(chan string, 2)}
	chat.orch = session
	a.mirrorActive(chat)
	image := previewChatImage(t, "draft.png", color.RGBA{R: 40, G: 70, B: 100, A: 255})
	a.draftImages, chat.images = []ChatImage{image}, []ChatImage{image}
	tt.Frame()
	tt.Type("/clear")
	tt.Key(0, ui.KeyEnter)
	if a.draft != "/clear " || len(a.draftImages) != 1 || len(chat.items) != 0 {
		t.Fatal("completion sent or removed image")
	}
	tt.Key(0, ui.KeyEnter)
	select {
	case text := <-session.turns:
		if text != "/clear" {
			t.Fatalf("sent %q", text)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("second Enter did not send command")
	}
	waitCallback(t, posted)
	if len(chat.items) != 1 || len(chat.items[0].Images) != 1 || chat.items[0].Images[0].Name != "draft.png" || a.draft != "" || len(a.draftImages) != 0 {
		t.Fatalf("sent row or cleared composer wrong: %+v draft=%q", chat.items, a.draft)
	}
	select {
	case text := <-session.turns:
		t.Fatalf("duplicate turn %q", text)
	default:
	}
}

func TestComposerSlashDuplicateNamesAndHintFallback(t *testing.T) {
	_, chat, tt := composerFixture(t)
	chat.commands = []claude.SlashCommand{{Name: "compact", Description: "Builtin compact", Builtin: true}, {Name: "compact", ArgumentHint: "[custom argument]"}}
	tt.Type("/")
	if !tt.HasText("Builtin compact") || !tt.HasText("[custom argument]") {
		t.Fatalf("duplicate command data missing: %q", tt.Texts())
	}
	tt.Key(0, ui.KeyDown)
	if chat.composer.slashCursor != 1 {
		t.Fatal("duplicate row not navigable")
	}
	tt.Key(0, ui.KeyTab)
}
