package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"jijm/internal/claude"
	"jijm/internal/doc"
	"jijm/internal/localsync"
)

// testUILoop stands in for the window's UI thread. Every App callback posted
// through a.post runs in order on one goroutine, so executor state is touched
// by exactly one goroutine like the real window.
type testUILoop struct {
	a      *App
	ui     chan func()
	quit   chan struct{}
	done   chan struct{}
	stopMu sync.Mutex
}

func newTestUILoop(a *App) *testUILoop {
	loop := &testUILoop{
		a:    a,
		ui:   make(chan func(), 256),
		quit: make(chan struct{}),
		done: make(chan struct{}),
	}
	a.post = func(fn func()) {
		if fn == nil {
			return
		}
		select {
		case loop.ui <- fn:
		case <-loop.quit:
		}
	}
	go func() {
		defer close(loop.done)
		for {
			select {
			case <-loop.quit:
				return
			case fn := <-loop.ui:
				fn()
			}
		}
	}()
	return loop
}

// do runs fn on the UI loop and waits for it to return.
func (l *testUILoop) do(t *testing.T, fn func()) {
	t.Helper()
	done := make(chan struct{})
	if !l.post(func() {
		defer close(done)
		fn()
	}) {
		t.Fatal("the test UI loop is stopped")
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("the UI callback never ran")
	}
}

func (l *testUILoop) post(fn func()) bool {
	select {
	case l.ui <- fn:
		return true
	case <-l.quit:
		return false
	}
}

func (l *testUILoop) stop() {
	l.stopMu.Lock()
	defer l.stopMu.Unlock()
	select {
	case <-l.quit:
	default:
		close(l.quit)
		<-l.done
	}
}

// execFixtures is one host app with a chat bound to this host and a second
// document service that plays the phone (its items are authored by a foreign
// device id).
type execFixtures struct {
	app   *App
	svc   *localDocsService
	chat  *chatState
	phone *localDocsService
	orch  *fakeOrch
	ui    *testUILoop
}

func newExecFixtures(t *testing.T) *execFixtures {
	t.Helper()
	a, svc, c, _ := newChatDocsHarness(t)
	writeLocalChats(t, svc, []Chat{{
		ID: c.meta.ID, Title: c.meta.Title, Created: c.meta.Created, Updated: c.meta.Updated,
	}})

	phone := mustOpenLocalDocs(t, t.TempDir())
	writeLocalChats(t, phone, []Chat{{
		ID: c.meta.ID, Title: c.meta.Title, Created: c.meta.Created, Updated: c.meta.Updated,
	}})

	orch := &fakeOrch{turns: make(chan string, 8)}
	c.orch = orch
	ui := newTestUILoop(a)
	t.Cleanup(ui.stop)
	a.runCtx = context.Background()
	a.installChatExecutor(svc)

	return &execFixtures{app: a, svc: svc, chat: c, phone: phone, orch: orch, ui: ui}
}

// pushChatOps sends every op the phone holds for one chat. A repeat pushes
// duplicates, which the host skips by version vector but still treats as a
// document change (the rescan trigger).
func (f *execFixtures) pushChatOps(t *testing.T) {
	t.Helper()
	f.pushChatOpsFor(t, f.chat.meta.ID)
}

func (f *execFixtures) pushChatOpsFor(t *testing.T, chatID string) {
	t.Helper()
	docID := "chat-" + chatID
	ops, complete, err := f.phone.SyncOpsSince(docID, doc.VV{})
	if err != nil || !complete {
		t.Fatalf("phone SyncOpsSince: complete=%v err=%v", complete, err)
	}
	push, err := localsync.NewMessage(localsync.TypePush, localsync.Push{Doc: docID, Ops: ops})
	if err != nil {
		t.Fatalf("build push: %v", err)
	}
	if _, err := f.app.Sync("phone-device", []localsync.Message{push}); err != nil {
		t.Fatalf("sync phone ops: %v", err)
	}
}

