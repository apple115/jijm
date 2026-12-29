package hostcore

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jijm/internal/bot"
	"jijm/internal/core"
	"jijm/internal/localstore"
)

func openBotRuntimeTestDocs(t *testing.T) *localstore.Service {
	t.Helper()
	t.Setenv("JIJM_SETTINGS", filepath.Join(t.TempDir(), "settings.json"))
	docs, err := localstore.OpenService(t.TempDir())
	if err != nil {
		t.Fatalf("OpenService: %v", err)
	}
	t.Cleanup(func() { _ = docs.Close() })
	return docs
}

func addBotRuntimeTestProject(t *testing.T, docs *localstore.Service) core.Project {
	t.Helper()
	project := core.Project{ID: "p1", Name: "Project", Path: t.TempDir(), Created: time.Now().Unix(), Bots: []core.Bot{core.DefaultBot("p1", time.Now())}}
	if err := docs.UpsertProject(project); err != nil {
		t.Fatalf("UpsertProject: %v", err)
	}
	return project
}

func botRuntimeTestRun(t *testing.T, rt *BotRuntime) (*core.BotRuntime, core.Chat, core.BotRunSnapshot) {
	t.Helper()
	engine, err := rt.runtimeFor("p1", "p1")
	if err != nil {
		t.Fatalf("runtimeFor: %v", err)
	}
	chat, ok := rt.findBotChat("p1", "p1")
	if !ok {
		t.Fatal("bot chat was not created")
	}
	snap, err := rt.snapshot("p1", "p1")
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	return engine, chat, snap
}

func waitBotRuntimeTest(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
}

func TestBotRuntimeFailedTurnKeepsInboxPending(t *testing.T) {
	docs := openBotRuntimeTestDocs(t)
	addBotRuntimeTestProject(t, docs)
	fail := true
	turns := 0
	rt := NewBotRuntime(BotRuntimeConfig{
		Docs: docs,
		Turn: func(_ context.Context, snap core.BotRunSnapshot, text string) (core.BotTurnResult, error) {
			turns++
			if text == "" {
				t.Error("turn text is empty")
			}
			if fail {
				return core.BotTurnResult{SessionID: snap.BotChat.SessionID}, errors.New("sidecar rejected the turn")
			}
			return core.BotTurnResult{Reply: "ok", SessionID: snap.BotChat.SessionID}, nil
		},
	})
	if err := rt.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(rt.Stop)
	engine, chat, snap := botRuntimeTestRun(t, rt)
	if _, appended, err := engine.Enqueue(bot.Event{
		Type: "test", ChatID: chat.ID, TurnID: "turn-1", State: "done", DedupeKey: "turn-1:done",
	}); err != nil || !appended {
		t.Fatalf("Enqueue: appended=%v err=%v", appended, err)
	}
	result, err := engine.Tick(context.Background(), snap)
	if err != nil {
		t.Fatalf("Tick failed turn: %v", err)
	}
	if result.RunError == "" {
		t.Fatalf("Tick result = %+v, want a run error", result)
	}
	if pending := engine.Engine().Inbox().Pending(10); len(pending) != 1 {
		t.Fatalf("pending after failed turn = %d, want 1", len(pending))
	}
	fail = false
	if _, err := engine.Tick(context.Background(), snap); err != nil {
		t.Fatalf("Tick successful turn: %v", err)
	}
	if pending := engine.Engine().Inbox().Pending(10); len(pending) != 0 {
		t.Fatalf("pending after successful turn = %d, want 0", len(pending))
	}
	if turns != 2 {
		t.Fatalf("turns = %d, want 2", turns)
	}
}

