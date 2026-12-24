package app

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"jijm/internal/model"
	"jijm/internal/remote"
)

// recordingHostClient is a fake core.PairedClient standing behind a
// hand-built remoteChatLink: it records every RPC (method + params) and
// can be told to fail a method, so pending-write flushing can be observed
// without a real host backend.
type recordingHostClient struct {
	mu    sync.Mutex
	calls []struct {
		method string
		params map[string]any
	}
	errByMethod map[string]error
	done        chan struct{}
}

func newRecordingHostClient() *recordingHostClient {
	return &recordingHostClient{errByMethod: make(map[string]error), done: make(chan struct{})}
}

func (f *recordingHostClient) Call(_ context.Context, method string, params, _ any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	copied := make(map[string]any, len(params.(map[string]any)))
	for k, v := range params.(map[string]any) {
		copied[k] = v
	}
	f.calls = append(f.calls, struct {
		method string
		params map[string]any
	}{method: method, params: copied})
	return f.errByMethod[method]
}

func (f *recordingHostClient) Close() error { return nil }

func (f *recordingHostClient) Done() <-chan struct{} { return f.done }

func (f *recordingHostClient) Events() <-chan model.RemoteEvent { return nil }

func (f *recordingHostClient) Hello() (model.ServerHello, bool) {
	return model.ServerHello{}, false
}

func (f *recordingHostClient) Err() error { return nil }

func (f *recordingHostClient) setErr(method string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err == nil {
		delete(f.errByMethod, method)
		return
	}
	f.errByMethod[method] = err
}

// callsFor returns copies of the recorded params for one method.
func (f *recordingHostClient) callsFor(method string) []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []map[string]any
	for _, call := range f.calls {
		if call.method == method {
			out = append(out, call.params)
		}
	}
	return out
}

const (
	pendingLocalHostID = "1111111111111111"
	pendingBoundHostID = "2222222222222222"
	pendingBoundChatID = "abcdef21"
	pendingLocalChatID = "abcdef22"
	pendingOtherChatID = "abcdef23"
)

// pendingWritesFixture is an App on a test UI loop with a real projection
// store and two hand-built host links (this machine's local host and one
// bound remote host) backed by recording fake clients. The bound chat
// rides the bound link, the local chat the local link, and a third chat
// stays active so deletes never take the fresh-default path.
type pendingWritesFixture struct {
	app         *App
	loop        *testUILoop
	store       *projectionStore
	cacheDir    string
	fakeLocal   *recordingHostClient
	fakeBound   *recordingHostClient
	localLink   *remoteChatLink
	boundLink   *remoteChatLink
	boundChat   *chatState
	localChat   *chatState
	otherChatID string
}

