package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"jijm/internal/doc"
	"jijm/internal/localsync"
)

// seedSyncWorkspaceID gives a second service the same workspace identity a
// paired device would already hold. Without it the snapshot handshake below
// would be rejected as a different workspace.
func seedSyncWorkspaceID(t *testing.T, dir, workspaceID string) {
	t.Helper()
	store, err := doc.OpenStore(dir)
	if err != nil {
		t.Fatalf("OpenStore(%q): %v", dir, err)
	}
	if err := store.SaveWorkspace(doc.NewWorkspace(workspaceID, 1762764000000)); err != nil {
		t.Fatalf("seed workspace %q: %v", dir, err)
	}
}

func mustSyncSnapshot(t *testing.T, svc *localDocsService, docID string) (json.RawMessage, doc.VV) {
	t.Helper()
	data, vv, err := svc.SyncSnapshot(docID)
	if err != nil {
		t.Fatalf("SyncSnapshot(%s): %v", docID, err)
	}
	if len(data) == 0 {
		t.Fatalf("SyncSnapshot(%s) returned no data", docID)
	}
	return data, vv
}

func mustSyncOpsSince(t *testing.T, svc *localDocsService, docID string, vv doc.VV) ([]doc.Op, bool) {
	t.Helper()
	ops, complete, err := svc.SyncOpsSince(docID, vv)
	if err != nil {
		t.Fatalf("SyncOpsSince(%s): %v", docID, err)
	}
	return ops, complete
}

func mustSyncApply(t *testing.T, svc *localDocsService, docID string, ops []doc.Op) {
	t.Helper()
	if err := svc.SyncApply(docID, ops); err != nil {
		t.Fatalf("SyncApply(%s, %d ops): %v", docID, len(ops), err)
	}
}

func mustSyncImportSnapshot(t *testing.T, svc *localDocsService, docID string, data json.RawMessage) {
	t.Helper()
	if err := svc.SyncImportSnapshot(docID, data); err != nil {
		t.Fatalf("SyncImportSnapshot(%s): %v", docID, err)
	}
}

// compactLocalDocForTest forces the compaction a threshold would trigger, so
// the test does not have to write 4096 ops. It mirrors maybeCompact*.
func compactLocalDocForTest(t *testing.T, svc *localDocsService, docID string) {
	t.Helper()
	svc.mu.Lock()
	defer svc.mu.Unlock()
	if docID == "workspace" {
		if err := svc.store.CompactWorkspace(svc.workspace); err != nil {
			t.Fatalf("CompactWorkspace: %v", err)
		}
		pending := svc.workspace.PendingOps()
		svc.workspaceOps = len(pending)
		svc.workspaceBytes = localOpsBytes(pending)
		return
	}
	chatID := strings.TrimPrefix(docID, "chat-")
	chat := svc.chats[chatID]
	if chat == nil {
		t.Fatalf("chat %s is not loaded", chatID)
	}
	if err := svc.store.CompactChat(chat); err != nil {
		t.Fatalf("CompactChat(%s): %v", chatID, err)
	}
	pending := chat.PendingOps()
	svc.chatOps[chatID] = len(pending)
	svc.chatBytes[chatID] = localOpsBytes(pending)
}

func countDeviceOps(ops []doc.Op, device string) int {
	n := 0
	for _, op := range ops {
		if op.Device == device {
			n++
		}
	}
	return n
}

