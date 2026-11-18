package app

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"jijm/internal/bot"
	"jijm/internal/hc"
)

// botEventFixture is one project with its bot chat, a bot-owned work chat and
// an ordinary user chat, plus a real bot runtime whose chat turn is a fake. Every
// UI callback runs inline so a trigger's completion is observable on a
// channel; nothing sleeps to make progress.
type botEventFixture struct {
	app      *App
	botChat  *chatState
	work     *chatState
	normal   *chatState
	rt       *BotRuntime
	gate     chan struct{} // nil = the Turn hook does not wait
	runStart chan struct{}
	started  chan string
	finished chan struct{}
}

func newBotEventFixture(t *testing.T) *botEventFixture {
	t.Helper()
	settingsFile(t)
	f := &botEventFixture{
		runStart: make(chan struct{}, 16),
		started:  make(chan string, 16),
		finished: make(chan struct{}, 16),
	}
	a := New("")
	a.runCtx = context.Background()
	a.windowActive = func() bool { return false }
	a.post = func(fn func()) {
		fn()
		f.finished <- struct{}{}
	}
	botChat := newChatState("PM", "p1")
	botChat.meta.Role = ChatRoleBot
	botChat.meta.BotID = "p1"
	botChat.meta.AutoTitle = false
	work := newChatState("Work", "p1")
	work.meta.Role = ChatRoleWork
	work.meta.BotID = "p1"
	work.meta.ParentChat = botChat.meta.ID
	normal := newChatState("Normal", "p1")
	a.projects = []Project{{
		ID: "p1", Name: "One", Path: t.TempDir(),
		Bot: &Bot{ProjectID: "p1", Name: "PM", MemoryScope: BotMemoryScopeProject,
			ProactiveLevel: BotProactiveQuiet},
	}}
	a.projectsLoaded = true
	a.chatsLoaded = true
	a.chats = []*chatState{botChat, work, normal}
	a.activeChatID = botChat.meta.ID
	f.app = a
	f.botChat = botChat
	f.work = work
	f.normal = normal

	root, err := BotRuntimeRoot("p1")
	if err != nil {
		t.Fatal(err)
	}
	rt, err := OpenBotRuntime(BotRuntimeConfig{
		ProjectID: "p1",
		BotID:     "p1",
		Root:      root,
		Turn: func(ctx context.Context, _ BotRunSnapshot, text string) (BotTurnResult, error) {
			f.runStart <- struct{}{}
			if f.gate != nil {
				select {
				case <-f.gate:
				case <-ctx.Done():
					return BotTurnResult{}, ctx.Err()
				}
			}
			f.started <- text
			return BotTurnResult{SessionID: "sess-bot"}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	f.rt = rt
	if existing, fresh := a.bots.put("p1", rt); !fresh {
		t.Fatalf("runtime already registered: %p", existing)
	}
	return f
}

// holdTicks marks a run as in flight so enqueues only record one pending
// trigger. It lets a test inspect the inbox before a run claims it.
func (f *botEventFixture) holdTicks() {
	f.app.bots.mu.Lock()
	defer f.app.bots.mu.Unlock()
	f.app.bots.triggers = map[string]*botTriggerState{"p1": {running: true}}
}

// releaseTicks clears the held slot without running anything.
func (f *botEventFixture) releaseTicks() {
	f.app.bots.mu.Lock()
	defer f.app.bots.mu.Unlock()
	f.app.bots.triggers = map[string]*botTriggerState{}
}

func (f *botEventFixture) triggerState() (running, pending bool) {
	f.app.bots.mu.Lock()
	defer f.app.bots.mu.Unlock()
	t := f.app.bots.triggers["p1"]
	if t == nil {
		return false, false
	}
	return t.running, t.pending
}

func botEventWaitTurn(t *testing.T, f *botEventFixture) string {
	t.Helper()
	select {
	case text := <-f.started:
		return text
	case <-time.After(2 * time.Second):
		t.Fatal("the bot run never sent its turn")
		return ""
	}
}

func botEventWaitFinished(t *testing.T, f *botEventFixture) {
	t.Helper()
	select {
	case <-f.finished:
	case <-time.After(2 * time.Second):
		t.Fatal("the bot trigger never finished")
	}
}

func botEventPending(t *testing.T, f *botEventFixture) []bot.Event {
	t.Helper()
	return f.rt.Engine().Inbox().Pending(100)
}

// TestParkWakeRoutesBotOwnedChatsToTheInbox checks the park_wake split: a bot
// work chat gets a deduped inbox event instead of an injected turn, while an
// ordinary chat keeps today's [event] turn.
func TestParkWakeRoutesBotOwnedChatsToTheInbox(t *testing.T) {
	f := newBotEventFixture(t)
	f.gate = make(chan struct{})
	workSession := newParkWakeSession()
	f.work.orch = workSession
	normalSession := newParkWakeSession()
	f.normal.orch = normalSession

	f.app.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{
		parkedTerminal("t7", "live", 3, parkLabels(f.work.meta.ID)),
		parkedTerminal("t8", "live", 4, parkLabels(f.normal.meta.ID)),
	}})
	f.app.applyEvent(hc.Event{Seq: 2, Type: "finished", Terminal: "t7"})

	// The run is blocked in StartSession, so the claimed batch is still
	// observable here.
	pending := botEventPending(t, f)
	if len(pending) != 1 {
		t.Fatalf("pending events = %+v, want one", pending)
	}
	ev := pending[0]
	if ev.Type != botEventChatState || ev.ChatID != f.work.meta.ID || ev.State != "finished" {
		t.Fatalf("event = %+v", ev)
	}
	wantKey := bot.DedupeKey(f.work.meta.ID, "t7#3", "finished")
	if ev.DedupeKey != wantKey {
		t.Fatalf("dedupe key = %q, want %q", ev.DedupeKey, wantKey)
	}
	if got := workSession.count(); got != 0 {
		t.Fatalf("the bot work chat got %d injected turns, want 0", got)
	}

	close(f.gate)
	botEventWaitTurn(t, f)
	botEventWaitFinished(t, f)

	// A normal chat is unchanged: one [event] turn, no inbox event.
	f.app.applyEvent(hc.Event{Seq: 3, Type: "finished", Terminal: "t8"})
	text := requireParkWake(t, normalSession)
	if !strings.HasPrefix(text, "[event]") {
		t.Fatalf("normal chat turn = %q, want the old [event] turn", text)
	}
	for _, event := range botEventPending(t, f) {
		if event.ChatID == f.normal.meta.ID {
			t.Fatalf("normal chat produced an inbox event: %+v", event)
		}
	}
}

// TestBotChatStateEventDedupesAndGroups checks the engine-facing contract of
// one enqueue call: the same chat/turn/state key is appended once, and a
// second state for the same chat is kept but grouped in one run.
func TestBotChatStateEventDedupesAndGroups(t *testing.T) {
	f := newBotEventFixture(t)
	f.holdTicks()
	c := f.work
	first, err := f.app.botChatStateEnqueue(c, "turn-1", "done", "", botChatStateDetail{})
	if err != nil || !first {
		t.Fatalf("first enqueue appended=%v err=%v", first, err)
	}
	second, err := f.app.botChatStateEnqueue(c, "turn-1", "done", "", botChatStateDetail{})
	if err != nil || second {
		t.Fatalf("duplicate enqueue appended=%v err=%v", second, err)
	}
	third, err := f.app.botChatStateEnqueue(c, "turn-1", "blocked", "", botChatStateDetail{})
	if err != nil || !third {
		t.Fatalf("second state enqueue appended=%v err=%v", third, err)
	}
	if pending := botEventPending(t, f); len(pending) != 2 {
		t.Fatalf("pending = %+v, want two events", pending)
	}

	// One trigger claims both events in one batch.
	f.releaseTicks()
	f.app.TickProjectBot(context.Background(), "p1")
	botEventWaitTurn(t, f)
	botEventWaitFinished(t, f)

	runs := f.rt.Engine().Runs().Latest()
	if len(runs) != 1 {
		t.Fatalf("runs = %+v, want one batch", runs)
	}
	if len(runs[0].EventIDs) != 2 {
		t.Fatalf("batch event ids = %v, want both events", runs[0].EventIDs)
	}
}

// TestBotChatStateEventsRequireWatchOrOwnership: only a watched chat or a work
// chat the bot owns becomes an event source. An ordinary unregistered chat
// stays silent.
func TestBotChatStateEventsRequireWatchOrOwnership(t *testing.T) {
	f := newBotEventFixture(t)
	f.holdTicks()
	root, err := BotRuntimeRoot("p1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := registerBotWatch(root, "p1", "p1", f.normal.meta.ID, time.Now(), BotWatchLimit); err != nil {
		t.Fatal(err)
	}
	other := newChatState("Other", "p1")
	f.app.chats = append(f.app.chats, other)

	if appended, err := f.app.botChatStateEnqueue(f.normal, "turn-1", "done", "", botChatStateDetail{}); err != nil || !appended {
		t.Fatalf("watched chat enqueue appended=%v err=%v", appended, err)
	}
	if appended, err := f.app.botChatStateEnqueue(other, "turn-1", "done", "", botChatStateDetail{}); err != nil || appended {
		t.Fatalf("unwatched chat enqueue appended=%v err=%v", appended, err)
	}

	pending := botEventPending(t, f)
	if len(pending) != 1 || pending[0].ChatID != f.normal.meta.ID {
		t.Fatalf("pending = %+v, want only the watched chat", pending)
	}
}

// TestBotOwnActionsDoNotWakeTheSameBot checks source attribution for a chat
// the bot only watches, not one it created: an event whose source bot is the
// chat's owner is dropped, and consuming the marker at turn end lets the next,
// user-started turn through. A chat_new child is the exception covered by
// TestBotChildChatCompletionReachesParentWithFullWatches.
func TestBotOwnActionsDoNotWakeTheSameBot(t *testing.T) {
	f := newBotEventFixture(t)
	f.holdTicks()
	c := f.normal
	root, err := BotRuntimeRoot("p1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := registerBotWatch(root, "p1", "p1", c.meta.ID, time.Now(), BotWatchLimit); err != nil {
		t.Fatal(err)
	}
	if f.app.notifications.turns == nil {
		f.app.notifications.turns = make(map[string]notificationTurn)
	}
	f.app.notifications.turns[c.meta.ID] = notificationTurn{resultID: "result-bot-turn"}

	f.app.markBotTurnSource(c.meta.ID, "p1")
	if appended, err := f.app.botChatStateEnqueue(c, "result-bot-turn", "done", f.app.peekBotTurnSource(c.meta.ID), botChatStateDetail{}); err != nil || appended {
		t.Fatalf("bot-originated enqueue appended=%v err=%v", appended, err)
	}
	f.app.botChatTurnEnd(c, false)
	if pending := botEventPending(t, f); len(pending) != 0 {
		t.Fatalf("the bot's own turn end woke it: %+v", pending)
	}

	f.app.notifications.turns[c.meta.ID] = notificationTurn{resultID: "result-user-turn"}
	f.app.botChatTurnEnd(c, false)
	pending := botEventPending(t, f)
	if len(pending) != 1 || pending[0].TurnID != "result-user-turn" || pending[0].State != "done" {
		t.Fatalf("user turn event = %+v", pending)
	}
}

// TestBotOutboxQuietPolicyRouting checks the delivery split: every outbound
// message is appended to the bot chat, but under quiet only waiting and anomaly
// notify; done stays board-only.
func TestBotOutboxQuietPolicyRouting(t *testing.T) {
	root := t.TempDir()
	out, err := bot.OpenOutbox(root, bot.SystemClock(), bot.DefaultRatePolicy())
	if err != nil {
		t.Fatal(err)
	}
	var appended, notified []bot.Outbound
	refreshed := 0
	delivery := botOutboxDelivery{
		appendMessage: func(msg bot.Outbound) { appended = append(appended, msg) },
		notify:        func(msg bot.Outbound) { notified = append(notified, msg) },
		refreshBoard:  func() { refreshed++ },
	}
	for _, msg := range []bot.Outbound{
		{ChatID: "c1", Class: bot.ClassWaiting, Text: "需要你批准计划"},
		{ChatID: "c2", Class: bot.ClassDone, Text: "工作已完成"},
		{ChatID: "c3", Class: bot.ClassAnomaly, Text: "worker 崩了"},
	} {
		if _, err := out.Enqueue(msg); err != nil {
			t.Fatal(err)
		}
	}
	result, err := out.Dispatch(context.Background(), delivery.sender(), delivery.boardSink(), bot.ProactiveQuiet)
	if err != nil {
		t.Fatal(err)
	}
	if len(appended) != 3 {
		t.Fatalf("appended %d messages, want all three", len(appended))
	}
	if len(notified) != 2 {
		t.Fatalf("notified %d messages, want waiting and anomaly", len(notified))
	}
	if notified[0].Class != bot.ClassWaiting || notified[1].Class != bot.ClassAnomaly {
		t.Fatalf("notified classes = %v", []bot.MessageClass{notified[0].Class, notified[1].Class})
	}
	if refreshed != 1 {
		t.Fatalf("board refreshes = %d, want one for done", refreshed)
	}
	for _, delivery := range result.Delivered {
		if delivery.BoardOnly != (delivery.Message.Class == bot.ClassDone) {
			t.Fatalf("delivery = %+v", delivery)
		}
	}
}

// TestBotOutboundAppendsToTheBotChat checks the message end of delivery: the
// outbox text becomes an assistant row on the bot chat.
func TestBotOutboundAppendsToTheBotChat(t *testing.T) {
	f := newBotEventFixture(t)
	f.app.appendBotOutbound(bot.Outbound{
		ChatID: f.botChat.meta.ID, Class: bot.ClassDone, Text: "我把它放到 Work chat 了",
	})
	var found bool
	for _, item := range f.botChat.items {
		if item.Kind == ChatAssistant && item.Text == "我把它放到 Work chat 了" {
			found = true
		}
	}
	if !found {
		t.Fatalf("bot chat items = %+v", f.botChat.items)
	}
}

// TestBotTriggerRunsOncePerBatch: several events enqueued before one trigger
// produce exactly one run whose record names both events.
func TestBotTriggerRunsOncePerBatch(t *testing.T) {
	f := newBotEventFixture(t)
	f.holdTicks()
	if _, err := f.app.botChatStateEnqueue(f.work, "turn-a", "done", "", botChatStateDetail{}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.app.botChatStateEnqueue(f.work, "turn-b", "done", "", botChatStateDetail{}); err != nil {
		t.Fatal(err)
	}
	f.releaseTicks()
	f.app.TickProjectBot(context.Background(), "p1")

	botEventWaitTurn(t, f)
	botEventWaitFinished(t, f)

	runs := f.rt.Engine().Runs().Latest()
	if len(runs) != 1 {
		t.Fatalf("runs = %d, want one run for the batch", len(runs))
	}
	if len(runs[0].EventIDs) != 2 {
		t.Fatalf("run events = %v, want both", runs[0].EventIDs)
	}
}

// TestBotTriggerCoalescesEventsDuringARun: an event that arrives while a run is
// in flight causes one follow-up run, even if the source calls the trigger more
// than once.
func TestBotTriggerCoalescesEventsDuringARun(t *testing.T) {
	f := newBotEventFixture(t)
	f.gate = make(chan struct{})
	if _, err := f.app.botChatStateEnqueue(f.work, "turn-a", "done", "", botChatStateDetail{}); err != nil {
		t.Fatal(err)
	}
	<-f.runStart // the first run claimed its batch and is waiting in the Turn hook

	if _, err := f.app.botChatStateEnqueue(f.work, "turn-b", "done", "", botChatStateDetail{}); err != nil {
		t.Fatal(err)
	}
	f.app.TickProjectBot(context.Background(), "p1")
	f.app.TickProjectBot(context.Background(), "p1")
	if running, pending := f.triggerState(); !running || !pending {
		t.Fatalf("trigger state running=%v pending=%v, want one pending tick", running, pending)
	}

	close(f.gate)
	botEventWaitTurn(t, f)
	botEventWaitFinished(t, f)

	<-f.runStart // the coalesced follow-up run
	botEventWaitTurn(t, f)
	botEventWaitFinished(t, f)

	runs := f.rt.Engine().Runs().Latest()
	if len(runs) != 2 {
		t.Fatalf("runs = %d, want two batches", len(runs))
	}
	if running, pending := f.triggerState(); running || pending {
		t.Fatalf("trigger state after the last run running=%v pending=%v", running, pending)
	}
	select {
	case <-f.runStart:
		t.Fatal("a third run started; the triggers did not coalesce")
	default:
	}
}

// TestBotTimerHookTriggersDueFollowUp: the existing 30s reconcile pass is the
// timer hook, so a due follow-up becomes one inbox event and one run without a
// bot-specific polling loop.
func TestBotTimerHookTriggersDueFollowUp(t *testing.T) {
	f := newBotEventFixture(t)
	if _, err := f.rt.Engine().ScheduleFollowUp(f.work.meta.ID, time.Now().Add(-time.Minute), nil); err != nil {
		t.Fatal(err)
	}
	f.app.tickDueProjectBots(context.Background())

	botEventWaitTurn(t, f)
	botEventWaitFinished(t, f)

	runs := f.rt.Engine().Runs().Latest()
	if len(runs) != 1 {
		t.Fatalf("runs = %d, want one run for the due timer", len(runs))
	}
	if pending := botEventPending(t, f); len(pending) != 0 {
		t.Fatalf("pending after the due timer run = %+v", pending)
	}
}

// --- multi-bot routing -----------------------------------------------------

// botEventMultiFixture is one project with two bots, a bot chat for each, a
// work chat owned by each and one person's chat. Both runtimes are real, with
// a fake turn that records which bot ran.
type botEventMultiFixture struct {
	app         *App
	primaryChat *chatState
	secondChat  *chatState
	secondWork  *chatState
	primaryWork *chatState
	normal      *chatState
	primaryRT   *BotRuntime
	secondRT    *BotRuntime
	primaryTurn chan string
	secondTurn  chan string
	finished    chan struct{}
	secondID    string
}

func newBotEventMultiFixture(t *testing.T) *botEventMultiFixture {
	t.Helper()
	settingsFile(t)
	f := &botEventMultiFixture{
		primaryTurn: make(chan string, 16),
		secondTurn:  make(chan string, 16),
		finished:    make(chan struct{}, 32),
		secondID:    "b2b2b2b2",
	}
	a := New("")
	a.runCtx = context.Background()
	a.windowActive = func() bool { return false }
	a.post = func(fn func()) {
		fn()
		f.finished <- struct{}{}
	}
	primaryChat := newChatState("PM", "p1")
	primaryChat.meta.Role = ChatRoleBot
	primaryChat.meta.BotID = "p1"
	secondChat := newChatState("Bot 2", "p1")
	secondChat.meta.Role = ChatRoleBot
	secondChat.meta.BotID = f.secondID
	secondWork := newChatState("B2 work", "p1")
	secondWork.meta.Role = ChatRoleWork
	secondWork.meta.BotID = f.secondID
	secondWork.meta.ParentChat = secondChat.meta.ID
	primaryWork := newChatState("PM work", "p1")
	primaryWork.meta.Role = ChatRoleWork
	primaryWork.meta.BotID = "p1"
	primaryWork.meta.ParentChat = primaryChat.meta.ID
	normal := newChatState("Normal", "p1")

	a.projects = []Project{{
		ID: "p1", Name: "One", Path: t.TempDir(),
		Bots: []Bot{
			{ID: "p1", ProjectID: "p1", Name: "PM", MemoryScope: BotMemoryScopeProject,
				ProactiveLevel: BotProactiveQuiet},
			{ID: f.secondID, ProjectID: "p1", Name: "Bot 2", MemoryScope: BotMemoryScopeProject,
				ProactiveLevel: BotProactiveQuiet},
		},
	}}
	a.projectsLoaded = true
	a.chatsLoaded = true
	a.chats = []*chatState{primaryChat, secondChat, secondWork, primaryWork, normal}
	a.activeChatID = primaryChat.meta.ID
	f.app = a
	f.primaryChat, f.secondChat, f.secondWork = primaryChat, secondChat, secondWork
	f.primaryWork, f.normal = primaryWork, normal

	open := func(projectID, botID string, turns chan string) *BotRuntime {
		root, err := BotRuntimeRootFor(projectID, botID)
		if err != nil {
			t.Fatal(err)
		}
		rt, err := OpenBotRuntime(BotRuntimeConfig{
			ProjectID: projectID,
			BotID:     botID,
			Root:      root,
			Turn: func(context.Context, BotRunSnapshot, string) (BotTurnResult, error) {
				turns <- botID
				return BotTurnResult{SessionID: "sess-" + botID}, nil
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if existing, fresh := a.bots.put(botID, rt); !fresh {
			t.Fatalf("runtime already registered: %p", existing)
		}
		return rt
	}
	f.primaryRT = open("p1", "p1", f.primaryTurn)
	f.secondRT = open("p1", f.secondID, f.secondTurn)
	return f
}

// hold makes both bots look busy so an enqueue only records a pending tick and
// the inbox can be inspected before any run claims it.
func (f *botEventMultiFixture) hold() {
	f.app.bots.mu.Lock()
	defer f.app.bots.mu.Unlock()
	f.app.bots.triggers = map[string]*botTriggerState{
		"p1":       {running: true, projectID: "p1"},
		f.secondID: {running: true, projectID: "p1"},
	}
}

func (f *botEventMultiFixture) triggerPending(botID string) (running, pending bool) {
	f.app.bots.mu.Lock()
	defer f.app.bots.mu.Unlock()
	t := f.app.bots.triggers[botID]
	if t == nil {
		return false, false
	}
	return t.running, t.pending
}

func botEventInbox(t *testing.T, rt *BotRuntime) []bot.Event {
	t.Helper()
	return rt.Engine().Inbox().Pending(100)
}

func botEventDecodePayload(t *testing.T, ev bot.Event) botChatStatePayload {
	t.Helper()
	var payload botChatStatePayload
	if err := json.Unmarshal(ev.Payload, &payload); err != nil {
		t.Fatal(err)
	}
	return payload
}

// TestWorkChatEventReachesOnlyItsBot checks the core routing rule: a work chat
// owned by the second bot enqueues into the second bot's runtime only, names
// the bot in its payload, and ticks only that bot.
func TestWorkChatEventReachesOnlyItsBot(t *testing.T) {
	f := newBotEventMultiFixture(t)
	f.hold()

	appended, err := f.app.botChatStateEnqueue(f.secondWork, "turn-1", "done", "", botChatStateDetail{})
	if err != nil || !appended {
		t.Fatalf("enqueue appended=%v err=%v", appended, err)
	}
	secondPending := botEventInbox(t, f.secondRT)
	if len(secondPending) != 1 {
		t.Fatalf("second bot inbox = %+v, want one event", secondPending)
	}
	if primaryPending := botEventInbox(t, f.primaryRT); len(primaryPending) != 0 {
		t.Fatalf("primary bot inbox = %+v, want no event", primaryPending)
	}
	payload := botEventDecodePayload(t, secondPending[0])
	if payload.BotID != f.secondID || payload.ProjectID != "p1" ||
		payload.ChatID != f.secondWork.meta.ID || payload.SourceBotID != "" {
		t.Fatalf("payload = %+v", payload)
	}
	if _, pending := f.triggerPending(f.secondID); !pending {
		t.Fatal("the second bot's trigger was not requested")
	}
	if _, pending := f.triggerPending("p1"); pending {
		t.Fatal("the primary bot's trigger was requested")
	}

	// Ticking one bot runs that bot's runtime only.
	f.app.bots.mu.Lock()
	f.app.bots.triggers = map[string]*botTriggerState{}
	f.app.bots.mu.Unlock()
	f.app.TickBot(context.Background(), "p1", f.secondID)
	select {
	case got := <-f.secondTurn:
		if got != f.secondID {
			t.Fatalf("the run named bot %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the second bot never ran its turn")
	}
	select {
	case <-f.finished:
	case <-time.After(2 * time.Second):
		t.Fatal("the second bot's trigger never finished")
	}
	select {
	case got := <-f.primaryTurn:
		t.Fatalf("the primary bot ran a turn for a foreign event: %q", got)
	default:
	}
	if runs := f.primaryRT.Engine().Runs().Latest(); len(runs) != 0 {
		t.Fatalf("primary runs = %+v, want none", runs)
	}
	if runs := f.secondRT.Engine().Runs().Latest(); len(runs) != 1 {
		t.Fatalf("second runs = %+v, want one", runs)
	}
}

// TestDeletedBotEventsAreDropped checks the dangling-reference rule: a work
// chat whose BotID has no live record neither opens a runtime nor enqueues.
func TestDeletedBotEventsAreDropped(t *testing.T) {
	f := newBotEventMultiFixture(t)
	f.hold()
	f.secondWork.meta.BotID = "deadbeef"

	if _, _, ok := f.app.botChatStateOwner(f.secondWork); ok {
		t.Fatal("a deleted bot still owned its old work chat")
	}
	appended, err := f.app.botChatStateEnqueue(f.secondWork, "turn-1", "done", "", botChatStateDetail{})
	if err != nil || appended {
		t.Fatalf("enqueue for a deleted bot appended=%v err=%v", appended, err)
	}
	if _, ok := f.app.bots.get("deadbeef"); ok {
		t.Fatal("a runtime was opened for a deleted bot")
	}
	if pending := botEventInbox(t, f.secondRT); len(pending) != 0 {
		t.Fatalf("second bot inbox = %+v", pending)
	}
	if pending := botEventInbox(t, f.primaryRT); len(pending) != 0 {
		t.Fatalf("primary bot inbox = %+v", pending)
	}
	if _, pending := f.triggerPending("deadbeef"); pending {
		t.Fatal("a deleted bot was triggered")
	}
}

// TestDeletedBotWatchIsDropped checks the watch half of the same rule: a watch
// entry whose bot record is gone is ignored, not routed to the project.
func TestDeletedBotWatchIsDropped(t *testing.T) {
	f := newBotEventMultiFixture(t)
	f.hold()
	root, err := BotRuntimeRoot("p1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := registerBotWatch(root, "p1", "deadbeef", f.normal.meta.ID, time.Now(), BotWatchLimit); err != nil {
		t.Fatal(err)
	}
	appended, err := f.app.botChatStateEnqueue(f.normal, "turn-1", "done", "", botChatStateDetail{})
	if err != nil || appended {
		t.Fatalf("enqueue for a deleted watcher appended=%v err=%v", appended, err)
	}
	if pending := botEventInbox(t, f.primaryRT); len(pending) != 0 {
		t.Fatalf("primary inbox = %+v", pending)
	}
}

// TestTwoBotsWatchOneChatEachReceiveTheirOwnEvent checks the shared registry:
// both watchers get their own inbox entry, and a bot's own turn only suppresses
// that bot, not the other watcher.
func TestTwoBotsWatchOneChatEachReceiveTheirOwnEvent(t *testing.T) {
	f := newBotEventMultiFixture(t)
	f.hold()
	root, err := BotRuntimeRoot("p1")
	if err != nil {
		t.Fatal(err)
	}
	primaryWatch, err := registerBotWatch(root, "p1", "p1", f.normal.meta.ID, time.Now(), BotWatchLimit)
	if err != nil || !primaryWatch.Added {
		t.Fatalf("primary watch = %+v err=%v", primaryWatch, err)
	}
	secondWatch, err := registerBotWatch(root, "p1", f.secondID, f.normal.meta.ID, time.Now(), BotWatchLimit)
	if err != nil || !secondWatch.Added {
		t.Fatalf("second watch = %+v err=%v, want its own entry", secondWatch, err)
	}

	if appended, err := f.app.botChatStateEnqueue(f.normal, "turn-1", "done", "", botChatStateDetail{}); err != nil || !appended {
		t.Fatalf("enqueue appended=%v err=%v", appended, err)
	}
	primaryPending := botEventInbox(t, f.primaryRT)
	secondPending := botEventInbox(t, f.secondRT)
	if len(primaryPending) != 1 || len(secondPending) != 1 {
		t.Fatalf("inboxes primary=%+v second=%+v, want one each", primaryPending, secondPending)
	}
	if got := botEventDecodePayload(t, primaryPending[0]).BotID; got != "p1" {
		t.Fatalf("primary payload bot = %q", got)
	}
	if got := botEventDecodePayload(t, secondPending[0]).BotID; got != f.secondID {
		t.Fatalf("second payload bot = %q", got)
	}

	// The second bot started the next turn: its own echo is suppressed, the
	// primary watcher still gets the completion.
	f.app.markBotTurnSource(f.normal.meta.ID, f.secondID)
	if appended, err := f.app.botChatStateEnqueue(f.normal, "turn-2", "done",
		f.secondID, botChatStateDetail{}); err != nil || !appended {
		t.Fatalf("self-turn enqueue appended=%v err=%v", appended, err)
	}
	if got := botEventInbox(t, f.primaryRT); len(got) != 2 {
		t.Fatalf("primary inbox after the second bot's turn = %+v, want both events", got)
	}
	if got := botEventInbox(t, f.secondRT); len(got) != 1 {
		t.Fatalf("second inbox after its own turn = %+v, want the echo suppressed", got)
	}
}

// TestSecondBotRuntimeIsIndependent checks the runtime store key: two bots of
// one project have two runtimes, two roots and two inboxes.
func TestSecondBotRuntimeIsIndependent(t *testing.T) {
	f := newBotEventMultiFixture(t)
	if f.primaryRT == f.secondRT {
		t.Fatal("both bots share one runtime")
	}
	if f.primaryRT.Root() == f.secondRT.Root() {
		t.Fatalf("both bots share the root %q", f.primaryRT.Root())
	}
	if got := f.app.bots.byBot[f.secondID]; got != f.secondRT {
		t.Fatalf("the store is not keyed by bot id: %+v", got)
	}
}
