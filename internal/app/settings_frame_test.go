package app

import (
	"image"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/i18n"
	"jijm/internal/remote"
)

func TestSettingsFrameNavSwitchesOneSectionAtATime(t *testing.T) {
	a := managementFixture("settings", "light")
	tt := ui.NewTester(a.View, float32(900), float32(900))
	tt.Frame()
	if _, ok := tt.Find("theme"); !ok {
		t.Fatalf("default page is not 外观: %q", tt.Texts())
	}
	settingsGoTo(t, tt, "notifications")
	if _, ok := tt.Find("notifications"); !ok {
		t.Fatalf("notifications page missing: %q", tt.Texts())
	}
	if _, ok := tt.Find("interface font"); ok {
		t.Fatal("the appearance page stayed visible after switching")
	}
	settingsGoTo(t, tt, "paths")
	if _, ok := tt.Find("hc path"); !ok {
		t.Fatalf("paths page missing: %q", tt.Texts())
	}
	if _, ok := tt.Find("theme"); ok {
		t.Fatal("two pages draw at the same time")
	}
}

func TestSettingsFrameAppearanceShowsModelFontsAndSizes(t *testing.T) {
	a := managementFixture("settings", "light")
	tt := ui.NewTester(a.View, float32(900), float32(900))
	tt.Frame()
	if _, ok := tt.Find("language"); !ok {
		t.Fatalf("language controls missing: %q", tt.Texts())
	}
	if _, ok := tt.Find("theme"); !ok {
		t.Fatalf("theme controls missing: %q", tt.Texts())
	}
	if _, ok := tt.Find("interface font"); !ok {
		t.Fatalf("font rows missing: %q", tt.Texts())
	}
	if _, ok := tt.Find("overall text size"); !ok {
		t.Fatalf("text size rows missing: %q", tt.Texts())
	}
	for _, heading := range []string{"Language & theme", "Fonts", "Font size"} {
		if !tt.HasText(heading) {
			t.Fatalf("group heading %q missing: %q", heading, tt.Texts())
		}
	}
}

func TestSettingsFramePathsShowsProgramPaths(t *testing.T) {
	settingsFile(t)
	a := managementFixture("settings", "light")
	a.openSettings()
	tt := ui.NewTester(a.View, float32(900), float32(900))
	tt.Frame()
	settingsGoTo(t, tt, "paths")
	requireSidebarRect(t, tt, "hc path")
	if !tt.HasText("Paths") || tt.HasText("GitHub") || tt.HasText("gh path") {
		t.Fatalf("unexpected paths: %q", tt.Texts())
	}
}

func TestSettingsFrameConnectionsShowsMobileAndHosts(t *testing.T) {
	a := managementFixture("settings", "light")
	tt := ui.NewTester(a.View, float32(900), float32(900))
	tt.Frame()
	settingsGoTo(t, tt, "connections")
	for _, want := range []string{"mobile port", "Remote hosts", "No hosts"} {
		if _, ok := tt.Find(want); !ok {
			t.Fatalf("%q missing from the connections page: %q", want, tt.Texts())
		}
	}
	for _, heading := range []string{"Mobile", "Remote hosts"} {
		if !tt.HasText(heading) {
			t.Fatalf("group heading %q missing: %q", heading, tt.Texts())
		}
	}
}

func TestSettingsFrameMachinesGroupsProjectsByMachine(t *testing.T) {
	a := managementFixture("settings", "light")
	tt := ui.NewTester(a.View, float32(1180), float32(1400))
	tt.Frame()
	settingsGoTo(t, tt, "machines")
	for _, label := range []string{
		"machine group local",
		"machine group devbox",
		"machine group build-machine",
		"project row jijm",
		"project row design-system",
		"machine new project devbox",
	} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("%s missing on machines page: %q", label, tt.Texts())
		}
	}
	local := requireSidebarRect(t, tt, "machine group local")
	devbox := requireSidebarRect(t, tt, "machine group devbox")
	jijm := requireSidebarRect(t, tt, "project row jijm")
	design := requireSidebarRect(t, tt, "project row design-system")
	if !(local.Y < jijm.Y && jijm.Y < devbox.Y && devbox.Y < design.Y) {
		t.Fatalf("projects not nested under their machine: local %+v jijm %+v devbox %+v design %+v", local, jijm, devbox, design)
	}

	tt.Advance(400 * time.Millisecond)
	tt.Frame()
	if dir := os.Getenv("JIJM_DESK_SHOTS"); dir != "" {
		saveShotCrop(t, filepath.Join(dir, "settings-machines.png"), tt, image.Rect(0, 0, 1180, 900))
	}
	// The per-machine + opens the new-project form inline in that group.
	if err := tt.Click("machine new project devbox"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if a.settingsForm.section != settingsSectionMachines || !a.projectCreating || a.projectForm.Machine != "devbox" {
		t.Fatalf("new project on devbox not preselected: section=%v creating=%v form=%+v", a.settingsForm.section, a.projectCreating, a.projectForm)
	}
	if _, ok := tt.Find("new project form"); !ok {
		t.Fatalf("new project form missing after machine plus: %q", tt.Texts())
	}
	editor := requireSidebarRect(t, tt, "project editor 新建项目")
	group := requireSidebarRect(t, tt, "machine group devbox")
	if editor.X < group.X || editor.X+editor.W > group.X+group.W ||
		editor.Y < group.Y || editor.Y+editor.H > group.Y+group.H {
		t.Fatalf("inline create form is not inside its machine group: editor=%+v group=%+v", editor, group)
	}
	if _, ok := tt.Find("machine"); ok {
		t.Fatalf("inline create form should not repeat the machine chooser: %q", tt.Texts())
	}
	if _, ok := tt.Find("settings nav projects"); ok {
		t.Fatal("the Projects nav item is still present next to Machines")
	}
}

