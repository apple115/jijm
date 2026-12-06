package app

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"jijm/internal/claude"
	"jijm/internal/remote"
)

const restartUpgradeHint = "更新主机「audit-host」上的 jijm host 后即可远端重启"

type chatRestartTestBackend struct {
	*remoteHostTestBackend
	app      *App
	restarts chan string
	err      error
}

func (b *chatRestartTestBackend) RestartChat(chatID string) error {
	b.restarts <- chatID
	if b.err != nil {
		return b.err
	}
	c := b.app.chatByID(strings.TrimSpace(chatID))
	if c == nil || b.app.chatIsRemote(c) {
		return remote.ErrUnknownChat
	}
	if b.app.runCtx == nil || b.app.stopping {
		return remote.ErrNotReady
	}
	b.app.forceRestartChatOrchestrator(c)
	return nil
}

func dialRestartTestHost(t *testing.T, svc *localDocsService, backend remote.Backend, hostAPI int) (*remote.Client, remote.Event) {
	t.Helper()
	device, err := remote.NewDevice("restart test")
	if err != nil {
		t.Fatal(err)
	}
	srv, cert := startRemoteGitFilesTestServer(t, svc, backend, device, "127.0.0.1:0", hostAPI)
	fingerprint, err := remote.CertificateFingerprint(cert)
	if err != nil {
		t.Fatal(err)
	}
	client, err := remote.Dial(t.Context(), remote.ClientConfig{
		Addrs: []string{srv.Addr().String()}, DeviceID: device.ID, PSK: device.PSK,
		CertFingerprint: fingerprint,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	select {
	case ev := <-client.Events():
		if ev.Name != "hello" {
			t.Fatalf("first event = %q, want hello", ev.Name)
		}
		return client, ev
	case <-time.After(2 * time.Second):
		t.Fatal("the host did not send hello")
		return nil, remote.Event{}
	}
}

func TestRemoteChatRestartCrossesTheHost(t *testing.T) {
	f := newAuditFixture(t)
	oldStart := startSidecar
	t.Cleanup(func() { startSidecar = oldStart })
	started := make(chan claude.Options, 1)
	startSidecar = func(_ context.Context, opts claude.Options) (engineSession, error) {
		started <- opts
		return nil, errors.New("restart test stops the sidecar")
	}
	oldSidecar := &closeRecorderSidecar{closed: make(chan struct{})}
	f.local.orch = oldSidecar
	f.local.orchWorking = true
	backend := &chatRestartTestBackend{remoteHostTestBackend: &remoteHostTestBackend{}, app: f.app, restarts: make(chan string, 4)}
	client, _ := dialRestartTestHost(t, f.app.localStore(), backend, 0)
	ctx := t.Context()
	if err := client.Call(ctx, "chat.restart", map[string]string{"chat_id": f.local.meta.ID}, nil); err != nil {
		t.Fatalf("the running host rejected a restart of its own chat: %v", err)
	}
	waitOptions(t, started)
	select {
	case <-oldSidecar.closed:
	case <-time.After(2 * time.Second):
		t.Fatal("the host did not close the old sidecar")
	}
	if err := client.Call(ctx, "chat.restart", map[string]string{"chat_id": f.remote.meta.ID}, nil); err == nil {
		t.Fatal("the host accepted a restart of a chat running on a different host")
	}
}

func TestRemoteChatRestartOnlyTreatsUnknownMethodAsLegacyBadRequest(t *testing.T) {
	for _, tc := range []struct {
		message string
		want    bool
	}{
		{"unknown method", true},
		{"chat_id required", false},
	} {
		err := &remote.ProtocolError{Code: "bad_request", Message: tc.message}
		if got := restartCompatibilityError(err); got != tc.want {
			t.Errorf("restartCompatibilityError(%v) = %v, want %v", err, got, tc.want)
		}
	}
}
