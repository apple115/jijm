package app

import (
	"strconv"
	"testing"

	"github.com/egoist/mygo/ui"
)

// updateSettingsFixture opens Settings and lands on its About page, where the
// running version and the update check now live.
func updateSettingsFixture(t *testing.T) (*App, *ui.Tester) {
	t.Helper()
	a := managementFixture("settings", "light")
	a.appVersion = func() string { return "0.1.0" }
	a.post = func(func()) {}
	tt := ui.NewTester(a.View, 900, 900)
	tt.Frame()
	settingsGoTo(t, tt, "about")
	return a, tt
}

// The footer is the design's 36 DIP row: 归档 at the left and the connection
// mark at the right. The version and the update entry belong to About now.
func TestSidebarFooterKeepsArchiveAndConnectionOnly(t *testing.T) {
	for _, width := range []int{380, 480, 980} {
		t.Run(strconv.Itoa(width), func(t *testing.T) {
			a := New("")
			a.appVersion = func() string { return "0.2.0-preview.10" }
			a.updaterEnabled = func() bool { return false }
			a.openUpdater = func() {}
			tt := ui.NewTester(a.View, width, 720)
			tt.Frame()

			footer, ok := tt.Find("sidebar footer row")
			if !ok {
				t.Fatalf("no sidebar footer at %d: %q", width, tt.Texts())
			}
			archive, ok := tt.Find("archive entry")
			if !ok {
				t.Fatalf("no archive entry at %d", width)
			}
			if archive.X < footer.X || archive.X+archive.W > footer.X+footer.W+1 {
				t.Fatalf("archive entry leaves the footer at %d: archive=%+v footer=%+v", width, archive, footer)
			}
			if a.sidebarWidth >= 180 {
				hc, ok := tt.Find("hc status")
				if !ok {
					t.Fatalf("no hc status at %d", width)
				}
				if hc.X < footer.X || hc.X+hc.W > footer.X+footer.W+1 {
					t.Fatalf("hc status leaves the footer at %d: hc=%+v footer=%+v", width, hc, footer)
				}
			}
			if _, ok := tt.Find("check for updates"); ok {
				t.Fatalf("the sidebar still draws the update entry at %d", width)
			}
			if tt.HasText("0.2.0-preview.10") {
				t.Fatalf("the sidebar still prints the version at %d: %q", width, tt.Texts())
			}
			if _, ok := tt.Find("sidebar update hint"); ok {
				t.Fatalf("the sidebar reserves room for an update that is not there at %d", width)
			}
		})
	}
}

