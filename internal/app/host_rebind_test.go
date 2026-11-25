package app

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"jijm/internal/claude"
)

// otherHostTestID is a second paired host, so chat rebinding can be told
// apart from a chat that was already bound somewhere else.
const otherHostTestID = "bbbbbbbbbbbbbbbb"

// workspaceChatHostID is one chat row's persisted host binding.
func workspaceChatHostID(t *testing.T, svc *localDocsService, id string) string {
	t.Helper()
	if ws := svc.WorkspaceDoc(); ws != nil {
		if chat := ws.Chats[id]; chat != nil {
			return chat.HostID
		}
	}
	return ""
}

// workspaceChatOpCount counts the chat.upsert ops naming one chat.
func workspaceChatOpCount(t *testing.T, dir, id string) int {
	t.Helper()
	n := 0
	for _, op := range readWorkspaceOpsFile(t, dir) {
		if op.Type != "chat.upsert" {
			continue
		}
		var payload localChatUpsert
		if err := json.Unmarshal(op.Payload, &payload); err != nil {
			t.Fatalf("decode chat.upsert: %v", err)
		}
		if payload.ID == id {
			n++
		}
	}
	return n
}

// TestRebindChatHostWritesRow covers the chat action: the workspace row is
// written first, the in-memory metadata follows, and a move back to this
// machine names the device explicitly with an empty display host.
func TestRebindChatHostWritesRow(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)
	writeTestHost(t, svc, remoteHostTestID, "VPS")
	writeLocalChats(t, svc, []Chat{{
		ID: "abcdef31", Title: "chat", HostID: remoteHostTestID,
	}})

	a := New("")
	a.localDocs = svc
	c := &chatState{meta: Chat{
		ID: "abcdef31", Title: "chat", HostID: remoteHostTestID, Host: "VPS",
	}}
	a.chats = []*chatState{c}

	a.rebindChatHost(c.meta.ID, svc.DeviceID())

	if c.meta.HostID != svc.DeviceID() {
		t.Fatalf("chat HostID after rebind = %q, want the local device %q", c.meta.HostID, svc.DeviceID())
	}
	if c.meta.Host != "" {
		t.Fatalf("chat Host after local rebind = %q, want empty", c.meta.Host)
	}
	flushLocalDocs(t, svc)
	op, ok := workspaceChatOpFor(t, dir, c.meta.ID)
	if !ok || op.HostID == nil || *op.HostID != svc.DeviceID() {
		t.Fatalf("chat.upsert = %+v, found %v; want host %q", op, ok, svc.DeviceID())
	}
	if got := workspaceChatHostID(t, svc, c.meta.ID); got != svc.DeviceID() {
		t.Fatalf("workspace chat host = %q, want the local device %q", got, svc.DeviceID())
	}

	// The same row moves back to the paired host, and the workspace
	// projection carries the display name the sidebar renders.
	a.rebindChatHost(c.meta.ID, remoteHostTestID)

	if c.meta.HostID != remoteHostTestID || c.meta.Host != "VPS" {
		t.Fatalf("chat binding after remote rebind = (%q, %q), want (%q, VPS)",
			c.meta.HostID, c.meta.Host, remoteHostTestID)
	}
	flushLocalDocs(t, svc)
	op, ok = workspaceChatOpFor(t, dir, c.meta.ID)
	if !ok || op.HostID == nil || *op.HostID != remoteHostTestID {
		t.Fatalf("chat.upsert = %+v, found %v; want host %q", op, ok, remoteHostTestID)
	}
	for _, chat := range svc.ChatList() {
		if chat.ID != c.meta.ID {
			continue
		}
		if chat.HostID != remoteHostTestID || chat.Host != "VPS" {
			t.Fatalf("projected chat = (%q, %q), want (%q, VPS)",
				chat.HostID, chat.Host, remoteHostTestID)
		}
	}
}

// TestRebindProjectHostMovesProjectAndItsOwnChats covers the project action:
// the project row moves, chats bound to its old host follow, and a chat bound
// to another host (or another project) is left alone.
func TestRebindProjectHostMovesProjectAndItsOwnChats(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)
	writeTestHost(t, svc, remoteHostTestID, "VPS")
	writeTestHost(t, svc, otherHostTestID, "Studio")
	// The chats are written before the project so the one bound to another
	// host keeps that binding: a new project chat takes the project's host.
	writeLocalChats(t, svc, []Chat{
		{ID: "abcdef41", Title: "own", ProjectID: "12345678"},
		{ID: "abcdef42", Title: "elsewhere", ProjectID: "12345678", HostID: otherHostTestID},
		{ID: "abcdef43", Title: "another project"},
	})
	writeTestProjects(t, svc, []Project{{
		ID: "12345678", Name: "proj", Path: "/srv/proj",
	}})

	flushLocalDocs(t, svc)
	ownOps := workspaceChatOpCount(t, dir, "abcdef41")
	elsewhereOps := workspaceChatOpCount(t, dir, "abcdef42")
	otherProjectOps := workspaceChatOpCount(t, dir, "abcdef43")

	a := New("")
	a.localDocs = svc
	for _, meta := range svc.ChatList() {
		c := &chatState{meta: meta}
		a.chats = append(a.chats, c)
	}

	a.rebindProjectHost("12345678", remoteHostTestID)
	flushLocalDocs(t, svc)

	op, ok := workspaceProjectOpFor(t, dir, "12345678")
	if !ok || op.HostID == nil || *op.HostID != remoteHostTestID {
		t.Fatalf("project.upsert = %+v, found %v; want host %q", op, ok, remoteHostTestID)
	}
	if got := projectRowHostID(t, svc, "12345678"); got != remoteHostTestID {
		t.Fatalf("workspace project host = %q, want %q", got, remoteHostTestID)
	}

	own := a.chatByID("abcdef41")
	if own == nil || own.meta.HostID != remoteHostTestID || own.meta.Host != "VPS" {
		t.Fatalf("own chat = %+v, want the new host", own)
	}
	if got := workspaceChatHostID(t, svc, "abcdef41"); got != remoteHostTestID {
		t.Fatalf("workspace own-chat host = %q, want %q", got, remoteHostTestID)
	}
	if got := workspaceChatOpCount(t, dir, "abcdef41"); got != ownOps+1 {
		t.Fatalf("own chat ops = %d, want one new chat.upsert (%d)", got, ownOps+1)
	}

	elsewhere := a.chatByID("abcdef42")
	if elsewhere == nil || elsewhere.meta.HostID != otherHostTestID {
		t.Fatalf("chat bound to another host = %+v, want it unchanged", elsewhere)
	}
	if got := workspaceChatOpCount(t, dir, "abcdef42"); got != elsewhereOps {
		t.Fatalf("chat bound to another host gained %d ops", got-elsewhereOps)
	}

	other := a.chatByID("abcdef43")
	if other == nil || other.meta.HostID != svc.DeviceID() {
		t.Fatalf("chat of another project = %+v, want the local device", other)
	}
	if got := workspaceChatOpCount(t, dir, "abcdef43"); got != otherProjectOps {
		t.Fatalf("chat of another project gained %d ops", got-otherProjectOps)
	}
}

