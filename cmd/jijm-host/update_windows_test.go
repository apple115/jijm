package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func makeTestZip(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip create %s: %v", name, err)
		}
		if _, err := w.Write(content); err != nil {
			t.Fatalf("zip write %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

func TestWindowsZipUpdateSwapAndCheck(t *testing.T) {
	dir := t.TempDir()
	hostBin := filepath.Join(dir, "jijm-host.exe")
	wincastBin := filepath.Join(dir, "jijm-wincast.exe")
	if err := os.WriteFile(hostBin, []byte("old-host-v1"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wincastBin, []byte("old-wincast-v1"), 0o755); err != nil {
		t.Fatal(err)
	}

	newHostBytes := []byte("new-host-v2")
	newWincastBytes := []byte("new-wincast-v2")
	zipBytes := makeTestZip(t, map[string][]byte{
		"jijm-host.exe":    newHostBytes,
		"jijm-wincast.exe": newWincastBytes,
	})
	zipSum := sha256.Sum256(zipBytes)
	binSum := sha256.Sum256(newHostBytes)

	var srv *httptest.Server
	mux := http.NewServeMux()
	mux.HandleFunc("/jijm-host-manifest.json", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(hostManifest{
			App:     "jijm-host",
			Version: "0.3.0",
			Architectures: map[string]hostAsset{
				"windows-amd64": {
					Name:         "jijm-host-windows-amd64.zip",
					SHA256:       hex.EncodeToString(zipSum[:]),
					BinarySHA256: hex.EncodeToString(binSum[:]),
					Size:         int64(len(zipBytes)),
					URL:          srv.URL + "/jijm-host-windows-amd64.zip",
				},
			},
		})
	})
	mux.HandleFunc("/jijm-host-windows-amd64.zip", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(zipBytes)
	})
	srv = httptest.NewServer(mux)
	defer srv.Close()

	var calls []string
	var stdout, stderr bytes.Buffer
	env := &updateEnv{
		httpClient: srv.Client(),
		run: func(name string, args ...string) (string, error) {
			calls = append(calls, strings.Join(append([]string{name}, args...), " "))
			return "", nil
		},
		sleep:   func(time.Duration) {},
		now:     func() time.Time { return time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC) },
		getuid:  func() int { return -1 }, // Windows returns -1 for os.Getuid()
		out:     &stdout,
		err:     &stderr,
		base:    srv.URL,
		bin:     hostBin,
		service: "jijm-host",
		osName:  "windows",
		arch:    "amd64",
	}

	// 1. --check reports update available (exit 1).
	if code := runUpdate(env, true); code != 1 {
		t.Fatalf("--check exit = %d, want 1 (stdout=%q stderr=%q)", code, stdout.String(), stderr.String())
	}

	// 2. Full update extracts zip, swaps both .exe files with .old backups, and restarts schtasks.
	stdout.Reset()
	stderr.Reset()
	if code := runUpdate(env, false); code != 0 {
		t.Fatalf("update exit = %d, want 0 (stdout=%q stderr=%q)", code, stdout.String(), stderr.String())
	}

	gotHost, err := os.ReadFile(hostBin)
	if err != nil || string(gotHost) != string(newHostBytes) {
		t.Fatalf("jijm-host.exe = %q (%v), want %q", gotHost, err, newHostBytes)
	}
	gotWincast, err := os.ReadFile(wincastBin)
	if err != nil || string(gotWincast) != string(newWincastBytes) {
		t.Fatalf("jijm-wincast.exe = %q (%v), want %q", gotWincast, err, newWincastBytes)
	}
	oldHost, err := os.ReadFile(hostBin + ".old")
	if err != nil || string(oldHost) != "old-host-v1" {
		t.Fatalf("jijm-host.exe.old = %q (%v), want old-host-v1", oldHost, err)
	}
	if len(calls) != 2 || calls[0] != "schtasks /End /TN jijm-host" || calls[1] != "schtasks /Run /TN jijm-host" {
		t.Fatalf("schtasks calls = %v", calls)
	}

	// 3. Subsequent --check reports up to date (exit 0) via BinarySHA256.
	stdout.Reset()
	if code := runUpdate(env, true); code != 0 {
		t.Fatalf("post-update --check exit = %d, want 0 (stdout=%q)", code, stdout.String())
	}
	if !strings.Contains(stdout.String(), "up to date") {
		t.Fatalf("stdout = %q, want 'up to date'", stdout.String())
	}

	// 4. Non-elevated Windows update refuses with clear Administrator message while --check still works.
	env.isElevated = func() bool { return false }
	stderr.Reset()
	if code := runUpdate(env, false); code != 1 {
		t.Fatalf("unelevated update exit = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "Administrator") {
		t.Fatalf("unelevated stderr = %q, want Administrator guidance", stderr.String())
	}
}
