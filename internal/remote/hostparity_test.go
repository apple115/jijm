package remote

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"jijm/internal/host"
)

type parityRestartBackend struct {
	*fakeBackend
	mu       sync.Mutex
	restarts []string
}

func (b *parityRestartBackend) RestartChat(chatID string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.restarts = append(b.restarts, chatID)
	return nil
}

func TestServerServesChatRestartRPC(t *testing.T) {
	backend := &parityRestartBackend{fakeBackend: newFakeBackend()}
	srv, device, certPEM := newTestServerWith(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	resp := client.request(t, "chat.restart", map[string]any{"chat_id": "chat-1"})
	if !resp.OK {
		t.Fatalf("chat.restart failed: %+v", resp.Error)
	}
	backend.mu.Lock()
	if len(backend.restarts) != 1 || backend.restarts[0] != "chat-1" {
		t.Fatalf("restarts = %+v", backend.restarts)
	}
	backend.mu.Unlock()
}

func TestServerChatRestartUnsupportedWithoutBackend(t *testing.T) {
	srv, device, certPEM := newTestServerWith(t, newFakeBackend())
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	resp := client.request(t, "chat.restart", map[string]any{"chat_id": "chat-1"})
	if resp.OK || resp.Error == nil || resp.Error.Code != "unsupported" {
		t.Fatalf("chat.restart = %+v, want unsupported", resp)
	}
}

func TestServerServesFilesSearchFromHost(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "src", "app.go"), []byte("package app"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "node_modules"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "node_modules", "app.js"), []byte("ignored"), 0o644); err != nil {
		t.Fatal(err)
	}
	local := host.NewLocalHost("test", nil, func(context.Context, host.ProjectRef) (host.Target, error) {
		return host.Target{Cwd: root}, nil
	}, host.Caps{})
	backend := &domainsTestBackend{fakeBackend: newFakeBackend(), local: local}
	srv, device, certPEM := newTestServerWith(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	resp := client.request(t, "files.search", map[string]any{
		"project_id": "proj-1", "query": "app", "limit": 10,
	})
	if !resp.OK {
		t.Fatalf("files.search failed: %+v", resp.Error)
	}
	var result FilesSearchResult
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Paths) != 1 || result.Paths[0] != "src/app.go" || result.Truncated {
		t.Fatalf("search = %+v", result)
	}
	resp = client.request(t, "files.search", map[string]any{
		"project_id": "proj-1", "query": "app", "limit": 1,
	})
	if !resp.OK {
		t.Fatalf("limited files.search failed: %+v", resp.Error)
	}
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Paths) != 1 || !result.Truncated {
		t.Fatalf("limited search = %+v", result)
	}
	resp = client.request(t, "files.search", map[string]any{"project_id": "proj-1", "query": "  "})
	if resp.OK || resp.Error == nil || resp.Error.Code != "bad_request" {
		t.Fatalf("empty query = %+v, want bad_request", resp)
	}
	resp = client.request(t, "files.search", map[string]any{"query": "app"})
	if resp.OK || resp.Error == nil || resp.Error.Code != "bad_request" {
		t.Fatalf("missing project = %+v, want bad_request", resp)
	}
}

func TestFilesSearchUnsupportedWithoutHostSearchingFix(t *testing.T) {
	backend := &hostOnlyBackend{local: host.NewLocalHost("test", nil, nil, host.Caps{})}
	srv, device, certPEM := newTestServerWith(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	resp := client.request(t, "files.search", map[string]any{"project_id": "proj-1", "query": "app"})
	if resp.OK || resp.Error == nil || resp.Error.Code != "unsupported" {
		t.Fatalf("files.search = %+v, want unsupported", resp)
	}
}

type hostOnlyBackend struct {
	*fakeBackend
	local *host.LocalHost
}

func (b *hostOnlyBackend) Host() host.Host { return hostSearchless{local: b.local} }

type hostSearchless struct {
	local *host.LocalHost
}

func (h hostSearchless) ID() string                              { return h.local.ID() }
func (h hostSearchless) Caps() host.Caps                         { return h.local.Caps() }
func (h hostSearchless) Files() host.Files                       { return h.local.Files() }
func (h hostSearchless) Git() host.Git                           { return h.local.Git() }
func (h hostSearchless) GitHub() host.GitHub                     { return h.local.GitHub() }
func (h hostSearchless) Terminal() host.Terminal                 { return h.local.Terminal() }
func (h hostSearchless) ProjectTerminals() host.ProjectTerminals { return h.local.ProjectTerminals() }
