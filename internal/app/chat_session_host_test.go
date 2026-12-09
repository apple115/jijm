package app

import (
	"encoding/json"
	"testing"
	"time"

	"jijm/internal/doc"
)

// sessionHostProjectID and sessionHostChatID are the ids from the confirmed
// cross-host bug: a Work project owned by a remote Linux host whose chat row
// a replica wrote with its own host binding.
const (
	sessionHostProjectID = "6af8fec1"
	sessionHostChatID    = "1c2d3e4f"
)

// importSessionStamp records a chat.session op written by hostID, the way a
// row synced from the host arrives: the session field carries the writer's
// device, which names the host that owns the transcript.
func importSessionStamp(t *testing.T, svc *localDocsService, chatID, hostID, sessionID string) {
	t.Helper()
	hlc := doc.HLC{MS: time.Now().Add(time.Minute).UnixMilli()}
	op, err := doc.NewOp("workspace", hostID, 1, hlc, "chat.session",
		map[string]any{"id": chatID, "session_id": sessionID})
	if err != nil {
		t.Fatalf("NewOp: %v", err)
	}
	if err := svc.ImportWorkspaceOps([]doc.Op{op}); err != nil {
		t.Fatalf("ImportWorkspaceOps: %v", err)
	}
}

// seedStaleSessionRow reproduces the bad row: the chat is written before its
// project is known, so this replica's missing-row fallback binds it here, and
// the session stamp still names the remote host that created it.
func seedStaleSessionRow(t *testing.T, svc *localDocsService, hostID, sessionID string) {
	t.Helper()
	writeLocalChats(t, svc, []Chat{{
		ID: sessionHostChatID, Title: "上传了", ProjectID: sessionHostProjectID,
		HostID: svc.DeviceID(),
	}})
	writeTestProjects(t, svc, []Project{{
		ID: sessionHostProjectID, Name: "Work", Path: "/home/u/Work", HostID: hostID,
	}})
	importSessionStamp(t, svc, sessionHostChatID, hostID, sessionID)
}

// lastChatSessionOp returns the last chat.session op naming id.
func lastChatSessionOp(t *testing.T, dir, id string) (chatSessionOp, bool) {
	t.Helper()
	var found chatSessionOp
	ok := false
	for _, op := range readWorkspaceOpsFile(t, dir) {
		if op.Type != "chat.session" {
			continue
		}
		var payload chatSessionOp
		if err := json.Unmarshal(op.Payload, &payload); err != nil {
			t.Fatalf("decode chat.session: %v", err)
		}
		if payload.ID == id {
			found, ok = payload, true
		}
	}
	return found, ok
}

// TestRepairChatSessionHostsMovesRowToSessionOwner is the recovery for the
// confirmed bug: the session's device stamp names the remote host, the chat's
// project is live on that host, and the row still says this machine. The
// repair writes one chat.upsert, so a second call has nothing left to do.
func TestRepairChatSessionHostsMovesRowToSessionOwner(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)
	const sessionID = "193ac939-e3b1-4503-a20a-aab1b7163257"
	seedStaleSessionRow(t, svc, remoteHostTestID, sessionID)
	if got := workspaceChatHostID(t, svc, sessionHostChatID); got != svc.DeviceID() {
		t.Fatalf("seeded host = %q, want the local device %q", got, svc.DeviceID())
	}
	flushLocalDocs(t, svc)
	before := len(readWorkspaceOpsFile(t, dir))

	repaired, err := svc.RepairChatSessionHosts()
	if err != nil {
		t.Fatalf("RepairChatSessionHosts: %v", err)
	}
	if repaired != 1 {
		t.Fatalf("repaired = %d, want 1", repaired)
	}
	if got := workspaceChatHostID(t, svc, sessionHostChatID); got != remoteHostTestID {
		t.Fatalf("workspace chat host = %q, want the session owner %q", got, remoteHostTestID)
	}
	chats := svc.ChatList()
	if len(chats) != 1 || chats[0].HostID != remoteHostTestID {
		t.Fatalf("projected chats = %+v, want the host repaired", chats)
	}
	flushLocalDocs(t, svc)
	ops := readWorkspaceOpsFile(t, dir)
	if len(ops) != before+1 {
		t.Fatalf("workspace ops = %d, want one repair op", len(ops)-before)
	}
	var payload localChatUpsert
	if err := json.Unmarshal(ops[len(ops)-1].Payload, &payload); err != nil {
		t.Fatalf("decode the repair op: %v", err)
	}
	if ops[len(ops)-1].Type != "chat.upsert" || payload.ID != sessionHostChatID ||
		payload.HostID == nil || *payload.HostID != remoteHostTestID {
		t.Fatalf("the repair op = %+v %+v", ops[len(ops)-1], payload)
	}

	repaired, err = svc.RepairChatSessionHosts()
	if err != nil || repaired != 0 {
		t.Fatalf("second run repaired %d, err %v; want a no-op", repaired, err)
	}
	if after := len(readWorkspaceOpsFile(t, dir)); after != len(ops) {
		t.Fatalf("the second run wrote %d ops", after-len(ops))
	}
}

