package app

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo"

	"jijm/internal/core"
	"jijm/internal/hc"
	"jijm/internal/remote"
)

type fakeNotifications struct {
	mu        sync.Mutex
	access    notificationAuthorization
	granted   notificationAuthorization
	err       error
	authErr   error
	requests  []bool
	shown     []mygo.NotificationOptions
	sounds    int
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

func (f *fakeNotifications) PlayCompletionSound() bool { f.sounds++; return true }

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
	status(3, "done")
	noNotificationPost(t, posted)
	status(3, "done")
	status(2, "blocked")
	status(4, "done")
	a.applyEvent(hc.Event{Seq: 5, Type: "turn", Terminal: term.Address, Data: json.RawMessage(`{"turn":3}`)})
	noNotificationPost(t, posted)
	status(6, "working")
	status(7, "blocked")
	notificationPost(t, posted)
	status(8, "blocked")
	status(9, "error")
	a.applyEvent(hc.Event{Seq: 10, Type: "lost", Terminal: term.Address})
	a.applyEvent(hc.Event{Seq: 11, Type: "removed", Terminal: term.Address})
	a.applyEvent(hc.Event{Seq: 11, Type: "removed", Terminal: term.Address})
	noNotificationPost(t, posted)
	_, shown := fake.snapshot()
	if len(shown) != 1 || !strings.Contains(shown[0].Title, "需要你处理") {
		t.Fatalf("worker transitions: %+v", shown)
	}
	for _, want := range []string{"build", "box/t7", "allow bash?"} {
		if !strings.Contains(shown[0].Body, want) {
			t.Fatalf("blocked notification lacks %q: %+v", want, shown[0])
		}
	}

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
	if len(shown) != 2 {
		t.Fatalf("snapshots notified or live event missed: %+v", shown)
	}
}

func TestNotificationCompletionSound(t *testing.T) {
	a, fake, posted := notificationHarness(t)
	c := a.active()
	c.meta.HostID = "remote-host"
	l := &remoteChatLink{app: a, state: remoteChatOnline}
	push := func(turn string, review bool) {
		t.Helper()
		chat := map[string]any{"id": c.meta.ID, "completed_turn_id": turn}
		if review {
			chat["reply_attention"] = remote.ChatReplyAttention{ItemID: "reply", Kind: core.ChatReplyReview, Summary: "已完成"}
		}
		data, err := json.Marshal(map[string]any{"chats": []any{chat}})
		if err != nil {
			t.Fatal(err)
		}
		l.handleEvent(l.gen, remote.Event{Name: "chats", Data: data})
	}
	a.windowActive = func() bool { return true }
	push("old", false)
	if fake.sounds != 0 {
		t.Fatal("played history")
	}
	push("one", false)
	push("one", false)
	if fake.sounds != 1 {
		t.Fatalf("foreground played %d times", fake.sounds)
	}
	a.windowActive = func() bool { return false }
	push("two", true)
	notificationPost(t, posted)
	_, shown := fake.snapshot()
	if fake.sounds != 2 || len(shown) != 1 || !shown[0].Silent {
		t.Fatalf("want one sound and silent review banner, got %d sounds and %+v", fake.sounds, shown)
	}
	l.hostChats = nil
	push("three", false)
	l.applyHostChats(nil)
	push("three", false)
	if fake.sounds != 2 {
		t.Fatal("played a snapshot after reconnect or reappearance")
	}
	a.cfg.MuteCompletionSound = true
	push("four", false)
	a.cfg.MuteCompletionSound = false
	push("four", false)
	if fake.sounds != 2 {
		t.Fatal("muted completion played or replayed after unmuting")
	}
	off := false
	a.cfg.Notifications = &off
	push("five", false)
	if fake.sounds != 3 {
		t.Fatal("sound depended on system notification permission")
	}
}