func newPendingWritesFixture(t *testing.T, localState, boundState remoteChatState) *pendingWritesFixture {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("JIJM_SETTINGS", filepath.Join(dir, "conf", "settings.json"))
	t.Setenv("JIJM_DOCS", "")

	cacheDir := filepath.Join(dir, "cache")
	store, err := openProjectionStore(cacheDir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	metas := []Chat{
		{ID: pendingBoundChatID, Title: "绑定会话", ProjectID: "p1", HostID: pendingBoundHostID, Role: ChatRoleUser},
		{ID: pendingLocalChatID, Title: "本机会话", ProjectID: "p1", HostID: pendingLocalHostID, Role: ChatRoleUser},
		{ID: pendingOtherChatID, Title: "别的会话", ProjectID: "p1", HostID: pendingLocalHostID, Role: ChatRoleUser},
	}
	for _, meta := range metas {
		if err := store.CreateChatRow(meta); err != nil {
			t.Fatal(err)
		}
	}
	loaded, version, err := LoadChats(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	result, err := SaveChats(ctx, store, loaded, version, loaded)
	if err != nil {
		t.Fatal(err)
	}

	a := New("")
	loop := newTestUILoop(a)
	f := &pendingWritesFixture{
		app: a, loop: loop, store: store, cacheDir: cacheDir,
		fakeLocal: newRecordingHostClient(), fakeBound: newRecordingHostClient(),
		otherChatID: pendingOtherChatID,
	}
	t.Cleanup(func() {
		loop.stop()
		if f.store != nil {
			_ = f.store.Close()
		}
	})

	mkChat := func(meta Chat) *chatState {
		c := newChatState(meta.Title, meta.ProjectID)
		c.meta = meta
		return c
	}
	f.boundChat = mkChat(metas[0])
	f.localChat = mkChat(metas[1])
	other := mkChat(metas[2])

	loop.do(t, func() {
		a.localDocs = store
		a.projection = store
		a.localHostEndpoint = &localHostEndpoint{HostID: pendingLocalHostID, WorkspaceID: "ws-pending"}
		a.projects = []Project{{ID: "p1", Name: "Project One", Path: filepath.Join(dir, "p1")}}
		a.chats = []*chatState{f.boundChat, f.localChat, other}
		a.activeChatID = pendingOtherChatID
		a.chatsLoaded = true
		a.chatsVersion = result.Version
		a.chatsBaseline = cloneChats(result.Items)

		localLink := &remoteChatLink{
			app:    a,
			state:  localState,
			record: remoteHostRecord{HostID: pendingLocalHostID, WorkspaceID: "ws-pending", Local: true},
		}
		localLink.storeClient(f.fakeLocal)
		boundLink := &remoteChatLink{
			app:    a,
			state:  boundState,
			record: remoteHostRecord{HostID: pendingBoundHostID, WorkspaceID: "ws-pending"},
		}
		boundLink.storeClient(f.fakeBound)
		f.localLink = localLink
		f.boundLink = boundLink
		a.remoteChats = map[string]*remoteChatLink{
			pendingLocalHostID: localLink,
			pendingBoundHostID: boundLink,
		}
	})
	return f
}

// seedOutbox queues n unsent user messages for a chat directly in the
// projection store, the way appendChatItem would have.
func (f *pendingWritesFixture) seedOutbox(t *testing.T, chatID string, n int) []string {
	t.Helper()
	var ids []string
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("seed%013d", i)
		seedLegacyOutboxRow(t, f.store, projectionOutboxEntry{
			ID: id, ChatID: chatID, HostID: pendingBoundHostID,
			ItemID: outboxItemPrefix + id, Text: "排队消息",
			CreatedMS: 1762764001000 + int64(i), State: outboxQueued,
		})
		ids = append(ids, id)
	}
	return ids
}

// waitChatsSaved blocks until no saveChats goroutine owns the document,
// so a fixture can close/reopen the store without racing an in-flight
// save callback on the UI loop.
func (f *pendingWritesFixture) waitChatsSaved(t *testing.T) {
	t.Helper()
	waitFor(t, "chat save to settle", 5*time.Second, func() bool {
		var saving bool
		f.loop.do(t, func() { saving = f.app.chatsSaving })
		return !saving
	})
}

func (f *pendingWritesFixture) pendingDeletes() []string {
	return f.store.PendingDocDeletes()
}

func (f *pendingWritesFixture) pendingPresentations() []pendingPresentation {
	return f.store.PendingPresentations()
}

// TestDeleteChatSendsDocDeleteToLocalHostAndDropsOutbox covers the live
// tombstone path: deleting a local chat while its host is online sends
// chat.doc_delete with the right chat_id to the local host link, and the
// chat's queued outbox message is discarded with the row.
func TestDeleteChatSendsDocDeleteToLocalHostAndDropsOutbox(t *testing.T) {
	f := newPendingWritesFixture(t, remoteChatOnline, remoteChatOffline)
	f.seedOutbox(t, pendingLocalChatID, 1)
	if entries := f.store.OutboxForChat(pendingLocalChatID); len(entries) != 1 {
		t.Fatalf("seeded outbox = %d entries, want 1", len(entries))
	}

	f.loop.do(t, func() { f.app.deleteChat(pendingLocalChatID) })

	if entries := f.store.OutboxForChat(pendingLocalChatID); len(entries) != 0 {
		t.Fatalf("outbox survived the delete: %+v", entries)
	}
	waitFor(t, "chat.doc_delete reaches the local host", 5*time.Second, func() bool {
		return len(f.fakeLocal.callsFor("chat.doc_delete")) == 1
	})
	call := f.fakeLocal.callsFor("chat.doc_delete")[0]
	if call["chat_id"] != pendingLocalChatID {
		t.Fatalf("chat.doc_delete params = %+v, want chat_id %q", call, pendingLocalChatID)
	}
	if ids := f.pendingDeletes(); len(ids) != 0 {
		t.Fatalf("delivered tombstone stayed queued: %v", ids)
	}
	var gone bool
	f.loop.do(t, func() { gone = f.app.chatByID(pendingLocalChatID) == nil })
	if !gone {
		t.Fatal("the deleted chat is still in the local list")
	}
}

// TestDeleteChatOfflineQueuesTombstoneAndFlushesWhenHostReturns covers
// the offline tombstone path: the chat id lands in the durable
// pending_doc_deletes queue (across a store restart), then a link
// coming online — via postOpen, the same hook the outbox flush uses —
// delivers it and empties the queue.
func TestDeleteChatOfflineQueuesTombstoneAndFlushesWhenHostReturns(t *testing.T) {
	f := newPendingWritesFixture(t, remoteChatOffline, remoteChatOffline)
	f.seedOutbox(t, pendingLocalChatID, 1)

	f.loop.do(t, func() { f.app.deleteChat(pendingLocalChatID) })
	f.waitChatsSaved(t)

	if ids := f.pendingDeletes(); len(ids) != 1 || ids[0] != pendingLocalChatID {
		t.Fatalf("pending_doc_deletes = %v, want [%s]", ids, pendingLocalChatID)
	}
	if calls := f.fakeLocal.callsFor("chat.doc_delete"); len(calls) != 0 {
		t.Fatalf("offline delete called the host %d times, want 0", len(calls))
	}
	if entries := f.store.OutboxForChat(pendingLocalChatID); len(entries) != 0 {
		t.Fatalf("outbox survived the offline delete: %+v", entries)
	}

	// Restart the projection store: the tombstone queue is durable.
	if err := f.store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := openProjectionStore(f.cacheDir)
	if err != nil {
		t.Fatal(err)
	}
	f.loop.do(t, func() {
		f.store = reopened
		f.app.projection = reopened
		f.app.localDocs = reopened
	})
	if ids := f.pendingDeletes(); len(ids) != 1 || ids[0] != pendingLocalChatID {
		t.Fatalf("pending_doc_deletes after restart = %v, want [%s]", ids, pendingLocalChatID)
	}

	// The link comes online through postOpen, which flushes the queue.
	f.loop.do(t, func() { f.localLink.postOpen(f.fakeLocal, 1) })
	waitFor(t, "queued chat.doc_delete flushes on online", 5*time.Second, func() bool {
		return len(f.fakeLocal.callsFor("chat.doc_delete")) == 1
	})
	if got := f.fakeLocal.callsFor("chat.doc_delete")[0]["chat_id"]; got != pendingLocalChatID {
		t.Fatalf("flushed chat.doc_delete chat_id = %v, want %q", got, pendingLocalChatID)
	}
	waitFor(t, "tombstone queue empties after flush", 5*time.Second, func() bool {
		return len(f.pendingDeletes()) == 0
	})
}

// TestArchiveWhileBoundHostOfflineQueuesPresentationAndFlushesOnOnline
// covers the offline archive path: no rollback, the presentation waits
// in pending_presentations, and the bound host's next online transition
// delivers it.
func TestArchiveWhileBoundHostOfflineQueuesPresentationAndFlushesOnOnline(t *testing.T) {
	f := newPendingWritesFixture(t, remoteChatOnline, remoteChatOffline)

	var changed bool
	var err error
	f.loop.do(t, func() {
		changed, err = f.app.setChatArchived(f.boundChat, true, archiveTestTime)
	})
	if err != nil || !changed {
		t.Fatalf("offline setChatArchived = (%v, %v), want (true, nil)", changed, err)
	}
	var stamp int64
	f.loop.do(t, func() { stamp = f.boundChat.meta.ArchivedAt })
	if stamp != archiveTestTime.UnixMilli() {
		t.Fatalf("offline archive ArchivedAt = %d, want %d (no rollback)", stamp, archiveTestTime.UnixMilli())
	}
	pending := f.pendingPresentations()
	if len(pending) != 1 || pending[0].ChatID != pendingBoundChatID || pending[0].Archived == nil || !*pending[0].Archived {
		t.Fatalf("pending_presentations = %+v, want one archived entry for %s", pending, pendingBoundChatID)
	}
	if calls := f.fakeBound.callsFor("chat.presentation"); len(calls) != 0 {
		t.Fatalf("offline archive called the bound host %d times, want 0", len(calls))
	}

	f.loop.do(t, func() { f.boundLink.postOpen(f.fakeBound, 1) })
	waitFor(t, "queued presentation flushes on online", 5*time.Second, func() bool {
		return len(f.fakeBound.callsFor("chat.presentation")) == 1
	})
	call := f.fakeBound.callsFor("chat.presentation")[0]
	if call["chat_id"] != pendingBoundChatID || call["archived"] != true {
		t.Fatalf("flushed chat.presentation params = %+v, want chat_id %q archived true", call, pendingBoundChatID)
	}
	waitFor(t, "presentation queue empties after flush", 5*time.Second, func() bool {
		return len(f.pendingPresentations()) == 0
	})
}

// TestRenameWhileBoundHostOfflineQueuesPresentation covers the rename
// entry point sharing the archive logic: an offline rename lands
// locally, queues its title, and never rolls back.
func TestRenameWhileBoundHostOfflineQueuesPresentation(t *testing.T) {
	f := newPendingWritesFixture(t, remoteChatOnline, remoteChatOffline)

	var ok bool
	f.loop.do(t, func() { ok = f.app.renameChat(pendingBoundChatID, "离线改名") })
	if !ok {
		t.Fatal("offline renameChat returned false")
	}
	var title string
	f.loop.do(t, func() { title = f.boundChat.meta.Title })
	if title != "离线改名" {
		t.Fatalf("offline rename title = %q, want 离线改名 (no rollback)", title)
	}
	pending := f.pendingPresentations()
	if len(pending) != 1 || pending[0].ChatID != pendingBoundChatID || pending[0].Title == nil || *pending[0].Title != "离线改名" {
		t.Fatalf("pending_presentations = %+v, want one title entry for %s", pending, pendingBoundChatID)
	}

	f.loop.do(t, func() { f.boundLink.postOpen(f.fakeBound, 1) })
	waitFor(t, "queued rename flushes on online", 5*time.Second, func() bool {
		return len(f.fakeBound.callsFor("chat.presentation")) == 1
	})
	if got := f.fakeBound.callsFor("chat.presentation")[0]["title"]; got != "离线改名" {
		t.Fatalf("flushed chat.presentation title = %v, want 离线改名", got)
	}
}

// TestArchiveOnlineTransientFailureQueuesWithoutRollback covers the
// online-but-failing host: a transient chat.presentation error queues
// the archive instead of reverting it, and a later flush delivers it.
func TestArchiveOnlineTransientFailureQueuesWithoutRollback(t *testing.T) {
	f := newPendingWritesFixture(t, remoteChatOnline, remoteChatOnline)
	f.fakeBound.setErr("chat.presentation", errors.New("connection reset"))

	var changed bool
	var err error
	f.loop.do(t, func() {
		changed, err = f.app.setChatArchived(f.boundChat, true, archiveTestTime)
	})
	if err != nil || !changed {
		t.Fatalf("setChatArchived = (%v, %v)", changed, err)
	}
	waitFor(t, "transient failure queues the presentation", 5*time.Second, func() bool {
		return len(f.pendingPresentations()) == 1
	})
	var stamp int64
	f.loop.do(t, func() { stamp = f.boundChat.meta.ArchivedAt })
	if stamp != archiveTestTime.UnixMilli() {
		t.Fatalf("transient failure rolled the archive back: ArchivedAt = %d", stamp)
	}

	// The host recovers; the next flush delivers the queued change.
	f.fakeBound.setErr("chat.presentation", nil)
	f.loop.do(t, func() { f.app.flushPendingHostWrites(pendingBoundHostID, f.boundLink) })
	waitFor(t, "queued presentation delivers after recovery", 5*time.Second, func() bool {
		return len(f.fakeBound.callsFor("chat.presentation")) >= 2 && len(f.pendingPresentations()) == 0
	})
}

// TestClassifyPresentationFailure pins the failure taxonomy: only an
// explicit refusal rolls back, unsupported/a draft unknown_chat drops
// silently, and everything else queues for the next online transition.
func TestClassifyPresentationFailure(t *testing.T) {
	proto := func(code string) error { return &remote.ProtocolError{Code: code, Message: code} }
	cases := []struct {
		name   string
		err    error
		exempt bool
		want   presentationFailure
	}{
		{"generic error queues", errors.New("connection reset"), false, presentationFailurePending},
		{"busy queues", proto("busy"), false, presentationFailurePending},
		{"not_ready queues", proto("not_ready"), false, presentationFailurePending},
		{"internal queues", proto("internal"), false, presentationFailurePending},
		{"unsupported drops", proto("unsupported"), false, presentationFailureDrop},
		{"unknown_chat draft drops", proto("unknown_chat"), true, presentationFailureDrop},
		{"unknown_chat with rows queues", proto("unknown_chat"), false, presentationFailurePending},
		{"bad_request rolls back", proto("bad_request"), false, presentationFailureRollback},
		{"chat_refused rolls back", proto("chat_refused"), false, presentationFailureRollback},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := classifyPresentationFailure(tc.err, tc.exempt); got != tc.want {
				t.Fatalf("classifyPresentationFailure(%v, exempt=%v) = %v, want %v", tc.err, tc.exempt, got, tc.want)
			}
		})
	}
}