func TestBotRuntimeInterruptedTurnKeepsInboxPending(t *testing.T) {
	docs := openBotRuntimeTestDocs(t)
	addBotRuntimeTestProject(t, docs)
	started := make(chan struct{})
	rt := NewBotRuntime(BotRuntimeConfig{
		Docs: docs,
		Turn: func(ctx context.Context, snap core.BotRunSnapshot, _ string) (core.BotTurnResult, error) {
			close(started)
			<-ctx.Done()
			return core.BotTurnResult{SessionID: snap.BotChat.SessionID}, ctx.Err()
		},
	})
	if err := rt.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(rt.Stop)
	engine, chat, snap := botRuntimeTestRun(t, rt)
	if _, appended, err := engine.Enqueue(bot.Event{
		Type: "test", ChatID: chat.ID, TurnID: "turn-1", State: "done", DedupeKey: "turn-1:done",
	}); err != nil || !appended {
		t.Fatalf("Enqueue: appended=%v err=%v", appended, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	type outcome struct {
		result bot.TickResult
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		result, err := engine.Tick(ctx, snap)
		done <- outcome{result: result, err: err}
	}()
	waitBotRuntimeTest(t, started, "interrupted turn to start")
	cancel()
	select {
	case out := <-done:
		if out.err != nil {
			t.Fatalf("Tick interrupted turn: %v", out.err)
		}
		if out.result.RunError == "" {
			t.Fatalf("Tick result = %+v, want a run error", out.result)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for interrupted turn")
	}
	if pending := engine.Engine().Inbox().Pending(10); len(pending) != 1 {
		t.Fatalf("pending after interrupted turn = %d, want 1", len(pending))
	}
}

func TestBotRuntimeStopWaitsForRunningWriter(t *testing.T) {
	docs := openBotRuntimeTestDocs(t)
	addBotRuntimeTestProject(t, docs)
	entered := make(chan struct{})
	finished := make(chan struct{})
	var writeErr error
	rt := NewBotRuntime(BotRuntimeConfig{
		Docs: docs,
		Turn: func(ctx context.Context, snap core.BotRunSnapshot, _ string) (core.BotTurnResult, error) {
			close(entered)
			<-ctx.Done()
			_, writeErr = docs.AppendChatItem(snap.BotChat.ID, core.ChatItem{
				Kind: core.ChatAssistant, Text: "writer after cancel", Time: time.Now(),
			})
			close(finished)
			return core.BotTurnResult{SessionID: snap.BotChat.SessionID}, ctx.Err()
		},
	})
	if err := rt.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	engine, chat, _ := botRuntimeTestRun(t, rt)
	if _, appended, err := engine.Enqueue(bot.Event{
		Type: "test", ChatID: chat.ID, TurnID: "turn-1", State: "done", DedupeKey: "turn-1:done",
	}); err != nil || !appended {
		t.Fatalf("Enqueue: appended=%v err=%v", appended, err)
	}
	rt.trigger("p1", "p1")
	waitBotRuntimeTest(t, entered, "turn to start")
	stopped := make(chan struct{})
	go func() {
		rt.Stop()
		close(stopped)
	}()
	select {
	case <-stopped:
		t.Fatal("Stop returned while the turn writer was still running")
	case <-finished:
	}
	waitBotRuntimeTest(t, stopped, "Stop to wait for the turn writer")
	if writeErr != nil {
		t.Fatalf("writer append: %v", writeErr)
	}
	items, err := docs.LoadChatItems(chat.ID)
	if err != nil {
		t.Fatalf("LoadChatItems: %v", err)
	}
	found := false
	for _, item := range items {
		if item.Text == "writer after cancel" {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("Stop returned before the canceled turn wrote its row")
	}
}

func TestBotRuntimeChatTurnEndedDelegatesChildAndDeduplicates(t *testing.T) {
	docs := openBotRuntimeTestDocs(t)
	addBotRuntimeTestProject(t, docs)
	rt := NewBotRuntime(BotRuntimeConfig{
		Docs: docs,
		Turn: func(ctx context.Context, snap core.BotRunSnapshot, _ string) (core.BotTurnResult, error) {
			<-ctx.Done()
			return core.BotTurnResult{SessionID: snap.BotChat.SessionID}, ctx.Err()
		},
	})
	if err := rt.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(rt.Stop)
	engine, botChat, _ := botRuntimeTestRun(t, rt)
	child := core.Chat{
		ID: "11111111", Title: "delegated", ProjectID: "p1",
		Role: core.ChatRoleWork, BotID: "p1", ParentChat: botChat.ID,
	}
	rt.ChatTurnEnded(child, "turn-1", "done", "p1", "all checks green")
	pending := engine.Engine().Inbox().Pending(10)
	if len(pending) != 1 {
		t.Fatalf("delegated child pending = %d, want 1", len(pending))
	}
	var payload botRuntimeEventPayload
	if err := json.Unmarshal(pending[0].Payload, &payload); err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	if payload.SourceBotID != "p1" || payload.ChatID != child.ID || payload.State != "done" {
		t.Fatalf("delegated payload = %+v", payload)
	}
	rt.ChatTurnEnded(child, "turn-1", "done", "p1", "all checks green")
	if pending := engine.Engine().Inbox().Pending(10); len(pending) != 1 {
		t.Fatalf("duplicate delegated pending = %d, want 1", len(pending))
	}
}

func TestBotRuntimeChatTurnEndedSuppressesWatchedSourceButRoutesOtherBot(t *testing.T) {
	docs := openBotRuntimeTestDocs(t)
	project := core.Project{
		ID: "p1", Name: "Project", Path: t.TempDir(), Created: time.Now().Unix(),
		Bots: []core.Bot{
			{ID: "p1", ProjectID: "p1", Name: "Primary"},
			{ID: "abcdef12", ProjectID: "p1", Name: "Second"},
		},
	}
	if err := docs.UpsertProject(project); err != nil {
		t.Fatalf("UpsertProject: %v", err)
	}
	rt := NewBotRuntime(BotRuntimeConfig{Docs: docs})
	if err := rt.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(rt.Stop)
	chatID := "22222222"
	for _, botID := range []string{"p1", "abcdef12"} {
		root, err := core.BotRuntimeRootFor("p1", botID)
		if err != nil {
			t.Fatalf("BotRuntimeRootFor(%s): %v", botID, err)
		}
		if _, err := core.RegisterBotWatch(root, "p1", botID, chatID, time.Now(), core.BotWatchLimit); err != nil {
			t.Fatalf("RegisterBotWatch(%s): %v", botID, err)
		}
	}
	watched := core.Chat{ID: chatID, Title: "watched", ProjectID: "p1", Role: core.ChatRoleWork}
	rt.ChatTurnEnded(watched, "turn-1", "done", "p1", "")
	primary, err := rt.runtimeFor("p1", "p1")
	if err != nil {
		t.Fatalf("runtimeFor primary: %v", err)
	}
	if pending := primary.Engine().Inbox().Pending(10); len(pending) != 0 {
		t.Fatalf("source bot pending on watched non-child = %d, want 0", len(pending))
	}
	second, err := rt.runtimeFor("p1", "abcdef12")
	if err != nil {
		t.Fatalf("runtimeFor second: %v", err)
	}
	if pending := second.Engine().Inbox().Pending(10); len(pending) != 1 {
		t.Fatalf("other watcher pending = %d, want 1", len(pending))
	}
}

func TestBotRuntimeDefersNonUrgentTurnWhenUserActiveButWakesOnWaiting(t *testing.T) {
	docs := openBotRuntimeTestDocs(t)
	addBotRuntimeTestProject(t, docs)
	triggered := make(chan string, 4)
	rt := NewBotRuntime(BotRuntimeConfig{
		Docs: docs,
		Turn: func(_ context.Context, _ core.BotRunSnapshot, text string) (core.BotTurnResult, error) {
			triggered <- text
			return core.BotTurnResult{Silence: "nothing_to_add"}, nil
		},
	})
	if err := rt.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(rt.Stop)

	botChat, ok := rt.findBotChat("p1", "p1")
	if !ok {
		t.Fatal("missing bot chat")
	}
	if _, err := docs.AppendChatItem(botChat.ID, core.ChatItem{
		Kind: core.ChatUser, Text: "我们正在聊架构", Time: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}

	child := core.Chat{
		ID: "33333333", Title: "后台任务", ProjectID: "p1",
		Role: core.ChatRoleWork, BotID: "p1", ParentChat: botChat.ID,
	}
	rt.ChatTurnEnded(child, "turn-done", "done", "p1", "构建已通过")
	select {
	case got := <-triggered:
		t.Fatalf("non-urgent done event interrupted active user immediately: %s", got)
	case <-time.After(120 * time.Millisecond):
	}
	if !rt.isQuietDeferred("p1", "p1", time.Now()) {
		t.Fatal("expected bot runtime to be quiet-deferred while user is active")
	}

	// Urgent waiting event must wake immediately despite active user.
	rt.ChatWaiting(child, "perm-1", "permission", "Bash: rm -rf tmp")
	select {
	case got := <-triggered:
		if !strings.Contains(got, "waiting") || !strings.Contains(got, "Bash: rm -rf tmp") {
			t.Fatalf("urgent waiting wakeup missing details:\n%s", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("urgent waiting event did not wake bot immediately")
	}
}

func TestBotRuntimeDocumentsChangedSkipsLocalTurnsButKeepsRemoteObservation(t *testing.T) {
	docs := openBotRuntimeTestDocs(t)
	addBotRuntimeTestProject(t, docs)
	rt := NewBotRuntime(BotRuntimeConfig{
		Docs: docs,
		Turn: func(ctx context.Context, snap core.BotRunSnapshot, _ string) (core.BotTurnResult, error) {
			<-ctx.Done()
			return core.BotTurnResult{SessionID: snap.BotChat.SessionID}, ctx.Err()
		},
	})
	if err := rt.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(rt.Stop)
	engine, _, _ := botRuntimeTestRun(t, rt)
	localChat := core.Chat{
		ID: "11111111", Title: "local", ProjectID: "p1",
		Role: core.ChatRoleWork, BotID: "p1",
	}
	if err := docs.CreateChatRow(localChat); err != nil {
		t.Fatalf("CreateChatRow local: %v", err)
	}
	if _, err := docs.AppendChatItem(localChat.ID, core.ChatItem{
		Kind: core.ChatAssistant, Text: "local turn finished", Time: time.Now(),
	}); err != nil {
		t.Fatalf("AppendChatItem local: %v", err)
	}
	rt.DocumentsChanged("chat-" + localChat.ID)
	if pending := engine.Engine().Inbox().Pending(10); len(pending) != 0 {
		t.Fatalf("local document observation pending = %d, want 0", len(pending))
	}
	remoteChat := core.Chat{
		ID: "22222222", Title: "remote", ProjectID: "p1",
		Role: core.ChatRoleWork, BotID: "p1", HostID: "remote-device",
	}
	if err := docs.CreateChatRow(remoteChat); err != nil {
		t.Fatalf("CreateChatRow remote: %v", err)
	}
	if err := docs.RebindChatHost(remoteChat.ID, "remote-device"); err != nil {
		t.Fatalf("RebindChatHost remote: %v", err)
	}
	if _, err := docs.AppendChatItem(remoteChat.ID, core.ChatItem{
		Kind: core.ChatAssistant, Text: "remote turn finished", Time: time.Now(),
	}); err != nil {
		t.Fatalf("AppendChatItem remote: %v", err)
	}
	rt.DocumentsChanged("chat-" + remoteChat.ID)
	if pending := engine.Engine().Inbox().Pending(10); len(pending) != 1 {
		t.Fatalf("remote document observation pending = %d, want 1", len(pending))
	}
}
