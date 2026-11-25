package app

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestSettingsFrameReplacesChatAndKeepsSidebar(t *testing.T) {
	a := managementFixture("settings", "light")
	tt := ui.NewTester(a.View, 900, 900)
	tt.Frame()
	for _, want := range []string{"settings frame", "settings header", "settings nav", "window cell"} {
		if _, ok := tt.Find(want); !ok {
			t.Fatalf("%q missing from the settings frame: %q", want, tt.Texts())
		}
	}
	if _, ok := tt.Find("chat header"); ok {
		t.Fatal("the chat header still draws under the settings frame")
	}
	if _, ok := tt.Find("settings dialog"); ok {
		t.Fatal("settings opened as a modal dialog")
	}
}

func TestSettingsFrameNavSwitchesOneSectionAtATime(t *testing.T) {
	a := managementFixture("settings", "light")
	tt := ui.NewTester(a.View, 900, 900)
	tt.Frame()
	if _, ok := tt.Find("model"); !ok {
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
	if _, ok := tt.Find("model"); ok {
		t.Fatal("two pages draw at the same time")
	}
}

func TestSettingsFrameAppearanceShowsModelFontsAndSizes(t *testing.T) {
	a := managementFixture("settings", "light")
	tt := ui.NewTester(a.View, 900, 900)
	tt.Frame()
	if _, ok := tt.Find("model"); !ok {
		t.Fatalf("model controls missing: %q", tt.Texts())
	}
	if _, ok := tt.Find("interface font"); !ok {
		t.Fatalf("font rows missing: %q", tt.Texts())
	}
	if _, ok := tt.Find("interface text size"); !ok {
		t.Fatalf("text size rows missing: %q", tt.Texts())
	}
	for _, heading := range []string{"模型与主题", "字体", "文字大小"} {
		if !tt.HasText(heading) {
			t.Fatalf("group heading %q missing: %q", heading, tt.Texts())
		}
	}
}

func TestSettingsFramePathsShowsProgramAndGitHub(t *testing.T) {
	settingsFile(t)
	a := managementFixture("settings", "light")
	a.openSettings()
	tt := ui.NewTester(a.View, 900, 900)
	tt.Frame()
	settingsGoTo(t, tt, "paths")
	for _, want := range []string{"hc path", "gh path"} {
		if _, ok := tt.Find(want); !ok {
			t.Fatalf("%q missing from the paths page: %q", want, tt.Texts())
		}
	}
	for _, heading := range []string{"程序位置", "GitHub"} {
		if !tt.HasText(heading) {
			t.Fatalf("group heading %q missing: %q", heading, tt.Texts())
		}
	}
}

func TestSettingsFrameConnectionsShowsMobileAndHosts(t *testing.T) {
	a := managementFixture("settings", "light")
	tt := ui.NewTester(a.View, 900, 900)
	tt.Frame()
	settingsGoTo(t, tt, "connections")
	for _, want := range []string{"mobile port", "远端 host", "还没有添加远端 host"} {
		if _, ok := tt.Find(want); !ok {
			t.Fatalf("%q missing from the connections page: %q", want, tt.Texts())
		}
	}
	for _, heading := range []string{"移动端", "远端 host"} {
		if !tt.HasText(heading) {
			t.Fatalf("group heading %q missing: %q", heading, tt.Texts())
		}
	}
}

func TestSettingsFrameBackCommitsMobileDraft(t *testing.T) {
	settingsFile(t)
	a := New("")
	a.mobileHost.Config.Port = 47123
	a.post = func(func()) {}
	a.openSettings()
	tt := ui.NewTester(a.View, 1200, 800)
	tt.Frame()
	settingsGoTo(t, tt, "connections")
	if err := tt.Click("mobile port"); err != nil {
		t.Fatal(err)
	}
	tt.Command("selectAll")
	tt.Type("47124")
	tt.Frame()
	if a.mobileHost.Config.Port != 47123 {
		t.Fatalf("typing applied before commit: %d", a.mobileHost.Config.Port)
	}
	if err := tt.Click("close settings"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.settingsOpen || a.mobileHost.Config.Port != 47124 {
		t.Fatalf("Back open=%v port=%d", a.settingsOpen, a.mobileHost.Config.Port)
	}
}

func TestSettingsFrameEscapeClosesWithoutAnOverlay(t *testing.T) {
	a := managementFixture("settings", "light")
	a.openSettings()
	tt := ui.NewTester(a.View, 900, 900)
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
	tt := ui.NewTester(a.View, 900, 900)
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

func TestSettingsFrameResponsiveAt820x520(t *testing.T) {
	a := managementFixture("settings", "light")
	tt := ui.NewTester(a.View, 820, 520)
	tt.Frame()
	frame, frameOK := tt.Find("settings frame")
	nav, navOK := tt.Find("settings nav")
	content, contentOK := tt.Find("settings content")
	window, windowOK := tt.Find("window cell")
	if !frameOK || !navOK || !contentOK || !windowOK {
		t.Fatalf("frame=%+v nav=%+v content=%+v window=%+v", frame, nav, content, window)
	}
	if frame.X < window.X+window.W-1 {
		t.Fatalf("settings frame overlaps the sidebar: frame=%+v sidebar=%+v", frame, window)
	}
	if nav.X < frame.X-1 || nav.X+nav.W > frame.X+frame.W+1 ||
		content.X < frame.X-1 || content.X+content.W > frame.X+frame.W+1 {
		t.Fatalf("nav/content leave the frame: frame=%+v nav=%+v content=%+v", frame, nav, content)
	}
	if content.Y < nav.Y+nav.H-1 {
		t.Fatalf("nav and form overlap: nav=%+v content=%+v", nav, content)
	}
	if content.Y+content.H > frame.Y+frame.H+1 {
		t.Fatalf("form leaves the frame: frame=%+v content=%+v", frame, content)
	}
	if nav.H > 47 {
		t.Fatalf("responsive nav wrapped to more than one row: %+v", nav)
	}
	var rowY float32
	for _, section := range []string{"appearance", "notifications", "paths", "connections", "about"} {
		item, ok := tt.Find("settings nav " + section)
		if !ok {
			t.Fatalf("responsive nav is missing %s: %q", section, tt.Texts())
		}
		if rowY == 0 {
			rowY = item.Y
		} else if item.Y != rowY {
			t.Fatalf("responsive nav split onto another row at %s: %+v", section, item)
		}
	}
}

func TestSettingsFormStopsGrowingAtReadableWidth(t *testing.T) {
	a := managementFixture("settings", "light")
	tt := ui.NewTester(a.View, 1528, 960)
	tt.Frame()
	frame, frameOK := tt.Find("settings frame")
	form, formOK := tt.Find("settings form")
	content, contentOK := tt.Find("settings content")
	if !frameOK || !formOK || !contentOK {
		t.Fatalf("frame=%+v form=%+v content=%+v", frame, form, content)
	}
	if form.W > settingsFormMaxWidth+0.5 {
		t.Fatalf("form width=%v, want at most %v", form.W, settingsFormMaxWidth)
	}
	if form.X < content.X-1 || form.X > content.X+1 {
		t.Fatalf("form is not left aligned in its scroll pane: form=%+v content=%+v", form, content)
	}
	if content.W <= form.W+100 {
		t.Fatalf("the capped form left no empty space: form=%+v content=%+v", form, content)
	}
}
