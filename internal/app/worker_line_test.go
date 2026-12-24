package app

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/engine"
)

// agentStatusFixture gives the app three hc workers in different states, all
// owned by the active chat. They are the host's half of the activity chip, so
// they must appear there without a separate line above the composer.
func agentStatusFixture(t *testing.T) (*App, *ui.Tester) {
	t.Helper()
	settingsFile(t)
	a := New("")
	chatID := a.active().meta.ID
	a.runs = []Run{
		{ID: "r1", Terminal: "t7", Name: "fix-auth", State: "live", Status: "working", ChatID: chatID},
		{ID: "r2", Terminal: "t8", Name: "review-perms", State: "live", Status: "blocked", ChatID: chatID},
		{ID: "r3", Terminal: "box/t9", Name: "lint", State: "live", Status: "done", ChatID: chatID},
	}
	tt := ui.NewTester(a.View, float32(1100), float32(720))
	tt.Frame()
	return a, tt
}

// TestAgentStatusChipShowsHostWorkers pins the merged surface: a chat's own
// workers are activities, so they read in the chip and nothing is left as a
// second count line above the composer.
func TestAgentStatusChipShowsHostWorkers(t *testing.T) {
	_, tt := agentStatusFixture(t)

	chip, ok := tt.Find("agent status bar")
	if !ok {
		t.Fatalf("agent status chip missing: %q", tt.Texts())
	}
	composer, _ := tt.Find("composer")
	if chip.Y+chip.H > composer.Y {
		t.Fatalf("chip %+v does not end above the composer %+v", chip, composer)
	}
	if !tt.HasText("Run 3") {
		t.Fatalf("running workers missing from the chip: %q", tt.Texts())
	}
	if !tt.HasText("fix-auth") {
		t.Fatalf("the chip does not preview the running worker: %q", tt.Texts())
	}
	if _, ok := tt.Find("worker line"); ok {
		t.Fatalf("the old worker line is still drawn: %q", tt.Texts())
	}
}

// TestAgentStatusBarAlignsWithComposerOnPhone pins the phone bottom dock
// to one guide: the status bar and the composer capsule share their left
// and right edges (the chat column, 12pt in on a 390-wide phone). The bar
// used to left-flush at the screen edge because its centering relied on
// the desktop column wrapper a phone pane does not have.
func TestAgentStatusBarAlignsWithComposerOnPhone(t *testing.T) {
	a := NewMobile()
	c := newChatState("Chat", "")
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	a.loadActiveMirror(c)
	a.runs = []Run{{ID: "r1", Terminal: "t7", Name: "every 30s hello world", State: "live", Status: "working", ChatID: c.meta.ID}}
	a.phonePush(phoneRoute{kind: phoneRouteChat, chatID: c.meta.ID})

	tt := ui.NewTester(a.MobileView, 390, 844)
	tt.Frame()

	bar, ok := tt.Find("agent status bar")
	if !ok {
		t.Fatalf("agent status bar missing on phone: %q", tt.Texts())
	}
	capsule, ok := tt.Find("mobile composer capsule")
	if !ok {
		t.Fatalf("composer capsule missing on phone: %q", tt.Texts())
	}
	if bar.Y+bar.H > capsule.Y {
		t.Fatalf("status bar %+v does not end above the composer %+v", bar, capsule)
	}
	if d := bar.X - capsule.X; d < -1 || d > 1 {
		t.Fatalf("status bar left edge %+v is not on the composer guide %+v", bar, capsule)
	}
	if d := (bar.X + bar.W) - (capsule.X + capsule.W); d < -1 || d > 1 {
		t.Fatalf("status bar right edge %+v is not on the composer guide %+v", bar, capsule)
	}
	if bar.X < 11 || bar.X > 13 {
		t.Fatalf("status bar at X=%v, want the 12pt phone guide", bar.X)
	}
}

// TestAgentStatusChipHidesWhenNothingRuns keeps an idle window quiet.
func TestAgentStatusChipHidesWhenNothingRuns(t *testing.T) {
	settingsFile(t)
	a := New("")
	tt := ui.NewTester(a.View, float32(1100), float32(720))
	tt.Frame()
	if _, ok := tt.Find("agent status bar"); ok {
		t.Fatalf("an idle window still draws the chip: %q", tt.Texts())
	}
}

