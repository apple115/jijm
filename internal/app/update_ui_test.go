package app

import (
	"math"
	"strconv"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestUpdatePaneFitsSidebarAtEveryWidth(t *testing.T) {
	for _, version := range []string{"0.1.0", "0.2.0-preview.10"} {
		for _, width := range []int{380, 480, 980} {
			t.Run(version+"/"+strconv.Itoa(width), func(t *testing.T) {
				a := New("")
				a.appVersion = func() string { return version }
				a.updaterEnabled = func() bool { return false }
				a.openUpdater = func() {}
				tt := ui.NewTester(a.View, width, 720)

				update, ok := tt.Find("check for updates")
				if !ok {
					t.Fatalf("no update entry at %d: %q", width, tt.Texts())
				}
				if update.W <= 0 || update.H <= 0 || update.X < 0 ||
					update.X+update.W > a.sidebarWidth+1 {
					t.Fatalf("update entry leaves the sidebar at %d: update=%+v sidebar=%v",
						width, update, a.sidebarWidth)
				}
				// The footer's one row keeps the connection mark beside the
				// version; the 59 DIP rail has room for the two marks only.
				if a.sidebarWidth >= 180 {
					hc, ok := tt.Find("hc status")
					if !ok {
						t.Fatalf("no hc status at %d", width)
					}
					if hc.X >= update.X {
						t.Fatalf("hc status is not left of the version at %d: update=%+v hc=%+v",
							width, update, hc)
					}
					if math.Abs(float64(hc.Y-update.Y)) > 1 {
						t.Fatalf("hc status and the version sit on different rows at %d: update=%+v hc=%+v",
							width, update, hc)
					}
					shown, ok := tt.Find(version)
					if !ok || shown.W <= 0 || shown.X < update.X ||
						shown.X+shown.W > update.X+update.W+1 {
						t.Fatalf("version leaves the update entry at %d: version=%+v update=%+v",
							width, shown, update)
					}
				}
			})
		}
	}
}

func TestUpdatePaneUnconfiguredClickToastsWithoutOpeningAWindow(t *testing.T) {
	for _, width := range []int{380, 480, 980} {
		t.Run(strconv.Itoa(width), func(t *testing.T) {
			a := New("")
			a.appVersion = func() string { return "0.1.0" }
			enabled, opened := 0, 0
			a.updaterEnabled = func() bool { enabled++; return false }
			a.openUpdater = func() { opened++ }
			tt := ui.NewTester(a.View, width, 720)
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
				t.Fatalf("no update-source toast at %d: %q", width, tt.Texts())
			}
			if !tt.HasText("0.1.0") {
				t.Fatalf("toast lost the running version at %d: %q", width, tt.Texts())
			}
		})
	}
}

func TestUpdatePaneConfiguredClickOpensTheUpdaterOnce(t *testing.T) {
	for _, width := range []int{380, 480, 980} {
		t.Run(strconv.Itoa(width), func(t *testing.T) {
			a := New("")
			a.appVersion = func() string { return "0.1.0" }
			enabled, opened := 0, 0
			a.updaterEnabled = func() bool { enabled++; return true }
			a.openUpdater = func() { opened++ }
			tt := ui.NewTester(a.View, width, 720)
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
				t.Fatalf("configured build reported a missing feed at %d", width)
			}
		})
	}
}

func TestUpdatePaneShowsDevWhenTheBundleHasNoVersion(t *testing.T) {
	a := New("")
	a.appVersion = func() string { return "" }
	a.updaterEnabled = func() bool { return false }
	a.openUpdater = func() {}
	tt := ui.NewTester(a.View, 980, 720)
	if _, ok := tt.Find("dev"); !ok {
		t.Fatalf("no dev version: %q", tt.Texts())
	}

	a.appVersion = func() string { return "0.2.0-preview.3" }
	tt.Frame()
	if _, ok := tt.Find("0.2.0-preview.3"); !ok {
		t.Fatalf("no preview version: %q", tt.Texts())
	}
}