// TestRepairChatSessionHostsLeavesOtherRowsAlone covers the rows the repair
// must not touch: no session, a session written here, a session owned by a
// host the project is not bound to, a projectless chat, and a chat whose
// project row has not synced.
func TestRepairChatSessionHostsLeavesOtherRowsAlone(t *testing.T) {
	const missingProjectID = "0badf00d"
	cases := []struct {
		name  string
		setup func(t *testing.T, svc *localDocsService)
	}{
		{
			name: "no session",
			setup: func(t *testing.T, svc *localDocsService) {
				writeLocalChats(t, svc, []Chat{{
					ID: sessionHostChatID, Title: "Work", ProjectID: sessionHostProjectID,
					HostID: svc.DeviceID(),
				}})
				writeTestProjects(t, svc, []Project{{
					ID: sessionHostProjectID, Name: "Work", Path: "/home/u/Work", HostID: remoteHostTestID,
				}})
			},
		},
		{
			name: "session written here",
			setup: func(t *testing.T, svc *localDocsService) {
				writeLocalChats(t, svc, []Chat{{
					ID: sessionHostChatID, Title: "Work", ProjectID: sessionHostProjectID,
					SessionID: "sess-local", HostID: svc.DeviceID(),
				}})
				writeTestProjects(t, svc, []Project{{
					ID: sessionHostProjectID, Name: "Work", Path: "/home/u/Work", HostID: remoteHostTestID,
				}})
			},
		},
		{
			name: "session owner is not the project host",
			setup: func(t *testing.T, svc *localDocsService) {
				writeLocalChats(t, svc, []Chat{{
					ID: sessionHostChatID, Title: "Work", ProjectID: sessionHostProjectID,
					HostID: svc.DeviceID(),
				}})
				writeTestProjects(t, svc, []Project{{
					ID: sessionHostProjectID, Name: "Work", Path: "/home/u/Work", HostID: otherHostTestID,
				}})
				importSessionStamp(t, svc, sessionHostChatID, remoteHostTestID, "sess-other")
			},
		},
		{
			name: "projectless chat",
			setup: func(t *testing.T, svc *localDocsService) {
				writeLocalChats(t, svc, []Chat{{
					ID: sessionHostChatID, Title: "chat 1", HostID: svc.DeviceID(),
				}})
				importSessionStamp(t, svc, sessionHostChatID, remoteHostTestID, "sess-remote")
			},
		},
		{
			name: "project row missing",
			setup: func(t *testing.T, svc *localDocsService) {
				writeLocalChats(t, svc, []Chat{{
					ID: sessionHostChatID, Title: "Work", ProjectID: missingProjectID,
					HostID: svc.DeviceID(),
				}})
				importSessionStamp(t, svc, sessionHostChatID, remoteHostTestID, "sess-remote")
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			svc := mustOpenLocalDocs(t, dir)
			tc.setup(t, svc)
			before := len(readWorkspaceOpsFile(t, dir))

			repaired, err := svc.RepairChatSessionHosts()
			if err != nil {
				t.Fatalf("RepairChatSessionHosts: %v", err)
			}
			if repaired != 0 {
				t.Fatalf("repaired = %d, want 0", repaired)
			}
			if got := workspaceChatHostID(t, svc, sessionHostChatID); got != svc.DeviceID() {
				t.Fatalf("workspace chat host = %q, want it untouched at the local device", got)
			}
			if after := len(readWorkspaceOpsFile(t, dir)); after != before {
				t.Fatalf("the repair wrote %d ops", after-before)
			}
		})
	}
}

