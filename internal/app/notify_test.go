package app

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo"

	"jijm/internal/claude"
	"jijm/internal/hc"
)

type fakeNotifications struct {
	mu        sync.Mutex
	access    notificationAuthorization
	granted   notificationAuthorization
	err       error
	authErr   error
	requests  []bool
	shown     []mygo.NotificationOptions
	opened    chan struct{}
	authorize func(context.Context, bool) (notificationAuthorization, error)
}

func (f *fakeNotifications) Authorization(ctx context.Context, request bool) (notificationAuthorization, error) {
	f.mu.Lock()
	f.requests = append(f.requests, request)
	if request && f.granted != notificationUnknown {
		f.access = f.granted
	}
	access, err, authorize := f.access, f.authErr, f.authorize
	f.mu.Unlock()
	if authorize != nil {
		return authorize(ctx, request)
	}
	return access, err
}

func (f *fakeNotifications) Show(ctx context.Context, opts mygo.NotificationOptions) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.shown = append(f.shown, opts)
	return f.err
}

func (f *fakeNotifications) OpenSettings() error {
	f.opened <- struct{}{}
	return nil
}

func (f *fakeNotifications) snapshot() ([]bool, []mygo.NotificationOptions) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]bool(nil), f.requests...), append([]mygo.NotificationOptions(nil), f.shown...)
}

func notificationHarness(t *testing.T) (*App, *fakeNotifications, chan func()) {
	t.Helper()
	settingsFile(t)
	a := New("")
	f := &fakeNotifications{access: notificationAuthorized, opened: make(chan struct{}, 1)}
	posted := make(chan func(), 32)
	a.notifications.service = f
	a.windowActive = func() bool { return false }
	a.post = func(fn func()) { posted <- fn }
	t.Cleanup(func() {
		if a.notifications.cancel != nil {
			a.notifications.cancel()
		}
	})
	return a, f, posted
}

func notificationPost(t *testing.T, posted <-chan func()) {
	t.Helper()
	select {
	case fn := <-posted:
		fn()
	case <-time.After(time.Second):
		t.Fatal("notification operation did not complete")
	}
}

func noNotificationPost(t *testing.T, posted <-chan func()) {
	t.Helper()
	select {
	case <-posted:
		t.Fatal("unexpected notification operation")
	case <-time.After(20 * time.Millisecond):
	}
}

func finishNotificationTurn(a *App, c *chatState, id string, failed bool) {
	a.onClaudeFor(c, claude.Message{Type: "event", Event: json.RawMessage(`{"type":"assistant","uuid":"` + id + `","message":{"content":[{"type":"text","text":"done"}]}}`)})
	a.onClaudeFor(c, claude.Message{Type: "event", Event: json.RawMessage(`{"type":"result","uuid":"result-` + id + `"}`)})
	a.onClaudeFor(c, claude.Message{Type: "turn_end", IsError: failed})
}

func TestNotificationTurnRequiresLiveActivityAndDedupes(t *testing.T) {
	a, fake, posted := notificationHarness(t)
	c := a.active()
	c.meta.Title, c.meta.ProjectID = "fix auth", "project1"
	// A stray end at startup and a historical projection do not count.
	a.onClaudeFor(c, claude.Message{Type: "turn_end"})
	a.applySDKFor(c, json.RawMessage(`{"type":"result","uuid":"old"}`))
	a.onClaudeFor(c, claude.Message{Type: "turn_end"})
	noNotificationPost(t, posted)

	finishNotificationTurn(a, c, "one", false)
	notificationPost(t, posted)
	a.onClaudeFor(c, claude.Message{Type: "turn_end"})
	a.onClaudeFor(c, claude.Message{Type: "event", Event: json.RawMessage(`{"type":"result","uuid":"result-one"}`)})
	a.onClaudeFor(c, claude.Message{Type: "turn_end"})
	noNotificationPost(t, posted)
	_, shown := fake.snapshot()
	if len(shown) != 1 || shown[0].Title != "jijm" || shown[0].Body != "fix auth" {
		t.Fatalf("turn notifications: %+v", shown)
	}
	if shown[0].ID != notificationID(notificationTarget{Chat: c.meta.ID, Project: "project1"}) {
		t.Fatalf("lost click destination: %+v", shown[0])
	}
	finishNotificationTurn(a, c, "two", true)
	notificationPost(t, posted)
	_, shown = fake.snapshot()
	if len(shown) != 2 || shown[1].Title != "聊天出错" || c.orchWorking {
		t.Fatalf("second turn: %+v, working=%v", shown, c.orchWorking)
	}
}

