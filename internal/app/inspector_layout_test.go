package app

import (
	"math"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func inspectorLayoutFixture() (*App, *ui.Tester) {
	a := New("")
	a.git.open = true
	// These cases are the floating card; the docked column has its own
	// fixture and the launch default is covered separately.
	a.inspector.docked = false
	a.inspector.tab = inspectorBrowser
	a.setBrowserPane(&fakeBrowserDevTools{})
	a.browser.address = "http://localhost:3000"
	a.browserActiveTab().url = "http://localhost:3000"
	a.appendUser("请检查这个页面在窄窗口下是否仍然可以操作。")
	a.appendAssistant("layout-preview", "聊天内容应当随检查器宽度重新排版。右侧展开后，可以继续阅读消息并编辑输入框。\n\nThe conversation wraps into the available space as the inspector grows.")
	return a, ui.NewTester(a.View, 1400, 800)
}

// TestToolCardGeometry pins the floating card's two shapes at the thread's
// top-right corner: collapsed it is only the 44 DIP tool strip, expanded it
// adds the 252 DIP panel beside it. The chat pane keeps its full width in
// both shapes.
func TestToolCardGeometry(t *testing.T) {
	_, tt := inspectorLayoutFixture()
	tt.Frame()
	card, ok := tt.Find("tool card")
	if !ok {
		t.Fatalf("tool card missing: %q", tt.Texts())
	}
	if math.Abs(float64(card.W-toolCardWidth)) > 0.5 {
		t.Fatalf("expanded card = %+v, want %v wide", card, toolCardWidth)
	}
	// A workspace page keeps the compact floating card, not a full-height
	// column; the page scrolls inside it.
	if math.Abs(float64(card.H-toolCardCompactHeight)) > 0.5 {
		t.Fatalf("expanded card = %+v, want %v high", card, toolCardCompactHeight)
	}
	pane, _ := tt.Find("inspector pane")
	if math.Abs(float64(pane.W-toolCardContentWidth)) > 1 {
		t.Fatalf("card content = %+v, want about %v wide", pane, toolCardContentWidth)
	}
	rail, ok := tt.Find("tool rail")
	if !ok || math.Abs(float64(rail.W-toolRailWidth)) > 0.5 {
		t.Fatalf("tool strip = %+v, want %v wide", rail, toolRailWidth)
	}
	chat, _ := tt.Find("chat pane")
	if math.Abs(float64(card.X+card.W-(chat.X+chat.W-toolRailInset))) > 0.5 {
		t.Fatalf("card %+v is not %v in from the chat pane %+v", card, toolRailInset, chat)
	}
	header, _ := tt.Find("chat header")
	if math.Abs(float64(card.Y-(header.Y+header.H+toolRailInset))) > 0.5 {
		t.Fatalf("card %+v is not %v below the chat header %+v", card, toolRailInset, header)
	}
	if thread, ok := tt.Find("chat thread"); !ok || math.Abs(float64(thread.W-chat.W)) > 0.5 {
		t.Fatalf("chat thread %+v no longer keeps the pane width %+v", thread, chat)
	}

	// Clicking the arrow folds the card to its strip; the strip keeps every
	// tool and the pane keeps its width.
	if err := tt.Click("rail collapse"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.Find("tool card"); ok {
		t.Fatalf("the folded state still draws a card: %q", tt.Texts())
	}
	rail, ok = tt.Find("tool rail")
	if !ok || math.Abs(float64(rail.W-toolRailWidth)) > 0.5 {
		t.Fatalf("folded rail = %+v, want %v wide", rail, toolRailWidth)
	}
	if _, ok := tt.Find("inspector pane"); ok {
		t.Fatalf("the folded rail still draws its panel: %q", tt.Texts())
	}
	for _, label := range []string{"rail changes", "rail files", "rail tool terminal"} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("the folded rail lost %q: %q", label, tt.Texts())
		}
	}
	chat, _ = tt.Find("chat pane")
	if math.Abs(float64(rail.X+rail.W-(chat.X+chat.W-toolRailInset))) > 0.5 {
		t.Fatalf("folded rail %+v is not at the pane's top-right corner %+v", rail, chat)
	}
	// Opening from the folded rail lands in the docked column; the card is
	// reached from the docked rail's shape button.
	if err := tt.Click("rail expand"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.Find("inspector pane"); !ok {
		t.Fatalf("the chevron did not open the docked column: %q", tt.Texts())
	}
	if _, ok := tt.Find("tool card"); ok {
		t.Fatalf("the chevron opened the floating card: %q", tt.Texts())
	}
	if err := tt.Click("rail float"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if card, ok = tt.Find("tool card"); !ok || math.Abs(float64(card.W-toolCardWidth)) > 0.5 {
		t.Fatalf("the shape button did not restore the card: %+v", card)
	}
}

// TestToolCardActiveIconFolds pins the strip's one toggle rule: the icon of
// the tab already shown folds the card, any other icon opens it there.
func TestToolCardActiveIconFolds(t *testing.T) {
	a, tt := inspectorLayoutFixture()
	tt.Frame()
	if err := tt.Click("rail tool browser"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.git.open {
		t.Fatal("clicking the shown tool did not fold the card")
	}
	if err := tt.Click("rail tool terminal"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.git.open || a.inspector.tab != inspectorTerminal {
		t.Fatalf("a folded card did not open on another tool: open=%v tab=%v", a.git.open, a.inspector.tab)
	}
}

// browserTabURLCount counts the addresses the Browser tab shows url at:
// every text node or label containing it, plus the address bar input, whose
// value the tester does not list as text. The address bar counts once.
func browserTabURLCount(tt *ui.Tester, a *App, url string) int {
	count := 0
	for _, text := range tt.Texts() {
		count += strings.Count(text, url)
	}
	if strings.Contains(a.browser.address, url) {
		count++
	}
	return count
}

func TestBrowserTabShowsURLOnlyInAddressBar(t *testing.T) {
	const url = "http://localhost:3000"
	a, tt := inspectorLayoutFixture()
	tt.Frame()
	if got := browserTabURLCount(tt, a, url); got != 1 {
		t.Fatalf("shows the URL %d times, want once: %q", got, tt.Texts())
	}
}

// TestInspectorCardNeverLeavesThePane pins the card at small windows: it
// floats over the conversation inside the chat pane instead of taking a
// column, so the chat and the composer keep their own room.
func TestInspectorCardNeverLeavesThePane(t *testing.T) {
	for _, width := range []float32{1600, 1400, 1200, 1000, 820, 640, 480, 360, 240} {
		a, tt := inspectorLayoutFixture()
		tt.SetSize(int(width), 600)
		tt.Frame()
		tt.Frame()
		card, _ := tt.Find("tool card")
		chat, _ := tt.Find("chat pane")
		composer, _ := tt.Find("composer")
		if chat.W < 0 || composer.W < 0 || card.W > toolCardWidth+0.5 {
			t.Fatalf("window=%v card=%+v chat=%+v composer=%+v sidebar=%v", width, card, chat, composer, a.sidebarWidth)
		}
		if card.X < chat.X || card.X+card.W > chat.X+chat.W+1 || card.Y < chat.Y {
			t.Fatalf("window=%v card %+v is outside the chat pane %+v", width, card, chat)
		}
	}
}

// dockedInspectorFixture is the old right-hand column: open, the Browser
// page, and the column's separate width. The default presentation stays the
// floating card; these tests opt into the docked shape explicitly.
func dockedInspectorFixture(t *testing.T) (*App, *ui.Tester) {
	t.Helper()
	a, tt := inspectorLayoutFixture()
	a.inspector.docked = true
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
		if _, ok := tt.Find("browser devtools"); !ok {
			t.Fatal("wide tools absent")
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
			_, wide := tt.Find("browser devtools")
			if wide != (width >= 480) {
				t.Fatalf("breakpoint at %v wide=%v", width, wide)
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

// TestInspectorThreeStates pins the rail's three shapes and the one button
// that switches two of them: the folded rail, the rail beside the docked
// column, and the floating card. Open and tab survive every switch.
func TestInspectorThreeStates(t *testing.T) {
	a := New("")
	a.git.open = true
	a.inspector.tab = inspectorTerminal
	tt := ui.NewTester(a.View, 1400, 800)
	tt.Frame()
	// State 2 is the launch default: rail over the conversation plus the
	// docked column beside it.
	if !a.inspector.docked || !a.git.open || a.inspector.tab != inspectorTerminal {
		t.Fatalf("default state = docked %v open %v tab %v", a.inspector.docked, a.git.open, a.inspector.tab)
	}
	rail, ok := tt.Find("tool rail")
	if !ok || math.Abs(float64(rail.W-toolRailWidth)) > 0.5 {
		t.Fatalf("state 2 rail = %+v, want %v wide", rail, toolRailWidth)
	}
	if _, ok := tt.Find("tool card"); ok {
		t.Fatalf("state 2 drew the floating card: %q", tt.Texts())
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

	// The rail's shape button switches to the floating card without losing
	// open or tab.
	if err := tt.Click("rail float"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.inspector.docked || !a.git.open || a.inspector.tab != inspectorTerminal {
		t.Fatalf("floating state = docked %v open %v tab %v", a.inspector.docked, a.git.open, a.inspector.tab)
	}
	if card, ok := tt.Find("tool card"); !ok || math.Abs(float64(card.W-toolCardWidth)) > 0.5 {
		t.Fatalf("state 1 card = %+v", card)
	}
	if _, ok := tt.Find("inspector pane"); !ok {
		t.Fatalf("the card lost its panel: %q", tt.Texts())
	}
	if _, ok := tt.Find("resize inspector"); ok {
		t.Fatalf("the floating card drew a docked divider: %q", tt.Texts())
	}

	// And back to the docked column.
	if err := tt.Click("rail dock"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.inspector.docked || !a.git.open || a.inspector.tab != inspectorTerminal {
		t.Fatalf("docking lost the panel: docked %v open %v tab %v", a.inspector.docked, a.git.open, a.inspector.tab)
	}
	if _, ok := tt.Find("tool card"); ok {
		t.Fatalf("the docked state still drew the card: %q", tt.Texts())
	}
	if _, ok := tt.Find("inspector pane"); !ok {
		t.Fatalf("the docked state lost its column: %q", tt.Texts())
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
	if _, ok := tt.Find("tool card"); ok {
		t.Fatalf("state 3 still draws a card: %q", tt.Texts())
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

	// A tool icon opens the last shape: docked, at that tab.
	if err := tt.Click("rail tool terminal"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.git.open || !a.inspector.docked || a.inspector.tab != inspectorTerminal {
		t.Fatalf("state 3 tool click = open %v docked %v tab %v", a.git.open, a.inspector.docked, a.inspector.tab)
	}

	// Even if the folded rail's shape button was left on floating, a tool
	// click opens the docked column: the card is entered only from state 2.
	a.git.open = false
	a.inspector.docked = false
	tt.Frame()
	if err := tt.Click("rail files"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.git.open || !a.inspector.docked || a.inspector.tab != inspectorFiles {
		t.Fatalf("state 3 tool click did not choose docked: open %v docked %v tab %v",
			a.git.open, a.inspector.docked, a.inspector.tab)
	}
	if _, ok := tt.Find("tool card"); ok {
		t.Fatalf("a tool click opened the floating card: %q", tt.Texts())
	}
	if _, ok := tt.Find("inspector pane"); !ok {
		t.Fatalf("a tool click did not open the docked column: %q", tt.Texts())
	}
}

// TestInspectorShortcutsRespectCurrentShape pins Cmd+1..8 opening the tab in
// whichever shape the panel is currently in, and a close resetting the
// presentation to docked for the next open.
func TestInspectorShortcutsRespectCurrentShape(t *testing.T) {
	for _, docked := range []bool{true, false} {
		a := New("")
		a.inspector.docked = docked
		tt := ui.NewTester(a.View, 1400, 800)
		tt.Frame()
		tt.Key(ui.Cmd, ui.Key2)
		tt.Frame()
		if !a.git.open || a.inspector.tab != inspectorTerminal || a.inspector.docked != docked {
			t.Fatalf("docked=%v: Cmd+2 = open %v tab %v docked %v",
				docked, a.git.open, a.inspector.tab, a.inspector.docked)
		}
		if docked {
			if _, ok := tt.Find("inspector pane"); !ok {
				t.Fatalf("docked=true: Cmd+2 did not open the column: %q", tt.Texts())
			}
		} else if card, ok := tt.Find("tool card"); !ok || card.W != toolCardWidth {
			t.Fatalf("docked=false: Cmd+2 did not open the card: %+v", card)
		}
		// Switching tabs while open keeps the same shape.
		tt.Key(ui.Cmd, ui.Key3)
		tt.Frame()
		if !a.git.open || a.inspector.tab != inspectorFiles || a.inspector.docked != docked {
			t.Fatalf("docked=%v: Cmd+3 = open %v tab %v docked %v",
				docked, a.git.open, a.inspector.tab, a.inspector.docked)
		}
		// Closing folds to the rail and resets the presentation.
		tt.Key(ui.Cmd|ui.Shift, ui.KeyI)
		tt.Frame()
		if a.git.open || !a.inspector.docked {
			t.Fatalf("docked=%v: close = open %v docked %v", docked, a.git.open, a.inspector.docked)
		}
		tt.Key(ui.Cmd, ui.Key2)
		tt.Frame()
		if !a.git.open || a.inspector.tab != inspectorTerminal || !a.inspector.docked {
			t.Fatalf("docked=%v: reopen = open %v tab %v docked %v",
				docked, a.git.open, a.inspector.tab, a.inspector.docked)
		}
	}
}

// TestFloatingCardReservesOnlyInCardShape pins the 306 DIP reservation to
// the floating shape. The docked column takes its width out of the chat pane
// instead, so the message column keeps its ordinary padding.
func TestFloatingCardReservesOnlyInCardShape(t *testing.T) {
	a := New("")
	a.git.open = true
	a.inspector.docked = false
	a.inspector.tab = inspectorTerminal
	var reserve float32
	tt := ui.NewTester(func(c *ui.Context) {
		reserve = a.toolCardReserve(c)
		ui.Column(c)
	}, 1400, 800)
	tt.Frame()
	if reserve != toolCardReserve {
		t.Fatalf("floating reserve = %v, want %v", reserve, toolCardReserve)
	}
	a.inspector.docked = true
	a.inspector.width = gitPanelWidth
	tt.Frame()
	if reserve != 0 {
		t.Fatalf("docked reserve = %v, want 0", reserve)
	}
}

// TestFloatingDockButtonRendersTheColumn is the regression for the real
// click that did not switch shapes: it presses the button at its rendered
// centre, then asserts the docked column appeared and the card disappeared,
// and that the reverse click works from the docked rail.
func TestFloatingDockButtonRendersTheColumn(t *testing.T) {
	for _, bot := range []bool{false, true} {
		name := "chat"
		if bot {
			name = "bot"
		}
		t.Run(name, func(t *testing.T) {
			var a *App
			var tt *ui.Tester
			if bot {
				a, tt, _, _, _, _ = botSurfaceFixture(t)
			} else {
				a = New("")
				a.git.open, a.inspector.tab = true, inspectorTerminal
				a.inspector.docked = false
				tt = ui.NewTester(a.View, 1400, 800)
			}
			tt.Frame()
			if _, ok := tt.Find("tool card"); !ok {
				t.Fatalf("no floating card to start from: %q", tt.Texts())
			}
			dock, ok := tt.Find("rail dock")
			if !ok {
				t.Fatalf("the card rail has no dock button: %q", tt.Texts())
			}
			// A real press/release on the rendered button, not a relayout
			// shortcut.
			x, y := dock.X+dock.W/2, dock.Y+dock.H/2
			tt.Press(x, y)
			tt.Release(x, y)
			tt.Frame()
			if a.inspector.docked != true || !a.git.open {
				t.Fatalf("dock click did not take: docked=%v open=%v", a.inspector.docked, a.git.open)
			}
			if _, ok := tt.Find("tool card"); ok {
				t.Fatalf("the card stayed after docking: %q", tt.Texts())
			}
			if _, ok := tt.Find("inspector pane"); !ok {
				t.Fatalf("the docked column did not appear: %q", tt.Texts())
			}

			float, ok := tt.Find("rail float")
			if !ok {
				t.Fatalf("the docked rail has no float button: %q", tt.Texts())
			}
			tt.Press(float.X+float.W/2, float.Y+float.H/2)
			tt.Release(float.X+float.W/2, float.Y+float.H/2)
			tt.Frame()
			if a.inspector.docked || !a.git.open {
				t.Fatalf("float click did not take: docked=%v open=%v", a.inspector.docked, a.git.open)
			}
			if card, ok := tt.Find("tool card"); !ok || card.W != toolCardWidth {
				t.Fatalf("the card did not return: %+v", card)
			}
		})
	}
}
