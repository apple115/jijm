package app

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"jijm/internal/doc"
	"jijm/internal/remote"
)

// syncPhoneChat applies every op in the phone's chat document to the host's
// copy, as one document sync batch would.
func syncPhoneChat(t *testing.T, host, phone *localDocsService, chatID string) {
	t.Helper()
	ops, complete, err := phone.SyncOpsSince("chat-"+chatID, doc.VV{})
	if err != nil || !complete {
		t.Fatalf("phone SyncOpsSince: complete=%v err=%v", complete, err)
	}
	if err := host.SyncApply("chat-"+chatID, ops); err != nil {
		t.Fatalf("host SyncApply: %v", err)
	}
}

// phoneChatDoc seeds the phone's document with one queued phone-authored
// item for a chat that is already in its workspace.
func phoneChatDoc(t *testing.T, phone *localDocsService, chat Chat, itemID, text string) {
	t.Helper()
	writeLocalChats(t, phone, []Chat{chat})
	if _, err := phone.AppendChatItem(chat.ID, ChatItem{
		DocID: itemID, Kind: ChatUser, Text: text,
	}); err != nil {
		t.Fatalf("phone AppendChatItem: %v", err)
	}
}

// TestPhoneSendWaitsForUnsyncedDocumentItem covers author divergence: before
// the host's chat document holds the phone's queued item, chat.send must not
// append a host-authored copy. It answers with the retryable not_ready error
// so the phone retries once its own item.add has synced. After the row lands
// through document sync, the same call runs that row in place, once.
func TestPhoneSendWaitsForUnsyncedDocumentItem(t *testing.T) {
	a, svc, c, _ := newChatDocsHarness(t)
	writeLocalChats(t, svc, []Chat{{
		ID: c.meta.ID, Title: c.meta.Title, Created: c.meta.Created, Updated: c.meta.Updated,
	}})
	posted := make(chan func(), 4)
	a.post = func(fn func()) { posted <- fn }
	orch := &fakeOrch{turns: make(chan string, 1)}
	c.orch = orch

	const phoneID = "0123456789abcdef"
	phone := mustOpenLocalDocs(t, t.TempDir())
	phoneChatDoc(t, phone, c.meta, phoneID, "offline ping")

	if err := a.Send(c.meta.ID, "offline ping", phoneID, nil); !errors.Is(err, remote.ErrNotReady) {
		t.Fatalf("Send before the document holds the item = %v, want %v", err, remote.ErrNotReady)
	}
	if len(c.items) != 0 {
		t.Fatalf("rows = %+v, want none: the host must not fabricate a document row", c.items)
	}
	if _, exists, err := svc.ChatItemExec(c.meta.ID, phoneID); err != nil || exists {
		t.Fatalf("host document item exists=%v err=%v, want absent", exists, err)
	}
	expectNoTurn(t, orch)
	select {
	case fn := <-posted:
		fn()
		t.Fatal("the host completed a turn for an item its document does not hold")
	default:
	}

	// The phone's item.add reaches the host through document sync.
	syncPhoneChat(t, svc, phone, c.meta.ID)
	c.items = loadChatDocItems(t, svc, c.meta.ID)

	if err := a.Send(c.meta.ID, "offline ping", phoneID, nil); err != nil {
		t.Fatalf("Send after document sync: %v", err)
	}
	expectTurn(t, orch, "offline ping")
	select {
	case fn := <-posted:
		fn()
	case <-time.After(2 * time.Second):
		t.Fatal("the completion was never posted")
	}

	items := loadChatDocItems(t, svc, c.meta.ID)
	if len(items) != 1 || items[0].DocID != phoneID {
		t.Fatalf("document rows = %+v, want one phone item", items)
	}
	if items[0].ExecState != "done" {
		t.Fatalf("exec state = %q, want done", items[0].ExecState)
	}
	if author := chatDocItemForTest(t, svc, c.meta.ID, phoneID).Author; author != phone.DeviceID() {
		t.Fatalf("row author = %q, want the phone %q: the host wrote a competing row", author, phone.DeviceID())
	}
}

