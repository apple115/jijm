package app

import (
	"math"
	"testing"

	"github.com/egoist/mygo/ui"

	"jijm/internal/git"
)

// artboardSidebarFixture has one project, one chat and one run so every
// sidebar section draws.
func artboardSidebarFixture(t *testing.T) (*App, *ui.Tester) {
	t.Helper()
	a, chat, tt := composerFixture(t)
	a.projects = []Project{{ID: "p1", Name: "jijm", Path: "/code/jijm"}}
	chat.meta.ProjectID = "p1"
	a.runs = []Run{{ID: "r1", Terminal: "t7", State: "working", Project: "p1", ChatID: chat.meta.ID}}
	return a, tt
}

func TestSidebarUsesCalmWidth(t *testing.T) {
	if defaultSidebarWidth != 248 {
		t.Fatalf("default sidebar width = %v, want 248", defaultSidebarWidth)
	}
	_, tt := artboardSidebarFixture(t)
	tt.Frame()
	chat, ok := tt.Find("chat pane")
	if !ok {
		t.Fatalf("chat pane missing: %q", tt.Texts())
	}
	if chat.X < defaultSidebarWidth-1 {
		t.Fatalf("chat pane starts at %v, sidebar is %v", chat.X, defaultSidebarWidth)
	}
}

func TestSidebarSectionsAreIconLed(t *testing.T) {
	_, tt := artboardSidebarFixture(t)
	tt.Frame()
	for _, text := range []string{"项目", "运行"} {
		if tt.HasText(text) {
			t.Fatalf("section label %q is still visible text: %q", text, tt.Texts())
		}
	}
	for _, label := range []string{"project section", "runs section", "runs count"} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("%s missing: %q", label, tt.Texts())
		}
	}
}

func TestSettingsChoicesSpeakLabels(t *testing.T) {
	settingsFile(t)
	a := New("")
	a.openSettings()
	tt := ui.NewTester(a.View, 900, 900)
	tt.Frame()
	for _, want := range []string{"默认", "跟随系统"} {
		if !tt.HasText(want) {
			t.Fatalf("missing choice label %q: %q", want, tt.Texts())
		}
	}
}

func TestSettingsPathRowsShareOneLine(t *testing.T) {
	a := New("")
	a.settingsOpen = true
	tt := ui.NewTester(a.View, 900, 900)
	tt.Frame()
	for _, row := range []struct{ input, browse, detect, reset string }{
		{"hc path", "browse hc", "detect hc", "reset hc"},
		{"node path", "browse node", "detect node", "reset node"},
		{"sidecar path", "browse sidecar", "detect sidecar", "reset sidecar"},
	} {
		input, ok := tt.Find(row.input)
		if !ok {
			t.Fatalf("%s missing: %q", row.input, tt.Texts())
		}
		for _, label := range []string{row.browse, row.detect, row.reset} {
			b, ok := tt.Find(label)
			if !ok {
				t.Fatalf("%s missing: %q", label, tt.Texts())
			}
			center := b.Y + b.H/2
			if math.Abs(float64(center-(input.Y+input.H/2))) > 1 {
				t.Fatalf("%s is on another row than %s: %+v vs %+v", label, row.input, b, input)
			}
		}
	}
}

func TestSettingsFontRowsShowLivePreview(t *testing.T) {
	a := New("")
	a.settingsOpen = true
	tt := ui.NewTester(a.View, 900, 900)
	tt.Frame()
	for _, sample := range []string{"Aa 0123 · 界面", "正文预览：让聊天成为主角", "$ hc server start"} {
		if !tt.HasText(sample) {
			t.Fatalf("missing font preview %q: %q", sample, tt.Texts())
		}
	}
}

func TestSidebarRowsUseArtboardHeight(t *testing.T) {
	_, tt := artboardSidebarFixture(t)
	tt.Frame()
	for _, label := range []string{"sidebar project jijm", "chat row chat 1"} {
		row, ok := tt.Find(label)
		if !ok || row.H < 30 || row.H > 34 {
			t.Fatalf("%s = %+v, want about 32 high: %q", label, row, tt.Texts())
		}
	}
}

