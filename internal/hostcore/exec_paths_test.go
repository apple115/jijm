package hostcore

import (
	"slices"
	"testing"
	"time"

	"jijm/internal/core"
)

// execPathTurnTexts flattens every fake engine's received prompts. Call it
// on the session loop (via loop.do) or after the turn it counts has
// completed, matching how session_test.go reads the fakes.
func execPathTurnTexts(fakes *[]*fakeRuntimeChat) []string {
	if fakes == nil {
		return nil
	}
	var texts []string
	for _, fake := range *fakes {
		texts = append(texts, fake.textsSnapshot()...)
	}
	return texts
}

func execPathWaitDone(t *testing.T, loop *sessionLoop, svc interface {
	ChatItemExec(chatID, itemID string) (string, bool, error)
}, chatID, itemID, what string) {
	t.Helper()
	waitRuntime(t, loop, what, func() bool {
		state, exists, err := svc.ChatItemExec(chatID, itemID)
		return err == nil && exists && state == "done"
	})
}

// TestExecPathDirectSendUnqueuedExactlyOnce pins entry path 2: a direct
// Send (no itemID) appends its user row deliberately unqueued and
// enqueues the turn itself, so the document-executor pump must never
// claim the same row afterwards.
func TestExecPathDirectSendUnqueuedExactlyOnce(t *testing.T) {
	svc := openRuntimeService(t)
	meta := createRuntimeChat(t, svc, "e1a10001")
	loop := newSessionLoop()
	defer loop.stop()
	r, fakes, starts := newFakeSessionRuntime(t, svc, loop)
	loop.do(t, r.Start)
	defer loop.do(t, r.Stop)

	loop.do(t, func() {
		if err := r.Send(meta.ID, "direct hello", "", nil, nil); err != nil {
			t.Fatalf("Send: %v", err)
		}
	})
	waitRuntime(t, loop, "direct-send assistant reply", func() bool {
		return hasAssistant(stateItems(t, r, meta.ID), "reply to direct hello")
	})

	// The appended user row carries no exec record: that absence is what
	// keeps ChatExecCandidates (and therefore the pump) away from it.
	items, err := svc.LoadChatItems(meta.ID)
	if err != nil {
		t.Fatalf("LoadChatItems: %v", err)
	}
	var userID string
	for _, item := range items {
		if item.Kind == core.ChatUser && item.Text == "direct hello" {
			userID = item.DocID
			if userID == "" {
				userID = item.ID
			}
			if item.ExecState != "" {
				t.Fatalf("direct-send user row exec state = %q, want unqueued", item.ExecState)
			}
		}
	}
	if userID == "" {
		t.Fatalf("direct-send user row not persisted: %+v", items)
	}
	if state, exists, err := svc.ChatItemExec(meta.ID, userID); err != nil {
		t.Fatalf("ChatItemExec: %v", err)
	} else if exists && state != "" {
		t.Fatalf("direct-send user row exec = %q exists=%v, want no exec record", state, exists)
	}

	// A pump attempt after the direct turn must not execute the row again.
	loop.do(t, func() { r.DocumentsChanged("chat-" + meta.ID) })
	time.Sleep(120 * time.Millisecond)
	var texts []string
	var startCount int
	loop.do(t, func() {
		texts = execPathTurnTexts(fakes)
		startCount = len(*starts)
	})
	if startCount != 1 {
		t.Fatalf("engine sessions started = %d, want exactly 1", startCount)
	}
	if !slices.Equal(texts, []string{"direct hello"}) {
		t.Fatalf("engine turns = %q, want exactly [direct hello]", texts)
	}
}

// TestExecPathDocChannelDepositExactlyOnce pins entry path 1 fed by the
// doc channel: AppendChatDocItem forces a user deposit to queued, and
// firing DocumentsChanged runs it exactly once to a persisted done.
func TestExecPathDocChannelDepositExactlyOnce(t *testing.T) {
	svc := openRuntimeService(t)
	meta := createRuntimeChat(t, svc, "e1b10002")
	loop := newSessionLoop()
	defer loop.stop()
	r, fakes, starts := newFakeSessionRuntime(t, svc, loop)
	loop.do(t, r.Start)
	defer loop.do(t, r.Stop)

	const text = "doc channel deposit"
	var itemID string
	var depErr error
	loop.do(t, func() {
		itemID, depErr = r.AppendChatDocItem(meta.ID, core.ChatItem{
			Kind: core.ChatUser, Text: text, Time: time.UnixMilli(1762764002000),
		})
	})
	if depErr != nil {
		t.Fatalf("AppendChatDocItem: %v", depErr)
	}
	if state, exists, err := svc.ChatItemExec(meta.ID, itemID); err != nil || !exists || state != "queued" {
		t.Fatalf("deposited exec = %q exists=%v err=%v, want queued", state, exists, err)
	}

	loop.do(t, func() { r.DocumentsChanged("chat-" + meta.ID) })
	execPathWaitDone(t, loop, svc, meta.ID, itemID, "doc-channel deposit done")

	// A second pump attempt must not run the settled deposit again.
	loop.do(t, func() { r.DocumentsChanged("chat-" + meta.ID) })
	time.Sleep(120 * time.Millisecond)
	var texts []string
	var startCount int
	loop.do(t, func() {
		texts = execPathTurnTexts(fakes)
		startCount = len(*starts)
	})
	if startCount != 1 {
		t.Fatalf("engine sessions started = %d, want exactly 1", startCount)
	}
	if !slices.Equal(texts, []string{text}) {
		t.Fatalf("engine turns = %q, want exactly [%q]", texts, text)
	}
}

