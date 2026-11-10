package app

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/hc"
)

// The empty states name what to do in visible text instead of leaning on a
// glyph's tooltip.
func TestInspectorEmptyStatesAreVisible(t *testing.T) {
	t.Run("browser", func(t *testing.T) {
		a := New("")
		a.git.open = true
		a.inspector.tab = inspectorBrowser
		a.browser.newPane = func() (browserPane, error) { return &fakeBrowserPane{}, nil }
		tt := ui.NewTester(a.View, 1400, 800)
		if !tt.HasText("输入地址后按回车") {
			t.Fatalf("browser empty hint missing: %q", tt.Texts())
		}
	})
	t.Run("files", func(t *testing.T) {
		a := New("")
		a.git.open = true
		a.inspector.tab = inspectorFiles
		tt := ui.NewTester(a.View, 1400, 800)
		if !tt.HasText("选择一个运行或项目") {
			t.Fatalf("files empty hint missing: %q", tt.Texts())
		}
	})
	t.Run("terminal", func(t *testing.T) {
		a := New("")
		a.git.open = true
		a.inspector.tab = inspectorTerminal
		tt := ui.NewTester(a.View, 1400, 800)
		if !tt.HasText("选择一个运行") {
			t.Fatalf("terminal empty hint missing: %q", tt.Texts())
		}
	})
	t.Run("git", func(t *testing.T) {
		a := New("")
		a.git.open = true
		a.inspector.tab = inspectorGit
		tt := ui.NewTester(a.View, 1400, 800)
		if !tt.HasText("选择一个运行或项目") {
			t.Fatalf("git empty hint missing: %q", tt.Texts())
		}
	})
}

// A failed page offers retry where the error is shown.
func TestBrowserErrorStateOffersRetry(t *testing.T) {
	a := New("")
	a.git.open = true
	a.inspector.tab = inspectorBrowser
	pane := &fakeBrowserPane{url: "https://example.test/"}
	a.setBrowserPane(pane)
	tab := a.browserActiveTab()
	tab.url, tab.err = "https://example.test/", "负载失败"
	a.browser.address = tab.url

	tt := ui.NewTester(a.View, 1400, 800)
	if _, ok := tt.Find("retry browser"); !ok {
		t.Fatalf("retry missing: %q", tt.Texts())
	}
	if err := tt.Click("retry browser"); err != nil {
		t.Fatal(err)
	}
	if pane.reloads != 1 {
		t.Fatalf("reloads = %d, want 1", pane.reloads)
	}
}

// Forward sits beside Back and drives the pane's history.
func TestBrowserHeaderHasForward(t *testing.T) {
	a := New("")
	a.git.open = true
	a.inspector.tab = inspectorBrowser
	pane := &fakeBrowserPane{canForward: true, url: "https://example.test/a"}
	a.setBrowserPane(pane)
	a.browserActiveTab().url = pane.url
	a.browser.address = pane.url

	tt := ui.NewTester(a.View, 1400, 800)
	if err := tt.Click("browser forward"); err != nil {
		t.Fatalf("forward click: %v; texts=%v", err, tt.Texts())
	}
	if pane.forwarded != 1 {
		t.Fatalf("forwarded = %d, want 1", pane.forwarded)
	}
}

// Repeated hosts gain a trimmed path; a unique host stays the host alone.
func TestBrowserTabLabelsDisambiguateRepeatedHosts(t *testing.T) {
	tabs := []*browserTab{
		{url: "http://localhost:3000/admin/users"},
		{url: "http://localhost:3000/settings"},
		{url: "https://www.example.com/page"},
		{url: "https://other.test/path?tab=one"},
		{url: "https://other.test/path?tab=two"},
	}
	got := browserTabLabels(tabs)
	want := []string{
		"localhost:3000/admin/users",
		"localhost:3000/settings",
		"example.com",
		"other.test/path?tab=one",
		"other.test/path?tab=two",
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("label %d = %q, want %q", i, got[i], want[i])
		}
	}
	// A long path is trimmed, and the tooltip still carries the URL.
	long := &browserTab{url: "https://same.test/abcdefghijklmnopqrstuvwxyz/end"}
	if suffix := browserTabPathSuffix(long); len([]rune(suffix)) > 19 || !strings.HasSuffix(suffix, "…") {
		t.Errorf("long suffix = %q", suffix)
	}
	if tip := browserTabTip(long); !strings.Contains(tip, "same.test") {
		t.Errorf("tip = %q", tip)
	}
}

