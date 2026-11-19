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
	card, ok = tt.Find("tool card")
	if !ok || math.Abs(float64(card.W-toolRailWidth)) > 0.5 {
		t.Fatalf("collapsed card = %+v, want %v wide", card, toolRailWidth)
	}
	if _, ok := tt.Find("inspector pane"); ok {
		t.Fatalf("the collapsed card still draws its panel: %q", tt.Texts())
	}
	for _, label := range []string{"rail changes", "rail files", "rail tool terminal"} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("the collapsed strip lost %q: %q", label, tt.Texts())
		}
	}
	chat, _ = tt.Find("chat pane")
	if math.Abs(float64(card.X+card.W-(chat.X+chat.W-toolRailInset))) > 0.5 {
		t.Fatalf("collapsed card %+v is not at the pane's top-right corner %+v", card, chat)
	}
	if err := tt.Click("rail expand"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if card, ok = tt.Find("tool card"); !ok || math.Abs(float64(card.W-toolCardWidth)) > 0.5 {
		t.Fatalf("the arrow did not restore the card: %+v", card)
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

// TestInspectorPresentationSwitchKeepsState pins the one-click switch: the
// docked column and the floating card are the same open panel and tab, and
// only the floating card reserves the conversation's right-hand room.
func TestInspectorPresentationSwitchKeepsState(t *testing.T) {
	a, tt := inspectorLayoutFixture()
	a.inspector.tab = inspectorTerminal
	tt.Frame()
	if a.inspector.docked {
		t.Fatal("the floating card is not the default")
	}
	if _, ok := tt.Find("tool card"); !ok {
		t.Fatalf("the floating card is missing: %q", tt.Texts())
	}
	if _, ok := tt.Find("inspector toolbar"); ok {
		t.Fatalf("the floating card drew the docked tool row: %q", tt.Texts())
	}
	if _, ok := tt.Find("resize inspector"); ok {
		t.Fatal("the floating card drew a resize handle")
	}

	if err := tt.Click("rail dock"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.inspector.docked || !a.git.open || a.inspector.tab != inspectorTerminal {
		t.Fatalf("docking lost the open panel: docked=%v open=%v tab=%v", a.inspector.docked, a.git.open, a.inspector.tab)
	}
	if _, ok := tt.Find("tool card"); ok {
		t.Fatalf("the docked column still drew the floating card: %q", tt.Texts())
	}
	pane, ok := tt.Find("inspector pane")
	if !ok || math.Abs(float64(pane.W-gitPanelWidth)) > 1 {
		t.Fatalf("docked pane = %+v, want %v wide", pane, gitPanelWidth)
	}
	if _, ok := tt.Find("inspector toolbar"); !ok {
		t.Fatalf("the docked column lost its tool row: %q", tt.Texts())
	}
	if _, ok := tt.Find("resize inspector"); !ok {
		t.Fatalf("the docked column lost its divider: %q", tt.Texts())
	}
	if _, ok := tt.Find("terminal tab"); !ok {
		t.Fatalf("the docked tool row lost the terminal tab: %q", tt.Texts())
	}
	if err := tt.Click("float inspector"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.inspector.docked || !a.git.open || a.inspector.tab != inspectorTerminal {
		t.Fatalf("floating lost the open panel: docked=%v open=%v tab=%v", a.inspector.docked, a.git.open, a.inspector.tab)
	}
	if card, ok := tt.Find("tool card"); !ok || math.Abs(float64(card.W-toolCardWidth)) > 0.5 {
		t.Fatalf("the card did not come back: %+v", card)
	}

	// A closed panel stays closed across the switch: the shapes share open
	// and tab, not only the tab.
	a.git.open = false
	tt.Frame()
	if err := tt.Click("rail dock"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.inspector.docked || a.git.open {
		t.Fatalf("docking reopened a closed panel: docked=%v open=%v", a.inspector.docked, a.git.open)
	}
	if _, ok := tt.Find("inspector pane"); ok {
		t.Fatalf("a closed docked inspector still renders: %q", tt.Texts())
	}
}

// TestFloatingCardReservesOnlyInCardShape pins the 306 DIP reservation to
// the floating shape. The docked column takes its width out of the chat pane
// instead, so the message column keeps its ordinary padding.
func TestFloatingCardReservesOnlyInCardShape(t *testing.T) {
	a := New("")
	a.git.open = true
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
