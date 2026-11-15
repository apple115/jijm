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

	"jijm/internal/claude"
)

func TestModelSelectionMapsKnownAndCustomIds(t *testing.T) {
	tests := []struct {
		model  string
		choice string
		custom string
	}{
		{"", "default", ""},
		{"haiku", "haiku", ""},
		{"sonnet", "sonnet", ""},
		{"opus", "opus", ""},
		{"claude-3-7-sonnet-20250219", "custom", "claude-3-7-sonnet-20250219"},
	}
	for _, tt := range tests {
		choice, custom := modelSelection(tt.model)
		if choice != tt.choice || custom != tt.custom {
			t.Errorf("modelSelection(%q) = %q, %q", tt.model, choice, custom)
		}
	}

	if got := modelFromForm("default", "ignored"); got != "" {
		t.Errorf("default = %q", got)
	}
	if got := modelFromForm("sonnet", "ignored"); got != "sonnet" {
		t.Errorf("sonnet = %q", got)
	}
	if got := modelFromForm("custom", "  my-model  "); got != "my-model" {
		t.Errorf("custom = %q", got)
	}
}

func TestSidecarUsesTheConfiguredModel(t *testing.T) {
	old := startSidecar
	t.Cleanup(func() { startSidecar = old })
	started := make(chan claude.Options, 1)
	startSidecar = func(_ context.Context, opts claude.Options) (claudeSession, error) {
		started <- opts
		return nil, errors.New("stub start")
	}

	a := New("")
	a.runCtx = context.Background()
	a.cfg.Model = "haiku"
	c := newChatState("chat 1", "")
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	a.loadActiveMirror(c)

	a.startChatOrchestrator(c)
	opts := waitOptions(t, started)
	if opts.Model != "haiku" {
		t.Fatalf("model %q", opts.Model)
	}
}

func TestSidecarUsesConfiguredNodeAndSidecarPaths(t *testing.T) {
	old := startSidecar
	t.Cleanup(func() { startSidecar = old })
	started := make(chan claude.Options, 1)
	startSidecar = func(_ context.Context, opts claude.Options) (claudeSession, error) {
		started <- opts
		return nil, errors.New("stub start")
	}

	a := New("")
	a.runCtx = context.Background()
	a.cfg.NodePath = "/chosen/node"
	a.cfg.SidecarPath = "/chosen/main.mjs"
	c := newChatState("chat 1", "")
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	a.loadActiveMirror(c)

	a.startChatOrchestrator(c)
	opts := waitOptions(t, started)
	if opts.NodePath != "/chosen/node" || opts.SidecarPath != "/chosen/main.mjs" {
		t.Fatalf("node=%q sidecar=%q", opts.NodePath, opts.SidecarPath)
	}
}

func TestModelChangeRestartsAnIdleSidecar(t *testing.T) {
	settingsFile(t)
	old := startSidecar
	t.Cleanup(func() { startSidecar = old })
	started := make(chan claude.Options, 1)
	startSidecar = func(_ context.Context, opts claude.Options) (claudeSession, error) {
		started <- opts
		return nil, errors.New("stub start")
	}

	a := New("")
	a.runCtx = context.Background()
	a.cfg.Model = "haiku"
	c := newChatState("chat 1", "")
	c.orch = &fakeOrch{}
	c.orchModel = "haiku"
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	a.loadActiveMirror(c)

	a.settingsForm.modelChoice = "sonnet"
	a.applySettingsModel()

	opts := waitOptions(t, started)
	if opts.Model != "sonnet" {
		t.Fatalf("restarted with %q", opts.Model)
	}
	if a.cfg.Model != "sonnet" {
		t.Fatalf("cfg model %q", a.cfg.Model)
	}
	waitSettings()
	if got := loadSettings().Model; got != "sonnet" {
		t.Fatalf("saved model %q", got)
	}
}

// modelRestartChat is a chat whose idle sidecar records its model, so a
// test can count how often a settings edit restarts it.
func modelRestartChat(t *testing.T, a *App, cfgModel string) <-chan claude.Options {
	t.Helper()
	old := startSidecar
	t.Cleanup(func() { startSidecar = old })
	started := make(chan claude.Options, 4)
	startSidecar = func(_ context.Context, opts claude.Options) (claudeSession, error) {
		started <- opts
		return nil, errors.New("stub start")
	}

	a.runCtx = context.Background()
	a.cfg.Model = cfgModel
	c := newChatState("chat 1", "")
	c.orch = &fakeOrch{}
	c.orchModel = cfgModel
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	a.loadActiveMirror(c)
	return started
}