// normalizedSyncProjects drops the host-name projection: the same project is
// a local project on its creator and a remote project on the peer.
func normalizedSyncProjects(projects []Project) []Project {
	out := append([]Project(nil), projects...)
	for i := range out {
		out[i].Machine = ""
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// normalizedSyncChats drops the host-name projection: the same chat is local
// on its creator and remote on the peer. HostID stays in the comparison: it
// is the binding both peers must agree on.
func normalizedSyncChats(chats []Chat) []Chat {
	out := append([]Chat(nil), chats...)
	for i := range out {
		out[i].Host = ""
	}
	return out
}

func assertSyncWorkspaceConverged(t *testing.T, a, b *localDocsService) {
	t.Helper()
	if got, want := normalizedSyncProjects(b.ProjectList()), normalizedSyncProjects(a.ProjectList()); !reflect.DeepEqual(got, want) {
		t.Fatalf("projects did not converge:\n B = %+v\n A = %+v", got, want)
	}
	if got, want := normalizedSyncChats(b.ChatList()), normalizedSyncChats(a.ChatList()); !reflect.DeepEqual(got, want) {
		t.Fatalf("chats did not converge:\n B = %+v\n A = %+v", got, want)
	}
}

func assertSyncChatItemsEqual(t *testing.T, a, b *localDocsService, chatID string) {
	t.Helper()
	want, err := a.LoadChatItems(chatID)
	if err != nil {
		t.Fatalf("LoadChatItems(%s) on A: %v", chatID, err)
	}
	got, err := b.LoadChatItems(chatID)
	if err != nil {
		t.Fatalf("LoadChatItems(%s) on B: %v", chatID, err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("chat %s items did not converge:\n B = %+v\n A = %+v", chatID, got, want)
	}
}

func mustSyncJSON(t *testing.T, value any) json.RawMessage {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal %T: %v", value, err)
	}
	return data
}

// TestSyncStoreWorkspaceAndChatConverge covers the first-sync handshake and
// both directions of incremental sync for the workspace and a chat document.
func TestSyncStoreWorkspaceAndChatConverge(t *testing.T) {
	dirA, dirB := t.TempDir(), t.TempDir()
	a := mustOpenLocalDocs(t, dirA)
	seedSyncWorkspaceID(t, dirB, a.WorkspaceID())
	b := mustOpenLocalDocs(t, dirB)

	// B already wrote its own host row. Push that op before A snapshots, as
	// the spec's first-sync handshake does, or B's vv would not be covered.
	bOps, complete := mustSyncOpsSince(t, b, "workspace", doc.VV{})
	if !complete {
		t.Fatal("B's own workspace ops were reported incomplete")
	}
	mustSyncApply(t, a, "workspace", bOps)

	projects := []Project{{
		ID: "1a2b3c4d", Name: "jijm", Path: "/Users/apple115/Develop/jijm", Created: 1762764000,
	}}
	writeLocalProjects(t, a, projects)
	const chatID = "9f8e7d6c"
	writeLocalChats(t, a, []Chat{{
		ID: chatID, Title: "sync", ProjectID: "1a2b3c4d",
		Created: 1762764001, Updated: 1762764001000,
	}})

	const item1 = "1111111111111111"
	if _, err := a.AppendChatItem(chatID, ChatItem{
		DocID: item1, Kind: ChatUser, Text: "hello", Time: time.UnixMilli(1762764002000),
	}); err != nil {
		t.Fatalf("AppendChatItem on A: %v", err)
	}

	snap, snapVV := mustSyncSnapshot(t, a, "workspace")
	mustSyncImportSnapshot(t, b, "workspace", snap)
	chatSnap, chatVV := mustSyncSnapshot(t, a, "chat-"+chatID)
	mustSyncImportSnapshot(t, b, "chat-"+chatID, chatSnap)

	assertSyncWorkspaceConverged(t, a, b)
	assertSyncChatItemsEqual(t, a, b, chatID)

	// A writes after the snapshot; B pulls the increment.
	projects = append(projects, Project{
		ID: "5e6f7a8b", Name: "site", Path: "/srv/site", Created: 1762764002,
	})
	writeLocalProjects(t, a, projects)
	ops, complete := mustSyncOpsSince(t, a, "workspace", snapVV)
	if !complete {
		t.Fatal("the workspace increment after a snapshot was reported incomplete")
	}
	mustSyncApply(t, b, "workspace", ops)

	const item2 = "2222222222222222"
	if _, err := a.AppendChatItem(chatID, ChatItem{
		DocID: item2, Kind: ChatAssistant, Text: "hi", Time: time.UnixMilli(1762764003000),
	}); err != nil {
		t.Fatalf("AppendChatItem on A: %v", err)
	}
	chatOps, complete := mustSyncOpsSince(t, a, "chat-"+chatID, chatVV)
	if !complete {
		t.Fatal("the chat increment after a snapshot was reported incomplete")
	}
	mustSyncApply(t, b, "chat-"+chatID, chatOps)

	assertSyncWorkspaceConverged(t, a, b)
	assertSyncChatItemsEqual(t, a, b, chatID)

	// B writes offline; A pulls B's ops and both sides converge.
	bProjects := normalizedSyncProjects(b.ProjectList())
	bProjects = append(bProjects, Project{
		ID: "7c8d9e0f", Name: "offline", Path: "/offline", Created: 1762764003,
	})
	writeLocalProjects(t, b, bProjects)

	const item3 = "3333333333333333"
	if _, err := b.AppendChatItem(chatID, ChatItem{
		DocID: item3, Kind: ChatUser, Text: "offline", Time: time.UnixMilli(1762764004000),
	}); err != nil {
		t.Fatalf("AppendChatItem on B: %v", err)
	}

	_, aVV := mustSyncSnapshot(t, a, "workspace")
	ops, complete = mustSyncOpsSince(t, b, "workspace", aVV)
	if !complete {
		t.Fatal("pulling B's workspace ops was reported incomplete")
	}
	mustSyncApply(t, a, "workspace", ops)

	_, aChatVV := mustSyncSnapshot(t, a, "chat-"+chatID)
	chatOps, complete = mustSyncOpsSince(t, b, "chat-"+chatID, aChatVV)
	if !complete {
		t.Fatal("pulling B's chat ops was reported incomplete")
	}
	mustSyncApply(t, a, "chat-"+chatID, chatOps)

	assertSyncWorkspaceConverged(t, a, b)
	assertSyncChatItemsEqual(t, a, b, chatID)
}

// TestSyncStoreDuplicateAndOutOfOrderApply covers a peer that sends ops ahead
// of a gap, repeats a buffered op, and finally fills the gap.
func TestSyncStoreDuplicateAndOutOfOrderApply(t *testing.T) {
	dirA, dirB := t.TempDir(), t.TempDir()
	a := mustOpenLocalDocs(t, dirA)
	seedSyncWorkspaceID(t, dirB, a.WorkspaceID())
	b := mustOpenLocalDocs(t, dirB)

	project := Project{ID: "1a2b3c4d", Name: "one", Path: "/p", Created: 1762764000}
	writeLocalProjects(t, a, []Project{project})
	project.Name = "two"
	writeLocalProjects(t, a, []Project{project})
	project.Name = "three"
	writeLocalProjects(t, a, []Project{project})

	ops, complete := mustSyncOpsSince(t, a, "workspace", doc.VV{})
	if !complete {
		t.Fatal("the full workspace log was reported incomplete")
	}
	if len(ops) != 4 {
		t.Fatalf("workspace ops = %d, want 4 (host + three project writes)", len(ops))
	}

	// The last op arrives first and must stay buffered, not materialize.
	mustSyncApply(t, b, "workspace", ops[3:])
	if got := b.ProjectList(); len(got) != 0 {
		t.Fatalf("a gap op materialized early: %+v", got)
	}

	// Repeating a buffered op must not append a second log line.
	mustSyncApply(t, b, "workspace", ops[3:])
	if got := countDeviceOps(readWorkspaceOpsFile(t, dirB), a.DeviceID()); got != 1 {
		t.Fatalf("log holds %d ops from A after a repeated gap op, want 1", got)
	}

	// Fill the gap out of order: 2, 3, then 1.
	mustSyncApply(t, b, "workspace", []doc.Op{ops[1]})
	mustSyncApply(t, b, "workspace", []doc.Op{ops[2]})
	mustSyncApply(t, b, "workspace", []doc.Op{ops[0]})

	if got := b.ProjectList(); len(got) != 1 || got[0].Name != "three" {
		t.Fatalf("projects after out-of-order apply = %+v, want the LWW winner %q", got, "three")
	}
	if got := b.workspace.VV[a.DeviceID()]; got != 4 {
		t.Fatalf("B's vv for A = %d, want 4", got)
	}
	if got := countDeviceOps(readWorkspaceOpsFile(t, dirB), a.DeviceID()); got != 4 {
		t.Fatalf("log holds %d ops from A, want 4", got)
	}

	// Applying the whole batch again changes neither state nor the log.
	mustSyncApply(t, b, "workspace", ops)
	if got := b.ProjectList(); len(got) != 1 || got[0].Name != "three" {
		t.Fatalf("projects after a duplicate batch = %+v", got)
	}
	if got := countDeviceOps(readWorkspaceOpsFile(t, dirB), a.DeviceID()); got != 4 {
		t.Fatalf("duplicate batch grew the log to %d ops from A, want 4", got)
	}

	// The same guarantees hold for a chat document. Both services need the
	// live workspace row that authorizes the chat in sync scope.
	const chatID = "9f8e7d6c"
	writeLocalChats(t, a, []Chat{{
		ID: chatID, Title: "dup", Created: 1762764001, Updated: 1762764001000,
	}})
	writeLocalChats(t, b, []Chat{{
		ID: chatID, Title: "dup", Created: 1762764001, Updated: 1762764001000,
	}})
	for _, item := range []ChatItem{
		{DocID: "aaaaaaaaaaaaaaaa", Kind: ChatUser, Text: "one", Time: time.UnixMilli(1762764002000)},
		{DocID: "bbbbbbbbbbbbbbbb", Kind: ChatAssistant, Text: "two", Time: time.UnixMilli(1762764003000)},
	} {
		if _, err := a.AppendChatItem(chatID, item); err != nil {
			t.Fatalf("AppendChatItem on A: %v", err)
		}
	}
	chatOps, complete := mustSyncOpsSince(t, a, "chat-"+chatID, doc.VV{})
	if !complete {
		t.Fatal("the full chat log was reported incomplete")
	}
	if len(chatOps) != 4 {
		t.Fatalf("chat ops = %d, want 4", len(chatOps))
	}
	for i := len(chatOps) - 1; i >= 0; i-- {
		mustSyncApply(t, b, "chat-"+chatID, []doc.Op{chatOps[i]})
	}
	assertSyncChatItemsEqual(t, a, b, chatID)
	mustSyncApply(t, b, "chat-"+chatID, chatOps)
	assertSyncChatItemsEqual(t, a, b, chatID)
	store, err := doc.OpenStore(dirB)
	if err != nil {
		t.Fatal(err)
	}
	chatLog, err := store.ReadChatOps(chatID)
	if err != nil {
		t.Fatal(err)
	}
	if got := countDeviceOps(chatLog, a.DeviceID()); got != 4 {
		t.Fatalf("chat log holds %d ops from A after duplicates, want 4", got)
	}
}

// TestSyncStoreRejectedOpIsNotLogged covers a poison op: it would buffer now
// and fail when its gap fills, so SyncApply must reject it before the log
// write and the document must still reload.
func TestSyncStoreRejectedOpIsNotLogged(t *testing.T) {
	dirA, dirB := t.TempDir(), t.TempDir()
	a := mustOpenLocalDocs(t, dirA)
	seedSyncWorkspaceID(t, dirB, a.WorkspaceID())
	b := mustOpenLocalDocs(t, dirB)

	writeLocalProjects(t, a, []Project{{
		ID: "1a2b3c4d", Name: "one", Path: "/p", Created: 1762764000,
	}})
	realOps, complete := mustSyncOpsSince(t, a, "workspace", doc.VV{})
	if !complete || len(realOps) != 2 {
		t.Fatalf("workspace ops = %d, complete=%v; want 2, true", len(realOps), complete)
	}

	bogus, err := doc.NewOp("workspace", a.DeviceID(), 3, doc.HLC{MS: time.Now().UnixMilli()},
		"bogus", map[string]any{"id": "x"})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.SyncApply("workspace", []doc.Op{bogus}); err == nil {
		t.Fatal("SyncApply accepted an unsupported op")
	}
	if got := countDeviceOps(readWorkspaceOpsFile(t, dirB), a.DeviceID()); got != 0 {
		t.Fatalf("a rejected op was written to the log (%d ops from A)", got)
	}

	mustSyncApply(t, b, "workspace", realOps)
	if got := b.ProjectList(); len(got) != 1 || got[0].ID != "1a2b3c4d" {
		t.Fatalf("projects after the real prefix = %+v", got)
	}
	if err := b.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	reopened := mustOpenLocalDocs(t, dirB)
	if got := reopened.ProjectList(); len(got) != 1 || got[0].ID != "1a2b3c4d" {
		t.Fatalf("projects after reopen = %+v", got)
	}
}

// TestSyncStoreCompactionRequiresSnapshot covers a peer too old for the
// compacted op log: OpsSince reports incomplete and the snapshot handshake
// catches it up, for the workspace and a chat document.
func TestSyncStoreCompactionRequiresSnapshot(t *testing.T) {
	dirA, dirB := t.TempDir(), t.TempDir()
	a := mustOpenLocalDocs(t, dirA)
	seedSyncWorkspaceID(t, dirB, a.WorkspaceID())
	b := mustOpenLocalDocs(t, dirB)

	// Let A cover B's own host op before it snapshots.
	bOps, _ := mustSyncOpsSince(t, b, "workspace", doc.VV{})
	mustSyncApply(t, a, "workspace", bOps)

	project := Project{ID: "1a2b3c4d", Name: "before", Path: "/p", Created: 1762764000}
	writeLocalProjects(t, a, []Project{project})
	if _, complete := mustSyncOpsSince(t, a, "workspace", doc.VV{}); !complete {
		t.Fatal("the workspace log was incomplete before compaction")
	}

	compactLocalDocForTest(t, a, "workspace")
	if _, complete := mustSyncOpsSince(t, a, "workspace", doc.VV{}); complete {
		t.Fatal("OpsSince reported a complete log after compaction dropped applied ops")
	}

	snap, snapVV := mustSyncSnapshot(t, a, "workspace")
	mustSyncImportSnapshot(t, b, "workspace", snap)
	assertSyncWorkspaceConverged(t, a, b)

	// Ops written after the snapshot are still available and complete.
	project.Name = "after"
	writeLocalProjects(t, a, []Project{project})
	increment, complete := mustSyncOpsSince(t, a, "workspace", snapVV)
	if !complete {
		t.Fatal("the post-snapshot workspace increment was reported incomplete")
	}
	mustSyncApply(t, b, "workspace", increment)
	assertSyncWorkspaceConverged(t, a, b)

	// The chat document has the same compaction contract. Both services need
	// the live workspace row that authorizes the chat in sync scope.
	const chatID = "9f8e7d6c"
	writeLocalChats(t, a, []Chat{{
		ID: chatID, Title: "compact", Created: 1762764001, Updated: 1762764001000,
	}})
	writeLocalChats(t, b, []Chat{{
		ID: chatID, Title: "compact", Created: 1762764001, Updated: 1762764001000,
	}})
	if _, err := a.AppendChatItem(chatID, ChatItem{
		DocID: "aaaaaaaaaaaaaaaa", Kind: ChatUser, Text: "before", Time: time.UnixMilli(1762764002000),
	}); err != nil {
		t.Fatalf("AppendChatItem on A: %v", err)
	}
	if _, complete := mustSyncOpsSince(t, a, "chat-"+chatID, doc.VV{}); !complete {
		t.Fatal("the chat log was incomplete before compaction")
	}
	compactLocalDocForTest(t, a, "chat-"+chatID)
	if _, complete := mustSyncOpsSince(t, a, "chat-"+chatID, doc.VV{}); complete {
		t.Fatal("chat OpsSince reported a complete log after compaction")
	}
	chatSnap, chatVV := mustSyncSnapshot(t, a, "chat-"+chatID)
	mustSyncImportSnapshot(t, b, "chat-"+chatID, chatSnap)
	if _, err := a.AppendChatItem(chatID, ChatItem{
		DocID: "bbbbbbbbbbbbbbbb", Kind: ChatAssistant, Text: "after", Time: time.UnixMilli(1762764003000),
	}); err != nil {
		t.Fatalf("AppendChatItem on A: %v", err)
	}
	chatIncrement, complete := mustSyncOpsSince(t, a, "chat-"+chatID, chatVV)
	if !complete {
		t.Fatal("the post-snapshot chat increment was reported incomplete")
	}
	mustSyncApply(t, b, "chat-"+chatID, chatIncrement)
	assertSyncChatItemsEqual(t, a, b, chatID)
}

// TestSyncStoreSnapshotImportRejectsUncoveredVV covers the stale-snapshot
// ruling: a snapshot that does not cover the receiver's vv must not touch the
// document, and pushing the receiver's ops first makes the next snapshot
// acceptable.
func TestSyncStoreSnapshotImportRejectsUncoveredVV(t *testing.T) {
	dirA, dirB := t.TempDir(), t.TempDir()
	a := mustOpenLocalDocs(t, dirA)
	seedSyncWorkspaceID(t, dirB, a.WorkspaceID())
	b := mustOpenLocalDocs(t, dirB)

	writeLocalProjects(t, a, []Project{{
		ID: "1a2b3c4d", Name: "remote", Path: "/p", Created: 1762764000,
	}})
	snap, _ := mustSyncSnapshot(t, a, "workspace")

	beforeProjects := b.ProjectList()
	_, beforeVV := mustSyncSnapshot(t, b, "workspace")
	snapshotPath := filepath.Join(dirB, "workspace.snapshot.json")
	beforeFile, err := os.ReadFile(snapshotPath)
	if err != nil {
		t.Fatalf("read B's workspace snapshot: %v", err)
	}

	err = b.SyncImportSnapshot("workspace", snap)
	if !errors.Is(err, ErrSyncSnapshotStale) {
		t.Fatalf("uncovered snapshot import = %v, want ErrSyncSnapshotStale", err)
	}
	if !errors.Is(err, doc.ErrSnapshotNotCovered) {
		t.Fatalf("uncovered snapshot import = %v, want doc.ErrSnapshotNotCovered so the engine can ack it", err)
	}
	if got := b.ProjectList(); !reflect.DeepEqual(got, beforeProjects) {
		t.Fatalf("rejected import changed the projects: %+v -> %+v", beforeProjects, got)
	}
	_, afterVV := mustSyncSnapshot(t, b, "workspace")
	if !reflect.DeepEqual(afterVV, beforeVV) {
		t.Fatalf("rejected import changed the vv: %+v -> %+v", beforeVV, afterVV)
	}
	afterFile, err := os.ReadFile(snapshotPath)
	if err != nil {
		t.Fatalf("read B's workspace snapshot after rejection: %v", err)
	}
	if !bytes.Equal(afterFile, beforeFile) {
		t.Fatal("rejected import rewrote the on-disk snapshot")
	}

	// The spec's handshake: push B's ops, then pull a covering snapshot.
	bOps, _ := mustSyncOpsSince(t, b, "workspace", doc.VV{})
	mustSyncApply(t, a, "workspace", bOps)
	snap, _ = mustSyncSnapshot(t, a, "workspace")
	mustSyncImportSnapshot(t, b, "workspace", snap)
	assertSyncWorkspaceConverged(t, a, b)
}

// TestSyncImportWorkspaceResetsHostTouch covers the imported projection: a
// peer snapshot may not carry this host's row, so the import clears the
// coalescing marker and the next touch writes the row again.
func TestSyncImportWorkspaceResetsHostTouch(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)
	snap, _ := mustSyncSnapshot(t, svc, "workspace")

	svc.mu.Lock()
	svc.lastHostTouchMS = time.Now().UnixMilli()
	svc.mu.Unlock()

	mustSyncImportSnapshot(t, svc, "workspace", snap)

	svc.mu.Lock()
	marker := svc.lastHostTouchMS
	svc.mu.Unlock()
	if marker != 0 {
		t.Fatalf("lastHostTouchMS after a workspace import = %d, want 0", marker)
	}

	before := hostOpsNamed(t, dir, localHostname())
	if err := svc.TouchLocalHost(); err != nil {
		t.Fatalf("TouchLocalHost after the import: %v", err)
	}
	if got := hostOpsNamed(t, dir, localHostname()); got != before+1 {
		t.Fatalf("host.upsert rows after the import = %d, want %d", got, before+1)
	}
}

// TestSyncStoreSnapshotImportValidatesEnvelope covers the schema, document id
// and workspace id checks, plus unknown document names on every entry point.
func TestSyncStoreSnapshotImportValidatesEnvelope(t *testing.T) {
	dirA, dirB := t.TempDir(), t.TempDir()
	a := mustOpenLocalDocs(t, dirA)
	seedSyncWorkspaceID(t, dirB, a.WorkspaceID())
	b := mustOpenLocalDocs(t, dirB)

	writeLocalProjects(t, a, []Project{{
		ID: "1a2b3c4d", Name: "p", Path: "/p", Created: 1762764000,
	}})
	const chatID = "9f8e7d6c"
	writeLocalChats(t, a, []Chat{{
		ID: chatID, Title: "envelope", Created: 1762764001, Updated: 1762764001000,
	}})
	writeLocalChats(t, b, []Chat{{
		ID: chatID, Title: "envelope", Created: 1762764001, Updated: 1762764001000,
	}})
	if _, err := a.AppendChatItem(chatID, ChatItem{
		DocID: "aaaaaaaaaaaaaaaa", Kind: ChatUser, Text: "hi", Time: time.UnixMilli(1762764002000),
	}); err != nil {
		t.Fatalf("AppendChatItem on A: %v", err)
	}
	// Make A's workspace snapshot cover B's own host op.
	bOps, _ := mustSyncOpsSince(t, b, "workspace", doc.VV{})
	mustSyncApply(t, a, "workspace", bOps)

	snap, _ := mustSyncSnapshot(t, a, "workspace")
	var workspace doc.Workspace
	if err := json.Unmarshal(snap, &workspace); err != nil {
		t.Fatalf("decode workspace snapshot: %v", err)
	}
	badSchema := workspace
	badSchema.Schema = doc.Schema + 1
	if err := b.SyncImportSnapshot("workspace", mustSyncJSON(t, badSchema)); err == nil {
		t.Fatal("a workspace snapshot with the wrong schema was accepted")
	}
	badID := workspace
	badID.WorkspaceID = "ffffffffffffffff"
	if err := b.SyncImportSnapshot("workspace", mustSyncJSON(t, badID)); err == nil {
		t.Fatal("a workspace snapshot with a different workspace id was accepted")
	}

	chatSnap, _ := mustSyncSnapshot(t, a, "chat-"+chatID)
	var chat doc.ChatDoc
	if err := json.Unmarshal(chatSnap, &chat); err != nil {
		t.Fatalf("decode chat snapshot: %v", err)
	}
	badChat := chat
	badChat.ChatID = "0a1b2c3d"
	if err := b.SyncImportSnapshot("chat-"+chatID, mustSyncJSON(t, badChat)); err == nil {
		t.Fatal("a chat snapshot with a different chat id was accepted")
	}
	badChatSchema := chat
	badChatSchema.Schema = doc.Schema + 1
	if err := b.SyncImportSnapshot("chat-"+chatID, mustSyncJSON(t, badChatSchema)); err == nil {
		t.Fatal("a chat snapshot with the wrong schema was accepted")
	}

	if _, _, err := b.SyncSnapshot("bogus"); !errors.Is(err, ErrSyncUnknownDocument) {
		t.Fatalf("SyncSnapshot(bogus) = %v, want ErrSyncUnknownDocument", err)
	}
	if _, _, err := b.SyncOpsSince("bogus", nil); !errors.Is(err, ErrSyncUnknownDocument) {
		t.Fatalf("SyncOpsSince(bogus) = %v, want ErrSyncUnknownDocument", err)
	}
	if err := b.SyncApply("bogus", nil); !errors.Is(err, ErrSyncUnknownDocument) {
		t.Fatalf("SyncApply(bogus) = %v, want ErrSyncUnknownDocument", err)
	}
	if err := b.SyncImportSnapshot("bogus", snap); !errors.Is(err, ErrSyncUnknownDocument) {
		t.Fatalf("SyncImportSnapshot(bogus) = %v, want ErrSyncUnknownDocument", err)
	}
}

// TestSelectSyncOpsRequiresContiguousRange covers a log hole above the peer's
// next sequence: checking only peerVV+1 reports complete and silently drops an
// applied op, so every sequence through the local vv must be present.
func TestSelectSyncOpsRequiresContiguousRange(t *testing.T) {
	logOps := []doc.Op{
		{Device: "dev-a", Seq: 1},
		{Device: "dev-a", Seq: 2},
		{Device: "dev-a", Seq: 4},
		{Device: "dev-a", Seq: 5},
	}
	localVV := doc.VV{"dev-a": 5}

	ops, complete := selectSyncOps(logOps, localVV, doc.VV{})
	if complete {
		t.Fatal("a log with seq 3 missing was reported complete")
	}
	if len(ops) != 4 {
		t.Fatalf("selected ops = %d, want all 4 log ops", len(ops))
	}

	// peerVV+1 (seq 2) is present, but seq 3 is not: the peer would skip it.
	ops, complete = selectSyncOps(logOps, localVV, doc.VV{"dev-a": 1})
	if complete {
		t.Fatal("a hole above peerVV+1 was reported complete")
	}
	if len(ops) != 3 {
		t.Fatalf("selected ops = %d, want seq 2, 4 and 5", len(ops))
	}

	// Once the peer is past the hole the remaining range is contiguous.
	ops, complete = selectSyncOps(logOps, localVV, doc.VV{"dev-a": 3})
	if !complete {
		t.Fatal("a contiguous tail was reported incomplete")
	}
	if len(ops) != 2 || ops[0].Seq != 4 || ops[1].Seq != 5 {
		t.Fatalf("selected ops = %+v, want seq 4 and 5", ops)
	}
}

// TestSyncOpsSinceDetectsLogHole simulates an op that applied but whose append
// failed: the document's vv is ahead of a log with a hole. OpsSince must report
// incomplete so the caller sends a snapshot instead of silently skipping the
// applied op.
func TestSyncOpsSinceDetectsLogHole(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)

	project := Project{ID: "1a2b3c4d", Name: "one", Path: "/p", Created: 1762764000}
	writeLocalProjects(t, svc, []Project{project})
	project.Name = "two"
	writeLocalProjects(t, svc, []Project{project})

	ops := readWorkspaceOpsFile(t, dir)
	if len(ops) != 3 {
		t.Fatalf("workspace log holds %d ops, want 3", len(ops))
	}
	// Drop the middle op from the log, as a failed append after a successful
	// apply would leave it.
	hole := ops[1]
	var buf bytes.Buffer
	for _, op := range ops {
		if op.Device == hole.Device && op.Seq == hole.Seq {
			continue
		}
		data, err := json.Marshal(op)
		if err != nil {
			t.Fatalf("marshal op: %v", err)
		}
		buf.Write(data)
		buf.WriteByte('\n')
	}
	if err := os.WriteFile(filepath.Join(dir, "workspace.ops.jsonl"), buf.Bytes(), 0600); err != nil {
		t.Fatalf("rewrite workspace log: %v", err)
	}

	selected, complete, err := svc.SyncOpsSince("workspace", doc.VV{})
	if err != nil {
		t.Fatalf("SyncOpsSince: %v", err)
	}
	if complete {
		t.Fatalf("SyncOpsSince reported complete with seq %d missing (selected %d ops)",
			hole.Seq, len(selected))
	}

	// The engine must plan a snapshot, not a delta, for a peer that has only
	// the first op.
	store := newLocalSyncStore(svc, false)
	engine := localsync.New(store, svc.WorkspaceID(), svc.DeviceID())
	hello := localsync.Hello{
		Schema:      doc.Schema,
		WorkspaceID: svc.WorkspaceID(),
		DeviceID:    "peer-device",
		Docs:        map[string]doc.VV{"workspace": {svc.DeviceID(): 1}},
	}
	msg, err := localsync.NewMessage(localsync.TypeHello, hello)
	if err != nil {
		t.Fatalf("build hello: %v", err)
	}
	out, err := engine.Handle(msg)
	if err != nil {
		t.Fatalf("handle hello: %v", err)
	}
	if len(out) != 1 || out[0].Type != localsync.TypePlan {
		t.Fatalf("hello response = %v, want one plan", out)
	}
	var plan localsync.Plan
	if err := out[0].Decode(&plan); err != nil {
		t.Fatalf("decode plan: %v", err)
	}
	for _, pd := range plan.Docs {
		if pd.Doc != "workspace" {
			continue
		}
		if pd.Mode != localsync.ModeSnapshot {
			t.Fatalf("workspace plan mode = %q, want %q for a log hole",
				pd.Mode, localsync.ModeSnapshot)
		}
		return
	}
	t.Fatal("plan does not name the workspace document")
}

