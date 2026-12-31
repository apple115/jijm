package app

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/hc"
	jui "jijm/internal/ui"
)

func uxProject2Dialog(t *testing.T) *App {
	t.Helper()
	a := New("")
	a.projects = testProjects()
	a.projectsLoaded = true
	openProjectSettingsForTest(a)
	a.projectCreating = true
	a.projectForm = projectForm{Machine: "local"}
	a.hc = hc.New(hc.Options{})
	t.Cleanup(func() { a.hc.Close() })
	return a
}

func TestUxProject2CreateValidationIsInline(t *testing.T) {
	a := uxProject2Dialog(t)
	tt := ui.NewTester(a.View, float32(1000), float32(760))
	tt.Frame()

	// A fresh form is clean: no required errors before any interaction.
	if tt.HasText("Name required") || tt.HasText("Path required") {
		t.Fatalf("fresh form showed errors: %q", tt.Texts())
	}
	if !tt.HasText("Select directory") {
		t.Fatalf("directory picker affordance missing: %q", tt.Texts())
	}
	info, ok := tt.AccessNamed("create project")
	if !ok || info.Disabled {
		t.Fatalf("create action = %+v, ok=%v; want enabled (click validates)", info, ok)
	}
	// Clicking create on an empty form surfaces each field's error once,
	// inline under its field — not repeated in a bottom reason row.
	a.docsOverride = &fakeDocStore{projects: cloneProjects(a.projects)}
	if err := tt.Click("create project"); err != nil {
		t.Fatalf("click create: %v", err)
	}
	tt.Frame()
	if !tt.HasText("Path required") || !tt.HasText("Name required") {
		t.Fatalf("errors missing after create attempt: %q", tt.Texts())
	}

	a.projectForm.Path = "/srv/app"
	a.projectForm.Name = "jijm"
	a.projectPathEdit.createNameTouched = true
	tt.Frame()
	if !tt.HasText("Name exists") {
		t.Fatalf("duplicate error missing: %q", tt.Texts())
	}
	// Duplicate is shown inline; clicking create refuses without saving.
	if err := tt.Click("create project"); err != nil {
		t.Fatalf("click create (duplicate): %v", err)
	}
	tt.Frame()
	if a.projectSaving || !tt.HasText("Name exists") {
		t.Fatalf("duplicate create saved or lost its error: saving=%v texts=%q", a.projectSaving, tt.Texts())
	}

	a.projectForm.Name = "fresh"
	tt.Frame()
	if info, _ := tt.AccessNamed("create project"); info.Disabled {
		t.Fatalf("a valid form stayed disabled: %q", tt.Texts())
	}

	a.projectForm.Path = "relative/dir"
	tt.Frame()
	if !tt.HasText("Abs path") {
		t.Fatalf("relative path error missing: %q", tt.Texts())
	}
	if err := tt.Click("create project"); err != nil {
		t.Fatalf("click create (relative): %v", err)
	}
	tt.Frame()
	if a.projectSaving || !tt.HasText("Abs path") {
		t.Fatalf("relative-path create saved or lost its error: saving=%v texts=%q", a.projectSaving, tt.Texts())
	}
}

func TestUxProject2CreateNameFollowsDirectory(t *testing.T) {
	a := uxProject2Dialog(t)
	tt := ui.NewTester(a.View, float32(1000), float32(760))
	tt.Frame()

	a.projectForm.Path = "/srv/new-project"
	tt.Frame()
	if a.projectForm.Name != "new-project" {
		t.Fatalf("name = %q, want the directory's base name", a.projectForm.Name)
	}
	if _, ok := tt.AccessNamed("project name"); !ok {
		t.Fatal("name field disappeared after the prefill")
	}
}

