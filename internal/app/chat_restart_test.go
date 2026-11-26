package app

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/claude"
	"jijm/internal/host"
	"jijm/internal/remote"
)

const restartUpgradeHint = "更新主机「audit-host」上的 jijm host 后即可远端重启"

type chatRestartTestBackend struct {
	*remoteHostTestBackend
	restarts chan string
	err      error
}

func (b *chatRestartTestBackend) RestartChat(chatID string) error {
	b.restarts <- chatID
	return b.err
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

func TestRemoteChatRestartHeaderFollowsTheCurrentConnection(t *testing.T) {
	f := newAuditFixture(t)
	svc := mustOpenLocalDocs(t, t.TempDir())
	backend := &chatRestartTestBackend{remoteHostTestBackend: newRemoteHostTestBackend(svc), restarts: make(chan string, 4)}
	oldClient, oldHello := dialRestartTestHost(t, svc, backend, host.HostChatRestartAPIVersion-1)
	newClient, newHello := dialRestartTestHost(t, svc, backend, 0)
	withoutRestart, withoutRestartHello := dialRestartTestHost(t, svc, backend.remoteHostTestBackend, 0)

	l := &remoteChatLink{app: f.app, chatID: f.remote.meta.ID, state: remoteChatOffline}
	f.app.remoteChats = map[string]*remoteChatLink{f.remote.meta.HostID: l}
	loop := newTestUILoop(f.app)
	t.Cleanup(loop.stop)
	frame := func(client *remote.Client, gen int, hello remote.Event) (*ui.Tester, ui.AccessInfo) {
		t.Helper()
		if client != nil {
			l.postOpen(client, gen)
		}
		var tt *ui.Tester
		loop.do(t, func() {
			if hello.Name != "" {
				l.handleEvent(gen, hello)
			}
			tt = f.render(f.remote, nil)
		})
		button, ok := tt.Access("restart orchestrator")
		if !ok {
			t.Fatal("restart is missing from the chat header")
		}
		return tt, button
	}
	assertDisabled := func(tt *ui.Tester, button ui.AccessInfo, hint string) {
		t.Helper()
		if !button.Disabled || !tt.HasText(hint) {
			t.Errorf("restart disabled=%v, want disabled with %q; visible text: %q", button.Disabled, hint, tt.Texts())
		}
	}

	tt, button := frame(nil, 0, remote.Event{})
	assertDisabled(tt, button, "主机「audit-host」未连接")

	tt, button = frame(oldClient, 1, oldHello)
	assertDisabled(tt, button, restartUpgradeHint)
	loop.do(t, func() {
		if err := tt.Click("restart orchestrator"); err != nil {
			t.Error(err)
		}
		f.app.forceRestartOrchestrator()
	})
	select {
	case chatID := <-backend.restarts:
		t.Errorf("old host received chat.restart for %s", chatID)
	case <-time.After(100 * time.Millisecond):
	}

	tt, button = frame(new(remote.Client), 2, remote.Event{})
	assertDisabled(tt, button, "正在确认主机「audit-host」是否支持远端重启…")

	tt, button = frame(newClient, 3, newHello)
	if button.Disabled || tt.HasText(restartUpgradeHint) {
		t.Fatal("a new connection with restart support did not clear the old host's warning")
	}
	loop.do(t, func() {
		if err := tt.Click("restart orchestrator"); err != nil {
			t.Error(err)
		}
	})
	select {
	case chatID := <-backend.restarts:
		if chatID != f.remote.meta.ID {
			t.Errorf("chat.restart targeted %q, want %q", chatID, f.remote.meta.ID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the click did not reach chat.restart")
	}

	if err := newClient.Close(); err != nil {
		t.Fatal(err)
	}
	<-newClient.Done()
	tt, button = frame(nil, 3, remote.Event{})
	assertDisabled(tt, button, "主机「audit-host」未连接")

	tt, button = frame(withoutRestart, 4, withoutRestartHello)
	assertDisabled(tt, button, restartUpgradeHint)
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
	client, _ := dialRestartTestHost(t, f.app.localDocs, f.app, 0)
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

func TestRemoteChatRestartReportsTheRPCFailure(t *testing.T) {
	for _, tc := range []struct {
		name     string
		err      error
		want     string
		disabled bool
	}{
		{"incompatible", host.ErrOutdated, restartUpgradeHint, true},
		{"internal", errors.New("unsupported runtime setting"), "unsupported runtime setting", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newAuditFixture(t)
			svc := mustOpenLocalDocs(t, t.TempDir())
			backend := &chatRestartTestBackend{
				remoteHostTestBackend: newRemoteHostTestBackend(svc), restarts: make(chan string, 1), err: tc.err,
			}
			client, hello := dialRestartTestHost(t, svc, backend, 0)
			l := &remoteChatLink{app: f.app, chatID: f.remote.meta.ID, state: remoteChatOnline}
			l.client.Store(client)
			l.handleEvent(0, hello)
			f.app.remoteChats = map[string]*remoteChatLink{f.remote.meta.HostID: l}
			loop := newTestUILoop(f.app)
			t.Cleanup(loop.stop)
			loop.do(t, func() { f.app.forceRestartChatOrchestrator(f.remote) })
			var notice string
			waitFor(t, "restart failure notice", 2*time.Second, func() bool {
				loop.do(t, func() {
					for _, n := range f.app.notices {
						if n.isErr {
							notice = n.text
						}
					}
				})
				return notice != ""
			})
			if !strings.Contains(notice, tc.want) {
				t.Errorf("failure notice %q, want %q", notice, tc.want)
			}
			loop.do(t, func() {
				tt := f.render(f.remote, nil)
				button, ok := tt.Access("restart orchestrator")
				if !ok || button.Disabled != tc.disabled || tt.HasText(restartUpgradeHint) != tc.disabled {
					t.Errorf("after %v, want restart disabled=%v and matching upgrade hint, got button=%+v text=%q", tc.err, tc.disabled, button, tt.Texts())
				}
			})
		})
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