// TestNewChatAfterProjectRebindInheritsNewHost covers the inheritance rule:
// a chat created in the rebound project binds to the project's new host.
func TestNewChatAfterProjectRebindInheritsNewHost(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)
	writeTestProjects(t, svc, []Project{{
		ID: "12345678", Name: "proj", Path: "/srv/proj",
	}})

	a := New("")
	a.localDocs = svc

	a.rebindProjectHost("12345678", remoteHostTestID)
	a.newChatForProject("12345678")

	c := a.active()
	if c == nil {
		t.Fatal("the new project chat was not selected")
	}
	if c.meta.ProjectID != "12345678" || c.meta.HostID != remoteHostTestID {
		t.Fatalf("new chat = (%q, %q), want project 12345678 on host %q",
			c.meta.ProjectID, c.meta.HostID, remoteHostTestID)
	}
	flushLocalDocs(t, svc)
	op, ok := workspaceChatOpFor(t, dir, c.meta.ID)
	if !ok || op.HostID == nil || *op.HostID != remoteHostTestID {
		t.Fatalf("chat.upsert = %+v, found %v; want host %q", op, ok, remoteHostTestID)
	}
}

// TestRebindActiveRemoteChatSwitchesLink covers the live runtime: moving the
// active chat to this machine releases the remote watch but keeps the host
// connection and starts a local sidecar; moving it back reuses that same
// link and watch without redialing.
func TestRebindActiveRemoteChatSwitchesLink(t *testing.T) {
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")
	if err := f.clientSvc.CreateChatRow(Chat{
		ID: f.chatID, Title: "remote", HostID: f.hostID, Host: "host",
	}); err != nil {
		t.Fatalf("CreateChatRow: %v", err)
	}

	oldStart := startSidecar
	t.Cleanup(func() { startSidecar = oldStart })
	started := make(chan struct{}, 1)
	startSidecar = func(context.Context, claude.Options) (claudeSession, error) {
		started <- struct{}{}
		return &fakeOrch{}, nil
	}

	f.ui.do(t, func() { f.app.syncRemoteChatLink() })
	old := f.waitOnline()

	var kept, hostLink *remoteChatLink
	var oldState remoteChatState
	var oldChatID string
	f.ui.do(t, func() {
		f.app.rebindChatHost(f.chatID, f.clientSvc.DeviceID())
		kept = f.app.remoteChatLink()
		hostLink = f.app.remoteChatLinkForHost(f.hostID)
		oldState = old.State()
		oldChatID = old.ChatID()
	})
	if kept != nil {
		t.Fatalf("rebinding to this machine kept the chat linked to %p", kept)
	}
	if oldState != remoteChatOnline {
		t.Fatalf("old link state = %q, want the connection kept online", oldState)
	}
	if oldChatID != "" {
		t.Fatalf("old link still watches chat %q after the rebind", oldChatID)
	}
	if hostLink != old {
		t.Fatalf("host link = %p, want the kept connection %p", hostLink, old)
	}

	waitFor(t, "the local sidecar to start", 10*time.Second, func() bool {
		select {
		case <-started:
			return true
		default:
			return false
		}
	})
	if c := f.app.chatByID(f.chatID); c == nil || c.meta.HostID != f.clientSvc.DeviceID() || c.meta.Host != "" {
		t.Fatalf("active chat after local rebind = %+v", c)
	}

	f.ui.do(t, func() { f.app.rebindChatHost(f.chatID, f.hostID) })
	var fresh *remoteChatLink
	f.ui.do(t, func() { fresh = f.app.remoteChatLink() })
	if fresh != old {
		t.Fatalf("rebinding back to the host link = %p, want the kept connection %p", fresh, old)
	}
	if got := f.waitOnline(); got != fresh {
		t.Fatalf("online link = %p, want the kept connection %p", got, fresh)
	}
	if got := old.ChatID(); got != f.chatID {
		t.Fatalf("reused link watches chat %q, want %q", got, f.chatID)
	}
}
