package app

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/claude"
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
	cfg := fixtureCapabilityConfig(t)
	scope := a.capabilityScopeFor(chat)
	revision, err := saveCapabilityConfig(capabilityPath(scope), "", cfg)
	if err != nil {
		t.Fatal(err)
	}
	a.capabilities.config, a.capabilities.revision = cfg, revision
	a.installChatCapabilities(chat, scope, cfg)
	chat.commands = []claude.SlashCommand{
		{Name: managedSkillCommand(cfg.Skills[0]), Description: cfg.Skills[0].Description},
		{Name: "usage", Builtin: true, Description: "Usage"},
	}
	chat.commandsLoaded = true
	chat.models = []claude.ModelInfo{{Value: "sonnet", DisplayName: "Sonnet"}, {Value: "opus", DisplayName: "Opus"}}
	chat.modelsLoaded = true
	a.mirrorActive(chat)
	a.runs = []Run{{ID: "other-worker", Name: "Other worker", Terminal: "other-host/t9", Host: "other-host", Cwd: "/fixture/other", Project: "other", ChatID: "other-chat"}}
	a.selectedRun = "other-worker"
	a.git.open = true
	a.inspector.tab = inspectorBrowser
	a.inspector.width = minInspectorWidth
	posted := make(chan func(), 8)
	a.post = func(fn func()) { posted <- fn }
	return a, ui.NewTester(a.View, 1400, 800), posted
}

// railTools lays the floating tool card out before a test clicks one of
// its buttons; every tool is on the card itself.
func railTools(t *testing.T, tt *ui.Tester) {
	t.Helper()
	tt.Frame()
}

// enterCapabilityRail enters the capability manager from its home on the
// floating tool card.
func enterCapabilityRail(t *testing.T, tt *ui.Tester) {
	t.Helper()
	railTools(t, tt)
	if err := tt.Click("rail tool capabilities"); err != nil {
		t.Fatalf("open capabilities from the rail: %v; texts=%v", err, tt.Texts())
	}
	tt.Frame()
}