func TestNotificationRemoteAttentionSeedsAndAnnouncesLiveChanges(t *testing.T) {
	a, fake, posted := notificationHarness(t)
	c := a.active()
	c.meta.HostID = "remote-host"
	l := &remoteChatLink{app: a, state: remoteChatOnline}
	chat := remote.ChatSummary{ID: c.meta.ID, ReplyAttention: &remote.ChatReplyAttention{ItemID: "old", Kind: core.ChatReplyReview, Summary: "旧交付"}}
	l.applyHostChats([]remote.ChatSummary{chat})
	noNotificationPost(t, posted)

	chat.ReplyAttention = &remote.ChatReplyAttention{ItemID: "review", Kind: core.ChatReplyReview, Summary: "已修复登录，请重试。"}
	chat.Prompts = []remote.ChatPrompt{{ItemID: "prompt", Tool: "Bash"}}
	l.applyHostChats([]remote.ChatSummary{chat})
	notificationPost(t, posted)
	notificationPost(t, posted)
	l.applyHostChats([]remote.ChatSummary{chat})
	noNotificationPost(t, posted)
	_, shown := fake.snapshot()
	if fake.sounds != 1 {
		t.Fatalf("review played %d times", fake.sounds)
	}
	items := map[string]string{}
	for _, note := range shown {
		target, _ := parseNotificationTarget(note.ID)
		if target.Approval != "" {
			t.Fatalf("remote notification offered an unverified approval: %+v", shown)
		}
		items[target.Item] = note.Body
	}
	if len(items) != 2 || items["review"] != chat.ReplyAttention.Summary || !strings.Contains(items["prompt"], "权限请求") {
		t.Fatalf("unexpected remote notifications: %+v", shown)
	}
	chat.Prompts = nil
	l.applyHostChats([]remote.ChatSummary{chat})
	if len(a.notifications.prompts) != 0 {
		t.Fatal("settled remote approval remained active")
	}
}

func TestNotificationRemoteReconnectSeedsStoredAttentionWithoutReplaying(t *testing.T) {
	a, fake, posted := notificationHarness(t)
	c := a.active()
	c.meta.HostID = "remote-host"
	// Reconnect race: the link is already online with an empty (but non-nil)
	// summary cache, so the first full frame after reconnect has no previous
	// summary for any chat. Its stored attention must seed silently instead
	// of replaying every historical completion as a fresh notification.
	l := &remoteChatLink{app: a, state: remoteChatOnline, hostChats: map[string]remote.ChatSummary{}}
	chat := remote.ChatSummary{
		ID:              c.meta.ID,
		CompletedTurnID: "old-turn",
		ReplyAttention:  &remote.ChatReplyAttention{ItemID: "old", Kind: core.ChatReplyReview, Summary: "旧交付"},
		Prompts:         []remote.ChatPrompt{{ItemID: "prompt", Tool: "Bash"}},
	}
	l.applyHostChats([]remote.ChatSummary{chat})
	noNotificationPost(t, posted)
	if fake.sounds != 0 {
		t.Fatalf("replayed stored completion %d times", fake.sounds)
	}
	if _, shown := fake.snapshot(); len(shown) != 0 {
		t.Fatalf("replayed stored notifications: %+v", shown)
	}

	// A genuinely new reply after seeding still announces exactly once.
	chat.ReplyAttention = &remote.ChatReplyAttention{ItemID: "review", Kind: core.ChatReplyReview, Summary: "已修复登录，请重试。"}
	l.applyHostChats([]remote.ChatSummary{chat})
	notificationPost(t, posted)
	l.applyHostChats([]remote.ChatSummary{chat})
	noNotificationPost(t, posted)
	_, shown := fake.snapshot()
	if len(shown) != 1 || shown[0].Body != "已修复登录，请重试。" {
		t.Fatalf("live change after seeding: %+v", shown)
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
	a.testNotification()
	notificationPost(t, posted)
	requests, shown = fake.snapshot()
	if len(shown) != 1 || !requests[2] || shown[0].ID != "settings:notifications" || !a.notifications.tested {
		t.Fatalf("explicit foreground test: %v, %+v, %+v", requests, shown, a.notifications)
	}
	if label, tip, _ := a.notificationStatusText(); label != "Submitted" || !strings.Contains(tip, "Focus") {
		t.Fatalf("test falsely claims visible delivery: %q %q", label, tip)
	}
	a.openNotificationSettings()
	select {
	case <-fake.opened:
	case <-time.After(time.Second):
		t.Fatal("settings click was not forwarded")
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