// TestExecPathDocChannelDepositOtherHostNotExecuted pins the bound gate
// on the doc-channel path: the deposit is stamped queued in the
// document, but a chat bound to another host must not be executed by
// this host's pump — the row stays queued for its bound host.
func TestExecPathDocChannelDepositOtherHostNotExecuted(t *testing.T) {
	svc := openRuntimeService(t)
	now := time.Now()
	meta := core.Chat{
		ID: "e1c10003", Title: "bound elsewhere",
		HostID:  svc.DeviceID() + "peer",
		Created: now.Unix(), Updated: now.UnixMilli(), AutoTitle: true,
	}
	if err := svc.CreateChatRow(meta); err != nil {
		t.Fatalf("CreateChatRow: %v", err)
	}
	loop := newSessionLoop()
	defer loop.stop()
	r, fakes, starts := newFakeSessionRuntime(t, svc, loop)
	loop.do(t, r.Start)
	defer loop.do(t, r.Stop)

	const text = "deposit for another host"
	var itemID string
	var depErr error
	loop.do(t, func() {
		itemID, depErr = r.AppendChatDocItem(meta.ID, core.ChatItem{
			Kind: core.ChatUser, Text: text, Time: time.UnixMilli(1762764002000),
		})
	})
	if depErr != nil {
		t.Fatalf("AppendChatDocItem: %v", depErr)
	}
	if state, exists, err := svc.ChatItemExec(meta.ID, itemID); err != nil || !exists || state != "queued" {
		t.Fatalf("deposited exec = %q exists=%v err=%v, want queued", state, exists, err)
	}

	loop.do(t, func() { r.DocumentsChanged("chat-" + meta.ID) })
	time.Sleep(150 * time.Millisecond)
	var texts []string
	var startCount int
	loop.do(t, func() {
		texts = execPathTurnTexts(fakes)
		startCount = len(*starts)
	})
	if startCount != 0 || len(texts) != 0 {
		t.Fatalf("non-bound host started %d sessions with turns %q, want none", startCount, texts)
	}
	if state, exists, err := svc.ChatItemExec(meta.ID, itemID); err != nil || !exists || state != "queued" {
		t.Fatalf("exec after pump = %q exists=%v err=%v, want still queued", state, exists, err)
	}
}

// TestExecPathItemIDSendQueuedDefersToPump pins entry path 3: Send with
// an itemID whose exec state is already queued returns without
// enqueueing (the pump owns the row), and the turn still executes
// exactly once when the pump fires.
func TestExecPathItemIDSendQueuedDefersToPump(t *testing.T) {
	svc := openRuntimeService(t)
	meta := createRuntimeChat(t, svc, "e1d10004")
	loop := newSessionLoop()
	defer loop.stop()
	r, fakes, _ := newFakeSessionRuntime(t, svc, loop)
	loop.do(t, r.Start)
	defer loop.do(t, r.Stop)

	const text = "queued itemid send"
	var itemID string
	var depErr error
	loop.do(t, func() {
		itemID, depErr = r.AppendChatDocItem(meta.ID, core.ChatItem{
			Kind: core.ChatUser, Text: text, Time: time.UnixMilli(1762764002000),
		})
	})
	if depErr != nil {
		t.Fatalf("AppendChatDocItem: %v", depErr)
	}
	if state, exists, err := svc.ChatItemExec(meta.ID, itemID); err != nil || !exists || state != "queued" {
		t.Fatalf("deposited exec = %q exists=%v err=%v, want queued", state, exists, err)
	}

	// The Send must be a no-op for execution: nothing enqueued, nothing
	// at the engine, state untouched — before any pump fires.
	var textsBeforePump []string
	pendingBeforePump := -1
	loop.do(t, func() {
		if err := r.Send(meta.ID, text, itemID, nil, nil); err != nil {
			t.Fatalf("Send with queued itemID: %v", err)
		}
		textsBeforePump = execPathTurnTexts(fakes)
		if c := r.chat(meta.ID); c != nil {
			pendingBeforePump = len(c.pending)
		}
	})
	if len(textsBeforePump) != 0 || pendingBeforePump != 0 {
		t.Fatalf("queued Send enqueued directly: turns=%q pending=%d, want none", textsBeforePump, pendingBeforePump)
	}
	if state, exists, err := svc.ChatItemExec(meta.ID, itemID); err != nil || !exists || state != "queued" {
		t.Fatalf("exec after queued Send = %q exists=%v err=%v, want still queued", state, exists, err)
	}

	loop.do(t, func() { r.DocumentsChanged("chat-" + meta.ID) })
	execPathWaitDone(t, loop, svc, meta.ID, itemID, "queued itemID turn done via pump")

	var texts []string
	loop.do(t, func() { texts = execPathTurnTexts(fakes) })
	if !slices.Equal(texts, []string{text}) {
		t.Fatalf("engine turns = %q, want exactly [%q]", texts, text)
	}
}
