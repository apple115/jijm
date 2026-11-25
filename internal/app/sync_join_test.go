package app

import (
	"errors"
	"reflect"
	"testing"

	"jijm/internal/doc"
	"jijm/internal/localsync"
)

// newSyncHostAppForTest is the host-role wiring the sync method needs: a
// plain App with the desktop document service attached.
func newSyncHostAppForTest(t *testing.T, host *localDocsService) *App {
	t.Helper()
	a := New("")
	a.localDocs = host
	return a
}

func mustWorkspaceOpForTest(t *testing.T, device string, seq uint64, typ string, payload any) doc.Op {
	t.Helper()
	op, err := doc.NewOp("workspace", device, seq, doc.HLC{MS: int64(1000 + seq)}, typ, payload)
	if err != nil {
		t.Fatalf("build %s op: %v", typ, err)
	}
	return op
}

// seedHostBoundChatForTest gives a client workspace the project and chat rows
// a pairing snapshot from another device would carry, both bound to hostID.
func seedHostBoundChatForTest(t *testing.T, svc *localDocsService, hostID, projectID, chatID string) {
	t.Helper()
	ops := []doc.Op{
		mustWorkspaceOpForTest(t, "seed-device", 1, "project.upsert", map[string]any{
			"id": projectID, "name": "jijm", "host_id": hostID, "path": "/src/jijm",
			"created_at": int64(1762764000000),
		}),
		mustWorkspaceOpForTest(t, "seed-device", 2, "chat.upsert", map[string]any{
			"id": chatID, "title": "adopted", "project_id": projectID, "host_id": hostID,
			"created_at": int64(1762764001000), "updated_at": int64(1762764001000),
		}),
	}
	if err := svc.SyncApply("workspace", ops); err != nil {
		t.Fatalf("seed host-bound workspace rows: %v", err)
	}
}

// TestSyncEmptyHostAdoptsPeerWorkspace is the workspace join contract: an
// empty host accepts the peer's workspace id on sync.hello, answers with a
// normal plan, and a full exchange converges the workspace and a chat bound
// to this host in both directions.
func TestSyncEmptyHostAdoptsPeerWorkspace(t *testing.T) {
	f, app := newAdoptingSyncFixture(t)
	phone, host := f.peers[0], f.peers[1]

	const projectID = "1a2b3c4d"
	const chatID = "9f8e7d6c"
	seedHostBoundChatForTest(t, phone.svc, host.svc.DeviceID(), projectID, chatID)
	appendChatText(t, phone.svc, chatID, "1111111111111111", ChatUser, "from phone")

	// The hello that triggers the join must answer with a plan, not an error.
	hello, err := phone.engine.HelloMessage()
	if err != nil {
		t.Fatalf("phone hello: %v", err)
	}
	replies, err := app.Sync("phone-device", []localsync.Message{hello})
	if err != nil {
		t.Fatalf("host Sync with a joining hello: %v", err)
	}
	if len(replies) != 1 || replies[0].Type != localsync.TypePlan {
		t.Fatalf("join response = %v, want one plan", replies)
	}
	if got, want := host.svc.WorkspaceID(), phone.svc.WorkspaceID(); got != want {
		t.Fatalf("host workspace id = %q, want the peer id %q", got, want)
	}
	if _, ok := host.svc.WorkspaceDoc().Hosts[host.svc.DeviceID()]; !ok {
		t.Fatal("adoption dropped the local host row")
	}

	// Phone-initiated exchanges (the v1 hello direction) converge the adopted
	// workspace and both chat directions.
	appendChatText(t, host.svc, chatID, "2222222222222222", ChatAssistant, "from host")
	f.exchange(0, 1)

	assertSyncWorkspaceConverged(t, phone.svc, host.svc)
	assertSyncChatItemsEqual(t, phone.svc, host.svc, chatID)
	want := map[string]int{"from phone": 1, "from host": 1}
	for _, peer := range []*localDocsService{phone.svc, host.svc} {
		if got := chatTextCounts(t, peer, chatID); !reflect.DeepEqual(got, want) {
			t.Fatalf("%s items after the join = %v, want %v", peer.DeviceID(), got, want)
		}
	}
	if got := host.svc.WorkspaceDoc().VV[host.svc.DeviceID()]; got == 0 {
		t.Fatal("adoption lost the host's own workspace ops")
	}
}

