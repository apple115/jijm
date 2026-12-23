package app

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/git"
)

func TestChatToolsResize(t *testing.T) {
	a, tt, _ := composerChatFixture(t)
	a.toggleChatTools()
	tt.Frame()
	find := func(label string) ui.Rect {
		t.Helper()
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("missing %s", label)
		}
		return r
	}
	grip := func() ui.Point {
		r := find("chat tools")
		return ui.Point{X: r.X - cardGap/2, Y: r.Center().Y}
	}
	check := func(want float32) {
		t.Helper()
		panel, pane, messages := find("chat tools"), find("chat pane"), find("chat messages")
		composer := find("composer")
		if composer.Center().X != pane.Center().X || composer.W > pane.W {
			t.Fatalf("composer %+v not centered in pane %+v", composer, pane)
		}
		if panel.W != want || messages.X != pane.X || messages.W != pane.W {
			t.Fatalf("want tools width %v and aligned messages, got tools %+v pane %+v messages %+v", want, panel, pane, messages)
		}
	}
	check(376)
	p := grip()
	tt.MoveTo(p)
	if tt.Cursor() != s.CursorResizeEW {
		t.Fatal("missing resize cursor between cards")
	}
	tt.PressButton(p, 0, 1)
	p.X -= 64
	tt.MoveTo(p)
	check(440)
	if dir := os.Getenv("JIJM_DESK_SHOTS"); dir != "" {
		saveShot(t, filepath.Join(dir, "drag.png"), tt)
	}
	tt.ReleaseButton(p, 0)
	a.openChatTools(inspectorFiles)
	tt.Frame()
	check(440)
	tt.Drag(grip(), ui.Point{X: 0, Y: p.Y})
	check(1200 - historyWidth - 4*cardGap - chatMinWidth) // 1200 minus history, outer insets, two card gaps and 400 for chat.
	tt.Resize(820, 600)
	tt.Frame()
	check(405)
	tt.Drag(grip(), ui.Point{X: 819, Y: p.Y})
	check(300)
	p = grip()
	tt.PressButton(p, 0, 2)
	tt.ReleaseButton(p, 0)
	check(376)
	tt.Drag(grip(), p)
	check(300)
	a.toggleChatTools()
	tt.Frame()
	a.toggleChatTools()
	tt.Frame()
	check(376)
}

func TestChatDesk(t *testing.T) {
	a, tt, chat := composerChatFixture(t)
	chat.meta.Title = "登录接口的重试策略"
	a.appendChatItem(chat, ChatItem{ID: "followup", Kind: ChatUser, Text: "进度如何？", Time: time.Now()})
	other := newChatState("检查移动端布局", "p2")
	a.projects = append(a.projects, Project{ID: "p2", Name: "jijm-ios"})
	a.chats = append(a.chats, other)
	a.publishUI()
	tt.Resize(1280, 800)
	frame := func() { tt.Frame(); tt.Advance(time.Second); tt.Frame() }
	frame()
	shot := func(name string) {
		if dir := os.Getenv("JIJM_DESK_SHOTS"); dir != "" {
			saveShot(t, filepath.Join(dir, name+".png"), tt)
		}
	}
	find := func(label string) ui.Rect {
		t.Helper()
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("missing %s: %q", label, tt.Texts())
		}
		return r
	}
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		frame()
	}
	check := func() {
		t.Helper()
		pane, messages, composer, chip := find("chat pane"), find("chat messages"), find("composer"), find("chat workspace chip")
		reply := find("看板在左边，修登录还在跑。")
		if messages.X != pane.X || messages.W != pane.W || reply.X != composer.X || reply.X+reply.W > composer.X+composer.W {
			t.Fatalf("pane %+v messages %+v reply %+v composer %+v", pane, messages, reply, composer)
		}
		if composer.W > 660 || composer.W < 340 || chip.X != composer.X || chip.Y+chip.H+6 != composer.Y || composer.X*2+composer.W != pane.X*2+pane.W {
			t.Fatalf("pane %+v messages %+v composer %+v chip %+v", pane, messages, composer, chip)
		}
	}
	shot("chat")
	check()
	if r := find("composer"); r.W != 660 {
		t.Fatalf("wide composer %+v", r)
	}
	find("history icon")
	find("history project p2")
	click("chat row " + other.meta.ID)
	if a.active() != other || a.selectedProjectID != "p2" {
		t.Fatal("cross-project history did not follow selection")
	}
	click("chat row " + chat.meta.ID)
	click("chat git toggle")
	find("chat tools")
	check()
	a.git.req, _ = a.gitTarget()
	a.git.loading = false
	a.git.data = gitData{Status: git.Status{Branch: "master", Entries: []git.Entry{{Path: "internal/app/view.go", Y: "M"}, {Path: "internal/ui/style.go", Y: "M"}}}, Stat: git.Diff{Text: "2 files changed, 124 insertions(+), 18 deletions(-)"}}
	a.publishUI()
	frame()
	find("git change list")
	if !tt.HasText("+124") || !tt.HasText("−18") {
		t.Fatalf("chat badge lacks change counts: %q", tt.Texts())
	}
	closePanel := func() {
		t.Helper()
		card := find("chat tools")
		if button, ok := tt.Find("close chat tools"); ok {
			if button.Center().X < card.X+card.W-32 || button.Center().Y > card.Y+32 {
				t.Fatalf("close button %+v outside top right of %+v", button, card)
			}
			click("close chat tools")
		} else {
			click("chat git toggle")
		}
		if _, ok := tt.Find("chat tools"); ok {
			t.Fatal("tools stayed open")
		}
		check()
	}
	shot("git")
	closePanel()
	click("chat terminal toggle")
	find("chat terminal dock")
	find("new chat terminal")
	click("hide chat terminal")
	if _, ok := tt.Find("chat terminal dock"); ok {
		t.Fatal("chat terminal dock stayed open")
	}
	a.openChatTools(inspectorFiles)
	frame()
	find("files panel")
	tt.Resize(820, 600)
	frame()
	check()
	shot("narrow")
	closePanel()
	click("chat row " + other.meta.ID)
	if tt.HasText("+124") {
		t.Fatal("previous project git summary leaked")
	}
	click("history icon")
}