// TestDeleteConfirmationImpactCountsUnsentOutboxMessages pins the
// confirmation copy: queued-but-unsent messages are named (and only
// those), while a chat with nothing queued keeps the old empty impact.
func TestDeleteConfirmationImpactCountsUnsentOutboxMessages(t *testing.T) {
	f := newPendingWritesFixture(t, remoteChatOnline, remoteChatOffline)
	ids := f.seedOutbox(t, pendingBoundChatID, 3)
	if len(ids) != 3 {
		t.Fatalf("seeded outbox ids = %v, want 3", ids)
	}
	if _, err := f.store.db.Exec(`UPDATE outbox SET state = ? WHERE id = ?`, outboxSent, ids[0]); err != nil {
		t.Fatal(err)
	} // one of the three already went out

	var impact string
	f.loop.do(t, func() {
		f.app.requestDeleteChatFrom(pendingBoundChatID, "")
		impact = f.app.confirmDialog.impact
	})
	if impact != "含 2 条未发送消息，将一并放弃" {
		t.Fatalf("delete impact = %q, want %q", impact, "含 2 条未发送消息，将一并放弃")
	}

	f.loop.do(t, func() {
		f.app.requestDeleteChatFrom(pendingOtherChatID, "")
		impact = f.app.confirmDialog.impact
	})
	if impact != "" {
		t.Fatalf("delete impact with nothing queued = %q, want empty (unchanged copy)", impact)
	}
}