// TestSyncHostWithProjectRefusesAdoption covers the first refusal rule: a
// project row is history v1 cannot merge, so the typed mismatch survives and
// the local workspace id is unchanged.
func TestSyncHostWithProjectRefusesAdoption(t *testing.T) {
	host := mustOpenLocalDocs(t, t.TempDir())
	writeLocalProjects(t, host, []Project{{
		ID: "1a2b3c4d", Name: "local", Path: "/local", Created: 1762764000,
	}})
	phone := mustOpenLocalDocs(t, t.TempDir())
	app := newSyncHostAppForTest(t, host)

	before := host.WorkspaceID()
	_, err := app.Sync("phone-device", []localsync.Message{
		syncHelloForTest(t, phone.WorkspaceID(), "phone-device"),
	})
	var mismatch *localsync.WorkspaceError
	if !errors.As(err, &mismatch) {
		t.Fatalf("hello after a project = %v, want *localsync.WorkspaceError", err)
	}
	if mismatch.Local != before || mismatch.Remote != phone.WorkspaceID() {
		t.Fatalf("mismatch = %+v, want local %q remote %q", mismatch, before, phone.WorkspaceID())
	}
	if got := host.WorkspaceID(); got != before {
		t.Fatalf("refused join changed the workspace id: %q -> %q", before, got)
	}
}

// TestSyncHostWithChatRowRefusesAdoption covers the chat side of the same
// rule, including a tombstone: a deleted chat row is history too.
func TestSyncHostWithChatRowRefusesAdoption(t *testing.T) {
	for _, tt := range []struct {
		name   string
		delete bool
	}{
		{name: "live chat"},
		{name: "deleted chat", delete: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			host := mustOpenLocalDocs(t, t.TempDir())
			writeLocalChats(t, host, []Chat{{
				ID: "9f8e7d6c", Title: "local", Created: 1762764000, Updated: 1762764000000,
			}})
			if tt.delete {
				writeLocalChats(t, host, nil)
			}
			phone := mustOpenLocalDocs(t, t.TempDir())
			app := newSyncHostAppForTest(t, host)

			before := host.WorkspaceID()
			_, err := app.Sync("phone-device", []localsync.Message{
				syncHelloForTest(t, phone.WorkspaceID(), "phone-device"),
			})
			var mismatch *localsync.WorkspaceError
			if !errors.As(err, &mismatch) {
				t.Fatalf("hello after a chat row = %v, want *localsync.WorkspaceError", err)
			}
			if got := host.WorkspaceID(); got != before {
				t.Fatalf("refused join changed the workspace id: %q -> %q", before, got)
			}
		})
	}
}

// TestSyncAfterAdoptionRefusesThirdWorkspace covers joining once: the
// adopted id is the host's identity, so a hello for a third workspace is
// refused even while the document still has no project or chat rows.
func TestSyncAfterAdoptionRefusesThirdWorkspace(t *testing.T) {
	host := mustOpenLocalDocs(t, t.TempDir())
	first := mustOpenLocalDocs(t, t.TempDir())
	third := mustOpenLocalDocs(t, t.TempDir())
	app := newSyncHostAppForTest(t, host)

	out, err := app.Sync("phone-a", []localsync.Message{
		syncHelloForTest(t, first.WorkspaceID(), "phone-a"),
	})
	if err != nil {
		t.Fatalf("first join: %v", err)
	}
	if len(out) != 1 || out[0].Type != localsync.TypePlan {
		t.Fatalf("first join response = %v, want one plan", out)
	}
	if got := host.WorkspaceID(); got != first.WorkspaceID() {
		t.Fatalf("host workspace id = %q, want %q", got, first.WorkspaceID())
	}

	_, err = app.Sync("phone-b", []localsync.Message{
		syncHelloForTest(t, third.WorkspaceID(), "phone-b"),
	})
	var mismatch *localsync.WorkspaceError
	if !errors.As(err, &mismatch) {
		t.Fatalf("third workspace hello = %v, want *localsync.WorkspaceError", err)
	}
	if got := host.WorkspaceID(); got != first.WorkspaceID() {
		t.Fatalf("third workspace hello changed the adopted id: %q -> %q", first.WorkspaceID(), got)
	}
}

