package hostcore

import (
	"context"
	"testing"

	"jijm/internal/localsync"
)

const ownOpsDevC = "cccccccccccccccc"

// Regression (2026-12-30 phone incident): the phone learns ops authored by
// other devices (e.g. the Linux host) through its own mesh syncs, and
// pushLocalOps used to offer ALL ops the receiving host lacked — including
// those relayed ops — in one batch. The receiving host author-binds the
// phone link (BindAuthors, not a workspace host) and refused the whole
// batch as forged, forever: the phone's own new ops behind the relayed op
// never landed, so messages sent on the phone sat locally with no reply.
// An end-device session must push only ops it authored itself.
func TestSyncSessionEndDevicePushesOnlyOwnOps(t *testing.T) {
	phone, server := seedOwnOpsStores(t)
	engineB := localsync.New(server, divergenceWorkspaceID, divergenceDevB)
	engineB.SetPolicy(localsync.Policy{BindAuthors: true})
	client := &divergenceClient{server: engineB, done: make(chan struct{})}
	engineA := localsync.New(phone, divergenceWorkspaceID, divergenceDevA)
	session := NewSyncSession(client, engineA, phone)
	session.BindPeerDevice(divergenceDevB)
	session.ownOpsOnly = true
	if _, err := session.Run(context.Background()); err != nil {
		t.Fatalf("end-device sync against author-bound host: %v", err)
	}
	if server.ws.Chats["chat-phone"] == nil {
		t.Fatal("server missing the phone-authored chat")
	}
	if server.ws.VV[divergenceDevA] != 1 {
		t.Fatalf("server VV[phone] = %d, want 1 (vv=%v)", server.ws.VV[divergenceDevA], server.ws.VV)
	}
	if server.ws.Chats["chat-relayed"] != nil {
		t.Fatal("server accepted a relayed third-device op from an end device")
	}
	if phone.ws.Chats["chat-b1"] == nil {
		t.Fatal("phone did not pull the server chat")
	}
}

// The same mixed batch from a trusted host link (the host-to-host path)
// must still relay every author's ops.
func TestSyncSessionHostRelaysForeignOps(t *testing.T) {
	phone, server := seedOwnOpsStores(t)
	engineB := localsync.New(server, divergenceWorkspaceID, divergenceDevB)
	engineB.SetPolicy(localsync.Policy{BindAuthors: true, Trusted: true})
	client := &divergenceClient{server: engineB, done: make(chan struct{})}
	engineA := localsync.New(phone, divergenceWorkspaceID, divergenceDevA)
	session := NewSyncSession(client, engineA, phone)
	session.BindPeerDevice(divergenceDevB)
	session.ownOpsOnly = false
	if _, err := session.Run(context.Background()); err != nil {
		t.Fatalf("trusted host relay sync: %v", err)
	}
	if server.ws.Chats["chat-phone"] == nil || server.ws.Chats["chat-relayed"] == nil {
		t.Fatalf("trusted relay did not deliver all chats: %v", server.ws.Chats)
	}
}

func seedOwnOpsStores(t *testing.T) (phone, server *divergenceStore) {
	t.Helper()
	phone = newDivergenceStore()
	phone.author(t, divergenceDevA, 1, "chat-phone")
	phone.author(t, ownOpsDevC, 1, "chat-relayed")
	server = newDivergenceStore()
	server.author(t, divergenceDevB, 1, "chat-b1")
	return phone, server
}