// TestSyncStoreUnknownChatIsNotMaterialized covers the scope rule: a chat
// document id without a live workspace row must never be loaded, snapshotted
// or written by the sync seam.
func TestSyncStoreUnknownChatIsNotMaterialized(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)
	const chatID = "bogus1"
	docID := "chat-" + chatID

	if _, _, err := svc.SyncSnapshot(docID); !errors.Is(err, ErrSyncUnknownDocument) {
		t.Fatalf("SyncSnapshot(%s) = %v, want ErrSyncUnknownDocument", docID, err)
	}
	if _, _, err := svc.SyncOpsSince(docID, doc.VV{}); !errors.Is(err, ErrSyncUnknownDocument) {
		t.Fatalf("SyncOpsSince(%s) = %v, want ErrSyncUnknownDocument", docID, err)
	}
	op, err := doc.NewOp(docID, "peer-device", 1, doc.HLC{MS: 1}, "item.add", map[string]any{
		"id": "1111111111111111", "kind": "user", "author": "peer-device", "created_ms": int64(1),
	})
	if err != nil {
		t.Fatalf("build op: %v", err)
	}
	if err := svc.SyncApply(docID, []doc.Op{op}); !errors.Is(err, ErrSyncUnknownDocument) {
		t.Fatalf("SyncApply(%s) = %v, want ErrSyncUnknownDocument", docID, err)
	}
	chat := doc.NewChatDoc(chatID)
	if err := svc.SyncImportSnapshot(docID, mustSyncJSON(t, chat)); !errors.Is(err, ErrSyncUnknownDocument) {
		t.Fatalf("SyncImportSnapshot(%s) = %v, want ErrSyncUnknownDocument", docID, err)
	}

	svc.mu.Lock()
	_, loaded := svc.chats[chatID]
	svc.mu.Unlock()
	if loaded {
		t.Fatal("an unknown chat id was materialized in memory")
	}
	for _, suffix := range []string{".snapshot.json", ".snapshot.json.bak", ".ops.jsonl"} {
		if _, err := os.Stat(filepath.Join(dir, "chat-"+chatID+suffix)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("an unknown chat id created chat-%s%s", chatID, suffix)
		}
	}
}

