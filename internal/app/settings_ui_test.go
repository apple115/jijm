package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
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
		tt := ui.NewTester(func() {
			c := ui.Current()
			a.applyTheme()
			dark = c.Theme().Dark
			ui.Column()
		}, float32(200), float32(100))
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

	tt := ui.NewTester(a.View, float32(1200), float32(800))
	tt.Frame()

	for _, want := range []string{"Settings", "language", "theme", "settings nav paths"} {
		if _, ok := tt.Find(want); !ok {
			t.Errorf("%q missing from the settings frame: %q", want, tt.Texts())
		}
	}
	if !tt.HasText("Follow system") {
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

	tt := ui.NewTester(a.View, float32(1200), float32(800))
	tt.Frame()
	for _, want := range []string{"hc file picker", "hc entry hc", "hc entry elsewhere"} {
		if _, ok := tt.Find(want); !ok {
			t.Errorf("%q missing from the chooser: %q", want, tt.Texts())
		}
	}
}

func TestClaudePathSavesAndRendersReadOnly(t *testing.T) {
	settingsFile(t)
	dir := t.TempDir()
	claudeBin := filepath.Join(dir, "claude")
	if err := os.WriteFile(claudeBin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	a := New("")
	if !a.applyPath(pathTargetClaude, claudeBin) {
		t.Fatal("a valid claude path was rejected")
	}
	if a.cfg.ClaudePath != claudeBin {
		t.Fatalf("cfg claude=%q", a.cfg.ClaudePath)
	}
	if len(a.notices) != 1 || a.notices[0].isErr || !strings.Contains(a.notices[0].text, "restart jijm to take effect") {
		t.Fatalf("notices %+v", a.notices)
	}

	waitSettings()
	got := loadSettings()
	if got.ClaudePath != claudeBin {
		t.Fatalf("saved claude=%q", got.ClaudePath)
	}

	a.openSettings()
	tt := ui.NewTester(a.View, float32(1200), float32(800))
	tt.Frame()
	settingsGoTo(t, tt, "paths")
	if _, ok := tt.Find("claude path"); !ok {
		t.Errorf("claude path missing from the paths section: %q", tt.Texts())
	}

	if err := tt.Click("claude path"); err != nil {
		t.Fatal(err)
	}
	tt.Type("typed-by-hand")
	tt.Frame()
	if a.cfg.ClaudePath != claudeBin {
		t.Fatalf("a read-only claude field accepted typing: %q", a.cfg.ClaudePath)
	}
	if strings.Contains(strings.Join(tt.Texts(), "\n"), "typed-by-hand") {
		t.Fatal("the typed text reached the claude field")
	}
}

func TestClaudeFilePickerSavesAnExecutable(t *testing.T) {
	settingsFile(t)
	dir := t.TempDir()
	claudeBin := filepath.Join(dir, "claude")
	if err := os.WriteFile(claudeBin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	a := New("")
	a.cfg.ClaudePath = claudeBin
	a.openFilePicker(pathTargetClaude)

	p := &a.settingsForm.picker
	if p.target != pathTargetClaude || p.dir != dir {
		t.Fatalf("picker target=%q dir=%q", p.target, p.dir)
	}
	a.filePickerSelect("claude")
	a.confirmFilePicker()

	if p.open {
		t.Fatal("the picker must close after a valid choice")
	}
	if a.cfg.ClaudePath != claudeBin {
		t.Fatalf("applied claude %q", a.cfg.ClaudePath)
	}
	waitSettings()
	if got := loadSettings().ClaudePath; got != claudeBin {
		t.Fatalf("saved claude %q", got)
	}
}

func TestDetectAndResetPathUseAutodetect(t *testing.T) {
	settingsFile(t)
	oldClaude := findClaudePath
	t.Cleanup(func() { findClaudePath = oldClaude })
	dir := t.TempDir()
	claudeBin := filepath.Join(dir, "claude")
	if err := os.WriteFile(claudeBin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	findClaudePath = func() string { return claudeBin }

	a := New("")
	a.cfg.ClaudePath = "/wrong/claude"
	a.detectPath(pathTargetClaude)
	if a.cfg.ClaudePath != claudeBin {
		t.Fatalf("detect claude=%q", a.cfg.ClaudePath)
	}

	a.resetPath(pathTargetClaude)
	if a.cfg.ClaudePath != "" {
		t.Fatalf("reset claude=%q", a.cfg.ClaudePath)
	}
	waitSettings()
	if got := loadSettings().ClaudePath; got != "" {
		t.Fatalf("saved reset claude=%q", got)
	}
}

// TestInvalidCustomModelIdShowsAnInlineError records the refusal reason on the form.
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
	if a.settingsForm.modelErr != "Model ID cannot contain spaces" {
		t.Fatalf("inline error = %q", a.settingsForm.modelErr)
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

	tt := ui.NewTester(a.View, float32(1200), float32(800))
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

// TestInvalidCustomModelIdsAreRefused covers the custom model field: an
// unusable id is refused with the reason left for the view to show, and
// neither the applied model nor the saved setting changes.
func TestInvalidCustomModelIdsAreRefused(t *testing.T) {
	ids := []string{"", "   ", "foo bar", "tab\there", "line\nbreak"}
	for i, id := range ids {
		settingsFile(t)
		queueSettings(func(s *settingsState) { s.Model = "old-model" })
		waitSettings()

		a := New("")
		a.cfg.Model = "old-model"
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
	}
}

// TestSelectingCustomDoesNotApplyUntilTheIdIsCommitted covers the model
// Select: choosing "custom" only reveals the id field, so the applied and
// saved model stay where they were until an id is committed.
func TestSelectingCustomDoesNotApplyUntilTheIdIsCommitted(t *testing.T) {
	settingsFile(t)
	queueSettings(func(s *settingsState) { s.Model = "sonnet" })
	waitSettings()

	a := New("")
	a.cfg.Model = "sonnet"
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
}