// TestDeskCardsShareEqualInsets pins the desk frame: with the right tools
// closed or open, and with the history rail collapsed or shown, every card
// keeps the same cardGap inset from the window top, right and bottom, so the
// surface card's top and right gaps never drift apart.
func TestDeskCardsShareEqualInsets(t *testing.T) {
	a, tt, _ := composerChatFixture(t)
	tt.Resize(1280, 800)
	frame := func() { tt.Frame(); tt.Advance(time.Second); tt.Frame() }
	frame()
	find := func(label string) ui.Rect {
		t.Helper()
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("missing %s", label)
		}
		return r
	}
	check := func(mode string, tools bool, left, top float32) {
		t.Helper()
		surface := find("workbench surface")
		rightmost := surface
		if surface.X != left || surface.Y != top || 800-(surface.Y+surface.H) != cardGap {
			t.Fatalf("%s: surface %+v breaks the inset left=%v top=%v bottom=%v", mode, surface, left, top, cardGap)
		}
		panel, ok := tt.Find("chat tools")
		if tools != ok {
			t.Fatalf("%s: tools present=%v, want %v", mode, ok, tools)
		}
		if tools {
			if panel.Y != surface.Y || panel.H != surface.H || panel.X-(surface.X+surface.W) != cardGap {
				t.Fatalf("%s: tools %+v beside surface %+v breaks alignment or gap %v", mode, panel, surface, cardGap)
			}
			rightmost = panel
		}
		if 1280-(rightmost.X+rightmost.W) != cardGap {
			t.Fatalf("%s: rightmost card %+v breaks the %v DIP right inset", mode, rightmost, cardGap)
		}
	}
	railLeft := cardGap + historyWidth + cardGap
	check("rail, tools closed", false, railLeft, cardGap)
	a.toggleChatTools()
	frame()
	check("rail, tools open", true, railLeft, cardGap)
	a.sidebarCollapsed = true
	a.publishUI()
	frame()
	check("collapsed, tools open", true, cardGap, workbenchBandHeight+cardGap)
	a.toggleChatTools()
	frame()
	check("collapsed, tools closed", false, cardGap, workbenchBandHeight+cardGap)
}

// TestChatListRowsKeepClearOfScrollbar pins the rail's scrollbar gutter: a
// row ends a gutter short of the scroll viewport's right edge, where the bar
// runs, so the bar never sits on the row's age.
func TestChatListRowsKeepClearOfScrollbar(t *testing.T) {
	_, tt, chat := composerChatFixture(t)
	find := func(label string) ui.Rect {
		t.Helper()
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("missing %s", label)
		}
		return r
	}
	list := find("workbench chat list scroll")
	row := find("chat row " + chat.meta.ID)
	if gap := list.X + list.W - (row.X + row.W); gap != historyScrollGutter {
		t.Fatalf("row %+v leaves %v before the scroll viewport %+v, want %v for the scrollbar", row, gap, list, historyScrollGutter)
	}
	rail := find("workbench chat list")
	if rail.W != historyWidth {
		t.Fatalf("rail width %v, want %v", rail.W, historyWidth)
	}
}

