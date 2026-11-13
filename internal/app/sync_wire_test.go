package app

import (
	"errors"
	"strings"
	"testing"
	"time"

	"jijm/internal/doc"
	"jijm/internal/localsync"
)

func syncHelloForTest(t *testing.T, workspaceID, deviceID string) localsync.Message {
	t.Helper()
	msg, err := localsync.NewMessage(localsync.TypeHello, localsync.Hello{
		Schema:      doc.Schema,
		WorkspaceID: workspaceID,
		DeviceID:    deviceID,
		Docs:        map[string]doc.VV{},
	})
	if err != nil {
		t.Fatalf("build hello: %v", err)
	}
	return msg
}

// TestSyncWithoutLocalDocumentsReportsUnavailable covers the supported
// degraded start (another jijm owns the docs directory): the sync method must
// answer with a clear error, never panic.
func TestSyncWithoutLocalDocumentsReportsUnavailable(t *testing.T) {
	a := New("")
	_, err := a.Sync("phone-device", []localsync.Message{syncHelloForTest(t, "workspace-1", "phone-device")})
	if err == nil || !strings.Contains(err.Error(), "local documents unavailable") {
		t.Fatalf("Sync without local docs = %v, want local documents unavailable", err)
	}
}

// TestSyncRefreshesLocalHost covers last-seen: a device that syncs keeps its
// host row current in the workspace document.
func TestSyncRefreshesLocalHost(t *testing.T) {
	a, svc, _, _ := newChatDocsHarness(t)
	hostID := svc.DeviceID()
	svc.mu.Lock()
	host := svc.workspace.Hosts[hostID]
	if host == nil {
		svc.mu.Unlock()
		t.Fatal("local host missing after open")
	}
	stale := host.LastSeenMS - 5000
	host.LastSeenMS = stale
	// The harness's open already counts as a fresh touch; a zero marker
	// represents a sync arriving when the coalescing window has expired.
	svc.lastHostTouchMS = 0
	svc.mu.Unlock()

	out, err := a.Sync("phone-device", []localsync.Message{
		syncHelloForTest(t, svc.WorkspaceID(), "phone-device"),
	})
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if len(out) != 1 || out[0].Type != localsync.TypePlan {
		t.Fatalf("sync response = %v, want one plan", out)
	}
	svc.mu.Lock()
	host = svc.workspace.Hosts[hostID]
	name, kind, lastSeen := host.Name, host.Kind, host.LastSeenMS
	svc.mu.Unlock()
	if lastSeen <= stale {
		t.Fatalf("host last_seen = %d, want newer than %d", lastSeen, stale)
	}
	if name != localHostname() || kind != pairingHostKindForTest() {
		t.Fatalf("host = %q/%q, want %q/%q", name, kind, localHostname(), pairingHostKindForTest())
	}
}

// TestSyncCoalescesLocalHostRefresh covers the op-log bound: the phone sends
// one sync batch per document, so the sync path may write at most one
// host.upsert per localHostTouchEvery instead of one per batch.
func TestSyncCoalescesLocalHostRefresh(t *testing.T) {
	a, svc, _, dir := newChatDocsHarness(t)
	hostID := svc.DeviceID()
	svc.mu.Lock()
	svc.lastHostTouchMS = 0
	svc.mu.Unlock()

	hello := func() {
		t.Helper()
		out, err := a.Sync("phone-device", []localsync.Message{
			syncHelloForTest(t, svc.WorkspaceID(), "phone-device"),
		})
		if err != nil {
			t.Fatalf("Sync: %v", err)
		}
		if len(out) != 1 || out[0].Type != localsync.TypePlan {
			t.Fatalf("sync response = %v, want one plan", out)
		}
	}
	lastSeen := func() int64 {
		t.Helper()
		svc.mu.Lock()
		defer svc.mu.Unlock()
		host := svc.workspace.Hosts[hostID]
		if host == nil {
			t.Fatal("local host missing")
		}
		return host.LastSeenMS
	}

	hello()
	afterFirst := hostOpsNamed(t, dir, localHostname())
	if afterFirst < 2 {
		t.Fatalf("host.upsert rows after the open and one batch = %d, want at least 2", afterFirst)
	}
	firstSeen := lastSeen()

	// A second batch right away is the same round (one batch per document):
	// it must not write another row or move last_seen.
	hello()
	if got := hostOpsNamed(t, dir, localHostname()); got != afterFirst {
		t.Fatalf("host.upsert rows after a second immediate batch = %d, want %d", got, afterFirst)
	}
	if got := lastSeen(); got != firstSeen {
		t.Fatalf("last_seen after the coalesced batch = %d, want the first batch's %d", got, firstSeen)
	}

	// Once the window has expired the next batch writes exactly one row.
	svc.mu.Lock()
	svc.lastHostTouchMS = time.Now().UnixMilli() - localHostTouchEvery.Milliseconds() - 1
	svc.mu.Unlock()
	hello()
	if got := hostOpsNamed(t, dir, localHostname()); got != afterFirst+1 {
		t.Fatalf("host.upsert rows after the window expired = %d, want %d", got, afterFirst+1)
	}
	// The row count above proves the refresh ran. last_seen is written from the
	// wall clock, so the refresh can land in the same millisecond as the open
	// write; require monotonicity, not a strict increase.
	if got := lastSeen(); got < firstSeen {
		t.Fatalf("last_seen after the due refresh = %d, want at least %d", got, firstSeen)
	}
}

