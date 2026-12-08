package app

import (
	"context"
	"errors"
	"testing"

	"github.com/egoist/mygo/ui"

	"jijm/internal/i18n"
)

func updateSettingsFixture(t *testing.T) (*App, *ui.Tester) {
	t.Helper()
	a := managementFixture("settings", "light")
	a.appVersion = func() string { return "0.1.0" }
	a.post = func(fn func()) { fn() }
	a.async = func(fn func()) { fn() }
	tt := ui.NewTester(a.View, float32(900), float32(900))
	tt.Frame()
	settingsGoTo(t, tt, "about")
	return a, tt
}

func stubUpdateSeams(t *testing.T) {
	t.Helper()
	fetch, open, relaunch, watch, feed := fetchUpdateRelease, openUpdateWindow, relaunchApp, watchUpdateFeed, feedUpdateVersion
	relaunchApp = func(args ...string) {}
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
	relaunchApp = func(args ...string) { relaunches++ }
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
	relaunchApp = func(args ...string) { relaunches++ }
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

func TestUpdateFeedShowsBottomToastAndInstallsOnClick(t *testing.T) {
	stubUpdateSeams(t)

	a := New("")
	a.appVersion = func() string { return "0.1.0" }
	a.updaterEnabled = func() bool { return true }
	a.post = func(fn func()) { fn() }
	a.async = func(fn func()) { fn() }

	installs := 0
	relaunches := 0
	fetchUpdateRelease = func(context.Context) (*updateRelease, error) {
		return updateReleaseFixture("0.9.0", &installs), nil
	}
	relaunchApp = func(...string) { relaunches++ }

	tt := ui.NewTester(a.View, float32(1200), float32(800))
	tt.Frame()

	a.mirrorUpdateFeed("0.9.0")
	tt.Frame()

	if !tt.HasText(i18n.Tf("New version %s available", "发现新版本 %s", "0.9.0")) {
		t.Fatalf("missing update toast title: %q", tt.Texts())
	}
	if _, ok := tt.Find("sidebar update hint"); !ok {
		t.Fatalf("missing sidebar update hint: %q", tt.Texts())
	}
	if err := tt.Click(i18n.T("Update", "立即更新")); err != nil {
		t.Fatalf("click update toast action: %v", err)
	}
	tt.Frame()

	if installs != 1 || !a.updateCheck.installed {
		t.Fatalf("clicking update toast action did not install: installs=%d state=%+v", installs, a.updateCheck)
	}
	if !tt.HasText(i18n.Tf("Update %s ready", "新版本 %s 已就绪", "0.9.0")) {
		t.Fatalf("missing ready toast: %q", tt.Texts())
	}
	if relaunches != 1 {
		t.Fatalf("expected auto relaunch after install, got %d", relaunches)
	}
	if err := tt.Click(i18n.T("Relaunch", "立即重启")); err != nil {
		t.Fatalf("click relaunch toast action: %v", err)
	}
	if relaunches != 2 {
		t.Fatalf("relaunch count = %d, want 2", relaunches)
	}
}