// TestWorkbenchBandAlignsWindowControls pins the top band's geometry: the
// native traffic lights sit at the shared inset and vertical seat in both
// the rail and collapsed layouts, while the sidebar toggle and New chat
// stay centered on the band's midline.
func TestWorkbenchBandAlignsWindowControls(t *testing.T) {
	a, tt, _ := composerChatFixture(t)
	tt.Resize(1280, 800)
	frame := func() { tt.Frame(); tt.Advance(time.Second); tt.Frame() }
	frame()
	find := func(label string) ui.Rect {
		t.Helper()
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("missing %s: %q", label, tt.Texts())
		}
		return r
	}
	check := func(mode string) {
		t.Helper()
		bar := find("history toolbar")
		if bar.Y != 0 || bar.H != workbenchBandHeight {
			t.Fatalf("%s band %+v, want y=0 h=%v", mode, bar, workbenchBandHeight)
		}
		var zoom ui.Rect
		for i, label := range []string{"window close", "window minimize", "window zoom"} {
			r := find(label)
			wantX := windowControlInset + float32(i)*20
			if r.X != wantX || r.Y != windowControlTop || r.W != 14 || r.H != 14 {
				t.Fatalf("%s %s = %+v, want 14 DIP at (%v, %v)", mode, label, r, wantX, windowControlTop)
			}
			if lbl := fmt.Sprintf("%s %s", mode, label); r.Y != windowControlTop {
				t.Fatalf("%s starts at y %.1f, want %v", lbl, r.Y, windowControlTop)
			}
			zoom = r
		}
		toggle := find("workbench sidebar toggle")
		if toggle.Center().Y != bar.Center().Y {
			t.Fatalf("%s sidebar toggle center y %.1f != band center %.1f", mode, toggle.Center().Y, bar.Center().Y)
		}
		if gap := toggle.X - (zoom.X + zoom.W); gap != 12 {
			t.Fatalf("%s gap from traffic lights to sidebar toggle = %v, want 12", mode, gap)
		}
		if face := find("new chat"); face.Center().Y != bar.Center().Y {
			t.Fatalf("%s New chat center y %.1f != band center %.1f", mode, face.Center().Y, bar.Center().Y)
		}
		// The pill's chevron end stays clear of the band's right edge, so
		// the surface card's corner never reads as covering it.
		if dest := find("new chat destinations"); bar.X+bar.W-(dest.X+dest.W) < 12 {
			t.Fatalf("%s New chat pill right edge %v leaves <12 before band right %v", mode, dest.X+dest.W, bar.X+bar.W)
		}
	}
	check("rail")
	a.sidebarCollapsed = true
	a.publishUI()
	frame()
	check("collapsed")
}

// TestProjectGroupsCollapse checks that a project header folds its chats
// without folding other projects, and that a filter reveals matches inside
// a folded project.
func TestProjectGroupsCollapse(t *testing.T) {
	a, tt, chat := composerChatFixture(t)
	other := newChatState("beta chat", "p2")
	a.projects = append(a.projects, Project{ID: "p2", Name: "other", Path: "/code/other"})
	a.chats = append(a.chats, other)
	a.chatsLoaded = true
	tt.Resize(1280, 800)
	tt.Frame()

	if _, ok := tt.Find("chat row " + chat.meta.ID); !ok {
		t.Fatalf("project chat missing before folding: %v", tt.Texts())
	}
	if err := tt.Click("project toggle p1"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.Find("chat row " + chat.meta.ID); ok {
		t.Fatal("folding p1 left its chat row drawn")
	}
	if _, ok := tt.Find("history project p1"); !ok {
		t.Fatal("folding p1 removed its header")
	}
	if _, ok := tt.Find("chat row " + other.meta.ID); !ok {
		t.Fatal("folding p1 hid another project's chat")
	}

	a.workbenchChatFilter = "alpha"
	a.workbenchChatFilterOpen = true
	a.publishUI()
	tt.Frame()
	if _, ok := tt.Find("chat row " + chat.meta.ID); !ok {
		t.Fatalf("filter did not reveal the folded project's match: %v", tt.Texts())
	}
	a.workbenchChatFilter = ""
	a.workbenchChatFilterOpen = false
	a.publishUI()
	tt.Frame()
	if _, ok := tt.Find("chat row " + chat.meta.ID); ok {
		t.Fatal("clearing the filter did not restore the fold")
	}

	if err := tt.Click("project toggle p1"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.Find("chat row " + chat.meta.ID); !ok {
		t.Fatal("expanding p1 did not restore its chat row")
	}
}