// TestSyncRejectsAnotherWorkspace covers identity: an engine created for this
// workspace returns the typed mismatch instead of touching documents.
func TestSyncRejectsAnotherWorkspace(t *testing.T) {
	a, svc, _, _ := newChatDocsHarness(t)
	// A non-empty host never joins another workspace (spec 7.2).
	writeLocalProjects(t, svc, []Project{{
		ID: "1a2b3c4d", Name: "local", Path: "/local", Created: 1762764000,
	}})
	_, err := a.Sync("phone-device", []localsync.Message{
		syncHelloForTest(t, "0123456789abcdef", "phone-device"),
	})
	var mismatch *localsync.WorkspaceError
	if !errors.As(err, &mismatch) {
		t.Fatalf("Sync with another workspace = %v, want *localsync.WorkspaceError", err)
	}
	if mismatch.Local != svc.WorkspaceID() {
		t.Fatalf("mismatch local = %q, want %q", mismatch.Local, svc.WorkspaceID())
	}
}

// TestSyncedItemAndChatSendRunOnce covers the merge between document sync and
// the live send path: a user item that arrived through sync keeps its single
// row when the same item id is sent again, and the host executes it once.
func TestSyncedItemAndChatSendRunOnce(t *testing.T) {
	a, svc, c, _ := newChatDocsHarness(t)
	writeLocalChats(t, svc, []Chat{{
		ID: c.meta.ID, Title: c.meta.Title, Created: c.meta.Created, Updated: c.meta.Updated,
	}})

	const itemID = "0123456789abcdef"
	const text = "offline ping"

	// A phone's own document: one queued user item under its document id.
	phone := mustOpenLocalDocs(t, t.TempDir())
	writeLocalChats(t, phone, []Chat{{
		ID: c.meta.ID, Title: c.meta.Title, Created: c.meta.Created, Updated: c.meta.Updated,
	}})
	appendChatText(t, phone, c.meta.ID, itemID, ChatUser, text)
	ops, complete, err := phone.SyncOpsSince("chat-"+c.meta.ID, doc.VV{})
	if err != nil || !complete {
		t.Fatalf("phone SyncOpsSince: complete=%v err=%v", complete, err)
	}
	push, err := localsync.NewMessage(localsync.TypePush, localsync.Push{
		Doc: "chat-" + c.meta.ID, Ops: ops,
	})
	if err != nil {
		t.Fatalf("build push: %v", err)
	}
	if _, err := a.Sync("phone-device", []localsync.Message{push}); err != nil {
		t.Fatalf("sync phone item: %v", err)
	}

	// The projection a loaded document would give the host.
	c.items = loadChatDocItems(t, svc, c.meta.ID)
	if len(c.items) != 1 || c.items[0].DocID != itemID || c.items[0].Text != text {
		t.Fatalf("synced rows = %+v, want the phone item", c.items)
	}

	orch := &fakeOrch{turns: make(chan string, 2)}
	c.orch = orch
	a.post = func(fn func()) { fn() }

	if err := a.Send(c.meta.ID, text, itemID, nil); err != nil {
		t.Fatalf("Send synced item: %v", err)
	}
	select {
	case got := <-orch.turns:
		if got != text {
			t.Fatalf("turn = %q, want %q", got, text)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the synced item never reached the orchestrator")
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		state, exists, err := svc.ChatItemExec(c.meta.ID, itemID)
		if err == nil && exists && state == "done" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("exec state = %q exists=%v err=%v, want done", state, exists, err)
		}
		time.Sleep(5 * time.Millisecond)
	}

	// A repeated send of the same document item must not run it again.
	if err := a.Send(c.meta.ID, text, itemID, nil); err != nil {
		t.Fatalf("re-send synced item: %v", err)
	}
	select {
	case got := <-orch.turns:
		t.Fatalf("the same item ran twice: %q", got)
	case <-time.After(200 * time.Millisecond):
	}

	items := loadChatDocItems(t, svc, c.meta.ID)
	rows := 0
	for _, item := range items {
		if item.DocID == itemID {
			rows++
		}
	}
	if rows != 1 || len(items) != 1 {
		t.Fatalf("document rows = %+v, want one synced item", items)
	}
}