// TestPhoneSendReusesDocumentItemID covers the offline-queue merge: the phone's
// item has already synced into the host document, and a chat.send carrying
// that id runs the existing row instead of writing a second one.
func TestPhoneSendReusesDocumentItemID(t *testing.T) {
	a, svc, c, _ := newChatDocsHarness(t)
	writeLocalChats(t, svc, []Chat{{
		ID: c.meta.ID, Title: c.meta.Title, Created: c.meta.Created, Updated: c.meta.Updated,
	}})
	posted := make(chan func(), 4)
	a.post = func(fn func()) { posted <- fn }
	orch := &fakeOrch{turns: make(chan string, 1)}
	c.orch = orch

	const phoneID = "0123456789abcdef"
	phone := mustOpenLocalDocs(t, t.TempDir())
	phoneChatDoc(t, phone, c.meta, phoneID, "offline ping")
	syncPhoneChat(t, svc, phone, c.meta.ID)
	c.items = loadChatDocItems(t, svc, c.meta.ID)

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
	if item.Author != phone.DeviceID() {
		t.Fatalf("row author = %q, want the phone %q", item.Author, phone.DeviceID())
	}
}

// TestRemoteChatItemUsesDocumentID covers the wire identity: a row's own id
// is local to this process, so the phone must receive the document id or its
// stored copy could never merge with the host's.
func TestRemoteChatItemUsesDocumentID(t *testing.T) {
	a, c := mobileTestApp(t)
	c.items = []ChatItem{{
		ID: "msg:7", DocID: "abc123", Kind: ChatUser, Text: "hi",
		ExecState: "running", ExecAttempt: 2,
	}}
	snapshot, err := a.Chat(c.meta.ID)
	if err != nil || len(snapshot.Items) != 1 {
		t.Fatalf("snapshot = %+v, err = %v", snapshot, err)
	}
	got := snapshot.Items[0]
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
	flushLocalDocs(t, svc)
	if err := svc.MarkRunningItemsInterrupted(); err != nil {
		t.Fatalf("mark interrupted: %v", err)
	}
	state, exists, err := svc.ChatItemExec(c.meta.ID, itemID)
	if err != nil || !exists || state != "interrupted" {
		t.Fatalf("state = %q exists=%v err=%v, want interrupted", state, exists, err)
	}
}

// TestPhoneSendWithoutLocalDocsDoesNotPanic covers the supported degraded
// start where another jijm process owns the docs directory: a phone re-send
// carrying an item id must still reach a turn instead of dereferencing the
// document layer that never opened.
func TestPhoneSendWithoutLocalDocsDoesNotPanic(t *testing.T) {
	settings := settingsFile(t)
	docsDir := filepath.Join(filepath.Dir(settings), "docs")
	if err := os.MkdirAll(docsDir, 0o700); err != nil {
		t.Fatalf("create docs dir: %v", err)
	}
	// A second jijm process holds the directory lock.
	mustOpenLocalDocs(t, docsDir)

	a := New("")
	a.openLocalDocuments()
	if a.localDocs != nil || !a.localDocsFailed {
		t.Fatalf("setup: localDocs=%v failed=%v, want the locked degraded mode",
			a.localDocs, a.localDocsFailed)
	}
	orch := &fakeOrch{turns: make(chan string, 1)}
	c := &chatState{meta: Chat{
		ID: "9f8e7d6c", Title: "locked docs",
		Created: 1762764000, Updated: 1762764000000,
	}}
	c.orch = orch
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID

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
	// Without a document layer there is nothing to persist, so the row is
	// memory-only; it still carries the phone's item id.
	if len(c.items) != 1 || c.items[0].ID != phoneID {
		t.Fatalf("rows = %+v, want one row under the phone item id", c.items)
	}
}

