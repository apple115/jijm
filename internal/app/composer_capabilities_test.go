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
	return a, chat, ui.NewTester(a.View, float32(1100), float32(720))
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
	startSidecar = func(_ context.Context, opts claude.Options) (engineSession, error) {
		started <- opts
		return nil, errors.New("fixture")
	}
	a := New("")
	a.runCtx = context.Background()
	posted := make(chan func(), 2)
	a.post = func(fn func()) { posted <- fn }
	chat := a.active()
	tt := ui.NewTester(a.View, float32(1100), float32(720))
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
		t.Fatalf("loading enter sent draft: %q", a.draft)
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

// The composer's bottom row carries the model, effort and permission chips;
// the attachment actions that used to sit beside them are gone.
func TestComposerShowsSettingChipsOnly(t *testing.T) {
	_, chat, tt := composerFixture(t)
	chat.meta.Effort = "max"
	chat.meta.Mode = "plan"
	tt.Frame()
	composer, ok := tt.Find("composer")
	if !ok || composer.W <= 0 {
		t.Fatalf("composer missing: %+v", composer)
	}
	for _, label := range []string{"chat model", "chat effort", "chat permission"} {
		bounds, ok := tt.Find(label)
		if !ok || bounds.W <= 0 || bounds.X < composer.X || bounds.X+bounds.W > composer.X+composer.W ||
			bounds.Y < composer.Y || bounds.Y+bounds.H > composer.Y+composer.H {
			t.Fatalf("%q chip missing or outside composer: %+v composer=%+v", label, bounds, composer)
		}
	}
	for _, label := range []string{"attach image", "paste image", "reference file"} {
		if bounds, ok := tt.Find(label); ok {
			t.Fatalf("%q action still rendered at %+v", label, bounds)
		}
	}
	if bounds, ok := tt.Find("send"); !ok || bounds.X < composer.X || bounds.X+bounds.W > composer.X+composer.W {
		t.Fatalf("send missing or outside composer: %+v composer=%+v", bounds, composer)
	}
}

func TestComposerModelNamesAndDefaultChoice(t *testing.T) {
	a, chat, tt := composerFixture(t)
	a.cfg.Model = "claude-sonnet-resolved"
	tt.Frame()
	if !tt.HasText("Sonnet") {
		t.Fatalf("resolved model display missing: %q", tt.Texts())
	}
	a.cfg.Model = "configured-custom"
	tt.Frame()
	if !tt.HasText("configured-custom") {
		t.Fatal("configured model fallback missing")
	}
	chat.meta.Model = "opus"
	tt.Frame()
	if err := tt.Click("chat model"); err != nil {
		t.Fatal(err)
	}
	requireComposerPopup(t, tt, "model palette", true)
	for _, label := range []string{"chat model ", "chat model sonnet", "chat model opus"} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("model choice %q missing: %q", label, tt.Texts())
		}
	}
	if !tt.HasText("Default") || !tt.HasText("Sonnet") || !tt.HasText("Opus") {
		t.Fatalf("model labels missing: %q", tt.Texts())
	}
	if err := tt.Click("chat model "); err != nil {
		t.Fatal(err)
	}
	if chat.meta.Model != "" || !tt.Focused("message") {
		t.Fatal("default did not clear override and restore focus")
	}
	requireComposerPopup(t, tt, "model palette", false)
}

func TestComposerModelCurrentDisplayAndConfiguredFallback(t *testing.T) {
	a, chat, tt := composerFixture(t)
	a.cfg.Model = "configured-model"
	chat.currentModel = "claude-sonnet-resolved"
	tt.Frame()
	if !tt.HasText("Sonnet") {
		t.Fatal("SDK resolved model did not use supported display name")
	}
	chat.currentModel = "unknown-sdk-model"
	tt.Frame()
	if !tt.HasText("configured-model") {
		t.Fatal("unsupported model did not fall back to configured model")
	}
}

func TestComposerModelLoadingDoesNotSelect(t *testing.T) {
	_, chat, tt := composerFixture(t)
	chat.modelsLoaded = false
	chat.meta.Model = "opus"
	tt.Frame()
	if err := tt.Click("chat model"); err != nil {
		t.Fatal(err)
	}
	tt.Key(0, ui.KeyDown)
	tt.Key(0, ui.KeyEnter)
	if chat.meta.Model != "opus" || len(chat.items) != 0 {
		t.Fatal("model loading Enter selected or sent")
	}
	requireComposerPopup(t, tt, "model palette", true)
}