func TestSidebarUpdateHintOpensSettingsAbout(t *testing.T) {
	a := New("")
	a.appVersion = func() string { return "0.1.0" }
	a.updateCheck = updateCheckState{available: "0.2.0"}
	a.post = func(func()) {}
	tt := ui.NewTester(a.View, 980, 720)
	tt.Frame()

	hint, ok := tt.Find("sidebar update hint")
	if !ok {
		t.Fatalf("no update hint: %q", tt.Texts())
	}
	if hint.W <= 0 || hint.H <= 0 || hint.X < 0 || hint.X+hint.W > a.sidebarWidth+1 {
		t.Fatalf("update hint leaves the sidebar: hint=%+v sidebar=%v", hint, a.sidebarWidth)
	}
	if tt.HasText("0.2.0") {
		t.Fatalf("the sidebar hint prints the version: %q", tt.Texts())
	}
	if err := tt.Click("sidebar update hint"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.settingsOpen || a.settingsForm.section != settingsSectionAbout {
		t.Fatalf("hint opened settings=%v section=%v", a.settingsOpen, a.settingsForm.section)
	}
	if !tt.HasText("发现新版本 0.2.0") {
		t.Fatalf("settings did not carry the update state: %q", tt.Texts())
	}
}

func TestSidebarUpdateHintFitsTheNarrowRail(t *testing.T) {
	a := New("")
	a.appVersion = func() string { return "0.1.0" }
	a.updateCheck = updateCheckState{available: "0.2.0"}
	tt := ui.NewTester(a.View, 380, 720)
	tt.Frame()

	hint, ok := tt.Find("sidebar update hint")
	if !ok {
		t.Fatalf("no update hint in the narrow rail: %q", tt.Texts())
	}
	if hint.W <= 0 || hint.H <= 0 || hint.X < 0 || hint.X+hint.W > a.sidebarWidth+1 {
		t.Fatalf("update hint leaves the narrow rail: hint=%+v sidebar=%v", hint, a.sidebarWidth)
	}
	if tt.HasText("0.2.0") {
		t.Fatalf("the narrow hint prints the version: %q", tt.Texts())
	}
	if _, ok := tt.Find("hc status"); ok {
		t.Fatal("the narrow footer should keep the connection mark out of the rail")
	}
}

// The hint is the footer's only update signal, so it must be visible ink, not
// the sidebar's remapped accent fill.
func TestSidebarUpdateHintIsVisible(t *testing.T) {
	for _, theme := range []string{"light", "dark"} {
		t.Run(theme, func(t *testing.T) {
			a := New("")
			a.cfg.Theme = theme
			a.appVersion = func() string { return "0.1.0" }
			a.updateCheck = updateCheckState{available: "0.2.0"}
			tt := ui.NewTester(a.View, 980, 720)
			tt.Frame()

			hint, ok := tt.Find("sidebar update hint")
			if !ok {
				t.Fatalf("no update hint: %q", tt.Texts())
			}
			img := tt.Image()
			bg := img.RGBAAt(int(hint.X)-3, int(hint.Y+hint.H/2))
			best := 0
			for y := int(hint.Y); y < int(hint.Y+hint.H); y++ {
				for x := int(hint.X); x < int(hint.X+hint.W); x++ {
					px := img.RGBAAt(x, y)
					for _, d := range []int{int(px.R) - int(bg.R), int(px.G) - int(bg.G), int(px.B) - int(bg.B)} {
						if d < 0 {
							d = -d
						}
						if d > best {
							best = d
						}
					}
				}
			}
			if best < 90 {
				t.Fatalf("update hint is too faint: max channel delta %d against %v", best, bg)
			}
		})
	}
}

func TestSettingsAboutShowsVersionAndUpdateCheck(t *testing.T) {
	_, tt := updateSettingsFixture(t)
	frame, ok := tt.Find("settings frame")
	if !ok {
		t.Fatalf("settings frame missing: %q", tt.Texts())
	}
	for _, want := range []string{"settings version 0.1.0", "settings update", "check for updates"} {
		rect, ok := tt.Find(want)
		if !ok {
			t.Fatalf("%q missing from About: %q", want, tt.Texts())
		}
		if want != "settings version 0.1.0" && rect.X < frame.X {
			t.Fatalf("%q is not in the settings frame: %+v vs %+v", want, rect, frame)
		}
	}
}

func TestSettingsAboutShowsEveryUpdateState(t *testing.T) {
	states := []struct {
		name string
		st   updateCheckState
		want string
		btn  string
	}{
		{"checking", updateCheckState{checking: true}, "正在检查更新…", ""},
		{"failed", updateCheckState{failed: true, err: "network down"}, "暂时无法检查更新", "retry update check"},
		{"up to date", updateCheckState{upToDate: true}, "已是最新版本", ""},
		{"available", updateCheckState{available: "0.2.0"}, "发现新版本 0.2.0", "open update window"},
	}
	for _, state := range states {
		t.Run(state.name, func(t *testing.T) {
			a, tt := updateSettingsFixture(t)
			a.updateCheck = state.st
			tt.Frame()
			if !tt.HasText(state.want) {
				t.Fatalf("About does not show %q: %q", state.want, tt.Texts())
			}
			if state.btn != "" {
				if _, ok := tt.Find(state.btn); !ok {
					t.Fatalf("%s action %q missing: %q", state.name, state.btn, tt.Texts())
				}
			}
			if state.st.checking {
				enabled := 0
				a.updaterEnabled = func() bool { enabled++; return true }
				_ = tt.Click("check for updates")
				if enabled != 0 {
					t.Fatal("the checking state accepted another check")
				}
			}
		})
	}
}

func TestUpdateCheckWithoutFeedToastsFromSettings(t *testing.T) {
	a, tt := updateSettingsFixture(t)
	enabled, opened := 0, 0
	a.updaterEnabled = func() bool { enabled++; return false }
	a.openUpdater = func() { opened++ }
	if enabled != 0 {
		t.Fatalf("drawing a frame asked Enabled %d times", enabled)
	}

	if err := tt.Click("check for updates"); err != nil {
		t.Fatal(err)
	}
	if enabled != 1 {
		t.Fatalf("Enabled calls = %d, want 1", enabled)
	}
	if opened != 0 {
		t.Fatalf("opened the updater without an update feed")
	}
	tt.Frame()
	if !tt.HasText("未配置更新源") {
		t.Fatalf("no update-source toast: %q", tt.Texts())
	}
	if !tt.HasText("0.1.0") {
		t.Fatalf("toast lost the running version: %q", tt.Texts())
	}
}

func TestUpdateCheckConfiguredClickOpensTheUpdaterOnce(t *testing.T) {
	a, tt := updateSettingsFixture(t)
	enabled, opened := 0, 0
	a.updaterEnabled = func() bool { enabled++; return true }
	a.openUpdater = func() { opened++ }
	if enabled != 0 {
		t.Fatalf("drawing a frame asked Enabled %d times", enabled)
	}

	if err := tt.Click("check for updates"); err != nil {
		t.Fatal(err)
	}
	if enabled != 1 || opened != 1 {
		t.Fatalf("Enabled calls = %d, open calls = %d; want 1 and 1", enabled, opened)
	}
	tt.Frame()
	if tt.HasText("未配置更新源") {
		t.Fatalf("configured build reported a missing feed")
	}
}

func TestSettingsAboutShowsDevWhenTheBundleHasNoVersion(t *testing.T) {
	a, tt := updateSettingsFixture(t)
	a.appVersion = func() string { return "" }
	tt.Frame()
	if _, ok := tt.Find("settings version dev"); !ok {
		t.Fatalf("no dev version: %q", tt.Texts())
	}

	a.appVersion = func() string { return "0.2.0-preview.3" }
	tt.Frame()
	if _, ok := tt.Find("settings version 0.2.0-preview.3"); !ok {
		t.Fatalf("no preview version: %q", tt.Texts())
	}
}
