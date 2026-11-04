package app

import (
	"errors"
	"strings"
	"testing"
	"time"

	"jijm/internal/claude"
)

func TestTurnEndNotifiesWhenTheWindowIsNotActive(t *testing.T) {
	a := New("")
	got := make(chan string, 1)
	a.notifier = func(title, body string) error {
		got <- title + "|" + body
		return nil
	}
	a.windowActive = func() bool { return false }
	c := newChatState("fix auth", "")
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID

	a.onClaudeFor(c, claude.Message{Type: "turn_end"})

	select {
	case call := <-got:
		if call != "jijm|fix auth" {
			t.Fatalf("notification %q", call)
		}
	case <-time.After(time.Second):
		t.Fatal("a finished turn did not notify")
	}
}

func TestTurnEndIsSilentWhenTheWindowIsActive(t *testing.T) {
	a := New("")
	got := make(chan struct{}, 1)
	a.notifier = func(string, string) error {
		got <- struct{}{}
		return nil
	}
	a.windowActive = func() bool { return true }
	c := newChatState("fix auth", "")
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID

	a.onClaudeFor(c, claude.Message{Type: "turn_end"})

	select {
	case <-got:
		t.Fatal("the app in front must not notify")
	case <-time.After(100 * time.Millisecond):
	}
}

func TestTurnEndNotificationCanBeTurnedOff(t *testing.T) {
	a := New("")
	off := false
	a.cfg.Notifications = &off
	got := make(chan struct{}, 1)
	a.notifier = func(string, string) error {
		got <- struct{}{}
		return nil
	}
	a.windowActive = func() bool { return false }
	c := newChatState("fix auth", "")
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID

	a.onClaudeFor(c, claude.Message{Type: "turn_end"})

	select {
	case <-got:
		t.Fatal("the switch is off")
	case <-time.After(100 * time.Millisecond):
	}
}

func TestNotificationFailureIsSilent(t *testing.T) {
	a := New("")
	ran := make(chan struct{}, 1)
	a.notifier = func(string, string) error {
		ran <- struct{}{}
		return errors.New("osascript failed")
	}
	a.windowActive = func() bool { return false }
	c := newChatState("fix auth", "")
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	a.chat = c.items
	a.orchWorking = true

	a.onClaudeFor(c, claude.Message{Type: "turn_end"})

	select {
	case <-ran:
	case <-time.After(time.Second):
		t.Fatal("the notifier was never called")
	}
	if len(a.notices) != 0 || len(a.chat) != 0 {
		t.Fatalf("a failed notification leaked into the UI: notices=%+v chat=%+v", a.notices, a.chat)
	}
	if a.orchWorking {
		t.Fatal("the turn must still end")
	}
}

func TestAppleScriptLiteralEscapesQuotesAndBackslashes(t *testing.T) {
	tests := map[string]string{
		`plain`:         `"plain"`,
		`fix "auth"`:    `"fix \"auth\""`,
		`C:\work`:       `"C:\\work"`,
		`a "b" \ c "d"`: `"a \"b\" \\ c \"d\""`,
	}
	for in, want := range tests {
		if got := appleScriptLiteral(in); got != want {
			t.Errorf("appleScriptLiteral(%q) = %s, want %s", in, got, want)
		}
	}
	if !strings.Contains(appleScriptLiteral("x"), `"x"`) {
		t.Fatal("a literal must be quoted")
	}
}

// notifyHarness is an App whose run notifications go to the test instead of
// the system, and whose window is not in front unless front is true.
func notifyHarness(front bool) (*App, *[]string) {
	a := New("")
	a.windowActive = func() bool { return front }
	calls := &[]string{}
	a.notifier = func(title, body string) error {
		*calls = append(*calls, title+"|"+body)
		return nil
	}
	a.notifySeeded = true
	a.notified = map[string]bool{}
	return a, calls
}

func TestRunNotificationsAreSilentWhenTurnedOff(t *testing.T) {
	a, calls := notifyHarness(false)
	off := false
	a.cfg.Notifications = &off
	a.runs = []Run{{
		ID: "r1", Terminal: "t7", Name: "build",
		Status: "blocked", Turn: 2, StatusMsg: "allow bash?",
	}}

	a.watchNotifications(false)

	if len(*calls) != 0 {
		t.Fatalf("the switch is off but notified: %v", *calls)
	}
}

func TestRunNotificationsAreSilentWhenTheWindowIsActive(t *testing.T) {
	a, calls := notifyHarness(true)
	a.runs = []Run{{
		ID: "r1", Terminal: "t7", Name: "build",
		Status: "error", Turn: 2, StatusMsg: "boom",
	}}

	a.watchNotifications(false)

	if len(*calls) != 0 {
		t.Fatalf("the app in front must not notify: %v", *calls)
	}
}