// TestSyncHostStoreServesOnlyBoundChats covers the serving scope: the host
// store announces, snapshots and applies only chats bound to this device (or
// to no host). The all-docs store a client engine uses still lists every chat.
func TestSyncHostStoreServesOnlyBoundChats(t *testing.T) {
	svc := mustOpenLocalDocs(t, t.TempDir())
	const (
		localChat = "aaaaaaaa"
		otherChat = "bbbbbbbb"
		looseChat = "cccccccc"
	)
	writeLocalChats(t, svc, []Chat{{
		ID: localChat, Title: "local", Created: 1762764000, Updated: 1762764000000,
	}})
	appendChatText(t, svc, localChat, "1111111111111111", ChatUser, "local")

	// A chat bound to another host and a chat whose row names no host.
	mustSyncApply(t, svc, "workspace", []doc.Op{
		mustWorkspaceOpForTest(t, "seed-device", 1, "chat.upsert", map[string]any{
			"id": otherChat, "title": "elsewhere", "host_id": "ffffffffffffffff",
			"created_at": int64(1762764001000), "updated_at": int64(1762764001000),
		}),
		mustWorkspaceOpForTest(t, "seed-device", 2, "chat.upsert", map[string]any{
			"id": looseChat, "title": "unbound", "created_at": int64(1762764002000),
			"updated_at": int64(1762764002000),
		}),
	})
	appendChatText(t, svc, otherChat, "2222222222222222", ChatUser, "elsewhere")
	appendChatText(t, svc, looseChat, "3333333333333333", ChatUser, "unbound")

	bound := newLocalSyncStore(svc, true)
	all := newLocalSyncStore(svc, false)

	boundIDs, err := bound.Docs()
	if err != nil {
		t.Fatalf("bound Docs: %v", err)
	}
	wantBound := []string{"workspace", "chat-" + localChat, "chat-" + looseChat}
	if !reflect.DeepEqual(boundIDs, wantBound) {
		t.Fatalf("bound Docs = %v, want %v", boundIDs, wantBound)
	}
	allIDs, err := all.Docs()
	if err != nil {
		t.Fatalf("all Docs: %v", err)
	}
	wantAll := []string{"workspace", "chat-" + localChat, "chat-" + otherChat, "chat-" + looseChat}
	if !reflect.DeepEqual(allIDs, wantAll) {
		t.Fatalf("all Docs = %v, want %v", allIDs, wantAll)
	}

	// The other host's chat is not served even by direct id.
	if _, _, err := bound.Snapshot("chat-" + otherChat); !errors.Is(err, localsync.ErrDocNotFound) {
		t.Fatalf("bound Snapshot(other chat) = %v, want ErrDocNotFound", err)
	}
	if _, _, err := bound.OpsSince("chat-"+otherChat, doc.VV{}); !errors.Is(err, localsync.ErrDocNotFound) {
		t.Fatalf("bound OpsSince(other chat) = %v, want ErrDocNotFound", err)
	}
	pushOp, err := doc.NewOp("chat-"+otherChat, "peer-device", 1, doc.HLC{MS: 9000}, "item.add", map[string]any{
		"id": "dddddddddddddddd", "kind": "user", "author": "peer-device", "created_ms": int64(9000),
	})
	if err != nil {
		t.Fatalf("build push op: %v", err)
	}
	if err := bound.Apply("chat-"+otherChat, []doc.Op{pushOp}); !errors.Is(err, localsync.ErrDocNotFound) {
		t.Fatalf("bound Apply(other chat) = %v, want ErrDocNotFound", err)
	}
	if got := chatTextCounts(t, svc, otherChat); !reflect.DeepEqual(got, map[string]int{"elsewhere": 1}) {
		t.Fatalf("a refused push changed the other chat: %v", got)
	}
	data, _, err := all.Snapshot("chat-" + otherChat)
	if err != nil {
		t.Fatalf("all Snapshot(other chat): %v", err)
	}
	if err := bound.ImportSnapshot("chat-"+otherChat, data); !errors.Is(err, localsync.ErrDocNotFound) {
		t.Fatalf("bound ImportSnapshot(other chat) = %v, want ErrDocNotFound", err)
	}

	// The engine announces and serves only the bound chats.
	engine := localsync.New(bound, svc.WorkspaceID(), svc.DeviceID())
	helloMsg, err := engine.HelloMessage()
	if err != nil {
		t.Fatalf("bound hello: %v", err)
	}
	var hello localsync.Hello
	if err := helloMsg.Decode(&hello); err != nil {
		t.Fatalf("decode hello: %v", err)
	}
	if _, ok := hello.Docs["chat-"+otherChat]; ok {
		t.Fatal("the bound hello announced another host's chat")
	}
	for _, id := range []string{"chat-" + localChat, "chat-" + looseChat} {
		if _, ok := hello.Docs[id]; !ok {
			t.Fatalf("the bound hello left out %s", id)
		}
	}
	pull, err := localsync.NewMessage(localsync.TypePull, localsync.Pull{Doc: "chat-" + otherChat})
	if err != nil {
		t.Fatalf("build pull: %v", err)
	}
	out, err := engine.Handle(pull)
	if err != nil {
		t.Fatalf("pull of another host's chat failed the session: %v", err)
	}
	if len(out) != 1 || out[0].Type != localsync.TypeAck {
		t.Fatalf("pull of another host's chat = %v, want one ack", out)
	}
	var ack localsync.Ack
	if err := out[0].Decode(&ack); err != nil {
		t.Fatalf("decode ack: %v", err)
	}
	if len(ack.VV) != 0 {
		t.Fatalf("another host's chat ack vv = %v, want empty", ack.VV)
	}
}

