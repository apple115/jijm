package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"jijm/internal/core"
	"jijm/internal/hostcore"
	"jijm/internal/localstore"
	"jijm/internal/remote"
)

// shortLocalDir keeps the socket path under the kernel's ~104-byte limit;
// t.TempDir() embeds the test name and is already longer than that.
func shortLocalDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "jijm-host-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func TestManagedDesktopHostKeepsServingWhenMobilePortIsBusy(t *testing.T) {
	_, mobile := tempHostPaths(t)
	t.Setenv("JIJM_MANAGED_DESKTOP", "1")
	dir := shortLocalDir(t)
	t.Setenv("JIJM_LOCAL_SOCKET", filepath.Join(dir, "host.sock"))
	t.Setenv("JIJM_LOCAL_ENDPOINT", filepath.Join(dir, "host.local.json"))
	udp, err := net.ListenUDP("udp", &net.UDPAddr{})
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close()
	writeMobileFile(t, mobile, true, udp.LocalAddr().(*net.UDPAddr).Port)

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var stderr lockedBuffer
	done := make(chan struct{})
	var exitCode int
	go func() {
		defer close(done)
		exitCode = run(ctx, []string{"run"}, &bytes.Buffer{}, &stderr)
	}()
	defer func() { cancel(); <-done }()
	for {
		if ep, err := remote.ReadLocalEndpoint(core.LocalEndpointPath()); err == nil {
			transport := remote.NewLocalTransport(ep.Socket)
			client, err := transport.OpenClient(ctx, remote.ClientConfig{DeviceID: "gui-test"})
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			if err := client.Call(ctx, "chat.new", nil, nil); err != nil {
				t.Fatal(err)
			}
			return
		}
		select {
		case <-done:
			t.Fatalf("local host exited with %d: %s", exitCode, stderr.String())
		case <-ctx.Done():
			t.Fatalf("local socket did not start: %s", stderr.String())
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func TestLocalHostFinishesTurnAfterGUIDisconnect(t *testing.T) {
	settings, _ := tempHostPaths(t)
	shortDir := shortLocalDir(t)
	socket := filepath.Join(shortDir, "host.sock")
	t.Setenv("JIJM_LOCAL_SOCKET", socket)
	t.Setenv("JIJM_LOCAL_ENDPOINT", filepath.Join(shortDir, "host.local.json"))
	engine := filepath.Join(filepath.Dir(settings), "engine")
	resume := filepath.Join(filepath.Dir(settings), "resume")
	started := filepath.Join(filepath.Dir(settings), "started")
	t.Setenv("JIJM_CLAUDE", engine)
	t.Setenv("JIJM_TEST_STARTED", started)
	t.Setenv("JIJM_TEST_RESUME", resume)
	if err := os.WriteFile(engine, []byte(`#!/bin/sh
while IFS= read -r request; do
  printf '%s\n' '{"type":"system","subtype":"init","session_id":"local-gui-fixture"}'
  touch "$JIJM_TEST_STARTED"
  until [ -f "$JIJM_TEST_RESUME" ]; do sleep 0.01; done
  printf '%s\n' '{"type":"assistant","message":{"content":[{"type":"text","text":"finished after GUI quit"}]}}'
  printf '%s\n' '{"type":"result","subtype":"success","result":"finished after GUI quit"}'
done
`), 0o700); err != nil {
		t.Fatal(err)
	}
	var stderr lockedBuffer
	r, state, err := startHostRuntime(t.Context(), &stderr)
	if err != nil {
		t.Fatal(err)
	}
	defer r.stop()
	if state.Listening {
		t.Fatal("mobile listener was enabled for a local-only smoke test")
	}
	if r.local == nil {
		t.Fatalf("local host startup: %s", stderr.String())
	}

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	replicaDir := filepath.Join(filepath.Dir(settings), "replica")
	replica, err := localstore.OpenService(replicaDir)
	if err != nil {
		t.Fatal(err)
	}
	defer replica.Close()
	workspace, hostID, kind := r.WorkspaceIdentity()
	if err := replica.AdoptWorkspace(workspace); err != nil {
		t.Fatal(err)
	}
	chat := core.Chat{ID: "91dd6eaf", Title: "GUI test", HostID: hostID}
	if err := replica.CreateChatRow(chat); err != nil {
		t.Fatal(err)
	}
	itemID, err := replica.AppendChatItem(chat.ID, core.ChatItem{Kind: core.ChatUser, Text: "Finish after disconnect", ExecState: "queued"})
	if err != nil {
		t.Fatal(err)
	}
	mgr := hostcore.NewPairedHostManager(nil, replica, hostcore.PairedHostManagerConfig{})
	if err := mgr.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer mgr.Stop()
	record := hostcore.HostRecord{HostID: hostID, Kind: kind, WorkspaceID: workspace,
		DeviceID: replica.DeviceID(), Local: true, Socket: socket}
	if err := mgr.AddLocalHost(record); err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(started); err == nil {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatalf("GUI write did not start a host turn: %s", stderr.String())
		case <-time.After(10 * time.Millisecond):
		}
	}
	mgr.Stop()
	if err := replica.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(resume, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for {
		exec, exists, err := r.docs.ChatItemExec(chat.ID, itemID)
		if err == nil && exists && exec == "done" {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatalf("host did not finish after GUI disconnect: state=%+v err=%v %s", exec, err, stderr.String())
		case <-time.After(10 * time.Millisecond):
		}
	}

	reopened, err := localstore.OpenService(replicaDir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	reconnected := hostcore.NewPairedHostManager(nil, reopened, hostcore.PairedHostManagerConfig{})
	if err := reconnected.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer reconnected.Stop()
	if err := reconnected.AddLocalHost(record); err != nil {
		t.Fatal(err)
	}
	for {
		items, err := reopened.LoadChatItems(chat.ID)
		for _, item := range items {
			if item.Kind == core.ChatAssistant && item.Text == "finished after GUI quit" {
				return
			}
		}
		select {
		case <-ctx.Done():
			t.Fatalf("reopened GUI did not reconstruct the host reply: %v", err)
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func waitLocalEvent(t *testing.T, ctx context.Context, client core.PairedClient, name, payload string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	for {
		select {
		case ev, open := <-client.Events():
			if !open {
				t.Fatalf("connection closed before %s", name)
			}
			if ev.Name == name && bytes.Contains(ev.Data, []byte(payload)) {
				return
			}
		case <-ctx.Done():
			t.Fatalf("host did not publish %s containing %q", name, payload)
		}
	}
}

// TestRunServesTheLocalGUIOverUnixSocket is the host side of the GUI split: a
// running host publishes a same-user socket and its document identity, answers
// a local client without pairing, and removes the discovery file on exit.
func TestRunServesTheLocalGUIOverUnixSocket(t *testing.T) {
	_, _ = tempHostPaths(t)
	dir := shortLocalDir(t)
	socket := filepath.Join(dir, "host.sock")
	endpointPath := filepath.Join(dir, "host.local.json")
	t.Setenv("JIJM_LOCAL_SOCKET", socket)
	t.Setenv("JIJM_LOCAL_ENDPOINT", endpointPath)

	docs, err := localstore.OpenService(core.LocalDocsDir())
	if err != nil {
		t.Fatal(err)
	}
	project := core.Project{ID: "91dd6eaf", Name: "Project", Path: t.TempDir()}
	if err := docs.UpsertProject(project); err != nil {
		_ = docs.Close()
		t.Fatal(err)
	}
	if err := docs.Close(); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	var stderr lockedBuffer
	done := make(chan struct{})
	var exitCode int
	go func() {
		defer close(done)
		exitCode = run(ctx, []string{"run"}, &bytes.Buffer{}, &stderr)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})

	var endpoint remote.LocalEndpoint
	deadline := time.Now().Add(5 * time.Second)
	for {
		var err error
		endpoint, err = remote.ReadLocalEndpoint(endpointPath)
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("local endpoint not written: %v; stderr = %q", err, stderr.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
	if endpoint.Socket != socket {
		t.Fatalf("endpoint socket = %q, want %q", endpoint.Socket, socket)
	}
	if endpoint.WorkspaceID == "" || endpoint.HostID == "" || endpoint.HostKind == "" {
		t.Fatalf("endpoint identity = %+v", endpoint)
	}
	if endpoint.PID != os.Getpid() {
		t.Fatalf("endpoint pid = %d, want %d", endpoint.PID, os.Getpid())
	}

	client, err := remote.NewLocalTransport(endpoint.Socket).OpenClient(ctx, remote.ClientConfig{
		DeviceID:   "gui-test",
		DeviceName: "jijm GUI",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	var pong struct {
		ServerMS int64 `json:"server_ms"`
	}
	if err := client.Call(ctx, "ping", nil, &pong); err != nil {
		t.Fatal(err)
	}
	if pong.ServerMS == 0 {
		t.Fatal("ping returned no server time")
	}
	waitLocalEvent(t, ctx, client, "projects", project.ID)
	second, err := remote.NewLocalTransport(endpoint.Socket).OpenClient(ctx, remote.ClientConfig{DeviceID: "gui-second"})
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	waitLocalEvent(t, ctx, second, "projects", project.ID)

	callMobile := func(req remote.LocalMobileRequest) remote.LocalMobileResult {
		t.Helper()
		var result remote.LocalMobileResult
		if err := client.Call(ctx, remote.LocalMobileMethod, req, &result); err != nil {
			t.Fatal(err)
		}
		if err := result.Err(); err != nil {
			t.Fatal(err)
		}
		return result
	}
	port := freeUDPPort(t)
	callMobile(remote.LocalMobileRequest{Action: "port", Port: port})
	on := true
	callMobile(remote.LocalMobileRequest{Action: "enabled", Enabled: &on})
	pairResult := callMobile(remote.LocalMobileRequest{Action: "pair", Name: "Test phone"})
	pair, err := remote.ParsePairingURI(pairResult.URI)
	if err != nil || pair.Port != port || pair.HostID != endpoint.HostID {
		t.Fatal("local GUI did not receive the host's pairing link")
	}
	paired, err := remote.Dial(ctx, remote.ClientConfig{
		Addrs: []string{fmt.Sprintf("127.0.0.1:%d", port)}, DeviceID: pair.DeviceID,
		CertFingerprint: pair.CertFingerprint, PSK: pair.PSK,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer paired.Close()
	if err := paired.Call(ctx, remote.LocalMobileMethod, remote.LocalMobileRequest{Action: "state"}, nil); !errors.Is(err, remote.ErrUnsupported) {
		var protocolErr *remote.ProtocolError
		if !errors.As(err, &protocolErr) || protocolErr.Code != "unsupported" {
			t.Fatalf("paired client reached local-only settings: %v", err)
		}
	}
	on = false
	callMobile(remote.LocalMobileRequest{Action: "enabled", Enabled: &on})

	// A real host call proves the serial loop, documents and chat runtime are
	// serving the socket, not only the transport handshake.
	var created struct {
		ChatID string `json:"chat_id"`
	}
	if err := client.Call(ctx, "chat.new", map[string]string{"project_id": project.ID}, &created); err != nil {
		t.Fatal(err)
	}
	if created.ChatID == "" {
		t.Fatal("chat.new returned no chat id")
	}

	cancel()
	select {
	case <-done:
		if exitCode != 0 {
			t.Fatalf("run exit = %d, stderr = %q", exitCode, stderr.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("run did not exit after cancel")
	}
	if _, err := os.Stat(endpointPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("local endpoint still exists after exit: %v", err)
	}
}