// TestSyncStoreKnownChatNeedsLiveWorkspaceRow covers the positive side: a chat
// with a live workspace row syncs, and a tombstoned row makes reads report the
// typed deleted error.
func TestSyncStoreKnownChatNeedsLiveWorkspaceRow(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)
	const chatID = "9f8e7d6c"
	writeLocalChats(t, svc, []Chat{{
		ID: chatID, Title: "known", Created: 1762764000, Updated: 1762764001000,
	}})
	appendChatText(t, svc, chatID, "1111111111111111", ChatUser, "hello")

	if _, _, err := svc.SyncSnapshot("chat-" + chatID); err != nil {
		t.Fatalf("SyncSnapshot of a known chat: %v", err)
	}
	if _, _, err := svc.SyncOpsSince("chat-"+chatID, doc.VV{}); err != nil {
		t.Fatalf("SyncOpsSince of a known chat: %v", err)
	}

	writeLocalChats(t, svc, nil) // chat.delete
	if _, _, err := svc.SyncSnapshot("chat-" + chatID); !errors.Is(err, ErrSyncDeletedDocument) {
		t.Fatalf("SyncSnapshot of a deleted chat = %v, want ErrSyncDeletedDocument", err)
	}
	if _, _, err := svc.SyncOpsSince("chat-"+chatID, doc.VV{}); !errors.Is(err, ErrSyncDeletedDocument) {
		t.Fatalf("SyncOpsSince of a deleted chat = %v, want ErrSyncDeletedDocument", err)
	}
	chat := doc.NewChatDoc(chatID)
	if err := svc.SyncImportSnapshot("chat-"+chatID, mustSyncJSON(t, chat)); !errors.Is(err, ErrSyncDeletedDocument) {
		t.Fatalf("SyncImportSnapshot of a deleted chat = %v, want ErrSyncDeletedDocument", err)
	}

	// A peer that still plans the tombstoned chat must not kill the session:
	// the engine acknowledges with an empty vector.
	engine := localsync.New(newLocalSyncStore(svc, false), svc.WorkspaceID(), svc.DeviceID())
	msg, err := localsync.NewMessage(localsync.TypePull, localsync.Pull{Doc: "chat-" + chatID})
	if err != nil {
		t.Fatalf("build pull: %v", err)
	}
	out, err := engine.Handle(msg)
	if err != nil {
		t.Fatalf("pull of a deleted chat failed the session: %v", err)
	}
	if len(out) != 1 || out[0].Type != localsync.TypeAck {
		t.Fatalf("pull of a deleted chat = %v, want one ack", out)
	}
	var ack localsync.Ack
	if err := out[0].Decode(&ack); err != nil {
		t.Fatalf("decode ack: %v", err)
	}
	if len(ack.VV) != 0 {
		t.Fatalf("deleted chat ack vv = %v, want empty", ack.VV)
	}
}