func TestNotificationSwitchAndForegroundConsumeTransitions(t *testing.T) {
	for _, mode := range []string{"off", "foreground"} {
		t.Run(mode, func(t *testing.T) {
			a, fake, posted := notificationHarness(t)
			if mode == "off" {
				a.cfg.Notifications = boolPtr(false)
			} else {
				a.windowActive = func() bool { return true }
			}
			a.notifySeeded = true
			a.runs = []Run{{ID: "r1", Terminal: "t7", Status: "done", Turn: 1}}
			a.watchNotifications(false)
			finishNotificationTurn(a, a.active(), "one", false)
			noNotificationPost(t, posted)
			a.cfg.Notifications = boolPtr(true)
			a.windowActive = func() bool { return false }
			a.watchNotifications(false)
			a.onClaudeFor(a.active(), claude.Message{Type: "turn_end"})
			noNotificationPost(t, posted)
			requests, shown := fake.snapshot()
			if len(requests) != 0 || len(shown) != 0 {
				t.Fatalf("suppressed history replayed: %v, %+v", requests, shown)
			}
		})
	}
}

func TestNotificationWorkerTransitionsSnapshotsAndReplay(t *testing.T) {
	a, fake, posted := notificationHarness(t)
	term := workingTerminal("box/t7", "build", "claude", "run1")
	term.Status = &hc.Status{State: "blocked", Msg: "allow bash?"}
	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{term}})
	noNotificationPost(t, posted)
	status := func(seq uint64, state string) {
		a.applyEvent(hc.Event{Seq: seq, Type: "status", Terminal: term.Address,
			Data: json.RawMessage(`{"state":"` + state + `","msg":"allow bash?"}`)})
	}
	status(2, "working")
	status(3, "done") // worker done is not news: the chat turn already notified
	noNotificationPost(t, posted)
	status(3, "done")    // duplicate sequence
	status(2, "blocked") // stale event must not roll back the projection
	status(4, "done")    // heartbeat
	a.applyEvent(hc.Event{Seq: 5, Type: "turn", Terminal: term.Address, Data: json.RawMessage(`{"turn":3}`)})
	noNotificationPost(t, posted)
	status(6, "working")
	status(7, "blocked")
	notificationPost(t, posted)
	status(8, "blocked")
	status(9, "error")
	notificationPost(t, posted)
	a.applyEvent(hc.Event{Seq: 10, Type: "lost", Terminal: term.Address})
	notificationPost(t, posted)
	a.applyEvent(hc.Event{Seq: 11, Type: "removed", Terminal: term.Address})
	notificationPost(t, posted)
	a.applyEvent(hc.Event{Seq: 11, Type: "removed", Terminal: term.Address})
	noNotificationPost(t, posted)
	_, shown := fake.snapshot()
	if len(shown) != 4 || !strings.Contains(shown[0].Title, "需要你处理") || !strings.Contains(shown[3].Body, "已移除") {
		t.Fatalf("worker transitions: %+v", shown)
	}
	for _, want := range []string{"build", "box/t7", "allow bash?"} {
		if !strings.Contains(shown[0].Body, want) {
			t.Fatalf("blocked notification lacks %q: %+v", want, shown[0])
		}
	}

	// A reconnect and missed baseline are both history, even with new turns.
	term.Turn = 20
	term.Status = &hc.Status{State: "error"}
	a.applySnapshot(hc.Snapshot{Seq: 1, Reconnected: true, Terminals: []hc.Terminal{term}})
	term.Turn = 21
	term.Status = &hc.Status{State: "done"}
	a.applyMissedNotifications(hc.Missed{Seq: 30, Terminals: []hc.Terminal{term}})
	noNotificationPost(t, posted)
	status(31, "working")
	status(32, "blocked")
	notificationPost(t, posted)
	_, shown = fake.snapshot()
	if len(shown) != 5 {
		t.Fatalf("snapshots notified or live event missed: %+v", shown)
	}
}

