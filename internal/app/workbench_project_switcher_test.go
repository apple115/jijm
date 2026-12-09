package app

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

// The band carries a compact project switcher only while the rail is
// collapsed: the rail's project card is out of reach then.
func TestWorkbenchBandProjectSwitcherFollowsTheRail(t *testing.T) {
	a, tt := workbenchFixture(t)
	a.projects = append(a.projects, Project{ID: "p2", Name: "wechat-game", Path: "/code/wechat"})
	second := newChatState("游戏封面", "p2")
	a.chats = append(a.chats, second)
	tt.Frame()
	if _, ok := tt.Find("workbench project switcher"); ok {
		t.Fatalf("the band switcher is drawn while the rail shows its project card: %q", tt.Texts())
	}

	a.sidebarCollapsed = true
	a.publishUI()
	tt.Frame()
	if _, ok := tt.Find("workbench project switcher"); !ok {
		t.Fatalf("the collapsed band has no project switcher: %q", tt.Texts())
	}
	if err := tt.Click("workbench project switcher"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.Find("project picker"); !ok {
		t.Fatalf("the band switcher did not open the project picker: %q", tt.Texts())
	}
	if err := tt.Click("project picker p2"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.selectedProjectID != "p2" {
		t.Fatalf("selected project = %q, want p2", a.selectedProjectID)
	}
	if a.activeChatID != second.meta.ID {
		t.Fatalf("active chat = %q, want the project's newest chat", a.activeChatID)
	}
	if !tt.HasText("wechat-game") {
		t.Fatalf("the band switcher does not name the selected project: %q", tt.Texts())
	}
}

// The switcher's dot marks another project that is running or waiting for
// the person, and stays quiet for activity in the selected project alone.
func TestWorkbenchBandProjectSwitcherDotMarksOtherProjects(t *testing.T) {
	settingsFile(t)
	a, tt := workbenchFixture(t)
	a.projects = append(a.projects, Project{ID: "p2", Name: "wechat-game", Path: "/code/wechat"})
	second := newChatState("游戏封面", "p2")
	a.chats = append(a.chats, second)
	a.sidebarCollapsed = true
	a.publishUI()
	tt.Frame()
	if _, ok := tt.Find("project switcher activity"); ok {
		t.Fatalf("the quiet switcher drew an activity dot: %q", tt.Texts())
	}

	current := a.active()
	a.setChatUnread(current.meta.ID, true)
	a.publishUI()
	tt.Frame()
	if _, ok := tt.Find("project switcher activity"); ok {
		t.Fatalf("the selected project's unread lit the switcher dot: %q", tt.Texts())
	}
	a.setChatUnread(current.meta.ID, false)

	a.setChatUnread(second.meta.ID, true)
	a.publishUI()
	tt.Frame()
	if _, ok := tt.Find("project switcher activity"); !ok {
		t.Fatalf("an unread chat in another project left the dot dark: %q", tt.Texts())
	}
	a.setChatUnread(second.meta.ID, false)

	a.runs = []Run{{ID: "run-p2", ChatID: second.meta.ID, Project: "p2", State: "live", Status: "working"}}
	a.publishUI()
	tt.Frame()
	dot := requireSidebarRect(t, tt, "project switcher activity")
	if !sidebarSameColor(tt.Image().RGBAAt(int(dot.X+dot.W/2), int(dot.Y+dot.H/2)), jui.UnreadDotColor(jui.LightAppearance)) {
		t.Fatalf("the activity dot is not the unread blue")
	}
}

// TestWorkbenchBandProjectSwitcherShots writes the verify evidence into the
// titlebar artboard: the collapsed band quiet, with another project waiting,
// and with its picker open. It writes into the repository, so it runs only
// when JIJM_SHOTS=1.
func TestWorkbenchBandProjectSwitcherShots(t *testing.T) {
	if os.Getenv(shotEnv) != "1" {
		t.Skip("set " + shotEnv + "=1 to write the band project switcher screenshots")
	}
	settingsFile(t)
	dir := filepath.Join(shotRepoRoot(t), ".ryugi", "artifacts", "artboard", "titlebar-tabs", "pages", "verify")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	save := func(name string, tt *ui.Tester) {
		t.Helper()
		f, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, tt.Image()); err != nil {
			f.Close()
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		t.Logf("wrote %s (%v)", filepath.Join(dir, name), tt.Image().Bounds().Size())
	}

	a, tt := workbenchTabsFixture(t)
	a.projects = append(a.projects,
		Project{ID: "p2", Name: "wechat-game", Path: "/code/wechat"},
		Project{ID: "p3", Name: "scroll-lab", Path: "/code/scroll-lab"})
	waiting := newChatState("登录页视觉回归", "p2")
	waiting.meta.Updated = 4_000
	a.chats = append(a.chats, waiting)
	a.sidebarCollapsed = true
	a.publishUI()
	tt.Frame()
	save("band-quiet.png", tt)

	a.setChatUnread(waiting.meta.ID, true)
	a.publishUI()
	tt.Frame()
	save("band-waiting.png", tt)

	if err := tt.Click("workbench project switcher"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(240 * time.Millisecond)
	tt.Frame()
	band, ok := tt.Find("workbench band")
	if !ok {
		t.Fatalf("the band is missing: %q", tt.Texts())
	}
	panel, ok := tt.Find("project picker")
	if !ok {
		t.Fatalf("the picker is missing: %q", tt.Texts())
	}
	save("band-picker.png", tt)

	// The 2x detail keeps the 6 DIP dot legible in the artboard: the band and
	// the open picker, cropped to the switcher's side of the window.
	tt.SetScale(2)
	tt.Frame()
	area := ui.Rect{X: 0, Y: band.Y - 2, W: panel.X + panel.W + 24, H: panel.Y + panel.H + 16 - (band.Y - 2)}
	img := tt.Image()
	b := img.Bounds()
	x0 := max(int(area.X*2), b.Min.X)
	y0 := max(int(area.Y*2), b.Min.Y)
	x1 := min(int((area.X+area.W)*2), b.Max.X)
	y1 := min(int((area.Y+area.H)*2), b.Max.Y)
	crop, ok := img.SubImage(image.Rect(x0, y0, x1, y1)).(*image.RGBA)
	if !ok {
		t.Fatal("the frame did not crop to a bitmap")
	}
	f, err := os.Create(filepath.Join(dir, "band-detail.png"))
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, crop); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	t.Logf("wrote %s (%v)", filepath.Join(dir, "band-detail.png"), crop.Bounds().Size())
}
