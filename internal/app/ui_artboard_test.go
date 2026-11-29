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
	if defaultSidebarWidth != 284 {
		t.Fatalf("default sidebar width = %v, want the artboard's 284", defaultSidebarWidth)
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

func TestSidebarSectionsAreCaptioned(t *testing.T) {
	_, tt := artboardSidebarFixture(t)
	tt.Frame()
	if _, ok := tt.Find("bot card"); !ok {
		t.Fatalf("the Bot card is missing: %q", tt.Texts())
	}
	for _, section := range []struct{ row, label string }{
		{"sidebar section 最近", "最近"},
	} {
		row, ok := tt.Find(section.row)
		if !ok {
			t.Fatalf("%s missing: %q", section.row, tt.Texts())
		}
		label, ok := tt.Find(section.label)
		if !ok || !tt.HasText(section.label) {
			t.Fatalf("section label %q is not visible: %q", section.label, tt.Texts())
		}
		if label.X < row.X || label.Y < row.Y || label.Y+label.H > row.Y+row.H {
			t.Fatalf("section label %q at %+v is not on its row %+v", section.label, label, row)
		}
	}
	for _, gone := range []string{"project section icon", "chats section", "BOTS", "CHATS"} {
		if _, ok := tt.Find(gone); ok {
			t.Fatalf("the sidebar still draws %q: %q", gone, tt.Texts())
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
	settingsGoTo(t, tt, "paths")
	for _, row := range []struct{ input, browse, detect, reset string }{
		{"hc path", "browse hc", "detect hc", "reset hc"},
		{"claude path", "browse claude", "detect claude", "reset claude"},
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
	settingsGoTo(t, tt, "appearance")
	for _, sample := range []string{"Aa 0123 · 界面", "正文预览：让聊天成为主角", "$ hc server start · ok"} {
		if !tt.HasText(sample) {
			t.Fatalf("missing font preview %q: %q", sample, tt.Texts())
		}
	}
}

func TestSidebarRowsUseArtboardHeight(t *testing.T) {
	_, tt := artboardSidebarFixture(t)
	tt.Frame()
	for _, row := range []struct {
		label string
		want  float32
	}{
		{"bot card", 56},
		{"chat row chat 1", sidebarChatRowHeight},
	} {
		rect, ok := tt.Find(row.label)
		if !ok || rect.H != row.want {
			t.Fatalf("%s = %+v, want %v high: %q", row.label, rect, row.want, tt.Texts())
		}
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
	if chatHeaderHeight != bandHeight || chatMessageGap != 10 || chatMessagePadding != 20 {
		t.Fatalf("chat rhythm = header %v, gap %v, padding %v, want header %v, gap 10, padding 20", chatHeaderHeight, chatMessageGap, chatMessagePadding, bandHeight)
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
	// Search lives behind the band's icon: the field takes no row until the
	// person asks for it.
	if _, ok := tt.Find("filter field"); ok {
		t.Fatalf("the filter row is visible before search opens: %q", tt.Texts())
	}
	if err := tt.Click("sidebar search"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	field, ok := tt.Find("filter field")
	if !ok || field.H != rowHeightDense {
		t.Fatalf("filter field = %+v, want %v high: %q", field, rowHeightDense, tt.Texts())
	}
	if _, ok := tt.Find("filter"); !ok {
		t.Fatalf("filter input missing: %q", tt.Texts())
	}
}

func TestInspectorPageHeadersShareOneHeight(t *testing.T) {
	if inspectorHeaderHeight != 42 {
		t.Fatalf("inspector header height = %v, want 42", inspectorHeaderHeight)
	}
	if chatHeaderHeight != bandHeight || inspectorHeaderHeight != bandHeight {
		t.Fatalf("header heights = chat %v, inspector %v, band %v", chatHeaderHeight, inspectorHeaderHeight, bandHeight)
	}
	a, tt := artboardSidebarFixture(t)
	a.git.open = true
	tt.Frame()
	header, ok := tt.Find("git panel header")
	if !ok || header.H != inspectorHeaderHeight {
		t.Fatalf("git header = %+v, want %v high: %q", header, inspectorHeaderHeight, tt.Texts())
	}
	pane, ok := tt.Find("inspector pane")
	if !ok || header.Y < pane.Y || header.X < pane.X {
		t.Fatalf("git header = %+v is not inside the inspector pane = %+v", header, pane)
	}
	chatHeader, ok := tt.Find("chat header")
	if !ok || chatHeader.Y != 0 || chatHeader.H != bandHeight {
		t.Fatalf("chat header = %+v does not keep the band %v", chatHeader, bandHeight)
	}
}

func TestToolRailUsesArtboardMetrics(t *testing.T) {
	// The rail is 75% of the original design: a 33 DIP pill with a 21 DIP
	// glyph and 6 DIP of air on either side.
	if toolRailWidth != 33 {
		t.Fatalf("tool rail width = %v, want 33", toolRailWidth)
	}
	a, tt := artboardSidebarFixture(t)
	a.git.open = true
	tt.Frame()
	chat, _ := tt.Find("chat pane")
	rail, ok := tt.Find("tool rail")
	if !ok || rail.W != toolRailWidth {
		t.Fatalf("tool rail = %+v, want %v wide: %q", rail, toolRailWidth, tt.Texts())
	}
	if rail.X < chat.X || rail.X+rail.W > chat.X+chat.W+0.5 {
		t.Fatalf("the strip %+v is outside the chat pane %+v", rail, chat)
	}
	button, ok := tt.Find("rail changes")
	if !ok || button.W != toolRailButtonSize || button.H != toolRailButtonSize {
		t.Fatalf("rail button = %+v, want %vx%v: %q", button, toolRailButtonSize, toolRailButtonSize, tt.Texts())
	}
	for _, label := range []string{
		"rail changes", "rail history", "rail review", "rail files",
		"rail tool terminal", "rail tool memory", "rail tool github",
	} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("rail entry %q missing: %q", label, tt.Texts())
		}
	}
	for _, removed := range []string{"rail tool capabilities", "rail tool browser", "rail tool computer"} {
		if _, ok := tt.Find(removed); ok {
			t.Fatalf("the removed %s entry is still on the rail: %q", removed, tt.Texts())
		}
	}
	if _, ok := tt.Find("inspector toolbar"); ok {
		t.Fatalf("the old inspector toolbar still renders: %q", tt.Texts())
	}
}

// TestWindowBandHoldsLightsWordmarkAndHeaders pins the window's one top
// row: the sidebar's first cell clears the traffic lights, and the chat
// and tool panes each start with their own 42 DIP header at the window's
// top edge, with no shared toolbar or tab strip between them.
func TestWindowBandHoldsLightsWordmarkAndHeaders(t *testing.T) {
	a, tt := artboardSidebarFixture(t)
	a.git.open = true
	tt.SetTitleBar(ui.TitleBar{Height: bandHeight, Left: 62})
	tt.Frame()

	cell, ok := tt.Find("window cell")
	if !ok || cell.Y != 0 || cell.H != bandHeight {
		t.Fatalf("window cell = %+v, want the top %v: %q", cell, bandHeight, tt.Texts())
	}
	// The band clears the window controls and nothing else; the app's name
	// is not printed there.
	if mark, ok := tt.Find("wordmark"); ok {
		t.Fatalf("the top band still prints a wordmark: %+v", mark)
	}
	if _, ok := tt.Find("new session sidebar"); !ok {
		t.Fatalf("the new chat button left the band: %q", tt.Texts())
	}

	header, ok := tt.Find("chat header")
	if !ok || header.Y != 0 || header.H != bandHeight {
		t.Fatalf("chat header = %+v, want the top %v: %q", header, bandHeight, tt.Texts())
	}
	pane, ok := tt.Find("inspector pane")
	if !ok || pane.Y != 0 {
		t.Fatalf("inspector pane = %+v, want to start at the window's top edge: %q", pane, tt.Texts())
	}
	gitHeader, ok := tt.Find("git panel header")
	if !ok || gitHeader.H != inspectorHeaderHeight || gitHeader.Y != 0 {
		t.Fatalf("git header = %+v, want %v high at the top edge: %q", gitHeader, inspectorHeaderHeight, tt.Texts())
	}
	for _, label := range []string{"git tabs", "inspector toolbar"} {
		if _, ok := tt.Find(label); ok {
			t.Fatalf("the old %s row still renders: %q", label, tt.Texts())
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
	chatPane, _ := tt.Find("chat pane")
	composer, _ := tt.Find("composer")
	if pane.X < chatPane.X+chatPane.W-1 ||
		composer.X < header.X || composer.X+composer.W > chatPane.X+chatPane.W+1 {
		t.Fatalf("band crowds the columns: header=%+v pane=%+v chat=%+v composer=%+v",
			header, pane, chatPane, composer)
	}

	// A toolbar button inside the drag handle still takes its click.
	if err := tt.Click("settings"); err != nil {
		t.Fatalf("toolbar button is not clickable: %v", err)
	}
	if !a.settingsOpen {
		t.Fatal("settings did not open from the toolbar")
	}
}

// TestGitHeaderShowsTheSummaryCounts pins the diffstat totals to the one
// header row: the file count and additions/deletions, with no separate
// summary row and no per-file diffstat in the body.
func TestGitHeaderShowsTheSummaryCounts(t *testing.T) {
	a := gitAppWithEntries(
		git.Entry{X: "M", Y: " ", Path: "src/server.go"},
	)
	a.git.data.Stat.Text = " src/server.go | 10 +++++++---\n 1 file changed, 7 insertions(+), 3 deletions(-)\n"
	tt := ui.NewTester(a.View, 1200, 800)
	tt.Frame()
	if tt.HasText(" src/server.go | 10 +++++++---") {
		t.Fatalf("per-file diffstat still rendered: %q", tt.Texts())
	}
	if tt.HasText("1 file changed, 7 insertions(+), 3 deletions(-)") {
		t.Fatalf("the old summary row still renders: %q", tt.Texts())
	}
	header, ok := tt.Find("git panel header")
	if !ok {
		t.Fatalf("git header missing: %q", tt.Texts())
	}
	for _, want := range []string{"1 文件", "+7", "−3"} {
		rect, ok := tt.Find(want)
		if !ok {
			t.Fatalf("header count %q missing: %q", want, tt.Texts())
		}
		if rect.Y < header.Y || rect.Y+rect.H > header.Y+header.H {
			t.Fatalf("header count %q leaves the header row: %+v header=%+v", want, rect, header)
		}
	}
}