func (f *execFixtures) appendPhoneItem(t *testing.T, itemID, text string, images []ChatImage) {
	t.Helper()
	if _, err := f.phone.AppendChatItem(f.chat.meta.ID, ChatItem{
		DocID: itemID, Kind: ChatUser, Text: text, Images: images,
	}); err != nil {
		t.Fatalf("phone AppendChatItem(%s): %v", itemID, err)
	}
}

func (f *execFixtures) retryPhoneItem(t *testing.T, itemID string, attempt int) {
	t.Helper()
	err := f.phone.AppendChatOp(f.chat.meta.ID, "item.retry", struct {
		ItemID  string `json:"item_id"`
		Attempt int    `json:"attempt"`
	}{ItemID: itemID, Attempt: attempt})
	if err != nil {
		t.Fatalf("phone item.retry(%s, %d): %v", itemID, attempt, err)
	}
}

// pullChatOps copies every chat op the host document holds into the phone's
// copy, so the client sees the exec state the host reported before it acts.
func (f *execFixtures) pullChatOps(t *testing.T) {
	t.Helper()
	docID := "chat-" + f.chat.meta.ID
	ops, complete, err := f.svc.SyncOpsSince(docID, doc.VV{})
	if err != nil || !complete {
		t.Fatalf("host SyncOpsSince: complete=%v err=%v", complete, err)
	}
	if err := f.phone.SyncApply(docID, ops); err != nil {
		t.Fatalf("apply host ops to the phone: %v", err)
	}
}

func (f *execFixtures) finishTurn(t *testing.T, failed bool) {
	t.Helper()
	f.ui.do(t, func() {
		c := f.app.chatByID(f.chat.meta.ID)
		if c == nil {
			t.Fatal("the executor chat is gone")
		}
		f.app.onClaudeFor(c, claude.Message{Type: "turn_end", IsError: failed, Subtype: "error"})
	})
}

