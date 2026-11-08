package remote

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestServerGitStatus(t *testing.T) {
	srv, _, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	resp := client.request(t, "git.status", map[string]any{"project_id": "proj-1"})
	if !resp.OK {
		t.Fatalf("git.status failed: %+v", resp.Error)
	}
	var status GitStatusResult
	if err := json.Unmarshal(resp.Result, &status); err != nil {
		t.Fatal(err)
	}
	if status.ProjectID != "proj-1" || status.Branch != "feat/mobile-delta" || status.Changed != 1 {
		t.Fatalf("status = %+v", status)
	}
	if len(status.Entries) != 1 || status.Entries[0] != (GitEntry{X: " ", Y: "M", Path: "internal/remote/server.go"}) {
		t.Fatalf("entries = %+v", status.Entries)
	}
	if status.Stat.Text == "" || status.Stat.Truncated || status.Error != "" {
		t.Fatalf("status = %+v", status)
	}
	if len(status.Log) != 1 || status.Log[0].Hash != "abc1234" || status.Log[0].TimeMS != 1700000000000 {
		t.Fatalf("log = %+v", status.Log)
	}
}

func TestServerGitDiff(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	resp := client.request(t, "git.diff", map[string]any{
		"project_id": "proj-1",
		"entry": map[string]any{
			"x": " ", "y": "M", "path": "internal/remote/server.go", "orig": "",
		},
	})
	if !resp.OK {
		t.Fatalf("git.diff failed: %+v", resp.Error)
	}
	var diff GitFileDiffResult
	if err := json.Unmarshal(resp.Result, &diff); err != nil {
		t.Fatal(err)
	}
	if diff.Path != "internal/remote/server.go" || diff.Untracked || diff.Error != "" {
		t.Fatalf("diff = %+v", diff)
	}
	if diff.Work.Text != "@@ -1 +1 @@\n-old\n+new\n" || diff.Staged.Text != "" {
		t.Fatalf("diff sections = %+v", diff)
	}
	backend.mu.Lock()
	calls := append([]GitEntry(nil), backend.gitDiffCalls...)
	backend.mu.Unlock()
	if len(calls) != 1 || calls[0] != (GitEntry{X: " ", Y: "M", Path: "internal/remote/server.go"}) {
		t.Fatalf("diff calls = %+v", calls)
	}

	resp = client.request(t, "git.diff", map[string]any{})
	if resp.OK || resp.Error == nil || resp.Error.Code != "bad_request" {
		t.Fatalf("missing project_id response = %+v", resp)
	}
}

func TestServerGitUnknownProject(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	backend.mu.Lock()
	backend.gitStatusErr = ErrUnknownProject
	backend.gitDiffErr = ErrUnknownProject
	backend.mu.Unlock()

	resp := client.request(t, "git.status", map[string]any{"project_id": "missing"})
	if resp.OK || resp.Error == nil || resp.Error.Code != "unknown_project" {
		t.Fatalf("status response = %+v", resp)
	}
	resp = client.request(t, "git.diff", map[string]any{
		"project_id": "missing",
		"entry":      map[string]any{"x": " ", "y": "M", "path": "a.go"},
	})
	if resp.OK || resp.Error == nil || resp.Error.Code != "unknown_project" {
		t.Fatalf("diff response = %+v", resp)
	}
}

// TestServerGitDoesNotBlockChat proves a Git read runs off the read loop:
// chat.open still answers on the same connection while GitStatus is blocked.
func TestServerGitDoesNotBlockChat(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	client.readEvent(t, "hello", 2*time.Second)

	gate := make(chan struct{})
	backend.mu.Lock()
	backend.gitStatusGate = gate
	backend.mu.Unlock()

	client.nextID++
	gitID := client.nextID
	raw, err := json.Marshal(map[string]any{
		"id":     gitID,
		"method": "git.status",
		"params": map[string]any{"project_id": "proj-1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	client.writeFrame(t, raw)

	resp := client.request(t, "chat.open", map[string]any{"chat_id": "chat-1"})
	if !resp.OK {
		t.Fatalf("chat.open while git pending failed: %+v", resp.Error)
	}

	close(gate)
	deadline := time.Now().Add(5 * time.Second)
	for {
		msg := client.readMessage(t, time.Until(deadline))
		if msg.Event != "" || msg.ID != gitID {
			continue
		}
		if !msg.OK {
			t.Fatalf("git.status failed after the gate opened: %+v", msg.Error)
		}
		break
	}
}

func TestServerGitStatusCapsText(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	// The cut lands in the middle of a multi-byte rune; the clamped text
	// must stop at the boundary before it.
	text := strings.Repeat("a", maxGitTextBytes-1) + "é" + strings.Repeat("b", 1024)
	backend.mu.Lock()
	backend.gitStatus.Stat = GitText{Text: text}
	backend.mu.Unlock()

	resp := client.request(t, "git.status", map[string]any{"project_id": "proj-1"})
	if !resp.OK {
		t.Fatalf("git.status failed: %+v", resp.Error)
	}
	var status GitStatusResult
	if err := json.Unmarshal(resp.Result, &status); err != nil {
		t.Fatal(err)
	}
	if !status.Stat.Truncated {
		t.Fatal("oversize stat was not marked truncated")
	}
	if len(status.Stat.Text) > maxGitTextBytes {
		t.Fatalf("stat text is %d bytes", len(status.Stat.Text))
	}
	if !utf8.ValidString(status.Stat.Text) {
		t.Fatal("stat text split a UTF-8 rune")
	}
	if status.Stat.Text != text[:maxGitTextBytes-1] {
		t.Fatalf("stat text ended at %d, want the rune boundary at %d", len(status.Stat.Text), maxGitTextBytes-1)
	}
}