// TestPendingHostWriteQueuesSurviveRestart pins the durable queues at
// the store level: both survive a reopen, doc deletes dedupe, and
// removals drop exactly their entry.
func TestPendingHostWriteQueuesSurviveRestart(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "cache")
	store, err := openProjectionStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	store.AddPendingDocDelete(pendingBoundChatID)
	store.AddPendingDocDelete(pendingBoundChatID) // idempotent
	store.AddPendingDocDelete(pendingLocalChatID)
	archived := true
	title := "改名"
	store.AddPendingPresentation(pendingPresentation{ChatID: pendingBoundChatID, Archived: &archived})
	store.AddPendingPresentation(pendingPresentation{ChatID: pendingBoundChatID, Title: &title})
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := openProjectionStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if ids := reopened.PendingDocDeletes(); len(ids) != 2 || ids[0] != pendingBoundChatID || ids[1] != pendingLocalChatID {
		t.Fatalf("pending_doc_deletes after restart = %v", ids)
	}
	pending := reopened.PendingPresentations()
	if len(pending) != 2 {
		t.Fatalf("pending_presentations after restart = %+v, want 2", pending)
	}
	reopened.RemovePendingDocDelete(pendingBoundChatID)
	reopened.RemovePendingPresentation(pending[0])
	if ids := reopened.PendingDocDeletes(); len(ids) != 1 || ids[0] != pendingLocalChatID {
		t.Fatalf("pending_doc_deletes after remove = %v", ids)
	}
	if pending := reopened.PendingPresentations(); len(pending) != 1 || pending[0].Title == nil || *pending[0].Title != "改名" {
		t.Fatalf("pending_presentations after remove = %+v", pending)
	}
}
