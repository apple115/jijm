package app

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"jijm/internal/maingroup"
	"jijm/internal/remote"
)

type fakeMainGroupRPC struct {
	mu        sync.Mutex
	sends     []remote.MainGroupSendParams
	remembers []remote.MainGroupRememberParams
	snapshot  remote.MainGroupSnapshotResult
	sendRes   remote.MainGroupSendResult
	sendErr   error
	remRes    remote.MainGroupRememberResult
	remErr    error
	snapErr   error
	sent      chan remote.MainGroupSendParams
}

func newFakeMainGroupRPC() *fakeMainGroupRPC {
	return &fakeMainGroupRPC{
		sent:    make(chan remote.MainGroupSendParams, 16),
		sendRes: remote.MainGroupSendResult{Accepted: true},
	}
}

func (f *fakeMainGroupRPC) Call(_ context.Context, method string, params, result any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch method {
	case "main-group.snapshot":
		if f.snapErr != nil {
			return f.snapErr
		}
		*result.(*remote.MainGroupSnapshotResult) = f.snapshot
		return nil
	case "main-group.send":
		send := params.(remote.MainGroupSendParams)
		f.sends = append(f.sends, send)
		select {
		case f.sent <- send:
		default:
		}
		if f.sendErr != nil {
			return f.sendErr
		}
		*result.(*remote.MainGroupSendResult) = f.sendRes
		return nil
	case "main-group.remember":
		f.remembers = append(f.remembers, params.(remote.MainGroupRememberParams))
		if f.remErr != nil {
			return f.remErr
		}
		*result.(*remote.MainGroupRememberResult) = f.remRes
		return nil
	}
	return errors.New("unexpected method " + method)
}

func (f *fakeMainGroupRPC) sendList() []remote.MainGroupSendParams {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]remote.MainGroupSendParams(nil), f.sends...)
}

type guiGroupQueue struct {
	mu  sync.Mutex
	fns []func()
}

func (q *guiGroupQueue) post(fn func()) {
	q.mu.Lock()
	q.fns = append(q.fns, fn)
	q.mu.Unlock()
}

func (q *guiGroupQueue) drain() {
	for {
		q.mu.Lock()
		if len(q.fns) == 0 {
			q.mu.Unlock()
			return
		}
		fn := q.fns[0]
		q.fns = q.fns[1:]
		q.mu.Unlock()
		fn()
	}
}

func guiGroupFixture(t *testing.T) (*App, *fakeMainGroupRPC, *guiGroupQueue) {
	t.Helper()
	a, _, _ := composerFixture(t)
	a.guiClient = true
	queue := &guiGroupQueue{}
	a.post = queue.post
	rpc := newFakeMainGroupRPC()
	a.groupRPC = rpc.Call
	a.group.loaded = true
	return a, rpc, queue
}

func waitGroupPredicate(t *testing.T, queue *guiGroupQueue, pred func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		queue.drain()
		if pred() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("main group GUI state did not reach the expected shape")
}

func TestGUISendIsOptimisticAndDurableAcceptanceComesFromTheHost(t *testing.T) {
	a, rpc, queue := guiGroupFixture(t)
	a.group.target = maingroup.Target{ProjectID: "p1", BotID: "botA", BotName: "A", ProjectName: "P"}
	a.group.draft = "first task"
	a.sendMainGroup()

	if a.group.draft != "" {
		t.Fatalf("draft was not cleared immediately: %q", a.group.draft)
	}
	if len(a.group.items) != 1 || a.group.items[0].State != maingroup.StatePending {
		t.Fatalf("optimistic row = %+v", a.group.items)
	}
	id := a.group.items[0].ID

	var sent remote.MainGroupSendParams
	select {
	case sent = <-rpc.sent:
	case <-time.After(2 * time.Second):
		t.Fatal("send never reached the host")
	}
	if sent.ID != id || sent.Text != "first task" || sent.ProjectID != "p1" || sent.BotID != "botA" {
		t.Fatalf("wire send = %+v, want id %s", sent, id)
	}
	waitGroupPredicate(t, queue, func() bool {
		item, ok := a.mainGroupItem(id)
		return ok && item.State == maingroup.StateQueued
	})

	// The host snapshot names the same id; the optimistic copy is dropped and
	// the durable row wins, including a memory state the wire carried.
	rpc.mu.Lock()
	rpc.snapshot = remote.MainGroupSnapshotResult{
		WorkspaceID: "",
		Entries: []remote.MainGroupEntry{{
			ID: id, CreatedMS: time.Now().UnixMilli(), Kind: "user", Text: "first task",
			ProjectID: "p1", BotID: "botA", BotName: "A", State: maingroup.StateRunning,
		}},
		Members: []remote.MainGroupMember{{ProjectID: "p1", BotID: "botA", Name: "A"}},
	}
	rpc.mu.Unlock()
	a.refreshMainGroupRemote(true)
	waitGroupPredicate(t, queue, func() bool {
		item, ok := a.mainGroupItem(id)
		return ok && item.State == maingroup.StateRunning && len(a.group.pending) == 0
	})
}