func TestRunNotificationIsShownOncePerStatus(t *testing.T) {
	a, calls := notifyHarness(false)
	run := Run{
		ID: "r1", Terminal: "t7", Name: "build",
		Status: "done", Turn: 3,
	}

	a.runs = []Run{run}
	a.watchNotifications(false)
	a.watchNotifications(false)
	a.watchNotifications(false)

	if len(*calls) != 1 {
		t.Fatalf("the same done state notified %d times: %v", len(*calls), *calls)
	}
}

func TestLostAndRemovedEachNotifyOnce(t *testing.T) {
	a, calls := notifyHarness(false)
	lost := Run{ID: "r1", Terminal: "t7", Name: "build", Status: "lost", Turn: 3}

	a.runs = []Run{lost}
	a.watchNotifications(false)
	a.watchNotifications(false)

	a.runs = []Run{{ID: "r1", Terminal: "t7", Name: "build", Status: "removed", Turn: 3}}
	a.watchNotifications(false)
	a.watchNotifications(false)

	if len(*calls) != 2 {
		t.Fatalf("lost and removed should each notify once: %v", *calls)
	}
	if !strings.Contains((*calls)[0], "已断开") {
		t.Fatalf("the first notification is not lost: %q", (*calls)[0])
	}
	if !strings.Contains((*calls)[1], "已移除") {
		t.Fatalf("the second notification is not removed: %q", (*calls)[1])
	}
}

func TestRunNotificationNamesWorkerAndAddress(t *testing.T) {
	a, calls := notifyHarness(false)
	a.runs = []Run{{
		ID: "r1", Terminal: "box/t7", Name: "build",
		Status: "blocked", Turn: 2, StatusMsg: "allow bash?",
	}}

	a.watchNotifications(false)

	if len(*calls) != 1 {
		t.Fatalf("notifications %v", *calls)
	}
	call := (*calls)[0]
	for _, want := range []string{"build", "box/t7", "allow bash?", "需要你处理"} {
		if !strings.Contains(call, want) {
			t.Errorf("notification %q lacks %q", call, want)
		}
	}
}

func TestRunNotificationWordingFollowsStatus(t *testing.T) {
	tests := []struct {
		status string
		title  string
		body   string
	}{
		{"blocked", "需要你处理", "被阻塞"},
		{"error", "出错", "出错"},
		{"done", "完成", "已完成"},
	}
	for _, tt := range tests {
		title, body := runNotification(Run{
			Terminal: "t7", Name: "build", Status: tt.status, StatusMsg: "why",
		})
		if !strings.Contains(title, tt.title) || !strings.Contains(body, tt.body) {
			t.Errorf("%s notification %q|%q lacks %q|%q",
				tt.status, title, body, tt.title, tt.body)
		}
		if !strings.Contains(body, "build") || !strings.Contains(body, "t7") ||
			!strings.Contains(body, "why") {
			t.Errorf("%s notification lacks worker, address or message: %q",
				tt.status, body)
		}
	}
}

func TestRevealRunSwitchesToItsChatAndOpensTheCard(t *testing.T) {
	a := New("")
	first := newChatState("chat 1", "")
	second := newChatState("chat 2", "")
	a.chats = []*chatState{first, second}
	a.activeChatID = first.meta.ID
	a.chatsLoaded = true
	a.loadActiveMirror(first)
	a.runs = []Run{{
		ID: "run2", Terminal: "t8", ChatID: second.meta.ID,
		Status: "done", Turn: 1,
	}}

	a.revealRun("run2")

	if a.activeChatID != second.meta.ID {
		t.Fatalf("active chat %q, want %q", a.activeChatID, second.meta.ID)
	}
	if a.selectedRun != "run2" {
		t.Fatalf("selected run %q", a.selectedRun)
	}
	if !a.cardOpen("run2") {
		t.Fatal("the run's card stayed closed")
	}
	if a.pendingReveal != "" {
		t.Fatalf("reveal was left pending: %q", a.pendingReveal)
	}
}

func TestRevealRunRemembersAClickBeforeWindowAndRun(t *testing.T) {
	a := New("")

	// A cold-start notification click has no window yet.
	a.RevealRun("run1")
	if a.pendingReveal != "run1" {
		t.Fatalf("pending reveal %q", a.pendingReveal)
	}
	if a.selectedRun != "" {
		t.Fatalf("applied without a window: %q", a.selectedRun)
	}

	// The run's snapshot arrives; applying the remembered click opens it.
	a.runs = []Run{{ID: "run1", Terminal: "t1", Status: "done", Turn: 1}}
	a.applyPendingReveal()
	if a.pendingReveal != "" {
		t.Fatalf("the reveal stayed pending: %q", a.pendingReveal)
	}
	if a.selectedRun != "run1" || !a.cardOpen("run1") {
		t.Fatalf("selected %q card open %v", a.selectedRun, a.cardOpen("run1"))
	}

	// A run that still is not there stays remembered for a later refresh.
	a.pendingReveal = "missing"
	a.applyPendingReveal()
	if a.pendingReveal != "missing" {
		t.Fatal("a missing run must keep the click pending")
	}
}
