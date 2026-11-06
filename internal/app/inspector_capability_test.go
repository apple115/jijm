package app

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func inspectorCapabilityFixture(t *testing.T) (*App, *ui.Tester, chan func()) {
	t.Helper()
	t.Setenv("JIJM_SETTINGS", filepath.Join(t.TempDir(), "settings.json"))
	a := New("")
	a.projects = []Project{
		{ID: "current", Name: "Current project", Path: "/fixture/current"},
		{ID: "other", Name: "Other project", Machine: "other-host", Path: "/fixture/other"},
	}
	chat := a.active()
	chat.meta.Title, chat.meta.ProjectID = "Current conversation", "current"
	a.runs = []Run{{ID: "other-worker", Name: "Other worker", Terminal: "other-host/t9", Host: "other-host", Cwd: "/fixture/other", Project: "other", ChatID: "other-chat"}}
	a.selectedRun = "other-worker"
	a.git.open = true
	a.inspector.tab = inspectorBrowser
	a.inspector.width = minInspectorWidth
	posted := make(chan func(), 8)
	a.post = func(fn func()) { posted <- fn }
	return a, ui.NewTester(a.View, 1400, 800), posted
}

func TestInspectorCapabilityScopeAndReopen(t *testing.T) {
	a, tt, posted := inspectorCapabilityFixture(t)
	for _, projectID := range []string{"current", ""} {
		a.active().meta.ProjectID = projectID
		for _, tab := range []string{"skills", "mcp"} {
			tt.Frame()
			if err := tt.Click("manage " + tab); err != nil {
				t.Fatal(err)
			}
			waitCallback(t, posted)
			tt.Frame()
			m := &a.capabilities
			want := a.capabilityScopeFor(a.active())
			if !m.open || m.tab != tab || m.chatID != a.activeChatID || m.scope != want || m.loading || m.err != "" {
				t.Fatalf("%s manager did not open for active chat: %+v, want scope %+v", tab, m, want)
			}
			if a.selectedRun != "other-worker" || a.inspector.tab != inspectorBrowser {
				t.Fatalf("manager changed inspector selection: run=%s tab=%v", a.selectedRun, a.inspector.tab)
			}
			if _, ok := tt.Find("capability manager"); !ok {
				t.Fatal("native capability dialog missing")
			}
			if err := tt.Click("close capability manager"); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tt.Click("close inspector"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for _, label := range []string{"manage skills", "manage mcp"} {
		if _, ok := tt.Find(label); ok {
			t.Fatalf("duplicate %q remains outside the closed inspector", label)
		}
	}
	if err := tt.Click("toggle inspector"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("manage mcp"); err != nil {
		t.Fatal(err)
	}
	waitCallback(t, posted)
	tt.Frame()
	if !a.git.open || !a.capabilities.open || a.capabilities.tab != "mcp" || a.capabilities.chatID != a.activeChatID {
		t.Fatal("existing inspector toggle did not restore manager access")
	}
}

func TestInspectorCapabilityToolbarFits(t *testing.T) {
	for _, sample := range []struct {
		name          string
		width, height int
		panel         float32
	}{
		{"narrow", 1400, 800, 280},
		{"sixty-percent", 1400, 800, 840},
		{"small", 820, 520, 700},
		{"compact", 640, 520, 700},
	} {
		t.Run(sample.name, func(t *testing.T) {
			a, tt, _ := inspectorCapabilityFixture(t)
			a.inspector.width = sample.panel
			tt.SetSize(sample.width, sample.height)
			tt.Frame()
			toolbar, ok := tt.Find("inspector toolbar")
			if !ok {
				t.Fatal("missing inspector toolbar")
			}
			pane, _ := tt.Find("inspector pane")
			previous := toolbar.X
			for _, label := range []string{"git tab", "terminal tab", "files tab", "browser tab", "manage skills", "manage mcp", "close inspector"} {
				rect, ok := tt.Find(label)
				if !ok || rect.W < 23 || rect.H < 23 || rect.X < previous || rect.X+rect.W > pane.X+pane.W || rect.Y < toolbar.Y || rect.Y+rect.H > toolbar.Y+toolbar.H {
					t.Fatalf("%q clipped or overlaps: rect=%+v toolbar=%+v pane=%+v previous=%v", label, rect, toolbar, pane, previous)
				}
				previous = rect.X + rect.W
				count := 0
				for _, text := range tt.Texts() {
					if text == label {
						count++
					}
				}
				if count != 1 {
					t.Fatalf("%q has %d entries, want one", label, count)
				}
			}
			browser, _ := tt.Find("browser tab")
			skills, _ := tt.Find("manage skills")
			if skills.X-browser.X-browser.W < 12 {
				t.Fatal("manager group lost its separation from inspector tabs")
			}
			if err := tt.Click("close inspector"); err != nil {
				t.Fatal(err)
			}
			if a.git.open {
				t.Fatal("close control is not clickable")
			}
		})
	}
}

func TestInspectorCapabilityTooltipsAndKeyboard(t *testing.T) {
	a, tt, posted := inspectorCapabilityFixture(t)
	tt.Frame()
	for _, tab := range []string{"skills", "mcp"} {
		label, tip := "manage "+tab, "Skills（当前聊天或项目）"
		if tab == "mcp" {
			tip = "MCP（当前聊天或项目）"
		}
		r, _ := tt.Find(label)
		tt.Move(r.X+r.W/2, r.Y+r.H/2)
		tt.Advance(700 * time.Millisecond)
		tt.Frame()
		if !tt.HasText(tip) {
			t.Fatalf("missing tooltip %q", tip)
		}
	}
	// Start at the last inspector tab; managers are the next two keyboard stops.
	if err := tt.Click("browser tab"); err != nil {
		t.Fatal(err)
	}
	for _, label := range []string{"manage skills", "manage mcp"} {
		tt.Key(0, ui.KeyTab)
		if !tt.Focused(label) {
			t.Fatalf("keyboard did not reach %q", label)
		}
	}
	tt.Key(0, ui.KeyEnter)
	waitCallback(t, posted)
	tt.Frame()
	if !a.capabilities.open || a.capabilities.tab != "mcp" {
		t.Fatal("keyboard did not open native MCP manager")
	}
}