func TestGUIReplayUsesTheSameIDAndShowsHostRefusal(t *testing.T) {
	a, rpc, queue := guiGroupFixture(t)
	rpc.mu.Lock()
	rpc.sendRes = remote.MainGroupSendResult{
		Accepted: false,
		Error:    &remote.MainGroupSendError{Code: "unknown_bot", Message: "Bot 不存在或已删除"},
	}
	rpc.mu.Unlock()
	a.group.target = maingroup.Target{ProjectID: "p1", BotID: "ghost"}
	a.group.draft = "hello"
	a.sendMainGroup()
	first := <-rpc.sent
	waitGroupPredicate(t, queue, func() bool {
		item, ok := a.mainGroupItem(first.ID)
		return ok && item.State == maingroup.StateError && item.Error == "Bot 不存在或已删除"
	})

	rpc.mu.Lock()
	rpc.sendRes = remote.MainGroupSendResult{Accepted: true}
	rpc.mu.Unlock()
	item, _ := a.mainGroupItem(first.ID)
	a.retryMainGroupRemote(item)
	select {
	case replay := <-rpc.sent:
		if replay.ID != first.ID || replay.Text != first.Text || replay.ProjectID != first.ProjectID {
			t.Fatalf("replay = %+v, want the original id and payload", replay)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("retry never reached the host")
	}
}

func TestGUIRememberIsSentToTheHostAndFailureIsVisible(t *testing.T) {
	a, rpc, queue := guiGroupFixture(t)
	rpc.mu.Lock()
	rpc.snapshot = remote.MainGroupSnapshotResult{
		Entries: []remote.MainGroupEntry{{
			ID: "m1", CreatedMS: 1000, Kind: "user", Text: "remember this",
			ProjectID: "p1", BotID: "botA", BotName: "A", State: maingroup.StateQueued,
		}},
	}
	rpc.mu.Unlock()
	a.refreshMainGroupRemote(true)
	waitGroupPredicate(t, queue, func() bool { return len(a.group.remoteItems) == 1 })

	rpc.mu.Lock()
	rpc.remRes = remote.MainGroupRememberResult{Accepted: true}
	rpc.mu.Unlock()
	a.rememberMainGroupRemote("m1", "project")
	waitGroupPredicate(t, queue, func() bool {
		rpc.mu.Lock()
		defer rpc.mu.Unlock()
		return len(rpc.remembers) == 1 && rpc.remembers[0].ID == "m1" && rpc.remembers[0].Scope == "project"
	})

	rpc.mu.Lock()
	rpc.remRes = remote.MainGroupRememberResult{Error: &remote.MainGroupSendError{Code: "invalid_scope", Message: "该 Bot 不能写入这个范围的记忆"}}
	rpc.mu.Unlock()
	a.rememberMainGroupRemote("m1", "global")
	waitGroupPredicate(t, queue, func() bool {
		item, ok := a.mainGroupItem("m1")
		return ok && item.MemoryState == maingroup.MemoryFailed && item.MemoryError != ""
	})
}

func TestGUIReportsAnOfflineHostWithoutClaimingAcceptance(t *testing.T) {
	a, rpc, queue := guiGroupFixture(t)
	rpc.mu.Lock()
	rpc.snapErr = errors.New("host offline")
	rpc.mu.Unlock()
	a.refreshMainGroupRemote(true)
	waitGroupPredicate(t, queue, func() bool { return a.group.hostDown && a.group.err != "" })

	rpc.mu.Lock()
	rpc.sendErr = errors.New("host offline")
	rpc.mu.Unlock()
	a.group.draft = "not sent"
	a.sendMainGroup()
	select {
	case sent := <-rpc.sent:
		waitGroupPredicate(t, queue, func() bool {
			item, ok := a.mainGroupItem(sent.ID)
			return ok && item.State == maingroup.StateError && item.Error == "host offline"
		})
	case <-time.After(2 * time.Second):
		t.Fatal("offline send was not attempted")
	}
}