// TestModelCustomFieldCommitsOnlyOnSubmit types an id one key at a time:
// no keystroke may restart the idle sidecar, and Enter applies the final
// id exactly once. The old code applied every intermediate id.
func TestModelCustomFieldCommitsOnlyOnSubmit(t *testing.T) {
	settingsFile(t)
	a := New("")
	started := modelRestartChat(t, a, "old-model")
	a.openSettings()
	// Start from an empty draft so the typed value is exactly what shows.
	a.settingsForm.modelCustom = ""

	tt := ui.NewTester(a.View, 1200, 800)
	tt.Frame()
	if err := tt.Click("model id"); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"n", "e", "w"} {
		tt.Type(s)
		tt.Frame()
		select {
		case opts := <-started:
			t.Fatalf("typing %q restarted the sidecar with %q", s, opts.Model)
		default:
		}
	}
	if a.cfg.Model != "old-model" {
		t.Fatalf("a draft changed the applied model: %q", a.cfg.Model)
	}
	if a.settingsForm.modelCustom != "new" {
		t.Fatalf("draft = %q, want the typed id", a.settingsForm.modelCustom)
	}

	tt.Key(0, ui.KeyEnter)
	tt.Frame()

	if a.cfg.Model != "new" {
		t.Fatalf("Enter applied %q, want new", a.cfg.Model)
	}
	select {
	case opts := <-started:
		if opts.Model != "new" {
			t.Fatalf("restarted with %q", opts.Model)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("submitting the field did not apply the model")
	}
	select {
	case opts := <-started:
		t.Fatalf("submitting restarted the sidecar twice: %q", opts.Model)
	case <-time.After(100 * time.Millisecond):
	}
}