// TestAgentStatusChipScopesToTheActiveChat: another chat's workers and
// unlabelled workers are not this chat's business.
func TestAgentStatusChipScopesToTheActiveChat(t *testing.T) {
	a, tt := agentStatusFixture(t)
	other := newChatState("other", "")
	other.meta.ID = "0123abcd"
	a.chats = append(a.chats, other)
	a.runs = append(a.runs,
		Run{ID: "r4", Terminal: "t10", Name: "elsewhere", State: "live", Status: "blocked", ChatID: other.meta.ID},
		Run{ID: "r5", Terminal: "t11", Name: "unlabelled", State: "live", Status: "working"},
	)
	tt.Frame()
	if !tt.HasText("Run 3") {
		t.Fatalf("workers outside this chat changed the count: %q", tt.Texts())
	}
	for _, unwanted := range []string{"elsewhere", "unlabelled"} {
		if tt.HasText(unwanted) {
			t.Fatalf("%q leaked into this chat's chip: %q", unwanted, tt.Texts())
		}
	}
}

// TestAgentStatusCardStopsAHostWorker: the card's stop control hands a live
// worker to the run's own kill confirmation instead of ending it locally.
func TestAgentStatusCardStopsAHostWorker(t *testing.T) {
	a, tt := agentStatusFixture(t)
	if err := tt.Click("agent status bar"); err != nil {
		t.Fatalf("open the card: %v", err)
	}
	tt.Frame()
	if !tt.HasText("Agent activity") {
		t.Fatalf("card did not open: %q", tt.Texts())
	}
	if !tt.HasText("claude · t7") && !tt.HasText("t7") {
		t.Fatalf("worker detail missing: %q", tt.Texts())
	}
	if err := tt.Click("stop activity r1"); err != nil {
		t.Fatalf("stop control missing: %v", err)
	}
	tt.Frame()
	if a.worker.confirm.kind != "kill" || a.worker.confirm.runID != "r1" {
		t.Fatalf("stop did not open the run kill confirmation: %+v", a.worker.confirm)
	}
	if a.runs[0].State != "live" {
		t.Fatal("stopping an activity must not end the worker locally")
	}
}

// TestAgentStatusCardShowsAnEngineBackgroundTask: the case the chip used to
// miss entirely — a command the engine left running reports as one row, with
// the engine's own stop descriptor and the task id a person can act on.
func TestAgentStatusCardShowsAnEngineBackgroundTask(t *testing.T) {
	settingsFile(t)
	a := New("")
	c := a.active()
	now := time.Now()
	c.agentStatus.tracker.OnEvent("claude", engine.Event{
		Kind:     engine.ToolStart,
		ToolID:   "call-bg",
		ToolName: "Bash",
		Data:     json.RawMessage(`{"command":"gh run watch 48529409400 --exit-status","run_in_background":true}`),
	}, now)
	c.agentStatus.tracker.OnEvent("claude", engine.Event{
		Kind:   engine.ToolEnd,
		ToolID: "call-bg",
		Status: engine.Completed,
		Data:   json.RawMessage(`"Command running in background with ID: b81x3gxp3. Output is being written to: /tmp/tasks/b81x3gxp3.output"`),
	}, now)

	tt := ui.NewTester(a.View, float32(1100), float32(720))
	tt.Frame()
	if !tt.HasText("Run 1") {
		t.Fatalf("engine background task missing from the chip: %q", tt.Texts())
	}
	if !tt.HasText("gh run watch 48529409400 --exit-status") {
		t.Fatalf("the chip does not preview the command: %q", tt.Texts())
	}
	if err := tt.Click("agent status bar"); err != nil {
		t.Fatalf("open the card: %v", err)
	}
	tt.Frame()
	if !tt.HasText("b81x3gxp3") {
		t.Fatalf("the card does not show the engine's task id: %q", tt.Texts())
	}
	if err := tt.Click("stop activity b81x3gxp3"); err != nil {
		t.Fatalf("stop control missing for the engine task: %v", err)
	}
}