func waitChatExecState(t *testing.T, svc *localDocsService, chatID, itemID, want string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		state, exists, err := svc.ChatItemExec(chatID, itemID)
		if err != nil {
			t.Fatalf("ChatItemExec(%s, %s): %v", chatID, itemID, err)
		}
		if exists && state == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("exec state of %s = %q exists=%v, want %q", itemID, state, exists, want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func expectTurn(t *testing.T, orch *fakeOrch, want string) {
	t.Helper()
	select {
	case got := <-orch.turns:
		if got != want {
			t.Fatalf("turn = %q, want %q", got, want)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("no turn reached the orchestrator, want %q", want)
	}
}

func expectNoTurn(t *testing.T, orch *fakeOrch) {
	t.Helper()
	select {
	case got := <-orch.turns:
		t.Fatalf("unexpected turn %q", got)
	case <-time.After(100 * time.Millisecond):
	}
}

// TestSyncedUserItemExecutesOnce covers the core executor path: a user item
// that arrived through document sync runs on the bound host, reaches done, and
// replaying the same ops does not run it again.
func TestSyncedUserItemExecutesOnce(t *testing.T) {
	f := newExecFixtures(t)
	const itemID = "0123456789abcdef"
	f.appendPhoneItem(t, itemID, "offline ping", nil)
	f.pushChatOps(t)

	expectTurn(t, f.orch, "offline ping")
	waitChatExecState(t, f.svc, f.chat.meta.ID, itemID, "running")
	f.finishTurn(t, false)
	waitChatExecState(t, f.svc, f.chat.meta.ID, itemID, "done")

	// Re-syncing the same op is a no-op: the row is done, not queued.
	f.pushChatOps(t)
	expectNoTurn(t, f.orch)
	if state, _, err := f.svc.ChatItemExec(f.chat.meta.ID, itemID); err != nil || state != "done" {
		t.Fatalf("exec after re-sync = %q err=%v, want done", state, err)
	}
}

// TestSyncedUserItemsRunInHLCOrder covers the queue: two synced items run one
// turn at a time in (hlc, device, id) order; the second waits for the first
// turn to end instead of being rejected.
func TestSyncedUserItemsRunInHLCOrder(t *testing.T) {
	f := newExecFixtures(t)
	const first = "1111111111111111"
	const second = "2222222222222222"
	f.appendPhoneItem(t, first, "first", nil)
	f.appendPhoneItem(t, second, "second", nil)
	f.pushChatOps(t)

	expectTurn(t, f.orch, "first")
	// The first turn is still active: the second item must wait.
	expectNoTurn(t, f.orch)
	f.finishTurn(t, false)
	expectTurn(t, f.orch, "second")
	f.finishTurn(t, false)

	waitChatExecState(t, f.svc, f.chat.meta.ID, first, "done")
	waitChatExecState(t, f.svc, f.chat.meta.ID, second, "done")
}

// TestSyncedItemForAnotherHostIsNotExecuted covers host binding: a chat bound
// to another host is never queued or executed by this one.
func TestSyncedItemForAnotherHostIsNotExecuted(t *testing.T) {
	f := newExecFixtures(t)
	// A chat created for a paired host takes its project's binding, and the
	// binding is immutable after creation.
	const chatID = "cccccccc"
	const remoteHost = "bbbbbbbbbbbbbbbb"
	writeLocalProjects(t, f.svc, []Project{{
		ID: "aaaaaaaa", Name: "remote", Machine: "vps", Path: "/srv/app", HostID: remoteHost, Created: 1762764000,
	}})
	writeLocalChats(t, f.svc, []Chat{
		{ID: f.chat.meta.ID, Title: f.chat.meta.Title, Created: f.chat.meta.Created},
		{ID: chatID, Title: "remote chat", ProjectID: "aaaaaaaa", HostID: remoteHost, Created: 1762764001},
	})

	// The phone must carry a workspace row too: a chat document outside its
	// own sync scope is not announced.
	writeLocalChats(t, f.phone, []Chat{
		{ID: f.chat.meta.ID, Title: f.chat.meta.Title, Created: f.chat.meta.Created},
		{ID: chatID, Title: "remote chat", ProjectID: "aaaaaaaa", Created: 1762764001},
	})

	const itemID = "3333333333333333"
	if _, err := f.phone.AppendChatItem(chatID, ChatItem{
		DocID: itemID, Kind: ChatUser, Text: "not for this host",
	}); err != nil {
		t.Fatalf("phone AppendChatItem: %v", err)
	}
	f.pushChatOpsFor(t, chatID)

	expectNoTurn(t, f.orch)
	// The host does not hold another host's chat document at all (spec 5):
	// the push is acknowledged without materializing the item.
	if state, exists, err := f.svc.ChatItemExec(chatID, itemID); err != nil || exists || state != "" {
		t.Fatalf("exec = %q exists=%v err=%v, want the item outside the host document", state, exists, err)
	}
}

// TestRunningItemInterruptedOnOpenThenRetryRunsOnce covers crash recovery: an
// item left running by the previous process becomes interrupted when the
// documents open, and an item.retry from the phone runs it exactly once more.
func TestRunningItemInterruptedOnOpenThenRetryRunsOnce(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("JIJM_DOCS", dir)

	before := mustOpenLocalDocs(t, dir)
	const chatID = "9f8e7d6c"
	const itemID = "4444444444444444"
	writeLocalChats(t, before, []Chat{{
		ID: chatID, Title: "crash chat", Created: 1762764000, Updated: 1762764000000,
	}})

	phone := mustOpenLocalDocs(t, t.TempDir())
	writeLocalChats(t, phone, []Chat{{
		ID: chatID, Title: "crash chat", Created: 1762764000, Updated: 1762764000000,
	}})
	if _, err := phone.AppendChatItem(chatID, ChatItem{
		DocID: itemID, Kind: ChatUser, Text: "ran before the crash",
	}); err != nil {
		t.Fatalf("phone append: %v", err)
	}
	ops, _, err := phone.SyncOpsSince("chat-"+chatID, doc.VV{})
	if err != nil {
		t.Fatalf("phone ops: %v", err)
	}
	if err := before.SyncApply("chat-"+chatID, ops); err != nil {
		t.Fatalf("seed host document: %v", err)
	}
	if err := before.SetChatItemExec(chatID, itemID, "running", before.DeviceID(), 1, ""); err != nil {
		t.Fatalf("seed running state: %v", err)
	}
	if err := before.Close(); err != nil {
		t.Fatalf("close crashed host: %v", err)
	}

	orch := &fakeOrch{turns: make(chan string, 8)}
	oldStart := startSidecar
	t.Cleanup(func() { startSidecar = oldStart })
	startSidecar = func(context.Context, claude.Options) (engineSession, error) {
		return orch, nil
	}

	a := New("")
	a.runCtx = context.Background()
	// Startup setup owns the state and must finish before any loop can run
	// callbacks: open before the test UI loop exists, as StartHeadless does
	// ("Start before the loop runs", headless.go).
	a.openLocalDocuments()
	if a.localDocs == nil {
		t.Fatal("the host documents did not open")
	}
	ui := newTestUILoop(a)
	t.Cleanup(ui.stop)
	// The open-time scan was posted while no loop existed, so run it now on
	// the loop, as the window would after Start returns.
	ui.do(t, func() { a.onLocalDocumentChanged("") })
	waitChatExecState(t, a.localDocs, chatID, itemID, "interrupted")

	// The phone retries the interrupted row.
	if err := appendChatOpLockedRetry(phone, chatID, itemID, 2); err != nil {
		t.Fatalf("phone retry: %v", err)
	}
	ops, _, err = phone.SyncOpsSince("chat-"+chatID, doc.VV{})
	if err != nil {
		t.Fatalf("phone retry ops: %v", err)
	}
	push, err := localsync.NewMessage(localsync.TypePush, localsync.Push{Doc: "chat-" + chatID, Ops: ops})
	if err != nil {
		t.Fatalf("build push: %v", err)
	}
	ui.do(t, func() {
		if _, err := a.Sync("phone-device", []localsync.Message{push}); err != nil {
			t.Errorf("sync retry: %v", err)
		}
	})

	expectTurn(t, orch, "ran before the crash")
	// The retry must not run a second copy of the turn.
	select {
	case got := <-orch.turns:
		t.Fatalf("the retry ran twice: %q", got)
	case <-time.After(100 * time.Millisecond):
	}
	ui.do(t, func() {
		c := a.chatByID(chatID)
		if c == nil {
			t.Fatal("the executor chat is missing")
		}
		a.onClaudeFor(c, claude.Message{Type: "turn_end"})
	})
	waitChatExecState(t, a.localDocs, chatID, itemID, "done")
	if got := chatItemAttemptForTest(t, a.localDocs, chatID, itemID); got != 2 {
		t.Fatalf("done attempt = %d, want 2", got)
	}
}

// TestRetryTiedOnInterruptedStampRunsOnce pins the clock-tie path: the phone's
// retry carries the same HLC millisecond and counter as the host's interrupted
// write, so a stamp-only last-writer-wins rule would drop it by device id. The
// document must apply the newer attempt anyway, and the executor must run it
// exactly once.
func TestRetryTiedOnInterruptedStampRunsOnce(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("JIJM_DOCS", dir)
	// Fixed device ids: the host sorts after the phone, so the same-stamp
	// retry loses the tie.
	if err := os.WriteFile(filepath.Join(dir, "device"), []byte("ffffffffffffffff"), 0600); err != nil {
		t.Fatalf("seed host device: %v", err)
	}

	before := mustOpenLocalDocs(t, dir)
	const chatID = "9f8e7d6c"
	const itemID = "4444444444444444"
	writeLocalChats(t, before, []Chat{{
		ID: chatID, Title: "tied chat", Created: 1762764000, Updated: 1762764000000,
	}})

	phoneDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(phoneDir, "device"), []byte("1111111111111111"), 0600); err != nil {
		t.Fatalf("seed phone device: %v", err)
	}
	phone := mustOpenLocalDocs(t, phoneDir)
	writeLocalChats(t, phone, []Chat{{
		ID: chatID, Title: "tied chat", Created: 1762764000, Updated: 1762764000000,
	}})
	if _, err := phone.AppendChatItem(chatID, ChatItem{
		DocID: itemID, Kind: ChatUser, Text: "tied retry",
	}); err != nil {
		t.Fatalf("phone append: %v", err)
	}
	ops, _, err := phone.SyncOpsSince("chat-"+chatID, doc.VV{})
	if err != nil {
		t.Fatalf("phone ops: %v", err)
	}
	if err := before.SyncApply("chat-"+chatID, ops); err != nil {
		t.Fatalf("seed host document: %v", err)
	}
	if err := before.SetChatItemExec(chatID, itemID, "running", before.DeviceID(), 1, ""); err != nil {
		t.Fatalf("seed running state: %v", err)
	}
	if err := before.Close(); err != nil {
		t.Fatalf("close crashed host: %v", err)
	}

	orch := &fakeOrch{turns: make(chan string, 8)}
	oldStart := startSidecar
	t.Cleanup(func() { startSidecar = oldStart })
	startSidecar = func(context.Context, claude.Options) (engineSession, error) {
		return orch, nil
	}

	a := New("")
	a.runCtx = context.Background()
	a.openLocalDocuments()
	if a.localDocs == nil {
		t.Fatal("the host documents did not open")
	}
	ui := newTestUILoop(a)
	t.Cleanup(ui.stop)
	ui.do(t, func() { a.onLocalDocumentChanged("") })
	waitChatExecState(t, a.localDocs, chatID, itemID, "interrupted")

	// The retry reuses the interrupted HLC exactly, so only the attempt number
	// can tell the two apart: attempt 2 is a newer command and must apply.
	var tie doc.HLC
	if ch, err := a.localDocs.ChatDoc(chatID); err == nil && ch.Items[itemID] != nil && ch.Items[itemID].Exec != nil {
		tie = ch.Items[itemID].Exec.Stamp.HLC
	}
	if tie.MS == 0 {
		t.Fatal("the interrupted row has no exec stamp")
	}
	if err := appendChatOpLockedRetryAt(phone, chatID, itemID, 2, tie); err != nil {
		t.Fatalf("phone retry: %v", err)
	}
	ops, _, err = phone.SyncOpsSince("chat-"+chatID, doc.VV{})
	if err != nil {
		t.Fatalf("phone retry ops: %v", err)
	}
	push, err := localsync.NewMessage(localsync.TypePush, localsync.Push{Doc: "chat-" + chatID, Ops: ops})
	if err != nil {
		t.Fatalf("build push: %v", err)
	}
	ui.do(t, func() {
		if _, err := a.Sync("phone-device", []localsync.Message{push}); err != nil {
			t.Errorf("sync retry: %v", err)
		}
		// The tied retry must have been applied, not dropped. The scan the
		// sync posted runs after this callback returns.
		if state, attempt, _ := chatItemExecForTest(t, a.localDocs, chatID, itemID); state != "queued" || attempt != 2 {
			t.Fatalf("exec after the tied retry = %q/%d, want queued/2", state, attempt)
		}
	})

	expectTurn(t, orch, "tied retry")
	expectNoTurn(t, orch)
	ui.do(t, func() {
		c := a.chatByID(chatID)
		if c == nil {
			t.Fatal("the executor chat is missing")
		}
		a.onClaudeFor(c, claude.Message{Type: "turn_end"})
	})
	waitChatExecState(t, a.localDocs, chatID, itemID, "done")
	if state, attempt, _ := chatItemExecForTest(t, a.localDocs, chatID, itemID); state != "done" || attempt != 2 {
		t.Fatalf("done exec = %q/%d, want done/2", state, attempt)
	}

	// Idempotence: another scan must not run the settled attempt again.
	ui.do(t, func() { a.onLocalDocumentChanged("") })
	expectNoTurn(t, orch)
}

// appendChatOpLockedRetry is the phone's item.retry writer. The phone's public
// API has no retry method yet, so the test writes the same op its UI does.
func appendChatOpLockedRetry(svc *localDocsService, chatID, itemID string, attempt int) error {
	return svc.AppendChatOp(chatID, "item.retry", struct {
		ItemID  string `json:"item_id"`
		Attempt int    `json:"attempt"`
	}{ItemID: itemID, Attempt: attempt})
}

// appendChatOpLockedRetryAt is the same writer with an explicit HLC, so a test
// can pin the retry to the host's exact interrupted stamp.
func appendChatOpLockedRetryAt(svc *localDocsService, chatID, itemID string, attempt int, hlc doc.HLC) error {
	return svc.AppendChatOpAt(chatID, "item.retry", struct {
		ItemID  string `json:"item_id"`
		Attempt int    `json:"attempt"`
	}{ItemID: itemID, Attempt: attempt}, hlc)
}

func chatItemAttemptForTest(t *testing.T, svc *localDocsService, chatID, itemID string) int {
	t.Helper()
	chat, err := svc.ChatDoc(chatID)
	if err != nil {
		t.Fatalf("load chat %s: %v", chatID, err)
	}
	if chat.Items[itemID] == nil || chat.Items[itemID].Exec == nil {
		t.Fatalf("item %s has no exec state", itemID)
	}
	return chat.Items[itemID].Exec.Attempt
}

// TestRemoteChatDeleteStopsActiveTurn covers spec 8.3/9: a chat.delete that
// arrives through sync must stop the chat's sidecar promptly. Otherwise the
// host keeps running a turn for a chat the person already deleted and its
// output keeps streaming until the chat-list reconcile (or forever when hc is
// unavailable).
func TestRemoteChatDeleteStopsActiveTurn(t *testing.T) {
	f := newExecFixtures(t)
	const itemID = "7777777777777777"
	f.appendPhoneItem(t, itemID, "turn in progress", nil)
	f.pushChatOps(t)
	expectTurn(t, f.orch, "turn in progress")
	generation := f.chat.generation

	// The phone tombstones the chat in its workspace document; the host
	// applies the same ops a workspace push would deliver.
	writeLocalChats(t, f.phone, nil)
	ops, complete, err := f.phone.SyncOpsSince("workspace", doc.VV{})
	if err != nil || !complete {
		t.Fatalf("phone workspace ops: complete=%v err=%v", complete, err)
	}
	f.ui.do(t, func() {
		if err := f.svc.SyncApply("workspace", ops); err != nil {
			t.Fatalf("apply remote chat.delete: %v", err)
		}
	})

	// The hook posts its stop to the UI thread; a later callback observes the
	// result once that stop has run.
	f.ui.do(t, func() {
		c := f.app.chatByID(f.chat.meta.ID)
		if c == nil {
			t.Fatal("the deleted chat's runtime is gone")
		}
		if c.orch != nil {
			t.Fatal("the deleted chat's sidecar is still attached")
		}
		if c.generation <= generation {
			t.Fatalf("chat generation = %d, want > %d: the sidecar was not stopped",
				c.generation, generation)
		}
	})
}

// TestLocalChatListWriteDoesNotStopTurn pins the other half: the ordinary
// local delete already stops the sidecar before it writes the tombstone, so a
// local list write must not trigger a second teardown through the sync hook.
func TestLocalChatListWriteDoesNotStopTurn(t *testing.T) {
	f := newExecFixtures(t)
	const itemID = "8888888888888888"
	f.appendPhoneItem(t, itemID, "still running locally", nil)
	f.pushChatOps(t)
	expectTurn(t, f.orch, "still running locally")
	generation := f.chat.generation

	// The local delete path's list write, without the App's earlier stopChat.
	writeLocalChats(t, f.svc, nil)
	f.ui.do(t, func() {
		c := f.app.chatByID(f.chat.meta.ID)
		if c == nil {
			t.Fatal("the chat runtime is gone")
		}
		if c.generation != generation {
			t.Fatalf("local list write bumped generation %d -> %d; only sync may notify the App",
				generation, c.generation)
		}
	})
}

// TestMissingBlobWaitsThenRunsAfterBlobLands covers the minimal attachment
// gate: a synced item whose blob the host lacks sits in waiting_blob, and the
// same item runs once the bytes reach the local blob store.
func TestMissingBlobWaitsThenRunsAfterBlobLands(t *testing.T) {
	f := newExecFixtures(t)
	const itemID = "5555555555555555"
	picture := []byte("\x89PNG\r\n\x1a\nfixture picture")
	f.appendPhoneItem(t, itemID, "look at this", []ChatImage{{
		Name: "shot.png", MediaType: "image/png", Data: picture,
	}})
	f.pushChatOps(t)

	waitChatExecState(t, f.svc, f.chat.meta.ID, itemID, "waiting_blob")
	expectNoTurn(t, f.orch)

	// The bytes arrive through the existing picture path (a row append stores
	// the bytes before its document ops); the waiting item must be re-scanned.
	if _, err := f.svc.AppendChatItem(f.chat.meta.ID, ChatItem{
		Kind: ChatAssistant, Text: "picture arrived",
		Images: []ChatImage{{Name: "shot.png", MediaType: "image/png", Data: picture}},
	}); err != nil {
		t.Fatalf("store picture: %v", err)
	}

	expectTurn(t, f.orch, "look at this")
	f.finishTurn(t, false)
	waitChatExecState(t, f.svc, f.chat.meta.ID, itemID, "done")
}

// TestFailedItemRetryRunsOnceOnTheHost covers the desktop's manual retry end
// to end: a client that saw the host's failure writes item.retry, the bound
// host picks the same item up with the next attempt, runs it once, and a
// replayed push or a second retry starts nothing (spec 7.6/9).
func TestFailedItemRetryRunsOnceOnTheHost(t *testing.T) {
	f := newExecFixtures(t)
	const itemID = "7777777777777777"
	f.appendPhoneItem(t, itemID, "retry me", nil)
	f.pushChatOps(t)

	expectTurn(t, f.orch, "retry me")
	waitChatExecState(t, f.svc, f.chat.meta.ID, itemID, "running")
	f.finishTurn(t, true)
	waitChatExecState(t, f.svc, f.chat.meta.ID, itemID, "error")
	if state, attempt, _ := chatItemExecForTest(t, f.svc, f.chat.meta.ID, itemID); state != "error" || attempt != 1 {
		t.Fatalf("failed exec = %q/%d, want error/1", state, attempt)
	}

	// The client retries only after it holds the failure: item.retry carries
	// the next attempt and is the same op the phone writes.
	f.pullChatOps(t)
	attempt, err := f.phone.RetryChatItem(f.chat.meta.ID, itemID)
	if err != nil || attempt != 2 {
		t.Fatalf("client retry = %d err=%v, want attempt 2", attempt, err)
	}
	f.pushChatOps(t)

	expectTurn(t, f.orch, "retry me")
	waitChatExecState(t, f.svc, f.chat.meta.ID, itemID, "running")
	if state, attempt, _ := chatItemExecForTest(t, f.svc, f.chat.meta.ID, itemID); state != "running" || attempt != 2 {
		t.Fatalf("retried exec = %q/%d, want running/2", state, attempt)
	}
	f.finishTurn(t, false)
	waitChatExecState(t, f.svc, f.chat.meta.ID, itemID, "done")

	// The retry reused the row: one message, one turn per attempt.
	users := 0
	for _, item := range loadChatDocItems(t, f.svc, f.chat.meta.ID) {
		if item.Kind == ChatUser && item.Text == "retry me" {
			users++
		}
	}
	if users != 1 {
		t.Fatalf("user rows = %d, want the retried message to stay one row", users)
	}

	// A settled row is not retryable and a replay starts no turn.
	if attempt, err := f.phone.RetryChatItem(f.chat.meta.ID, itemID); err != nil || attempt != 0 {
		t.Fatalf("retry after done = %d err=%v, want no op", attempt, err)
	}
	f.pushChatOps(t)
	expectNoTurn(t, f.orch)
}

// TestSidecarExitMidTurnUnblocksNextItemAndSettlesTools covers a sidecar that
// dies after emitting an assistant tool_use event and before turn_end arrives:
// the notification turn-in-flight marker must clear so subsequent remote items
// start a replacement sidecar instead of deadlocking in pendingSync, and the
// unfinished tool row must settle as ToolUnknown so its spinner stops.
func TestSidecarExitMidTurnUnblocksNextItemAndSettlesTools(t *testing.T) {
	f := newExecFixtures(t)
	replacement := &fakeOrch{turns: make(chan string, 8)}
	prevStart := startSidecar
	t.Cleanup(func() { startSidecar = prevStart })
	startSidecar = func(_ context.Context, _ claude.Options) (engineSession, error) {
		return replacement, nil
	}

	const firstID = "8888888888888881"
	const secondID = "8888888888888882"
	f.appendPhoneItem(t, firstID, "run gofmt", nil)
	f.pushChatOps(t)
	expectTurn(t, f.orch, "run gofmt")
	waitChatExecState(t, f.svc, f.chat.meta.ID, firstID, "running")

	// Simulate an assistant message with an in-flight tool_use arriving before
	// the sidecar unexpectedly exits (no tool_result, no turn_end).
	rawEvent := json.RawMessage(`{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"Bash","input":{"command":"gofmt -w ."}}]}}`)
	f.ui.do(t, func() {
		f.app.onClaudeFor(f.chat, claude.Message{
			Type:  "event",
			Event: rawEvent,
		})
		if !f.app.chatTurnInFlight(f.chat) {
			t.Fatal("chatTurnInFlight = false after assistant event, want true")
		}
		f.app.onChatOrchestratorClosed(f.chat)
		if f.app.chatTurnInFlight(f.chat) {
			t.Fatal("chatTurnInFlight = true after orchestrator closed, want false")
		}
	})

	waitChatExecState(t, f.svc, f.chat.meta.ID, firstID, "error")

	// The unfinished tool row must be marked ToolUnknown in memory and on disk.
	var foundTool bool
	f.ui.do(t, func() {
		for _, item := range f.chat.items {
			if item.Kind == ChatTool && item.ID == "tool:toolu_1" {
				foundTool = true
				if item.ToolDone || !item.ToolUnknown {
					t.Fatalf("tool state = done:%v unknown:%v, want done:false unknown:true", item.ToolDone, item.ToolUnknown)
				}
			}
		}
	})
	if !foundTool {
		t.Fatal("in-flight tool row not found")
	}
	var persistedUnknown bool
	for _, item := range loadChatDocItems(t, f.svc, f.chat.meta.ID) {
		if item.Kind == ChatTool && item.ToolName == "Bash" && item.ToolUnknown {
			persistedUnknown = true
		}
	}
	if !persistedUnknown {
		t.Fatal("tool_unknown was not persisted to the chat document")
	}

	// A new remote message must start the replacement sidecar and finish cleanly.
	f.appendPhoneItem(t, secondID, "check status now", nil)
	f.pushChatOps(t)
	expectTurn(t, replacement, "check status now")
	waitChatExecState(t, f.svc, f.chat.meta.ID, secondID, "running")
	f.finishTurn(t, false)
	waitChatExecState(t, f.svc, f.chat.meta.ID, secondID, "done")
}