// TestSyncAdoptionPersistsAcrossReopen covers durability: the adopted id
// survives a close and reopen, and the joined state survives with it, so a
// third workspace is still refused after the restart.
func TestSyncAdoptionPersistsAcrossReopen(t *testing.T) {
	dir := t.TempDir()
	host := mustOpenLocalDocs(t, dir)
	phone := mustOpenLocalDocs(t, t.TempDir())
	if err := host.AdoptWorkspace(phone.WorkspaceID()); err != nil {
		t.Fatalf("AdoptWorkspace: %v", err)
	}
	if got := host.WorkspaceID(); got != phone.WorkspaceID() {
		t.Fatalf("adopted workspace id = %q, want %q", got, phone.WorkspaceID())
	}
	if err := host.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	reopened := mustOpenLocalDocs(t, dir)
	if got := reopened.WorkspaceID(); got != phone.WorkspaceID() {
		t.Fatalf("reopened workspace id = %q, want %q", got, phone.WorkspaceID())
	}
	const third = "ffffffffffffffff"
	if can, err := reopened.CanAdoptWorkspace(third); err != nil || can {
		t.Fatalf("CanAdoptWorkspace(third) = %v, %v; want false, nil after a join", can, err)
	}
	if err := reopened.AdoptWorkspace(third); err == nil {
		t.Fatal("AdoptWorkspace skipped a joined workspace")
	}
	if got := reopened.WorkspaceID(); got != phone.WorkspaceID() {
		t.Fatalf("a refused join after reopen changed the id: %q -> %q", phone.WorkspaceID(), got)
	}
	if can, err := reopened.CanAdoptWorkspace("not-hex"); err == nil || can {
		t.Fatalf("CanAdoptWorkspace(not-hex) = %v, %v; want false and an error", can, err)
	}
	if err := reopened.AdoptWorkspace("not-hex"); err == nil {
		t.Fatal("AdoptWorkspace accepted a malformed workspace id")
	}
}
