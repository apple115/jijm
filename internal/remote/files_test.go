package remote

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
)

func TestServerFilesListRoundTrip(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	backend.mu.Lock()
	backend.filesList = FilesListResult{Path: "src", Entries: []FileEntry{
		{Name: "app", Path: "src/app", Dir: true},
		{Name: "main.go", Path: "src/main.go", Size: 42},
	}}
	backend.mu.Unlock()

	resp := client.request(t, "files.list", map[string]any{"project_id": "proj-1", "dir": "src"})
	if !resp.OK {
		t.Fatalf("files.list failed: %+v", resp.Error)
	}
	var result FilesListResult
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatal(err)
	}
	if result.Path != "src" || len(result.Entries) != 2 {
		t.Fatalf("result = %+v", result)
	}
	if result.Entries[0] != (FileEntry{Name: "app", Path: "src/app", Dir: true}) {
		t.Fatalf("entry 0 = %+v", result.Entries[0])
	}
	if result.Entries[1] != (FileEntry{Name: "main.go", Path: "src/main.go", Size: 42}) {
		t.Fatalf("entry 1 = %+v", result.Entries[1])
	}

	backend.mu.Lock()
	calls := append([]filesListCall(nil), backend.filesListCalls...)
	backend.mu.Unlock()
	if len(calls) != 1 || calls[0].projectID != "proj-1" || calls[0].dir != "src" {
		t.Fatalf("calls = %+v", calls)
	}

	// An empty dir means the project root, and the result must carry an
	// entries array rather than null.
	backend.mu.Lock()
	backend.filesList = FilesListResult{}
	backend.mu.Unlock()
	resp = client.request(t, "files.list", map[string]any{"project_id": "proj-1"})
	if !resp.OK {
		t.Fatalf("root files.list failed: %+v", resp.Error)
	}
	var root FilesListResult
	if err := json.Unmarshal(resp.Result, &root); err != nil {
		t.Fatal(err)
	}
	if root.Path != "" || root.Entries == nil || len(root.Entries) != 0 {
		t.Fatalf("root = %+v", root)
	}
	backend.mu.Lock()
	calls = append([]filesListCall(nil), backend.filesListCalls...)
	backend.mu.Unlock()
	if calls[len(calls)-1].dir != "" {
		t.Fatalf("root call dir = %q", calls[len(calls)-1].dir)
	}
}

func TestServerFilesReadRoundTrip(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	backend.mu.Lock()
	backend.filesRead = FilesReadResult{
		Path: "internal/remote/files.go", Size: 120, Truncated: true, Text: "package remote\n",
	}
	backend.mu.Unlock()

	resp := client.request(t, "files.read", map[string]any{
		"project_id": "proj-1", "path": "internal/remote/files.go",
	})
	if !resp.OK {
		t.Fatalf("files.read failed: %+v", resp.Error)
	}
	var result FilesReadResult
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatal(err)
	}
	if result.Path != "internal/remote/files.go" || result.Size != 120 ||
		!result.Truncated || result.Binary || result.Text != "package remote\n" {
		t.Fatalf("result = %+v", result)
	}

	backend.mu.Lock()
	calls := append([]filesReadCall(nil), backend.filesReadCalls...)
	backend.mu.Unlock()
	if len(calls) != 1 || calls[0].projectID != "proj-1" || calls[0].path != "internal/remote/files.go" {
		t.Fatalf("calls = %+v", calls)
	}
}

func TestServerFilesRejectsBadRequests(t *testing.T) {
	srv, _, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	for _, tc := range []struct {
		method string
		params map[string]any
	}{
		{"files.list", map[string]any{}},
		{"files.list", map[string]any{"project_id": ""}},
		{"files.read", map[string]any{}},
		{"files.read", map[string]any{"project_id": "proj-1"}},
		{"files.read", map[string]any{"project_id": "proj-1", "path": ""}},
	} {
		resp := client.request(t, tc.method, tc.params)
		if resp.OK || resp.Error == nil || resp.Error.Code != "bad_request" {
			t.Fatalf("%s %v response = %+v", tc.method, tc.params, resp)
		}
	}
}

func TestServerFilesUnknownProject(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	backend.mu.Lock()
	backend.filesListErr = ErrUnknownProject
	backend.filesReadErr = ErrUnknownProject
	backend.mu.Unlock()

	resp := client.request(t, "files.list", map[string]any{"project_id": "missing"})
	if resp.OK || resp.Error == nil || resp.Error.Code != "unknown_project" {
		t.Fatalf("list response = %+v", resp)
	}
	resp = client.request(t, "files.read", map[string]any{"project_id": "missing", "path": "a.go"})
	if resp.OK || resp.Error == nil || resp.Error.Code != "unknown_project" {
		t.Fatalf("read response = %+v", resp)
	}
}

// TestServerFilesPathEscape proves a refused path travels as bad_request, the
// same typed error the backend returns for a path outside the project root.
func TestServerFilesPathEscape(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	backend.mu.Lock()
	backend.filesReadErr = ErrFileInvalid
	backend.mu.Unlock()

	resp := client.request(t, "files.read", map[string]any{
		"project_id": "proj-1", "path": "../../etc/passwd",
	})
	if resp.OK || resp.Error == nil || resp.Error.Code != "bad_request" {
		t.Fatalf("read response = %+v", resp)
	}
	if resp.Error.Message == "" {
		t.Fatal("escape rejection has no message")
	}
}

// TestServerFilesListFitsOneFrame proves a listing whose encoded body would
// exceed one encrypted frame is still delivered: the tail is dropped instead
// of Seal silently discarding the response.
func TestServerFilesListFitsOneFrame(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	entries := make([]FileEntry, MaxFilesListEntries)
	for i := range entries {
		name := strings.Repeat("n", 300) + strconv.Itoa(i)
		entries[i] = FileEntry{Name: name, Path: name, Size: 7}
	}
	backend.mu.Lock()
	backend.filesList = FilesListResult{Entries: entries}
	backend.mu.Unlock()

	resp := client.request(t, "files.list", map[string]any{"project_id": "proj-1"})
	if !resp.OK {
		t.Fatalf("files.list failed: %+v", resp.Error)
	}
	var result FilesListResult
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Entries) == 0 || len(result.Entries) > MaxFilesListEntries {
		t.Fatalf("entries = %d", len(result.Entries))
	}
}

// TestServerFilesReadFitsOneFrame proves control-heavy text that expands
// under JSON escaping cannot push a read response past one frame.
func TestServerFilesReadFitsOneFrame(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	backend.mu.Lock()
	backend.filesRead = FilesReadResult{
		Path: "odd.txt", Size: MaxFilesReadBytes, Truncated: true,
		Text: strings.Repeat("\x01", MaxFilesReadBytes),
	}
	backend.mu.Unlock()

	resp := client.request(t, "files.read", map[string]any{"project_id": "proj-1", "path": "odd.txt"})
	if !resp.OK {
		t.Fatalf("files.read failed: %+v", resp.Error)
	}
	var result FilesReadResult
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatal(err)
	}
	if !result.Truncated || len(result.Text) == 0 || len(result.Text) >= MaxFilesReadBytes {
		t.Fatalf("text = %d bytes, truncated = %v", len(result.Text), result.Truncated)
	}
}