// TestModelCustomFieldCommitsOnBlur checks that leaving the field applies
// the draft once, like clicking elsewhere does.
func TestModelCustomFieldCommitsOnBlur(t *testing.T) {
	settingsFile(t)
	a := New("")
	started := modelRestartChat(t, a, "old-model")
	a.openSettings()
	a.settingsForm.modelCustom = ""

	tt := ui.NewTester(a.View, 1200, 800)
	tt.Frame()
	if err := tt.Click("model id"); err != nil {
		t.Fatal(err)
	}
	tt.Type("blur-model")
	tt.Frame()
	select {
	case opts := <-started:
		t.Fatalf("typing restarted the sidecar: %q", opts.Model)
	default:
	}

	if err := tt.Click("theme"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	if a.cfg.Model != "blur-model" {
		t.Fatalf("blur applied %q", a.cfg.Model)
	}
	select {
	case opts := <-started:
		if opts.Model != "blur-model" {
			t.Fatalf("restarted with %q", opts.Model)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("blur did not apply the model")
	}
}

// TestModelCustomFieldExplicitSaveAppliesTheDraft covers the check glyph.
func TestModelCustomFieldExplicitSaveAppliesTheDraft(t *testing.T) {
	settingsFile(t)
	a := New("")
	started := modelRestartChat(t, a, "old-model")
	a.openSettings()
	a.settingsForm.modelCustom = "saved-model"
	a.settingsOpen = true

	tt := ui.NewTester(a.View, 1200, 800)
	tt.Frame()
	if err := tt.Click("apply model"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	if a.cfg.Model != "saved-model" {
		t.Fatalf("save applied %q", a.cfg.Model)
	}
	select {
	case opts := <-started:
		if opts.Model != "saved-model" {
			t.Fatalf("restarted with %q", opts.Model)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the save glyph did not apply the model")
	}
}

func TestModelChangeWaitsForTurnEnd(t *testing.T) {
	settingsFile(t)
	old := startSidecar
	t.Cleanup(func() { startSidecar = old })
	started := make(chan claude.Options, 1)
	startSidecar = func(_ context.Context, opts claude.Options) (claudeSession, error) {
		started <- opts
		return nil, errors.New("stub start")
	}

	a := New("")
	a.runCtx = context.Background()
	a.cfg.Model = "haiku"
	c := newChatState("chat 1", "")
	c.orch = &fakeOrch{}
	c.orchModel = "haiku"
	c.orchWorking = true
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	a.loadActiveMirror(c)

	a.settingsForm.modelChoice = "opus"
	a.applySettingsModel()

	// A running turn is never cut.
	select {
	case opts := <-started:
		t.Fatalf("restarted mid-turn with %q", opts.Model)
	case <-time.After(100 * time.Millisecond):
	}

	a.onClaudeFor(c, claude.Message{Type: "turn_end"})
	opts := waitOptions(t, started)
	if opts.Model != "opus" {
		t.Fatalf("turn_end restarted with %q", opts.Model)
	}
}

func TestApplyThemeInstallsTheSavedLook(t *testing.T) {
	for _, tc := range []struct {
		theme string
		dark  bool
	}{
		{"dark", true},
		{"light", false},
		{"", false},
	} {
		a := New("")
		a.cfg.Theme = tc.theme
		var dark bool
		tt := ui.NewTester(func(c *ui.Context) {
			a.applyTheme(c)
			dark = c.Theme().Dark
			ui.Column(c)
		}, 200, 100)
		tt.Frame()
		if dark != tc.dark {
			t.Errorf("theme %q rendered dark=%v", tc.theme, dark)
		}
	}
}

func TestApplySettingsThemeSaves(t *testing.T) {
	settingsFile(t)
	a := New("")
	a.settingsForm.theme = "dark"
	a.applySettingsTheme()

	if a.cfg.Theme != "dark" {
		t.Fatalf("cfg theme %q", a.cfg.Theme)
	}
	waitSettings()
	if got := loadSettings().Theme; got != "dark" {
		t.Fatalf("saved theme %q", got)
	}

	// "system" is stored by omitting the field.
	a.settingsForm.theme = "system"
	a.applySettingsTheme()
	waitSettings()
	if got := loadSettings().Theme; got != "" {
		t.Fatalf("system saved as %q", got)
	}
}

func TestApplySettingsNotificationsSavesOffAndOn(t *testing.T) {
	settingsFile(t)
	a := New("")

	a.settingsForm.notifications = false
	a.applySettingsNotifications()
	waitSettings()
	if a.cfg.notificationsEnabled() {
		t.Fatal("cfg still notifies")
	}
	if got := loadSettings(); got.notificationsEnabled() {
		t.Fatal("saved file still notifies")
	}

	a.settingsForm.notifications = true
	a.applySettingsNotifications()
	waitSettings()
	if !loadSettings().notificationsEnabled() {
		t.Fatal("saved file must notify again")
	}
}

func TestReadLocalDirListsDirectoriesFirst(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a-file"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "b-dir"), 0o755); err != nil {
		t.Fatal(err)
	}

	entries, err := readLocalDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("entries %+v", entries)
	}
	if entries[0].Name != "b-dir" || !entries[0].Dir {
		t.Fatalf("first entry %+v", entries[0])
	}
	if entries[1].Name != "a-file" || entries[1].Dir {
		t.Fatalf("second entry %+v", entries[1])
	}
}

func TestHCPathPickerWritesAnExecutable(t *testing.T) {
	settingsFile(t)
	dir := t.TempDir()
	exe := filepath.Join(dir, "hc")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	a := New("")
	a.cfg.HCPath = exe
	a.openHCFilePicker()

	p := &a.settingsForm.picker
	if p.dir != dir {
		t.Fatalf("picker started in %q, want %q", p.dir, dir)
	}
	a.filePickerSelect("hc")
	if p.selected != exe {
		t.Fatalf("selected %q", p.selected)
	}

	a.confirmHCFilePicker()

	if a.cfg.HCPath != exe || a.hcPath != exe {
		t.Fatalf("applied cfg=%q hcPath=%q", a.cfg.HCPath, a.hcPath)
	}
	if p.open {
		t.Fatal("the picker must close after a valid choice")
	}
	if len(a.notices) != 1 || a.notices[0].isErr {
		t.Fatalf("restart notice %+v", a.notices)
	}

	waitSettings()
	if got := loadSettings().HCPath; got != exe {
		t.Fatalf("saved hc path %q", got)
	}
}

func TestHCPathPickerRejectsANonExecutable(t *testing.T) {
	settingsFile(t)
	dir := t.TempDir()
	file := filepath.Join(dir, "hc.txt")
	if err := os.WriteFile(file, []byte("not a program"), 0o644); err != nil {
		t.Fatal(err)
	}

	a := New("")
	a.cfg.HCPath = file
	a.openHCFilePicker()
	a.filePickerSelect("hc.txt")
	a.confirmHCFilePicker()

	if a.cfg.HCPath != file {
		t.Fatalf("a bad choice changed the path to %q", a.cfg.HCPath)
	}
	if !a.settingsForm.picker.open {
		t.Fatal("the picker must stay open after a bad choice")
	}
	if len(a.notices) != 1 || !a.notices[0].isErr {
		t.Fatalf("notices %+v", a.notices)
	}
}

func TestResetHCPathGoesBackToAutodetect(t *testing.T) {
	settingsFile(t)
	old := findHCPath
	t.Cleanup(func() { findHCPath = old })
	findHCPath = func() string { return "/detected/hc" }

	a := New("")
	a.cfg.HCPath = "/chosen/hc"
	a.resetHCPath()

	if a.cfg.HCPath != "" || a.hcPath != "/detected/hc" {
		t.Fatalf("reset cfg=%q hcPath=%q", a.cfg.HCPath, a.hcPath)
	}
	waitSettings()
	if got := loadSettings().HCPath; got != "" {
		t.Fatalf("saved hc path %q", got)
	}
}

func TestDetectHCPathReportsWhenMissing(t *testing.T) {
	settingsFile(t)
	old := findHCPath
	t.Cleanup(func() { findHCPath = old })
	findHCPath = func() string { return "" }

	a := New("")
	a.detectHCPath()

	if len(a.notices) != 1 || !a.notices[0].isErr {
		t.Fatalf("notices %+v", a.notices)
	}
	if a.cfg.HCPath != "" {
		t.Fatalf("path %q", a.cfg.HCPath)
	}
}

func TestHCPathFieldIsReadOnlyAndRenders(t *testing.T) {
	settingsFile(t)
	a := New("")
	a.cfg.HCPath = "/usr/local/bin/hc"
	a.openSettings()

	tt := ui.NewTester(a.View, 1200, 800)
	tt.Frame()

	for _, want := range []string{"设置", "model", "theme", "settings nav paths"} {
		if _, ok := tt.Find(want); !ok {
			t.Errorf("%q missing from the settings frame: %q", want, tt.Texts())
		}
	}
	if !tt.HasText("默认") || !tt.HasText("跟随系统") {
		t.Errorf("choices missing: %q", tt.Texts())
	}

	settingsGoTo(t, tt, "paths")
	if _, ok := tt.Find("hc path"); !ok {
		t.Errorf("hc path missing from the paths section: %q", tt.Texts())
	}
	if err := tt.Click("hc path"); err != nil {
		t.Fatal(err)
	}
	if !tt.Focused("hc path") {
		t.Fatal("the path field did not take the keyboard focus")
	}
	tt.Type("typed-by-hand")
	tt.Frame()
	if a.cfg.HCPath != "/usr/local/bin/hc" {
		t.Fatalf("a read-only field accepted typing: %q", a.cfg.HCPath)
	}
	if strings.Contains(strings.Join(tt.Texts(), "\n"), "typed-by-hand") {
		t.Fatal("the typed text reached the field")
	}
}

func TestSettingsViewRendersTheFilePicker(t *testing.T) {
	settingsFile(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "hc"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "elsewhere"), 0o755); err != nil {
		t.Fatal(err)
	}

	a := New("")
	a.cfg.HCPath = filepath.Join(dir, "hc")
	a.openSettings()
	a.openHCFilePicker()
	// The view lists on a worker; fill the entries through the seam so
	// this test can render them without a window.
	a.loadHCFilePicker()

	tt := ui.NewTester(a.View, 1200, 800)
	tt.Frame()
	for _, want := range []string{"hc file picker", "hc entry hc", "hc entry elsewhere"} {
		if _, ok := tt.Find(want); !ok {
			t.Errorf("%q missing from the chooser: %q", want, tt.Texts())
		}
	}
}

func TestNodeAndSidecarPathsSaveAndRenderReadOnly(t *testing.T) {
	settingsFile(t)
	dir := t.TempDir()
	node := filepath.Join(dir, "node")
	if err := os.WriteFile(node, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	sidecar := filepath.Join(dir, "main.mjs")
	if err := os.WriteFile(sidecar, []byte("// sidecar"), 0o644); err != nil {
		t.Fatal(err)
	}

	a := New("")
	if !a.applyPath(pathTargetNode, node) {
		t.Fatal("a valid Node path was rejected")
	}
	if !a.applyPath(pathTargetSidecar, sidecar) {
		t.Fatal("a valid sidecar path was rejected")
	}
	if a.cfg.NodePath != node || a.cfg.SidecarPath != sidecar {
		t.Fatalf("cfg node=%q sidecar=%q", a.cfg.NodePath, a.cfg.SidecarPath)
	}
	if len(a.notices) != 2 {
		t.Fatalf("notices %+v", a.notices)
	}
	for _, n := range a.notices {
		if n.isErr || !strings.Contains(n.text, "重启 jijm 后生效") {
			t.Errorf("notice %+v must ask for a restart", n)
		}
	}

	waitSettings()
	got := loadSettings()
	if got.NodePath != node || got.SidecarPath != sidecar {
		t.Fatalf("saved node=%q sidecar=%q", got.NodePath, got.SidecarPath)
	}

	a.openSettings()
	tt := ui.NewTester(a.View, 1200, 800)
	tt.Frame()
	settingsGoTo(t, tt, "paths")
	for _, want := range []string{"node path", "sidecar path"} {
		if _, ok := tt.Find(want); !ok {
			t.Errorf("%q missing from the paths section: %q", want, tt.Texts())
		}
	}

	if err := tt.Click("node path"); err != nil {
		t.Fatal(err)
	}
	tt.Type("typed-by-hand")
	tt.Frame()
	if a.cfg.NodePath != node {
		t.Fatalf("a read-only Node field accepted typing: %q", a.cfg.NodePath)
	}
	if strings.Contains(strings.Join(tt.Texts(), "\n"), "typed-by-hand") {
		t.Fatal("the typed text reached the Node field")
	}
}

func TestNodeFilePickerSavesAnExecutable(t *testing.T) {
	settingsFile(t)
	dir := t.TempDir()
	node := filepath.Join(dir, "node")
	if err := os.WriteFile(node, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	a := New("")
	a.cfg.NodePath = node
	a.openFilePicker(pathTargetNode)

	p := &a.settingsForm.picker
	if p.target != pathTargetNode || p.dir != dir {
		t.Fatalf("picker target=%q dir=%q", p.target, p.dir)
	}
	a.filePickerSelect("node")
	a.confirmFilePicker()

	if p.open {
		t.Fatal("the picker must close after a valid choice")
	}
	if a.cfg.NodePath != node {
		t.Fatalf("applied node %q", a.cfg.NodePath)
	}
	waitSettings()
	if got := loadSettings().NodePath; got != node {
		t.Fatalf("saved node %q", got)
	}
}

func TestSidecarFilePickerAcceptsAFileAndRejectsADirectory(t *testing.T) {
	settingsFile(t)
	dir := t.TempDir()
	sidecar := filepath.Join(dir, "main.mjs")
	if err := os.WriteFile(sidecar, []byte("// sidecar"), 0o644); err != nil {
		t.Fatal(err)
	}

	a := New("")
	a.cfg.SidecarPath = sidecar
	a.openFilePicker(pathTargetSidecar)
	a.filePickerSelect("main.mjs")
	a.confirmFilePicker()
	if a.cfg.SidecarPath != sidecar {
		t.Fatalf("applied sidecar %q", a.cfg.SidecarPath)
	}

	// A directory is not main.mjs; the field keeps its old value.
	a.applyPath(pathTargetSidecar, dir)
	if a.cfg.SidecarPath != sidecar {
		t.Fatalf("a directory changed the sidecar path to %q", a.cfg.SidecarPath)
	}
	if last := a.notices[len(a.notices)-1]; !last.isErr {
		t.Fatalf("notice %+v", last)
	}
}

func TestDetectAndResetPathUseAutodetect(t *testing.T) {
	settingsFile(t)
	oldNode, oldSidecar := findNodePath, findSidecarPath
	t.Cleanup(func() { findNodePath, findSidecarPath = oldNode, oldSidecar })
	dir := t.TempDir()
	node := filepath.Join(dir, "node")
	if err := os.WriteFile(node, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	sidecar := filepath.Join(dir, "main.mjs")
	if err := os.WriteFile(sidecar, []byte("// sidecar"), 0o644); err != nil {
		t.Fatal(err)
	}
	findNodePath = func() string { return node }
	findSidecarPath = func() string { return sidecar }

	a := New("")
	a.cfg.NodePath = "/wrong/node"
	a.cfg.SidecarPath = "/wrong/main.mjs"
	a.detectPath(pathTargetNode)
	a.detectPath(pathTargetSidecar)
	if a.cfg.NodePath != node || a.cfg.SidecarPath != sidecar {
		t.Fatalf("detect node=%q sidecar=%q", a.cfg.NodePath, a.cfg.SidecarPath)
	}

	a.resetPath(pathTargetNode)
	a.resetPath(pathTargetSidecar)
	if a.cfg.NodePath != "" || a.cfg.SidecarPath != "" {
		t.Fatalf("reset node=%q sidecar=%q", a.cfg.NodePath, a.cfg.SidecarPath)
	}
	waitSettings()
	got := loadSettings()
	if got.NodePath != "" || got.SidecarPath != "" {
		t.Fatalf("saved reset node=%q sidecar=%q", got.NodePath, got.SidecarPath)
	}
}

// TestSelectingCustomDoesNotApplyUntilTheIdIsCommitted is the setting fix
// regression: picking "custom" alone must not clear the applied model or
// restart the idle sidecars, whose draft is empty at that moment.
func TestSelectingCustomDoesNotApplyUntilTheIdIsCommitted(t *testing.T) {
	settingsFile(t)
	queueSettings(func(s *settingsState) { s.Model = "sonnet" })
	waitSettings()

	a := New("")
	started := modelRestartChat(t, a, "sonnet")
	a.openSettings()
	if a.settingsForm.modelChoice != "sonnet" || a.settingsForm.modelCustom != "" {
		t.Fatalf("form starts %q/%q", a.settingsForm.modelChoice, a.settingsForm.modelCustom)
	}

	a.settingsForm.modelChoice = "custom"
	a.onModelChoiceChanged()

	if a.cfg.Model != "sonnet" {
		t.Fatalf("selecting custom applied %q", a.cfg.Model)
	}
	waitSettings()
	if got := loadSettings().Model; got != "sonnet" {
		t.Fatalf("saved model became %q", got)
	}
	if !a.settingsOpen {
		t.Fatal("the modal must stay open")
	}
	if a.settingsForm.modelCustom != "" {
		t.Fatalf("the draft changed to %q", a.settingsForm.modelCustom)
	}
	select {
	case opts := <-started:
		t.Fatalf("selecting custom restarted a sidecar with %q", opts.Model)
	case <-time.After(100 * time.Millisecond):
	}
}

// TestInvalidCustomModelIdsAreRefused covers empty, whitespace and control
// characters: the modal stays open with the reason and nothing is applied.
func TestInvalidCustomModelIdsAreRefused(t *testing.T) {
	ids := []string{"", "   ", "foo bar", "tab\there", "line\nbreak"}
	for i, id := range ids {
		settingsFile(t)
		queueSettings(func(s *settingsState) { s.Model = "old-model" })
		waitSettings()

		a := New("")
		started := modelRestartChat(t, a, "old-model")
		a.openSettings()
		a.settingsForm.modelChoice = "custom"
		a.settingsForm.modelCustom = id

		if a.applySettingsModel() {
			t.Fatalf("id %d (%q) was accepted", i, id)
		}
		if a.cfg.Model != "old-model" {
			t.Fatalf("id %d (%q) changed the model to %q", i, id, a.cfg.Model)
		}
		if a.settingsForm.modelErr == "" {
			t.Fatalf("id %d (%q) left no reason", i, id)
		}
		if !a.settingsOpen {
			t.Fatalf("id %d (%q) closed the modal", i, id)
		}
		waitSettings()
		if got := loadSettings().Model; got != "old-model" {
			t.Fatalf("id %d (%q) saved %q", i, id, got)
		}
		select {
		case opts := <-started:
			t.Fatalf("id %d (%q) restarted a sidecar with %q", i, id, opts.Model)
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// TestInvalidCustomModelIdShowsAnInlineError renders the refusal where the
// person typed the id.
func TestInvalidCustomModelIdShowsAnInlineError(t *testing.T) {
	settingsFile(t)
	a := New("")
	a.cfg.Model = "sonnet"
	a.openSettings()
	a.settingsForm.modelChoice = "custom"
	a.settingsForm.modelCustom = "foo bar"
	if a.applySettingsModel() {
		t.Fatal("an id with a space was accepted")
	}

	tt := ui.NewTester(a.View, 1200, 800)
	if !tt.HasText("模型 id 不能包含空格") {
		t.Fatalf("inline error missing: %q", tt.Texts())
	}
	if !tt.HasText("model id") {
		t.Fatalf("the custom field closed: %q", tt.Texts())
	}
}

// TestFilePickerListsTheDirectoryOffTheUIThread opens the chooser and lets
// the worker's listing land on the UI thread.
func TestFilePickerListsTheDirectoryOffTheUIThread(t *testing.T) {
	settingsFile(t)
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "web"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "hc"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	a := New("")
	posted := make(chan func(), 1)
	a.post = func(fn func()) { posted <- fn }
	a.cfg.HCPath = filepath.Join(dir, "hc")

	a.openFilePicker(pathTargetHC)
	p := &a.settingsForm.picker
	if !p.loading {
		t.Fatal("the chooser must list on a worker")
	}
	if len(p.entries) != 0 {
		t.Fatalf("the frame listed %d entries", len(p.entries))
	}

	select {
	case fn := <-posted:
		fn()
	case <-time.After(2 * time.Second):
		t.Fatal("the listing never landed")
	}

	if p.loading || p.err != "" {
		t.Fatalf("loading=%v err=%q", p.loading, p.err)
	}
	if len(p.entries) != 2 {
		t.Fatalf("entries %+v", p.entries)
	}
	if p.entries[0].Name != "web" || !p.entries[0].Dir {
		t.Fatalf("first entry %+v", p.entries[0])
	}
	if p.entries[1].Name != "hc" || p.entries[1].Dir {
		t.Fatalf("second entry %+v", p.entries[1])
	}
}

// TestFilePickerDropsAListingFromBeforeItMoved keeps the chooser showing
// the directory the person is in, not the one they left.
func TestFilePickerDropsAListingFromBeforeItMoved(t *testing.T) {
	settingsFile(t)
	a := New("")
	p := &a.settingsForm.picker
	p.open, p.dir, p.seq, p.loading = true, "/srv/app", 2, true

	a.applyFilePickerListing(1, []pathEntry{{Name: "stale"}}, nil)
	if !p.loading || len(p.entries) != 0 {
		t.Fatalf("a stale listing landed: %+v", p)
	}

	a.applyFilePickerListing(2, []pathEntry{{Name: "fresh"}}, nil)
	if p.loading || p.err != "" || len(p.entries) != 1 || p.entries[0].Name != "fresh" {
		t.Fatalf("fresh listing = %+v", p)
	}

	p.open = false
	a.applyFilePickerListing(2, []pathEntry{{Name: "after-close"}}, nil)
	if len(p.entries) != 1 || p.entries[0].Name != "fresh" {
		t.Fatalf("a closed chooser changed: %+v", p)
	}
}

// TestFilePickerVirtualizesALargeDirectory proves the chooser builds only
// the rows in view, keyed by their paths.
func TestFilePickerVirtualizesALargeDirectory(t *testing.T) {
	settingsFile(t)
	a := New("")
	a.settingsForm.picker = filePickerState{
		open:    true,
		target:  pathTargetHC,
		dir:     "/srv/app",
		entries: fakeEntries(10000),
	}

	tt := ui.NewTester(a.View, 1200, 800)
	p := &a.settingsForm.picker
	if p.builtRows == 0 {
		t.Fatal("the list built no rows")
	}
	if p.builtRows > 100 {
		t.Fatalf("built %d rows of 10000", p.builtRows)
	}
	if !tt.HasText("entry-00000") {
		t.Fatalf("first row missing: %q", tt.Texts())
	}
	if tt.HasText("entry-09999") {
		t.Fatal("the last row was built off screen")
	}
	// Row 0 is "..", which stands for the parent; the entries follow.
	if got := p.list.Key(0); got != "/srv" {
		t.Fatalf("key(0) = %v", got)
	}
	if got := p.list.Key(1); got != "/srv/app/entry-00000" {
		t.Fatalf("key(1) = %v", got)
	}
}
