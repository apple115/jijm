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

func TestInspectorDragBoundsAndBreakpoint(t *testing.T) {
	for _, window := range []int{1400, 1600} {
		a, tt := inspectorLayoutFixture()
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
	for _, width := range []float32{700, 320} {
		a.inspector.width = width
		tt.Frame()
		if got := browserTabURLCount(tt, a, url); got != 1 {
			t.Fatalf("width=%v shows the URL %d times, want once: %q", width, got, tt.Texts())
		}
	}
}

func TestInspectorSmallWindowNeverOverlapsChat(t *testing.T) {
	for _, width := range []float32{1600, 1400, 1200, 1000, 820, 640, 480, 360, 240} {
		a, tt := inspectorLayoutFixture()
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
