package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func readSettingsFile(t *testing.T, path string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read settings: %v", err)
	}
	var settings map[string]any
	if err := json.Unmarshal(raw, &settings); err != nil {
		t.Fatalf("decode settings: %v", err)
	}
	return settings
}

func TestBarkCommandWritesConfigAndPreservesOtherKeys(t *testing.T) {
	settings, _ := tempHostPaths(t)
	if err := os.WriteFile(settings, []byte(`{"model":"opus","theme":"dark","bark":{"key":"old"}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{
		"bark", "--key", "https://bark.example.com/abc123/",
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, stderr.String())
	}

	saved := readSettingsFile(t, settings)
	if saved["model"] != "opus" || saved["theme"] != "dark" {
		t.Fatalf("unrelated settings lost: %#v", saved)
	}
	barkCfg, ok := saved["bark"].(map[string]any)
	if !ok {
		t.Fatalf("bark missing: %#v", saved)
	}
	if barkCfg["key"] != "abc123" || barkCfg["server"] != "https://bark.example.com" {
		t.Fatalf("bark = %#v", barkCfg)
	}
}

func TestBarkCommandShowsMaskedKey(t *testing.T) {
	settings, _ := tempHostPaths(t)
	if err := os.WriteFile(settings, []byte(`{"bark":{"key":"abcdef123456","server":"https://api.day.app"}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{"bark"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, stderr.String())
	}
	out := stdout.String()
	if strings.Contains(out, "abcdef123456") {
		t.Fatalf("stdout leaked the key: %q", out)
	}
	if !strings.Contains(out, "abcdef") || !strings.Contains(out, "3456") {
		t.Fatalf("stdout = %q, want a masked key", out)
	}
}

func TestBarkCommandTestSendsNotification(t *testing.T) {
	_, _ = tempHostPaths(t)
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		io.WriteString(w, `{"code":200}`)
	}))
	defer srv.Close()

	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{
		"bark", "--key", "k1", "--server", srv.URL, "--test",
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, stderr.String())
	}
	if got["device_key"] != "k1" {
		t.Fatalf("payload = %#v", got)
	}
	if !strings.Contains(stdout.String(), "已发送") {
		t.Fatalf("stdout = %q", stdout.String())
	}
}

func TestBarkCommandClearRemovesConfig(t *testing.T) {
	settings, _ := tempHostPaths(t)
	if err := os.WriteFile(settings, []byte(`{"bark":{"key":"k1"},"model":"opus"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := run(context.Background(), []string{"bark", "--clear"}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, stderr.String())
	}
	saved := readSettingsFile(t, settings)
	if _, ok := saved["bark"]; ok {
		t.Fatalf("bark still saved: %#v", saved)
	}
	if saved["model"] != "opus" {
		t.Fatalf("unrelated settings lost: %#v", saved)
	}
}

func TestBarkCommandTestWithoutConfigFails(t *testing.T) {
	tempHostPaths(t)
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{"bark", "--test"}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("exit = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "未配置 Key") {
		t.Fatalf("stderr = %q", stderr.String())
	}
}

func TestBarkCommandCompletionFlag(t *testing.T) {
	settings, _ := tempHostPaths(t)
	var stdout, stderr bytes.Buffer
	if code := run(context.Background(), []string{"bark", "--key", "k1"}, &stdout, &stderr); code != 0 {
		t.Fatalf("save key: exit %d, stderr %s", code, stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	if code := run(context.Background(), []string{"bark", "--completion", "off"}, &stdout, &stderr); code != 0 {
		t.Fatalf("completion off: exit %d, stderr %s", code, stderr.String())
	}
	saved := readSettingsFile(t, settings)
	barkCfg := saved["bark"].(map[string]any)
	if barkCfg["completion"] != false {
		t.Fatalf("completion = %#v", barkCfg["completion"])
	}
	stdout.Reset()
	stderr.Reset()
	if code := run(context.Background(), []string{"bark"}, &stdout, &stderr); code != 0 {
		t.Fatalf("show: exit %d", code)
	}
	if !strings.Contains(stdout.String(), "completion: off") {
		t.Fatalf("stdout = %q", stdout.String())
	}
	if code := run(context.Background(), []string{"bark", "--completion", "on"}, &stdout, &stderr); code != 0 {
		t.Fatalf("completion on: exit %d", code)
	}
	saved = readSettingsFile(t, settings)
	if saved["bark"].(map[string]any)["completion"] != true {
		t.Fatalf("completion = %#v", saved["bark"])
	}
}

func TestBarkCommandRejectsBadCompletion(t *testing.T) {
	tempHostPaths(t)
	var stdout, stderr bytes.Buffer
	if code := run(context.Background(), []string{"bark", "--completion", "maybe"}, &stdout, &stderr); code != 1 {
		t.Fatalf("exit = %d, want 1", code)
	}
}

func TestBarkCommandCompletionWithoutKeyFails(t *testing.T) {
	tempHostPaths(t)
	var stdout, stderr bytes.Buffer
	if code := run(context.Background(), []string{"bark", "--completion", "off"}, &stdout, &stderr); code != 1 {
		t.Fatalf("exit = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "先配置 Key") {
		t.Fatalf("stderr = %q", stderr.String())
	}
}
