package app

import (
	"math"
	"testing"

	"github.com/egoist/mygo/ui"
)

func inspectorLayoutFixture() (*App, *ui.Tester) {
	a := New("")
	a.git.open = true
	a.inspector.tab = inspectorMemory
	a.appendUser("请检查这个页面在窄窗口下是否仍然可以操作。")
	a.appendAssistant("layout-preview", "聊天内容应当随检查器宽度重新排版。右侧展开后，可以继续阅读消息并编辑输入框。\n\nThe conversation wraps into the available space as the inspector grows.")
	return a, ui.NewTester(a.View, 1400, 800)
}

// TestInspectorActiveIconFolds pins the strip's one toggle rule: the icon of
// the tab already shown folds the panel, any other icon opens it there.
func TestInspectorActiveIconFolds(t *testing.T) {
	a, tt := inspectorLayoutFixture()
	tt.Frame()
	if err := tt.Click("rail tool memory"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.git.open {
		t.Fatal("clicking the shown tool did not fold the panel")
	}
	if err := tt.Click("rail tool terminal"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.git.open || a.inspector.tab != inspectorTerminal {
		t.Fatalf("a folded panel did not open on another tool: open=%v tab=%v", a.git.open, a.inspector.tab)
	}
}

func TestInspectorRailHasNoFloatButton(t *testing.T) {
	a, tt := inspectorLayoutFixture()
	tt.Frame()
	if !a.git.open {
		t.Fatal("fixture has no open inspector")
	}
	if _, ok := tt.Find("rail float"); ok {
		t.Fatalf("the rail still draws the float button: %q", tt.Texts())
	}
	if _, ok := tt.Find("rail dock"); ok {
		t.Fatalf("the rail still draws a shape button: %q", tt.Texts())
	}
	if _, ok := tt.Find("tool card"); ok {
		t.Fatalf("the rail drew the floating card: %q", tt.Texts())
	}
	if _, ok := tt.Find("inspector pane"); !ok {
		t.Fatalf("the fixture lost its inspector column: %q", tt.Texts())
	}
	captureRenderEvidence(t, renderEvidenceDir(t), "inspector-rail-after-float-removal.png", tt)
}

// dockedInspectorFixture is the right-hand column with its separate width.
func dockedInspectorFixture(t *testing.T) (*App, *ui.Tester) {
	t.Helper()
	a, tt := inspectorLayoutFixture()
	a.inspector.width = gitPanelWidth
	return a, tt
}

// TestInspectorDragBoundsAndBreakpoint is the docked column's old contract:
// the divider resizes it to 60% at most, the sidebar keeps its own split,
// the chat never falls under its controls, and the wide tools start at 480.
func TestInspectorDragBoundsAndBreakpoint(t *testing.T) {
	for _, window := range []int{1400, 1600} {
		a, tt := dockedInspectorFixture(t)
		tt.SetSize(window, 800)
		tt.Frame()
		pane, _ := tt.Find("inspector pane")
		if pane.W != gitPanelWidth {
			t.Fatalf("initial panel %+v", pane)
		}
		// Drag the existing sidebar split to 10%, then the inspector to 60%.
		x, y := a.sidebarWidth+0.5, float32(100)
		tt.Press(x, y)
		tt.Move(float32(window)*0.1+0.5, y)
		tt.Release(float32(window)*0.1+0.5, y)
		tt.Frame()
		if math.Abs(float64(a.sidebarWidth-float32(window)*0.1)) > 1 {
			t.Fatalf("window=%d sidebar cannot reach 10%%: %v", window, a.sidebarWidth)
		}
		divider, ok := tt.Find("resize inspector")
		if !ok {
			t.Fatal("missing resize handle")
		}
		x = divider.X + divider.W/2
		tt.Press(x, y)
		tt.Move(x-1500, y)
		tt.Release(x-1500, y)
		tt.Frame()
		pane, _ = tt.Find("inspector pane")
		chat, _ := tt.Find("chat pane")
		wantChat := float32(window)*0.3 - 1 - inspectorDividerWidth
		if math.Abs(float64(pane.W-float32(window)*0.6)) > 1 || math.Abs(float64(chat.W-wantChat)) > 1 || chat.X+chat.W > pane.X {
			t.Fatalf("window=%d sidebar=%v panel=%+v chat=%+v request=%v", window, a.sidebarWidth, pane, chat, a.inspector.width)
		}
		requested := a.inspector.width
		tt.SetSize(820, 520)
		tt.Frame()
		pane, _ = tt.Find("inspector pane")
		chat, _ = tt.Find("chat pane")
		if chat.W < minChatPaneWidth || pane.X+pane.W > 821 || a.inspector.width != requested {
			t.Fatalf("shrinking lost width or chat controls: panel=%+v chat=%+v request=%v", pane, chat, a.inspector.width)
		}
		tt.SetSize(window, 800)
		tt.Frame()
		pane, _ = tt.Find("inspector pane")
		if math.Abs(float64(pane.W-requested)) > 1 {
			t.Fatalf("expanded window did not restore inspector: %+v want %v", pane, requested)
		}
		for _, width := range []float32{479, 480} {
			a.inspector.width = width
			tt.Frame()
			pane, _ = tt.Find("inspector pane")
			wide := pane.W >= inspectorWideWidth
			if wide != (width >= 480) {
				t.Fatalf("breakpoint at %v wide=%v (pane.W=%v)", width, wide, pane.W)
			}
		}
		divider, _ = tt.Find("resize inspector")
		tt.Press(divider.X+3, 100)
		tt.Release(divider.X+3, 100)
		tt.Key(0, ui.KeyLeft)
		tt.Frame()
		if a.inspector.width != 490 {
			t.Fatalf("keyboard width=%v", a.inspector.width)
		}
	}
}

// TestInspectorSmallWindowNeverOverlapsChat is the docked column's small
// window rule: the panel never grows past 60% or into the chat, and the
// composer's controls stay inside their own row.
func TestInspectorSmallWindowNeverOverlapsChat(t *testing.T) {
	for _, width := range []float32{1600, 1400, 1200, 1000, 820, 640, 480} {
		a, tt := dockedInspectorFixture(t)
		a.inspector.width = 960
		tt.SetSize(int(width), 600)
		tt.Frame()
		tt.Frame()
		pane, _ := tt.Find("inspector pane")
		chat, _ := tt.Find("chat pane")
		composer, _ := tt.Find("composer")
		if pane.W < 0 || pane.W > width*0.6+1 || chat.W < 0 || composer.W < 0 || chat.X+chat.W > pane.X+1 || pane.X+pane.W > width+1 {
			t.Fatalf("window=%v panel=%+v chat=%+v composer=%+v sidebar=%v", width, pane, chat, composer, a.sidebarWidth)
		}
		if width >= minChatPaneWidth+7 && chat.W < minChatPaneWidth-1 {
			t.Fatalf("chat too small at %v: %+v", width, chat)
		}
		if width >= 820 {
			previous := composer.X
			for _, label := range []string{"chat model", "chat effort", "chat permission", "send"} {
				bounds, ok := tt.Find(label)
				if !ok || bounds.W <= 0 || bounds.X < previous || bounds.X+bounds.W > composer.X+composer.W+1 {
					t.Fatalf("window=%v %q overlaps or leaves composer: bounds=%+v composer=%+v", width, label, bounds, composer)
				}
				previous = bounds.X + bounds.W
			}
		}
	}
}

// TestInspectorRailAndColumnStates pins the rail's two shapes: the folded
// rail and the rail beside the open column. Open and tab survive the switch.
func TestInspectorRailAndColumnStates(t *testing.T) {
	a := New("")
	a.git.open = true
	a.inspector.tab = inspectorTerminal
	tt := ui.NewTester(a.View, 1400, 800)
	tt.Frame()
	// State 2 is the launch default: rail over the conversation plus the
	// column beside it.
	if !a.git.open || a.inspector.tab != inspectorTerminal {
		t.Fatalf("default state = open %v tab %v", a.git.open, a.inspector.tab)
	}
	rail, ok := tt.Find("tool rail")
	if !ok || math.Abs(float64(rail.W-toolRailWidth)) > 0.5 {
		t.Fatalf("state 2 rail = %+v, want %v wide", rail, toolRailWidth)
	}
	pane, ok := tt.Find("inspector pane")
	if !ok || math.Abs(float64(pane.W-gitPanelWidth)) > 1 {
		t.Fatalf("state 2 pane = %+v, want %v wide", pane, gitPanelWidth)
	}
	if _, ok := tt.Find("resize inspector"); !ok {
		t.Fatalf("state 2 lost its divider: %q", tt.Texts())
	}
	if _, ok := tt.Find("inspector toolbar"); ok {
		t.Fatalf("state 2 drew a horizontal tool row: %q", tt.Texts())
	}
	for _, label := range []string{"rail changes", "rail tool terminal", "rail files"} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("state 2 rail lost %q: %q", label, tt.Texts())
		}
	}
	if _, ok := tt.Find("rail float"); ok {
		t.Fatalf("state 2 drew a float button: %q", tt.Texts())
	}
	if _, ok := tt.Find("rail dock"); ok {
		t.Fatalf("state 2 drew a shape button: %q", tt.Texts())
	}

	// Clicking the shown tool folds to state 3: the whole rail stays, the
	// column goes, and no single-button replacement appears.
	if err := tt.Click("rail tool terminal"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.git.open {
		t.Fatal("clicking the shown tool did not fold the panel")
	}
	rail, ok = tt.Find("tool rail")
	if !ok || math.Abs(float64(rail.W-toolRailWidth)) > 0.5 {
		t.Fatalf("state 3 rail = %+v, want %v wide", rail, toolRailWidth)
	}
	if _, ok := tt.Find("inspector pane"); ok {
		t.Fatalf("state 3 still draws the column: %q", tt.Texts())
	}
	if _, ok := tt.Find("tool panel button"); ok {
		t.Fatalf("state 3 replaced the rail with one button: %q", tt.Texts())
	}
	if _, ok := tt.Find("resize inspector"); ok {
		t.Fatalf("state 3 drew a divider: %q", tt.Texts())
	}
	for _, label := range []string{"rail changes", "rail files", "rail tool terminal", "rail tool github"} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("state 3 rail lost %q: %q", label, tt.Texts())
		}
	}

	// A tool icon opens the column at that tab.
	if err := tt.Click("rail tool terminal"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.git.open || a.inspector.tab != inspectorTerminal {
		t.Fatalf("state 3 tool click = open %v tab %v", a.git.open, a.inspector.tab)
	}
	if _, ok := tt.Find("inspector pane"); !ok {
		t.Fatalf("a tool click did not open the column: %q", tt.Texts())
	}
	if err := tt.Click("rail files"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.git.open || a.inspector.tab != inspectorFiles {
		t.Fatalf("rail files = open %v tab %v", a.git.open, a.inspector.tab)
	}
}

// TestInspectorShortcutsOpenAndResetColumn pins Cmd+1..8 opening the tab in
// the column, and a close resetting the panel for the next open.
func TestInspectorShortcutsOpenAndResetColumn(t *testing.T) {
	a := New("")
	tt := ui.NewTester(a.View, 1400, 800)
	tt.Frame()
	tt.Key(ui.Cmd, ui.Key2)
	tt.Frame()
	if !a.git.open || a.inspector.tab != inspectorTerminal {
		t.Fatalf("Cmd+2 = open %v tab %v", a.git.open, a.inspector.tab)
	}
	if _, ok := tt.Find("inspector pane"); !ok {
		t.Fatalf("Cmd+2 did not open the column: %q", tt.Texts())
	}
	tt.Key(ui.Cmd, ui.Key3)
	tt.Frame()
	if !a.git.open || a.inspector.tab != inspectorFiles {
		t.Fatalf("Cmd+3 = open %v tab %v", a.git.open, a.inspector.tab)
	}
	tt.Key(ui.Cmd|ui.Shift, ui.KeyI)
	tt.Frame()
	if a.git.open {
		t.Fatal("close left the panel open")
	}
	tt.Key(ui.Cmd, ui.Key2)
	tt.Frame()
	if !a.git.open || a.inspector.tab != inspectorTerminal {
		t.Fatalf("reopen = open %v tab %v", a.git.open, a.inspector.tab)
	}
}