func TestRunRowsShowCwdUnderTheChip(t *testing.T) {
	a, tt := artboardSidebarFixture(t)
	a.runs[0].Cwd = "/srv/site"
	tt.Frame()
	if !tt.HasText("t7") || !tt.HasText("/srv/site") {
		t.Fatalf("run chip or cwd missing: %q", tt.Texts())
	}
}

func TestComposerSendIsThePrimaryAction(t *testing.T) {
	_, tt := artboardSidebarFixture(t)
	tt.Frame()
	send, ok := tt.Find("send")
	if !ok || math.Abs(float64(send.W-26)) > 0.01 || math.Abs(float64(send.H-26)) > 0.01 {
		t.Fatalf("send = %+v, want 26x26: %q", send, tt.Texts())
	}
}

func TestChatUsesCalmRhythm(t *testing.T) {
	if chatHeaderHeight != 52 || chatMessageGap != 22 || chatMessagePadding != 28 {
		t.Fatalf("chat rhythm = header %v, gap %v, padding %v", chatHeaderHeight, chatMessageGap, chatMessagePadding)
	}
	_, tt := artboardSidebarFixture(t)
	tt.Frame()
	header, ok := tt.Find("chat header")
	if !ok || header.H != 52 {
		t.Fatalf("chat header = %+v, want 52 high: %q", header, tt.Texts())
	}
}

func TestSidebarFilterIsAControl(t *testing.T) {
	_, tt := artboardSidebarFixture(t)
	tt.Frame()
	field, ok := tt.Find("filter field")
	if !ok || field.H != 30 {
		t.Fatalf("filter field = %+v, want 30 high: %q", field, tt.Texts())
	}
	if _, ok := tt.Find("filter"); !ok {
		t.Fatalf("filter input missing: %q", tt.Texts())
	}
}

func TestMachinesSectionIsIconLed(t *testing.T) {
	a, tt := artboardSidebarFixture(t)
	a.machines = []Machine{{Name: "local", Local: true}}
	tt.Frame()
	if tt.HasText("机器") {
		t.Fatalf("machines label is still visible text: %q", tt.Texts())
	}
	if _, ok := tt.Find("machines section"); !ok {
		t.Fatalf("machines section missing: %q", tt.Texts())
	}
	if _, ok := tt.Find("machines count"); ok {
		t.Fatalf("machines count is still drawn: %q", tt.Texts())
	}
}

func TestInspectorPageHeadersShareOneHeight(t *testing.T) {
	if inspectorHeaderHeight != 42 {
		t.Fatalf("inspector header height = %v, want 42", inspectorHeaderHeight)
	}
	a, tt := artboardSidebarFixture(t)
	a.git.open = true
	tt.Frame()
	header, ok := tt.Find("git panel header")
	if !ok || header.H != inspectorHeaderHeight {
		t.Fatalf("git header = %+v, want %v high: %q", header, inspectorHeaderHeight, tt.Texts())
	}
}

func TestInspectorTabsUseArtboardMetrics(t *testing.T) {
	a, tt := artboardSidebarFixture(t)
	a.git.open = true
	tt.Frame()
	toolbar, ok := tt.Find("inspector toolbar")
	if !ok || toolbar.H != 48 {
		t.Fatalf("inspector toolbar = %+v, want 48 high: %q", toolbar, tt.Texts())
	}
	tab, ok := tt.Find("git tab")
	if !ok || tab.W != 28 || tab.H != 28 {
		t.Fatalf("git tab = %+v, want 28x28: %q", tab, tt.Texts())
	}
}

func TestGitStatShowsOneSummaryLine(t *testing.T) {
	a := gitAppWithEntries(
		git.Entry{X: "M", Y: " ", Path: "src/server.go"},
	)
	a.git.data.Stat.Text = " src/server.go | 10 +++++++---\n 1 file changed, 7 insertions(+), 3 deletions(-)\n"
	tt := ui.NewTester(a.View, 1200, 800)
	tt.Frame()
	if tt.HasText(" src/server.go | 10 +++++++---") {
		t.Fatalf("per-file diffstat still rendered: %q", tt.Texts())
	}
	if !tt.HasText("1 file changed, 7 insertions(+), 3 deletions(-)") {
		t.Fatalf("summary line missing: %q", tt.Texts())
	}
}
