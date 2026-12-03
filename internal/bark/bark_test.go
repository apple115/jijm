package bark

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSendPostsDeviceKeyAndMessage(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
		}
		if r.URL.Path != "/push" {
			t.Errorf("path = %s, want /push", r.URL.Path)
		}
		if ct := r.Header.Get("Content-Type"); ct != "application/json" {
			t.Errorf("content-type = %q, want application/json", ct)
		}
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("decode body: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"code":200,"message":"success"}`)
	}))
	defer srv.Close()

	err := (Sender{}).Send(context.Background(), Config{Key: "k1", Server: srv.URL}, Message{
		Title: "构建完成",
		Body:  "jijm 0.1.85 已安装",
		URL:   "jijm://chat/bbbb0001",
		Group: "jijm",
	})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	for _, key := range []string{"device_key", "title", "body", "url", "group"} {
		if got[key] == nil {
			t.Fatalf("%s missing from payload: %#v", key, got)
		}
	}
	if got["device_key"] != "k1" {
		t.Fatalf("device_key = %v, want k1", got["device_key"])
	}
	if got["title"] != "构建完成" || got["body"] != "jijm 0.1.85 已安装" {
		t.Fatalf("title/body = %v/%v", got["title"], got["body"])
	}
	if got["url"] != "jijm://chat/bbbb0001" || got["group"] != "jijm" {
		t.Fatalf("url/group = %v/%v", got["url"], got["group"])
	}
}

func TestSendRefusesMissingKey(t *testing.T) {
	err := (Sender{}).Send(context.Background(), Config{Server: "http://127.0.0.1:1"}, Message{Body: "x"})
	if !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("err = %v, want ErrNotConfigured", err)
	}
}

func TestSendReportsProviderCode(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"code":400,"message":"failed to get device token"}`)
	}))
	defer srv.Close()

	err := (Sender{}).Send(context.Background(), Config{Key: "bad", Server: srv.URL}, Message{Body: "x"})
	if err == nil || !strings.Contains(err.Error(), "failed to get device token") {
		t.Fatalf("err = %v, want provider message", err)
	}
}

func TestSendReportsHTTPStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "upstream down", http.StatusBadGateway)
	}))
	defer srv.Close()

	err := (Sender{}).Send(context.Background(), Config{Key: "k", Server: srv.URL}, Message{Body: "x"})
	if err == nil || !strings.Contains(err.Error(), "502") {
		t.Fatalf("err = %v, want HTTP 502", err)
	}
}

func TestSendRejectsInvalidServer(t *testing.T) {
	for _, server := range []string{"ftp://bark.example.com", "bark.example.com", "https://"} {
		if err := (Sender{}).Send(context.Background(), Config{Key: "k", Server: server}, Message{Body: "x"}); err == nil {
			t.Fatalf("server %q accepted", server)
		}
	}
}

func TestConfigDefaultsToOfficialServer(t *testing.T) {
	cfg, err := (Config{Key: "k"}).normalized()
	if err != nil {
		t.Fatalf("normalized: %v", err)
	}
	if cfg.Server != "https://api.day.app" {
		t.Fatalf("server = %q", cfg.Server)
	}
}

func TestSendHonorsContextCancellation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(2 * time.Second)
		io.WriteString(w, `{"code":200}`)
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := (Sender{}).Send(ctx, Config{Key: "k", Server: srv.URL}, Message{Body: "x"})
	if err == nil {
		t.Fatal("Send succeeded despite cancelled context")
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("Send took %v after cancellation", elapsed)
	}
}

func TestParseInputAcceptsKeyOrFullURL(t *testing.T) {
	cases := []struct {
		input  string
		fall   string
		key    string
		server string
	}{
		{"https://api.day.app/abc123/", "", "abc123", "https://api.day.app"},
		{"https://bark.example.com/bark/abc123", "", "abc123", "https://bark.example.com/bark"},
		{"abc123", "https://bark.example.com", "abc123", "https://bark.example.com"},
		{"  abc123  ", "", "abc123", ""},
		{"", "https://bark.example.com", "", ""},
	}
	for _, tc := range cases {
		cfg, err := ParseInput(tc.input, tc.fall)
		if err != nil {
			t.Fatalf("ParseInput(%q): %v", tc.input, err)
		}
		if cfg.Key != tc.key || cfg.Server != tc.server {
			t.Fatalf("ParseInput(%q) = %+v, want key %q server %q", tc.input, cfg, tc.key, tc.server)
		}
	}
}

func TestParseInputRejectsURLWithoutKey(t *testing.T) {
	for _, input := range []string{"https://api.day.app/", "ftp://api.day.app/key", "not a url with ://"} {
		if _, err := ParseInput(input, ""); err == nil {
			t.Fatalf("ParseInput(%q) accepted", input)
		}
	}
}

func TestCompletionDefaultsOn(t *testing.T) {
	if !(Config{}).CompletionEnabled() {
		t.Fatal("a missing completion field must mean on")
	}
	off := false
	if (Config{Completion: &off}).CompletionEnabled() {
		t.Fatal("completion off was ignored")
	}
	on := true
	if !(Config{Completion: &on}).CompletionEnabled() {
		t.Fatal("completion on was ignored")
	}
}