func TestSettingsFrameBackCommitsMobileDraft(t *testing.T) {
	settingsFile(t)
	a := New("")
	a.localMobile.answer = func(req remote.LocalMobileRequest) (remote.LocalMobileResult, error) {
		state := remote.LocalMobileState{Enabled: true, Port: 47123}
		if req.Action == "port" {
			state.Port = req.Port
		}
		return remote.LocalMobileResult{State: state}, nil
	}
	a.mobile.Port = 47123
	a.post = func(func()) {}
	a.openSettings()
	tt := ui.NewTester(a.View, float32(1200), float32(800))
	tt.Frame()
	settingsGoTo(t, tt, "connections")
	if err := tt.Click("mobile port"); err != nil {
		t.Fatal(err)
	}
	tt.Command("selectAll")
	tt.Type("47124")
	tt.Frame()
	if a.mobile.Port != 47123 {
		t.Fatalf("typing applied before commit: %d", a.mobile.Port)
	}
	if err := tt.Click("close settings"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.settingsOpen || a.mobile.Port != 47124 {
		t.Fatalf("Back open=%v port=%d", a.settingsOpen, a.mobile.Port)
	}
}

func TestSettingsFrameEscapeClosesWithoutAnOverlay(t *testing.T) {
	a := managementFixture("settings", "light")
	a.openSettings()
	tt := ui.NewTester(a.View, float32(900), float32(900))
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.settingsOpen {
		t.Fatal("Escape did not close the settings frame")
	}
	if _, ok := tt.Find("settings frame"); ok {
		t.Fatal("the settings frame still draws after Escape")
	}
}

func TestSettingsFramePickerDrawsAboveFrame(t *testing.T) {
	settingsFile(t)
	a := managementFixture("settings", "light")
	a.post = func(func()) {}
	a.openSettingsFilePicker(pathTargetHC)
	a.pathPicker.loading = false
	tt := ui.NewTester(a.View, float32(900), float32(900))
	tt.Frame()
	frame, frameOK := tt.Find("settings frame")
	picker, pickerOK := tt.Find("path picker dialog")
	if !frameOK || !pickerOK || picker.W <= 0 || picker.H <= 0 {
		t.Fatalf("frame=%+v picker=%+v", frame, picker)
	}
	if !a.settingsOpen || !a.pathPicker.open {
		t.Fatal("the picker or its settings frame closed")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.pathPicker.open || !a.settingsOpen {
		t.Fatalf("Escape picker=%v settings=%v", a.pathPicker.open, a.settingsOpen)
	}
}

func TestSettingsFormStopsGrowingAtReadableWidth(t *testing.T) {
	a := managementFixture("settings", "light")
	tt := ui.NewTester(a.View, float32(1528), float32(960))
	tt.Frame()
	frame, frameOK := tt.Find("settings frame")
	form, formOK := tt.Find("settings form")
	if !frameOK || !formOK {
		t.Fatalf("frame=%+v form=%+v", frame, form)
	}
	if form.W > settingsContentWidth+0.5 {
		t.Fatalf("form width=%v, want at most %v", form.W, settingsContentWidth)
	}
	if math.Abs(float64((form.X+form.W/2)-(frame.X+frame.W/2))) > 1 {
		t.Fatalf("form is not centered in the page: form=%+v frame=%+v", form, frame)
	}
	if frame.W <= form.W+100 {
		t.Fatalf("the capped form left no empty space: form=%+v frame=%+v", form, frame)
	}
}

func TestSettingsLanguageSwitchesBetweenZHCNAndEN(t *testing.T) {
	settingsFile(t)
	prev := i18n.Current()
	t.Cleanup(func() { i18n.Set(prev) })
	i18n.Set(i18n.LangEN)

	a := managementFixture("settings", "light")
	tt := ui.NewTester(a.View, float32(900), float32(900))
	tt.Frame()
	if !tt.HasText("Language & theme") {
		t.Fatalf("expected English heading, got %v", tt.Texts())
	}

	a.settingsForm.language = "zh-CN"
	a.applySettingsLanguage()
	a.publishUI()
	tt.Frame()
	if !tt.HasText("语言与外观") || !tt.HasText("外观") {
		t.Fatalf("expected Chinese headings after switching to zh-CN, got %v", tt.Texts())
	}
	waitSettings()
	if got := loadSettings().Language; got != "zh-CN" {
		t.Fatalf("saved language = %q, want zh-CN", got)
	}

	a.settingsForm.language = "en"
	a.applySettingsLanguage()
	a.publishUI()
	tt.Frame()
	if !tt.HasText("Language & theme") {
		t.Fatalf("expected English heading after switching back to en, got %v", tt.Texts())
	}
}

func englishUI(t *testing.T) {
	t.Helper()
	prev := i18n.Current()
	i18n.Set(i18n.LangEN)
	t.Cleanup(func() { i18n.Set(prev) })
}
