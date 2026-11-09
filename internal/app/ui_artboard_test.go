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
	// The artboard tests draw the opened Runs section; the folded default
	// has its own tests.
	a.sidebarView().runsOpen = true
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
	for _, section := range []struct{ icon, label string }{
		{"project section icon", "项目"},
		{"runs section", "运行"},
	} {
		icon, ok := tt.Find(section.icon)
		if !ok {
			t.Fatalf("%s missing: %q", section.icon, tt.Texts())
		}
		label, ok := tt.Find(section.label)
		if !ok || !tt.HasText(section.label) {
			t.Fatalf("section label %q is not visible: %q", section.label, tt.Texts())
		}
		if icon.X+icon.W > label.X {
			t.Fatalf("%s at %.1f is not left of %q at %.1f", section.icon, icon.X, section.label, label.X)
		}
		if math.Abs(float64(icon.Y+icon.H/2-(label.Y+label.H/2))) > 1 {
			t.Fatalf("%s and %q are not on one row", section.icon, section.label)
		}
	}
	for _, label := range []string{"project section row", "runs section row"} {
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
	if chatHeaderHeight != bandHeight || chatMessageGap != 22 || chatMessagePadding != 28 {
		t.Fatalf("chat rhythm = header %v, gap %v, padding %v", chatHeaderHeight, chatMessageGap, chatMessagePadding)
	}
	_, tt := artboardSidebarFixture(t)
	tt.Frame()
	header, ok := tt.Find("chat header")
	if !ok || header.H != bandHeight {
		t.Fatalf("chat header = %+v, want %v high: %q", header, bandHeight, tt.Texts())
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
	icon, ok := tt.Find("machines section")
	if !ok {
		t.Fatalf("machines icon missing: %q", tt.Texts())
	}
	label, ok := tt.Find("机器")
	if !ok || !tt.HasText("机器") {
		t.Fatalf("machines label is not visible: %q", tt.Texts())
	}
	if icon.X+icon.W > label.X {
		t.Fatalf("machines icon at %.1f is not left of the label at %.1f", icon.X, label.X)
	}
	if _, ok := tt.Find("machines section row"); !ok {
		t.Fatalf("machines section missing: %q", tt.Texts())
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
	if !ok || toolbar.H != bandHeight {
		t.Fatalf("inspector toolbar = %+v, want %v high: %q", toolbar, bandHeight, tt.Texts())
	}
	tab, ok := tt.Find("git tab")
	if !ok || tab.W != 24 || tab.H != 24 {
		t.Fatalf("git tab = %+v, want 24x24: %q", tab, tt.Texts())
	}
}

// TestWindowBandHoldsLightsWordmarkAndTabs pins the window's own top
// band: the sidebar's first cell clears the traffic lights, the chat
// toolbar starts at the window's top edge, and the inspector's tabs sit
// over the column they control.
func TestWindowBandHoldsLightsWordmarkAndTabs(t *testing.T) {
	a, tt := artboardSidebarFixture(t)
	a.git.open = true
	tt.SetTitleBar(ui.TitleBar{Height: bandHeight, Left: 62})
	tt.Frame()

	cell, ok := tt.Find("window cell")
	if !ok || cell.Y != 0 || cell.H != bandHeight {
		t.Fatalf("window cell = %+v, want the top %v: %q", cell, bandHeight, tt.Texts())
	}
	mark, ok := tt.Find("wordmark")
	if !ok || mark.X < 62 {
		t.Fatalf("wordmark = %+v, want right of the traffic lights at 62: %q", mark, tt.Texts())
	}

	header, ok := tt.Find("chat header")
	if !ok || header.Y != 0 || header.H != bandHeight {
		t.Fatalf("chat header = %+v, want the top %v: %q", header, bandHeight, tt.Texts())
	}
	pane, ok := tt.Find("inspector pane")
	if !ok || pane.Y != bandHeight {
		t.Fatalf("inspector pane = %+v, want to start below the band: %q", pane, tt.Texts())
	}
	for _, label := range []string{"git tab", "terminal tab", "files tab", "browser tab", "computer tab", "capabilities tab"} {
		rect, ok := tt.Find(label)
		if !ok || rect.Y < 0 || rect.Y+rect.H > bandHeight || rect.X < header.X+header.W {
			t.Fatalf("%s = %+v, want inside the band right of the chat zone %+v: %q", label, rect, header, tt.Texts())
		}
	}
	messages, ok := tt.Find("chat messages")
	if !ok || messages.Y < bandHeight {
		t.Fatalf("chat messages = %+v, want to start below the band: %q", messages, tt.Texts())
	}

	// At the smallest window the band still leaves the columns apart.
	tt.SetSize(820, 520)
	tt.Frame()
	header, _ = tt.Find("chat header")
	pane, _ = tt.Find("inspector pane")
	composer, _ := tt.Find("composer")
	if header.X+header.W > pane.X+1 || pane.X+pane.W > 821 ||
		composer.X < header.X || composer.X+composer.W > pane.X {
		t.Fatalf("band crowds the columns: header=%+v pane=%+v composer=%+v", header, pane, composer)
	}

	// A toolbar button inside the drag handle still takes its click.
	if err := tt.Click("settings"); err != nil {
		t.Fatalf("toolbar button is not clickable: %v", err)
	}
	if !a.settingsOpen {
		t.Fatal("settings did not open from the toolbar")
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