// TestSyncHelloAnnouncingUnknownChatCreatesNothing covers a peer that
// announces a chat this workspace has no row for: the plan must leave it out
// (workspace first, healthy chats included) and nothing may be materialized.
func TestSyncHelloAnnouncingUnknownChatCreatesNothing(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)
	const knownChat = "9f8e7d6c"
	writeLocalChats(t, svc, []Chat{{
		ID: knownChat, Title: "known", Created: 1762764000, Updated: 1762764001000,
	}})
	appendChatText(t, svc, knownChat, "1111111111111111", ChatUser, "hello")

	engine := localsync.New(newLocalSyncStore(svc, false), svc.WorkspaceID(), svc.DeviceID())
	hello := localsync.Hello{
		Schema:      doc.Schema,
		WorkspaceID: svc.WorkspaceID(),
		DeviceID:    "peer-device",
		Docs: map[string]doc.VV{
			"workspace":         {},
			"chat-bogus1":       {"peer-device": 1},
			"chat-" + knownChat: {},
		},
	}
	msg, err := localsync.NewMessage(localsync.TypeHello, hello)
	if err != nil {
		t.Fatalf("build hello: %v", err)
	}
	out, err := engine.Handle(msg)
	if err != nil {
		t.Fatalf("hello with an unknown chat: %v", err)
	}
	if len(out) != 1 || out[0].Type != localsync.TypePlan {
		t.Fatalf("hello response = %v, want one plan", out)
	}
	var plan localsync.Plan
	if err := out[0].Decode(&plan); err != nil {
		t.Fatalf("decode plan: %v", err)
	}
	if len(plan.Docs) == 0 || plan.Docs[0].Doc != "workspace" {
		t.Fatalf("plan docs = %+v, want workspace first", plan.Docs)
	}
	seen := make(map[string]bool, len(plan.Docs))
	bogusIndex := -1
	for i, pd := range plan.Docs {
		seen[pd.Doc] = true
		if pd.Doc == "chat-bogus1" {
			bogusIndex = i
			if pd.Mode != localsync.ModeSnapshot {
				t.Fatalf("unknown chat plan mode = %q, want a snapshot", pd.Mode)
			}
		}
	}
	if !seen["chat-"+knownChat] {
		t.Fatalf("the plan left out the known chat: %+v", plan.Docs)
	}
	if bogusIndex == 0 {
		t.Fatalf("plan docs = %+v, want the workspace before any chat", plan.Docs)
	}

	svc.mu.Lock()
	_, loaded := svc.chats["bogus1"]
	svc.mu.Unlock()
	if loaded {
		t.Fatal("the hello materialized an unknown chat")
	}
	if _, err := os.Stat(filepath.Join(dir, "chat-bogus1.snapshot.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the hello created a file for an unknown chat")
	}
}