// A refresh of the same Git target keeps the data already on screen.
func TestGitRefreshKeepsPreviousData(t *testing.T) {
	a := gitWideFixture()
	a.hc = &hc.Client{}
	a.post = func(func()) {}
	before := a.git.data.Status.Branch
	a.loadGit()
	if !a.git.loading {
		t.Fatal("refresh did not start")
	}
	if a.git.data.Status.Branch != before {
		t.Fatalf("data cleared at load start: %q", a.git.data.Status.Branch)
	}
	if entries := len(a.git.data.Status.Entries); entries == 0 {
		t.Fatal("entries cleared at load start")
	}
}

// The blank Git states say what is happening.
func TestGitVisibleLoadingAndDetailStates(t *testing.T) {
	a := gitWideFixture()
	a.git.data, a.git.loading = gitData{}, true
	tt := ui.NewTester(a.View, 1600, 900)
	if !tt.HasText("正在读取 Git…") {
		t.Fatalf("loading state missing: %q", tt.Texts())
	}

	a = gitWideFixture()
	a.inspector.width = 700
	tt = ui.NewTester(a.View, 1600, 900)
	if _, ok := tt.Find("git change list"); !ok {
		t.Fatalf("wide change list missing: %q", tt.Texts())
	}
	if _, ok := tt.Find("git detail empty"); ok {
		t.Fatalf("wide body still has an empty detail column: %q", tt.Texts())
	}
}

// Navigating to another directory keeps the old listing under a loading
// row instead of emptying the panel.
func TestFilesNavigationKeepsListingWhileLoading(t *testing.T) {
	a := filesPanelApp([]pathEntry{{Name: "README.md"}})
	a.files.rpc = &fakeFilesRPC{execRes: okExec("")}
	a.post = func(func()) {}
	a.files.seq = 1
	a.beginFilesNavigation(filesRequest{target: a.files.req.target, dir: "/srv/app/web"})

	if !a.files.loading {
		t.Fatal("navigation did not load")
	}
	if a.files.data.dir != "/srv/app" || len(a.files.data.entries) != 1 {
		t.Fatalf("previous listing discarded: %+v", a.files.data)
	}
	tt := ui.NewTester(a.View, 1100, 720)
	if !tt.HasText("README.md") {
		t.Fatalf("previous row missing: %q", tt.Texts())
	}
	if !tt.HasText("正在读取目录…") {
		t.Fatalf("loading row missing: %q", tt.Texts())
	}
}

// The truncation tooltip is derived from the limit that truncates.
func TestFilesTruncationTipUsesLimit(t *testing.T) {
	want := fmt.Sprintf("只读预览：超过 %d KiB", filesPreviewLimit/1024)
	if got := filesTruncationTip(); got != want {
		t.Fatalf("tip = %q, want %q", got, want)
	}
	if strings.Contains(filesTruncationTip(), "128") {
		t.Fatalf("tip still names the old limit: %q", filesTruncationTip())
	}
}

