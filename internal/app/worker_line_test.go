package app

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// workerLineFixture gives the app three workers in different states, all
// owned by the active chat; the seat above the composer must count them
// without a sidebar list.
func workerLineFixture(t *testing.T) (*App, *ui.Tester) {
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

// TestWorkerLineSitsAboveTheComposer pins the one quiet line: it rides right
// above the input on the composer's own column and horizontal padding, so it
// reads as part of that block, and nothing is left sitting at the window's
// bottom edge. No sidebar Runs section remains to compete with it.
func TestWorkerLineSitsAboveTheComposer(t *testing.T) {
	_, tt := workerLineFixture(t)

	line, ok := tt.Find("worker line")
	if !ok {
		t.Fatalf("worker line missing: %q", tt.Texts())
	}
	composer, _ := tt.Find("composer")
	if line.Y+line.H > composer.Y {
		t.Fatalf("worker line %+v does not end above the composer %+v", line, composer)
	}
	if line.X != composer.X || line.W != composer.W {
		t.Fatalf("worker line %+v is off the composer's column %+v", line, composer)
	}
	if _, ok := tt.Find("open shell"); ok {
		t.Fatalf("a local chat still draws the old shell entry: %q", tt.Texts())
	}
	// The personal terminal moved to the sidebar, so the chat header holds
	// no tab for it and the composer still owns the bottom edge.
	if _, ok := tt.Find("local terminal tab idle"); ok {
		t.Fatalf("the chat header still draws the old terminal tab: %q", tt.Texts())
	}
	if _, ok := tt.Find("chat header tabs"); ok {
		t.Fatalf("the chat header still draws its old tab pair: %q", tt.Texts())
	}
	if !tt.HasText("3 workers") {
		t.Fatalf("worker count missing: %q", tt.Texts())
	}
	if tt.HasText("3 workers 运行中") {
		t.Fatalf("the line still says 运行中: %q", tt.Texts())
	}
	if _, ok := tt.Find("runs section"); ok {
		t.Fatalf("the sidebar still draws a Runs section: %q", tt.Texts())
	}
}

// TestWorkerLineNamesItsWorkers keeps the count quiet and the names one
// hover away, blocked workers first.
func TestWorkerLineNamesItsWorkers(t *testing.T) {
	_, tt := workerLineFixture(t)
	count, ok := tt.Find("3 workers")
	if !ok {
		t.Fatalf("worker count missing: %q", tt.Texts())
	}
	tt.MoveTo(ui.Point{X: count.X + count.W/2, Y: count.Y + count.H/2})
	tt.Advance(700 * time.Millisecond)
	tt.Frame()
	for _, want := range []string{
		"review-perms · 阻塞 · t8",
		"fix-auth · 运行中 · t7",
		"lint · 已完成 · box/t9",
	} {
		if !tt.HasText(want) {
			t.Fatalf("worker tooltip lacks %q: %q", want, tt.Texts())
		}
	}
}

// TestWorkerLineHidesWhenNothingRuns keeps an idle window quiet.
func TestWorkerLineHidesWhenNothingRuns(t *testing.T) {
	settingsFile(t)
	a := New("")
	tt := ui.NewTester(a.View, float32(1100), float32(720))
	tt.Frame()
	if _, ok := tt.Find("worker line"); ok {
		t.Fatalf("an idle window still draws the worker line: %q", tt.Texts())
	}
}

// TestWorkerLineCountsOnlyTheActiveChatsWorkers scopes the line to the
// conversation above it: another chat's workers and unlabelled workers stay
// off the count, and switching chats swaps the line.
func TestWorkerLineCountsOnlyTheActiveChatsWorkers(t *testing.T) {
	a, tt := workerLineFixture(t)
	other := newChatState("other", "")
	other.meta.ID = "0123abcd"
	a.chats = append(a.chats, other)
	a.runs = append(a.runs,
		Run{ID: "r4", Terminal: "t10", Name: "elsewhere", State: "live", Status: "blocked", ChatID: other.meta.ID},
		Run{ID: "r5", Terminal: "t11", Name: "unlabelled", State: "live", Status: "working"},
	)
	tt.Frame()
	if !tt.HasText("3 workers") {
		t.Fatalf("workers outside this chat changed the count: %q", tt.Texts())
	}
	count, ok := tt.Find("3 workers")
	if !ok {
		t.Fatalf("worker count missing: %q", tt.Texts())
	}
	tt.MoveTo(ui.Point{X: count.X + count.W/2, Y: count.Y + count.H/2})
	tt.Advance(700 * time.Millisecond)
	tt.Frame()
	for _, unwanted := range []string{"elsewhere · 阻塞 · t10", "unlabelled · 运行中 · t11"} {
		if tt.HasText(unwanted) {
			t.Fatalf("the tooltip names a worker outside this chat: %q", tt.Texts())
		}
	}

	a.activeChatID = other.meta.ID
	tt.Frame()
	if !tt.HasText("1 worker") {
		t.Fatalf("switching chats did not swap the line: %q", tt.Texts())
	}
}