func TestUxProject2RenameValidationIsInline(t *testing.T) {
	a := New("")
	a.projects = testProjects()
	a.projectsLoaded = true
	openProjectSettingsForTest(a)
	a.openProjectRename(a.projects[0])

	tt := ui.NewTester(a.View, float32(1000), float32(760))
	tt.Frame()
	a.projectPathEdit.renameName = "docs"
	tt.Frame()
	if !tt.HasText("Name exists") {
		t.Fatalf("duplicate rename error missing: %q", tt.Texts())
	}
	if info, ok := tt.AccessNamed("save project rename"); !ok || !info.Disabled {
		t.Fatalf("save rename = %+v, ok=%v; want disabled", info, ok)
	}

	a.projectPathEdit.renameName = "  "
	tt.Frame()
	if !tt.HasText("Name required") {
		t.Fatalf("empty rename error missing: %q", tt.Texts())
	}

	a.projectPathEdit.renameName = "renamed"
	store := &fakeDocStore{projects: cloneProjects(a.projects)}
	a.docsOverride = store
	posted := make(chan func(), 8)
	a.post = func(fn func()) { posted <- fn }
	a.saveProjectRename()
	waitPosted(t, posted, func() bool { return !a.projectSaving })

	if a.projects[0].Name != "renamed" {
		t.Fatalf("project name = %q", a.projects[0].Name)
	}
	if a.projectPathEdit.renameOpen {
		t.Fatal("a successful rename left the form open")
	}
}

func TestUxProject2PathPickerRecentsAndMachineStatus(t *testing.T) {
	a := New("")
	a.machines = []Machine{{Name: "box", State: "connected"}}
	a.projects = testProjects()
	a.pathPicker = pathPickerState{
		open:  true,
		field: pathPickerProjectPath,
		on:    "box",
		path:  "/srv/current",
		start: "/srv/current",
	}
	a.seedRecents("box")
	if len(a.pathPicker.recent) == 0 || a.pathPicker.recent[0].path != "/srv/app" {
		t.Fatalf("project directories were not seeded: %+v", a.pathPicker.recent)
	}

	tt := ui.NewTester(a.View, float32(1100), float32(720))
	tt.Frame()
	if !tt.HasText("recent paths") {
		t.Fatalf("recent paths heading missing: %q", tt.Texts())
	}
	if !tt.HasText("recent location /srv/app") {
		t.Fatalf("recent project directory missing: %q", tt.Texts())
	}
	if !tt.HasText("box · Connected") {
		t.Fatalf("picker machine status missing: %q", tt.Texts())
	}
	if got := a.machineSummary("box"); got != "box · Connected" {
		t.Fatalf("machineSummary(box) = %q", got)
	}
	if got := a.machineSummary(""); got != "local · Local" {
		t.Fatalf("machineSummary(local) = %q", got)
	}

	a.pathPicker = pathPickerState{
		open:  true,
		field: pathPickerNewWorkerCwd,
		path:  "/srv/work",
		start: "/srv/work",
	}
	a.confirmPathPicker()
	if a.newWorker.Cwd != "/srv/work" {
		t.Fatalf("worker cwd = %q", a.newWorker.Cwd)
	}
	if len(a.pathPicker.recent) == 0 || a.pathPicker.recent[0].path != "/srv/work" {
		t.Fatalf("confirmed directory was not remembered: %+v", a.pathPicker.recent)
	}
}

func TestUxProject2ProjectFormShowsMachineStatus(t *testing.T) {
	a := uxProject2Dialog(t)
	a.machines = []Machine{{Name: "box", State: "needs_login"}}
	a.projectForm = projectForm{Machine: "box", Name: "remote", Path: "/srv/remote"}
	a.projectPathEdit.createNameTouched = true

	tt := ui.NewTester(a.View, float32(1000), float32(760))
	tt.Frame()
	if !tt.HasText(machineStatusWord("needs_login")) {
		t.Fatalf("machine status missing from the project form: %q", tt.Texts())
	}
}

func TestUxProject2PathPickerInvalidPathIsInline(t *testing.T) {
	a := New("")
	a.newWorker.Cwd = "relative/path"
	a.openPathPicker(pathPickerNewWorkerCwd, "")
	if !strings.Contains(a.pathPicker.err, "Not absolute") {
		t.Fatalf("open error = %q", a.pathPicker.err)
	}
	tt := ui.NewTester(a.View, float32(1100), float32(720))
	tt.Frame()
	if !tt.HasText(`Not absolute: "relative/path"`) {
		t.Fatalf("inline path error missing: %q", tt.Texts())
	}
	if info, ok := tt.AccessNamed("choose path"); !ok || !info.Disabled {
		t.Fatalf("confirm = %+v, ok=%v; want disabled", info, ok)
	}
}

