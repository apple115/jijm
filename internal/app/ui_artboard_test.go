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
	a.inspector.docked = false
	a.projects = []Project{{ID: "p1", Name: "jijm", Path: "/code/jijm"}}
	chat.meta.ProjectID = "p1"
	a.runs = []Run{{ID: "r1", Terminal: "t7", State: "working", Project: "p1", ChatID: chat.meta.ID}}
	return a, tt
}

func TestSidebarUsesCalmWidth(t *testing.T) {
	if defaultSidebarWidth != 200 {
		t.Fatalf("default sidebar width = %v, want 200", defaultSidebarWidth)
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

// TestSidebarSectionsAreCaptioned pins the section head as the design draws
// it: one uppercase word in the quietest ink, its total at the far edge, and
// no glyph mark of any kind.
func TestSidebarSectionsAreCaptioned(t *testing.T) {
	_, tt := artboardSidebarFixture(t)
	tt.Frame()
	for _, section := range []struct{ row, label string }{
		{"project section row", "PROJECTS"},
		{"chats section row", "CHATS"},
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
	for _, gone := range []string{"project section icon", "chats section"} {
		if _, ok := tt.Find(gone); ok {
			t.Fatalf("the section still draws its old glyph %q: %q", gone, tt.Texts())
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
		{"sidebar project jijm", sidebarProjectRowHeight},
		{"chat row chat 1", sidebarRowHeight},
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
	field, ok := tt.Find("filter field")
	if !ok || field.H != rowHeightDense {
		t.Fatalf("filter field = %+v, want %v high: %q", field, rowHeightDense, tt.Texts())
	}
	if _, ok := tt.Find("filter"); !ok {
		t.Fatalf("filter input missing: %q", tt.Texts())
	}
	// An empty, unfocused field shows the ⌘K shortcut at its right end.
	if _, ok := tt.Find("filter shortcut"); !ok {
		t.Fatalf("idle filter shortcut missing: %q", tt.Texts())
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
	card, ok := tt.Find("tool card")
	if !ok || header.Y < card.Y || header.X < card.X {
		t.Fatalf("git header = %+v is not inside the card = %+v", header, card)
	}
	chatHeader, ok := tt.Find("chat header")
	if !ok || chatHeader.Y != 0 || chatHeader.H != bandHeight {
		t.Fatalf("chat header = %+v does not keep the band %v", chatHeader, bandHeight)
	}
}

func TestToolRailUsesArtboardMetrics(t *testing.T) {
	// The design's rail is a 44 DIP pill: a 28 DIP glyph with 8 DIP of air.
	if toolRailWidth != 44 {
		t.Fatalf("tool rail width = %v, want 44", toolRailWidth)
	}
	a, tt := artboardSidebarFixture(t)
	a.git.open = true
	tt.Frame()
	card, ok := tt.Find("tool card")
	if !ok || card.W != toolCardWidth {
		t.Fatalf("tool card = %+v, want %v wide: %q", card, toolCardWidth, tt.Texts())
	}
	rail, ok := tt.Find("tool rail")
	if !ok || rail.W != toolRailWidth {
		t.Fatalf("tool rail = %+v, want %v wide: %q", rail, toolRailWidth, tt.Texts())
	}
	if rail.X < card.X || rail.X+rail.W > card.X+card.W+0.5 {
		t.Fatalf("the strip %+v is not the card's right edge %+v", rail, card)
	}
	button, ok := tt.Find("rail changes")
	if !ok || button.W != 28 || button.H != 28 {
		t.Fatalf("rail button = %+v, want 28x28: %q", button, tt.Texts())
	}
	for _, label := range []string{
		"rail changes", "rail history", "rail review", "rail files",
		"rail tool terminal", "rail tool browser", "rail tool computer",
		"rail tool memory", "rail tool github",
	} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("rail entry %q missing: %q", label, tt.Texts())
		}
	}
	if _, ok := tt.Find("rail tool capabilities"); ok {
		t.Fatalf("the removed 技能与 MCP entry is still on the rail: %q", tt.Texts())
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
	card, ok := tt.Find("tool card")
	if !ok || card.Y < bandHeight+toolRailInset-0.5 {
		t.Fatalf("card = %+v, want to start below the band's header: %q", card, tt.Texts())
	}
	pane, ok := tt.Find("inspector pane")
	if !ok || pane.Y < card.Y {
		t.Fatalf("inspector pane = %+v, want to start inside the card %+v: %q", pane, card, tt.Texts())
	}
	gitHeader, ok := tt.Find("git panel header")
	if !ok || gitHeader.H != inspectorHeaderHeight || gitHeader.Y < card.Y {
		t.Fatalf("git header = %+v, want %v high inside the card: %q", gitHeader, inspectorHeaderHeight, tt.Texts())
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
	card, _ = tt.Find("tool card")
	chatPane, _ := tt.Find("chat pane")
	composer, _ := tt.Find("composer")
	if card.X+card.W > chatPane.X+chatPane.W+1 || card.X < chatPane.X ||
		composer.X < header.X || composer.X+composer.W > chatPane.X+chatPane.W+1 {
		t.Fatalf("band crowds the columns: header=%+v card=%+v chat=%+v composer=%+v",
			header, card, chatPane, composer)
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
