package hostcore

import (
	"context"
	"fmt"
	"testing"
	"time"

	"jijm/internal/core"
	"jijm/internal/localstore"
)

func seedColdRuntimeChats(t *testing.T, count int) (string, *localstore.Service) {
	t.Helper()
	dir := t.TempDir()
	svc, err := localstore.OpenService(dir)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < count; i++ {
		id := fmt.Sprintf("c%d", i)
		meta := core.Chat{ID: id, Title: id, Created: int64(1000 + i), Updated: int64(1000 + i), AutoTitle: true}
		if err := svc.CreateChatRow(meta); err != nil {
			_ = svc.Close()
			t.Fatal(err)
		}
		if _, err := svc.AppendChatItem(id, core.ChatItem{Kind: core.ChatUser, Text: fmt.Sprintf("question %d", i)}); err != nil {
			_ = svc.Close()
			t.Fatal(err)
		}
		if _, err := svc.AppendChatItem(id, core.ChatItem{Kind: core.ChatAssistant, Text: fmt.Sprintf("answer %d", i)}); err != nil {
			_ = svc.Close()
			t.Fatal(err)
		}
	}
	if err := svc.Flush(context.Background()); err != nil {
		_ = svc.Close()
		t.Fatal(err)
	}
	if err := svc.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := localstore.OpenService(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	return dir, reopened
}

func TestWorkspaceDocumentsChangedDoesNotDirtyOrReloadColdChats(t *testing.T) {
	_, svc := seedColdRuntimeChats(t, 25)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	rt := NewChatRuntime(SessionConfig{
		Docs:    svc,
		Context: ctx,
		Post:    func(fn func()) { fn() },
	})
	rt.Start()
	t.Cleanup(rt.Stop)

	states := rt.SummaryListState()
	if len(states) != 25 {
		t.Fatalf("SummaryListState len = %d, want 25", len(states))
	}
	for _, st := range states {
		if st.Preview == "" || st.AssistantTurns != 1 {
			t.Fatalf("unexpected cold summary state %+v", st)
		}
		if c := rt.chats[st.Meta.ID]; c != nil && c.loaded {
			t.Fatalf("cold chat %s became loaded during SummaryListState", st.Meta.ID)
		}
		if len(st.Items) != 0 {
			t.Fatalf("expected cold summary Items to be nil for %s", st.Meta.ID)
		}
	}

	c0 := rt.chats["c0"]
	if c0 == nil {
		t.Fatal("c0 missing from runtime chats")
	}
	rt.loadItems(c0)
	if !c0.loaded || c0.dirty {
		t.Fatalf("expected c0 loaded and clean, got loaded=%v dirty=%v", c0.loaded, c0.dirty)
	}

	rt.DocumentsChanged("workspace")
	if c0.dirty {
		t.Fatal("DocumentsChanged(workspace) dirtied existing warm chat c0")
	}
	for i := 1; i < 25; i++ {
		id := fmt.Sprintf("c%d", i)
		if c := rt.chats[id]; c != nil && c.loaded {
			t.Fatalf("DocumentsChanged(workspace) loaded cold chat %s", id)
		}
	}

	rt.DocumentsChanged("chat-c0")
	if !c0.dirty {
		t.Fatal("DocumentsChanged(chat-c0) did not mark c0 dirty")
	}

	newMeta := core.Chat{ID: "c-new", Title: "new", Created: 5000, Updated: 5000}
	if err := svc.CreateChatRow(newMeta); err != nil {
		t.Fatal(err)
	}
	if err := svc.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	rt.DocumentsChanged("workspace")
	if rt.chats["c-new"] == nil {
		t.Fatal("DocumentsChanged(workspace) did not register new chat c-new")
	}
	if got := len(rt.SummaryListState()); got != 26 {
		t.Fatalf("SummaryListState len after adding chat = %d, want 26", got)
	}
}

func TestSendAndSnapshotLatencyWithManyColdChats(t *testing.T) {
	_, svc := seedColdRuntimeChats(t, 260)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	rt := NewChatRuntime(SessionConfig{
		Docs:    svc,
		Context: ctx,
		Post:    func(fn func()) { fn() },
	})
	rt.Start()
	t.Cleanup(rt.Stop)

	initial := rt.SummaryListState()
	if len(initial) != 260 {
		t.Fatalf("initial SummaryListState len = %d, want 260", len(initial))
	}

	start := time.Now()
	projects := svc.ProjectList()
	for i := 0; i < 5; i++ {
		rt.DocumentsChanged("workspace")
		snap := WorkspaceSnapshot(uint64(i+1), projects, nil, rt.SummaryListState())
		if len(snap.Chats) != 260 {
			t.Fatalf("snap %d chats = %d, want 260", i, len(snap.Chats))
		}
		if snap.Chats[0].Preview == "" {
			t.Fatalf("snap %d chat 0 missing preview", i)
		}
	}
	elapsed := time.Since(start)
	if elapsed >= 500*time.Millisecond {
		t.Fatalf("5 workspace change + snapshot cycles over 260 cold chats took %v, want <500ms", elapsed)
	}
}

func TestRuntimeEvictsIdleLoadedSessions(t *testing.T) {
	_, svc := seedColdRuntimeChats(t, 12)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	rt := NewChatRuntime(SessionConfig{
		Docs:    svc,
		Context: ctx,
		Post:    func(fn func()) { fn() },
	})
	rt.Start()
	t.Cleanup(rt.Stop)

	for i := 0; i < 12; i++ {
		id := fmt.Sprintf("c%d", i)
		snap, _, err := rt.CaptureChat(id)
		if err != nil {
			t.Fatalf("CaptureChat(%s): %v", id, err)
		}
		if len(snap.Items) != 2 {
			t.Fatalf("CaptureChat(%s) items = %d, want 2", id, len(snap.Items))
		}
	}

	loadedCount := 0
	for i := 0; i < 12; i++ {
		c := rt.chats[fmt.Sprintf("c%d", i)]
		if c == nil {
			t.Fatalf("missing runtime session c%d", i)
		}
		if c.loaded {
			loadedCount++
		} else if !c.summaryOK || c.assistantTurns != 1 || c.preview == "" {
			t.Fatalf("evicted session c%d lost summary: summaryOK=%v turns=%d preview=%q", i, c.summaryOK, c.assistantTurns, c.preview)
		}
	}
	if loadedCount > maxLoadedRuntimeSessions {
		t.Fatalf("loaded runtime sessions = %d, want <= %d", loadedCount, maxLoadedRuntimeSessions)
	}

	for _, st := range rt.SummaryListState() {
		if st.Preview == "" || st.AssistantTurns != 1 {
			t.Fatalf("SummaryListState lost summary for %s: %+v", st.Meta.ID, st)
		}
	}

	evictedID := "c0"
	if rt.chats[evictedID].loaded {
		t.Fatalf("expected oldest session %s to be evicted", evictedID)
	}
	snap, _, err := rt.CaptureChat(evictedID)
	if err != nil {
		t.Fatalf("reload CaptureChat(%s): %v", evictedID, err)
	}
	if len(snap.Items) != 2 {
		t.Fatalf("reloaded CaptureChat(%s) items = %d, want 2", evictedID, len(snap.Items))
	}
	if !rt.chats[evictedID].loaded {
		t.Fatalf("expected reloaded session %s to be loaded", evictedID)
	}
}