// A mirror with an old frame is marked frozen and can be restarted; a
// window the manager no longer holds clears the picture.
func TestComputerMirrorStaleAndWindowGone(t *testing.T) {
	a, fake, _ := newComputerPanelHarness(t)
	tt := ui.NewTester(a.View, 1600, 900)
	tt.Frame()
	if err := tt.Click("computer window picker"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("computer window 42"); err != nil {
		t.Fatal(err)
	}
	fake.emit(computerTestFrame(64, 64, 1))
	tt.Frame()
	if a.computer.bitmap == nil {
		t.Fatal("frame was not shown")
	}
	if !tt.HasText("实时") {
		t.Fatalf("live badge missing: %q", tt.Texts())
	}

	a.computer.lastFrame = time.Now().Add(-computerStaleAfter - time.Second)
	tt.Frame()
	if !tt.HasText("画面已停止") {
		t.Fatalf("stale overlay missing: %q", tt.Texts())
	}
	if _, ok := tt.Find("restart computer mirror"); !ok {
		t.Fatalf("restart action missing: %q", tt.Texts())
	}

	a.computerManagerIfAny().ClearMirror()
	tt.Frame()
	if a.computer.mirroring || a.computer.bitmap != nil {
		t.Fatalf("gone window kept the mirror: mirroring=%v bitmap=%v", a.computer.mirroring, a.computer.bitmap != nil)
	}
	if !tt.HasText("选择一个窗口开始镜像") {
		t.Fatalf("empty state missing after the window closed: %q", tt.Texts())
	}
}

// The exited terminal shows its code and a reconnect in the body, and its
// last screen no longer takes keys.
func TestTerminalExitedBannerAndReadOnly(t *testing.T) {
	h := newTerminalHarness(t)
	h.withRuns(workingTerminal("t7", "fix", "claude", "run1"))
	h.app.selectInspectorTab(inspectorTerminal)
	h.waitFor("live", func() bool { return h.app.terminal.phase == terminalLive })
	h.connFor("t7").end(&hc.AttachCloseError{Reason: "exited", ExitCode: i32(3)})
	h.waitFor("exited", func() bool { return h.app.terminal.phase == terminalExited })

	tt := ui.NewTester(h.app.View, 1400, 800)
	if !tt.HasText("退出码 3") {
		t.Fatalf("exit code missing: %q", tt.Texts())
	}
	if _, ok := tt.Find("reconnect terminal"); !ok {
		t.Fatalf("reconnect missing: %q", tt.Texts())
	}
	if err := tt.Click("reconnect terminal"); err != nil {
		t.Fatal(err)
	}
	h.waitCalls(2)
}

type terminalInputScreen struct {
	*fakeTermScreen
	keys int
}

func (s *terminalInputScreen) View(c *ui.Context) ui.Element {
	return ui.Box(c).Fill().Focusable().Label("terminal exited screen").
		HandleInput(func(ev ui.InputEvent) bool {
			if ev.Kind == ui.InputKeyDown {
				s.keys++
			}
			return true
		})
}

func TestTerminalExitedScreenTakesNoInput(t *testing.T) {
	screen := &terminalInputScreen{fakeTermScreen: newFakeTermScreen()}
	screen.Resize(80, 24)
	a := New("")
	a.git.open = true
	a.terminal.phase = terminalExited
	a.terminal.exitErr = &hc.AttachCloseError{Reason: "exited", ExitCode: i32(7)}
	a.terminal.screen = screen
	a.terminal.address = "t7"

	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Children(func() {
			a.terminalPanelHead(c)
			a.terminalPaneView(c, &a.terminal)
		})
	}, 760, 520)
	tt.Frame()
	if !tt.HasText("退出码 7") {
		t.Fatalf("banner missing: %q", tt.Texts())
	}
	r, ok := tt.Find("terminal exited screen")
	if !ok {
		t.Fatal("screen not built")
	}
	tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	tt.Key(0, ui.KeyA)
	tt.Frame()
	if screen.keys != 0 {
		t.Fatalf("exited screen took %d keys", screen.keys)
	}
}

// Refreshing a snapshot with a result asks first and can be cancelled.
func TestGitReviewRefreshAsksBeforeReplacing(t *testing.T) {
	a, _, result := reviewUIFixture(t)
	a.git.review.result = result
	tt := reviewUITester(a, 380)
	tt.Frame()
	reviewClick(t, tt, "refresh review snapshot")
	tt.Frame()
	if a.git.review.notice != gitReviewRefreshConfirm {
		t.Fatalf("notice = %q", a.git.review.notice)
	}
	if !tt.HasText(gitReviewRefreshConfirm) {
		t.Fatalf("confirmation not visible: %q", tt.Texts())
	}
	reviewClick(t, tt, "cancel review refresh")
	tt.Frame()
	if a.git.review.notice != "" {
		t.Fatalf("cancel kept notice %q", a.git.review.notice)
	}
}
