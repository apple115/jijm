package remote

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"jijm/internal/host"
)

type watchCall struct {
	projectID string
	repo      string
	onChange  func(host.GitChange)
	stop      func()
}

type watchTestHost struct {
	fakeBackendHost
	mu      sync.Mutex
	started chan watchCall
	stopped chan struct{}
	current func(host.GitChange)
}

func (h *watchTestHost) WatchGit(_ context.Context, project host.ProjectRef, repo string, onChange func(host.GitChange)) (func(), error) {
	h.mu.Lock()
	h.current = onChange
	h.mu.Unlock()
	h.started <- watchCall{projectID: project.ProjectID, repo: repo, onChange: onChange}
	var once sync.Once
	return func() {
		once.Do(func() {
			h.mu.Lock()
			if h.current != nil {
				h.current = nil
			}
			h.mu.Unlock()
			h.stopped <- struct{}{}
		})
	}, nil
}

func (h *watchTestHost) emit(change host.GitChange) {
	h.mu.Lock()
	fn := h.current
	h.mu.Unlock()
	if fn != nil {
		fn(change)
	}
}

type watchTestBackend struct {
	*fakeBackend
	host host.Host
}

func (b *watchTestBackend) Host() host.Host { return b.host }

func TestServerGitWatchPushesChangesAndReplacesWatch(t *testing.T) {
	fb := newFakeBackend()
	h := &watchTestHost{
		fakeBackendHost: fakeBackendHost{b: fb},
		started:         make(chan watchCall, 4),
		stopped:         make(chan struct{}, 4),
	}
	backend := &watchTestBackend{fakeBackend: fb, host: h}
	srv, device, certPEM := newTestServerWith(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	client.readEvent(t, "hello", 2*time.Second)

	resp := client.request(t, "git.watch", map[string]any{"project_id": "proj-1", "repo": "/work/repoA"})
	if !resp.OK {
		t.Fatalf("git.watch failed: %+v", resp.Error)
	}
	var call watchCall
	select {
	case call = <-h.started:
	case <-time.After(2 * time.Second):
		t.Fatal("host watcher did not start")
	}
	if call.projectID != "proj-1" || call.repo != "/work/repoA" {
		t.Fatalf("watch target = %+v", call)
	}

	h.emit(host.GitChange{Refs: true})
	var raw json.RawMessage = client.readEvent(t, "git.changed", 2*time.Second)
	var changed gitChangedEvent
	if err := json.Unmarshal(raw, &changed); err != nil {
		t.Fatal(err)
	}
	if changed.ProjectID != "proj-1" || changed.Repo != "/work/repoA" || !changed.Refs {
		t.Fatalf("git.changed = %+v", changed)
	}

	// A second watch replaces the first; the old stop runs and new events
	// carry the new repo.
	resp = client.request(t, "git.watch", map[string]any{"project_id": "proj-1", "repo": "/work/repoB"})
	if !resp.OK {
		t.Fatalf("second git.watch failed: %+v", resp.Error)
	}
	select {
	case call = <-h.started:
	case <-time.After(2 * time.Second):
		t.Fatal("replacement watcher did not start")
	}
	if call.repo != "/work/repoB" {
		t.Fatalf("replacement target = %+v", call)
	}
	select {
	case <-h.stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("replaced watcher was not stopped")
	}
	h.emit(host.GitChange{Refs: false, Rescan: true})
	raw = client.readEvent(t, "git.changed", 2*time.Second)
	changed = gitChangedEvent{}
	if err := json.Unmarshal(raw, &changed); err != nil {
		t.Fatal(err)
	}
	if changed.Repo != "/work/repoB" || !changed.Rescan || changed.Refs {
		t.Fatalf("replacement git.changed = %+v", changed)
	}

	resp = client.request(t, "git.unwatch", map[string]any{})
	if !resp.OK {
		t.Fatalf("git.unwatch failed: %+v", resp.Error)
	}
	select {
	case <-h.stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("unwatched watcher was not stopped")
	}
}

func TestServerGitWatchUnsupportedWithoutWatcher(t *testing.T) {
	srv, _, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	client.readEvent(t, "hello", 2*time.Second)
	resp := client.request(t, "git.watch", map[string]any{"project_id": "proj-1"})
	if resp.OK || resp.Error == nil || resp.Error.Code != "unsupported" {
		t.Fatalf("git.watch on old host = %+v", resp)
	}
}
