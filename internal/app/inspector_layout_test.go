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