// TestPhoneSendIsIdempotentAfterDone covers a phone re-sending the same
// queued item after the host already ran it: the host must not append a
// second row or run the turn twice.
func TestPhoneSendIsIdempotentAfterDone(t *testing.T) {
	a, svc, c, _ := newChatDocsHarness(t)
	writeLocalChats(t, svc, []Chat{{
		ID: c.meta.ID, Title: c.meta.Title, Created: c.meta.Created, Updated: c.meta.Updated,
	}})
	posted := make(chan func(), 4)
	a.post = func(fn func()) { posted <- fn }
	orch := &fakeOrch{turns: make(chan string, 1)}
	c.orch = orch

	const phoneID = "fedcba9876543210"
	phone := mustOpenLocalDocs(t, t.TempDir())
	phoneChatDoc(t, phone, c.meta, phoneID, "once")
	syncPhoneChat(t, svc, phone, c.meta.ID)
	c.items = loadChatDocItems(t, svc, c.meta.ID)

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

// TestPhoneSendDoesNotRestartSettledDocumentItem covers crash recovery and
// retry ownership (spec §9): a row that is queued, running, waiting for its
// blob, done, failed or interrupted must never be restarted by a chat.send.
// Only item.retry re-queues a failed or interrupted row, through the executor.
func TestPhoneSendDoesNotRestartSettledDocumentItem(t *testing.T) {
	for _, state := range []string{"queued", "waiting_blob", "running", "done", "error", "interrupted"} {
		t.Run(state, func(t *testing.T) {
			a, svc, c, _ := newChatDocsHarness(t)
			orch := &fakeOrch{turns: make(chan string, 1)}
			c.orch = orch

			const itemID = "fedcba9876543210"
			if _, err := svc.AppendChatItem(c.meta.ID, ChatItem{
				DocID: itemID, Kind: ChatUser, Text: "phone row",
			}); err != nil {
				t.Fatalf("append: %v", err)
			}
			if err := svc.SetChatItemExec(c.meta.ID, itemID, state, svc.DeviceID(), 1, ""); err != nil {
				t.Fatalf("set %s: %v", state, err)
			}
			c.items = loadChatDocItems(t, svc, c.meta.ID)

			if err := a.Send(c.meta.ID, "phone row", itemID, nil); err != nil {
				t.Fatalf("Send: %v", err)
			}
			expectNoTurn(t, orch)
			if got, exists, err := svc.ChatItemExec(c.meta.ID, itemID); err != nil || !exists || got != state {
				t.Fatalf("exec = %q exists=%v err=%v, want unchanged %q", got, exists, err, state)
			}
			if items := loadChatDocItems(t, svc, c.meta.ID); len(items) != 1 {
				t.Fatalf("document rows = %d, want one", len(items))
			}
		})
	}
}

// TestPhoneSendRunsUnstartedDocumentItemInPlace is the counterpart: a row
// that exists but has no exec state never started, so the send executes it
// where it is, without appending a second row.
func TestPhoneSendRunsUnstartedDocumentItemInPlace(t *testing.T) {
	a, svc, c, _ := newChatDocsHarness(t)
	posted := make(chan func(), 4)
	a.post = func(fn func()) { posted <- fn }
	orch := &fakeOrch{turns: make(chan string, 1)}
	c.orch = orch

	const itemID = "0123456789abcdef"
	if _, err := svc.AppendChatItem(c.meta.ID, ChatItem{
		DocID: itemID, Kind: ChatUser, Text: "phone row",
	}); err != nil {
		t.Fatalf("append: %v", err)
	}
	c.items = loadChatDocItems(t, svc, c.meta.ID)

	if err := a.Send(c.meta.ID, "phone row", itemID, nil); err != nil {
		t.Fatalf("Send: %v", err)
	}
	expectTurn(t, orch, "phone row")
	select {
	case fn := <-posted:
		fn()
	case <-time.After(2 * time.Second):
		t.Fatal("the completion was never posted")
	}
	if state, exists, err := svc.ChatItemExec(c.meta.ID, itemID); err != nil || !exists || state != "done" {
		t.Fatalf("exec = %q exists=%v err=%v, want done", state, exists, err)
	}
	if items := loadChatDocItems(t, svc, c.meta.ID); len(items) != 1 {
		t.Fatalf("document rows = %d, want one", len(items))
	}
}