// TestCreateChatRowFollowsTheProjectHost covers the missing-row fallback: a
// replica that never saw the chat row must bind a project chat to the
// project's host, whatever its in-memory binding says. Projectless and
// unknown-project chats keep the binding they were given.
func TestCreateChatRowFollowsTheProjectHost(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)
	writeTestHost(t, svc, remoteHostTestID, "VPS")
	writeTestProjects(t, svc, []Project{{
		ID: sessionHostProjectID, Name: "Work", Path: "/srv/work", HostID: remoteHostTestID,
	}})

	if err := svc.CreateChatRow(Chat{
		ID: sessionHostChatID, Title: "Work", ProjectID: sessionHostProjectID, HostID: svc.DeviceID(),
	}); err != nil {
		t.Fatalf("CreateChatRow: %v", err)
	}
	if got := workspaceChatHostID(t, svc, sessionHostChatID); got != remoteHostTestID {
		t.Fatalf("remote project chat host = %q, want %q", got, remoteHostTestID)
	}

	// A local project (its host is this device) overrides a stale remote hint.
	writeTestProjects(t, svc, []Project{
		{ID: sessionHostProjectID, Name: "Work", Path: "/srv/work", HostID: remoteHostTestID},
		{ID: "7b1c2d3e", Name: "Local", Path: "/Users/u/Local"},
	})
	if err := svc.CreateChatRow(Chat{
		ID: "2d3e4f50", Title: "Local", ProjectID: "7b1c2d3e", HostID: remoteHostTestID,
	}); err != nil {
		t.Fatalf("CreateChatRow: %v", err)
	}
	if got := workspaceChatHostID(t, svc, "2d3e4f50"); got != svc.DeviceID() {
		t.Fatalf("local project chat host = %q, want the local device %q", got, svc.DeviceID())
	}

	// An unknown project keeps the caller's binding; a repair restores the
	// real one once the project row syncs.
	if err := svc.CreateChatRow(Chat{
		ID: "3e4f5061", Title: "Early", ProjectID: "9f9f9f9f", HostID: remoteHostTestID,
	}); err != nil {
		t.Fatalf("CreateChatRow: %v", err)
	}
	if got := workspaceChatHostID(t, svc, "3e4f5061"); got != remoteHostTestID {
		t.Fatalf("unknown project chat host = %q, want the caller's binding", got)
	}
	if err := svc.CreateChatRow(Chat{ID: "4f506172", Title: "chat 1"}); err != nil {
		t.Fatalf("CreateChatRow: %v", err)
	}
	if got := workspaceChatHostID(t, svc, "4f506172"); got != svc.DeviceID() {
		t.Fatalf("projectless chat host = %q, want the local device", got)
	}
}

// TestNewChatRowInChatListFollowsTheProjectHost covers the same rule on the
// list write a replica without the row uses: the new row takes the project
// host, not the stale binding that replica carries in memory.
func TestNewChatRowInChatListFollowsTheProjectHost(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)
	writeTestHost(t, svc, remoteHostTestID, "VPS")
	writeTestProjects(t, svc, []Project{
		{ID: sessionHostProjectID, Name: "Work", Path: "/srv/work", HostID: remoteHostTestID},
		{ID: "7b1c2d3e", Name: "Local", Path: "/Users/u/Local"},
	})

	writeLocalChats(t, svc, []Chat{
		{ID: sessionHostChatID, Title: "Work", ProjectID: sessionHostProjectID, HostID: svc.DeviceID()},
		{ID: "2d3e4f50", Title: "Local", ProjectID: "7b1c2d3e", HostID: remoteHostTestID},
	})

	if got := workspaceChatHostID(t, svc, sessionHostChatID); got != remoteHostTestID {
		t.Fatalf("remote project chat host = %q, want %q", got, remoteHostTestID)
	}
	if got := workspaceChatHostID(t, svc, "2d3e4f50"); got != svc.DeviceID() {
		t.Fatalf("local project chat host = %q, want the local device %q", got, svc.DeviceID())
	}
}

