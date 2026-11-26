package app

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func updateSettingsFixture(t *testing.T) (*App, *ui.Tester) {
	t.Helper()
	a := managementFixture("settings", "light")
	a.appVersion = func() string { return "0.1.0" }
	a.post = func(fn func()) { fn() }
	a.async = func(fn func()) { fn() }
	tt := ui.NewTester(a.View, 900, 900)
	tt.Frame()
	settingsGoTo(t, tt, "about")
	return a, tt
}

func stubUpdateSeams(t *testing.T) {
	t.Helper()
	fetch, open, relaunch, watch, feed := fetchUpdateRelease, openUpdateWindow, relaunchApp, watchUpdateFeed, feedUpdateVersion
	relaunchApp = func() {}
	t.Cleanup(func() {
		fetchUpdateRelease, openUpdateWindow, relaunchApp, watchUpdateFeed, feedUpdateVersion = fetch, open, relaunch, watch, feed
	})
}

func updateReleaseFixture(version string, installs *int) *updateRelease {
	return &updateRelease{version: version, install: func(context.Context, func(int64, int64)) error {
		*installs++
		return nil
	}}
}

func TestSidebarFooterKeepsArchiveAndConnectionOnly(t *testing.T) {
	for _, width := range []int{380, 480, 980} {
		t.Run(strconv.Itoa(width), func(t *testing.T) {
			a := New("")
			a.appVersion = func() string { return "0.2.0-preview.10" }
			a.updaterEnabled = func() bool { return false }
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

func TestSidebarUpdateHintInstallsInline(t *testing.T) {
	stubUpdateSeams(t)
	a := managementFixture("", "light")
	a.appVersion = func() string { return "0.1.0" }
	a.post = func(fn func()) { fn() }
	a.async = func(fn func()) { fn() }
	installs, fetches, relaunches := 0, 0, 0
	a.updateCheck = updateCheckState{available: "0.2.0", release: updateReleaseFixture("0.2.0", &installs)}
	fetchUpdateRelease = func(context.Context) (*updateRelease, error) {
		fetches++
		return nil, errors.New("install must use the release it was given")
	}
	relaunchApp = func() { relaunches++ }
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
	if installs != 1 || fetches != 0 {
		t.Fatalf("hint click downloaded %d and fetched %d releases, want 1 and 0", installs, fetches)
	}
	if !a.updateCheck.installed {
		t.Fatalf("hint click did not finish the install: %+v", a.updateCheck)
	}
	if relaunches != 1 || installs != 1 {
		t.Fatalf("one hint click relaunched %d and installed %d times, want 1 and 1", relaunches, installs)
	}
	if a.settingsOpen {
		t.Fatal("the hint opened settings instead of installing")
	}
}

func TestSidebarUpdateHintRelaunchesWhenInstalled(t *testing.T) {
	stubUpdateSeams(t)
	a := managementFixture("", "light")
	a.appVersion = func() string { return "0.1.0" }
	a.post = func(fn func()) { fn() }
	a.async = func(fn func()) { fn() }
	installs, relaunches := 0, 0
	a.updateCheck = updateCheckState{available: "0.2.0", installed: true}
	relaunchApp = func() { relaunches++ }
	tt := ui.NewTester(a.View, 980, 720)
	tt.Frame()

	if err := tt.Click("sidebar update hint"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if relaunches != 1 || installs != 0 {
		t.Fatalf("installed hint click relaunched %d and installed %d times, want 1 and 0", relaunches, installs)
	}
}

func TestSidebarUpdateHintShowsInstallFailure(t *testing.T) {
	a := managementFixture("", "light")
	a.appVersion = func() string { return "0.1.0" }
	a.post = func(fn func()) { fn() }
	a.async = func(fn func()) { fn() }
	a.updateCheck = updateCheckState{available: "0.2.0", installFailed: "disk full"}
	tt := ui.NewTester(a.View, 980, 720)
	tt.Frame()

	info, ok := tt.Access("sidebar update hint")
	if !ok {
		t.Fatalf("no update hint: %q", tt.Texts())
	}
	if !strings.Contains(info.Description, "更新失败") || !strings.Contains(info.Description, "disk full") {
		t.Fatalf("hint help = %q, want the install failure", info.Description)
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
		name   string
		st     updateCheckState
		want   string
		btns   []string
		absent []string
	}{
		{"checking", updateCheckState{checking: true}, "正在检查更新…", nil, []string{"install update"}},
		{"installing", updateCheckState{available: "0.2.0", installing: true, progress: 42}, "正在下载更新 42%", nil, []string{"install update", "relaunch app"}},
		{"installed", updateCheckState{available: "0.2.0", installed: true}, "新版本已就绪", []string{"relaunch app"}, []string{"install update", "open update window"}},
		{"install failed", updateCheckState{available: "0.2.0", installFailed: "disk full"}, "安装更新失败：disk full", []string{"install update"}, []string{"open update window"}},
		{"failed", updateCheckState{failed: true, err: "network down"}, "暂时无法检查更新", []string{"retry update check"}, nil},
		{"up to date", updateCheckState{upToDate: true}, "已是最新版本", nil, []string{"install update"}},
		{"available", updateCheckState{available: "0.2.0"}, "发现新版本 0.2.0", []string{"install update", "open update window"}, nil},
	}
	for _, state := range states {
		t.Run(state.name, func(t *testing.T) {
			a, tt := updateSettingsFixture(t)
			a.updateCheck = state.st
			tt.Frame()
			if !tt.HasText(state.want) {
				t.Fatalf("About does not show %q: %q", state.want, tt.Texts())
			}
			for _, btn := range state.btns {
				if _, ok := tt.Find(btn); !ok {
					t.Fatalf("%s action %q missing: %q", state.name, btn, tt.Texts())
				}
			}
			for _, btn := range state.absent {
				if _, ok := tt.Find(btn); ok {
					t.Fatalf("%s offers %q: %q", state.name, btn, tt.Texts())
				}
			}
			if state.st.checking || state.st.installing || state.st.installed {
				enabled := 0
				a.updaterEnabled = func() bool { enabled++; return true }
				_ = tt.Click("check for updates")
				if enabled != 0 {
					t.Fatalf("the %s state accepted another check", state.name)
				}
			}
		})
	}
}

func TestSettingsAboutInstallUpdateButton(t *testing.T) {
	stubUpdateSeams(t)
	a, tt := updateSettingsFixture(t)
	installs, relaunches := 0, 0
	relaunchApp = func() { relaunches++ }
	a.updateCheck = updateCheckState{available: "0.2.0", release: updateReleaseFixture("0.2.0", &installs)}
	tt.Frame()
	if _, ok := tt.Find("install update"); !ok {
		t.Fatalf("no install action: %q", tt.Texts())
	}
	if _, ok := tt.Find("open update window"); !ok {
		t.Fatalf("no update window action: %q", tt.Texts())
	}
	if err := tt.Click("install update"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if installs != 1 {
		t.Fatalf("install actions = %d, want 1", installs)
	}
	if !a.updateCheck.installed {
		t.Fatalf("About install did not finish: %+v", a.updateCheck)
	}
	if relaunches != 1 {
		t.Fatalf("About install relaunched %d times, want 1", relaunches)
	}
	if _, ok := tt.Find("relaunch app"); !ok {
		t.Fatalf("no relaunch action after install: %q", tt.Texts())
	}
}

func TestSettingsAboutOpensTheNativeUpdateWindow(t *testing.T) {
	stubUpdateSeams(t)
	a, tt := updateSettingsFixture(t)
	opened := 0
	openUpdateWindow = func() { opened++ }
	a.updateCheck = updateCheckState{available: "0.2.0"}
	tt.Frame()
	if err := tt.Click("open update window"); err != nil {
		t.Fatal(err)
	}
	if opened != 1 {
		t.Fatalf("native update window opened %d times, want 1", opened)
	}
}

func TestSettingsAboutRelaunchesAfterInstall(t *testing.T) {
	stubUpdateSeams(t)
	a, tt := updateSettingsFixture(t)
	relaunches := 0
	relaunchApp = func() { relaunches++ }
	a.updateCheck = updateCheckState{available: "0.2.0", installed: true}
	tt.Frame()
	if err := tt.Click("relaunch app"); err != nil {
		t.Fatal(err)
	}
	if relaunches != 1 {
		t.Fatalf("relaunch actions = %d, want 1", relaunches)
	}
}

func TestUpdateInstallFailureKeepsTheRetryButton(t *testing.T) {
	stubUpdateSeams(t)
	a, tt := updateSettingsFixture(t)
	installs := 0
	a.updateCheck = updateCheckState{available: "0.2.0", release: &updateRelease{version: "0.2.0", install: func(context.Context, func(int64, int64)) error {
		installs++
		if installs == 1 {
			return errors.New("disk full")
		}
		return nil
	}}}
	tt.Frame()
	if err := tt.Click("install update"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.updateCheck.installed {
		t.Fatalf("a failed install reported success: %+v", a.updateCheck)
	}
	if a.updateCheck.installFailed != "disk full" {
		t.Fatalf("install failure = %q, want disk full", a.updateCheck.installFailed)
	}
	if !tt.HasText("安装更新失败：disk full") {
		t.Fatalf("About hides the failure: %q", tt.Texts())
	}
	if _, ok := tt.Find("install update"); !ok {
		t.Fatalf("a failed install lost its retry action: %q", tt.Texts())
	}

	if err := tt.Click("install update"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if installs != 2 || !a.updateCheck.installed {
		t.Fatalf("retry installed %d times, installed=%v", installs, a.updateCheck.installed)
	}
	if a.updateCheck.installFailed != "" {
		t.Fatalf("the retry kept the old failure: %+v", a.updateCheck)
	}
}

func TestUpdateInstallIgnoresClicksWhileInstalling(t *testing.T) {
	stubUpdateSeams(t)
	a := New("")
	a.appVersion = func() string { return "0.1.0" }
	a.post = func(fn func()) { fn() }
	a.async = func(fn func()) { fn() }
	installs, relaunches := 0, 0
	a.updateCheck = updateCheckState{available: "0.2.0", installing: true, release: updateReleaseFixture("0.2.0", &installs)}
	relaunchApp = func() { relaunches++ }
	tt := ui.NewTester(a.View, 980, 720)
	tt.Frame()
	if err := tt.Click("sidebar update hint"); err != nil {
		t.Fatal(err)
	}
	a.installUpdate(&a.updateCheck)
	if installs != 0 || relaunches != 0 {
		t.Fatalf("installing state installed %d and relaunched %d times", installs, relaunches)
	}
}

func TestUpdateInstallFetchesTheReleaseItLacks(t *testing.T) {
	stubUpdateSeams(t)
	a, tt := updateSettingsFixture(t)
	installs, fetches := 0, 0
	fetchUpdateRelease = func(context.Context) (*updateRelease, error) {
		fetches++
		return updateReleaseFixture("0.2.0", &installs), nil
	}
	a.updateCheck = updateCheckState{available: "0.2.0"}
	tt.Frame()
	if err := tt.Click("install update"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if fetches != 1 || installs != 1 {
		t.Fatalf("fetched %d and installed %d, want 1 and 1", fetches, installs)
	}
	if !a.updateCheck.installed || a.updateCheck.release == nil {
		t.Fatalf("install did not record the release: %+v", a.updateCheck)
	}
}

func TestUpdateInstallRefetchesAStaleRelease(t *testing.T) {
	stubUpdateSeams(t)
	a, tt := updateSettingsFixture(t)
	stale, installs, fetches := 0, 0, 0
	a.updateCheck = updateCheckState{available: "0.2.0", release: updateReleaseFixture("0.1.9", &stale)}
	fetchUpdateRelease = func(context.Context) (*updateRelease, error) {
		fetches++
		return updateReleaseFixture("0.2.0", &installs), nil
	}
	tt.Frame()
	if err := tt.Click("install update"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if stale != 0 {
		t.Fatalf("installed the stale release %d times", stale)
	}
	if fetches != 1 || installs != 1 {
		t.Fatalf("fetched %d and installed %d, want 1 and 1", fetches, installs)
	}
	if !a.updateCheck.installed {
		t.Fatalf("stale release was not replaced: %+v", a.updateCheck)
	}
}

func TestUpdateInstallAdoptsANewerReleaseFromTheFeed(t *testing.T) {
	stubUpdateSeams(t)
	a, tt := updateSettingsFixture(t)
	installs, fetches := 0, 0
	a.updateCheck = updateCheckState{available: "0.2.0", release: updateReleaseFixture("0.2.0", &installs)}
	fetchUpdateRelease = func(context.Context) (*updateRelease, error) {
		fetches++
		return &updateRelease{version: "0.3.0", install: func(context.Context, func(int64, int64)) error {
			installs++
			return nil
		}}, nil
	}
	tt.Frame()
	if err := tt.Click("install update"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if installs != 0 || fetches != 1 {
		t.Fatalf("installed %d and fetched %d, want 0 and 1", installs, fetches)
	}
	st := a.updateCheck
	if st.available != "0.3.0" || st.release == nil || st.release.version != "0.3.0" {
		t.Fatalf("did not adopt the feed release: %+v", st)
	}
	if st.installing || st.installed {
		t.Fatalf("adopting a newer release installed the old one: %+v", st)
	}
}

func TestWatchUpdatesMirrorsTheFeedVersion(t *testing.T) {
	stubUpdateSeams(t)
	a := New("")
	a.appVersion = func() string { return "0.1.0" }
	a.post = func(fn func()) { fn() }
	feed := ""
	notify := func() {}
	watchUpdateFeed = func(fn func()) func() {
		notify = fn
		return func() {}
	}
	feedUpdateVersion = func() string { return feed }

	a.WatchUpdates()
	a.updateCheck = updateCheckState{available: "0.2.0", release: updateReleaseFixture("0.2.0", new(int))}
	feed = "0.3.0"
	notify()
	if a.updateCheck.available != "0.3.0" || a.updateCheck.release != nil {
		t.Fatalf("feed did not replace the version: %+v", a.updateCheck)
	}

	feed = ""
	notify()
	if a.updateCheck.available != "" || a.updateCheck.release != nil {
		t.Fatalf("an empty feed left an update: %+v", a.updateCheck)
	}

	feed = "0.1.0"
	notify()
	if a.updateCheck.available != "" {
		t.Fatalf("the running version was offered as an update: %+v", a.updateCheck)
	}

	a.updateCheck = updateCheckState{available: "0.3.0", installing: true, release: updateReleaseFixture("0.3.0", new(int))}
	feed = "0.4.0"
	notify()
	if a.updateCheck.available != "0.3.0" || a.updateCheck.release == nil {
		t.Fatalf("the feed clobbered an install in progress: %+v", a.updateCheck)
	}

	a.updateCheck = updateCheckState{available: "0.3.0", installed: true}
	feed = "0.4.0"
	notify()
	if a.updateCheck.available != "0.3.0" {
		t.Fatalf("the feed clobbered a finished install: %+v", a.updateCheck)
	}
}

func TestWatchUpdatesUnsubscribesOnStop(t *testing.T) {
	stubUpdateSeams(t)
	a := New("")
	a.post = func(fn func()) { fn() }
	offs := 0
	watchUpdateFeed = func(func()) func() { return func() { offs++ } }
	feedUpdateVersion = func() string { return "" }
	a.WatchUpdates()
	a.Stop()
	if offs != 1 {
		t.Fatalf("unsubscribed %d times on stop, want 1", offs)
	}
}

func TestUpdateCheckWithoutFeedToastsFromSettings(t *testing.T) {
	stubUpdateSeams(t)
	a, tt := updateSettingsFixture(t)
	enabled := 0
	a.updaterEnabled = func() bool { enabled++; return false }
	if enabled != 0 {
		t.Fatalf("drawing a frame asked Enabled %d times", enabled)
	}

	if err := tt.Click("check for updates"); err != nil {
		t.Fatal(err)
	}
	if enabled != 1 {
		t.Fatalf("Enabled calls = %d, want 1", enabled)
	}
	tt.Frame()
	if !tt.HasText("未配置更新源") {
		t.Fatalf("no update-source toast: %q", tt.Texts())
	}
	if !tt.HasText("0.1.0") {
		t.Fatalf("toast lost the running version: %q", tt.Texts())
	}
}

func TestUpdateCheckConfiguredClickUsesTheFeed(t *testing.T) {
	stubUpdateSeams(t)
	a, tt := updateSettingsFixture(t)
	enabled, fetches, opened := 0, 0, 0
	a.updaterEnabled = func() bool { enabled++; return true }
	fetchUpdateRelease = func(context.Context) (*updateRelease, error) {
		fetches++
		return &updateRelease{version: "0.2.0", install: func(context.Context, func(int64, int64)) error { return nil }}, nil
	}
	openUpdateWindow = func() { opened++ }
	if enabled != 0 {
		t.Fatalf("drawing a frame asked Enabled %d times", enabled)
	}

	if err := tt.Click("check for updates"); err != nil {
		t.Fatal(err)
	}
	if enabled != 1 || fetches != 1 {
		t.Fatalf("Enabled calls = %d, fetches = %d; want 1 and 1", enabled, fetches)
	}
	if opened != 0 {
		t.Fatal("a manual check opened the native update window")
	}
	tt.Frame()
	if !tt.HasText("发现新版本 0.2.0") {
		t.Fatalf("About did not carry the feed result: %q", tt.Texts())
	}
	if tt.HasText("未配置更新源") {
		t.Fatalf("configured build reported a missing feed")
	}
	if a.updateCheck.release == nil {
		t.Fatalf("the check dropped the release handle: %+v", a.updateCheck)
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
