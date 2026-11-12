package remote

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestServerDirListRoundTrip(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	backend.mu.Lock()
	backend.dirList = DirListResult{Path: "/home/u", Entries: []DirEntry{
		{Name: "src", Dir: true},
		{Name: "notes.txt", Size: 42},
	}}
	backend.mu.Unlock()

	// An empty path asks for the host user's home and answers with it.
	resp := client.request(t, "dir.list", map[string]any{"path": ""})
	if !resp.OK {
		t.Fatalf("dir.list failed: %+v", resp.Error)
	}
	var result DirListResult
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatal(err)
	}
	if result.Path != "/home/u" || len(result.Entries) != 2 {
		t.Fatalf("result = %+v", result)
	}
	if result.Entries[0] != (DirEntry{Name: "src", Dir: true}) {
		t.Fatalf("entry 0 = %+v", result.Entries[0])
	}
	if result.Entries[1] != (DirEntry{Name: "notes.txt", Size: 42}) {
		t.Fatalf("entry 1 = %+v", result.Entries[1])
	}

	backend.mu.Lock()
	calls := append([]dirListCall(nil), backend.dirListCalls...)
	backend.mu.Unlock()
	if len(calls) != 1 || calls[0].path != "" {
		t.Fatalf("calls = %+v, want the empty home request", calls)
	}

	// A relative or NUL-bearing path is a bad request, never a host path.
	for _, path := range []string{"relative/dir", "/tmp/\x00x"} {
		resp := client.request(t, "dir.list", map[string]any{"path": path})
		if resp.OK || resp.Error == nil || resp.Error.Code != "bad_request" {
			t.Fatalf("dir.list(%q) response = %+v", path, resp)
		}
	}
}

// TestServerDirListClampsOneFrame proves a huge listing still fits one
// encrypted frame instead of being silently dropped by Seal.
func TestServerDirListClampsOneFrame(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	entries := make([]DirEntry, 0, MaxFilesListEntries)
	for i := 0; i < MaxFilesListEntries; i++ {
		entries = append(entries, DirEntry{Name: strings.Repeat("n", 600) + string(rune('a'+i%26))})
	}
	backend.mu.Lock()
	backend.dirList = DirListResult{Path: "/huge", Entries: entries}
	backend.mu.Unlock()

	resp := client.request(t, "dir.list", map[string]any{"path": "/huge"})
	if !resp.OK {
		t.Fatalf("dir.list failed: %+v", resp.Error)
	}
	var result DirListResult
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatal(err)
	}
	if result.Entries == nil {
		t.Fatal("clamped entries decoded as null")
	}
	if len(result.Entries) == 0 || len(result.Entries) >= len(entries) {
		t.Fatalf("entries = %d, want a non-empty clamped list below %d", len(result.Entries), len(entries))
	}
	if result.Path != "/huge" {
		t.Fatalf("path = %q, want the requested directory", result.Path)
	}
}

// noDirBackend is a Backend that does not browse directories; dir.list must
// answer unsupported instead of guessing.
type noDirBackend struct{ Backend }

func TestServerDirListUnsupportedBackend(t *testing.T) {
	certPEM, keyPEM, err := GenerateCertificate()
	if err != nil {
		t.Fatal(err)
	}
	device, err := NewDevice("iPhone")
	if err != nil {
		t.Fatal(err)
	}
	srv := New(Config{
		Addr:    "127.0.0.1:0",
		Port:    DefaultPort,
		CertPEM: certPEM,
		KeyPEM:  keyPEM,
		Devices: []Device{device},
	}, noDirBackend{}, func(fn func()) { fn() })
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Stop)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	resp := client.request(t, "dir.list", map[string]any{"path": "/tmp"})
	if resp.OK || resp.Error == nil || resp.Error.Code != "unsupported" {
		t.Fatalf("response = %+v, want unsupported", resp)
	}
}

func TestFileNotRegularWireCode(t *testing.T) {
	if got := errorCode(ErrFileNotRegular); got != ErrorCodeFileNotRegular {
		t.Fatalf("errorCode = %q, want %q", got, ErrorCodeFileNotRegular)
	}
}

func TestValidDirListPath(t *testing.T) {
	for _, ok := range []string{"", "/", "/home/u", "/tmp/a b"} {
		if !ValidDirListPath(ok) {
			t.Errorf("ValidDirListPath(%q) = false", ok)
		}
	}
	for _, bad := range []string{"relative", "a/b", "/tmp/\x00x", "~/x"} {
		if ValidDirListPath(bad) {
			t.Errorf("ValidDirListPath(%q) = true", bad)
		}
	}
}