// TestSyncUnreadableChatDoesNotBlockSession covers one damaged chat document:
// the adapter must not announce it, and hello/plan must still serve the
// workspace and the healthy chats.
func TestSyncUnreadableChatDoesNotBlockSession(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)
	const (
		healthyChat = "aaaaaaaa"
		corruptChat = "bbbbbbbb"
	)
	writeLocalChats(t, svc, []Chat{
		{ID: healthyChat, Title: "healthy", Created: 1762764000, Updated: 1762764000000},
		{ID: corruptChat, Title: "corrupt", Created: 1762764001, Updated: 1762764001000},
	})
	appendChatText(t, svc, healthyChat, "1111111111111111", ChatUser, "healthy")
	appendChatText(t, svc, corruptChat, "2222222222222222", ChatUser, "corrupt")
	if err := svc.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	// A malformed line in the middle of the op log makes the document
	// unreadable at open.
	if err := os.WriteFile(filepath.Join(dir, "chat-"+corruptChat+".ops.jsonl"),
		[]byte("{not json}\n"), 0600); err != nil {
		t.Fatalf("corrupt chat log: %v", err)
	}

	reopened := mustOpenLocalDocs(t, dir)
	if _, err := reopened.StartupChatExecScan(); err != nil {
		t.Fatalf("StartupChatExecScan: %v", err)
	}
	if reopened.LoadWarning() == nil {
		t.Fatal("the corrupt chat did not produce a load warning")
	}
	store := newLocalSyncStore(reopened, false)
	ids, err := store.Docs()
	if err != nil {
		t.Fatalf("Docs: %v", err)
	}
	want := []string{"workspace", "chat-" + healthyChat}
	if !reflect.DeepEqual(ids, want) {
		t.Fatalf("Docs = %v, want %v", ids, want)
	}

	engine := localsync.New(store, reopened.WorkspaceID(), reopened.DeviceID())
	msg, err := engine.HelloMessage()
	if err != nil {
		t.Fatalf("hello with an unreadable chat: %v", err)
	}
	var hello localsync.Hello
	if err := msg.Decode(&hello); err != nil {
		t.Fatalf("decode hello: %v", err)
	}
	if _, ok := hello.Docs["chat-"+corruptChat]; ok {
		t.Fatal("the hello announced an unreadable chat")
	}
	if _, ok := hello.Docs["chat-"+healthyChat]; !ok {
		t.Fatal("the hello left out the healthy chat")
	}
	if _, ok := hello.Docs["workspace"]; !ok {
		t.Fatal("the hello left out the workspace")
	}

	peerHello := localsync.Hello{
		Schema:      doc.Schema,
		WorkspaceID: reopened.WorkspaceID(),
		DeviceID:    "peer-device",
		Docs: map[string]doc.VV{
			"workspace":           {},
			"chat-" + corruptChat: {"peer-device": 1},
			"chat-" + healthyChat: {},
		},
	}
	planMsg, err := localsync.NewMessage(localsync.TypeHello, peerHello)
	if err != nil {
		t.Fatalf("build peer hello: %v", err)
	}
	out, err := engine.Handle(planMsg)
	if err != nil {
		t.Fatalf("plan with an unreadable chat: %v", err)
	}
	var plan localsync.Plan
	if err := out[0].Decode(&plan); err != nil {
		t.Fatalf("decode plan: %v", err)
	}
	seen := make(map[string]bool, len(plan.Docs))
	for _, pd := range plan.Docs {
		seen[pd.Doc] = true
	}
	if seen["chat-"+corruptChat] {
		t.Fatal("the plan requested an unreadable chat")
	}
	if !seen["workspace"] || !seen["chat-"+healthyChat] {
		t.Fatalf("the plan dropped a healthy document: %+v", plan.Docs)
	}
}