func TestComposerModelKeyboardAndEscapeRestoreFocus(t *testing.T) {
	a, chat, tt := composerFixture(t)
	a.draft = "kept draft"
	tt.Frame()
	if err := tt.Click("chat model"); err != nil {
		t.Fatal(err)
	}
	if !tt.Focused("message") {
		t.Fatal("model chip took composer focus")
	}
	tt.Key(0, ui.KeyDown)
	tt.Key(0, ui.KeyEnter)
	if chat.meta.Model != "opus" || a.draft != "kept draft" || len(chat.items) != 0 {
		t.Fatalf("model keyboard selected=%q draft=%q items=%+v", chat.meta.Model, a.draft, chat.items)
	}
	if err := tt.Click("chat model"); err != nil {
		t.Fatal(err)
	}
	tt.Key(0, ui.KeyEscape)
	requireComposerPopup(t, tt, "model palette", false)
	if !tt.Focused("message") {
		t.Fatal("model Escape lost composer focus")
	}
}

func TestComposerModelClickPersistsAndControlsLiveSession(t *testing.T) {
	a, chat, tt := composerFixture(t)
	old := startSidecar
	t.Cleanup(func() { startSidecar = old })
	started := make(chan claude.Options, 2)
	startSidecar = func(_ context.Context, opts claude.Options) (engineSession, error) {
		started <- opts
		return nil, errors.New("stub")
	}
	a.runCtx = context.Background()
	chat.orch, chat.generation, chat.orchModel = &fakeOrch{}, 7, "sonnet"
	chat.meta.SessionID = "sess-model"
	a.mirrorActive(chat)
	tt.Frame()
	if err := tt.Click("chat model"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("chat model opus"); err != nil {
		t.Fatal(err)
	}
	opts := waitOptions(t, started)
	if opts.Model != "opus" || opts.Resume != "sess-model" {
		t.Fatalf("live model restart opts = %+v", opts)
	}
	if chat.meta.Model != "opus" || !a.chatsDirty {
		t.Fatalf("model click not persisted: model=%q dirty=%v", chat.meta.Model, a.chatsDirty)
	}
	if !tt.Focused("message") {
		t.Fatal("model selection did not restore focus")
	}
}

// The effort chip reads effortStatus and its palette offers every effort
// choice; choosing one goes through setChatEffort, live session included.
func TestComposerEffortChipPaletteAndSelection(t *testing.T) {
	a, chat, tt := composerFixture(t)
	chat.meta.Effort = "low"
	tt.Frame()
	label, _ := effortStatus(chat)
	composer, _ := tt.Find("composer")
	chip, ok := tt.Find("chat effort")
	if !ok || chip.X < composer.X || chip.X+chip.W > composer.X+composer.W {
		t.Fatalf("effort chip missing or outside composer: %+v composer=%+v", chip, composer)
	}
	if !tt.HasText(label) {
		t.Fatalf("effort label %q missing: %q", label, tt.Texts())
	}
	old := startSidecar
	t.Cleanup(func() { startSidecar = old })
	started := make(chan claude.Options, 2)
	startSidecar = func(_ context.Context, opts claude.Options) (engineSession, error) {
		started <- opts
		return nil, errors.New("stub")
	}
	a.runCtx = context.Background()
	chat.orch, chat.generation, chat.orchEffort = &fakeOrch{}, 2, ""
	a.mirrorActive(chat)
	tt.Frame()
	if err := tt.Click("chat effort"); err != nil {
		t.Fatal(err)
	}
	requireComposerPopup(t, tt, "effort palette", true)
	for _, value := range effortChoices {
		if _, ok := tt.Find("chat effort " + effortName(value)); !ok {
			t.Fatalf("effort choice %q missing: %q", value, tt.Texts())
		}
	}
	if err := tt.Click("chat effort max"); err != nil {
		t.Fatal(err)
	}
	opts := waitOptions(t, started)
	if opts.Effort != "max" || chat.meta.Effort != "max" {
		t.Fatalf("effort selection opts=%+v meta=%q", opts, chat.meta.Effort)
	}
	requireComposerPopup(t, tt, "effort palette", false)
	if !tt.Focused("message") {
		t.Fatal("effort selection did not restore focus")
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
