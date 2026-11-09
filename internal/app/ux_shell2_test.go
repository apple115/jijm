package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// ux2HoverTip rests the pointer on a named element long enough for its
// tooltip to show, then checks the tip names want.
func ux2HoverTip(t *testing.T, tt *ui.Tester, label, want string) {
	t.Helper()
	r, ok := tt.Find(label)
	if !ok {
		t.Fatalf("no element %q: %q", label, tt.Texts())
	}
	tt.Move(r.X+r.W/2, r.Y+r.H/2)
	tt.Advance(700 * time.Millisecond)
	tt.Frame()
	if !tt.HasText(want) {
		t.Fatalf("tooltip of %q lacks %q: %q", label, want, tt.Texts())
	}
}

// ux2AwaitText pumps the posted UI-thread work of a background check until
// the window shows want, so the test never guesses how many frames or
// callbacks a check takes.
func ux2AwaitText(t *testing.T, tt *ui.Tester, posted <-chan func(), want string) {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		select {
		case fn := <-posted:
			fn()
			tt.Frame()
			if tt.HasText(want) {
				return
			}
		case <-deadline:
			t.Fatalf("the window never showed %q: %q", want, tt.Texts())
		}
	}
}

// The run card keeps three frequent actions in reach and the rest behind
// one menu, with the destructive pair separated at its end.
func TestRunActionRowShowsThreeIconsAndAMoreMenu(t *testing.T) {
	a := New("")
	a.hcWorker = &fakeWorkerAPI{}
	r := Run{ID: "r1", Terminal: "t7", Name: "fix-auth", State: "live", Status: "working"}

	tt := ui.NewTester(func(c *ui.Context) { a.runActionRow(c, r) }, 700, 160)
	tt.Frame()
	for _, label := range []string{
		"refresh worker screen", "send worker message", "interrupt worker", "more worker actions",
	} {
		if _, ok := tt.Find(label); !ok {
			t.Errorf("the action row lacks %q: %q", label, tt.Texts())
		}
	}
	for _, gone := range []string{
		"kill worker", "remove worker", "open worker terminal", "enter worker", "escape worker",
	} {
		if _, ok := tt.Find(gone); ok {
			t.Errorf("the action row still shows %q outside the menu", gone)
		}
	}

	if err := tt.Click("more worker actions"); err != nil {
		t.Fatal(err)
	}
	want := []string{"读取屏幕", "打开终端", "发送 Enter", "发送 Esc", "-", "结束 worker…", "移除 worker（先结束）"}
	if got := tt.Menu(); !slices.Equal(got, want) {
		t.Fatalf("more menu = %q, want %q", got, want)
	}
	if err := tt.ChooseMenuItem("结束 worker…"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.worker.confirm != (workerConfirmState{runID: "r1", kind: "kill"}) {
		t.Fatalf("confirm = %+v, want kill r1", a.worker.confirm)
	}
	if _, ok := tt.Find("confirm worker action"); !ok {
		t.Fatalf("the existing confirmation did not open: %q", tt.Texts())
	}
}

func TestRunActionMenuDisablesRemoveWhileAlive(t *testing.T) {
	a := New("")
	a.hcWorker = &fakeWorkerAPI{}
	live := Run{ID: "r1", Terminal: "t7", Name: "fix-auth", State: "live", Status: "working"}
	tt := ui.NewTester(func(c *ui.Context) { a.runActionRow(c, live) }, 700, 160)
	tt.Frame()
	if err := tt.Click("more worker actions"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("移除 worker（先结束）"); err == nil {
		t.Fatal("a running worker's remove item was enabled")
	}
	if a.worker.confirm != (workerConfirmState{}) {
		t.Fatalf("a disabled remove opened its confirmation: %+v", a.worker.confirm)
	}

	finished := Run{ID: "r2", Terminal: "t8", Name: "done", State: "finished"}
	tt = ui.NewTester(func(c *ui.Context) { a.runActionRow(c, finished) }, 700, 160)
	tt.Frame()
	if err := tt.Click("more worker actions"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("移除 worker…"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.worker.confirm != (workerConfirmState{runID: "r2", kind: "rm"}) {
		t.Fatalf("confirm = %+v, want rm r2", a.worker.confirm)
	}
}

// A disabled action icon keeps its tooltip and names why it is unavailable.
func TestRunActionIconsExplainDisabledState(t *testing.T) {
	a := New("") // no hc client: every control is unavailable
	r := Run{ID: "r1", Terminal: "t7", Name: "fix-auth", State: "live", Status: "working"}
	tt := ui.NewTester(func(c *ui.Context) { a.runActionRow(c, r) }, 700, 160)
	tt.Frame()
	ux2HoverTip(t, tt, "send worker message", "hc 未连接")
}

// The run age is relative on the card and absolute in its tooltip.
func TestRunAgePairsRelativeWithAbsoluteTime(t *testing.T) {
	created := time.Date(2026, 11, 9, 12, 0, 0, 0, time.Local)
	r := Run{
		ID:         "r1",
		CreatedMS:  uint64(created.UnixMilli()),
		FinishedMS: uint64(created.Add(2 * time.Hour).UnixMilli()),
	}
	if got := r.age(created.Add(90 * time.Minute)); got != "1h" {
		t.Fatalf("age = %q, want 1h", got)
	}
	tip := r.ageTip()
	if !strings.Contains(tip, "创建于 2026-11-09 12:00:00") ||
		!strings.Contains(tip, "结束于 2026-11-09 14:00:00") {
		t.Fatalf("age tip = %q", tip)
	}
	if got := (Run{}).age(time.Now()); got != "" {
		t.Fatalf("a run without a creation time has age %q", got)
	}
	if got := (Run{}).ageTip(); got != "" {
		t.Fatalf("a run without a creation time has tip %q", got)
	}

	tt := ui.NewTester(func(c *ui.Context) {
		ui.Row(c).Children(func() {
			runAgeLabel(c, r, created.Add(90*time.Minute))
		})
	}, 300, 60)
	tt.Frame()
	if _, ok := tt.Find("run age r1"); !ok {
		t.Fatalf("the card shows no age: %q", tt.Texts())
	}
	ux2HoverTip(t, tt, "run age r1", "创建于 2026-11-09 12:00:00")
}

// The dialog presets are the three widths the rest of the app asks for,
// and the existing dialogPanel keeps its old width.
func TestDialogWidthPresets(t *testing.T) {
	if dialogWidthConfirm != 420 || dialogWidthForm != 450 || dialogWidthContent != 640 {
		t.Fatalf("presets = %v/%v/%v", dialogWidthConfirm, dialogWidthForm, dialogWidthContent)
	}
	for _, tc := range []struct {
		name  string
		width float32
	}{
		{"confirm", dialogWidthConfirm},
		{"form", dialogWidthForm},
		{"content", dialogWidthContent},
		{"default", dialogWidthDefault},
	} {
		t.Run(tc.name, func(t *testing.T) {
			open := true
			label := tc.name + " dialog"
			tt := ui.NewTester(func(c *ui.Context) {
				dialogPanelWidth(c, &open, label, tc.width, 400, func(width, height float32) {
					ui.Text(c, label+" body").FontSize(12)
				})
			}, 1200, 800)
			tt.Frame()
			r, ok := tt.Find(label)
			if !ok {
				t.Fatalf("no dialog %q: %q", label, tt.Texts())
			}
			if r.W < tc.width-1 || r.W > tc.width+1 {
				t.Fatalf("%s dialog width = %v, want %v", tc.name, r.W, tc.width)
			}
		})
	}
}

// Disabled browser controls still name the reason on hover.
func TestBrowserDisabledControlsShowReasons(t *testing.T) {
	newTester := func(t *testing.T) (*App, *fakeBrowserPane, *ui.Tester) {
		t.Helper()
		pane := &fakeBrowserPane{}
		a := New("")
		a.setBrowserPane(pane)
		a.git.open = true
		a.inspector.tab = inspectorBrowser
		tt := ui.NewTester(a.View, 1400, 800)
		tt.Frame()
		return a, pane, tt
	}

	t.Run("back at the start", func(t *testing.T) {
		_, pane, tt := newTester(t)
		ux2HoverTip(t, tt, "browser back", "已在首页")
		if err := tt.Click("browser back"); err != nil {
			t.Fatal(err)
		}
		if _, backs := pane.counts(); backs != 0 {
			t.Fatalf("a disabled back navigated %d times", backs)
		}
	})

	t.Run("no forward history", func(t *testing.T) {
		_, _, tt := newTester(t)
		ux2HoverTip(t, tt, "browser forward", "没有可前进的页面")
	})

	t.Run("reload before a page", func(t *testing.T) {
		_, _, tt := newTester(t)
		ux2HoverTip(t, tt, "browser reload", "页面尚未打开")
	})

	t.Run("empty address", func(t *testing.T) {
		_, _, tt := newTester(t)
		ux2HoverTip(t, tt, "browser go", "请输入地址")
	})
}

// The tab strip's disabled plus button says the strip is full.
func TestBrowserNewTabLimitExplainsWhy(t *testing.T) {
	a := New("")
	a.git.open = true
	a.inspector.tab = inspectorBrowser
	for i := 0; i < browserMaxTabs; i++ {
		a.browser.tabs = append(a.browser.tabs, &browserTab{})
	}
	tt := ui.NewTester(a.View, 1400, 800)
	tt.Frame()
	ux2HoverTip(t, tt, "new browser tab", "已达标签页上限（8）")
}

// Disabled Files controls name the reason on hover too.
func TestFilesDisabledControlsShowReasons(t *testing.T) {
	render := func(t *testing.T, req filesRequest, data filesData, loading bool) *ui.Tester {
		t.Helper()
		a := New("")
		a.git.open = true
		a.inspector.tab = inspectorFiles
		a.files.req = req
		a.files.data = data
		a.files.loading = loading
		tt := ui.NewTester(a.View, 1400, 800)
		tt.Frame()
		return tt
	}
	root := filesRequest{
		target: filesTarget{key: "run:1", root: "/srv/app"},
		dir:    "/srv/app",
	}
	listing := filesData{dir: "/srv/app", entries: []pathEntry{{Name: "README.md"}}}

	t.Run("at the root", func(t *testing.T) {
		tt := render(t, root, listing, false)
		ux2HoverTip(t, tt, "files up", "已在根目录")
	})

	t.Run("while loading", func(t *testing.T) {
		tt := render(t, root, listing, true)
		ux2HoverTip(t, tt, "files up", "正在加载")
	})
	t.Run("refresh while loading", func(t *testing.T) {
		tt := render(t, root, listing, true)
		ux2HoverTip(t, tt, "refresh files", "正在加载")
	})

	t.Run("no target", func(t *testing.T) {
		tt := render(t, filesRequest{}, filesData{}, false)
		ux2HoverTip(t, tt, "files up", "选择一个运行或项目")
	})
}

// A failed update check stays visible with a retry; a check with no update
// says so in words. Neither goes through the toast queue.
func TestUpdateCheckFailureStaysInlineWithRetry(t *testing.T) {
	oldCheck, oldOpen := checkUpdateRelease, openUpdateWindow
	t.Cleanup(func() { checkUpdateRelease, openUpdateWindow = oldCheck, oldOpen })

	opens := 0
	openUpdateWindow = func() { opens++ }
	checkUpdateRelease = func(context.Context) (*mygo.Update, error) {
		return nil, errors.New("network down")
	}

	a := New("")
	a.appVersion = func() string { return "0.1.0" }
	a.updaterEnabled = func() bool { return true }
	posted := make(chan func(), 8)
	a.post = func(fn func()) { posted <- fn }
	tt := ui.NewTester(a.View, 980, 720)
	tt.Frame()

	if err := tt.Click("check for updates"); err != nil {
		t.Fatal(err)
	}
	ux2AwaitText(t, tt, posted, "暂时无法检查更新")
	if len(a.notices) != 0 {
		t.Fatalf("the failure became a toast: %+v", a.notices)
	}
	if _, ok := tt.Find("retry update check"); !ok {
		t.Fatalf("the failure has no retry: %q", tt.Texts())
	}
	ux2HoverTip(t, tt, "暂时无法检查更新", "network down")

	checkUpdateRelease = func(context.Context) (*mygo.Update, error) { return nil, nil }
	if err := tt.Click("retry update check"); err != nil {
		t.Fatal(err)
	}
	ux2AwaitText(t, tt, posted, "已是最新版本")
	if opens != 0 {
		t.Fatalf("an up-to-date check opened the update window %d times", opens)
	}
	if len(a.notices) != 0 {
		t.Fatalf("the up-to-date outcome became a toast: %+v", a.notices)
	}
	ux2HoverTip(t, tt, "已是最新版本", "当前版本 0.1.0")
}

func TestUpdateCheckFoundReleaseOpensTheWindow(t *testing.T) {
	oldCheck, oldOpen := checkUpdateRelease, openUpdateWindow
	t.Cleanup(func() { checkUpdateRelease, openUpdateWindow = oldCheck, oldOpen })

	opens := 0
	openUpdateWindow = func() { opens++ }
	checkUpdateRelease = func(context.Context) (*mygo.Update, error) {
		return &mygo.Update{Version: "0.2.0"}, nil
	}

	a := New("")
	a.appVersion = func() string { return "0.1.0" }
	a.updaterEnabled = func() bool { return true }
	posted := make(chan func(), 8)
	a.post = func(fn func()) { posted <- fn }
	tt := ui.NewTester(a.View, 980, 720)
	tt.Frame()

	if err := tt.Click("check for updates"); err != nil {
		t.Fatal(err)
	}
	ux2AwaitText(t, tt, posted, "发现新版本 0.2.0")
	if opens != 1 {
		t.Fatalf("the found release opened the window %d times, want 1", opens)
	}
}