func TestInspectorCapabilityTabScopeAndReopen(t *testing.T) {
	a, tt, posted := inspectorCapabilityFixture(t)
	for _, projectID := range []string{"current", ""} {
		a.active().meta.ProjectID = projectID
		for _, tab := range []string{"skills", "mcp"} {
			// A previous choice is kept when the tab is entered again.
			a.capabilities.tab = tab
			enterCapabilityRail(t, tt)
			waitCallback(t, posted)
			tt.Frame()
			m := &a.capabilities
			want := a.capabilityScopeFor(a.active())
			if !m.open || m.tab != tab || m.chatID != a.activeChatID || m.scope != want || m.loading || m.err != "" {
				t.Fatalf("%s tab did not load the active chat: %+v, want scope %+v", tab, m, want)
			}
			if a.inspector.tab != inspectorCapabilities {
				t.Fatalf("%s tab did not select the inspector panel: %v", tab, a.inspector.tab)
			}
			if a.selectedRun != "other-worker" {
				t.Fatalf("capability tab changed the selected run: %s", a.selectedRun)
			}
			if !tt.HasText("Skills 与 MCP") {
				t.Fatalf("capability header missing: %q", tt.Texts())
			}
			if _, ok := tt.Find("capability manager"); ok {
				t.Fatal("capability manager dialog still renders")
			}
			if _, ok := tt.Find("close capability manager"); ok {
				t.Fatal("dialog close control still renders")
			}
			if err := tt.Click("rail changes"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			if a.inspector.tab != inspectorGit {
				t.Fatal("switching back to Git failed")
			}
		}
	}
	enterCapabilityRail(t, tt)
	waitCallback(t, posted)
	railTools(t, tt)
	if err := tt.Click("toggle inspector"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.git.open || a.capabilities.open {
		t.Fatalf("closing the inspector left the panel open: git=%v capabilities=%v", a.git.open, a.capabilities.open)
	}
	// The card keeps every tool visible while the pane is closed; it is the
	// way back in.
	if _, ok := tt.Find("rail tool capabilities"); !ok {
		t.Fatalf("the tool card vanished with the closed inspector: %q", tt.Texts())
	}
	// Opening the inspector still lands on Git, and entering the capability
	// tab reloads the last subtab choice.
	if err := tt.Click("toggle inspector"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.inspector.tab != inspectorGit {
		t.Fatal("reopening the inspector did not select Git")
	}
	enterCapabilityRail(t, tt)
	waitCallback(t, posted)
	tt.Frame()
	if !a.git.open || !a.capabilities.open || a.capabilities.tab != "mcp" || a.capabilities.chatID != a.activeChatID {
		t.Fatalf("reopened inspector did not restore capability access: %+v", a.capabilities)
	}
}

func TestInspectorToolRailFits(t *testing.T) {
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
			rail, ok := tt.Find("tool rail")
			if !ok {
				t.Fatal("missing tool rail")
			}
			if rail.W < toolRailWidth-0.5 || rail.W > toolRailWidth+0.5 {
				t.Fatalf("rail width = %v, want %v", rail.W, toolRailWidth)
			}
			previous := rail.Y
			for _, label := range []string{
				"rail changes", "rail history", "rail review", "rail files",
				"rail tool terminal", "rail tool browser", "rail tool computer",
				"rail tool capabilities", "rail tool memory", "rail tool github",
			} {
				rect, ok := tt.Find(label)
				if !ok || rect.W < 21 || rect.H < 21 || rect.X < rail.X-0.5 || rect.X+rect.W > rail.X+rail.W+0.5 || rect.Y < previous || rect.Y+rect.H > rail.Y+rail.H {
					t.Fatalf("%q clipped or overlaps: rect=%+v rail=%+v previous=%v", label, rect, rail, previous)
				}
				previous = rect.Y + rect.H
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
			for _, label := range []string{"manage skills", "manage mcp"} {
				if _, ok := tt.Find(label); ok {
					t.Fatalf("removed manager control %q still renders", label)
				}
			}
			railTools(t, tt)
			for _, label := range []string{
				"rail tool terminal", "rail tool browser", "rail tool computer",
				"rail tool capabilities", "rail tool memory", "rail tool github",
			} {
				rect, ok := tt.Find(label)
				if !ok || rect.W <= 0 || rect.H <= 0 {
					t.Fatalf("tool button %q missing: %v", label, tt.Texts())
				}
			}
			if err := tt.Click("toggle inspector"); err != nil {
				t.Fatal(err)
			}
			if a.git.open {
				t.Fatal("inspector toggle is not clickable")
			}
		})
	}
}

func TestInspectorCapabilityEntryTooltipAndKeyboard(t *testing.T) {
	a, tt, posted := inspectorCapabilityFixture(t)
	tt.Frame()
	railTools(t, tt)
	capabilities, ok := tt.Find("rail tool capabilities")
	if !ok {
		t.Fatalf("missing capability entry: %v", tt.Texts())
	}
	tt.Move(capabilities.X+capabilities.W/2, capabilities.Y+capabilities.H/2)
	tt.Advance(700 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("技能与 MCP（当前聊天或项目）") {
		t.Fatalf("missing capabilities tooltip: %q", tt.Texts())
	}
	// The capability row is reachable with the keyboard from the rail's
	// overflow and opens on Enter like any button.
	reached := false
	for i := 0; i < 80 && !reached; i++ {
		reached = tt.Focused("rail tool capabilities")
		if !reached {
			tt.Key(0, ui.KeyTab)
		}
	}
	if !reached {
		t.Fatalf("keyboard did not reach the capability row: %v", tt.Texts())
	}
	tt.Key(0, ui.KeyEnter)
	waitCallback(t, posted)
	tt.Frame()
	if !a.capabilities.open || a.capabilities.tab != "skills" || a.inspector.tab != inspectorCapabilities {
		t.Fatalf("keyboard did not enter the capability tab: %+v tab=%v", a.capabilities, a.inspector.tab)
	}
}

func TestInspectorCapabilityNarrowDrillIn(t *testing.T) {
	a, tt, posted := inspectorCapabilityFixture(t)
	tt.Frame()
	enterCapabilityRail(t, tt)
	waitCallback(t, posted)
	tt.Frame()
	pane, _ := tt.Find("inspector pane")
	row, ok := tt.Find("managed skill review")
	if !ok {
		t.Fatalf("short list missing: %q", tt.Texts())
	}
	if row.W < pane.W-24 {
		t.Fatalf("narrow list is not full width: row=%+v pane=%+v", row, pane)
	}
	if _, ok := tt.Find("enable managed skill"); ok {
		t.Fatal("detail rendered beside the narrow list")
	}
	if err := tt.Click("managed skill review"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.capabilities.selected != "skill:fixture" {
		t.Fatalf("row selection %q", a.capabilities.selected)
	}
	if _, ok := tt.Find("enable managed skill"); !ok {
		t.Fatalf("narrow detail missing controls: %q", tt.Texts())
	}
	back, ok := tt.Find("capability back")
	if !ok || back.X < pane.X || back.X+back.W > pane.X+pane.W {
		t.Fatalf("back control is missing or clipped: %+v pane=%+v", back, pane)
	}
	if err := tt.Click("capability back"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.capabilities.selected != "" {
		t.Fatalf("back kept selection %q", a.capabilities.selected)
	}
	if _, ok := tt.Find("enable managed skill"); ok {
		t.Fatal("detail stayed after back")
	}
	if _, ok := tt.Find("managed skill review"); !ok {
		t.Fatal("list did not return after back")
	}

	if err := tt.Click("capability mcp tab"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("managed mcp docs"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.Find("enable managed mcp"); !ok {
		t.Fatalf("narrow MCP detail missing: %q", tt.Texts())
	}
	if err := tt.Click("capability back"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("add managed mcp"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.capabilities.editor {
		t.Fatal("add managed mcp did not open the editor")
	}
	name, ok := tt.Find("MCP name")
	if !ok || name.W < pane.W-40 {
		t.Fatalf("narrow editor does not fill the pane: %+v pane=%+v", name, pane)
	}
	if err := tt.Click("cancel MCP edit"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.capabilities.editor {
		t.Fatal("cancel kept the editor open")
	}
	if _, ok := tt.Find("managed mcp docs"); !ok {
		t.Fatal("MCP list did not return after cancel")
	}
}

func TestInspectorCapabilityPanelFitsNarrowWidths(t *testing.T) {
	for _, width := range []float32{280, 389} {
		t.Run(fmt.Sprint(int(width)), func(t *testing.T) {
			a, tt, posted := inspectorCapabilityFixture(t)
			a.inspector.width = width
			enterCapabilityRail(t, tt)
			waitCallback(t, posted)
			tt.Frame()
			pane, ok := tt.Find("inspector pane")
			if !ok {
				t.Fatal("missing inspector pane")
			}
			inside := func(label string) {
				t.Helper()
				rect, ok := tt.Find(label)
				if !ok || rect.W <= 0 || rect.H <= 0 || rect.X < pane.X-1 || rect.X+rect.W > pane.X+pane.W+1 ||
					rect.Y < pane.Y-1 || rect.Y+rect.H > pane.Y+pane.H+1 {
					t.Fatalf("%q clipped at width %v: rect=%+v pane=%+v", label, width, rect, pane)
				}
			}
			for _, label := range []string{
				"Skills 与 MCP", "refresh capability manager", "capability chat model",
				"capability skills tab", "capability mcp tab", "add managed skill", "managed skill review",
			} {
				inside(label)
			}
			if err := tt.Click("managed skill review"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			for _, label := range []string{"capability back", "enable managed skill", "remove managed capability", "managed skill document"} {
				inside(label)
			}
			if err := tt.Click("capability mcp tab"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			if err := tt.Click("add managed mcp"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			for _, label := range []string{"MCP name", "MCP transport", "MCP URL", "cancel MCP edit", "save MCP config"} {
				inside(label)
			}
		})
	}
}

func TestInspectorCapabilityTabFollowsActiveChat(t *testing.T) {
	a, tt, posted := inspectorCapabilityFixture(t)
	first := a.active()
	tt.Frame()
	enterCapabilityRail(t, tt)
	waitCallback(t, posted)
	tt.Frame()
	if a.capabilities.chatID != first.meta.ID {
		t.Fatalf("panel bound to %q, want %q", a.capabilities.chatID, first.meta.ID)
	}

	other := newChatState("Other conversation", "")
	a.chats = append(a.chats, other)
	a.loadActiveMirror(other)
	tt.Frame()
	waitCallback(t, posted)
	tt.Frame()
	want := a.capabilityScopeFor(other)
	if !a.capabilities.open || a.capabilities.chatID != other.meta.ID || a.capabilities.scope != want || a.capabilities.tab != "skills" {
		t.Fatalf("panel did not follow the new chat: %+v want scope %+v", a.capabilities, want)
	}
	if a.capabilities.loading || a.capabilities.err != "" {
		t.Fatalf("panel reload did not settle: %+v", a.capabilities)
	}
	tt.Frame()
	tt.Frame()
	select {
	case <-posted:
		t.Fatal("capability tab reloaded on every frame")
	default:
	}

	a.loadActiveMirror(first)
	tt.Frame()
	waitCallback(t, posted)
	tt.Frame()
	if a.capabilities.chatID != first.meta.ID || a.capabilities.scope != a.capabilityScopeFor(first) {
		t.Fatalf("panel did not return to the first chat: %+v", a.capabilities)
	}
}
