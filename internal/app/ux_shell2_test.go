package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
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
	tt.MoveTo(ui.Point{X: 2, Y: 2})
	tt.Advance(200 * time.Millisecond)
	tt.Frame()
	tt.MoveTo(ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2})
	tt.Frame()
	tt.MoveTo(ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2})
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

	tt := ui.NewTester(func() { a.runActionRow(r) }, float32(700), float32(160))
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
	tt := ui.NewTester(func() { a.runActionRow(live) }, float32(700), float32(160))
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
	tt = ui.NewTester(func() { a.runActionRow(finished) }, float32(700), float32(160))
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
	tt := ui.NewTester(func() { a.runActionRow(r) }, float32(700), float32(160))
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
	if got := runAge(r, created.Add(90*time.Minute)); got != "1h" {
		t.Fatalf("age = %q, want 1h", got)
	}
	tip := runAgeTip(r)
	if !strings.Contains(tip, "创建于 2026-11-09 12:00:00") ||
		!strings.Contains(tip, "结束于 2026-11-09 14:00:00") {
		t.Fatalf("age tip = %q", tip)
	}
	if got := runAge(Run{}, time.Now()); got != "" {
		t.Fatalf("a run without a creation time has age %q", got)
	}
	if got := runAgeTip(Run{}); got != "" {
		t.Fatalf("a run without a creation time has tip %q", got)
	}

	tt := ui.NewTester(func() {
		ui.Row().Children(func() {
			runAgeLabel(r, created.Add(90*time.Minute))
		})
	}, float32(300), float32(60))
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
			open := ui.NewSignal(true)
			label := tc.name + " dialog"
			tt := ui.NewTester(func() {
				dialogPanelWidth(open, label, tc.width, 400, func(width, height float32) {
					ui.Text(label + " body").Style(s.FontSize(12))
				})
			}, float32(1200), float32(800))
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

// A failed update check stays visible with a retry; a check with no update
// says so in words. Neither goes through the toast queue.
func TestUpdateCheckFailureStaysInlineWithRetry(t *testing.T) {
	oldCheck, oldOpen := fetchUpdateRelease, openUpdateWindow
	t.Cleanup(func() { fetchUpdateRelease, openUpdateWindow = oldCheck, oldOpen })

	opens := 0
	openUpdateWindow = func() { opens++ }
	fetchUpdateRelease = func(context.Context) (*updateRelease, error) {
		return nil, errors.New("network down")
	}

	a, tt := updateSettingsFixture(t)
	a.updaterEnabled = func() bool { return true }
	posted := make(chan func(), 8)
	a.post = func(fn func()) { posted <- fn }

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

	fetchUpdateRelease = func(context.Context) (*updateRelease, error) { return nil, nil }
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

func TestRunActionRowOffersCloseForAnEndedWorker(t *testing.T) {
	a := New("")
	a.hcWorker = &fakeWorkerAPI{}
	finished := Run{ID: "r2", Terminal: "t8", Name: "done", State: "finished"}

	tt := ui.NewTester(func() { a.runActionRow(finished) }, float32(700), float32(160))
	tt.Frame()
	if _, ok := tt.Find("close worker record"); !ok {
		t.Fatalf("an ended worker has no close control: %q", tt.Texts())
	}
	if err := tt.Click("close worker record"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.worker.confirm != (workerConfirmState{runID: "r2", kind: "rm"}) {
		t.Fatalf("confirm = %+v, want rm r2", a.worker.confirm)
	}
}

func TestRunActionRowHidesCloseWhileTheWorkerRuns(t *testing.T) {
	a := New("")
	a.hcWorker = &fakeWorkerAPI{}
	live := Run{ID: "r1", Terminal: "t7", Name: "fix-auth", State: "live", Status: "working"}

	tt := ui.NewTester(func() { a.runActionRow(live) }, float32(700), float32(160))
	tt.Frame()
	if _, ok := tt.Find("close worker record"); ok {
		t.Fatalf("a running worker offers close: %q", tt.Texts())
	}
}
