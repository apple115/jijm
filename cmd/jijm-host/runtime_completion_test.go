package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"jijm/internal/core"
)

func writeBarkSettings(t *testing.T, path, server string, completion *bool) {
	t.Helper()
	barkCfg := map[string]any{"key": "k1", "server": server}
	if completion != nil {
		barkCfg["completion"] = *completion
	}
	raw, err := json.Marshal(map[string]any{"bark": barkCfg})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestHostTurnCompletedSendsBark(t *testing.T) {
	settings, _ := tempHostPaths(t)
	got := make(chan map[string]any, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		_ = json.NewDecoder(r.Body).Decode(&payload)
		got <- payload
		io.WriteString(w, `{"code":200}`)
	}))
	defer srv.Close()
	writeBarkSettings(t, settings, srv.URL, nil)

	r := &hostRuntime{}
	r.turnCompleted(core.Chat{ID: "c1", Title: "修登录"}, "t1", "done", "修好了，已提交。", true)
	select {
	case payload := <-got:
		if payload["device_key"] != "k1" || payload["title"] != "修登录" {
			t.Fatalf("payload = %#v", payload)
		}
		if payload["body"] != "修好了，已提交。" || payload["url"] != "jijm://chat/c1" {
			t.Fatalf("payload = %#v", payload)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("completion did not reach Bark")
	}
}

func TestHostTurnCompletedSkipsWhenDisabledOrBusy(t *testing.T) {
	settings, _ := tempHostPaths(t)
	requests := make(chan struct{}, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests <- struct{}{}
		io.WriteString(w, `{"code":200}`)
	}))
	defer srv.Close()

	off := false
	writeBarkSettings(t, settings, srv.URL, &off)
	r := &hostRuntime{}
	r.turnCompleted(core.Chat{ID: "c1", Title: "修登录"}, "t1", "done", "done", true)

	on := true
	writeBarkSettings(t, settings, srv.URL, &on)
	r.turnCompleted(core.Chat{ID: "c1", Title: "修登录"}, "t2", "done", "done", false)

	select {
	case <-requests:
		t.Fatal("disabled or busy completion was sent")
	case <-time.After(150 * time.Millisecond):
	}
}

func TestHostTurnCompletedReportsFailure(t *testing.T) {
	settings, _ := tempHostPaths(t)
	got := make(chan map[string]any, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		_ = json.NewDecoder(r.Body).Decode(&payload)
		got <- payload
		io.WriteString(w, `{"code":200}`)
	}))
	defer srv.Close()
	writeBarkSettings(t, settings, srv.URL, nil)

	r := &hostRuntime{}
	r.turnCompleted(core.Chat{ID: "c1", Title: "修登录"}, "t1", "error", "ignored", true)
	select {
	case payload := <-got:
		if !strings.Contains(payload["body"].(string), "失败") {
			t.Fatalf("body = %v", payload["body"])
		}
	case <-time.After(2 * time.Second):
		t.Fatal("failure completion did not reach Bark")
	}
}