func TestNotificationPermissionNeverPromptsFromAutomaticEvents(t *testing.T) {
	for _, access := range []notificationAuthorization{notificationNotDetermined, notificationDenied, notificationUnavailable} {
		t.Run(string(rune('0'+access)), func(t *testing.T) {
			a, fake, posted := notificationHarness(t)
			fake.access = access
			finishNotificationTurn(a, a.active(), "one", false)
			notificationPost(t, posted)
			a.notifyRun(Run{ID: "r1", Terminal: "t7", Status: "blocked"})
			notificationPost(t, posted)
			requests, shown := fake.snapshot()
			if len(requests) != 2 || requests[0] || requests[1] || len(shown) != 0 {
				t.Fatalf("background prompt or send: %v, %+v", requests, shown)
			}
			if a.notifications.access != access {
				t.Fatalf("permission hidden: %+v", a.notifications)
			}
			if _, _, problem := a.notificationStatusText(); !problem {
				t.Fatal("unavailable permission has no status warning")
			}
		})
	}
}

func TestNotificationSettingsEnableTestAndRefresh(t *testing.T) {
	a, fake, posted := notificationHarness(t)
	fake.access, fake.granted = notificationNotDetermined, notificationAuthorized
	a.openSettings()
	notificationPost(t, posted)
	requests, shown := fake.snapshot()
	if len(requests) != 1 || requests[0] || len(shown) != 0 {
		t.Fatalf("opening settings prompted: %v, %+v", requests, shown)
	}
	a.settingsForm.notifications = false
	a.applySettingsNotifications()
	a.testNotification()
	noNotificationPost(t, posted)
	a.settingsForm.notifications = true
	a.applySettingsNotifications()
	notificationPost(t, posted)
	requests, shown = fake.snapshot()
	if len(requests) != 2 || !requests[1] || len(shown) != 0 {
		t.Fatalf("enable must authorize without sending: %v, %+v", requests, shown)
	}
	a.windowActive = func() bool { return true }
	a.testNotification()
	a.testNotification() // a double click cannot queue two prompts or tests
	notificationPost(t, posted)
	requests, shown = fake.snapshot()
	if len(shown) != 1 || !requests[2] || shown[0].ID != "settings:notifications" || !a.notifications.tested {
		t.Fatalf("explicit foreground test: %v, %+v, %+v", requests, shown, a.notifications)
	}
	if label, tip, _ := a.notificationStatusText(); label != "已提交" || !strings.Contains(tip, "专注模式") {
		t.Fatalf("test falsely claims visible delivery: %q %q", label, tip)
	}
	a.openNotificationSettings()
	select {
	case <-fake.opened:
	case <-time.After(time.Second):
		t.Fatal("settings click was not forwarded")
	}
}

func TestNotificationFailurePersistsWithoutInterruptingChat(t *testing.T) {
	for _, failure := range []error{errors.New("notification center unavailable"), mygo.ErrNotificationsDenied, context.DeadlineExceeded} {
		t.Run(failure.Error(), func(t *testing.T) {
			a, fake, posted := notificationHarness(t)
			fake.err = failure
			finishNotificationTurn(a, a.active(), "one", false)
			notificationPost(t, posted)
			if !errors.Is(a.notifications.err, failure) || a.orchWorking || len(a.notices) != 0 {
				t.Fatalf("failure lost or disrupted turn: %+v", a.notifications)
			}
			a.openSettings()
			notificationPost(t, posted)
			if !errors.Is(a.notifications.err, failure) {
				t.Fatal("opening settings erased delivery failure")
			}
			if _, _, problem := a.notificationStatusText(); !problem {
				t.Fatal("failure is invisible in settings")
			}
		})
	}
}