// TestSyncDeletedChatPrunesDocument covers spec 8.3 on the receiving side: a
// remote chat.delete removes the chat document, its backup and its op log, and
// late item ops for the deleted chat are ignored rather than recreating it.
func TestSyncDeletedChatPrunesDocument(t *testing.T) {
	dirA, dirB := t.TempDir(), t.TempDir()
	a := mustOpenLocalDocs(t, dirA)
	seedSyncWorkspaceID(t, dirB, a.WorkspaceID())
	b := mustOpenLocalDocs(t, dirB)

	// Let A's first workspace snapshot cover B's own host op.
	bOps, _ := mustSyncOpsSince(t, b, "workspace", doc.VV{})
	mustSyncApply(t, a, "workspace", bOps)

	const chatID = "9f8e7d6c"
	writeLocalChats(t, a, []Chat{{
		ID: chatID, Title: "doomed", Created: 1762764001, Updated: 1762764001000,
	}})
	appendChatText(t, a, chatID, "1111111111111111", ChatUser, "before delete")

	snap, snapVV := mustSyncSnapshot(t, a, "workspace")
	mustSyncImportSnapshot(t, b, "workspace", snap)
	chatSnap, _ := mustSyncSnapshot(t, a, "chat-"+chatID)
	mustSyncImportSnapshot(t, b, "chat-"+chatID, chatSnap)
	// Importing a second time rewrites the snapshot through its .bak, so the
	// delete must remove a real backup too.
	mustSyncImportSnapshot(t, b, "chat-"+chatID, chatSnap)
	assertSyncChatItemsEqual(t, a, b, chatID)

	chatFiles := []string{
		filepath.Join(dirB, "chat-"+chatID+".snapshot.json"),
		filepath.Join(dirB, "chat-"+chatID+".snapshot.json.bak"),
		filepath.Join(dirB, "chat-"+chatID+".ops.jsonl"),
	}
	for _, path := range chatFiles {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("expected %s before the delete: %v", filepath.Base(path), err)
		}
	}

	// A deletes the chat. The tombstone travels as a workspace op.
	writeLocalChats(t, a, nil)
	ops, complete := mustSyncOpsSince(t, a, "workspace", snapVV)
	if !complete {
		t.Fatal("the workspace delete increment was reported incomplete")
	}
	mustSyncApply(t, b, "workspace", ops)

	b.mu.Lock()
	_, loaded := b.chats[chatID]
	b.mu.Unlock()
	if loaded {
		t.Fatal("the deleted chat stayed loaded in memory")
	}
	for _, path := range chatFiles {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("chat delete left %s behind", filepath.Base(path))
		}
	}
	if _, _, err := b.SyncSnapshot("chat-" + chatID); !errors.Is(err, ErrSyncDeletedDocument) {
		t.Fatalf("SyncSnapshot of a deleted chat = %v, want ErrSyncDeletedDocument", err)
	}

	// Late item ops for the deleted chat are ignored: no file, no items.
	lateAdd, err := doc.NewOp("chat-"+chatID, "late-device", 1, doc.HLC{MS: 5},
		"item.add", map[string]any{
			"id": "2222222222222222", "kind": "user", "author": "late-device", "created_ms": int64(5),
		})
	if err != nil {
		t.Fatalf("build late item.add: %v", err)
	}
	lateText, err := doc.NewOp("chat-"+chatID, "late-device", 2, doc.HLC{MS: 6},
		"item.text", map[string]any{"id": "2222222222222222", "text": "late"})
	if err != nil {
		t.Fatalf("build late item.text: %v", err)
	}
	if err := b.SyncApply("chat-"+chatID, []doc.Op{lateAdd, lateText}); err != nil {
		t.Fatalf("late ops for a deleted chat = %v, want nil", err)
	}
	for _, path := range chatFiles {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("late ops recreated %s", filepath.Base(path))
		}
	}
	items, err := b.LoadChatItems(chatID)
	if err != nil {
		t.Fatalf("LoadChatItems(%s): %v", chatID, err)
	}
	if len(items) != 0 {
		t.Fatalf("late ops appeared in LoadChatItems: %+v", items)
	}

	// The same pruning runs after a workspace snapshot import. Create a second
	// chat, sync it, delete it, and catch B up with a snapshot instead of ops.
	const chat2ID = "8e7d6c5b"
	writeLocalChats(t, a, []Chat{{
		ID: chat2ID, Title: "doomed too", Created: 1762764002, Updated: 1762764002000,
	}})
	_, bVV := mustSyncSnapshot(t, b, "workspace")
	increment, complete := mustSyncOpsSince(t, a, "workspace", bVV)
	if !complete {
		t.Fatal("the second chat's workspace increment was reported incomplete")
	}
	mustSyncApply(t, b, "workspace", increment)
	chat2Snap, _ := mustSyncSnapshot(t, a, "chat-"+chat2ID)
	mustSyncImportSnapshot(t, b, "chat-"+chat2ID, chat2Snap)

	writeLocalChats(t, a, nil) // delete chat2
	snap2, _ := mustSyncSnapshot(t, a, "workspace")
	mustSyncImportSnapshot(t, b, "workspace", snap2)

	for _, suffix := range []string{".snapshot.json", ".snapshot.json.bak", ".ops.jsonl"} {
		if _, err := os.Stat(filepath.Join(dirB, "chat-"+chat2ID+suffix)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("workspace snapshot import left chat-%s%s behind", chat2ID, suffix)
		}
	}
	if _, _, err := b.SyncSnapshot("chat-" + chat2ID); !errors.Is(err, ErrSyncDeletedDocument) {
		t.Fatalf("SyncSnapshot of the snapshot-deleted chat = %v, want ErrSyncDeletedDocument", err)
	}
}