// TestRebindChatHostClearsSessionOnMove proves an explicit move does not
// carry the old host's transcript id: the row moves and chat.session empties.
func TestRebindChatHostClearsSessionOnMove(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)
	writeTestHost(t, svc, remoteHostTestID, "VPS")
	writeLocalChats(t, svc, []Chat{{
		ID: sessionHostChatID, Title: "chat", SessionID: "sess-old-host", HostID: remoteHostTestID,
	}})

	if err := svc.RebindChatHost(sessionHostChatID, svc.DeviceID()); err != nil {
		t.Fatalf("RebindChatHost: %v", err)
	}
	flushLocalDocs(t, svc)
	if got := workspaceChatHostID(t, svc, sessionHostChatID); got != svc.DeviceID() {
		t.Fatalf("workspace chat host = %q, want the local device", got)
	}
	payload, ok := lastChatSessionOp(t, dir, sessionHostChatID)
	if !ok || payload.SessionID != "" {
		t.Fatalf("chat.session op = %+v, found %v; want the session cleared", payload, ok)
	}
	for _, chat := range svc.ChatList() {
		if chat.ID == sessionHostChatID && chat.SessionID != "" {
			t.Fatalf("projected session = %q, want empty", chat.SessionID)
		}
	}
}

// TestRebindProjectHostClearsMovedChatSession covers the project move: every
// chat that actually follows the project loses the old host's session id.
func TestRebindProjectHostClearsMovedChatSession(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)
	writeTestHost(t, svc, remoteHostTestID, "VPS")
	writeTestHost(t, svc, otherHostTestID, "Studio")
	// The rows are written before the project so each keeps the explicit
	// binding it carries; the project then arrives bound to the VPS.
	writeLocalChats(t, svc, []Chat{
		{ID: sessionHostChatID, Title: "own", ProjectID: sessionHostProjectID, SessionID: "sess-moved", HostID: remoteHostTestID},
		{ID: "2d3e4f50", Title: "elsewhere", ProjectID: sessionHostProjectID, SessionID: "sess-stays", HostID: otherHostTestID},
	})
	writeTestProjects(t, svc, []Project{{
		ID: sessionHostProjectID, Name: "Work", Path: "/srv/work", HostID: remoteHostTestID,
	}})

	moved, err := svc.RebindProjectHost(sessionHostProjectID, svc.DeviceID())
	if err != nil {
		t.Fatalf("RebindProjectHost: %v", err)
	}
	if len(moved) != 1 || moved[0] != sessionHostChatID {
		t.Fatalf("moved = %+v, want only the following chat", moved)
	}
	flushLocalDocs(t, svc)
	payload, ok := lastChatSessionOp(t, dir, sessionHostChatID)
	if !ok || payload.SessionID != "" {
		t.Fatalf("moved chat session op = %+v, found %v; want it cleared", payload, ok)
	}
	if payload, ok := lastChatSessionOp(t, dir, "2d3e4f50"); ok && payload.SessionID == "" {
		t.Fatal("a chat bound to another host lost its session")
	}
	if got := workspaceChatHostID(t, svc, sessionHostChatID); got != svc.DeviceID() {
		t.Fatalf("moved chat host = %q, want the local device", got)
	}
}