func TestNotificationDisableCancelsPendingDelivery(t *testing.T) {
	a, fake, posted := notificationHarness(t)
	started := make(chan struct{})
	fake.authorize = func(ctx context.Context, _ bool) (notificationAuthorization, error) {
		close(started)
		<-ctx.Done()
		return notificationAuthorized, ctx.Err()
	}
	a.testNotification()
	<-started
	a.settingsForm.notifications = false
	a.applySettingsNotifications()
	notificationPost(t, posted)
	_, shown := fake.snapshot()
	if len(shown) != 0 || a.notifications.busy || a.notifications.err != nil || a.notifications.tested {
		t.Fatalf("disabled request delivered or late result won: %+v, %+v", shown, a.notifications)
	}
}

func TestNotificationClickRestoresChatProjectAndWorker(t *testing.T) {
	a, _, _ := notificationHarness(t)
	first := a.active()
	second := newChatState("chat 2", "project2")
	a.chats = append(a.chats, second)
	a.chatsLoaded = true
	a.runs = []Run{{ID: "run2", Terminal: "t8", ChatID: second.meta.ID, Project: "project2", Status: "done", Turn: 1}}
	a.notifySeeded = true
	a.RevealNotification(notificationID(notificationTarget{Run: "run2", Chat: second.meta.ID, Project: "project2"}))
	a.applyPendingReveal()
	if a.activeChatID != second.meta.ID || a.selectedProjectID != "project2" || a.selectedRun != "run2" || !a.cardOpen("run2") {
		t.Fatalf("wrong destination: chat=%q project=%q run=%q", a.activeChatID, a.selectedProjectID, a.selectedRun)
	}
	// A removed worker still takes the person to its surviving chat.
	a.selectChat(first.meta.ID)
	a.runs = nil
	a.RevealNotification(notificationID(notificationTarget{Run: "run2", Chat: second.meta.ID, Project: "project2"}))
	a.applyPendingReveal()
	if a.activeChatID != second.meta.ID || a.notifications.pending != nil {
		t.Fatal("removed worker click lost its chat")
	}
}

func TestNotificationClickWaitsForColdStartChat(t *testing.T) {
	a, _, _ := notificationHarness(t)
	target := notificationTarget{Chat: "chat2", Project: "project2"}
	a.RevealNotification(notificationID(target))
	a.applyPendingReveal()
	if a.notifications.pending == nil {
		t.Fatal("cold-start click was lost before documents arrived")
	}
	c := newChatState("chat 2", "project2")
	c.meta.ID = "chat2"
	a.chats = append(a.chats, c)
	a.chatsLoaded = true
	a.applyPendingReveal()
	if a.activeChatID != "chat2" || a.selectedProjectID != "project2" || a.notifications.pending != nil {
		t.Fatal("cold-start chat click was not applied")
	}
}

func TestRunNotificationWordingFollowsStatus(t *testing.T) {
	for _, tt := range []struct{ status, title, body string }{
		{"blocked", "需要你处理", "被阻塞"},
		{"error", "出错", "出错"},
		{"lost", "断开", "已断开"},
		{"removed", "移除", "已移除"},
	} {
		title, body := runNotification(Run{Terminal: "t7", Name: "build", Status: tt.status, StatusMsg: "why"})
		if !strings.Contains(title, tt.title) || !strings.Contains(body, tt.body) || !strings.Contains(body, "t7") || !strings.Contains(body, "why") {
			t.Errorf("%s: %q|%q", tt.status, title, body)
		}
	}
}

func TestRevealRunRemembersAClickBeforeWindowAndRun(t *testing.T) {
	a := New("")
	a.RevealRun("run1")
	if a.pendingReveal != "run1" || a.selectedRun != "" {
		t.Fatal("legacy cold-start run click was lost")
	}
	a.runs = []Run{{ID: "run1", Terminal: "t1", Status: "done", Turn: 1}}
	a.applyPendingReveal()
	if a.pendingReveal != "" || a.selectedRun != "run1" || !a.cardOpen("run1") {
		t.Fatal("legacy run click did not select and open the worker")
	}
}
