package app

import (
	"testing"
	"time"
)

// TestPhoneSendReusesDocumentItemID covers the offline-queue merge: the phone
// sends the document item id it queued, the host writes the row under that
// id, and the exec state ends up on the same document item.
func TestPhoneSendReusesDocumentItemID(t *testing.T) {
	a, svc, c, _ := newChatDocsHarness(t)
	posted := make(chan func(), 4)
	a.post = func(fn func()) { posted <- fn }
	orch := &fakeOrch{turns: make(chan string, 1)}
	c.orch = orch

	const phoneID = "0123456789abcdef"
	if err := a.Send(c.meta.ID, "offline ping", phoneID, nil); err != nil {
		t.Fatalf("Send: %v", err)
	}
	select {
	case got := <-orch.turns:
		if got != "offline ping" {
			t.Fatalf("turn = %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the turn never reached the orchestrator")
	}
	select {
	case fn := <-posted:
		fn()
	case <-time.After(2 * time.Second):
		t.Fatal("the completion was never posted")
	}

	if len(c.items) != 1 {
		t.Fatalf("rows = %d, want one", len(c.items))
	}
	row := c.items[0]
	if row.ID != phoneID || row.DocID != phoneID {
		t.Fatalf("row ids = %q/%q, want the phone document id", row.ID, row.DocID)
	}
	if row.ExecState != "done" {
		t.Fatalf("exec state = %q, want done", row.ExecState)
	}
	item := chatDocItemForTest(t, svc, c.meta.ID, phoneID)
	if item.Exec == nil || item.Exec.State != "done" {
		t.Fatalf("document exec = %+v, want done", item.Exec)
	}
	if item.Author == "" {
		t.Fatal("the host did not author the row")
	}
}

// TestRemoteChatItemUsesDocumentID covers the wire identity: a row's own id
// is local to this process, so the phone must receive the document id or its
// stored copy could never merge with the host's.
func TestRemoteChatItemUsesDocumentID(t *testing.T) {
	a := New("")
	got := remoteChatItem(a, ChatItem{
		ID: "msg:7", DocID: "abc123", Kind: ChatUser, Text: "hi",
		ExecState: "running", ExecAttempt: 2,
	})
	if got.ID != "abc123" {
		t.Fatalf("wire id = %q, want the document id", got.ID)
	}
	if got.ExecState != "running" || got.ExecAttempt != 2 {
		t.Fatalf("wire exec = %q/%d", got.ExecState, got.ExecAttempt)
	}
}

// TestRunningItemsBecomeInterruptedAtStartup covers a host crash inside a
// turn: the next start must mark the row interrupted, never silently rerun
// it.
func TestRunningItemsBecomeInterruptedAtStartup(t *testing.T) {
	_, svc, c, _ := newChatDocsHarness(t)
	const itemID = "0011223344556677"
	if _, err := svc.AppendChatItem(c.meta.ID, ChatItem{
		ID: itemID, DocID: itemID, Kind: ChatUser, Text: "hello",
	}); err != nil {
		t.Fatalf("append: %v", err)
	}
	if err := svc.SetChatItemExec(c.meta.ID, itemID, "running", svc.DeviceID(), 1, ""); err != nil {
		t.Fatalf("set running: %v", err)
	}
	if err := svc.MarkRunningItemsInterrupted(); err != nil {
		t.Fatalf("mark interrupted: %v", err)
	}
	state, exists, err := svc.ChatItemExec(c.meta.ID, itemID)
	if err != nil || !exists || state != "interrupted" {
		t.Fatalf("state = %q exists=%v err=%v, want interrupted", state, exists, err)
	}
}

// TestPhoneSendIsIdempotentAfterDone covers a phone re-sending the same
// queued item after the host already ran it: the host must not append a
// second row or run the turn twice.
func TestPhoneSendIsIdempotentAfterDone(t *testing.T) {
	a, svc, c, _ := newChatDocsHarness(t)
	posted := make(chan func(), 4)
	a.post = func(fn func()) { posted <- fn }
	orch := &fakeOrch{turns: make(chan string, 1)}
	c.orch = orch

	const phoneID = "fedcba9876543210"
	if err := a.Send(c.meta.ID, "once", phoneID, nil); err != nil {
		t.Fatal(err)
	}
	<-orch.turns
	(<-posted)()

	if err := a.Send(c.meta.ID, "once", phoneID, nil); err != nil {
		t.Fatalf("re-send: %v", err)
	}
	select {
	case turn := <-orch.turns:
		t.Fatalf("the re-send ran a second turn: %q", turn)
	case <-time.After(50 * time.Millisecond):
	}
	if len(c.items) != 1 {
		t.Fatalf("rows after re-send = %d, want one", len(c.items))
	}
	if state, exists, err := svc.ChatItemExec(c.meta.ID, phoneID); err != nil || !exists || state != "done" {
		t.Fatalf("doc exec = %q exists=%v err=%v", state, exists, err)
	}
}