// TestApplyChatHostBindingClearsSessionOnHostChange covers the in-memory
// half: the row write clears the document, and the runtime drops the id the
// next local start would otherwise resume.
func TestApplyChatHostBindingClearsSessionOnHostChange(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)
	a := New("")
	a.localDocs = svc
	c := &chatState{meta: Chat{
		ID: sessionHostChatID, Title: "chat", HostID: svc.DeviceID(), SessionID: "sess-old-host",
	}}
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	a.sessionID = "sess-old-host"
	a.restoreSessionID = "sess-old-host"

	a.applyChatHostBinding(c, remoteHostTestID)

	if c.meta.HostID != remoteHostTestID || c.meta.Host != remoteHostTestID {
		t.Fatalf("chat binding after the move = (%q, %q)", c.meta.HostID, c.meta.Host)
	}
	if c.meta.SessionID != "" {
		t.Fatalf("chat session = %q, want it cleared on a host change", c.meta.SessionID)
	}
	if a.sessionID != "" {
		t.Fatalf("live session = %q, want it cleared", a.sessionID)
	}
	if a.restoreSessionID != "" {
		t.Fatalf("legacy session = %q, want it cleared", a.restoreSessionID)
	}
}

// TestAdoptChatMetasStopsSidecarWhenRowMovesRemote covers the synced row that
// re-creates the bad binding: the runtime must stop the local sidecar instead
// of letting it claim remote work. The session is left for the repair to
// judge, because the row may be moving back to its session's owner.
func TestAdoptChatMetasStopsSidecarWhenRowMovesRemote(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)
	a := New("")
	a.localDocs = svc
	a.post = func(func()) {}
	c := &chatState{meta: Chat{
		ID: sessionHostChatID, Title: "chat", HostID: svc.DeviceID(), SessionID: "sess-keep",
	}}
	c.orch = &fakeOrch{}
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	sent := c.meta

	remote := sent
	remote.HostID = remoteHostTestID
	remote.Host = "VPS"
	a.adoptChatMetas([]Chat{remote}, []Chat{sent})

	if c.meta.HostID != remoteHostTestID {
		t.Fatalf("chat host after the sync = %q, want %q", c.meta.HostID, remoteHostTestID)
	}
	if c.orch != nil || c.orchStarting {
		t.Fatal("a local sidecar kept running after the row moved to a remote host")
	}
	if c.meta.SessionID != "sess-keep" {
		t.Fatalf("session = %q, want it left to the session-host repair", c.meta.SessionID)
	}
}

// TestOnLocalDocumentChangedRepairsSessionHostsBeforePump covers the sync
// path: the repair runs inside the workspace-change handler, before the
// executor scan that could claim a queued turn on the wrong host.
func TestOnLocalDocumentChangedRepairsSessionHostsBeforePump(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)
	seedStaleSessionRow(t, svc, remoteHostTestID, "sess-remote")

	a := New("")
	a.localDocs = svc
	a.post = func(fn func()) { fn() }
	// Keep the followed chat-list read out of this test: it spawns the
	// document load, which is a different concern.
	a.chatsLoading = true

	a.onLocalDocumentChanged(syncWorkspaceDoc)

	if got := workspaceChatHostID(t, svc, sessionHostChatID); got != remoteHostTestID {
		t.Fatalf("chat host after the sync = %q, want the session owner %q", got, remoteHostTestID)
	}
	flushLocalDocs(t, svc)
	before := len(readWorkspaceOpsFile(t, dir))
	a.onLocalDocumentChanged(syncWorkspaceDoc)
	flushLocalDocs(t, svc)
	if after := len(readWorkspaceOpsFile(t, dir)); after != before {
		t.Fatalf("a repeat sync wrote %d ops", after-before)
	}
}

// TestOpenLocalDocumentsRunsTheSessionHostRepair proves the startup wiring: a
// launch over the same document directory moves the stale row back to the
// host that owns its session before the sidecar can resume it.
func TestOpenLocalDocumentsRunsTheSessionHostRepair(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)
	seedStaleSessionRow(t, svc, remoteHostTestID, "193ac939-e3b1-4503-a20a-aab1b7163257")
	if err := svc.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	t.Setenv("JIJM_DOCS", dir)
	a := New("")
	if err := a.openLocalDocuments(); err != nil {
		t.Fatalf("openLocalDocuments: %v", err)
	}
	t.Cleanup(func() {
		if a.localDocs != nil {
			_ = a.localDocs.Close()
		}
	})
	if got := workspaceChatHostID(t, a.localStore(), sessionHostChatID); got != remoteHostTestID {
		t.Fatalf("chat host after startup = %q, want the session owner %q", got, remoteHostTestID)
	}
}