func TestUxProject2SettingsFileRefusalStaysInPlace(t *testing.T) {
	dir := t.TempDir()
	bad := filepath.Join(dir, "hc")
	if err := os.WriteFile(bad, []byte("not executable"), 0o644); err != nil {
		t.Fatal(err)
	}

	a := New("")
	a.settingsOpen = true
	a.cfg.HCPath = bad
	a.post = func(func()) {}
	a.openSettingsFilePicker(pathTargetHC)
	a.pathPicker.loading = false
	a.pathPicker.err = ""

	if a.pathPicker.field != pathPickerHCPath || a.pathPicker.mode != pathPickerModeFile {
		t.Fatalf("settings picker = %+v", a.pathPicker)
	}
	if !a.settingsForm.picker.open || a.settingsForm.picker.target != pathTargetHC {
		t.Fatalf("mirrored settings chooser = %+v", a.settingsForm.picker)
	}

	a.confirmPathPicker()
	if !a.pathPicker.open {
		t.Fatal("a refused file closed the picker")
	}
	if !strings.Contains(a.pathPicker.fieldErr, "not executable") {
		t.Fatalf("field error = %q", a.pathPicker.fieldErr)
	}
	if a.cfg.HCPath != bad {
		t.Fatalf("a refused file changed the configured path to %q", a.cfg.HCPath)
	}

	tt := ui.NewTester(a.View, float32(1200), float32(800))
	tt.Frame()
	if !tt.HasText(a.pathPicker.fieldErr) {
		t.Fatalf("inline file error missing: %q", tt.Texts())
	}
	if info, ok := tt.AccessNamed("choose path"); !ok || !info.Disabled {
		t.Fatalf("confirm = %+v, ok=%v; want disabled", info, ok)
	}
}

func TestUxProject2SettingsBrowseUsesTheSharedPicker(t *testing.T) {
	dir := t.TempDir()
	hcPath := filepath.Join(dir, "hc")
	if err := os.WriteFile(hcPath, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	a := New("")
	a.settingsOpen = true
	a.cfg.HCPath = hcPath
	a.post = func(func()) {}
	tt := ui.NewTester(a.View, float32(1200), float32(800))
	tt.Frame()
	settingsGoTo(t, tt, "paths")
	managementScrollSettings(t, tt, 1000)

	if err := tt.Click("browse hc"); err != nil {
		t.Fatal(err)
	}
	if !a.pathPicker.open || a.pathPicker.field != pathPickerHCPath {
		t.Fatalf("settings browse did not open the shared picker: %+v", a.pathPicker)
	}
	if !a.settingsForm.picker.open || !a.settingsForm.picker.linked {
		t.Fatalf("mirror = %+v", a.settingsForm.picker)
	}
	if a.settingsForm.picker.dir != dir {
		t.Fatalf("mirror dir = %q, want %q", a.settingsForm.picker.dir, dir)
	}

	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.pathPicker.open || a.settingsForm.picker.open {
		t.Fatalf("Escape left a chooser open: picker=%v mirror=%v",
			a.pathPicker.open, a.settingsForm.picker.open)
	}
	if !a.settingsOpen {
		t.Fatal("closing the picker closed the settings dialog")
	}
}

func contrastRatio(a, b style.Color) float64 {
	lum := func(c style.Color) float64 {
		channel := func(v uint8) float64 {
			s := float64(v) / 255
			if s <= 0.03928 {
				return s / 12.92
			}
			return math.Pow((s+0.055)/1.055, 2.4)
		}
		return 0.2126*channel(c.R) + 0.7152*channel(c.G) + 0.0722*channel(c.B)
	}
	hi, lo := lum(a), lum(b)
	if hi < lo {
		hi, lo = lo, hi
	}
	return (hi + 0.05) / (lo + 0.05)
}

func TestUxProject2SettingsActionContrast(t *testing.T) {
	for name, theme := range map[string]*ui.Theme{"light": jui.LightAppearance, "dark": jui.DarkAppearance} {
		idle := jui.ActionInk(theme, false)
		muted := theme.TextMuted
		if got, want := contrastRatio(idle, theme.Background), contrastRatio(muted, theme.Background); got <= want {
			t.Errorf("%s: idle ink %.2f is not above muted %.2f", name, got, want)
		}
		if got := contrastRatio(idle, theme.Background); got < 4.5 {
			t.Errorf("%s: idle ink contrast %.2f is below 4.5:1", name, got)
		}
		if got := jui.ActionInk(theme, true); got != theme.Text {
			t.Errorf("%s: hover ink = %+v, want body text", name, got)
		}
		if got := contrastRatio(jui.ActionInk(theme, true), theme.Background); got < 7 {
			t.Errorf("%s: hover ink contrast %.2f is below 7:1", name, got)
		}
	}
}
